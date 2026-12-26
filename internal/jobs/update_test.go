package jobs

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"packrat/internal/sys"
)

type fakeUpdater struct {
	auto, window  bool
	asked         bool
	pending       int
	restart       bool
	history       int
	boot          string
	afterCalls    int
	windowStart   time.Time
	autoRelease   string
	relStarted    string
	relStep       string
	relDone       bool
	relResult     string
	relErr        error
	selfRestarts  int
	relCommitting bool
	relCanceled   bool
	install       string   // rpm, deb, programs
	pkgCmd        []string // the downloaded package's install command
	pkgWas        string
	installedWas  string
	apt           bool // Debian: apt-get update first, apt's history
	prepared      []bool
	prepareErr    error
	reviewed      []string // StillReviewed's calls: "what revision"
	reviewErr     error
}

func (u *fakeUpdater) WindowDue(from, to time.Time) []time.Time {
	if u.windowStart.After(from) && !u.windowStart.After(to) && (u.auto || u.asked || u.autoRelease != "") {
		return []time.Time{u.windowStart}
	}
	return nil
}
func (u *fakeUpdater) WindowEnd(t time.Time) (time.Time, bool) {
	end := u.windowStart.Add(2 * time.Hour)
	return end, !t.Before(u.windowStart) && t.Before(end)
}
func (u *fakeUpdater) AutoSecurity() bool { return u.auto }
func (u *fakeUpdater) UpgradeCmd(security bool) []string {
	if u.apt {
		return sys.AptUpgradeCmd(security)
	}
	return sys.UpgradeCmd(security)
}
func (u *fakeUpdater) Pending(context.Context, bool) (int, error) { return u.pending, nil }
func (u *fakeUpdater) HistoryID(context.Context) int              { return u.history }
func (u *fakeUpdater) After(context.Context) (bool, string) {
	u.afterCalls++
	return u.restart, "kernel 6.12.0-264.30.1 is the new boot default"
}
func (u *fakeUpdater) RestartInWindow() bool   { return u.window }
func (u *fakeUpdater) RestartAsked() bool      { return u.asked }
func (u *fakeUpdater) SetRestartAsked(on bool) { u.asked = on }
func (u *fakeUpdater) BootID() string          { return u.boot }
func (u *fakeUpdater) AutoRelease() string     { return u.autoRelease }
func (u *fakeUpdater) ReleaseStart(_ context.Context, v string) error {
	u.relStarted = v
	return nil
}
func (u *fakeUpdater) ReleaseProgress() (string, bool, string, error) {
	return u.relStep, u.relDone, u.relResult, u.relErr
}
func (u *fakeUpdater) RestartSelf()           { u.selfRestarts++ }
func (u *fakeUpdater) ReleaseInstall() string { return u.install }
func (u *fakeUpdater) ReleasePackageCmd() ([]string, string) {
	return u.pkgCmd, u.pkgWas
}
func (u *fakeUpdater) ReleaseInstalled(was string) { u.installedWas = was }
func (u *fakeUpdater) RefreshCmd() []string {
	if u.apt {
		return []string{"apt-get", "update"}
	}
	return sys.DnfRefreshCmd
}
func (u *fakeUpdater) StillReviewed(_ context.Context, what, revision string) error {
	u.reviewed = append(u.reviewed, what+" "+revision)
	return u.reviewErr
}

func (u *fakeUpdater) PrepareUpgrade(_ context.Context, security bool) error {
	u.prepared = append(u.prepared, security)
	return u.prepareErr
}
func (u *fakeUpdater) HistoryNote(_ context.Context, id int) string {
	if u.apt {
		return " (apt's history: 2026-12-07 16:40:12, in /var/log/apt/history.log)"
	}
	return " (put back with dnf history undo " + strconv.Itoa(id) + ")"
}
func (u *fakeUpdater) ReleaseCancel() error {
	if u.relCommitting {
		return errors.New("Packrat is replacing packratd and pkr")
	}
	u.relCanceled = true
	return nil
}

