// Package snapshots runs ZFS snapshot plans (owner decisions 2026-12-05):
// Packrat's job system takes snapshots named
// <dataset>@packrat-<plan>-<YYYYMMDD-HHMM> on a schedule and prunes them by
// grandfather-father-son retention, destroying only its own. Snapshot
// schedules of other tools are found and can be turned off; a plan whose
// pool one of them covers waits until it is off.
package snapshots

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/schedule"
	"packrat/internal/stale"
	"packrat/internal/subvols"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Host is what snapshot plans need from the system.
type Host interface {
	sys.Runner
	sys.Writer
}

// Manager plans, applies and runs snapshot plans.
type Manager struct {
	Host  Host
	Store *config.Store
	Now   func() time.Time
	// LastRun returns a plan's last finished job, if any (from the job
	// history; nil until wired).
	LastRun func(plan string) *Run
	// Subvols reads Btrfs pools, for plans with subvolumes (nil: none).
	Subvols *subvols.Manager
	mu      sync.Mutex

	cacheMu   sync.Mutex
	cacheAt   time.Time
	cacheScan []schedule.Entry
	// every ZFS snapshot, for the overview (see allSnapshots)
	all stale.Cache[[]Snapshot]
}

// Run is a plan's last job.
type Run struct {
	ID       int64     `json:"id"`
	State    string    `json:"state"`
	Outcome  string    `json:"outcome,omitempty"`
	Result   string    `json:"result,omitempty"`
	Finished time.Time `json:"finished"`
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// ---- Schedule and names -----------------------------------------------------

// Next is a plan's first slot after t.
func Next(p config.SnapshotPlan, t time.Time) (time.Time, bool) {
	switch p.Every {
	case "15min":
		return config.NextEvery(t, 15*time.Minute), true
	case "hourly":
		return config.NextEvery(t, time.Hour), true
	case "daily":
		var h, mi int
		if _, err := fmt.Sscanf(p.Time, "%d:%d", &h, &mi); err != nil {
			return time.Time{}, false
		}
		return config.NextDaily(t, h, mi), true
	}
	return time.Time{}, false
}

// Describe says when a plan runs.
func Describe(p config.SnapshotPlan) string {
	switch p.Every {
	case "15min":
		return "Every 15 minutes"
	case "hourly":
		return "Every hour"
	case "daily":
		return "Daily " + p.Time
	}
	return p.Every
}

// KeepText describes retention ("24 hourly · 14 daily · 8 weekly").
func KeepText(k config.Keep) string {
	var parts []string
	for _, x := range []struct {
		n    int
		what string
	}{{k.Frequent, "most recent"}, {k.Hourly, "hourly"}, {k.Daily, "daily"}, {k.Weekly, "weekly"}, {k.Monthly, "monthly"}, {k.Yearly, "yearly"}} {
		if x.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", x.n, x.what))
		}
	}
	return strings.Join(parts, " · ")
}

// SnapName is the part after @ for a plan's slot: packrat-<plan>-<YYYYMMDD-HHMM>,
// with a "b" at the end in the hour the autumn clock change repeats, so
// that run takes a snapshot of its own instead of finding the first
// 01:00's and calling it taken (#377).
func SnapName(plan string, at time.Time) string {
	return "packrat-" + plan + "-" + tz.Stamp(at)
}

// stamped reports whether n is prefix followed by a stamp (tz.Stamp) and
// nothing else: the length keeps plan "a" from owning plan "a-b"'s.
func stamped(n, prefix string) bool {
	rest, ok := strings.CutPrefix(n, prefix)
	return ok && len(strings.TrimSuffix(rest, "b")) == len("20060102-1504")
}

// ---- Retention --------------------------------------------------------------

// Keeps returns which snapshots (by creation time) a plan keeps: the
// newest one always, the newest k.Frequent, and the newest in each of the
// last k.Hourly hours, k.Daily days, k.Weekly ISO weeks, k.Monthly months
// and k.Yearly years. times may be in any order; the result has the same
// indexes.
func Keeps(times []time.Time, k config.Keep) []bool {
	idx := make([]int, len(times))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return times[idx[a]].After(times[idx[b]]) })
	keep := make([]bool, len(times))
	for n, i := range idx {
		if n == 0 || n < k.Frequent {
			keep[i] = true
		}
	}
	bucket := func(n int, key func(time.Time) string) {
		seen := map[string]bool{}
		for _, i := range idx {
			if len(seen) >= n {
				return
			}
			b := key(times[i].In(tz.Local()))
			if !seen[b] {
				seen[b] = true
				keep[i] = true
			}
		}
	}
	// with the offset: the hour the autumn clock change repeats is two
	// hours, and each keeps its own (#377, #378)
	bucket(k.Hourly, func(t time.Time) string { return t.Format("2006010215-0700") })
	bucket(k.Daily, func(t time.Time) string { return t.Format("20060102") })
	bucket(k.Weekly, func(t time.Time) string { y, w := t.ISOWeek(); return fmt.Sprintf("%d-%02d", y, w) })
	bucket(k.Monthly, func(t time.Time) string { return t.Format("200601") })
	bucket(k.Yearly, func(t time.Time) string { return t.Format("2006") })
	return keep
}

