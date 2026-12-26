package jobs

// The replacing part of a copy (Q55): once everything new is copied, one
// rsync for each recycle bin replaces the files the review listed. Their
// names are in a file beside the database (sys.CopyList), as there can be
// very many.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"packrat/internal/files"
	"packrat/internal/sys"
)

func (r *Runner) copyList(job int64, i int) string {
	p := sys.CopyList(job, i)
	if r.CopyLists != "" { // tests
		p = filepath.Join(r.CopyLists, filepath.Base(p))
	}
	return p
}

var copyListJob = regexp.MustCompile(`^packrat-job-([0-9]+)-replace-[0-9]+\.list$`)

// copySaveLists writes a queued copy's lists, and drops those of jobs that
// aren't active anymore.
func (r *Runner) copySaveLists(j *Job, steps []files.CopyReplace, active []*Job) error {
	old, _ := filepath.Glob(filepath.Join(filepath.Dir(r.copyList(0, 0)), "packrat-job-*-replace-*.list"))
	for _, p := range old {
		m := copyListJob.FindStringSubmatch(filepath.Base(p))
		used := m == nil
		for _, a := range active {
			used = used || strconv.FormatInt(a.ID, 10) == m[1]
		}
		if !used {
			os.Remove(p) //nolint:errcheck
		}
	}
	for i, st := range steps {
		if err := os.WriteFile(r.copyList(j.ID, i), []byte(strings.Join(st.Names, "\x00")+"\x00"), 0o600); err != nil {
			return fmt.Errorf("saving the list of files to replace: %w", err)
		}
	}
	return nil
}

func (r *Runner) copyNames(job int64, i int) ([]string, error) {
	b, err := os.ReadFile(r.copyList(job, i))
	if err != nil {
		return nil, errors.New("the list of files to replace is gone: nothing more was replaced. Review the copy again")
	}
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00"), nil
}

func binParam(i int) string { return "bin" + strconv.Itoa(i) }

// copyNext goes on after an rsync ended: with the next replacing one, or
// the comparison.
func (r *Runner) copyNext(ctx context.Context, j *Job, c files.CopyJob) error {
	i := 0
	if j.Step == "replace" {
		i, _ = strconv.Atoi(j.Params["replacing"])
		i++
	}
	if i < len(c.Steps) {
		j.Params["replacing"] = strconv.Itoa(i)
		if err := r.copyReplace(ctx, j, c); err != nil {
			j.Unit, j.Launching = "", ""
			j.finish(r.now(), Failed, "error", strings.TrimSuffix(err.Error(), ".")+". "+strings.TrimSpace(r.copyEnd(j, c))+again)
		}
		return nil
	}
	j.Step, j.Progress, j.ProgressText, j.ETA = "compare", 99, "Comparing both sides", ""
	return r.copyCompare(j, c)
}

// copyReplace starts the replacing rsync Params["replacing"] names.
func (r *Runner) copyReplace(ctx context.Context, j *Job, c files.CopyJob) error {
	i, err := strconv.Atoi(j.Params["replacing"])
	if err != nil || i < 0 || i >= len(c.Steps) {
		return errors.New("cannot tell what to replace next")
	}
	ends := c
	ends.Need = 0 // what's new is there by now
	if err := r.checkCopy(ends); err != nil {
		return err
	}
	st := c.Steps[i]
	bin := j.Params[binParam(i)]
	if bin == "" { // not when packratd restarted while starting it
		names, err := r.copyNames(j.ID, i)
		if err != nil {
			return err
		}
		if bin, err = files.MakeCopyBin(st, c.BinUser, r.now(), names); err != nil {
			return err
		}
		j.Params[binParam(i)] = bin
	}
	args := sys.ReplaceArgs(c.Mode, c.Replace == files.ReplaceNewer, sys.CopyList(j.ID, i), st.Backup(bin), st.Base)
	j.Step, j.ProgressText, j.ETA = "replace", "Replacing "+countOf(st.Count, "file", "files"), ""
	return r.copyUnit(ctx, j, c, "replace", "rsync "+strings.Join(args, " "), args)
}

// copyReplaced counts what each step replaced (the old files in its bin).
func (r *Runner) copyReplaced(job int64, params map[string]string, c files.CopyJob) (total int64, bins []string) {
	for i, st := range c.Steps {
		bin := params[binParam(i)]
		if bin == "" {
			continue
		}
		names, err := r.copyNames(job, i)
		if err != nil {
			continue
		}
		if n := files.CloseCopyBin(st, bin, names); n > 0 {
			total += n
			bins = append(bins, bin)
		}
	}
	return total, bins
}

// copyEnd closes the bins and drops the lists of a copy that ends before
// its comparison, and says what it replaced.
func (r *Runner) copyEnd(j *Job, c files.CopyJob) string {
	n, bins := r.copyReplaced(j.ID, j.Params, c)
	r.copyDropLists(j.ID, c)
	if n == 0 {
		return ""
	}
	j.Params["replaced"] = strconv.FormatInt(n, 10)
	j.logf(r.now(), "The files replaced are in "+strings.Join(bins, ", "))
	return " " + countOf(n, "file was", "files were") + " replaced: the old ones are in the recycle bin."
}

func (r *Runner) copyDropLists(job int64, c files.CopyJob) {
	for i := range c.Steps {
		os.Remove(r.copyList(job, i)) //nolint:errcheck
	}
}
