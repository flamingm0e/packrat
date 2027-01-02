package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/files"
	plans "packrat/internal/gone"
	"packrat/internal/platform"
	"packrat/internal/sys"
	"path"
)

// Disk jobs (Phase 5): the long part of adding or replacing a disk, after
// the instant steps the plan ran itself. A disk job is a list of steps the
// plan wrote and the operator reviewed; the job runs them in order and
// stops at the first that fails.

// Step is one step of a disk job.
type Step struct {
	// Kind: unit (a command in a transient systemd unit, followed until it
	// ends), run (a quick command), md-wait (until an md array's resync,
	// recovery or reshape ends), fstab (replace one line), record (a
	// SnapRAID disk's filesystem UUID in pools.toml), rebuilt (its rebuild
	// from parity ended well), file (write New to
	// Dir, a file the allowlist names: Debian's contrib sources),
	// stack-review, stack-file, stack-record, stack-check and stack-wait
	// (stacks.go), mount, unmount (New: only if that filesystem is there),
	// pool-branch (Dir, if mounted, into a mergerfs pool), lines, unlines, pool-record,
	// pool-spindown and pool-forget (poolcreate.go), stack-note, stack-swap, stack-watch and
	// stack-updated (stackupdate.go; Pool is the stack), plans-gone
	// (stacks.go).
	Kind   string   `json:"kind"`
	Label  string   `json:"label"` // shown in the job's progress list
	Cmd    []string `json:"cmd,omitempty"`
	Member string   `json:"member,omitempty"` // zpool-wait, md-wait: the new disk by id, which must be a working member after
	MD     string   `json:"md,omitempty"`     // md-wait: kernel name (md127)
	Old    string   `json:"old,omitempty"`    // fstab: the line to replace; record: the old UUID; md-wait: the disk a copy is made of, by id
	New    string   `json:"new,omitempty"`    // fstab: its replacement; record: the new UUID
	Pool   string   `json:"pool,omitempty"`   // record: the pool's ID
	Dir    string   `json:"dir,omitempty"`    // record: the disk's mount point; stack-file: the file
	// Real: paths of a unit's command that must have no symbolic link in
	// them, looked at right before it starts (Copy to… with a remote)
	Real []RealPath `json:"real,omitempty"`
	// a stack's move (stacks.go); stack-check: Old is the folder it left
	File     *StackFile   `json:"file,omitempty"`
	Record   *StackRecord `json:"record,omitempty"`
	Gone     *plans.Gone  `json:"gone,omitempty"`     // plans-gone: what was destroyed; New says what changes
	Services []string     `json:"services,omitempty"` // stack-wait: project/service
	Review   string       `json:"review,omitempty"`   // stack-review: what was reviewed
	// a new pool (poolcreate.go): the lines to change in Dir, the pool to record
	Lines  *FileLines          `json:"lines,omitempty"`
	Create *config.ManagedPool `json:"create,omitempty"`
	After  int                 `json:"after,omitempty"` // pool-spindown: idle minutes
}

// RealPath is a path in a place: Root may be reached by links, Path not.
type RealPath struct {
	Root string `json:"root"`
	Path string `json:"path"`
}

// Text is how a step reads in a plan and in the job's commands.
func (s Step) Text() string {
	switch s.Kind {
	case "unit", "run":
		return strings.Join(s.Cmd, " ")
	case "md-wait":
		return "# wait until " + s.MD + " ends its resync, recovery or reshape"
	case "zpool-wait":
		return "# follow zpool status " + s.Pool + " until the resilver ends"
	case "fstab":
		return "~ /etc/fstab\n  - " + s.Old + "\n  + " + s.New
	case "rebuilt":
		return "~ pools.toml: the disk at " + s.Dir + " is rebuilt"
	case "record":
		return "~ pools.toml: " + s.Dir + " is now filesystem " + s.New
	case "stack-review", "stack-file", "stack-record", "stack-check", "stack-wait", "stack-note", "stack-swap", "stack-watch", "stack-updated":
		return stackText(s)
	case "mount", "unmount", "pool-branch", "lines", "unlines", "pool-record", "pool-spindown", "pool-forget":
		return createText(s)
	case "plans-gone":
		return s.New
	case "file":
		return "+ " + s.Dir + "\n  " + strings.ReplaceAll(strings.TrimRight(s.New, "\n"), "\n", "\n  ")
	}
	return s.Label
}

