package manage

import (
	"context"
	"slices"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/sys"
)

const arrayUUID = "2d22a8ca-0000-4000-8000-3d8d261ad792"

// setupArray is a running, unmounted array (md127, photos/btrfs).
func setupArray(t *testing.T, fs string) (*Manager, *inventory.Inventory, func() []string) {
	t.Helper()
	m, f := setup(t)
	f.Files["/proc/filesystems"] = "proc-filesystems"
	f.OK = []string{"mkdir ", "mount ", "umount ", "systemctl daemon-reload", "findmnt ", "ls "}
	inv, _ := m.Inventory(context.Background())
	inv.Pools = append(inv.Pools, inventory.Pool{ID: "mdadm-md127", Name: "md127", Device: "md127", Engine: "mdadm", Imported: true, State: "active", Health: "healthy",
		UUID: "2d22a8ca:00004000:80003d8d:261ad792", Filesystem: &inventory.Filesystem{Type: fs, UUID: arrayUUID}})
	for i := range inv.Disks { // each member lists the same array
		inv.Disks[i].Arrays = []disks.Partition{{Name: "md127", Path: "/dev/md127", FSType: fs, UUID: arrayUUID}}
		inv.Disks[i].Partitions[0].FSType = "linux_raid_member"
		inv.Disks[i].Partitions[0].UUID = arrayUUID // ZimaOS: the array's UUID and the filesystem's are the same
	}
	return m, inv, func() []string {
		var out []string
		for _, c := range f.Calls {
			if strings.HasPrefix(c, "mount ") || strings.HasPrefix(c, "umount ") || strings.HasPrefix(c, "mkdir ") || strings.HasPrefix(c, "mdadm ") {
				out = append(out, c)
			}
		}
		return out
	}
}

