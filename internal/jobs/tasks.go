package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/storage"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Host is what jobs need from the system.
type Host interface {
	sys.Runner
	sys.Writer
	sys.SysWriter
}

var (
	reScrubPct  = regexp.MustCompile(`([0-9.]+)% done`)
	reScrubToGo = regexp.MustCompile(`([0-9:]+|[0-9]+ days [0-9:]+) to go`)
	reIssued    = regexp.MustCompile(`([0-9.]+[KMGTP]?) issued`)
	reTotal     = regexp.MustCompile(`([0-9.]+[KMGTP]?) total`)
	reScrubDone = regexp.MustCompile(`scrub repaired (\S+) in (\S+) with (\d+) errors on (.+)$`)
	reScrubEnd  = regexp.MustCompile(` on (\w{3} \w{3} [ 0-9]\d [0-9:]{8} \d{4})`)
	reTrim      = regexp.MustCompile(`\((\d+)% trimmed, (started|completed) at`)
	reDiffCount = regexp.MustCompile(`^\s*(\d+) (equal|added|removed|updated|moved|copied|relocated|restored)\s*$`)
	reTag       = regexp.MustCompile(`^[a-z0-9_-]+:`)
)

// start begins a job's work. It returns quickly: the work itself runs in
// the kernel, the drive or a transient systemd unit, and poll follows it.
func (r *Runner) start(ctx context.Context, j *Job) error {
	now := r.now()
	switch j.Kind {
	case "scrub":
		if j.Engine == "snapraid" {
			return r.snapStart(ctx, j)
		}
		if j.Engine == "btrfs" {
			err := r.cmd(ctx, j, false, "btrfs", "scrub", "start", j.Params["mount"])
			if err != nil && strings.Contains(err.Error(), "already running") {
				j.logf(now, "A scrub is already running: following it")
				j.Params["following"] = "1"
				return nil
			}
			return err
		}
		err := r.cmd(ctx, j, false, "zpool", "scrub", j.PoolName)
		if err != nil && strings.Contains(err.Error(), "currently scrubbing") {
			j.logf(now, "A scrub is already running: following it")
			return nil
		}
		return err
	case "trim":
		err := r.cmd(ctx, j, false, "zpool", "trim", j.PoolName)
		switch {
		case err != nil && strings.Contains(err.Error(), "support trim"):
			j.finish(now, Skipped, "idle", "Not needed: no disk in the pool supports TRIM")
			return nil
		case err != nil && (strings.Contains(err.Error(), "currently trimming") || strings.Contains(err.Error(), "already in progress")):
			j.logf(now, "A TRIM is already running: following it")
			return nil
		}
		return err
	case "check":
		act := "/sys/block/" + j.Params["md"] + "/md/sync_action"
		cur, err := r.Host.ReadFile(act)
		if err != nil {
			return fmt.Errorf("array %s not found: %w", j.Params["md"], err)
		}
		if a := strings.TrimSpace(string(cur)); a != "idle" {
			if a == "check" && j.resuming {
				j.logf(now, "The check is already running: following it")
				return nil
			}
			return fmt.Errorf("the array is busy (%s)", a)
		}
		// what pollMD tells a check that was cut short by (#491)
		j.Params["boot"], j.Params["degraded"] = r.bootID(), r.mdDegraded(j.Params["md"])
		j.logf(now, "$ echo check > "+act)
		return r.Host.WriteSys(act, "check")
	case "sync":
		return r.snapStart(ctx, j)
	case "rsync":
		return r.rsyncStep(ctx, j, "rsync")
	case "copy":
		return r.copyStart(ctx, j)
	case "disk":
		return r.diskStart(ctx, j)
	case "restic":
		return r.resticStart(ctx, j)
	case "restic-check", "restic-unlock":
		return r.repoStart(ctx, j)
	case "restic-restore":
		return r.restoreStart(ctx, j)
	case "restic-copy":
		return r.ownRunStep(ctx, j)
	case "restic-test":
		return r.testStart(ctx, j)
	case "replication":
		return r.replStep(ctx, j)
	case "update":
		return r.updateStart(ctx, j)
	case "recovery":
		return r.recoveryPoll(j)
	case "snapshot":
		at, err := time.Parse(time.RFC3339, j.Params["at"])
		if err != nil {
			at = now
		}
		outcome, result, err := r.Snapshots.TakeReviewed(ctx, j.Params["plan"], j.Params["revision"], at, func(l string) { j.logf(r.now(), l) })
		if err != nil {
			return err
		}
		j.finish(r.now(), Done, outcome, result)
		return nil
	case "smart":
		dev := j.Params["dev"]
		if j.Task == "smart-short" {
			// Never wake a sleeping disk for a short test.
			if _, err := r.Host.Run(ctx, "smartctl", "-n", "standby", "-i", dev); err != nil {
				var ee *sys.ExitError
				if errors.As(err, &ee) && ee.Code == 2 {
					j.finish(now, Skipped, "idle", "Asleep: not woken for a short test")
					return nil
				}
			}
		}
		err := r.cmd(ctx, j, false, "smartctl", "-t", strings.TrimPrefix(j.Task, "smart-"), dev)
		if err != nil && j.resuming {
			// smartctl refuses while a test runs: ask the drive the way
			// polling does, and follow the test if one is running.
			polls, unav := j.Polls, j.Params["unavailable"]
			r.pollSMART(ctx, j) //nolint:errcheck
			j.Polls, j.Params["unavailable"] = polls, unav
			if j.Params["seen"] == "1" {
				j.logf(now, "The self-test is already running: following it")
				return nil
			}
		}
		return err
	}
	return fmt.Errorf("unknown job kind %q", j.Kind)
}

// cmd runs one command, logging it and its output.
func (r *Runner) cmd(ctx context.Context, j *Job, quiet bool, name string, args ...string) error {
	now := r.now()
	j.logf(now, "$ "+name+" "+strings.Join(args, " "))
	out, err := r.Host.Run(ctx, name, args...)
	if !quiet && len(strings.TrimSpace(string(out))) > 0 {
		j.logf(now, strings.TrimSpace(string(out)))
	}
	if err != nil {
		j.logf(now, err.Error())
	}
	return err
}

