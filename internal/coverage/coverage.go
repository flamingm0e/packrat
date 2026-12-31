// Package coverage is the 3-2-1 check (Phase 18 part 4): each share and
// stack, and each dataset in neither, with the copies Packrat's own plans and
// jobs make of it. It reads settings and the job history; it changes nothing
// but its own marks in backups.toml ("not needed", "offsite").
package coverage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/appdata"
	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/remotes"
	"packrat/internal/snapshots"
	"packrat/internal/storage"
	"packrat/internal/tz"
)

// ErrInput is a request that names something that isn't there.
var ErrInput = errors.New("invalid request")

// Late is how old a scheduled copy may be before it's overdue, as for the
// backup of the settings.
const Late = 48 * time.Hour

// Check is a repository's last check.
type Check struct {
	At    time.Time `json:"at"`
	State string    `json:"state"` // done, failed, canceled
}

// Copied is what the last good run of a plan or job copied.
type Copied struct {
	At time.Time
	// Known: the run recorded what it read and where it went (runs before
	// Phase 18 part 4 didn't).
	Known bool
	Reads []string
	Dest  string
	// Partial: some files couldn't be read.
	Partial bool
	// Newest: a second copy's plans, and when the newest backup it holds of
	// each was made (nil: runs that didn't note it). Lacks are the ones of
	// those that some files couldn't be read for.
	Newest map[string]time.Time
	Lacks  []string
}

// Copy is one line of an item: a copy, or why something isn't one.
type Copy struct {
	Label string `json:"label"` // Original, Copy, Offsite, Comes from, Part of it, Not yet, Not counted
	Text  string `json:"text"`
	Link  string `json:"link,omitempty"`
	// Last is its last good run.
	Last *time.Time `json:"last,omitempty"`
	Note string     `json:"note,omitempty"`
	Late bool       `json:"late,omitempty"`
	// Tested is the last test restore of the plan that went well (Phase 24).
	Tested *time.Time `json:"tested,omitempty"`
}

// Item is a share, a stack or a dataset.
type Item struct {
	ID    string `json:"id"` // share:photos
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Bytes *int64 `json:"bytes,omitempty"`
	// Partial: at least that many bytes.
	Partial bool `json:"partial,omitempty"`
	// State: bad (no copy off its pool), late (a copy is overdue), ok, skip
	// (not needed) or unknown (it can't be read now).
	State   string `json:"state"`
	Verdict string `json:"verdict"`
	Summary string `json:"summary"`
	// Total counts the original too; Offsite the copies away from here.
	Total   int      `json:"total"`
	Offsite int      `json:"offsite"`
	Copies  []Copy   `json:"copies"`
	Notes   []string `json:"notes"`
	// Folders are what a new plan would back up; Stack, the stack it'd pick.
	Folders []string `json:"folders"`

	late []string // the plans that are overdue
}

// View is the whole check.
type View struct {
	Items        []Item `json:"items"`
	Destinations []Dest `json:"destinations"`
	Title        string `json:"title"`
	Detail       string `json:"detail"`
	// Problems say what couldn't be read, so the list isn't complete.
	Problems []string `json:"problems"`

	down []string // managed pools that aren't running
}

// KV keeps what was covered before, between restarts.
type KV interface {
	Value(k string) (string, error)
	SetValue(k, v string) error
}

