package tz

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSyncFollowsAChange(t *testing.T) {
	t.Cleanup(func() { zone.Store(nil); current = "" })
	t.Setenv("TZ", "UTC")
	if Sync() {
		t.Error("the first sync keeps the zone Go loaded")
	}
	// #375: other goroutines read the time all along; under -race, a
	// write to time.Local here is reported
	stop, done := make(chan struct{}), sync.WaitGroup{}
	for i := 0; i < 4; i++ {
		done.Add(1)
		go func() {
			defer done.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_ = time.Now().Local().Hour()
					_ = Now().Hour()
				}
			}
		}()
	}
	t.Setenv("TZ", "America/Chicago")
	changed := Sync()
	close(stop)
	done.Wait()
	if !changed || Local().String() != "America/Chicago" || Now().Location().String() != "America/Chicago" {
		t.Fatalf("after the change: %s", Local())
	}
	// 23:00 quiet hours start at 23:00 Chicago time, not UTC
	if h := time.Date(2026, 12, 5, 5, 0, 0, 0, time.UTC).In(Local()).Hour(); h != 23 {
		t.Errorf("hour = %d", h)
	}
	if Sync() {
		t.Error("no change, no sync")
	}
}

// #377, #378: the hour the autumn clock change repeats gets two names.
func TestStamp(t *testing.T) {
	chi, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { zone.Store(nil) })
	zone.Store(chi)
	first := time.Date(2026, 11, 1, 6, 0, 0, 0, time.UTC) // 01:00 CDT
	for i, want := range []string{"20261101-0000", "20261101-0015", "20261101-0045", "20261101-0100", "20261101-0115", "20261101-0145", "20261101-0100b", "20261101-0115b", "20261101-0145b", "20261101-0200"} {
		at := first.Add([]time.Duration{-60, -45, -15, 0, 15, 45, 60, 75, 105, 120}[i] * time.Minute)
		if got := Stamp(at); got != want {
			t.Errorf("%s: %s, want %s", at, got, want)
		}
		if back := StampTime(want); !back.Equal(at) {
			t.Errorf("%s reads as %s, want %s", want, back, at)
		}
	}
	// the spring change, and names that aren't stamps
	if got := Stamp(time.Date(2026, 3, 8, 8, 0, 0, 0, time.UTC)); got != "20260308-0300" {
		t.Errorf("spring: %s", got)
	}
	for _, bad := range []string{"2026", "20261101-0100c", ""} {
		if !StampTime(bad).IsZero() {
			t.Errorf("%q read as a time", bad)
		}
	}
	// Lord Howe's clocks go back half an hour
	lh, err := time.LoadLocation("Australia/Lord_Howe")
	if err != nil {
		return
	}
	zone.Store(lh)
	a := time.Date(2026, 4, 4, 14, 45, 0, 0, time.UTC) // 01:45 +11
	if x, y := Stamp(a), Stamp(a.Add(30*time.Minute)); x != "20260405-0145" || y != "20260405-0145b" {
		t.Errorf("Lord Howe: %s then %s", x, y)
	}
}

// packratd never reads the zone from time.Local, which stays as Go loaded
// it: a time.Now(), time.Local or t.Local() there would keep the old zone
// after a change (#43, #375). pkr runs for a moment and may.
func TestPackratdAsksHere(t *testing.T) {
	bad := regexp.MustCompile(`\btime\.Now\(\)|\btime\.Local\b|[^z]\.Local\(\)`)
	for _, root := range []string{"..", "../../cmd/packratd"} {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || filepath.Base(filepath.Dir(p)) == "tz" {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			for i, l := range strings.Split(string(b), "\n") {
				if c := strings.TrimSpace(l); strings.HasPrefix(c, "//") {
					continue
				}
				if bad.MatchString(l) {
					t.Errorf("%s:%d: use tz.Now() or tz.Local(): %s", p, i+1, strings.TrimSpace(l))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// #451: names made in another time zone keep their order here: a "b" on an
// hour that happens once, and an hour this zone skips.
func TestStampFromAnotherZone(t *testing.T) {
	t.Cleanup(func() { zone.Store(nil) })
	for name, names := range map[string][]string{
		"UTC":             {"20261025-010000", "20261025-020000", "20261025-023000", "20261025-025959", "20261025-020000b", "20261025-020200b", "20261025-025959b", "20261025-030000"},
		"America/Chicago": {"20260308-015959", "20260308-020000", "20260308-023000", "20260308-025959", "20260308-030000"},
	} {
		z, err := time.LoadLocation(name)
		if err != nil {
			t.Skip(err)
		}
		zone.Store(z)
		last := time.Time{}
		for _, n := range names {
			at := StampSecondsTime(n)
			if !at.After(last) {
				t.Errorf("%s: %s is %s, not after %s", name, n, at, last)
			}
			last = at
		}
	}
}
