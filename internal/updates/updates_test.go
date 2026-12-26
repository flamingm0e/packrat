package updates

import (
	"context"
	"errors"
	"packrat/internal/jobs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/kernelguard"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

type memKV map[string]string

func (m memKV) Value(k string) (string, error) { return m[k], nil }
func (m memKV) SetValue(k, v string) error     { m[k] = v; return nil }

var el10 = platform.Info{ID: "almalinux", VersionID: "10.3", PrettyName: "AlmaLinux 10.3", Family: platform.FamilyEL, Supported: true}

func rig(t *testing.T) (*Manager, *sys.Fake) {
	t.Helper()
	f := &sys.Fake{Dir: "testdata", Commands: map[string]string{
		"dnf -q check-update":                "check-update.txt",
		"dnf -q check-update --refresh":      "check-update.txt",
		"dnf -q updateinfo list --updates":   "updateinfo.txt",
		"rpm -qa --qf " + sys.RPMQueryFormat: "rpm.txt",
		"dnf history list":                   "history.txt",
		"dnf needs-restarting -r":            "needs-restarting-no.txt",
		"findmnt -n -o FSTYPE /":             "empty",
	}, Files: map[string]string{}, Exit: map[string]int{"dnf -q check-update": 100, "dnf -q check-update --refresh": 100}}
	m := &Manager{Host: f, Config: &config.Store{Dir: t.TempDir()}, KV: memKV{}, Platform: el10,
		Now: func() time.Time { return time.Date(2026, 12, 5, 14, 2, 0, 0, time.Local) }}
	return m, f
}

func TestParseCheck(t *testing.T) {
	m, _ := rig(t)
	c, err := m.Check(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range c.Packages {
		names = append(names, p.Group+":"+p.Name)
	}
	want := []string{"kernel:kernel", "kernel:kernel-core", "security:glibc", "security:openssl", "security:samba",
		"other:docker-ce", "other:epel-release", "other:python3-some-very-long-package-name-for-wrapping"}
	if !slices.Equal(names, want) {
		t.Errorf("packages = %q", names)
	}
	if c.Security != 5 || c.Advisories != 4 || c.Kernel != "6.12.0-264.30.1.el10_3" {
		t.Errorf("security %d, advisories %d, kernel %q", c.Security, c.Advisories, c.Kernel)
	}
	k := c.Packages[0]
	if k.From != "6.12.0-264.22.1.el10_3" || k.To != "6.12.0-264.30.1.el10_3" || len(k.Advisories) != 1 || k.Advisories[0].Severity != "Important" {
		t.Errorf("kernel = %+v", k)
	}
	o := c.Packages[3]
	if o.Name != "openssl" || o.From != "1:3.5.9-1.el10_3.alma.1" || o.Repo != "baseos" {
		t.Errorf("openssl = %+v", o)
	}
	if c.Packages[4].Note == "" || !strings.Contains(c.Packages[4].Note, "SMB") {
		t.Errorf("samba note = %q", c.Packages[4].Note)
	}
	if last := m.Last(); last == nil || last.Revision != c.Revision {
		t.Error("the check is kept")
	}
	// kept across a restart of packratd
	m2 := &Manager{KV: m.KV}
	if l := m2.Last(); l == nil || len(l.Packages) != 8 {
		t.Error("the check is kept in the database")
	}
}

func TestCheckNothingAndErrors(t *testing.T) {
	m, f := rig(t)
	f.Commands["dnf -q check-update --refresh"] = "empty"
	delete(f.Exit, "dnf -q check-update --refresh")
	f.Commands["dnf -q updateinfo list --updates"] = "empty"
	c, err := m.Check(context.Background(), true)
	if err != nil || len(c.Packages) != 0 {
		t.Fatalf("up to date = %+v, %v", c, err)
	}
	if _, err := m.Plan(context.Background(), Request{What: "system"}); err == nil {
		t.Error("a plan with nothing to install")
	}
	m.Platform = platform.Info{Family: platform.FamilyUnknown, PrettyName: "Arch Linux"}
	if _, err := m.Check(context.Background(), true); !errors.Is(err, ErrInput) {
		t.Errorf("an unknown system = %v", err)
	}
}

func TestSplitNEVRAAndVersions(t *testing.T) {
	for in, want := range map[string]string{
		"openssl-1:3.5.9-3.el10_3.alma.1.x86_64":    "openssl.x86_64",
		"kernel-core-6.12.0-264.30.1.el10_3.x86_64": "kernel-core.x86_64",
		"epel-release-10-9.el10_3.noarch":           "epel-release.noarch",
	} {
		n, a, ok := splitNEVRA(in)
		if !ok || n+"."+a != want {
			t.Errorf("%s = %s.%s", in, n, a)
		}
	}
	if !newerEVR("6.12.0-264.30.1.el10_3", "6.12.0-264.22.1.el10_3") || !newerEVR("1:1.0", "2.0") || newerEVR("3.2.2-16", "3.2.2-19") {
		t.Error("version order")
	}
	if short("1:3.5.9-3.el10_3.alma.1") != "3.5.9-3" {
		t.Error(short("1:3.5.9-3.el10_3.alma.1"))
	}
	if parseHistory(readFixture(t, "history.txt")) != 13 {
		t.Error("history")
	}
}

func readFixture(t *testing.T, name string) string {
	f := &sys.Fake{Dir: "testdata", Files: map[string]string{"/x": name}}
	b, err := f.ReadFile("/x")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRestartNeeded(t *testing.T) {
	m, f := rig(t)
	ctx := context.Background()
	f.Commands["dnf needs-restarting -r"] = "needs-restarting-kernel.txt"
	f.Exit["dnf needs-restarting -r"] = 1
	// the guard kept the running kernel as the default (the new one waits)
	f.Files["/proc/sys/kernel/osrelease"] = "osrelease-fedora-old.txt"
	f.Commands["grubby --default-kernel"] = "grubby-default-fedora-old.txt"
	f.Globs = map[string][]string{"/boot/vmlinuz-*": {"/boot/vmlinuz-7.2.11-300.fc45.x86_64"}}
	f.ModTimes = map[string]time.Time{"/boot/initramfs-7.2.11-300.fc45.x86_64.img": {}}
	m.Guard = &kernelguard.Guard{Host: f, Platform: m.Platform, KV: memKV{}, ZFSInUse: func(context.Context) bool { return false },
		Managing: func() bool { return true }, Now: m.Now}
	if need, why := m.Restart(ctx); need {
		t.Errorf("a new kernel alone is the guard's call: %v %q", need, why)
	}
	m.restart = nil
	f.Commands["dnf needs-restarting -r"] = "needs-restarting-yes.txt"
	if need, why := m.Restart(ctx); !need || why != "glibc updated since the NAS started" {
		t.Errorf("glibc = %v %q", need, why)
	}
}

func TestPlan(t *testing.T) {
	m, _ := rig(t)
	ctx := context.Background()
	if _, err := m.Plan(ctx, Request{What: "system"}); err == nil {
		t.Error("planning without a job runner")
	}
}

func TestWindowAndSettings(t *testing.T) {
	m, _ := rig(t)
	// defaults: security updates on, Sundays 04:00–06:00
	from := time.Date(2026, 12, 5, 0, 0, 0, 0, time.Local) // a Saturday
	due := m.WindowDue(from, from.Add(9*24*time.Hour))
	if len(due) != 2 || due[0] != time.Date(2026, 12, 6, 4, 0, 0, 0, time.Local) {
		t.Errorf("due = %v", due)
	}
	if end, ok := m.WindowEnd(time.Date(2026, 12, 6, 5, 59, 0, 0, time.Local)); !ok || end.Hour() != 6 {
		t.Errorf("in the window = %v %v", end, ok)
	}
	if _, ok := m.WindowEnd(time.Date(2026, 12, 6, 6, 0, 0, 0, time.Local)); ok {
		t.Error("06:00 is past the window")
	}
	off, daily, win := false, "daily", "window"
	s, err := m.SaveSettings(SettingsChange{AutoSecurity: &off, Restart: &win, Window: &config.Window{Days: daily, Start: "23:30", End: "01:00"}})
	if err != nil || s.AutoSecurity || s.Describe != "Every day 23:30–01:00" {
		t.Fatalf("saved = %+v, %v", s, err)
	}
	if len(m.WindowDue(from, from.Add(48*time.Hour))) != 0 {
		t.Error("no window job when nothing is automatic and no restart waits")
	}
	m.SetRestartAsked(true)
	if len(m.WindowDue(from, from.Add(48*time.Hour))) != 2 || !m.RestartInWindow() {
		t.Error("a waiting restart uses the window")
	}
	if end, ok := m.WindowEnd(time.Date(2026, 12, 6, 0, 30, 0, 0, time.Local)); !ok || end.Day() != 6 || end.Hour() != 1 {
		t.Errorf("a window past midnight = %v %v", end, ok)
	}
	bad := "nightly"
	if _, err := m.SaveSettings(SettingsChange{Channel: &bad}); !errors.Is(err, ErrInput) {
		t.Errorf("bad channel = %v", err)
	}
	feed := "http://gitea.lan/api/v1/repos/me/packrat/releases"
	if _, err := m.SaveSettings(SettingsChange{Feed: &feed}); err == nil {
		t.Error("a plain-HTTP feed was accepted")
	}
}

func TestUpgradeCommandsAreAllowed(t *testing.T) {
	for _, sec := range []bool{false, true} {
		c := el10.UpgradeCmd(sec)
		if !slices.Equal(c, sys.UpgradeCmd(sec)) || slices.Contains(c, "--refresh") {
			t.Errorf("security=%v: platform %v, allowlist %v", sec, c, sys.UpgradeCmd(sec))
		}
		args := append([]string{"systemd-run"}, sys.JobUnitArgs(sys.JobUnit(1, "upgrade"), "Packrat job 1: upgrade · system", c)...)
		if err := sys.AllowedWrite(args[0], args[1:]); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	if !slices.Equal(el10.RefreshCmd(), sys.DnfRefreshCmd) || sys.AllowedWrite("systemd-run", sys.JobUnitArgs(sys.JobUnit(1, "refresh"), "Packrat job 1: refresh · system", el10.RefreshCmd())) != nil {
		t.Errorf("refresh %v isn't allowed", el10.RefreshCmd())
	}
}

// On AlmaLinux too, the job asks dnf again once the metadata is
// downloaded (dnf upgrade no longer refreshes it): a version published
// after the review stops the update (#172).
func TestStillReviewedEL(t *testing.T) {
	m, f := rig(t)
	setupJobs(t, m)
	ctx := context.Background()
	pl, err := m.Plan(ctx, Request{What: "system"})
	if err != nil {
		t.Fatal(err)
	}
	f.Calls = nil
	if err := m.StillReviewed(ctx, "system", pl.Revision); err != nil {
		t.Errorf("unchanged: %v", err)
	}
	if slices.Contains(f.Calls, "dnf -q check-update --refresh") || !slices.Contains(f.Calls, "dnf -q check-update") {
		t.Errorf("the recheck downloads again, or doesn't ask: %q", f.Calls)
	}
	f.Commands["dnf -q check-update"] = "check-update-newer.txt"
	if err := m.StillReviewed(ctx, "system", pl.Revision); err == nil || !strings.Contains(err.Error(), "openssl is now 1:3.5.9-4.el10_3.alma.1 (reviewed 1:3.5.9-3.el10_3.alma.1)") {
		t.Errorf("newer: %v", err)
	}
}

// #109: the revision covers the scope and the packages it selects.
func TestPlanRevisionCoversTheScope(t *testing.T) {
	m, _ := rig(t)
	setupJobs(t, m)
	ctx := context.Background()
	if _, err := m.Check(ctx, true); err != nil {
		t.Fatal(err)
	}
	all, err := m.Plan(ctx, Request{What: "system"})
	if err != nil {
		t.Fatal(err)
	}
	sec, err := m.Plan(ctx, Request{What: "security"})
	if err != nil {
		t.Fatal(err)
	}
	if all.Revision == sec.Revision {
		t.Error("system and security plans share a revision")
	}
	if again, _ := m.Plan(ctx, Request{What: "system"}); again.Revision != all.Revision {
		t.Error("the same review gives a different revision")
	}
	// applying the security scope with the system plan's revision is refused
	if _, err := m.Apply(ctx, Request{What: "security", Revision: all.Revision}, "admin"); !errors.Is(err, ErrStale) {
		t.Errorf("security with the system revision = %v", err)
	}
}

func setupJobs(t *testing.T, m *Manager) *jobs.Runner {
	t.Helper()
	st, err := jobs.OpenStore(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r := &jobs.Runner{Host: m.Host.(*sys.Fake), Store: st, Config: m.Config, Updates: m, Now: m.Now}
	m.Jobs = r
	return r
}

// A kernel-only update on a system without ZFS pools: the guard, which
// now checks booting without ZFS, sees the new kernel as the boot default
// and the restart is needed (it said none, so a restart in the window was
// skipped). Without a guard that can decide, dnf's own kernel reason
// counts (#178).
func TestRestartAfterKernelOnlyUpdateWithoutZFS(t *testing.T) {
	m, f := rig(t)
	f.Commands["dnf needs-restarting -r"] = "needs-restarting-kernel.txt"
	f.Exit["dnf needs-restarting -r"] = 1
	f.Files["/proc/sys/kernel/osrelease"] = "osrelease-fedora-old.txt"
	f.Commands["grubby --default-kernel"] = "grubby-default-fedora-new.txt"
	f.Globs = map[string][]string{"/boot/vmlinuz-*": {"/boot/vmlinuz-7.2.11-300.fc45.x86_64", "/boot/vmlinuz-7.3.8-300.fc45.x86_64"}}
	f.ModTimes = map[string]time.Time{"/boot/initramfs-7.2.11-300.fc45.x86_64.img": {}, "/boot/initramfs-7.3.8-300.fc45.x86_64.img": {}}
	m.Guard = &kernelguard.Guard{Host: f, Platform: m.Platform, KV: memKV{}, ZFSInUse: func(context.Context) bool { return false },
		Managing: func() bool { return true }, Now: m.Now}
	need, why := m.Restart(context.Background())
	if !need || !strings.Contains(why, "kernel 7.3.8") {
		t.Errorf("guarded: %v %q", need, why)
	}
	// no guard to decide: dnf's kernel reason counts
	m2, f2 := rig(t)
	f2.Commands["dnf needs-restarting -r"] = "needs-restarting-kernel.txt"
	f2.Exit["dnf needs-restarting -r"] = 1
	if need, why := m2.Restart(context.Background()); !need || !strings.Contains(why, "kernel") {
		t.Errorf("unguarded: %v %q", need, why)
	}
}

// The About line asks rpm for the OpenZFS packages only, not rpm -qa: the
// System page reads it every 30 s (#181). rpm exits 1 when one of them
// isn't installed, and still prints the others.
func TestAboutQueriesOnlyZFSPackages(t *testing.T) {
	m, f := rig(t)
	k := "rpm " + strings.Join(sys.RPMZFSArgs, " ")
	f.Commands[k], f.Exit[k] = "rpm-zfs.txt", 1
	f.Calls = nil
	a := m.about(context.Background())
	if a.ZFSKind != "DKMS" || a.ZFS != "2.2.12-1" {
		t.Errorf("about = %+v", a)
	}
	for _, c := range f.Calls {
		if strings.HasPrefix(c, "rpm -qa") {
			t.Errorf("the view ran %s", c)
		}
	}
}
