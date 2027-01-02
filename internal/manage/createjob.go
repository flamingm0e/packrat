package manage

import (
	"context"
	"fmt"
	"strings"
	"time"

	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
	"packrat/internal/sys"
)

// A new SnapRAID or mdadm pool is formatted by a job: that takes minutes
// on large disks. The plan's checks, wiping and partitioning run first, as
// they always did, so a disk that turns out to be busy says so at once;
// everything from the first mkfs on is the job's. ZFS and Btrfs pools take
// one command and a few seconds, and stay without one (a ZFS passphrase
// must never be stored, which a job's steps are).

// SettingUp is the pool being made right now (nil: none).
func (m *Manager) SettingUp() *inventory.Setup {
	if s := m.making.Load(); s != nil {
		c := *s
		return &c
	}
	if m.Creating == nil {
		return nil
	}
	j, ds := m.Creating()
	if j == nil {
		return nil
	}
	return &inventory.Setup{Pool: j.PoolName, Engine: j.Engine, Disks: ds, JobID: j.ID, Progress: j.Progress, ProgressText: j.ProgressText}
}

// beingMade refuses a change that would get in the way of a pool being
// made: another create (they share /etc/fstab, mount points and names), or
// anything on that pool before it's there.
func (m *Manager) beingMade(o Options) error {
	s := m.SettingUp()
	if s == nil {
		return nil
	}
	key := strings.TrimPrefix(strings.TrimPrefix(o.Pool, s.Engine+"-"), "md/")
	if o.Action != "create" && !strings.EqualFold(key, s.Pool) {
		return nil
	}
	job := ""
	if s.JobID > 0 {
		job = fmt.Sprintf(" (job %d)", s.JobID)
	}
	return inputErr("%s is being created%s: wait until it's done", s.Pool, job)
}

// createAsJob moves the plan's steps from the first mkfs on (or the erasing of the
// new array before it) into a job.
func createAsJob(pl *Plan, picked []disks.Disk) error {
	first := -1
	for i, op := range pl.Ops {
		if op.Kind == "run" && (strings.HasPrefix(op.Cmd[0], "mkfs.") || op.Cmd[0] == "wipefs" && sys.MDDevice(op.Cmd[len(op.Cmd)-1])) {
			first = i
			break
		}
	}
	if first < 0 {
		return fmt.Errorf("the plan for %s formats nothing", pl.Name)
	}
	job := Op{Kind: "job", Why: "Format the disks and finish " + pl.Name, undoFrom: -1}
	var undo []jobs.Step // in the order of the steps; run backward
	back := func(s jobs.Step) {
		if job.undoFrom < 0 {
			job.undoFrom = len(job.Steps)
		}
		undo = append(undo, s)
	}
	for _, op := range pl.Ops[first:] {
		st := jobs.Step{Kind: "run", Label: op.Why, Cmd: op.Cmd}
		schedule := false
		switch {
		case op.Kind == "file":
			l, err := fileLines(op)
			if err != nil {
				return err
			}
			st = jobs.Step{Kind: "lines", Label: op.Why, Dir: op.Path, Lines: l}
			schedule = !storageFile(op.Path)
		case op.Kind == "config" && op.record != nil:
			rec := *op.record
			rec.Since, rec.By = time.Time{}, "" // filled in when it's saved
			st = jobs.Step{Kind: "pool-record", Label: op.Why, Dir: op.Path, New: strings.Join(op.Diff, "\n"), Create: &rec}
			back(jobs.Step{Kind: "pool-forget", Label: "Forget " + rec.Name + " again", Dir: op.Path, Pool: rec.ID})
		case op.spinAfter > 0: // forgotten with the pool's record
			st = jobs.Step{Kind: "pool-spindown", Label: op.Why, Dir: op.Path, New: strings.Join(op.Diff, "\n"), Pool: op.spinID, After: op.spinAfter}
		case op.Kind != "run":
			return fmt.Errorf("a job can't run the step %q", op.Why)
		case strings.HasPrefix(op.Cmd[0], "mkfs."):
			st.Kind = "unit"
			st.Label, _, _ = strings.Cut(strings.Replace(op.Why, "Format it", "Format "+pl.Name, 1), " (no reserved")
		case op.Cmd[0] == "dracut" || op.Cmd[0] == "update-initramfs":
			st.Kind, st.Label = "unit", "Rebuild the initramfs"
		case op.Cmd[0] == "mount":
			st.Kind, st.Dir = "mount", op.Cmd[len(op.Cmd)-1]
		case op.Cmd[0] == "systemctl" && op.Cmd[1] == "disable":
			schedule = true
		}
		// A SnapRAID array that fails partway is no pool anyone can adopt:
		// it's taken back whole (#84). An md array is up from its first
		// command on, and keeps what it needs at boot; only old schedules
		// that were turned off come back.
		switch {
		case st.Kind == "lines" && (schedule || pl.Engine == "snapraid"):
			u := st
			u.Kind, u.Label = "unlines", "Put back "+st.Dir
			back(u)
		case schedule:
			back(jobs.Step{Kind: "run", Label: "Turn " + op.Cmd[3] + " back on", Cmd: []string{"systemctl", "enable", "--now", op.Cmd[3]}})
		case pl.Engine == "snapraid" && st.Kind == "mount":
			back(jobs.Step{Kind: "unmount", Label: "Unmount " + st.Dir, Dir: st.Dir})
		case pl.Engine == "snapraid" && len(op.Cmd) == 3 && op.Cmd[1] == "start":
			back(jobs.Step{Kind: "unmount", Label: "Unmount " + pl.Record.Mount, Dir: pl.Record.Mount})
		}
		job.Steps = append(job.Steps, st)
	}
	for i := len(undo) - 1; i >= 0; i-- {
		job.undo = append(job.undo, undo[i])
	}
	job.note = "Disks that were wiped, partitioned or formatted stay that way; nothing else was changed. Create the pool again when you're ready"
	job.undoDone = "The disks stay formatted; the mounts, the file changes and Packrat's record were undone. Fix the problem and create the pool again"
	if pl.Engine == "snapraid" {
		job.undo = append(job.undo, jobs.Step{Kind: "run", Label: "Reload systemd", Cmd: []string{"systemctl", "daemon-reload"}})
	} else {
		job.note = "The array md/" + pl.Name + " is up, but Packrat doesn't manage it. /etc/fstab and mdadm.conf keep any lines the job added, because the array needs them at boot. If it's formatted and mounted, adopt it (Import or adopt); if not, clear its disks and create the pool again"
		job.undoDone = job.note
	}
	pl.Ops = append(pl.Ops[:first:first], job)
	for _, d := range picked {
		pl.jobDisks = append(pl.jobDisks, d.Name)
	}
	return nil
}

