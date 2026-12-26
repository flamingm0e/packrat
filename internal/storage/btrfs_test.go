package storage

import (
	"context"
	"testing"

	"packrat/internal/sys"
)

func btrfsFake(show, stats string) *sys.Fake {
	return &sys.Fake{Dir: "testdata", Files: map[string]string{"/proc/mounts": "btrfs-mounts.txt"}, Commands: map[string]string{
		"btrfs filesystem show --raw /mnt/fast":          show,
		"btrfs filesystem usage -b /mnt/fast":            "btrfs-usage.txt",
		"btrfs device stats /mnt/fast":                   stats,
		"btrfs scrub status -R /mnt/fast":                "btrfs-scrub.txt",
		"btrfs subvolume list -p -u -q -R /mnt/fast":     "btrfs-subvolumes.txt",
		"btrfs subvolume list -r /mnt/fast":              "btrfs-subvolumes-ro.txt",
		"btrfs filesystem show --raw /srv/projects":      show,
		"btrfs filesystem usage -b /srv/projects":        "btrfs-usage.txt",
		"btrfs device stats /srv/projects":               stats,
		"btrfs scrub status -R /srv/projects":            "btrfs-scrub.txt",
		"btrfs subvolume list -p -u -q -R /srv/projects": "btrfs-subvolumes.txt",
		"btrfs subvolume list -r /srv/projects":          "btrfs-subvolumes-ro.txt",
	}}
}

func TestDetectBtrfs(t *testing.T) {
	fss, err := DetectBtrfs(context.Background(), btrfsFake("btrfs-show.txt", "btrfs-stats.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// /srv/projects (another device path) and /srv/vms (a subvolume of the
	// same source) are the same filesystem: one entry, read at the top
	if len(fss) != 1 {
		t.Fatalf("filesystems = %d: %+v", len(fss), fss)
	}
	f := fss[0]
	if f.Label != "fastPool" || f.UUID != "0b41b9f9-cd2e-4236-afa6-9d90b88f24b4" || f.TotalDevices != 2 || len(f.Devices) != 2 || f.Missing || f.Degraded {
		t.Errorf("fs = %+v", f)
	}
	if f.Profile() != "raid1" || f.Metadata[0] != "raid1" || f.DataRatio != 2 || f.DeviceSize != 8585740288 || f.Used != 105414656 || f.Free == 0 || f.MetadataSize != 268435456 {
		t.Errorf("usage = %s %v %v %d %d %d %d", f.Profile(), f.Metadata, f.DataRatio, f.DeviceSize, f.Used, f.Free, f.MetadataSize)
	}
	if f.Devices[1].Path != "/dev/sdx1" || f.Devices[1].ErrorCount() != 0 {
		t.Errorf("devices = %+v", f.Devices)
	}
	if f.Scrub.Status != "finished" || f.Scrub.Started == nil || f.Scrub.Errors != 0 {
		t.Errorf("scrub = %+v", f.Scrub)
	}
	if len(f.Subvolumes) != 4 || f.Subvolumes[3].Path != ".snapshots/photos-initial" || !f.Subvolumes[3].ReadOnly || f.Subvolumes[3].Parent != f.Subvolumes[2].UUID || f.Subvolumes[0].ReadOnly {
		t.Errorf("subvolumes = %+v", f.Subvolumes)
	}
}

func TestDetectBtrfsProblems(t *testing.T) {
	fss, _ := DetectBtrfs(context.Background(), btrfsFake("btrfs-show-missing.txt", "btrfs-stats-errors.txt"))
	f := fss[0]
	if !f.Missing || len(f.Devices) != 1 {
		t.Errorf("missing device not seen: %+v", f)
	}
	fss, _ = DetectBtrfs(context.Background(), btrfsFake("btrfs-show-missing-mounted.txt", "btrfs-stats.txt"))
	if f := fss[0]; !f.Missing || len(f.Devices) != 2 || f.Devices[1].Path != "missing" || f.Devices[1].ID != 2 {
		t.Errorf("mounted with a missing device: %+v", f)
	}
	b := btrfsFake("btrfs-show.txt", "btrfs-stats-errors.txt")
	fss, _ = DetectBtrfs(context.Background(), b)
	if e := fss[0].Devices[1].Errors; e["read_io"] != 12 || e["corruption"] != 3 || fss[0].Devices[1].ErrorCount() != 15 {
		t.Errorf("errors = %v", e)
	}
	b.Commands["btrfs scrub status -R /mnt/fast"] = "btrfs-scrub-never.txt"
	if fss, _ = DetectBtrfs(context.Background(), b); fss[0].Scrub.Status != "never" {
		t.Errorf("never scrubbed = %+v", fss[0].Scrub)
	}
}