// DiskJob is what the manage package hands over.
type DiskJob struct {
	Bridge   *Job   // guarded SnapRAID conversion inside a tool upgrade
	Task     string // add-disk, replace-disk
	Pool     string // managed pool ID
	PoolName string
	Engine   string
	Title    string
	Disks    []string // disks the job uses (no other job may use them meanwhile)
	Steps    []Step
	// Undo runs when a step from UndoFrom on fails (or the last one before
	// it ended): the way back, after which the job ends as failed with
	// UndoDone. Such a job can't be canceled past UndoFrom.
	Undo     []Step
	UndoFrom int
	UndoDone string
	// Note says where things stand when a step fails (or the job is
	// canceled) before UndoFrom: added to the result.
	Note string
	// Setup: the disks (by-id) a new pool is being made on. They count as
	// in use while the job is waiting or running.
	Setup []string
	// StackAuto: an automatic stack update (or the way back from one),
	// which doesn't start after Until (zero: any time).
	StackAuto bool
	Until     time.Time
}

// SubmitDiskJob queues a disk job.
func (r *Runner) SubmitDiskJob(ctx context.Context, d DiskJob, user string) (*Job, error) {
	most := 26
	if d.Task == "move-stack" || d.Task == CreatePool {
		most = 600 // a whole folder of stacks, or a pool of many disks: a few steps for each
	}
	if len(d.Steps) == 0 || len(d.Steps) > most || len(d.Undo) > most {
		return nil, inputErr("a disk job takes 1 to %d steps", most)
	}
	b, err := json.Marshal(d.Steps)
	if err != nil {
		return nil, err
	}
	j := &Job{Kind: "disk", Task: d.Task, Pool: d.Pool, PoolName: d.PoolName, Engine: d.Engine, Title: d.Title, Disks: d.Disks,
		State: Waiting, Progress: -1, Params: map[string]string{"steps": string(b), "at": "0"}, Due: r.now()}
	if len(d.Undo) > 0 {
		u, err := json.Marshal(d.Undo)
		if err != nil {
			return nil, err
		}
		j.Params["undo"], j.Params["undo-from"], j.Params["undo-done"] = string(u), strconv.Itoa(d.UndoFrom), d.UndoDone
	}
	if d.Note != "" {
		j.Params["note"] = d.Note
	}
	if d.StackAuto {
		j.Params[StackAuto] = "1"
	}
	if !d.Until.IsZero() {
		j.Params["until"] = d.Until.UTC().Format(time.RFC3339)
	}
	if len(d.Setup) > 0 {
		j.Params["setup"] = strings.Join(d.Setup, " ")
	}
	if b := d.Bridge; b != nil {
		j.Pool, j.PoolName, j.Engine = b.Pool, b.PoolName, b.Engine
		j.Disks = append(j.Disks, b.Disks...)
		for k, v := range b.Params {
			j.Params[k] = v
		}
	}
	if d.Steps[0].Kind == "zpool-wait" || d.Steps[0].Kind == "md-wait" {
		j.Step = d.Steps[0].Kind
	}
	for _, s := range d.Steps {
		if s.Kind == "snapraid-sync" {
			if d.Bridge == nil {
				return nil, inputErr("missing SnapRAID guard")
			}
			j.Commands = append(j.Commands, d.Bridge.Commands...)
			continue
		}
		j.Commands = append(j.Commands, s.Text())
	}
	if user == "local" {
		user = "pkr on the NAS"
	}
	j.By = user
	j.logf(r.now(), "Asked for by "+user)
	r.mu.Lock()
	err = r.Store.Save(j)
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	r.wake()
	return j, nil
}