// fileLines is a planned file edit as the lines it adds or swaps, so the
// job, minutes later, keeps what else changed in the file since.
func fileLines(op Op) (*jobs.FileLines, error) {
	l := &jobs.FileLines{}
	for _, d := range op.Diff {
		if b, ok := strings.CutPrefix(d, "  backup: "); ok {
			l.Backup = b
		}
	}
	before := op.before
	if before != "" && !strings.HasSuffix(before, "\n") {
		before += "\n"
	}
	if add, ok := strings.CutPrefix(op.after, before); ok && add != "" {
		l.Add = strings.Split(strings.TrimSuffix(add, "\n"), "\n")
		return l, nil
	}
	a, b := strings.Split(op.before, "\n"), strings.Split(op.after, "\n")
	if len(a) != len(b) {
		return nil, fmt.Errorf("%s: can't tell which lines change", op.Path)
	}
	for i := range a {
		if a[i] != b[i] {
			l.Swap = append(l.Swap, [2]string{a[i], b[i]})
		}
	}
	return l, nil
}

// queueJob hands a job op to the runner.
func (m *Manager) queueJob(ctx context.Context, pl *Plan, op Op, user string) (int64, error) {
	if m.Queue == nil {
		return 0, fmt.Errorf("jobs aren't available")
	}
	title := map[string]string{"add-disk": "Add a disk · ", "replace-disk": "Replace a disk · ", "remove-disk": "Remove a disk · ", "create": "Create a pool · "}[pl.Action] + pl.Name
	d := jobs.DiskJob{Task: pl.Action, Pool: pl.Pool, PoolName: pl.Name, Engine: pl.Engine, Title: title, Disks: append([]string(nil), pl.jobDisks...), Steps: op.Steps}
	if pl.Action == "create" {
		d.Task, d.Undo, d.UndoFrom, d.UndoDone, d.Note = jobs.CreatePool, op.undo, op.undoFrom, op.undoDone, op.note
		if s := m.making.Load(); s != nil {
			d.Setup = s.Disks
		}
	} else if len(op.undo) > 0 {
		d.Undo, d.UndoFrom, d.UndoDone = op.undo, op.undoFrom, op.undoDone
	}
	return m.Queue(ctx, d, user)
}