func TestAdoptAndMount(t *testing.T) {
	m, _, ran := setupArray(t, "btrfs")
	ctx := context.Background()
	o := Options{Action: "adopt", Pool: "md127", As: "photos", Mount: "/mnt/photos", Persist: true}
	pl, err := m.Plan(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	line := "UUID=" + arrayUUID + " /mnt/photos btrfs defaults,nofail,x-systemd.device-timeout=10s,x-systemd.before=docker.service 0 0"
	for _, want := range []string{"mkdir -p /mnt/photos\n", "mount -t btrfs /dev/disk/by-uuid/" + arrayUUID + " /mnt/photos\n", "+ " + line, "systemctl daemon-reload", `mount = "/mnt/photos"`} {
		if !strings.Contains(pl.Text, want) {
			t.Errorf("plan lacks %q:\n%s", want, pl.Text)
		}
	}
	if pl.Pkr != "pkr pool adopt md127 --as photos --mount /mnt/photos --persist" || !pl.RunsCommands {
		t.Errorf("pkr = %q, runs = %t", pl.Pkr, pl.RunsCommands)
	}
	res, err := applyReviewed(t, m, ctx, o, "admin")
	if err != nil || !res.OK {
		t.Fatalf("%v %+v", err, res)
	}
	if got := ran(); len(got) != 2 {
		t.Errorf("ran %v", got)
	}
	ps, _ := m.Store.Pools()
	if len(ps) != 1 || ps[0].Name != "photos" || ps[0].ID != "mdadm-md127" || ps[0].Mount != "/mnt/photos" {
		t.Errorf("record = %+v", ps)
	}
}

func TestAdoptWithoutMountSaysSo(t *testing.T) {
	m, _, _ := setupArray(t, "ext4")
	pl, err := m.Plan(context.Background(), Options{Action: "adopt", Pool: "md127"})
	if err != nil {
		t.Fatal(err)
	}
	if pl.RunsCommands || !strings.Contains(strings.Join(pl.Notes, " "), "isn't mounted") {
		t.Errorf("runs = %t notes = %q", pl.RunsCommands, pl.Notes)
	}
}

func TestMountManagedArray(t *testing.T) {
	for fs, ro := range map[string]string{"ext4": "ro,noload", "xfs": "ro,norecovery", "btrfs": "ro,rescue=nologreplay"} {
		m, _, ran := setupArray(t, fs)
		ctx := context.Background()
		o := Options{Action: "mount", Pool: "md127", ReadOnly: true, Persist: true}
		if _, err := m.Plan(ctx, o); err == nil {
			t.Fatal("mounted an array Packrat doesn't manage")
		}
		if err := m.Store.SavePool(config.ManagedPool{ID: "mdadm-md127", Name: "archive", Engine: "mdadm", How: "adopted", By: "sam", Alerts: true, Maintenance: "packrat"}); err != nil {
			t.Fatal(err)
		}
		sc, err := m.Scan(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if i := slices.IndexFunc(sc.Candidates, func(c Candidate) bool { return c.Pool.ID == "mdadm-md127" }); sc.Candidates[i].Action != "mount" {
			t.Errorf("scan offers %q", sc.Candidates[i].Action)
		}
		res, err := applyReviewed(t, m, ctx, o, "admin")
		if err != nil || !res.OK {
			t.Fatalf("%s: %v %+v", fs, err, res)
		}
		if want := "mount -o " + ro + " -t " + fs + " /dev/disk/by-uuid/" + arrayUUID + " /mnt/archive"; !slices.Contains(ran(), want) {
			t.Errorf("ran %v, want %s", ran(), want)
		}
		ps, _ := m.Store.Pools()
		if ps[0].Name != "archive" || ps[0].By != "sam" || ps[0].Mount != "/mnt/archive" || !ps[0].Alerts || ps[0].Maintenance != "read-only" {
			t.Errorf("%s: record = %+v", fs, ps[0])
		}
	}
}

func TestMountArrayRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*Manager, *inventory.Pool, *inventory.Inventory, *Options)
		want   string
	}{
		"mounted": {func(_ *Manager, p *inventory.Pool, _ *inventory.Inventory, _ *Options) { p.Mountpoint = "/mnt/x" }, "already mounted"},
		"failed":  {func(_ *Manager, p *inventory.Pool, _ *inventory.Inventory, _ *Options) { p.Health = "failed" }, "isn't running properly"},
		"lvm": {func(_ *Manager, p *inventory.Pool, _ *inventory.Inventory, _ *Options) {
			p.Filesystem.Type = "LVM2_member"
		}, "it holds LVM2_member"},
		"no fs":    {func(_ *Manager, p *inventory.Pool, _ *inventory.Inventory, _ *Options) { p.Filesystem = nil }, "no filesystem"},
		"bad dir":  {func(_ *Manager, _ *inventory.Pool, _ *inventory.Inventory, o *Options) { o.Mount = "/etc" }, "must be a clean path"},
		"zfs name": {func(_ *Manager, _ *inventory.Pool, _ *inventory.Inventory, o *Options) { o.Pool = "tank" }, "only an mdadm array"},
		"name":     {func(_ *Manager, _ *inventory.Pool, _ *inventory.Inventory, o *Options) { o.As = "Tank" }, "already a pool named"},
		"twins": {func(_ *Manager, _ *inventory.Pool, inv *inventory.Inventory, _ *Options) {
			inv.Disks[0].Arrays = append(inv.Disks[0].Arrays, disks.Partition{Name: "md5", Path: "/dev/md5", FSType: "ext4", UUID: arrayUUID})
		}, "2 devices have"},
		"fstab": {func(m *Manager, _ *inventory.Pool, _ *inventory.Inventory, _ *Options) {
			_ = m.Host.WriteFile("/etc/fstab", []byte("UUID="+arrayUUID+" /mnt/elsewhere ext4 defaults 0 0\n"))
		}, "already mounts md127 at /mnt/elsewhere"},
	} {
		m, inv, _ := setupArray(t, "ext4")
		o := Options{Action: "adopt", Pool: "md127", As: "photos", Mount: "/mnt/photos"}
		c.change(m, &inv.Pools[len(inv.Pools)-1], inv, &o)
		if _, err := m.Plan(context.Background(), o); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
}