// poll checks a running job and updates its progress; it finishes the
// job when the work is over.
func (r *Runner) poll(ctx context.Context, j *Job) error {
	j.Polls++
	switch j.Kind {
	case "scrub":
		if j.Engine == "snapraid" {
			return r.snapPoll(ctx, j)
		}
		if j.Engine == "btrfs" {
			return r.pollBtrfsScrub(ctx, j)
		}
		return r.pollZFSScrub(ctx, j)
	case "trim":
		return r.pollTrim(ctx, j)
	case "check":
		return r.pollMD(j)
	case "sync":
		return r.snapPoll(ctx, j)
	case "smart":
		return r.pollSMART(ctx, j)
	case "rsync":
		return r.rsyncPoll(ctx, j)
	case "copy":
		return r.copyPoll(ctx, j)
	case "disk":
		return r.diskPoll(ctx, j)
	case "restic", "restic-check", "restic-unlock", "restic-restore", "restic-copy", "restic-test":
		return r.resticPoll(ctx, j)
	case "replication":
		return r.replPoll(ctx, j)
	case "update":
		return r.updatePoll(ctx, j)
	case "recovery":
		return r.recoveryPoll(j)
	}
	return nil
}

// cancel stops a running job.
func (r *Runner) cancel(ctx context.Context, j *Job) error {
	switch {
	case j.Unit != "":
		return r.cmd(ctx, j, true, "systemctl", "stop", j.Unit)
	case j.Kind == "scrub" && j.Engine == "btrfs":
		return r.cmd(ctx, j, false, "btrfs", "scrub", "cancel", j.Params["mount"])
	case j.Kind == "scrub":
		return r.cmd(ctx, j, false, "zpool", "scrub", "-s", j.PoolName)
	case j.Kind == "trim":
		return r.cmd(ctx, j, false, "zpool", "trim", "-s", j.PoolName)
	case j.Kind == "check":
		return r.Host.WriteSys("/sys/block/"+j.Params["md"]+"/md/sync_action", "idle")
	case j.Kind == "recovery":
		r.Recovery.Stop(j.ID)
		return nil
	case j.Kind == "smart":
		return r.cmd(ctx, j, false, "smartctl", "-X", j.Params["dev"])
	}
	return nil
}

// ---- Btrfs ------------------------------------------------------------------

var (
	reBtrScrubPct  = regexp.MustCompile(`^Bytes scrubbed:\s+(\S+)\s+\(([\d.]+)%\)`)
	reBtrScrubLeft = regexp.MustCompile(`^Time left:\s+(\S+)`)
	reBtrScrubTot  = regexp.MustCompile(`^Total to scrub:\s+(\S+)`)
)

// pollBtrfsScrub follows `btrfs scrub status` (the progress lines), and
// reads the error counters (-R) once it has ended.
func (r *Runner) pollBtrfsScrub(ctx context.Context, j *Job) error {
	mount := j.Params["mount"]
	out, err := r.Host.Run(ctx, "btrfs", "scrub", "status", mount)
	if err != nil {
		return err
	}
	st := storage.ParseBtrfsScrub(out)
	now := r.now()
	// a short scrub can end between start and the first poll; the status
	// then shows it ended. One that started before this job is not ours.
	if j.Params["following"] == "" && st.Started != nil && j.Started != nil && st.Started.Before(j.Started.Add(-time.Minute)) {
		if j.Polls > 3 {
			j.finish(now, Failed, "error", "The scrub didn't start (btrfs scrub status still shows the previous one)")
		}
		return nil
	}
	switch st.Status {
	case "running":
		total := ""
		for _, l := range strings.Split(string(out), "\n") {
			l = strings.TrimSpace(l)
			if m := reBtrScrubPct.FindStringSubmatch(l); m != nil {
				j.Progress, _ = strconv.ParseFloat(m[2], 64)
				j.ProgressText = fmt.Sprintf("%.0f%% · %s", j.Progress, m[1])
			}
			if m := reBtrScrubTot.FindStringSubmatch(l); m != nil {
				total = m[1]
			}
			if m := reBtrScrubLeft.FindStringSubmatch(l); m != nil {
				j.ETA = m[1] + " to go"
			}
		}
		if total != "" && j.ProgressText != "" {
			j.ProgressText += " of " + total
		}
	case "finished":
		raw, err := r.Host.Run(ctx, "btrfs", "scrub", "status", "-R", mount)
		if err != nil {
			return err
		}
		fin := storage.ParseBtrfsScrub(raw)
		res := fmt.Sprintf("%d errors · took %s", fin.Errors, fin.Duration)
		switch {
		case fin.Uncorrectable > 0:
			j.finish(now, Done, "error", fmt.Sprintf("%d errors, %d couldn't be repaired (no good copy) · took %s. See btrfs device stats and dmesg for the files", fin.Errors, fin.Uncorrectable, fin.Duration))
		case fin.Errors > 0:
			j.finish(now, Done, "warn", res+" · all repaired from the other copy")
		default:
			j.finish(now, Done, "ok", res)
		}
	case "aborted", "interrupted":
		j.finish(now, Canceled, "warn", fmt.Sprintf("The scrub stopped (%s) at %.0f%%", st.Status, max(j.Progress, 0)))
	default:
		if j.Polls > 3 {
			j.finish(now, Failed, "error", "The scrub ended without a result: btrfs scrub status says "+orNone(st.Status))
		}
	}
	return nil
}

// ---- ZFS --------------------------------------------------------------------

