// Package kernelguard keeps the machine bootable with ZFS: a kernel only
// stays the boot default if its ZFS module exists, was built for it and
// matches the ZFS tools. Otherwise, in managing mode, the working kernel
// is made the boot default again, and Packrat alerts (design:
// 02-features.md, Kernel and ZFS compatibility guard; Phase 2 part).
package kernelguard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"packrat/internal/notify"
	"packrat/internal/platform"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Kernel is one installed kernel.
type Kernel struct {
	Version string `json:"version"`
	Running bool   `json:"running"`
	Default bool   `json:"default"`
	// ZFS: ok, missing (no module), wrong-kernel (built for another
	// kernel), wrong-version (doesn't match the ZFS tools).
	ZFS        string `json:"zfs"`
	ZFSVersion string `json:"zfs_version,omitempty"`
	Note       string `json:"note,omitempty"`
	// NoInitramfs: the kernel has no initramfs, so it can't boot at all
	// (its build failed: Fedora's dracut with a broken zstd). Never the
	// boot default, like a kernel without a ZFS module.
	NoInitramfs bool `json:"no_initramfs,omitempty"`
}

// works: the kernel boots, and imports ZFS pools where there are any
// (ZFS "n/a": no ZFS pools, only booting counts).
func (k Kernel) works() bool { return (k.ZFS == "ok" || k.ZFS == "n/a") && !k.NoInitramfs }

// lacks says what a kernel that doesn't work is missing.
func (k Kernel) lacks() string {
	if k.NoInitramfs {
		return "has no initramfs, so it can't boot"
	}
	return "has no working ZFS module"
}

// Report is the guard's view of the machine.
type Report struct {
	CheckedAt time.Time `json:"checked_at"`
	// Applies: the guard checked the kernels (always, now; #175).
	// NoZFS: there are no ZFS pools, so only booting (each kernel's
	// initramfs) was checked, not the ZFS modules.
	Applies  bool     `json:"applies"`
	NoZFS    bool     `json:"no_zfs,omitempty"`
	Userland string   `json:"userland,omitempty"` // ZFS tools version
	Kernels  []Kernel `json:"kernels"`
	// State: ok, waiting (a newer kernel waits for its ZFS module; the
	// working one stays the default), protected (Packrat moved the boot
	// default back to a working kernel), at-risk (the boot default has no
	// working module and Packrat can't or may not fix it), unsupported.
	State   string   `json:"state"`
	Message string   `json:"message"`
	Actions []Action `json:"actions,omitempty"` // what Packrat did, newest first
}

// Action is a boot default change Packrat made.
type Action struct {
	At   time.Time `json:"at"`
	What string    `json:"what"`
}

// KV keeps a little state between checks (packrat.db).
type KV interface {
	Value(k string) (string, error)
	SetValue(k, v string) error
}

// Guard checks kernels and, in managing mode, fixes the boot default.
type Guard struct {
	Host     sys.Runner
	Platform platform.Info
	// ZFSInUse reports whether any ZFS pool is present.
	ZFSInUse func(ctx context.Context) bool
	Managing func() bool
	KV       KV
	Now      func() time.Time

	mu   sync.Mutex
	last *Report
}

func (g *Guard) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return tz.Now()
}

// Last returns the latest report (nil before the first check).
func (g *Guard) Last() *Report {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.last
}

// Check looks at every installed kernel and, in managing mode, acts on
// the boot default.
func (g *Guard) Check(ctx context.Context) (*Report, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r, err := g.check(ctx, true)
	if err == nil {
		g.last = r
	}
	return r, err
}

// Observe reports without changing anything (status requests).
func (g *Guard) Observe(ctx context.Context) (*Report, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.check(ctx, false)
}

