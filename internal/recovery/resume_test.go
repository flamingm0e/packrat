package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/sys"
)

// heldSetup is a NAS with a restored settings backup that isn't resumed: to
// the repositories near and gone, and the linked systems one and two. near
// is here.
func heldSetup(t *testing.T) *Manager {
	t.Helper()
	m := &Manager{Store: &config.Store{Dir: t.TempDir()}, Dir: t.TempDir()}
	if err := m.Store.SaveBackups(config.Backups{Repos: []config.ResticRepo{{Name: "near", Repo: config.Repo{Kind: "local", Path: "/tank/restic"}}}}); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(config.SettingsBackup{Repositories: []string{"near", "gone"}, Systems: []config.SettingsSystem{{Name: "one"}, {Name: "two"}}, Time: "04:00", Keep: config.Keep{Daily: 9}, Created: "2025-01-01T00:00:00Z"})
	if err := writePrivate(m.held(heldSettings), b); err != nil {
		t.Fatal(err)
	}
	if err := m.Store.UpdateRestored(func(r *config.Restored) error {
		r.Host, r.Paused = "vault-01", []config.PausedJob{{Kind: "settings", Name: "near,gone,one,two"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return m
}

func link(t *testing.T, m *Manager, name string) {
	t.Helper()
	if err := m.Store.UpdateSystems(func(s *config.Systems) error {
		s.Links = append(s.Links, config.SystemLink{Name: name})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A place that isn't here yet stays paused, and joins the others when it's
// back (#415).
func TestResumeSettingsInParts(t *testing.T) {
	m := heldSetup(t)
	ctx := context.Background()
	places := func(want ...string) config.SettingsBackup {
		t.Helper()
		c, err := m.Store.Backups()
		if err != nil || c.Settings == nil || !slices.Equal(c.Settings.Places(), want) {
			t.Fatalf("settings = %+v, %v; want %v", c.Settings, err, want)
		}
		return *c.Settings
	}
	paused := func() int {
		r, err := m.Store.Restored()
		if err != nil {
			t.Fatal(err)
		}
		if r == nil {
			return 0
		}
		return len(r.Paused)
	}
	did, err := m.Resume(ctx, nil)
	if err != nil || len(did) != 1 || !strings.Contains(did[0], "to near. Waits for gone, one, two: link one, two again and add the repository gone again") {
		t.Fatalf("first = %q, %v", did, err)
	}
	s := places("near")
	if s.Time != "04:00" || s.Keep.Daily != 9 || s.Created < "2026" || paused() != 1 {
		t.Errorf("settings = %+v, %d paused", s, paused())
	}
	// nothing new: all leaves it alone, by name it says why
	if did, err := m.Resume(ctx, nil); err != nil || len(did) != 0 {
		t.Errorf("again = %q, %v", did, err)
	}
	if _, err := m.Resume(ctx, []config.PausedJob{{Kind: "settings", Name: "near,gone,one,two"}}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "Waits for gone, one, two") {
		t.Errorf("by name = %v", err)
	}
	link(t, m, "two")
	if _, err := m.Resume(ctx, nil); err != nil {
		t.Fatal(err)
	}
	places("near", sys.LinkedRepo("two"))
	if got := m.SettingsWaiting(); !slices.Equal(got, []string{"gone", sys.LinkedRepo("one")}) || paused() != 1 {
		t.Errorf("waiting = %v, %d paused", got, paused())
	}
	link(t, m, "one")
	if err := m.Store.UpdateBackups(func(c *config.Backups) (bool, error) {
		c.Repos = append(c.Repos, config.ResticRepo{Name: "gone", Repo: config.Repo{Kind: "local", Path: "/tank/r2"}})
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if did, err := m.Resume(ctx, nil); err != nil || len(did) != 1 {
		t.Fatalf("last = %q, %v", did, err)
	}
	places("near", "gone", sys.LinkedRepo("two"), sys.LinkedRepo("one"))
	if _, err := os.Stat(m.held(heldSettings)); !errors.Is(err, fs.ErrNotExist) || paused() != 0 {
		t.Errorf("held file: %v, %d paused", err, paused())
	}
}

// Set up by hand instead: nothing waits any more.
func TestDropSettings(t *testing.T) {
	m := heldSetup(t)
	if err := m.DropSettings(); err != nil {
		t.Fatal(err)
	}
	if r, _ := m.Store.Restored(); r != nil && len(r.Paused) > 0 {
		t.Errorf("paused = %+v", r.Paused)
	}
	if got := m.SettingsWaiting(); len(got) != 0 {
		t.Errorf("waiting = %v", got)
	}
	if err := m.DropSettings(); err != nil {
		t.Errorf("twice: %v", err)
	}
}
