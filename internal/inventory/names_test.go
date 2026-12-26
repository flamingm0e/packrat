package inventory

import (
	"testing"

	"packrat/internal/disks"
)

func TestRename(t *testing.T) {
	inv := &Inventory{
		Disks: []disks.Disk{{Name: "sda", Usage: &disks.Usage{Pool: "md127", Engine: "mdadm", Role: "member"}}, {Name: "sdb", Usage: &disks.Usage{Pool: "md126", Engine: "mdadm"}}, {Name: "sdc"}},
		Pools: []Pool{
			{ID: "zfs-tank", Name: "tank", Engine: "zfs", Imported: true, UUID: "z"},
			{ID: "mdadm-md127", Name: "md127", Device: "md127", Engine: "mdadm", Imported: true, UUID: "a"},
			{ID: "mdadm-md126", Name: "md126", Device: "md126", Engine: "mdadm", Imported: true, UUID: "b"},
			{ID: "mdadm-md-old", Name: "md/old", Engine: "mdadm", UUID: "c"},
		}}
	got := inv.Rename(map[string]Recorded{"a": {Name: "fast"}, "b": {Name: "tank"}, "c": {Name: "older"}, "z": {Name: "other"}})
	for i, want := range []string{"tank", "fast", "md126", "md/old"} {
		if got.Pools[i].Name != want || got.Pools[i].ID != inv.Pools[i].ID {
			t.Errorf("pool %d = %+v, want %s", i, got.Pools[i], want)
		}
	}
	if got.Pools[1].MDName() != "md127" || got.Disks[0].Usage.Pool != "fast" || got.Disks[0].Usage.Role != "member" || got.Disks[1].Usage.Pool != "md126" {
		t.Errorf("%+v %+v", got.Pools[1], got.Disks[0].Usage)
	}
	if inv.Pools[1].Name != "md127" || inv.Disks[0].Usage.Pool != "md127" {
		t.Error("the shared inventory was changed")
	}
	for _, key := range []string{"fast", "md127", "mdadm-md127"} {
		if p, ok := got.Pool(key); !ok || p.Name != "fast" {
			t.Errorf("%s: %+v %v", key, p, ok)
		}
	}
}

// The kernel swapped md126 and md127 at a restart: each array keeps its
// name, and no ID leads to the other one.
func TestRenameAfterASwap(t *testing.T) {
	inv := &Inventory{
		Disks: []disks.Disk{{Name: "sda", Usage: &disks.Usage{Pool: "md127", Engine: "mdadm"}}, {Name: "sdb", Usage: &disks.Usage{Pool: "md126", Engine: "mdadm"}}},
		Pools: []Pool{
			{ID: "mdadm-md127", Name: "md127", Engine: "mdadm", Imported: true, UUID: "five:5"},
			{ID: "mdadm-md126", Name: "md126", Engine: "mdadm", Imported: true, UUID: "one:1"},
		}}
	// both recorded under the names they had
	got := inv.Rename(map[string]Recorded{"five:5": {"mdadm-md126", "md126"}, "one:1": {"mdadm-md127", "md127"}})
	if p := got.Pools[0]; p.ID != "mdadm-md126" || p.Name != "md126" || p.Device != "md127" {
		t.Errorf("RAID5 = %+v", p)
	}
	if p := got.Pools[1]; p.ID != "mdadm-md127" || p.Name != "md127" || p.Device != "md126" {
		t.Errorf("RAID1 = %+v", p)
	}
	if got.Disks[0].Usage.Pool != "md126" || got.Disks[1].Usage.Pool != "md127" {
		t.Errorf("disks: %+v %+v", got.Disks[0].Usage, got.Disks[1].Usage)
	}
	// only the RAID1 is: the RAID5 gets an ID of its own
	got = inv.Rename(map[string]Recorded{"one:1": {"mdadm-md127", "archive"}})
	if p := got.Pools[0]; p.ID != "mdadm-md127-five5" || p.Name != "md127" {
		t.Errorf("unmanaged RAID5 = %+v", p)
	}
	if p := got.Pools[1]; p.Name != "archive" || p.ID != "mdadm-md126" {
		t.Errorf("archive = %+v", p)
	}
}

// While an array is made it runs, but isn't recorded yet.
func TestMarkNamesTheNewArray(t *testing.T) {
	inv := &Inventory{
		Disks: []disks.Disk{{Name: "sda", ByID: "/a"}, {Name: "sdb", ByID: "/b"}, {Name: "sdc", ByID: "/c"}},
		Pools: []Pool{
			{Name: "md126", Device: "md126", Engine: "mdadm", Imported: true, UUID: "x", Members: []Member{{Disk: "sdb"}, {Disk: "sdc"}}},
			{Name: "md127", Device: "md127", Engine: "mdadm", Imported: true, UUID: "y", Members: []Member{{Disk: "sda"}, {Disk: "sdb"}}},
		}}
	got := (&Setup{Pool: "fast", Engine: "mdadm", Disks: []string{"/a", "/b"}}).Mark(inv)
	if got.Pools[0].Name != "md126" || got.Pools[1].Name != "fast" || got.Pools[1].Device != "md127" || got.Disks[0].Usage.Role != RoleSetup || inv.Pools[1].Name != "md127" {
		t.Errorf("%+v", got.Pools)
	}
}
