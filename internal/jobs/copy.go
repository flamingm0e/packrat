package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"packrat/internal/files"
	"packrat/internal/sys"
)

// Copies between shares, pools and disks (Phase 16): rsync in a transient
// unit that can write only to the destination's place, then a comparison
// that lists what wasn't copied. Copies to and from remotes are disk jobs
// running rclone (api.filesCopy).

// CopyFiles is what the API hands over.
type CopyFiles struct {
	Title string
	// Key names the same copy again: a later one that works clears an
	// earlier failure.
	Key string
	Job files.CopyJob
	Cmd string // as reviewed
	// Uses are the managed pools and disks at both ends, by the names
	// Busy is asked for. SnapRAID: those that are SnapRAID arrays.
	Uses, SnapRAID []string
}

// DiskUse is how a disk mounted outside a pool is named in Uses.
func DiskUse(mount string) string { return "disk " + mount }

// SubmitCopy queues a reviewed copy.
func (r *Runner) SubmitCopy(ctx context.Context, c CopyFiles, user string) (*Job, error) {
	b, err := json.Marshal(c.Job)
	if err != nil {
		return nil, err
	}
	if user == "local" {
		user = "pkr on the NAS"
	}
	j := &Job{Kind: "copy", Task: "copy-files", Pool: "copy-" + c.Key, Title: c.Title, Disks: []string{}, State: Waiting, Progress: -1,
		By: user, Due: r.now(), Commands: strings.Split(c.Cmd, "\n"),
		Params: map[string]string{"copy": string(b), "uses": strings.Join(c.Uses, "\n"), "snapraid": strings.Join(c.SnapRAID, "\n"), "into": c.Job.Dst}}
	j.logf(r.now(), "Asked for by "+user)
	r.mu.Lock()
	active, err := r.Store.Active()
	if err == nil {
		for _, a := range active {
			if a.Pool == j.Pool {
				r.mu.Unlock()
				return nil, inputErr("this copy is already %s (job %d)", a.State, a.ID)
			}
		}
		err = r.Store.Save(j)
	}
	if err == nil && len(c.Job.Steps) > 0 {
		if err = r.copySaveLists(j, c.Job.Steps, active); err != nil {
			r.copyDropLists(j.ID, c.Job)
			j.finish(r.now(), Failed, "error", err.Error())
			r.Store.Save(j) //nolint:errcheck
		}
	}
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	r.wake()
	return j, nil
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func copyJob(j *Job) (c files.CopyJob, err error) {
	err = json.Unmarshal([]byte(j.Params["copy"]), &c)
	return c, err
}

func (r *Runner) checkCopy(c files.CopyJob) error {
	if r.CopyCheck != nil {
		return r.CopyCheck(c)
	}
	return files.CheckCopy(c)
}

// copyStart starts rsync.
func (r *Runner) copyStart(ctx context.Context, j *Job) error {
	c, err := copyJob(j)
	if err != nil {
		return err
	}
	if j.Step == "replace" { // packratd restarted while starting it
		return r.copyReplace(ctx, j, c)
	}
	if err := r.checkCopy(c); err != nil {
		return err
	}
	j.Step = "copy"
	j.Progress, j.ProgressText = 0, "Starting"
	return r.copyUnit(ctx, j, c, "copy", j.Commands[0], sys.CopyArgs(c.Mode, c.Srcs, c.Dst))
}

// copyUnit starts one of a copy's rsyncs, confined to the place written to.
func (r *Runner) copyUnit(ctx context.Context, j *Job, c files.CopyJob, step, shown string, args []string) error {
	j.Unit = sys.JobUnit(j.ID, step)
	j.logf(r.now(), "$ "+shown+"   (unit "+j.Unit+")")
	j.Launching = j.Unit
	if r.Store != nil {
		if err := r.Store.Save(j); err != nil {
			return err
		}
	}
	_, err := r.Host.Run(ctx, "systemd-run", sys.CopyUnitArgs(j.Unit, fmt.Sprintf("Packrat job %d: %s", j.ID, step), c.Root, c.User, args)...)
	if err != nil {
		if loaded, _ := r.unitLoaded(ctx, j.Unit); loaded {
			j.logf(r.now(), j.Unit+" is already running: following it")
			err = nil
		}
	}
	j.Launching = ""
	r.hurry.Store(true)
	return err
}

// copyProgress reads rsync's own progress: bytes copied and the rate. Its
// percentage is of what it has found so far, so the review's size is used.
var copyRate = regexp.MustCompile(`^([0-9.]+)([kMGT]?)B/s$`)

func (r *Runner) copyProgress(unit string) (done, rate int64, ok bool) {
	lines := r.rsyncTail(unit)
	for i := len(lines) - 1; i >= 0; i-- {
		m := progress2.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		done, _ = strconv.ParseInt(strings.ReplaceAll(m[1], ",", ""), 10, 64)
		if x := copyRate.FindStringSubmatch(m[3]); x != nil {
			f, _ := strconv.ParseFloat(x[1], 64)
			rate = int64(f * float64(unitOf(x[2])))
		}
		return done, rate, true
	}
	return 0, 0, false
}

func unitOf(p string) int64 {
	return map[string]int64{"": 1, "k": 1 << 10, "M": 1 << 20, "G": 1 << 30, "T": 1 << 40}[p]
}

func copyLeft(sec int64) string {
	switch {
	case sec < 60:
		return "less than a minute left"
	case sec < 3600:
		return fmt.Sprintf("about %d min left", (sec+30)/60)
	}
	return fmt.Sprintf("about %d h %02d min left", sec/3600, sec%3600/60)
}

func (r *Runner) copyPoll(ctx context.Context, j *Job) error {
	c, err := copyJob(j)
	if err != nil {
		return err
	}
	if j.Step == "compare" {
		return r.copyCompare(j, c)
	}
	running, status, err := r.unitState(ctx, j.Unit)
	if err != nil {
		return err
	}
	done, rate, ok := r.copyProgress(j.Unit)
	before, _ := strconv.ParseInt(j.Params["done_before"], 10, 64)
	if done += before; ok {
		j.Params["copied_bytes"] = strconv.FormatInt(done, 10)
	}
	if running {
		if !ok {
			if j.Step == "copy" {
				j.ProgressText = "Looking at the files"
			}
			return nil
		}
		total := max(c.Bytes, 1)
		j.Progress = min(float64(done)*100/float64(total), 99)
		j.ProgressText = files.Size(done) + " of " + files.Size(c.Bytes)
		j.ETA = ""
		if rate > 0 {
			j.ProgressText += " · " + files.Size(rate) + "/s"
			if done < c.Bytes {
				j.ETA = copyLeft((c.Bytes - done) / rate)
			}
		}
		return nil
	}
	lines := r.unitOutput(ctx, j.Unit, false)
	if len(lines) > 120 {
		lines = append([]string{fmt.Sprintf("… (%d lines before)", len(lines)-120)}, lines[len(lines)-120:]...)
	}
	for _, l := range lines {
		j.Log = append(j.Log, "          "+l)
	}
	r.copyClear(ctx, j)
	switch status {
	case 0, 23, 24: // 23: some couldn't be copied, 24: some were deleted meanwhile
		if j.Params["exit"] != "23" {
			j.Params["exit"] = strconv.Itoa(status)
		}
		if ok {
			j.Params["done_before"] = strconv.FormatInt(done, 10)
		}
		return r.copyNext(ctx, j, c)
	case -1:
		j.finish(r.now(), Failed, "error", "The copy was cut off (did the NAS restart?)."+r.copyEnd(j, c)+again)
	case 11:
		j.finish(r.now(), Failed, "error", "Writing failed: is "+c.Dst+" full?"+r.copyEnd(j, c)+again)
	default:
		j.finish(r.now(), Failed, "error", fmt.Sprintf("rsync failed (exit %d): %s.", status, orDef(rsyncExit[status], "see the log"))+r.copyEnd(j, c)+again)
	}
	return nil
}

const again = " The files copied so far are complete; copy again to carry on"

// copyClear drops the ended unit and its progress file.
func (r *Runner) copyClear(ctx context.Context, j *Job) {
	unit := j.Unit
	r.Host.Run(ctx, "systemctl", "stop", unit)         //nolint:errcheck
	r.Host.Run(ctx, "systemctl", "reset-failed", unit) //nolint:errcheck
	os.Remove(sys.JobOut(unit))                        //nolint:errcheck
	j.Unit = ""
}

// comparison is a copy's last step, done in the background: a large tree
// takes a while to read. After a restart of packratd it starts over.
type comparison struct {
	cancel context.CancelFunc
	done   chan struct{}
	res    *files.CopyResult
	bins   []string
	err    error
	// a move's last part
	moved   *files.Moved
	moveErr error
}

// copyCompare follows the comparison (r.mu is held), and ends the job.
func (r *Runner) copyCompare(j *Job, c files.CopyJob) error {
	x := r.compares[j.ID]
	if x == nil {
		ctx, cancel := context.WithCancel(context.Background())
		x = &comparison{cancel: cancel, done: make(chan struct{})}
		if r.compares == nil {
			r.compares = map[int64]*comparison{}
		}
		r.compares[j.ID] = x
		since := r.now()
		if j.Started != nil {
			since = *j.Started
		}
		id, params := j.ID, map[string]string{}
		for i := range c.Steps {
			params[binParam(i)] = j.Params[binParam(i)]
		}
		go func() {
			var n int64
			n, x.bins = r.copyReplaced(id, params, c)
			if x.res, x.err = files.CompareCopy(ctx, c, since); x.err == nil {
				x.res.Replaced = n
				x.res.Copied = max(x.res.Copied-n, 0)
			}
			if c.Move && x.err == nil && ctx.Err() == nil {
				x.moved, x.moveErr = r.finishMove(ctx, c, since)
			}
			close(x.done)
		}()
	}
	select {
	case <-x.done:
	case <-time.After(200 * time.Millisecond): // most are done at once
		return nil
	}
	x.cancel()
	delete(r.compares, j.ID)
	r.copyDropLists(j.ID, c)
	now := r.now()
	if len(x.bins) > 0 {
		j.logf(now, "The files replaced are in "+strings.Join(x.bins, ", "))
	}
	if x.err != nil {
		text := "Copied, but comparing both sides failed: " + x.err.Error()
		if c.Move {
			text += ". The originals are all still there"
		}
		j.finish(now, Done, "warn", text)
		return nil
	}
	res := x.res
	b, _ := json.Marshal(res)
	j.Params["result"] = string(b)
	// what rsync last said misses its end
	j.Params["copied_bytes"] = strconv.FormatInt(res.Bytes, 10)
	text := fmt.Sprintf("%s copied, %s", countOf(res.Copied, "file", "files"), files.Size(res.Bytes))
	if res.Replaced > 0 {
		text = fmt.Sprintf("%s copied and %d replaced, %s; the old ones are in the recycle bin", countOf(res.Copied, "file", "files"), res.Replaced, files.Size(res.Bytes))
	}
	outcome := "ok"
	if c.Move {
		text = r.moveResult(j, c, x)
		if x.moveErr != nil || x.moved != nil && len(x.moved.Stays) > 0 {
			outcome = "warn"
		}
		b, _ := json.Marshal(res) // with what moveResult put in
		j.Params["result"] = string(b)
	}
	list := func(what string, names []string, total int64) {
		j.logf(now, what)
		for _, f := range names {
			j.Log = append(j.Log, "          "+f)
		}
		if more := total - int64(len(names)); more > 0 {
			j.Log = append(j.Log, fmt.Sprintf("          … and %d more", more))
		}
	}
	if res.DifferN > 0 {
		text += fmt.Sprintf("; %s not copied: a different file has the name", countOf(res.DifferN, "file", "files"))
		list("Not copied, a different file has the name:", res.Differ, res.DifferN)
	}
	if res.Links > 0 {
		text += "; " + countOf(res.Links, "link", "links") + " left out"
	}
	if res.MissN > 0 {
		outcome = "warn"
		text += fmt.Sprintf("; %s couldn't be copied (see the log)", countOf(res.MissN, "file", "files"))
		list("Couldn't be copied:", res.Missing, res.MissN)
	} else if j.Params["exit"] == "23" && res.DifferN == 0 || c.Replace != "" && res.DifferN > c.Kept {
		outcome = "warn"
		text += "; rsync reported problems (see the log)"
	}
	j.finish(now, Done, outcome, text)
	return nil
}

func countOf(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// copyCanceled is what a canceled copy says it left.
func (r *Runner) copyCanceled(j *Job) (s string) {
	c, cerr := copyJob(j)
	if x := r.compares[j.ID]; x != nil {
		x.cancel()
		if c.Move { // what's on its way to the recycle bin gets there
			<-x.done
		}
		delete(r.compares, j.ID)
		if c.Move && x.res != nil && x.moved != nil && x.moved.Moved > 0 {
			return ". It was nearly done: " + r.moveResult(j, c, x)
		}
	}
	if cerr == nil && c.Move {
		defer func() { s += ". The originals are all still there" }()
	}
	replaced := ""
	if c, err := copyJob(j); err == nil {
		replaced = strings.TrimSuffix(strings.Replace(r.copyEnd(j, c), " ", ". ", 1), ".")
	}
	n, _ := strconv.ParseInt(j.Params["copied_bytes"], 10, 64)
	if n == 0 && replaced != "" { // the progress wasn't read yet
		return replaced + ". Every file is complete: copy again to carry on"
	}
	return fmt.Sprintf(". %s is in %s, every file complete: copy again to carry on", files.Size(n), j.Params["into"]) + replaced
}

// finishMove puts the originals of a move in the recycle bin.
func (r *Runner) finishMove(ctx context.Context, c files.CopyJob, since time.Time) (*files.Moved, error) {
	if r.MoveFinish != nil {
		return r.MoveFinish(c)
	}
	return files.FinishMove(ctx, c, since, r.now(), func() bool { return r.Managing == nil || r.Managing() })
}

// moveResult says how a move ended, and records it in the copy's result.
func (r *Runner) moveResult(j *Job, c files.CopyJob, x *comparison) string {
	m := x.moved
	if m == nil {
		m = &files.Moved{Stays: []string{}}
	}
	x.res.Moved, x.res.Stays, x.res.OriginBins = m.Moved, m.Stays, m.Bins
	text := fmt.Sprintf("%s moved (%s copied, %s)", countOf(m.Moved, "item", "items"), countOf(x.res.Copied, "file", "files"), files.Size(x.res.Bytes))
	if x.res.Replaced > 0 {
		text += fmt.Sprintf(", %d replaced", x.res.Replaced)
	}
	if len(m.Bins) > 0 {
		text += "; the originals are in the recycle bin"
		j.logf(r.now(), "The originals are in the recycle bin of "+strings.Join(m.Bins, ", "))
	}
	if x.moveErr != nil {
		text += "; the originals not moved yet are still there: " + x.moveErr.Error()
	}
	if n := len(m.Stays); n > 0 {
		text += fmt.Sprintf("; %s: %s", countOf(int64(n), "item stayed where it was", "items stayed where they were"), m.Stays[0])
		if n > 1 {
			text += fmt.Sprintf(" (and %d more, see the log)", n-1)
		}
		j.logf(r.now(), "Not moved, the originals stayed:")
		for _, s := range m.Stays {
			j.Log = append(j.Log, "          "+s)
		}
	}
	return text
}

// CopyOwner is the share user a move runs as, and whether j is a copy or
// move at all: Files shows a share user only their own.
func CopyOwner(j *Job) (string, bool) {
	if j.Kind != "copy" {
		return "", false
	}
	c, err := copyJob(j)
	return c.User, err == nil
}
