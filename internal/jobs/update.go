package jobs

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"packrat/internal/sys"
	"packrat/internal/version"
)

// System updates (Phase 5, owner decisions 2026-12-05, questions 12–16).
// An update job copies /etc, runs dnf upgrade in a transient unit, lets
// the kernel and ZFS guard pick the boot default, and, when a restart is
// needed and allowed, waits until no long job runs and restarts.
//
// Steps: backup → upgrade → (restart → reboot). Automatic jobs start at
// the maintenance window; they install security updates only, are
// skipped while a long job runs, and restart only inside the window.

// Updater is what update jobs need (package updates).
type Updater interface {
	// WindowDue lists maintenance window starts in (from, to] at which an
	// automatic job should run (security updates on, or a restart waits).
	WindowDue(from, to time.Time) []time.Time
	// WindowEnd is when the window that t is in ends (ok false: t is
	// outside every window).
	WindowEnd(t time.Time) (time.Time, bool)
	// AutoSecurity reports whether security updates install automatically.
	AutoSecurity() bool
	// UpgradeCmd is dnf's command (nil: updates aren't supported here).
	UpgradeCmd(security bool) []string
	// Pending counts the packages an upgrade would install, after
	// refreshing the repository metadata.
	Pending(ctx context.Context, security bool) (int, error)
	// HistoryID is the newest dnf transaction's ID (0: unknown).
	HistoryID(ctx context.Context) int
	// After runs the kernel and ZFS guard and says whether a restart is
	// needed, and why.
	After(ctx context.Context) (restart bool, why string)
	// RestartPolicy: true when a needed restart happens in the window by
	// itself ("in the maintenance window, when one is needed").
	RestartInWindow() bool
	// RestartAsked reports (and the setter records) a restart someone
	// asked for in the next window.
	RestartAsked() bool
	SetRestartAsked(on bool)
	// BootID identifies the running boot.
	BootID() string
	// AutoRelease is the Packrat release to install automatically in the
	// window ("" = none).
	AutoRelease() string
	// ReleaseStart installs a Packrat release (or "previous": goes back)
	// in the background; ReleaseProgress follows it.
	ReleaseStart(ctx context.Context, version string) error
	ReleaseProgress() (step string, done bool, result string, err error)
	// ReleaseCancel stops a release install before the programs are
	// replaced; after that it refuses.
	ReleaseCancel() error
	// RestartSelf restarts packratd a moment later.
	RestartSelf()
	// ReleaseInstall is how releases install: rpm or deb (the release's
	// package, with dnf or apt), programs (replaced in place) or "".
	ReleaseInstall() string
	// ReleasePackageCmd installs the package a finished release step
	// downloaded (nil: nothing to install), and the version it replaces;
	// ReleaseInstalled records that version once it's installed.
	ReleasePackageCmd() ([]string, string)
	ReleaseInstalled(was string)
	// RefreshCmd downloads the package lists before the upgrade (apt-get
	// update, dnf makecache --refresh; nil: the upgrade does it). PrepareUpgrade writes what the upgrade
	// needs (apt's security-only sources). HistoryNote is what the result
	// says about the package manager's history entry.
	RefreshCmd() []string
	PrepareUpgrade(ctx context.Context, security bool) error
	// StillReviewed returns an error when, with the lists just
	// downloaded, the upgrade would install something other than the
	// review (revision; "" for automatic updates: nothing to compare).
	StillReviewed(ctx context.Context, what, revision string) error
	HistoryNote(ctx context.Context, id int) string
}

// UpdateRequest is "install updates" or "restart" from the UI or pkr.
type UpdateRequest struct {
	// What: system (every update), security, restart, packrat (a
	// release: Version) or packrat-previous (go back).
	What    string `json:"what"`
	Version string `json:"version,omitempty"`
	// Revision is the review's (system and security installs): the job
	// checks it again once it has downloaded the package lists (#172).
	Revision string `json:"revision,omitempty"`
}

// longJob: the jobs an automatic update and a restart wait for: scrubs,
// checks, syncs, rebuilds, backups, sync jobs, file copies and SMART tests.
func longJob(j *Job) bool {
	switch j.Kind {
	case "scrub", "trim", "check", "sync", "disk", "restic", "restic-check", "restic-unlock", "restic-restore", "restic-copy", "restic-test", "replication", "rsync", "copy", "smart":
		return true
	}
	return false
}

func (r *Runner) longRunning(self int64) string {
	active, err := r.Store.Active()
	if err != nil {
		return "the job list can't be read"
	}
	for _, a := range active {
		if a.ID != self && a.State == Running && longJob(a) {
			return fmt.Sprintf("%s (job %d)", a.Title, a.ID)
		}
	}
	return ""
}