func (g *Guard) check(ctx context.Context, act bool) (*Report, error) {
	r := &Report{CheckedAt: g.now().UTC(), Kernels: []Kernel{}, Actions: g.actions()}
	// Without ZFS pools the guard still checks that the boot default can
	// boot (its initramfs: a kernel installed with the storage tools, before
	// the first pool, can lack one, #175); only the ZFS module isn't asked.
	zfs := g.ZFSInUse == nil || g.ZFSInUse(ctx)
	r.Applies, r.NoZFS = true, !zfs
	if !zfs {
		// (no zfs version to read)
	} else if out, err := g.Host.Run(ctx, "zfs", "version"); err == nil {
		for _, l := range strings.Split(string(out), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), "zfs-"); ok && !strings.HasPrefix(v, "kmod-") {
				r.Userland = v
				break
			}
		}
	}
	running := ""
	if b, err := g.Host.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		running = strings.TrimSpace(string(b))
	}
	def, unknown := "", ""
	if cmd := g.Platform.DefaultKernelCmd(); cmd != nil {
		out, err := g.Host.Run(ctx, cmd[0], cmd[1:]...)
		if err != nil {
			return nil, fmt.Errorf("reading the boot default: %w", err)
		}
		// the image's name holds the version; where /boot is a Btrfs
		// subvolume of the root (Fedora), grubby says /boot/boot/vmlinuz-…
		def = strings.TrimPrefix(path.Base(strings.TrimSpace(string(out))), "vmlinuz-")
	} else if g.Platform.GRUBUpdateCmd() != nil {
		var err error
		if def, err = g.grubDefault(); err != nil {
			unknown = err.Error()
		}
	}
	images, _ := g.Host.Glob("/boot/vmlinuz-*")
	for _, img := range images {
		v := strings.TrimPrefix(path.Base(img), "vmlinuz-")
		if strings.Contains(v, "rescue") || !sys.KernelVersion(v) {
			continue
		}
		k := Kernel{Version: v, Running: v == running, Default: v == def}
		if zfs {
			g.module(ctx, &k, r.Userland)
		} else {
			k.ZFS = "n/a"
		}
		r.Kernels = append(r.Kernels, k)
	}
	// Each kernel's initramfs. On EL and Fedora every /boot/vmlinuz-*
	// kernel boots with one (dracut makes it at install; #175: required
	// even when none is there). Elsewhere only where this layout is used
	// at all (one kernel has one), so a system that boots otherwise isn't
	// flagged.
	has := map[string]bool{}
	for _, k := range r.Kernels {
		if _, err := g.Host.ModTime(g.Platform.InitramfsPath(k.Version)); err == nil {
			has[k.Version] = true
		}
	}
	if len(has) > 0 || g.Platform.Family == platform.FamilyEL {
		for i := range r.Kernels {
			if k := &r.Kernels[i]; !has[k.Version] {
				k.NoInitramfs = true
				note := "no initramfs (" + g.Platform.InitramfsPath(k.Version) + ")"
				if k.Note != "" {
					note += "; " + k.Note
				}
				k.Note = note
			}
		}
	}
	sort.Slice(r.Kernels, func(i, j int) bool { return newer(r.Kernels[i].Version, r.Kernels[j].Version) })
	if def == "" {
		r.State, r.Message = "unsupported", "Packrat can't read the boot default on this platform yet; it only reports which kernels have a ZFS module."
		if unknown != "" {
			r.Message = "Packrat can't tell which kernel GRUB boots (" + unknown + "), so it only reports which kernels have a ZFS module."
		}
		return r, nil
	}
	if zfs && r.Userland == "" {
		r.State, r.Message = "unverified", "Packrat couldn't read the ZFS tools' version (zfs version), so it can't tell which kernels have a matching module. Nothing was changed."
		return r, nil
	}
	g.decide(ctx, r, def, running, act)
	r.Actions = g.actions()
	return r, nil
}

// module fills in the ZFS module state of one kernel.
func (g *Guard) module(ctx context.Context, k *Kernel, userland string) {
	vm, err := g.Host.Run(ctx, "modinfo", "-k", k.Version, "-F", "vermagic", "zfs")
	if err != nil || strings.TrimSpace(string(vm)) == "" {
		k.ZFS, k.Note = "missing", "no ZFS module"
		if st := g.dkms(ctx, k.Version); st != "" {
			k.Note += ", DKMS: " + st
		}
		return
	}
	if f := strings.Fields(string(vm)); len(f) == 0 || f[0] != k.Version {
		k.ZFS, k.Note = "wrong-kernel", "its ZFS module was built for "+strings.Fields(string(vm) + " ?")[0]
		return
	}
	ver, err := g.Host.Run(ctx, "modinfo", "-k", k.Version, "-F", "version", "zfs")
	k.ZFSVersion = strings.TrimSpace(string(ver))
	if err != nil || k.ZFSVersion == "" || userland == "" {
		k.ZFS, k.Note = "unverified", "couldn't read the module's version"
		if userland == "" {
			k.Note = "couldn't read the ZFS tools' version"
		}
		return
	}
	if k.ZFSVersion != userland {
		k.ZFS, k.Note = "wrong-version", fmt.Sprintf("ZFS module %s, but the tools are %s", k.ZFSVersion, userland)
		return
	}
	k.ZFS = "ok"
}

// dkms returns the DKMS state of zfs for a kernel, if DKMS is used.
func (g *Guard) dkms(ctx context.Context, kver string) string {
	out, err := g.Host.Run(ctx, "dkms", "status", "zfs")
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(out), "\n") {
		if strings.Contains(l, kver) {
			if _, st, ok := strings.Cut(l, ": "); ok {
				return strings.TrimSpace(st)
			}
		}
	}
	return "not built"
}

