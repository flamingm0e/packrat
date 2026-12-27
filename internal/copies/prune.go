package copies

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/snapshots"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Late is how old a scheduled copy may be before it's overdue, as in the
// 3-2-1 check (coverage.Late).
const Late = 48 * time.Hour

// copySnap is a snapshot of a copy.
type copySnap struct {
	name    string // after @
	created time.Time
	used    int64
	arrived time.Time
}

// snaps lists every replication snapshot under a sender's dataset, by the
// dataset it's of, oldest first.
func (m *Manager) snaps(ctx context.Context, s config.CopySender) (map[string][]copySnap, error) {
	out, err := m.Host.Run(ctx, "zfs", "list", "-Hp", "-r", "-t", "snapshot", "-o", "name,creation,used", "-s", "createtxg", s.Dataset)
	if err != nil {
		return nil, err
	}
	all := map[string][]copySnap{}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, "\t")
		if len(f) != 3 {
			continue
		}
		ds, n, _ := strings.Cut(f[0], "@")
		if !sys.ReplSnapshot(n) {
			continue
		}
		sec, _ := strconv.ParseInt(f[1], 10, 64)
		used, _ := strconv.ParseInt(f[2], 10, 64)
		all[ds] = append(all[ds], copySnap{name: n, created: time.Unix(sec, 0).In(tz.Local()), used: used})
	}
	return all, m.arrivals(s, all)
}

const seenKey = "copies.seen"

