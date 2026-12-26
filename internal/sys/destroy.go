package sys

// Destroying a pool (owner, 2026-12-06). Each shape is exact: a pool by
// its name, an array only as /dev/md/<name>, member partitions and disks
// only by their /dev/disk/by-id name. Which pool and which disks is the
// plan's decision (internal/manage: a managed pool, its own members);
// wipefs (create.go) and umount (pooldisks.go) are shared with the pool
// builder and pool disks.

func destroyWrite(name string, a []string) bool {
	n := len(a)
	switch name {
	case "zpool":
		// zpool destroy <pool>   (never -f: a busy pool stops it)
		if n == 2 && a[0] == "destroy" && PoolName(a[1]) {
			return true
		}
		// zpool labelclear -f <member>: the labels of a destroyed pool
		return n == 3 && a[0] == "labelclear" && a[1] == "-f" && ByIDPath(a[2])
	case "mdadm":
		// mdadm --stop /dev/md/<name> or /dev/mdN
		if n == 2 && a[0] == "--stop" && MDDevice(a[1]) {
			return true
		}
		// mdadm --zero-superblock <member>
		return n == 2 && a[0] == "--zero-superblock" && ByIDPath(a[1])
	}
	return false
}
