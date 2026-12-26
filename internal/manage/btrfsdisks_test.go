package manage

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
)

const gb = int64(1e9)

func TestBtrfsUsable(t *testing.T) {
	near := func(got, want int64) bool { return got > want*99/100 && got <= want }
	for _, c := range []struct {
		sizes  []int64
		copies int
		want   int64
	}{
		{[]int64{8 * gb, 6 * gb}, 2, 6 * gb},          // raid1: the smaller
		{[]int64{4 * gb, 4 * gb, 4 * gb}, 2, 6 * gb},  // raid1 over three: half
		{[]int64{12 * gb, 2 * gb, 2 * gb}, 2, 4 * gb}, // the largest outweighs the rest
		{[]int64{4 * gb, 4 * gb, 4 * gb}, 3, 4 * gb},
		{[]int64{8 * gb, 6 * gb}, 1, 14 * gb},
		{[]int64{8 * gb}, 2, 0},
	} {
		if got := btrfsUsable(c.sizes, c.copies); !near(got, c.want) && !(c.want == 0 && got == 0) {
			t.Errorf("%v ×%d = %d, want about %d", c.sizes, c.copies, got, c.want)
		}
	}
	for l, want := range map[string]string{"raid1 · 2 devices": "raid1/raid1", "data single, metadata dup · 1 devices": "single/dup", "2 devices": "/"} {
		d, m := btrfsProfile(inventory.Pool{Layout: l})
		if d+"/"+m != want {
			t.Errorf("%q: %s/%s", l, d, m)
		}
	}
}

// btrfsSetup: the builder's disks, with vault (raid1 on sdb and sdc, both
// 18 TB) mounted at /mnt/vault and managed.
func btrfsSetup(t *testing.T, layout string, used int64) *Manager {
	m, _ := builderSetup(t)
	inv, _ := m.Inventory(context.Background())
	inv.Pools = append(inv.Pools, inventory.Pool{ID: "btrfs-vault", Name: "vault", Engine: "btrfs", Imported: true, Health: "healthy", Layout: layout,
		Mountpoint: "/mnt/vault", SizeBytes: 18 * tb, UsedBytes: used, Members: []inventory.Member{
			{Disk: "sdb", Device: "/dev/sdb1", Role: "member", State: "ok", Group: "devid 1"},
			{Disk: "sdc", Device: "/dev/sdc1", Role: "member", State: "ok", Group: "devid 2"}}})
	for i := range inv.Disks {
		if inv.Disks[i].Name == "sdb" || inv.Disks[i].Name == "sdc" {
			inv.Disks[i].Usage = &disks.Usage{Pool: "vault", Engine: "btrfs", Role: "member"}
		}
	}
	if err := m.Store.SavePool(config.ManagedPool{ID: "btrfs-vault", Name: "vault", Engine: "btrfs", How: "created"}); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestBtrfsDisks(t *testing.T) {
	ctx := context.Background()
	m := btrfsSetup(t, "raid1 · 2 devices", 2*tb)
	pl, err := m.Plan(ctx, Options{Action: "add-disk", Pool: "vault", Purpose: "grow", Disks: []string{"sdd"}})
	if err != nil {
		t.Fatal(err)
	}
	got := pl.Text
	for _, w := range []string{"sgdisk -n1:0:0 -t1:8300 /dev/disk/by-id/wwn-0x5000dec0de000053", "btrfs device add /dev/disk/by-id/wwn-0x5000dec0de000053-part1 /mnt/vault", "btrfs balance start --full-balance /mnt/vault"} {
		if !strings.Contains(got, w) {
			t.Errorf("add: missing %q in\n%s", w, got)
		}
	}
	if _, err := m.Plan(ctx, Options{Action: "add-disk", Pool: "vault", Purpose: "convert", Disks: []string{"sdd"}}); err == nil || !strings.Contains(err.Error(), "already keeps copies") {
		t.Errorf("convert on raid1: %v", err)
	}
	pl, err = m.Plan(ctx, Options{Action: "replace-disk", Pool: "vault", Old: "sdc", Disks: []string{"sdd"}, Mode: "rebuild"})
	if err == nil {
		t.Errorf("a 16 TB disk can't replace an 18 TB one")
	}
	pl, err = m.Plan(ctx, Options{Action: "replace-disk", Pool: "vault", Old: "sdc", Disks: []string{"sdb"}})
	if err == nil {
		t.Errorf("a disk of the pool can't be the replacement")
	}
	// remove: raid1 on two disks can't lose one; on three it can
	if _, err := m.Plan(ctx, Options{Action: "remove-disk", Pool: "vault", Old: "sdc"}); err == nil || !strings.Contains(err.Error(), "at least 2 disks") {
		t.Errorf("remove from a 2-disk raid1: %v", err)
	}
	m = btrfsSetup(t, "data single, metadata dup · 2 devices", 2*tb)
	pl, err = m.Plan(ctx, Options{Action: "remove-disk", Pool: "vault", Old: "sdc"})
	if err != nil {
		t.Fatal(err)
	}
	if got := pl.Text; !strings.Contains(got, "btrfs device remove 2 /mnt/vault") || pl.Pkr != "pkr pool remove-disk vault sdc" {
		t.Errorf("remove: %s · %s", got, pl.Pkr)
	}
	pl, err = m.Plan(ctx, Options{Action: "add-disk", Pool: "vault", Purpose: "convert", Disks: []string{"sdd"}})
	if err != nil || !strings.Contains(pl.Text, "btrfs balance start -dconvert=raid1 -mconvert=raid1 /mnt/vault") {
		t.Errorf("convert: %v %v", err, pl)
	}
	if _, err := m.Plan(ctx, Options{Action: "remove-disk", Pool: "vault", Old: "sdc"}); err != nil {
		t.Errorf("single on two: %v", err)
	}
	m = btrfsSetup(t, "data single, metadata dup · 2 devices", 30*tb)
	if _, err := m.Plan(ctx, Options{Action: "remove-disk", Pool: "vault", Old: "sdc"}); err == nil || !strings.Contains(err.Error(), "wouldn't fit") {
		t.Errorf("full pool: %v", err)
	}
}

// #120: a read-only import never replays the tree log, at mount or at boot.
func TestBtrfsImportReadOnly(t *testing.T) {
	m, f := builderSetup(t)
	f.Files["/proc/filesystems"] = "proc-filesystems"
	p := inventory.Pool{ID: "btrfs-fastpool", Name: "fastPool", Engine: "btrfs", UUID: "0b41b9f9-cd2e-4236-afa6-9d90b88f24b4"}
	pl, err := m.planBtrfs(context.Background(), p, Options{ReadOnly: true, Persist: true, Mount: "/mnt/fast"})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(runLines(pl), "\n")
	if !strings.HasPrefix(got, "modprobe btrfs\nbtrfs device scan\n") {
		t.Errorf("the module loads first (#135):\n%s", got)
	}
	for _, w := range []string{"mount -o ro,rescue=nologreplay -t btrfs /dev/disk/by-uuid/0b41b9f9-cd2e-4236-afa6-9d90b88f24b4 /mnt/fast", "btrfs defaults,nofail,ro,rescue=nologreplay 0 0"} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in\n%s", w, got)
		}
	}
}

