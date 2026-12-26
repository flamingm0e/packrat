package config

import (
	"errors"
	"os"
	"testing"
)

// UpdateBackups edits the file as it is now: a change writes, no change
// and an error write nothing (#169).
func TestUpdateBackups(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	if err := s.SaveBackups(Backups{Snapshots: []SnapshotPlan{{Name: "hourly"}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateBackups(func(b *Backups) (bool, error) {
		b.Restic = append(b.Restic, ResticPlan{Name: "offsite"})
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	b, _ := s.Backups()
	if len(b.Snapshots) != 1 || len(b.Restic) != 1 {
		t.Errorf("after an update = %+v", b)
	}
	st, _ := os.Stat(s.path("backups.toml"))
	boom := errors.New("boom")
	if err := s.UpdateBackups(func(b *Backups) (bool, error) { b.Restic = nil; return true, boom }); err != boom {
		t.Errorf("err = %v", err)
	}
	s.UpdateBackups(func(b *Backups) (bool, error) { b.Snapshots = nil; return false, nil }) //nolint:errcheck
	if b, _ := s.Backups(); len(b.Snapshots) != 1 || len(b.Restic) != 1 {
		t.Errorf("written anyway = %+v", b)
	}
	if st2, _ := os.Stat(s.path("backups.toml")); !st2.ModTime().Equal(st.ModTime()) {
		t.Error("an update with no change rewrote the file")
	}
	if !SamePlans(b.Restic, []ResticPlan{{Name: "offsite", Sources: []string{}}}) || SamePlans(b.Restic, nil) {
		t.Error("SamePlans")
	}
}

// PutJob replaces a job where it is, adds a new one at the end, and
// removes one the source no longer has; UpdateSyncs keeps the rest.
func TestPutJobAndUpdateSyncs(t *testing.T) {
	y := Syncs{Rsync: []RsyncJob{{Name: "a"}, {Name: "b", Local: "/old"}, {Name: "c"}}, Rclone: []RcloneJob{{Name: "r"}}}
	got := y.PutJob("b", Syncs{Rsync: []RsyncJob{{Name: "b", Local: "/new"}}})
	if len(got.Rsync) != 3 || got.Rsync[1].Local != "/new" || len(got.Rclone) != 1 {
		t.Errorf("replace = %+v", got)
	}
	if got := y.PutJob("n", Syncs{Rclone: []RcloneJob{{Name: "n"}}}); len(got.Rclone) != 2 || got.Rclone[1].Name != "n" || len(got.Rsync) != 3 {
		t.Errorf("add = %+v", got)
	}
	if got := y.PutJob("b", Syncs{}); len(got.Rsync) != 2 || got.Rsync[1].Name != "c" {
		t.Errorf("remove = %+v", got)
	}
	s := &Store{Dir: t.TempDir()}
	s.SaveSyncs(y)                                                                                                      //nolint:errcheck
	s.UpdateSyncs(func(c *Syncs) (bool, error) { c.Rclone = append(c.Rclone, RcloneJob{Name: "z"}); return true, nil }) //nolint:errcheck
	if c, _ := s.Syncs(); len(c.Rsync) != 3 || len(c.Rclone) != 2 {
		t.Errorf("updated = %+v", c)
	}
}
