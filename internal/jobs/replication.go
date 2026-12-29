package jobs

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"packrat/internal/sys"
)

// Replicator is what ZFS replication plans need (package replication).
type Replicator interface {
	// Due lists each enabled, scheduled plan's latest slot in (from, to].
	Due(from, to time.Time) ([]SnapshotSlot, error)
	// Prepare is a run's title and what it does.
	Prepare(name string) (string, []string, error)
	// Revision identifies the plan's settings ("" for no such plan).
	Revision(name string) string
	// Reserves names the copies a run writes.
	Reserves(name string) []string
	// Forget drops the plan's cached restore points.
	Forget(name string)
}

// The lines packratd -replicate writes besides its log (package
// replication: ProgressLine, ResultLine, WarningLine).
const (
	replProgress = "progress "
	replResult   = "result "
	replWarning  = "warning "
	replSent     = "sofar "
)

// newReplJob is a replication run: one unit running packratd -replicate,
// which pipes zfs send into zfs receive (owner, 2026-12-07). It reserves
// the copies it writes (Pool holds "repl-<name>"), and records the plan's
// revision: a plan edited before the run starts doesn't run (#145).
func (r *Runner) newReplJob(name string) (*Job, error) {
	// read before the commands: an edit in between leaves the older
	// revision, which is refused, never a newer one for older commands
	rev := r.Replication.Revision(name)
	title, cmds, err := r.Replication.Prepare(name)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInput, strings.TrimPrefix(err.Error(), "invalid request: "))
	}
	params := map[string]string{"plan": name, "rev": rev}
	r.copies("repl-"+name, params)
	return &Job{Revision: rev, Kind: "replication", Task: "replication", Pool: "repl-" + name, PoolName: name, Title: title, Disks: r.Replication.Reserves(name),
		State: Waiting, Progress: -1, Commands: cmds, Params: params}, nil
}

// BringBack is a replication job that goes the other way: a copy on a
// linked system comes back as a new dataset (Phase 20).
const BringBack = "bring-back"

// BackJob is a reviewed one.
type BackJob struct {
	System   string
	From     string // dataset@snapshot there
	As       string // the new dataset
	Commands []string
}

// SubmitBack queues it. Two into one dataset don't run at once.
func (r *Runner) SubmitBack(q BackJob, user string) (*Job, error) {
	if q.System == "" || q.From == "" || q.As == "" {
		return nil, inputErr("nothing to bring back")
	}
	if user == "local" {
		user = "pkr on the NAS"
	}
	ds, _, _ := strings.Cut(q.From, "@")
	j := &Job{Kind: "replication", Task: BringBack, Pool: "back-" + q.As, PoolName: q.As,
		Title: "Bring back · " + ds[strings.LastIndexByte(ds, '/')+1:] + " from " + q.System, Disks: []string{"replica " + q.As},
		State: Waiting, Progress: -1, Commands: q.Commands, Params: map[string]string{"system": q.System, "from": q.From, "as": q.As}, By: user, Due: r.now()}
	j.logf(r.now(), "Asked for by "+user)
	if err := r.saveBack(j); err != nil {
		return nil, err
	}
	r.wake() // takes r.mu itself
	return j, nil
}

func (r *Runner) saveBack(j *Job) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	active, err := r.Store.Active()
	if err != nil {
		return err
	}
	for _, a := range active {
		if a.Task == j.Task && a.Pool == j.Pool {
			return inputErr("%s is already %s (job %d)", a.Title, a.State, a.ID)
		}
	}
	return r.Store.Save(j)
}

