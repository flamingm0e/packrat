// Package tools shows which storage tools a system has and installs the
// missing ones (owner request 2026-12-05: a fresh install doesn't have
// OpenZFS, mdadm, SnapRAID, mergerfs, smartmontools or Docker). Installing
// is a reviewed plan that runs as one job. SnapRAID and mergerfs come from
// their upstream RPMs or .debs (owner 2026-12-06 and 2026-12-07). EL10 and
// Debian (Phase 8): the steps live in the platform layer.
package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"

	"packrat/internal/jobs"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

// Tool is one tool and whether it's there.
type Tool struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	For     string `json:"for"`
	Command string `json:"command"` // what Packrat looks for
	// Installed: the command runs; Version is the first line it printed.
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	// Missing: a part it needs that isn't installed ("" = none).
	Missing string `json:"missing,omitempty"`
	// Optional: only for those who choose it (Borg, beside restic), so a
	// system without it isn't missing anything.
	Optional bool `json:"optional,omitempty"`
	// Unavailable: why this system can't use it at all, so Packrat offers
	// nothing to install ("" = it can): Btrfs on a kernel built without
	// it (Rocky Linux, RHEL).
	Unavailable string `json:"unavailable,omitempty"`
	// CanInstall: Packrat can install it here. Manual: how to install it
	// by hand when it can't (none on EL10 since SnapRAID ships an RPM).
	CanInstall bool     `json:"can_install"`
	Manual     []string `json:"manual,omitempty"`
	// Source says where it comes from (third-party repos are named).
	Source string `json:"source,omitempty"`
	// Tested: the version Packrat installs by default (SnapRAID, mergerfs);
	// Latest: upstream's newest release; Newer: Latest is newer than the
	// installed version (or, not installed, than Tested), and Packrat can
	// install it on request (untested).
	Tested string `json:"tested,omitempty"`
	Latest string `json:"latest,omitempty"`
	Newer  bool   `json:"newer,omitempty"`
	// Untested: the installed version is newer than Tested; Packrat can
	// go back to Tested on request (#142)
	Untested bool `json:"untested,omitempty"`
	// SecureBoot (ZFS): unenrolled (Secure Boot rejects the module: enroll
	// DKMS's key) or pending (queued: confirm at the console). #136
	SecureBoot string `json:"secure_boot,omitempty"`
}

// View is GET /api/v1/system/tools.
type View struct {
	Supported bool   `json:"supported"`
	Tools     []Tool `json:"tools"`
	// Job is a tools install that is waiting or running (its ID).
	Job int64 `json:"job,omitempty"`
	// SecureBoot: the kernel is in lockdown, so a ZFS module DKMS builds
	// loads only once its key is enrolled (#138).
	SecureBoot bool `json:"secure_boot,omitempty"`
}

// Manager reads and installs tools.
type Manager struct {
	Host     sys.Runner
	Platform platform.Info
	Jobs     *jobs.Runner
	// UpstreamAPI: where to ask for SnapRAID's and mergerfs's newest
	// releases (GitHubAPI; "" = don't ask, as in tests)
	UpstreamAPI string
	up          upstreamCache
	keyMu       sync.Mutex // ZFS key enrollment, one at a time (#141)
}

// tool is a catalog entry: probe is the command (and its arguments) whose
// output is the version; a probe that can't start means "not installed".
type tool struct {
	key, name, use string
	probe          []string
}

