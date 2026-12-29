package subvols

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/sys"
)

func setup(t *testing.T) (*Manager, *sys.Fake) {
	t.Helper()
	m := "/mnt/fast"
	f := &sys.Fake{Dir: "testdata", Commands: map[string]string{
		"findmnt -n -o OPTIONS " + m:                           "opts.txt",
		"btrfs subvolume list -p -u -q -R " + m:                "list.txt",
		"btrfs subvolume list -r " + m:                         "ro.txt",
		"btrfs subvolume list -s " + m:                         "snaps.txt",
		"btrfs property get " + m + "/photos compression":      "comp-zstd3.txt",
		"btrfs property get " + m + "/projects compression":    "empty.txt",
		"btrfs property get " + m + "/vms compression":         "empty.txt",
		"btrfs property get " + m + "/photos/2025 compression": "empty.txt",
		"lsattr -d " + m + "/vms":                              "lsattr-c.txt",
		"lsattr -d " + m + "/photos":                           "lsattr.txt",
		"lsattr -d " + m + "/projects":                         "lsattr.txt",
		"lsattr -d " + m + "/photos/2025":                      "lsattr.txt",
	}, ModTimes: map[string]time.Time{m + "/photos": {}, m + "/photos/2025": {}, m + "/vms": {}, m + "/projects": {}},
		OK: []string{"btrfs subvolume ", "btrfs property set ", "chattr ", "mkdir ", "mv "}}
	inv := &inventory.Inventory{Pools: []inventory.Pool{{ID: "btrfs-fastpool", Name: "fastPool", Engine: "btrfs", Imported: true, Mountpoint: m, Layout: "raid1 · 2 devices", UUID: "0b41b9f9-cd2e-4236-afa6-9d90b88f24b4"}}}
	st := &config.Store{Dir: t.TempDir()}
	if err := st.SavePool(config.ManagedPool{ID: "btrfs-fastpool", Name: "fastPool", Engine: "btrfs", How: "adopted"}); err != nil {
		t.Fatal(err)
	}
	return &Manager{Host: f, Store: st, Inventory: func(context.Context) (*inventory.Inventory, error) { return inv, nil },
		Now: func() time.Time { return time.Date(2026, 12, 6, 12, 0, 0, 0, time.Local) }}, f
}

func TestList(t *testing.T) {
	m, _ := setup(t)
	ov, err := m.List(context.Background(), "fastPool")
	if err != nil {
		t.Fatal(err)
	}
	if ov.Pool != "btrfs-fastpool" || ov.MountCompression != "zstd:1" || ov.ReadOnly != "" {
		t.Errorf("overview: %+v", ov)
	}
	got := map[string]Subvol{}
	for _, s := range ov.Subvolumes {
		got[s.Path] = s
	}
	if len(got) != 4 || got["photos"].Compression != "zstd:3" || got["photos"].Snapshots != 2 || !got["vms"].NoCOW || got["photos"].Newest == nil || got["photos"].Newest.Day() != 6 {
		t.Errorf("subvolumes: %+v", ov.Subvolumes)
	}
	if len(ov.Snapshots) != 2 || ov.Snapshots[0].Path != ".snapshots/photos/before-cleanup" || ov.Snapshots[0].Of != "photos" {
		t.Errorf("snapshots (newest first): %+v", ov.Snapshots)
	}
}

