package files

// Pools and disks in Files (owner, 2026-12-20): admins open every mounted
// pool at its mount point, and every disk mounted outside a pool (Storage
// › Other: single disks, USB disks), as root. The system disk is never one.
// Their ids are pool/NAME and disk/NAME: share names never hold a "/".

import (
	"context"
	"path"
	"slices"
	"strings"

	"packrat/internal/inventory"
	"packrat/internal/sys"
)

// Kinds of place besides a share (and a remote).
const (
	KindPool = "pool"
	KindDisk = "disk"
)

// MountPlaces lists the mounted pools and the disks mounted outside a pool,
// from the inventory: pools first, each list by name. A pool without a
// mount point (or mounted at /) isn't one; a disk's every mounted
// filesystem is, unless the disk holds the system or is in a pool. Two
// mounts with one name get the disk's name after it.
func MountPlaces(inv *inventory.Inventory) []Place {
	if inv == nil {
		return []Place{}
	}
	out := []Place{}
	seen := map[string]bool{} // mount points
	var pools, disks []Place
	for _, pl := range inv.Pools {
		mp := path.Clean(pl.Mountpoint)
		if !pl.Imported || pl.Mountpoint == "" || mp == "/" || seen[mp] {
			continue
		}
		seen[mp] = true
		pools = append(pools, Place{ID: KindPool + "/" + pl.Name, Name: pl.Name, Kind: KindPool, Root: mp, Pool: pl.Name, Engine: pl.Engine, Snapshots: pl.Engine == "zfs"})
	}
	names := map[string]int{}
	for _, d := range inv.Disks {
		if d.System || (d.Usage != nil && d.Usage.Engine != "filesystem") {
			continue
		}
		for _, p := range d.Partitions {
			for _, mp := range p.Mountpoints {
				if !strings.HasPrefix(mp, "/") || mp == "/" {
					continue // [SWAP]
				}
				mp = path.Clean(mp)
				if seen[mp] {
					continue
				}
				seen[mp] = true
				name := path.Base(mp)
				names[name]++
				disks = append(disks, Place{Name: name, Kind: KindDisk, Root: mp, Pool: d.Name, Engine: p.FSType})
			}
		}
	}
	for i := range disks {
		if names[disks[i].Name] > 1 {
			disks[i].Name += "-" + disks[i].Pool
		}
		disks[i].ID = KindDisk + "/" + disks[i].Name
	}
	byName := func(a, b Place) int { return strings.Compare(a.Name, b.Name) }
	slices.SortFunc(pools, byName)
	slices.SortFunc(disks, byName)
	return append(append(out, pools...), disks...)
}

// IsMountID says whether a place id names a pool or a disk.
func IsMountID(id string) bool {
	return strings.HasPrefix(id, KindPool+"/") || strings.HasPrefix(id, KindDisk+"/")
}

// Mounts returns the pools and disks who may open: all of them for an
// admin, none for a share user. Each says whether it's mounted read-only
// (then CanWrite is false).
func (m *Manager) Mounts(ctx context.Context, who Who) ([]Place, error) {
	if !who.Admin || m.MountList == nil {
		return []Place{}, nil
	}
	ps, err := m.MountList(ctx)
	if err != nil {
		return nil, err
	}
	mi := m.mountinfo()
	for i := range ps {
		ps[i].MountReadOnly = mountReadOnly(mi, ps[i].Root)
		ps[i].CanWrite = !ps[i].MountReadOnly
	}
	return ps, nil
}

// DiskAt finds the disk mounted outside a pool, under /mnt, /srv or
// /media, whose mount point holds p (a single disk: owner, 2026-12-22).
func DiskAt(inv *inventory.Inventory, p string) (Place, bool) {
	p = path.Clean(p)
	var best Place
	for _, d := range MountPlaces(inv) {
		if d.Kind == KindDisk && sys.MountDir(d.Root) && (p == d.Root || strings.HasPrefix(p, d.Root+"/")) && len(d.Root) > len(best.Root) {
			best = d
		}
	}
	return best, best.Root != ""
}

// mountReadOnly reports whether the mount at dir is read-only, from
// /proc/self/mountinfo: its sixth field, the mount's own options. The
// last mount at dir is the one seen there.
func mountReadOnly(mountinfo []byte, dir string) bool {
	ro := false
	for _, line := range strings.Split(string(mountinfo), "\n") {
		f := strings.Fields(line)
		if len(f) < 6 || unescapeMount(f[4]) != dir {
			continue
		}
		ro = slices.Contains(strings.Split(f[5], ","), "ro")
	}
	return ro
}

// ShareAt finds the share whose folder holds rel, a path in a pool or
// disk p (the deepest one), and rel as a path in that share. A delete
// there goes to the share's recycle bin, as it does from the share.
func (m *Manager) ShareAt(ctx context.Context, p Place, rel string) (Place, string, bool) {
	if p.Kind != KindPool && p.Kind != KindDisk {
		return Place{}, "", false
	}
	shares, err := m.Places(ctx)
	if err != nil {
		return Place{}, "", false
	}
	full := path.Join(path.Clean(p.Root), path.Clean("/"+rel))
	var best Place
	for _, s := range shares {
		root := path.Clean(s.Root)
		// inside the share's folder: the folder itself is the pool's
		if strings.HasPrefix(full, root+"/") && len(root) > len(path.Clean(best.Root)) {
			best = s
		}
	}
	if best.Name == "" {
		return Place{}, "", false
	}
	return best, strings.TrimPrefix(full, path.Clean(best.Root)+"/"), true
}
