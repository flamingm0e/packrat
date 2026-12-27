package replication

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/snapshots"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// RunHost runs a replication: commands, and zfs send piped into receive.
type RunHost interface {
	Host
	Pipe(ctx context.Context, from, to []string, progress func(string)) error
}

// ErrPlanChanged: the plan was edited after its run was queued.
var ErrPlanChanged = errors.New("the plan changed after this run was queued: run it again to use the new settings")

// The lines a run writes besides its log (the job reads them):
//
//	progress <percent>
//	result <what the run did>
//	warning <something to look at; the run still worked>
const (
	ProgressLine = "progress "
	ResultLine   = "result "
	WarningLine  = "warning "
)

// Run is one run of the plan name (packratd -replicate, in the job's unit),
// if the plan still has the revision rev. It writes its log with out.
func Run(ctx context.Context, h RunHost, store *config.Store, l Linked, name, rev string, now time.Time, out func(string)) error {
	cfg, err := store.Backups()
	if err != nil {
		return err
	}
	var p config.ReplicationPlan
	found := false
	for _, x := range cfg.Replication {
		if x.Name == name {
			p, found = x, true
		}
	}
	if !found {
		return fmt.Errorf("there is no replication plan %s", name)
	}
	if revision(p) != rev {
		return ErrPlanChanged
	}
	r := &run{ctx: ctx, h: h, p: p, out: out, snap: sys.ReplSnapshotName(p.Name, now.In(tz.Local()).Format("20060102-150405"))}
	if p.Target.Kind == "linked" {
		// before the snapshot: a system that no longer stores copies
		// leaves nothing behind here
		if err := r.begin(l); err != nil {
			return err
		}
		p = r.p
	}
	args := []string{"snapshot"}
	if p.Recursive {
		args = append(args, "-r")
	}
	for _, d := range p.Datasets {
		args = append(args, d+"@"+r.snap)
	}
	if err := r.cmd(append([]string{"zfs"}, args...)); err != nil {
		return fmt.Errorf("taking the snapshot: %w", err)
	}
	for i, d := range p.Datasets {
		r.part, r.parts = i, len(p.Datasets)
		if err := r.dataset(d, TargetOf(p, d)); err != nil {
			return fmt.Errorf("%s: %w", d, err)
		}
	}
	if r.linked != nil {
		r.end()
	}
	what := fmt.Sprintf("%d datasets", len(p.Datasets))
	if len(p.Datasets) == 1 {
		what = p.Datasets[0]
	}
	out(fmt.Sprintf("%sReplicated %s to %s: %s sent (snapshot %s)", ResultLine, what, Where(p.Target), size(r.sent), r.snap))
	return nil
}

type run struct {
	ctx         context.Context
	h           RunHost
	p           config.ReplicationPlan
	out         func(string)
	snap        string
	part, parts int
	waits       bool // the last transfer can be resumed later
	sent        int64
	lastShown   time.Time
	linked      Linked // a linked target
}

func (r *run) cmd(c []string) error {
	r.out("$ " + strings.Join(c, " "))
	o, err := r.h.Run(r.ctx, c[0], c[1:]...)
	if err != nil {
		if s := strings.TrimSpace(string(o)); s != "" {
			r.out("  " + s)
		}
		return explain(r.p.Target, err)
	}
	return nil
}

