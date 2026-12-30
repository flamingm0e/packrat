package config

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestScheduleNext(t *testing.T) {
	loc := time.UTC
	at := func(s string) time.Time { v, _ := time.ParseInLocation("2006-01-02 15:04", s, loc); return v }
	cases := []struct {
		sc   Schedule
		from string
		want string
	}{
		{Schedule{Freq: "daily", Time: "03:00"}, "2026-12-04 02:59", "2026-12-04 03:00"},
		{Schedule{Freq: "daily", Time: "03:00"}, "2026-12-04 03:00", "2026-12-05 03:00"},
		{Schedule{Freq: "weekly", Day: "mon", Time: "02:00"}, "2026-12-04 12:00", "2026-12-07 02:00"},
		{Schedule{Freq: "monthly", Day: "sun", Time: "02:00"}, "2026-12-04 12:00", "2026-12-06 02:00"},
		{Schedule{Freq: "monthly", Day: "sun", Time: "02:00"}, "2026-12-06 02:00", "2027-01-03 02:00"},
		{Schedule{Freq: "monthly", Day: "sat", Time: "03:00"}, "2026-12-04 12:00", "2026-12-05 03:00"},
	}
	for _, c := range cases {
		got, ok := c.sc.Next(at(c.from))
		if !ok || !got.Equal(at(c.want)) {
			t.Errorf("%+v from %s = %v, want %s", c.sc, c.from, got, c.want)
		}
	}
	if _, ok := (Schedule{Freq: "after-sync", Percent: 8}).Next(at("2026-12-04 00:00")); ok {
		t.Error("after-sync is never due on its own")
	}
	for _, bad := range []Schedule{{Freq: "hourly", Time: "01:00"}, {Freq: "daily", Time: "25:00"}, {Freq: "weekly", Day: "funday", Time: "01:00"}, {Freq: "after-sync", Percent: 0}} {
		if bad.Valid() == nil {
			t.Errorf("%+v should be invalid", bad)
		}
	}
}

func TestMaintenanceDefaults(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	m, err := s.Maintenance()
	if err != nil || !m.SMART.Short.Enabled || m.SMART.Long.Freq != "monthly" {
		t.Fatalf("defaults: %+v %v", m, err)
	}
	pm := m.PoolTasks("snapraid-media", "snapraid")
	if pm.Guard() != 50 || len(pm.Tasks) != 2 || pm.Tasks[1].Freq != "after-sync" {
		t.Errorf("snapraid defaults = %+v", pm)
	}
	pm.Tasks[0].Time = "04:30"
	m.Pools = append(m.Pools, pm)
	if err := s.SaveMaintenance(m); err != nil {
		t.Fatal(err)
	}
	m2, _ := s.Maintenance()
	if m2.PoolTasks("snapraid-media", "snapraid").Tasks[0].Time != "04:30" {
		t.Errorf("saved = %+v", m2)
	}
	m2.Pools[0].Tasks[0].Time = "4pm"
	if s.SaveMaintenance(m2) == nil {
		t.Error("a bad time should be refused")
	}
}

func TestQuietHours(t *testing.T) {
	q := QuietHours{Enabled: true, Start: "23:00", End: "07:00"}
	at := func(s string) time.Time { v, _ := time.ParseInLocation("2006-01-02 15:04", s, time.UTC); return v }
	for _, c := range []struct {
		t     string
		quiet bool
		end   string
	}{
		{"2026-12-04 22:59", false, ""},
		{"2026-12-04 23:00", true, "2026-12-05 07:00"},
		{"2026-12-05 03:00", true, "2026-12-05 07:00"},
		{"2026-12-05 07:00", false, ""},
	} {
		quiet, end := q.QuietAt(at(c.t))
		if quiet != c.quiet || (quiet && !end.Equal(at(c.end))) {
			t.Errorf("%s: quiet=%v until %v", c.t, quiet, end)
		}
	}
}