func (r *Runner) pollZFSScrub(ctx context.Context, j *Job) error {
	out, err := r.Host.Run(ctx, "zpool", "status", j.PoolName)
	if err != nil {
		return err
	}
	ps := storage.ParseZpoolStatus(out)
	if len(ps) == 0 {
		return fmt.Errorf("pool %s not found", j.PoolName)
	}
	scan := ps[0].Scan
	now := r.now()
	switch {
	case strings.Contains(scan, "scrub in progress") || strings.Contains(scan, "scrub paused"):
		if m := reScrubPct.FindStringSubmatch(scan); m != nil {
			j.Progress, _ = strconv.ParseFloat(m[1], 64)
		}
		j.ProgressText = fmt.Sprintf("%.0f%%", j.Progress)
		if a, b := reIssued.FindStringSubmatch(scan), reTotal.FindStringSubmatch(scan); a != nil && b != nil {
			j.ProgressText += " · " + a[1] + " of " + b[1]
		}
		j.ETA = ""
		if m := reScrubToGo.FindStringSubmatch(scan); m != nil {
			j.ETA = m[1] + " to go"
		}
		if strings.Contains(scan, "paused") {
			j.ProgressText += " · paused"
		}
	case strings.Contains(scan, "scrub canceled"):
		j.finish(now, Canceled, "warn", fmt.Sprintf("Canceled at %.0f%%", j.Progress))
	case strings.Contains(scan, "resilver"):
		// a resilver (a spare kicking in, a disk replaced) stops the scrub
		// and takes over the scan line (#62)
		j.finish(now, Canceled, "warn", fmt.Sprintf("Stopped at %.0f%% by a resilver (%s). Scrub again when it has finished.", j.Progress, scan))
	case !strings.Contains(scan, "scrub") && j.Polls > 3:
		j.finish(now, Failed, "error", "The scrub ended without a result: "+orNone(scan))
	case strings.Contains(scan, "scrub repaired"):
		if !r.endedAfterStart(scan, j) {
			return nil // still showing the previous scrub
		}
		m := reScrubDone.FindStringSubmatch(scan)
		if m == nil {
			j.finish(now, Done, "ok", scan)
			return nil
		}
		outcome := "ok"
		if m[3] != "0" || m[1] != "0B" {
			outcome = "warn"
		}
		j.finish(now, Done, outcome, fmt.Sprintf("%s errors · repaired %s · took %s", m[3], m[1], m[2]))
	}
	return nil
}

func orNone(s string) string {
	if s == "" {
		return "no scan line"
	}
	return s
}

// endedAfterStart reports whether a "scrub repaired … on <date>" line is
// about this job's scrub, not an earlier one. Short scrubs end within one
// poll, so after a few polls the newest line is taken as ours.
func (r *Runner) endedAfterStart(scan string, j *Job) bool {
	m := reScrubEnd.FindStringSubmatch(scan)
	if m == nil || j.Started == nil {
		return true
	}
	t, err := time.ParseInLocation("Mon Jan _2 15:04:05 2006", m[1], tz.Local())
	if err != nil {
		return true
	}
	return !t.Before(j.Started.Add(-2*time.Second)) || j.Polls > 3
}

func (r *Runner) pollTrim(ctx context.Context, j *Job) error {
	out, err := r.Host.Run(ctx, "zpool", "status", "-t", j.PoolName)
	if err != nil {
		return err
	}
	ms := reTrim.FindAllStringSubmatch(string(out), -1)
	running, low := false, 100
	for _, m := range ms {
		p, _ := strconv.Atoi(m[1])
		if m[2] == "started" {
			running = true
			low = min(low, p)
		}
	}
	if running {
		j.Progress = float64(low)
		j.ProgressText = fmt.Sprintf("%d%% trimmed", low)
		return nil
	}
	j.finish(r.now(), Done, "ok", fmt.Sprintf("%d disks trimmed", len(ms)))
	return nil
}

// ---- mdadm --------------------------------------------------------------------

// bootID tells one start of the NAS from the next ("" when it can't be read).
func (r *Runner) bootID() string {
	b, _ := r.Host.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(b))
}

// mdDegraded is how many disks the array is short of ("" when it can't be
// read, as on a RAID 0).
func (r *Runner) mdDegraded(md string) string {
	b, _ := r.Host.ReadFile("/sys/block/" + md + "/md/degraded")
	return strings.TrimSpace(string(b))
}

func (r *Runner) pollMD(j *Job) error {
	base := "/sys/block/" + j.Params["md"] + "/md/"
	act, err := r.Host.ReadFile(base + "sync_action")
	if err != nil {
		return err
	}
	action := strings.TrimSpace(string(act))
	if was, now := j.Params["boot"], r.bootID(); was != "" && now != "" && was != now {
		j.finish(r.now(), Failed, "error", "The check was cut short by a restart, so the array wasn't checked. Run it again")
		return nil
	}
	if was, _ := strconv.Atoi(j.Params["degraded"]); j.Params["degraded"] != "" {
		if n, err := strconv.Atoi(r.mdDegraded(j.Params["md"])); err == nil && n > was {
			j.finish(r.now(), Failed, "error", "A disk dropped out of the array during the check, which ended it")
			return nil
		}
	}
	if action == "recover" || action == "resync" || action == "reshape" {
		j.finish(r.now(), Failed, "error", "The check ended early: the array began a "+action+", so it wasn't checked")
		return nil
	}
	if action == "check" {
		if c, err := r.Host.ReadFile(base + "sync_completed"); err == nil {
			var a, b float64
			if n, _ := fmt.Sscanf(strings.TrimSpace(string(c)), "%f / %f", &a, &b); n == 2 && b > 0 {
				j.Progress = a / b * 100
				j.ProgressText = fmt.Sprintf("%.0f%% checked", j.Progress)
			}
		}
		return nil
	}
	mm, _ := r.Host.ReadFile(base + "mismatch_cnt")
	n := strings.TrimSpace(string(mm))
	outcome := "ok"
	if n != "0" && n != "" {
		outcome = "warn"
	}
	j.finish(r.now(), Done, outcome, n+" mismatches")
	return nil
}

// ---- SMART ----------------------------------------------------------------------

