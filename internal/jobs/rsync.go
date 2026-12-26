package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/sys"
)

// Syncer is what rsync sync jobs need (package syncs).
type Syncer interface {
	// Due lists each enabled, scheduled job's latest slot in (from, to].
	Due(from, to time.Time) ([]SnapshotSlot, error)
	// Title is a run's title, as Prepare gives it, without reading any disk.
	Title(name string) string
	// Prepare is a run's title, what it does, and the parameters it keeps.
	Prepare(name string, at time.Time) (string, []string, map[string]string, error)
	// Command is the rsync command the run executes.
	Command(params map[string]string) ([]string, error)
	// Finished runs after rsync succeeded; it returns a command that
	// removes old versions (run as a second step), or nil. complete: every
	// file was copied; when some vanished (rsync exit 24), no old version
	// is removed (#387).
	Finished(ctx context.Context, params map[string]string, complete bool, logf func(string)) ([]string, string, error)
}

// newRsyncJob is one run of a sync job. It reserves no disk, like
// snapshot runs; Pool holds "rsync-<name>" so a job is never queued twice.
func (r *Runner) newRsyncJob(name string, at time.Time) (*Job, error) {
	title, cmds, params, err := r.Syncs.Prepare(name, at)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInput, strings.TrimPrefix(err.Error(), "invalid request: "))
	}
	// The revision is what a manual run must have been shown (#381): an
	// rclone job's command, an rsync job's settings (its shape), so a run
	// reviewed before an edit (deletion turned on, another end) is refused.
	rev := params["args"]
	if params["tool"] != "rclone" {
		rev = params["shape"]
	}
	r.copies("rsync-"+name, params)
	return &Job{Revision: rev, Kind: "rsync", Task: "rsync", Pool: "rsync-" + name, PoolName: name, Title: title, Disks: []string{},
		State: Waiting, Progress: -1, Commands: cmds, Params: params}, nil
}