// The filesystem's own fstab line is used, not doubled.
func TestMountArrayKeepsItsFstabLine(t *testing.T) {
	m, _, _ := setupArray(t, "ext4")
	_ = m.Host.WriteFile("/etc/fstab", []byte("UUID="+arrayUUID+" /mnt/photos ext4 defaults,nofail 0 0\n"))
	pl, err := m.Plan(context.Background(), Options{Action: "adopt", Pool: "md127", Mount: "/mnt/photos", Persist: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(pl.Text, "/etc/fstab") {
		t.Errorf("a second line:\n%s", pl.Text)
	}
}

// A failed step puts the array back as it was: unmounted, fstab restored,
// nothing recorded.
func TestAdoptAndMountUndone(t *testing.T) {
	m, _, ran := setupArray(t, "ext4")
	f := m.Host.(*sys.Fake)
	f.OK = slices.DeleteFunc(f.OK, func(s string) bool { return s == "systemctl daemon-reload" })
	res, err := applyReviewed(t, m, context.Background(), Options{Action: "adopt", Pool: "md127", Mount: "/mnt/photos", Persist: true}, "admin")
	if err != nil || res.OK {
		t.Fatalf("%v %+v", err, res)
	}
	if !slices.Contains(ran(), "umount /mnt/photos") {
		t.Errorf("ran %v", ran())
	}
	if b, _ := m.Host.ReadFile("/etc/fstab"); strings.Contains(string(b), arrayUUID) {
		t.Errorf("fstab = %q", b)
	}
	if ps, _ := m.Store.Pools(); len(ps) != 0 {
		t.Errorf("recorded %+v", ps)
	}
	if strings.Contains(res.Summary, "adopt it") {
		t.Errorf("summary = %q", res.Summary)
	}
}

// md126 and md127 swapped at a restart: the record made for md127 is the
// other array's now. Nothing done to one may reach the other.
func TestSwappedArraysStayApart(t *testing.T) {
	m, inv, _ := setupArray(t, "btrfs") // the live md127, not managed
	raid1 := inventory.Pool{ID: "mdadm-md126", Name: "md126", Engine: "mdadm", Imported: true, State: "active", Health: "healthy", UUID: "aaaa:1"}
	inv.Pools = append(inv.Pools, raid1)
	if err := m.Store.SavePool(config.ManagedPool{ID: "mdadm-md127", Name: "archive", Engine: "mdadm", UUID: "aaaa:1"}); err != nil {
		t.Fatal(err)
	}
	get := m.Inventory
	m.Inventory = func(ctx context.Context) (*inventory.Inventory, error) {
		i, err := get(ctx)
		return i.Rename(m.ArrayNames()), err
	}
	ctx := context.Background()
	now, _ := m.Inventory(ctx)
	ms, _ := m.Store.Pools()
	if p, _, err := m.poolFor(now, ms, "md127"); err == nil {
		t.Errorf("md127 resolves to %+v", p)
	}
	for _, key := range []string{"archive", "mdadm-md127", "md126"} {
		if p, mp, err := m.poolFor(now, ms, key); err != nil || p.UUID != "aaaa:1" || mp.Name != "archive" {
			t.Errorf("%s: %+v %v", key, p, err)
		}
	}
	res, err := applyReviewed(t, m, ctx, Options{Action: "adopt", Pool: "md127", As: "photos", Mount: "/mnt/photos"}, "admin")
	if err != nil || !res.OK {
		t.Fatalf("%v %+v", err, res)
	}
	if ps, _ := m.Store.Pools(); len(ps) != 2 || ps[0].Name != "archive" || ps[1].Name != "photos" {
		t.Errorf("records = %+v", ps)
	}
}
