package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/syslogs"
	"packrat/internal/tz"
)

// EventInfo is one kind of alert, with its default level.
type EventInfo struct {
	Event string `json:"event"`
	Name  string `json:"name"`
	Level string `json:"level"`
	// Hint says when it's raised, where the name alone doesn't.
	Hint string `json:"hint,omitempty"`
}

// Events Packrat raises today. More come with later features (backups,
// UPS, containers, updates).
var Events = []EventInfo{
	{"pool_degraded", "Pool degraded or failed", "critical", "A pool's health is degraded or failed"},
	{"disk_failing", "Disk SMART failure", "critical", ""},
	{"disk_watch", "Disk SMART warning", "warning", "Values worth watching, such as pending sectors"},
	{"disk_hot", "Disk over 50 °C", "warning", ""},
	{"pool_full", "Pool over 90% full", "warning", ""},
	{"pool_errors", "Btrfs device or scrub errors", "warning", ""},
	{"sync_overdue", "SnapRAID sync overdue", "warning", ""},
	{"maintenance_problem", "Maintenance failed, skipped or found errors", "warning", ""},
	{"settings_overdue", "Backup of the NAS's settings overdue", "warning", ""},
	{"coverage_lost", "A backup copy overdue, or gone", "warning", ""},
	{"datasets_locked", "Encrypted datasets locked", "warning", ""},
	{"kernel_zfs", "Boot kernel without a working ZFS module", "critical", ""},
	{"kernel_waiting", "New kernel waiting for its ZFS module", "warning", ""},
	{"update_done", "Updates installed (or a restart needed)", "info", ""},
	{"update_failed", "Update or restart failed", "warning", ""},
	{"release_available", "Packrat release available", "info", ""},
	{"stack_updates", "Newer images for Docker stacks", "info", ""},
	{"stacks_updated", "Docker stacks updated by themselves", "info", ""},
	{"stack_update_failed", "A Docker stack's automatic update failed", "warning", ""},
	{"ddns_failed", "Dynamic DNS can't update its name", "warning", ""},
	{"proxy_cert_failed", "The reverse proxy can't get a certificate", "warning", ""},
	{"wireguard_down", "A WireGuard connection to another site is down", "warning", ""},
	{"pangolin_down", "The Pangolin tunnel is down for 10 minutes", "warning", ""},
	{"system_unreachable", "A linked system isn't answering", "warning", ""},
	{"copies_overdue", "A linked system's copies here are overdue", "warning", ""},
	{"computer_overdue", "Another computer's backup here is overdue", "warning", ""},
	{"computer_full", "Another computer's space for backups is almost full", "warning", "Over 90% of what it may use"},
	{"computers_down", "Other computers can't back up here", "warning", "The restic server doesn't run, or its dataset or one computer's isn't mounted"},
	{BeatFailed, "The heartbeat gets no answer", "warning", "No call has got through for 30 minutes"},
	// from the system's log (Phase 23): internal/logalerts
	{"log_disk", "Disk errors in the kernel's log", "warning", "Reads or writes that failed, or a link that keeps resetting"},
	{"log_filesystem", "Filesystem errors", "critical", "ext4, XFS or Btrfs reports damage, or went read-only"},
	{"log_memory", "Out of memory", "warning", "The kernel ended a program to free memory"},
	{"log_service", "A service failed", "warning", "A service failed, or keeps restarting"},
}

func eventInfo(e string) EventInfo {
	for _, i := range Events {
		if i.Event == e {
			return i
		}
	}
	return EventInfo{Event: e, Name: e, Level: "info"}
}

// Alert is one alert: a condition that opened (and maybe resolved), or a
// one-off event.
type Alert struct {
	ID       int64      `json:"id"`
	Key      string     `json:"key"` // event:subject, so one condition is one alert
	Event    string     `json:"event"`
	Level    string     `json:"level"`
	Title    string     `json:"title"`
	Detail   string     `json:"detail,omitempty"`
	Link     string     `json:"link,omitempty"`
	State    string     `json:"state"` // open, resolved, event
	Opened   time.Time  `json:"opened"`
	Resolved *time.Time `json:"resolved,omitempty"`
	// Dismissed: someone saw the open alert and took it off the open
	// alerts (owner, 2026-12-12: NotificationsSplit.dc.html). It stays
	// open until its condition clears; a new one starts visible again.
	Dismissed   *time.Time `json:"dismissed,omitempty"`
	DismissedBy string     `json:"dismissed_by,omitempty"`
	Deliveries  []Delivery `json:"deliveries"`
	// Log is what an alert from the system's log found there.
	Log *LogPart `json:"log,omitempty"`
}