// rsyncStep starts a step (rsync, prune) in a transient unit.
func (r *Runner) rsyncStep(ctx context.Context, j *Job, step string) error {
	var cmd []string
	if step == "rsync" {
		c, err := r.Syncs.Command(j.Params)
		if err != nil {
			return err
		}
		// Through env: started by systemd directly, /usr/bin/rsync enters
		// SELinux's rsync daemon domain (rsync_exec_t), which may not run
		// ssh. env (bin_t) keeps the unit's ordinary service domain.
		cmd = append([]string{"env"}, c...)
	} else if err := json.Unmarshal([]byte(j.Params["prune"]), &cmd); err != nil || len(cmd) == 0 {
		return fmt.Errorf("no versions to remove")
	}
	j.Step = step
	j.Unit = sys.JobUnit(j.ID, step)
	j.Progress, j.ProgressText = -1, stepLabel[step]
	desc := fmt.Sprintf("Packrat job %d: %s · %s", j.ID, step, j.PoolName)
	j.logf(r.now(), "$ "+strings.Join(cmd, " ")+"   (unit "+j.Unit+")")
	j.Launching = j.Unit
	if r.Store != nil {
		if err := r.Store.Save(j); err != nil {
			return err
		}
	}
	args := sys.JobUnitArgs(j.Unit, desc, cmd)
	if isRsync(cmd) {
		args = sys.JobUnitArgsOut(j.Unit, desc, cmd)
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

var stepLabel = map[string]string{"rsync": "Copying", "prune": "Removing old versions"}

// rclone --stats-one-line: "…NOTICE:   12.5 MiB / 100 MiB, 12%, 1.2 MiB/s, ETA 1m10s"
// (rclone 1.75 with -v labels the level "INFO+2:" instead of "NOTICE:")
var rcloneStats = regexp.MustCompile(`(?:NOTICE|INFO\+2):\s+(\S+ \S+) / (\S+ \S+), ([0-9]{1,3})%, ([^,]+/s), ETA (\S+)`)

// rsync --info=progress2: "  1,234,567  45%   12.34MB/s    0:01:02 (xfr#…)"
var progress2 = regexp.MustCompile(`^\s*([0-9,]+)\s+([0-9]{1,3})%\s+(\S+/s)\s+([0-9:]+)`)

// isRsync: a step's command is an rsync that reports its progress.
func isRsync(cmd []string) bool {
	return len(cmd) > 2 && cmd[0] == "env" && cmd[1] == "rsync" && slices.Contains(cmd, "--info=progress2")
}

func outLines(b []byte) []string {
	return strings.Split(strings.ReplaceAll(string(b), "\r", "\n"), "\n")
}

// rsyncTail is the end of a running rsync's progress (sys.JobOut).
func (r *Runner) rsyncTail(unit string) []string {
	b, err := r.Host.ReadTail(sys.JobOut(unit), 4096)
	if err != nil {
		return nil
	}
	return outLines(b)
}

// rsyncMessages is what else an rsync wrote there ("skipping non-regular
// file…"): it does so while it lists the files and at its end, so the
// middle of a long file isn't read.
func (r *Runner) rsyncMessages(unit string) []string {
	const n = 256 << 10
	head, err := r.Host.ReadHead(sys.JobOut(unit), n)
	if err != nil {
		return nil
	}
	lines := outLines(head)
	if len(head) == n {
		lines = lines[:len(lines)-1] // cut off
		if tail, err := r.Host.ReadTail(sys.JobOut(unit), n); err == nil {
			lines = append(lines, outLines(tail)[1:]...)
		}
	}
	var out []string
	for _, l := range lines {
		if l = strings.TrimRight(l, " "); l != "" && !progress2.MatchString(l) {
			out = append(out, l)
		}
	}
	return out
}

func (r *Runner) rsyncPoll(ctx context.Context, j *Job) error {
	running, status, err := r.unitState(ctx, j.Unit)
	if err != nil {
		return err
	}
	lines := r.unitOutput(ctx, j.Unit, false)
	if j.Params["tool"] == "rclone" {
		r.followLog(j, j.Unit, lines, !running) // rclone's lines as it goes
	} else if running {
		lines = append(lines, r.rsyncTail(j.Unit)...)
	} else {
		lines = append(r.rsyncMessages(j.Unit), lines...)
	}
	if running {
		for i := len(lines) - 1; i >= 0; i-- {
			if m := rcloneStats.FindStringSubmatch(lines[i]); m != nil {
				pct, _ := strconv.Atoi(m[3])
				j.Progress = float64(pct)
				j.ProgressText = fmt.Sprintf("%s · %d%% · %s of %s · %s", stepLabel[j.Step], pct, m[1], m[2], m[4])
				j.ETA = m[5] + " to go"
				break
			}
			if m := progress2.FindStringSubmatch(lines[i]); m != nil {
				pct, _ := strconv.Atoi(m[2])
				j.Progress = float64(pct)
				j.ProgressText = fmt.Sprintf("%s · %d%% · %s", stepLabel[j.Step], pct, m[3])
				break
			}
		}
		return nil
	}
	now := r.now()
	if j.Params["tool"] != "rclone" { // rclone's lines are in the log already
		var kept []string
		for _, l := range lines {
			if !progress2.MatchString(l) {
				kept = append(kept, l)
			}
		}
		if len(kept) > 120 {
			kept = append([]string{fmt.Sprintf("… (%d lines before)", len(kept)-120)}, kept[len(kept)-120:]...)
		}
		for _, l := range kept {
			j.Log = append(j.Log, "          "+l)
		}
	}
	unit := j.Unit
	r.Host.Run(ctx, "systemctl", "stop", unit)         //nolint:errcheck
	r.Host.Run(ctx, "systemctl", "reset-failed", unit) //nolint:errcheck
	os.Remove(sys.JobOut(unit))                        //nolint:errcheck
	j.Unit = ""
	if j.State == Canceled {
		return nil
	}
	switch j.Step {
	case "rsync":
		if j.Params["tool"] == "rclone" && status != 0 {
			last := ""
			for i := len(lines) - 1; i >= 0 && last == ""; i-- {
				if l := strings.TrimSpace(lines[i]); l != "" && !rcloneStats.MatchString(l) {
					last = l
				}
			}
			if strings.Contains(strings.Join(lines, "\n"), "max delete limit") || strings.Contains(strings.Join(lines, "\n"), "--max-delete") {
				j.finish(now, Failed, "error", "rclone stopped: this sync would delete more files than its guard allows. Look at the log, then raise the guard for one run if it's right")
				return nil
			}
			j.finish(now, Failed, "error", fmt.Sprintf("rclone failed (exit %d): %s", status, last))
			return nil
		}
		// 24: some source files vanished while copying (normal for live data)
		if j.Params["tool"] != "rclone" && status != 0 && status != 24 {
			j.finish(now, Failed, "error", fmt.Sprintf("rsync failed (exit %d): %s", status, rsyncExit[status]))
			return nil
		}
		prune, res, err := r.Syncs.Finished(ctx, j.Params, status == 0, func(l string) { j.logf(r.now(), l) })
		if err != nil {
			j.finish(now, Failed, "error", err.Error())
			return nil
		}
		outcome := "ok"
		if status == 24 {
			outcome, res = "warn", res+" (some files vanished while copying)"
		}
		j.Params["result"], j.Params["outcome"] = res, outcome
		if j.Params["first"] != "1" || j.Params["mode"] != "sync" { // that one is a dry run
			j.copied(false)
		}
		if prune != nil {
			b, _ := json.Marshal(prune)
			j.Params["prune"] = string(b)
			return r.rsyncStep(ctx, j, "prune")
		}
		j.finish(now, Done, outcome, res)
	case "prune":
		if status != 0 {
			j.finish(now, Done, "warn", j.Params["result"]+fmt.Sprintf("; removing old versions failed (exit %d)", status))
			return nil
		}
		j.finish(now, Done, j.Params["outcome"], j.Params["result"])
	}
	return nil
}

// rsyncExit explains rsync's common exit codes.
var rsyncExit = map[int]string{
	1: "syntax or usage error", 2: "protocol incompatibility", 3: "errors selecting files or folders", 5: "error starting the client-server protocol (check the address, key or password)",
	10: "error in socket I/O", 11: "error in file I/O (disk full?)", 12: "error in the rsync protocol data stream (connection lost?)", 23: "some files could not be copied (permissions?)",
	30: "timeout", 35: "timeout waiting for the daemon", 255: "SSH failed: check the address, port, user and that Packrat's key is in authorized_keys",
}
