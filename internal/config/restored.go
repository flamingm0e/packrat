package config

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/BurntSushi/toml"
)

// Restored is restored.toml: what the restore of a settings backup (Phase
// 18) paused or turned off, until each is resumed or turned on again.
type Restored struct {
	Host   string `toml:"host" json:"host"`     // the NAS it came from
	Backup string `toml:"backup" json:"backup"` // when the backup was made, RFC 3339
	At     string `toml:"at" json:"at"`
	// Paused are plans, jobs and schedules that ran on the old NAS.
	Paused []PausedJob `toml:"paused" json:"paused"`
	// Off is remote access, whose settings wait in /etc/packrat/held.
	Off []HeldAccess `toml:"off" json:"off"`
	// DiskTests: their schedule was restored. maintenance.toml has the
	// pools' too, so its being here doesn't say so.
	DiskTests bool `toml:"disk_tests,omitempty" json:"disk_tests,omitempty"`
}

// PausedJob is a plan, job or schedule to resume.
type PausedJob struct {
	// Kind: snapshot, restic, replication, rsync, rclone, settings,
	// maintenance (Name: the pool's ID, or smart), updates, stack-updates
	// (Name: the stack).
	Kind string `toml:"kind" json:"kind"`
	Name string `toml:"name" json:"name"`
	// Tasks: maintenance, the tasks that were on.
	Tasks []string `toml:"tasks,omitempty" json:"tasks,omitempty"`
}

// HeldAccess is remote access turned off: ddns, wireguard, wg-connection,
// pangolin, proxy.
type HeldAccess struct {
	Kind string `toml:"kind" json:"kind"`
	Name string `toml:"name" json:"name"`
}

// Restored loads restored.toml (nil: nothing was restored, or all of it is
// resumed).
func (s *Store) Restored() (*Restored, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.restored()
}

func (s *Store) restored() (*Restored, error) {
	var c Restored
	if _, err := toml.DecodeFile(s.path("restored.toml"), &c); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("restored.toml: %w", err)
	}
	return &c, nil
}

// UpdateRestored changes restored.toml under the store lock.
func (s *Store) UpdateRestored(change func(*Restored) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.restored()
	if err != nil {
		return err
	}
	if c == nil {
		c = &Restored{}
	}
	if err := change(c); err != nil {
		return err
	}
	return s.write("restored.toml", c, 0o644, "# What a restore of the settings paused or turned off. Written by packratd.\n")
}

// ForceAccounts records accounts and groups as given, replacing those of the
// same name (a restore: they exist on the system already).
func (s *Store) ForceAccounts(put []Account, groups []Group) error {
	return s.UpdateAccounts(func(a []Account, g []Group) ([]Account, []Group, error) {
		for _, p := range put {
			a = replace(a, p, func(x Account) bool { return x.Name == p.Name })
		}
		for _, p := range groups {
			g = replace(g, p, func(x Group) bool { return x.Name == p.Name })
		}
		return a, g, nil
	})
}

func replace[T any](list []T, v T, is func(T) bool) []T {
	for i := range list {
		if is(list[i]) {
			list[i] = v
			return list
		}
	}
	return append(list, v)
}
