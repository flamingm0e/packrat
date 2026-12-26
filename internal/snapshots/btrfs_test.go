package snapshots

import (
	"context"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/subvols"
	"packrat/internal/sys"
)

func TestBtrfsPlan(t *testing.T) {
	m := "/mnt/fast"
	f := &sys.Fake{Dir: "testdata", Commands: map[string]string{
		"findmnt -n -o OPTIONS " + m:                      "opts.txt",
		"btrfs subvolume list -p -u -q -R " + m:           "btrfs-list.txt",
		"btrfs subvolume list -r " + m:                    "btrfs-ro.txt",
		"btrfs subvolume list -s " + m:                    "btrfs-s.txt",
		"btrfs property get " + m + "/photos compression": "empty.txt",
		"lsattr -d " + m + "/photos":                      "lsattr.txt",
	}, OK: []string{"mkdir ", "btrfs subvolume snapshot ", "btrfs subvolume delete "}}
	st := &config.Store{Dir: t.TempDir()}
	if err := st.SavePool(config.ManagedPool{ID: "btrfs-fastpool", Name: "fastPool", Engine: "btrfs", How: "adopted"}); err != nil {
		t.Fatal(err)
	}
	inv := &inventory.Inventory{Pools: []inventory.Pool{{ID: "btrfs-fastpool", Name: "fastPool", Engine: "btrfs", Imported: true, Mountpoint: m}}}
	sv := &subvols.Manager{Host: f, Store: st, Inventory: func(context.Context) (*inventory.Inventory, error) { return inv, nil }}
	plan := config.SnapshotPlan{Name: "daily", Subvolumes: []string{"fastPool/photos"}, Every: "daily", Time: "03:00", Enabled: true, Keep: config.Keep{Daily: 1}}
	if err := st.SaveBackups(config.Backups{Snapshots: []config.SnapshotPlan{plan}}); err != nil {
		t.Fatal(err)
	}
	sm := &Manager{Host: f, Store: st, Subvols: sv}
	var log []string
	out, res, err := sm.Take(context.Background(), "daily", time.Date(2026, 12, 6, 3, 0, 0, 0, time.Local), func(s string) { log = append(log, s) })
	if err != nil || out != "ok" {
		t.Fatalf("take: %s %s %v", out, res, err)
	}
	got := strings.Join(log, "\n")
	for _, w := range []string{
		"$ btrfs subvolume snapshot -r /mnt/fast/photos /mnt/fast/.snapshots/photos/packrat-daily-20261206-0300",
		"$ btrfs subvolume delete /mnt/fast/.snapshots/photos/packrat-daily-20261204-0300",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in\n%s", w, got)
		}
	}
	if strings.Contains(got, "before-cleanup") || strings.Contains(got, "20261205") {
		t.Errorf("deleted what isn't the plan's, or what it keeps:\n%s", got)
	}
	// #293: a folder in the snapshot's place fails the run before pruning;
	// the snapshot a run before a restart took (in the list, read-only, of
	// this subvolume) is accepted
	f.ModTimes = map[string]time.Time{"/mnt/fast/.snapshots/photos/packrat-daily-20261207-0300": {}, "/mnt/fast/.snapshots/photos/packrat-daily-20261205-0300": {}}
	f.Calls = nil
	out, res, err = sm.Take(context.Background(), "daily", time.Date(2026, 12, 7, 3, 0, 0, 0, time.Local), func(string) {})
	if err == nil || !strings.Contains(err.Error(), "is in the way") || strings.Contains(strings.Join(f.Calls, "\n"), "btrfs subvolume delete") {
		t.Errorf("a folder in the way: %s %s %v\n%s", out, res, err, strings.Join(f.Calls, "\n"))
	}
	f.Calls = nil
	out, res, err = sm.Take(context.Background(), "daily", time.Date(2026, 12, 5, 3, 0, 0, 0, time.Local), func(string) {})
	if err != nil || out != "ok" || strings.Contains(strings.Join(f.Calls, "\n"), "btrfs subvolume snapshot") {
		t.Errorf("restart: %s %s %v", out, res, err)
	}
	// a plan names subvolumes that exist
	q := Request{Action: "create", SnapshotPlan: config.SnapshotPlan{Name: "x", Subvolumes: []string{"fastPool/nope"}, Every: "hourly", Enabled: true, Keep: config.Keep{Hourly: 2}}}
	if _, err := sm.Plan(context.Background(), q); err == nil || !strings.Contains(err.Error(), "isn't a subvolume") {
		t.Errorf("missing subvolume: %v", err)
	}
	q.Subvolumes = []string{"fastPool/photos"}
	if pl, err := sm.Plan(context.Background(), q); err != nil || !strings.Contains(pl.Pkr, "--subvolumes fastPool/photos") {
		t.Errorf("plan: %v %+v", err, pl)
	}
}

func TestShortList(t *testing.T) {
	if s := shortList([]string{"a", "b"}); s != "a, b" {
		t.Error(s)
	}
	if s := shortList([]string{"a", "b", "c", "d", "e"}); s != "a, b, c and 2 more" {
		t.Error(s)
	}
}
