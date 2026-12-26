package manage

import (
	"context"
	"slices"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/sys"
)

// bothAdopted: an array and its Btrfs filesystem, each with a record, as
// before Phase 15; the filesystem's has a schedule and a snapshot plan.
func bothAdopted(t *testing.T, mnt string) (*Manager, *inventory.Pool) {
	t.Helper()
	m, inv, _ := setupArray(t, "btrfs")
	p := &inv.Pools[len(inv.Pools)-1]
	p.Name, p.Mountpoint, p.Filesystem.Label = "archive", mnt, "archive-fs" // named by its record, as inventory.Rename does
	for _, r := range []config.ManagedPool{
		{ID: "mdadm-md127", Name: "archive", Engine: "mdadm", How: "adopted", UUID: p.UUID, By: "sam", Alerts: true, Maintenance: "packrat"},
		{ID: "btrfs-archive-fs", Name: "archive-fs", Engine: "btrfs", How: "adopted", UUID: arrayUUID, Alerts: true, Maintenance: "packrat",
			Disabled: []config.DisabledSchedule{{Kind: "cron", File: "/etc/cron.d/scrub", Text: "0 1 * * 0 root btrfs scrub start /mnt/archive"}}},
	} {
		if err := m.Store.SavePool(r); err != nil {
			t.Fatal(err)
		}
	}
	tasks := config.DefaultTasks("btrfs")
	tasks[0].Time = "04:30"
	mt, err := m.Store.Maintenance()
	if err != nil {
		t.Fatal(err)
	}
	mt.Pools = []config.PoolMaintenance{{ID: "btrfs-archive-fs", Tasks: tasks}}
	if err := m.Store.SaveMaintenance(mt); err != nil {
		t.Fatal(err)
	}
	if err := m.Store.SaveBackups(config.Backups{Snapshots: []config.SnapshotPlan{{Name: "daily", Subvolumes: []string{"archive-fs/photos", "other/x"}, Every: "daily"}}}); err != nil {
		t.Fatal(err)
	}
	return m, p
}

func checkMerged(t *testing.T, m *Manager) {
	t.Helper()
	ps, _ := m.Store.Pools()
	if len(ps) != 1 || ps[0].ID != "mdadm-md127" || ps[0].By != "sam" || ps[0].Mount != "/mnt/archive" || len(ps[0].Disabled) != 1 || ps[0].Disabled[0].Engine != "btrfs" || ps[0].Disabled[0].Pool != "archive-fs" {
		t.Errorf("records = %+v", ps)
	}
	mt, _ := m.Store.Maintenance()
	if len(mt.Pools) != 1 || mt.Pools[0].ID != "mdadm-md127" || len(mt.Pools[0].Tasks) != 2 || mt.Pools[0].Tasks[0].Task != "check" || mt.Pools[0].Tasks[1].Time != "04:30" {
		t.Errorf("maintenance = %+v", mt.Pools)
	}
	b, _ := m.Store.Backups()
	if !slices.Equal(b.Snapshots[0].Subvolumes, []string{"archive/photos", "other/x"}) {
		t.Errorf("snapshot plan = %v", b.Snapshots[0].Subvolumes)
	}
}

func TestMerge(t *testing.T) {
	m, _ := bothAdopted(t, "/mnt/archive")
	ctx := context.Background()
	sc, err := m.Scan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(sc.Candidates, func(c Candidate) bool { return c.Pool.ID == "mdadm-md127" }); sc.Candidates[i].Action != "merge" {
		t.Errorf("scan offers %q", sc.Candidates[i].Action)
	}
	res, err := applyReviewed(t, m, ctx, Options{Action: "merge", Pool: "archive"}, "admin")
	if err != nil || !res.OK || res.Plan.RunsCommands {
		t.Fatalf("%v %+v", err, res)
	}
	checkMerged(t, m)
	if _, err := m.Plan(ctx, Options{Action: "merge", Pool: "archive"}); err == nil {
		t.Error("merged twice")
	}
}

// Mounting the array writes its record, so it takes the second one away too.
func TestMountMerges(t *testing.T) {
	m, _ := bothAdopted(t, "")
	res, err := applyReviewed(t, m, context.Background(), Options{Action: "mount", Pool: "archive", Persist: true}, "admin")
	if err != nil || !res.OK {
		t.Fatalf("%v %+v", err, res)
	}
	checkMerged(t, m)
}

// The filesystem's old record can't be used to act on the array.
func TestOldRecordNamesTheArray(t *testing.T) {
	m, _ := bothAdopted(t, "/mnt/archive")
	if _, err := m.Plan(context.Background(), Options{Action: "destroy", Pool: "archive-fs"}); err == nil || !strings.Contains(err.Error(), "use archive") && !strings.Contains(err.Error(), "use md127") {
		t.Errorf("err = %v", err)
	}
}

// Destroying the array: its subvolumes are listed, and both records go.
func TestDestroyArrayWithBtrfs(t *testing.T) {
	m, p := bothAdopted(t, "/mnt/archive")
	ctx := context.Background()
	inv, _ := m.Inventory(ctx)
	d := inv.Disks[0]
	p.Members = []inventory.Member{{Disk: d.Name, Device: "/dev/" + d.Partitions[0].Name, Role: "member"}}
	_ = m.Host.WriteFile("/etc/fstab", []byte("UUID="+arrayUUID+" /mnt/archive btrfs defaults 0 0\nUUID="+arrayUUID+" /srv/sub btrfs subvol=sub 0 0\nUUID=77 /mnt/other btrfs defaults 0 0\n"))
	m.Host.(*sys.Fake).Commands["findmnt -rn -o TARGET,SOURCE"] = "findmnt-array-subvol"
	pl, err := m.Plan(ctx, Options{Action: "destroy", Pool: "archive"})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"umount /mnt/archive/sub\numount /mnt/archive\nmdadm --stop", "/srv/sub btrfs", `name = "archive-fs"`, `id = "btrfs-archive-fs"`} {
		if !strings.Contains(pl.Text, w) {
			t.Errorf("missing %q in\n%s", w, pl.Text)
		}
	}
	if strings.Contains(pl.Text, "/mnt/other") {
		t.Errorf("touches another filesystem:\n%s", pl.Text)
	}
	if !slices.ContainsFunc(pl.Uses, func(u Use) bool { return u.Kind == "maintenance" && u.Name == "Check and scrub" }) {
		t.Errorf("uses = %+v", pl.Uses)
	}
	if !slices.ContainsFunc(pl.Lost, func(f inventory.Fact) bool { return f.Label == "Snapshots" }) {
		t.Errorf("lost = %v", pl.Lost)
	}
}
