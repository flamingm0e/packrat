package inventory

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"packrat/internal/sys"
)

// nasFake serves the outputs of a NAS with a ZFS pool and a SnapRAID array
// (testdata/nas: a real machine's layout with made-up names and numbers). This is the Phase 1 "shows
// every pool and disk correctly" check, run offline.
func nasFake(t *testing.T) *sys.Fake {
	f := &sys.Fake{Dir: "testdata/nas",
		Commands: map[string]string{
			"lsblk -J -b -O": "lsblk.json",
			"zpool list -Hp -o name,size,alloc,free,frag,cap,health,altroot": "zpool-list.txt",
			"zpool status -P": "zpool-status.txt",
			"zfs list -Hp -t filesystem,volume -o name,type,used,avail,refer,mountpoint,volsize,compression,encryptionroot,keystatus,keyformat,keylocation,mounted": "zfs-list.txt",
			"zpool import": "",
		},
		Missing: map[string]bool{"mdadm": true},
		Exit:    map[string]int{},
		Files:   map[string]string{"/etc/fstab": "fstab", "/proc/mounts": "mounts.txt", "/proc/mdstat": "mdstat", "/etc/snapraid.conf": "snapraid.conf"},
		Globs:   map[string][]string{"/mnt/data/*": {"/mnt/data/disk1", "/mnt/data/disk2", "/mnt/data/disk3", "/mnt/data/disk4", "/mnt/data/disk5", "/mnt/data/disk6"}},
	}
	files, _ := filepath.Glob("testdata/nas/smartctl-*.json")
	for _, p := range files {
		dev := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(p), "smartctl-"), ".json")
		key := "smartctl -x --json -n standby,0 /dev/" + dev
		f.Commands[key] = filepath.Base(p)
	}
	// Exit statuses as recorded on the NAS.
	f.Exit["smartctl -x --json -n standby,0 /dev/sdg"] = 64
	f.Exit["smartctl -x --json -n standby,0 /dev/nvme0n1"] = 4
	return f
}

func TestCollectNAS(t *testing.T) {
	inv, err := Collect(context.Background(), nasFake(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(inv.Warnings) != 0 {
		t.Errorf("warnings: %v", inv.Warnings)
	}
	if len(inv.Disks) != 15 {
		t.Errorf("want 15 disks (13 SATA + 2 NVMe), got %d", len(inv.Disks))
	}
	if len(inv.Pools) != 2 {
		t.Fatalf("pools: %+v", inv.Pools)
	}

	zfs, _ := inv.Pool("NASPool")
	if zfs.Health != "healthy" || zfs.Layout != "2 × mirror · 4 disks" {
		t.Errorf("NASPool: %+v", zfs)
	}
	for _, m := range zfs.Members {
		if m.Disk == "" {
			t.Errorf("NASPool member %s not matched to a disk", m.Device)
		}
	}
	var vols int
	for _, d := range zfs.Datasets {
		if d.Type == "volume" {
			vols++
		}
	}
	if len(zfs.Datasets) != 48 || vols != 2 {
		t.Errorf("datasets: %d (volumes %d)", len(zfs.Datasets), vols)
	}

	media, ok := inv.Pool("mediaPool")
	if !ok || media.Engine != "snapraid" || media.Health != "healthy" || media.Mountpoint != "/mnt/media" {
		t.Fatalf("mediaPool: %+v", media)
	}
	if media.Layout != "6 data + 2 parity · mergerfs" {
		t.Errorf("layout %q", media.Layout)
	}
	for _, m := range media.Members {
		if m.Disk == "" || m.State != "mounted" {
			t.Errorf("mediaPool member: %+v", m)
		}
	}

	by := map[string]string{}
	for _, d := range inv.Disks {
		u := "-"
		if d.Usage != nil {
			u = d.Usage.Pool + "/" + d.Usage.Role
		}
		by[d.Name] = u
	}
	want := map[string]string{
		"sda": "NASPool/mirror", "sdb": "mediaPool/parity", "sdc": "mediaPool/parity",
		"sdd": "mediaPool/data", "sdk": "/var/lib/docker/ext4", "nvme0n1": "system/system",
		"nvme1n1": "/mnt/scratch/xfs",
	}
	for d, w := range want {
		if by[d] != w {
			t.Errorf("%s: got %q, want %q", d, by[d], w)
		}
	}

	smart := map[string]string{}
	for _, d := range inv.Disks {
		h := d.SMART.Health
		if d.SMART.Standby {
			h = "standby"
		}
		smart[d.Name] = h
	}
	// Parity disks and disk 6 were spun down and must not have been woken.
	for _, d := range []string{"sdb", "sdc", "sdi"} {
		if smart[d] != "standby" {
			t.Errorf("%s should be in standby, got %q", d, smart[d])
		}
	}
	// sde has 1 reallocated sector; sdg's error log has entries (exit 64).
	if smart["sde"] != "watch" {
		t.Errorf("sde (1 reallocated sector) should be 'watch', got %q", smart["sde"])
	}
	if smart["sda"] != "ok" || smart["nvme1n1"] != "ok" {
		t.Errorf("healthy disks: %v", smart)
	}
}

// Regression (2026-12-04, live run on the reference NAS): detection woke a
// spun-down data disk. Nothing may read a data disk without a reason.
func TestCollectNASDoesNotWakeDisks(t *testing.T) {
	f := nasFake(t)
	f.Missing = nil // mdadm IS installed on the NAS
	f.ModTimes = map[string]time.Time{"/var/snapraid/snapraid.content": time.Now()}
	inv, err := Collect(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range f.Calls {
		switch {
		case strings.HasPrefix(c, "mdadm --examine"), c == "zpool import":
			t.Errorf("reads every disk, must not run here: %q", c)
		case strings.HasPrefix(c, "modtime ") && c != "modtime /var/snapraid/snapraid.content" && !strings.HasPrefix(c, "modtime /sys/"): // sysfs is kernel state, not a disk
			t.Errorf("content file on an array disk checked: %q", c)
		}
	}
	if p, _ := inv.Pool("mediaPool"); !strings.HasPrefix(p.Facts[0].Value, "0 min ago") && !strings.Contains(p.Facts[0].Value, "just now") {
		t.Errorf("last sync from the system-disk content file: %+v", p.Facts)
	}
}
