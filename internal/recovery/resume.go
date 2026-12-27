package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"packrat/internal/config"
	"packrat/internal/ddns"
	"packrat/internal/jobs"
	"packrat/internal/pangolin"
	"packrat/internal/proxy"
	"packrat/internal/restic"
	"packrat/internal/wireguard"
)

// Access are the managers that turn remote access on again.
type Access struct {
	DDNS      *ddns.Manager
	WireGuard *wireguard.Manager
	Pangolin  *pangolin.Manager
	Proxy     *proxy.Manager
}

// Pending is something paused or turned off, as the result page lists it.
type Pending struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Title string `json:"title"`
	// Waits is why it can't be resumed yet.
	Waits string `json:"waits,omitempty"`
}

// Status is where a restore stands.
type Status struct {
	Loaded   *Info     `json:"loaded,omitempty"` // a backup is unpacked here
	Progress *Progress `json:"progress,omitempty"`
	// Host and Backup: what was restored last ("" none).
	Host   string    `json:"host,omitempty"`
	Backup string    `json:"backup,omitempty"`
	Paused []Pending `json:"paused"`
	Off    []Pending `json:"off"`
	// Waiting is what isn't restored yet, because a pool isn't here.
	Waiting []Item `json:"waiting"`
	// Network is the old NAS's, to set by hand.
	Network []restic.MachinePort `json:"network"`
	Stacks  []string             `json:"stacks"` // listed, not started
	Locked  []string             `json:"locked"` // datasets
	// Tailscale: the old NAS used it.
	Tailscale bool `json:"tailscale,omitempty"`
}

var kindTitles = map[string]string{"snapshot": "Snapshot plan", "restic": "Backup plan", "replication": "Replication plan", "rsync": "Sync job", "rclone": "Sync job",
	"bisync": "Two-way sync", "settings": "Backup of this NAS's settings", "maintenance": "Maintenance", "smart": "Disk tests", "updates": "Automatic updates",
	"stack-updates": "Automatic updates of the stack", "wg-connection": "WireGuard connection"}

func title(kind, name string) string {
	t := kindTitles[kind]
	switch {
	case t == "":
		return name
	case kind == "smart" || kind == "updates" || kind == "settings":
		return t
	}
	return t + " " + name
}

// Status reads where the restore stands. It changes nothing.
func (m *Manager) Status(ctx context.Context) (*Status, error) {
	st := &Status{Paused: []Pending{}, Off: []Pending{}, Waiting: []Item{}, Network: []restic.MachinePort{}, Stacks: []string{}, Locked: []string{}}
	var err error
	if st.Progress, err = m.Progress(); err != nil {
		return nil, err
	}
	rec, err := m.Store.Restored()
	if err != nil {
		return nil, err
	}
	inv, err := m.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	if rec != nil {
		st.Host, st.Backup = rec.Host, rec.Backup
		for _, p := range rec.Paused {
			x := Pending{Kind: p.Kind, Name: p.Name, Title: title(p.Kind, p.Name)}
			if p.Kind == "maintenance" {
				pools, _ := m.Store.Pools()
				i := slices.IndexFunc(pools, func(q config.ManagedPool) bool { return q.ID == p.Name })
				if i < 0 {
					x.Waits = "Waits for " + p.Name[strings.IndexByte(p.Name, '-')+1:]
				} else {
					x.Title = title(p.Kind, pools[i].Name)
				}
			}
			st.Paused = append(st.Paused, x)
		}
		for _, o := range rec.Off {
			st.Off = append(st.Off, Pending{Kind: o.Kind, Name: o.Name, Title: title(o.Kind, o.Name)})
		}
		for _, p := range inv.Pools {
			st.Locked = append(st.Locked, p.Locked...)
		}
	}
	b, err := m.backup()
	if errors.Is(err, ErrInput) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	st.Loaded, st.Network = &b.Info, append(st.Network, b.Machine.Network...)
	st.Tailscale = slices.ContainsFunc(b.Machine.Network, func(p restic.MachinePort) bool { return strings.HasPrefix(p.Name, "tailscale") })
	if rec == nil {
		return st, nil
	}
	if s, err := m.Store.Stacks(); err == nil {
		old, _ := b.Store.Stacks()
		for _, x := range s.Stacks {
			if slices.ContainsFunc(old.Stacks, func(o config.Stack) bool { return o.Name == x.Name }) {
				st.Stacks = append(st.Stacks, x.Name)
			}
		}
	}
	h, err := m.here(ctx)
	if err != nil {
		return nil, err
	}
	h.Ran = true
	var c Choices
	readJSON(m.Dir+"/choices.json", &c) //nolint:errcheck // none: nothing left out
	r, err := MakeReview(b, h, c)
	if err != nil {
		return nil, err
	}
	for _, g := range r.Groups {
		for _, i := range g.Items {
			if i.State == Waits || i.State == Missing {
				st.Waiting = append(st.Waiting, i)
			}
		}
	}
	return st, nil
}

