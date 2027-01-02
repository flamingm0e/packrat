package manage

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/docker"
	"packrat/internal/inventory"
)

func TestDestroyUnmountedArray(t *testing.T) {
	for _, mp := range []string{"/mnt/backup", ""} {
		m, f, inv := destroySetup(t)
		for i := range inv.Disks {
			d := &inv.Disks[i]
			if d.Name == "sdd" || d.Name == "sde" {
				d.Partitions = []disks.Partition{{Name: d.Name + "1", ByID: d.ByID + "-part1", FSType: "linux_raid_member"}}
			}
		}
		inv.Pools = append(inv.Pools, inventory.Pool{ID: "mdadm-backup", Name: "backup", Engine: "mdadm", Imported: true, Health: "healthy", UUID: "3f2a1b9c:00000000:11111111:22222222",
			Mountpoint: mp, Filesystem: &inventory.Filesystem{Type: "xfs", UUID: "aaaa-bbbb"}, Layout: "raid1", Members: []inventory.Member{{Disk: "sdd", Device: "/dev/sdd1", Role: "member"}, {Disk: "sde", Device: "/dev/sde1", Role: "member"}}})
		if err := m.Store.SavePool(config.ManagedPool{ID: "mdadm-backup", Name: "backup", Engine: "mdadm", How: "created", Mount: "/mnt/backup", UUID: "3f2a1b9c:00000000:11111111:22222222"}); err != nil {
			t.Fatal(err)
		}
		f.Written["/etc/fstab"] += "/dev/md/backup /mnt/backup xfs defaults,nofail 0 0\n"
		if err := m.Store.SaveSyncs(config.Syncs{Rsync: []config.RsyncJob{{Name: "laptop", Direction: "pull", Local: "/mnt/backup/laptop", Enabled: true}}}); err != nil {
			t.Fatal(err)
		}
		pl, err := m.Plan(context.Background(), Options{Action: "destroy", Pool: "backup", WipeDisks: true})
		if err != nil {
			t.Fatal(err)
		}
		fstab := false
		for _, op := range pl.Ops {
			fstab = fstab || op.Path == "/etc/fstab"
		}
		if used := len(pl.Uses) > 0 || pl.Blocked != ""; !fstab || !used {
			t.Errorf("mounted at %q: fstab line taken out %v, uses %+v, blocked %q", mp, fstab, pl.Uses, pl.Blocked)
		}
	}
}

func TestImportOverAnotherMount(t *testing.T) {
	m, f := setup(t)
	f.Globs["/srv/fast/*"] = []string{"/srv/fast/precious"}
	f.Written = map[string]string{"/etc/fstab": "UUID=other /srv/fast xfs defaults 0 0\n"}
	_, err := m.Plan(context.Background(), Options{Action: "import", Pool: "md/fast", Mount: "/srv/fast", Persist: true})
	if err == nil || !strings.Contains(err.Error(), "at /srv/fast: ") {
		t.Errorf("imported over what's there: %v", err)
	}
}

func TestReplaceDuringResync(t *testing.T) {
	m := &Manager{}
	p := inventory.Pool{Name: "backup", Engine: "mdadm", Imported: true, Health: "healthy", State: "active", Layout: "RAID5 · 3 disks", Device: "md127",
		Facts: []inventory.Fact{{Label: "In progress", Value: "resync = 3.0%"}}}
	pl := &Plan{}
	err := m.replaceMD(pl, p, PoolMember{Disk: "sdb", Device: "/dev/disk/by-id/wwn-0x5000dec0de000051", State: "active"}, disks.Disk{Name: "sdz", ByID: "/dev/disk/by-id/wwn-0x5000dec0de000099"}, "rebuild")
	if err == nil || !strings.Contains(err.Error(), "resync = 3.0%") || len(pl.Ops) > 0 {
		t.Errorf("a working disk taken out in a resync: %v %v", err, pl.Ops)
	}
}

func TestReplaceLeavesComments(t *testing.T) {
	m, f, _ := poolDiskSetup(t)
	b, _ := f.ReadFile("/etc/fstab")
	line := "/dev/disk/by-id/wwn-0x5000dec0de000002-part1 /mnt/data/disk2 xfs defaults,nofail 0 0"
	f.Written = map[string]string{"/etc/fstab": "#" + line + "\n" + string(b)}
	applyOK(t, m, Options{Action: "replace-disk", Pool: "media", Old: "sdi", Disks: []string{"sds"}, Mode: "rebuild"})
	if s := f.Written["/etc/fstab"]; strings.Contains(s, "\n"+line) || !strings.HasPrefix(s, "#"+line+"\n") {
		t.Errorf("the old disk's line is still there, or the comment isn't:\n%s", s)
	}
}

// #474 for a single disk: a container with a folder of it mounted would go
// on writing to it after the unmount.
func TestUnmountLeavesNoContainerOnTheDisk(t *testing.T) {
	m, f := singleSetup(t)
	f.Files["/etc/fstab"] = "fstab-photos"
	m.Docker = &docker.Manager{Host: f, Store: m.Store}
	say := func(cmd, out string) {
		t.Helper()
		p := filepath.Join(t.TempDir(), "out")
		if err := os.WriteFile(p, []byte(out), 0o600); err != nil {
			t.Fatal(err)
		}
		wd, _ := filepath.Abs("testdata")
		rel, err := filepath.Rel(wd, p)
		if err != nil {
			t.Fatal(err)
		}
		f.Commands[cmd] = rel
	}
	id := strings.Repeat("1", 64)
	say("docker version --format json", `{"Server":{"Version":"29"}}`)
	say("docker compose ls --all --format json", "[]")
	say("docker ps -a --no-trunc --format json", `{"ID":"`+id+`","Names":"gallery","Image":"x","State":"running"}`)
	for mount, refused := range map[string]bool{"/mnt/disk/photos/2026": true, "/mnt/disk/photos-old": false} {
		say("docker container inspect "+id, `[{"Id":"`+id+`","Name":"/gallery","Image":"x","State":{"Status":"running"},"Mounts":[{"Type":"bind","Source":"`+mount+`"}],"NetworkSettings":{"Networks":{}}}]`)
		_, err := m.Plan(context.Background(), Options{Action: "unmount-disk", Pool: "/mnt/disk/photos"})
		if got := err != nil && strings.Contains(err.Error(), "docker stop gallery"); got != refused || !refused && err != nil {
			t.Errorf("a container on %s: %v", mount, err)
		}
	}
}
