package sys

import (
	"regexp"
	"strconv"
	"strings"
)

// Adding and replacing pool disks (Phase 5). New disks are named only by
// their by-id link; existing members by their by-id link (or partition),
// or, for a ZFS member that is gone, its numeric GUID.

var (
	zfsGUID    = regexp.MustCompile(`^[0-9]{6,20}$`)
	mdKernel   = regexp.MustCompile(`^/dev/md[0-9]{1,4}$`)
	snapName   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	snapParity = regexp.MustCompile(`^([2-6]-|z-)?parity$`)
	vdevTypes  = map[string]bool{"mirror": true, "raidz1": true, "raidz2": true, "raidz3": true}
)

// MDDevice is an md array as /dev/md/<name> or /dev/mdN.
func MDDevice(p string) bool { return mdDev(p) || mdKernel.MatchString(p) }

func memberDev(p string) bool { return ByIDPath(p) }

func poolDiskWrite(name string, a []string) bool {
	n := len(a)
	switch name {
	case "zpool":
		switch {
		// zpool add <pool> mirror|raidzN <disk>…   /   zpool add <pool> spare <disk>
		case n >= 4 && a[0] == "add" && PoolName(a[1]) && vdevTypes[a[2]]:
			return allDisks(a[3:], 2)
		case n == 4 && a[0] == "add" && PoolName(a[1]) && a[2] == "spare":
			return ByIDDisk(a[3])
		// zpool attach <pool> <member> <disk>
		case n == 4 && a[0] == "attach" && PoolName(a[1]) && memberDev(a[2]):
			return ByIDDisk(a[3]) && a[2] != a[3]
		// zpool replace <pool> <member or GUID> <disk>
		case n == 4 && a[0] == "replace" && PoolName(a[1]) && (memberDev(a[2]) || zfsGUID.MatchString(a[2])):
			return ByIDDisk(a[3]) && a[2] != a[3]
		}
	case "mdadm":
		switch {
		// mdadm <md> --add <disk>
		case n == 3 && MDDevice(a[0]) && a[1] == "--add":
			return ByIDDisk(a[2])
		// mdadm --grow <md> --raid-devices=N
		case n == 3 && a[0] == "--grow" && MDDevice(a[1]) && strings.HasPrefix(a[2], "--raid-devices="):
			k, err := strconv.Atoi(strings.TrimPrefix(a[2], "--raid-devices="))
			return err == nil && k >= 2 && k <= 64
		// mdadm <md> --replace <member> --with <disk>
		case n == 5 && MDDevice(a[0]) && a[1] == "--replace" && memberDev(a[2]) && a[3] == "--with":
			return ByIDDisk(a[4]) && a[2] != a[4]
		// mdadm <md> --fail <member> --remove <member>
		case n == 5 && MDDevice(a[0]) && a[1] == "--fail" && memberDev(a[2]) && a[3] == "--remove":
			return a[4] == a[2]
		// mdadm <md> --remove <member>|failed
		case n == 3 && MDDevice(a[0]) && a[1] == "--remove":
			return memberDev(a[2]) || a[2] == "failed"
		}
	case "xfs_growfs":
		return n == 1 && MountDir(a[0])
	case "resize2fs":
		return n == 1 && MDDevice(a[0])
	case "umount", "rmdir":
		return n == 1 && MountDir(a[0])
	case "setfattr":
		// setfattr -n user.mergerfs.branches -v '+>/dir' or '-/dir' <mount>/.mergerfs
		if n == 5 && a[0] == "-n" && a[1] == "user.mergerfs.branches" && a[2] == "-v" && strings.HasSuffix(a[4], "/.mergerfs") && MountDir(strings.TrimSuffix(a[4], "/.mergerfs")) {
			v := a[3]
			switch {
			case strings.HasPrefix(v, "+>"):
				return MountDir(v[2:])
			case strings.HasPrefix(v, "-"):
				return MountDir(v[1:])
			}
		}
	case "ledctl":
		// ledctl locate=<disk> / locate_off=<disk>: a bay's identify LED
		if n == 1 {
			if d, ok := strings.CutPrefix(a[0], "locate="); ok {
				return ByIDDisk(d)
			}
			if d, ok := strings.CutPrefix(a[0], "locate_off="); ok {
				return ByIDDisk(d)
			}
		}
	}
	return false
}

// diskJobCommand: what a disk job runs in its transient unit. rsync copies
// one SnapRAID disk to its replacement; snapraid rebuilds or checks one.
func diskJobCommand(c []string) bool {
	if BtrfsJobCommand(c) {
		return true
	}
	// rsync runs through env: started directly, SELinux gives it the
	// rsync_t domain, which can't read local disks (as for sync jobs).
	if len(c) > 1 && c[0] == "env" && c[1] == "rsync" {
		c = c[1:]
	} else if len(c) > 0 && c[0] == "rsync" {
		return false
	}
	n := len(c)
	switch {
	case n >= 5 && c[0] == "rsync" && c[1] == "-aHAX":
		a := c[2:]
		if a[0] == "--delete" {
			a = a[1:]
		}
		if len(a) != 3 || a[0] != "--info=progress2" {
			return false
		}
		src, dst := a[1], a[2]
		return strings.HasSuffix(src, "/") && strings.HasSuffix(dst, "/") && MountDir(strings.TrimSuffix(src, "/")) && MountDir(strings.TrimSuffix(dst, "/")) && src != dst
	case n == 6 && c[0] == "snapraid" && c[1] == "-c" && snapConfs[c[2]] && c[3] == "-d" && snapName.MatchString(c[4]) && c[5] == "fix":
		return true
	case n == 7 && c[0] == "snapraid" && c[1] == "-c" && snapConfs[c[2]] && c[3] == "-d" && snapName.MatchString(c[4]) && c[5] == "-a" && c[6] == "check":
		return true
	case n == 6 && c[0] == "snapraid" && c[1] == "-c" && snapConfs[c[2]] && c[3] == "-d" && snapParity.MatchString(c[4]) && c[5] == "check":
		// a rebuilt parity disk: read the parity itself
		return true
	}
	return false
}
