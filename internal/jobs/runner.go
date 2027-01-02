package jobs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"packrat/internal/config"
	"packrat/internal/files"
	"packrat/internal/inventory"
	"packrat/internal/schedule"
	"packrat/internal/storage"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Runner schedules, starts, follows and cancels jobs.
type Runner struct {
	Host      Host
	Store     *Store
	Config    *config.Store
	Inventory func(ctx context.Context) (*inventory.Inventory, error)
	// Managing reports managing mode. In read-only mode nothing is
	// scheduled or started (running jobs are still followed).
	Managing func() bool
	Now      func() time.Time
	// OnFinish is told about every job that ends on its own (not when
	// someone cancels it): alerts for failures and skipped syncs.
	OnFinish func(j *Job)
	// DiffLog: the file snapraid diff logs its counts to (sys.SnapDiffLog
	// when the state folder is the usual one; "" reads them from the
	// journal only).
	DiffLog string
	// Snapshots runs ZFS snapshot plans (nil: none).
	Snapshots Snapshotter
	// Syncs runs rsync sync jobs (nil: none).
	Syncs Syncer
	// Restic runs restic backup plans (nil: none).
	Restic Resticker
	// Ends is what a plan or job copies, and where to, by its runs' Pool
	// (package coverage; nil: not noted).
	Ends func(pool string) (reads []string, dest string)
	// Replication: ZFS replication plans (package replication).
	Replication Replicator
	// StackReview plans a stack's move or delete again as its job starts
	// (nil: refused), and says what's wrong when it isn't what was reviewed.
	// job is the one asking. It runs under mu: it must not call back into
	// the jobs in a way that takes it.
	StackReview func(ctx context.Context, job int64, review string) error
	// StackStep runs the steps of a stack's update that are the docker
	// package's own (stackupdate.go).
	StackStep func(ctx context.Context, s StackStep) (done bool, err error)
	// StackWindows lists the maintenance windows that start in (from, to],
	// and the stacks that update by themselves then.
	StackWindows func(from, to time.Time) ([]time.Time, []string)
	// CopyCheck looks at a copy's ends again as it starts (nil:
	// files.CheckCopy; tests).
	CopyCheck func(files.CopyJob) error
	// MoveFinish puts a move's originals in the recycle bin (nil:
	// files.FinishMove; tests).
	MoveFinish func(files.CopyJob) (*files.Moved, error)
	// CopyLists is where copies' lists of files to replace are kept ("":
	// sys.CopyList's folder; tests).
	CopyLists string
	// compares are the comparisons running at the end of copies, by job
	// (under mu).
	compares map[int64]*comparison
	// Updates installs system updates and restarts (nil: none).
	Updates Updater
	// Recovery restores the settings (nil: refused).
	Recovery Recoverer

	// mu guards the jobs: each reads a job, changes it and saves it under
	// mu, so a cancel is never overwritten by a tick's older copy.
	mu sync.Mutex
	// tickMu keeps ticks from overlapping; a tick holds mu only around
	// the parts that change jobs.
	tickMu sync.Mutex
	// hurry: a job holds a stopped stack, deletes one, or copies files that
	// someone watches (see Run)
	hurry atomic.Bool
	kick  chan struct{}
	// schedErr holds the last scheduling error, or "" on success.
	schedErr atomic.Value
}

// ScheduleProblem says why some jobs could not be scheduled on the
// last tick, or "" (#65). The notifier raises an alert for it.
func (r *Runner) ScheduleProblem() string {
	s, _ := r.schedErr.Load().(string)
	return s
}

// Snapshotter is what snapshot plan jobs need (package snapshots).
type Snapshotter interface {
	// Due lists each runnable plan's latest slot in (from, to].
	Due(from, to time.Time) ([]SnapshotSlot, error)
	// Commands is a run's title and what it does, for people.
	Commands(plan string, at time.Time) (string, []string, string, error)
	// TakeReviewed checks the revision before taking snapshots and pruning.
	TakeReviewed(ctx context.Context, plan, revision string, at time.Time, logf func(string)) (outcome, result string, err error)
}

// SnapshotSlot is a plan's due run.
type SnapshotSlot struct {
	Plan string
	At   time.Time
}

// ErrInput is a problem with a request (HTTP 400).
var ErrInput = errors.New("invalid request")

func inputErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(format, a...))
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return tz.Now()
}

// CatchUp is how far back a slot missed while packratd was down still runs.
const CatchUp = 12 * time.Hour

// Run is the scheduler loop: every 20 s, and right away when kicked.
func (r *Runner) Run(ctx context.Context) {
	r.mu.Lock()
	if r.kick == nil {
		r.kick = make(chan struct{}, 1)
	}
	kick := r.kick
	r.mu.Unlock()
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	quick := time.NewTicker(2 * time.Second)
	defer quick.Stop()
	for {
		if err := r.Tick(ctx); err != nil {
			slog.Warn("jobs", "err", err)
		}
	wait:
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				break wait
			case <-kick:
				break wait
			case <-quick.C:
				// a stack is stopped: go on as soon as a step ends, not up
				// to 20 seconds later
				if r.hurry.Load() {
					r.tickMu.Lock()
					if err := r.follow(ctx, true); err != nil {
						slog.Warn("jobs", "err", err)
					}
					r.tickMu.Unlock()
				}
			}
		}
	}
}

