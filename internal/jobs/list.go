package jobs

// The Jobs page (owner 2026-12-06, Jobs.dc.html): every job Packrat runs,
// grouped by where it comes from, with the next 24 hours of every schedule.

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// Groups in display order, with their labels.
var Groups = [][2]string{{"storage", "Storage"}, {"backups", "Backups"}, {"sync", "Sync"}, {"disks", "Disks"}, {"files", "Files"}, {"system", "System"}}

// systemTasks are the tasks of the system group (an update is one by its kind).
var systemTasks = []string{"install-tools", "install-tailscale", "remove-tailscale", "install-zerotier", "remove-zerotier",
	"install-netbird", "remove-netbird", "install-newt", "install-beszel", "install-wireguard", "install-caddy", "install-signin"}

// ShareAccess is the task of a job that gives a share's access to what is
// inside it, or takes that back.
const ShareAccess = "share-access"

// Group is where a job comes from: storage (pool maintenance, SMART),
// backups (snapshot plans, restic, replication), sync (sync jobs), disks (add, replace,
// remove), files (copies from Files, moved stacks), system (updates, storage tools).
// groupSQL says the same in SQL: change them together.
func Group(j *Job) string {
	switch {
	case j.Kind == "snapshot" || j.Kind == "replication" || strings.HasPrefix(j.Pool, "restic-"):
		return "backups"
	case j.Kind == "rsync":
		return "sync"
	case j.Kind == "update" || j.Kind == "recovery" || slices.Contains(systemTasks, j.Task):
		return "system"
	case j.Task == "copy-files" || j.Task == ShareAccess || slices.Contains(StackTasks, j.Task):
		return "files"
	case j.Kind == "disk":
		return "disks"
	}
	return "storage"
}

// groupSQL is Group over a row of the jobs table, so the history of one
// group is found without decoding every other job (the whole history is
// searched, #123). A test holds it to Group. The jobs_group index is on
// this expression: OpenStore rebuilds it when the expression changes.
var groupSQL = `CASE
 WHEN json_extract(data,'$.kind') IN ('snapshot','replication') OR substr(json_extract(data,'$.pool'),1,7)='restic-' THEN 'backups'
 WHEN json_extract(data,'$.kind')='rsync' THEN 'sync'
 WHEN json_extract(data,'$.kind') IN ('update','recovery') OR json_extract(data,'$.task') IN ('` + strings.Join(systemTasks, "','") + `') THEN 'system'
 WHEN json_extract(data,'$.task')IN ('copy-files','share-access','` + strings.Join(StackTasks, "','") + `') THEN 'files'
 WHEN json_extract(data,'$.kind')='disk' THEN 'disks'
 ELSE 'storage' END`

// From is where a job's settings live: a label and a link in the web UI.
func From(j *Job) (string, string) {
	switch Group(j) {
	case "backups":
		return "Backups", "/backups"
	case "sync":
		return "Sync jobs", "/sync"
	case "system":
		if j.Task == "install-tailscale" || j.Task == "remove-tailscale" || j.Task == "install-zerotier" || j.Task == "remove-zerotier" || j.Task == "install-netbird" || j.Task == "remove-netbird" || j.Task == "install-wireguard" {
			return "Network › Remote access", "/network"
		}
		if j.Task == "install-caddy" || j.Task == "install-signin" {
			return "Network › Reverse proxy", "/network"
		}
		if j.Task == "install-newt" {
			return "Network › Services › Pangolin", "/network?show=pg"
		}
		if j.Task == "install-beszel" {
			return "System › Beszel agent", "/system?show=beszel"
		}
		if j.Task == "install-tools" {
			return "System › Storage tools", "/system"
		}
		return "System › Updates", "/system"
	case "files":
		if slices.Contains(StackTasks, j.Task) {
			return "Docker", "/docker"
		}
		if j.Task == ShareAccess {
			return "Shares", "/shares"
		}
		return "Files", "/files"
	case "disks":
		return "Storage › " + j.PoolName, "/storage"
	}
	return "Storage › Maintenance", "/storage/maintenance"
}