// #376: hours that end inside the spring gap (02:15 doesn't exist on 8
// March 2026 in Chicago) are still the same-day window they were set as:
// noon is outside it, and it ends just after the gap.
func TestQuietHoursSpringForward(t *testing.T) {
	chi, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Skip(err)
	}
	at := func(s string) time.Time { v, _ := time.ParseInLocation("2006-01-02 15:04", s, chi); return v }
	q := QuietHours{Enabled: true, Start: "01:45", End: "02:15"}
	for _, c := range []struct {
		t     string
		quiet bool
		end   string
	}{
		{"2026-03-08 12:00", false, ""},
		{"2026-03-08 01:30", false, ""},
		{"2026-03-08 01:50", true, "2026-03-08 03:15"},
		{"2026-03-08 03:10", true, "2026-03-08 03:15"},
		{"2026-03-08 03:15", false, ""},
		{"2026-03-09 02:00", true, "2026-03-09 02:15"},
	} {
		quiet, end := q.QuietAt(at(c.t))
		if quiet != c.quiet || (quiet && !end.Equal(at(c.end))) {
			t.Errorf("%s: quiet=%v until %v", c.t, quiet, end)
		}
	}
	// overnight hours that start inside the gap, the night before and of
	q = QuietHours{Enabled: true, Start: "02:30", End: "01:00"}
	for _, c := range []struct {
		t     string
		quiet bool
		end   string
	}{
		{"2026-03-08 00:30", true, "2026-03-08 01:00"},
		{"2026-03-08 01:30", false, ""},
		{"2026-03-08 03:20", false, ""},
		{"2026-03-08 03:30", true, "2026-03-09 01:00"},
		{"2026-03-08 12:00", true, "2026-03-09 01:00"},
	} {
		quiet, end := q.QuietAt(at(c.t))
		if quiet != c.quiet || (quiet && !end.Equal(at(c.end))) {
			t.Errorf("overnight %s: quiet=%v until %v", c.t, quiet, end)
		}
	}
}

func TestChannelValid(t *testing.T) {
	good := []Channel{
		{Kind: "email", SMTPHost: "smtp.example.net", SMTPPort: 587, Security: "starttls", From: "nas@example.net", To: []string{"me@example.net"}, Password: "x"},
		{Kind: "ntfy", URL: "https://ntfy.sh/my-nas"},
		{Kind: "gotify", URL: "https://gotify.home.arpa", Token: "AbC.123"},
		{Kind: "telegram", BotToken: "123456:ABC-def_ghi", ChatID: "-1001234567890"},
	}
	for _, c := range good {
		if err := c.Valid(); err != nil {
			t.Errorf("%s: %v", c.Kind, err)
		}
	}
	bad := []Channel{
		{Kind: "email", SMTPHost: "smtp.example.net", SMTPPort: 25, Security: "none", From: "nas@example.net", To: []string{"me@example.net"}, Password: "secret"},
		{Kind: "ntfy", URL: "https://ntfy.sh/"},
		{Kind: "ntfy", URL: "ftp://x/y"},
		{Kind: "gotify", URL: "https://gotify"},
		{Kind: "telegram", BotToken: "nocolon", ChatID: "1"},
		{Kind: "slack"},
	}
	for _, c := range bad {
		if c.Valid() == nil {
			t.Errorf("%+v should be refused", c)
		}
	}
	if m := (Channel{Token: "abcdefghij3f9a"}).Masked(); m.Token != "••••3f9a" {
		t.Errorf("masked = %q", m.Token)
	}
}

// Issue #29: simultaneous account changes keep both fields; only one
// first admin can be created.
func TestAtomicAccountChanges(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	var wg sync.WaitGroup
	ok := int32(0)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if s.CreateFirstUser(User{Name: fmt.Sprintf("admin%d", i), Role: "admin"}) == nil {
				atomic.AddInt32(&ok, 1)
			}
		}(i)
	}
	wg.Wait()
	us, _ := s.Users()
	if ok != 1 || len(us) != 1 {
		t.Fatalf("%d first admins created, %d accounts", ok, len(us))
	}
	name := us[0].Name
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			s.UpdateUser(name, func(u *User) error { u.PasswordHash = "hash"; return nil })
		}()
		go func() {
			defer wg.Done()
			s.UpdateUser(name, func(u *User) error { u.TOTPSecret = "secret"; return nil })
		}()
	}
	wg.Wait()
	us, _ = s.Users()
	if us[0].PasswordHash != "hash" || us[0].TOTPSecret != "secret" {
		t.Errorf("lost an update: %+v", us[0])
	}
	if s.UpdateUser("nobody", func(*User) error { return nil }) != ErrNoUser {
		t.Error("unknown account")
	}
}