// Resume sets paused plans, jobs and schedules going again: these, or with
// none named all that can. It says what it resumed.
func (m *Manager) Resume(ctx context.Context, which []config.PausedJob) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.idle(); err != nil {
		return nil, err
	}
	rec, err := m.Store.Restored()
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, inputErr("nothing is paused")
	}
	all := len(which) == 0
	did := []string{}
	var errs []error
	for _, p := range rec.Paused {
		if !all && !slices.ContainsFunc(which, func(w config.PausedJob) bool { return w.Kind == p.Kind && w.Name == p.Name }) {
			continue
		}
		waits, err := m.resume(p)
		if waits && all {
			continue
		}
		if err == nil {
			err = m.Store.UpdateRestored(func(r *config.Restored) error {
				r.Paused = slices.DeleteFunc(r.Paused, func(x config.PausedJob) bool { return x.Kind == p.Kind && x.Name == p.Name })
				return nil
			})
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", title(p.Kind, p.Name), err))
			continue
		}
		name := p.Name
		if p.Kind == "maintenance" {
			pools, _ := m.Store.Pools()
			if i := slices.IndexFunc(pools, func(q config.ManagedPool) bool { return q.ID == p.Name }); i >= 0 {
				name = pools[i].Name
			}
		}
		did = append(did, title(p.Kind, name))
	}
	if !all && len(did) == 0 && len(errs) == 0 {
		return nil, inputErr("that isn't paused by a restore")
	}
	return did, errors.Join(errs...)
}