func (r *Runner) wake() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.kick != nil {
		select {
		case r.kick <- struct{}{}:
		default:
		}
	}
}

// Tick follows running jobs, makes jobs for due schedule slots, and
// starts waiting jobs whose disks are free.
// maxPollErrors failed progress checks in a row (about 10 minutes) end a
// job.
const maxPollErrors = 30

func (r *Runner) Tick(ctx context.Context) error {
	r.tickMu.Lock()
	defer r.tickMu.Unlock()
	if err := r.follow(ctx, false); err != nil {
		return err
	}
	if r.Managing == nil || !r.Managing() {
		return nil
	}
	// Neither touches a job, and both can be slow (a fresh inventory, a
	// zpool get for each pool imported read-only, the old-schedule scan),
	// so they run without r.mu: Cancel and Submit don't wait for them
	// (#162).
	r.takeOver(ctx)
	ts, inv, m, poolErr := r.targets(ctx, false)

	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.schedule(ctx, ts, inv, m, poolErr); err != nil {
		slog.Warn("jobs: scheduling", "err", err)
	}
	if err := r.startWaiting(ctx); err != nil {
		return err
	}
	if r.now().Minute() == 0 {
		r.Store.Prune(r.now().AddDate(-1, 0, 0)) //nolint:errcheck
	}
	return nil
}

// hurried jobs are followed every 2 seconds.
func hurried(j *Job) bool {
	return j.Kind == "copy" || j.Kind == "recovery" || appsHurry(j) || j.Task == "delete-stack" || UpdatesStack(j) || j.Task == CreatePool || j.Params["undo"] != "" && committed(j)
}

// follow polls the running jobs and finishes those whose work is over.
// quick: only the hurried ones; others count their checks, and would give
// up too soon.
func (r *Runner) follow(ctx context.Context, quick bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	active, err := r.Store.Active()
	if err != nil {
		return err
	}
	hurry := false
	defer func() { r.hurry.Store(hurry) }()
	for _, j := range active {
		if j.State != Running || quick && !hurried(j) {
			continue
		}
		if j.Launching != "" {
			r.resume(ctx, j)
		} else if err := r.poll(ctx, j); err != nil {
			j.PollErrors++
			if j.PollErrors == 1 || j.PollErrors%10 == 0 {
				j.logf(r.now(), "checking progress: "+err.Error())
			}
			if j.PollErrors >= maxPollErrors && j.Active() {
				// the pool is gone or the tool keeps failing: stop holding
				// its disks (#62)
				if msg := "Lost track of the job: " + err.Error(); j.Kind == "disk" {
					r.diskFail(ctx, j, msg)
				} else {
					j.finish(r.now(), Failed, "error", msg)
				}
			}
		} else {
			j.PollErrors = 0
		}
		canceled := j.State == Canceled && j.Outcome != "error" // someone's, held until its stacks were back
		r.appsHold(ctx, j)
		if j.Active() && j.PollErrors == 0 && hurried(j) {
			hurry = true
		}
		if err := r.Store.Save(j); err != nil {
			return err
		}
		if !j.Active() && !canceled && r.OnFinish != nil {
			r.finished(j)
		}
		r.followUp(j)
	}
	return nil
}

// target is a pool or disk Packrat maintains, with what jobs need.
type target struct {
	pool   inventory.Pool
	record config.ManagedPool
	tasks  config.PoolMaintenance
}

// targets returns the pools whose maintenance Packrat runs.
func (r *Runner) targets(ctx context.Context, all bool) ([]target, *inventory.Inventory, config.Maintenance, error) {
	inv, err := r.Inventory(ctx)
	if err != nil {
		return nil, nil, config.Maintenance{}, err
	}
	recs, err := r.Config.Pools()
	if err != nil {
		return nil, nil, config.Maintenance{}, err
	}
	m, err := r.Config.Maintenance()
	if err != nil {
		return nil, nil, m, err
	}
	var out []target
	for _, rec := range recs {
		if !all && rec.Maintenance != "packrat" {
			continue
		}
		p, ok := findPool(inv, rec)
		tasks := m.PoolTasks(rec.ID, rec.Engine)
		if rec.Engine == "btrfs" && !ok {
			// Made while an array's Btrfs was a pool of its own (Phase 15):
			// the array's record counts. Without one, its scrub goes on.
			if p, ok = inv.ArrayWith(rec.UUID); ok && slices.ContainsFunc(recs, func(r config.ManagedPool) bool { return r.Engine == "mdadm" && r.Is(p.ID, p.Engine, p.UUID) }) {
				continue
			}
		}
		if !ok {
			continue
		}
		if rec.Engine == "mdadm" && p.Btrfs() {
			tasks = m.ArrayScrub(tasks, recs, p.FSUUID())
		}
		out = append(out, target{pool: p, record: rec, tasks: tasks})
	}
	return out, inv, m, nil
}

func findPool(inv *inventory.Inventory, rec config.ManagedPool) (inventory.Pool, bool) {
	for _, p := range inv.Pools {
		if rec.Is(p.ID, p.Engine, p.UUID) {
			return p, p.Imported
		}
	}
	return inventory.Pool{}, false
}

