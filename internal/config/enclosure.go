package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
)

// Enclosure is where each disk sits (owner, 2026-12-17): a layout the
// admin draws once, in enclosure.toml, so Storage › Disks and pkr
// enclosure show every disk in its bay. Groups are the rows of bays
// (Front, M.2, a shelf); a slot holds one disk, by its /dev/disk/by-id
// path, or none. A disk that is pulled stays in its slot: what shows it
// knows the disk is missing.
type Enclosure struct {
	// Name is what the layout is called ("A layout of my own").
	Name string `toml:"name" json:"name"`
	// Model is the known case this layout is (owner, 2026-12-18), "" for a
	// layout of one's own: a case that has a drawing is drawn as the case,
	// each disk in its real bay. It must have the case's groups and bays;
	// their labels and disks are the admin's.
	Model string `toml:"model,omitempty" json:"model,omitempty"`
	// Rack is a 10-inch rack the admin built (owner, 2026-12-19), nil for
	// any other layout: its groups are then the rack's, one per module with
	// bays, and it is drawn from the rack. Labels and disks are the
	// admin's.
	Rack   *EnclosureRack   `toml:"rack,omitempty" json:"rack,omitempty"`
	Groups []EnclosureGroup `toml:"group" json:"groups"`
}

// EnclosureGroup is one set of bays, drawn Columns to a row.
type EnclosureGroup struct {
	Label   string          `toml:"label" json:"label"`
	Columns int             `toml:"columns" json:"columns"`
	Slots   []EnclosureSlot `toml:"slot" json:"slots"`
}

// EnclosureSlot is one bay. Disk is /dev/disk/by-id/…, or "" when the bay
// is empty.
type EnclosureSlot struct {
	Label string `toml:"label" json:"label"`
	Disk  string `toml:"disk" json:"disk"`
}

// ErrEnclosure is an enclosure that doesn't check out.
var ErrEnclosure = errors.New("enclosure")

const (
	enclosureFile   = "enclosure.toml"
	enclosureHeader = "# Where each disk sits: the bays of this NAS, each with the disk in it.\n# Written by packratd from Storage › Disks; see pkr enclosure.\n"
	// EnclosureByID is what a slot's disk starts with.
	EnclosureByID = "/dev/disk/by-id/"

	maxEnclosureName   = 60
	maxEnclosureLabel  = 40
	maxEnclosureGroups = 12
	maxEnclosureCols   = 24
	maxEnclosureSlots  = 64
	maxEnclosureDisk   = 200
)

func enclosureErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrEnclosure, fmt.Sprintf(format, a...))
}

