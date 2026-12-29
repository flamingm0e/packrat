package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/sys"
)

// Second copies and test restores (Phase 24 part 1): jobs whose one step is
// packratd itself (-copy-restic, -test-restore), like replication. A copy
// reserves both repositories; a test its plan's, and the job makes and
// removes its scratch folder.

// The lines those runs write besides their log (package restic).
const (
	runPruned = "pruned "
	runFailed = "didn't restore "
	runTested = "tested "
	runHolds  = "holds "
)

// CopyPool is the pool of a copy's jobs. The dot keeps it apart from a plan
// called copy-<name>.
func CopyPool(name string) string { return "restic-copy." + name }

func (r *Runner) reserveRepos(names ...string) []string {
	out := []string{}
	for _, n := range names {
		if where := r.Restic.RepoWhere(n); where != "" {
			out = append(out, "repository "+where)
		}
	}
	return out
}

func (r *Runner) newCopyJob(name string) (*Job, error) {
	rev := r.Restic.CopyRevision(name) // before the commands, as newReplJob
	title, cmds, err := r.Restic.PrepareCopy(name)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInput, strings.TrimPrefix(err.Error(), "invalid request: "))
	}
	from, to, plans := r.Restic.CopyEnds(name)
	params := map[string]string{"copy": name, "from": from, "repo": to, "plans": strings.Join(plans, ","), "rev": rev}
	return &Job{Revision: rev, Kind: "restic-copy", Task: "restic-copy", Pool: CopyPool(name), PoolName: name, Title: title, Disks: r.reserveRepos(from, to),
		State: Waiting, Progress: -1, Commands: cmds, Params: params}, nil
}

func (r *Runner) newTestJob(plan string) (*Job, error) {
	rev := r.Restic.Revision(plan)
	title, cmds, err := r.Restic.PrepareTest(plan)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInput, strings.TrimPrefix(err.Error(), "invalid request: "))
	}
	repo := r.Restic.PlanRepository(plan)
	return &Job{Revision: rev, Kind: "restic-test", Task: "restic-test", Pool: "restic-" + plan, PoolName: plan, Title: title, Disks: r.reserveRepos(repo),
		State: Waiting, Progress: -1, Commands: cmds, Params: map[string]string{"plan": plan, "repo": repo, "rev": rev}}, nil
}

// ownRun reports whether a job is one of these.
func ownRun(j *Job) bool { return j.Kind == "restic-copy" || j.Kind == "restic-test" }

// testStart makes the scratch folder, on the first place that takes it, and
// starts the test.
func (r *Runner) testStart(ctx context.Context, j *Job) error {
	rs, ok := r.Host.(sys.Restorer)
	if !ok {
		return errors.New("this host can't make scratch folders")
	}
	if r.Restic.Revision(j.Params["plan"]) != j.Params["rev"] {
		return errPlanChanged
	}
	var err error
	for _, mount := range r.Restic.TestPlaces(j.Params["plan"]) {
		stage := sys.RestoreStage(mount, j.ID)
		if err = rs.PrepareStage(stage); err == nil {
			j.Params["stage"] = stage
			break
		}
		j.logf(r.now(), "No scratch folder on "+mount+": "+err.Error())
	}
	if err != nil {
		return fmt.Errorf("no place for the scratch folder: %w", err)
	}
	j.logf(r.now(), "Scratch folder "+j.Params["stage"]+" (root only)")
	if err := r.ownRunStep(ctx, j); err != nil {
		return errors.New(err.Error() + r.restoreClean(j))
	}
	return nil
}

// ownRunStep starts the unit of a copy or a test.
func (r *Runner) ownRunStep(ctx context.Context, j *Job) error {
	if j.Kind == "restic-test" {
		if r.Restic.Revision(j.Params["plan"]) != j.Params["rev"] {
			return errPlanChanged
		}
		return r.resticUnit(ctx, j, "testrestore", sys.TestRunCmd(j.Params["plan"], j.Params["rev"], j.Params["stage"]), "")
	}
	if r.Restic.CopyRevision(j.Params["copy"]) != j.Params["rev"] {
		return errPlanChanged
	}
	// decided now, not when it was queued: the job has the repository to
	// itself, and one before it may have pruned it
	return r.resticUnit(ctx, j, "secondcopy", sys.CopyRunCmd(j.Params["copy"], j.Params["rev"], r.Restic.CopyPruneDue(j.Params["copy"])), "")
}