// ---- Snapshots on the system ------------------------------------------------

// Snapshot is one ZFS snapshot.
type Snapshot struct {
	Name    string    `json:"name"` // dataset@snap
	Created time.Time `json:"created"`
	Used    int64     `json:"used_bytes"`
}

func (m *Manager) list(ctx context.Context, args ...string) ([]Snapshot, error) {
	a := append([]string{"list", "-Hp", "-t", "snapshot", "-o", "name,creation,used", "-s", "creation"}, args...)
	out, err := m.Host.Run(ctx, "zfs", a...)
	if err != nil {
		return nil, err
	}
	var res []Snapshot
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, "\t")
		if len(f) < 3 {
			continue
		}
		c, _ := strconv.ParseInt(f[1], 10, 64)
		u, _ := strconv.ParseInt(f[2], 10, 64)
		res = append(res, Snapshot{Name: f[0], Created: time.Unix(c, 0).In(tz.Local()), Used: u})
	}
	return res, nil
}

// own reports whether a snapshot of dataset ds belongs to plan.
func own(s, ds, plan string) bool {
	d, n, ok := strings.Cut(s, "@")
	return ok && d == ds && sys.OwnSnapshot(n) && stamped(n, "packrat-"+plan+"-")
}

// ---- Taking and pruning (the job) -------------------------------------------

// Slot is a plan's due run.
type Slot struct {
	Plan string
	At   time.Time
}

// Due lists, for each plan that may run, its latest slot in (from, to].
// Plans that are off, or wait for another tool's schedule to be turned
// off, have none.
func (m *Manager) Due(from, to time.Time) ([]Slot, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	var out []Slot
	for _, p := range cfg.Snapshots {
		if !p.Enabled || len(m.blockers(p)) > 0 {
			continue
		}
		var hit time.Time
		for t, ok := Next(p, from); ok && !t.After(to); t, ok = Next(p, t) {
			hit = t
		}
		if !hit.IsZero() {
			out = append(out, Slot{Plan: p.Name, At: hit})
		}
	}
	return out, nil
}

func (m *Manager) plan(name string) (config.SnapshotPlan, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return config.SnapshotPlan{}, err
	}
	for _, p := range cfg.Snapshots {
		if p.Name == name {
			return p, nil
		}
	}
	return config.SnapshotPlan{}, inputErr("there is no snapshot plan %s", name)
}

func snapCmd(p config.SnapshotPlan, snap string) []string {
	cmd := []string{"snapshot"}
	if p.Recursive {
		cmd = append(cmd, "-r")
	}
	for _, d := range p.Datasets {
		cmd = append(cmd, d+"@"+snap)
	}
	return cmd
}

// Commands is what a run of the plan does, for people.
func (m *Manager) Commands(name string, at time.Time) (string, []string, string, error) {
	p, err := m.plan(name)
	if err != nil {
		return "", nil, "", err
	}
	r := ""
	if p.Recursive {
		r = " -r"
	}
	var cmds []string
	if len(p.Datasets) > 0 {
		cmds = append(cmds, "zfs "+strings.Join(snapCmd(p, SnapName(p.Name, at)), " "),
			"zfs destroy"+r+" <dataset>@packrat-"+p.Name+"-…   (the ones the plan no longer keeps: "+KeepText(p.Keep)+")")
	}
	for _, sv := range p.Subvolumes {
		pool, rel, _ := strings.Cut(sv, "/")
		cmds = append(cmds, "btrfs subvolume snapshot -r <"+pool+">/"+rel+" <"+pool+">/.snapshots/"+rel+"/"+SnapName(p.Name, at))
	}
	if len(p.Subvolumes) > 0 {
		cmds = append(cmds, "btrfs subvolume delete <pool>/.snapshots/<path>/packrat-"+p.Name+"-…   (the ones the plan no longer keeps: "+KeepText(p.Keep)+")")
	}
	return "Snapshots · " + p.Name, cmds, snapshotRevision(p), nil
}

func snapshotRevision(p config.SnapshotPlan) string {
	b, _ := json.Marshal([]any{p.Name, p.Datasets, p.Subvolumes, p.Recursive, p.Keep})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:16])
}

// missingSnaps lists the datasets the plan covers (children too, for a
// recursive plan) that have no snapshot called snap.
func (m *Manager) missingSnaps(ctx context.Context, p config.SnapshotPlan, snap string) ([]string, error) {
	ds := p.Datasets
	if p.Recursive {
		out, err := m.Host.Run(ctx, "zfs", append([]string{"list", "-H", "-o", "name", "-r", "-t", "filesystem,volume"}, p.Datasets...)...)
		if err != nil {
			return nil, err
		}
		ds = strings.Fields(string(out))
	}
	var missing []string
	for _, d := range ds {
		if _, err := m.Host.Run(ctx, "zfs", "list", "-H", "-o", "name", "-t", "snapshot", d+"@"+snap); err != nil {
			missing = append(missing, d)
		}
	}
	return missing, nil
}

