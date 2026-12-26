package inventory

import (
	"strings"
	"testing"
	"time"

	"packrat/internal/disks"
	"packrat/internal/storage"
)

func btrfsDisks() []disks.Disk {
	return []disks.Disk{
		{Name: "sdw", Path: "/dev/sdw", Partitions: []disks.Partition{{Name: "sdw1", Path: "/dev/sdw1", FSType: "btrfs", Label: "fastPool", UUID: "0b41b9f9", Mountpoints: []string{"/mnt/fast"}}}},
		{Name: "sdx", Path: "/dev/sdx", Partitions: []disks.Partition{{Name: "sdx1", Path: "/dev/sdx1", FSType: "btrfs", Label: "fastPool", UUID: "0b41b9f9"}}},
		{Name: "sdy", Path: "/dev/sdy", Partitions: []disks.Partition{{Name: "sdy", Path: "/dev/sdy", FSType: "btrfs", Label: "old", UUID: "77aa11bb"}}},
	}
}

func TestBtrfsPools(t *testing.T) {
	started := time.Date(2026, 12, 6, 5, 55, 0, 0, time.Local)
	fs := storage.BtrFS{UUID: "0b41b9f9", Label: "fastPool", Mountpoint: "/mnt/fast", TotalDevices: 2,
		Devices:    []storage.BtrDevice{{ID: 1, Path: "/dev/sdw1"}, {ID: 2, Path: "/dev/sdx1"}},
		DeviceSize: 8 << 30, Used: 2 << 30, Free: 3 << 30, DataRatio: 2, Data: []string{"raid1"}, Metadata: []string{"raid1"},
		Scrub:      storage.BtrScrub{Status: "finished", Started: &started},
		Subvolumes: []storage.Subvol{{ID: 256, Path: "projects"}, {ID: 258, Path: "photos", UUID: "u1"}, {ID: 259, Path: ".snapshots/p", Parent: "u1", ReadOnly: true}}}
	ds, pools := BuildAll(btrfsDisks(), nil, nil, nil, nil, []storage.BtrFS{fs}, time.Now())
	if len(pools) != 2 {
		t.Fatalf("pools = %+v", pools)
	}
	p := pools[0]
	if p.Name != "fastPool" || p.Health != "healthy" || p.Layout != "raid1 · 2 devices" || p.SizeBytes != 4<<30 || p.UsedBytes != 1<<30 || p.UUID != "0b41b9f9" || len(p.Members) != 2 || p.Members[1].Disk != "sdx" {
		t.Errorf("pool = %+v", p)
	}
	facts := map[string]string{}
	for _, f := range p.Facts {
		facts[f.Label] = f.Value
	}
	if facts["Profile"] != "raid1" || facts["Last scrub"] != "6 Dec 2026 · no errors" || facts["Subvolumes"] != "2 · 1 snapshots" {
		t.Errorf("facts = %v", facts)
	}
	if old := pools[1]; old.Imported || old.Health != "unknown" || old.State != "not mounted" || old.Members[0].Disk != "sdy" {
		t.Errorf("unmounted = %+v", old)
	}
	if ds[1].Usage == nil || ds[1].Usage.Pool != "fastPool" || ds[1].Usage.Engine != "btrfs" {
		t.Errorf("disk usage = %+v", ds[1].Usage)
	}

	// a missing device, errors on the other, RAID5 data
	fs.Devices, fs.Missing = fs.Devices[:1], true
	fs.Devices[0].Errors = map[string]int64{"read_io": 12}
	fs.Data = []string{"raid5"}
	_, pools = BuildAll(btrfsDisks(), nil, nil, nil, nil, []storage.BtrFS{fs}, time.Now())
	p = pools[0]
	if p.Health != "degraded" || p.Members[1].State != "missing" || p.Members[0].State != "12 errors" ||
		!strings.Contains(p.Status, "a device is missing") || !strings.Contains(p.Status, "12 device errors") || !strings.Contains(p.Status, "RAID5/6") {
		t.Errorf("degraded = %s %q %+v", p.Health, p.Status, p.Members)
	}
}

// Fedora's root is Btrfs (with /home and /boot as subvolumes), on the
// system disk: it's never a pool, so nothing offers to adopt, import or
// destroy it. Also when btrfs-progs reports it mounted at /.
func TestSystemBtrfsIsNoPool(t *testing.T) {
	ds := append(btrfsDisks(), disks.Disk{Name: "vda", Path: "/dev/vda", System: true, Partitions: []disks.Partition{
		{Name: "vda3", Path: "/dev/vda3", FSType: "btrfs", Label: "fedora", UUID: "f00dfeed", Mountpoints: []string{"/", "/home", "/boot"}}}})
	root := storage.BtrFS{UUID: "f00dfeed", Label: "fedora", Mountpoint: "/", TotalDevices: 1, Devices: []storage.BtrDevice{{ID: 1, Path: "/dev/vda3"}}}
	ds, pools := BuildAll(ds, nil, nil, nil, nil, []storage.BtrFS{root}, time.Now())
	for _, p := range pools {
		if p.UUID == "f00dfeed" || p.Name == "fedora" {
			t.Errorf("the system's Btrfs is a pool: %+v", p)
		}
	}
	if len(pools) != 2 {
		t.Errorf("pools = %+v", pools)
	}
	if u := ds[len(ds)-1].Usage; u == nil || u.Engine != "system" {
		t.Errorf("system disk usage = %+v", u)
	}
	// mounted at / without lsblk knowing the system disk (a LUKS root)
	_, pools = BuildAll(btrfsDisks(), nil, nil, nil, nil, []storage.BtrFS{root}, time.Now())
	if len(pools) != 2 {
		t.Errorf("a Btrfs mounted at / became a pool: %+v", pools)
	}
}

// An encrypted root (its disk shows only crypto_LUKS, no Btrfs UUID) whose
// top level is also mounted under /mnt: the mount shown is /mnt/top, but
// it's mounted at / too, so it's no pool (#179).
func TestEncryptedSystemBtrfsWithTopUnderMnt(t *testing.T) {
	ds := append(btrfsDisks(), disks.Disk{Name: "vdb", Path: "/dev/vdb", Partitions: []disks.Partition{{Name: "vdb3", Path: "/dev/vdb3", FSType: "crypto_LUKS"}}})
	root := storage.BtrFS{UUID: "f00dcafe", Label: "fedora", Mountpoint: "/mnt/top", Mountpoints: []string{"/", "/home", "/mnt/top"}, TotalDevices: 1,
		Devices: []storage.BtrDevice{{ID: 1, Path: "/dev/mapper/luks-1b2c"}}}
	_, pools := BuildAll(ds, nil, nil, nil, nil, []storage.BtrFS{root}, time.Now())
	for _, p := range pools {
		if p.UUID == "f00dcafe" {
			t.Errorf("the encrypted system Btrfs is a pool: %+v", p)
		}
	}
}
