package updates

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

var debian13 = platform.Info{ID: "debian", VersionID: "13", PrettyName: "Debian GNU/Linux 13 (trixie)", Family: platform.FamilyDebian, Codename: "trixie"}

// debianRig: the Debian dev VM with the debian-updates scenario
// (testdata: apt's real output there).
func debianRig(t *testing.T) (*Manager, *sys.Fake) {
	t.Helper()
	f := &sys.Fake{Dir: "testdata", Commands: map[string]string{
		"apt-get update": "empty",
		"apt-get " + strings.Join(sys.AptSimulateArgs, " "): "apt-sim-upgrade.txt",
		strings.Join(platform.AptSecuritySimulateCmd, " "):  "apt-sim-security.txt",
		"findmnt -n -o FSTYPE /":                            "empty",
	}, Files: map[string]string{
		"/etc/apt/sources.list.d/debian.sources": "debian.sources",
		AptHistoryLog:                            "apt-history.log",
	}, Globs: map[string][]string{"/etc/apt/sources.list.d/*.sources": {"/etc/apt/sources.list.d/debian.sources"}}}
	m := &Manager{Host: f, Config: &config.Store{Dir: t.TempDir()}, KV: memKV{}, Platform: debian13,
		Now: func() time.Time { return time.Date(2026, 12, 7, 16, 30, 0, 0, time.Local) }}
	return m, f
}

func TestAptCheck(t *testing.T) {
	m, f := debianRig(t)
	c, err := m.Check(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range c.Packages {
		names = append(names, p.Group+":"+p.Name)
	}
	want := []string{"kernel:linux-image-amd64", "security:libgssapi-krb5-2", "security:libk5crypto3", "security:libkrb5-3", "security:libkrb5support0", "other:docker-ce-cli"}
	if !slices.Equal(names, want) {
		t.Errorf("packages = %q", names)
	}
	if c.Security != 5 || c.Advisories != 0 || c.Kernel != "6.12.121-1" {
		t.Errorf("security %d, advisories %d, kernel %q", c.Security, c.Advisories, c.Kernel)
	}
	if k := c.Packages[0]; k.From != "6.12.117-1" || k.Repo != "Debian-Security:13/stable-security" || k.Arch != "amd64" {
		t.Errorf("kernel = %+v", k)
	}
	if d := c.Packages[5]; d.From != "5:29.10.0-1~debian.13~trixie" || d.To != "5:29.10.1-1~debian.13~trixie" || d.Security() || d.Note == "" {
		t.Errorf("docker-ce-cli = %+v", d)
	}
	if !slices.Contains(f.Calls, "apt-get update") {
		t.Errorf("refresh didn't update the lists: %v", f.Calls)
	}
}

// A one-line source that stops early is an error, not a crash (#151).
func TestSecurityEntriesMalformed(t *testing.T) {
	m, f := debianRig(t)
	f.Globs["/etc/apt/sources.list.d/*.sources"] = nil
	// sources-malformed.list: deb, deb [opts], deb [opts (unclosed), deb URI
	f.Files["/etc/apt/sources.list"] = "sources-malformed.list"
	if _, _, err := securityEntries(m.Host); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("err = %v", err)
	}
	if err := m.PrepareUpgrade(context.Background(), true); err == nil {
		t.Error("prepared anyway")
	}
	for i := 1; i <= 4; i++ {
		f.Files["/etc/apt/sources.list"] = fmt.Sprintf("sources-malformed-%d.list", i)
		if _, _, err := securityEntries(m.Host); err == nil {
			t.Errorf("sources-malformed-%d.list: no error", i)
		}
	}
	f.Files["/etc/apt/sources.list"] = "sources-comments.list"
	if got, _, err := securityEntries(m.Host); err != nil || !slices.Equal(got, []string{"deb http://deb.debian.org/debian-security trixie-security main"}) {
		t.Errorf("comments = %q %v", got, err)
	}
}

