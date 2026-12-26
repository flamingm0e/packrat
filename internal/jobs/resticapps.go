package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"packrat/internal/appdata"
)

// A restic plan's run with stacks (Phase 18 part 3): stop the stacks that
// ask for it, take the snapshots, start the ones a snapshot is enough for,
// back up, start the others, delete the snapshots. Where it is, is saved in
// the job before each step, so a restart of packratd goes on from there.
// However the job ends (a failure, a cancel, a restart of the NAS), it stays
// open until the stacks run again: appsHold.

const (
	startTries = 15 // of docker compose start, 20 seconds apart: after a restart Docker takes a while
	startWait  = 20 * time.Second
)

func appsOf(j *Job) *appdata.Run {
	t := j.Params["apps"]
	if j.Kind != "restic" || t == "" {
		return nil
	}
	run := &appdata.Run{}
	if json.Unmarshal([]byte(t), run) != nil {
		return nil
	}
	return run
}

func setApps(j *Job, run *appdata.Run) {
	b, _ := json.Marshal(run)
	j.Params["apps"] = string(b)
}

// appsHurry: a stack is stopped, or soon will be.
func appsHurry(j *Job) bool {
	run := appsOf(j)
	return run != nil && j.State == Running && (run.Down() || run.Phase == "" || run.Phase == "snapshot")
}

// appsStep: j.Step stops or starts a stack: stopaa, startaaa (the stack's
// letters, then the try's).
func appsStep(step string) bool {
	return strings.HasPrefix(step, "stop") && len(step) == 6 || strings.HasPrefix(step, "start") && len(step) == 8
}

func letters(n int) string { return string(rune('a'+n/26%26)) + string(rune('a'+n%26)) }

// appsStart starts a run of a plan with stacks; false for any other.
func (r *Runner) appsStart(ctx context.Context, j *Job) (bool, error) {
	if appsOf(j) != nil {
		return true, r.appsNext(ctx, j) // packratd restarted meanwhile
	}
	if now := r.Restic.Revision(j.Params["plan"]); j.Params["rev"] != "" && now != j.Params["rev"] {
		return true, errPlanChanged // before anything stops
	}
	run, err := r.Restic.Apps(ctx, j.Params["plan"], j.ID)
	if run == nil || err != nil {
		return false, err
	}
	for _, l := range run.Log {
		j.logf(r.now(), l)
	}
	run.Log = nil
	setApps(j, run)
	return true, r.appsNext(ctx, j)
}

// appsNext goes on with a run, up to the next unit it has to wait for.
func (r *Runner) appsNext(ctx context.Context, j *Job) error {
	run := appsOf(j)
	stack := func(want func(appdata.Stop) bool) int { return slices.IndexFunc(run.Stacks, want) }
	for {
		switch run.Phase {
		case "":
			if i := stack(func(s appdata.Stop) bool { return s.State == "" }); i >= 0 {
				// down from here on: a stop that fails halfway is started again too
				run.Stacks[i].State = "down"
				setApps(j, run)
				return r.appsUnit(ctx, j, "stop"+letters(i))
			}
			run.Phase = "snapshot"
		case "snapshot":
			if err := r.takeSnaps(ctx, j, run); err != nil {
				return err
			}
			run.Phase = "early"
		case "early":
			if i := stack(func(s appdata.Stop) bool { return s.State == "down" && s.Early }); i >= 0 {
				return r.appsUnit(ctx, j, "start"+letters(i)+string(rune('a'+run.Stacks[i].Tries)))
			}
			run.Phase = "backup"
			setApps(j, run)
			return r.resticStep(ctx, j, "backup")
		case "backup": // it's over
			run.Phase = "late"
		case "late":
			if t, err := time.Parse(time.RFC3339, run.Retry); err == nil && r.now().Before(t) {
				setApps(j, run)
				return nil
			}
			if i := stack(func(s appdata.Stop) bool { return s.State == "down" }); i >= 0 {
				return r.appsUnit(ctx, j, "start"+letters(i)+string(rune('a'+run.Stacks[i].Tries)))
			}
			r.dropSnaps(ctx, j, run)
			run.Phase = "done"
			setApps(j, run)
			if end := run.End; end != nil {
				outcome, result := end.Outcome, end.Result
				if j.Params["apps_failed"] != "" {
					outcome, result = "error", result+". "+j.Params["apps_failed"]
				}
				j.finish(r.now(), end.State, outcome, result)
				return nil
			}
			if t := j.Params["apps_failed"]; t != "" {
				j.Params["result"], j.Params["outcome"] = j.Params["result"]+". "+t, "error"
			}
			return r.resticStep(ctx, j, "unlock")
		default:
			return fmt.Errorf("unknown phase %q", run.Phase)
		}
		setApps(j, run)
	}
}