// dataset sends one dataset: a transfer left half-done first, then what
// changed since the newest snapshot both sides have, then prunes.
func (r *run) dataset(ds, tgt string) error {
	p := r.p
	if tok := r.token(tgt); tok != "" {
		r.out("A transfer to " + tgt + " was interrupted: resuming it")
		if err := r.pipe([]string{"zfs", "send", "-P", "-v", "-t", tok}, Zfs(p.Target, receiveArgs(tgt)...)); err != nil {
			if r.waits {
				return err // it can still go on from here: keep what arrived
			}
			// what it resumes may be gone here: drop the partial copy's state
			r.out("Resuming failed (" + err.Error() + "): dropping the interrupted transfer")
			if r.linked != nil {
				err = r.linked.CopyDrop(r.ctx, p.Target.System, tgt)
			} else {
				err = r.cmd(Zfs(p.Target, "receive", "-A", tgt))
			}
			if err != nil {
				return err
			}
		}
	}
	src, _, err := listSnaps(r.ctx, r.h, p, ds, false)
	if err != nil {
		return err
	}
	dst, exists, err := listSnaps(r.ctx, r.h, p, tgt, true)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, s := range dst {
		have[s.name] = true
	}
	base := ""
	for i := len(src) - 1; i >= 0; i-- {
		if n := src[i].name; n != r.snap && have[n] {
			base = n
			break
		}
	}
	if exists && base == "" {
		if len(dst) == 0 {
			return fmt.Errorf("%s already exists and isn't this plan's copy: nothing was sent. Pick another target dataset, or remove it", tgt)
		}
		if r.linked != nil {
			return fmt.Errorf("%s on %s has none of the snapshots this plan kept here, so nothing can be sent on top of it. To start the copy again, destroy it on %s", tgt, p.Target.System, p.Target.System)
		}
		return fmt.Errorf("%s has none of the snapshots this plan kept here, so nothing can be sent on top of it. To start the copy again, remove it (zfs destroy -r %s)", tgt, tgt)
	}
	send := []string{"zfs", "send", "-w", "-P", "-v"}
	if p.Recursive {
		send = append(send, "-R")
	}
	if base != "" {
		send = append(send, "-i", "@"+base)
	}
	send = append(send, ds+"@"+r.snap)
	if err := r.pipe(send, Zfs(p.Target, receiveArgs(tgt)...)); err != nil {
		return err
	}
	rr := []string{"destroy"}
	if p.Recursive {
		rr = append(rr, "-r")
	}
	// here: the older snapshots (the newest is where the next run starts)
	var old []string
	for _, s := range src {
		if s.name != r.snap {
			old = append(old, s.name)
		}
	}
	if len(old) > 0 {
		if err := r.cmd(append(append([]string{"zfs"}, rr...), ds+"@"+strings.Join(old, ","))); err != nil {
			r.out(WarningLine + "the older snapshots here couldn't be removed: " + err.Error())
		}
	}
	if r.linked != nil {
		return nil // the linked system removes old copies itself (end)
	}
	// there: the plan's keep rules (the newest is always kept)
	dst, _, err = listSnaps(r.ctx, r.h, p, tgt, true)
	if err != nil {
		r.out(WarningLine + "the copy's snapshots couldn't be listed to prune them: " + err.Error())
		return nil
	}
	times := make([]time.Time, len(dst))
	for i, s := range dst {
		times[i] = s.created
	}
	keep := snapshots.Keeps(times, p.Keep)
	var drop []string
	for i, s := range dst {
		if !keep[i] && s.name != r.snap {
			drop = append(drop, s.name)
		}
	}
	if len(drop) > 0 {
		if err := r.cmd(Zfs(p.Target, append(rr, tgt+"@"+strings.Join(drop, ","))...)); err != nil {
			r.out(WarningLine + "old snapshots on the copy couldn't be removed: " + err.Error())
		}
	}
	return nil
}

// interrupted: a transfer ended for a reason that passes (no space there,
// a lost connection), so what arrived is worth resuming.
func interrupted(err error) bool {
	var ee *sys.ExitError
	if !errors.As(err, &ee) {
		return false
	}
	return strings.Contains(ee.Stderr, "quota exceeded") || strings.Contains(ee.Stderr, "out of space") ||
		strings.HasPrefix(ee.Cmd, "zfs receive on ") && (ee.Code == 255 || ee.Code == -1)
}

// token is the target's resume token ("" for none, or no such dataset).
func (r *run) token(tgt string) string {
	c := Zfs(r.p.Target, "get", "-H", "-o", "value", "receive_resume_token", tgt)
	o, err := r.h.Run(r.ctx, c[0], c[1:]...)
	if err != nil {
		return ""
	}
	if t := strings.TrimSpace(string(o)); t != "-" {
		return t
	}
	return ""
}

// pipe runs send | receive, turning send's -P -v lines into progress.
func (r *run) pipe(send, recv []string) error {
	r.out("$ " + strings.Join(send, " ") + " | " + strings.Join(recv, " "))
	var total, done int64
	err := r.h.Pipe(r.ctx, send, recv, func(l string) {
		f := strings.Split(l, "\t")
		switch {
		case len(f) == 2 && f[0] == "size":
			total, _ = strconv.ParseInt(f[1], 10, 64)
		case len(f) == 3 && strings.Count(f[0], ":") == 2:
			done, _ = strconv.ParseInt(f[1], 10, 64)
			if total > 0 && time.Since(r.lastShown) >= 5*time.Second {
				r.lastShown = tz.Now()
				frac := min(float64(done)/float64(total), 1)
				r.out(fmt.Sprintf("%s%.1f", ProgressLine, 100*(float64(r.part)+frac)/float64(max(r.parts, 1))))
			}
		}
	})
	if err != nil {
		if r.ctx.Err() != nil {
			return errors.New("stopped: what arrived so far is kept, and the next run resumes from there")
		}
		r.waits = interrupted(err)
		return explain(r.p.Target, err)
	}
	if total > 0 {
		done = total
	}
	r.sent += done
	r.out(fmt.Sprintf("  sent %s", size(done)))
	return nil
}

func size(n int64) string {
	f, u := float64(n), "B"
	for _, x := range []string{"KiB", "MiB", "GiB", "TiB"} {
		if f < 1024 {
			break
		}
		f, u = f/1024, x
	}
	if u == "B" {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", f, u)
}