func (r *Runner) replStep(ctx context.Context, j *Job) error {
	var cmd []string
	what, of := "Replicating", j.PoolName
	if j.Step = "replicate"; j.Task == BringBack {
		// the unit's name takes letters only; its description is short, and
		// a dataset's name may not be
		j.Step, what, of = "bringback", "Bringing back", "from "+j.Params["system"]
		cmd = sys.BackRunCmd(j.Params["system"], j.Params["from"], j.Params["as"])
	} else {
		rev := j.Params["rev"]
		if rev == "" || r.Replication.Revision(j.Params["plan"]) != rev {
			return errPlanChanged
		}
		cmd = sys.ReplRunCmd(j.Params["plan"], rev)
	}
	j.Unit = sys.JobUnit(j.ID, j.Step)
	j.Progress, j.ProgressText = -1, what
	j.logf(r.now(), "$ "+strings.Join(cmd, " ")+"   (unit "+j.Unit+")")
	j.Launching = j.Unit
	if r.Store != nil {
		if err := r.Store.Save(j); err != nil {
			return err
		}
	}
	_, err := r.Host.Run(ctx, "systemd-run", sys.JobUnitArgs(j.Unit, fmt.Sprintf("Packrat job %d: %s · %s", j.ID, j.Step, of), cmd)...)
	if err != nil {
		if loaded, _ := r.unitLoaded(ctx, j.Unit); loaded {
			j.logf(r.now(), j.Unit+" is already running: following it")
			err = nil
		}
	}
	j.Launching = ""
	return err
}

func (r *Runner) replPoll(ctx context.Context, j *Job) error {
	running, status, err := r.unitState(ctx, j.Unit)
	if err != nil {
		return err
	}
	lines := r.unitOutput(ctx, j.Unit, false)
	var kept, warnings []string
	result, sent := "", ""
	pct := -1.0
	for _, l := range lines {
		switch {
		case strings.HasPrefix(l, replProgress):
			if v, err := strconv.ParseFloat(strings.TrimPrefix(l, replProgress), 64); err == nil {
				pct = v
			}
			continue
		case strings.HasPrefix(l, replSent):
			sent, pct = strings.TrimPrefix(l, replSent), -1
			continue
		case strings.HasPrefix(l, replResult):
			result = strings.TrimPrefix(l, replResult)
			continue
		case strings.HasPrefix(l, replWarning):
			warnings = append(warnings, strings.TrimPrefix(l, replWarning))
		}
		kept = append(kept, l)
	}
	if running {
		if pct >= 0 {
			j.Progress = pct
			j.ProgressText = fmt.Sprintf("%s · %.0f%%", map[bool]string{true: "Bringing back", false: "Replicating"}[j.Task == BringBack], pct)
		} else if sent != "" {
			j.Progress, j.ProgressText = -1, "Replicating · "+sent+" sent"
		}
		return nil
	}
	now := r.now()
	if len(kept) > 120 {
		kept = append([]string{fmt.Sprintf("… (%d lines before)", len(kept)-120)}, kept[len(kept)-120:]...)
	}
	for _, l := range kept {
		j.Log = append(j.Log, "          "+l)
	}
	unit := j.Unit
	r.Host.Run(ctx, "systemctl", "stop", unit)         //nolint:errcheck
	r.Host.Run(ctx, "systemctl", "reset-failed", unit) //nolint:errcheck
	j.Unit, j.ETA = "", ""
	failed := "Replication failed"
	if j.Task == BringBack {
		failed = "Not brought back"
	} else {
		defer r.Replication.Forget(j.Params["plan"])
	}
	if j.State == Canceled {
		return nil
	}
	if status != 0 || result == "" {
		why := "see the log"
		for i := len(kept) - 1; i >= 0; i-- {
			if strings.HasPrefix(kept[i], "replication failed: ") {
				why = strings.TrimPrefix(kept[i], "replication failed: ")
				break
			}
		}
		j.finish(now, Failed, "error", fmt.Sprintf("%s (exit %d): %s", failed, status, why))
		return nil
	}
	if j.Task != BringBack {
		j.copied(false)
	}
	if len(warnings) > 0 {
		j.finish(now, Done, "warn", result+"; "+strings.Join(warnings, "; "))
		return nil
	}
	j.finish(now, Done, "ok", result)
	return nil
}