func diskSteps(j *Job) ([]Step, int, error) {
	var steps []Step
	if err := json.Unmarshal([]byte(j.Params["steps"]), &steps); err != nil {
		return nil, 0, err
	}
	at, _ := strconv.Atoi(j.Params["at"])
	return steps, at, nil
}

// diskPhase also recognizes steps queued by older versions.
func diskPhase(s Step) string {
	switch s.Kind {
	case "zpool-wait", "md-wait":
		return s.Kind
	case "unit":
		if platform.PackageTransaction(s.Cmd) {
			return "package"
		}
	}
	return ""
}

// diskStart runs the quick steps from the current one until a step that
// has to be followed (unit, md-wait) is under way, or the job is done.
func (r *Runner) diskStart(ctx context.Context, j *Job) error {
	steps, at, err := diskSteps(j)
	if err != nil {
		return err
	}
	if at == 0 && j.Params["bridge"] != "" {
		if err := r.verifyBridge(ctx, j); err != nil {
			return err
		}
	}
	for at < len(steps) {
		s := steps[at]
		j.Step = diskPhase(s)
		j.ProgressText = s.Label
		j.Progress = float64(at) / float64(len(steps)) * 100
		if j.Task == CreatePool {
			createProgress(j, steps, at)
		}
		switch s.Kind {
		case "snapraid-sync":
			return r.snapStep(ctx, j, "diff")
		case "unit":
			if j.Task == "install-tools" && len(s.Cmd) > 0 && s.Cmd[0] == "snapraid" {
				return inputErr("review this legacy SnapRAID conversion again to apply the sync guard")
			}
			for _, p := range s.Real {
				if err := files.NoLinks(p.Root, p.Path); err != nil {
					return err
				}
			}
			j.Unit = sys.JobUnit(j.ID, unitStep(j, at))
			j.logf(r.now(), "$ "+strings.Join(s.Cmd, " ")+"   (unit "+j.Unit+")")
			args := sys.JobUnitArgs(j.Unit, unitDesc(fmt.Sprintf("Packrat job %d: %s", j.ID, s.Label)), s.Cmd)
			if isRsync(s.Cmd) {
				args = sys.JobUnitArgsOut(j.Unit, unitDesc(fmt.Sprintf("Packrat job %d: %s", j.ID, s.Label)), s.Cmd)
			}
			j.Launching = j.Unit // a restart before the unit starts runs this step again
			if r.Store != nil {
				if err := r.Store.Save(j); err != nil {
					return err
				}
			}
			defer func() { j.Launching = "" }()
			if _, err := r.Host.Run(ctx, "systemd-run", args...); err != nil {
				if !r.followable(ctx, j.Unit) {
					return err
				}
				j.logf(r.now(), j.Unit+" is already running: following it")
			}
			return nil
		case "zpool-wait":
			j.logf(r.now(), "Following zpool status "+s.Pool+": "+s.Label)
			return nil
		case "md-wait":
			j.logf(r.now(), "Following "+s.MD+": "+s.Label)
			j.Params["md-since"], j.Params["md-seen"] = r.now().UTC().Format(time.RFC3339), ""
			return nil
		case "run":
			j.logf(r.now(), "$ "+strings.Join(s.Cmd, " "))
			out, err := r.Host.Run(ctx, s.Cmd[0], s.Cmd[1:]...)
			if t := strings.TrimSpace(string(out)); t != "" {
				for _, l := range logLines(strings.Split(t, "\n")) {
					j.logf(r.now(), "  "+l)
				}
			}
			if err != nil {
				return fmt.Errorf("%s: %w", s.Label, err)
			}
		case "fstab":
			if err := r.swapFstab(j, s); err != nil {
				return err
			}
		case "rebuilt":
			if err := r.rebuilt(s.Pool, s.Dir); err != nil {
				return err
			}
			j.logf(r.now(), s.Text())
		case "record":
			if err := r.swapRecord(j, s); err != nil {
				return err
			}
		case "file":
			j.logf(r.now(), "+ "+s.Dir)
			if err := r.Host.WriteFile(s.Dir, []byte(s.New)); err != nil {
				return fmt.Errorf("%s: %w", s.Label, err)
			}
		case "mount", "unmount", "pool-branch", "lines", "unlines", "pool-record", "pool-spindown", "pool-forget":
			if err := r.createStep(ctx, j, s); err != nil {
				return fmt.Errorf("%s: %w", s.Label, err)
			}
		case "stack-review":
			j.logf(r.now(), stackText(s))
			if r.StackReview == nil {
				return errors.New("can't check the review again: nothing was changed")
			}
			if err := r.StackReview(ctx, j.ID, s.Review); err != nil {
				return fmt.Errorf("nothing was changed: %w", err)
			}
		case "stack-file":
			if err := r.stackFile(j, s); err != nil {
				return fmt.Errorf("%s: %w", s.Label, err)
			}
		case "stack-record":
			j.logf(r.now(), stackText(s))
			if err := r.Config.PutStacks(s.Record.Put, s.Record.Drop); err != nil {
				return fmt.Errorf("%s: %w", s.Label, err)
			}
		case "plans-gone":
			r.plansGone(j, s)
		case "stack-check":
			if err := r.stackCheck(ctx, j, s); err != nil {
				return fmt.Errorf("%s: %w", s.Label, err)
			}
		case "stack-note", "stack-swap", "stack-updated":
			if _, err := r.stackStep(ctx, j, s); err != nil {
				return fmt.Errorf("%s: %w", s.Label, err)
			}
		case "stack-watch":
			j.logf(r.now(), stackText(s))
			j.Params["stack-since"] = r.now().UTC().Format(time.RFC3339)
			return nil
		case "stack-wait":
			j.Params["stack-since"], j.Params["stack-up"] = r.now().UTC().Format(time.RFC3339), ""
			return nil
		default:
			return fmt.Errorf("unknown step %q", s.Kind)
		}
		at++
		delete(j.Params, "undo-tries")
		j.Params["at"] = strconv.Itoa(at)
	}
	if undoing(j) {
		r.undone(j)
		return nil
	}
	j.Progress, j.ProgressText = 100, ""
	j.finish(r.now(), Done, "ok", "All steps done")
	return nil
}

