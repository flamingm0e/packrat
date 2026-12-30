package config

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Maintenance is maintenance.toml: when Packrat scrubs, checks, syncs and
// tests. Pools that have no entry get the defaults for their engine
// (owner decision 2026-12-04, from the designs).
type Maintenance struct {
	SMART SMARTSchedule     `toml:"smart" json:"smart"`
	Pools []PoolMaintenance `toml:"pool" json:"pools"`
}

// SMARTSchedule applies to every disk of the pools Packrat maintains.
type SMARTSchedule struct {
	Short Schedule `toml:"short" json:"short"`
	Long  Schedule `toml:"long" json:"long"`
}

// PoolMaintenance is one pool's tasks.
type PoolMaintenance struct {
	ID    string     `toml:"id" json:"id"`
	Tasks []Schedule `toml:"task" json:"tasks"`
	// GuardRemoved: SnapRAID only. A sync is skipped (with an alert) when
	// snapraid diff reports more removed files than this.
	// nil = the default (50); 0 = skip a sync after any removal.
	GuardRemoved *int `toml:"guard_removed,omitempty" json:"guard_removed,omitempty"`
}

// Schedule is one task's timing.
type Schedule struct {
	Task    string `toml:"task,omitempty" json:"task,omitempty"` // scrub, trim, check, sync; SnapRAID "scrub" runs after each sync
	Enabled bool   `toml:"enabled" json:"enabled"`
	Freq    string `toml:"freq" json:"freq"`                   // daily, weekly, monthly (first <day> of the month), after-sync
	Day     string `toml:"day,omitempty" json:"day,omitempty"` // mon … sun (weekly, monthly)
	Time    string `toml:"time,omitempty" json:"time,omitempty"`
	// SnapRAID scrub after sync: percent of the array, and only blocks
	// not scrubbed for this many days.
	Percent   int `toml:"percent,omitempty" json:"percent,omitempty"`
	OlderDays int `toml:"older_days,omitempty" json:"older_days,omitempty"`
}

// DefaultGuardRemoved is the sync guard's limit (owner decision).
const DefaultGuardRemoved = 50

// Guard returns the sync guard limit: the saved one (0 included), or the
// default when none was saved.
func (p PoolMaintenance) Guard() int {
	if p.GuardRemoved != nil {
		return *p.GuardRemoved
	}
	return DefaultGuardRemoved
}

// DefaultTasks returns an engine's default schedule.
func DefaultTasks(engine string) []Schedule {
	switch engine {
	case "zfs":
		return []Schedule{
			{Task: "scrub", Enabled: true, Freq: "monthly", Day: "sun", Time: "02:00"},
			{Task: "trim", Enabled: true, Freq: "weekly", Day: "sun", Time: "03:00"},
		}
	case "mdadm":
		return []Schedule{{Task: "check", Enabled: true, Freq: "monthly", Day: "sun", Time: "01:00"}}
	case "btrfs": // Phase 6: like ZFS, a monthly scrub
		return []Schedule{{Task: "scrub", Enabled: true, Freq: "monthly", Day: "sun", Time: "02:00"}}
	case "snapraid":
		return []Schedule{
			{Task: "sync", Enabled: true, Freq: "daily", Time: "03:00"},
			{Task: "scrub", Enabled: true, Freq: "after-sync", Percent: 8, OlderDays: 10},
		}
	}
	return nil
}

// DefaultSMART is the SMART self-test schedule.
func DefaultSMART() SMARTSchedule {
	return SMARTSchedule{
		Short: Schedule{Enabled: true, Freq: "weekly", Day: "mon", Time: "02:00"},
		Long:  Schedule{Enabled: true, Freq: "monthly", Day: "sat", Time: "03:00"},
	}
}

// Maintenance loads maintenance.toml; missing → defaults (SMART only).
func (s *Store) Maintenance() (Maintenance, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maintenance()
}

func (s *Store) maintenance() (Maintenance, error) {
	m := Maintenance{SMART: DefaultSMART()}
	if _, err := toml.DecodeFile(s.path("maintenance.toml"), &m); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return m, fmt.Errorf("maintenance.toml: %w", err)
	}
	return m, nil
}

// PoolTasks returns a pool's tasks and guard: its saved ones, or the
// engine defaults.
func (m Maintenance) PoolTasks(id, engine string) PoolMaintenance {
	for _, p := range m.Pools {
		if p.ID == id {
			return p
		}
	}
	return PoolMaintenance{ID: id, Tasks: DefaultTasks(engine)}
}

// ArrayScrub adds the scrub of the Btrfs filesystem on an mdadm array to
// the array's tasks (Phase 15, Q37), unless it's been saved with them. When
// that filesystem was managed as a pool of its own, its schedule carries on.
func (m Maintenance) ArrayScrub(t PoolMaintenance, recs []ManagedPool, fsUUID string) PoolMaintenance {
	for _, sc := range t.Tasks {
		if sc.Task == "scrub" {
			return t
		}
	}
	add := DefaultTasks("btrfs")
	for _, r := range recs {
		if r.Engine == "btrfs" && fsUUID != "" && strings.EqualFold(r.UUID, fsUUID) {
			add = append([]Schedule(nil), m.PoolTasks(r.ID, "btrfs").Tasks...)
			for i := range add {
				add[i].Enabled = add[i].Enabled && r.Maintenance != "off"
			}
		}
	}
	t.Tasks = append(append([]Schedule(nil), t.Tasks...), add...)
	return t
}