// catalog: every program Packrat runs that a minimal EL10 install may lack
// (owner 2026-12-06: "make sure that all the tools we need are available
// to install"). Engines first, then what preparing disks needs, then
// health, moving data and apps. Samba and NFS are installed with their
// services (System › Services), and the rest (util-linux, systemd,
// NetworkManager, firewalld, OpenSSH) comes with every EL10 install.
var catalog = []tool{
	{"zfs", "OpenZFS", "ZFS pools", []string{"zpool", "--version"}},
	{"mdadm", "mdadm", "mdadm arrays", []string{"mdadm", "--version"}},
	{"btrfs", "btrfs-progs", "Btrfs pools", []string{"btrfs", "--version"}},
	{"snapraid", "SnapRAID", "SnapRAID arrays (with mergerfs)", []string{"snapraid", "--version"}},
	{"mergerfs", "mergerfs", "pooling SnapRAID's disks into one folder", []string{"mergerfs", "--version"}},
	{"gdisk", "gdisk (sgdisk)", "partitioning disks for Btrfs and SnapRAID pools, and clearing a disk's old partitions before any new pool", []string{"sgdisk", "--version"}},
	{"xfsprogs", "xfsprogs", "formatting mdadm arrays with XFS", []string{"mkfs.xfs", "-V"}},
	{"e2fsprogs", "e2fsprogs", "formatting SnapRAID disks and ext4 arrays", []string{"mkfs.ext4", "-V"}},
	{"attr", "attr (setfattr)", "adding a disk to a SnapRAID pool's mergerfs folder without a remount", []string{"setfattr", "--version"}},
	{"smart", "smartmontools", "disk health, temperatures and SMART self-tests", []string{"smartctl", "--version"}},
	{"ledmon", "ledmon (ledctl)", "blinking a disk's bay light to find it", []string{"ledctl", "--version"}},
	{"rsync", "rsync", "rsync jobs, rsync over SSH, and copying a disk's files when it's replaced", []string{"rsync", "--version"}},
	{"restic", "restic", "Backups (restic repositories)", []string{"restic", "version"}},
	{"borg", "Borg", "Backups (Borg repositories)", []string{"borg", "--version"}},
	{"rclone", "rclone", "Storage › Remotes, rclone jobs and remotes in Files", []string{"rclone", "--version"}},
	{"docker", "Docker", "the Docker page (Compose stacks)", []string{"docker", "--version"}},
}