// schedule makes jobs for the slots due since the last tick. ts, inv, m
// and poolErr are what targets returned (read before r.mu was taken).
func (r *Runner) schedule(ctx context.Context, ts []target, inv *inventory.Inventory, m config.Maintenance, poolErr error) (err error) {
	// Keep scheduling healthy providers even when another file is broken.
	// Replay the interval after repair. HasSlot deduplicates healthy jobs.
	scheduleErr := poolErr
	defer func() {
		if err != nil {
			r.schedErr.Store(err.Error())
		} else if scheduleErr != nil {
			r.schedErr.Store(scheduleErr.Error())
		} else {
			r.schedErr.Store("")
		}
	}()
	now := r.now()
	lastS, err := r.Store.Value("last_tick")
	if err != nil {
		return err
	}
	last := now
	if v, err := strconv.ParseInt(lastS, 10, 64); err == nil {
		last = time.Unix(v, 0).In(tz.Local())
	} else if err := r.Store.SetValue("last_tick", strconv.FormatInt(now.Unix(), 10)); err != nil {
		return err
	}
	if now.Sub(last) > CatchUp {
		last = now.Add(-CatchUp)
	}
	due := func(sc config.Schedule) (time.Time, bool) {
		var hit time.Time
		for t, ok := sc.Next(last); ok && !t.After(now); t, ok = sc.Next(t) {
			hit = t
		}
		return hit, !hit.IsZero()
	}
	smartDisks := map[string]bool{}
	for _, t := range ts {
		for _, sc := range t.tasks.Tasks {
			if !sc.Enabled {
				continue
			}
			at, ok := due(sc)
			if !ok {
				continue
			}
			slot := fmt.Sprintf("%s/%s/%s", t.record.ID, sc.Task, at.UTC().Format(time.RFC3339))
			if has, err := r.Store.HasSlot(slot); err != nil {
				return err
			} else if has {
				continue
			}
			j, err := r.newPoolJob(t, sc.Task, inv)
			if err != nil {
				slog.Warn("jobs: cannot schedule", "pool", t.record.Name, "task", sc.Task, "err", err)
				continue
			}
			j.Slot, j.Due, j.By = slot, at, "schedule"
			if err := r.Store.Save(j); err != nil {
				return err
			}
		}
		for _, mb := range t.pool.Members {
			if mb.Disk != "" {
				smartDisks[mb.Disk] = true
			}
		}
	}
	// Providers own their slot calculations. A common checkpoint and
	// deduplication rule makes a partial scheduling pass safe to retry.
	schedulePlans := func(prefix string, due func(time.Time, time.Time) ([]SnapshotSlot, error), prepare func(string, time.Time) (*Job, error)) error {
		slots, err := due(last, now)
		if err != nil {
			return err
		}
		var firstErr error
		for _, sl := range slots {
			slot := prefix + "-" + sl.Plan + "/" + sl.At.UTC().Format(time.RFC3339)
			has, err := r.Store.HasSlot(slot)
			if err != nil {
				return err
			}
			if has {
				continue
			}
			j, err := prepare(sl.Plan, sl.At)
			if err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("%s: %w", slot, err)
				}
				continue
			}
			j.Slot, j.Due, j.By = slot, sl.At, "schedule"
			if err := r.Store.Save(j); err != nil {
				return err
			}
		}
		return firstErr
	}
	if r.Restic != nil {
		scheduleErr = errors.Join(scheduleErr, schedulePlans("restic", r.Restic.Due, func(name string, _ time.Time) (*Job, error) { return r.newResticJob(name, false) }))
		scheduleErr = errors.Join(scheduleErr, schedulePlans("restic-check", r.Restic.DueChecks, func(name string, _ time.Time) (*Job, error) { return r.newResticJob(name, true) }))
		scheduleErr = errors.Join(scheduleErr, schedulePlans("resticcopy", r.Restic.DueCopies, func(name string, _ time.Time) (*Job, error) { return r.newCopyJob(name) }))
		scheduleErr = errors.Join(scheduleErr, schedulePlans("restictest", r.Restic.DueTests, func(name string, _ time.Time) (*Job, error) { return r.newTestJob(name) }))
	}
	if r.Replication != nil {
		scheduleErr = errors.Join(scheduleErr, schedulePlans("repl", r.Replication.Due, func(name string, _ time.Time) (*Job, error) { return r.newReplJob(name) }))
	}
	if r.Syncs != nil {
		scheduleErr = errors.Join(scheduleErr, schedulePlans("rsync", r.Syncs.Due, r.newRsyncJob))
	}
	if r.Snapshots != nil {
		scheduleErr = errors.Join(scheduleErr, schedulePlans("snapshot", r.Snapshots.Due, r.newSnapshotJob))
	}
	if r.Updates != nil {
		for _, at := range r.Updates.WindowDue(last, now) {
			if end, open := r.Updates.WindowEnd(at); !open || !now.Before(end) {
				continue // a window that ended while packratd was down (#108)
			}
			slot := "update-window/" + at.UTC().Format(time.RFC3339)
			var todo []*Job
			if what := map[bool]string{true: "security", false: "restart"}[r.Updates.AutoSecurity()]; what == "security" || r.Updates.RestartAsked() {
				j, err := r.newUpdateJob(what, true)
				if err != nil {
					slog.Warn("jobs: cannot schedule", "update", what, "err", err)
				} else {
					j.Slot = slot
					todo = append(todo, j)
				}
			}
			if v := r.Updates.AutoRelease(); v != "" {
				if j, err := r.newUpdateJobV("packrat", v, true); err == nil {
					j.Slot = "release-window/" + at.UTC().Format(time.RFC3339)
					todo = append(todo, j)
				}
			}
			for _, j := range todo {
				if has, err := r.Store.HasSlot(j.Slot); err != nil {
					return err
				} else if has {
					continue
				}
				j.Due, j.By = at, "schedule"
				if err := r.Store.Save(j); err != nil {
					return err
				}
			}
		}
	}
	if poolErr != nil {
		return poolErr
	}
	for _, kind := range []string{"short", "long"} {
		sc := m.SMART.Short
		if kind == "long" {
			sc = m.SMART.Long
		}
		if !sc.Enabled {
			continue
		}
		at, ok := due(sc)
		if !ok {
			continue
		}
		names := make([]string, 0, len(smartDisks))
		for d := range smartDisks {
			names = append(names, d)
		}
		sort.Strings(names)
		for _, d := range names {
			slot := fmt.Sprintf("disk-%s/smart-%s/%s", d, kind, at.UTC().Format(time.RFC3339))
			if has, err := r.Store.HasSlot(slot); err != nil {
				return err
			} else if has {
				continue
			}
			j, err := r.newSMARTJob(inv, d, kind)
			if err != nil {
				continue // no SMART on this disk
			}
			j.Slot, j.Due, j.By = slot, at, "schedule"
			if err := r.Store.Save(j); err != nil {
				return err
			}
		}
	}
	if scheduleErr == nil {
		return r.Store.SetValue("last_tick", strconv.FormatInt(now.Unix(), 10))
	}
	return nil
}