// updateUnits makes the fake answer for an update job's units.
func updateUnits(g *rig, id int64, security bool, backup string) {
	f := g.f
	b := sys.JobUnit(id, "backup")
	f.Commands["mkdir -p "+sys.EtcBackupDir] = ""
	f.Commands["systemd-run "+strings.Join(sys.JobUnitArgsPrivate(b, "Packrat job "+itoa64(id)+": backup · system", sys.EtcBackupCmd(backup)), " ")] = ""
	rf := sys.JobUnit(id, "refresh")
	f.Commands["systemd-run "+strings.Join(sys.JobUnitArgs(rf, "Packrat job "+itoa64(id)+": refresh · system", sys.DnfRefreshCmd), " ")] = ""
	u := sys.JobUnit(id, "upgrade")
	f.Commands["systemd-run "+strings.Join(sys.JobUnitArgs(u, "Packrat job "+itoa64(id)+": upgrade · system", sys.UpgradeCmd(security)), " ")] = ""
	for _, x := range []string{b, rf, u} {
		f.Commands["systemctl show "+x+" -p ActiveState,SubState,ExecMainStatus"] = "unit-running.txt"
		f.Commands["journalctl -u "+x+" -o cat --no-pager -n 2000"] = "empty"
		f.Commands["systemctl stop "+x] = ""
		f.Commands["systemctl reset-failed "+x] = ""
	}
	f.Commands["systemctl show "+rf+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt" // the metadata downloads at once
}

func itoa64(i int64) string { return strconv.FormatInt(i, 10) }

func TestUpdateInstallsAndAsksForRestart(t *testing.T) {
	g := setup(t)
	up := &fakeUpdater{history: 41, restart: true, boot: "b1"}
	g.r.Updates = up
	g.now = time.Date(2026, 12, 5, 14, 10, 0, 0, time.Local)
	updateUnits(g, 1, false, sys.EtcBackupFile("20261205-141000"))
	j, err := g.r.SubmitUpdate(context.Background(), UpdateRequest{What: "system"}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(j.Commands[0], "tar -czf /etc/packrat/backup/update-20261205-141000.tar.gz") || j.Commands[1] != "dnf makecache --refresh" || j.Commands[2] != "dnf upgrade -y" {
		t.Errorf("commands = %q", j.Commands)
	}
	if _, err := g.r.SubmitUpdate(context.Background(), UpdateRequest{What: "security"}, "admin"); err == nil {
		t.Error("a second update job was queued")
	}
	g.tick(t, "") // starts: the backup unit
	if j, _ = g.r.Get(j.ID); j.Step != "backup" || j.State != Running {
		t.Fatalf("backup = %+v", j)
	}
	g.f.Commands["systemctl show "+sys.JobUnit(1, "backup")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "") // backup done → refresh
	if j, _ = g.r.Get(j.ID); j.Step != "refresh" {
		t.Fatalf("refresh = %+v", j)
	}
	g.tick(t, "") // refresh done → the review checked again → upgrade
	g.f.Commands["journalctl -u "+sys.JobUnit(1, "upgrade")+" -o cat --no-pager -n 2000"] = "dnf-upgrade-running.txt"
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.Step != "upgrade" || j.ProgressText != "Downloading 2 of 3" || j.Progress < 20 || j.Progress > 25 {
		t.Fatalf("upgrade = %s %q %.1f", j.Step, j.ProgressText, j.Progress)
	}
	if _, err := g.r.Cancel(context.Background(), j.ID, "admin"); err == nil || !strings.Contains(err.Error(), "can't be canceled") {
		t.Errorf("cancel during dnf = %v", err)
	}
	up.history = 42
	// a big update: the tail polling reads has lost the summary; the
	// whole output, read once it ended, has it
	g.f.Commands["journalctl -u "+sys.JobUnit(1, "upgrade")+" -o cat --no-pager -n 2000"] = "dnf-upgrade-tail.txt"
	g.f.Commands["journalctl -u "+sys.JobUnit(1, "upgrade")+" -o cat --no-pager"] = "dnf-upgrade-done.txt"
	g.f.Commands["systemctl show "+sys.JobUnit(1, "upgrade")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "")
	j, _ = g.r.Get(j.ID)
	want := "Installed 3 packages (put back with dnf history undo 42) · restart needed: kernel 6.12.0-264.30.1 is the new boot default"
	if j.State != Done || j.Outcome != "ok" || j.Result != want {
		t.Errorf("done = %s %s %q", j.State, j.Outcome, j.Result)
	}
	if up.afterCalls != 1 {
		t.Errorf("the guard ran %d times", up.afterCalls)
	}
}

func TestUpdateFailureKeepsTheBackup(t *testing.T) {
	g := setup(t)
	up := &fakeUpdater{history: 41}
	g.r.Updates = up
	g.now = time.Date(2026, 12, 5, 14, 10, 0, 0, time.Local)
	updateUnits(g, 1, true, sys.EtcBackupFile("20261205-141000"))
	j, _ := g.r.SubmitUpdate(context.Background(), UpdateRequest{What: "security"}, "admin")
	g.tick(t, "")
	g.f.Commands["systemctl show "+sys.JobUnit(1, "backup")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "")
	g.tick(t, "")
	g.f.Commands["systemctl show "+sys.JobUnit(1, "upgrade")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-1.txt"
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Failed || !strings.Contains(j.Result, "dnf upgrade failed (exit 1)") || !strings.Contains(j.Result, "update-20261205-141000") {
		t.Errorf("failed = %s %q", j.State, j.Result)
	}
	if up.afterCalls != 1 {
		t.Error("the guard must check after a failed upgrade too")
	}
}

// The window job: skipped while a scrub runs; otherwise it installs
// security updates and restarts in the window once nothing long runs.
func TestAutomaticUpdateInTheWindow(t *testing.T) {
	g := setup(t)
	start := time.Date(2026, 12, 6, 4, 0, 0, 0, time.Local)
	up := &fakeUpdater{auto: true, window: true, pending: 2, restart: true, boot: "b1", windowStart: start}
	g.r.Updates = up
	// tank's scrub runs at 02:00 and is still running at 04:00
	g.f.Commands["zpool scrub tank"] = ""
	g.f.Commands["zpool status tank"] = "zpool-status-scrubbing.txt"
	g.f.Commands["systemd-run "+strings.Join(sys.JobUnitArgs(sys.JobUnit(2, "diff"), "x", nil), " ")] = ""
	g.tick(t, "2026-12-06 01:59")
	g.tick(t, "2026-12-06 02:00")
	g.tick(t, "2026-12-06 04:00")
	g.tick(t, "2026-12-06 04:00")
	j := g.find(t, "Security updates (automatic)")
	if j.State != Skipped || !strings.Contains(j.Result, "Scrub · tank") {
		t.Fatalf("with a scrub running = %s %q", j.State, j.Result)
	}
}

func TestRestartWaitsAndMovesToTheNextWindow(t *testing.T) {
	g := setup(t)
	start := time.Date(2026, 12, 6, 4, 0, 0, 0, time.Local)
	up := &fakeUpdater{auto: false, asked: true, boot: "b1", restart: true, windowStart: start}
	g.r.Updates = up
	g.now = start.Add(-time.Minute)
	g.tick(t, "")
	g.f.Commands["systemctl reboot"] = ""
	// a long job is running: the restart waits
	scrub, err := g.r.Submit(context.Background(), Request{Task: "scrub", Pool: "tank"}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	g.f.Commands["zpool scrub tank"] = ""
	g.f.Commands["zpool status tank"] = "zpool-status-scrubbing.txt"
	g.tick(t, "")
	g.tick(t, "2026-12-06 04:00")
	g.tick(t, "2026-12-06 04:01")
	j := g.find(t, "Restart (maintenance window)")
	if j.State != Running || !strings.Contains(j.WaitingFor, "Scrub · tank") {
		t.Fatalf("waiting = %s %q (scrub %d)", j.State, j.WaitingFor, scrub.ID)
	}
	for _, c := range g.f.Calls {
		if c == "systemctl reboot" {
			t.Fatal("restarted while a scrub ran")
		}
	}
	g.tick(t, "2026-12-06 06:00") // the window closed
	if j, _ = g.r.Get(j.ID); j.State != Done || j.Outcome != "warn" || !strings.Contains(j.Result, "next window") || !up.asked {
		t.Errorf("after the window = %s %s %q asked=%v", j.State, j.Outcome, j.Result, up.asked)
	}
}

func TestRestartNowRefusedWhileALongJobRuns(t *testing.T) {
	g := setup(t)
	up := &fakeUpdater{boot: "b1"}
	g.r.Updates = up
	g.f.Commands["zpool scrub tank"] = ""
	g.f.Commands["zpool status tank"] = "zpool-status-scrubbing.txt"
	g.r.Submit(context.Background(), Request{Task: "scrub", Pool: "tank"}, "admin")
	g.tick(t, "")
	if _, err := g.r.SubmitUpdate(context.Background(), UpdateRequest{What: "restart"}, "admin"); err == nil || !strings.Contains(err.Error(), "Scrub · tank") {
		t.Errorf("restart with a scrub running = %v", err)
	}
}

func TestRestartFinishesAfterTheReboot(t *testing.T) {
	g := setup(t)
	up := &fakeUpdater{boot: "b1"}
	g.r.Updates = up
	g.f.Commands["systemctl reboot"] = ""
	j, err := g.r.SubmitUpdate(context.Background(), UpdateRequest{What: "restart"}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.Step != "reboot" || j.Params["boot_id"] != "b1" {
		t.Fatalf("rebooting = %+v", j)
	}
	up.boot = "b2" // the machine came back
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || j.Result != "restarted" {
		t.Errorf("after the reboot = %s %q", j.State, j.Result)
	}
}

// Shutting down (owner, 2026-12-23): refused while a long job runs, holds
// other jobs back as the NAS goes down, and ends once it's on again.
func TestShutdown(t *testing.T) {
	g := setup(t)
	up := &fakeUpdater{boot: "b1"}
	g.r.Updates = up
	g.f.Commands["systemctl poweroff"] = ""
	g.f.Commands["zpool scrub tank"] = ""
	g.f.Commands["zpool status tank"] = "zpool-status-scrubbing.txt"
	j, err := g.r.SubmitUpdate(context.Background(), UpdateRequest{What: "shutdown"}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if g.r.RestartPlanned() {
		t.Error("a shutdown counts as a planned restart")
	}
	s, err := g.r.Submit(context.Background(), Request{Task: "scrub", Pool: "tank"}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	g.tick(t, "")
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.Step != "poweroff" || !slices.Contains(g.f.Calls, "systemctl poweroff") || slices.Contains(g.f.Calls, "systemctl reboot") {
		t.Fatalf("shutting down = %+v, calls %v", j, g.f.Calls)
	}
	if s, _ = g.r.Get(s.ID); s.State != Waiting || !strings.Contains(s.WaitingFor, "shutting down") {
		t.Errorf("scrub = %s %q", s.State, s.WaitingFor)
	}
	if _, err := g.r.Cancel(context.Background(), j.ID, "admin"); err == nil {
		t.Error("canceled a shutdown that is under way")
	}
	if _, err := g.r.CancelRestart("admin"); err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Errorf("cancel restart while shutting down = %v", err)
	}
	up.boot = "b2" // turned on again
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || j.Result != "shut down; the NAS is on again" {
		t.Errorf("after the boot = %s %q", j.State, j.Result)
	}
	g.tick(t, "")
	if _, err := g.r.SubmitUpdate(context.Background(), UpdateRequest{What: "shutdown"}, "admin"); err == nil || !strings.Contains(err.Error(), "Scrub · tank") {
		t.Errorf("shutdown with a scrub running = %v", err)
	}
}

// #306: a scrub queued behind a restart doesn't start as the NAS goes
// down: it waits until the NAS is back, then runs.
func TestNothingStartsWhileRestarting(t *testing.T) {
	g := setup(t)
	up := &fakeUpdater{boot: "b1"}
	g.r.Updates = up
	g.f.Commands["systemctl reboot"] = ""
	g.f.Commands["zpool scrub tank"] = ""
	g.f.Commands["zpool status tank"] = "zpool-status-scrubbing.txt"
	if _, err := g.r.SubmitUpdate(context.Background(), UpdateRequest{What: "restart"}, "admin"); err != nil {
		t.Fatal(err)
	}
	s, err := g.r.Submit(context.Background(), Request{Task: "scrub", Pool: "tank"}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	g.tick(t, "")
	g.tick(t, "")
	if slices.Contains(g.f.Calls, "zpool scrub tank") {
		t.Fatalf("scrub started during the restart: %v", g.f.Calls)
	}
	if s, _ = g.r.Get(s.ID); s.State != Waiting || !strings.Contains(s.WaitingFor, "restarting") {
		t.Errorf("scrub = %s %q", s.State, s.WaitingFor)
	}
	up.boot = "b2"
	g.tick(t, "")
	g.tick(t, "")
	if !slices.Contains(g.f.Calls, "zpool scrub tank") {
		t.Error("scrub never started after the NAS came back")
	}
}

func TestDnfProgress(t *testing.T) {
	pct, text, counts := dnfProgress([]string{
		"Upgrade  23 Packages", "Install   1 Package",
		"(23/24): samba-4.21.3-5.el10_3.x86_64.rpm  1 MB/s | 1 MB 00:00",
		"  Upgrading        : samba-4.21.3-5.el10_3.x86_64                     14/46",
	})
	if counts["Upgrade"] != 23 || counts["Install"] != 1 || text != "Installing 14 of 46 · samba-4.21.3-5.el10_3.x86_64" || pct < 48 || pct > 49 {
		t.Errorf("progress = %.1f %q %v", pct, text, counts)
	}
}

func TestAutomaticUpdateNothingToDo(t *testing.T) {
	g := setup(t)
	start := time.Date(2026, 12, 6, 4, 0, 0, 0, time.Local)
	up := &fakeUpdater{auto: true, windowStart: start}
	g.r.Updates = up
	g.tick(t, "2026-12-06 03:59")
	g.tick(t, "2026-12-06 04:00")
	j := g.find(t, "Security updates (automatic)")
	if j.State != Done || j.Outcome != "idle" || j.Result != "No security updates" {
		t.Errorf("nothing to do = %s %s %q", j.State, j.Outcome, j.Result)
	}
	for _, c := range g.f.Calls {
		if strings.HasPrefix(c, "systemd-run") || c == "systemctl reboot" {
			t.Errorf("ran %q with nothing to install", c)
		}
	}
}

func TestAutomaticUpdateRestartsInTheWindow(t *testing.T) {
	g := setup(t)
	start := time.Date(2026, 12, 6, 4, 0, 0, 0, time.Local)
	up := &fakeUpdater{auto: true, window: true, pending: 3, restart: true, history: 7, boot: "b1", windowStart: start}
	g.r.Updates = up
	g.now = start.Add(-time.Minute)
	g.tick(t, "")
	updateUnits(g, 1, true, sys.EtcBackupFile("20261206-040000"))
	g.f.Commands["systemctl reboot"] = ""
	g.tick(t, "2026-12-06 04:00")
	j := g.find(t, "Security updates (automatic)")
	if j.Step != "backup" {
		t.Fatalf("started = %+v", j)
	}
	g.f.Commands["systemctl show "+sys.JobUnit(j.ID, "backup")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "2026-12-06 04:01")
	g.tick(t, "2026-12-06 04:02")
	up.history = 8
	g.f.Commands["journalctl -u "+sys.JobUnit(j.ID, "upgrade")+" -o cat --no-pager -n 2000"] = "dnf-upgrade-done.txt"
	g.f.Commands["systemctl show "+sys.JobUnit(j.ID, "upgrade")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "2026-12-06 04:05")
	if j, _ = g.r.Get(j.ID); j.Step != "reboot" || !strings.Contains(strings.Join(g.f.Calls, "\n"), "systemctl reboot") {
		t.Fatalf("restart = %s %s %q", j.State, j.Step, j.Result)
	}
	up.boot = "b2"
	g.tick(t, "2026-12-06 04:09")
	if j, _ = g.r.Get(j.ID); j.State != Done || j.Result != "Installed 3 packages (put back with dnf history undo 8) · restarted" {
		t.Errorf("done = %s %q", j.State, j.Result)
	}
}

func TestReleaseJob(t *testing.T) {
	g := setup(t)
	up := &fakeUpdater{relStep: "Downloading packratd-linux-amd64"}
	g.r.Updates = up
	j, err := g.r.SubmitUpdate(context.Background(), UpdateRequest{What: "packrat", Version: "0.10.0"}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if j.Title != "Packrat 0.10.0" || !strings.Contains(strings.Join(j.Commands, "\n"), "systemctl --no-block restart packratd.service") {
		t.Errorf("job = %q %q", j.Title, j.Commands)
	}
	g.tick(t, "")
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); up.relStarted != "0.10.0" || j.ProgressText != "Downloading packratd-linux-amd64" {
		t.Fatalf("installing = %q %q", up.relStarted, j.ProgressText)
	}
	up.relDone, up.relResult = true, "Installed Packrat 0.10.0 (was 0.9.0) · packratd restarts"
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || up.selfRestarts != 1 {
		t.Errorf("done = %s %q restarts=%d", j.State, j.Result, up.selfRestarts)
	}
}

// Phase 7: on a package install the release step downloads the package,
// then dnf installs it in its own unit, which can't be canceled; the
// package restarts packratd, so the job doesn't restart it again.
func TestReleaseJobInstallsThePackage(t *testing.T) {
	for _, fails := range []bool{false, true} {
		g := setup(t)
		up := &fakeUpdater{install: "rpm", relStep: "Downloading packrat-0.12.0-1.x86_64.rpm"}
		g.r.Updates = up
		j, err := g.r.SubmitUpdate(context.Background(), UpdateRequest{What: "packrat", Version: "0.12.0"}, "admin")
		if err != nil {
			t.Fatal(err)
		}
		if all := strings.Join(j.Commands, "\n"); !strings.Contains(all, "dnf install -y /var/lib/packrat/releases/") || strings.Contains(all, "packratd.previous") {
			t.Errorf("commands = %q", j.Commands)
		}
		g.tick(t, "")
		g.tick(t, "")
		path := sys.ReleaseDir + "/packrat-0.12.0-1.x86_64.rpm"
		up.pkgCmd, up.pkgWas = sys.PackageInstallCmd(path, false), "0.11.0"
		up.relDone, up.relResult = true, "Downloaded and checked packrat-0.12.0-1.x86_64.rpm"
		u := sys.JobUnit(j.ID, "package")
		g.f.Commands["systemd-run "+strings.Join(sys.JobUnitArgs(u, "Packrat job "+itoa64(j.ID)+": package · system", up.pkgCmd), " ")] = ""
		g.f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-running.txt"
		g.f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "empty"
		g.f.Commands["systemctl stop "+u] = ""
		g.f.Commands["systemctl reset-failed "+u] = ""
		g.tick(t, "") // release step done → the package unit
		if j, _ = g.r.Get(j.ID); j.Step != "package" || j.State != Running {
			t.Fatalf("package step = %s %s", j.Step, j.State)
		}
		if _, err := g.r.Cancel(context.Background(), j.ID, "admin"); err == nil {
			t.Error("canceled while dnf installs the package")
		}
		g.f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = map[bool]string{false: "unit-exited-0.txt", true: "unit-exited-1.txt"}[fails]
		g.tick(t, "")
		j, _ = g.r.Get(j.ID)
		if fails {
			if j.State != Failed || !strings.Contains(j.Result, "Packrat 0.11.0 is still installed") || up.installedWas != "" {
				t.Errorf("failed = %s %q %q", j.State, j.Result, up.installedWas)
			}
			continue
		}
		if j.State != Done || !strings.HasPrefix(j.Result, "Installed Packrat 0.12.0 (was 0.11.0") || up.installedWas != "0.11.0" {
			t.Errorf("done = %s %q %q", j.State, j.Result, up.installedWas)
		}
		if up.selfRestarts != 1 { // the test binary isn't 0.12.0: it restarts
			t.Errorf("restarts = %d", up.selfRestarts)
		}
	}
}

func TestAutomaticReleaseOnceAWindow(t *testing.T) {
	g := setup(t)
	start := time.Date(2026, 12, 6, 4, 0, 0, 0, time.Local)
	up := &fakeUpdater{autoRelease: "0.10.0", windowStart: start, relStep: "Starting"}
	g.r.Updates = up
	g.tick(t, "2026-12-06 03:59")
	g.tick(t, "2026-12-06 04:00")
	g.tick(t, "2026-12-06 04:01")
	n := 0
	for _, q := range [][]*Job{must(g.r.Store.Active()), must(g.r.Store.History(100))} {
		for _, j := range q {
			if strings.HasPrefix(j.Title, "Packrat 0.10.0 (automatic)") {
				n++
			}
		}
	}
	if n != 1 {
		t.Errorf("%d automatic release jobs", n)
	}
}

// #105: cancel stops a restart that is waiting for a long job, and a
// queued one; nothing reboots afterwards.
func TestCancelRestartIsAuthoritative(t *testing.T) {
	g := setup(t)
	start := time.Date(2026, 12, 6, 4, 0, 0, 0, time.Local)
	up := &fakeUpdater{asked: true, boot: "b1", windowStart: start}
	g.r.Updates = up
	g.f.Commands["systemctl reboot"] = ""
	g.f.Commands["zpool scrub tank"] = ""
	g.f.Commands["zpool status tank"] = "zpool-status-scrubbing.txt"
	g.now = start.Add(-time.Minute)
	g.tick(t, "")
	g.r.Submit(context.Background(), Request{Task: "scrub", Pool: "tank"}, "admin")
	g.tick(t, "")
	g.tick(t, "2026-12-06 04:00")
	g.tick(t, "2026-12-06 04:01")
	j := g.find(t, "Restart (maintenance window)")
	if j.State != Running || j.Step != "restart" {
		t.Fatalf("restart = %s %s", j.State, j.Step)
	}
	msg, err := g.r.CancelRestart("admin")
	if err != nil || !strings.Contains(msg, "stopped the restart") || up.asked {
		t.Fatalf("cancel = %q %v asked=%v", msg, err, up.asked)
	}
	g.f.Commands["zpool status tank"] = "zpool-status-scrubbed.txt" // the scrub ends
	g.tick(t, "2026-12-06 04:20")
	g.tick(t, "2026-12-06 04:21")
	for _, c := range g.f.Calls {
		if c == "systemctl reboot" {
			t.Fatal("rebooted after the restart was canceled")
		}
	}
	if j, _ = g.r.Get(j.ID); j.State != Done || !strings.Contains(j.Result, "restart canceled") {
		t.Errorf("after cancel = %s %q", j.State, j.Result)
	}
}

func TestCancelRestartOfAQueuedUpdate(t *testing.T) {
	g := setup(t)
	up := &fakeUpdater{history: 1, restart: true, window: true, boot: "b1"}
	g.r.Updates = up
	g.now = time.Date(2026, 12, 5, 14, 10, 0, 0, time.Local)
	updateUnits(g, 1, false, sys.EtcBackupFile("20261205-141000"))
	if g.r.RestartPlanned() {
		t.Fatal("a restart is planned before anything was asked")
	}
	j, _ := g.r.SubmitUpdate(context.Background(), UpdateRequest{What: "system"}, "admin")
	if !g.r.RestartPlanned() {
		t.Fatal("an update that restarts in the window isn't a planned restart")
	}
	if msg, err := g.r.CancelRestart("admin"); err != nil || !strings.Contains(msg, "won't restart") {
		t.Fatalf("cancel = %q %v", msg, err)
	}
	if g.r.RestartPlanned() {
		t.Error("still planned after the cancel")
	}
	g.tick(t, "")
	g.f.Commands["systemctl show "+sys.JobUnit(1, "backup")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "")
	g.tick(t, "")
	up.history = 2
	g.f.Commands["journalctl -u "+sys.JobUnit(1, "upgrade")+" -o cat --no-pager -n 2000"] = "dnf-upgrade-done.txt"
	g.f.Commands["systemctl show "+sys.JobUnit(1, "upgrade")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || !strings.Contains(j.Result, "restart in the window was canceled") || up.asked {
		t.Errorf("installed = %s %q asked=%v", j.State, j.Result, up.asked)
	}
	// while rebooting, cancel says so
	r, _ := g.r.SubmitUpdate(context.Background(), UpdateRequest{What: "restart"}, "admin")
	g.f.Commands["systemctl reboot"] = ""
	g.tick(t, "")
	if _, err := g.r.CancelRestart("admin"); err == nil || !strings.Contains(err.Error(), "already restarting") {
		t.Errorf("cancel while rebooting (job %d) = %v", r.ID, err)
	}
}

// #108: automatic work queued for a window that has closed doesn't start,
// and a window missed while packratd was down isn't queued.
func TestAutomaticWorkOnlyInsideTheWindow(t *testing.T) {
	g := setup(t)
	start := time.Date(2026, 12, 6, 4, 0, 0, 0, time.Local)
	up := &fakeUpdater{auto: true, pending: 2, autoRelease: "0.10.0", windowStart: start}
	g.r.Updates = up
	// packratd was down from 03:59 until 07:00: the 04:00–06:00 window is gone
	g.tick(t, "2026-12-06 03:59")
	g.tick(t, "2026-12-06 07:00")
	for _, q := range [][]*Job{must(g.r.Store.Active()), must(g.r.Store.History(100))} {
		for _, j := range q {
			if j.Kind == "update" {
				t.Errorf("queued for a closed window: %s", j.Title)
			}
		}
	}
	// a job that was queued in the window but starts after it
	j, err := g.r.newUpdateJob("security", true)
	if err != nil {
		t.Fatal(err)
	}
	j.By, j.Due = "schedule", start
	g.r.Store.Save(j)
	g.tick(t, "2026-12-06 07:01")
	if j, _ = g.r.Get(j.ID); j.State != Skipped || !strings.Contains(j.Result, "window closed") {
		t.Errorf("late job = %s %q", j.State, j.Result)
	}
	for _, c := range g.f.Calls {
		if strings.HasPrefix(c, "systemd-run") {
			t.Errorf("started work after the window: %s", c)
		}
	}
	if up.relStarted != "" {
		t.Error("an automatic release started after the window")
	}
}

// #106: a release install can be canceled while it downloads (the worker
// stops), not once it replaces the programs.
func TestCancelReleaseInstall(t *testing.T) {
	g := setup(t)
	up := &fakeUpdater{relStep: "Downloading packratd-linux-amd64"}
	g.r.Updates = up
	j, _ := g.r.SubmitUpdate(context.Background(), UpdateRequest{What: "packrat", Version: "0.10.0"}, "admin")
	g.tick(t, "")
	up.relCommitting = true
	if _, err := g.r.Cancel(context.Background(), j.ID, "admin"); err == nil || !strings.Contains(err.Error(), "replacing") {
		t.Errorf("cancel while replacing = %v", err)
	}
	if j, _ = g.r.Get(j.ID); j.State != Running {
		t.Errorf("the job must stay active while replacing: %s", j.State)
	}
	up.relCommitting = false
	if _, err := g.r.Cancel(context.Background(), j.ID, "admin"); err != nil || !up.relCanceled {
		t.Errorf("cancel while downloading = %v (worker told: %v)", err, up.relCanceled)
	}
}

// #137: a fresh, minimal AlmaLinux install has no tar, which copies /etc:
// the job installs it first, then copies /etc; a failed install stops it
// with nothing installed.
func TestUpdateInstallsTarFirst(t *testing.T) {
	for _, fails := range []bool{false, true} {
		g := setup(t)
		g.r.Updates = &fakeUpdater{history: 41}
		g.now = time.Date(2026, 12, 5, 14, 10, 0, 0, time.Local)
		g.f.Missing = map[string]bool{"tar": true}
		updateUnits(g, 1, false, sys.EtcBackupFile("20261205-141000"))
		tu := sys.JobUnit(1, "tar")
		g.f.Commands["systemd-run "+strings.Join(sys.JobUnitArgs(tu, "Packrat job 1: tar · system", sys.TarInstallCmd), " ")] = ""
		g.f.Commands["systemctl show "+tu+" -p ActiveState,SubState,ExecMainStatus"] = "unit-running.txt"
		g.f.Commands["journalctl -u "+tu+" -o cat --no-pager -n 2000"] = "empty"
		g.f.Commands["systemctl stop "+tu] = ""
		g.f.Commands["systemctl reset-failed "+tu] = ""
		j, err := g.r.SubmitUpdate(context.Background(), UpdateRequest{What: "system"}, "admin")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(j.Commands[0], "dnf install -y tar") || !strings.HasPrefix(j.Commands[1], "tar -czf") {
			t.Errorf("commands = %q", j.Commands)
		}
		g.tick(t, "")
		if j, _ = g.r.Get(j.ID); j.Step != "tar" {
			t.Fatalf("first step = %+v", j)
		}
		g.f.Commands["systemctl show "+tu+" -p ActiveState,SubState,ExecMainStatus"] = map[bool]string{false: "unit-exited-0.txt", true: "unit-exited-1.txt"}[fails]
		g.f.Missing = nil // installed now
		g.tick(t, "")
		j, _ = g.r.Get(j.ID)
		if fails {
			if j.State != Failed || !strings.Contains(j.Result, "Installing tar failed") || !strings.Contains(j.Result, "Nothing was installed") {
				t.Errorf("tar fails: %s %q", j.State, j.Result)
			}
		} else if j.Step != "backup" || j.State != Running {
			t.Errorf("after tar: %s %s", j.Step, j.State)
		}
	}
}

// Debian (Phase 8): copy /etc, download apt's lists, then the upgrade,
// which reads apt's own output (testdata: a security update on the Debian
// dev VM); a security-only upgrade writes its sources first.
func TestAptUpdateJob(t *testing.T) {
	for _, security := range []bool{false, true} {
		g := setup(t)
		up := &fakeUpdater{apt: true, history: 41}
		g.r.Updates = up
		g.now = time.Date(2026, 12, 7, 16, 32, 28, 0, time.Local)
		f := g.f
		b, rf, u := sys.JobUnit(1, "backup"), sys.JobUnit(1, "refresh"), sys.JobUnit(1, "upgrade")
		f.Commands["mkdir -p "+sys.EtcBackupDir] = ""
		f.Commands["systemd-run "+strings.Join(sys.JobUnitArgsPrivate(b, "Packrat job 1: backup · system", sys.EtcBackupCmd(sys.EtcBackupFile("20261207-163228"))), " ")] = ""
		f.Commands["systemd-run "+strings.Join(sys.JobUnitArgs(rf, "Packrat job 1: refresh · system", []string{"apt-get", "update"}), " ")] = ""
		f.Commands["systemd-run "+strings.Join(sys.JobUnitArgs(u, "Packrat job 1: upgrade · system", sys.AptUpgradeCmd(security)), " ")] = ""
		for _, x := range []string{b, rf, u} {
			f.Commands["systemctl show "+x+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
			f.Commands["journalctl -u "+x+" -o cat --no-pager -n 2000"] = "empty"
			f.Commands["systemctl stop "+x] = ""
			f.Commands["systemctl reset-failed "+x] = ""
		}
		f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "apt-upgrade-done.txt"
		what := map[bool]string{false: "system", true: "security"}[security]
		j, err := g.r.SubmitUpdate(context.Background(), UpdateRequest{What: what}, "admin")
		if err != nil {
			t.Fatal(err)
		}
		all := strings.Join(j.Commands, "\n")
		if !strings.Contains(all, "apt-get update\n"+strings.Join(sys.AptUpgradeCmd(security), " ")) || strings.Contains(all, "dnf") {
			t.Errorf("%s commands:\n%s", what, all)
		}
		g.tick(t, "")   // starts: the /etc copy (apt's history count read)
		up.history = 42 // apt logged the update
		for i := 0; i < 3; i++ {
			g.tick(t, "")
		}
		j, _ = g.r.Get(j.ID)
		if j.State != Done || !strings.HasPrefix(j.Result, "Installed 5 packages (apt's history: ") {
			t.Errorf("%s: %s %q (step %s)", what, j.State, j.Result, j.Step)
		}
		if len(up.prepared) != 1 || up.prepared[0] != security {
			t.Errorf("%s: prepared %v", what, up.prepared)
		}
	}
}

// Once apt's lists are downloaded, the job asks whether the upgrade still
// installs what was reviewed; when it doesn't, nothing is installed
// (#172).
func TestAptUpdateJobRechecksReview(t *testing.T) {
	for _, changed := range []bool{false, true} {
		g := setup(t)
		up := &fakeUpdater{apt: true, history: 41}
		if changed {
			up.reviewErr = errors.New("the package lists changed since the review: libfoo is now 3 (reviewed 2). Review the update again")
		}
		g.r.Updates = up
		g.now = time.Date(2026, 12, 7, 16, 32, 28, 0, time.Local)
		f := g.f
		b, rf, u := sys.JobUnit(1, "backup"), sys.JobUnit(1, "refresh"), sys.JobUnit(1, "upgrade")
		f.Commands["mkdir -p "+sys.EtcBackupDir] = ""
		f.Commands["systemd-run "+strings.Join(sys.JobUnitArgsPrivate(b, "Packrat job 1: backup · system", sys.EtcBackupCmd(sys.EtcBackupFile("20261207-163228"))), " ")] = ""
		f.Commands["systemd-run "+strings.Join(sys.JobUnitArgs(rf, "Packrat job 1: refresh · system", []string{"apt-get", "update"}), " ")] = ""
		f.Commands["systemd-run "+strings.Join(sys.JobUnitArgs(u, "Packrat job 1: upgrade · system", sys.AptUpgradeCmd(true)), " ")] = ""
		for _, x := range []string{b, rf, u} {
			f.Commands["systemctl show "+x+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
			f.Commands["journalctl -u "+x+" -o cat --no-pager -n 2000"] = "empty"
			f.Commands["systemctl stop "+x] = ""
			f.Commands["systemctl reset-failed "+x] = ""
		}
		f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "apt-upgrade-done.txt"
		j, err := g.r.SubmitUpdate(context.Background(), UpdateRequest{What: "security", Revision: "abc123"}, "admin")
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 4; i++ {
			g.tick(t, "")
		}
		j, _ = g.r.Get(j.ID)
		if !slices.Equal(up.reviewed, []string{"security abc123"}) {
			t.Errorf("changed %v: asked %q", changed, up.reviewed)
		}
		started := slices.ContainsFunc(f.Calls, func(c string) bool {
			return strings.HasPrefix(c, "systemd-run --unit="+u) || strings.Contains(c, " "+u+" ") && strings.HasPrefix(c, "systemd-run")
		})
		if changed {
			if j.State != Failed || !strings.Contains(j.Result, "Review the update again. Nothing was installed; the copy of /etc is ") || started || len(up.prepared) != 0 {
				t.Errorf("changed: %s %q (upgrade started %v)", j.State, j.Result, started)
			}
		} else if j.State != Done || !started {
			t.Errorf("unchanged: %s %q", j.State, j.Result)
		}
	}
}

func TestAptProgress(t *testing.T) {
	b, err := os.ReadFile("testdata/apt-upgrade-done.txt")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	pct, text, counts := aptProgress(lines)
	if counts["Upgrade"] != 5 || counts["Install"] != 0 || pct < 90 || !strings.HasPrefix(text, "Setting up ") {
		t.Errorf("done = %v %q %v", pct, text, counts)
	}
	pct, text, _ = aptProgress(lines[:12])
	if pct >= 90 {
		t.Errorf("part way = %v %q", pct, text)
	}
}

// dnf5 (Fedora 45, recorded on the Fedora dev VM): its summary
// (" Upgrading: 4 packages"), downloads ("[2/4] …") and transaction steps
// ("[ 3/10] Upgrading libcurl-…") are read like dnf4's.
func TestDnf5Progress(t *testing.T) {
	b, err := os.ReadFile("testdata/dnf5-upgrade-done.txt")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	pct, text, counts := dnfProgress(lines)
	if counts["Upgrade"] != 4 || counts["Install"] != 0 || pct < 90 {
		t.Errorf("done = %v %q %v", pct, text, counts)
	}
	// part way: the third download, then the first upgrade
	var cut int
	for i, l := range lines {
		if strings.HasPrefix(l, "[3/4]") {
			cut = i + 1
		}
	}
	if pct, text, _ = dnfProgress(lines[:cut]); text != "Downloading 3 of 4" || pct < 20 || pct > 30 {
		t.Errorf("downloading = %v %q", pct, text)
	}
	for i, l := range lines {
		if strings.HasPrefix(l, "[ 3/10] Upgrading") {
			cut = i + 1
		}
	}
	if _, text, _ = dnfProgress(lines[:cut]); text != "Installing 3 of 10 · libcurl" {
		t.Errorf("installing = %q", text)
	}
	// names cut to their column's width
	for in, want := range map[string]string{"ima-evm-utils-libs-0": "ima-evm-utils-libs", "c-ares-0:1.34.9-1.fc4": "c-ares", "kernel-core-0:7.3.8-3": "kernel-core"} {
		if got := dnf5Name(in); got != want {
			t.Errorf("dnf5Name(%q) = %q", in, got)
		}
	}
}

// #265: a queued automatic release installs only if automatic releases
// still offer that version when it starts.
func TestQueuedReleaseRechecksAuto(t *testing.T) {
	g := setup(t)
	start := time.Date(2026, 12, 6, 4, 0, 0, 0, time.Local)
	up := &fakeUpdater{autoRelease: "0.10.0", windowStart: start, relStep: "Starting"}
	g.r.Updates = up
	j, err := g.r.newUpdateJobV("packrat", "0.10.0", true)
	if err != nil {
		t.Fatal(err)
	}
	j.By, j.Due = "schedule", start
	g.r.Store.Save(j)
	up.autoRelease = "" // turned off while it waited
	g.tick(t, "2026-12-06 04:01")
	if j, _ = g.r.Get(j.ID); j.State != Skipped || !strings.Contains(j.Result, "no longer install") {
		t.Errorf("job = %s %q", j.State, j.Result)
	}
	if up.relStarted != "" {
		t.Error("the release installed after automatic releases were turned off")
	}
}

// Canceling a restart that only waits for the window says what it canceled
// (it once answered "No restart was planned").
func TestCancelRestartInTheWindow(t *testing.T) {
	g := setup(t)
	up := &fakeUpdater{asked: true, window: true}
	g.r.Updates = up
	if !g.r.RestartPlanned() {
		t.Fatal("a restart waiting for the window isn't planned")
	}
	msg, err := g.r.CancelRestart("admin")
	if err != nil || !strings.Contains(msg, "the restart in the maintenance window") || up.asked {
		t.Fatalf("cancel = %q %v asked=%v", msg, err, up.asked)
	}
	if g.r.RestartPlanned() {
		t.Error("still planned after the cancel")
	}
	if msg, _ := g.r.CancelRestart("admin"); msg != "No restart was planned." {
		t.Errorf("second cancel = %q", msg)
	}
}
