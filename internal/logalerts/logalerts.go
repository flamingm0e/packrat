package logalerts

import (
	"context"
	"encoding/json"
	"log/slog"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"packrat/internal/inventory"
	"packrat/internal/notify"
	"packrat/internal/sys"
	"packrat/internal/syslogs"
	"packrat/internal/tz"
)

const (
	quiet      = 24 * time.Hour   // an alert from log lines ends after this long without a new one
	often      = time.Hour        // resets and failures are counted over this long
	tooOften   = 3                // this many in it: it keeps happening
	settled    = 10 * time.Minute // a service that kept failing runs again after this long without a failure
	batch      = 5000             // lines read at a time
	batches    = 10               // of them in one check: the next one reads on
	firstLines = 2                // of an alert's lines, the first ones kept
	lastLines  = 3                // and the latest
	stateKey   = "logalerts"
)

// Logs reads the log (syslogs.Manager).
type Logs interface {
	After(ctx context.Context, id string, at time.Time, n int) ([]syslogs.Line, error)
	Newest(ctx context.Context) (syslogs.Line, bool, error)
	Read(ctx context.Context, f syslogs.Filter) (*syslogs.Page, error)
}

// Watcher is the notifier's notify.LogWatcher.
type Watcher struct {
	Logs Logs
	Host sys.Runner
	KV   inventory.KV
	// Bays is each disk's place in the enclosure, by its stable name;
	// Container a Docker container's name by its ID ("" when it's gone);
	// PoolMuted whether a pool's alerts were turned off. Each may be nil.
	Bays      func() map[string]string
	Container func(ctx context.Context, id string) string
	PoolMuted func(p inventory.Pool) bool
	Now       func() time.Time

	mu    sync.Mutex
	st    *state
	saved string
}

// state is kept across restarts of packratd, all of it at once: how far
// the log was read, and what was found.
type state struct {
	Cursor string    `json:"cursor"`
	Time   time.Time `json:"time"` // that line's; without one, when the log was found empty
	// Boot is the start of the system Disks is from. The kernel names a
	// disk only as sdX, which another start may give to another disk.
	Boot  string               `json:"boot"`
	Disks map[string]disk      `json:"disks"`
	Items map[string]*item     `json:"items"` // by the alert's key
	Fails map[string]*failures `json:"fails"` // by service
}

// disk is what a disk's kernel name meant.
type disk struct {
	Key    string `json:"key"` // notify.DiskKey
	Size   int64  `json:"size"`
	Bay    string `json:"bay,omitempty"`
	Pool   string `json:"pool,omitempty"`
	PoolID string `json:"pool_id,omitempty"`
	Role   string `json:"role,omitempty"`
	Link   string `json:"link,omitempty"` // ata3
	SCSI   string `json:"scsi,omitempty"` // 0:0:3:0
	// now, not kept: it's there, and its pool hasn't given up on it
	well bool
}

type item struct {
	Event   string         `json:"event"`
	Name    string         `json:"name"` // the disk, filesystem, program or service
	Kinds   []string       `json:"kinds"`
	First   time.Time      `json:"first"`
	Latest  time.Time      `json:"latest"`
	Seen    time.Time      `json:"seen"` // when the latest was read
	Count   int            `json:"count"`
	Lines   []syslogs.Line `json:"lines"`
	Dropped int            `json:"dropped,omitempty"` // lines between the first and the latest ones kept
	Disk    string         `json:"disk,omitempty"`    // the disk's kernel name
	Dev     string         `json:"dev,omitempty"`     // the device's, in this start of the system
	Boot    string         `json:"boot,omitempty"`
	On      []part         `json:"on,omitempty"`    // a filesystem's disks
	Names   []string       `json:"disks,omitempty"` // of them, as v1.14.2 kept them
	DiskKey string         `json:"disk_key,omitempty"`
	PoolID  string         `json:"pool_id,omitempty"`
	Facts   []notify.Fact  `json:"facts,omitempty"`
	Unit    string         `json:"unit,omitempty"`
	In      string         `json:"in,omitempty"` // the container or service a program was in
	Detail  string         `json:"detail,omitempty"`
	PID     int            `json:"pid,omitempty"`
	// Resets: when a link or controller was reset, the last hour. Until
	// there are enough of them the item waits, and raises nothing.
	Resets []time.Time `json:"resets,omitempty"`
	Waits  bool        `json:"waits,omitempty"`
	// Held: found by this check, about a pool's disk. It's raised by the
	// next one, unless the pool or the disk has an alert of its own by then.
	Held bool `json:"held,omitempty"`
}

