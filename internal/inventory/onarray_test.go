package inventory

import (
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/disks"
	"packrat/internal/storage"
)

const onUUID = "57407e5a-4a6f-4a48-b6b4-ff03b7eec6d7"

// onArray is a RAID5 (md126) with Btrfs on it, mounted unless mnt is "".
func onArray(mnt string) ([]disks.Disk, []storage.MDArray, storage.BtrFS) {
	a := disks.Partition{Name: "md126", Path: "/dev/md126", FSType: "btrfs", UUID: onUUID, FSSize: 999, FSUsed: 111}
	if mnt != "" {
		a.Mountpoints = []string{mnt}
	}
	var ds []disks.Disk
	md := storage.MDArray{Name: "md126", UUID: "57407e5a:4a6f4a48:b6b4ff03:b7eec6d7", Level: "raid5", State: "active", Assembled: true, Status: "[UUU]"}
	for _, n := range []string{"sda", "sdb", "sdc"} {
		ds = append(ds, disks.Disk{Name: n, Path: "/dev/" + n, Arrays: []disks.Partition{a}, Partitions: []disks.Partition{{Name: n, Path: "/dev/" + n, FSType: "linux_raid_member"}}})
		md.Members = append(md.Members, storage.MDMember{Device: "/dev/" + n})
	}
	started := time.Date(2026, 12, 13, 2, 0, 0, 0, time.Local)
	return ds, []storage.MDArray{md}, storage.BtrFS{UUID: onUUID, Mountpoint: mnt, TotalDevices: 1, Devices: []storage.BtrDevice{{ID: 1, Path: "/dev/md126"}},
		DeviceSize: 8 << 30, Used: 2 << 30, Free: 6 << 30, DataRatio: 1, Data: []string{"single"}, Metadata: []string{"dup"},
		Scrub: storage.BtrScrub{Status: "finished", Started: &started}}
}

// Q35: one pool, the array's, with Btrfs's figures and details.
func TestBtrfsOnArrayIsOnePool(t *testing.T) {
	ds, md, fs := onArray("/mnt/archive")
	_, pools := BuildAll(ds, nil, md, nil, nil, []storage.BtrFS{fs}, time.Now())
	if len(pools) != 1 {
		t.Fatalf("pools = %+v", pools)
	}
	p := pools[0]
	if p.Engine != "mdadm" || !p.Btrfs() || p.Layout != "RAID5 · 3 disks · Btrfs" || p.Health != "healthy" || p.Status != "" || p.Mountpoint != "/mnt/archive" ||
		p.SizeBytes != 8<<30 || p.UsedBytes != 2<<30 || p.UUID != md[0].UUID || p.FSUUID() != onUUID || p.FSName() != "57407e5a" || len(p.Members) != 3 {
		t.Errorf("pool = %+v", p)
	}
	if p.Filesystem.Profile != "data single, metadata dup" || p.Filesystem.LastScrub == nil || p.Filesystem.DeviceErrors != 0 {
		t.Errorf("filesystem = %+v", p.Filesystem)
	}
	for _, f := range []Fact{{"Array", "[UUU]"}, {"Btrfs", "data single, metadata dup"}, {"Last scrub", "13 Dec 2026 · no errors"}} {
		if !slices.Contains(p.Facts, f) {
			t.Errorf("no fact %v in %v", f, p.Facts)
		}
	}
	inv := &Inventory{Pools: pools}
	if a, ok := inv.ArrayWith(strings.ToUpper(onUUID)); !ok || a.ID != p.ID {
		t.Error("the array isn't found by its filesystem")
	}

	// damage a scrub couldn't repair: a warning that names the layer
	fs.Label = "archive-fs" // set while mounted: lsblk doesn't know yet
	fs.Scrub.Errors, fs.Scrub.Uncorrectable = 1, 1
	fs.Devices[0].Errors = map[string]int64{"corruption": 1}
	_, pools = BuildAll(ds, nil, md, nil, nil, []storage.BtrFS{fs}, time.Now())
	if p := pools[0]; p.Health != "warning" || p.FSName() != "archive-fs" || !strings.HasPrefix(p.Status, "Btrfs: 1 device error (") || !strings.Contains(p.Status, "restore the damaged files") || p.Filesystem.DeviceErrors != 1 || p.Filesystem.ScrubErrors != 1 {
		t.Errorf("damaged = %s %q %+v", p.Health, p.Status, p.Filesystem)
	}
	// the worse of the two layers
	md[0].Degraded = true
	_, pools = BuildAll(ds, nil, md, nil, nil, []storage.BtrFS{fs}, time.Now())
	if p := pools[0]; p.Health != "degraded" || !strings.HasPrefix(p.Status, "Btrfs: ") {
		t.Errorf("both = %s %q", p.Health, p.Status)
	}
}

func TestBtrfsOnArrayUnmounted(t *testing.T) {
	ds, md, _ := onArray("")
	_, pools := BuildAll(ds, nil, md, nil, nil, nil, time.Now())
	if len(pools) != 1 || !pools[0].NotMounted() || !pools[0].Btrfs() || !strings.HasSuffix(pools[0].Layout, " · Btrfs") {
		t.Fatalf("pools = %+v", pools)
	}
}

// Over several devices it's a pool of its own, and so it is when a second
// filesystem has the same UUID (which one is mounted can't be told).
func TestBtrfsOnArrayStaysApart(t *testing.T) {
	ds, md, fs := onArray("/mnt/big")
	fs.TotalDevices, fs.Devices = 2, append(fs.Devices, storage.BtrDevice{ID: 2, Path: "/dev/sdx"})
	_, pools := BuildAll(ds, nil, md, nil, nil, []storage.BtrFS{fs}, time.Now())
	if len(pools) != 2 || pools[0].Btrfs() || pools[1].Engine != "btrfs" {
		t.Errorf("two devices: %+v", pools)
	}
	ds, md, fs = onArray("/mnt/a")
	ds = append(ds, disks.Disk{Name: "sdz", Partitions: []disks.Partition{{Name: "sdz1", Path: "/dev/sdz1", FSType: "btrfs", UUID: onUUID}}})
	_, pools = BuildAll(ds, nil, md, nil, nil, []storage.BtrFS{fs}, time.Now())
	if len(pools) != 2 || pools[0].Btrfs() {
		t.Errorf("twins: %+v", pools)
	}
}