func (r *Runner) ownRunPoll(ctx context.Context, j *Job) error {
	running, status, err := r.unitState(ctx, j.Unit)
	if err != nil {
		return err
	}
	var kept, warnings, failed []string
	result, pct := "", -1.0
	holds := map[string]time.Time{}
	noted := false
	for _, l := range r.unitOutput(ctx, j.Unit, false) {
		if s, ok := strings.CutPrefix(l, replProgress); ok {
			if v, err := strconv.ParseFloat(s, 64); err == nil {
				pct = v
			}
			continue
		}
		if s, ok := strings.CutPrefix(l, replResult); ok {
			result = s
			continue
		}
		if s, ok := strings.CutPrefix(l, runHolds); ok && j.Kind == "restic-copy" {
			plan, at, _ := strings.Cut(s, " ")
			if t, err := time.Parse(time.RFC3339, at); err == nil {
				holds[plan] = t
			}
			noted = true
			continue
		}
		if s, ok := strings.CutPrefix(l, runTested); ok {
			if f := strings.Fields(s); len(f) == 4 {
				j.Params["snapshot"], j.Params["files"], j.Params["bytes"], j.Params["failed_count"] = f[0], f[1], f[2], f[3]
			}
			continue
		}
		if s, ok := strings.CutPrefix(l, replWarning); ok {
			warnings = append(warnings, s)
		}
		if s, ok := strings.CutPrefix(l, runFailed); ok {
			failed = append(failed, s)
		}
		if s, ok := strings.CutPrefix(l, runPruned); ok && j.Kind == "restic-copy" && s == j.Params["repo"] {
			j.Params["pruned"] = s
		}
		kept = append(kept, l)
	}
	if running {
		if pct >= 0 {
			j.Progress, j.ProgressText = pct, fmt.Sprintf("%s · %.0f%%", resticLabel[j.Step], pct)
		}
		return nil
	}
	now := r.now()
	if len(kept) > 160 {
		kept = append([]string{fmt.Sprintf("… (%d lines before)", len(kept)-160)}, kept[len(kept)-160:]...)
	}
	for _, l := range kept {
		j.Log = append(j.Log, "          "+l)
	}
	r.Host.Run(ctx, "systemctl", "stop", j.Unit)         //nolint:errcheck
	r.Host.Run(ctx, "systemctl", "reset-failed", j.Unit) //nolint:errcheck
	j.Unit, j.ETA = "", ""
	r.Restic.ForgetRepo(j.Params["repo"])
	left := r.restoreClean(j) // a test's scratch folder; nothing for a copy
	if j.State == Canceled {
		return nil
	}
	if len(failed) > 0 {
		b, _ := json.Marshal(failed)
		j.Params["failed"] = string(b)
	}
	if status != 0 || result == "" {
		why := "it was cut short, as after a restart of the NAS"
		for i := len(kept) - 1; i >= 0 && status != -1; i-- {
			if s, ok := strings.CutPrefix(kept[i], "failed: "); ok {
				why = s
				break
			}
		}
		j.finish(now, Failed, "error", strings.ToUpper(why[:1])+why[1:]+left)
		return nil
	}
	if j.Kind == "restic-copy" {
		if !noted {
			holds = nil
		}
		r.copiedPlans(j, holds)
	}
	switch {
	case len(warnings) > 0 || left != "":
		j.finish(now, Done, "warn", strings.Join(append([]string{result}, warnings...), "; ")+left)
	default:
		j.finish(now, Done, "ok", result)
	}
	return nil
}

// copiedPlans notes what a copy's run brought over: what the last backups
// of its plans read, and how old the newest backup it holds of each is. holds
// has when those snapshots were taken (nil: not known). One made by the
// plan's last run counts from that run's end, as the plan itself does.
func (r *Runner) copiedPlans(j *Job, holds map[string]time.Time) {
	reads, lacks := []string{}, []string{}
	for _, p := range strings.Split(j.Params["plans"], ",") {
		if c, ok := r.Store.LastCopy("restic-"+p, "restic"); ok {
			for _, x := range c.Reads {
				if !slices.Contains(reads, x) {
					reads = append(reads, x)
				}
			}
			run := r.Store.lastCopyJob("restic-"+p, "restic")
			if at, ok := holds[p]; ok && run != nil && run.Started != nil && !at.Before(run.Started.Truncate(time.Second)) {
				holds[p] = c.At.UTC()
				if c.Partial {
					lacks = append(lacks, p)
				}
			}
		}
	}
	b, _ := json.Marshal(reads)
	j.Params["reads"] = string(b)
	if holds != nil {
		b, _ = json.Marshal(holds)
		j.Params["newest"] = string(b)
		b, _ = json.Marshal(lacks)
		j.Params["lacks"] = string(b)
	}
	if r.Ends != nil {
		_, j.Params["dest"] = r.Ends(j.Pool)
	}
	j.copied(false)
}

// copyAfter queues the copies that follow a plan's backup, once it made
// its snapshot. One that waits already takes this backup's snapshot too.
func (r *Runner) copyAfter(j *Job) {
	if r.Restic == nil || j.Kind != "restic" || j.Active() || j.State != Done || j.Params["copied"] == "" || r.Managing == nil || !r.Managing() {
		return
	}
	names := r.Restic.CopiesAfter(j.Params["plan"])
	if len(names) == 0 {
		return
	}
	active, err := r.Store.Active()
	if err != nil {
		slog.Warn("jobs: cannot queue copies", "after", j.Title, "err", err)
		return
	}
	for _, name := range names {
		if slices.ContainsFunc(active, func(a *Job) bool { return a.Kind == "restic-copy" && a.State == Waiting && a.PoolName == name }) {
			continue
		}
		slot := fmt.Sprintf("%s/after-%d", CopyPool(name), j.ID)
		if has, _ := r.Store.HasSlot(slot); has {
			continue
		}
		nj, err := r.newCopyJob(name)
		if err == nil {
			now := r.now()
			nj.Slot, nj.Due, nj.By = slot, now, "after "+j.PoolName
			nj.logf(now, fmt.Sprintf("Queued: the backup %s finished (job %d)", j.PoolName, j.ID))
			err = r.Store.Save(nj)
		}
		if err != nil {
			slog.Warn("jobs: cannot queue", "copy", name, "after", j.Title, "err", err)
		}
	}
}

// Tests returns a plan's last finished test restores, newest first.
func (s *Store) Tests(plan string, n int) ([]*Job, error) {
	return s.query(strings.Replace(lastFinishedSQL, "LIMIT 1", "LIMIT "+strconv.Itoa(n), 1), "restic-"+plan, "restic-test")
}
