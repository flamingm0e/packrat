package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/composepath"
	"packrat/internal/config"
	plans "packrat/internal/gone"
)

// Moving a stack to a pool (owner, 2026-12-22; planned in
// internal/docker/move.go) is a disk job with three things of its own:
// steps for the stack's files, its record and its start; and Undo, the
// steps that put the stack back where it was when one fails after it was
// stopped.

// StackTasks are the jobs that hold a stack: nothing else changes it
// meanwhile.
var StackTasks = []string{"move-stack", "delete-old-stack", "delete-stack", UpdateStack, RollbackStack}

// StackLock is what a job reserves (DiskJob.Disks) to hold a stack.
func StackLock(name string) string { return "stack " + name }

// StackJobs maps each stack a waiting or running job holds to that job.
func (r *Runner) StackJobs() (map[string]*Job, error) {
	active, err := r.Store.Active()
	if err != nil {
		return nil, err
	}
	out := map[string]*Job{}
	for _, j := range active {
		if run := appsOf(j); run != nil { // the stacks its backup stopped
			for _, s := range run.Stacks {
				if s.State == "down" {
					out[s.Name] = j
				}
			}
		}
		if !slices.Contains(StackTasks, j.Task) {
			continue
		}
		for _, d := range j.Disks {
			if n, ok := strings.CutPrefix(d, "stack "); ok {
				out[n] = j
			}
		}
	}
	return out, nil
}

// StackFolder is what a job reserves (DiskJob.Disks) to hold a folder it
// copies from or to, or deletes.
func StackFolder(dir string) string { return "folder " + dir }

// StackFolders maps each folder a waiting or running stack job holds to
// that job.
func (r *Runner) StackFolders() (map[string]*Job, error) {
	active, err := r.Store.Active()
	if err != nil {
		return nil, err
	}
	out := map[string]*Job{}
	for _, j := range active {
		if !slices.Contains(StackTasks, j.Task) {
			continue
		}
		for _, d := range j.Disks {
			if dir, ok := strings.CutPrefix(d, "folder "); ok {
				out[dir] = j
			}
		}
	}
	return out, nil
}

// StackFile rewrites one compose file or .env (Step.Dir) once it is in the
// new folder. The job holds hashes, never the text: a .env has passwords.
type StackFile struct {
	Move   composepath.Move `json:"move"`
	Before string           `json:"before"` // composepath.Hash of the reviewed text
	After  string           `json:"after"`
}

// StackRecord is what changes in stacks.toml.
type StackRecord struct {
	Put  []config.Stack `json:"put,omitempty"`
	Drop []string       `json:"drop,omitempty"`
}

// stackUpFor is how long a moved stack's services get to run.
const stackUpFor = 3 * time.Minute

func stackText(s Step) string {
	switch s.Kind {
	case "stack-review":
		return "# check again that everything is as reviewed"
	case "stack-file":
		return "~ " + s.Dir + "   (" + s.File.Move.From + " → " + s.File.Move.To + ")"
	case "stack-record":
		var l []string
		for _, p := range s.Record.Put {
			l = append(l, p.Name+": "+p.Dir)
		}
		if len(s.Record.Drop) > 0 {
			l = append(l, "without "+strings.Join(s.Record.Drop, ", "))
		}
		return "~ /etc/packrat/stacks.toml   (" + strings.Join(l, ", ") + ")"
	case "stack-note":
		return "# note the images it runs now"
	case "stack-swap":
		if s.New == "" {
			return "# keep the images it runs now, so you can go back"
		}
		return s.New
	case "stack-watch":
		return "# watch the containers for two minutes"
	case "stack-updated":
		return "# remove the images and snapshots no longer kept"
	case "stack-check":
		return strings.Join(s.Cmd, " ") + "   (checks that nothing points into " + s.Old + " any more)"
	}
	return "# wait until " + strings.Join(s.Services, ", ") + " run"
}