// Listed is a job as the Jobs page shows it.
type Listed struct {
	smartDevice string // retained internally when brief strips Params
	*Job
	Group    string `json:"group"`
	FromText string `json:"from"`
	FromHref string `json:"from_href"`
	// Attention: it failed or warned in the last 7 days, and nobody
	// dismissed it and no later run of the same task finished ok (owner,
	// 2026-12-11). Cleared: when that later run finished, if one did.
	Attention bool       `json:"attention"`
	Cleared   *time.Time `json:"cleared,omitempty"`
}

// AttentionDays is how far back Needs attention looks.
const AttentionDays = 7

func listed(j *Job) Listed {
	t, h := From(j)
	return Listed{Job: brief(j), smartDevice: j.Params["dev"], Group: Group(j), FromText: t, FromHref: h}
}

// problem: a finished job that failed or warned.
func problem(j *Job) bool {
	return !j.Active() && (j.Outcome == "error" || j.Outcome == "warn")
}

// lastOKs remembers, for one request, when each task last finished ok: a
// page of failed runs of one task asks once, not once per row.
type lastOKs map[string]*time.Time

// attention fills a listed job's Attention and Cleared.
func (r *Runner) attention(l *Listed, memo lastOKs) {
	j := l.Job
	if !problem(j) || j.Finished == nil {
		return
	}
	key := j.Kind + "\x00" + l.smartDevice + "\x00" + j.Pool + "\x00" + j.Task
	ok, asked := memo[key]
	if !asked {
		var at time.Time
		var found bool
		if j.Kind == "smart" {
			at, found = r.Store.lastSMARTSuccess(l.smartDevice, j.Task)
		} else {
			at, found = r.Store.LastOK(j.Pool, j.Task)
		}
		if found {
			ok = &at
		}
		memo[key] = ok
	}
	if ok != nil && j.Pool+j.Task != "" && ok.After(*j.Finished) {
		at := *ok
		l.Cleared = &at
	}
	l.Attention = l.Cleared == nil && j.Dismissed == nil && r.now().Sub(*j.Finished) < AttentionDays*24*time.Hour
}

// Dismiss takes a job off Needs attention; it stays in the history.
func (r *Runner) Dismiss(id int64, user string) (*Job, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, err := r.Store.Get(id)
	if err != nil {
		return nil, err
	}
	if !problem(j) {
		return nil, inputErr("job %d didn't fail or warn, so there is nothing to dismiss", id)
	}
	if j.Dismissed == nil {
		j.Dismissed = &Dismissal{By: user, At: r.now().UTC()}
		if err := r.Store.Save(j); err != nil {
			return nil, err
		}
	}
	return j, nil
}