// apt: this system updates with apt (Debian), not dnf.
func (r *Runner) apt() bool {
	rc := r.Updates.RefreshCmd()
	return len(rc) > 0 && rc[0] == "apt-get"
}

func (r *Runner) newUpdateJob(what string, auto bool) (*Job, error) {
	return r.newUpdateJobV(what, "", auto)
}

func (r *Runner) newUpdateJobV(what, ver string, auto bool) (*Job, error) {
	if r.Updates == nil {
		return nil, inputErr("updates aren't available")
	}
	j := &Job{Kind: "update", Task: "update-" + what, Pool: "system", PoolName: "system", Disks: []string{"system packages"},
		State: Waiting, Progress: -1, Params: map[string]string{"what": what}, Due: r.now()}
	if auto {
		j.Params["auto"] = "1"
	}
	stamp := r.now().Format("20060102-150405")
	j.Params["backup"] = sys.EtcBackupFile(stamp)
	guard := "# then the kernel and ZFS guard: a new kernel becomes the boot default only once its ZFS module works"
	switch what {
	case "system", "security":
		cmd := r.Updates.UpgradeCmd(what == "security")
		if cmd == nil {
			return nil, inputErr("system updates aren't supported on this platform yet")
		}
		j.Title = map[string]string{"system": "System updates", "security": "Security updates"}[what]
		j.Commands = []string{strings.Join(sys.EtcBackupCmd(j.Params["backup"]), " "), strings.Join(cmd, " "), guard}
		if rc := r.Updates.RefreshCmd(); rc != nil {
			j.Commands = []string{j.Commands[0], strings.Join(rc, " "), j.Commands[1], guard}
			if r.apt() && (what == "security" || auto) {
				j.Commands = append([]string{"# security updates only: apt upgrades with this system's security-archive entries as its only sources (copied to /etc/packrat/apt-security.list and apt-security.d/security.sources first)"}, j.Commands...)
			}
		}
		if r.tarMissing(context.Background()) {
			// a minimal install has no tar, which copies /etc (#137)
			j.Commands = append([]string{strings.Join(sys.TarInstallCmd, " ") + "   # to copy /etc"}, j.Commands...)
		}
		if auto {
			j.Title = "Security updates (automatic)"
			j.Commands = append([]string{"# skipped if a scrub, sync, rebuild or backup is running; nothing to install: nothing runs"}, j.Commands...)
			if r.Updates.RestartInWindow() {
				j.Commands = append(j.Commands, "systemctl reboot   # only if a restart is needed, no long job runs and the window is still open")
			}
		}
	case "packrat":
		if ver == "" {
			return nil, inputErr("which Packrat release?")
		}
		j.Params["version"] = ver
		j.Title = "Packrat " + ver
		j.Commands = []string{"# download packratd and pkr " + ver + " from the release feed; check the signature of release.json and each file's sha256",
			"# replace them where they are installed (the old ones are kept as packratd.previous and pkr.previous)",
			strings.Join(sys.RestartSelfCmd, " ") + "   # running jobs carry on in their own units"}
		if pkg := r.Updates.ReleaseInstall(); pkg == "rpm" || pkg == "deb" {
			j.Commands = []string{"# download Packrat " + ver + "'s ." + pkg + " from the release feed; check the signature of release.json and the package's sha256",
				strings.Join(packageCmdShown(pkg, false), " ") + "   # in its own unit",
				"# the package restarts packratd; running jobs carry on in their own units"}
		}
		if auto {
			j.Title += " (automatic)"
		}
	case "packrat-previous":
		j.Title = "Go back to the previous Packrat"
		if ver != "" {
			j.Params["target"] = ver
		}
		j.Commands = []string{"# put packratd.previous and pkr.previous back", strings.Join(sys.RestartSelfCmd, " ")}
		if pkg := r.Updates.ReleaseInstall(); pkg == "rpm" || pkg == "deb" {
			j.Commands = []string{"# download the previous release's ." + pkg + " from the release feed; check the signature of release.json and the package's sha256",
				strings.Join(packageCmdShown(pkg, true), " ") + "   # in its own unit",
				"# the package restarts packratd"}
		}
	case "restart":
		j.Title = "Restart"
		j.Commands = []string{"# wait until no scrub, sync, rebuild or backup runs", "systemctl reboot"}
		if auto {
			j.Title = "Restart (maintenance window)"
		}
	case "shutdown":
		j.Title = "Shut down"
		j.Commands = []string{"# wait until no scrub, sync, rebuild or backup runs", "systemctl poweroff"}
	default:
		return nil, inputErr("install system, security, packrat, packrat-previous, restart or shutdown, not %q", what)
	}
	return j, nil
}

