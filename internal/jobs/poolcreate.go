package jobs

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"packrat/internal/storage"
	"packrat/internal/sys"
)

// Creating a pool as a job: formatting takes minutes on large disks, so it
// runs in units that go on without the page that asked, and through a
// restart of packratd. Every other step can be run twice: a job picked up
// again finds what is done already.

// CreatePool is the task of a job that makes a pool.
const CreatePool = "create-pool"

// FileLines is a change to a text file by its lines, so what else changed
// in the file while the disks were formatted stays. Either lines added at
// the end, or lines swapped one for one.
type FileLines struct {
	Add    []string    `json:"add,omitempty"`
	Swap   [][2]string `json:"swap,omitempty"` // old, new
	Backup string      `json:"backup,omitempty"`
}

func createText(s Step) string {
	switch s.Kind {
	case "mount":
		return strings.Join(s.Cmd, " ")
	case "unmount":
		return "umount " + s.Dir
	case "pool-branch":
		return strings.Join(s.Cmd, " ")
	case "lines", "unlines":
		t := "~ " + s.Dir
		for _, l := range s.Lines.Add {
			t += "\n  + " + l
		}
		for _, w := range s.Lines.Swap {
			t += "\n  - " + w[0] + "\n  + " + w[1]
		}
		if s.Lines.Backup != "" {
			t += "\n  backup: " + s.Lines.Backup
		}
		return t
	case "pool-record", "pool-spindown":
		return "~ " + s.Dir + "\n  " + strings.ReplaceAll(s.New, "\n", "\n  ")
	}
	return "~ " + s.Dir + ": forget " + s.Pool
}

func (r *Runner) createStep(ctx context.Context, j *Job, s Step) error {
	switch s.Kind {
	case "mount", "unmount":
		mounts, err := storage.Mounts(ctx, r.Host)
		if err != nil {
			return fmt.Errorf("couldn't read the mount table: %w", err)
		}
		at, mounted := mounts[path.Clean(s.Dir)]
		if s.Kind == "unmount" && s.New != "" && at.UUID != s.New {
			return nil // another filesystem is there: the old disk
		}
		if mounted == (s.Kind == "mount") {
			return nil // done already
		}
		cmd := s.Cmd
		if s.Kind == "unmount" {
			cmd = []string{"umount", s.Dir}
		}
		j.logf(r.now(), "$ "+strings.Join(cmd, " "))
		_, err = r.Host.Run(ctx, cmd[0], cmd[1:]...)
		return err
	case "pool-branch":
		// never a folder whose disk isn't mounted: the pool would write to
		// the system disk
		mounts, err := storage.Mounts(ctx, r.Host)
		if err != nil {
			return fmt.Errorf("couldn't read the mount table: %w", err)
		}
		if _, ok := mounts[path.Clean(s.Dir)]; !ok {
			return fmt.Errorf("%s isn't mounted", s.Dir)
		}
		// out first: mergerfs takes a folder it has already a second time
		out := slices.Clone(s.Cmd)
		for i, a := range out {
			if a == "+>"+s.Dir {
				out[i] = "-" + s.Dir
			}
		}
		for _, c := range [][]string{out, s.Cmd} {
			j.logf(r.now(), "$ "+strings.Join(c, " "))
			if _, err := r.Host.Run(ctx, c[0], c[1:]...); err != nil {
				return err
			}
		}
		return nil
	case "lines", "unlines":
		return r.editLines(j, s)
	case "pool-record":
		rec := *s.Create
		rec.Since, rec.By = r.now().UTC().Truncate(time.Second), j.By
		j.logf(r.now(), "~ "+s.Dir+": "+rec.Name+" is managed by Packrat")
		return r.Config.SavePool(rec)
	case "pool-spindown":
		j.logf(r.now(), fmt.Sprintf("~ %s: idle disks are spun down after %d minutes", s.Dir, s.After))
		return r.Config.SetSpindownPool(s.Pool, s.After)
	case "pool-forget":
		return r.Config.RemovePool(s.Pool)
	}
	return fmt.Errorf("unknown step %q", s.Kind)
}

// editLines makes a FileLines change, or takes it back (unlines). A change
// that is there already (or gone already) is left as it is.
func (r *Runner) editLines(j *Job, s Step) error {
	cur, err := r.Host.ReadFile(s.Dir)
	if err != nil && !sys.IsNotExist(err) {
		return err
	}
	text, err := s.Lines.apply(string(cur), s.Kind == "unlines")
	if err != nil {
		return fmt.Errorf("%s: %w; left as it is", s.Dir, err)
	}
	if text == string(cur) {
		return nil
	}
	if s.Kind == "lines" && s.Lines.Backup != "" && len(cur) > 0 {
		if err := r.Host.WriteFile(s.Lines.Backup, cur); err != nil {
			return fmt.Errorf("backup: %w", err)
		}
	}
	j.logf(r.now(), "~ "+s.Dir)
	return r.Host.WriteFile(s.Dir, []byte(text))
}

func (f *FileLines) apply(text string, back bool) (string, error) {
	if len(f.Add) > 0 {
		block := strings.Join(f.Add, "\n") + "\n"
		at := -1
		if strings.HasPrefix(text, block) {
			at = 0
		} else if i := strings.Index(text, "\n"+block); i >= 0 {
			at = i + 1
		}
		switch {
		case back && at >= 0:
			text = text[:at] + text[at+len(block):]
		case !back && at < 0:
			if text != "" && !strings.HasSuffix(text, "\n") {
				text += "\n"
			}
			text += block
		}
	}
	if len(f.Swap) == 0 {
		return text, nil
	}
	ls := strings.Split(text, "\n")
	for _, w := range f.Swap {
		from, to := w[0], w[1]
		if back {
			from, to = to, from
		}
		found, there := false, false
		for i, l := range ls {
			if l == from {
				ls[i], found = to, true
			} else if l == to {
				there = true
			}
		}
		if !found && !there {
			return "", errors.New("the line “" + from + "” isn't there any more")
		}
	}
	return strings.Join(ls, "\n"), nil
}

// formatting: a step that makes a filesystem, the part that takes long and
// can be stopped.
func formatting(s Step) bool {
	return s.Kind == "unit" && len(s.Cmd) > 0 && strings.HasPrefix(s.Cmd[0], "mkfs.")
}

// createProgress counts the long steps only: the mounts and files at the
// end take a second, however many there are.
func createProgress(j *Job, steps []Step, at int) {
	n, done := 0, 0
	for i, s := range steps {
		if s.Kind == "unit" {
			n++
			if i < at {
				done++
			}
		}
	}
	if n == 0 {
		return
	}
	j.Progress = float64(done) / float64(n) * 100
	if n > 1 && steps[at].Kind == "unit" {
		j.ProgressText = fmt.Sprintf("%s · %d of %d", steps[at].Label, done+1, n)
	}
}

// withNote adds where things stand to a job's result.
func withNote(j *Job, msg string) string {
	if n := j.Params["note"]; n != "" {
		return strings.TrimSuffix(msg, ".") + ". " + n
	}
	return msg
}

// Creating is the job that is making a pool now (nil: none), and the disks
// (by-id) it makes it on.
func (s *Store) Creating() (*Job, []string) {
	active, err := s.Active()
	if err != nil {
		return nil, nil
	}
	for _, j := range active {
		if j.Task == CreatePool {
			return j, strings.Fields(j.Params["setup"])
		}
	}
	return nil, nil
}