// DismissAll dismisses every job that needs attention, and says how many.
func (r *Runner) DismissAll(user string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	since := r.now().Add(-AttentionDays * 24 * time.Hour)
	js, err := r.Store.query(`SELECT id,data FROM jobs WHERE state NOT IN ('waiting','running') AND finished >= ? AND json_extract(data,'$.outcome') IN ('error','warn') AND json_extract(data,'$.dismissed') IS NULL`, since.Unix())
	if err != nil {
		return 0, err
	}
	n := 0
	memo := lastOKs{}
	for _, j := range js {
		l := listed(j)
		r.attention(&l, memo)
		if !l.Attention {
			continue
		}
		j.Dismissed = &Dismissal{By: user, At: r.now().UTC()}
		if err := r.Store.Save(j); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// Coming is one scheduled run in the next 24 hours.
type Coming struct {
	At       time.Time `json:"at"`
	Title    string    `json:"title"`
	Group    string    `json:"group"`
	FromText string    `json:"from"`
	FromHref string    `json:"from_href"`
}

// JobsView is GET /api/v1/jobs.
type JobsView struct {
	Groups   [][2]string    `json:"groups"`
	TimeZone string         `json:"time_zone"`
	Managing bool           `json:"managing"`
	Counts   map[string]int `json:"counts"` // running and waiting, by group
	Now      []Listed       `json:"now"`
	Next     []Coming       `json:"next"`
	History  []Listed       `json:"history"`
}

// Counts is how many jobs run or wait, by group (the nav's badge).
func (r *Runner) Counts() (map[string]int, error) {
	active, err := r.Store.Active()
	if err != nil {
		return nil, err
	}
	c := map[string]int{}
	for _, j := range active {
		c[Group(j)]++
		c["all"]++
	}
	return c, nil
}

// NoHistory is List's limit for what runs and comes up only.
const NoHistory = -1

// List builds the Jobs page: group "" is every group; q finds jobs by
// title or pool; history holds at most limit jobs (NoHistory: none, and
// what's finished isn't read).
func (r *Runner) List(ctx context.Context, group, q string, limit int) (*JobsView, error) {
	if limit != NoHistory && (limit <= 0 || limit > 1000) {
		limit = 200
	}
	v := &JobsView{Groups: Groups, TimeZone: TimeZone(), Managing: r.Managing != nil && r.Managing(), Counts: map[string]int{}, Now: []Listed{}, Next: []Coming{}, History: []Listed{}}
	match := func(j *Job) bool {
		if group != "" && Group(j) != group {
			return false
		}
		if q == "" {
			return true
		}
		q := strings.ToLower(q)
		return strings.Contains(strings.ToLower(j.Title), q) || strings.Contains(strings.ToLower(j.PoolName), q)
	}
	active, err := r.Store.Active()
	if err != nil {
		return nil, err
	}
	for _, j := range active {
		v.Counts[Group(j)]++
		if match(j) {
			v.Now = append(v.Now, listed(j))
		}
	}
	// the whole history is searched, not only the newest rows (#123)
	var hist []*Job
	if limit != NoHistory {
		if hist, err = r.Store.Search(q, group, func(j *Job) bool { return group == "" || Group(j) == group }, limit); err != nil {
			return nil, err
		}
	}
	memo := lastOKs{}
	for _, j := range hist {
		l := listed(j)
		r.attention(&l, memo)
		v.History = append(v.History, l)
	}
	// never null in JSON: a system with nothing scheduled sends [] (the
	// page read null's length and failed)
	if v.Next = r.coming(ctx, 24*time.Hour); v.Next == nil {
		v.Next = []Coming{}
	}
	if group != "" {
		var keep []Coming
		for _, c := range v.Next {
			if c.Group == group {
				keep = append(keep, c)
			}
		}
		v.Next = append([]Coming{}, keep...)
	}
	return v, nil
}

// coming lists every schedule's runs in the next span: pool maintenance
// and SMART tests (as the Maintenance page counts them), snapshot plans,
// restic plans with their second copies and test restores, sync jobs and
// the update window.
func (r *Runner) coming(ctx context.Context, span time.Duration) []Coming {
	now := r.now()
	end := now.Add(span)
	var out []Coming
	if ov, err := r.Overview(ctx); err == nil {
		for _, u := range ov.Next {
			if u.At.Before(end) {
				out = append(out, Coming{At: u.At, Title: u.Title, Group: "storage", FromText: "Storage › Maintenance", FromHref: "/storage/maintenance"})
			}
		}
	}
	// slot-based schedules: Due names each plan's latest run in a window, so
	// ask again for the time before the latest one until none is left. That
	// reads the settings once per run, not once per 15 minutes (#500).
	type src struct {
		due   func(from, to time.Time) ([]SnapshotSlot, error)
		title func(plan string, at time.Time) string
		group string
		from  [2]string
	}
	var srcs []src
	if r.Snapshots != nil {
		srcs = append(srcs, src{r.Snapshots.Due, func(p string, at time.Time) string {
			t, _, _, err := r.Snapshots.Commands(p, at)
			if err != nil {
				return "Snapshots · " + p
			}
			return t
		}, "backups", [2]string{"Backups", "/backups"}})
	}
	if r.Restic != nil {
		srcs = append(srcs, src{r.Restic.Due, func(p string, _ time.Time) string {
			t, _, err := r.Restic.Prepare(p, false)
			if err != nil {
				return "Backup · " + p
			}
			return t
		}, "backups", [2]string{"Backups", "/backups"}})
		srcs = append(srcs, src{r.Restic.DueChecks, func(p string, _ time.Time) string { return "Check repository · " + p }, "backups", [2]string{"Backups", "/backups"}})
		srcs = append(srcs, src{r.Restic.DueCopies, func(p string, _ time.Time) string {
			t, _, err := r.Restic.PrepareCopy(p)
			if err != nil {
				return "Copy · " + p
			}
			return t
		}, "backups", [2]string{"Backups", "/backups"}})
		srcs = append(srcs, src{r.Restic.DueTests, func(p string, _ time.Time) string { return "Test restore · " + p }, "backups", [2]string{"Backups", "/backups"}})
	}
	if r.Replication != nil {
		srcs = append(srcs, src{r.Replication.Due, func(p string, _ time.Time) string {
			t, _, err := r.Replication.Prepare(p)
			if err != nil {
				return "Replicate · " + p
			}
			return t
		}, "backups", [2]string{"Backups", "/backups"}})
	}
	if r.Syncs != nil {
		// Title, not Prepare: Prepare looks for a job's versions on its
		// disks, and listing what's next must not wait for a disk to wake
		srcs = append(srcs, src{r.Syncs.Due, func(p string, _ time.Time) string { return r.Syncs.Title(p) }, "sync", [2]string{"Sync jobs", "/sync"}})
	}
	for _, s := range srcs {
		seen, titles := map[string]bool{}, map[string]string{}
		for to := end; ; {
			slots, err := s.due(now, to)
			if err != nil || len(slots) == 0 {
				break
			}
			last := now
			for _, sl := range slots {
				if sl.At.After(last) {
					last = sl.At
				}
				k := sl.Plan + sl.At.String()
				if seen[k] {
					continue
				}
				seen[k] = true
				if _, ok := titles[sl.Plan]; !ok {
					titles[sl.Plan] = s.title(sl.Plan, sl.At)
				}
				out = append(out, Coming{At: sl.At, Title: titles[sl.Plan], Group: s.group, FromText: s.from[0], FromHref: s.from[1]})
			}
			if !last.After(now) {
				break
			}
			to = last.Add(-time.Nanosecond)
		}
	}
	if r.Updates != nil {
		for _, at := range r.Updates.WindowDue(now, end) {
			out = append(out, Coming{At: at, Title: "Maintenance window: security updates, and a restart if one waits", Group: "system", FromText: "System › Updates", FromHref: "/system"})
		}
	}
	if r.StackWindows != nil {
		at, names := r.StackWindows(now, end)
		for _, t := range at {
			out = append(out, Coming{At: t, Title: "Maintenance window: newer images for " + strings.Join(names, ", "), Group: "system", FromText: "Docker", FromHref: "/docker"})
		}
	}
	sort.SliceStable(out, func(i, k int) bool { return out[i].At.Before(out[k].At) })
	out = foldRepeats(out)
	if len(out) > 60 {
		out = out[:60]
	}
	return out
}

// foldRepeats shows a run that repeats at a steady pace (an hourly
// snapshot plan) once: "…, then every hour".
func foldRepeats(in []Coming) []Coming {
	byTitle := map[string][]int{}
	for i, c := range in {
		byTitle[c.Title] = append(byTitle[c.Title], i)
	}
	drop := map[int]bool{}
	every := map[int]string{}
	for _, idx := range byTitle {
		if len(idx) < 3 {
			continue
		}
		step := in[idx[1]].At.Sub(in[idx[0]].At)
		steady := step > 0
		for k := 2; k < len(idx) && steady; k++ {
			steady = in[idx[k]].At.Sub(in[idx[k-1]].At) == step
		}
		if !steady {
			continue
		}
		switch {
		case step == time.Hour:
			every[idx[0]] = "every hour"
		case step < time.Hour:
			every[idx[0]] = fmt.Sprintf("every %d min", int(step.Minutes()))
		default:
			every[idx[0]] = fmt.Sprintf("every %d hours", int(step.Hours()))
		}
		for _, k := range idx[1:] {
			drop[k] = true
		}
	}
	var out []Coming
	for i, c := range in {
		if drop[i] {
			continue
		}
		if e := every[i]; e != "" {
			c.Title += ", then " + e
		}
		out = append(out, c)
	}
	return out
}