// PrepareUpdate is the job an update request would queue, not saved:
// what the review shows.
func (r *Runner) PrepareUpdate(what string) (*Job, error) { return r.newUpdateJob(what, false) }

// PrepareRelease is the job installing a Packrat release would queue.
func (r *Runner) PrepareRelease(what, ver string) (*Job, error) {
	return r.newUpdateJobV(what, ver, false)
}

// Wake makes the runner look at its jobs now instead of at its next tick
// (a release install that just ended).
func (r *Runner) Wake() { r.wake() }

// ActiveUpdate returns the update job that is waiting or running, if any.
func (r *Runner) ActiveUpdate() *Job {
	active, _ := r.Store.Active()
	for _, a := range active {
		if a.Kind == "update" {
			return a
		}
	}
	return nil
}

// SubmitUpdate queues an update or a restart.
func (r *Runner) SubmitUpdate(ctx context.Context, q UpdateRequest, user string) (*Job, error) {
	j, err := r.newUpdateJobV(q.What, q.Version, false)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	active, err := r.Store.Active()
	if err != nil {
		return nil, err
	}
	for _, a := range active {
		if a.Kind == "update" {
			return nil, inputErr("%s is already %s (job %d)", a.Title, a.State, a.ID)
		}
	}
	if q.What == "shutdown" {
		if busy := r.longRunning(0); busy != "" {
			return nil, inputErr("%s is running: shutting down would stop it. Wait for it, or cancel it", busy)
		}
	}
	if q.What == "restart" {
		if busy := r.longRunning(0); busy != "" {
			return nil, inputErr("%s is running: a restart would stop it. Wait for it, cancel it, or restart in the maintenance window", busy)
		}
	}
	if user == "local" {
		user = "pkr on the NAS"
	}
	j.By, j.Due = user, r.now()
	if q.Revision != "" {
		j.Params["revision"] = q.Revision
	}
	j.logf(r.now(), "Asked for by "+user)
	if err := r.Store.Save(j); err != nil {
		return nil, err
	}
	go r.wake()
	return j, nil
}

func (r *Runner) updateStart(ctx context.Context, j *Job) error {
	now := r.now()
	auto := j.Params["auto"] == "1"
	// Automatic work runs only inside its window: a job queued late (after
	// packratd was down) or held up behind another update waits for the
	// next one (#108).
	if auto {
		if _, open := r.Updates.WindowEnd(now); !open {
			// (a restart asked for stays asked: the next window does it)
			j.finish(now, Skipped, "idle", "Skipped: the maintenance window closed before it could start · next window")
			return nil
		}
	}
	switch j.Params["what"] {
	case "restart", "shutdown":
		return r.updateRestartWait(ctx, j)
	case "rollback":
		return r.updateUnit(ctx, j, "rollback")
	case "packrat", "packrat-previous":
		v := j.Params["version"]
		// a queued automatic release installs only if automatic releases
		// still offer that version when it starts (#265): turned off, or a
		// newer one waiting, it's skipped
		if auto && j.Params["what"] == "packrat" && r.Updates.AutoRelease() != v {
			j.finish(now, Skipped, "idle", "Skipped: automatic Packrat releases no longer install "+v)
			return nil
		}
		if v == "" {
			v = "previous"
		}
		j.Step, j.Progress, j.ProgressText = "release", -1, "Starting"
		j.logf(now, "Installing "+strings.TrimPrefix(j.Title, "Go back to the "))
		return r.Updates.ReleaseStart(ctx, v)
	}
	if auto {
		if busy := r.longRunning(j.ID); busy != "" {
			j.finish(now, Skipped, "idle", "Skipped: "+busy+" is running · next window")
			return nil
		}
		if !r.Updates.AutoSecurity() {
			return r.updateAfterInstall(ctx, j, false) // only a restart waited for this window
		}
		n, err := r.Updates.Pending(ctx, true)
		if err != nil {
			return fmt.Errorf("checking for security updates: %w", err)
		}
		if n == 0 {
			j.logf(now, "No security updates")
			return r.updateAfterInstall(ctx, j, false)
		}
		j.logf(now, fmt.Sprintf("%d packages have security updates", n))
	}
	j.Params["history_before"] = strconv.Itoa(r.Updates.HistoryID(ctx))
	if r.tarMissing(ctx) {
		return r.updateUnit(ctx, j, "tar") // then the copy of /etc (#137)
	}
	return r.updateUnit(ctx, j, "backup")
}

