package config

import (
	"errors"
	"testing"
)

// #260 and #251: transfers that could write over or delete a restic
// repository.
func TestOverlapsRepo(t *testing.T) {
	remote := Repo{Kind: "rclone", Remote: "drive", Path: "records/restic"}
	local := Repo{Kind: "local", Path: "/tank/backup/restic"}
	for _, c := range []struct {
		name string
		j    RcloneJob
		repo Repo
		want bool
	}{
		{"sync over the remote repo's parent", RcloneJob{Mode: "sync", From: "/tank/docs", To: "drive:records"}, remote, true},
		{"sync into the remote repo", RcloneJob{Mode: "sync", From: "/tank/docs", To: "drive:records/restic/x"}, remote, true},
		{"whole remote", RcloneJob{Mode: "sync", From: "/tank/docs", To: "drive:"}, remote, true},
		{"sibling folder", RcloneJob{Mode: "sync", From: "/tank/docs", To: "drive:records/docs"}, remote, false},
		{"lookalike name", RcloneJob{Mode: "sync", From: "/tank/docs", To: "drive:records/restic-old"}, remote, false},
		{"other remote", RcloneJob{Mode: "sync", From: "/tank/docs", To: "b2:records"}, remote, false},
		{"bisync from side", RcloneJob{Mode: "bisync", From: "drive:records", To: "/tank/x"}, remote, true},
		{"local repo", RcloneJob{Mode: "copy", From: "gdrive:", To: "/tank/backup"}, local, true},
		{"local repo, other folder", RcloneJob{Mode: "copy", From: "gdrive:", To: "/tank/other"}, local, false},
	} {
		if got := c.j.OverlapsRepo(c.repo); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	for _, c := range []struct {
		name string
		j    RsyncJob
		want bool
	}{
		{"mirroring pull into the repo's parent", RsyncJob{Direction: "pull", Local: "/tank/backup", Delete: true}, true},
		{"plain pull into the repo's parent", RsyncJob{Direction: "pull", Local: "/tank/backup"}, true},
		{"versioned pull holding the repo", RsyncJob{Direction: "pull", Local: "/tank/backup", Versions: &Keep{}}, false},
		{"pull inside the repo", RsyncJob{Direction: "pull", Local: "/tank/backup/restic/data", Versions: &Keep{}}, true},
		{"push", RsyncJob{Direction: "push", Local: "/tank/backup"}, false},
		{"elsewhere", RsyncJob{Direction: "pull", Local: "/tank/other"}, false},
	} {
		if got := c.j.OverlapsRepo(local); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// #287: a versioned pull removes old dated folders whole: a repository
// inside one (finished or not) is in the way, one beside them isn't.
func TestVersionedPullRepo(t *testing.T) {
	j := RsyncJob{Direction: "pull", Local: "/tank/backups/desk", Versions: &Keep{}}
	for p, want := range map[string]bool{
		"/tank/backups/desk/20261203-0200/repo":         true,
		"/tank/backups/desk/20261203-0200.incomplete/r": true,
		"/tank/backups/desk/20261203-0200":              true,
		"/tank/backups/desk/repo":                       false,
		"/tank/backups/desk/repo/20261203-0200":         false,
		"/tank/backups/desk2/20261203-0200/repo":        false,
		"/tank/backups":                                 true,
	} {
		if got := j.OverlapsRepo(Repo{Kind: "local", Path: p}); got != want {
			t.Errorf("%s: %v, want %v", p, got, want)
		}
	}
}

// #288: an rclone job writing where a versioned pull keeps its versions
// (the same folder, a parent or a child); a sibling is fine.
func TestRcloneOverVersions(t *testing.T) {
	pull := RsyncJob{Name: "desk", Direction: "pull", Local: "/tank/backups/desk", Versions: &Keep{}}
	for to, want := range map[string]bool{"/tank/backups/desk": true, "/tank/backups": true, "/tank/backups/desk/x": true, "/tank/backups/other": false} {
		y := Syncs{Rsync: []RsyncJob{pull}, Rclone: []RcloneJob{{Name: "docs", Mode: "sync", From: "drive:docs", To: to}}}
		if got := len(LinkProblems(y, Backups{})) > 0; got != want {
			t.Errorf("sync to %s: %v, want %v", to, got, want)
		}
	}
	// bisync writes both sides; copy writes too
	y := Syncs{Rsync: []RsyncJob{pull}, Rclone: []RcloneJob{{Name: "docs", Mode: "bisync", From: "/tank/backups", To: "drive:docs"}}}
	if len(LinkProblems(y, Backups{})) == 0 {
		t.Error("bisync from the versions' parent")
	}
	// a plain (unversioned) pull isn't this rule's business
	y = Syncs{Rsync: []RsyncJob{{Name: "p", Direction: "pull", Local: "/tank/backups/desk"}}, Rclone: []RcloneJob{{Name: "docs", Mode: "copy", From: "drive:docs", To: "/tank/backups"}}}
	if len(LinkProblems(y, Backups{})) != 0 {
		t.Error("unversioned pull")
	}
}

// #285, #292: the store checks syncs.toml and backups.toml together on
// every save, whichever is saved, so two saves at once or a moved folder
// can't put a repository in a mirror; a problem already there doesn't
// stop an unrelated change.
func TestStoreRefusesNewOverlap(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	repo := ResticPlan{Name: "local", Repo: Repo{Kind: "local", Path: "/tank/backups/restic"}}
	if err := s.UpdateBackups(func(b *Backups) (bool, error) { b.Restic = append(b.Restic, repo); return true, nil }); err != nil {
		t.Fatal(err)
	}
	mirror := RsyncJob{Name: "mirror", Direction: "pull", Local: "/tank/backups", Delete: true}
	err := s.UpdateSyncs(func(y *Syncs) (bool, error) { y.Rsync = append(y.Rsync, mirror); return true, nil })
	if !errors.Is(err, ErrOverlap) {
		t.Fatalf("mirror over a repository saved: %v", err)
	}
	if y, _ := s.Syncs(); len(y.Rsync) != 0 {
		t.Error("written anyway")
	}
	// the other order: the job first, then the plan
	s2 := &Store{Dir: t.TempDir()}
	if err := s2.UpdateSyncs(func(y *Syncs) (bool, error) { y.Rsync = append(y.Rsync, mirror); return true, nil }); err != nil {
		t.Fatal(err)
	}
	if err := s2.UpdateBackups(func(b *Backups) (bool, error) { b.Restic = append(b.Restic, repo); return true, nil }); !errors.Is(err, ErrOverlap) {
		t.Fatalf("repository under a mirror saved: %v", err)
	}
	if err := s2.UpdateLinked(func(y Syncs, b *Backups) (*Syncs, bool, error) {
		b.Restic = append(b.Restic, repo)
		return nil, true, nil
	}); !errors.Is(err, ErrOverlap) {
		t.Fatalf("linked save: %v", err)
	}
	// an overlap already in the files doesn't block another change
	if err := s2.SaveBackups(Backups{Restic: []ResticPlan{repo}}); err != nil {
		t.Fatal(err)
	}
	if err := s2.UpdateSyncs(func(y *Syncs) (bool, error) {
		y.Rsync = append(y.Rsync, RsyncJob{Name: "other", Direction: "pull", Local: "/tank/other"})
		return true, nil
	}); err != nil {
		t.Errorf("unrelated change refused: %v", err)
	}
}