// part is a disk a filesystem is on. Another disk can get its kernel name,
// after a restart or in its place, so the name alone doesn't tell.
type part struct {
	Name string `json:"name"`
	Key  string `json:"key,omitempty"` // notify.DiskKey, once it's known
	Boot string `json:"boot,omitempty"`
}

func (p part) same(o part) bool {
	if p.Key != "" && o.Key != "" {
		return p.Key == o.Key
	}
	return p.Name == o.Name && p.Boot == o.Boot
}

// on: the filesystem is on this disk.
func (it *item) on(p part) bool { return p.Name != "" && slices.ContainsFunc(it.On, p.same) }

// put adds a disk the filesystem is on, or what's known of it now.
func (it *item) put(p part) {
	i := slices.IndexFunc(it.On, p.same)
	if i < 0 {
		it.On = append(it.On, p)
		return
	}
	if p.Key == "" {
		p.Key = it.On[i].Key
	}
	it.On[i] = p
}

type failures struct {
	Times []time.Time `json:"times"` // the last hour's
	Total int         `json:"total"`
	Read  int         `json:"read"` // Total when its lines were read
	// Keeps: it failed too often. It does until it ran long enough without
	// failing, also when the first failures are over an hour ago by then.
	Keeps bool `json:"keeps,omitempty"`
}

func (w *Watcher) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return tz.Now()
}

func (w *Watcher) load() error {
	if w.st != nil {
		return nil
	}
	v, err := w.KV.Value(stateKey)
	if err != nil {
		return err
	}
	st := &state{}
	if v != "" {
		if err := json.Unmarshal([]byte(v), st); err != nil {
			slog.Warn("log alerts: what was kept can't be read, starting again from now", "err", err)
			st = &state{}
		}
	}
	if st.Items == nil {
		st.Items = map[string]*item{}
	}
	for _, it := range st.Items {
		for _, n := range it.Names {
			p := part{Name: n, Boot: it.Boot}
			if n == parent(it.Dev) {
				p.Key = it.DiskKey
			}
			it.put(p)
		}
		it.Names = nil
	}
	if st.Fails == nil {
		st.Fails = map[string]*failures{}
	}
	w.st, w.saved = st, v
	return nil
}

func (w *Watcher) save() error {
	b, err := json.Marshal(w.st)
	if err != nil || string(b) == w.saved {
		return err
	}
	if err := w.KV.SetValue(stateKey, string(b)); err != nil {
		return err
	}
	w.saved = string(b)
	return nil
}

// Check reads what's new in the log and returns what's wrong, by the
// alert's key. covered: another alert with this key is open, or about to
// be. An error means that what's open can't be judged now.
func (w *Watcher) Check(ctx context.Context, inv *inventory.Inventory, covered func(key string) bool) (notify.LogFindings, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := notify.LogFindings{Conditions: map[string]notify.Condition{}, Folded: map[string]bool{}}
	if err := w.load(); err != nil {
		return out, err
	}
	now := w.now()
	all, err := w.readOn(ctx, inv, covered, now)
	if err != nil {
		// what's found so far stands, and the next check reads on
		slog.Warn("log alerts: reading the log", "err", err)
	}
	w.fold(out.Folded)
	// nothing ends while there may be lines about it that weren't read
	if all {
		for k, it := range w.st.Items {
			if it.Event != Service && (now.Sub(it.Seen) >= quiet || it.Waits && now.Sub(it.Seen) >= often) {
				delete(w.st.Items, k)
			}
		}
		w.services(ctx, now)
	}
	if err := w.save(); err != nil {
		return out, err
	}
	for k, it := range w.st.Items {
		if !it.Waits && !it.Held {
			out.Conditions[k] = it.condition()
		}
	}
	return out, nil
}

// Forget ends the alert with this key, as someone dismissed it: a new line
// opens a new one. false: it ends by itself (a service that runs again).
func (w *Watcher) Forget(key string) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.load(); err != nil {
		return false, err
	}
	it := w.st.Items[key]
	if it == nil || it.Event == Service {
		return false, nil
	}
	delete(w.st.Items, key)
	if err := w.save(); err != nil {
		w.st.Items[key] = it
		return false, err
	}
	return true, nil
}