// tarMissing: a minimal install has no tar, and the copy of /etc needs it
// (#137, a brand new AlmaLinux system).
func (r *Runner) tarMissing(ctx context.Context) bool {
	_, err := r.Host.Run(ctx, "tar", "--version")
	return sys.IsNotInstalled(err)
}

// packageCmdShown is the package install command a review shows (the
// file's name is known only once it's downloaded).
func packageCmdShown(pkg string, downgrade bool) []string {
	return sys.PackageInstallCmd(sys.ReleaseDir+"/packrat…."+pkg, downgrade)
}

var updateLabel = map[string]string{"release": "Installing the release", "package": "Installing the package", "tar": "Installing tar (to copy /etc)", "backup": "Backing up /etc", "refresh": "Downloading the package lists", "upgrade": "Installing updates", "restart": "Waiting to restart", "reboot": "Restarting", "poweroff": "Shutting down"}

func (r *Runner) updateUnit(ctx context.Context, j *Job, step string) error {
	var cmd, args []string
	desc := fmt.Sprintf("Packrat job %d: %s · system", j.ID, step)
	j.Step, j.Unit = step, sys.JobUnit(j.ID, step)
	switch step {
	case "tar":
		cmd = sys.TarInstallCmd
		args = sys.JobUnitArgs(j.Unit, desc, cmd)
		j.Progress = 1
	case "backup":
		cmd = sys.EtcBackupCmd(j.Params["backup"])
		args = sys.JobUnitArgsPrivate(j.Unit, desc, cmd)
		j.Progress = 2
		// a fresh install has no backup folder yet, and tar can't make it (#137)
		if _, err := r.Host.Run(ctx, "mkdir", "-p", sys.EtcBackupDir); err != nil {
			return fmt.Errorf("making %s: %w", sys.EtcBackupDir, err)
		}
	case "refresh":
		cmd = r.Updates.RefreshCmd()
		args = sys.JobUnitArgs(j.Unit, desc, cmd)
		j.Progress = 3
	case "upgrade":
		security := j.Params["what"] == "security" || j.Params["auto"] == "1"
		if err := r.Updates.PrepareUpgrade(ctx, security); err != nil {
			j.finish(r.now(), Failed, "error", err.Error()+". Nothing was installed")
			return nil
		}
		cmd = r.Updates.UpgradeCmd(security)
		args = sys.JobUnitArgs(j.Unit, desc, cmd)
		j.Progress = 5
	case "package":
		cmd = strings.Fields(j.Params["package_cmd"])
		args = sys.JobUnitArgs(j.Unit, desc, cmd)
		j.Progress = -1
	}
	j.ProgressText = updateLabel[step]
	j.logf(r.now(), "$ "+strings.Join(cmd, " ")+"   (unit "+j.Unit+")")
	j.Launching = j.Unit
	if r.Store != nil {
		if err := r.Store.Save(j); err != nil {
			return err
		}
	}
	_, err := r.Host.Run(ctx, "systemd-run", args...)
	if err != nil {
		if loaded, _ := r.unitLoaded(ctx, j.Unit); loaded {
			j.logf(r.now(), j.Unit+" is already running: following it")
			err = nil
		}
	}
	j.Launching = ""
	return err
}

var (
	reDnfStep    = regexp.MustCompile(`^\s+(Installing|Upgrading|Cleanup|Running scriptlet|Verifying|Erasing|Obsoleting|Reinstalling|Downgrading)\s*:\s*(\S+)\s+(\d+)/(\d+)\s*$`)
	reDnfGet     = regexp.MustCompile(`^\((\d+)/(\d+)\): (\S+)`)
	reDnfSummary = regexp.MustCompile(`^(Install|Upgrade|Remove|Downgrade|Reinstall)\s+(\d+) Packages?`)
	// dnf5 (Fedora): " Upgrading: 4 packages"; "[2/4] curl-… 100% |"
	// downloads; "[ 3/10] Upgrading libcurl-…" transaction steps
	reDnf5Summary = regexp.MustCompile(`^\s+(Installing|Upgrading|Removing|Downgrading|Reinstalling):\s+(\d+) packages?\s*$`)
	reDnf5Line    = regexp.MustCompile(`^\[\s*(\d+)/(\d+)\]\s+(\S+)(?:\s+(\S+))?`)
	reDnf5Name    = regexp.MustCompile(`^(.+?)-[0-9]`)
	dnf5Count     = map[string]string{"Installing": "Install", "Upgrading": "Upgrade", "Removing": "Remove", "Downgrading": "Downgrade", "Reinstalling": "Reinstall"}
)

