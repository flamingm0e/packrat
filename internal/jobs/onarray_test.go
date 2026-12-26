package jobs

import (
	"context"
	"testing"

	"packrat/internal/config"
	"packrat/internal/inventory"
)

// Btrfs on an mdadm array (Phase 15): the array has a scrub beside its
// check, and a second record of the filesystem runs nothing twice.
func TestScrubOfBtrfsOnArray(t *testing.T) {
	g := setup(t)
	ctx := context.Background()
	inv := must(g.r.Inventory(ctx))
	inv.Pools = append(inv.Pools, inventory.Pool{ID: "mdadm-md126", Name: "archive", Device: "md126", Engine: "mdadm", Imported: true, UUID: "a:b", Mountpoint: "/mnt/archive",
		Filesystem: &inventory.Filesystem{Type: "btrfs", UUID: "f-1"}, Members: []inventory.Member{{Disk: "sdx"}}})
	old := config.ManagedPool{ID: "btrfs-old", Name: "old", Engine: "btrfs", How: "adopted", UUID: "f-1", Maintenance: "packrat"}
	if err := g.r.Config.SavePool(old); err != nil {
		t.Fatal(err)
	}
	// only the filesystem has a record: its scrub goes on, on the array
	j, err := g.r.Submit(ctx, Request{Pool: "old", Task: "scrub"}, "admin")
	if err != nil || j.Params["mount"] != "/mnt/archive" {
		t.Fatalf("%v %+v", err, j)
	}
	if err := g.r.Config.SavePool(config.ManagedPool{ID: "mdadm-md126", Name: "archive", Engine: "mdadm", How: "adopted", UUID: "a:b", Maintenance: "packrat"}); err != nil {
		t.Fatal(err)
	}
	ts, _, _, err := g.r.targets(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, x := range ts {
		if x.pool.ID == "mdadm-md126" {
			n++
			if len(x.tasks.Tasks) != 2 || x.tasks.Tasks[0].Task != "check" || x.tasks.Tasks[1].Task != "scrub" {
				t.Errorf("tasks = %+v", x.tasks.Tasks)
			}
		}
	}
	if n != 1 {
		t.Errorf("the array is a target %d times", n)
	}
	j, err = g.r.Submit(ctx, Request{Pool: "archive", Task: "scrub"}, "admin")
	if err != nil || j.Engine != "btrfs" || j.Pool != "mdadm-md126" || j.Commands[0] != "btrfs scrub start /mnt/archive" || len(j.Disks) != 1 {
		t.Fatalf("%v %+v", err, j)
	}
}

func TestNoScrubWithoutBtrfs(t *testing.T) {
	g := setup(t)
	ctx := context.Background()
	inv := must(g.r.Inventory(ctx))
	inv.Pools = append(inv.Pools, inventory.Pool{ID: "mdadm-md126", Name: "archive", Device: "md126", Engine: "mdadm", Imported: true, Mountpoint: "/mnt/archive", Filesystem: &inventory.Filesystem{Type: "ext4"}})
	if err := g.r.Config.SavePool(config.ManagedPool{ID: "mdadm-md126", Name: "archive", Engine: "mdadm", How: "adopted", Maintenance: "packrat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.r.Submit(ctx, Request{Pool: "archive", Task: "scrub"}, "admin"); err == nil {
		t.Error("scrubbed ext4")
	}
}