// LogPart is the part of an alert that comes from the system's log.
type LogPart struct {
	First  time.Time `json:"first"`
	Latest time.Time `json:"latest"`
	Count  int       `json:"count"` // how many errors, kills or failures
	// Lines are the first and the latest lines, Dropped how many were
	// between them. They stay on the page: no message has them.
	Lines   []syslogs.Line `json:"lines"`
	Dropped int            `json:"dropped,omitempty"`
	Facts   []Fact         `json:"facts"`
	// Hidden: the lines were left out, for a system that may only watch.
	Hidden bool `json:"hidden,omitempty"`
}

// Fact is a named detail: Disk, sde · Bay 4 · 8 TB.
type Fact struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// WithoutLines is the alert as a watch-only link may see it: a log can hold
// names, addresses and more than a status (Q70).
func (a *Alert) WithoutLines() *Alert {
	if a.Log == nil {
		return a
	}
	b, l := *a, *a.Log
	l.Lines, l.Dropped, l.Hidden = []syslogs.Line{}, 0, true
	b.Log = &l
	return &b
}

// LogWatcher finds what's wrong in the system's log (logalerts.Watcher).
type LogWatcher interface {
	// Check: covered tells whether an alert with this key is open or about
	// to be. After an error, the open alerts from the log stay as they are.
	Check(ctx context.Context, inv *inventory.Inventory, covered func(key string) bool) (LogFindings, error)
	// Forget ends an alert that was dismissed; false when it ends by itself.
	Forget(key string) (bool, error)
}

// LogFindings are the alerts from the log, by key. Folded ones became part
// of another alert.
type LogFindings struct {
	Conditions map[string]Condition
	Folded     map[string]bool
}

// Delivery is one message on one channel.
type Delivery struct {
	Channel string     `json:"channel"`
	What    string     `json:"what"`   // opened, resolved, test
	Status  string     `json:"status"` // sent, failed, held (quiet hours), muted (paused)
	At      *time.Time `json:"at,omitempty"`
	Error   string     `json:"error,omitempty"`
	// Tries counts the failed attempts while more follow (0: none will).
	Tries int `json:"tries,omitempty"`
}

// retryAfter is how long after the nth failed attempt the next one comes:
// soon at first, then every hour, for about a day (0: no more).
func retryAfter(n int) time.Duration {
	switch first := []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}; {
	case n <= 0 || n > 26:
		return 0
	case n <= len(first):
		return first[n-1]
	}
	return time.Hour
}

// Notifier watches the system and sends alerts.
type Notifier struct {
	DB        *sql.DB
	Config    *config.Store
	Inventory func(ctx context.Context) (*inventory.Inventory, error)
	// LastSync returns when a managed SnapRAID pool last synced without
	// problems (false: never by Packrat).
	LastSync func(poolID string) (time.Time, bool)
	Host     string // shown in every message
	BaseURL  string // the web UI, for links
	Now      func() time.Time
	Send     func(ctx context.Context, c config.Channel, m Message) error
	// Extra adds conditions from elsewhere (the kernel guard), by key.
	Extra func(ctx context.Context) map[string]Condition
	// Log adds the alerts from the system's log (Phase 23).
	Log LogWatcher
	// KV keeps the heartbeat's last call across restarts (nil: in memory).
	KV inventory.KV

	mu sync.Mutex
	// offlineSince: when each managed pool was first seen not running, for
	// OfflineGrace
	offlineSince map[string]time.Time
	// cfgMu holds a settings change from loading notifications.toml to
	// saving it, so two quick changes can't lose one (#48).
	cfgMu sync.Mutex
	// beatMu guards the heartbeat's: what is known of its calls, when the
	// last one was made since packratd started, and when that was
	beatMu  sync.Mutex
	beat    *beatState
	beatAt  time.Time
	running time.Time
	init    sync.Once
	err     error
}

// OfflineGrace is how long a managed pool must stay not running before
// it's reported offline: a pool is briefly unseen while packratd or the
// system starts, or while the storage tools are updated, and that's no
// alert.
const OfflineGrace = 3 * time.Minute

// HotC is when a disk is too hot; the alert ends 3 °C below it.
const HotC = 50

func (n *Notifier) now() time.Time {
	if n.Now != nil {
		return n.Now()
	}
	return tz.Now()
}

func (n *Notifier) setup() error {
	n.init.Do(func() {
		_, n.err = n.DB.Exec(`
CREATE TABLE IF NOT EXISTS alerts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  key TEXT NOT NULL,
  state TEXT NOT NULL,
  opened INTEGER NOT NULL,
  data TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS alerts_state ON alerts(state);
CREATE INDEX IF NOT EXISTS alerts_opened ON alerts(opened);`)
		if n.err == nil {
			n.err = n.addLastAt()
		}
		if n.Send == nil {
			n.Send = Send
		}
	})
	return n.err
}