// A Btrfs pool remembered at boot that didn't come up: its own fstab
// line doesn't block the import, and stays; another filesystem's line
// at that mount point still does.
func TestBtrfsImportWithItsOwnFstabLine(t *testing.T) {
	m, f := builderSetup(t)
	f.Files["/proc/filesystems"] = "proc-filesystems"
	p := inventory.Pool{ID: "btrfs-fastpool", Name: "fastPool", Engine: "btrfs", UUID: "0b41b9f9-cd2e-4236-afa6-9d90b88f24b4"}
	f.Files["/etc/fstab"] = "fstab-btrfs-own"
	pl, err := m.planBtrfs(context.Background(), p, Options{Persist: true, Mount: "/mnt/fast"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(pl.Notes, " "), "Already remembered at boot") || slices.ContainsFunc(pl.Ops, func(o Op) bool { return o.Path == "/etc/fstab" }) {
		t.Errorf("notes %q, ops %+v", pl.Notes, pl.Ops)
	}
	f.Files["/etc/fstab"] = "fstab-btrfs-other"
	if _, err := m.planBtrfs(context.Background(), p, Options{Mount: "/mnt/fast"}); err == nil || !strings.Contains(err.Error(), "already mounts something") {
		t.Errorf("another filesystem's line: %v", err)
	}
}

// #135: importing Btrfs is refused while the running kernel's module
// isn't installed (the folder is there, the module file isn't).
func TestBtrfsImportNeedsModule(t *testing.T) {
	m, f := builderSetup(t)
	f.Files["/proc/sys/kernel/osrelease"] = "osrelease"
	f.ModTimes = map[string]time.Time{"/lib/modules/6.12.0-264.24.1.el10_3.x86_64/kernel/fs/btrfs": time.Unix(1, 0)}
	p := inventory.Pool{ID: "btrfs-vault", Name: "vault", Engine: "btrfs", UUID: "0b41b9f9-cd2e-4236-afa6-9d90b88f24b4"}
	if _, err := m.planBtrfs(context.Background(), p, Options{}); err == nil || !strings.Contains(err.Error(), "kernel-modules-6.12.0-264.24.1.el10_3.x86_64") {
		t.Errorf("import without the module: %v", err)
	}
}