// ATA reports the self-test state with smartctl -c (ata_smart_data.self_test);
// NVMe in its self-test log (smartctl -l selftest: nvme_self_test_log).
type smartATA struct {
	ATA *struct {
		SelfTest *struct {
			Status *struct {
				Value            int    `json:"value"`
				String           string `json:"string"`
				RemainingPercent *int   `json:"remaining_percent"`
			} `json:"status"`
		} `json:"self_test"`
	} `json:"ata_smart_data"`
}

// smartATALog is `smartctl -A -l selftest --json`: the drive's hours and
// its self-test log, newest first.
type smartATALog struct {
	PowerOn *struct {
		Hours int `json:"hours"`
	} `json:"power_on_time"`
	Log *struct {
		Standard *struct {
			Table []struct {
				Type struct {
					Value int `json:"value"`
				} `json:"type"`
				Status struct {
					Passed bool `json:"passed"`
				} `json:"status"`
				Hours int `json:"lifetime_hours"`
			} `json:"table"`
		} `json:"standard"`
	} `json:"ata_smart_self_test_log"`
}

// ataTestLogged reports whether the drive's self-test log has a passed
// test of this kind (short or long) from the last hour of its power-on
// time: one Packrat never saw running but that did run.
func (r *Runner) ataTestLogged(ctx context.Context, dev, task string) bool {
	out, _ := r.Host.Run(ctx, "smartctl", "-A", "-l", "selftest", "--json", dev)
	var l smartATALog
	if json.Unmarshal(out, &l) != nil || l.PowerOn == nil || l.Log == nil || l.Log.Standard == nil || len(l.Log.Standard.Table) == 0 {
		return false
	}
	e := l.Log.Standard.Table[0]
	kind := map[string]int{"smart-short": 1, "smart-long": 2}[task] // offline or captive (+128)
	return e.Type.Value&0x7f == kind && e.Status.Passed && e.Hours <= l.PowerOn.Hours && l.PowerOn.Hours-e.Hours <= 1
}

type smartNVMe struct {
	Log *struct {
		Current *struct {
			Value int `json:"value"`
		} `json:"current_self_test_operation"`
		Completion *int `json:"current_self_test_completion_percent"`
		Table      []struct {
			Result struct {
				Value  int    `json:"value"`
				String string `json:"string"`
			} `json:"self_test_result"`
		} `json:"table"`
	} `json:"nvme_self_test_log"`
}

// pollSMART follows a self-test. A finished result only counts once the
// test was seen running, or after a few checks (a short test can end
// between two), so the previous test's result is never taken for this one.
func (r *Runner) pollSMART(ctx context.Context, j *Job) error {
	now := r.now()
	dev := j.Params["dev"]
	settled := j.Params["seen"] == "1" || j.Polls >= 3
	unavailable := func() error {
		n, _ := strconv.Atoi(j.Params["unavailable"])
		j.Params["unavailable"] = strconv.Itoa(n + 1)
		if n+1 >= 3 {
			j.finish(now, Failed, "error", "The drive doesn't report its self-test status")
		}
		return nil
	}
	if j.Params["proto"] == "NVMe" {
		out, _ := r.Host.Run(ctx, "smartctl", "-l", "selftest", "--json", dev)
		var n smartNVMe
		if json.Unmarshal(out, &n) != nil || n.Log == nil || n.Log.Current == nil {
			return unavailable()
		}
		if n.Log.Current.Value != 0 {
			j.Params["seen"] = "1"
			if c := n.Log.Completion; c != nil {
				j.Progress, j.ProgressText = float64(*c), fmt.Sprintf("%d%%", *c)
			}
			return nil
		}
		if !settled {
			return nil
		}
		if len(n.Log.Table) == 0 {
			return unavailable()
		}
		switch res := n.Log.Table[0].Result; {
		case res.Value == 0:
			j.finish(now, Done, "ok", "Passed")
		case res.Value >= 1 && res.Value <= 3:
			j.finish(now, Canceled, "warn", "Aborted: "+res.String)
		default:
			j.finish(now, Done, "error", "Failed: "+res.String)
		}
		return nil
	}
	out, _ := r.Host.Run(ctx, "smartctl", "-c", "--json", dev)
	var a smartATA
	if json.Unmarshal(out, &a) != nil || a.ATA == nil || a.ATA.SelfTest == nil || a.ATA.SelfTest.Status == nil {
		return unavailable()
	}
	st := a.ATA.SelfTest.Status
	if st.Value>>4 == 15 { // 0xF_: in progress
		j.Params["seen"] = "1"
		if st.RemainingPercent != nil {
			j.Progress, j.ProgressText = float64(100-*st.RemainingPercent), fmt.Sprintf("%d%%", 100-*st.RemainingPercent)
		}
		return nil
	}
	if !settled {
		return nil
	}
	switch {
	case st.Value == 0 && j.Params["seen"] != "1" && !r.ataTestLogged(ctx, dev, j.Task):
		// 0 also means no self-test has ever run: never seen running and
		// not in the drive's log, it may not have started (#165)
		j.finish(now, Failed, "warn", "Not confirmed: the drive reports no self-test from this run (it may not have started one)")
	case st.Value == 0:
		j.finish(now, Done, "ok", "Passed")
	case st.Value>>4 == 1 || st.Value>>4 == 2:
		j.finish(now, Canceled, "warn", "Aborted")
	default:
		j.finish(now, Done, "error", "Failed: "+st.String)
	}
	return nil
}

// ---- SnapRAID ---------------------------------------------------------------------