// arrivals fills in when each copy was first seen here, and remembers it.
// A snapshot's own date comes from its sender, which could make up any:
// what this NAS always keeps goes by when it saw them. The first time a
// dataset is seen at all (a new database), its snapshots' own dates stand
// in.
func (m *Manager) arrivals(s config.CopySender, all map[string][]copySnap) error {
	m.seenMu.Lock()
	defer m.seenMu.Unlock()
	seen := map[string]map[string]int64{} // dataset → snapshot → when
	v, err := m.KV.Value(seenKey)
	if err != nil {
		return err
	}
	if v != "" {
		if err := json.Unmarshal([]byte(v), &seen); err != nil {
			return err
		}
	}
	now := m.now()
	changed := false
	for ds, list := range all {
		old, known := seen[ds]
		next := map[string]int64{}
		for i, x := range list {
			t, ok := old[x.name]
			if !ok {
				changed = true
				t = now.Unix()
				if !known && x.created.Before(now) {
					t = x.created.Unix()
				}
			}
			next[x.name] = t
			list[i].arrived = time.Unix(t, 0).In(tz.Local())
		}
		changed = changed || len(next) != len(old)
		seen[ds] = next
	}
	for ds := range seen {
		if strings.HasPrefix(ds, s.Dataset+"/") && all[ds] == nil {
			delete(seen, ds)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	b, _ := json.Marshal(seen)
	return m.KV.SetValue(seenKey, string(b))
}

// ofPlan are the plan's own snapshots in list.
func ofPlan(list []copySnap, plan string) []copySnap {
	return slices.DeleteFunc(slices.Clone(list), func(x copySnap) bool { return !sys.ReplSnapshotOf(plan, x.name) })
}

// extra picks the snapshots to remove: the ones neither the sender's rules
// (by their own dates) nor this NAS's minimum (by when they arrived) keep.
// The newest always stays: the next run is sent on top of it.
func extra(list []copySnap, plan, always config.Keep) []string {
	created, arrived := make([]time.Time, len(list)), make([]time.Time, len(list))
	for i, x := range list {
		created[i], arrived[i] = x.created, x.arrived
	}
	a, b := snapshots.Keeps(created, plan), snapshots.Keeps(arrived, always)
	var out []string
	for i, x := range list {
		if !a[i] && !b[i] && i != len(list)-1 {
			out = append(out, x.name)
		}
	}
	return out
}

// Pruned is what removing old copies did.
type Pruned struct {
	Removed int      `json:"removed"`
	Log     []string `json:"log,omitempty"`
	Problem string   `json:"problem,omitempty"`
}

// Ran is a sender saying a run of one of its plans ended: what arrived is
// noted, and that plan's old copies are removed.
func (m *Manager) Ran(ctx context.Context, name, plan string) (Pruned, error) {
	s, err := m.open(name)
	if err != nil {
		return Pruned{}, err
	}
	return m.prune(context.WithoutCancel(ctx), s, plan), nil
}

// prune removes a sender's old copies (plan: only that plan's).
func (m *Manager) prune(ctx context.Context, s config.CopySender, plan string) Pruned {
	m.mu.Lock()
	defer m.mu.Unlock()
	var res Pruned
	all, err := m.snaps(ctx, s)
	if err != nil {
		res.Problem = err.Error()
		return res
	}
	for _, p := range s.Plans {
		if plan != "" && p.Name != plan {
			continue
		}
		for _, src := range p.Datasets {
			ds := s.Dataset + "/" + path.Base(src)
			drop := extra(ofPlan(all[ds], p.Name), p.Keep, s.AlwaysKeep)
			// a few at a time: a command line has a limit
			for part := range slices.Chunk(drop, 100) {
				cmd := []string{"zfs", "destroy"}
				if p.Recursive {
					cmd = append(cmd, "-r")
				}
				cmd = append(cmd, ds+"@"+strings.Join(part, ","))
				res.Log = append(res.Log, "$ "+strings.Join(cmd, " "))
				if _, err := m.Host.Run(ctx, cmd[0], cmd[1:]...); err != nil {
					res.Problem = err.Error()
					break
				}
				res.Removed += len(part)
			}
		}
	}
	return res
}

// Tick notes what arrived and removes old copies, for every sender that
// may store copies now (hourly).
func (m *Manager) Tick(ctx context.Context) {
	if !m.managing() {
		return
	}
	c, err := m.Store.Copies()
	if err != nil {
		slog.Warn("copies from linked systems", "err", err)
		return
	}
	for _, s := range c.Senders {
		if _, err := m.open(s.Name); err != nil {
			continue
		}
		m.noteCert(ctx, s)
		if r := m.prune(ctx, s, ""); r.Problem != "" {
			slog.Warn("copies from a linked system", "from", s.Name, "err", r.Problem)
		} else if r.Removed > 0 {
			slog.Info("old copies removed", "from", s.Name, "snapshots", r.Removed)
		}
	}
}

// Run keeps the gate in line, and removes old copies every hour.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	var last time.Time
	for {
		if err := m.Sync(); err != nil {
			slog.Warn("copies from linked systems", "err", err)
		}
		if m.now().Sub(last) >= time.Hour {
			last = m.now()
			m.Tick(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ---- the list on Backups -----------------------------------------------------

// View is Copies from other systems.
type View struct {
	Senders []Sender `json:"senders"`
	// Pools: the ZFS pools here, to choose from when allowing a system.
	Pools []Pool `json:"pools"`
}

// Sender is a system whose copies are here.
type Sender struct {
	Name string `json:"name"`
	// Allowed: it may add copies now. Why: when not, or when something is
	// wrong.
	Allowed        bool          `json:"allowed"`
	Why            string        `json:"why,omitempty"`
	Linked         bool          `json:"linked"`
	Access         string        `json:"access,omitempty"` // its link: full, watch
	State          string        `json:"state"`            // ok, waiting (nothing arrived yet), overdue, asks, off, unread
	Pool           string        `json:"pool"`
	Dataset        string        `json:"dataset"`
	Account        string        `json:"account"`
	Limit          string        `json:"limit,omitempty"`
	LimitBytes     int64         `json:"limit_bytes,omitempty"`
	Used           int64         `json:"used_bytes"`
	AlwaysKeep     config.Keep   `json:"always_keep"`
	AlwaysKeepText string        `json:"always_keep_text"`
	Newest         *time.Time    `json:"newest,omitempty"`
	Plans          []SenderPlan  `json:"plans"`
	Datasets       []CopyDataset `json:"datasets"`
	// TakesSettings: its settings backup may go here too.
	TakesSettings bool `json:"takes_settings"`
	// Settings: its settings backup (absent: none here, none expected).
	Settings *SettingsCopies `json:"settings,omitempty"`
	// ReadBack: it may bring its own copies back.
	ReadBack bool `json:"read_back"`
	// Asks: a system linked under this name since, and whether these are
	// its copies is this NAS's admin's to say.
	Asks *Takeover `json:"asks,omitempty"`
}

// SenderPlan is one of its replication plans.
type SenderPlan struct {
	config.CopyPlan
	Schedule string     `json:"schedule"`
	KeepText string     `json:"keep_text"`
	Newest   *time.Time `json:"newest,omitempty"` // when the last copy arrived
	Overdue  bool       `json:"overdue"`
	Detail   string     `json:"detail,omitempty"` // overdue: in words
}

// CopyDataset is a dataset of copies.
type CopyDataset struct {
	Name   string     `json:"name"`             // here
	Source string     `json:"source,omitempty"` // there, when a plan sends it
	Plan   string     `json:"plan,omitempty"`
	Newest *time.Time `json:"newest,omitempty"`
	Copies int        `json:"copies"`
	Used   int64      `json:"used_bytes"`
	// Encrypted: its files can't be read without a key that isn't here.
	Encrypted bool `json:"encrypted"`
}

func schedule(p config.CopyPlan) string {
	s := map[string]string{"manual": "Manual", "hourly": "Every hour", "daily": "Daily " + p.Time}[p.Every]
	if !p.Enabled {
		s += " · off"
	}
	return s
}

func days(d time.Duration) string { return strconv.Itoa(int(d.Hours()/24)) + " days" }

// Read lists the senders and their copies. Allowed in read-only mode.
func (m *Manager) Read(ctx context.Context) (*View, error) {
	c, err := m.Store.Copies()
	if err != nil {
		return nil, err
	}
	sy, err := m.Store.Systems()
	if err != nil {
		return nil, err
	}
	v := &View{Senders: []Sender{}}
	v.Pools, _ = m.pools(ctx)
	for _, s := range c.Senders {
		v.Senders = append(v.Senders, m.view(ctx, s, sy))
	}
	return v, nil
}

func (m *Manager) view(ctx context.Context, s config.CopySender, sy config.Systems) Sender {
	peer, linked := peerOf(sy, s.Name)
	v := Sender{Name: s.Name, Allowed: linkOpen(s, sy), Linked: linked, Access: peer.Access, State: "ok", Pool: s.Pool, Dataset: s.Dataset, Account: s.Account,
		Limit: s.Limit, LimitBytes: LimitBytes(s.Limit), AlwaysKeep: s.AlwaysKeep, AlwaysKeepText: snapshots.KeepText(s.AlwaysKeep), Plans: []SenderPlan{}, Datasets: []CopyDataset{}, ReadBack: s.ReadBack}
	switch {
	case v.Allowed && !m.managing():
		v.Why = "This NAS is in read-only mode: no copies arrive until it's managing again."
	case v.Allowed:
	case !linked:
		v.State, v.Why = "off", s.Name+"'s link has ended, so nothing more arrives. Its copies stay here."
	case s.Allowed:
		v.State, v.Why = "off", "A system linked again as "+s.Name+". It may not add to these copies until you allow it."
	default:
		v.State, v.Why = "off", s.Name+" may not store copies here now. The ones it sent stay."
	}
	all, err := m.snaps(ctx, s)
	if err != nil {
		v.State, v.Why = "unread", s.Dataset+" can't be read: "+err.Error()
		return v
	}
	out, err := m.Host.Run(ctx, "zfs", "list", "-Hp", "-r", "-d", "1", "-o", "name,used,encryption", s.Dataset)
	if err != nil {
		v.State, v.Why = "unread", s.Dataset+" can't be read: "+err.Error()
		return v
	}
	settings := int64(0)
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, "\t")
		if len(f) != 3 {
			continue
		}
		n, _ := strconv.ParseInt(f[1], 10, 64)
		if f[0] == s.Dataset {
			v.Used = n
			continue
		}
		if f[0] == sys.CopiesSettings(s.Dataset) {
			settings = n
			continue
		}
		d := CopyDataset{Name: f[0], Used: n, Copies: len(all[f[0]]), Encrypted: f[2] != "off" && f[2] != "-"}
		for _, x := range all[f[0]] {
			if d.Newest == nil || x.arrived.After(*d.Newest) {
				t := x.arrived
				d.Newest = &t
			}
		}
		for _, p := range s.Plans {
			for _, src := range p.Datasets {
				if path.Base(src) == path.Base(d.Name) {
					d.Source, d.Plan = src, p.Name
				}
			}
		}
		if d.Newest != nil && (v.Newest == nil || d.Newest.After(*v.Newest)) {
			v.Newest = d.Newest
		}
		v.Datasets = append(v.Datasets, d)
	}
	for _, p := range s.Plans {
		pv := SenderPlan{CopyPlan: p, Schedule: schedule(p), KeepText: snapshots.KeepText(p.Keep)}
		late := "" // the dataset that waited longest
		for i, src := range p.Datasets {
			var newest *time.Time
			for _, x := range ofPlan(all[s.Dataset+"/"+path.Base(src)], p.Name) {
				if newest == nil || x.arrived.After(*newest) {
					newest = &x.arrived
				}
			}
			if i == 0 || newest == nil || (pv.Newest != nil && newest.Before(*pv.Newest)) {
				pv.Newest, late = newest, src
			}
			if newest == nil {
				break
			}
		}
		from := p.Since
		if pv.Newest != nil && pv.Newest.After(from) {
			from = *pv.Newest
		}
		if d := m.now().Sub(from); v.Allowed && m.managing() && p.Enabled && p.Every != "manual" && d > Late {
			pv.Overdue = true
			due := map[string]string{"hourly": "every hour", "daily": "every day"}[p.Every]
			pv.Detail = fmt.Sprintf("No copy of %s's %s has arrived for %s; it's due %s. %s may be off, its plan may be failing, or it can't reach this NAS over SSH. Nothing here was removed: %s keeps the copies it has while none arrive.",
				s.Name, path.Base(late), days(d), due, s.Name, m.Self())
			v.State = "overdue"
		}
		v.Plans = append(v.Plans, pv)
	}
	v.TakesSettings = v.Allowed && s.Settings
	if v.Settings = m.settingsView(s, v.Allowed, settings); v.Settings != nil {
		if v.Settings.Overdue {
			v.State = "overdue"
		}
		if t := v.Settings.Newest; t != nil && (v.Newest == nil || t.After(*v.Newest)) {
			v.Newest = t
		}
	}
	if linked && peer.TokenHash != s.Peer && (len(v.Datasets) > 0 || v.Settings != nil && v.Settings.Copies > 0) {
		m.asks(ctx, &v, s, peer)
	}
	if v.State == "ok" && v.Newest == nil {
		v.State = "waiting"
	}
	return v
}

// Condition is an alert to raise.
type Condition struct{ Key, Title, Detail, Link string }

// Conditions are the copies that are overdue.
func (m *Manager) Conditions(ctx context.Context) []Condition {
	v, err := m.Read(ctx)
	if err != nil {
		return nil
	}
	var out []Condition
	for _, s := range v.Senders {
		if s.Settings != nil && s.Settings.Overdue {
			out = append(out, Condition{Key: "copies_overdue:" + s.Name + "//settings", Title: "Copies of " + s.Name + "'s settings are overdue", Detail: s.Settings.Detail, Link: "/backups?copies=" + s.Name})
		}
		for _, p := range s.Plans {
			if p.Overdue {
				out = append(out, Condition{Key: "copies_overdue:" + s.Name + "/" + p.Name, Title: "Copies from " + s.Name + " are overdue (" + p.Name + ")", Detail: p.Detail, Link: "/backups?copies=" + s.Name})
			}
		}
	}
	return out
}