func (r *Runner) startWaiting(ctx context.Context) error {
	active, err := r.Store.Active()
	if err != nil {
		return err
	}
	busy := map[string]string{}
	pending := map[string]string{}
	var running []*Job
	// once a restart is asked for (until the NAS is back, or the request
	// fails), nothing new starts: it would begin as the NAS shuts down (#306)
	restarting := ""
	for _, j := range active {
		if rebooting(j) {
			restarting = goingDown(j)
		}
	}
	for _, j := range active {
		// Give linked backups priority even when waiting on a busy repository.
		if name := j.Params["after"]; name != "" {
			pending[name] = fmt.Sprintf("%s (job %d)", j.Title, j.ID)
		}
		if j.State == Running {
			running = append(running, j)
			for _, d := range j.reservations() {
				busy[d] = fmt.Sprintf("%s (job %d)", j.Title, j.ID)
			}
		}
	}
	recs, err := r.Config.Pools()
	if err != nil {
		return err
	}
	for _, j := range active {
		if j.State != Waiting || j.Due.After(r.now()) {
			continue
		}
		// A pool let go of after the job was queued: its old scheduler is
		// back, so the job must not run next to it.
		if j.Pool != "" && j.Task != CreatePool && j.Kind != "snapshot" && j.Kind != "rsync" && j.Kind != "update" && j.Kind != "copy" && j.Kind != "replication" && j.Kind != "recovery" && !strings.HasPrefix(j.Kind, "restic") {
			idx := slices.IndexFunc(recs, func(p config.ManagedPool) bool { return p.ID == j.Pool })
			if idx < 0 || (j.By == "schedule" && recs[idx].Maintenance != "packrat") {
				j.finish(r.now(), Canceled, "idle", "Not run: Packrat no longer maintains "+j.PoolName)
				if err := r.Store.Save(j); err != nil {
					return err
				}
				continue
			}
		}
		// an automatic stack update held up past its window
		if t, err := time.Parse(time.RFC3339, j.Params["until"]); err == nil && !r.now().Before(t) {
			j.finish(r.now(), Skipped, "idle", "Skipped: the maintenance window closed before it could start · next window")
			if err := r.Store.Save(j); err != nil {
				return err
			}
			continue
		}
		why := j.overlaps(busy)
		if why == "" {
			why = r.backupClash(j, running)
		}
		if why == "" && j.Kind != "update" {
			why = restarting
		}
		if why == "" && j.Kind == "rsync" && j.Params["tool"] == "rclone" {
			why = pending[j.PoolName]
		}
		if why != "" {
			if j.WaitingFor != why {
				j.WaitingFor = why
				r.Store.Save(j) //nolint:errcheck
			}
			continue
		}
		now := r.now()
		j.State, j.Started, j.WaitingFor, j.Launching = Running, &now, "", "start"
		// Saved before anything starts: a restart from here on finds the
		// job running (its disks still reserved) and resumes it.
		if err := r.Store.Save(j); err != nil {
			return err
		}
		if err := r.start(ctx, j); err != nil {
			r.startFailed(ctx, j, err)
		}
		r.appsHold(ctx, j)
		j.Launching = ""
		if hurried(j) && j.State == Running {
			r.hurry.Store(true)
		}
		if j.State == Running {
			running = append(running, j)
			for _, d := range j.reservations() {
				busy[d] = fmt.Sprintf("%s (job %d)", j.Title, j.ID)
			}
			if rebooting(j) {
				restarting = goingDown(j)
			}
		}
		if err := r.Store.Save(j); err != nil {
			return err
		}
		if !j.Active() && r.OnFinish != nil {
			r.finished(j)
		}
		r.followUp(j)
	}
	return nil
}

// finished tells OnFinish in the background: a slow notification never
// holds up other jobs or a cancel.
func (r *Runner) finished(j *Job) {
	c := *j
	go r.OnFinish(&c)
}

// ---- making jobs -------------------------------------------------------------

