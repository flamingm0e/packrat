package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Updates is updates.toml: how Packrat updates the system packages and
// itself (owner decisions 2026-12-05, questions 12–16).
type Updates struct {
	// Channel is the Packrat release channel: stable or beta.
	Channel string `toml:"channel" json:"channel"`
	// Feed is where Packrat releases are listed: a release list in the
	// shape of Gitea's releases API, such as the official feed or
	// https://host/api/v1/repos/<owner>/<repo>/releases. "" = the
	// official feed (OfficialFeed), "none" = no feed (owner, 2026-12-07).
	Feed string `toml:"feed,omitempty" json:"feed"`
	// AutoCheck looks for Packrat releases automatically: a few minutes after
	// packratd starts, every 6 hours and when System opens. Off by
	// default (owner, 2026-12-07): releases are checked only when asked.
	AutoCheck bool `toml:"auto_check" json:"auto_check"`
	// AutoSecurity installs security updates automatically in the
	// maintenance window. nil = the default (on).
	AutoSecurity *bool `toml:"auto_security,omitempty" json:"-"`
	// AutoPackrat installs Packrat releases automatically (Stable only).
	AutoPackrat bool `toml:"auto_packrat" json:"auto_packrat"`
	// Restart after an update: ask (never automatically) or window (in the
	// maintenance window, when one is needed).
	Restart string `toml:"restart" json:"restart"`
	Window  Window `toml:"window" json:"window"`
}

// OfficialFeed is the feed when none is set: releases/feed.json on the
// public site, written by `make publish` (owner, 2026-12-15; until v1.1.1
// it was the Gitea repository's releases API).
const OfficialFeed = "https://packrat.jmf.tech/releases/feed.json"

// formerOfficialFeeds were the official feed once. A feed saved as one of
// them (before v0.12.4 the feed had to be set, so the Gitea address was
// written into updates.toml) is read as the official feed, so it follows
// the official feed when it moves. Listed by the sha256 of the address,
// which was a private server's.
var formerOfficialFeeds = []string{"cf5794dc2371619b3091454ae888e4c418f4fd1f937f42f3ba83b0d6673811d4"}

// IsOfficialFeed reports whether url is the official feed, now or before.
func IsOfficialFeed(feed string) bool {
	feed = strings.TrimRight(strings.TrimSpace(feed), "/")
	sum := sha256.Sum256([]byte(feed))
	return feed == OfficialFeed || slices.Contains(formerOfficialFeeds, hex.EncodeToString(sum[:]))
}

// FeedURL is the feed Packrat reads: the one set, the official one when
// none is set, or "" when the feed is turned off.
func (u Updates) FeedURL() string {
	switch u.Feed {
	case "":
		return OfficialFeed
	case "none":
		return ""
	}
	return u.Feed
}

// Window is the maintenance window: when automatic updates and restarts
// may run.
type Window struct {
	Days  string `toml:"days" json:"days"`   // daily, or sun … sat
	Start string `toml:"start" json:"start"` // HH:MM
	End   string `toml:"end" json:"end"`     // HH:MM (past midnight if before Start)
}

// Security reports whether security updates install automatically.
func (u Updates) Security() bool { return u.AutoSecurity == nil || *u.AutoSecurity }

// Updates loads updates.toml, filling defaults (the approved design:
// Stable, automatic security updates, ask before a restart, Sundays
// 04:00–06:00).
func (s *Store) Updates() (Updates, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var u Updates
	if _, err := toml.DecodeFile(s.path("updates.toml"), &u); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Updates{}, fmt.Errorf("updates.toml: %w", err)
	}
	if u.Channel == "" {
		u.Channel = "stable"
	}
	if u.Restart == "" {
		u.Restart = "ask"
	}
	if u.Window.Days == "" {
		u.Window.Days = "sun"
	}
	if u.Window.Start == "" {
		u.Window.Start = "04:00"
	}
	if u.Window.End == "" {
		u.Window.End = "06:00"
	}
	if u.AutoPackrat {
		u.AutoCheck = true // installing releases automatically needs checks (files from before auto_check)
	}
	if u.Feed != "" && u.Feed != "none" && IsOfficialFeed(u.Feed) {
		u.Feed = "" // the official feed, also one it used to be
	}
	return u, nil
}

// Valid checks the settings.
func (u Updates) Valid() error {
	if u.Channel != "stable" && u.Channel != "beta" {
		return fmt.Errorf("channel is stable or beta, not %q", u.Channel)
	}
	if u.Restart != "ask" && u.Restart != "window" {
		return fmt.Errorf("restart is ask or window, not %q", u.Restart)
	}
	if u.AutoPackrat && !u.AutoCheck {
		return errors.New("installing Packrat releases automatically needs automatic release checks")
	}
	if u.Feed != "" && u.Feed != "none" {
		p, err := url.Parse(u.Feed)
		if err != nil || p.Scheme != "https" || p.Host == "" || p.User != nil {
			return fmt.Errorf("the release feed must be an https:// URL without a user name or password")
		}
	}
	return u.Window.Valid()
}

// Valid checks a maintenance window.
func (w Window) Valid() error {
	if _, ok := weekdays[w.Days]; !ok && w.Days != "daily" {
		return fmt.Errorf("window days are daily or sun … sat, not %q", w.Days)
	}
	if !hhmm.MatchString(w.Start) || !hhmm.MatchString(w.End) {
		return errors.New("the window's start and end are times such as 04:00")
	}
	if w.Start == w.End {
		return errors.New("the window must be longer than zero minutes")
	}
	return nil
}

// SaveUpdates writes updates.toml after checking it.
func (s *Store) SaveUpdates(u Updates) error {
	if err := u.Valid(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("updates.toml", u, 0o644, "# How Packrat updates the system and itself. Written by packratd; use the UI or pkr.\n")
}

// Next returns the first window start strictly after t, and when that
// window ends (in t's location).
func (w Window) Next(t time.Time) (start, end time.Time, ok bool) {
	if w.Valid() != nil {
		return time.Time{}, time.Time{}, false
	}
	var sh, sm, eh, em int
	fmt.Sscanf(w.Start, "%d:%d", &sh, &sm)
	fmt.Sscanf(w.End, "%d:%d", &eh, &em)
	for i := 0; i < 15; i++ {
		c := DayAt(t, i, sh, sm)
		if !c.After(t) || (w.Days != "daily" && c.Weekday() != weekdays[w.Days]) {
			continue
		}
		e := DayAt(c, 0, eh, em)
		// Decide overnight from the wall times before DayAt moves a
		// nonexistent spring start forward across the end (#352).
		if eh*60+em <= sh*60+sm {
			e = DayAt(c, 1, eh, em)
		}
		if !e.After(c) {
			continue
		}
		return c, e, true
	}
	return time.Time{}, time.Time{}, false
}

// Open returns the window that t is in (start ≤ t < end), if any.
func (w Window) Open(t time.Time) (start, end time.Time, ok bool) {
	// the latest start at or before t is at most 8 days back
	s, e, ok := w.Next(t.Add(-8 * 24 * time.Hour))
	for ok && !s.After(t) {
		if t.Before(e) {
			return s, e, true
		}
		s, e, ok = w.Next(s)
	}
	return time.Time{}, time.Time{}, false
}

// Describe says when the window is, for people.
func (w Window) Describe() string {
	day := map[string]string{"daily": "Every day", "sun": "Sundays", "mon": "Mondays", "tue": "Tuesdays", "wed": "Wednesdays",
		"thu": "Thursdays", "fri": "Fridays", "sat": "Saturdays"}[w.Days]
	return day + " " + w.Start + "–" + w.End
}