// snapStart checks the array is all there, then starts the first step:
// diff for a sync (the guard), scrub for a scrub on its own.
func (r *Runner) snapStart(ctx context.Context, j *Job) error {
	now := r.now()
	if recs, err := r.Config.Pools(); err == nil {
		for _, rec := range recs {
			// With maintenance off or waiting the record doesn't say
			// read-only (#438): until the first sync after an import, the
			// data disks' mounts do.
			if rec.ID == j.Pool && (rec.Maintenance == "read-only" || (rec.ParityReadOnly && r.stillReadOnly(rec))) {
				j.finish(now, Skipped, "warn", "The pool was imported read-only: mount its data disks read-write first (nothing was changed)")
				return nil
			}
		}
	}
	if problem, err := r.checkDisks(ctx, j, true); err != nil {
		return err
	} else if problem != "" {
		j.finish(now, Skipped, "error", problem+": skipped to protect the parity")
		return nil
	}
	if j.Kind == "sync" && !j.Force {
		if why, err := r.unrebuilt(j); err != nil {
			return err
		} else if why != "" {
			j.finish(now, Skipped, "error", why)
			return nil
		}
	}
	if j.Kind == "sync" && j.Params["parity_ro"] == "1" {
		if err := r.parityRW(ctx, j); err != nil {
			return fmt.Errorf("switching parity to read-write: %w", err)
		}
	}
	if j.Kind == "scrub" {
		return r.snapStep(ctx, j, "scrub")
	}
	return r.snapStep(ctx, j, "diff")
}

func (r *Runner) snapArgs(j *Job, step string) []string {
	a := []string{"-c", j.Params["conf"]}
	if step != "diff" {
		a = append(a, "--gui", "--log", ">&1") // machine-readable progress
	} else if r.DiffLog != "" {
		a = append(a, "--log", r.DiffLog) // the counts, safe from the journal's limits
	}
	switch step {
	case "scrub":
		return append(a, "scrub", "-p", orDef(j.Params["percent"], "8"), "-o", orDef(j.Params["older"], "10"))
	default:
		return append(a, step)
	}
}

func orDef(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func (r *Runner) snapStep(ctx context.Context, j *Job, step string) error {
	if j.Kind == "disk" {
		if err := r.verifyBridge(ctx, j); err != nil {
			return err
		}
	}
	j.Step = step
	j.Unit = sys.JobUnit(j.ID, step)
	j.Progress, j.ProgressText = -1, map[string]string{"diff": "Checking what changed", "sync": "Syncing", "scrub": "Scrubbing"}[step]
	args := sys.JobUnitArgs(j.Unit, fmt.Sprintf("Packrat job %d: snapraid %s · %s", j.ID, step, j.PoolName), append([]string{"snapraid"}, r.snapArgs(j, step)...))
	j.logf(r.now(), "$ snapraid "+strings.Join(r.snapArgs(j, step), " ")+"   (unit "+j.Unit+")")
	j.Launching = j.Unit
	if r.Store != nil {
		if err := r.Store.Save(j); err != nil {
			return err
		}
	}
	_, err := r.Host.Run(ctx, "systemd-run", args...)
	if err != nil {
		// Started already (by packratd before a restart): follow it.
		if r.followable(ctx, j.Unit) {
			j.logf(r.now(), j.Unit+" is already running: following it")
			err = nil
		}
	}
	j.Launching = ""
	return err
}

// unitLoaded reports whether a unit exists: running, or exited and kept
// (job units have RemainAfterExit).
func (r *Runner) unitLoaded(ctx context.Context, unit string) (bool, error) {
	out, err := r.Host.Run(ctx, "systemctl", "show", unit, "-p", "LoadState,ActiveState")
	if err != nil {
		return false, err
	}
	s := string(out)
	return strings.Contains(s, "LoadState=loaded") && !strings.Contains(s, "ActiveState=inactive"), nil
}

// followable reports whether a unit systemd-run refused to start is there
// because it was started before (a restart of packratd), and not because
// starting it just failed: that leaves a failed unit behind too.
func (r *Runner) followable(ctx context.Context, unit string) bool {
	if loaded, _ := r.unitLoaded(ctx, unit); !loaded {
		return false
	}
	running, status, err := r.unitState(ctx, unit)
	return err != nil || running || status != -1
}

// resume picks up a job packratd was starting when it stopped: its work
// may be running, or may never have started.
func (r *Runner) resume(ctx context.Context, j *Job) {
	now := r.now()
	if j.Unit != "" {
		loaded, err := r.unitLoaded(ctx, j.Unit)
		switch {
		case err != nil:
			j.logf(now, "checking "+j.Unit+": "+err.Error())
			return // try again next tick
		case loaded:
			j.logf(now, "packratd restarted while starting "+j.Unit+": it is running, following it")
			j.Launching = ""
			return
		}
		if j.Kind == "disk" {
			j.logf(now, "packratd restarted before "+j.Unit+" started: starting that step again")
			j.Unit = ""
			if err := r.diskStart(ctx, j); err != nil {
				r.diskFail(ctx, j, err.Error())
			}
			j.Launching = ""
			return
		}
		if j.Kind == "update" {
			j.logf(now, "packratd restarted before "+j.Unit+" started: starting "+j.Step+" again")
			if err := r.updateUnit(ctx, j, j.Step); err != nil {
				j.finish(r.now(), Failed, "error", err.Error())
			}
			j.Launching = ""
			return
		}
		if j.Kind == "copy" {
			j.logf(now, "packratd restarted before "+j.Unit+" started: starting it again")
			if err := r.copyStart(ctx, j); err != nil {
				j.finish(r.now(), Failed, "error", err.Error())
			}
			j.Launching = ""
			return
		}
		if j.Kind == "replication" {
			j.logf(now, "packratd restarted before "+j.Unit+" started: starting it again")
			if err := r.replStep(ctx, j); err != nil {
				j.finish(r.now(), Failed, "error", err.Error())
			}
			j.Launching = ""
			return
		}
		if j.Kind == "rsync" || strings.HasPrefix(j.Kind, "restic") {
			j.logf(now, "packratd restarted before "+j.Unit+" started: starting "+j.Step+" again")
			step := r.rsyncStep
			if j.Kind != "rsync" {
				step = r.resticStep
			}
			if appsStep(j.Step) {
				step = r.appsUnit
			}
			if err := step(ctx, j, j.Step); err != nil {
				left := ""
				if j.Kind == "restic-restore" || j.Kind == "restic-test" {
					left = r.restoreClean(j) // nothing runs (#370)
				}
				j.finish(r.now(), Failed, "error", err.Error()+left)
			}
			j.Launching = ""
			return
		}
		j.logf(now, "packratd restarted before "+j.Unit+" started: starting snapraid "+j.Step+" again")
		if j.Step == "sync" {
			if problem, err := r.checkDisks(ctx, j, false); err != nil || problem != "" {
				if err != nil {
					problem = "couldn't read the mount table: " + err.Error()
				}
				j.Unit, j.Launching = "", ""
				j.finish(now, Skipped, "error", problem+": not synced, to protect the parity")
				return
			}
		}
		r.nextStep(ctx, j, j.Step) //nolint:errcheck // ends the job itself on failure
		j.Launching = ""
		return
	}
	j.logf(now, "packratd restarted while starting this job: starting it again (work already running is followed)")
	j.resuming = true
	if err := r.start(ctx, j); err != nil {
		r.startFailed(ctx, j, err)
	}
	j.resuming, j.Launching = false, ""
}

// unitState reads a job unit: running, or exited with a status.
func (r *Runner) unitState(ctx context.Context, unit string) (running bool, status int, err error) {
	out, err := r.Host.Run(ctx, "systemctl", "show", unit, "-p", "ActiveState,SubState,ExecMainStatus")
	if err != nil {
		return false, 0, err
	}
	kv := map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			kv[k] = v
		}
	}
	switch {
	case kv["ActiveState"] == "active" && kv["SubState"] == "running", kv["ActiveState"] == "activating", kv["ActiveState"] == "deactivating":
		return true, 0, nil
	case kv["ActiveState"] == "inactive" && kv["SubState"] == "dead" && kv["ExecMainStatus"] == "0":
		return false, -1, nil // gone: never started, or collected
	case kv["ActiveState"] == "failed" && (kv["ExecMainStatus"] == "0" || kv["ExecMainStatus"] == ""):
		// systemd couldn't start it (a missing environment file, no
		// memory to fork), or stopped it: a 0 here is no success
		return false, -1, nil
	}
	status, _ = strconv.Atoi(kv["ExecMainStatus"])
	return false, status, nil
}

