package sys

import (
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Btrfs (Phase 6): reading a mounted filesystem by its mountpoint.
//
//	btrfs filesystem show [--raw] PATH
//	btrfs filesystem usage -b PATH
//	btrfs device stats PATH
//	btrfs scrub status -R PATH
//	btrfs subvolume list -p -u -q -R PATH
//	btrfs subvolume list -r PATH

// btrfsPath is an absolute, clean path (a mountpoint).
func btrfsPath(p string) bool {
	return strings.HasPrefix(p, "/") && filepath.Clean(p) == p && !strings.ContainsAny(p, "\x00\n")
}

func btrfsRead(args []string) bool {
	n := len(args)
	// btrfs property get PATH compression (a subvolume's own compression)
	if n == 4 && args[0] == "property" && args[1] == "get" && btrfsPath(args[2]) && args[3] == "compression" {
		return true
	}
	if n == 0 || !btrfsPath(args[n-1]) {
		return false
	}
	head := args[:n-1]
	for _, shape := range [][]string{
		{"filesystem", "usage", "-b"},
		{"device", "stats"},
		{"scrub", "status", "-R"},
		{"subvolume", "list", "-p", "-u", "-q", "-R"},
		{"subvolume", "list", "-r"},
		{"subvolume", "list", "-s"},
		{"scrub", "status"},
	} {
		if slices.Equal(head, shape) {
			return true
		}
	}
	return false
}

var reFSUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// FSUUID reports a filesystem UUID (lowercase, as blkid prints it).
func FSUUID(s string) bool { return reFSUUID.MatchString(s) }

// BtrfsUUIDPath is /dev/disk/by-uuid/<uuid>: one stable path for a
// multi-device Btrfs filesystem, whichever device udev links it to.
func BtrfsUUIDPath(p string) bool {
	u, ok := strings.CutPrefix(p, "/dev/disk/by-uuid/")
	return ok && FSUUID(u)
}

// btrfsWrite: start and cancel a scrub (maintenance), and the quick
// steps of adding and replacing a device (Phase 6):
//
//	btrfs device add <disk>-part1 <mount>        (never -f)
//	btrfs filesystem resize <devid>:max <mount>  (a larger replacement)
//	btrfs filesystem resize max <mount>          (the array under it grew)
//
// Pools are changed only where Packrat mounts them (MountDir), so the
// system's own Btrfs (/, /home on Fedora) is never touched.
func btrfsWrite(args []string) bool {
	n := len(args)
	switch {
	case n == 3 && args[0] == "scrub" && (args[1] == "start" || args[1] == "cancel") && btrfsPath(args[2]):
		return true
	case n == 4 && args[0] == "device" && args[1] == "add" && byIDPart.MatchString(args[2]) && MountDir(args[3]):
		return true
	case n == 4 && args[0] == "filesystem" && args[1] == "resize" && (args[2] == "max" || devidMax.MatchString(args[2])) && MountDir(args[3]):
		return true
	}
	return subvolWrite(args)
}

// btrfsCompression are the values Packrat sets as a subvolume's
// compression property ("" drops it: the mount option applies).
var btrfsCompression = map[string]bool{"": true, "none": true, "zstd:1": true, "zstd:3": true, "lzo": true}

// subvolWrite: subvolumes and snapshots (Phase 6, BtrfsSubvolumes.dc.html),
// only inside pools Packrat mounts (MountDir):
//
//	btrfs subvolume create PATH
//	btrfs subvolume snapshot -r PATH <pool>/.snapshots/…   (read-only, into .snapshots)
//	btrfs subvolume delete PATH
//	btrfs property set PATH compression none|zstd:1|zstd:3|lzo|""
//	btrfs property set PATH ro true|false
func subvolWrite(a []string) bool {
	n := len(a)
	switch {
	case n == 3 && a[0] == "subvolume" && (a[1] == "create" || a[1] == "delete") && MountDir(a[2]) && path.Base(a[2]) != ".snapshots":
		return true
	case n == 5 && a[0] == "subvolume" && a[1] == "snapshot" && a[2] == "-r" && MountDir(a[3]) && MountDir(a[4]) && strings.Contains(a[4], "/.snapshots/"):
		return true
	case n == 5 && a[0] == "property" && a[1] == "set" && MountDir(a[2]) && a[3] == "compression" && btrfsCompression[a[4]]:
		return true
	case n == 5 && a[0] == "property" && a[1] == "set" && MountDir(a[2]) && a[3] == "ro" && (a[4] == "true" || a[4] == "false"):
		return true
	}
	return false
}

// SamePool: two paths under the same mount directory (/mnt/vault/a and
// /mnt/vault/b), so a rename never moves files between pools.
func SamePool(a, b string) bool {
	sa, sb := strings.Split(a, "/"), strings.Split(b, "/")
	return len(sa) > 3 && len(sb) > 3 && sa[1] == sb[1] && sa[2] == sb[2]
}

var (
	devid    = regexp.MustCompile(`^[1-9][0-9]{0,4}$`)
	devidMax = regexp.MustCompile(`^[1-9][0-9]{0,4}:max$`)
)

// BtrfsJobCommand: the long Btrfs steps a disk job runs in a unit.
//
//	btrfs balance start --full-balance <mount>                    (spread data onto an added disk)
//	btrfs balance start -dconvert=raid1 -mconvert=raid1 <mount>   (single → raid1)
//	btrfs replace start -B [-r] <devid> <disk>-part1 <mount>
//	btrfs device remove <devid>|missing <mount>
func BtrfsJobCommand(c []string) bool {
	n := len(c)
	if n < 4 || c[0] != "btrfs" || !MountDir(c[n-1]) {
		return false
	}
	a := c[1 : n-1]
	switch {
	case len(a) == 3 && a[0] == "balance" && a[1] == "start" && a[2] == "--full-balance":
		return true
	case len(a) == 4 && a[0] == "balance" && a[1] == "start" && a[2] == "-dconvert=raid1" && a[3] == "-mconvert=raid1":
		return true
	case (len(a) == 5 || len(a) == 6) && a[0] == "replace" && a[1] == "start" && a[2] == "-B":
		r := a[3:]
		if len(r) == 3 {
			if r[0] != "-r" {
				return false
			}
			r = r[1:]
		}
		return devid.MatchString(r[0]) && byIDPart.MatchString(r[1])
	case len(a) == 3 && a[0] == "device" && a[1] == "remove" && (devid.MatchString(a[2]) || a[2] == "missing"):
		return true
	}
	return false
}