// TakeReviewed checks the exact plan used for both snapshotting and pruning.
func (m *Manager) TakeReviewed(ctx context.Context, name, revision string, at time.Time, logf func(string)) (outcome, result string, err error) {
	defer m.all.Reset() // snapshots were taken and removed
	p, err := m.plan(name)
	if err != nil {
		return "", "", err
	}
	if revision != snapshotRevision(p) {
		return "", "", inputErr("snapshot plan %s changed or needs a new review: no snapshots were taken or pruned", name)
	}
	snap := SnapName(p.Name, at)
	existed := false
	if len(p.Datasets) > 0 {
		cmd := snapCmd(p, snap)
		logf("$ zfs " + strings.Join(cmd, " "))
		if _, err := m.Host.Run(ctx, "zfs", cmd...); err != nil {
			if !strings.Contains(err.Error(), "dataset already exists") {
				return "", "", fmt.Errorf("taking the snapshot: %w", err)
			}
			// zfs snapshot is all or nothing: one dataset already having the
			// name (a dataset added to the plan, run again in the same
			// minute) means the others got none (#262)
			missing, err := m.missingSnaps(ctx, p, snap)
			if err != nil {
				return "", "", fmt.Errorf("checking the snapshot: %w", err)
			}
			if len(missing) > 0 {
				return "", "", fmt.Errorf("@%s exists on some datasets but not on %s, so none was taken there; nothing was pruned. Run it again in a minute", snap, strings.Join(missing, ", "))
			}
			logf("The snapshot exists already (taken before a restart): pruning only")
			existed = true
		}
	}
	if err := m.takeBtrfs(ctx, p, snap, logf); err != nil {
		return "", "", err
	}
	destroyed, failed := m.prune(ctx, p, logf)
	nb, fb := m.pruneBtrfs(ctx, p, logf)
	destroyed += nb
	failed = append(failed, fb...)
	res := fmt.Sprintf("Took @%s of %s", snap, shortList(append(slices.Clone(p.Datasets), p.Subvolumes...)))
	if existed && len(p.Subvolumes) == 0 {
		// nothing new was taken: don't say so
		res = fmt.Sprintf("@%s of %s was there already (taken by an earlier run this minute)", snap, shortList(p.Datasets))
	}
	if destroyed > 0 {
		res += fmt.Sprintf("; removed %d old %s", destroyed, map[bool]string{true: "snapshot", false: "snapshots"}[destroyed == 1])
	}
	if len(failed) > 0 {
		// the others were removed; these are tried again next run (#367)
		return "warn", res + fmt.Sprintf("; couldn't remove %d: %s", len(failed), strings.Join(failed, "; ")), nil
	}
	return "ok", res, nil
}

// prune destroys the plan's snapshots that retention no longer keeps. A
// snapshot that can't be destroyed doesn't stop the others (#367): after a
// batch fails, its snapshots are destroyed one at a time, every dataset is
// pruned, and each failure is returned, with what holds a busy one.
func (m *Manager) prune(ctx context.Context, p config.SnapshotPlan, logf func(string)) (int, []string) {
	n := 0
	var failed []string
	var busySnaps []string
	reasons := map[string]string{}
	for _, ds := range p.Datasets {
		all, err := m.list(ctx, "-d", "1", ds)
		if err != nil {
			failed = append(failed, ds+" (its snapshots couldn't be listed: "+err.Error()+")")
			continue
		}
		var mine []Snapshot
		for _, s := range all {
			if own(s.Name, ds, p.Name) {
				mine = append(mine, s)
			}
		}
		times := make([]time.Time, len(mine))
		for i, s := range mine {
			times[i] = s.Created
		}
		keep := Keeps(times, p.Keep)
		var gone []string
		for i, s := range mine {
			if !keep[i] {
				_, snap, _ := strings.Cut(s.Name, "@")
				gone = append(gone, snap)
			}
		}
		destroy := func(snaps []string) error {
			cmd := []string{"destroy"}
			if p.Recursive {
				cmd = append(cmd, "-r")
			}
			cmd = append(cmd, ds+"@"+strings.Join(snaps, ","))
			logf("$ zfs " + strings.Join(cmd, " "))
			_, err := m.Host.Run(ctx, "zfs", cmd...)
			return err
		}
		for len(gone) > 0 {
			batch := gone[:min(40, len(gone))]
			gone = gone[len(batch):]
			err := destroy(batch)
			if err == nil {
				n += len(batch)
				continue
			}
			if len(batch) > 1 {
				// zfs destroys a list all or nothing: one at a time instead
				logf("Couldn't remove them together; one at a time")
			}
			for _, s := range batch {
				if len(batch) > 1 {
					err = destroy([]string{s})
				}
				if err == nil {
					n++
					continue
				}
				name := ds + "@" + s
				failed = append(failed, name)
				if busy(err) {
					busySnaps = append(busySnaps, name)
				} else {
					reasons[name] = zfsReason(err)
				}
			}
		}
	}
	if len(busySnaps) > 0 {
		h := m.holders(busySnaps)
		for _, s := range busySnaps {
			reasons[s] = busyText(h[s])
		}
	}
	for i, f := range failed {
		if r, ok := reasons[f]; ok {
			failed[i] = f + " (" + r + ")"
		}
	}
	for _, f := range failed {
		logf("Couldn't remove " + f)
	}
	return n, failed
}