// unitLog returns a unit's output: snapraid's own lines plus its
// run:pos progress tags (other --gui tags and systemd's notes dropped).
func (r *Runner) unitLog(ctx context.Context, unit string) []string {
	return r.unitOutput(ctx, unit, true)
}

// unitOutput is a unit's output; snapraid drops snapraid's --gui tags
// (other tools' "name: message" lines, such as rsync's errors, stay).
func (r *Runner) unitOutput(ctx context.Context, unit string, snapraid bool) []string {
	out, _ := r.Host.Run(ctx, "journalctl", "-u", unit, "-o", "cat", "--no-pager", "-n", "2000")
	return unitLines(string(out), unit, snapraid)
}

// unitOutputAll is a unit's whole output (an ended update's counts).
func (r *Runner) unitOutputAll(ctx context.Context, unit string) []string {
	out, _ := r.Host.Run(ctx, "journalctl", "-u", unit, "-o", "cat", "--no-pager")
	return unitLines(string(out), unit, false)
}

func unitLines(out, unit string, snapraid bool) []string {
	var l []string
	for _, s := range strings.Split(strings.ReplaceAll(out, "\r", "\n"), "\n") {
		s = strings.TrimRight(s, " ")
		switch {
		case s == "", strings.HasPrefix(s, unit+":"), strings.HasPrefix(s, "Started "), strings.HasPrefix(s, "Stopped "):
		case snapraid && reTag.MatchString(s) && !strings.HasPrefix(s, "run:pos:"):
		default:
			l = append(l, s)
		}
	}
	return l
}

// logLines drops the progress tags kept for polling (snapraid's run:…,
// a replication's "progress N", a share's access job's "progress N%" and "sofar 1.2 GiB").
func logLines(lines []string) []string {
	var out []string
	for _, l := range lines {
		if strings.HasPrefix(l, "run:") || reReplProgress.MatchString(l) {
			continue
		}
		out = append(out, l)
	}
	return out
}

var reReplProgress = regexp.MustCompile(`^(progress [0-9]+(\.[0-9]+)?%?|sofar [0-9.]+ [KMGTP]?i?B)$`)

func minutes(m int) string {
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %02d min", m/60, m%60)
}

