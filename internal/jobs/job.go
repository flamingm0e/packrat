// Package jobs runs maintenance: ZFS scrub and TRIM, mdadm check,
// SnapRAID sync and scrub, SMART self-tests. A scheduler starts them from
// maintenance.toml; people start them with "run now". No two jobs use the
// same disk at once: a job whose disks are busy waits (design:
// 03-architecture.md, Jobs). History is kept in SQLite.
package jobs

import (
	"strings"
	"time"

	"packrat/internal/tz"
)

// Job states.
const (
	Waiting  = "waiting"
	Running  = "running"
	Done     = "done"
	Failed   = "failed"
	Canceled = "canceled"
	Skipped  = "skipped"
)

// Job is one run of a task.
// Dismissal is who dismissed a job from Needs attention, and when.
type Dismissal struct {
	By string    `json:"by"`
	At time.Time `json:"at"`
}

type Job struct {
	Revision string `json:"revision,omitempty"` // what a manual run must have been shown (reviewedTasks)
	ID       int64  `json:"id"`
	Kind     string `json:"kind"` // scrub, trim, check, sync, smart
	Task     string `json:"task"` // scrub, trim, check, sync, smart-short, smart-long
	Pool     string `json:"pool,omitempty"`
	PoolName string `json:"pool_name,omitempty"`
	Engine   string `json:"engine,omitempty"`
	Disk     string `json:"disk,omitempty"` // SMART tests
	Title    string `json:"title"`
	// Disks are the disks the job reads (or tests): no other job may use
	// them at the same time.
	Disks []string `json:"disks"`

	State        string     `json:"state"`
	Outcome      string     `json:"outcome,omitempty"` // ok, warn, error, idle
	Result       string     `json:"result,omitempty"`
	Progress     float64    `json:"progress"` // 0–100; -1 unknown
	ProgressText string     `json:"progress_text,omitempty"`
	ETA          string     `json:"eta,omitempty"`
	WaitingFor   string     `json:"waiting_for,omitempty"`
	By           string     `json:"by"` // "schedule" or the user who asked
	Slot         string     `json:"slot,omitempty"`
	Due          time.Time  `json:"due"`
	Started      *time.Time `json:"started,omitempty"`
	Finished     *time.Time `json:"finished,omitempty"`
	Force        bool       `json:"force,omitempty"` // SnapRAID: sync despite the guard, once
	// Dismissed: someone dismissed it from Needs attention (owner,
	// 2026-12-11); it stays in the history with its log.
	Dismissed *Dismissal `json:"dismissed,omitempty"`
	// Commands is what the job runs, shown before and while it runs.
	Commands []string `json:"commands"`
	Log      []string `json:"log,omitempty"`

	Step   string            `json:"step,omitempty"` // SnapRAID: diff, sync, scrub
	Unit   string            `json:"unit,omitempty"` // the step's transient systemd unit
	Params map[string]string `json:"params,omitempty"`
	// Launching is set (and saved) before the job's work is started, and
	// cleared once it has: the unit name for a SnapRAID step, else
	// "start". A job still launching after a restart is resumed: followed
	// if its work is running, started again if it never began.
	Launching string `json:"launching,omitempty"`
	resuming  bool
	// Polls counts progress checks. It is saved with the job (the runner
	// reloads jobs from the database every tick).
	Polls int `json:"polls,omitempty"`
	// PollErrors counts progress checks in a row that failed; at
	// maxPollErrors the job ends instead of holding its disks forever.
	PollErrors int `json:"poll_errors,omitempty"`
}

// Active reports whether the job is waiting or running.
func (j *Job) Active() bool { return j.State == Waiting || j.State == Running }

// logf appends a timestamped line to the job's log (at most 1000 lines:
// the first 30, then the newest).
func (j *Job) logf(now time.Time, line string) {
	for _, l := range strings.Split(strings.TrimRight(line, "\n"), "\n") {
		j.Log = append(j.Log, now.In(tz.Local()).Format("15:04:05")+"  "+l)
	}
	// bounded, but the start (what ran) always stays: the head, a marker,
	// and the newest lines
	const max, head = 1000, 30
	if len(j.Log) > max {
		j.Log = append(append(append([]string{}, j.Log[:head]...), "          …"), j.Log[len(j.Log)-(max-head-1):]...)
	}
}

func (j *Job) finish(now time.Time, state, outcome, result string) {
	j.State, j.Outcome, j.Result = state, outcome, result
	j.Finished = &now
	j.WaitingFor, j.ETA = "", ""
	if state == Done {
		j.Progress = 100
	}
	if strings.HasPrefix(strings.ToLower(result), state) {
		j.logf(now, result)
	} else {
		j.logf(now, strings.ToUpper(state[:1])+state[1:]+": "+result)
	}
}

// Keep a pull and its linked backups mutually exclusive without
// reporting a synthetic disk in the job history.
// A plain rsync job reserves its own name: one run of it at a time, its
// pruning included, whether scheduled or started by hand (#305).
// A SnapRAID sync or rebuild and a copy on the same array reserve it: files
// written during a sync aren't protected by it. A scrub or check, which
// can take a day, doesn't (Phase 16).
func (j *Job) reservations() []string {
	if j.Kind == "copy" {
		var out []string
		for _, p := range splitLines(j.Params["snapraid"]) {
			out = append(out, arrayKey(p))
		}
		return out
	}
	if j.Engine == "snapraid" && (j.Kind == "sync" || j.Kind == "disk") && j.Pool != "" {
		return append(j.ownReservations(), arrayKey(j.Pool))
	}
	return j.ownReservations()
}

// arrayKey names a SnapRAID array by its record, as people read it in
// "Waiting for".
func arrayKey(id string) string { return "SnapRAID " + strings.TrimPrefix(id, "snapraid-") }

func (j *Job) ownReservations() []string {
	if j.Kind == "rsync" && j.Params["tool"] != "rclone" {
		return append(j.Disks[:len(j.Disks):len(j.Disks)], "rsync "+j.PoolName)
	}
	name := j.Params["after"]
	if j.Kind == "rsync" && j.Params["tool"] == "rclone" {
		name = j.PoolName
	}
	if name == "" {
		return j.Disks
	}
	return append(j.Disks[:len(j.Disks):len(j.Disks)], "rclone "+name)
}

func (j *Job) overlaps(busy map[string]string) string {
	for _, d := range j.reservations() {
		if why, ok := busy[d]; ok {
			return d + ": " + why
		}
	}
	return ""
}
