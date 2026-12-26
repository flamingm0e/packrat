package kernelguard

import (
	"context"
	"strings"
	"testing"
	"time"

	"packrat/internal/platform"
	"packrat/internal/sys"
)

const (
	k16 = "6.12.0-264.16.1.el10_3.x86_64"
	k22 = "6.12.0-264.22.1.el10_3.x86_64"
	k23 = "6.12.0-264.23.1.el10_3.x86_64"
)

type kv map[string]string

func (m kv) Value(k string) (string, error) { return m[k], nil }
func (m kv) SetValue(k, v string) error     { m[k] = v; return nil }

// setup is the dev VM (and the reference NAS): k22 running, default and
// with ZFS from DKMS; an old k16 without a module.
func setup(managing bool) (*Guard, *sys.Fake, kv) {
	f := &sys.Fake{Dir: "testdata", Files: map[string]string{"/proc/sys/kernel/osrelease": "osrelease"},
		Globs: map[string][]string{"/boot/vmlinuz-*": {"/boot/vmlinuz-" + k16, "/boot/vmlinuz-" + k22, "/boot/vmlinuz-0-rescue-abc"}},
		Exit:  map[string]int{},
		Commands: map[string]string{
			"zfs version":                               "zfs-version.txt",
			"grubby --default-kernel":                   "default-22.txt",
			"dkms status zfs":                           "dkms.txt",
			"modinfo -k " + k22 + " -F vermagic zfs":    "vermagic-22.txt",
			"modinfo -k " + k22 + " -F version zfs":     "version.txt",
			"modinfo -k " + k16 + " -F vermagic zfs":    "empty",
			"modinfo -k " + k23 + " -F vermagic zfs":    "empty",
			"grubby --set-default /boot/vmlinuz-" + k22: "",
			"grubby --set-default /boot/vmlinuz-" + k23: "",
		}}
	f.Exit["modinfo -k "+k16+" -F vermagic zfs"] = 1
	f.Exit["modinfo -k "+k23+" -F vermagic zfs"] = 1
	// every kernel has its initramfs (dracut makes it at install)
	f.ModTimes = map[string]time.Time{}
	for _, k := range []string{k16, k22, k23} {
		f.ModTimes["/boot/initramfs-"+k+".img"] = time.Time{}
	}
	store := kv{}
	g := &Guard{Host: f, Platform: platform.Info{Family: platform.FamilyEL}, KV: store,
		ZFSInUse: func(context.Context) bool { return true }, Managing: func() bool { return managing },
		Now: func() time.Time { return time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC) }}
	return g, f, store
}

func setDefaultCalls(f *sys.Fake) []string {
	var out []string
	for _, c := range f.Calls {
		if strings.HasPrefix(c, "grubby --set-default") {
			out = append(out, c)
		}
	}
	return out
}

func TestHealthyNASWithAnOldKernel(t *testing.T) {
	g, f, _ := setup(true)
	r, err := g.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.State != "ok" || r.Userland != "2.2.12-1" || len(r.Kernels) != 2 {
		t.Fatalf("report = %+v", r)
	}
	if r.Kernels[0].Version != k22 || !r.Kernels[0].Default || !r.Kernels[0].Running || r.Kernels[0].ZFS != "ok" {
		t.Errorf("k22 = %+v", r.Kernels[0])
	}
	if r.Kernels[1].ZFS != "missing" || !strings.Contains(r.Kernels[1].Note, "no ZFS module, DKMS: not built") {
		t.Errorf("an old kernel without a module is noted, not a problem: %+v", r.Kernels[1])
	}
	if len(setDefaultCalls(f)) != 0 {
		t.Error("nothing to change")
	}
}

func TestNewKernelWithoutZFSIsHeldBackThenAllowed(t *testing.T) {
	g, f, store := setup(true)
	// dnf installed k23 and made it the default; DKMS hasn't built ZFS for it.
	f.Globs["/boot/vmlinuz-*"] = append(f.Globs["/boot/vmlinuz-*"], "/boot/vmlinuz-"+k23)
	f.Commands["grubby --default-kernel"] = "default-23.txt"
	r, err := g.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.State != "protected" || !strings.Contains(r.Message, "kept "+k22) {
		t.Fatalf("report = %s: %s", r.State, r.Message)
	}
	if c := setDefaultCalls(f); len(c) != 1 || c[0] != "grubby --set-default /boot/vmlinuz-"+k22 {
		t.Fatalf("set-default calls = %v", c)
	}
	if store["kernel_guard_held"] != k23 || len(r.Actions) != 1 {
		t.Errorf("state = %v, actions = %+v", store, r.Actions)
	}
	// The default is k22 now; still no module for k23: waiting.
	f.Commands["grubby --default-kernel"] = "default-22.txt"
	r, _ = g.Check(context.Background())
	if r.State != "waiting" || !strings.Contains(r.Message, "switches to it once the module is ready") {
		t.Errorf("waiting: %s: %s", r.State, r.Message)
	}
	// DKMS built it: k23 becomes the default after all.
	delete(f.Exit, "modinfo -k "+k23+" -F vermagic zfs")
	f.Commands["modinfo -k "+k23+" -F vermagic zfs"] = "vermagic-23.txt"
	f.Commands["modinfo -k "+k23+" -F version zfs"] = "version.txt"
	r, _ = g.Check(context.Background())
	if c := setDefaultCalls(f); len(c) != 2 || c[1] != "grubby --set-default /boot/vmlinuz-"+k23 {
		t.Fatalf("set-default calls = %v", c)
	}
	if r.State != "ok" || store["kernel_guard_held"] != "" || !r.Kernels[0].Default {
		t.Errorf("after the module: %s %+v %v", r.State, r.Kernels[0], store)
	}
}