func TestPlans(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	cmds := func(q Request) string {
		t.Helper()
		pl, err := m.Plan(ctx, q)
		if err != nil {
			t.Fatalf("%+v: %v", q, err)
		}
		return strings.Join(pl.Commands, "\n")
	}
	if c := cmds(Request{Action: "create", Pool: "fastPool", Path: "vms/win11", Preset: "vm"}); c != "btrfs subvolume create /mnt/fast/vms/win11\nchattr +C /mnt/fast/vms/win11" {
		t.Errorf("create: %s", c)
	}
	if c := cmds(Request{Action: "create", Pool: "fastPool", Path: "media", Preset: "media"}); !strings.Contains(c, "btrfs property set /mnt/fast/media compression none") {
		t.Errorf("create media: %s", c)
	}
	in := ""
	if c := cmds(Request{Action: "set", Pool: "fastPool", Path: "photos", Compression: &in}); c != `btrfs property set /mnt/fast/photos compression ""` {
		t.Errorf("set: %s", c)
	}
	if c := cmds(Request{Action: "snapshot", Pool: "fastPool", Path: "photos"}); c != "mkdir -p /mnt/fast/.snapshots/photos\nbtrfs subvolume snapshot -r /mnt/fast/photos /mnt/fast/.snapshots/photos/manual-2026-12-06-1200" {
		t.Errorf("snapshot: %s", c)
	}
	if c := cmds(Request{Action: "rename", Pool: "fastPool", Path: "photos", NewPath: "pictures"}); c != "mv -T /mnt/fast/photos /mnt/fast/pictures" {
		t.Errorf("rename: %s", c)
	}
	pl, err := m.Plan(ctx, Request{Action: "delete", Pool: "fastPool", Path: "photos", WithSnapshots: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "btrfs subvolume delete /mnt/fast/photos/2025\nbtrfs subvolume delete /mnt/fast/photos\nbtrfs subvolume delete /mnt/fast/.snapshots/photos/before-cleanup\nbtrfs subvolume delete /mnt/fast/.snapshots/photos/initial"
	if c := strings.Join(pl.Commands, "\n"); c != want || pl.Pkr != "pkr subvolume delete fastPool/photos --recursive --with-snapshots" {
		t.Errorf("delete:\n%s\n%s", c, pl.Pkr)
	}
	// #117: the same path holding another subvolume needs a new review
	f.Commands["btrfs subvolume list -p -u -q -R /mnt/fast"] = "list-replaced.txt"
	if _, err := m.Apply(ctx, Request{Action: "delete", Pool: "fastPool", Path: "photos", WithSnapshots: true, Revision: pl.Revision, Confirm: "fastPool/photos"}); !errors.Is(err, ErrStale) {
		t.Errorf("a replaced subvolume was deleted on the old review: %v", err)
	}
	f.Commands["btrfs subvolume list -p -u -q -R /mnt/fast"] = "list.txt"
	// apply wants the typed name
	q := Request{Action: "delete", Pool: "fastPool", Path: "photos", WithSnapshots: true, Revision: pl.Revision}
	if _, err := m.Apply(ctx, q); err == nil || !strings.Contains(err.Error(), "type fastPool/photos") {
		t.Errorf("unconfirmed delete: %v", err)
	}
	q.Confirm = "fastPool/photos"
	if res, err := m.Apply(ctx, q); err != nil || !res.OK || len(res.Log) != 4 {
		t.Errorf("delete: %v %+v", err, res)
	}
	for _, c := range []struct {
		q    Request
		want string
	}{
		{Request{Action: "create", Pool: "fastPool", Path: "photos"}, "already exists"},
		{Request{Action: "create", Pool: "fastPool", Path: "a/b"}, "doesn't exist"},
		{Request{Action: "create", Pool: "fastPool", Path: ".snapshots"}, "letters, digits"},
		{Request{Action: "create", Pool: "fastPool", Path: "../etc"}, "letters, digits"},
		{Request{Action: "rename", Pool: "fastPool", Path: "photos", NewPath: "photos/x"}, "not inside"},
		{Request{Action: "snapshot", Pool: "fastPool", Path: "nope"}, "isn't a subvolume"},
		{Request{Action: "create", Pool: "tank", Path: "x"}, "no Btrfs pool"},
	} {
		if _, err := m.Plan(ctx, c.q); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.q, err, c.want)
		}
	}
}

