package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Updating a stack, and going back to the images from before (Phase 17
// part 2; planned in internal/docker/update.go), are disk jobs. The steps
// that know about images are the docker package's own: this package only
// calls them (StackStep) and runs the pull and the start in units.

// The tasks, and what they all reserve: updates run one after the other.
const (
	UpdateStack   = "update-stack"
	RollbackStack = "rollback-stack"
	StackUpdates  = "stack updates"
	// StackAuto is the parameter of a job Packrat started by itself.
	StackAuto = "stack-auto"
)

// UpdatesStack: j updates a stack or takes it back.
func UpdatesStack(j *Job) bool { return j.Task == UpdateStack || j.Task == RollbackStack }

// WithoutContainerLines is the job as a watch-only link gets it (owner,
// 2026-12-30): a stack's update that failed has the container's last lines
// in its log. They're indented, as what an update quotes is.
func (j *Job) WithoutContainerLines() *Job {
	if !UpdatesStack(j) {
		return j
	}
	c := *j
	c.Log = slices.DeleteFunc(slices.Clone(j.Log), func(l string) bool {
		_, text, ok := strings.Cut(l, "  ") // after its time (logf)
		return ok && strings.HasPrefix(text, "  ")
	})
	if len(c.Log) < len(j.Log) {
		c.Log = append(c.Log, "What a command or a container wrote isn't shown over a watch-only link.")
	}
	return &c
}

// StackStep is one of the docker package's steps: stack-note, stack-swap,
// stack-watch or stack-updated.
type StackStep struct {
	Job  int64
	Name string // the stack
	Kind string
	// Keep holds what a step leaves for the ones after it, across a
	// restart of packratd.
	Keep map[string]string
	Log  func(string)
}

func isPull(cmd []string) bool {
	return len(cmd) > 2 && cmd[0] == "docker" && cmd[len(cmd)-1] == "pull"
}

// stackStep runs a step of the docker package's. done is false while it
// waits for something.
func (r *Runner) stackStep(ctx context.Context, j *Job, s Step) (done bool, err error) {
	if r.StackStep == nil {
		return false, errors.New("Docker isn't set up")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return r.StackStep(ctx, StackStep{Job: j.ID, Name: s.Pool, Kind: s.Kind, Keep: j.Params, Log: func(l string) { j.logf(r.now(), l) }})
}

// reLayer is a line about one layer in what docker compose pull prints.
var reLayer = regexp.MustCompile(`^\s*([0-9a-f]{12}) (Pulling fs layer|Waiting|Downloading|Verifying Checksum|Download complete|Extracting|Pull complete|Already exists)`)

// pullProgress is how far a pull is, by its layers: downloading one counts
// for more than unpacking it. -1 when it hasn't said anything yet.
func pullProgress(out []string) int {
	at := map[string]int{}
	for _, l := range out {
		m := reLayer.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		n := 0
		switch m[2] {
		case "Download complete", "Extracting":
			n = 70
		case "Pull complete", "Already exists":
			n = 100
		}
		at[m[1]] = max(at[m[1]], n)
	}
	if len(at) == 0 {
		return -1
	}
	sum := 0
	for _, n := range at {
		sum += n
	}
	return sum / len(at)
}

// pullLines drops the lines about layers, for the log.
func pullLines(out []string) []string {
	return slices.DeleteFunc(slices.Clone(out), func(l string) bool { return reLayer.MatchString(l) })
}

// folders are the folders a stack update must not run beside: a backup's
// sources, or where a restore puts files.
func (r *Runner) folders(j *Job) []string {
	switch j.Kind {
	case "restic":
		b, err := r.Config.Backups()
		if err != nil {
			return nil
		}
		for _, p := range b.Restic {
			if p.Name == j.Params["plan"] {
				return p.Reads()
			}
		}
	case "restic-restore":
		into := map[string]string{}
		_ = json.Unmarshal([]byte(j.Params["into"]), &into)
		var out []string
		for _, d := range into {
			out = append(out, d)
		}
		return out
	}
	return nil
}

func inside(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

// backupClash: a stack's update waits for a backup or restore of its
// folder, and the other way round (Phase 17).
func (r *Runner) backupClash(j *Job, running []*Job) string {
	backup := func(x *Job) bool { return x.Kind == "restic" || x.Kind == "restic-restore" }
	for _, o := range running {
		up, bk := j, o
		if backup(j) {
			up, bk = o, j
		}
		if !UpdatesStack(up) || !backup(bk) {
			continue
		}
		for _, d := range up.Disks {
			dir, ok := strings.CutPrefix(d, "folder ")
			if !ok {
				continue
			}
			for _, f := range r.folders(bk) {
				if inside(dir, f) || inside(f, dir) {
					return fmt.Sprintf("%s: %s (job %d)", dir, o.Title, o.ID)
				}
			}
		}
	}
	return ""
}

// stackCancelable: only while its images download. After that its
// containers are being replaced.
func stackCancelable(j *Job, s Step) error {
	if UpdatesStack(j) && j.State == Running && !(s.Kind == "unit" && isPull(s.Cmd)) {
		return inputErr("job %d is replacing the stack's containers, and can't be canceled halfway. You can go back to the previous images afterwards", j.ID)
	}
	return nil
}
