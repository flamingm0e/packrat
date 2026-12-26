package sys

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// The pool builder's commands (Phase 5). They erase disks, so each shape
// is exact: disks only by their /dev/disk/by-id name, partitions only as
// <disk>-partN, arrays only as /dev/md/<name>. Which disks may be used is
// decided by the plan (internal/manage: blank, or old after typing the
// serial); wipefs also refuses a device that is in use.

var (
	byIDPart   = regexp.MustCompile(`^/dev/disk/by-id/[A-Za-z0-9_.:@+-]+-part[0-9]{1,3}$`)
	fsUUIDRe   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	fsLabel    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,16}$`)
	zfsCreate  = map[string]bool{"ashift=12": true}
	zfsCreateO = map[string]bool{
		"compression=lz4": true, "compression=zstd": true, "compression=off": true,
		"xattr=sa": true, "acltype=posixacl": true, "atime=off": true,
		"encryption=on": true, "keyformat=passphrase": true, "keylocation=prompt": true,
	}
)

// ByIDDisk is a whole disk's by-id path (not a partition).
func ByIDDisk(p string) bool { return ByIDPath(p) && !byIDPart.MatchString(p) }

func createWrite(name string, args []string) bool {
	n := len(args)
	switch name {
	case "wipefs":
		// wipefs -a <disk or partition, or /dev/md/<name>: an array just
		// created>; wipefs --no-act -q -a <disk> opens
		// the disk exclusively without erasing: is anything using it?
		return (n == 2 && args[0] == "-a" && (ByIDPath(args[1]) || mdDev(args[1]))) || (n == 4 && args[0] == "--no-act" && args[1] == "-q" && args[2] == "-a" && ByIDDisk(args[3]))
	case "sgdisk":
		// sgdisk --zap-all <disk>; sgdisk -n1:0:0 -t1:8300 <disk>
		return (n == 2 && args[0] == "--zap-all" && ByIDDisk(args[1])) ||
			(n == 3 && args[0] == "-n1:0:0" && args[1] == "-t1:8300" && ByIDDisk(args[2]))
	case "modprobe":
		// modprobe btrfs: a Btrfs create proves the kernel can mount it
		// before any disk is touched (#135)
		return n == 1 && args[0] == "btrfs"
	case "btrfs":
		// btrfs device scan: register every Btrfs device with the kernel
		// (writes nothing to the disks); needed after a late modprobe (#135)
		return n == 2 && args[0] == "device" && args[1] == "scan"
	case "udevadm":
		// udevadm settle; udevadm trigger --action=change <by-id disk or
		// partition>: let udev look again at a device btrfs wrote or wiped
		return (n == 1 && args[0] == "settle") || (n == 3 && args[0] == "trigger" && args[1] == "--action=change" && ByIDPath(args[2]))
	case "systemctl":
		return mountUnitWrite(args)
	case "zpool":
		return zpoolCreate(args)
	case "mdadm":
		return mdCreate(args)
	case "mkfs.btrfs":
		return mkfsBtrfs(args)
	case "mkfs.xfs":
		// mkfs.xfs -L <label> /dev/md/<name>
		return n == 3 && args[0] == "-L" && fsLabel.MatchString(args[1]) && mdDev(args[2])
	case "mkfs.ext4":
		// mkfs.ext4 -q -L <label> /dev/md/<name>
		if n == 4 && args[0] == "-q" && args[1] == "-L" && fsLabel.MatchString(args[2]) && mdDev(args[3]) {
			return true
		}
		// mkfs.ext4 -q -U <uuid> -L <label> [-m 0 -T largefile4] <disk>-partN
		if (n == 6 || n == 10) && args[0] == "-q" && args[1] == "-U" && fsUUIDRe.MatchString(args[2]) && args[3] == "-L" && fsLabel.MatchString(args[4]) && byIDPart.MatchString(args[n-1]) {
			return n == 6 || (args[5] == "-m" && args[6] == "0" && args[7] == "-T" && args[8] == "largefile4")
		}
	}
	return false
}

// mkfs.btrfs -q -U <uuid> -L <label> -d single|raid1|raid1c3 -m single|dup|raid1|raid1c3|raid1c4 <disk>-part1…
// (never raid5/6, never -f: a filesystem in the way stops it)
func mkfsBtrfs(a []string) bool {
	if len(a) < 10 || a[0] != "-q" || a[1] != "-U" || !fsUUIDRe.MatchString(a[2]) || a[3] != "-L" || !fsLabel.MatchString(a[4]) || a[5] != "-d" || a[7] != "-m" {
		return false
	}
	if !map[string]bool{"single": true, "raid1": true, "raid1c3": true}[a[6]] || !map[string]bool{"single": true, "dup": true, "raid1": true, "raid1c3": true, "raid1c4": true}[a[8]] {
		return false
	}
	seen := map[string]bool{}
	for _, p := range a[9:] {
		if !byIDPart.MatchString(p) || seen[p] {
			return false
		}
		seen[p] = true
	}
	return true
}

// createUnit: what a job that makes a pool runs in units: mkfs, and the
// initramfs rebuild that gives an md array its name at boot.
func createUnit(cmd []string) bool {
	switch cmd[0] {
	case "mkfs.ext4", "mkfs.xfs":
		return createWrite(cmd[0], cmd[1:])
	case "dracut":
		return len(cmd) == 2 && cmd[1] == "-f"
	case "update-initramfs":
		return len(cmd) == 2 && cmd[1] == "-u"
	}
	return false
}

func mdDev(p string) bool {
	return strings.HasPrefix(p, "/dev/md/") && PoolName(strings.TrimPrefix(p, "/dev/md/"))
}

// zpool create -o ashift=12 [-O prop=value]… -m <mount> <pool> mirror|raidz1|raidz2|raidz3 <disk>…
func zpoolCreate(a []string) bool {
	if len(a) < 3 || a[0] != "create" || a[1] != "-o" || !zfsCreate[a[2]] {
		return false
	}
	a = a[3:]
	for len(a) >= 2 && a[0] == "-O" {
		if !zfsCreateO[a[1]] {
			return false
		}
		a = a[2:]
	}
	if len(a) < 5 || a[0] != "-m" || !PoolName(a[2]) || strings.ContainsAny(a[2], ".:") || (a[1] != "/"+a[2] && !MountDir(a[1])) {
		return false
	}
	switch a[3] {
	case "mirror", "raidz1", "raidz2", "raidz3":
	default:
		return false
	}
	return allDisks(a[4:], 2)
}

// mdadm --create /dev/md/<name> --run --metadata=1.2 --level=1|5|6|10 --raid-devices=N [--chunk=256K|512K|1M] --uuid=<uuid> <disk>…
func mdCreate(a []string) bool {
	if len(a) < 7 || a[0] != "--create" || !mdDev(a[1]) || a[2] != "--run" || a[3] != "--metadata=1.2" {
		return false
	}
	switch a[4] {
	case "--level=1", "--level=5", "--level=6", "--level=10":
	default:
		return false
	}
	count, ok := strings.CutPrefix(a[5], "--raid-devices=")
	nd, err := strconv.Atoi(count)
	if !ok || err != nil || nd < 2 || nd > 64 {
		return false
	}
	rest := a[6:]
	if len(rest) > 0 && (rest[0] == "--chunk=256K" || rest[0] == "--chunk=512K" || rest[0] == "--chunk=1M") {
		rest = rest[1:]
	}
	if len(rest) < 1 || !strings.HasPrefix(rest[0], "--uuid=") || !mdUUID.MatchString(strings.TrimPrefix(rest[0], "--uuid=")) {
		return false
	}
	return len(rest)-1 == nd && allDisks(rest[1:], 2)
}

// allDisks: at least min whole by-id disks, none twice.
func allDisks(ds []string, min int) bool {
	if len(ds) < min {
		return false
	}
	seen := map[string]bool{}
	for _, d := range ds {
		if !ByIDDisk(d) || seen[d] {
			return false
		}
		seen[d] = true
	}
	return true
}

// MountUnit is the systemd mount unit for a mount point, escaped the way
// systemd-escape --path --suffix=mount does (/mnt/my-pool → mnt-my\x2dpool.mount).
// systemd names it after the resolved path: where /mnt links to /var/mnt,
// /mnt/tank is var-mnt-tank.mount (RealMount).
func MountUnit(dir string) string {
	p := strings.Trim(RealMount(dir), "/")
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c == '/':
			b.WriteByte('-')
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == ':', c == '_', c == '.' && i > 0:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, `\x%02x`, c)
		}
	}
	return b.String() + ".mount"
}

// mountUnitWrite: systemctl start <unit>.mount for a mount point Packrat
// may use, so a FUSE mount (mergerfs) runs under systemd, not packratd.
func mountUnitWrite(args []string) bool {
	if len(args) != 2 || args[0] != "start" || !strings.HasSuffix(args[1], ".mount") {
		return false
	}
	// Undo the escaping and check the result maps back exactly.
	u := strings.TrimSuffix(args[1], ".mount")
	var b strings.Builder
	for i := 0; i < len(u); i++ {
		switch {
		case u[i] == '-':
			b.WriteByte('/')
		case u[i] == '\\' && i+3 < len(u) && u[i+1] == 'x':
			n, err := strconv.ParseUint(u[i+2:i+4], 16, 8)
			if err != nil {
				return false
			}
			b.WriteByte(byte(n))
			i += 3
		default:
			b.WriteByte(u[i])
		}
	}
	dir := ShownMount("/" + b.String())
	return MountDir(dir) && MountUnit(dir) == args[1]
}