// ErrInput is a problem with a request (HTTP 400); ErrStale: the plan changed.
var (
	ErrInput = errors.New("invalid request")
	ErrStale = errors.New("the plan changed since you reviewed it; review it again")
)

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// List says which tools are installed.
func (m *Manager) List(ctx context.Context) *View {
	v := &View{Supported: m.Platform.ToolsSupported(), Tools: []Tool{}, SecureBoot: sys.SecureBootLockdown(m.Host)}
	kernel := m.kernel()
	for _, c := range catalog {
		t := Tool{Key: c.key, Name: c.name, For: c.use, Command: c.probe[0], Source: m.Platform.ToolSource(c.key), Optional: c.key == "borg"}
		if t.Source == "" {
			t.Source = m.Platform.DistroName()
		}
		out, err := m.Host.Run(ctx, c.probe[0], c.probe[1:]...)
		if err == nil || (!sys.IsNotInstalled(err) && len(out) > 0) {
			t.Installed = true
			t.Version = strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
		}
		// Docker also needs the iptables tools when firewalld runs (#124): a
		// Docker without them counts as missing, so installing it again
		// adds them
		if c.key == "docker" && t.Installed {
			if _, err := m.Host.Run(ctx, "iptables", "--version"); sys.IsNotInstalled(err) {
				t.Installed = false
				t.Missing = "iptables-nft isn't installed: firewalld can't make Docker's network rules without it, so the Docker engine won't start. Install Docker again to add it."
			}
		}
		// Docker also needs every kernel's netfilter modules (Phase 12):
		// the kernel guard may boot an older kernel that never got the
		// module packages the newest one has. Only a package some kernel
		// has and another lacks counts (a system where none has
		// kernel-modules-extra and Docker runs is left alone)
		if c.key == "docker" && t.Installed && t.Missing == "" && m.Platform.Family == platform.FamilyEL {
			kernels, has := sys.KernelModulePackages(m.Host)
			var lack []string
			for _, p := range sys.DockerKernelPackages {
				for _, k := range kernels {
					if len(has[p]) > 0 && !has[p][k] {
						lack = append(lack, p+"-"+k)
					}
				}
			}
			if len(lack) > 0 {
				t.Installed = false
				t.Missing = strings.Join(lack, ", ") + " isn't installed. Those hold the netfilter modules Docker's networks need: if the NAS boots that kernel (the kernel guard may, when a newer kernel has no ZFS module), the Docker engine won't start. Install Docker again to add them."
			}
		}
		// Btrfs also needs the running kernel's module (#135): without it
		// mkfs.btrfs works but nothing can be mounted
		if c.key == "btrfs" && t.Installed {
			switch state, k := sys.BtrfsModule(m.Host); state {
			case sys.BtrfsModuleMissing:
				t.Installed = false
				t.Missing = "The running kernel's Btrfs module isn't installed (it comes with kernel-modules-" + k + "), so Btrfs pools can't be mounted. Install Btrfs again to add it."
			case sys.BtrfsModuleUnindexed:
				t.Installed = false
				t.Missing = "The running kernel's Btrfs module is there, but its module index doesn't list it (depmod hasn't run for " + k + "), so it can't be loaded. Install Btrfs again to fix it."
			}
		}
		if _, ok := upstreams[c.key]; ok && t.Installed && versionRe.FindString(t.Version) == "" {
			// no version in its own output: ask the package manager
			if cmd := m.Platform.PackageVersionCmd(c.key); cmd != nil {
				if out, err := m.Host.Run(ctx, cmd[0], cmd[1:]...); err == nil {
					if pv := versionRe.FindString(string(out)); pv != "" {
						t.Version = c.name + " " + pv + " (version from its package)"
					}
				}
			}
		}
		if up, ok := upstreams[c.key]; ok && v.Supported {
			t.Tested = up.tested
			if have := versionRe.FindString(t.Version); t.Installed && have != "" && newerVersion(have, up.tested) {
				t.Untested = true
			}
			if t.Latest = m.upstreamLatest(ctx, c.key); t.Latest != "" {
				have := up.tested
				if t.Installed {
					have = versionRe.FindString(t.Version)
				}
				t.Newer = have != "" && newerVersion(t.Latest, have)
			}
		}
		if c.key == "zfs" && t.Installed {
			if st := sys.ZFSSecureBoot(m.Host); st != sys.ZFSKeyOK {
				t.SecureBoot, t.Missing = st, sys.ZFSBlockedReason(st)
			}
		}
		// Debian: ZFS is built per kernel with DKMS, which needs that
		// kernel's headers. Without the flavor's headers metapackage a
		// new kernel comes without them, its module is never built, and
		// the kernel guard keeps the old kernel for good: installing
		// OpenZFS again adds the metapackage.
		if c.key == "zfs" && t.Installed && t.Missing == "" && m.Platform.Family == platform.FamilyDebian {
			if f := sys.DebianKernelFlavor(kernel); f != "" {
				cmd := sys.HeadersMetaCmd(f)
				if out, err := m.Host.Run(ctx, cmd[0], cmd[1:]...); err != nil || !strings.Contains(string(out), "install ok installed") {
					t.Installed = false
					t.Missing = "linux-headers-" + f + " isn't installed, so a new kernel comes without its headers and DKMS can't build ZFS for it: the kernel guard then keeps this kernel. Install OpenZFS again to add it."
				}
			}
		}
		// Btrfs on a kernel built without it (Rocky Linux, RHEL): installing
		// btrfs-progs can't give it a module, and loading one would fail
		if c.key == "btrfs" {
			if state, _ := sys.BtrfsModule(m.Host); state == sys.BtrfsModuleAbsent {
				t.Unavailable = "This system's kernel has no Btrfs module (Rocky Linux and RHEL build their kernels without it), so Btrfs pools can't be used here."
			}
		}
		t.CanInstall = t.Unavailable == "" && m.Platform.ToolSteps(c.key, kernel) != nil
		v.Tools = append(v.Tools, t)
	}
	if j := m.active(); j != nil {
		v.Job = j.ID
	}
	return v
}