// The security count and review come from the security-only simulation,
// not the full one: here the ordinary archive offers a newer libfoo than
// the security archive, and the full simulation hides the security
// update (#150).
func TestAptSecurityFromItsOwnSimulation(t *testing.T) {
	m, f := debianRig(t)
	setupJobs(t, m)
	f.Commands["apt-get "+strings.Join(sys.AptSimulateArgs, " ")] = "apt-sim-newer-stable.txt"
	f.Commands[strings.Join(platform.AptSecuritySimulateCmd, " ")] = "apt-sim-older-security.txt"
	n, err := m.Pending(context.Background(), true)
	if err != nil || n != 1 {
		t.Fatalf("pending = %d %v", n, err)
	}
	if !slices.Contains(f.Calls, strings.Join(platform.AptSecuritySimulateCmd, " ")) {
		t.Errorf("no security-only simulation: %v", f.Calls)
	}
	pl, err := m.Plan(context.Background(), Request{What: "security"})
	if err != nil || len(pl.Packages) != 1 || pl.Packages[0].To != "2" {
		t.Fatalf("plan = %+v %v", pl, err)
	}
	if pl, _ := m.Plan(context.Background(), Request{What: "system"}); len(pl.Packages) != 1 || pl.Packages[0].To != "3" {
		t.Errorf("system = %+v", pl.Packages)
	}
}

// The security-only upgrade's sources are the system's own security
// entries: deb822 (the cloud image's mirror+file URIs) kept as deb822,
// and one-line kept as written.
func TestSecurityEntries(t *testing.T) {
	m, f := debianRig(t)
	want := "Types: deb\nURIs: mirror+file:///etc/apt/mirrors/debian-security.list\nSuites: trixie-security\nComponents: main contrib\nSigned-By: /usr/share/keyrings/debian-archive-keyring.gpg"
	if lines, stanzas, err := securityEntries(m.Host); err != nil || len(lines) != 0 || !slices.Equal(stanzas, []string{want}) {
		t.Errorf("deb822 = %q %q %v", lines, stanzas, err)
	}
	f.Files["/etc/apt/sources.list"] = "sources.list"
	f.Globs["/etc/apt/sources.list.d/*.sources"] = nil
	if got, _, _ := securityEntries(m.Host); len(got) != 1 || got[0] != "deb [signed-by=/usr/share/keyrings/debian-archive-keyring.gpg] http://security.debian.org/debian-security trixie-security main non-free-firmware" {
		t.Errorf("one-line = %q", got)
	}
	if got := deb822Security("Types: deb\nURIs: http://a http://b\nSuites: trixie trixie-security\nComponents: main\n\nTypes: deb\nEnabled: no\nURIs: http://c\nSuites: trixie-security\nComponents: main\n"); !slices.Equal(got, []string{"Types: deb\nURIs: http://a http://b\nSuites: trixie-security\nComponents: main"}) {
		t.Errorf("stanzas = %q", got)
	}
	// written before a security-only upgrade, refused in read-only mode
	f.Files["/etc/apt/sources.list.d/debian.sources"] = "debian.sources"
	f.Globs["/etc/apt/sources.list.d/*.sources"] = []string{"/etc/apt/sources.list.d/debian.sources"}
	if err := m.PrepareUpgrade(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.Written[platform.AptSecurityList], "\ndeb [signed-by=") || !strings.Contains(f.Written[platform.AptSecuritySources], "\n"+want+"\n") {
		t.Errorf("written = %q", f.Written)
	}
	if err := m.PrepareUpgrade(context.Background(), false); err != nil || len(f.Written) != 2 {
		t.Error("an upgrade of everything writes nothing")
	}
	f.Files = map[string]string{}
	if err := m.PrepareUpgrade(context.Background(), true); err == nil {
		t.Error("no security archive, and no error")
	}
}