// readOn reads the lines since the last check; all: up to the newest one.
func (w *Watcher) readOn(ctx context.Context, inv *inventory.Inventory, covered func(string) bool, now time.Time) (all bool, err error) {
	boot := syslogs.CurrentBoot(w.Host)
	before, known := w.st.Boot, w.st.Disks
	disks := w.disks(inv)
	if before == boot {
		// a disk that's gone keeps its name, unless it's back under another
		there := map[string]bool{}
		for _, d := range disks {
			there[d.Key] = true
		}
		for name, d := range known {
			if _, ok := disks[name]; !ok && !there[d.Key] {
				disks[name] = d
			}
		}
	}
	w.st.Boot, w.st.Disks = boot, disks

	// what the last check held is raised now, unless it's covered
	for k, it := range w.st.Items {
		if it.Held {
			if it.Held = false; w.covered(it, disks, covered) {
				delete(w.st.Items, k)
			}
		}
	}
	if w.st.Cursor == "" && w.st.Time.IsZero() {
		// lines from before the alerts were there raise nothing
		l, ok, err := w.Logs.Newest(ctx)
		if err != nil {
			return false, err
		}
		if w.st.Time = now; ok { // an empty log: all that comes from now on
			w.st.Cursor, w.st.Time = l.ID, l.Time
		}
		return true, nil
	}
	f := finder{w: w, ctx: ctx, inv: inv, covered: covered, now: now}
	for range batches {
		lines, err := w.Logs.After(ctx, w.st.Cursor, w.st.Time, batch)
		if err != nil {
			return false, err
		}
		for _, l := range lines {
			f.disks = disks
			if boot != "" && l.Boot() != boot {
				if f.disks = nil; l.Boot() == before {
					f.disks = known
				}
			}
			if h, ok := match(l); ok {
				f.add(l, h)
			}
			w.st.Cursor, w.st.Time = l.ID, l.Time
		}
		if len(lines) < batch {
			return true, nil
		}
	}
	return false, nil
}

var ataPath = regexp.MustCompile(`/(ata\d+)/`)

// disks is what each disk's kernel name means now.
func (w *Watcher) disks(inv *inventory.Inventory) map[string]disk {
	out := map[string]disk{}
	bays := map[string]string{}
	if w.Bays != nil {
		bays = w.Bays()
	}
	for _, d := range inv.Disks {
		v := disk{Key: notify.DiskKey(d), Size: d.SizeBytes, well: true}
		if d.ByID != "" {
			v.Bay = bays[d.ByID]
		}
		if d.Usage != nil {
			v.Pool, v.Role = d.Usage.Pool, d.Usage.Role
		}
		for _, p := range inv.Pools {
			for _, m := range p.Members {
				if m.Disk == d.Name && p.Name == v.Pool {
					v.PoolID, v.well = p.ID, !lost(m.State)
				}
			}
		}
		out[d.Name] = v
	}
	for name, d := range out {
		if !strings.HasPrefix(name, "sd") {
			continue
		}
		if g, _ := w.Host.Glob("/sys/block/" + name + "/device/scsi_device/*"); len(g) == 1 {
			d.SCSI = path.Base(g[0])
			out[name] = d
		}
	}
	// a SATA disk is below its link, behind none or a few PCI bridges
	for _, p := range []string{"*", "*/*", "*/*/*", "*/*/*/*"} {
		g, _ := w.Host.Glob("/sys/devices/pci*/" + p + "/ata*/host*/target*/*/block/sd*")
		for _, f := range g {
			if m := ataPath.FindStringSubmatch(f); m != nil {
				if d, ok := out[path.Base(f)]; ok {
					d.Link = m[1]
					out[path.Base(f)] = d
				}
			}
		}
	}
	return out
}

// lost: the pool's own word for a disk it no longer uses.
func lost(state string) bool {
	s := strings.ToLower(state)
	return slices.ContainsFunc([]string{"fault", "offline", "removed", "unavail", "missing", "fail"}, func(x string) bool { return strings.Contains(s, x) })
}

// covered: the disk's or the pool's own alert already says it. A degraded
// pool says it only of the disk it lost: another one failing now is news.
func (w *Watcher) covered(it *item, disks map[string]disk, open func(string) bool) bool {
	switch it.Event {
	case DiskErrors:
		return it.DiskKey != "" && open("disk_failing:"+it.DiskKey) || it.PoolID != "" && open("pool_degraded:"+it.PoolID) && !disks[it.Disk].well
	case Filesystem:
		return it.PoolID != "" && !slices.Contains(it.Kinds, readonly) && open("pool_errors:"+it.PoolID)
	}
	return false
}