// dnf5Name is the package name in a dnf5 step ("libcurl-0:8.21.0-13.f",
// "ima-evm-utils-libs-0", cut to its column's width).
func dnf5Name(s string) string {
	if m := reDnf5Name.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return s
}

// dnfProgress reads dnf's output: downloads are the first 30%, the
// transaction (install, then verify) the rest.
func dnfProgress(lines []string) (pct float64, text string, counts map[string]int) {
	counts = map[string]int{}
	pct = 5
	inTransaction := false
	for _, l := range lines {
		if m := reDnfSummary.FindStringSubmatch(l); m != nil {
			counts[m[1]], _ = strconv.Atoi(m[2])
			continue
		}
		if m := reDnf5Summary.FindStringSubmatch(l); m != nil {
			counts[dnf5Count[m[1]]], _ = strconv.Atoi(m[2])
			continue
		}
		if strings.HasPrefix(l, "Running transaction") {
			inTransaction = true
			continue
		}
		if m := reDnf5Line.FindStringSubmatch(l); m != nil {
			a, _ := strconv.Atoi(m[1])
			b, _ := strconv.Atoi(m[2])
			if b == 0 || m[3] == "Total" {
				continue
			}
			if !inTransaction {
				pct, text = 5+25*float64(a)/float64(b), fmt.Sprintf("Downloading %d of %d", a, b)
			} else if m[3] == "Verify" || m[3] == "Prepare" {
				pct, text = 30, "Preparing"
			} else {
				pct, text = 30+69*float64(a)/float64(b), fmt.Sprintf("Installing %d of %d · %s", a, b, dnf5Name(m[4]))
			}
			continue
		}
		if m := reDnfGet.FindStringSubmatch(l); m != nil {
			a, _ := strconv.Atoi(m[1])
			b, _ := strconv.Atoi(m[2])
			if b > 0 {
				pct, text = 5+25*float64(a)/float64(b), fmt.Sprintf("Downloading %d of %d", a, b)
			}
			continue
		}
		if m := reDnfStep.FindStringSubmatch(l); m != nil {
			a, _ := strconv.Atoi(m[3])
			b, _ := strconv.Atoi(m[4])
			if b == 0 {
				continue
			}
			if m[1] == "Verifying" {
				pct, text = 90+9*float64(a)/float64(b), fmt.Sprintf("Verifying %d of %d", a, b)
			} else {
				pct, text = 30+60*float64(a)/float64(b), fmt.Sprintf("Installing %d of %d · %s", a, b, m[2])
			}
		}
	}
	return pct, text, counts
}

var (
	reAptSummary = regexp.MustCompile(`^(\d+) upgraded, (\d+) newly installed, (\d+) to remove`)
	reAptGet     = regexp.MustCompile(`^Get:(\d+) `)
	reAptStep    = regexp.MustCompile(`^(Unpacking|Setting up) (\S+)`)
)

// aptProgress reads apt-get's output: downloads (Get:N) the first 30%,
// unpacking and setting up the rest; counts like dnfProgress's.
func aptProgress(lines []string) (pct float64, text string, counts map[string]int) {
	counts = map[string]int{}
	pct = 5
	total := 0
	steps := 0
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if m := reAptSummary.FindStringSubmatch(l); m != nil {
			up, _ := strconv.Atoi(m[1])
			nw, _ := strconv.Atoi(m[2])
			counts["Upgrade"], counts["Install"] = up, nw
			total = up + nw
			continue
		}
		if m := reAptGet.FindStringSubmatch(l); m != nil {
			a, _ := strconv.Atoi(m[1])
			if total > 0 {
				pct, text = 5+25*float64(min(a, total))/float64(total), fmt.Sprintf("Downloading %d of %d", min(a, total), total)
			}
			continue
		}
		if m := reAptStep.FindStringSubmatch(l); m != nil && total > 0 {
			steps++
			pct = 30 + 69*float64(min(steps, 2*total))/float64(2*total)
			text = fmt.Sprintf("%s %s", m[1], strings.SplitN(m[2], ":", 2)[0])
		}
	}
	return pct, text, counts
}