// deb822 options survive: an inline Signed-By key (continuation lines,
// the "." blank line too), several keyrings, and options with no
// one-line spelling; only Types and Suites are narrowed (#173).
func TestSecurityEntriesKeepDeb822Options(t *testing.T) {
	inline := "Types: deb deb-src\nURIs: https://security.example/debian\nSuites: trixie trixie-security\nComponents: main\nArchitectures: amd64 arm64\nSigned-By:\n -----BEGIN PGP PUBLIC KEY BLOCK-----\n .\n mDMEZ0abcdef\n =XYZ1\n -----END PGP PUBLIC KEY BLOCK-----\nCheck-Valid-Until: no\nX-Repolib-Name: kept"
	multi := "Types: deb\nURIs: http://deb.example/debian-security\nSuites: trixie-security\nComponents: main\nSigned-By: /usr/share/keyrings/a.gpg /usr/share/keyrings/b.pgp"
	other := "Types: deb\nURIs: http://deb.example/debian\nSuites: trixie\nComponents: main\nSigned-By: /usr/share/keyrings/a.gpg"
	got := deb822Security("# a comment\n" + inline + "\n\n" + multi + "\n\n" + other + "\n")
	wantInline := strings.Replace(strings.Replace(inline, "Types: deb deb-src", "Types: deb", 1), "Suites: trixie trixie-security", "Suites: trixie-security", 1)
	if !slices.Equal(got, []string{wantInline, multi}) {
		t.Errorf("stanzas =\n%s", strings.Join(got, "\n----\n"))
	}
	if deb822Security("Types: deb-src\nURIs: http://a\nSuites: trixie-security\nComponents: main\n") != nil {
		t.Error("a source-only stanza was kept")
	}
}

func TestAptPlan(t *testing.T) {
	m, f := debianRig(t)
	setupJobs(t, m)
	if _, err := m.Check(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	pl, err := m.Plan(context.Background(), Request{What: "security"})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(pl.Commands, "\n")
	if len(pl.Packages) != 5 || !strings.Contains(all, "apt-get update\n"+strings.Join(sys.AptUpgradeCmd(true), " ")) || !strings.Contains(strings.Join(pl.Notes, " "), "security archive") {
		t.Errorf("plan = %d packages\n%s\n%v", len(pl.Packages), all, pl.Notes)
	}
	if !strings.Contains(strings.Join(pl.Warnings, " "), "Kernel 6.12.121-1") {
		t.Errorf("warnings = %v", pl.Warnings)
	}
	pl, _ = m.Plan(context.Background(), Request{What: "system"})
	if len(pl.Packages) != 6 || !strings.Contains(strings.Join(pl.Commands, "\n"), strings.Join(sys.AptUpgradeCmd(false), " ")) || strings.Contains(strings.Join(pl.Notes, " "), "dnf") {
		t.Errorf("system = %+v", pl)
	}
	delete(f.Files, "/etc/apt/sources.list.d/debian.sources")
	if _, err := m.Plan(context.Background(), Request{What: "security"}); !errors.Is(err, ErrInput) {
		t.Errorf("no security archive = %v", err)
	}
}

// The commands Packrat builds are the ones the allowlist takes.
func TestAptCommandsAllowed(t *testing.T) {
	for _, sec := range []bool{false, true} {
		if !slices.Equal(debian13.UpgradeCmd(sec), sys.AptUpgradeCmd(sec)) {
			t.Errorf("security=%v: platform %v, allowlist %v", sec, debian13.UpgradeCmd(sec), sys.AptUpgradeCmd(sec))
		}
		args := sys.JobUnitArgs(sys.JobUnit(1, "upgrade"), "Packrat job 1: upgrade · system", debian13.UpgradeCmd(sec))
		if err := sys.AllowedWrite("systemd-run", args); err != nil {
			t.Error(err)
		}
	}
	if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgs(sys.JobUnit(1, "refresh"), "Packrat job 1: refresh · system", debian13.RefreshCmd())); err != nil {
		t.Error(err)
	}
	for _, c := range [][]string{platform.AptSimulateCmd, platform.AptSecuritySimulateCmd, debian13.RefreshCmd(), {"dpkg-query", "-W", "-f=${Version}", "zfs-dkms"}} {
		if err := sys.Allowed(c[0], c[1:]); err != nil {
			t.Error(err)
		}
	}
	if platform.AptSecurityList != sys.AptSecurityList || platform.AptSecuritySources != sys.AptSecuritySources ||
		sys.AllowedFile(platform.AptSecurityList) != nil || sys.AllowedFile(platform.AptSecuritySources) != nil {
		t.Error("the security list's path differs, or it can't be written")
	}
	for _, c := range [][]string{{"apt-get", "dist-upgrade", "-y"}, {"apt-get", "-y", "upgrade"}, {"apt-get", "install", "-y", "nginx"}, {"apt-get", "remove", "-y", "zfs-dkms"}} {
		if sys.AllowedWrite("systemd-run", sys.JobUnitArgs(sys.JobUnit(1, "upgrade"), "Packrat job 1: upgrade · system", c)) == nil {
			t.Errorf("%v allowed", c)
		}
	}
}