// rePct finds the last "NN%" in a line of progress output (rsync
// --info=progress2, snapraid fix).
var rePct = regexp.MustCompile(`(\d{1,3})(?:\.\d+)?%`)

// diskPoll follows the current step, then goes on with the next ones.
func (r *Runner) diskPoll(ctx context.Context, j *Job) error {
	steps, at, err := diskSteps(j)
	if err != nil {
		return err
	}
	if j.Step == "undo-retry" {
		if next, err := time.Parse(time.RFC3339, j.Params["undo-next"]); err == nil && r.now().Before(next) {
			return nil
		}
		return r.diskNext(ctx, j)
	}
	if at >= len(steps) {
		return r.diskNext(ctx, j)
	}
	s := steps[at]
	share := 100 / float64(len(steps))
	switch s.Kind {
	case "snapraid-sync":
		return r.snapPoll(ctx, j)
	case "unit":
		running, status, err := r.unitState(ctx, j.Unit)
		if err != nil {
			return err
		}
		out := r.unitOutput(ctx, j.Unit, false)
		if isRsync(s.Cmd) {
			if running {
				out = append(out, r.rsyncTail(j.Unit)...)
			} else {
				out = append(r.rsyncMessages(j.Unit), out...)
				os.Remove(sys.JobOut(j.Unit)) //nolint:errcheck
			}
		}
		if isPull(s.Cmd) {
			if p := pullProgress(out); running && p >= 0 {
				j.Progress = float64(at)*share + float64(p)*share/100
				j.ProgressText = fmt.Sprintf("%s · %d%%", s.Label, p)
			}
			out = pullLines(out)
		}
		if isRclone(s.Cmd) {
			r.followLog(j, j.Unit, out, !running) // Copy to…: rclone's lines as it goes
		}
		if running && len(s.Cmd) == 5 && s.Cmd[0] == "btrfs" && s.Cmd[1] == "device" && s.Cmd[2] == "remove" {
			r.btrfsRemoveProgress(ctx, j, s, float64(at)*share, share)
			return nil
		}
		if running && isPull(s.Cmd) {
			return nil
		}
		if running {
			for i := len(out) - 1; i >= 0; i-- {
				if m := rePct.FindAllStringSubmatch(out[i], -1); m != nil {
					p, _ := strconv.Atoi(m[len(m)-1][1])
					j.Progress = float64(at)*share + float64(min(p, 100))*share/100
					j.ProgressText = fmt.Sprintf("%s · %d%%", s.Label, p)
					break
				}
			}
			return nil
		}
		if !isRclone(s.Cmd) {
			for _, l := range logLines(lastN(out, 20)) {
				j.logf(r.now(), "  "+l)
			}
		}
		unit := j.Unit
		j.Unit = ""
		_, _ = r.Host.Run(ctx, "systemctl", "stop", unit) // it has exited, but stays loaded
		_, _ = r.Host.Run(ctx, "systemctl", "reset-failed", unit)
		// rsync 24: files vanished while they were being copied. On the
		// first pass the disk is still in use, so that's expected; the
		// last pass (--delete, disk out of the pool) evens it out (#89).
		if status == 24 && slices.Contains(s.Cmd, "rsync") && !slices.Contains(s.Cmd, "--delete") {
			j.logf(r.now(), "Some files were deleted while they were being copied (rsync exit 24): the last pass sorts that out")
			status = 0
		}
		if status == -1 && j.Task == CreatePool {
			r.diskFail(ctx, j, s.Label+" was cut off (did the NAS restart?); the steps after it didn't run")
			return nil
		}
		if status != 0 {
			msg := fmt.Sprintf("%s failed (exit %d); the steps after it didn't run", s.Label, status)
			if ls := logLines(lastN(out, 20)); len(ls) > 0 && !isRclone(s.Cmd) {
				// the command's own last words, so the job list says why (#135)
				if last := strings.TrimSpace(ls[len(ls)-1]); last != "" && len(last) <= 200 {
					msg = fmt.Sprintf("%s failed (exit %d): %s; the steps after it didn't run", s.Label, status, last)
				}
			}
			if slices.Contains(s.Cmd, "rsync") && j.Task != "move-stack" && (j.Params["undo"] == "" || !committed(j)) {
				tmp := strings.TrimSuffix(s.Cmd[len(s.Cmd)-1], "/")
				msg += ". The new disk is still mounted at " + tmp + ": unmount it (umount " + tmp + ") before trying again"
			}
			r.diskFail(ctx, j, msg)
			return nil
		}
	case "stack-watch":
		done, err := r.stackStep(ctx, j, s)
		if err != nil {
			r.diskFail(ctx, j, err.Error())
			return nil
		}
		if !done {
			return nil
		}
	case "stack-wait":
		done, err := r.stackWait(ctx, j, s)
		if err != nil {
			r.diskFail(ctx, j, s.Label+": "+err.Error())
			return nil
		}
		if !done {
			return nil
		}
	case "zpool-wait":
		out, err := r.Host.Run(ctx, "zpool", "status", s.Pool)
		if err != nil {
			return err
		}
		st := string(out)
		if strings.Contains(st, "resilver in progress") {
			if mm := reScrubPct.FindStringSubmatch(st); mm != nil {
				pct, _ := strconv.ParseFloat(mm[1], 64)
				j.Progress = float64(at)*share + pct*share/100
				j.ProgressText = fmt.Sprintf("%s · %.0f%%", s.Label, pct)
			}
			if mm := reScrubToGo.FindStringSubmatch(st); mm != nil {
				j.ETA = mm[1]
			}
			return nil
		}
		if err := resilverResult(st, s.Member); err != nil {
			j.finish(r.now(), Failed, "error", err.Error())
			return nil
		}
		j.logf(r.now(), "Resilver completed without errors")
	case "md-wait":
		base := "/sys/block/" + s.MD + "/md/"
		act, err := r.Host.ReadFile(base + "sync_action")
		if err != nil {
			return fmt.Errorf("array %s not found: %w", s.MD, err)
		}
		if a := strings.TrimSpace(string(act)); a != "idle" {
			j.Params["md-seen"] = "1"
			if c, err := r.Host.ReadFile(base + "sync_completed"); err == nil {
				var x, y float64
				if n, _ := fmt.Sscanf(strings.TrimSpace(string(c)), "%f / %f", &x, &y); n == 2 && y > 0 {
					j.Progress = float64(at)*share + x/y*share
					j.ProgressText = fmt.Sprintf("%s (%s) · %.0f%%", s.Label, a, x/y*100)
				}
			}
			return nil
		}
		// "idle" can show for a moment before a reshape or recovery starts:
		// wait until the array has been seen busy, or a minute has passed.
		if since, err := time.Parse(time.RFC3339, j.Params["md-since"]); j.Params["md-seen"] != "1" && err == nil && r.now().Sub(since) < time.Minute {
			return nil
		}
		// idle is also what follows a disk that failed: only a new disk that
		// is a working member may let the old one go (#488). Looked at
		// twice, as the kernel ends a rebuild in steps.
		if err := r.mdMember(ctx, s); err != nil {
			if j.Params["md-miss"] == "" {
				j.Params["md-miss"] = "1"
				return nil
			}
			r.mdKeepOld(ctx, j, s)
			j.finish(r.now(), Failed, "error", err.Error())
			return nil
		}
		j.logf(r.now(), s.MD+" is idle: "+s.Label+" ended")
	default:
		return r.diskNext(ctx, j)
	}
	j.Params["at"] = strconv.Itoa(at + 1)
	delete(j.Params, "undo-tries")
	return r.diskNext(ctx, j)
}

