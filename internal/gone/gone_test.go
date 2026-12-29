package gone

import (
	"slices"
	"testing"

	"packrat/internal/config"
)

func TestApply(t *testing.T) {
	b := config.Backups{
		Snapshots: []config.SnapshotPlan{
			{Name: "only", Datasets: []string{"tank/photos"}},
			{Name: "inside", Datasets: []string{"tank/photos/2026"}},
			{Name: "mixed", Datasets: []string{"tank/photos", "tank/docs"}},
			{Name: "lookalike", Datasets: []string{"tank/photos-old"}},
			{Name: "btrfs", Subvolumes: []string{"fast/projects", "fast/other"}},
		},
		Restic: []config.ResticPlan{
			{Name: "src", Sources: []string{"/tank/photos/raw", "/tank/docs"}, Repo: config.Repo{Kind: "b2"}},
			{Name: "repo", Sources: []string{"/tank/docs"}, Repo: config.Repo{Kind: "local", Path: "/tank/photos/restic"}},
			{Name: "all", Sources: []string{"/tank/photos"}, Repo: config.Repo{Kind: "b2"}},
		},
		Replication: []config.ReplicationPlan{
			{Name: "from", Datasets: []string{"tank/photos", "tank/docs"}, Target: config.ReplTarget{Kind: "ssh", Dataset: "tank/photos"}},
			{Name: "into", Datasets: []string{"tank/docs"}, Target: config.ReplTarget{Kind: "local", Dataset: "tank/photos/copies"}},
			{Name: "solo", Datasets: []string{"tank/photos"}, Target: config.ReplTarget{Kind: "local", Dataset: "backup/v"}},
		},
	}
	y := config.Syncs{
		Rsync:  []config.RsyncJob{{Name: "pull", Local: "/tank/photos/laptop"}, {Name: "keep", Local: "/tank/photos-old"}},
		Rclone: []config.RcloneJob{{Name: "up", From: "/tank/photos", To: "b2:x"}, {Name: "down", From: "b2:y", To: "/tank/docs"}},
	}
	nb, ny, bl, yl := Gone{Datasets: []string{"tank/photos"}, Paths: []string{"/tank/photos"}}.Apply(b, y)
	want := []string{
		"- snapshot plan only", "- snapshot plan inside", "~ snapshot plan mixed: - tank/photos",
		"~ restic plan src: - /tank/photos/raw", "- restic plan repo (its repository /tank/photos/restic is deleted)", "- restic plan all (its repository and snapshots stay)",
		"~ replication plan from: - tank/photos", "- replication plan into (its copies in tank/photos/copies are deleted)", "- replication plan solo (its copies on the target stay)",
	}
	if !slices.Equal(bl, want) {
		t.Errorf("backups:\n%q\nwant\n%q", bl, want)
	}
	if !slices.Equal(yl, []string{"- rsync job pull", "- rclone job up"}) {
		t.Errorf("syncs: %q", yl)
	}
	if len(nb.Snapshots) != 3 || nb.Snapshots[0].Name != "mixed" || !slices.Equal(nb.Snapshots[0].Datasets, []string{"tank/docs"}) || nb.Snapshots[1].Name != "lookalike" {
		t.Errorf("snapshots: %+v", nb.Snapshots)
	}
	if len(nb.Restic) != 1 || !slices.Equal(nb.Restic[0].Sources, []string{"/tank/docs"}) || len(nb.Replication) != 1 || !slices.Equal(nb.Replication[0].Datasets, []string{"tank/docs"}) {
		t.Errorf("restic %+v, replication %+v", nb.Restic, nb.Replication)
	}
	if len(ny.Rsync) != 1 || ny.Rsync[0].Name != "keep" || len(ny.Rclone) != 1 || ny.Rclone[0].Name != "down" {
		t.Errorf("syncs: %+v", ny)
	}
	// a Btrfs subvolume
	_, _, bl, _ = Gone{Subvolume: "fast/projects", Paths: []string{"/mnt/fast/projects"}}.Apply(b, y)
	if !slices.Equal(bl, []string{"~ snapshot plan btrfs: - fast/projects"}) {
		t.Errorf("subvolume: %q", bl)
	}
	// nothing that uses it
	if _, _, bl, yl = (Gone{Datasets: []string{"other/x"}, Paths: []string{"/other/x"}}).Apply(b, y); len(bl)+len(yl) != 0 {
		t.Errorf("unrelated: %q %q", bl, yl)
	}
	// a dataset without a mount point ("-", none, legacy) loses no folders
	if _, _, bl, _ = (Gone{Datasets: []string{"zz/x"}, Paths: []string{"-"}}).Apply(b, y); len(bl) != 0 {
		t.Errorf("no mountpoint: %q", bl)
	}
}