func (r *Runner) updatePoll(ctx context.Context, j *Job) error {
	switch j.Step {
	case "restart":
		return r.updateRestartWait(ctx, j)
	case "reboot", "poweroff":
		return r.updateRebooted(j)
	case "release":
		step, done, res, err := r.Updates.ReleaseProgress()
		now := r.now()
		switch {
		case !done && step == "":
			j.finish(now, Failed, "error", "packratd restarted during the install: check pkr update to see which version runs")
		case !done:
			if step != j.ProgressText {
				j.ProgressText = step
				j.logf(now, step)
			}
		case err != nil:
			j.finish(now, Failed, "error", err.Error())
		default:
			if cmd, was := r.Updates.ReleasePackageCmd(); cmd != nil {
				// a package install: dnf or apt installs it in its own
				// unit, which carries on when the package restarts packratd
				j.logf(now, res)
				j.Params["package_cmd"], j.Params["was"] = strings.Join(cmd, " "), was
				return r.updateUnit(ctx, j, "package")
			}
			j.finish(now, Done, "ok", res)
			r.Updates.RestartSelf() // a moment later: this job is saved first
		}
		return nil
	}
	running, status, err := r.unitState(ctx, j.Unit)
	if err != nil {
		return err
	}
	lines := r.unitOutput(ctx, j.Unit, false)
	if j.Step == "upgrade" {
		pct, text, _ := dnfProgress(lines)
		if r.apt() {
			pct, text, _ = aptProgress(lines)
		}
		if text != "" {
			j.Progress, j.ProgressText = pct, text
		}
	}
	if running {
		return nil
	}
	now := r.now()
	kept := lines
	if len(kept) > 150 {
		kept = append([]string{fmt.Sprintf("… (%d lines before)", len(kept)-150)}, kept[len(kept)-150:]...)
	}
	for _, l := range kept {
		j.Log = append(j.Log, "          "+l)
	}
	unit := j.Unit
	r.Host.Run(ctx, "systemctl", "stop", unit)         //nolint:errcheck
	r.Host.Run(ctx, "systemctl", "reset-failed", unit) //nolint:errcheck
	j.Unit = ""
	if j.State == Canceled {
		return nil
	}
	switch j.Step {
	case "tar":
		if status != 0 {
			j.finish(now, Failed, "error", fmt.Sprintf("Installing tar failed (dnf exit %d): see the log. Nothing was installed", status))
			return nil
		}
		j.logf(now, "tar installed")
		return r.updateUnit(ctx, j, "backup")
	case "backup":
		// tar exits 1 when a file changed while it was read: the copy is
		// complete, that file may be a moment old
		if status != 0 && status != 1 {
			j.finish(now, Failed, "error", fmt.Sprintf("Copying /etc failed (tar exit %d): nothing was installed", status))
			return nil
		}
		j.logf(now, "/etc copied to "+j.Params["backup"])
		if status == 1 {
			j.logf(now, "(a file in /etc changed while it was copied; the copy is complete)")
		}
		if r.Updates.RefreshCmd() != nil {
			return r.updateUnit(ctx, j, "refresh")
		}
		return r.updateUnit(ctx, j, "upgrade")
	case "refresh":
		if status != 0 {
			j.finish(now, Failed, "error", fmt.Sprintf("Downloading the package lists failed (%s exit %d): see the log. Nothing was installed; the copy of /etc is %s", strings.Join(r.Updates.RefreshCmd(), " "), status, j.Params["backup"]))
			return nil
		}
		if err := r.Updates.StillReviewed(ctx, j.Params["what"], j.Params["revision"]); err != nil {
			j.finish(now, Failed, "error", fmt.Sprintf("%s. Nothing was installed; the copy of /etc is %s", strings.TrimSuffix(err.Error(), "."), j.Params["backup"]))
			return nil
		}
		return r.updateUnit(ctx, j, "upgrade")
	case "package":
		tool := map[bool]string{true: "apt", false: "dnf"}[strings.Contains(j.Params["package_cmd"], "apt-get")]
		if status != 0 {
			j.finish(now, Failed, "error", fmt.Sprintf("%s couldn't install the package (exit %d): see the log. Packrat %s is still installed", tool, status, j.Params["was"]))
			return nil
		}
		r.Updates.ReleaseInstalled(j.Params["was"])
		target := j.Params["version"]
		if j.Params["what"] == "packrat-previous" {
			target = j.Params["target"]
			j.finish(now, Done, "ok", fmt.Sprintf("Went back to Packrat %s (was %s) · packratd restarts", target, j.Params["was"]))
		} else {
			j.finish(now, Done, "ok", fmt.Sprintf("Installed Packrat %s (was %s; going back installs %s's package again) · packratd restarts", target, j.Params["was"], j.Params["was"]))
		}
		// the package's own scripts restart packratd: this may already be
		// the new one; restart only an old one that is still running
		if target == "" || strings.TrimPrefix(version.Version, "v") != strings.TrimPrefix(target, "v") {
			r.Updates.RestartSelf()
		}
		return nil
	case "upgrade":
		// the counts are in the transaction summary near the start: a
		// big update writes more than the tail polling reads (dnf5 wrote
		// 3,600 lines for 170 packages and the result said "Nothing to
		// install"), so read the whole output once it ended
		all := r.unitOutputAll(ctx, unit)
		if len(all) < len(lines) {
			all = lines
		}
		_, _, counts := dnfProgress(all)
		apt := r.apt()
		if apt {
			_, _, counts = aptProgress(all)
		}
		if status != 0 {
			j.finish(now, Failed, "error", fmt.Sprintf("%s failed (exit %d): see the log. The copy of /etc is %s", map[bool]string{true: "apt-get upgrade", false: "dnf upgrade"}[apt], status, j.Params["backup"]))
			r.Updates.After(ctx) //nolint:errcheck // the guard still checks whatever kernel got installed
			return nil
		}
		n := counts["Upgrade"] + counts["Install"] + counts["Downgrade"] + counts["Reinstall"]
		res := fmt.Sprintf("Installed %d packages", n)
		switch n {
		case 0:
			res = "Nothing to install"
		case 1:
			res = "Installed 1 package"
		}
		if h := r.Updates.HistoryID(ctx); h > 0 && strconv.Itoa(h) != j.Params["history_before"] {
			j.Params["history"] = strconv.Itoa(h)
			res += r.Updates.HistoryNote(ctx, h)
		}
		j.Params["installed"] = strconv.Itoa(n)
		j.Params["result"] = res
		return r.updateAfterInstall(ctx, j, n > 0)
	}
	return nil
}