func poolDisks(p inventory.Pool) []string {
	var d []string
	for _, m := range p.Members {
		if m.Disk != "" && !slices.Contains(d, m.Disk) {
			d = append(d, m.Disk)
		}
	}
	return d
}

var taskTitle = map[string]string{"scrub": "Scrub", "trim": "TRIM", "check": "Check", "sync": "Sync"}

// btrfsScrub fills in a scrub of a pool's Btrfs filesystem.
func btrfsScrub(j *Job, p inventory.Pool) error {
	if p.Mountpoint == "" {
		return inputErr("%s isn't mounted", p.Name)
	}
	j.Engine = "btrfs" // what start, poll and cancel go by
	j.Params["mount"] = p.Mountpoint
	j.Commands = []string{"btrfs scrub start " + p.Mountpoint}
	return nil
}

func (r *Runner) newPoolJob(t target, task string, inv *inventory.Inventory) (*Job, error) {
	p := t.pool
	j := &Job{Kind: task, Task: task, Pool: t.record.ID, PoolName: p.Name, Engine: p.Engine, Disks: poolDisks(p),
		State: Waiting, Progress: -1, Params: map[string]string{}, Due: r.now()}
	j.Title = taskTitle[task] + " · " + t.record.Name
	ok := false
	switch p.Engine {
	case "zfs":
		if task == "scrub" || task == "trim" {
			ok = true
			j.Commands = []string{"zpool " + task + " " + p.Name}
		}
	case "mdadm":
		if task == "check" {
			md := p.MDName()
			if !strings.HasPrefix(md, "md") {
				return nil, inputErr("%s is not assembled under a kernel md name", p.Name)
			}
			ok = true
			j.Params["md"] = md
			j.Commands = []string{"echo check > /sys/block/" + md + "/md/sync_action"}
		}
		if task == "scrub" && p.Btrfs() { // the filesystem on it (Q37)
			ok = true
			if err := btrfsScrub(j, p); err != nil {
				return nil, err
			}
		}
	case "btrfs":
		if task == "scrub" {
			ok = true
			if err := btrfsScrub(j, p); err != nil {
				return nil, err
			}
		}
	case "snapraid":
		if task == "sync" || task == "scrub" {
			ok = true
			if err := r.snapParams(t, j, inv); err != nil {
				return nil, err
			}
		}
	}
	if !ok {
		return nil, inputErr("%s pools have no %q task", p.Engine, task)
	}
	return j, nil
}

func (r *Runner) snapParams(t target, j *Job, inv *inventory.Inventory) error {
	sr, err := storage.DetectSnapRAID(r.Host)
	if err != nil || sr == nil {
		return inputErr("no snapraid.conf found")
	}
	j.Params["conf"] = sr.ConfigPath
	var dirs, ids []string
	for _, d := range sr.Dirs() {
		dirs = append(dirs, d[0]+"="+d[1])
	}
	for _, d := range t.record.Disks {
		if d.UUID != "" {
			ids = append(ids, d.Dir+"="+d.UUID)
		}
	}
	j.Params["dirs"] = strings.Join(dirs, ",")
	j.Params["ids"] = strings.Join(ids, ",")
	j.Params["guard"] = strconv.Itoa(t.tasks.Guard())
	if t.record.ParityReadOnly {
		j.Params["parity_ro"] = "1"
	}
	c := "snapraid -c " + sr.ConfigPath
	if j.Kind == "scrub" {
		pct, older := "8", "10"
		for _, sc := range t.tasks.Tasks {
			if sc.Task == "scrub" && sc.Percent > 0 {
				pct, older = strconv.Itoa(sc.Percent), strconv.Itoa(sc.OlderDays)
			}
		}
		j.Params["percent"], j.Params["older"] = pct, older
		j.Commands = []string{c + ` --gui --log ">&1" scrub -p ` + pct + " -o " + older}
		return nil
	}
	j.Commands = []string{c + " diff", fmt.Sprintf(`%s --gui --log ">&1" sync   (only if no data disk is missing and at most %d files were removed)`, c, t.tasks.Guard())}
	for _, sc := range t.tasks.Tasks {
		if sc.Task == "scrub" && sc.Enabled && sc.Freq == "after-sync" {
			j.Params["scrub"], j.Params["percent"], j.Params["older"] = "1", strconv.Itoa(sc.Percent), strconv.Itoa(sc.OlderDays)
			j.Commands = append(j.Commands, fmt.Sprintf(`%s --gui --log ">&1" scrub -p %d -o %d`, c, sc.Percent, sc.OlderDays))
			j.Title = "Sync + scrub " + strconv.Itoa(sc.Percent) + "% · " + t.record.Name
		}
	}
	if t.record.ParityReadOnly {
		j.Commands = append([]string{"mount -o remount,rw <each parity disk>   (first sync after import; fstab too)"}, j.Commands...)
	}
	return nil
}

// newSnapshotJob is one run of a snapshot plan. It reads no disk
// exclusively, so it never waits for a scrub or sync. Pool holds
// "snapshot-<plan>" so two runs of a plan are never queued at once.
func (r *Runner) newSnapshotJob(plan string, at time.Time) (*Job, error) {
	title, cmds, revision, err := r.Snapshots.Commands(plan, at)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInput, strings.TrimPrefix(err.Error(), "invalid request: "))
	}
	return &Job{Revision: revision, Kind: "snapshot", Task: "snapshot", Pool: "snapshot-" + plan, PoolName: plan, Title: title, Disks: []string{},
		State: Waiting, Progress: -1, Commands: cmds, Params: map[string]string{"plan": plan, "revision": revision, "at": at.UTC().Format(time.RFC3339)}}, nil
}