// stackFile makes the reviewed change in a file, or finds it made (a job
// picked up again after packratd restarted, or one that goes back).
func (r *Runner) stackFile(j *Job, s Step) error {
	cur, err := r.Host.ReadFile(s.Dir)
	if err != nil {
		return err
	}
	switch composepath.Hash(cur) {
	case s.File.After:
		return nil
	case s.File.Before:
	default:
		return fmt.Errorf("%s changed since the move was reviewed", s.Dir)
	}
	text, _ := composepath.Rewrite(string(cur), s.File.Move)
	if composepath.Hash([]byte(text)) != s.File.After {
		return fmt.Errorf("%s doesn't become what was reviewed", s.Dir)
	}
	j.logf(r.now(), stackText(s))
	return r.Host.WriteFile(s.Dir, []byte(text))
}

// plansGone takes a dataset the job destroyed out of the backup plans and
// sync jobs. The dataset is gone either way, so one that can't be updated
// is said, and the job goes on.
func (r *Runner) plansGone(j *Job, s Step) {
	for _, x := range []struct {
		file   string
		update func(*config.Store, plans.Follower) ([]string, error)
	}{{"backups.toml", plans.UpdateBackups}, {"syncs.toml", plans.UpdateSyncs}} {
		lines, err := x.update(r.Config, *s.Gone)
		if err != nil {
			j.logf(r.now(), "Updating "+x.file+" failed: "+err.Error()+". Check the plans and jobs that used it")
			continue
		}
		if len(lines) > 0 {
			j.logf(r.now(), "~ /etc/packrat/"+x.file)
		}
		for _, l := range lines {
			j.logf(r.now(), "    "+l)
		}
	}
}

// stackCheck resolves the stack from its new folder and refuses one that
// would still read or write in the old one.
func (r *Runner) stackCheck(ctx context.Context, j *Job, s Step) error {
	j.logf(r.now(), "$ "+strings.Join(s.Cmd, " "))
	out, err := r.Host.Run(ctx, s.Cmd[0], s.Cmd[1:]...)
	if err != nil {
		return err
	}
	var cfg struct {
		Services map[string]struct {
			Volumes     []struct{ Type, Source string }
			Environment map[string]*string
		}
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		return fmt.Errorf("reading docker compose config: %w", err)
	}
	for n, sv := range cfg.Services {
		if v := sv.Environment["DOCKGE_STACKS_DIR"]; v != nil && (*v == s.Old || strings.HasPrefix(*v, s.Old+"/")) {
			return fmt.Errorf("%s would still keep its stacks in %s: set DOCKGE_STACKS_DIR in its compose file, then move again", n, *v)
		}
		for _, v := range sv.Volumes {
			if v.Type == "bind" && (v.Source == s.Old || strings.HasPrefix(v.Source, s.Old+"/")) {
				return fmt.Errorf("%s would still use %s, in the old folder: write that path in full in the compose file, then move again", n, v.Source)
			}
		}
	}
	return nil
}

// stackWait says whether the services that ran before the move run again:
// up for 15 seconds, so a container that starts and dies doesn't pass.
func (r *Runner) stackWait(ctx context.Context, j *Job, s Step) (done bool, err error) {
	out, err := r.Host.Run(ctx, "docker", "ps", "-a", "--no-trunc", "--format", "json")
	up, state := map[string]bool{}, map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		var c struct{ State, Status, Labels string }
		if json.Unmarshal([]byte(l), &c) != nil {
			continue
		}
		var project, service string
		for _, kv := range strings.Split(c.Labels, ",") {
			if v, ok := strings.CutPrefix(kv, "com.docker.compose.project="); ok {
				project = v
			}
			if v, ok := strings.CutPrefix(kv, "com.docker.compose.service="); ok {
				service = v
			}
		}
		k := project + "/" + service
		if c.State == "running" && !strings.Contains(c.Status, "(unhealthy)") {
			up[k] = true
		}
		state[k] = c.Status
	}
	var down []string
	for _, n := range s.Services {
		if !up[n] {
			st := state[n]
			if st == "" {
				st = "no container"
			}
			down = append(down, n+" ("+st+")")
		}
	}
	if err == nil && len(down) == 0 {
		first, err := time.Parse(time.RFC3339, j.Params["stack-up"])
		if err != nil {
			j.Params["stack-up"] = r.now().UTC().Format(time.RFC3339)
			return false, nil
		}
		if r.now().Sub(first) < 15*time.Second {
			return false, nil
		}
		j.logf(r.now(), strings.Join(s.Services, ", ")+": running")
		return true, nil
	}
	j.Params["stack-up"] = ""
	since, perr := time.Parse(time.RFC3339, j.Params["stack-since"])
	if perr != nil || r.now().Sub(since) < stackUpFor {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("couldn't see whether it runs: %w", err)
	}
	return false, fmt.Errorf("not running after %d minutes: %s", int(stackUpFor.Minutes()), strings.Join(down, ", "))
}

