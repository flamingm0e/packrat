package sys

import (
	"strings"
	"testing"
)

func TestMountUnit(t *testing.T) {
	for dir, want := range map[string]string{"/mnt/media2": "mnt-media2.mount", "/mnt/disks/my-pool.x/d1": `mnt-disks-my\x2dpool.x-d1.mount`, "/srv/a b": `srv-a\x20b.mount`} {
		if got := MountUnit(dir); got != want {
			t.Errorf("MountUnit(%s) = %s, want %s", dir, got, want)
		}
	}
}

func TestCreateAllowlist(t *testing.T) {
	d1, d2, d3 := "/dev/disk/by-id/wwn-0x5000dec0de000051", "/dev/disk/by-id/wwn-0x5000dec0de000052", "/dev/disk/by-id/ata-ST8000DM004_ZA1B2C3D"
	ok := []string{
		"wipefs -a " + d1,
		"wipefs -a " + d1 + "-part1",
		"sgdisk --zap-all " + d1,
		"sgdisk -n1:0:0 -t1:8300 " + d1,
		"udevadm settle", "modprobe btrfs", "btrfs device scan",
		"systemctl start mnt-media2.mount",
		`systemctl start mnt-disks-my\x2dpool.x-d1.mount`,
		"zpool create -o ashift=12 -O compression=lz4 -O xattr=sa -O acltype=posixacl -O atime=off -m /tank2 tank2 raidz1 " + d1 + " " + d2 + " " + d3,
		"zpool create -o ashift=12 -O compression=zstd -O encryption=on -O keyformat=passphrase -O keylocation=prompt -m /srv/vault vault mirror " + d1 + " " + d2,
		"mdadm --create /dev/md/fast2 --run --metadata=1.2 --level=1 --raid-devices=2 --uuid=0a1b2c3d:00000000:11111111:22222222 " + d1 + " " + d2,
		"mdadm --create /dev/md/fast2 --run --metadata=1.2 --level=5 --raid-devices=3 --chunk=512K --uuid=0a1b2c3d:00000000:11111111:22222222 " + d1 + " " + d2 + " " + d3,
		"mkfs.xfs -L fast2 /dev/md/fast2",
		"mkfs.ext4 -q -L fast2 /dev/md/fast2",
		"mkfs.ext4 -q -U 0a1b2c3d-0000-4000-8000-000000000000 -L media2-d1 " + d1 + "-part1",
		"mkfs.ext4 -q -U 0a1b2c3d-0000-4000-8000-000000000000 -L media2-p1 -m 0 -T largefile4 " + d1 + "-part1",
	}
	for _, c := range ok {
		f := strings.Fields(c)
		if err := AllowedWrite(f[0], f[1:]); err != nil {
			t.Errorf("refused %q: %v", c, err)
		}
	}
	bad := []string{
		"wipefs -a /dev/sdb",                // never sdX
		"wipefs -af " + d1,                  // no --force
		"wipefs " + d1,                      // lists only; not offered
		"sgdisk --zap-all " + d1 + "-part1", // whole disks only
		"sgdisk --zap-all /dev/sdb",
		"sgdisk -n1:0:0 -t1:8300 -g " + d1,
		"sgdisk -o " + d1,
		"udevadm trigger",
		"modprobe -r btrfs", "modprobe zfs btrfs", "modprobe ext4",
		"btrfs device scan --forget", "btrfs device scan /dev/sdb1",
		"systemctl start -.mount",                // the root file system
		"systemctl start etc.mount",              // not under /mnt, /srv or /media
		"systemctl start mnt-x\\x2f..-etc.mount", // escaped slashes and ..
		"systemctl start mnt.mount",
		"systemctl stop mnt-media2.mount",
		"zpool create -f -o ashift=12 -m /tank2 tank2 raidz1 " + d1 + " " + d2,                 // no -f
		"zpool create -o ashift=12 -m /tank2 tank2 " + d1 + " " + d2,                           // a stripe: no redundancy
		"zpool create -o ashift=12 -m /tank2 tank2 mirror " + d1 + " " + d1,                    // same disk twice
		"zpool create -o ashift=12 -m /tank2 tank2 mirror /dev/sdb /dev/sdc",                   // sdX
		"zpool create -o ashift=12 -O mountpoint=/etc -m /tank2 tank2 mirror " + d1 + " " + d2, // unknown property
		"zpool create -o ashift=12 -m /etc tank2 mirror " + d1 + " " + d2,                      // mount point
		"zpool create -o ashift=12 -m /tank2 tank2 mirror " + d1 + "-part1 " + d2,              // partitions
		"mdadm --create /dev/md/x --run --metadata=1.2 --level=0 --raid-devices=2 --uuid=0a1b2c3d:00000000:11111111:22222222 " + d1 + " " + d2,
		"mdadm --create /dev/md/x --run --metadata=1.2 --level=1 --raid-devices=3 --uuid=0a1b2c3d:00000000:11111111:22222222 " + d1 + " " + d2,
		"mdadm --create /dev/md/x --run --metadata=1.2 --level=1 --raid-devices=2 " + d1 + " " + d2, // no uuid
		"mkfs.xfs -f -L x /dev/md/x",
		"mkfs.xfs -L x " + d1,
		"mkfs.ext4 -q -L x " + d1,
		"mkfs.ext4 -q -U 0a1b2c3d-0000-4000-8000-000000000000 -L x " + d1, // whole disk
		"mkfs.ext4 -F -q -U 0a1b2c3d-0000-4000-8000-000000000000 -L x " + d1 + "-part1",
	}
	for _, c := range bad {
		f := strings.Fields(c)
		if err := AllowedWrite(f[0], f[1:]); err == nil {
			t.Errorf("allowed %q", c)
		}
	}
}

func TestMkfsBtrfs(t *testing.T) {
	p := "/dev/disk/by-id/wwn-0x5000dec0de000051-part1"
	q := "/dev/disk/by-id/wwn-0x5000dec0de000052-part1"
	u := "0a1b2c3d-1111-4222-8333-444455556666"
	for _, c := range []struct {
		args []string
		ok   bool
	}{
		{[]string{"-q", "-U", u, "-L", "vault", "-d", "raid1", "-m", "raid1", p, q}, true},
		{[]string{"-q", "-U", u, "-L", "one", "-d", "single", "-m", "dup", p}, true},
		{[]string{"-q", "-U", u, "-L", "vault", "-d", "raid5", "-m", "raid1", p, q}, false},
		{[]string{"-q", "-U", u, "-L", "vault", "-d", "raid1", "-m", "raid6", p, q}, false},
		{[]string{"-f", "-U", u, "-L", "vault", "-d", "raid1", "-m", "raid1", p, q}, false},
		{[]string{"-q", "-U", u, "-L", "vault", "-d", "raid1", "-m", "raid1", p, p}, false},
		{[]string{"-q", "-U", u, "-L", "vault", "-d", "raid1", "-m", "raid1", "/dev/sdb1"}, false},
	} {
		if got := createWrite("mkfs.btrfs", c.args) == true; got != c.ok {
			t.Errorf("%v: %v, want %v", c.args, got, c.ok)
		}
	}
}