func (r *Runner) newSMARTJob(inv *inventory.Inventory, disk, kind string) (*Job, error) {
	for _, d := range inv.Disks {
		if d.Name != disk && d.ByID != disk {
			continue
		}
		if d.SMART == nil || !(d.SMART.Available || d.SMART.Standby) || d.ByID == "" {
			return nil, inputErr("%s has no SMART", d.Name)
		}
		if p := d.SMART.Protocol; p != "ATA" && p != "NVMe" {
			return nil, inputErr("%s: SMART self-tests on %s disks aren't supported yet", d.Name, orDef(p, "these"))
		}
		j := &Job{Kind: "smart", Task: "smart-" + kind, Disk: d.Name, Disks: []string{d.Name}, State: Waiting, Progress: -1,
			Params: map[string]string{"dev": d.ByID, "proto": d.SMART.Protocol}, Due: r.now(), Title: "SMART " + kind + " test · " + d.Name,
			Commands: []string{"smartctl -t " + kind + " " + d.ByID}}
		return j, nil
	}
	return nil, inputErr("no disk %q", disk)
}

// ---- what people ask for -----------------------------------------------------------

// Request is "run now": a pool task, or a SMART test on a disk.
type Request struct {
	Revision string `json:"revision,omitempty"` // what was reviewed (reviewedTasks)
	Pool     string `json:"pool,omitempty"`     // pool ID or name
	Task     string `json:"task"`               // scrub, trim, check, sync; smart-short, smart-long
	Disk     string `json:"disk,omitempty"`
	Force    bool   `json:"force,omitempty"` // sync: ignore the guard this once
	Full     bool   `json:"full,omitempty"`  // restic-check: read all the data (Phase 14)
	// No dry_run: POST /api/v1/jobs/plan is the dry run. A request that
	// sends one is refused as an unknown field, never run (#164).
}

// Prepare makes the job a request would run, without saving it.
func (r *Runner) Prepare(ctx context.Context, q Request) (*Job, error) {
	if q.Task == "replication" {
		if r.Replication == nil {
			return nil, inputErr("replication plans aren't available")
		}
		return r.newReplJob(q.Pool)
	}
	if q.Task == "restic" || q.Task == "restic-check" || q.Task == "restic-unlock" {
		if r.Restic == nil {
			return nil, inputErr("restic plans aren't available")
		}
		switch {
		case q.Task == "restic-unlock":
			return r.newRepoJob(q.Pool, "unlock")
		case q.Task == "restic-check" && q.Full:
			return r.newRepoJob(q.Pool, "fullcheck")
		}
		return r.newResticJob(q.Pool, q.Task == "restic-check")
	}
	if q.Task == "restic-copy" || q.Task == "restic-test" {
		if r.Restic == nil {
			return nil, inputErr("restic plans aren't available")
		}
		if q.Task == "restic-copy" {
			return r.newCopyJob(q.Pool)
		}
		return r.newTestJob(q.Pool)
	}
	if q.Full {
		return nil, inputErr("full is only for a restic check")
	}
	if q.Task == "rsync" {
		if r.Syncs == nil {
			return nil, inputErr("sync jobs aren't available")
		}
		return r.newRsyncJob(q.Pool, r.now())
	}
	if q.Task == "snapshot" {
		if r.Snapshots == nil {
			return nil, inputErr("snapshot plans aren't available")
		}
		return r.newSnapshotJob(q.Pool, r.now())
	}
	if strings.HasPrefix(q.Task, "smart-") {
		inv, err := r.Inventory(ctx)
		if err != nil {
			return nil, err
		}
		return r.newSMARTJob(inv, q.Disk, strings.TrimPrefix(q.Task, "smart-"))
	}
	ts, inv, _, err := r.targets(ctx, true)
	if err != nil {
		return nil, err
	}
	for _, t := range ts {
		if t.record.ID == q.Pool || t.record.Name == q.Pool || t.pool.Name == q.Pool || (t.pool.Device != "" && t.pool.Device == q.Pool) {
			j, err := r.newPoolJob(t, q.Task, inv)
			if err != nil {
				return nil, err
			}
			if q.Force {
				if j.Kind != "sync" {
					return nil, inputErr("only a sync has a guard to override")
				}
				j.Force = true
				j.Commands[1] = strings.Replace(j.Commands[1], fmt.Sprintf("   (only if no data disk is missing and at most %s files were removed)", j.Params["guard"]), "   (guard overridden this once: removed files don't stop it)", 1)
			}
			return j, nil
		}
	}
	return nil, inputErr("%s is not a pool Packrat manages (adopt or import it first)", q.Pool)
}

// reviewedTasks are the tasks whose settings someone can edit between the
// review and the run: a manual run names the revision it was shown, and is
// refused when that isn't what would run now (#381, #388). The value is
// what the settings belong to.
var reviewedTasks = map[string]string{"rsync": "sync job", "snapshot": "snapshot plan", "replication": "replication plan",
	"restic": "backup plan", "restic-check": "repository", "restic-unlock": "repository",
	"restic-copy": "copy", "restic-test": "backup plan"}

