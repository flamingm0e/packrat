package inventory

import (
	"slices"

	"packrat/internal/disks"
)

// RoleSetup is the role of a disk a new pool is being made on.
const RoleSetup = "being set up"

// Setup is a pool being made: its disks are taken, though they carry
// nothing yet that says so.
type Setup struct {
	Pool   string   `json:"pool"`
	Engine string   `json:"engine"`
	Disks  []string `json:"-"` // by-id paths
	// JobID is the job that makes it (0: it takes seconds, without a job).
	JobID        int64   `json:"job_id,omitempty"`
	Progress     float64 `json:"progress"` // 0–100; -1 unknown
	ProgressText string  `json:"progress_text,omitempty"`
}

// Mark returns the inventory with the pool's disks in use. The cached one
// is shared, so it's never changed.
func (s *Setup) Mark(inv *Inventory) *Inventory {
	if s == nil || inv == nil {
		return inv
	}
	c := *inv
	c.Disks = slices.Clone(inv.Disks)
	for i, d := range c.Disks {
		if d.ByID != "" && slices.Contains(s.Disks, d.ByID) {
			c.Disks[i].Usage = &disks.Usage{Pool: s.Pool, Engine: s.Engine, Role: RoleSetup}
		}
	}
	// A new array runs before Packrat has recorded it: it's this pool.
	for _, p := range inv.Pools {
		if p.Engine != "mdadm" || s.Engine != "mdadm" || p.UUID == "" || len(p.Members) == 0 || slices.ContainsFunc(p.Members, func(m Member) bool {
			return !slices.ContainsFunc(c.Disks, func(d disks.Disk) bool { return d.Name == m.Disk && slices.Contains(s.Disks, d.ByID) })
		}) {
			continue
		}
		return c.Rename(map[string]Recorded{p.UUID: {Name: s.Pool}})
	}
	return &c
}
