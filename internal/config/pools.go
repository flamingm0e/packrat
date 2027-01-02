package config

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// ManagedPool is a pool Packrat is responsible for (pools.toml). Pools
// that are not listed are only watched, never maintained.
type ManagedPool struct {
	ID     string    `toml:"id" json:"id"` // inventory pool ID (engine-name)
	Name   string    `toml:"name" json:"name"`
	Engine string    `toml:"engine" json:"engine"`
	How    string    `toml:"how" json:"how"` // adopted | imported | created
	Since  time.Time `toml:"since" json:"since"`
	By     string    `toml:"by" json:"by"`
	Alerts bool      `toml:"alerts" json:"alerts"`
	// Maintenance: packrat (Packrat schedules it), waiting (until the old
	// schedules are disabled; never two schedulers), read-only (imported
	// read-only first: until it's read-write), off.
	Maintenance string `toml:"maintenance" json:"maintenance"`
	UUID        string `toml:"uuid,omitempty" json:"uuid,omitempty"`   // mdadm
	Mount       string `toml:"mount,omitempty" json:"mount,omitempty"` // mdadm import, SnapRAID pooled mount
	// ParityReadOnly: SnapRAID parity disks were mounted read-only on
	// import; maintenance remounts them read-write before the first sync.
	ParityReadOnly bool `toml:"parity_read_only,omitempty" json:"parity_read_only,omitempty"`
	// Disks are a SnapRAID array's mount points and the filesystem UUID
	// expected on each: maintenance refuses to run when another
	// filesystem is mounted there.
	Disks []PoolDisk `toml:"disk,omitempty" json:"disks,omitempty"`
	// Disabled lists the old schedules Packrat turned off, so "Stop
	// managing" can turn them back on.
	Disabled []DisabledSchedule `toml:"disabled_schedule,omitempty" json:"disabled_schedules,omitempty"`
}

// Is reports whether this is the record of the pool with that ID, engine
// and UUID. An mdadm array's and a Btrfs filesystem's UUID decides when both
// are known: the kernel can swap md126 and md127 at a restart, so an ID made
// from the name can come to mean another array.
func (r ManagedPool) Is(id, engine, uuid string) bool {
	if (engine == "mdadm" || engine == "btrfs") && r.Engine == engine && r.UUID != "" && uuid != "" {
		return strings.EqualFold(r.UUID, uuid)
	}
	return r.ID == id
}

// PoolDisk is one disk of a pool: where it is mounted and what it is.
type PoolDisk struct {
	Label string `toml:"label" json:"label"` // data disk d1, parity 1
	Dir   string `toml:"dir" json:"dir"`
	UUID  string `toml:"uuid" json:"uuid"`
	// Rebuilding: a SnapRAID disk whose rebuild from parity hasn't ended
	// well (yet). No sync runs by itself meanwhile.
	Rebuilding bool `toml:"rebuilding,omitempty" json:"rebuilding,omitempty"`
}

// DisabledSchedule is one old schedule entry Packrat turned off.
type DisabledSchedule struct {
	Kind   string `toml:"kind" json:"kind"`                         // cron | timer
	File   string `toml:"file" json:"file"`                         // cron file, or the timer unit
	Text   string `toml:"text" json:"text"`                         // the original line
	Backup string `toml:"backup,omitempty" json:"backup,omitempty"` // copy of the file before the change
	// Engine and Pool say which pools the schedule covered: Pool "" means
	// every pool of the engine (a shared timer or script).
	Engine string `toml:"engine,omitempty" json:"engine,omitempty"`
	Pool   string `toml:"pool,omitempty" json:"pool,omitempty"`
}

// Shared reports whether a disabled schedule covered every pool of an
// engine, not just its owner. Records from before Engine was kept: a
// timer without an instance ("@pool") is taken as shared.
func (d DisabledSchedule) Shared(owner ManagedPool) (engine string, shared bool) {
	if d.Engine != "" {
		return d.Engine, d.Pool == ""
	}
	return owner.Engine, d.Kind == "timer" && !strings.Contains(d.File, "@")
}

type poolsFile struct {
	Pools []ManagedPool `toml:"pool"`
}

// Pools loads pools.toml (missing = none managed yet).
func (s *Store) Pools() ([]ManagedPool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pools()
}

func (s *Store) pools() ([]ManagedPool, error) {
	var f poolsFile
	if _, err := toml.DecodeFile(s.path("pools.toml"), &f); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("pools.toml: %w", err)
	}
	return f.Pools, nil
}

// SavePool adds a managed pool or replaces the one with the same ID.
func (s *Store) SavePool(p ManagedPool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ps, err := s.pools()
	if err != nil {
		return err
	}
	done := false
	for i := range ps {
		if ps[i].ID == p.ID {
			ps[i], done = p, true
		}
	}
	if !done {
		ps = append(ps, p)
	}
	return s.write("pools.toml", poolsFile{ps}, 0o644, "# Pools Packrat manages. Written by packratd; use the UI or pkr.\n")
}

// RemovePool forgets a managed pool. It does nothing to the pool itself.
func (s *Store) RemovePool(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ps, err := s.pools()
	if err != nil {
		return err
	}
	out := ps[:0]
	for _, p := range ps {
		if p.ID != id {
			out = append(out, p)
		}
	}
	if err := s.write("pools.toml", poolsFile{out}, 0o644, "# Pools Packrat manages. Written by packratd; use the UI or pkr.\n"); err != nil {
		return err
	}
	return s.forgetSpindown(id)
}