// decide sets the state and, in managing mode, the boot default.
func (g *Guard) decide(ctx context.Context, r *Report, def, running string, act bool) {
	byVer := map[string]Kernel{}
	var best string // newest kernel with a working module
	for _, k := range r.Kernels {
		byVer[k.Version] = k
		if k.works() && best == "" {
			best = k.Version
		}
	}
	held, _ := g.KV.Value("kernel_guard_held") // the kernel Packrat stepped back from
	set, _ := g.KV.Value("kernel_guard_set")   // the kernel Packrat made the default
	managing := act && g.Managing != nil && g.Managing()
	defK := byVer[def]

	// The kernel Packrat stepped back from now has its module, or a
	// kernel newer than the one Packrat kept has one: the newest working
	// kernel becomes the default, if nobody changed the default meanwhile.
	// (On Debian a pinned default doesn't follow kernel installs, so a
	// newer kernel that works counts too, or the pin would stay forever.)
	if held != "" && def == set && managing && best != "" && newer(best, def) {
		what := fmt.Sprintf("Made %s the boot default: its ZFS module is ready now", best)
		if best != held {
			what = fmt.Sprintf("Made %s the boot default: it has a working ZFS module", best)
		}
		if err := g.setDefault(ctx, best, what); err == nil {
			g.KV.SetValue("kernel_guard_held", "") //nolint:errcheck
			g.KV.SetValue("kernel_guard_set", "")  //nolint:errcheck
			held, def, defK = "", best, byVer[best]
			for i := range r.Kernels {
				r.Kernels[i].Default = r.Kernels[i].Version == best
			}
		}
	} else if held != "" && def != set {
		// Someone chose another default: stop tracking.
		g.KV.SetValue("kernel_guard_held", "") //nolint:errcheck
		g.KV.SetValue("kernel_guard_set", "")  //nolint:errcheck
		held = ""
	}

	if !defK.works() {
		target := ""
		if k, ok := byVer[running]; ok && k.works() {
			target = running // the kernel that is working right now
		} else {
			target = best
		}
		switch {
		case target == "":
			r.State = "at-risk"
			r.Message = fmt.Sprintf("The boot default kernel %s %s, and no installed kernel both boots and has a working ZFS module. After a restart, the NAS may not come back with its ZFS pools.", def, defK.lacks())
		case !managing:
			r.State = "at-risk"
			r.Message = fmt.Sprintf("The boot default kernel %s %s (%s). After a restart, the NAS may not come back with its ZFS pools. Switch to managing so Packrat can keep %s as the default, or run: %s", def, defK.lacks(), defK.Note, target, g.hint(ctx, target))
		default:
			if err := g.setDefault(ctx, target, fmt.Sprintf("Kept %s as the boot default: %s %s", target, def, defK.lacks())); err != nil {
				r.State, r.Message = "at-risk", fmt.Sprintf("The boot default kernel %s %s, and switching to %s failed: %v", def, defK.lacks(), target, err)
				return
			}
			g.KV.SetValue("kernel_guard_held", def)   //nolint:errcheck
			g.KV.SetValue("kernel_guard_set", target) //nolint:errcheck
			held = def
			for i := range r.Kernels {
				r.Kernels[i].Default = r.Kernels[i].Version == target
			}
			r.State = "protected"
			r.Message = fmt.Sprintf("Kernel %s %s yet, so Packrat kept %s as the boot default. It switches to %s once it's ready.", def, defK.lacks(), target, def)
		}
		return
	}
	// The default works. Anything newer still waiting for ZFS?
	for _, k := range r.Kernels {
		if !k.works() && newer(k.Version, def) {
			r.State = "waiting"
			what := "its ZFS module"
			if k.NoInitramfs {
				what = "its initramfs (rebuild it with dracut -f --kver " + k.Version + ", or update-initramfs -u -k " + k.Version + " on Debian)"
			}
			r.Message = fmt.Sprintf("Kernel %s is waiting for %s (%s); %s stays the boot default.", k.Version, what, k.Note, def)
			if held == k.Version {
				r.Message += " Packrat switches to it once the module is ready."
			}
			return
		}
	}
	r.State, r.Message = "ok", fmt.Sprintf("The boot default %s has a working ZFS module.", def)
	if r.NoZFS {
		r.Message = fmt.Sprintf("The boot default %s can boot (no ZFS pools: Packrat checks only that kernels have their initramfs).", def)
	}
}

