package config

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Spindown is when idle disks are spun down (Phase 22), in spindown.toml:
// per managed pool, and per disk that is in no pool. Nothing here means
// never.
type Spindown struct {
	Pools []SpindownPool `toml:"pool" json:"pools"`
	Disks []SpindownDisk `toml:"disk" json:"disks"`
}

// SpindownPool is one pool's time; ID is its record's in pools.toml.
type SpindownPool struct {
	ID    string `toml:"id" json:"id"`
	After int    `toml:"after_minutes" json:"after_minutes"`
}

// SpindownDisk is a single disk's time; Disk is its /dev/disk/by-id path.
type SpindownDisk struct {
	Disk  string `toml:"disk" json:"disk"`
	After int    `toml:"after_minutes" json:"after_minutes"`
}

// SpindownTimes are the times to choose from, in minutes; 0 is never.
// Nothing shorter than 10 minutes: starting and stopping wears a disk.
var SpindownTimes = []int{0, 10, 20, 30, 60, 120}

const (
	spindownFile   = "spindown.toml"
	spindownHeader = "# When idle disks are spun down, in minutes without a read or write.\n# Written by packratd from Storage; see pkr pool spindown and pkr disk spindown.\n"
)

// Pool is a pool's time (0: never).
func (s Spindown) Pool(id string) int {
	for _, p := range s.Pools {
		if p.ID == id {
			return p.After
		}
	}
	return 0
}

// Disk is a single disk's time (0: never).
func (s Spindown) Disk(byID string) int {
	for _, d := range s.Disks {
		if d.Disk == byID {
			return d.After
		}
	}
	return 0
}

// Check refuses a time that isn't offered and a disk that isn't named by
// its by-id path.
func (s Spindown) Check() error {
	for _, p := range s.Pools {
		if p.ID == "" || !slices.Contains(SpindownTimes, p.After) {
			return fmt.Errorf("%s: pool %q can't be spun down after %d minutes (0, 10, 20, 30, 60 or 120)", spindownFile, p.ID, p.After)
		}
	}
	for _, d := range s.Disks {
		if !strings.HasPrefix(d.Disk, "/dev/disk/by-id/") || path.Clean(d.Disk) != d.Disk {
			return fmt.Errorf("%s: %q isn't a /dev/disk/by-id path", spindownFile, d.Disk)
		}
		if !slices.Contains(SpindownTimes, d.After) {
			return fmt.Errorf("%s: %s can't be spun down after %d minutes (0, 10, 20, 30, 60 or 120)", spindownFile, d.Disk, d.After)
		}
	}
	return nil
}

// Spindown loads spindown.toml (missing: nothing is spun down).
func (s *Store) Spindown() (Spindown, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.spindown()
}

func (s *Store) spindown() (Spindown, error) {
	var f Spindown
	if _, err := toml.DecodeFile(s.path(spindownFile), &f); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Spindown{}, fmt.Errorf("%s: %w", spindownFile, err)
	}
	if err := f.Check(); err != nil {
		return Spindown{}, err
	}
	return f, nil
}

// SetSpindownPool saves a pool's time; 0 removes it.
func (s *Store) SetSpindownPool(id string, after int) error {
	return s.changeSpindown(func(f *Spindown) {
		f.Pools = slices.DeleteFunc(f.Pools, func(p SpindownPool) bool { return p.ID == id })
		if after != 0 {
			f.Pools = append(f.Pools, SpindownPool{ID: id, After: after})
		}
	})
}

// SetSpindownDisk saves a single disk's time; 0 removes it.
func (s *Store) SetSpindownDisk(byID string, after int) error {
	return s.changeSpindown(func(f *Spindown) {
		f.Disks = slices.DeleteFunc(f.Disks, func(d SpindownDisk) bool { return d.Disk == byID })
		if after != 0 {
			f.Disks = append(f.Disks, SpindownDisk{Disk: byID, After: after})
		}
	})
}

func (s *Store) changeSpindown(change func(*Spindown)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changeSpindownLocked(change)
}

// forgetSpindown drops the time of a pool Packrat lets go of, so it
// doesn't come back if the pool is adopted again. s.mu is held.
func (s *Store) forgetSpindown(id string) error {
	f, err := s.spindown()
	if err != nil || f.Pool(id) == 0 {
		return nil // nothing kept, or a file only a person can put right
	}
	return s.changeSpindownLocked(func(f *Spindown) {
		f.Pools = slices.DeleteFunc(f.Pools, func(p SpindownPool) bool { return p.ID == id })
	})
}

func (s *Store) changeSpindownLocked(change func(*Spindown)) error {
	f, err := s.spindown()
	if err != nil {
		return err
	}
	change(&f)
	if err := f.Check(); err != nil {
		return err
	}
	return s.write(spindownFile, f, 0o644, spindownHeader)
}
