package recovery

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/manage"
	"packrat/internal/restic"
	"packrat/internal/sys"
)

func TestReachPool(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "empty"), nil, 0o600) //nolint:errcheck
	repo := sys.RecoveryMount + "/tank/backups/restic"
	h := &sys.Fake{Dir: root, OK: []string{"zpool"}, ModTimes: map[string]time.Time{repo + "/config": time.Unix(1, 0)}, Files: map[string]string{"/proc/self/mounts": "empty"}}
	p := inventory.Pool{ID: "zfs-tank", Name: "tank", Engine: "zfs", UUID: "111", NotExported: true}
	m := &Manager{Host: h, Inventory: func(context.Context) (*inventory.Inventory, error) {
		return &inventory.Inventory{Pools: []inventory.Pool{p}}, nil
	}}
	q := Request{Pool: "zfs-tank", Access: restic.Access{Repo: config.Repo{Kind: "local", Path: "/tank/backups/restic"}}}
	at := ""
	read := func(a restic.Access) error { at = a.Repo.Path; return nil }
	if err := m.reach(context.Background(), q, read); err == nil || !strings.Contains(err.Error(), "old NAS is off") || len(h.Calls) > 0 {
		t.Fatalf("not asked first: %v %v", err, h.Calls)
	}
	q.OldOff = true
	// as on the sheet, or in the pool's own terms
	for _, f := range []string{"/tank/backups/restic", "backups/restic"} {
		h.Calls, at, q.Repo.Path = nil, "", f
		if err := m.reach(context.Background(), q, read); err != nil || at != repo {
			t.Fatalf("%s: %q %v", f, at, err)
		}
		i, e := slices.Index(h.Calls, strings.Join(sys.RecoveryZFSImport("111", true), " ")), slices.Index(h.Calls, "zpool export "+sys.RecoveryPool)
		if last := len(h.Calls) - 1; i < 0 || !slices.Contains(h.Calls[i:], "zpool export "+sys.RecoveryPool) || e < 0 {
			t.Errorf("not imported read-only and let go again: %v (%d)", h.Calls, last)
		}
	}
	q.Repo.Path = "/tank/other"
	if err := m.reach(context.Background(), q, read); err == nil || !strings.Contains(err.Error(), "no restic repository") {
		t.Errorf("a folder without a repository: %v", err)
	}
	if h.Calls[len(h.Calls)-1] == "" || !slices.Contains(h.Calls, "zpool export "+sys.RecoveryPool) {
		t.Errorf("the pool stayed: %v", h.Calls)
	}
}

// A folder of the system is never opened, with a pool or without one.
func TestReachSystem(t *testing.T) {
	h := &sys.Fake{Dir: t.TempDir(), ModTimes: map[string]time.Time{"/etc/config": time.Unix(1, 0)}}
	m := &Manager{Host: h, Inventory: func(context.Context) (*inventory.Inventory, error) {
		return &inventory.Inventory{Pools: []inventory.Pool{{ID: "md0", Name: "md0", Engine: "mdadm", Imported: true, Mountpoint: "/mnt/a"}}}, nil
	}}
	for _, pool := range []string{"", "md0"} {
		q := Request{Pool: pool, Access: restic.Access{Repo: config.Repo{Kind: "local", Path: "/etc"}}}
		if err := m.reach(context.Background(), q, func(a restic.Access) error { t.Errorf("%q: opened %s", pool, a.Repo.Path); return nil }); err == nil {
			t.Errorf("%q: not refused", pool)
		}
	}
}

func TestFindSnap(t *testing.T) {
	c := manage.Candidate{Pool: inventory.Pool{ID: "snapraid", Engine: "snapraid"}, SnapRAID: &manage.SnapCandidate{Filesystems: []manage.ProbedFS{{UUID: "a"}, {UUID: "b"}, {UUID: "x"}}}}
	rec := config.ManagedPool{Disks: []config.PoolDisk{{UUID: "A"}, {UUID: "b"}}}
	if _, gone, ok := findSnap([]manage.Candidate{c}, rec); !ok || gone != 0 {
		t.Errorf("all here: %v %d", ok, gone)
	}
	rec.Disks = append(rec.Disks, config.PoolDisk{UUID: "c"})
	if _, gone, ok := findSnap([]manage.Candidate{c}, rec); !ok || gone != 1 {
		t.Errorf("one gone: %v %d", ok, gone)
	}
	rec.Disks = []config.PoolDisk{{UUID: "z"}}
	if _, _, ok := findSnap([]manage.Candidate{c}, rec); ok {
		t.Error("another array's disks were taken for it")
	}
}