// Submit queues a job to run as soon as its disks are free.
func (r *Runner) Submit(ctx context.Context, q Request, user string) (*Job, error) {
	j, err := r.Prepare(ctx, q)
	if err != nil {
		return nil, err
	}
	if what := reviewedTasks[q.Task]; what != "" && (q.Revision != j.Revision || q.Revision == "") {
		return nil, inputErr("the %s changed or needs a review: refresh it and review what it does before running it", what)
	}
	r.mu.Lock()
	active, err := r.Store.Active()
	if err == nil {
		for _, a := range active {
			if a.Task == j.Task && a.Pool == j.Pool && a.Disk == j.Disk {
				r.mu.Unlock()
				return nil, inputErr("%s is already %s (job %d)", a.Title, a.State, a.ID)
			}
		}
	}
	if user == "local" {
		user = "pkr on the NAS" // the Unix socket: root or the packrat group on the box
	}
	j.By, j.Due = user, r.now()
	j.logf(r.now(), "Asked for by "+user)
	err = r.Store.Save(j)
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	r.wake()
	return j, nil
}

// Cancel stops a running job or drops a waiting one.
func (r *Runner) Cancel(ctx context.Context, id int64, user string) (*Job, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, err := r.Store.Get(id)
	if err != nil {
		return nil, err
	}
	if !j.Active() {
		return nil, inputErr("job %d is not running (%s)", id, j.State)
	}
	if j.Kind == "disk" {
		steps, at, err := diskSteps(j)
		if err != nil || at < 0 || at >= len(steps) {
			return nil, inputErr("cannot determine the current step of job %d", id)
		}
		if j.Task == CreatePool && j.State == Running && !formatting(steps[at]) {
			return nil, inputErr("job %d is finishing the pool, and can't be canceled halfway", id)
		}
		if j.State == Running && j.Params["undo"] != "" && committed(j) {
			return nil, inputErr("job %d has stopped the stack to finish the move, and can't be canceled halfway. If a step fails, Packrat starts the stack from its old folder again", id)
		}
		if err := stackCancelable(j, steps[at]); err != nil {
			return nil, err
		}
		switch diskPhase(steps[at]) {
		case "zpool-wait", "md-wait":
			return nil, inputErr("job %d is tracking disk recovery or a reshape that cannot be stopped safely", id)
		case "package":
			if j.State == Running {
				return nil, inputErr("job %d is installing packages and cannot be canceled halfway", id)
			}
		}
	}
	if j.Kind == "update" && j.State == Running && (j.Step == "tar" || j.Step == "upgrade" || rebooting(j) || j.Step == "package") {
		return nil, inputErr("job %d is installing packages (or restarting, or shutting down): stopping dnf or apt halfway could leave the system half updated, so it can't be canceled now", id)
	}
	if j.Kind == "update" && j.State == Running && j.Step == "release" {
		if err := r.Updates.ReleaseCancel(); err != nil {
			return nil, inputErr("job %d: %s", id, err.Error())
		}
	}
	if run := appsOf(j); run != nil && run.End != nil {
		return nil, inputErr("job %d is starting its stacks again, and can't be canceled", id)
	}
	now := r.now()
	if j.State == Running {
		if err := r.cancel(ctx, j); err != nil {
			return nil, err
		}
		if j.Unit != "" {
			for _, l := range logLines(r.unitLog(ctx, j.Unit)) {
				j.Log = append(j.Log, "          "+l)
			}
			r.Host.Run(ctx, "systemctl", "reset-failed", j.Unit) //nolint:errcheck
			os.Remove(sys.JobOut(j.Unit))                        //nolint:errcheck // an rsync's progress
			if j.Kind == "copy" {
				r.copyClear(ctx, j)
			}
			j.Unit = ""
		}
	}
	if user == "local" {
		user = "pkr on the NAS"
	}
	res := "Canceled by " + user
	if j.State == Running && j.Progress >= 0 {
		res = fmt.Sprintf("Canceled by %s at %.0f%%", user, j.Progress)
	}
	if j.Kind == "copy" && j.State == Running {
		res += r.copyCanceled(j)
	}
	if (j.Kind == "restic-restore" || j.Kind == "restic-test") && j.Params["stage"] != "" {
		// its restic is stopped: what it downloaded goes too (#370)
		if left := r.restoreClean(j); left != "" {
			res += left
		} else {
			res += "; removed what was downloaded"
			j.logf(now, "Removed the staging folder")
		}
	}
	if j.Task == CreatePool && j.State == Running {
		res = withNote(j, res)
	}
	if j.Task == BringBack && j.State == Running {
		res += ". What arrived is kept: bring it back again to go on, or destroy " + j.Params["as"] + " under Storage"
	}
	j.finish(now, Canceled, "warn", res)
	r.appsHold(ctx, j)
	if j.Active() {
		r.hurry.Store(true)
	}
	if err := r.Store.Save(j); err != nil {
		return j, err
	}
	if j.Task == CreatePool && r.OnFinish != nil {
		r.finished(j) // its disks are free again
	}
	r.followUp(j)
	return j, nil
}

// Get returns one job.
func (r *Runner) Get(id int64) (*Job, error) { return r.Store.Get(id) }