// Manager works the check out.
type Manager struct {
	Store     *config.Store
	Inventory func(ctx context.Context) (*inventory.Inventory, error)
	// Stacks lists the managed stacks with what a plan can take of them.
	Stacks  func(ctx context.Context, plan string, sizes bool) ([]appdata.Stack, error)
	Remotes func(ctx context.Context) ([]remotes.Remote, error)
	// Subvolumes lists the Btrfs subvolumes, as <pool>/<path>.
	Subvolumes func(ctx context.Context) []string
	// Mounts is /proc/self/mountinfo, and Disks the single disks' mount
	// points with their names.
	Mounts func() []appdata.Mount
	Disks  func(*inventory.Inventory) map[string]string
	// LastCopy is a plan's or job's last run that copied everything;
	// Failing, how many runs failed since then, and the last one's reason.
	LastCopy  func(pool, task string) (Copied, bool)
	Failing   func(pool, task string, since time.Time) (int, string)
	LastCheck func(repo string) *snapshots.Run
	// LastTest is when a restic plan's test restore last went well, and
	// whether its last one failed (nil: not known).
	LastTest func(plan string) (*time.Time, bool)
	Measure  func(ctx context.Context, dir string) (bytes int64, partial bool, err error)
	KV       KV
	Now      func() time.Time

	mu      sync.Mutex
	started time.Time
	checked time.Time
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// part is a folder (or a ZFS dataset or volume) of an item.
type part struct {
	path, dataset string // path "" for a ZFS volume
	inside        []string
	// subvol is the Btrfs subvolume that holds the folder, as <pool>/<path>,
	// and subvols the ones inside the folder.
	subvol  string
	subvols []string
	place   place
	id      string // a stack's part
}

// source is a plan or job that copies something.
type source struct {
	name, text, link string // text: "restic plan family"
	short            string // "restic", "rsync", "rclone", "Replication"
	pool, task       string // of its jobs
	of               string // a second copy: the pool of the backups it copies
	dest             Dest
	to               string // as recorded with a run
	// covers: the plan takes this part (whole), or only some of it.
	covers func(it *Item, p part) (whole bool, some string)
	// reads are the folders and datasets a run copies ("" stacks: known only
	// from a run).
	every    string
	enabled  bool
	from     bool // it brings the files here: the original is there
	mirrors  bool
	excludes []string
	leaves   map[string][]string // a stack's folders left out of the plan

	tested     *time.Time // a restic plan's last good test restore
	testFailed bool       // the last one failed

	last  Copied    // its last good run; At is how old what it copied is
	at    time.Time // when that run was
	keeps bool      // At goes by its age too: the plan it copies has a schedule
	ran   bool
	fails int // runs that failed since, and why the last one did
	why   string
}

// Ends is what a run of a plan or job reads, and where it goes, recorded with
// the run. pool is its jobs' ("restic-photos").
func Ends(b config.Backups, s config.Syncs, pool string) (reads []string, dest string) {
	for _, p := range b.Restic {
		if "restic-"+p.Name == pool {
			return p.Sources, repoDest(p.Repo)
		}
	}
	for _, c := range b.Copies {
		if r, ok := b.Repo(c.To); ok && "restic-copy."+c.Name == pool {
			return nil, repoDest(r.Repo) // what it read: its plans' (package jobs)
		}
	}
	for _, p := range b.Replication {
		if "repl-"+p.Name == pool {
			return replReads(p), replDest(p.Target)
		}
	}
	for _, j := range s.Rsync {
		if "rsync-"+j.Name == pool {
			return []string{path.Clean(j.Local)}, j.Direction + " " + rsyncDest(j.Remote)
		}
	}
	for _, j := range s.Rclone {
		if here, there, _ := rcloneEnds(j); "rsync-"+j.Name == pool && here != "" {
			return []string{here}, there
		}
	}
	return nil, ""
}

// repoDest is noted with every run and compared with later: what it is for a
// repository must never change, or every copy made before an update seems to
// have gone elsewhere (v1.14.5 did that). A new field is only added for the
// repositories that have it.
func repoDest(r config.Repo) string {
	s := strings.Join([]string{r.Kind, r.Path, r.Remote, r.Endpoint, r.Bucket, r.Prefix, r.URL}, "|")
	if r.Host != "" { // over SSH
		s += "|" + r.User + "|" + r.Host + "|" + strconv.Itoa(r.Port)
	}
	return s
}

// sameDest compares a run's noted destination with where its plan goes now.
// v1.14.5 noted an empty user and host, and port 0, for every repository.
// Up to v1.14.12 a run didn't note the port of its server: those still count
// for any port, as they did.
func sameDest(noted, now string) bool {
	noted = strings.TrimSuffix(noted, "|||0")
	if !portNoted.MatchString(noted) {
		now = portNoted.ReplaceAllString(now, "")
	}
	return noted == now
}

var portNoted = regexp.MustCompile(`\|port=[0-9]+$`)

// atPort ends a server's destination: another port may lead to another
// machine (#453).
func atPort(port, usual int) string { return "|port=" + strconv.Itoa(cmp.Or(port, usual)) }

func replDest(t config.ReplTarget) string {
	s := t.Kind + "|" + t.Host + t.System + "|" + t.Place()
	if t.Host != "" { // a linked system's port is its link's
		s += atPort(t.Port, 22)
	}
	return s
}

func rsyncDest(r config.Remote) string {
	return r.Host + "|" + r.Module + "|" + r.Path + "|" + strings.Join(r.Paths, "|") +
		atPort(r.Port, map[bool]int{true: 873, false: 22}[r.Kind == "daemon"])
}

func replReads(p config.ReplicationPlan) []string {
	if p.Btrfs() {
		out := []string{}
		for _, s := range p.Subvolumes {
			out = append(out, "btrfs:"+s)
		}
		return out
	}
	pre := "zfs:"
	if p.Recursive {
		pre = "zfs-r:"
	}
	out := []string{}
	for _, d := range p.Datasets {
		out = append(out, pre+d)
	}
	return out
}

// rcloneEnds are the folder here and the remote of a job ("" here: it goes
// from one remote to another). from: it only brings files here.
func rcloneEnds(j config.RcloneJob) (here, there string, from bool) {
	switch {
	case path.IsAbs(j.From) && !path.IsAbs(j.To):
		return path.Clean(j.From), j.To, false
	case path.IsAbs(j.To) && !path.IsAbs(j.From):
		return path.Clean(j.To), j.From, j.Mode != "bisync"
	}
	return "", "", false
}

// read: a run that copied these held all of the part.
func read(reads []string, p part) bool {
	all := func(ds string) bool {
		return ds != "" && slices.ContainsFunc(reads, func(r string) bool {
			if d, ok := strings.CutPrefix(r, "zfs-r:"); ok {
				return under(ds, d)
			}
			return r == "zfs:"+ds
		})
	}
	if p.path != "" && slices.ContainsFunc(reads, func(r string) bool { return strings.HasPrefix(r, "/") && under(p.path, r) }) {
		return true
	}
	sv := func(s string) bool { return slices.Contains(reads, "btrfs:"+s) }
	if p.subvol != "" && sv(p.subvol) && !slices.ContainsFunc(p.subvols, func(s string) bool { return !sv(s) }) {
		return true
	}
	return all(p.dataset) && !slices.ContainsFunc(p.inside, func(d string) bool { return !all(d) })
}

// folders says how much of a part the folders hold.
func folders(dirs []string, p part) (whole bool, some string) {
	if p.path == "" {
		return false, ""
	}
	if read(dirs, p) {
		return true, ""
	}
	for _, d := range dirs {
		if under(d, p.path) {
			some = join(some, d)
		}
	}
	return false, some
}

func join(a, b string) string {
	if a == "" {
		return b
	}
	return a + ", " + b
}

func (m *Manager) sources(ps places, b config.Backups, s config.Syncs, rs []remotes.Remote) []source {
	var out []source
	offsite := func(d Dest) Dest {
		if on, ok := b.Coverage.Offsite[d.ID]; ok {
			d.Offsite = on
		}
		d.Offsite = d.Offsite && !d.Here
		return d
	}
	jobEvery := map[string]string{}
	for _, j := range s.Rclone {
		jobEvery[j.Name] = j.Every
	}
	for _, p := range b.Replication {
		x := source{name: p.Name, text: "Replication plan " + p.Name, short: "Replication", link: "/backups?plan=" + url.QueryEscape(p.Name),
			pool: "repl-" + p.Name, task: "replication", to: replDest(p.Target), every: p.Every, enabled: p.Enabled}
		if p.Target.Kind == "ssh" {
			x.dest = Dest{ID: "host:" + p.Target.Host, Name: p.Target.Host}
			server(&x.dest, map[bool]string{false: "ZFS", true: "Btrfs"}[p.Btrfs()]+" replication over SSH", p.Target.Host)
		} else if p.Target.Kind == "linked" {
			x.dest = Dest{ID: "system:" + p.Target.System, Name: p.Target.System, What: "Linked system, ZFS replication"}
		} else if p.Btrfs() {
			at := ps.at(p.Target.Path)
			x.dest = Dest{ID: at.key, Name: at.name, What: "Btrfs pool, for replication", Here: true, at: at}
		} else {
			x.dest = ps.pool(p.Target.Dataset)
		}
		reads := replReads(p)
		x.covers = func(_ *Item, pt part) (bool, string) {
			if read(reads, pt) {
				return true, ""
			}
			some := ""
			for _, d := range append([]string{pt.dataset}, pt.inside...) {
				if d != "" && read(reads, part{dataset: d}) {
					some = join(some, d)
				}
			}
			for _, s := range append([]string{pt.subvol}, pt.subvols...) {
				if s != "" && slices.Contains(reads, "btrfs:"+s) {
					some = join(some, s)
				}
			}
			return false, some
		}
		out = append(out, x)
	}
	for _, p := range b.Restic {
		r, ok := b.Repo(p.Repository)
		if !ok {
			continue
		}
		x := source{name: p.Name, text: p.Repo.Tool() + " plan " + p.Name, short: p.Repo.Tool(), link: "/backups?plan=" + url.QueryEscape(p.Name),
			pool: "restic-" + p.Name, task: "restic", dest: ps.repo(rs, r), to: repoDest(p.Repo), every: p.Every, enabled: p.Enabled, excludes: p.Excludes, leaves: map[string][]string{}}
		if p.Every == "after" {
			x.every = jobEvery[p.After]
		}
		if m.LastCheck != nil {
			if c := m.LastCheck(r.Name); c != nil {
				x.dest.Check = &Check{At: c.Finished, State: c.State}
			}
		}
		for _, st := range p.Stacks {
			x.leaves[st.Name] = st.LeftOut
		}
		x.covers = func(it *Item, pt part) (bool, string) {
			whole, some := folders(p.Sources, pt)
			if whole || it.Kind != "stack" || pt.id == "" {
				return whole, some
			}
			left, ok := x.leaves[it.Name]
			return ok && !slices.Contains(left, pt.id), some
		}
		if m.LastTest != nil {
			x.tested, x.testFailed = m.LastTest(p.Name)
		}
		out = append(out, x)
		// the same snapshots in a second repository are a copy of their own
		for _, c := range b.Copies {
			to, ok := b.Repo(c.To)
			if !ok || !slices.Contains(b.CopiedPlans(c), p.Name) {
				continue
			}
			y := x
			y.name, y.text, y.link = c.Name, "restic copy "+c.Name+", of the plan "+p.Name, "/backups?repo="+url.QueryEscape(c.To)
			y.pool, y.task, y.dest, y.to = "restic-copy."+c.Name, "restic-copy", ps.repo(rs, to), repoDest(to.Repo)
			y.keeps = due(x.every) != ""
			y.enabled, y.tested, y.testFailed, y.of = c.Enabled && p.Enabled, nil, false, "restic-"+p.Name
			if c.Every != "after" {
				y.every = c.Every
			}
			if m.LastCheck != nil {
				if k := m.LastCheck(to.Name); k != nil {
					y.dest.Check = &Check{At: k.Finished, State: k.State}
				}
			}
			out = append(out, y)
		}
	}
	for _, j := range s.Rsync {
		x := source{name: j.Name, text: "Sync job " + j.Name, short: "rsync", link: "/sync?job=" + url.QueryEscape(j.Name), pool: "rsync-" + j.Name, task: "rsync",
			dest: Dest{ID: "host:" + j.Remote.Host, Name: j.Remote.Host}, to: j.Direction + " " + rsyncDest(j.Remote), every: j.Every, enabled: j.Enabled,
			from: j.Direction == "pull", mirrors: j.Direction == "push" && j.Delete, excludes: j.Excludes}
		server(&x.dest, map[string]string{"ssh": "rsync over SSH", "daemon": "rsync"}[j.Remote.Kind], j.Remote.Host)
		dir := []string{path.Clean(j.Local)}
		x.covers = func(_ *Item, pt part) (bool, string) { return folders(dir, pt) }
		out = append(out, x)
	}
	for _, j := range s.Rclone {
		here, there, from := rcloneEnds(j)
		if here == "" {
			continue
		}
		name, p, _ := strings.Cut(there, ":")
		x := source{name: j.Name, text: "Sync job " + j.Name, short: "rclone", link: "/sync?rclone=" + url.QueryEscape(j.Name), pool: "rsync-" + j.Name, task: "rsync",
			dest: Dest{ID: "remote:" + name, Name: name}, to: there, every: j.Every, enabled: j.Enabled, from: from, mirrors: !from && j.Mode != "copy", excludes: j.Excludes}
		ps.remote(&x.dest, rs, name, p)
		x.covers = func(_ *Item, pt part) (bool, string) { return folders([]string{here}, pt) }
		out = append(out, x)
	}
	for i := range out {
		x := &out[i]
		x.dest = offsite(x.dest)
		if m.LastCopy != nil {
			x.last, x.ran = m.LastCopy(x.pool, x.task)
			x.at = x.last.At
			if plan := strings.TrimPrefix(x.of, "restic-"); x.of != "" && x.ran {
				if x.last.Newest != nil {
					// as old as the newest backup it holds: one made here
					// since then isn't there yet (#430)
					var at time.Time
					if at, x.ran = x.last.Newest[plan]; at.Before(x.last.At) {
						x.last.At = at.In(x.last.At.Location())
					}
					x.last.Partial = slices.Contains(x.last.Lacks, plan)
				} else if of, ok := m.LastCopy(x.of, "restic"); ok && of.At.Before(x.last.At) {
					x.last.At, x.last.Partial = of.At, of.Partial
				}
			}
		}
		if m.Failing != nil {
			x.fails, x.why = m.Failing(x.pool, x.task, x.at)
		}
	}
	return out
}

// systemMount: a dataset that holds the operating system or Docker's own
// files (a stack's volumes are with the stack).
func systemMount(p string) bool {
	return p == "/" || slices.ContainsFunc([]string{"/boot", "/etc", "/opt", "/root", "/tmp", "/usr", "/var"}, func(s string) bool { return under(p, s) })
}

type entry struct {
	Item
	parts []part
}

func (m *Manager) items(ctx context.Context, ps places, b config.Backups, s config.Syncs, sizes bool) (out []entry, problems []string, err error) {
	at := func(dir, id string) part {
		sv, svs := ps.subvolume(dir)
		return part{path: dir, dataset: ps.dataset(dir), inside: ps.inside(dir), subvol: sv, subvols: svs, place: ps.at(dir), id: id}
	}
	sh, err := m.Store.Shares()
	if err != nil {
		return nil, nil, err
	}
	var held []string // folders of shares, stacks and local repositories
	for _, x := range sh.Shares {
		dir := path.Clean(x.Path)
		out = append(out, entry{Item{ID: "share:" + x.Name, Kind: "share", Name: x.Name, Folders: []string{dir}}, []part{at(dir, "")}})
		held = append(held, dir)
	}
	rec, err := m.Store.Stacks()
	if err != nil {
		return nil, nil, err
	}
	if len(rec.Stacks) > 0 && m.Stacks != nil {
		ss, err := m.Stacks(ctx, "", sizes)
		if err != nil {
			problems = append(problems, "The stacks can’t be read: "+err.Error())
		}
		for _, st := range ss {
			e := entry{Item: Item{ID: "stack:" + st.Name, Kind: "stack", Name: st.Name}}
			var sum int64
			known := false
			for _, p := range st.Parts {
				if !p.In && p.Plan == "" {
					continue
				}
				e.parts = append(e.parts, at(p.Path, p.ID))
				held = append(held, p.Path)
				if p.Bytes != nil {
					known, sum = true, sum+*p.Bytes
				}
				e.Partial = e.Partial || p.Partial || p.Bytes == nil
			}
			if known {
				e.Bytes = &sum
			}
			if st.Problem != "" {
				e.State, e.Notes = "unknown", []string{"It can’t be read now: " + st.Problem}
			}
			out = append(out, e)
		}
	}
	for _, r := range b.Repos {
		if r.Repo.Kind == "local" {
			held = append(held, path.Clean(r.Repo.Path))
		}
	}
	for _, p := range ps.inv.Pools {
		for _, d := range p.Datasets {
			locked := d.KeyStatus == "unavailable"
			dir := path.Clean(d.Mountpoint)
			switch {
			case d.Type == "volume":
				dir = ""
			case !strings.HasPrefix(d.Mountpoint, "/") || systemMount(dir) || (!d.Mounted && !locked):
				continue
			case slices.ContainsFunc(held, func(h string) bool { return under(dir, h) || ps.dataset(h) == d.Name }):
				continue // in a share or stack, or holding one
			}
			// what replication brings here is a copy already
			if slices.ContainsFunc(b.Replication, func(r config.ReplicationPlan) bool {
				return r.Target.Kind == "local" && under(d.Name, r.Target.Dataset)
			}) {
				continue
			}
			// an empty dataset that only holds others is no data
			if d.Refer < 1<<20 && slices.ContainsFunc(p.Datasets, func(x storage.Dataset) bool { return x.Name != d.Name && under(x.Name, d.Name) }) {
				continue
			}
			n := d.Refer
			e := entry{Item{ID: "dataset:" + d.Name, Kind: "dataset", Name: d.Name, Bytes: &n}, []part{{path: dir, dataset: d.Name, place: place{key: "pool:" + p.ID, name: p.Name}}}}
			if d.Type == "volume" {
				e.ID, e.Kind = "volume:"+d.Name, "volume"
			} else {
				e.Folders = []string{dir}
			}
			out = append(out, e)
		}
	}
	return out, problems, nil
}

// places reads where everything is.
func (m *Manager) places(ctx context.Context) (places, []string, error) {
	inv, err := m.Inventory(ctx)
	if err != nil {
		return places{}, nil, err
	}
	ps := places{inv: inv}
	if ps.pools, err = m.Store.Pools(); err != nil {
		return places{}, nil, err
	}
	if m.Mounts != nil {
		ps.mounts = m.Mounts()
	}
	if m.Disks != nil {
		ps.disks = m.Disks(inv)
	}
	var problems []string
	if len(inv.Unread) > 0 {
		problems = append(problems, "Some pools can’t be read now: "+strings.Join(inv.Unread, ", "))
	}
	return ps, problems, nil
}

// Read is the check as it is now. sizes: measured too, which can take a few
// seconds.
func (m *Manager) Read(ctx context.Context, sizes bool) (*View, error) {
	ps, problems, err := m.places(ctx)
	if err != nil {
		return nil, err
	}
	b, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	s, err := m.Store.Syncs()
	if err != nil {
		return nil, err
	}
	var rs []remotes.Remote
	if m.Remotes != nil {
		if rs, err = m.Remotes(ctx); err != nil {
			problems = append(problems, "The rclone remotes can’t be read: "+err.Error())
		}
	}
	if m.Subvolumes != nil && slices.ContainsFunc(b.Replication, config.ReplicationPlan.Btrfs) {
		ps.subvols = m.Subvolumes(ctx)
	}
	srcs := m.sources(ps, b, s, rs)
	es, more, err := m.items(ctx, ps, b, s, sizes)
	if err != nil {
		return nil, err
	}
	v := &View{Items: []Item{}, Destinations: []Dest{}, Problems: append(problems, more...)}
	if v.Problems == nil {
		v.Problems = []string{}
	}
	for i := range es {
		e := &es[i]
		m.judge(e, srcs, b)
		if slices.Contains(b.Coverage.NotNeeded, e.ID) {
			e.State, e.Verdict, e.Summary, e.Notes, e.late = "skip", "Not needed", "You marked it as not needed", nil, nil
		}
		if e.Bytes == nil && len(e.parts) == 1 {
			m.size(ctx, ps, e, sizes)
		}
		e.Copies, e.Notes, e.Folders = list(e.Copies), list(e.Notes), list(e.Folders)
		v.Items = append(v.Items, e.Item)
	}
	rank := map[string]int{"bad": 0, "late": 1, "unknown": 2, "ok": 3, "skip": 5}
	slices.SortStableFunc(v.Items, func(a, b Item) int {
		r := func(i Item) int {
			if i.State == "ok" && i.Offsite > 0 {
				return 4
			}
			return rank[i.State]
		}
		return cmp.Or(cmp.Compare(r(a), r(b)), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	for _, x := range srcs {
		if !slices.ContainsFunc(v.Destinations, func(d Dest) bool { return d.ID == x.dest.ID }) {
			v.Destinations = append(v.Destinations, x.dest)
		}
	}
	// a repository and a remote can have one name
	kinds := map[string]string{"repo": "Backup repository", "remote": "rclone remote", "host": "Server", "pool": "Pool"}
	for i := range v.Destinations {
		d := &v.Destinations[i]
		if slices.ContainsFunc(v.Destinations, func(o Dest) bool { return o.Name == d.Name && o.ID != d.ID }) {
			kind, _, _ := strings.Cut(d.ID, ":")
			d.What = kinds[kind] + " · " + d.What
		}
	}
	slices.SortStableFunc(v.Destinations, func(a, b Dest) int {
		w := func(d Dest) int {
			if d.Here {
				return 1
			}
			return 0
		}
		return cmp.Or(cmp.Compare(w(a), w(b)), cmp.Compare(a.Name, b.Name))
	})
	for _, r := range ps.pools {
		if !slices.ContainsFunc(ps.inv.Pools, func(p inventory.Pool) bool { return up(p) && r.Is(p.ID, p.Engine, p.UUID) }) {
			v.down = append(v.down, r.Name)
		}
	}
	v.summarize()
	return v, nil
}

func list[T any](a []T) []T {
	if a == nil {
		return []T{}
	}
	return a
}

func (m *Manager) size(ctx context.Context, ps places, e *entry, measure bool) {
	p := e.parts[0]
	for _, pl := range ps.inv.Pools {
		if pl.Imported && path.Clean(pl.Mountpoint) == p.path && len(pl.Datasets) == 0 {
			n := pl.UsedBytes
			e.Bytes = &n
			return
		}
		for _, d := range pl.Datasets {
			if mounted(d) && path.Clean(d.Mountpoint) == p.path && len(p.inside) == 0 {
				n := d.Refer
				e.Bytes = &n
				return
			}
		}
	}
	if !measure || m.Measure == nil || p.place.gone {
		return
	}
	if n, partial, err := m.Measure(ctx, p.path); err == nil && (!partial || n > 0) {
		e.Bytes, e.Partial = &n, partial
	}
}

func (v *View) summarize() {
	var look []string
	none := 0
	for _, i := range v.Items {
		switch {
		case i.State == "bad" || i.State == "late":
			look = append(look, i.Name+": "+strings.ToLower(i.Verdict[:1])+i.Verdict[1:])
		}
		if i.State != "skip" && i.Offsite == 0 {
			none++
		}
	}
	switch {
	case len(v.Items) == 0:
		v.Title, v.Detail = "Nothing to cover yet", "Shares, stacks and datasets are listed here with their copies"
	case len(look) > 0:
		v.Title, v.Detail = fmt.Sprintf("%d of %d need a look", len(look), len(v.Items)), strings.Join(look, " · ")
		if len(look) > 4 {
			v.Detail = strings.Join(look[:4], " · ") + fmt.Sprintf(" · and %d more", len(look)-4)
		}
	default:
		v.Title, v.Detail = "Everything you count has a copy off its pool", fmt.Sprintf("%d without an offsite copy", none)
		if none == 0 {
			v.Detail = "And one offsite"
		}
	}
}