// SaveMaintenance writes maintenance.toml after checking every schedule.
func (s *Store) SaveMaintenance(m Maintenance) error {
	for _, sc := range []Schedule{m.SMART.Short, m.SMART.Long} {
		if err := sc.Valid(); err != nil {
			return err
		}
	}
	for _, p := range m.Pools {
		for _, t := range p.Tasks {
			if err := t.Valid(); err != nil {
				return fmt.Errorf("%s %s: %w", p.ID, t.Task, err)
			}
		}
		if p.GuardRemoved != nil && *p.GuardRemoved < 0 {
			return fmt.Errorf("%s: the sync guard limit can't be negative", p.ID)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("maintenance.toml", m, 0o644, "# When Packrat runs maintenance. Written by packratd; use the UI or pkr.\n")
}

var hhmm = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

var weekdays = map[string]time.Weekday{"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday, "thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday}

// Valid checks a schedule.
func (sc Schedule) Valid() error {
	switch sc.Freq {
	case "after-sync":
		if sc.Percent < 1 || sc.Percent > 100 || sc.OlderDays < 0 || sc.OlderDays > 999 {
			return errors.New("scrub after sync needs a percent of 1–100 and an age of 0–999 days")
		}
		return nil
	case "daily":
	case "weekly", "monthly":
		if _, ok := weekdays[sc.Day]; !ok {
			return fmt.Errorf("day %q: use mon, tue, wed, thu, fri, sat or sun", sc.Day)
		}
	default:
		return fmt.Errorf("how often %q: use daily, weekly or monthly", sc.Freq)
	}
	if !hhmm.MatchString(sc.Time) {
		return fmt.Errorf("time %q: use HH:MM (24 hours)", sc.Time)
	}
	return nil
}

// DayAt is h:m local time on the day days after t's, in t's location.
// Each day is built afresh, so a time that doesn't exist on the spring DST
// day (02:30) runs just after the gap (03:30) that day only, instead of every later day
// keeping the shifted time (#64). A time that happens twice in the autumn
// is the first one.
func DayAt(t time.Time, days, h, m int) time.Time {
	loc := t.Location()
	// the calendar day asked for, whatever the clock does on it
	day := time.Date(t.Year(), t.Month(), t.Day()+days, 12, 0, 0, 0, time.UTC)
	y, mo, d := day.Date()
	c := time.Date(y, mo, d, h, m, 0, 0, loc)
	// h:m read with the offset from the day before: where a time happens
	// twice, that is the first one (Go answers with either, by zone: #445)
	naive := time.Date(y, mo, d, h, m, 0, 0, time.UTC)
	_, off := naive.Add(-24 * time.Hour).In(loc).Zone()
	before := naive.Add(-time.Duration(off) * time.Second).In(loc)
	at := func(c time.Time) bool {
		cy, cm, cd := c.Date()
		return cy == y && cm == mo && cd == d && c.Hour() == h && c.Minute() == m
	}
	if !at(c) || (at(before) && before.Before(c)) {
		// h:m doesn't exist that day (the clock jumps over it; in some
		// zones that is at midnight, and Go then answers with the evening
		// before, #97). With the offset from before the jump, h:m is
		// just after the gap (02:30 → 03:30, 00:30 → 01:30) on the day
		// asked for, so nothing runs before its time.
		return before
	}
	return c
}

// NextEvery is the first time after t that is a whole number of steps into
// the local hour (step: an hour, or a part of one): on the hour in zones half
// an hour off UTC too (#441). An hour the clocks repeat has its times twice.
func NextEvery(t time.Time, step time.Duration) time.Time {
	for {
		_, off := t.Zone()
		shift := time.Duration(off) * time.Second
		n := t.Add(shift).Truncate(step).Add(step - shift)
		// a clock change of half an hour can leave n between two steps
		if _, o := n.Zone(); (time.Duration(o)*time.Second-shift)%step == 0 {
			return n
		}
		t = n
	}
}

// NextDaily is the first h:m strictly after t.
func NextDaily(t time.Time, h, m int) time.Time {
	for days := 0; days < 4; days++ {
		if c := DayAt(t, days, h, m); c.After(t) {
			return c
		}
	}
	return t.Add(24 * time.Hour) // never at or before t: callers loop on it
}

// Next returns the first time this schedule is due strictly after t, in
// t's location. after-sync schedules are never due on their own.
func (sc Schedule) Next(t time.Time) (time.Time, bool) {
	if sc.Valid() != nil || sc.Freq == "after-sync" {
		return time.Time{}, false
	}
	var h, m int
	fmt.Sscanf(sc.Time, "%d:%d", &h, &m)
	for i := 0; i < 400; i++ {
		c := DayAt(t, i, h, m)
		if !c.After(t) {
			continue
		}
		switch sc.Freq {
		case "daily":
			return c, true
		case "weekly":
			if c.Weekday() == weekdays[sc.Day] {
				return c, true
			}
		case "monthly":
			if c.Weekday() == weekdays[sc.Day] && c.Day() <= 7 {
				return c, true
			}
		}
	}
	return time.Time{}, false
}

// Describe says when a schedule runs, for people.
func (sc Schedule) Describe() string {
	day := strings.ToUpper(sc.Day[:min(1, len(sc.Day))]) + sc.Day[min(1, len(sc.Day)):]
	switch sc.Freq {
	case "daily":
		return "Daily " + sc.Time
	case "weekly":
		return "Weekly · " + day + " " + sc.Time
	case "monthly":
		return "Monthly · 1st " + day + " " + sc.Time
	case "after-sync":
		return fmt.Sprintf("After each sync · %d%%, blocks older than %d days", sc.Percent, sc.OlderDays)
	}
	return sc.Freq
}