// addLastAt adds last_at (the alert's newest delivery, or its opening:
// what the week's counts and each channel's last delivery read, #239,
// #240) to a table made before it, and fills it in.
func (n *Notifier) addLastAt() error {
	var has int
	if err := n.DB.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('alerts') WHERE name='last_at'`).Scan(&has); err != nil {
		return err
	}
	if has == 0 {
		if _, err := n.DB.Exec(`ALTER TABLE alerts ADD COLUMN last_at INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
		as, err := n.query(`SELECT data FROM alerts`)
		if err != nil {
			return err
		}
		for _, a := range as {
			if _, err := n.DB.Exec(`UPDATE alerts SET last_at=? WHERE id=?`, lastAt(a), a.ID); err != nil {
				return err
			}
		}
	}
	_, err := n.DB.Exec(`CREATE INDEX IF NOT EXISTS alerts_last_at ON alerts(last_at)`)
	return err
}

// lastAt is when an alert last had a delivery (or opened, before any).
func lastAt(a *Alert) int64 {
	t := a.Opened.Unix()
	for _, d := range a.Deliveries {
		if d.At != nil && d.At.Unix() > t {
			t = d.At.Unix()
		}
	}
	return t
}

func (n *Notifier) save(a *Alert) error {
	b, _ := json.Marshal(a)
	if a.ID == 0 {
		r, err := n.DB.Exec(`INSERT INTO alerts(key, state, opened, last_at, data) VALUES(?,?,?,?,?)`, a.Key, a.State, a.Opened.Unix(), lastAt(a), string(b))
		if err != nil {
			return err
		}
		a.ID, _ = r.LastInsertId()
		b, _ = json.Marshal(a)
	}
	_, err := n.DB.Exec(`UPDATE alerts SET key=?, state=?, opened=?, last_at=?, data=? WHERE id=?`, a.Key, a.State, a.Opened.Unix(), lastAt(a), string(b), a.ID)
	return err
}