func TestFollow(t *testing.T) {
	b := config.Backups{Snapshots: []config.SnapshotPlan{{Name: "h", Subvolumes: []string{"fastPool/photos", "fastPool/photos/2025", "fastPool/photosx", "vault/photos"}}},
		Restic: []config.ResticPlan{{Name: "r", Sources: []string{"/mnt/fast/photos/raw", "/mnt/fast/other"}}}}
	y := config.Syncs{Rsync: []config.RsyncJob{{Name: "s", Local: "/mnt/fast/photos"}}, Rclone: []config.RcloneJob{{Name: "c", Mode: "sync", From: "/mnt/fast/photos/x", To: "b2:photos", SourceFS: "/mnt/fast/photos|btrfs|u|/photos"}}}
	nb, ny, bl, yl := follow(b, y, "fastPool", "photos", "pictures", "/mnt/fast/photos", "/mnt/fast/pictures")
	if got := nb.Snapshots[0].Subvolumes; got[0] != "fastPool/pictures" || got[1] != "fastPool/pictures/2025" || got[2] != "fastPool/photosx" || got[3] != "vault/photos" {
		t.Errorf("snapshot plan: %v", got)
	}
	if nb.Restic[0].Sources[0] != "/mnt/fast/pictures/raw" || nb.Restic[0].Sources[1] != "/mnt/fast/other" || ny.Rsync[0].Local != "/mnt/fast/pictures" || ny.Rclone[0].From != "/mnt/fast/pictures/x" || ny.Rclone[0].To != "b2:photos" || ny.Rclone[0].SourceFS != "" {
		t.Errorf("paths: %+v %+v", nb.Restic, ny)
	}
	if len(bl) != 3 || len(yl) != 2 || b.Snapshots[0].Subvolumes[0] != "fastPool/photos" {
		t.Errorf("lines %v %v, or the original changed", bl, yl)
	}
}

// #292: a rename that would move a restic repository into a folder an
// rclone job mirrors into is refused in the plan.
func TestRenameRefusesOverlap(t *testing.T) {
	m, _ := setup(t)
	ctx := context.Background()
	m.Store.SaveBackups(config.Backups{Restic: []config.ResticPlan{{Name: "proj", Repo: config.Repo{Kind: "local", Path: "/mnt/fast/projects/repo"}}}}) //nolint:errcheck
	m.Store.SaveSyncs(config.Syncs{Rclone: []config.RcloneJob{{Name: "desk", Mode: "sync", From: "drive:desk", To: "/mnt/fast/photos"}}})               //nolint:errcheck
	_, err := m.Plan(ctx, Request{Action: "rename", Pool: "fastPool", Path: "projects", NewPath: "photos/imported"})
	if !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "after the rename") {
		t.Errorf("rename into the mirror: %v", err)
	}
	if _, err := m.Plan(ctx, Request{Action: "rename", Pool: "fastPool", Path: "projects", NewPath: "work"}); err != nil {
		t.Errorf("a harmless rename: %v", err)
	}
}

// #121: when moving the snapshot folder fails, the subvolume moves back.
func TestRenameRollsBack(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	f.ModTimes["/mnt/fast/.snapshots/photos"] = time.Time{}
	f.Exit = map[string]int{"mv -T /mnt/fast/.snapshots/photos /mnt/fast/.snapshots/pictures": 1}
	f.Commands["mv -T /mnt/fast/.snapshots/photos /mnt/fast/.snapshots/pictures"] = "empty.txt"
	q := Request{Action: "rename", Pool: "fastPool", Path: "photos", NewPath: "pictures"}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	res, err := m.Apply(ctx, q)
	if err != nil || res.OK {
		t.Fatalf("apply should fail: %v %+v", err, res)
	}
	if got := strings.Join(res.Log, "\n"); !strings.Contains(got, "$ mv -T /mnt/fast/pictures /mnt/fast/photos") {
		t.Errorf("the subvolume wasn't moved back:\n%s", got)
	}
}