// kname is the kernel's name now for a disk or partition by id ("" when it
// isn't there).
func (r *Runner) kname(ctx context.Context, id string) string {
	out, err := r.Host.Run(ctx, "lsblk", "-dno", "KNAME", id)
	dev := strings.TrimSpace(string(out))
	if err != nil || strings.ContainsAny(dev, "/ \n") {
		return ""
	}
	return dev
}

// mdKeepOld takes back mdadm --replace's mark on the old disk after a copy
// that failed: the kernel would start another copy by itself as soon as a
// disk is added, before Packrat's retry says which.
func (r *Runner) mdKeepOld(ctx context.Context, j *Job, s Step) {
	if s.Old == "" {
		return
	}
	p := "/sys/block/" + s.MD + "/md/dev-" + r.kname(ctx, s.Old) + "/state"
	if b, err := r.Host.ReadFile(p); err != nil || !strings.Contains(string(b), "want_replacement") {
		return
	}
	if err := r.Host.WriteSys(p, "-want_replacement"); err != nil {
		j.logf(r.now(), "The old disk is still marked for replacement: "+err.Error())
	}
}

// mdMember checks that the disk an md-wait step added is a working member
// of its array (a job queued before this check names none).
func (r *Runner) mdMember(ctx context.Context, s Step) error {
	if s.Member == "" {
		return nil
	}
	fail := func(why string) error {
		return fmt.Errorf("the new disk (%s) isn't a working member of %s: %s. Keep the old disk where it is, and look at mdadm --detail /dev/%s before going on", path.Base(s.Member), s.MD, why, s.MD)
	}
	dev := r.kname(ctx, s.Member)
	if dev == "" {
		return fail("it can't be found")
	}
	b, err := r.Host.ReadFile("/sys/block/" + s.MD + "/md/dev-" + dev + "/state")
	if err != nil {
		return fail("it isn't in the array")
	}
	st := strings.TrimSpace(string(b))
	if f := strings.Split(st, ","); !slices.Contains(f, "in_sync") || slices.Contains(f, "faulty") {
		return fail("its state is " + st)
	}
	return nil
}

