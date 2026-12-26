package sys

import "slices"

// Mount a single disk (Phase 10, owner 2026-12-12, DiskMount.dc.html):
// one partition and one filesystem on a whole disk named by its by-id
// path, mounting it, and unmounting it. Which disk may be formatted is
// the plan's decision (internal/manage: blank, or old after typing the
// serial), as for the pool builder.

var singleFS = []string{"xfs", "ext4", "ext3", "ext2", "exfat", "vfat"} // Btrfs: Storage › Import, by its UUID

func singleWrite(name string, a []string) bool {
	n := len(a)
	switch name {
	case "sgdisk":
		// sgdisk -n1:0:0 -t1:8300|0700 -u1:<uuid> <disk>
		if n == 4 && a[0] == "-n1:0:0" && (a[1] == "-t1:8300" || a[1] == "-t1:0700") && len(a[2]) > 4 && a[2][:4] == "-u1:" && fsUUIDRe.MatchString(a[2][4:]) && ByIDDisk(a[3]) {
			return true
		}
	case "mkfs.xfs":
		// mkfs.xfs -L <label> <disk>-part1
		return n == 3 && a[0] == "-L" && fsLabel.MatchString(a[1]) && byIDPart.MatchString(a[2])
	case "mkfs.ext4":
		// mkfs.ext4 -q -L <label> <disk>-part1
		return n == 4 && a[0] == "-q" && a[1] == "-L" && fsLabel.MatchString(a[2]) && byIDPart.MatchString(a[3])
	case "mkfs.exfat":
		// mkfs.exfat -L <label> <disk>-part1
		return n == 3 && a[0] == "-L" && fsLabel.MatchString(a[1]) && byIDPart.MatchString(a[2])
	case "mount":
		// mount <dir> (its /etc/fstab line); mount [-o ro[,norecovery|,noload]] -t <fs> <by-id> <dir>
		if n == 1 && MountDir(a[0]) {
			return true
		}
		if n >= 2 && a[0] == "-o" && slices.Contains([]string{"ro", "ro,norecovery", "ro,noload"}, a[1]) {
			a = a[2:]
		}
		return len(a) == 4 && a[0] == "-t" && slices.Contains(singleFS, a[1]) && ByIDPath(a[2]) && MountDir(a[3])
	case "umount":
		return n == 1 && MountDir(a[0])
	}
	return false
}
