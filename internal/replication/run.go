package replication

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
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
//	sofar <how much was sent, when no percentage is known>
const (
	ProgressLine = "progress "
	ResultLine   = "result "
	WarningLine  = "warning "
	// SentLine: how much was sent so far, when no percentage is known.
	SentLine = "sofar "
)

// Run is one run of the plan name (packratd -replicate, in the job's unit),
// if the plan still has the revision rev. It writes its log with out.
func Run(ctx context.Context, h RunHost, store *config.Store, l Linked, sv Subvols, name, rev string, now time.Time, out func(string)) error {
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
	r := &run{ctx: ctx, h: h, p: p, out: out, snap: sys.ReplSnapshotName(p.Name, tz.StampSeconds(now))}
	if p.Btrfs() {
		if err := r.subvolumes(sv); err != nil {
			return err
		}
		what := fmt.Sprintf("%d subvolumes", len(p.Subvolumes))
		if len(p.Subvolumes) == 1 {
			what = p.Subvolumes[0]
		}
		out(fmt.Sprintf("%sReplicated %s to %s: %s sent (snapshot %s)", ResultLine, what, Where(p.Target), size(r.sent), r.snap))
		return nil
	}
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
	lost        bool // the last transfer lost its connection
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
	if err := r.resume(tgt); err != nil {
		return err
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
	if p.Recursive && base != "" {
		if err := r.catchUp(ds, tgt, base); err != nil {
			return err
		}
	}
	send := []string{"zfs", "send", "-w", "-P", "-v"}
	if p.Recursive {
		send = append(send, "-R")
	}
	if base != "" {
		send = append(send, "-i", "@"+base)
	}
	send = append(send, ds+"@"+r.snap)
	err = r.pipe(send, Zfs(p.Target, receiveArgs(tgt)...))
	if errors.Is(err, errProps) {
		err = r.arrived(ds, tgt)
	}
	if err != nil {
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

// resume goes on with a transfer to tgt that was left half-done, if one was.
func (r *run) resume(tgt string) error {
	tok := r.token(tgt)
	if tok == "" {
		return nil
	}
	// another tool's, or another plan's, isn't ours to go on with or drop
	if c := sys.ResumeSnapshot(tok); c != "" {
		if _, snap, _ := strings.Cut(c, "@"); !strings.HasPrefix(snap, "packrat-repl-"+r.p.Name+"-") {
			return fmt.Errorf("%s is in the middle of receiving %s, which isn't this plan's: nothing was sent. Let that finish, or pick another target dataset", tgt, c)
		}
	}
	t := r.p.Target
	r.out("A transfer to " + tgt + " was interrupted: resuming it")
	err := r.pipe([]string{"zfs", "send", "-P", "-v", "-t", tok}, Zfs(t, receiveArgs(tgt)...))
	if err == nil || r.waits {
		return err // when it can still go on from here, what arrived is kept
	}
	// what it resumes may be gone here: drop the partial copy's state
	r.out("Resuming failed (" + err.Error() + "): dropping the interrupted transfer")
	if r.linked != nil {
		return r.linked.CopyDrop(r.ctx, t.System, tgt)
	}
	return r.cmd(Zfs(t, "receive", "-A", tgt))
}

// catchUp brings the datasets inside ds to base, the snapshot its copy has,
// where an interrupted recursive transfer left them behind: zfs takes the
// next one (-R -i @base) only when every copy has base (#489). Each is sent
// on its own; its other properties come with the recursive send after it.
func (r *run) catchUp(ds, tgt, base string) error {
	o, err := r.h.Run(r.ctx, "zfs", "list", "-H", "-o", "name", "-t", "snapshot", "-r", ds)
	if err != nil {
		return explain(config.ReplTarget{}, err)
	}
	for _, l := range strings.Split(string(o), "\n") {
		l, _, _ = strings.Cut(l, "\t")
		d, s, _ := strings.Cut(l, "@")
		if d == ds || s != base {
			continue // one made since base comes whole with the recursive send
		}
		t := tgt + strings.TrimPrefix(d, ds)
		has, err := r.names(t)
		if err != nil {
			return err
		}
		if slices.Contains(has, base) {
			continue
		}
		if err := r.resume(t); err != nil {
			return err
		}
		if has, err = r.names(t); err != nil {
			return err
		}
		if slices.Contains(has, base) {
			continue
		}
		r.out(t + " was left behind by an interrupted run: sending it up to @" + base)
		src, _, err := listSnaps(r.ctx, r.h, r.p, d, false)
		if err != nil {
			return err
		}
		send := []string{"zfs", "send", "-w", "-P", "-v"}
		for i := len(src) - 1; i >= 0; i-- {
			if slices.Contains(has, src[i].name) {
				send = append(send, "-i", "@"+src[i].name)
				break
			}
		}
		err = r.pipe(append(send, d+"@"+base), Zfs(r.p.Target, receiveArgs(t)...))
		if errors.Is(err, errProps) {
			if has, err = r.names(t); err == nil && !slices.Contains(has, base) {
				err = fmt.Errorf("%s didn't arrive as %s", d, t)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// names are this plan's snapshots of a copy, none when it doesn't exist.
func (r *run) names(tgt string) ([]string, error) {
	l, _, err := listSnaps(r.ctx, r.h, r.p, tgt, true)
	out := make([]string, len(l))
	for i, s := range l {
		out[i] = s.name
	}
	return out, err
}

// errProps: a linked system's zfs stored a copy, but failed because its
// account there may not set some property.
var errProps = errors.New("some properties weren't set there")

var propsRE = regexp.MustCompile(`^cannot (set|receive \S+) property .*: permission denied$`)

// propsOnly: that is all zfs receive complained of. It happens to encrypted
// datasets sent with -R: where the key is loaded from (keylocation) isn't
// the sender's to set on another NAS, and the copy opens without it.
func propsOnly(err error) bool {
	var ee *sys.ExitError
	if !errors.As(err, &ee) || !strings.HasPrefix(ee.Cmd, "zfs receive on ") || ee.Code != 1 || strings.TrimSpace(ee.Stderr) == "" {
		return false
	}
	for _, l := range strings.Split(strings.TrimSpace(ee.Stderr), "\n") {
		if !propsRE.MatchString(strings.TrimSpace(l)) {
			return false
		}
	}
	return true
}

// arrived checks that the run's snapshot of ds, and of every dataset inside
// it that has one, is there.
func (r *run) arrived(ds, tgt string) error {
	o, err := r.h.Run(r.ctx, "zfs", "list", "-H", "-o", "name", "-t", "snapshot", "-r", ds)
	if err != nil {
		return explain(config.ReplTarget{}, err)
	}
	for _, l := range strings.Split(string(o), "\n") {
		l, _, _ = strings.Cut(l, "\t")
		d, s, _ := strings.Cut(l, "@")
		if s != r.snap {
			continue
		}
		t := tgt + strings.TrimPrefix(d, ds)
		got, _, err := listSnaps(r.ctx, r.h, r.p, t, true)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(got, func(x snap) bool { return x.name == r.snap }) {
			return fmt.Errorf("%s didn't arrive as %s", d, t)
		}
	}
	r.out("  the copy is there; its key's location isn't stored with it, and isn't needed")
	return nil
}

// lostLine: the connection a transfer came over ended, or couldn't be made
// for now: worth trying again soon. Not when the other side refuses.
func lostLine(err error) bool {
	var ee *sys.ExitError
	return errors.As(err, &ee) && strings.HasPrefix(ee.Cmd, "zfs send on ") && interrupted(err) &&
		!strings.Contains(ee.Stderr, "Permission denied") && !strings.Contains(ee.Stderr, "Host key verification failed")
}

// interrupted: a transfer ended for a reason that passes (no space there,
// a lost connection), so what arrived is worth resuming.
func interrupted(err error) bool {
	var ee *sys.ExitError
	if !errors.As(err, &ee) {
		return false
	}
	if strings.HasPrefix(ee.Cmd, "zfs send on ") {
		return ee.Code == 255 || ee.Code == -1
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
			return errors.New("stopped: what arrived so far is kept, and the next time goes on from there")
		}
		if r.linked != nil && propsOnly(err) {
			r.sent += total
			r.out(fmt.Sprintf("  sent %s", size(total)))
			return errProps
		}
		r.waits, r.lost = interrupted(err), lostLine(err)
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