// undoing: the job is putting things back.
func undoing(j *Job) bool { return j.Params["undoing"] != "" }

// committed: past the point where stopping halfway would leave a stack
// down.
func committed(j *Job) bool {
	if undoing(j) {
		return true
	}
	from, err := strconv.Atoi(j.Params["undo-from"])
	at, _ := strconv.Atoi(j.Params["at"])
	return err == nil && at >= from
}

// diskFail ends a disk job that failed, or starts its way back when it has
// one and is past the point that needs it. A step on the way back that
// fails is tried again a few times (Docker may still be starting after a
// restart of the NAS), then the others still run.
func (r *Runner) diskFail(ctx context.Context, j *Job, msg string) {
	for {
		j.Unit = ""
		if !undoing(j) {
			if j.Params["undo"] == "" || !committed(j) {
				j.finish(r.now(), Failed, "error", withNote(j, msg))
				return
			}
			j.logf(r.now(), msg+". Going back")
			j.Params["undoing"], j.Params["steps"], j.Params["at"] = msg, j.Params["undo"], "0"
			j.PollErrors = 0
		} else {
			steps, at, err := diskSteps(j)
			if err != nil || at >= len(steps) {
				j.finish(r.now(), Failed, "error", msg)
				return
			}
			j.logf(r.now(), "  "+msg)
			tries, _ := strconv.Atoi(j.Params["undo-tries"])
			if tries < 5 {
				j.Params["undo-tries"] = strconv.Itoa(tries + 1)
				j.Step = "undo-retry" // runs the step again in 20 seconds
				j.Params["undo-next"] = r.now().Add(20 * time.Second).UTC().Format(time.RFC3339)
				return
			}
			delete(j.Params, "undo-tries")
			j.Params["undo-left"] += "; " + steps[at].Label + " didn't work"
			j.Params["at"] = strconv.Itoa(at + 1)
		}
		err := r.diskStart(ctx, j)
		if err == nil {
			return
		}
		msg = err.Error()
	}
}

// undone ends a job whose way back is done.
func (r *Runner) undone(j *Job) {
	msg := j.Params["undoing"] + ". "
	if left := j.Params["undo-left"]; left != "" && j.Task == CreatePool {
		msg += "Packrat went back, but not everything did" + left + ". Check those by hand before creating the pool again"
	} else if left != "" && j.Task == "replace-disk" {
		msg += "Packrat went back, but not everything did" + left + ". Check which disk is mounted, and the pool on the Storage page, before trying again"
	} else if left != "" {
		msg += "Packrat went back to the old folder, but not everything did" + left + ". The files there are as they were: start it from the Docker page"
	} else {
		msg += j.Params["undo-done"]
	}
	j.finish(r.now(), Failed, "error", msg)
}

// unitStep names a step's unit: diska, diskb, … diskz, diskba; undoaa,
// undoba, … on the way back.
func unitStep(j *Job, at int) string {
	s := string(rune('a' + at%26))
	if at >= 26 {
		s = string(rune('a'+at/26)) + s
	}
	if undoing(j) {
		n, _ := strconv.Atoi(j.Params["undo-tries"]) // each try its own unit
		return "undo" + s + string(rune('a'+n))
	}
	return "disk" + s
}

// startFailed ends a job that couldn't start, or couldn't go on after
// packratd restarted.
func (r *Runner) startFailed(ctx context.Context, j *Job, err error) {
	if j.Kind == "disk" {
		r.diskFail(ctx, j, err.Error())
		return
	}
	j.finish(r.now(), Failed, "error", err.Error())
}
