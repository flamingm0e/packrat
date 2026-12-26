package config

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"github.com/BurntSushi/toml"
)

// Stacks is stacks.toml: the Docker Compose stacks Packrat manages. They
// are adopted where they are (owner decision 2026-12-05): Packrat records
// the project name and its files, and moves them only when asked (owner,
// 2026-12-22).
type Stacks struct {
	// NoUpdateCheck turns the daily check for newer images off (Phase 17).
	NoUpdateCheck bool    `toml:"no_update_check,omitempty"`
	Stacks        []Stack `toml:"stack"`
}

// Stack is one adopted Compose project.
type Stack struct {
	Name    string   `toml:"name"`  // the Compose project name (-p)
	Dir     string   `toml:"dir"`   // its folder (the project directory)
	Files   []string `toml:"files"` // its compose files, absolute
	Adopted string   `toml:"adopted,omitempty"`
	// Ports Packrat opened in firewalld for it (New stack, #128), as
	// "5001/tcp@public".
	Ports []string `toml:"ports,omitempty"`
	// MovedFrom is the folder it was moved from, still there as it was
	// until someone deletes it.
	MovedFrom string `toml:"moved_from,omitempty"`
	// AutoUpdate: update it by itself in the maintenance window (Phase 17
	// part 3).
	AutoUpdate bool `toml:"auto_update,omitempty"`
}

// Stacks loads stacks.toml (missing: none).
func (s *Store) Stacks() (Stacks, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Stacks
	if _, err := toml.DecodeFile(s.path("stacks.toml"), &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Stacks{}, fmt.Errorf("stacks.toml: %w", err)
	}
	return c, nil
}

const stacksHeader = "# Docker Compose stacks Packrat manages, adopted where they are. Written by packratd.\n# Packrat moves their files only when asked; use the UI or pkr stack.\n"

// SaveStacks replaces stacks.toml.
func (s *Store) SaveStacks(c Stacks) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("stacks.toml", c, 0o644, stacksHeader)
}

// SetUpdateCheck turns the daily check for newer images on or off.
func (s *Store) SetUpdateCheck(on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Stacks
	if _, err := toml.DecodeFile(s.path("stacks.toml"), &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("stacks.toml: %w", err)
	}
	c.NoUpdateCheck = !on
	return s.write("stacks.toml", c, 0o644, stacksHeader)
}

// SetAutoUpdate turns a stack's automatic updates on or off.
func (s *Store) SetAutoUpdate(name string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Stacks
	if _, err := toml.DecodeFile(s.path("stacks.toml"), &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("stacks.toml: %w", err)
	}
	i := slices.IndexFunc(c.Stacks, func(x Stack) bool { return x.Name == name })
	if i < 0 {
		return fmt.Errorf("stacks.toml has no stack %s", name)
	}
	c.Stacks[i].AutoUpdate = on
	return s.write("stacks.toml", c, 0o644, stacksHeader)
}

// PutStacks changes some stacks' records and leaves the others as they
// are: a move job and the Docker page may both be writing. Those in put
// replace the ones of the same name (or are added), those in drop go.
func (s *Store) PutStacks(put []Stack, drop []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Stacks
	if _, err := toml.DecodeFile(s.path("stacks.toml"), &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("stacks.toml: %w", err)
	}
	c.Stacks = slices.DeleteFunc(c.Stacks, func(x Stack) bool { return slices.Contains(drop, x.Name) })
	for _, p := range put {
		if i := slices.IndexFunc(c.Stacks, func(x Stack) bool { return x.Name == p.Name }); i >= 0 {
			c.Stacks[i] = p
		} else {
			c.Stacks = append(c.Stacks, p)
		}
	}
	return s.write("stacks.toml", c, 0o644, stacksHeader)
}
