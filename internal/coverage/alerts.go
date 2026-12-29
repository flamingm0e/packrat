package coverage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"packrat/internal/config"
)

// Alert is something that was covered and no longer is.
type Alert struct {
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

// memory is what the check knew last time, kept over restarts.
type memory struct {
	// Covered: the items that had a copy once.
	Covered []string         `json:"covered"`
	Alerts  map[string]Alert `json:"alerts"`
}

const (
	memoryKey = "coverage"
	// The check's warnings wait this long after packratd starts, so runs
	// missed while the NAS was off can catch up first, and are worked out
	// again this often.
	settle = time.Hour
	again  = 30 * time.Minute
)

// Alerts is what's worth a warning (Q53), by key: an item that had a copy off
// its pool and has none now, or a plan whose copies are overdue. What never
// had a copy is only shown.
func (m *Manager) Alerts(ctx context.Context) map[string]Alert {
	m.mu.Lock()
	defer m.mu.Unlock()
	var mem memory
	if s, err := m.KV.Value(memoryKey); err == nil && s != "" {
		json.Unmarshal([]byte(s), &mem) //nolint:errcheck // starts over
	}
	now := m.now()
	if m.started.IsZero() {
		m.started = now
	}
	if now.Sub(m.started) < settle || now.Sub(m.checked) < again {
		return mem.Alerts
	}
	v, err := m.Read(ctx, false)
	if err != nil || len(v.Problems) > 0 {
		return mem.Alerts // can't tell now: nothing changes
	}
	m.checked = now
	next := memory{Covered: []string{}, Alerts: map[string]Alert{}}
	late := map[string][]string{}
	for _, i := range v.Items {
		was := slices.Contains(mem.Covered, i.ID)
		if i.State == "ok" || i.State == "late" || was {
			next.Covered = append(next.Covered, i.ID)
		}
		switch {
		case i.State == "unknown":
			if a, ok := mem.Alerts[i.ID]; ok {
				next.Alerts[i.ID] = a
			}
		case i.State == "bad" && was:
			next.Alerts[i.ID] = Alert{Title: "The " + i.Kind + " " + i.Name + " has no copy off its pool any more", Detail: i.Verdict + ". " + i.Summary + "."}
		}
		for _, p := range i.late {
			late[p] = append(late[p], i.Name)
		}
	}
	// a dataset of a pool that isn't running is still remembered
	for _, id := range mem.Covered {
		kind, name, _ := strings.Cut(id, ":")
		pool, _, _ := strings.Cut(name, "/")
		if (kind == "dataset" || kind == "volume") && slices.Contains(v.down, pool) {
			next.Covered = append(next.Covered, id)
			if a, ok := mem.Alerts[id]; ok {
				next.Alerts[id] = a
			}
		}
	}
	for p, names := range late {
		_, plan, _ := strings.Cut(p, "-")
		if name, ok := strings.CutPrefix(p, "restic-copy."); ok {
			last, _ := m.LastCopy(p, "restic-copy")
			why := "Its last good run was " + days(now.Sub(last.At)) + " ago"
			if now.Sub(last.At) <= Late { // it runs, but there is nothing new to copy
				why = "It runs, but the backups it holds are old"
			}
			next.Alerts[p] = Alert{Title: "The second copy " + name + " is overdue", Detail: why + ". It copies " + and(names) + "."}
			continue
		}
		task := map[string]string{"restic": "restic", "repl": "replication", "rsync": "rsync"}[strings.SplitN(p, "-", 2)[0]]
		last, _ := m.LastCopy(p, task)
		next.Alerts[p] = Alert{Title: "The copies " + plan + " makes are overdue",
			Detail: fmt.Sprintf("Its last good run was %s ago. It copies %s.", days(now.Sub(last.At)), and(names))}
	}
	if b, err := json.Marshal(next); err == nil {
		m.KV.SetValue(memoryKey, string(b)) //nolint:errcheck // worked out again next time
	}
	return next.Alerts
}

// Mark is a change of the check's own marks: an item that needs no copy, or a
// destination away from this NAS's building.
type Mark struct {
	Item        string `json:"item,omitempty"`
	Needed      *bool  `json:"needed,omitempty"`
	Destination string `json:"destination,omitempty"`
	Offsite     *bool  `json:"offsite,omitempty"`
}

// Set saves a mark.
func (m *Manager) Set(ctx context.Context, q Mark) error {
	if (q.Item == "" || q.Needed == nil) == (q.Destination == "" || q.Offsite == nil) {
		return fmt.Errorf("%w: give an item and needed, or a destination and offsite", ErrInput)
	}
	v, err := m.Read(ctx, false)
	if err != nil {
		return err
	}
	if q.Item != "" && !slices.ContainsFunc(v.Items, func(i Item) bool { return i.ID == q.Item }) {
		return fmt.Errorf("%w: there is no %s here", ErrInput, q.Item)
	}
	if q.Destination != "" {
		i := slices.IndexFunc(v.Destinations, func(d Dest) bool { return d.ID == q.Destination })
		if i < 0 {
			return fmt.Errorf("%w: no plan or job copies to %s", ErrInput, q.Destination)
		}
		if v.Destinations[i].Here {
			return fmt.Errorf("%w: %s is on this NAS, so it can't be offsite", ErrInput, v.Destinations[i].Name)
		}
	}
	err = m.Store.UpdateBackups(func(b *config.Backups) (bool, error) {
		c := &b.Coverage
		if q.Item != "" {
			c.NotNeeded = slices.DeleteFunc(c.NotNeeded, func(x string) bool { return x == q.Item })
			if !*q.Needed {
				c.NotNeeded = append(c.NotNeeded, q.Item)
			}
			return true, nil
		}
		if c.Offsite == nil {
			c.Offsite = map[string]bool{}
		}
		c.Offsite[q.Destination] = *q.Offsite
		return true, nil
	})
	m.mu.Lock()
	m.checked = time.Time{} // the warnings follow
	m.mu.Unlock()
	return err
}
