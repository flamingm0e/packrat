package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Phase 13: plans saved with their own repository move to repositories
// named after them (keeping restic-<plan>.* secrets); plans writing to the
// same place share the first one's; the move is saved once, and a plan's
// Repo is never written twice.
func TestMigrateRestic(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	old := `[[restic]]
name = "cloud"
sources = ["/tank/photos"]
every = "daily"
time = "04:00"
enabled = true
[restic.repo]
kind = "b2"
bucket = "nas-restic"
prefix = "packrat"
[restic.keep]
daily = 7

[[restic]]
name = "docs"
sources = ["/tank/docs"]
every = "manual"
enabled = true
[restic.repo]
kind = "b2"
bucket = "nas-restic"
prefix = "/packrat/"
[restic.keep]
daily = 30

[[restic]]
name = "local"
sources = ["/tank/photos"]
every = "manual"
enabled = true
[restic.repo]
kind = "local"
path = "/tank/restic"
[restic.keep]
frequent = 3
`
	if err := os.WriteFile(filepath.Join(s.Dir, "backups.toml"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := s.Backups()
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Repos) != 2 || b.Repos[0].Name != "cloud" || b.Repos[1].Name != "local" {
		t.Fatalf("repos = %+v", b.Repos)
	}
	if b.Restic[1].Repository != "cloud" || b.Restic[1].Repo.Bucket != "nas-restic" || b.Restic[2].Repository != "local" {
		t.Errorf("plans = %+v", b.Restic)
	}
	if !strings.Contains(b.ResticNote, "cloud, docs used the same repository, so they now share cloud") {
		t.Errorf("note = %q", b.ResticNote)
	}
	if moved, err := s.MigrateRestic(); err != nil || !moved {
		t.Fatalf("migrate: %v %v", moved, err)
	}
	if moved, _ := s.MigrateRestic(); moved {
		t.Error("migrated twice")
	}
	raw, _ := os.ReadFile(filepath.Join(s.Dir, "backups.toml"))
	if strings.Count(string(raw), "[restic.repo]") != 0 || strings.Count(string(raw), "[restic_repo.repo]") != 2 || !strings.Contains(string(raw), `repository = "cloud"`) {
		t.Errorf("saved:\n%s", raw)
	}
	b2, err := s.Backups()
	if err != nil || b2.Restic[1].Repo.Bucket != "nas-restic" || b2.ResticNote != b.ResticNote {
		t.Errorf("read back: %+v %v", b2, err)
	}
}