// Missing progress alone is not evidence of a successful replacement.
func resilverResult(status, member string) error {
	online, clean, scan, found := false, false, "", member == ""
	for _, line := range strings.Split(status, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "state:"):
			online = strings.TrimSpace(strings.TrimPrefix(line, "state:")) == "ONLINE"
		case strings.HasPrefix(line, "scan:"):
			scan = strings.TrimSpace(strings.TrimPrefix(line, "scan:"))
		case strings.HasPrefix(line, "errors:"):
			clean = strings.TrimSpace(strings.TrimPrefix(line, "errors:")) == "No known data errors"
		default:
			fields := strings.Fields(line)
			if len(fields) >= 2 && member != "" && strings.TrimSuffix(path.Base(fields[0]), "-part1") == path.Base(member) {
				found = fields[1] == "ONLINE"
			}
		}
	}
	if !online || !found || !clean || !strings.HasPrefix(scan, "resilvered ") || !strings.Contains(scan, " with 0 errors") {
		return fmt.Errorf("could not verify a clean resilver and online member %s (%s). Check zpool status before continuing", member, scan)
	}
	return nil
}

// diskNext runs the quick steps after one that was followed. One that
// fails ends the job there, like a failing first step does: it is never
// run again on the next tick against a half-swapped disk (#88).
func (r *Runner) diskNext(ctx context.Context, j *Job) error {
	if err := r.diskStart(ctx, j); err != nil {
		r.diskFail(ctx, j, err.Error()+"; the steps after it didn't run")
	}
	return nil
}