func (r *Runner) snapPoll(ctx context.Context, j *Job) error {
	running, status, err := r.unitState(ctx, j.Unit)
	if err != nil {
		return err
	}
	lines := r.unitLog(ctx, j.Unit)
	if running {
		for i := len(lines) - 1; i >= 0; i-- {
			// run:pos:<block>:<count>:<size>:<percent>:<eta min>:<MB/s>:<cpu>:<elapsed>
			if f := strings.Split(lines[i], ":"); len(f) >= 8 && f[0] == "run" && f[1] == "pos" {
				pct, _ := strconv.Atoi(f[5])
				eta, _ := strconv.Atoi(f[6])
				j.Progress = float64(pct)
				j.ProgressText = fmt.Sprintf("%s · %d%% · %s MB/s", map[string]string{"sync": "Syncing", "scrub": "Scrubbing"}[j.Step], pct, f[7])
				j.ETA = ""
				if eta > 0 {
					j.ETA = fmt.Sprintf("about %s left", minutes(eta))
				}
				break
			}
		}
		return nil
	}
	// The step ended: keep its output, clean up the unit.
	now := r.now()
	lines = logLines(lines)
	tail := lines
	if len(tail) > 120 {
		tail = append([]string{fmt.Sprintf("… (%d lines before)", len(lines)-120)}, tail[len(tail)-120:]...)
	}
	for _, l := range tail {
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
	case "diff":
		if status != 0 && status != 2 {
			why := "a data disk may be missing or changed"
			if legacyContent(lines) {
				why = "its content file was written by SnapRAID 13 or older, which SnapRAID 15 can't read. Sync once with SnapRAID 14 (it upgrades the file), then go back to 15"
			}
			j.finish(now, Failed, "error", fmt.Sprintf("snapraid diff failed (exit %d): %s; nothing was synced", status, why))
			return nil
		}
		c, summary := diffCounts(lines)
		if fc, ok := r.diffLogCounts(ctx); ok {
			// snapraid's own log has the exact counts, however long the
			// listing was (#100)
			c, summary = fc, true
		}
		changed := c["added"] + c["removed"] + c["updated"] + c["moved"] + c["copied"] + c["relocated"] + c["restored"]
		if status == 2 && (!summary || changed == 0) {
			// exit 2 means "there are differences", but the counts are
			// missing from the log: never call that "nothing changed",
			// and never sync past the guard unseen (#63). Someone who
			// says "sync anyway" has decided without the guard (#100).
			if !j.Force {
				j.finish(now, Failed, "error", fmt.Sprintf("snapraid diff found differences, but its summary couldn't be read from the log (%d files listed as removed), so the guard can't tell how many files were removed: nothing was synced. Look at the changes with snapraid diff, then use Sync anyway (pkr pool sync --force)", c["removed"]))
				return nil
			}
			j.logf(now, "snapraid diff found differences, but its summary couldn't be read: syncing anyway, as asked")
			changed = max(changed, 1)
		}
		limit, _ := strconv.Atoi(j.Params["guard"])
		j.Params["changed"] = strconv.Itoa(changed)
		if c["removed"] > limit && !j.Force {
			j.finish(now, Skipped, "error", fmt.Sprintf("Skipped by the guard: %d files removed (limit %d)", c["removed"], limit))
			return nil
		}
		if changed == 0 && j.Params["bridge"] == "" {
			j.logf(now, "Nothing changed since the last sync")
			j.Params["insync"] = "1" // parity is current (LastSynced)
			r.forcedClear(j, now)
			if j.Params["scrub"] == "1" {
				return r.nextStep(ctx, j, "scrub")
			}
			j.finish(now, Done, "ok", "Nothing to sync")
			return nil
		}
		if !j.Force {
			why, err := r.unrebuilt(j)
			if err != nil {
				why = "couldn't read pools.toml: " + err.Error()
			}
			if why != "" {
				j.finish(now, Skipped, "error", why)
				return nil
			}
		}
		// The disks again, just before parity changes: one may have been
		// unmounted or swapped while diff ran.
		if problem, err := r.checkDisks(ctx, j, false); err != nil || problem != "" {
			if err != nil {
				problem = "couldn't read the mount table: " + err.Error()
			}
			j.finish(now, Skipped, "error", problem+": not synced, to protect the parity")
			return nil
		}
		j.logf(now, fmt.Sprintf("%d changed (%d removed, guard limit %d)%s: syncing", changed, c["removed"], limit, map[bool]string{true: ", run anyway", false: ""}[j.Force]))
		return r.nextStep(ctx, j, "sync")
	case "sync":
		if status != 0 {
			j.finish(now, Failed, "error", fmt.Sprintf("snapraid sync failed (exit %d)", status))
			return nil
		}
		j.Params["synced"] = "1"
		r.forcedClear(j, now)
		if j.Params["bridge"] != "" {
			_, at, err := diskSteps(j)
			if err != nil {
				return err
			}
			j.Params["at"] = strconv.Itoa(at + 1)
			j.Step = ""
			return r.diskNext(ctx, j)
		}
		if j.Params["scrub"] == "1" {
			return r.nextStep(ctx, j, "scrub")
		}
		j.finish(now, Done, "ok", j.Params["changed"]+" changed")
	case "scrub":
		res := "scrub " + j.Params["percent"] + "% ok"
		if j.Kind == "sync" {
			if j.Params["synced"] == "1" {
				res = j.Params["changed"] + " changed · " + res
			} else {
				res = "Nothing to sync · " + res
			}
		}
		if status == -1 {
			was := ""
			if j.Params["synced"] == "1" {
				was = j.Params["changed"] + " changed · "
			}
			j.finish(now, Done, "warn", was+"scrub was cut short (did the NAS restart?): no problems were reported. The next one goes on with the oldest blocks")
			return nil
		}
		if status != 0 {
			j.finish(now, Done, "error", fmt.Sprintf("snapraid scrub found problems (exit %d): see the log", status))
			return nil
		}
		j.finish(now, Done, "ok", res)
	}
	return nil
}

// legacyContent: SnapRAID 15 refused a content file from 13 or older
// ("Legacy content format is no longer supported"); 14 upgrades it.
func legacyContent(lines []string) bool {
	return slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, "Legacy content format") })
}

// diffCounts reads snapraid diff's summary, and whether it was there. The
// removed count is at least the number of "remove " lines seen.
func diffCounts(lines []string) (map[string]int, bool) {
	c := map[string]int{}
	found, removes := false, 0
	for _, l := range lines {
		if m := reDiffCount.FindStringSubmatch(l); m != nil {
			c[m[2]], _ = strconv.Atoi(m[1])
			found = true
		} else if strings.HasPrefix(l, "remove ") {
			removes++
		}
	}
	c["removed"] = max(c["removed"], removes)
	return c, found
}

var reDiffTag = regexp.MustCompile(`^summary:(equal|added|removed|updated|moved|copied|relocated|restored):(\d+)$`)

// diffLogCounts reads the counts from the end of snapraid diff's log
// file. ok only when the log is complete (it ends with summary:exit).
func (r *Runner) diffLogCounts(ctx context.Context) (map[string]int, bool) {
	if r.DiffLog == "" {
		return nil, false
	}
	out, err := r.Host.Run(ctx, "tail", "-n", "40", r.DiffLog)
	if err != nil {
		return nil, false
	}
	c := map[string]int{}
	done := false
	for _, l := range strings.Split(string(out), "\n") {
		l = strings.TrimSpace(l)
		if m := reDiffTag.FindStringSubmatch(l); m != nil {
			c[m[1]], _ = strconv.Atoi(m[2])
		}
		done = done || strings.HasPrefix(l, "summary:exit:")
	}
	_, removed := c["removed"]
	return c, done && removed
}