func TestReadOnlyModeOnlyWarns(t *testing.T) {
	g, f, _ := setup(false)
	f.Globs["/boot/vmlinuz-*"] = append(f.Globs["/boot/vmlinuz-*"], "/boot/vmlinuz-"+k23)
	f.Commands["grubby --default-kernel"] = "default-23.txt"
	r, _ := g.Check(context.Background())
	if r.State != "at-risk" || !strings.Contains(r.Message, "grubby --set-default /boot/vmlinuz-"+k22) || len(setDefaultCalls(f)) != 0 {
		t.Errorf("read-only: %s: %s (%v)", r.State, r.Message, f.Calls)
	}
}

func TestModuleForAnotherKernelOrVersion(t *testing.T) {
	g, f, _ := setup(true)
	f.Commands["modinfo -k "+k22+" -F vermagic zfs"] = "vermagic-23.txt"
	r, _ := g.Check(context.Background())
	if r.Kernels[0].ZFS != "wrong-kernel" || r.State != "at-risk" {
		t.Errorf("copied module: %+v %s", r.Kernels[0], r.State)
	}
	g, f, _ = setup(true)
	f.Commands["modinfo -k "+k22+" -F version zfs"] = "version-old.txt"
	r, _ = g.Check(context.Background())
	if r.Kernels[0].ZFS != "wrong-version" || !strings.Contains(r.Kernels[0].Note, "2.2.11-1") {
		t.Errorf("old module: %+v", r.Kernels[0])
	}
}

// Without ZFS pools the guard still checks that the boot default can
// boot: no ZFS module is asked about, but a default kernel without an
// initramfs (one installed with the storage tools, before the first
// pool) is never kept (#175).
func TestNoZFSStillChecksBooting(t *testing.T) {
	g, f, store := setup(true)
	g.ZFSInUse = func(context.Context) bool { return false }
	r, _ := g.Check(context.Background())
	if !r.Applies || !r.NoZFS || r.State != "ok" || !strings.Contains(r.Message, "can boot") || r.Kernels[0].ZFS != "n/a" {
		t.Errorf("report = %+v", r)
	}
	for _, c := range f.Calls {
		if strings.HasPrefix(c, "modinfo") || strings.HasPrefix(c, "zfs ") {
			t.Errorf("asked about ZFS: %s", c)
		}
	}
	// a new default kernel without an initramfs: the running one is kept
	f.Globs["/boot/vmlinuz-*"] = append(f.Globs["/boot/vmlinuz-*"], "/boot/vmlinuz-"+k23)
	f.Commands["grubby --default-kernel"] = "default-23.txt"
	delete(f.ModTimes, "/boot/initramfs-"+k23+".img")
	r, _ = g.Check(context.Background())
	if r.State != "protected" || !strings.Contains(r.Message, "has no initramfs") || store["kernel_guard_held"] != k23 {
		t.Errorf("no initramfs = %s: %s", r.State, r.Message)
	}
	if c := setDefaultCalls(f); len(c) != 1 || c[0] != "grubby --set-default /boot/vmlinuz-"+k22 {
		t.Errorf("set-default = %v", c)
	}
}

// On EL and Fedora every kernel boots with an initramfs: none anywhere
// isn't "a layout without initramfs files" but no kernel that can boot
// (#175). The default is at risk, with nothing to fall back to.
func TestELWithoutAnyInitramfsIsAtRisk(t *testing.T) {
	g, f, _ := setup(true)
	f.ModTimes = nil
	r, _ := g.Check(context.Background())
	if r.State != "at-risk" || !strings.Contains(r.Message, "has no initramfs") || len(setDefaultCalls(f)) != 0 {
		t.Errorf("report = %s: %s", r.State, r.Message)
	}
}

