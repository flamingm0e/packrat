package tools

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

var el10 = platform.Info{Family: platform.FamilyEL, VersionID: "10.3", Supported: true}

func rig(t *testing.T) (*Manager, *sys.Fake) {
	t.Helper()
	f := &sys.Fake{Dir: "testdata", Commands: map[string]string{
		"zpool --version": "zpool-version.txt", "mdadm --version": "mdadm-version.txt",
	}, Files: map[string]string{"/proc/sys/kernel/osrelease": "osrelease.txt"},
		Missing:  map[string]bool{"snapraid": true, "mergerfs": true, "smartctl": true, "docker": true},
		ModTimes: map[string]time.Time{"/usr/bin/firewall-cmd": {}}} // EL10 has firewalld (installed, maybe off)
	st, err := jobs.OpenStore(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	m := &Manager{Host: f, Platform: el10, Jobs: &jobs.Runner{Host: f, Store: st, Config: &config.Store{Dir: t.TempDir()}}}
	return m, f
}

func TestList(t *testing.T) {
	m, _ := rig(t)
	v := m.List(context.Background())
	got := map[string]Tool{}
	for _, x := range v.Tools {
		got[x.Key] = x
	}
	if !got["zfs"].Installed || got["zfs"].Version != "zfs-2.2.12-1" || !got["mdadm"].Installed || got["docker"].Installed || got["smart"].Installed {
		t.Errorf("tools = %+v", v.Tools)
	}
	if !got["snapraid"].CanInstall || len(got["snapraid"].Manual) != 0 || !got["docker"].CanInstall {
		t.Errorf("snapraid = %+v, docker = %+v", got["snapraid"], got["docker"])
	}
}

func TestPlanAndApply(t *testing.T) {
	m, _ := rig(t)
	ctx := context.Background()
	pl, err := m.Plan(ctx, Request{Install: []string{"docker", "smart", "mergerfs", "snapraid"}})
	if err != nil {
		t.Fatal(err)
	}
	want := "dnf install -y " + platform.SnapRAIDRPM + "\ndnf install -y fuse3\ndnf install -y " + platform.MergerfsRPM + "\ndnf install -y smartmontools\ndnf install -y iptables-nft\nsystemctl try-restart firewalld\ndnf config-manager --add-repo " + platform.DockerRepo +
		"\ndnf install -y docker-ce docker-ce-cli containerd.io docker-compose-plugin\nsystemctl enable --now docker"
	if got := strings.Join(pl.Commands, "\n"); got != want {
		t.Errorf("commands:\n%s", got)
	}
	if pl.Pkr != "pkr system tools install snapraid,mergerfs,smart,docker" {
		t.Errorf("pkr = %s", pl.Pkr)
	}
	for _, bad := range [][]string{{"zfs"}, {"nginx"}, {}} {
		if _, err := m.Plan(ctx, Request{Install: bad}); !errors.Is(err, ErrInput) {
			t.Errorf("%v: %v", bad, err)
		}
	}
	if _, err := m.Apply(ctx, Request{Install: []string{"smart"}, Revision: "stale"}, "admin"); !errors.Is(err, ErrStale) {
		t.Errorf("stale = %v", err)
	}
	pl, _ = m.Plan(ctx, Request{Install: []string{"smart"}})
	j, err := m.Apply(ctx, Request{Install: []string{"smart"}, Revision: pl.Revision}, "admin")
	if err != nil || j.Kind != "disk" || j.Task != "install-tools" || len(j.Disks) != 1 || j.Disks[0] != "system packages" {
		t.Fatalf("job = %+v %v", j, err)
	}
	if v := m.List(ctx); v.Job != j.ID {
		t.Errorf("the view shows job %d", v.Job)
	}
	if _, err := m.Apply(ctx, Request{Install: []string{"smart"}, Revision: pl.Revision}, "admin"); err == nil {
		t.Error("a second install while one is queued")
	}
}

// Every step platform gives is allowed as a job unit, and nothing else
// like it is: the pinned URLs in sys and platform agree.
func TestStepsAreAllowed(t *testing.T) {
	for _, k := range []string{"zfs", "mdadm", "smart", "mergerfs", "docker"} {
		for _, c := range el10.ToolSteps(k, "6.12.0-264.22.1.el10_3.x86_64") {
			args := append([]string{"systemd-run"}, sys.JobUnitArgs(sys.JobUnit(1, "diska"), "Packrat job 1: x", c)...)
			if err := sys.AllowedWrite(args[0], args[1:]); err != nil {
				t.Errorf("%s: %v: %v", k, c, err)
			}
		}
	}
	for _, c := range [][]string{
		{"dnf", "install", "-y", "nginx"}, {"dnf", "install", "-y", "https://evil.example/zfs.rpm"},
		{"dnf", "config-manager", "--add-repo", "https://evil.example/x.repo"}, {"dnf", "remove", "-y", "zfs"},
		{"modprobe", "-r", "zfs"}, {"dnf", "install", "-y", "kernel-devel-../../x"}, {"dnf", "install", "-y", "kernel-modules-../../x"}, {"modprobe", "-r", "btrfs"},
	} {
		args := append([]string{"systemd-run"}, sys.JobUnitArgs(sys.JobUnit(1, "diska"), "Packrat job 1: x", c)...)
		if sys.AllowedWrite(args[0], args[1:]) == nil {
			t.Errorf("%v allowed", c)
		}
	}
}

// #127: every tool's check (its command with --version) is allowed, or
// an installed tool reads as missing.
func TestCatalogProbesAllowed(t *testing.T) {
	for _, c := range catalog {
		if err := sys.Allowed(c.probe[0], c.probe[1:]); err != nil {
			t.Errorf("%s: %v is refused (%v), so it would always show as missing", c.key, c.probe, err)
		}
	}
	if err := sys.Allowed("iptables", []string{"--version"}); err != nil {
		t.Errorf("iptables --version (Docker's check) refused: %v", err)
	}
}

// #135: btrfs-progs without the running kernel's Btrfs module counts as
// missing, and installing it adds that kernel's kernel-modules.
func TestBtrfsNeedsItsModule(t *testing.T) {
	m, f := rig(t)
	f.Commands["btrfs --version"] = "osrelease.txt" // any output: btrfs-progs is installed
	f.ModTimes = map[string]time.Time{"/lib/modules/6.12.0-264.22.1.el10_3.x86_64/kernel/fs/btrfs": time.Unix(1, 0)}
	var bt Tool
	for _, x := range m.List(context.Background()).Tools {
		if x.Key == "btrfs" {
			bt = x
		}
	}
	if bt.Installed || !strings.Contains(bt.Missing, "kernel-modules-6.12.0-264.22.1.el10_3.x86_64") || !bt.CanInstall {
		t.Errorf("btrfs without its module: %+v", bt)
	}
	steps := el10.ToolSteps("btrfs", "6.12.0-264.22.1.el10_3.x86_64")
	var tail []string
	for _, s := range steps[len(steps)-3:] {
		tail = append(tail, strings.Join(s, " "))
	}
	if got := strings.Join(tail, " / "); got != "dnf install -y kernel-modules-6.12.0-264.22.1.el10_3.x86_64 / depmod -a 6.12.0-264.22.1.el10_3.x86_64 / modprobe btrfs" {
		t.Errorf("steps end with %q", got)
	}
	// the module file there: installed
	f.Globs = map[string][]string{"/lib/modules/6.12.0-264.22.1.el10_3.x86_64/kernel/fs/btrfs/btrfs.ko*": {"btrfs.ko.xz"}}
	for _, x := range m.List(context.Background()).Tools {
		if x.Key == "btrfs" && !x.Installed {
			t.Errorf("btrfs with its module: %+v", x)
		}
	}
}

// #135, as on the owner's NAS: kernel-modules installed, modprobe still
// "Module btrfs not found". Either the file is gone (a reinstall puts it
// back) or modules.dep doesn't list it (depmod indexes it).
func TestBtrfsModuleRepairs(t *testing.T) {
	k := "6.12.0-264.22.1.el10_3.x86_64"
	dir := "/lib/modules/" + k
	plan := func(m *Manager) string {
		pl, err := m.Plan(context.Background(), Request{Install: []string{"btrfs"}})
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(pl.Commands, "\n")
	}
	// the file gone, the package installed: reinstall
	m, f := rig(t)
	f.Commands["btrfs --version"] = "osrelease.txt"
	f.Commands["rpm -qa --qf %{NAME}|%{ARCH}|%{EVR}\\n"] = "rpm-kernel-modules.txt"
	f.Commands["rpm -ql kernel-modules-"+k] = "rpm-ql-alma.txt"
	f.ModTimes = map[string]time.Time{dir + "/kernel/fs/btrfs": time.Unix(1, 0)}
	if got := plan(m); !strings.Contains(got, "dnf reinstall -y kernel-modules-"+k) || strings.Contains(got, "dnf install -y kernel-modules-") {
		t.Errorf("file gone:\n%s", got)
	}
	// the file there, modules.dep without it: index, then load
	m, f = rig(t)
	f.Commands["btrfs --version"] = "osrelease.txt"
	f.Globs = map[string][]string{dir + "/kernel/fs/btrfs/btrfs.ko*": {dir + "/kernel/fs/btrfs/btrfs.ko.xz"}}
	f.Files[dir+"/modules.dep"] = "modules-dep-no-btrfs.txt"
	var bt Tool
	for _, x := range m.List(context.Background()).Tools {
		if x.Key == "btrfs" {
			bt = x
		}
	}
	if bt.Installed || !strings.Contains(bt.Missing, "module index") {
		t.Errorf("unindexed: %+v", bt)
	}
	if got := plan(m); !strings.Contains(got, "depmod -a "+k+"\nmodprobe btrfs") {
		t.Errorf("unindexed:\n%s", got)
	}
}

// #135 on the owner's Rocky test host: the kernel/fs/btrfs folder exists
// (kernel-modules-core ships it empty), but Rocky builds no Btrfs module.
// That's "no Btrfs here", not something to install.
func TestBtrfsOnRocky(t *testing.T) {
	k := "6.12.0-264.22.1.el10_3.x86_64"
	folder := map[string]time.Time{"/lib/modules/" + k + "/kernel/fs/btrfs": time.Unix(1, 0)}
	check := func(f *sys.Fake, why string) {
		if state, _ := sys.BtrfsModule(f); state != sys.BtrfsModuleAbsent {
			t.Errorf("%s: %q, want absent", why, state)
		}
	}
	// kernel-modules installed, without Btrfs in it
	_, f := rig(t)
	f.ModTimes = folder
	f.Commands["rpm -qa --qf %{NAME}|%{ARCH}|%{EVR}\\n"] = "rpm-kernel-modules.txt"
	f.Commands["rpm -ql kernel-modules-"+k] = "rpm-ql-rocky.txt"
	check(f, "installed, no btrfs.ko listed")
	// kernel-modules not installed, on Rocky
	_, f = rig(t)
	f.ModTimes = folder
	f.Files["/etc/os-release"] = "os-release-rocky"
	check(f, "not installed, Rocky")
	// and Storage tools doesn't offer a Btrfs install that can't work
	m, f := rig(t)
	f.ModTimes = folder
	f.Files["/etc/os-release"] = "os-release-rocky"
	f.Commands["btrfs --version"] = "osrelease.txt"
	for _, x := range m.List(context.Background()).Tools {
		if x.Key == "btrfs" && (!x.Installed || x.Missing != "" || x.Unavailable == "" || x.CanInstall) {
			t.Errorf("Rocky: %+v", x)
		}
	}
	// a fresh Rocky, without btrfs-progs (Phase 12: install all tried it,
	// then failed at modprobe): not available, not missing, and refused
	m, f = rig(t)
	f.ModTimes = folder
	f.Files["/etc/os-release"] = "os-release-rocky"
	f.Missing["btrfs"] = true
	for _, x := range m.List(context.Background()).Tools {
		if x.Key == "btrfs" && (x.Installed || x.Unavailable == "" || x.CanInstall) {
			t.Errorf("fresh Rocky: %+v", x)
		}
	}
	if _, err := m.Plan(context.Background(), Request{Install: []string{"btrfs"}}); err == nil || !strings.Contains(err.Error(), "no Btrfs module") {
		t.Errorf("fresh Rocky: plan = %v, want refused", err)
	}
}

// #136: with Secure Boot rejecting the DKMS-signed module, the ZFS row
// says so, and enrolling queues DKMS's key with the one-time password on
// mokutil's stdin only; the hash file is emptied after.
func TestZFSKeyEnroll(t *testing.T) {
	m, f := rig(t)
	f.Files["/sys/kernel/security/lockdown"] = "lockdown.txt"
	f.Commands["mokutil --test-key /var/lib/dkms/mok.pub"] = "mok-not-enrolled.txt"
	f.Commands["mokutil --generate-hash"] = "mok-hash.txt"
	f.Commands["mokutil --import /var/lib/dkms/mok.pub --hash-file /run/packrat/mok.hash"] = ""
	f.ModTimes = map[string]time.Time{"/var/lib/dkms/mok.pub": time.Unix(1, 0)}
	var zfs Tool
	for _, x := range m.List(context.Background()).Tools {
		if x.Key == "zfs" {
			zfs = x
		}
	}
	if zfs.SecureBoot != "unenrolled" || !strings.Contains(zfs.Missing, "Secure Boot") {
		t.Fatalf("zfs row: %+v", zfs)
	}
	pl, err := m.PlanZFSKey(context.Background())
	if err != nil || len(pl.Console) == 0 {
		t.Fatalf("plan: %v %+v", err, pl)
	}
	if _, err := m.ApplyZFSKey(context.Background(), KeyRequest{Password: "short", Revision: pl.Revision}); err == nil {
		t.Error("a 5-character password was accepted")
	}
	res, err := m.ApplyZFSKey(context.Background(), KeyRequest{Password: "Mok-pass-123", Revision: pl.Revision})
	if err != nil || !res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	if f.Stdin["mokutil --generate-hash"] != "Mok-pass-123\nMok-pass-123\n" {
		t.Errorf("stdin: %q", f.Stdin["mokutil --generate-hash"])
	}
	for _, c := range f.Calls {
		if strings.Contains(c, "Mok-pass-123") {
			t.Errorf("the password on a command line: %q", c)
		}
	}
	if got, ok := f.Written["/run/packrat/mok.hash"]; !ok || got != "" {
		t.Errorf("the hash stayed behind: %q", got)
	}
}

// #138: with Secure Boot on, installing ZFS doesn't try to load the module
// (the kernel refuses it until its key is enrolled, which failed the job
// and left every tool after ZFS uninstalled), and the plan says why.
func TestZFSInstallUnderSecureBoot(t *testing.T) {
	m, f := rig(t)
	f.Missing = map[string]bool{"zpool": true, "docker": true}
	f.Files["/sys/kernel/security/lockdown"] = "lockdown.txt"
	if v := m.List(context.Background()); !v.SecureBoot {
		t.Error("Secure Boot not seen")
	}
	pl, err := m.Plan(context.Background(), Request{Install: []string{"zfs", "docker"}})
	if err != nil {
		t.Fatal(err)
	}
	cmds := strings.Join(pl.Commands, "\n")
	if strings.Contains(cmds, "modprobe zfs") || !strings.Contains(cmds, "dnf install -y zfs") || !strings.Contains(cmds, "docker-ce") {
		t.Errorf("commands:\n%s", cmds)
	}
	if !strings.Contains(strings.Join(pl.Warnings, " "), "Secure Boot is on") {
		t.Errorf("warnings: %v", pl.Warnings)
	}
	// without Secure Boot, the module is loaded as before
	delete(f.Files, "/sys/kernel/security/lockdown")
	pl, _ = m.Plan(context.Background(), Request{Install: []string{"zfs"}})
	if !strings.Contains(strings.Join(pl.Commands, "\n"), "modprobe zfs") {
		t.Errorf("no Secure Boot: %v", pl.Commands)
	}
}

// keyHost pauses the first mokutil --import until released, then makes
// the key's state "pending" (as mokutil does).
type keyHost struct {
	*sys.Fake
	once    sync.Once
	paused  chan struct{}
	release chan struct{}
}

func (h *keyHost) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if name == "mokutil" && len(args) > 0 && args[0] == "--import" {
		h.once.Do(func() {
			close(h.paused)
			<-h.release
		})
		out, err := h.Fake.Run(ctx, name, args...)
		h.Fake.Commands["mokutil --test-key /var/lib/dkms/mok.pub"] = "mok-pending.txt"
		return out, err
	}
	return h.Fake.Run(ctx, name, args...)
}