// resume turns one on; waits: its pool isn't here.
func (m *Manager) resume(p config.PausedJob) (waits bool, err error) {
	found := false
	on := func(name string, enabled *bool) {
		if name == p.Name {
			*enabled, found = true, true
		}
	}
	switch p.Kind {
	case "snapshot", "restic", "replication":
		err = m.Store.UpdateBackups(func(c *config.Backups) (bool, error) {
			switch p.Kind {
			case "snapshot":
				for i := range c.Snapshots {
					on(c.Snapshots[i].Name, &c.Snapshots[i].Enabled)
				}
			case "restic":
				for i := range c.Restic {
					on(c.Restic[i].Name, &c.Restic[i].Enabled)
				}
			default:
				for i := range c.Replication {
					on(c.Replication[i].Name, &c.Replication[i].Enabled)
				}
			}
			return found, nil
		})
	case "rsync", "rclone", "bisync":
		err = m.Store.UpdateSyncs(func(c *config.Syncs) (bool, error) {
			for i := range c.Rsync {
				if p.Kind == "rsync" {
					on(c.Rsync[i].Name, &c.Rsync[i].Enabled)
				}
			}
			for i := range c.Rclone {
				if p.Kind != "rsync" {
					on(c.Rclone[i].Name, &c.Rclone[i].Enabled)
				}
			}
			return found, nil
		})
	case "settings":
		var s config.SettingsBackup
		b, err := os.ReadFile(m.held(heldSettings))
		if err == nil {
			err = json.Unmarshal(b, &s)
		}
		if err != nil {
			return false, err
		}
		links, err := m.Store.Systems()
		if err != nil {
			return false, err
		}
		err = m.Store.UpdateBackups(func(c *config.Backups) (bool, error) {
			if c.Settings != nil {
				return false, nil // set up here meanwhile
			}
			s.Repositories = slices.DeleteFunc(s.Repositories, func(r string) bool { _, ok := c.Repo(r); return !ok })
			var gone []string
			s.Systems = slices.DeleteFunc(s.Systems, func(x config.SettingsSystem) bool {
				if slices.ContainsFunc(links.Links, func(l config.SystemLink) bool { return l.Name == x.Name }) {
					return false
				}
				gone = append(gone, x.Name)
				return true
			})
			if len(s.Repositories)+len(s.Systems) == 0 {
				if len(gone) > 0 {
					return false, inputErr("link %s again first", strings.Join(gone, ", "))
				}
				return false, inputErr("the repository it goes to isn't here")
			}
			c.Settings = &s
			return true, nil
		})
		if err != nil {
			return errors.Is(err, ErrInput), err
		}
		return false, os.Remove(m.held(heldSettings))
	case "maintenance", "smart":
		if p.Kind == "maintenance" {
			pools, err := m.Store.Pools()
			if err != nil {
				return false, err
			}
			if !slices.ContainsFunc(pools, func(q config.ManagedPool) bool { return q.ID == p.Name }) {
				return true, inputErr("its pool isn't here")
			}
		}
		c, err := m.Store.Maintenance()
		if err != nil {
			return false, err
		}
		if p.Kind == "smart" {
			c.SMART.Short.Enabled = c.SMART.Short.Enabled || slices.Contains(p.Tasks, "short")
			c.SMART.Long.Enabled = c.SMART.Long.Enabled || slices.Contains(p.Tasks, "long")
		}
		for i := range c.Pools {
			for k := range c.Pools[i].Tasks {
				t := &c.Pools[i].Tasks[k]
				if c.Pools[i].ID == p.Name && slices.Contains(p.Tasks, t.Task) {
					t.Enabled = true
				}
			}
		}
		return false, m.Store.SaveMaintenance(c)
	case "updates":
		u, err := m.Store.Updates()
		if err != nil {
			return false, err
		}
		if slices.Contains(p.Tasks, "security") {
			yes := true
			u.AutoSecurity = &yes
		}
		u.AutoPackrat = u.AutoPackrat || slices.Contains(p.Tasks, "packrat")
		return false, m.Store.SaveUpdates(u)
	case "stack-updates":
		return false, m.Store.SetAutoUpdate(p.Name, true)
	default:
		return false, fmt.Errorf("unknown kind %q", p.Kind)
	}
	// one that was deleted meanwhile has nothing to resume
	return false, err
}

// TurnOn turns remote access on again, all or the kinds named. confirmed is
// the person's word that the old NAS is off or no longer has these settings.
func (m *Manager) TurnOn(ctx context.Context, which []config.HeldAccess, confirmed bool, user string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.idle(); err != nil {
		return nil, err
	}
	if !confirmed {
		return nil, inputErr("first make sure the old NAS is off, or no longer has these settings: both would answer to the same names and keys")
	}
	rec, err := m.Store.Restored()
	if err != nil {
		return nil, err
	}
	if rec == nil || len(rec.Off) == 0 {
		return nil, inputErr("nothing is turned off")
	}
	did := []string{}
	var errs []error
	for _, o := range rec.Off {
		if len(which) > 0 && !slices.Contains(which, o) {
			continue
		}
		err := m.turnOn(ctx, o, user)
		if err == nil {
			err = m.Store.UpdateRestored(func(r *config.Restored) error {
				r.Off = slices.DeleteFunc(r.Off, func(x config.HeldAccess) bool { return x == o })
				return nil
			})
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", title(o.Kind, o.Name), trim(err)))
			continue
		}
		t := title(o.Kind, o.Name)
		if o.Kind == "wg-connection" {
			// it comes up as any new connection does: with the rollback
			t += " (keep it within 60 seconds under Network, or with pkr wireguard keep " + o.Name + ": otherwise it's taken down again)"
		}
		did = append(did, t)
	}
	return did, errors.Join(errs...)
}

func (m *Manager) load(name string) (h heldAccess, err error) {
	b, err := os.ReadFile(m.held(name))
	if err == nil {
		err = json.Unmarshal(b, &h)
	}
	return h, err
}