// zfsReason is the end of a zfs error: "cannot destroy snapshot X: why" → why.
func zfsReason(err error) string {
	e := strings.TrimSpace(err.Error())
	if i := strings.LastIndex(e, ": "); i >= 0 && i+2 < len(e) {
		return e[i+2:]
	}
	return e
}

// ---- Other tools ------------------------------------------------------------

// scan detects snapshot schedules, at most once a minute (the scheduler
// asks every tick).
func (m *Manager) scan() []schedule.Entry {
	m.cacheMu.Lock()
	defer m.cacheMu.Unlock()
	if m.cacheScan == nil || m.now().Sub(m.cacheAt) > time.Minute {
		m.cacheScan = schedule.Snapshots(schedule.Detect(m.Host), "")
		m.cacheAt = m.now()
	}
	return m.cacheScan
}

// allFor is how old the list of every snapshot may be before it is read
// again.
const allFor = 30 * time.Second

// allSnapshots lists every ZFS snapshot, oldest first, for the overview.
// With thousands of snapshots zfs takes seconds to list them, and the
// Backups page asks every 20 seconds: a list older than allFor is still
// returned, and read again behind the request. A plan's own run and a
// change to a plan drop it; snapshots made or removed elsewhere show a
// poll later.
func (m *Manager) allSnapshots(ctx context.Context) []Snapshot {
	ctx = context.WithoutCancel(ctx) // the read outlives the request that started it
	return m.all.Get("all", m.now(), allFor, false, func() []Snapshot {
		all, _ := m.list(ctx)
		return all
	})
}

func (m *Manager) forget() {
	m.cacheMu.Lock()
	m.cacheScan = nil
	m.cacheMu.Unlock()
}

// blockers are the active snapshot schedules of other tools that cover a
// plan's pools.
func (m *Manager) blockers(p config.SnapshotPlan) []schedule.Entry {
	var out []schedule.Entry
	for _, e := range m.scan() {
		if !e.Active() {
			continue
		}
		for _, d := range p.Datasets {
			if e.CoversDataset(d, p.Recursive) {
				out = append(out, e)
				break
			}
		}
	}
	return out
}

// prefix groups other tools' snapshots: the name up to its first digit
// ("autosnap_", "zfs-auto-snap_hourly-").
var leading = regexp.MustCompile(`^[^0-9]*`)

// ---- Overview ---------------------------------------------------------------

// Overview is the snapshot part of the Backups page.
type Overview struct {
	Plans []PlanView `json:"plans"`
	// Schedules: snapshot schedules of other tools found on this system.
	Schedules []Schedule `json:"schedules"`
	// Others: snapshots other tools made, by name prefix.
	Others   []Group  `json:"others"`
	Datasets []string `json:"datasets"` // ZFS filesystems and volumes, for new plans
	// Subvolumes: Btrfs subvolumes Packrat may snapshot, as <pool>/<path>.
	Subvolumes []string `json:"subvolumes"`
	// TimeZone: the NAS's zone; plans run in it and the Backups page shows
	// times in it (owner 2026-12-09).
	TimeZone string `json:"time_zone"`
}

// PlanView is a plan with its state.
type PlanView struct {
	config.SnapshotPlan
	// Revision is what a manual run of it sends back as reviewed (#388).
	Revision string     `json:"revision"`
	Schedule string     `json:"schedule"`
	KeepText string     `json:"keep_text"`
	Next     *time.Time `json:"next,omitempty"`
	// Waiting: other tools' schedules that must be turned off first.
	Waiting   []Schedule `json:"waiting"`
	Count     int        `json:"count"`  // snapshots the plan has, all datasets
	Recent    []Snapshot `json:"recent"` // the newest few of its first dataset
	Last      *Run       `json:"last,omitempty"`
	Snapshots string     `json:"snapshots_text"`
}

// Schedule is another tool's snapshot schedule.
type Schedule struct {
	schedule.Entry
	What   string `json:"what"`
	Active bool   `json:"active"`
	// By: the plan that turned it off, if Packrat did.
	By string `json:"by,omitempty"`
}

// Group is other snapshots with the same name prefix.
type Group struct {
	Prefix   string    `json:"prefix"`
	Count    int       `json:"count"`
	Datasets int       `json:"datasets"`
	Newest   time.Time `json:"newest"`
}