// #141: a second enrollment while the first runs waits for it, then finds
// the key queued: it never touches the hash file the first one reads.
func TestZFSKeyEnrollOneAtATime(t *testing.T) {
	m, f := rig(t)
	f.Files["/sys/kernel/security/lockdown"] = "lockdown.txt"
	f.Commands["mokutil --test-key /var/lib/dkms/mok.pub"] = "mok-not-enrolled.txt"
	f.Commands["mokutil --generate-hash"] = "mok-hash.txt"
	f.Commands["mokutil --import /var/lib/dkms/mok.pub --hash-file /run/packrat/mok.hash"] = ""
	f.ModTimes = map[string]time.Time{"/var/lib/dkms/mok.pub": time.Unix(1, 0)}
	h := &keyHost{Fake: f, paused: make(chan struct{}), release: make(chan struct{})}
	m.Host = h
	pl, err := m.PlanZFSKey(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	first := make(chan error, 1)
	go func() {
		_, err := m.ApplyZFSKey(context.Background(), KeyRequest{Password: "First-pass-1", Revision: pl.Revision})
		first <- err
	}()
	<-h.paused
	second := make(chan error, 1)
	go func() {
		_, err := m.ApplyZFSKey(context.Background(), KeyRequest{Password: "Second-pass-2", Revision: pl.Revision})
		second <- err
	}()
	select {
	case err := <-second:
		t.Fatalf("the second enrollment ran beside the first: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if got := f.Written["/run/packrat/mok.hash"]; got == "" {
		t.Error("the first enrollment's hash was emptied before its import")
	}
	close(h.release)
	if err := <-first; err != nil {
		t.Fatalf("first: %v", err)
	}
	if err := <-second; err == nil {
		t.Error("the second enrollment went ahead after the key was queued")
	}
}

// Phase 12, on Rocky: the cloud image's kernel has only
// kernel-modules-core; installing Docker (iptables-nft) added
// kernel-modules and kernel-modules-extra for the newest kernel alone, so
// when the kernel guard booted the older one, Docker couldn't start (no
// xt_MASQUERADE). Docker counts as incomplete then, and installing it adds
// every kernel's.
func TestDockerNeedsEveryKernelsModules(t *testing.T) {
	m, f := rig(t)
	delete(f.Missing, "docker")
	f.Commands["docker --version"] = "osrelease.txt" // any output: installed
	f.Commands["iptables --version"] = "osrelease.txt"
	f.Commands["rpm -qa --qf %{NAME}|%{ARCH}|%{EVR}\\n"] = "rpm-kernels-old-no-modules.txt"
	var dk Tool
	for _, x := range m.List(context.Background()).Tools {
		if x.Key == "docker" {
			dk = x
		}
	}
	if dk.Installed || !strings.Contains(dk.Missing, "kernel-modules-6.12.0-264.16.1.el10_3.x86_64, kernel-modules-extra-6.12.0-264.16.1.el10_3.x86_64 isn't") || !dk.CanInstall {
		t.Fatalf("docker: %+v", dk)
	}
	pl, err := m.Plan(context.Background(), Request{Install: []string{"docker"}})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(pl.Commands, "\n")
	if !strings.Contains(all, "dnf install -y iptables-nft\ndnf install -y kernel-modules-6.12.0-264.16.1.el10_3.x86_64\ndnf install -y kernel-modules-extra-6.12.0-264.16.1.el10_3.x86_64\n") || strings.Contains(all, "6.12.0-264.25.1") {
		t.Errorf("commands:\n%s", all)
	}
	// every kernel has its modules (none has -extra, as on a system where
	// Docker runs without it): Docker is installed
	f.Commands["rpm -qa --qf %{NAME}|%{ARCH}|%{EVR}\\n"] = "rpm-kernel-modules.txt"
	for _, x := range m.List(context.Background()).Tools {
		if x.Key == "docker" && (!x.Installed || x.Missing != "") {
			t.Errorf("docker with every kernel's modules: %+v", x)
		}
	}
}

// Borg is only for those who choose it: a system without it isn't missing
// a tool.
func TestBorgOptional(t *testing.T) {
	m := &Manager{Host: &sys.Fake{}}
	for _, x := range m.List(context.Background()).Tools {
		if x.Optional != (x.Key == "borg") {
			t.Errorf("%s: optional %v", x.Key, x.Optional)
		}
	}
}