func TestMove(t *testing.T) {
	b := config.Backups{
		Snapshots:   []config.SnapshotPlan{{Name: "h", Datasets: []string{"tank/a", "tank/a/x", "tank/ab"}}},
		Restic:      []config.ResticPlan{{Name: "r", Sources: []string{"/tank/a/docs", "/tank/a/fixed/y", "/tank/ab"}, Repository: "r", Repo: config.Repo{Kind: "local", Path: "/tank/a/restic"}}},
		Repos:       []config.ResticRepo{{Name: "r", Repo: config.Repo{Kind: "local", Path: "/tank/a/restic"}}},
		Replication: []config.ReplicationPlan{{Name: "p", Datasets: []string{"tank/a"}, Target: config.ReplTarget{Kind: "local", Dataset: "tank/a/copies"}}},
	}
	y := config.Syncs{Rsync: []config.RsyncJob{{Name: "s", Local: "/tank/a/laptop"}}, Rclone: []config.RcloneJob{{Name: "c", Mode: "sync", From: "/tank/a", To: "b2:x", SourceFS: "/tank/a|zfs|tank/a|/"}}}
	// tank/a → tank/b; its child fixed has a mountpoint of its own
	mv := Move{From: "tank/a", To: "tank/b", Paths: map[string]string{"/tank/a": "/tank/b", "/tank/a/x": "/tank/b/x", "/tank/a/fixed": "/tank/a/fixed"}}
	nb, ny, bl, yl := mv.Apply(b, y)
	if !slices.Equal(nb.Snapshots[0].Datasets, []string{"tank/b", "tank/b/x", "tank/ab"}) {
		t.Errorf("snapshot: %v", nb.Snapshots[0].Datasets)
	}
	if !slices.Equal(nb.Restic[0].Sources, []string{"/tank/b/docs", "/tank/a/fixed/y", "/tank/ab"}) || nb.Repos[0].Repo.Path != "/tank/b/restic" {
		t.Errorf("restic: %+v %+v", nb.Restic[0], nb.Repos)
	}
	if nb.Replication[0].Datasets[0] != "tank/b" || nb.Replication[0].Target.Dataset != "tank/b/copies" {
		t.Errorf("replication: %+v", nb.Replication[0])
	}
	if ny.Rsync[0].Local != "/tank/b/laptop" || ny.Rclone[0].From != "/tank/b" || ny.Rclone[0].SourceFS != "" {
		t.Errorf("syncs: %+v", ny)
	}
	if len(bl) != 6 || len(yl) != 2 || bl[0] != "snapshot plan h: tank/a → tank/b" {
		t.Errorf("lines: %q %q", bl, yl)
	}
	// the old plans are left as they were
	if b.Snapshots[0].Datasets[0] != "tank/a" || y.Rsync[0].Local != "/tank/a/laptop" {
		t.Error("Apply changed its input")
	}
}

// A restic plan that ran after a removed rclone job goes back to Manual;
// one after a job that stays keeps following it (#215).
func TestApplyFollowers(t *testing.T) {
	b := config.Backups{Restic: []config.ResticPlan{
		{Name: "drive", Sources: []string{"/tank/drive", "/other/docs"}, Every: "after", After: "drive-copy"},
		{Name: "keep", Sources: []string{"/other/keep"}, Every: "after", After: "keep-copy"},
	}}
	y := config.Syncs{Rclone: []config.RcloneJob{
		{Name: "drive-copy", Mode: "copy", From: "gdrive:", To: "/tank/drive"},
		{Name: "keep-copy", Mode: "copy", From: "gdrive:k", To: "/other/keep"},
	}}
	nb, ny, bl, _ := Gone{Paths: []string{"/tank"}}.Apply(b, y)
	if len(ny.Rclone) != 1 || len(nb.Restic) != 2 {
		t.Fatalf("left %+v %+v", nb.Restic, ny.Rclone)
	}
	if p := nb.Restic[0]; p.Every != "manual" || p.After != "" || !slices.Equal(p.Sources, []string{"/other/docs"}) {
		t.Errorf("drive = %+v", p)
	}
	if p := nb.Restic[1]; p.Every != "after" || p.After != "keep-copy" {
		t.Errorf("keep = %+v", p)
	}
	if !slices.Contains(bl, "~ restic plan drive: runs after rclone job drive-copy, which is removed: now Manual") {
		t.Errorf("lines = %q", bl)
	}
}