// Deleting a subvolume takes it out of the backup plans and sync jobs that
// use it (owner, 2026-12-07).
func TestDeleteUpdatesPlans(t *testing.T) {
	m, _ := setup(t)
	ctx := context.Background()
	m.Store.SaveBackups(config.Backups{ //nolint:errcheck
		Snapshots: []config.SnapshotPlan{{Name: "daily", Subvolumes: []string{"fastPool/photos", "fastPool/projects"}, Every: "daily"}},
		Restic:    []config.ResticPlan{{Name: "cloud", Sources: []string{"/mnt/fast/photos/2025", "/mnt/fast/projects"}, Repo: config.Repo{Kind: "b2", Bucket: "b"}}},
	})
	m.Store.SaveSyncs(config.Syncs{Rsync: []config.RsyncJob{{Name: "cam", Local: "/mnt/fast/photos/cam"}}}) //nolint:errcheck
	q := Request{Action: "delete", Pool: "fastPool", Path: "photos", Confirm: "fastPool/photos"}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(pl.Commands, "\n")
	for _, w := range []string{"~ /etc/packrat/backups.toml\n    ~ snapshot plan daily: - fastPool/photos\n    ~ restic plan cloud: - /mnt/fast/photos/2025", "~ /etc/packrat/syncs.toml\n    - rsync job cam"} {
		if !strings.Contains(all, w) {
			t.Errorf("missing %q in\n%s", w, all)
		}
	}
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q); err != nil || !res.OK {
		t.Fatalf("delete = %+v %v", res, err)
	}
	b, _ := m.Store.Backups()
	y, _ := m.Store.Syncs()
	if strings.Join(b.Snapshots[0].Subvolumes, ",") != "fastPool/projects" || strings.Join(b.Restic[0].Sources, ",") != "/mnt/fast/projects" || len(y.Rsync) != 0 {
		t.Errorf("after: %+v %+v", b, y)
	}
	// deleting a snapshot only changes no plan
	m.Store.SaveSyncs(config.Syncs{Rsync: []config.RsyncJob{{Name: "cam", Local: "/mnt/fast/photos/cam"}}}) //nolint:errcheck
	if pl, err := m.Plan(ctx, Request{Action: "delete", Pool: "fastPool", Path: ".snapshots/photos/initial"}); err != nil || strings.Contains(strings.Join(pl.Commands, "\n"), "syncs.toml") {
		t.Errorf("snapshot delete = %v %v", pl, err)
	}
}

// Btrfs replication plans follow a rename, and the snapshot their next run
// starts from can't be deleted by itself (Phase 24).
func TestReplicationPlans(t *testing.T) {
	b := config.Backups{Replication: []config.ReplicationPlan{{Name: "cold", Subvolumes: []string{"fastPool/photos", "fastPool/vms"}, Target: config.ReplTarget{Kind: "local", Path: "/mnt/fast/photos/copies"}}}}
	nb, _, bl, _ := follow(b, config.Syncs{}, "fastPool", "photos", "pictures", "/mnt/fast/photos", "/mnt/fast/pictures")
	if p := nb.Replication[0]; p.Subvolumes[0] != "fastPool/pictures" || p.Subvolumes[1] != "fastPool/vms" || p.Target.Path != "/mnt/fast/pictures/copies" || len(bl) != 2 || b.Replication[0].Subvolumes[0] != "fastPool/photos" {
		t.Errorf("%+v %v", p, bl)
	}
	if !isSnap("cold/photos/packrat-repl-cold-20261201-020000", "", true) || isSnap("cold/photos/packrat-repl-cold-20261201-020000", "", false) {
		t.Error("a copy is a snapshot until it's made writable")
	}
}

// Copies inside a deleted subvolume go with it, each once.
func TestDeleteWithCopiesInside(t *testing.T) {
	m, f := setup(t)
	raw, err := os.ReadFile("testdata/list.txt")
	if err != nil {
		t.Fatal(err)
	}
	photos := ""
	for _, l := range strings.Split(string(raw), "\n") {
		if mm := reSubList.FindStringSubmatch(l); mm != nil && mm[4] == "photos" {
			photos = mm[3]
		}
	}
	dir := t.TempDir()
	const at = "photos/copies/packrat-repl-cold-20261201-020000"
	list := string(raw) + "ID 900 gen 9 parent 5 top level 5 parent_uuid " + photos + " received_uuid - uuid 11111111-2222-3333-4444-555555555555 path " + at + "\n"
	ro, _ := os.ReadFile("testdata/ro.txt")
	for n, c := range map[string]string{"list.txt": list, "ro.txt": string(ro) + "ID 900 gen 9 top level 5 path " + at + "\n"} {
		if err := os.WriteFile(dir+"/"+n, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range f.Commands {
		if v != "list.txt" && v != "ro.txt" {
			b, err := os.ReadFile("testdata/" + v)
			if err != nil {
				t.Fatal(err)
			}
			os.WriteFile(dir+"/"+v, b, 0o600) //nolint:errcheck
		}
	}
	f.Dir = dir
	pl, err := m.Plan(context.Background(), Request{Action: "delete", Pool: "fastPool", Path: "photos", WithSnapshots: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(pl.Deletes, "\n") + "\n"; strings.Count(got, "fastPool/"+at+"\n") != 1 || strings.Index(got, at) > strings.Index(got, "fastPool/photos\n") {
		t.Errorf("deletes:\n%s", got)
	}
}