func (g *Guard) setDefault(ctx context.Context, kver, what string) error {
	var ran string
	if cmd := g.Platform.SetDefaultKernelCmd(kver); cmd != nil {
		if _, err := g.Host.Run(ctx, cmd[0], cmd[1:]...); err != nil {
			return err
		}
		ran = strings.Join(cmd, " ")
	} else if g.Platform.GRUBUpdateCmd() != nil {
		var err error
		if ran, err = g.grubSetDefault(ctx, kver); err != nil {
			return err
		}
	} else {
		return errors.New("not supported on this platform")
	}
	slog.Info("kernel guard", "action", what)
	acts := g.actions()
	acts = append([]Action{{At: g.now().UTC(), What: what + " (" + ran + ")"}}, acts...)
	if len(acts) > 20 {
		acts = acts[:20]
	}
	b, _ := json.Marshal(acts)
	return g.KV.SetValue("kernel_guard_log", string(b))
}

// hint is how to make a kernel the boot default by hand.
func (g *Guard) hint(_ context.Context, kver string) string {
	if cmd := g.Platform.SetDefaultKernelCmd(kver); cmd != nil {
		return strings.Join(cmd, " ")
	}
	pin := ""
	if b, err := g.Host.ReadFile(platform.GRUBConfig); err == nil {
		menu, _ := parseGRUB(string(b))
		pin = grubPin(menu, kver)
	}
	return grubHint(pin)
}

func (g *Guard) actions() []Action {
	v, _ := g.KV.Value("kernel_guard_log")
	var a []Action
	json.Unmarshal([]byte(v), &a) //nolint:errcheck
	return a
}

// newer reports whether kernel version a sorts after b (numbers compared
// as numbers: 6.12.0-264.22.1 > 6.12.0-264.16.1).
func newer(a, b string) bool {
	pa, pb := parts(a), parts(b)
	for i := 0; i < len(pa) && i < len(pb); i++ {
		x, ex := strconv.Atoi(pa[i])
		y, ey := strconv.Atoi(pb[i])
		switch {
		case ex == nil && ey == nil && x != y:
			return x > y
		case (ex != nil || ey != nil) && pa[i] != pb[i]:
			return pa[i] > pb[i]
		}
	}
	return len(pa) > len(pb)
}

func parts(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// Run checks at start, every 30 minutes, and a minute after kernels or
// modules change (a dnf or apt upgrade, inside or outside Packrat).
func (g *Guard) Run(ctx context.Context) {
	stamp := func() string {
		var b strings.Builder
		for _, p := range []string{"/lib/modules", "/boot", "/boot/grub"} {
			if fi, err := os.Stat(p); err == nil {
				b.WriteString(fi.ModTime().String())
			}
		}
		// Each kernel's folder (depmod), and where DKMS puts ZFS: extra
		// on EL, updates/dkms on Debian.
		for _, pat := range []string{"/lib/modules/*", "/lib/modules/*/extra", "/lib/modules/*/updates/dkms"} {
			ms, err := g.Host.Glob(pat)
			if err != nil {
				continue
			}
			for _, m := range ms {
				if fi, err := os.Stat(m); err == nil {
					b.WriteString(m + fi.ModTime().String())
				}
			}
		}
		return b.String()
	}
	check := func() {
		if _, err := g.Check(ctx); err != nil {
			slog.Warn("kernel guard", "err", err)
		}
	}
	check()
	last, lastCheck, changedAt := stamp(), g.now(), time.Time{}
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if s := stamp(); s != last {
			last, changedAt = s, g.now() // wait until the package transaction settles
		}
		if (!changedAt.IsZero() && g.now().Sub(changedAt) >= time.Minute) || g.now().Sub(lastCheck) >= 30*time.Minute {
			check()
			lastCheck, changedAt = g.now(), time.Time{}
		}
	}
}

// Conditions turns a report into alert conditions (notify.Condition by
// key): the boot default at risk (critical), or a new kernel held back
// or waiting for ZFS (warning).
func Conditions(r *Report) map[string]notify.Condition {
	out := map[string]notify.Condition{}
	if r == nil || !r.Applies {
		return out
	}
	def := ""
	for _, k := range r.Kernels {
		if k.Default {
			def = k.Version
		}
	}
	switch r.State {
	case "at-risk":
		out["kernel_zfs:"+def] = notify.Condition{Event: "kernel_zfs", Title: "Boot kernel " + def + " has no working ZFS module", Detail: r.Message, Link: "/"}
	case "protected", "waiting":
		out["kernel_waiting:"+def] = notify.Condition{Event: "kernel_waiting", Title: "A new kernel is waiting for its ZFS module", Detail: r.Message, Link: "/"}
	}
	return out
}