// printable: no control characters, and valid UTF-8.
func printable(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func enclosureLabel(what, s string) error {
	switch {
	case strings.TrimSpace(s) == "":
		return enclosureErr("%s needs a label", what)
	case utf8.RuneCountInString(s) > maxEnclosureLabel:
		return enclosureErr("%s's label is longer than %d characters", what, maxEnclosureLabel)
	case !printable(s):
		return enclosureErr("%s's label has characters that can't be shown", what)
	}
	return nil
}

// Check refuses a layout that can't be drawn, a disk that isn't a
// /dev/disk/by-id path, and a disk in two bays.
func (e *Enclosure) Check() error {
	if utf8.RuneCountInString(e.Name) > maxEnclosureName || !printable(e.Name) {
		return enclosureErr("the name must be up to %d characters", maxEnclosureName)
	}
	if e.Rack != nil {
		if e.Model != "" {
			return enclosureErr("a rack is a layout of its own: leave model out")
		}
		if err := e.Rack.Check(); err != nil {
			return err
		}
		groups, _ := e.Rack.Layout()
		if len(groups) == 0 {
			return enclosureErr("the rack has no bays: add a module with bays (a hot-swap module, or a custom one) before saving it")
		}
		if !e.sameBays(Enclosure{Groups: groups}) {
			return enclosureErr("this layout doesn't have the rack's bays (%s): lay the rack out again (POST /api/v1/enclosure/rack, or pkr enclosure rack)", Enclosure{Groups: groups}.bayWords())
		}
	}
	if n := len(e.Groups); n < 1 || n > maxEnclosureGroups {
		return enclosureErr("an enclosure has 1 to %d groups of bays, not %d", maxEnclosureGroups, n)
	}
	if e.Model != "" {
		m, ok := EnclosureModelByID(e.Model)
		if !ok {
			return enclosureErr("%q is not a known case (pkr enclosure models lists them): leave model out for a layout of your own", e.Model)
		}
		if !e.sameBays(m.Enclosure) {
			return enclosureErr("this layout doesn't have the bays of the %s %s (%s): leave model out for a layout of your own", m.Maker, m.Name, m.bays())
		}
	}
	seen := map[string]string{}
	for i, g := range e.Groups {
		gw := fmt.Sprintf("group %d", i+1)
		if err := enclosureLabel(gw, g.Label); err != nil {
			return err
		}
		gw = fmt.Sprintf("group %q", g.Label)
		if g.Columns < 1 || g.Columns > maxEnclosureCols {
			return enclosureErr("%s must be 1 to %d bays wide, not %d", gw, maxEnclosureCols, g.Columns)
		}
		if n := len(g.Slots); n < 1 || n > maxEnclosureSlots {
			return enclosureErr("%s must have 1 to %d bays, not %d", gw, maxEnclosureSlots, n)
		}
		for j, sl := range g.Slots {
			if err := enclosureLabel(fmt.Sprintf("bay %d of %s", j+1, gw), sl.Label); err != nil {
				return err
			}
			where := fmt.Sprintf("%s in %s", sl.Label, g.Label)
			d := sl.Disk
			if d == "" {
				continue
			}
			switch {
			case len(d) > maxEnclosureDisk:
				return enclosureErr("the disk of %s is longer than %d characters", where, maxEnclosureDisk)
			case !strings.HasPrefix(d, EnclosureByID) || d == EnclosureByID:
				return enclosureErr("the disk of %s must be a %s… path", where, EnclosureByID)
			case strings.Contains(d, "..") || strings.Contains(d[len(EnclosureByID):], "/") ||
				strings.IndexFunc(d, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 || !utf8.ValidString(d):
				return enclosureErr("the disk of %s isn't a %s… path", where, EnclosureByID)
			}
			if other, dup := seen[d]; dup {
				return enclosureErr("%s is in two bays: %s and %s", d, other, where)
			}
			seen[d] = where
		}
	}
	return nil
}

// bayWords is a layout's bays in words: "U3 · 4 × 2.5-inch hot-swap: 4".
func (e Enclosure) bayWords() string {
	var s []string
	for _, g := range e.Groups {
		s = append(s, fmt.Sprintf("%s: %d", g.Label, len(g.Slots)))
	}
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}

// sameBays reports whether two layouts have the same number of groups,
// each with the same number of bays.
func (e *Enclosure) sameBays(o Enclosure) bool {
	if len(e.Groups) != len(o.Groups) {
		return false
	}
	for i := range e.Groups {
		if len(e.Groups[i].Slots) != len(o.Groups[i].Slots) {
			return false
		}
	}
	return true
}

// Enclosure loads the saved layout; ok is false when there is none.
func (s *Store) Enclosure() (e Enclosure, ok bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := toml.DecodeFile(s.path(enclosureFile), &e); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Enclosure{}, false, nil
		}
		return Enclosure{}, false, fmt.Errorf("%s: %w", enclosureFile, err)
	}
	return e, true, nil
}

// SaveEnclosure checks and writes the layout.
func (s *Store) SaveEnclosure(e Enclosure) error {
	if err := e.Check(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write(enclosureFile, e, 0o600, enclosureHeader)
}

// RemoveEnclosure deletes the layout; none is fine.
func (s *Store) RemoveEnclosure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(s.path(enclosureFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Bays is each disk's place in the enclosure, by the disk's stable name;
// empty when there's no enclosure.
func (s *Store) Bays() map[string]string {
	out := map[string]string{}
	if e, ok, err := s.Enclosure(); err == nil && ok {
		for _, g := range e.Groups {
			for _, sl := range g.Slots {
				if sl.Disk != "" {
					out[sl.Disk] = sl.Label
				}
			}
		}
	}
	return out
}