// parityRW switches a SnapRAID pool's parity disks to read-write before
// its first sync: they were mounted read-only on import. It remounts
// them, takes "ro" out of their fstab lines (keeping a backup) and clears
// the pool's parity_read_only flag.
func (r *Runner) parityRW(ctx context.Context, j *Job) error {
	var dirs []string
	for _, d := range strings.Split(j.Params["dirs"], ",") {
		if name, dir, _ := strings.Cut(d, "="); strings.HasPrefix(name, "parity") {
			dirs = append(dirs, dir)
		}
	}
	for _, d := range dirs {
		if err := r.cmd(ctx, j, false, "mount", "-o", "remount,rw", d); err != nil {
			return err
		}
	}
	fstab, err := r.Host.ReadFile("/etc/fstab")
	if err != nil {
		return err
	}
	lines := strings.Split(string(fstab), "\n")
	changed := false
	for i, l := range lines {
		f := strings.Fields(l)
		if len(f) < 4 || strings.HasPrefix(f[0], "#") || !slices.Contains(dirs, path.Clean(f[1])) {
			continue
		}
		var opts []string
		for _, o := range strings.Split(f[3], ",") {
			if o != "ro" {
				opts = append(opts, o)
			}
		}
		if nu := strings.Join(opts, ","); nu != f[3] {
			lines[i] = strings.Replace(l, " "+f[3]+" ", " "+nu+" ", 1)
			changed = true
		}
	}
	if changed {
		backup := "/etc/packrat/backup/etc_fstab." + r.now().UTC().Format("20060102-150405")
		if err := r.Host.WriteFile(backup, fstab); err != nil {
			return err
		}
		if err := r.Host.WriteFile("/etc/fstab", []byte(strings.Join(lines, "\n"))); err != nil {
			return err
		}
		j.logf(r.now(), "~ /etc/fstab: parity disks mounted read-write from now on (backup "+backup+")")
	}
	recs, err := r.Config.Pools()
	if err != nil {
		return err
	}
	for _, rec := range recs {
		if rec.ID == j.Pool && rec.ParityReadOnly {
			rec.ParityReadOnly = false
			if err := r.Config.SavePool(rec); err != nil {
				return err
			}
		}
	}
	j.Params["parity_ro"] = ""
	return nil
}

// nextStep starts the next SnapRAID step, or ends the job cleanly when it
// can't: in read-only mode (switched while the job ran) nothing more may
// start, and a step that fails to launch is a failure with its reason,
// not a job left running against a unit that never started.
func (r *Runner) nextStep(ctx context.Context, j *Job, step string) error {
	now := r.now()
	if r.Managing != nil && !r.Managing() {
		j.Unit = ""
		j.finish(now, Canceled, "warn", "Stopped before snapraid "+step+": Packrat was switched to read-only mode")
		return nil
	}
	if err := r.snapStep(ctx, j, step); err != nil {
		j.Unit = ""
		j.finish(now, Failed, "error", "Couldn't start snapraid "+step+": "+err.Error())
	}
	return nil
}

// checkDisks makes sure every SnapRAID disk is mounted, and is the
// filesystem the pool record expects (by UUID): a different disk mounted
// on the same folder would otherwise look like one whose files were all
// deleted or replaced, and sync would rewrite parity to match it.
// A disk without a recorded UUID (pools managed before Packrat recorded
// them) is learned on the first check, when learn is set.
func (r *Runner) checkDisks(ctx context.Context, j *Job, learn bool) (string, error) {
	mounts, err := storage.Mounts(ctx, r.Host)
	if err != nil {
		return "", err
	}
	want := map[string]string{}
	for _, kv := range strings.Split(j.Params["ids"], ",") {
		if dir, id, ok := strings.Cut(kv, "="); ok {
			want[dir] = id
		}
	}
	var learned []config.PoolDisk
	for _, d := range strings.Split(j.Params["dirs"], ",") {
		name, dir, _ := strings.Cut(d, "=")
		if dir == "" {
			continue
		}
		mt, ok := mounts[dir]
		if !ok {
			return fmt.Sprintf("%s (%s) is not mounted", name, dir), nil
		}
		switch exp := want[dir]; {
		case exp != "" && !strings.EqualFold(exp, mt.UUID):
			got := mt.UUID
			if got == "" {
				got = "none"
			}
			return fmt.Sprintf("%s (%s) is a different filesystem than expected (%s, UUID %s; expected UUID %s)", name, dir, mt.Source, got, exp), nil
		case exp == "" && mt.UUID != "" && learn:
			learned = append(learned, config.PoolDisk{Label: name, Dir: dir, UUID: mt.UUID})
		}
	}
	if len(learned) > 0 && r.Config != nil {
		pools, err := r.Config.Pools()
		if err == nil {
			for _, p := range pools {
				if p.ID != j.Pool {
					continue
				}
				for _, l := range learned {
					p.Disks = slices.DeleteFunc(p.Disks, func(d config.PoolDisk) bool { return d.Dir == l.Dir })
					p.Disks = append(p.Disks, l)
					j.logf(r.now(), fmt.Sprintf("Recorded %s (%s) as filesystem %s: from now on, maintenance runs only with this disk there", l.Label, l.Dir, l.UUID))
					if j.Params["ids"] != "" {
						j.Params["ids"] += ","
					}
					j.Params["ids"] += l.Dir + "=" + l.UUID
				}
				err = r.Config.SavePool(p)
			}
		}
		if err != nil {
			return "", fmt.Errorf("recording the disks: %w", err)
		}
	}
	return "", nil
}