// updateAfterInstall runs the guard and decides about a restart.
func (r *Runner) updateAfterInstall(ctx context.Context, j *Job, installed bool) error {
	now := r.now()
	res := j.Params["result"]
	need, why := r.Updates.After(ctx)
	auto := j.Params["auto"] == "1"
	if res == "" {
		res = "No security updates"
	}
	if !need {
		if r.Updates.RestartAsked() {
			r.Updates.SetRestartAsked(false) // nothing needs it any more
		}
		outcome := "ok"
		if !installed && auto {
			outcome = "idle"
		}
		j.finish(now, Done, outcome, res)
		return nil
	}
	j.Params["restart_why"] = why
	switch {
	case j.Params["no_restart"] == "1":
		j.finish(now, Done, "ok", res+" · restart needed (the restart in the window was canceled): "+why)
	case auto && (r.Updates.RestartInWindow() || r.Updates.RestartAsked()):
		j.Params["result"] = res
		j.logf(now, "A restart is needed: "+why)
		return r.updateRestartWait(ctx, j)
	case !auto && r.Updates.RestartInWindow():
		r.Updates.SetRestartAsked(true)
		j.finish(now, Done, "ok", res+" · restart in the maintenance window: "+why)
	default:
		j.finish(now, Done, "ok", res+" · restart needed: "+why)
	}
	return nil
}

// updateRestartWait restarts (or shuts down) once no long job runs. An
// automatic job gives up when its window closes (the restart moves to the
// next one).
func (r *Runner) updateRestartWait(ctx context.Context, j *Job) error {
	now := r.now()
	step, verb, doing := "reboot", "restart", "restarting"
	j.Step, j.ProgressText = "restart", updateLabel["restart"]
	if j.Params["what"] == "shutdown" {
		step, verb, doing = "poweroff", "shutdown", "shutting down"
		j.ProgressText = "Waiting to shut down"
	}
	if j.Params["no_restart"] == "1" { // canceled (#105)
		res := j.Params["result"]
		if res != "" {
			res += " · "
		}
		j.finish(now, Done, "ok", res+"restart canceled")
		return nil
	}
	if j.Params["auto"] == "1" {
		if _, open := r.Updates.WindowEnd(now); !open {
			r.Updates.SetRestartAsked(true)
			res := strings.TrimSuffix(j.Params["result"], ".")
			if res != "" {
				res += " · "
			}
			j.finish(now, Done, "warn", res+"restart moved to the next window: a long job ran until the window closed")
			return nil
		}
	}
	if busy := r.longRunning(j.ID); busy != "" {
		if j.WaitingFor != busy {
			j.WaitingFor = busy
			j.logf(now, "Waiting for "+busy+" before "+doing)
		}
		return nil
	}
	j.WaitingFor = ""
	j.Params["boot_id"] = r.Updates.BootID()
	j.Step, j.ProgressText, j.Progress = step, updateLabel[step], 99
	j.Params["reboot_at"] = now.UTC().Format(time.RFC3339)
	r.Updates.SetRestartAsked(false)
	j.logf(now, "$ systemctl "+step)
	if r.Store != nil {
		if err := r.Store.Save(j); err != nil {
			return err
		}
	}
	if _, err := r.Host.Run(ctx, "systemctl", step); err != nil {
		j.Step = "restart"
		j.finish(r.now(), Failed, "error", "The "+verb+" failed: "+err.Error())
	}
	return nil
}

