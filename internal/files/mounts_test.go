package files

import (
	"context"
	"slices"
	"testing"

	"packrat/internal/disks"
	"packrat/internal/inventory"
)

// Pools at their mount points and disks mounted outside a pool; never the
// system disk, a pool's members, an unmounted pool or swap.
func TestMountPlaces(t *testing.T) {
	inv := &inventory.Inventory{
		Pools: []inventory.Pool{
			{Name: "tank", Engine: "zfs", Imported: true, Mountpoint: "/tank"},
			{Name: "media", Engine: "snapraid", Imported: true, Mountpoint: "/mnt/media/"},
			{Name: "old", Engine: "zfs", Imported: false, Mountpoint: "/old"},
			{Name: "md0", Engine: "mdadm", Imported: true},
		},
		Disks: []disks.Disk{
			{Name: "sda", System: true, Partitions: []disks.Partition{{Mountpoints: []string{"/", "/boot"}}}},
			{Name: "sdb", Usage: &disks.Usage{Pool: "tank", Engine: "zfs"}, Partitions: []disks.Partition{{Mountpoints: []string{"/tank"}}}},
			{Name: "sdj", Usage: &disks.Usage{Pool: "/mnt/disk/travel", Engine: "filesystem", Role: "exfat"}, Partitions: []disks.Partition{{FSType: "exfat", Mountpoints: []string{"/mnt/disk/travel"}}}},
			{Name: "sdk", Partitions: []disks.Partition{{FSType: "swap", Mountpoints: []string{"[SWAP]"}}}},
			{Name: "sdl", Usage: &disks.Usage{Engine: "filesystem"}, Partitions: []disks.Partition{{FSType: "xfs", Mountpoints: []string{"/srv/backups"}}}},
			{Name: "sdm", Usage: &disks.Usage{Engine: "filesystem"}, Partitions: []disks.Partition{{FSType: "ext4", Mountpoints: []string{"/media/backups"}}}},
		},
	}
	var got []string
	for _, p := range MountPlaces(inv) {
		got = append(got, p.ID+" "+p.Root+" "+p.Engine)
	}
	want := []string{
		"pool/media /mnt/media snapraid",
		"pool/tank /tank zfs",
		"disk/backups-sdl /srv/backups xfs",
		"disk/backups-sdm /media/backups ext4",
		"disk/travel /mnt/disk/travel exfat",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestMountReadOnly(t *testing.T) {
	mi := []byte("36 35 8:1 / / rw,relatime shared:1 - xfs /dev/sda1 rw\n" +
		"90 36 8:145 / /mnt/disk/travel ro,relatime shared:50 - exfat /dev/sdj1 ro\n" +
		"91 36 8:161 / /mnt/disk/my\\040disk rw,noatime shared:51 - xfs /dev/sdk1 rw\n")
	for dir, want := range map[string]bool{"/mnt/disk/travel": true, "/mnt/disk/my disk": false, "/tank": false} {
		if got := mountReadOnly(mi, dir); got != want {
			t.Errorf("%s: read-only %v, want %v", dir, got, want)
		}
	}
}

// Share users never get pools or disks; admins do, and a read-only mount
// can't be written.
func TestMountsAndPlace(t *testing.T) {
	m := &Manager{
		Places: func(context.Context) ([]Place, error) {
			return []Place{{Name: "documents", Root: "/tank/documents", Access: map[string]string{"robin": "rw"}}}, nil
		},
		MountList: func(context.Context) ([]Place, error) {
			return []Place{{ID: "pool/tank", Name: "tank", Kind: KindPool, Root: "/tank"}, {ID: "disk/travel", Name: "travel", Kind: KindDisk, Root: "/mnt/disk/travel"}}, nil
		},
		Mountinfo: func() []byte { return []byte("90 36 8:145 / /mnt/disk/travel ro,relatime - exfat /dev/sdj1 ro\n") },
		GroupsOf:  func(string) []string { return nil },
	}
	ctx := context.Background()
	admin, robin := Who{Name: "alex", Admin: true}, Who{Name: "robin"}
	if ms, _ := m.Mounts(ctx, robin); len(ms) != 0 {
		t.Fatalf("a share user got %v", ms)
	}
	if _, err := m.Place(ctx, robin, "pool/tank"); err != ErrNoPlace {
		t.Fatalf("a share user opened pool/tank: %v", err)
	}
	tank, err := m.Place(ctx, admin, "pool/tank")
	if err != nil || tank.Root != "/tank" || !m.CanWrite(admin, tank) {
		t.Fatalf("pool/tank: %+v %v", tank, err)
	}
	travel, err := m.Place(ctx, admin, "disk/travel")
	if err != nil || !travel.MountReadOnly || m.CanWrite(admin, travel) {
		t.Fatalf("disk/travel: %+v %v", travel, err)
	}
	// "tank" alone is a share's name, not the pool
	if _, err := m.Place(ctx, admin, "tank"); err != ErrNoPlace {
		t.Fatalf("tank: %v", err)
	}
}

// A delete in a pool, inside a share's folder, belongs to that share; the
// share's folder itself and anything outside it to the pool.
func TestShareAt(t *testing.T) {
	m := &Manager{Places: func(context.Context) ([]Place, error) {
		return []Place{{Name: "documents", Root: "/tank/documents"}, {Name: "finance", Root: "/tank/documents/Finance"}}, nil
	}}
	tank := Place{ID: "pool/tank", Kind: KindPool, Root: "/tank"}
	for rel, want := range map[string]string{
		"documents/Home/a.txt":      "documents Home/a.txt",
		"documents/Finance/tax.pdf": "finance tax.pdf",
		"documents":                 "",
		"documents-old/x":           "",
		"old-nas-import/y":          "",
	} {
		sh, in, ok := m.ShareAt(context.Background(), tank, rel)
		got := ""
		if ok {
			got = sh.Name + " " + in
		}
		if got != want {
			t.Errorf("%s: %q, want %q", rel, got, want)
		}
	}
	if _, _, ok := m.ShareAt(context.Background(), Place{Name: "documents", Kind: "share", Root: "/tank/documents"}, "Home"); ok {
		t.Error("a share's own path was moved to another share")
	}
}

// A pool's recycle bins: its own, its datasets', and its shares' folders.
func TestBinTopsPool(t *testing.T) {
	m := &Manager{
		Places: func(context.Context) ([]Place, error) {
			return []Place{{Name: "appdata", Root: "/srv/fast/appdata"}, {Name: "x", Root: "/elsewhere"}}, nil
		},
		Mountinfo: func() []byte { return []byte("1 1 0:1 / /srv/fast/vm rw - xfs /dev/x rw\n") },
	}
	got := m.BinTops(context.Background(), Place{Kind: KindPool, Root: "/srv/fast"})
	if !slices.Equal(got, []string{".", "vm", "appdata"}) {
		t.Fatalf("got %q", got)
	}
}
