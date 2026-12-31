// Package tz keeps Go's local time zone in step with the system's.
//
// Go loads time.Local once, when the process starts. Setup and
// pkr system set change the zone with timedatectl while packratd runs, and
// quiet hours and every schedule work in local time, so packratd follows
// the change instead of keeping the old zone until it restarts (#43).
//
// time.Local itself is never written: every time.Now reads it, so a write
// while packratd runs is a data race (#375). The zone packratd works in is
// kept here instead, and code asks for it: Now() for the time, Local()
// where it would have written time.Local or t.Local(). A test in this
// package keeps time.Now(), time.Local and .Local() out of packratd.
package tz

import (
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var mu sync.Mutex

// zone is the zone Sync last loaded; nil until the system's zone changes,
// and time.Local, as Go loaded it, stands until then.
var zone atomic.Pointer[time.Location]

// Local is the system's time zone as packratd follows it.
func Local() *time.Location {
	if l := zone.Load(); l != nil {
		return l
	}
	return time.Local
}

// Now is the time, in the system's zone.
func Now() time.Time {
	if l := zone.Load(); l != nil {
		return time.Now().In(l)
	}
	return time.Now()
}

// Name is the system's time zone: $TZ, else the zone /etc/localtime links
// to, else UTC.
func Name() string {
	if tz := os.Getenv("TZ"); tz != "" && !strings.HasPrefix(tz, ":") {
		return tz
	}
	if l, err := os.Readlink("/etc/localtime"); err == nil {
		if _, name, ok := strings.Cut(l, "zoneinfo/"); ok {
			return name
		}
	}
	return "UTC"
}

// current is the zone Local stands for; "" until the first Sync, which
// takes the zone Go loaded at startup as it is.
var current string

// Sync points Local at the system's zone when it changed, and reports
// whether it did. Times made before keep the zone they were made in.
func Sync() bool {
	mu.Lock()
	defer mu.Unlock()
	name := Name()
	if current == "" {
		current = name
		return false
	}
	if name == current {
		return false
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return false
	}
	zone.Store(loc)
	current = name
	return true
}

// Watch syncs the zone every interval until stop is closed, so a change
// made outside Packrat (timedatectl by hand) is followed too.
func Watch(every time.Duration, stop <-chan struct{}) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			Sync()
		}
	}
}

// ---- Names from the clock -----------------------------------------------------

const (
	stampLayout   = "20060102-1504"
	secondsLayout = "20060102-150405"
)

// shifts are the sizes clock changes come in.
var shifts = []time.Duration{30 * time.Minute, time.Hour, 2 * time.Hour}

// Stamp is at as YYYYMMDD-HHMM in the system's zone, the name snapshots
// and versions carry. When the clocks go back an hour happens twice, and
// both would get one name: the second time round the name ends in "b"
// (20261101-0100, then 20261101-0100b an hour later), so the later run
// makes a snapshot or a version of its own (#377, #378).
func Stamp(at time.Time) string { return stamp(at, stampLayout) }

// StampSeconds is Stamp with seconds, YYYYMMDD-HHMMSS: replication's
// snapshots (#443).
func StampSeconds(at time.Time) string { return stamp(at, secondsLayout) }

func stamp(at time.Time, layout string) string {
	l := at.In(Local())
	s := l.Format(layout)
	for _, d := range shifts {
		if l.Add(-d).Format(layout) == s {
			return s + "b"
		}
	}
	return s
}

// StampTime is the time a Stamp stands for (the zero time when s isn't one).
func StampTime(s string) time.Time { return stampTime(s, stampLayout) }

// StampSecondsTime is the time a StampSeconds stands for, or zero.
func StampSecondsTime(s string) time.Time { return stampTime(s, secondsLayout) }

func stampTime(s, layout string) time.Time {
	base, second := strings.CutSuffix(s, "b")
	t, err := time.ParseInLocation(layout, base, Local())
	if err != nil {
		return time.Time{}
	}
	// Go may answer with either of a repeated minute's two instants
	for _, d := range shifts {
		for _, c := range []time.Time{t.Add(-d), t.Add(d)} {
			if c.Format(layout) == base && c.After(t) == second {
				t = c
			}
		}
	}
	if (stamp(t, layout) != base) != second {
		// a "b" on an hour that happened once here, or an hour the clocks
		// skipped: it was named in another time zone, before that changed
		// (#451). It goes at the end of its hour, in order: after the first
		// time the hour ran, before the next one
		wall, _ := time.Parse(layout, base)
		in := wall.Sub(wall.Truncate(time.Hour))
		return time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour()+1, 0, 0, 0, Local()).Add(in/4000 + time.Millisecond - time.Second)
	}
	return t
}

// Use makes loc the zone until the returned function is called: for tests
// of what happens when the clocks change.
func Use(loc *time.Location) (restore func()) {
	was := zone.Swap(loc)
	return func() { zone.Store(was) }
}