// updateRebooted ends a job once the machine has come back.
func (r *Runner) updateRebooted(j *Job) error {
	now := r.now()
	if id := r.Updates.BootID(); id != "" && id != j.Params["boot_id"] {
		res := j.Params["result"]
		if res != "" {
			res += " · "
		}
		if j.Step == "poweroff" {
			j.finish(now, Done, "ok", res+"shut down; the NAS is on again")
			return nil
		}
		j.finish(now, Done, "ok", res+"restarted")
		return nil
	}
	if at, err := time.Parse(time.RFC3339, j.Params["reboot_at"]); err == nil && now.Sub(at) > 15*time.Minute {
		what := "restart"
		if j.Step == "poweroff" {
			what = "shutdown"
		}
		j.finish(now, Failed, "error", "Asked for a "+what+" 15 minutes ago, but the machine is still running the same boot")
	}
	return nil
}

// CancelRestart drops restarts that are planned: a queued restart job, and
// the restart step of a queued or running update (its packages still
// install). It fails only when a restart is already under way (#105).
// Holding the runner's lock, it can't race the reboot: that happens in a
// tick, under the same lock.
func (r *Runner) CancelRestart(user string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var did []string
	if r.Updates != nil && r.Updates.RestartAsked() {
		r.Updates.SetRestartAsked(false)
		did = append(did, "the restart in the maintenance window")
	}
	active, err := r.Store.Active()
	if err != nil {
		return "", err
	}
	if user == "local" {
		user = "pkr on the NAS"
	}
	now := r.now()
	for _, j := range active {
		if j.Kind != "update" {
			continue
		}
		switch {
		case j.Step == "poweroff":
			return "", inputErr("the NAS is already shutting down (job %d)", j.ID)
		case j.Params["what"] == "shutdown":
			continue // not a restart: canceled as a job, if at all
		case j.Step == "reboot":
			return "", inputErr("the NAS is already restarting (job %d)", j.ID)
		case j.Params["what"] == "restart" && j.State == Waiting:
			j.finish(now, Canceled, "idle", "Canceled by "+user)
			did = append(did, fmt.Sprintf("dropped the queued restart (job %d)", j.ID))
		case j.Params["what"] == "restart" || j.Step == "restart":
			j.Params["no_restart"] = "1"
			res := j.Params["result"]
			if res != "" {
				res += " · "
			}
			j.finish(now, Done, "ok", res+"restart canceled by "+user)
			did = append(did, fmt.Sprintf("stopped the restart of job %d", j.ID))
		case j.Params["what"] == "system" || j.Params["what"] == "security":
			j.Params["no_restart"] = "1" // installs, then doesn't restart
			j.logf(now, "Restart canceled by "+user+": the update installs, then waits for a restart you start")
			did = append(did, fmt.Sprintf("job %d won't restart after it installs", j.ID))
		default:
			continue
		}
		if err := r.Store.Save(j); err != nil {
			return "", err
		}
	}
	if len(did) == 0 {
		return "No restart was planned.", nil
	}
	return "Restart canceled: " + strings.Join(did, "; ") + ".", nil
}

// RestartPlanned reports whether CancelRestart has something to cancel: a
// restart waiting for the window, a restart job queued or running (not yet
// rebooting), or an update that restarts in the window after it
// installs. The Restart… dialog offers cancel only then.
func (r *Runner) RestartPlanned() bool {
	if r.Updates != nil && r.Updates.RestartAsked() {
		return true
	}
	active, err := r.Store.Active()
	if err != nil {
		return false
	}
	for _, j := range active {
		if j.Kind != "update" || rebooting(j) || j.Params["what"] == "shutdown" || j.Params["no_restart"] == "1" {
			continue
		}
		if j.Params["what"] == "restart" || j.Step == "restart" {
			return true
		}
		// an update that restarts in the window after it installs (an
		// automatic one waits for it, a manual one asks for it)
		if (j.Params["what"] == "system" || j.Params["what"] == "security") && r.Updates != nil && r.Updates.RestartInWindow() {
			return true
		}
	}
	return false
}