// Around the spring DST change a daily 02:30 runs once a day, and only the
// day that has no 02:30 moves (#64).
func TestNextAcrossDST(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	sc := Schedule{Enabled: true, Freq: "daily", Time: "02:30"}
	at := time.Date(2027, 3, 13, 12, 0, 0, 0, ny)
	var got []string
	for i := 0; i < 3; i++ {
		n, ok := sc.Next(at)
		if !ok {
			t.Fatal("no next")
		}
		got = append(got, n.Format("01-02 15:04 MST"))
		at = n
	}
	want := []string{"03-14 03:30 EDT", "03-15 02:30 EDT", "03-16 02:30 EDT"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("got %v, want %v", got, want)
	}
	w := Schedule{Enabled: true, Freq: "weekly", Day: "sun", Time: "02:30"}
	if n, _ := w.Next(time.Date(2027, 3, 14, 4, 0, 0, 0, ny)); n.Format("01-02 15:04") != "03-21 02:30" {
		t.Errorf("weekly = %v", n)
	}
}

// Where the clock jumps at midnight, 00:30 doesn't exist on that day: the
// next time is still strictly later, on the right day, and a loop over
// NextDaily always ends (#97).
func TestNextDailyMidnightGap(t *testing.T) {
	for _, zone := range []string{"America/Santiago", "America/Havana", "Asia/Beirut", "Africa/Cairo", "America/New_York", "UTC"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Skipf("no zone data: %v", err)
		}
		at := time.Date(2026, 1, 1, 12, 0, 0, 0, loc)
		end := at.AddDate(1, 0, 0)
		n := 0
		for at.Before(end) {
			next := NextDaily(at, 0, 30)
			if !next.After(at) || next.Sub(at) > 26*time.Hour {
				t.Fatalf("%s: NextDaily(%s) = %s", zone, at, next)
			}
			if sn, ok := (Schedule{Freq: "daily", Time: "00:30"}).Next(at); !ok || !sn.Equal(next) {
				t.Fatalf("%s: Schedule.Next(%s) = %s, NextDaily = %s", zone, at, sn, next)
			}
			at = next
			if n++; n > 400 {
				t.Fatalf("%s: more than one run a day", zone)
			}
		}
		if n < 364 || n > 366 {
			t.Errorf("%s: %d runs in a year", zone, n)
		}
	}
	// the day of the jump itself: 00:30 becomes 01:30 that day
	loc, _ := time.LoadLocation("America/Santiago")
	got := NextDaily(time.Date(2026, 9, 5, 12, 0, 0, 0, loc), 0, 30)
	if got.Format("2006-01-02 15:04") != "2026-09-06 01:30" {
		t.Errorf("Santiago, the night of the change: %s", got)
	}
}

// A time the autumn clock change repeats is the first of the two in every
// zone, once (#445): Go answers with the second for Berlin, the first for
// Chicago.
func TestRepeatedTimeIsTheFirst(t *testing.T) {
	for _, tc := range []struct {
		zone       string
		y          int
		m          time.Month
		d, h, mi   int
		want, next string // UTC
	}{
		{"Europe/Berlin", 2026, 10, 25, 2, 30, "10-25 00:30", "10-26 01:30"},
		{"America/Chicago", 2026, 11, 1, 1, 30, "11-01 06:30", "11-02 07:30"},
		{"Europe/London", 2026, 10, 25, 1, 30, "10-25 00:30", "10-26 01:30"},
		{"Australia/Lord_Howe", 2026, 4, 5, 1, 45, "04-04 14:45", "04-05 15:15"},
	} {
		l, err := time.LoadLocation(tc.zone)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Date(tc.y, tc.m, tc.d, 0, 5, 0, 0, l)
		if got := DayAt(start, 0, tc.h, tc.mi).UTC().Format("01-02 15:04"); got != tc.want {
			t.Errorf("%s: DayAt = %s, want %s", tc.zone, got, tc.want)
		}
		first := NextDaily(start, tc.h, tc.mi)
		if got := NextDaily(first, tc.h, tc.mi).UTC().Format("01-02 15:04"); got != tc.next {
			t.Errorf("%s: after the first run: %s, want %s", tc.zone, got, tc.next)
		}
	}
	l, _ := time.LoadLocation("Europe/Berlin")
	w := Window{Days: "sun", Start: "01:30", End: "02:30"}
	at := func(utc string) time.Time { x, _ := time.Parse("2006-01-02 15:04", "2026-10-25 "+utc); return x.In(l) }
	if _, _, open := w.Open(at("00:15")); !open { // 02:15, the first
		t.Error("the window is closed before its end")
	}
	if _, _, open := w.Open(at("00:45")); open {
		t.Error("the window ends at the first 02:30")
	}
	if _, _, open := w.Open(at("01:15")); open { // 02:15 again
		t.Error("the window is open in the repeated hour")
	}
}
