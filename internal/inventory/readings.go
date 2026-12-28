package inventory

import (
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"packrat/internal/disks"
)

// KV keeps a little state between restarts (packrat.db).
type KV interface {
	Value(k string) (string, error)
	SetValue(k, v string) error
}

// readings are what each disk's SMART, and each SnapRAID array's content
// file, last said (Phase 22): a sleeping disk isn't woken to look, so its
// page shows these, with their time, and a disk that needs watching still
// does while it sleeps.
type readings struct {
	mu    sync.Mutex
	disks map[string]*reading // by by-id path
	syncs map[string]*synced  // by pool ID
}

type reading struct {
	smart *disks.SMART // nil: nothing known
	saved time.Time    // the ReadAt that is in the database
}

type synced struct{ at, saved time.Time }

// saveEvery: readings go to the database this often, and when their disk
// falls asleep.
const saveEvery = time.Hour

func (r *readings) disk(kv KV, byID string) *reading {
	if r.disks == nil {
		r.disks = map[string]*reading{}
	}
	d := r.disks[byID]
	if d == nil {
		d = &reading{}
		r.disks[byID] = d
		if kv != nil {
			if v, err := kv.Value("smart:" + byID); err == nil && v != "" {
				s := &disks.SMART{}
				if json.Unmarshal([]byte(v), s) == nil && s.ReadAt != nil {
					d.smart, d.saved = s, *s.ReadAt
				}
			}
		}
	}
	return d
}

func (d *reading) save(kv KV, byID string) {
	if kv == nil || d.smart == nil || d.smart.ReadAt.Equal(d.saved) {
		return
	}
	b, err := json.Marshal(d.smart)
	if err == nil {
		err = kv.SetValue("smart:"+byID, string(b))
	}
	if err != nil {
		slog.Warn("keeping a disk's SMART readings", "disk", byID, "err", err)
		return
	}
	d.saved = *d.smart.ReadAt
}

// keep remembers one reading, unless it says nothing.
func (r *readings) keep(kv KV, byID string, s *disks.SMART) {
	if byID == "" || s == nil || s.Standby || !s.Available || s.Error != "" || s.ReadAt == nil {
		return
	}
	d := r.disk(kv, byID)
	if d.smart != nil && s.ReadAt.Before(*d.smart.ReadAt) {
		return // a look that began before a newer one
	}
	d.smart = s
	if s.ReadAt.Sub(d.saved) >= saveEvery {
		d.save(kv, byID)
	}
}

// use remembers what the awake disks of a new inventory say, and gives the
// sleeping ones what they said last.
func (r *readings) use(kv KV, inv *Inventory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range inv.Disks {
		d := &inv.Disks[i]
		if d.SMART == nil || d.ByID == "" {
			continue
		}
		if !d.SMART.Standby {
			r.keep(kv, d.ByID, d.SMART)
			continue
		}
		k := r.disk(kv, d.ByID)
		if k.smart == nil {
			continue
		}
		k.save(kv, d.ByID)
		d.SMART.Last = k.smart
		d.SMART.Health = k.smart.Health
		d.SMART.Notes = append(append([]string{}, k.smart.Notes...), d.SMART.Notes...)
	}
	for i := range inv.Pools {
		if p := &inv.Pools[i]; p.Engine == "snapraid" {
			r.sync(kv, p, inv.asleep(*p), inv.CollectedAt)
		}
	}
}

// sync keeps when an array's content file last changed, and says it while
// every disk holding one sleeps: nothing can have synced since.
func (r *readings) sync(kv KV, p *Pool, asleep bool, now time.Time) {
	if r.syncs == nil {
		r.syncs = map[string]*synced{}
	}
	s := r.syncs[p.ID]
	if s == nil {
		s = &synced{}
		r.syncs[p.ID] = s
		if kv != nil {
			if v, err := kv.Value("synced:" + p.ID); err == nil && v != "" {
				if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
					s.at, s.saved = t, t
				}
			}
		}
	}
	if p.LastSync != nil {
		s.at = *p.LastSync
		if kv != nil && !s.at.Equal(s.saved) {
			if err := kv.SetValue("synced:"+p.ID, s.at.Format(time.RFC3339Nano)); err == nil {
				s.saved = s.at
			}
		}
		return
	}
	if !asleep {
		s.at = time.Time{} // its disks are awake and say nothing: never synced
	}
	if s.at.IsZero() {
		return
	}
	at := s.at
	p.LastSync = &at
	for i := range p.Facts {
		if p.Facts[i].Label == "Last sync" {
			p.Facts[i].Value = ago(now.Sub(at)) + " (content file updated)"
		}
	}
}

// asleep: a disk of the pool is spun down.
func (inv *Inventory) asleep(p Pool) bool {
	for _, m := range p.Members {
		if d, ok := disks.Find(inv.Disks, m.Disk); ok && m.Disk != "" && d.SMART != nil && d.SMART.Standby {
			return true
		}
	}
	return false
}

// KeepSMART remembers a reading made outside a collection (just before a
// disk is spun down, or after waking it to read it).
func (s *Service) KeepSMART(byID string, sm *disks.SMART) {
	s.readings.mu.Lock()
	defer s.readings.mu.Unlock()
	s.readings.keep(s.KV, byID, sm)
	if d := s.readings.disk(s.KV, byID); d.smart == sm {
		d.save(s.KV, byID)
	}
}

// LastSMART is when a disk's SMART was last read (zero: not known).
func (s *Service) LastSMART(byID string) time.Time {
	s.readings.mu.Lock()
	defer s.readings.mu.Unlock()
	if d := s.readings.disk(s.KV, byID); d.smart != nil {
		return *d.smart.ReadAt
	}
	return time.Time{}
}

// Look makes the next Get collect afresh, as Invalidate does, without
// reading the labels of stopped pools again: a disk's power state changed,
// nothing on it.
func (s *Service) Look() {
	s.mu.Lock()
	s.last, s.flight = nil, nil
	s.mu.Unlock()
}