func (n *Notifier) query(q string, args ...any) ([]*Alert, error) {
	rows, err := n.DB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Alert{}
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		var a Alert
		if err := json.Unmarshal([]byte(d), &a); err != nil {
			return nil, err
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}

// History returns the newest alerts first.
func (n *Notifier) History(limit int) ([]*Alert, error) {
	return n.HistoryBefore(limit, 0)
}

// HistoryBefore pages through the history: the limit newest alerts with an
// ID below before (0: from the newest), so the whole year can be read
// (#241). IDs grow as alerts open.
func (n *Notifier) HistoryBefore(limit int, before int64) ([]*Alert, error) {
	if err := n.setup(); err != nil {
		return nil, err
	}
	if before > 0 {
		return n.query(`SELECT data FROM alerts WHERE id < ? ORDER BY id DESC LIMIT ?`, before, limit)
	}
	return n.query(`SELECT data FROM alerts ORDER BY id DESC LIMIT ?`, limit)
}

// Open returns the alerts that are open now.
func (n *Notifier) Open() ([]*Alert, error) {
	if err := n.setup(); err != nil {
		return nil, err
	}
	return n.query(`SELECT data FROM alerts WHERE state='open' ORDER BY opened DESC`)
}

// Dismiss takes an open alert off the open alerts (and their count); by is
// who did it. An alert from log lines ends with it. It changes nothing on the system, so it works in read-only
// mode, like the rest of the notification settings. It holds n.mu, as Check
// does: a check reads the open alerts, delivers (slowly, over the network)
// and saves its copies, which would otherwise undo a dismiss made meanwhile
// (#230).
func (n *Notifier) Dismiss(id int64, by string) (*Alert, error) {
	if err := n.setup(); err != nil {
		return nil, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	as, err := n.query(`SELECT data FROM alerts WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	if len(as) == 0 {
		return nil, inputErr(fmt.Errorf("there is no alert %d", id))
	}
	a := as[0]
	if a.State != "open" {
		return nil, inputErr(fmt.Errorf("alert %d isn't open (%s)", id, a.State))
	}
	if a.Dismissed == nil {
		t := n.now()
		a.Dismissed, a.DismissedBy = &t, by
		if n.Log != nil && a.Log != nil {
			// one from log lines has no condition to wait for: it ends
			ended, err := n.Log.Forget(a.Key)
			if err != nil {
				return nil, err
			}
			if ended {
				a.State, a.Resolved = "resolved", &t
			}
		}
		if err := n.save(a); err != nil {
			return nil, err
		}
	}
	return a, nil
}

// Run checks every minute. The heartbeat's calls hang on the check: none is
// made while it doesn't finish.
func (n *Notifier) Run(ctx context.Context) {
	n.beatMu.Lock()
	n.running = n.now()
	n.beatMu.Unlock()
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		if err := n.Check(ctx); err != nil {
			slog.Warn("alerts", "err", err)
		} else {
			n.beatIfDue(ctx)
		}
		if n.now().Hour() == 4 && n.now().Minute() == 0 {
			n.Prune() //nolint:errcheck
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// condition is something wrong right now.
type condition struct {
	event, title, detail, link string
}

// Condition is something wrong right now, reported by another part of
// Packrat. Link is a path in the web UI.
type Condition struct {
	Event, Title, Detail, Link string
	// Log: only an alert from the system's log has it.
	Log *LogPart
}

// conditions looks at the inventory. keep lists alerts whose subject
// can't be judged now (a sleeping disk): they stay as they are. found is
// what the system's log had, also among the conditions.
func (n *Notifier) conditions(ctx context.Context, open map[string]*Alert) (conds map[string]condition, kept map[string]bool, found LogFindings, err error) {
	inv, err := n.Inventory(ctx)
	if err != nil {
		return nil, nil, found, err
	}
	out, keep := map[string]condition{}, map[string]bool{}
	link := func(p string) string {
		if n.BaseURL == "" {
			return ""
		}
		return n.BaseURL + p
	}
	recs, _ := n.Config.Pools()
	// A managed pool that isn't running (exported, or it didn't import or
	// assemble after a restart) is worse than degraded, never "resolved"
	// (#42): it has the "offline" condition below under the same key. A
	// pool Packrat doesn't manage (any more) that is gone, destroyed or
	// renamed has nothing left to watch, so its alert resolves (#94).
	running, unmounted := map[string]bool{}, map[string]bool{}
	for _, p := range inv.Pools {
		if p.Imported {
			running[p.ID] = true
			if r := recordOf(recs, p); r != nil {
				// an array that should be mounted and isn't: its files are
				// out of reach, as for a Btrfs pool that didn't mount
				if r.Mount != "" && p.Btrfs() && p.NotMounted() {
					running[p.ID], unmounted[r.ID] = false, true
					continue
				}
				running[r.ID] = true
			}
		}
	}
	// A Btrfs record whose filesystem is on an array: the array's pool is
	// watched for it (Phase 15).
	for _, r := range recs {
		if p, ok := inv.ArrayWith(r.UUID); ok && r.Engine == "btrfs" {
			// the array's own record speaks for it once it has the mount
			own := recordOf(recs, p)
			running[r.ID] = !p.NotMounted() || (own != nil && own.Alerts && own.Mount != "")
			unmounted[r.ID] = !running[r.ID]
		}
	}
	// Whether a managed pool is running can't be told when its engine
	// couldn't be read (zpool failing for a moment during an update): its
	// alert stays as it is. One that's not running is reported once it has
	// been so for OfflineGrace, unless its alert is open already.
	unread := map[string]bool{}
	for _, e := range inv.Unread {
		unread[e] = true
	}
	// The same for its other alerts, and for a pool Packrat doesn't manage,
	// whose engine isn't known here: what wasn't read isn't resolved.
	if len(inv.Unread) > 0 {
		seen, readable := map[string]bool{}, map[string]bool{}
		for _, p := range inv.Pools {
			seen[p.ID] = true
		}
		for _, r := range recs {
			readable[r.ID] = !unread[r.Engine]
		}
		for k := range open {
			kind, id, _ := strings.Cut(k, ":")
			switch kind {
			case "pool_degraded", "pool_errors", "pool_full", "datasets_locked":
				if !seen[id] && !readable[id] {
					keep[k] = true
				}
			}
		}
	}
	if n.offlineSince == nil {
		n.offlineSince = map[string]time.Time{}
	}
	offline := map[string]bool{}
	for _, r := range recs {
		key := "pool_degraded:" + r.ID
		switch {
		case !r.Alerts || running[r.ID]:
			continue
		case unread[r.Engine]:
			keep[key] = true
			if t, ok := n.offlineSince[key]; ok {
				offline[key], n.offlineSince[key] = true, t
			}
			continue
		}
		offline[key] = true
		since, ok := n.offlineSince[key]
		if !ok {
			since = n.now()
			n.offlineSince[key] = since
		}
		if open[key] == nil && n.now().Sub(since) < OfflineGrace {
			keep[key] = true // an open alert of its own kind (degraded) stays
			continue
		}
		out[key] = condition{"pool_degraded", fmt.Sprintf("Pool %s is offline", r.Name),
			engineName(r.Engine) + " · not imported or assembled · check its disks on the Storage page", link("/storage")}
		if unmounted[r.ID] {
			out[key] = condition{"pool_degraded", fmt.Sprintf("Pool %s isn't mounted", r.Name), "The array is running, but its files are out of reach · Mount… on the Storage page", link("/storage")}
		}
	}
	for k := range n.offlineSince {
		if !offline[k] {
			delete(n.offlineSince, k)
		}
	}
	// unhealthy: a running pool is degraded, or a managed one is offline.
	// A foreign pool that merely isn't imported doesn't count (#94).
	unhealthy := false
	for _, p := range inv.Pools {
		if p.Engine != "mergerfs" && p.Imported && (p.Health == "degraded" || p.Health == "failed") {
			unhealthy = true
		}
	}
	for _, r := range recs {
		unhealthy = unhealthy || (r.Alerts && !running[r.ID] && !unread[r.Engine])
	}
	for _, p := range inv.Pools {
		if !p.Imported || p.Engine == "mergerfs" {
			continue
		}
		// A managed pool whose alerts were turned off (adopt/import
		// --no-alerts) sends nothing. Unmanaged pools are still watched.
		if rec := recordOf(recs, p); rec != nil && !rec.Alerts {
			continue
		}
		if p.Health == "degraded" || p.Health == "failed" {
			out["pool_degraded:"+p.ID] = condition{"pool_degraded", fmt.Sprintf("Pool %s is %s", p.Name, p.Health),
				strings.TrimSpace(fmt.Sprintf("%s · %s · %s", engineName(p.Engine), p.State, p.Status)), link("/storage")}
		}
		// Btrfs: device error counters, scrub errors, an unfinished
		// conversion, RAID5/6 or nearly full metadata (Phase 6)
		if p.Status != "" && ((p.Engine == "btrfs" && p.Health == "warning") || (p.Engine == "mdadm" && p.Btrfs())) {
			out["pool_errors:"+p.ID] = condition{"pool_errors", "Pool " + p.Name + " needs attention", "Btrfs · " + strings.TrimPrefix(p.Status, "Btrfs: "), link("/storage")}
		}
		_, wasFull := open["pool_full:"+p.ID]
		if used := float64(p.UsedBytes) / float64(max(p.SizeBytes, 1)); p.SizeBytes > 0 && (used >= 0.9 || (wasFull && used >= 0.87)) {
			out["pool_full:"+p.ID] = condition{"pool_full", fmt.Sprintf("Pool %s is %d%% full", p.Name, p.UsedBytes*100/p.SizeBytes),
				fmt.Sprintf("%s free", humanBytes(p.SizeBytes-p.UsedBytes)), link("/storage")}
		}
		if len(p.Locked) > 0 {
			out["datasets_locked:"+p.ID] = condition{"datasets_locked", fmt.Sprintf("%d encrypted %s locked in %s", len(p.Locked), plural(len(p.Locked), "dataset", "datasets"), p.Name),
				strings.Join(p.Locked, ", ") + " · unlock from the Storage page or with pkr pool unlock", link("/storage")}
		}
	}
	// A disk alert whose disk dropped off stays open while a pool is
	// missing a disk; once every pool is whole again (the disk was
	// replaced), it resolves (#42).
	present := map[string]bool{}
	for _, d := range inv.Disks {
		present[":"+DiskKey(d)] = true
	}
	for k := range open {
		if i := strings.Index(k, ":"); i > 0 && strings.HasPrefix(k, "disk_") && !present[k[i:]] && unhealthy {
			keep[k] = true
		}
	}
	for _, d := range inv.Disks {
		s := d.SMART
		if s == nil {
			continue
		}
		subj := ":" + DiskKey(d) // stable across reboots, unlike sda
		if s.Standby || !s.Available {
			for _, e := range []string{"disk_failing", "disk_watch", "disk_hot"} {
				keep[e+subj] = true
			}
			continue
		}
		where := d.Model
		if d.Usage != nil && d.Usage.Pool != "" {
			where += " · " + d.Usage.Pool + " " + d.Usage.Role
		}
		switch s.Health {
		case "failing":
			out["disk_failing"+subj] = condition{"disk_failing", "Disk " + d.Name + " is failing (SMART)", strings.Join(append([]string{where}, s.Notes...), " · "), link("/storage/disks/" + d.Name)}
		case "watch":
			out["disk_watch"+subj] = condition{"disk_watch", "Disk " + d.Name + " needs watching (SMART)", strings.Join(append([]string{where}, s.Notes...), " · "), link("/storage/disks/" + d.Name)}
		}
		if t := s.TemperatureC; t != nil {
			_, wasHot := open["disk_hot"+subj]
			if *t >= HotC || (wasHot && *t > HotC-3) {
				out["disk_hot"+subj] = condition{"disk_hot", fmt.Sprintf("Disk %s is at %d °C", d.Name, *t), fmt.Sprintf("%s · limit %d °C", where, HotC), link("/storage/disks/" + d.Name)}
			}
		}
	}
	if n.Extra != nil {
		for k, c := range n.Extra(ctx) {
			out[k] = condition{c.Event, c.Title, c.Detail, link(c.Link)}
		}
	}
	if c, ok := n.beatCondition(open[BeatFailed] != nil); ok {
		out[BeatFailed] = condition{c.Event, c.Title, c.Detail, link(c.Link)}
	}
	if n.LastSync != nil {
		m, _ := n.Config.Maintenance()
		for _, r := range recs {
			if r.Engine != "snapraid" || r.Maintenance != "packrat" || !r.Alerts {
				continue
			}
			enabled := false
			for _, t := range m.PoolTasks(r.ID, r.Engine).Tasks {
				enabled = enabled || (t.Task == "sync" && t.Enabled)
			}
			// The last successful sync step by Packrat, else (before Packrat
			// has synced, e.g. just adopted) the array's newest content file.
			last, ok := n.LastSync(r.ID)
			for _, p := range inv.Pools {
				if p.ID == r.ID && p.LastSync != nil && (!ok || p.LastSync.After(last)) {
					last, ok = *p.LastSync, true
				}
			}
			if enabled && ok && n.now().Sub(last) > 48*time.Hour {
				out["sync_overdue:"+r.ID] = condition{"sync_overdue", "SnapRAID sync overdue on " + r.Name,
					fmt.Sprintf("Last good sync %s ago. Files changed since then are not protected by parity.", agoText(n.now().Sub(last))), link("/storage/maintenance")}
			}
		}
	}
	// last: what another alert covers isn't raised again
	if n.Log != nil {
		found, err = n.Log.Check(ctx, inv, func(key string) bool {
			_, now := out[key]
			return now || open[key] != nil
		})
		if err != nil {
			slog.Warn("alerts from the log", "err", err)
			for k := range open {
				if strings.HasPrefix(k, "log_") {
					keep[k] = true
				}
			}
		}
		for k, c := range found.Conditions {
			out[k] = condition{c.Event, c.Title, c.Detail, link(c.Link)}
		}
	}
	return out, keep, found, nil
}

// Check opens alerts for new conditions, resolves the ones that ended,
// and sends anything held for the end of quiet hours or a pause.
func (n *Notifier) Check(ctx context.Context) error {
	if err := n.setup(); err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	opens, err := n.query(`SELECT data FROM alerts WHERE state='open'`)
	if err != nil {
		return err
	}
	open := map[string]*Alert{}
	for _, a := range opens {
		open[a.Key] = a
	}
	conds, keep, found, err := n.conditions(ctx, open)
	if err != nil {
		return err
	}
	now := n.now()
	keys := make([]string, 0, len(conds))
	for k := range conds {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if a, ok := open[k]; ok {
			// still open: what it says may have moved on (a disk's kernel
			// name after a restart, #232); nothing is sent again
			if c, lg := conds[k], found.Conditions[k].Log; a.Title != c.title || a.Detail != c.detail || a.Link != c.link || !a.Log.same(lg) {
				a.Title, a.Detail, a.Link, a.Log = c.title, c.detail, c.link, lg
				if err := n.save(a); err != nil {
					return err
				}
			}
			continue
		}
		c := conds[k]
		a := &Alert{Key: k, Event: c.event, Level: n.level(c.event), Title: c.title, Detail: c.detail, Link: c.link, State: "open", Opened: now, Deliveries: []Delivery{}, Log: found.Conditions[k].Log}
		n.dispatch(ctx, a, "opened")
		if err := n.save(a); err != nil {
			return err
		}
	}
	for k, a := range open {
		if _, still := conds[k]; still || keep[k] {
			continue
		}
		a.State, a.Resolved = "resolved", &now
		if found.Folded[k] {
			// nothing was solved, so no message says so
			a.Detail = strings.TrimPrefix(a.Detail+" · now part of the alert about its filesystem", " · ")
		} else {
			n.dispatch(ctx, a, "resolved")
		}
		if err := n.save(a); err != nil {
			return err
		}
	}
	return n.flush(ctx)
}

func (l *LogPart) same(o *LogPart) bool {
	if l == nil || o == nil {
		return l == o
	}
	return l.Count == o.Count && l.Dropped == o.Dropped && l.Latest.Equal(o.Latest) && len(l.Lines) == len(o.Lines) && slices.Equal(l.Facts, o.Facts)
}

// Event sends a one-off alert (a maintenance job that failed).
func (n *Notifier) Event(ctx context.Context, event, title, detail, link string) error {
	if err := n.setup(); err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	now := n.now()
	if link != "" && n.BaseURL != "" && strings.HasPrefix(link, "/") {
		link = n.BaseURL + link
	}
	a := &Alert{Key: event + ":" + now.Format(time.RFC3339Nano), Event: event, Level: n.level(event), Title: title, Detail: detail, Link: link, State: "event", Opened: now, Deliveries: []Delivery{}}
	n.dispatch(ctx, a, "opened")
	return n.save(a)
}

func (n *Notifier) level(event string) string {
	cfg, _ := n.Config.Notify()
	for _, r := range cfg.Rules {
		if r.Event == event {
			return r.Level
		}
	}
	return eventInfo(event).Level
}

// Route returns an event's rule: saved, or the default (its level, every
// channel).
func Route(cfg config.Notify, event string) config.Rule {
	for _, r := range cfg.Rules {
		if r.Event == event {
			return r
		}
	}
	r := config.Rule{Event: event, Level: eventInfo(event).Level, Channels: []string{}}
	for _, c := range cfg.Channels {
		r.Channels = append(r.Channels, c.Kind)
	}
	return r
}

func (n *Notifier) message(a *Alert, what string) Message {
	m := Message{Level: a.Level, Title: a.Title, Body: a.Detail, Link: a.Link, Host: n.Host}
	if what == "resolved" {
		m.Level, m.Title = "info", "Resolved: "+a.Title
		m.Body = "Since " + a.Opened.In(tz.Local()).Format("Mon 2 Jan 15:04") + ". " + a.Detail
	}
	return m
}

// dispatch sends (or holds, or mutes) one alert on its channels.
func (n *Notifier) dispatch(ctx context.Context, a *Alert, what string) {
	cfg, err := n.Config.Notify()
	if err != nil {
		slog.Warn("alerts: notifications.toml", "err", err)
		return
	}
	now := n.now()
	m := n.message(a, what)
	quiet, _ := cfg.Quiet.QuietAt(now)
	paused := cfg.PausedUntil.After(now)
	for _, kind := range Route(cfg, a.Event).Channels {
		ch, ok := cfg.Channel(kind)
		if !ok || !ch.Enabled {
			continue
		}
		d := Delivery{Channel: kind, What: what}
		switch {
		case paused && m.Level != "critical":
			d.Status = "muted"
		case quiet && m.Level != "critical":
			d.Status = "held"
		default:
			n.deliver(ctx, ch, m, &d)
		}
		a.Deliveries = append(a.Deliveries, d)
	}
}

func (n *Notifier) deliver(ctx context.Context, ch config.Channel, m Message, d *Delivery) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	t := n.now()
	d.At = &t
	if err := n.Send(ctx, ch, m); err != nil {
		d.Status, d.Error = "failed", redact(ch, err.Error())
		if d.Tries++; retryAfter(d.Tries) == 0 {
			d.Tries = 0 // that was the last one
		}
		slog.Warn("alerts: send", "channel", ch.Kind, "err", d.Error)
		return
	}
	d.Status, d.Error, d.Tries = "sent", "", 0
}

// flush sends deliveries held for quiet hours once they are over, and tries
// failed ones again (#493). Quiet hours and a pause hold a retry back too,
// unless it's critical; an alert that is over isn't announced any more, only
// that it's resolved.
func (n *Notifier) flush(ctx context.Context) error {
	cfg, err := n.Config.Notify()
	if err != nil {
		return err
	}
	now := n.now()
	quiet, _ := cfg.Quiet.QuietAt(now)
	quiet = quiet || cfg.PausedUntil.After(now)
	held, err := n.query(`SELECT data FROM alerts WHERE data LIKE '%"status":"held"%' OR (last_at > ? AND data LIKE '%"tries":%')`, now.Add(-48*time.Hour).Unix())
	if err != nil {
		return err
	}
	for _, a := range held {
		changed := false
		for i := range a.Deliveries {
			d := &a.Deliveries[i]
			m := n.message(a, d.What)
			retry := d.Status == "failed" && d.Tries > 0
			if !retry && d.Status != "held" || quiet && (!retry || m.Level != "critical") {
				continue
			}
			if retry && d.What == "opened" && a.State == "resolved" {
				d.Tries, changed = 0, true
				continue
			}
			if retry && d.At != nil && now.Before(d.At.Add(retryAfter(d.Tries))) {
				continue
			}
			changed = true
			ch, ok := cfg.Channel(d.Channel)
			if !ok || !ch.Enabled {
				d.Status, d.Error, d.Tries = "failed", "channel removed or turned off", 0
				continue
			}
			n.deliver(ctx, ch, m, d)
		}
		if !changed {
			continue
		}
		if err := n.save(a); err != nil {
			return err
		}
	}
	return nil
}

// Test sends a test message on one channel now (quiet hours and pause
// don't apply), and keeps it in the history.
func (n *Notifier) Test(ctx context.Context, kind string) (*Alert, error) {
	return n.test(ctx, kind, nil)
}

// TestDraft sends a test message to a channel that isn't saved (or not
// as given): first-run setup checks a destination before choosing it.
// Nothing is saved but the test in the history; secrets the draft leaves
// out come from the saved channel of that kind.
func (n *Notifier) TestDraft(ctx context.Context, draft config.Channel) (*Alert, error) {
	return n.test(ctx, draft.Kind, &draft)
}

func (n *Notifier) test(ctx context.Context, kind string, draft *config.Channel) (*Alert, error) {
	if err := n.setup(); err != nil {
		return nil, err
	}
	cfg, err := n.Config.Notify()
	if err != nil {
		return nil, err
	}
	ch, ok := cfg.Channel(kind)
	if draft != nil {
		if ch, err = complete(*draft, ch, true); err != nil {
			return nil, err
		}
	} else if !ok {
		return nil, ErrNoChannel
	}
	now := n.now()
	a := &Alert{Key: "test:" + now.Format(time.RFC3339Nano), Event: "test", Level: "info", Title: "Test message from Packrat",
		Detail: "If you can read this, " + kind + " works. Sent from the Notifications page or pkr notify test.", Link: n.BaseURL, State: "event", Opened: now}
	d := Delivery{Channel: kind, What: "test"}
	n.deliver(ctx, ch, Message{Level: "info", Title: a.Title, Body: a.Detail, Link: a.Link, Host: n.Host}, &d)
	a.Deliveries = []Delivery{d}
	n.mu.Lock()
	defer n.mu.Unlock()
	return a, n.save(a)
}

// ErrNoChannel is a channel that isn't set up.
var ErrNoChannel = errors.New("that channel is not set up")

// Stats are the tiles on the Notifications page.
type Stats struct {
	Open       int        `json:"open"` // not dismissed
	Dismissed  int        `json:"dismissed"`
	OpenWarn   int        `json:"open_warning"`
	OpenCrit   int        `json:"open_critical"`
	SentWeek   int        `json:"sent_week"`
	FailedWeek int        `json:"failed_week"`
	LastSent   *time.Time `json:"last_sent,omitempty"`
	LastVia    string     `json:"last_via,omitempty"`
}

// Stats counts open alerts and this week's deliveries.
func (n *Notifier) Stats() (Stats, error) {
	var s Stats
	if err := n.setup(); err != nil {
		return s, err
	}
	open, err := n.Open()
	if err != nil {
		return s, err
	}
	for _, a := range open {
		if a.Dismissed != nil {
			s.Dismissed++
			continue
		}
		s.Open++
		if a.Level == "critical" {
			s.OpenCrit++
		} else if a.Level == "warning" {
			s.OpenWarn++
		}
	}
	// by delivery time, whenever the alert opened (#239)
	cut := n.now().AddDate(0, 0, -7)
	week, err := n.query(`SELECT data FROM alerts WHERE last_at >= ?`, cut.Unix())
	if err != nil {
		return s, err
	}
	for _, a := range week {
		for _, d := range a.Deliveries {
			if d.At == nil || d.At.Before(cut) {
				continue
			}
			switch d.Status {
			case "sent":
				s.SentWeek++
				if s.LastSent == nil || d.At.After(*s.LastSent) {
					t := *d.At
					s.LastSent, s.LastVia = &t, d.Channel
				}
			case "failed":
				s.FailedWeek++
			}
		}
	}
	return s, nil
}

// ChannelLast is each channel's newest delivery, from the whole history
// (newest first until every kind is found), so unrelated alerts never hide
// it (#240).
func (n *Notifier) ChannelLast(kinds []string) (map[string]Delivery, error) {
	out := map[string]Delivery{}
	if err := n.setup(); err != nil || len(kinds) == 0 {
		return out, err
	}
	rows, err := n.DB.Query(`SELECT data FROM alerts ORDER BY last_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	best := map[string]time.Time{}
	var oldest *time.Time
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		var a Alert
		if err := json.Unmarshal([]byte(d), &a); err != nil {
			return nil, err
		}
		// once every kind has a delivery newer than this alert's newest,
		// older alerts can't change the answer
		la := time.Unix(lastAt(&a), 0).In(tz.Local())
		if oldest != nil && len(out) == len(kinds) && la.Before(*oldest) {
			break
		}
		for _, dl := range a.Deliveries {
			if dl.At == nil || !slices.Contains(kinds, dl.Channel) {
				continue
			}
			if t, ok := best[dl.Channel]; !ok || dl.At.After(t) {
				best[dl.Channel], out[dl.Channel] = *dl.At, dl
			}
		}
		if len(out) == len(kinds) {
			o := time.Time{}
			for _, t := range best {
				if o.IsZero() || t.Before(o) {
					o = t
				}
			}
			oldest = &o
		}
	}
	return out, rows.Err()
}

// Prune drops alerts older than a year (resolved and one-off only).
func (n *Notifier) Prune() error {
	_, err := n.DB.Exec(`DELETE FROM alerts WHERE state != 'open' AND opened < ?`, n.now().AddDate(-1, 0, 0).Unix())
	return err
}

func engineName(e string) string {
	return map[string]string{"zfs": "ZFS", "mdadm": "mdadm", "snapraid": "SnapRAID", "btrfs": "Btrfs"}[e]
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func agoText(d time.Duration) string {
	h := int(d.Hours())
	if h < 48 {
		return fmt.Sprintf("%d h", h)
	}
	return fmt.Sprintf("%d days", h/24)
}

func humanBytes(b int64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB"}
	f := float64(b)
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}

// recordOf finds a pool's managed record (mdadm arrays by UUID: their
// live name can differ).
func recordOf(recs []config.ManagedPool, p inventory.Pool) *config.ManagedPool {
	for i := range recs {
		if recs[i].Is(p.ID, p.Engine, p.UUID) {
			return &recs[i]
		}
	}
	return nil
}

// DiskKey identifies a physical disk across reboots: WWN, else serial,
// else the by-id link, else (last resort) the kernel name.
func DiskKey(d disks.Disk) string {
	for _, k := range []string{d.WWN, d.Serial, d.ByID} {
		if k != "" {
			return k
		}
	}
	return d.Name
}