func lastN(l []string, n int) []string {
	if len(l) > n {
		return l[len(l)-n:]
	}
	return l
}

// swapFstab replaces exactly one fstab line, backing the file up first.
func (r *Runner) swapFstab(j *Job, s Step) error {
	cur, err := r.Host.ReadFile("/etc/fstab")
	if err != nil {
		return err
	}
	lines := strings.Split(string(cur), "\n")
	n := 0
	for i, l := range lines {
		if strings.TrimSpace(l) == strings.TrimSpace(s.Old) {
			lines[i] = s.New
			n++
		}
	}
	if n == 0 && slices.ContainsFunc(lines, func(l string) bool { return strings.TrimSpace(l) == strings.TrimSpace(s.New) }) {
		return nil // done already, or never changed (the way back)
	}
	if n != 1 {
		return fmt.Errorf("/etc/fstab: expected the line %q once, found it %d times; left as it is", s.Old, n)
	}
	backup := fmt.Sprintf("/etc/packrat/backup/etc_fstab.%s", r.now().UTC().Format("20060102-150405"))
	if err := r.Host.WriteFile(backup, cur); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	j.logf(r.now(), "~ /etc/fstab (backup "+backup+")")
	if err := r.Host.WriteFile("/etc/fstab", []byte(strings.Join(lines, "\n"))); err != nil {
		return err
	}
	_, err = r.Host.Run(context.Background(), "systemctl", "daemon-reload")
	return err
}

// rebuilt clears the mark of an unfinished rebuild: at dir, or "" for
// every disk of the pool.
func (r *Runner) rebuilt(pool, dir string) error {
	ps, err := r.Config.Pools()
	if err != nil {
		return err
	}
	for _, p := range ps {
		if p.ID != pool {
			continue
		}
		had := false
		for i := range p.Disks {
			if p.Disks[i].Rebuilding && (dir == "" || p.Disks[i].Dir == dir) {
				p.Disks[i].Rebuilding, had = false, true
			}
		}
		if had {
			return r.Config.SavePool(p)
		}
	}
	return nil
}

// forcedClear clears the marks once a sync that was asked for anyway has
// found the parity current, or made it so: the owner said the disks are
// complete.
func (r *Runner) forcedClear(j *Job, now time.Time) {
	if !j.Force || r.Config == nil {
		return
	}
	if err := r.rebuilt(j.Pool, ""); err != nil {
		j.logf(now, "couldn't record that the disks are rebuilt: "+err.Error())
	}
}