func TestNewer(t *testing.T) {
	if !newer(k23, k22) || newer(k16, k22) || !newer("6.13.0-1.el10", k23) || newer(k22, k22) {
		t.Error("kernel ordering")
	}
}

// Issue #11: a status request never changes the boot default.
func TestObserveNeverActs(t *testing.T) {
	g, f, _ := setup(true)
	f.Globs["/boot/vmlinuz-*"] = append(f.Globs["/boot/vmlinuz-*"], "/boot/vmlinuz-"+k23)
	f.Commands["grubby --default-kernel"] = "default-23.txt"
	r, _ := g.Observe(context.Background())
	if len(setDefaultCalls(f)) != 0 || r.State != "at-risk" {
		t.Errorf("observe: %s, calls %v", r.State, setDefaultCalls(f))
	}
	if g.Last() != nil {
		t.Error("an observation is not the guard's report")
	}
}

// Issue #12: an unreadable version never counts as a working module.
func TestUnverifiedVersions(t *testing.T) {
	g, f, _ := setup(true)
	f.Commands["modinfo -k "+k22+" -F version zfs"] = "empty"
	r, _ := g.Check(context.Background())
	if r.Kernels[0].ZFS != "unverified" {
		t.Errorf("k22 = %+v", r.Kernels[0])
	}
	g, f, _ = setup(true)
	f.Commands["zfs version"] = "empty"
	f.Globs["/boot/vmlinuz-*"] = append(f.Globs["/boot/vmlinuz-*"], "/boot/vmlinuz-"+k23)
	f.Commands["grubby --default-kernel"] = "default-23.txt"
	r, _ = g.Check(context.Background())
	if r.State != "unverified" || len(setDefaultCalls(f)) != 0 {
		t.Errorf("no tools version: %s, calls %v", r.State, setDefaultCalls(f))
	}
}

// Fedora's /boot is a Btrfs subvolume of the root: grubby names the boot
// default /boot/boot/vmlinuz-…. It's the same kernel, healthy, and the
// guard changes nothing (it once read it as an unknown kernel without
// ZFS and would have switched the default).
func TestDefaultUnderBtrfsBootSubvolume(t *testing.T) {
	g, f, _ := setup(true)
	f.Commands["grubby --default-kernel"] = "default-22-btrfs-boot.txt"
	r, err := g.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.State != "ok" || !r.Kernels[0].Default || len(setDefaultCalls(f)) != 0 {
		t.Errorf("report = %+v, calls %q", r, setDefaultCalls(f))
	}
}

// A kernel whose initramfs was never built (Fedora: dracut failed with a
// broken zstd while dnf installed it) can't boot, even with its ZFS
// module: it never stays the boot default (found on a fresh Fedora 45,
// where GRUB stopped at "initramfs … not found"). Once the initramfs is
// there, it becomes the default.
func TestKernelWithoutInitramfsIsHeldBack(t *testing.T) {
	g, f, store := setup(true)
	f.Globs["/boot/vmlinuz-*"] = append(f.Globs["/boot/vmlinuz-*"], "/boot/vmlinuz-"+k23)
	f.Commands["grubby --default-kernel"] = "default-23.txt"
	delete(f.Exit, "modinfo -k "+k23+" -F vermagic zfs")
	f.Commands["modinfo -k "+k23+" -F vermagic zfs"] = "vermagic-23.txt"
	f.Commands["modinfo -k "+k23+" -F version zfs"] = "version.txt"
	f.ModTimes = map[string]time.Time{"/boot/initramfs-" + k16 + ".img": {}, "/boot/initramfs-" + k22 + ".img": {}}
	r, err := g.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.State != "protected" || !strings.Contains(r.Message, "has no initramfs") {
		t.Fatalf("report = %s: %s", r.State, r.Message)
	}
	if c := setDefaultCalls(f); len(c) != 1 || c[0] != "grubby --set-default /boot/vmlinuz-"+k22 {
		t.Fatalf("set-default calls = %v", c)
	}
	if k := r.Kernels[0]; k.Version != k23 || !k.NoInitramfs || k.ZFS != "ok" || !strings.Contains(k.Note, "no initramfs") {
		t.Errorf("k23 = %+v", k)
	}
	if store["kernel_guard_held"] != k23 {
		t.Errorf("state = %v", store)
	}
	// rebuilt (dracut -f --kver k23): k23 becomes the default again
	f.Commands["grubby --default-kernel"] = "default-22.txt"
	f.ModTimes["/boot/initramfs-"+k23+".img"] = time.Time{}
	r, _ = g.Check(context.Background())
	if c := setDefaultCalls(f); len(c) != 2 || c[1] != "grubby --set-default /boot/vmlinuz-"+k23 || r.State != "ok" {
		t.Errorf("after the rebuild: %s %v", r.State, c)
	}
}