func (m *Manager) turnOn(ctx context.Context, o config.HeldAccess, user string) error {
	switch o.Kind {
	case "replication", "bisync":
		_, err := m.resume(config.PausedJob{Kind: o.Kind, Name: o.Name})
		return err
	case "ddns":
		h, err := m.load(heldDDNS)
		if err != nil {
			return err
		}
		q := ddns.Request{Provider: h.DDNS.Provider, Name: h.DDNS.Name, Token: h.Secret}
		if q.Provider == "url" {
			q.Token, q.URL = "", h.Secret
		}
		if _, err := m.Access.DDNS.Set(ctx, q); err != nil {
			return err
		}
		return os.Remove(m.held(heldDDNS))
	case "wireguard":
		h, err := m.load(heldWG)
		if err != nil {
			return err
		}
		w := h.WireGuard
		q := wireguard.Request{Action: "setup", Port: w.Port, Network: w.Network, ReachLAN: w.ReachLAN, Endpoint: w.Endpoint, Keep: &wireguard.Kept{Peers: w.Peers, Private: h.Secret}}
		pl, err := m.Access.WireGuard.PlanChange(ctx, q)
		if err != nil {
			return err
		}
		q.Revision = pl.Revision
		if _, err := m.Access.WireGuard.Apply(ctx, q, user); err != nil {
			return err
		}
		return os.Remove(m.held(heldWG))
	case "wg-connection":
		q := wireguard.ConnRequest{Action: "up", Name: o.Name}
		pl, err := m.Access.WireGuard.PlanConnection(ctx, q)
		if err != nil {
			return err
		}
		q.Revision = pl.Revision
		_, err = m.Access.WireGuard.ApplyConnection(ctx, q, user)
		return err
	case "pangolin":
		h, err := m.load(heldPangolin)
		if err != nil {
			return err
		}
		apply := func(q pangolin.Request) error {
			pl, err := m.Access.Pangolin.PlanChange(ctx, q)
			if err != nil {
				return err
			}
			q.Revision = pl.Revision
			_, err = m.Access.Pangolin.Apply(ctx, q, user)
			return err
		}
		if err := apply(pangolin.Request{Action: "connect", Endpoint: h.Pangolin.Endpoint, NewtID: h.Pangolin.NewtID, Secret: h.Secret}); err != nil {
			return err
		}
		if a := h.Pangolin.API; a != nil && h.APIKey != "" {
			if err := apply(pangolin.Request{Action: "key", APIURL: a.URL, Org: a.Org, APIKey: h.APIKey}); err != nil {
				return fmt.Errorf("the tunnel is on, but its API key wasn't taken: %w", err)
			}
		}
		return os.Remove(m.held(heldPangolin))
	case "proxy":
		q := proxy.Request{Action: "on"}
		_, err := os.Stat(m.held(heldPKI))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		q.KeepPKI = err == nil
		pl, err := m.Access.Proxy.PlanChange(ctx, q)
		if err != nil {
			return err
		}
		q.Revision = pl.Revision
		_, err = m.Access.Proxy.Apply(ctx, q, user)
		return err
	}
	return fmt.Errorf("unknown kind %q", o.Kind)
}

// Again goes on with what waited, with the choices made before.
func (m *Manager) Again(ctx context.Context, user string) (*jobs.Job, error) {
	var c Choices
	if err := readJSON(path.Join(m.Dir, "choices.json"), &c); err != nil {
		return nil, inputErr("no restore was started")
	}
	r, err := m.Review(ctx, c)
	if err != nil {
		return nil, err
	}
	return m.Start(ctx, c, r.Revision, user)
}

var _ jobs.Recoverer = (*Manager)(nil)

// Close drops the unpacked backup once nothing waits for it. What is paused
// or turned off keeps its own files.
func (m *Manager) Close(ctx context.Context) error {
	st, err := m.Status(ctx)
	if err != nil {
		return err
	}
	if st.Loaded == nil || st.Progress == nil || !st.Progress.Over || len(st.Waiting) > 0 || len(st.Progress.Problems) > 0 {
		return nil
	}
	return m.Forget()
}