// stillReadOnly reports whether a pool imported read-only first still is:
// a ZFS pool with readonly=on, or any of its mounts (the pool's, SnapRAID's
// data disks) mounted ro. When it can't tell, it says yes.
func (r *Runner) stillReadOnly(rec config.ManagedPool) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if rec.Engine == "zfs" {
		out, err := r.Host.Run(ctx, "zpool", "get", "-H", "-o", "value", "readonly", rec.Name)
		return err != nil || strings.TrimSpace(string(out)) != "off"
	}
	out, err := r.Host.Run(ctx, "findmnt", "-rn", "-o", "TARGET,OPTIONS")
	if err != nil {
		return true
	}
	dirs := map[string]bool{rec.Mount: rec.Mount != ""}
	for _, d := range rec.Disks {
		if strings.HasPrefix(d.Label, "data disk") { // parity stays ro until the first sync
			dirs[path.Clean(d.Dir)] = true
		}
	}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) == 2 && dirs[sys.ShownMount(path.Clean(f[0]))] && slices.Contains(strings.Split(f[1], ","), "ro") {
			return true
		}
	}
	return false
}

// takeOver starts Packrat's maintenance for pools that were waiting for
// their old schedules (cron lines, timers) to go away, once they have.
func (r *Runner) takeOver(ctx context.Context) {
	recs, err := r.Config.Pools()
	if err != nil {
		return
	}
	var all []schedule.Entry
	var inv *inventory.Inventory
	for _, rec := range recs {
		if rec.Maintenance == "read-only" {
			if r.stillReadOnly(rec) {
				continue
			}
			rec.Maintenance = "waiting" // next: the old-schedule check below
			if err := r.Config.SavePool(rec); err != nil {
				slog.Warn("jobs: pool is read-write", "pool", rec.Name, "err", err)
				continue
			}
		}
		if rec.Maintenance != "waiting" {
			continue
		}
		if all == nil {
			all = schedule.Detect(r.Host)
		}
		t := schedule.Target{Engine: rec.Engine, Name: rec.Name, Mount: rec.Mount}
		if rec.Engine == "btrfs" {
			t.FSUUID = rec.UUID
		}
		if rec.Engine == "mdadm" && slices.ContainsFunc(all, func(e schedule.Entry) bool { return e.Engine == "btrfs" && e.Active() }) {
			// which filesystem is on the array: only a running one tells
			if inv == nil {
				if inv, err = r.Inventory(ctx); err != nil {
					slog.Warn("jobs: old schedules", "err", err)
					return
				}
			}
			if p, ok := findPool(inv, rec); ok {
				t.FSUUID, t.Mount = p.FSUUID(), cmp.Or(p.Mountpoint, rec.Mount)
			}
		}
		if slices.ContainsFunc(schedule.ForPool(all, t), func(e schedule.Entry) bool { return e.Active() }) {
			continue
		}
		rec.Maintenance = "packrat"
		if rec.ParityReadOnly && r.stillReadOnly(rec) {
			rec.Maintenance = "read-only" // imported read-only, still is (#438)
		}
		if err := r.Config.SavePool(rec); err != nil {
			slog.Warn("jobs: taking over maintenance", "pool", rec.Name, "err", err)
			continue
		}
		slog.Info("jobs: the old schedule is gone", "pool", rec.Name, "maintenance", rec.Maintenance)
	}
}

// Busy names a job running for a pool ("" = none): letting go of a pool
// waits until it ends or is canceled. An error means it can't be told: the
// pool doesn't count as idle then (#479).
func (r *Runner) Busy(pool string) (string, error) {
	active, err := r.Store.Active()
	if err != nil {
		return "", fmt.Errorf("the jobs can't be read: %w", err)
	}
	for _, j := range active {
		if (j.Pool == pool || j.Kind == "copy" && slices.Contains(splitLines(j.Params["uses"]), pool)) && j.State == Running {
			return fmt.Sprintf("%s (job %d)", j.Title, j.ID), nil
		}
	}
	return "", nil
}

// Using says what job uses a pool or one of these disks now ("" = none),
// for people: a disk it uses isn't spun down (Phase 22).
func (r *Runner) Using(pool string, disks []string) string {
	active, err := r.Store.Active()
	if err != nil {
		return "the jobs can't be read: " + err.Error()
	}
	for _, j := range active {
		uses := pool != "" && (j.Pool == pool || j.Kind == "copy" && slices.Contains(splitLines(j.Params["uses"]), pool))
		if j.State != Running || !uses && !slices.ContainsFunc(j.Disks, func(d string) bool { return slices.Contains(disks, d) }) {
			continue
		}
		s := fmt.Sprintf("%s is running (job %d)", j.Title, j.ID)
		if j.Started != nil {
			if m := int(r.now().Sub(*j.Started).Minutes()); m > 0 {
				s += fmt.Sprintf(", for %d min so far", m)
			}
		}
		if j.ETA != "" {
			s += ", " + j.ETA
		}
		return s
	}
	return ""
}

// goingDown is what other jobs wait for while the NAS goes down.
func goingDown(j *Job) string {
	if j.Step == "poweroff" {
		return fmt.Sprintf("the NAS shutting down (job %d)", j.ID)
	}
	return fmt.Sprintf("the NAS restarting (%s, job %d)", j.Title, j.ID)
}

// rebooting: an update job that has asked the NAS to restart or shut down
// and waits for it to come back.
func rebooting(j *Job) bool {
	return j.Kind == "update" && j.State == Running && (j.Step == "reboot" || j.Step == "poweroff")
}