// Read builds the overview. Allowed in read-only mode.
func (m *Manager) Read(ctx context.Context) (*Overview, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	ov := &Overview{Plans: []PlanView{}, Schedules: []Schedule{}, Others: []Group{}, Datasets: []string{}, Subvolumes: []string{}, TimeZone: tz.Name()}
	if m.Subvols != nil {
		ov.Subvolumes = m.Subvols.All(ctx)
	}
	if out, err := m.Host.Run(ctx, "zfs", "list", "-H", "-o", "name", "-t", "filesystem,volume"); err == nil {
		for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if l != "" {
				ov.Datasets = append(ov.Datasets, l)
			}
		}
	}
	all := m.allSnapshots(ctx)
	m.forget()
	for _, e := range m.scan() {
		s := Schedule{Entry: e, What: e.What(), Active: e.Active()}
		if strings.HasPrefix(e.DisabledFor, "snapshots-") {
			s.By = strings.TrimPrefix(e.DisabledFor, "snapshots-")
		}
		ov.Schedules = append(ov.Schedules, s)
	}
	for _, p := range cfg.Snapshots {
		v := PlanView{SnapshotPlan: p, Revision: snapshotRevision(p), Schedule: Describe(p), KeepText: KeepText(p.Keep), Waiting: []Schedule{}, Recent: []Snapshot{}}
		if v.Disabled == nil {
			v.Disabled = []config.DisabledSchedule{}
		}
		if v.Datasets == nil { // Btrfs subvolumes only: a null broke the Backups page
			v.Datasets = []string{}
		}
		if t, ok := Next(p, m.now()); ok && p.Enabled {
			v.Next = &t
		}
		for _, e := range m.blockers(p) {
			v.Waiting = append(v.Waiting, Schedule{Entry: e, What: e.What(), Active: true})
		}
		for _, s := range all {
			ds, _, _ := strings.Cut(s.Name, "@")
			for _, d := range p.Datasets {
				if own(s.Name, ds, p.Name) && (ds == d || (p.Recursive && strings.HasPrefix(ds, d+"/"))) {
					v.Count++
					if ds == p.Datasets[0] {
						v.Recent = append(v.Recent, s)
					}
					break
				}
			}
		}
		if len(p.Subvolumes) > 0 {
			bs := m.btrfsSnapshots(ctx, p)
			v.Count += len(bs)
			if len(p.Datasets) == 0 {
				for _, s := range bs {
					if strings.HasPrefix(s.Name, p.Subvolumes[0]+"@") {
						v.Recent = append(v.Recent, s)
					}
				}
				sort.Slice(v.Recent, func(i, k int) bool { return v.Recent[i].Created.Before(v.Recent[k].Created) })
			}
		}
		if v.Subvolumes == nil {
			v.Subvolumes = []string{}
		}
		slices.Reverse(v.Recent)
		v.Recent = v.Recent[:min(8, len(v.Recent))]
		v.Snapshots = fmt.Sprintf("%d %s", v.Count, map[bool]string{true: "snapshot", false: "snapshots"}[v.Count == 1])
		if m.LastRun != nil {
			v.Last = m.LastRun(p.Name)
		}
		ov.Plans = append(ov.Plans, v)
	}
	groups := map[string]*Group{}
	dsets := map[string]map[string]bool{}
	for _, s := range all {
		ds, n, _ := strings.Cut(s.Name, "@")
		if strings.HasPrefix(n, "packrat-") && (sys.OwnSnapshot(n) || sys.ReplSnapshot(n)) {
			continue // a plan's own (replication plans show theirs)
		}
		pre := leading.FindString(n)
		if pre == "" {
			pre = "(starts with a digit)"
		}
		g := groups[pre]
		if g == nil {
			g = &Group{Prefix: pre}
			groups[pre], dsets[pre] = g, map[string]bool{}
		}
		g.Count++
		dsets[pre][ds] = true
		if s.Created.After(g.Newest) {
			g.Newest = s.Created
		}
	}
	for pre, g := range groups {
		g.Datasets = len(dsets[pre])
		ov.Others = append(ov.Others, *g)
	}
	sort.Slice(ov.Others, func(i, j int) bool { return ov.Others[i].Newest.After(ov.Others[j].Newest) })
	return ov, nil
}

// ---- Plan and apply ---------------------------------------------------------

// Request is a change to the snapshot plans.
type Request struct {
	Action string `json:"action"` // create, set, delete
	config.SnapshotPlan
	// DisableOld turns off other tools' snapshot schedules that cover the
	// plan's pools (create, set).
	DisableOld bool   `json:"disable_old,omitempty"`
	Revision   string `json:"revision,omitempty"`
}