func (m *Manager) kernel() string {
	b, err := m.Host.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (m *Manager) active() *jobs.Job {
	if m.Jobs == nil {
		return nil
	}
	act, _ := m.Jobs.Store.Active()
	for _, j := range act {
		if j.Kind == "disk" && j.Task == "install-tools" {
			return j
		}
	}
	return nil
}

// Request is POST /api/v1/system/tools/plan and /apply.
type Request struct {
	Install []string `json:"install"` // tool keys (catalog): zfs, mdadm, btrfs, snapraid, gdisk, …
	// Latest: of those, the ones to install at upstream's newest release
	// instead of the tested one (SnapRAID, mergerfs), also when installed
	Latest []string `json:"latest,omitempty"`
	// Tested: of those, installed ones newer than the tested version, to
	// take back to it (dnf downgrade, #142)
	Tested   []string `json:"tested,omitempty"`
	Revision string   `json:"revision,omitempty"`
}

// Plan is the review.
type Plan struct {
	Install  []string `json:"install"`
	Latest   []string `json:"latest,omitempty"` // send back with Apply
	Tested   []string `json:"tested,omitempty"` // send back with Apply
	Commands []string `json:"commands"`
	Notes    []string `json:"notes"`
	Warnings []string `json:"warnings,omitempty"`
	Pkr      string   `json:"pkr"`
	Revision string   `json:"revision"`
	bridge   *jobs.Job
	steps    []jobs.Step
	title    string
}

// Plan works out the install. It changes nothing.
func (m *Manager) Plan(ctx context.Context, q Request) (*Plan, error) {
	if m.Jobs == nil {
		return nil, inputErr("installing tools isn't available")
	}
	v := m.List(ctx)
	if !v.Supported {
		return nil, inputErr("Packrat installs storage tools on AlmaLinux 10, Rocky Linux 10, Debian 13 and Fedora 45 only")
	}
	if len(q.Install) == 0 {
		return nil, inputErr("pick the tools to install")
	}
	kernel := m.kernel()
	pl := &Plan{Commands: []string{}, Notes: []string{}}
	if n := m.fedoraBehind(ctx); n > 0 {
		pl.Warnings = append(pl.Warnings, fmt.Sprintf("This Fedora has %d updates waiting. Installing tools pulls in the newest libraries (and, with OpenZFS, the newest kernel) next to the old ones: on a system that isn't up to date, Fedora's dracut can then fail without a word (its zstd and libzstd no longer match), leaving a kernel with no initramfs that can't boot. Update first (System › Updates, or pkr update install system), restart, then install the tools. The kernel guard never keeps a kernel without an initramfs as the boot default.", n))
	}
	// sources apt needs before its first update (Debian: contrib, Docker)
	var pre []jobs.Step
	var names []string
	for _, c := range catalog { // catalog order: ZFS first
		if !slices.Contains(q.Install, c.key) {
			continue
		}
		i := slices.IndexFunc(v.Tools, func(t Tool) bool { return t.Key == c.key })
		t := v.Tools[i]
		latest := slices.Contains(q.Latest, c.key)
		if slices.Contains(q.Tested, c.key) {
			if !t.Untested {
				return nil, inputErr("%s isn't newer than the version Packrat is tested with, so there's nothing to go back to", t.Name)
			}
			up := upstreams[c.key]
			pl.Install = append(pl.Install, c.key)
			names = append(names, t.Name+" "+up.tested)
			for _, s := range m.Platform.ToolVersionSteps(c.key, up.tested, true) {
				pl.steps = append(pl.steps, jobs.Step{Kind: "unit", Label: t.Name + ": back to " + up.tested + " (" + label(s) + ")", Cmd: s})
			}
			pl.Notes = append(pl.Notes, fmt.Sprintf("%s goes back from %s to %s, the version Packrat is tested with, from its GitHub release.", t.Name, versionRe.FindString(t.Version), up.tested))
			continue
		}
		if latest && !t.Newer {
			if t.Latest == "" {
				return nil, inputErr("Packrat can't tell %s's newest release right now (GitHub didn't answer): try again later", t.Name)
			}
			return nil, inputErr("%s %s is upstream's newest release, and it isn't newer than what Packrat installs", t.Name, t.Latest)
		}
		if t.Unavailable != "" {
			return nil, inputErr("%s", t.Unavailable)
		}
		if t.Installed && !latest {
			return nil, inputErr("%s is already installed (%s)", t.Name, t.Version)
		}
		if !t.CanInstall {
			return nil, inputErr("Packrat doesn't install %s on this system: install it by hand", t.Name)
		}
		steps := m.Platform.ToolSteps(c.key, kernel)
		if latest {
			// upstream's newest release in place of the tested one
			pre := [][]string{}
			if !t.Installed && c.key == "mergerfs" && m.Platform.Family == platform.FamilyEL {
				pre = append(pre, []string{"dnf", "install", "-y", "fuse3"})
			}
			if m.Platform.Family == platform.FamilyDebian {
				pre = append(pre, platform.AptUpdate)
			}
			steps = append(pre, m.Platform.ToolVersionSteps(c.key, t.Latest, false)...)
			if t.Latest != t.Tested {
				pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s %s is upstream's newest release; Packrat is tested with %s. A new release can change what Packrat reads from it: if something stops working, go back to %s from Storage tools (Go back to %s, or pkr system tools install %s --tested).", t.Name, t.Latest, t.Tested, t.Tested, t.Tested, c.key))
			}
		}
		if c.key == "btrfs" && kernel != "" {
			// kernel-modules installed but the module file gone: only a
			// reinstall puts it back (#135)
			if state, _ := sys.BtrfsModule(m.Host); state == sys.BtrfsModuleMissing && sys.PackageInstalled(m.Host, "kernel-modules", kernel) {
				for i, s := range steps {
					if slices.Equal(s, []string{"dnf", "install", "-y", "kernel-modules-" + kernel}) {
						steps[i] = []string{"dnf", "reinstall", "-y", "kernel-modules-" + kernel}
					}
				}
			}
		}
		if c.key == "docker" && m.Platform.Family == platform.FamilyEL {
			// every kernel's module packages, after iptables-nft (which adds
			// the newest kernel's): an older kernel the guard boots must
			// start Docker too (Phase 12)
			at := slices.IndexFunc(steps, func(s []string) bool { return slices.Equal(s, []string{"dnf", "install", "-y", "iptables-nft"}) }) + 1
			var add [][]string
			kernels, has := sys.KernelModulePackages(m.Host)
			for _, p := range sys.DockerKernelPackages {
				for _, k := range kernels {
					if !has[p][k] {
						add = append(add, []string{"dnf", "install", "-y", p + "-" + k})
					}
				}
			}
			steps = slices.Insert(slices.Clone(steps), at, add...)
		}
		if c.key == "docker" {
			// firewalld learns about iptables-nft only when it restarts
			// (#124); without firewalld (Fedora Cloud has none) there is
			// nothing to restart, and systemctl would fail the job
			if _, err := m.Host.ModTime("/usr/bin/firewall-cmd"); err != nil {
				steps = slices.DeleteFunc(slices.Clone(steps), func(s []string) bool {
					return slices.Equal(s, []string{"systemctl", "try-restart", "firewalld"})
				})
			}
		}
		if c.key == "ledmon" && m.Platform.Family == platform.FamilyDebian && sys.LedmonNeedsIPMIOff(m.Host) {
			steps = append(slices.Clone(steps), sys.OpenIPMIOffCmd)
			pl.Notes = append(pl.Notes, "Debian's ledmon brings the openipmi package, whose service talks to a server board's management chip (BMC). This system has none, so the service would fail at every boot: Packrat turns it off. ledmon works without it.")
		}
		if c.key == "zfs" && sys.SecureBootLockdown(m.Host) {
			// Secure Boot refuses the freshly built module until its key is
			// enrolled: loading it would fail the job, and every tool after
			// ZFS would go uninstalled (#138)
			steps = slices.DeleteFunc(slices.Clone(steps), func(s []string) bool { return slices.Equal(s, []string{"modprobe", "zfs"}) })
			pl.Warnings = append(pl.Warnings, "Secure Boot is on: ZFS is installed and its module built, but the kernel loads it only once DKMS's signing key is enrolled. After the install, use Enroll the key under ZFS here (then restart and confirm it at the console), or turn Secure Boot off in the firmware.")
		}
		if c.key == "zfs" && kernel == "" {
			return nil, inputErr("can't read the running kernel's version for the ZFS module")
		}
		if c.key == "zfs" && m.Platform.Family == platform.FamilyDebian && !m.debianContrib() {
			// OpenZFS is in contrib, which a default Debian install leaves off
			pre = append(pre, jobs.Step{Kind: "file", Label: c.name + ": enable Debian's contrib component", Dir: platform.DebianContribFile, New: platform.DebianContrib(m.Platform.Codename)})
			pl.Notes = append(pl.Notes, "OpenZFS is in Debian's contrib component, which this system doesn't use yet: Packrat adds it in "+platform.DebianContribFile+" (contrib only; your own sources stay as they are).")
		}
		if c.key == "docker" && m.Platform.Family == platform.FamilyDebian && !m.dockerRepo() {
			pre = append(pre, jobs.Step{Kind: "unit", Label: c.name + ": download Docker's signing key", Cmd: platform.DockerKeyCmd},
				jobs.Step{Kind: "file", Label: c.name + ": add Docker's repository", Dir: platform.DockerSourcesFile, New: platform.DockerDebianSources(m.Platform.Codename)})
		}
		addUnits := func(commands [][]string) {
			for _, s := range commands {
				if slices.ContainsFunc(pl.steps, func(x jobs.Step) bool { return slices.Equal(x.Cmd, s) }) {
					continue // EPEL once, whoever needs it
				}
				pl.steps = append(pl.steps, jobs.Step{Kind: "unit", Label: c.name + ": " + label(s), Cmd: s})
			}
		}
		if c.key == "snapraid" && t.Installed {
			if bridge, conf := m.snapraidBridge(t); bridge {
				// 15.x can't read a content file an older SnapRAID wrote
				// (owner 2026-12-07): 14.x rewrites it with a sync first
				pre := m.Platform.ToolVersionSteps("snapraid", platform.SnapRAIDBridgeVersion, false)
				if m.Platform.Family == platform.FamilyDebian {
					pre = append([][]string{platform.AptUpdate}, pre...)
				}
				guarded, err := m.Jobs.SnapRAIDBridge(ctx, conf)
				if err != nil {
					return nil, inputErr("cannot safely upgrade SnapRAID: %v", err)
				}
				pl.bridge = guarded
				addUnits(pre)
				pl.steps = append(pl.steps, jobs.Step{Kind: "snapraid-sync", Label: "Upgrade SnapRAID content with the removal guard"})
				pl.Warnings = append(pl.Warnings, fmt.Sprintf("SnapRAID %s wrote this array's content file in a format SnapRAID %s can't read. Packrat first installs SnapRAID %s and runs a sync with it (%s), which rewrites the content file, then installs the new version. The sync reads every changed file and updates parity: it can take hours, and the job waits for it.",
					versionRe.FindString(t.Version), t.Latest, platform.SnapRAIDBridgeVersion, conf))
			}
		}
		addUnits(steps)
		pl.Install = append(pl.Install, c.key)
		names = append(names, t.Name)
		if src := m.Platform.ToolSource(c.key); src != "" {
			pl.Notes = append(pl.Notes, t.Name+" comes from "+src+".")
		}
	}
	for _, k := range q.Install {
		if !slices.ContainsFunc(catalog, func(c tool) bool { return c.key == k }) {
			keys := []string{}
			for _, c := range catalog {
				keys = append(keys, c.key)
			}
			return nil, inputErr("unknown tool %q (%s)", k, strings.Join(keys, ", "))
		}
	}
	pl.steps = append(pre, pl.steps...)
	if m.Platform.Family == platform.FamilyDebian && slices.ContainsFunc(pl.steps, func(s jobs.Step) bool { return len(s.Cmd) > 0 && s.Cmd[0] == "curl" }) {
		// A minimal Debian has no curl: install it before the first download
		// (before Docker's sources, so with the system's own lists).
		if _, err := m.Host.Run(ctx, "curl", "--version"); sys.IsNotInstalled(err) {
			pl.steps = append([]jobs.Step{
				{Kind: "unit", Label: "curl: refresh the package lists", Cmd: platform.AptUpdate},
				{Kind: "unit", Label: "curl: install curl ca-certificates (for the downloads)", Cmd: platform.AptInstall("curl", "ca-certificates")},
			}, pl.steps...)
			pl.Notes = append(pl.Notes, "curl isn't installed: Packrat installs it (with ca-certificates) first, to download "+downloads(pl.steps)+".")
		}
	}
	for _, s := range pl.steps {
		if s.Kind == "snapraid-sync" {
			pl.Commands = append(pl.Commands, pl.bridge.Commands...)
			continue
		}
		pl.Commands = append(pl.Commands, s.Text())
	}
	if slices.Contains(pl.Install, "zfs") {
		pl.Warnings = append(pl.Warnings, "Building the ZFS module takes a few minutes. It's built for the running kernel ("+kernel+"); a newer kernel gets its module when "+m.Platform.ToolManager()+" installs it, and the kernel and ZFS guard keeps a kernel without one from becoming the boot default.")
	}
	if slices.Contains(pl.Install, "docker") {
		pl.Warnings = append(pl.Warnings, "Docker starts now and at every boot. It edits the firewall for the ports containers publish.")
	}
	if pl.bridge != nil {
		pl.Notes = append(pl.Notes, "It runs as a job (Jobs page): you can close the page. The sync updates the SnapRAID array's parity and content files; nothing else on your disks changes.")
	} else {
		pl.Notes = append(pl.Notes, "It runs as a job (Jobs page): you can close the page. Nothing on your disks changes.")
	}
	pl.title = "Install " + strings.Join(names, ", ")
	pl.Pkr = "pkr system tools install " + strings.Join(pl.Install, ",")
	pl.Latest, pl.Tested = q.Latest, q.Tested
	if len(q.Latest) > 0 {
		pl.Pkr += " --latest"
	}
	if len(q.Tested) > 0 {
		pl.Pkr += " --tested"
	}
	review := strings.Join(pl.Commands, "\n")
	if pl.bridge != nil {
		review += "\n" + pl.bridge.Params["bridge"]
	}
	h := sha256.Sum256([]byte(review))
	pl.Revision = hex.EncodeToString(h[:8])
	return pl, nil
}

// downloads names what a plan's curl steps fetch.
func downloads(steps []jobs.Step) string {
	var out []string
	for _, s := range steps {
		if len(s.Cmd) > 0 && s.Cmd[0] == "curl" {
			if s.Cmd[len(s.Cmd)-2] == platform.DockerKeyFile {
				out = append(out, "Docker's signing key")
			} else {
				out = append(out, path.Base(s.Cmd[len(s.Cmd)-1]))
			}
		}
	}
	return strings.Join(out, ", ")
}

func label(c []string) string {
	if len(c) > 3 && c[0] == "env" {
		c = c[2:] // env DEBIAN_FRONTEND=noninteractive apt-get …
	}
	switch {
	case c[0] == "apt-get" && len(c) == 2:
		return "refresh the package lists"
	case c[0] == "curl":
		return "download " + c[len(c)-2][strings.LastIndex(c[len(c)-2], "/")+1:]
	case c[0] == "modprobe":
		return "load the module"
	case c[0] == "depmod":
		return "index the kernel's modules"
	case len(c) > 3 && c[1] == "reinstall":
		return "reinstall " + strings.Join(c[3:], " ")
	case c[0] == "systemctl" && len(c) > 2 && c[1] == "try-restart":
		return "restart " + c[2] + " (if it runs)"
	case c[0] == "systemctl" && c[1] == "disable":
		return "turn the " + c[2] + " service off"
	case c[0] == "systemctl":
		return "start it"
	case len(c) > 2 && c[1] == "config-manager":
		return "add its repository"
	default:
		return "install " + strings.Join(c[3:], " ")
	}
}

// Apply queues the reviewed install as a job.
func (m *Manager) Apply(ctx context.Context, q Request, user string) (*jobs.Job, error) {
	pl, err := m.Plan(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision != pl.Revision {
		return nil, ErrStale
	}
	if j := m.active(); j != nil {
		return nil, inputErr("an install is already %s (job %d)", j.State, j.ID)
	}
	// "system packages": never at the same time as a system update (one
	// dnf transaction at a time)
	return m.Jobs.SubmitDiskJob(ctx, jobs.DiskJob{Task: "install-tools", Title: pl.title, Disks: []string{"system packages"}, Bridge: pl.bridge, Steps: pl.steps}, user)
}

// fedoraBehind counts the updates a Fedora system has waiting (dnf's
// cached metadata: nothing is downloaded); 0 elsewhere, or when dnf
// can't say. Storage tools warns before installing on a system that
// isn't up to date (found on a fresh Fedora 45: a kernel the tools
// pulled in got no initramfs).
func (m *Manager) fedoraBehind(ctx context.Context) int {
	if !m.Platform.Fedora() {
		return 0
	}
	out, err := m.Host.Run(ctx, "dnf", "-q", "check-update")
	var ee *sys.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.Code == 100) { // 100: updates are available
		return 0
	}
	n := 0
	for _, l := range strings.Split(string(out), "\n") {
		if f := strings.Fields(l); len(f) == 3 && strings.Contains(f[0], ".") {
			n++
		}
	}
	return n
}