// appsUnit runs docker compose stop or start for the stack a step names.
func (r *Runner) appsUnit(ctx context.Context, j *Job, step string) error {
	run := appsOf(j)
	i, start := stackAt(run, step)
	if i < 0 {
		return fmt.Errorf("unknown step %q", step)
	}
	s := run.Stacks[i]
	cmd := []string{"docker", "compose", "-p", s.Name}
	for _, f := range s.Files {
		cmd = append(cmd, "-f", f)
	}
	if start {
		cmd = append(append(cmd, "start"), s.Services...)
		j.ProgressText = "Starting " + s.Name + " again"
	} else {
		cmd = append(cmd, "stop")
		j.ProgressText = "Stopping " + s.Name
	}
	return r.resticUnit(ctx, j, step, cmd, "")
}

func stackAt(run *appdata.Run, step string) (i int, start bool) {
	l, start := strings.CutPrefix(step, "start")
	if !start {
		l = strings.TrimPrefix(step, "stop")
	}
	if run == nil || !appsStep(step) {
		return -1, start
	}
	if i = int(l[0]-'a')*26 + int(l[1]-'a'); i < 0 || i >= len(run.Stacks) {
		return -1, start
	}
	return i, start
}

// appsPoll follows a stack's stop or start.
func (r *Runner) appsPoll(ctx context.Context, j *Job) error {
	if j.Unit == "" {
		return r.appsGo(ctx, j)
	}
	running, status, err := r.unitState(ctx, j.Unit)
	if err != nil || running {
		return err
	}
	for _, l := range logLines(r.unitOutput(ctx, j.Unit, false)) {
		j.Log = append(j.Log, "          "+l)
	}
	r.Host.Run(ctx, "systemctl", "stop", j.Unit)         //nolint:errcheck
	r.Host.Run(ctx, "systemctl", "reset-failed", j.Unit) //nolint:errcheck
	j.Unit = ""
	run := appsOf(j)
	i, start := stackAt(run, j.Step)
	if i < 0 {
		return fmt.Errorf("unknown step %q", j.Step)
	}
	s := &run.Stacks[i]
	switch {
	case start && status == 0:
		s.State, run.Retry = "up", ""
		j.logf(r.now(), s.Name+" runs again")
	case start:
		s.Tries++
		s.Early = false // tried again after the backup: it goes on meanwhile
		if s.Tries < startTries {
			j.logf(r.now(), fmt.Sprintf("%s didn’t start (exit %d): trying again", s.Name, status))
			if run.Phase == "late" {
				run.Retry = r.now().Add(startWait).Format(time.RFC3339)
			}
			break
		}
		giveUp(j, run, i)
	case status != 0:
		setApps(j, run)
		j.finish(r.now(), Failed, "error", fmt.Sprintf("%s couldn’t be stopped (exit %d), so nothing was backed up", s.Name, status))
		return nil
	}
	setApps(j, run)
	return r.appsGo(ctx, j)
}

// appsGo is appsNext as the job goes on: an error ends it there.
func (r *Runner) appsGo(ctx context.Context, j *Job) error {
	if err := r.appsNext(ctx, j); err != nil {
		j.finish(r.now(), Failed, "error", err.Error())
	}
	return nil
}