func TestAptHistoryRestartUnattended(t *testing.T) {
	m, f := debianRig(t)
	if n, last := aptHistory(m.Host); n != 3 || last != "2026-12-07 16:27:10" {
		t.Errorf("history = %d %q", n, last)
	}
	if got := m.HistoryNote(context.Background(), 3); got != " (apt's history: 2026-12-07 16:27:10, in /var/log/apt/history.log)" {
		t.Errorf("note = %q", got)
	}
	f.Files["/proc/sys/kernel/osrelease"] = "osrelease-debian-old.txt"
	f.Globs["/boot/vmlinuz-*"] = []string{"/boot/vmlinuz-6.12.117+deb13-amd64", "/boot/vmlinuz-6.12.121+deb13-amd64"}
	if why := debianRestart(m.Host); len(why) != 0 {
		t.Errorf("running the newest: %v", why)
	}
	f.Globs["/boot/vmlinuz-*"] = append(f.Globs["/boot/vmlinuz-*"], "/boot/vmlinuz-6.12.130+deb13-amd64")
	if why := debianRestart(m.Host); len(why) != 1 || why[0] != "kernel 6.12.130+deb13-amd64 is installed" {
		t.Errorf("newer kernel: %v", why)
	}
	if unattendedUpgrades(m.Host) {
		t.Error("unattended-upgrades isn't installed")
	}
	f.ModTimes = map[string]time.Time{"/usr/bin/unattended-upgrade": time.Now()}
	f.Globs["/etc/apt/apt.conf.d/*"] = []string{"/etc/apt/apt.conf.d/20auto-upgrades"}
	f.Files["/etc/apt/apt.conf.d/20auto-upgrades"] = "20auto-upgrades"
	if !unattendedUpgrades(m.Host) {
		t.Error("unattended-upgrades on, not seen")
	}
}

// The job asks apt again after downloading the lists: the same selection
// passes, a version that arrived after the review stops it, and the
// queued job carries the review's revision (#172).
func TestStillReviewed(t *testing.T) {
	m, f := debianRig(t)
	r := setupJobs(t, m)
	ctx := context.Background()
	f.Commands[strings.Join(platform.AptSecuritySimulateCmd, " ")] = "apt-sim-older-security.txt"
	pl, err := m.Plan(ctx, Request{What: "security"})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.StillReviewed(ctx, "security", pl.Revision); err != nil {
		t.Errorf("unchanged: %v", err)
	}
	if slices.Contains(f.Calls[len(f.Calls)-3:], "apt-get update") {
		t.Error("the recheck downloaded the lists again")
	}
	j, err := m.Apply(ctx, Request{What: "security", Revision: pl.Revision}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := r.Get(j.ID); got.Params["revision"] != pl.Revision {
		t.Errorf("job params = %v", got.Params)
	}
	f.Commands[strings.Join(platform.AptSecuritySimulateCmd, " ")] = "apt-sim-newer-security.txt"
	err = m.StillReviewed(ctx, "security", pl.Revision)
	if err == nil || !strings.Contains(err.Error(), "libfoo is now 3 (reviewed 2)") {
		t.Errorf("newer version: %v", err)
	}
	if pl2, _ := m.Plan(ctx, Request{What: "security"}); pl2 == nil || pl2.Packages[0].To != "3" {
		t.Error("a new review doesn't show what apt now offers")
	}
	if err := m.StillReviewed(ctx, "security", ""); err != nil {
		t.Errorf("automatic (no review): %v", err)
	}
}