// Plan is what a change will do.
type Plan struct {
	Action   string   `json:"action"`
	Name     string   `json:"name"`
	Commands []string `json:"commands"`
	Files    []File   `json:"files"`
	Pkr      string   `json:"pkr"`
	Notes    []string `json:"notes,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Revision string   `json:"revision"`
	ops      []op
	cfg      config.Backups
	read     []config.SnapshotPlan // the snapshot plans as reviewed: saved only over these (#169)
}

// File is a file the change edits.
type File struct {
	Path   string   `json:"path"`
	Diff   []string `json:"diff"`
	Backup string   `json:"backup,omitempty"`
}

type op struct {
	cmd    []string
	path   string
	before string
	data   string
}

// Result is what Apply did.
type Result struct {
	OK    bool     `json:"ok"`
	Plan  Plan     `json:"plan"`
	Log   []string `json:"log"`
	Error string   `json:"error,omitempty"`
}

// ErrInput is a problem with the request (400); ErrStale a plan that
// changed since it was reviewed (409).
var (
	ErrInput = errors.New("invalid request")
	ErrStale = errors.New("the plan changed since you reviewed it; review the new plan and apply again")
)

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// Plan works out a change. Allowed in read-only mode.
func (m *Manager) Plan(ctx context.Context, q Request) (*Plan, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	// the plan as it was reviewed goes into the revision: an edit or
	// delete saved by someone else after the review changes it, so the
	// stale review saves nothing (#258)
	before := beforeOf(cfg.Snapshots, q.Name)
	read := slices.Clone(cfg.Snapshots)
	cfg.Snapshots = slices.Clone(cfg.Snapshots)
	i := slices.IndexFunc(cfg.Snapshots, func(p config.SnapshotPlan) bool { return p.Name == q.Name })
	pl := &Plan{Action: q.Action, Name: q.Name, Commands: []string{}, Files: []File{}, read: read}
	m.forget()
	switch q.Action {
	case "create", "set":
		p := q.SnapshotPlan
		if q.Action == "create" {
			if i >= 0 {
				return nil, inputErr("there is already a plan called %s", q.Name)
			}
			if q.Name == "update" {
				return nil, inputErr("update is the name in the snapshots Packrat takes before a stack's update: pick another")
			}
			p.Created = m.now().UTC().Format(time.RFC3339)
		} else {
			if i < 0 {
				return nil, inputErr("there is no snapshot plan %s", q.Name)
			}
			p.Created, p.Disabled = cfg.Snapshots[i].Created, cfg.Snapshots[i].Disabled
		}
		if err := m.valid(ctx, &p); err != nil {
			return nil, err
		}
		m.disableOld(&p, q.DisableOld, pl)
		if i >= 0 {
			cfg.Snapshots[i] = p
		} else {
			cfg.Snapshots = append(cfg.Snapshots, p)
		}
		pl.Pkr = pkr(q.Action, p)
		pl.Notes = append(pl.Notes, fmt.Sprintf("%s: snapshots of %s%s named @packrat-%s-<date>-<time>. Keeps %s. Only this plan's snapshots are ever removed.",
			Describe(p), strings.Join(append(slices.Clone(p.Datasets), p.Subvolumes...), ", "), map[bool]string{true: " and everything inside", false: ""}[p.Recursive && len(p.Datasets) > 0], p.Name, KeepText(p.Keep)))
		if len(p.Subvolumes) > 0 {
			pl.Notes = append(pl.Notes, "Btrfs snapshots are read-only, in <pool>/.snapshots/<subvolume>/. Subvolumes inside a subvolume aren't part of its snapshot: add them to the plan too.")
		}
		if !p.Enabled {
			pl.Notes = append(pl.Notes, "The plan is off: it takes no snapshots until you turn it on.")
		}
	case "delete":
		if i < 0 {
			return nil, inputErr("there is no snapshot plan %s", q.Name)
		}
		m.restoreOld(cfg.Snapshots[i], pl)
		cfg.Snapshots = slices.Delete(cfg.Snapshots, i, i+1)
		pl.Pkr = "pkr snapshot delete " + q.Name
		pl.Notes = append(pl.Notes, "The plan's snapshots stay; remove them yourself (zfs destroy) once you don't need them.")
	default:
		return nil, inputErr("unknown action %q (create, set, delete)", q.Action)
	}
	pl.cfg = cfg
	for _, o := range pl.ops {
		if o.cmd != nil {
			pl.Commands = append(pl.Commands, strings.Join(o.cmd, " "))
		}
	}
	// the creation time and backup stamps change between plan and apply
	plans := slices.Clone(cfg.Snapshots)
	for i := range plans {
		plans[i].Created = ""
		plans[i].Disabled = slices.Clone(plans[i].Disabled)
		for k := range plans[i].Disabled {
			plans[i].Disabled[k].Backup = ""
		}
	}
	files := slices.Clone(pl.Files)
	for i := range files {
		files[i].Backup = ""
	}
	h := sha256.New()
	j, _ := json.Marshal([]any{pl.Action, pl.Name, pl.Commands, files, pl.Pkr, pl.Notes, pl.Warnings, plans, before})
	h.Write(j)
	pl.Revision = hex.EncodeToString(h.Sum(nil))[:16]
	return pl, nil
}

func (m *Manager) valid(ctx context.Context, p *config.SnapshotPlan) error {
	if !sys.SnapshotPlanName(p.Name) {
		return inputErr("%q can't be a plan name: lowercase letters, digits and -, up to 31", p.Name)
	}
	if len(p.Datasets) == 0 && len(p.Subvolumes) == 0 {
		return inputErr("choose at least one dataset or subvolume")
	}
	seenSV := map[string]bool{}
	for _, sv := range p.Subvolumes {
		if seenSV[sv] {
			return inputErr("%s is listed twice", sv)
		}
		seenSV[sv] = true
		_, rel, ov, err := m.subvolTarget(ctx, sv)
		if err != nil {
			return err
		}
		if ov.ReadOnly != "" {
			return inputErr("%s", ov.ReadOnly)
		}
		if !slices.ContainsFunc(ov.Subvolumes, func(s subvols.Subvol) bool { return s.Path == rel }) {
			return inputErr("%s isn't a subvolume", sv)
		}
	}
	seen := map[string]bool{}
	for _, d := range p.Datasets {
		if seen[d] {
			return inputErr("%s is listed twice", d)
		}
		seen[d] = true
		if !sys.DatasetName(d) {
			return inputErr("%q isn't a dataset name", d)
		}
		if _, err := m.Host.Run(ctx, "zfs", "list", "-H", "-o", "name", d); err != nil {
			return inputErr("%s doesn't exist", d)
		}
	}
	for _, d := range p.Datasets {
		for _, o := range p.Datasets {
			if p.Recursive && o != d && strings.HasPrefix(o, d+"/") {
				return inputErr("%s is inside %s, which the plan already covers with everything inside", o, d)
			}
		}
	}
	switch p.Every {
	case "15min", "hourly":
		p.Time = ""
	case "daily":
		if t, err := time.Parse("15:04", p.Time); err != nil || t.Format("15:04") != p.Time {
			return inputErr("daily plans need a time, like 02:30")
		}
	default:
		return inputErr("every: 15min, hourly or daily")
	}
	k := p.Keep
	for _, n := range []int{k.Frequent, k.Hourly, k.Daily, k.Weekly, k.Monthly, k.Yearly} {
		if n < 0 || n > 10000 {
			return inputErr("keep counts go from 0 to 10000")
		}
	}
	if k.Frequent+k.Hourly+k.Daily+k.Weekly+k.Monthly+k.Yearly == 0 {
		return inputErr("keep at least one snapshot")
	}
	return nil
}

func pkr(action string, p config.SnapshotPlan) string {
	s := "pkr snapshot " + action + " " + p.Name
	if len(p.Datasets) > 0 {
		s += " --datasets " + strings.Join(p.Datasets, ",")
	}
	if len(p.Subvolumes) > 0 {
		s += " --subvolumes " + strings.Join(p.Subvolumes, ",")
	}
	s += " --every " + p.Every
	if p.Every == "daily" {
		s += " --at " + p.Time
	}
	if p.Recursive {
		s += " --recursive"
	}
	k := p.Keep
	var parts []string
	for _, x := range []struct {
		n int
		k string
	}{{k.Frequent, "frequent"}, {k.Hourly, "hourly"}, {k.Daily, "daily"}, {k.Weekly, "weekly"}, {k.Monthly, "monthly"}, {k.Yearly, "yearly"}} {
		if x.n > 0 {
			parts = append(parts, fmt.Sprintf("%s=%d", x.k, x.n))
		}
	}
	s += " --keep " + strings.Join(parts, ",")
	if !p.Enabled {
		s += " --off"
	}
	return s
}

// disableOld adds the steps that turn off other tools' snapshot schedules
// covering p's pools, or warns that p waits for them.
func (m *Manager) disableOld(p *config.SnapshotPlan, disable bool, pl *Plan) {
	bl := m.blockers(*p)
	if len(bl) == 0 {
		return
	}
	var names []string
	for _, e := range bl {
		names = append(names, e.What()+" ("+e.Source+")")
	}
	if !disable {
		pl.Warnings = append(pl.Warnings, "Another tool already takes snapshots here: "+strings.Join(names, "; ")+". The plan waits until that is turned off (turn it off with this change, or yourself).")
		return
	}
	id := "snapshots-" + p.Name
	stamp := m.now().UTC().Format("20060102-1504")
	byFile := map[string][]string{}
	var files []string
	for _, e := range bl {
		switch e.Kind {
		case "timer":
			if e.Covers != nil {
				pl.Warnings = append(pl.Warnings, "Turning off "+e.File+" stops "+e.Tool+" for every dataset it snapshots ("+strings.TrimPrefix(e.What(), "snapshots ("+e.Tool+") · ")+"), not only this plan's. Add those to a Packrat plan too, or keep "+e.Tool+" and choose other datasets here.")
			}
			pl.ops = append(pl.ops, op{cmd: []string{"systemctl", "disable", "--now", e.File}})
			p.Disabled = append(p.Disabled, config.DisabledSchedule{Kind: e.Kind, File: e.File, Text: e.Text, Engine: "zfs", Pool: e.Pool})
		case "cron":
			if _, ok := byFile[e.File]; !ok {
				files = append(files, e.File)
			}
			byFile[e.File] = append(byFile[e.File], e.Text)
		default:
			pl.Warnings = append(pl.Warnings, e.Source+" is a script cron runs; Packrat doesn't edit scripts. Remove it yourself, then the plan starts.")
		}
	}
	for _, f := range files {
		before, err := m.Host.ReadFile(f)
		if err != nil {
			pl.Warnings = append(pl.Warnings, "cannot read "+f+": "+err.Error())
			continue
		}
		after, _ := schedule.DisableLines(string(before), byFile[f], id)
		backup := "/etc/packrat/backup/" + strings.ReplaceAll(strings.TrimPrefix(f, "/"), "/", "_") + "." + stamp
		diff := []string{}
		for _, l := range byFile[f] {
			diff = append(diff, "- "+l, "+ "+schedule.Marker+id+") "+l)
			p.Disabled = append(p.Disabled, config.DisabledSchedule{Kind: "cron", File: f, Text: l, Backup: backup, Engine: "zfs"})
		}
		pl.Files = append(pl.Files, File{Path: f, Diff: diff, Backup: backup})
		pl.ops = append(pl.ops, op{path: backup, data: string(before)}, op{path: f, before: string(before), data: after})
	}
}

// restoreOld puts back what a plan turned off.
func (m *Manager) restoreOld(p config.SnapshotPlan, pl *Plan) {
	id := "snapshots-" + p.Name
	done := map[string]bool{}
	for _, d := range p.Disabled {
		switch d.Kind {
		case "timer":
			pl.ops = append(pl.ops, op{cmd: []string{"systemctl", "enable", "--now", d.File}})
		case "cron":
			if done[d.File] {
				continue
			}
			done[d.File] = true
			before, err := m.Host.ReadFile(d.File)
			if err != nil {
				continue
			}
			after, n := schedule.RestoreLines(string(before), id)
			if n == 0 {
				continue
			}
			pl.Files = append(pl.Files, File{Path: d.File, Diff: []string{fmt.Sprintf("  %d line(s) turned back on", n)}})
			pl.ops = append(pl.ops, op{path: d.File, before: string(before), data: after})
		}
	}
	if len(pl.ops) > 0 {
		pl.Notes = append(pl.Notes, "Turns back on the snapshot schedules this plan turned off.")
	}
}

// Apply runs the reviewed plan. Managing mode is checked by the caller
// and again by the host.
func (m *Manager) Apply(ctx context.Context, q Request) (*Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	pl, err := m.Plan(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" {
		return nil, inputErr("apply needs the revision of the plan you reviewed")
	}
	if q.Revision != pl.Revision {
		return nil, ErrStale
	}
	res := &Result{Plan: *pl, OK: true, Log: []string{}}
	defer m.forget()
	defer m.all.Reset()
	for _, o := range pl.ops {
		if o.path != "" {
			if o.before != "" {
				if cur, err := m.Host.ReadFile(o.path); err != nil || string(cur) != o.before {
					res.OK, res.Error = false, o.path+" changed since the plan was made; nothing more was done"
					return res, nil
				}
			}
			if err := m.Host.WriteFile(o.path, []byte(o.data)); err != nil {
				res.OK, res.Error = false, "writing "+o.path+": "+err.Error()
				return res, nil
			}
			res.Log = append(res.Log, "~ "+o.path)
			continue
		}
		res.Log = append(res.Log, "$ "+strings.Join(o.cmd, " "))
		if _, err := m.Host.Run(ctx, o.cmd[0], o.cmd[1:]...); err != nil {
			res.OK, res.Error = false, err.Error()
			return res, nil
		}
	}
	if err := m.Store.UpdateBackups(func(b *config.Backups) (bool, error) {
		if !config.SamePlans(b.Snapshots, pl.read) {
			return false, config.ErrPlansChanged
		}
		b.Snapshots = pl.cfg.Snapshots
		return true, nil
	}); err != nil {
		res.OK, res.Error = false, "saving backups.toml: "+err.Error()
		return res, nil
	}
	res.Log = append(res.Log, "~ /etc/packrat/backups.toml")
	return res, nil
}

// shortList names up to three items, then counts the rest: a run's
// result stays one short line (#125); the log has every command.
func shortList(l []string) string {
	if len(l) <= 3 {
		return strings.Join(l, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(l[:3], ", "), len(l)-3)
}

// beforeOf is the plan called name as it is now (JSON; "" when there's
// none), for a review's revision (#258).
func beforeOf(plans []config.SnapshotPlan, name string) string {
	for _, p := range plans {
		if p.Name == name {
			b, _ := json.Marshal(p)
			return string(b)
		}
	}
	return ""
}