// appsHold keeps a job that ended open while a stack it stopped is down, or
// a snapshot it took is there. It ends as it was going to once they aren't.
func (r *Runner) appsHold(ctx context.Context, j *Job) {
	run := appsOf(j)
	if run == nil || j.Active() || !run.Left() || run.End != nil && run.Phase == "done" {
		return
	}
	if run.End == nil {
		run.End = &appdata.End{State: j.State, Outcome: j.Outcome, Result: j.Result}
	}
	run.Phase = "late"
	setApps(j, run)
	if j.Unit != "" { // lost track of it: whatever it was, its stack comes first
		r.Host.Run(ctx, "systemctl", "stop", j.Unit) //nolint:errcheck
	}
	j.State, j.Finished, j.Unit, j.Launching, j.PollErrors = Running, nil, "", "", 0
	j.Progress = -1
	if err := r.appsNext(ctx, j); err != nil {
		// the next look tries again
		j.logf(r.now(), err.Error())
		j.Unit, j.Launching = "", ""
		r.appsMissed(j)
	}
}

// appsMissed counts a start that couldn't even be tried (Packrat was set to
// read-only meanwhile).
func (r *Runner) appsMissed(j *Job) {
	run := appsOf(j)
	run.Retry = r.now().Add(startWait).Format(time.RFC3339)
	if i := slices.IndexFunc(run.Stacks, func(s appdata.Stop) bool { return s.State == "down" }); i >= 0 {
		if run.Stacks[i].Tries++; run.Stacks[i].Tries >= startTries {
			giveUp(j, run, i)
		}
	}
	setApps(j, run)
}

// giveUp stops trying to start a stack; the job's result says so.
func giveUp(j *Job, run *appdata.Run, i int) {
	run.Stacks[i].State, run.Retry = "failed", ""
	t := run.Stacks[i].Name + " was stopped for the backup and couldn’t be started again: start it from its page (Docker), or with pkr stack start " + run.Stacks[i].Name
	if p := j.Params["apps_failed"]; p != "" {
		t = p + ". " + t
	}
	j.Params["apps_failed"] = t
}

func (r *Runner) takeSnaps(ctx context.Context, j *Job, run *appdata.Run) error {
	if len(run.Snaps) == 0 {
		return nil
	}
	j.ProgressText = "Taking the snapshots"
	again := false
	for i := range run.Snaps {
		again = again || run.Snaps[i].Made
		run.Snaps[i].Made = true
	}
	if again {
		// packratd stopped while taking them: some may be there, of a moment
		// before the others
		j.logf(r.now(), "packratd restarted while the snapshots were taken: taking them again")
		r.dropSnaps(ctx, j, run)
		for i := range run.Snaps {
			run.Snaps[i].Made = true
		}
	}
	setApps(j, run)
	if err := r.Store.Save(j); err != nil {
		return err
	}
	for _, c := range appdata.TakeCommands(run.Snaps) {
		if err := r.cmd(ctx, j, true, c[0], c[1:]...); err != nil {
			return fmt.Errorf("the snapshot couldn't be taken, so nothing was backed up: %w", err)
		}
	}
	return nil
}

// dropSnaps deletes the run's snapshots. One that stays is named in the
// job: it holds space.
func (r *Runner) dropSnaps(ctx context.Context, j *Job, run *appdata.Run) {
	for i := range run.Snaps {
		s := &run.Snaps[i]
		if !s.Made {
			continue
		}
		c := appdata.DropCommand(*s)
		var err error
		for try := range 3 {
			if try > 0 {
				time.Sleep(time.Second) // its unit may still be letting go
			}
			if err = r.cmd(ctx, j, true, c[0], c[1:]...); err == nil || gone(err) {
				err = nil
				break
			}
		}
		if err != nil {
			j.logf(r.now(), "This snapshot stays and takes up space: delete it by hand with "+strings.Join(c, " "))
		}
		s.Made = false
	}
}

func gone(err error) bool {
	t := strings.ToLower(err.Error())
	return strings.Contains(t, "could not find any snapshots") || strings.Contains(t, "does not exist") || strings.Contains(t, "no such file")
}