// #252: destroying an unrelated dataset kept every "after" restic plan's
// trigger only if the follow-up could see the sync jobs; UpdateBackups ran
// with none, so every plan after an rclone job went to Manual.
func TestUpdateBackupsKeepsFollowers(t *testing.T) {
	st := &config.Store{Dir: t.TempDir()}
	if err := st.SaveBackups(config.Backups{Restic: []config.ResticPlan{
		{Name: "drive", Sources: []string{"/other/drive"}, Repo: config.Repo{Kind: "b2"}, Every: "after", After: "drive-copy"},
		{Name: "gone-job", Sources: []string{"/other/docs"}, Repo: config.Repo{Kind: "b2"}, Every: "after", After: "tank-copy"},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSyncs(config.Syncs{Rclone: []config.RcloneJob{
		{Name: "drive-copy", Mode: "copy", From: "gdrive:", To: "/other/drive"},
		{Name: "tank-copy", Mode: "copy", From: "gdrive:t", To: "/tank/t"},
	}}); err != nil {
		t.Fatal(err)
	}
	// an unrelated dataset: nothing changes
	if bl, err := UpdateBackups(st, Gone{Datasets: []string{"tank/scratch"}, Paths: []string{"/tank/scratch"}}); err != nil || len(bl) != 0 {
		t.Fatalf("unrelated destroy changed backups: %q %v", bl, err)
	}
	// /tank goes: tank-copy is removed, so only gone-job goes to Manual
	bl, err := UpdateBackups(st, Gone{Paths: []string{"/tank"}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := st.Backups()
	if b.Restic[0].Every != "after" || b.Restic[1].Every != "manual" {
		t.Fatalf("plans %+v (lines %q)", b.Restic, bl)
	}
	// and with no sync jobs given at all, no plan is switched
	nb, _, _, _ := Gone{Paths: []string{"/elsewhere"}}.Apply(config.Backups{Restic: []config.ResticPlan{{Name: "x", Every: "after", After: "j"}}}, config.Syncs{})
	if nb.Restic[0].Every != "after" {
		t.Fatal("a plan switched to Manual for a job it wasn't given")
	}
}

// Btrfs replication plans lose a deleted subvolume, and go when the folder
// their copies are in goes (Phase 24).
func TestApplyBtrfsReplication(t *testing.T) {
	b := config.Backups{Replication: []config.ReplicationPlan{
		{Name: "two", Subvolumes: []string{"fast/projects", "fast/other"}, Target: config.ReplTarget{Kind: "ssh", Path: "/mnt/fast/projects"}},
		{Name: "one", Subvolumes: []string{"fast/projects/a"}, Target: config.ReplTarget{Kind: "ssh", Path: "/x"}},
		{Name: "into", Subvolumes: []string{"fast/other"}, Target: config.ReplTarget{Kind: "local", Path: "/mnt/fast/projects/copies"}},
	}}
	nb, _, bl, _ := Gone{Subvolume: "fast/projects", Paths: []string{"/mnt/fast/projects"}}.Apply(b, config.Syncs{})
	if !slices.Equal(bl, []string{"~ replication plan two: - fast/projects", "- replication plan one (its copies on the target stay)", "- replication plan into (its copies in /mnt/fast/projects/copies are deleted)"}) {
		t.Errorf("%q", bl)
	}
	if len(nb.Replication) != 1 || !slices.Equal(nb.Replication[0].Subvolumes, []string{"fast/other"}) {
		t.Errorf("%+v", nb.Replication)
	}
}