// unrebuilt says which disk's rebuild from parity didn't finish ("" none).
// A sync would make the parity match the disk as it is, and then the files
// not yet rebuilt are gone for good.
func (r *Runner) unrebuilt(j *Job) (string, error) {
	if r.Config == nil {
		return "", nil
	}
	ps, err := r.Config.Pools()
	if err != nil {
		return "", err
	}
	for _, p := range ps {
		for _, d := range p.Disks {
			if p.ID == j.Pool && d.Rebuilding {
				return fmt.Sprintf("Skipped by the guard: the rebuild of %s (%s) from parity didn't finish, and a sync now would lose the files it hasn't brought back. Rebuild it again (snapraid fix), or sync anyway if it's complete", d.Label, d.Dir), nil
			}
		}
	}
	return "", nil
}

// swapRecord points a SnapRAID disk's record at its new filesystem, so
// maintenance accepts the new disk at that mount point.
func (r *Runner) swapRecord(j *Job, s Step) error {
	ps, err := r.Config.Pools()
	if err != nil {
		return err
	}
	for _, p := range ps {
		if p.ID != s.Pool {
			continue
		}
		for i := range p.Disks {
			if p.Disks[i].Dir == s.Dir {
				p.Disks[i].UUID = s.New
				j.logf(r.now(), "~ pools.toml: "+s.Dir+" is now filesystem "+s.New)
				return r.Config.SavePool(p)
			}
		}
		return fmt.Errorf("pools.toml: %s has no disk at %s", p.Name, s.Dir)
	}
	return fmt.Errorf("pools.toml: no pool %s", s.Pool)
}

// unitDesc keeps a unit description to the characters the allowlist
// takes (labels can have parentheses, commas, quotes).
func unitDesc(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune(" ·:./_+-", r):
			b.WriteRune(r)
		case r == '(' || r == ')' || r == ',' || r == '\'' || r == '"':
			// dropped
		default:
			b.WriteRune(' ')
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	if len(out) > 120 {
		out = out[:120]
	}
	return out
}

var reShowRawDev = regexp.MustCompile(`^\s*devid\s+(\d+)\s+size\s+\d+\s+used\s+(\d+)\s+path`)

// btrfsRemoveProgress follows btrfs device remove: the data left on the
// device (btrfs filesystem show --raw), against what it held at the first
// look, gives the share done and the time left.
func (r *Runner) btrfsRemoveProgress(ctx context.Context, j *Job, s Step, base, share float64) {
	devid, mount := s.Cmd[3], s.Cmd[4]
	out, err := r.Host.Run(ctx, "btrfs", "filesystem", "show", "--raw", mount)
	if err != nil {
		return
	}
	var used int64 = -1
	for _, l := range strings.Split(string(out), "\n") {
		if m := reShowRawDev.FindStringSubmatch(l); m != nil && m[1] == devid {
			used, _ = strconv.ParseInt(m[2], 10, 64)
		}
	}
	if used < 0 {
		return
	}
	start, _ := strconv.ParseInt(j.Params["btr-start"], 10, 64)
	if start <= 0 || used > start {
		start = used
		j.Params["btr-start"] = strconv.FormatInt(used, 10)
		j.Params["btr-t0"] = r.now().UTC().Format(time.RFC3339)
	}
	if start == 0 {
		return
	}
	moved := start - used
	frac := float64(moved) / float64(start)
	j.Progress = base + frac*share
	j.ProgressText = fmt.Sprintf("%s · %.0f%% · %s of %s moved", s.Label, frac*100, size(moved), size(start))
	if t0, err := time.Parse(time.RFC3339, j.Params["btr-t0"]); err == nil && moved > 0 {
		el := r.now().Sub(t0)
		left := time.Duration(float64(el) * float64(used) / float64(moved))
		if h, mn := int(left.Hours()), int(left.Minutes())%60; h > 0 {
			j.ETA = fmt.Sprintf("%d h %d min to go", h, mn)
		} else {
			j.ETA = fmt.Sprintf("%d min to go", max(mn, 1))
		}
	}
}
