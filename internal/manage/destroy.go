package manage

// Destroying a pool (owner, 2026-12-06; PoolDestroy.dc.html). Any engine.
// The plan first stops and removes what uses the pool (its Packrat shares,
// the stacks on it or mounting it, snapshot and backup plans, sync jobs,
// its maintenance), then takes the pool apart, forgets it, and, when asked,
// wipes its disks. Nothing is undone after a failure: the plan stops there
// and the summary says what took effect and what is left.

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/datasets"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/schedule"
	"packrat/internal/shares"
	"packrat/internal/sys"
)

var stampRe = regexp.MustCompile(`\.[0-9]{8}-[0-9]{6}`)

// Use is something that uses a pool, and what destroying it does to it.
type Use struct {
	Kind   string `json:"kind"` // share, stack, snapshots, backup, sync, maintenance, open
	Name   string `json:"name"`
	Detail string `json:"detail,omitempty"`
	Action string `json:"action"`
}

// PlanDisk is one of a pool's disks, as the destroy plan shows it.
type PlanDisk struct {
	Name   string `json:"name"`
	ByID   string `json:"by_id,omitempty"`
	Model  string `json:"model,omitempty"`
	Serial string `json:"serial,omitempty"`
	Role   string `json:"role,omitempty"`
	// Whole: the whole disk is wiped (every partition on it is the
	// pool's); false: only the pool's partitions are.
	Whole bool `json:"whole"`
}

// destroyCtx is what planDestroy works out about the pool.
type destroyCtx struct {
	p      inventory.Pool
	me     config.ManagedPool
	mounts []string            // where the pool and its parts are mounted (unmounted, in order)
	boot   []string            // where its boot entries may point (dropped from fstab)
	fsName string              // an array's Btrfs filesystem: its name as a pool of its own, if no other pool has it
	old    *config.ManagedPool // and its record from then (Phase 15)
	inv    *inventory.Inventory
}

func (m *Manager) planDestroy(ctx context.Context, o Options, inv *inventory.Inventory, managed []config.ManagedPool) (*Plan, error) {
	// the pool as it runs now, matched to its record the way the disk
	// actions do (an mdadm array by UUID: it may run as md127)
	p, me, err := m.poolFor(inv, managed, o.Pool)
	if err != nil {
		if strings.Contains(err.Error(), "not a pool of its own") {
			return nil, err
		}
		for i := range managed {
			if managed[i].ID == o.Pool || managed[i].Name == o.Pool {
				return nil, inputErr("%s isn't running on this system (not imported, assembled or mounted): Packrat destroys only a pool it can see whole. If a destroy stopped after the pool was taken apart, finish with pkr pool unmanage %s (Stop managing)", managed[i].Name, managed[i].Name)
			}
		}
		if strings.Contains(err.Error(), "not managed") {
			return nil, inputErr("%s is not managed by Packrat: only pools Packrat manages can be destroyed (adopt it first)", o.Pool)
		}
		return nil, err
	}
	if !p.Imported {
		return nil, inputErr("%s isn't running on this system (not imported, assembled or mounted): Packrat destroys only a pool it can see whole", me.Name)
	}
	if b, err := m.busy(me.ID); err != nil {
		return nil, err
	} else if b != "" {
		return nil, inputErr("%s is running for %s. Cancel it on the Jobs page (or let it finish) first", b, me.Name)
	}
	live := m.liveMounts(ctx)
	// the exact member partitions, each checked to be the pool's (#129, #130)
	ms, err := destroyMembers(p, inv, me)
	if err != nil {
		return nil, err
	}
	mounts, boot := poolMounts(p, me, ms, live)
	d := &destroyCtx{p: p, me: *me, mounts: mounts, boot: boot, fsName: p.FSName(), old: oldBtrfsRecord(p, managed), inv: inv}
	if slices.ContainsFunc(inv.Pools, func(x inventory.Pool) bool { return x.ID != p.ID && x.Name == d.fsName }) {
		d.fsName = ""
	}
	pl := &Plan{Action: "destroy", Pool: me.ID, Name: me.Name, Engine: me.Engine, Record: *me, RunsCommands: true,
		Schedules: []schedule.Entry{}, Lost: []inventory.Fact{}, Uses: []Use{}, Disks: []PlanDisk{},
		stamp: m.now().UTC().Format("20060102-150405")}
	pl.Pkr = "pkr pool destroy " + me.Name
	if o.WipeDisks {
		pl.Pkr += " --wipe-disks"
	}

	m.destroyLost(ctx, pl, d)
	disksOf := destroyDisks(pl, d, inv, ms)
	if len(disksOf) == 0 {
		return nil, inputErr("Packrat can't tell which disks %s is on, so it won't destroy it", me.Name)
	}

	// 1. What uses it: shares, stacks, settings. Each becomes a step.
	settled := m.destroyUses(ctx, pl, d)
	// 2. Open files Packrat can't close stop the plan here.
	m.destroyOpen(ctx, pl, d, settled)

	// 3. The boot files first, so nothing is left to write once the pool
	// is taken apart (#132); if taking it apart fails, they're put back.
	reload, initramfs := m.destroyFiles(pl, d)

	// 4. Take the pool apart. Only what's mounted now is unmounted, so a
	// destroy that stopped halfway can be run again to finish.
	mounted := func(mp string) bool {
		if live == nil {
			return true
		}
		_, ok := live[mp]
		return ok
	}
	var tear []Op
	switch me.Engine {
	case "zfs":
		tear = append(tear, Op{Kind: "run", Cmd: []string{"zpool", "destroy", p.Name}, Why: "Destroy the pool and everything in it"})
	case "mdadm":
		for _, mp := range d.mounts { // on Btrfs, subvolumes mounted on their own first
			if !mounted(mp) {
				continue
			}
			if err := umountable(mp); err != nil {
				return nil, err
			}
			tear = append(tear, Op{Kind: "run", Cmd: []string{"umount", mp}, Why: "Unmount the filesystem"})
		}
		tear = append(tear, Op{Kind: "run", Cmd: []string{"mdadm", "--stop", m.mdStopDevice(p, me)}, Why: "Stop the array"})
	case "snapraid", "btrfs":
		// SnapRAID: the pooled mount, then each disk's; Btrfs: subvolumes
		// mounted on their own, then the filesystem
		for _, mp := range d.mounts {
			if !mounted(mp) {
				continue
			}
			if err := umountable(mp); err != nil {
				return nil, err
			}
			tear = append(tear, Op{Kind: "run", Cmd: []string{"umount", mp}, Why: "Unmount " + mp})
		}
	default:
		return nil, inputErr("destroying %s pools isn't supported", me.Engine)
	}
	for i := range tear {
		tear[i].teardown = true
	}
	if len(tear) > 0 {
		tear[len(tear)-1].last = true
	}
	pl.Ops = append(pl.Ops, tear...)

	// 5. Forget it at once: from here on the pool is gone, and Packrat
	// never points at a pool that no longer exists.
	if d.old != nil {
		pl.Ops = append(pl.Ops, Op{Kind: "config", Path: m.Store.Dir + "/pools.toml", remove: d.old.ID, Why: "Forget the filesystem's own record",
			Diff: []string{"- [[pool]] name = " + strconv.Quote(d.old.Name) + `  engine = "btrfs"`}})
	}
	pl.Ops = append(pl.Ops, Op{Kind: "config", Path: m.Store.Dir + "/pools.toml", remove: me.ID, Why: "Forget the pool",
		Diff: []string{fmt.Sprintf(`- [[pool]] name = %q  engine = %q  how = %q`, me.Name, me.Engine, me.How)}})
	if reload {
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"systemctl", "daemon-reload"}, Why: "Let systemd see the new fstab"})
	}
	if initramfs {
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: m.Platform.InitramfsCmd(), Why: "Rebuild the initramfs without the array"})
	}

	// 6. Wipe the disks, if asked.
	if o.WipeDisks {
		m.destroyWipe(pl, d, disksOf)
		if len(ms.gone) > 0 {
			pl.Notes = append(pl.Notes, "The attached disks are wiped: the pool builder offers them as blank disks.")
			pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s's %s %s not attached, so %s not wiped: it keeps its filesystem. Attach it before destroying to wipe it too.", me.Name, strings.Join(ms.gone, ", "), plural(len(ms.gone), "is", "are"), plural(len(ms.gone), "it is", "they are")))
		} else {
			pl.Notes = append(pl.Notes, "The disks are wiped: the pool builder offers them as blank disks.")
		}
	} else {
		pl.Notes = append(pl.Notes, map[string]string{
			"zfs":      "The disks aren't wiped: they keep their ZFS labels (zpool import -D could still find the destroyed pool until something overwrites them). The pool builder asks you to type each one's serial before it erases it.",
			"snapraid": "The disks aren't wiped: each keeps its filesystem, and each data disk its files. The pool builder asks you to type each one's serial before it erases it.",
			"mdadm":    "The disks aren't wiped: they keep their superblocks, so the array shows under Import and could be assembled again, and the pool builder doesn't offer them. To use them for something else later, import it and destroy it with wipe on.",
			"btrfs":    "The disks aren't wiped: they keep the Btrfs filesystem, so it shows under Import and could be mounted again, and the pool builder doesn't offer them. To use them for something else later, import it and destroy it with wipe on.",
		}[me.Engine])
	}
	pl.Text = text(pl.Ops)
	return pl, nil
}

// liveMounts maps what's mounted now to its source (nil when it can't
// tell: then every mount point is unmounted, and one that isn't fails).
func (m *Manager) liveMounts(ctx context.Context) map[string]string {
	out, err := m.Host.Run(ctx, "findmnt", "-rn", "-o", "TARGET,SOURCE")
	if err != nil {
		return nil
	}
	live := map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		src := ""
		if len(f) > 1 {
			src = unescapeMount(f[1])
		}
		live[sys.ShownMount(path.Clean(unescapeMount(f[0])))] = src
	}
	return live
}

var mdKernelName = regexp.MustCompile(`^md[0-9]{1,4}$`)

// mdStopDevice names a running array for mdadm --stop: /dev/md/<name> when
// that link exists (by its record's name or the name it runs under),
// else its kernel device (/dev/md127).
func (m *Manager) mdStopDevice(p inventory.Pool, me *config.ManagedPool) string {
	kernel := p.MDName()
	for _, n := range []string{me.Name, p.Name} {
		if sys.PoolName(n) {
			if _, err := m.Host.ModTime("/dev/md/" + n); err == nil {
				return "/dev/md/" + n
			}
		}
	}
	if mdKernelName.MatchString(kernel) {
		return "/dev/" + kernel
	}
	return "/dev/md/" + me.Name
}

// umountable refuses a mount Packrat may not unmount (outside /mnt, /srv
// and /media: a system folder, never touched).
func umountable(mp string) error {
	if !sys.MountDir(mp) {
		return inputErr("it's mounted at %s, outside /mnt, /srv and /media, where Packrat never unmounts anything: unmount it yourself first, then destroy it", mp)
	}
	return nil
}

// memberSet is the pool's member partitions, found exactly.
type memberSet struct {
	order []string            // disk names, in the pool's order
	role  map[string]string   // disk → its role in the pool
	parts map[string][]string // disk → its member partitions (by-id), or the disk itself
	devs  []string            // the members' device paths (/dev/sdb1)
	mnts  []string            // SnapRAID: where each member's filesystem is mounted
	gone  []string            // SnapRAID: recorded members not attached (not wiped)
}

// destroyMembers finds each member's partition: ZFS and mdadm by the
// device the engine names (a whole-disk member: its zfs_member partition,
// or the raw disk); Btrfs by its device, with the filesystem's UUID; a
// SnapRAID member by the filesystem its path is on, which must be the
// one Packrat recorded for that mount point. Nothing else on the disk
// counts (#129); a filesystem that can't be shown to be the pool's
// stops the plan (#130).
func destroyMembers(p inventory.Pool, inv *inventory.Inventory, me *config.ManagedPool) (*memberSet, error) {
	ms := &memberSet{role: map[string]string{}, parts: map[string][]string{}}
	addPart := func(disk, byID string) {
		if !slices.Contains(ms.parts[disk], byID) {
			ms.parts[disk] = append(ms.parts[disk], byID)
		}
	}
	for _, mb := range p.Members {
		if mb.Disk == "" {
			continue
		}
		var dk *disks.Disk
		for i := range inv.Disks {
			if inv.Disks[i].Name == mb.Disk {
				dk = &inv.Disks[i]
			}
		}
		if dk == nil || !sys.ByIDDisk(dk.ByID) {
			continue
		}
		if _, seen := ms.parts[dk.Name]; !seen {
			ms.order = append(ms.order, dk.Name)
			role := mb.Role
			if mb.Group != "" && mb.Group != mb.Role {
				role = mb.Group
			}
			ms.role[dk.Name] = role
			ms.parts[dk.Name] = []string{}
		}
		base := path.Base(mb.Device)
		switch p.Engine {
		case "snapraid":
			// the partition whose mount holds the member's path
			dir := path.Clean(mb.Device)
			if mb.Role == "parity" {
				dir = path.Dir(dir)
			}
			var best *disks.Partition
			bestMp := ""
			for i := range dk.Partitions {
				pt := &dk.Partitions[i]
				for _, mp := range pt.Mountpoints {
					mp = path.Clean(mp)
					if (dir == mp || strings.HasPrefix(dir, mp+"/")) && len(mp) > len(bestMp) {
						best, bestMp = pt, mp
					}
				}
			}
			if best == nil && recordedAt(me, dir) != nil {
				continue // not mounted (a stopped destroy unmounted it): found by its recorded UUID below (#139)
			}
			if best == nil || best.ByID == "" {
				return nil, inputErr("Packrat can't tell which filesystem holds %s's %s (%s), so it won't destroy it", p.Name, mb.Group, mb.Device)
			}
			var rec *config.PoolDisk
			for i := range me.Disks {
				if path.Clean(me.Disks[i].Dir) == bestMp {
					rec = &me.Disks[i]
				}
			}
			switch {
			case rec == nil || rec.UUID == "":
				return nil, inputErr("Packrat has no record of which filesystem belongs at %s, so it can't tell the one mounted there is %s's: stop managing %s and adopt it again (that records its disks), then destroy it", bestMp, p.Name, me.Name)
			case !strings.EqualFold(rec.UUID, best.UUID):
				return nil, inputErr("the filesystem mounted at %s (UUID %s, on %s) isn't the one Packrat recorded for %s's %s (UUID %s): it may be another disk. Unmount it or put the right disk back, then destroy %s", bestMp, orNone(best.UUID), dk.Name, me.Name, orNone(rec.Label), rec.UUID, me.Name)
			}
			addPart(dk.Name, best.ByID)
			ms.devs = append(ms.devs, best.Path)
			for _, mp := range best.Mountpoints {
				if mp = path.Clean(mp); !slices.Contains(ms.mnts, mp) {
					ms.mnts = append(ms.mnts, mp)
				}
			}
		default:
			// A whole-disk member (zpool status names the disk, though ZFS
			// partitioned it; an mdadm array on a raw disk): for ZFS its
			// zfs_member partitions, for mdadm the disk itself.
			//
			// A pool made elsewhere (Proxmox; disks behind a RAID card in
			// HBA mode) may name the disk by another by-id link than the
			// one Packrat keeps (scsi-3<wwn>, ata-MODEL_SERIAL for
			// wwn-0x<wwn>). The inventory already found the disk behind
			// it, so such a link means the whole disk, or with -partN that
			// partition of it.
			isPart := slices.ContainsFunc(dk.Partitions, func(pt disks.Partition) bool { return pt.Name == base })
			otherLink := strings.HasPrefix(mb.Device, "/dev/disk/by-id/") || strings.Contains(base, "-")
			linkPart := partNo(base)
			if base == dk.Name || base == path.Base(dk.ByID) || (otherLink && !isPart && linkPart == "") {
				if p.Engine == "zfs" {
					pt, err := zfsWholeDiskMember(p, dk)
					if err != nil {
						return nil, err
					}
					if pt != nil {
						addPart(dk.Name, pt.ByID)
					}
				}
				if p.Engine == "mdadm" && len(dk.Partitions) == 0 {
					addPart(dk.Name, dk.ByID)
					ms.devs = append(ms.devs, "/dev/"+dk.Name)
				}
			}
			for _, pt := range dk.Partitions {
				same := pt.Name == base || strings.HasSuffix(mb.Device, path.Base(pt.ByID))
				if !same && otherLink && linkPart != "" && linkPart == ptNo(dk, pt) {
					// another link to this partition: for ZFS only a ZFS member
					same = p.Engine != "zfs" || pt.FSType == "zfs_member"
				}
				if pt.ByID == "" || !same {
					continue
				}
				if p.Engine == "zfs" && pt.FSType == "zfs_member" && zfsOwner(p, pt) == zfsOther {
					return nil, inputErr("%s on %s holds the ZFS pool %s, not %s, so Packrat won't destroy it", pt.Name, dk.Name, zfsName(pt), p.Name)
				}
				if p.Engine == "btrfs" && p.UUID != "" && pt.UUID != "" && !strings.EqualFold(pt.UUID, p.UUID) {
					return nil, inputErr("%s on %s isn't part of %s's Btrfs filesystem (UUID %s, expected %s), so Packrat won't destroy it", pt.Name, dk.Name, me.Name, pt.UUID, p.UUID)
				}
				addPart(dk.Name, pt.ByID)
				ms.devs = append(ms.devs, orStr(pt.Path, "/dev/"+pt.Name))
			}
		}
	}
	if p.Engine == "snapraid" && me != nil {
		if err := unmountedMembers(ms, p, inv, me); err != nil {
			return nil, err
		}
	}
	return ms, nil
}

// Whose a zfs_member partition is, by the label blkid read from it: the
// pool's name, and its GUID when both sides know it.
const (
	zfsMine = iota
	zfsOther
	zfsUnknown
)

func zfsOwner(p inventory.Pool, pt disks.Partition) int {
	switch {
	case pt.Label == "":
		return zfsUnknown
	case pt.Label != p.Name:
		return zfsOther
	case p.UUID != "" && pt.UUID != "" && !strings.EqualFold(pt.UUID, p.UUID):
		return zfsOther // another pool by that name
	}
	return zfsMine
}

func zfsName(pt disks.Partition) string {
	if pt.Label == "" {
		return "(unnamed)"
	}
	return pt.Label
}

// zfsWholeDiskMember (#316): zpool status names the disk, so the member
// is the one zfs_member partition on it that belongs to the pool. A
// partition of another pool is left alone; a disk where Packrat can't
// tell which partition is the pool's (two of them, or one without a
// pool label beside others) stops the plan. Nil: no ZFS partition on
// the disk at all.
func zfsWholeDiskMember(p inventory.Pool, dk *disks.Disk) (*disks.Partition, error) {
	var mine, other, unknown []*disks.Partition
	for i := range dk.Partitions {
		pt := &dk.Partitions[i]
		if pt.FSType != "zfs_member" {
			continue
		}
		switch zfsOwner(p, *pt) {
		case zfsMine:
			mine = append(mine, pt)
		case zfsOther:
			other = append(other, pt)
		default:
			unknown = append(unknown, pt)
		}
	}
	names := func(pts []*disks.Partition) string {
		var ns []string
		for _, pt := range pts {
			ns = append(ns, pt.Name+" ("+zfsName(*pt)+")")
		}
		return strings.Join(ns, ", ")
	}
	switch {
	case len(mine)+len(unknown) == 0 && len(other) > 0:
		return nil, inputErr("ZFS names %s as part of %s, but its ZFS partitions belong to other pools: %s. Packrat won't destroy %s until it can tell which partition is the pool's", dk.Name, p.Name, names(other), p.Name)
	case len(mine)+len(unknown) == 0:
		return nil, nil
	case len(mine)+len(unknown) > 1 || (len(unknown) == 1 && len(other) > 0):
		return nil, inputErr("%s has several ZFS partitions (%s), and Packrat can't tell which one is %s's, so it won't destroy %s", dk.Name, names(append(append(mine, unknown...), other...)), p.Name, p.Name)
	}
	pt := append(mine, unknown...)[0]
	if pt.ByID == "" {
		return nil, nil
	}
	return pt, nil
}

// recordedAt is the SnapRAID disk Packrat recorded at mount point dir.
func recordedAt(me *config.ManagedPool, dir string) *config.PoolDisk {
	if me == nil {
		return nil
	}
	for i := range me.Disks {
		if path.Clean(me.Disks[i].Dir) == path.Clean(dir) && me.Disks[i].UUID != "" {
			return &me.Disks[i]
		}
	}
	return nil
}

// unmountedMembers (#139): a recorded SnapRAID disk that isn't mounted
// (a destroy that stopped part-way unmounted it) is found by the
// filesystem UUID Packrat recorded, so wiping still covers it. Two
// partitions with that UUID stop the plan; none means the disk isn't
// attached, and the plan says it isn't wiped.
func unmountedMembers(ms *memberSet, p inventory.Pool, inv *inventory.Inventory, me *config.ManagedPool) error {
	for _, pd := range me.Disks {
		if pd.UUID == "" || slices.Contains(ms.mnts, path.Clean(pd.Dir)) {
			continue
		}
		type hit struct {
			dk *disks.Disk
			pt *disks.Partition
		}
		var hits []hit
		for i := range inv.Disks {
			dk := &inv.Disks[i]
			for j := range dk.Partitions {
				if pt := &dk.Partitions[j]; strings.EqualFold(pt.UUID, pd.UUID) {
					hits = append(hits, hit{dk, pt})
				}
			}
		}
		switch {
		case len(hits) == 0:
			ms.gone = append(ms.gone, orStr(pd.Label, pd.Dir))
			continue
		case len(hits) > 1:
			return inputErr("two filesystems have the UUID Packrat recorded for %s's %s (%s), so it can't tell which one is the pool's: detach the copy, then destroy %s", me.Name, orStr(pd.Label, pd.Dir), pd.UUID, me.Name)
		}
		h := hits[0]
		if len(h.pt.Mountpoints) > 0 {
			return inputErr("%s's %s (UUID %s) is mounted at %s, not at %s where Packrat recorded it: unmount it, then destroy %s", me.Name, orStr(pd.Label, pd.Dir), pd.UUID, h.pt.Mountpoints[0], pd.Dir, me.Name)
		}
		if !sys.ByIDDisk(h.dk.ByID) || h.pt.ByID == "" {
			return inputErr("Packrat can't find a stable /dev/disk/by-id path for %s's %s (UUID %s), so it won't destroy it", me.Name, orStr(pd.Label, pd.Dir), pd.UUID)
		}
		if _, seen := ms.parts[h.dk.Name]; !seen {
			ms.order = append(ms.order, h.dk.Name)
			ms.role[h.dk.Name] = orStr(pd.Label, "data")
			ms.parts[h.dk.Name] = []string{}
		}
		if !slices.Contains(ms.parts[h.dk.Name], h.pt.ByID) {
			ms.parts[h.dk.Name] = append(ms.parts[h.dk.Name], h.pt.ByID)
			ms.devs = append(ms.devs, orStr(h.pt.Path, "/dev/"+h.pt.Name))
		}
	}
	return nil
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// poolMounts lists where a pool is mounted (what's unmounted), and where
// its boot entries may point (what's dropped from fstab): ZFS datasets;
// an mdadm array's mount; a SnapRAID pool's mergerfs mount, then each
// member's filesystem; a Btrfs filesystem's subvolumes mounted on their
// own, then its main mount (#131).
func poolMounts(p inventory.Pool, me *config.ManagedPool, ms *memberSet, live map[string]string) (mounts, boot []string) {
	add := func(to *[]string, mp string) {
		mp = path.Clean(mp)
		if mp != "" && mp != "." && mp != "/" && !slices.Contains(*to, mp) {
			*to = append(*to, mp)
		}
	}
	switch p.Engine {
	case "zfs":
		for _, ds := range p.Datasets {
			if ds.Type == "filesystem" && strings.HasPrefix(ds.Mountpoint, "/") {
				add(&mounts, ds.Mountpoint)
			}
		}
	case "snapraid":
		if p.Mountpoint != "" {
			add(&mounts, p.Mountpoint)
		}
		for _, mp := range ms.mnts {
			add(&mounts, mp)
		}
		boot = slices.Clone(mounts)
		for _, pd := range me.Disks {
			add(&boot, pd.Dir) // a recorded disk's fstab line, mounted or not
		}
		return mounts, boot
	case "btrfs":
		// every mount of the filesystem's devices: findmnt shows a
		// subvolume mounted on its own as /dev/sdb1[/projects]
		var others []string
		for t, src := range live {
			dev, _, _ := strings.Cut(src, "[")
			if slices.Contains(ms.devs, dev) && t != path.Clean(p.Mountpoint) {
				others = append(others, t)
			}
		}
		sort.Sort(sort.Reverse(sort.StringSlice(others))) // nested ones first
		for _, t := range others {
			add(&mounts, t)
		}
		if p.Mountpoint != "" {
			add(&mounts, p.Mountpoint)
		}
	default:
		if p.Btrfs() {
			var others []string
			for t, src := range live {
				if dev, _, _ := strings.Cut(src, "["); dev == "/dev/"+p.MDName() && t != path.Clean(p.Mountpoint) {
					others = append(others, t)
				}
			}
			sort.Sort(sort.Reverse(sort.StringSlice(others))) // nested ones first
			for _, t := range others {
				add(&mounts, t)
			}
		}
		if p.Mountpoint != "" {
			add(&mounts, p.Mountpoint)
		}
	}
	boot = slices.Clone(mounts)
	// not mounted now (it failed at boot, or someone unmounted it), but this
	// is where it belongs: its fstab line and what uses it there count too
	if p.Engine != "zfs" && me.Mount != "" {
		if _, other := live[path.Clean(me.Mount)]; !other {
			add(&boot, me.Mount)
		}
	}
	return mounts, boot
}

// under: p is one of dirs or inside one.
func under(p string, dirs []string) bool {
	if !strings.HasPrefix(p, "/") {
		return false
	}
	p = path.Clean(p)
	for _, d := range dirs {
		if p == d || strings.HasPrefix(p, d+"/") {
			return true
		}
	}
	return false
}

// destroyLost fills in what will be lost.
func (m *Manager) destroyLost(ctx context.Context, pl *Plan, d *destroyCtx) {
	p := d.p
	add := func(k, v string) { pl.Lost = append(pl.Lost, inventory.Fact{Label: k, Value: v}) }
	if p.UsedBytes > 0 {
		add("Data", human(p.UsedBytes))
	}
	switch p.Engine {
	case "zfs":
		var fs, vols []string
		for _, ds := range p.Datasets {
			if ds.Type == "volume" {
				vols = append(vols, strings.TrimPrefix(ds.Name, p.Name+"/")+" ("+human(ds.VolSize)+")")
			} else if ds.Name != p.Name {
				fs = append(fs, strings.TrimPrefix(ds.Name, p.Name+"/"))
			}
		}
		add("Datasets", fmt.Sprintf("%d: %s", len(fs)+1, short(append([]string{p.Name}, fs...), 8)))
		if len(vols) > 0 {
			add("Volumes", fmt.Sprintf("%d %s: %s", len(vols), plural(len(vols), "zvol", "zvols"), short(vols, 6)))
		}
		if out, err := m.Host.Run(ctx, "zfs", "list", "-Hp", "-t", "snapshot", "-r", "-o", "name,creation", p.Name); err == nil {
			n, oldest := 0, int64(0)
			for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				f := strings.Fields(l)
				if len(f) < 2 {
					continue
				}
				n++
				if t, err := strconv.ParseInt(f[1], 10, 64); err == nil && (oldest == 0 || t < oldest) {
					oldest = t
				}
			}
			if n > 0 {
				add("Snapshots", fmt.Sprintf("%d, the oldest from %s", n, time.Unix(oldest, 0).UTC().Format("2006-01-02")))
			} else {
				add("Snapshots", "none")
			}
		}
	case "mdadm":
		v := "/dev/" + p.MDName() + ", " + p.Layout
		if p.UUID != "" {
			v += ", UUID " + p.UUID
		}
		add("Array", v)
		if p.Btrfs() {
			m.lostSubvols(ctx, p, add)
		}
	case "snapraid":
		data, parity := 0, 0
		for _, mb := range p.Members {
			if mb.Role == "data" {
				data++
			} else if mb.Role == "parity" {
				parity++
			}
		}
		add("Disks", fmt.Sprintf("%d data, %d parity", data, parity))
		add("SnapRAID", "/etc/snapraid.conf and the content files")
	case "btrfs":
		m.lostSubvols(ctx, p, add)
	}
}

// lostSubvols counts a Btrfs filesystem's subvolumes and snapshots.
func (m *Manager) lostSubvols(ctx context.Context, p inventory.Pool, add func(k, v string)) {
	mp := p.Mountpoint
	if mp == "" {
		return
	}
	all, _ := m.Host.Run(ctx, "btrfs", "subvolume", "list", "-p", "-u", "-q", "-R", mp)
	snaps, _ := m.Host.Run(ctx, "btrfs", "subvolume", "list", "-s", mp)
	n, s := lines(all), lines(snaps)
	add("Subvolumes", strconv.Itoa(max(0, n-s)))
	add("Snapshots", strconv.Itoa(s))
}

func lines(b []byte) int {
	n := 0
	for _, l := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(l) != "" {
			n++
		}
	}
	return n
}

// short joins at most n names, then "and N more".
func short(xs []string, n int) string {
	if len(xs) <= n {
		return strings.Join(xs, ", ")
	}
	return strings.Join(xs[:n], ", ") + fmt.Sprintf(" and %d more", len(xs)-n)
}

// destroyDisks lists the pool's disks and returns, for each, the member
// partitions the plan wipes. A disk is wiped whole only when everything
// on it is the pool's (ZFS's small reserved partition 9 beside it counts
// as the pool's, #315); otherwise only its member partitions are (#129).
func destroyDisks(pl *Plan, d *destroyCtx, inv *inventory.Inventory, ms *memberSet) map[string][]string {
	out := map[string][]string{}
	for _, n := range ms.order {
		var dk *disks.Disk
		for i := range inv.Disks {
			if inv.Disks[i].Name == n {
				dk = &inv.Disks[i]
			}
		}
		if dk == nil || len(ms.parts[n]) == 0 {
			continue
		}
		whole := true
		for _, pt := range dk.Partitions {
			if !slices.Contains(ms.parts[n], pt.ByID) && !(d.p.Engine == "zfs" && zfsReserved(dk, pt, ms.parts[n])) {
				whole = false // anything else on it, even unformatted, stays
			}
		}
		pl.Disks = append(pl.Disks, PlanDisk{Name: dk.Name, ByID: dk.ByID, Model: dk.Model, Serial: dk.Serial, Role: ms.role[n], Whole: whole})
		out[n] = ms.parts[n]
	}
	return out
}

// zfsReservedMax: ZFS makes its reserved partition 8 MiB; anything much
// bigger is someone's data.
const zfsReservedMax = 16 << 20

// zfsReserved (#315) is whether pt is the small reserved partition ZFS
// makes when it's given a whole disk: partition 9, unformatted and
// unmounted, at most 16 MiB, on a disk that holds only it and the pool's
// member as partition 1. Anything less certain isn't, so the disk keeps
// its partition table.
func zfsReserved(dk *disks.Disk, pt disks.Partition, mine []string) bool {
	if ptNo(dk, pt) != "9" || pt.FSType != "" || pt.Label != "" || pt.UUID != "" || len(pt.Mountpoints) > 0 ||
		pt.SizeBytes <= 0 || pt.SizeBytes > zfsReservedMax || len(dk.Partitions) != 2 {
		return false
	}
	for _, o := range dk.Partitions {
		if o.Name != pt.Name {
			return o.ByID != "" && slices.Contains(mine, o.ByID) && ptNo(dk, o) == "1"
		}
	}
	return false
}

// destroyUses adds a step for each thing that uses the pool and returns
// the containers the plan stops, or is already stopped by.
func (m *Manager) destroyUses(ctx context.Context, pl *Plan, d *destroyCtx) map[string]bool {
	mounts := d.boot
	onPool := func(p string) bool { return under(p, mounts) }
	zfsDS := func(ds string) bool {
		return d.p.Engine == "zfs" && (ds == d.p.Name || strings.HasPrefix(ds, d.p.Name+"/"))
	}

	poolSV := func(sv string) bool {
		pool, _, _ := strings.Cut(sv, "/")
		return d.p.Btrfs() && (pool == d.p.Name || (d.fsName != "" && pool == d.fsName))
	}

	// Packrat shares on it
	if cfg, err := m.Store.Shares(); err != nil {
		pl.Warnings = append(pl.Warnings, "cannot read shares.toml: "+err.Error())
	} else {
		for _, s := range cfg.Shares {
			if !onPool(s.Path) && !zfsDS(s.Dataset) {
				continue
			}
			pl.Uses = append(pl.Uses, Use{Kind: "share", Name: s.Name, Detail: shareWhat(s), Action: "Stopped and removed"})
			op := Op{Kind: "share", Path: s.Name, Why: "Stop and remove the share " + s.Name}
			if m.Shares != nil {
				if sp, err := m.Shares.Plan(ctx, shares.Request{Action: "delete", Name: s.Name}); err != nil {
					pl.Warnings = append(pl.Warnings, "cannot read the plan to remove share "+s.Name+": "+err.Error())
				} else {
					// backup names carry the time: left out, so the
					// plan's revision holds until it's applied
					for _, c := range sp.Commands {
						op.Diff = append(op.Diff, stampRe.ReplaceAllString(c, ".<time>"))
					}
					for _, f := range sp.Files {
						op.Diff = append(op.Diff, "~ "+f.Path)
					}
				}
			} else {
				pl.Warnings = append(pl.Warnings, "cannot read shares: share "+s.Name+" can't be removed")
			}
			pl.Ops = append(pl.Ops, op)
		}
	}

	// Stacks: on the pool (taken down and forgotten), or mounting it (stopped)
	projects, settled := map[string]bool{}, map[string]bool{}
	var forget []string
	dockerUp, dockerInstalled := false, m.Docker != nil
	if m.Docker != nil {
		ov, err := m.Docker.Read(ctx)
		if err != nil {
			pl.Blocked = joinBlocked(pl.Blocked, "Packrat can't check which containers use the pool ("+err.Error()+").")
		} else {
			dockerUp, dockerInstalled = ov.Running, ov.Installed
			if ov.Installed && !ov.Running && !m.Docker.Stopped(ctx) {
				// not the same as stopped: containers may be running (#476)
				pl.Blocked = joinBlocked(pl.Blocked, "Packrat can't check which containers use the pool: Docker doesn't answer, and it isn't stopped. Start it again on the Docker page, then review this again.")
			}
		}
		if err == nil && ov.Running {
			for _, s := range ov.Stacks {
				if len(s.Files) == 0 {
					continue
				}
				home := s.Dir != "" && onPool(s.Dir)
				var used []string
				for _, mt := range s.Mounts {
					if mt.Kind == "bind" && onPool(mt.Host) && !slices.Contains(used, mt.Host) {
						used = append(used, mt.Host)
					}
				}
				if !home && len(used) == 0 {
					continue
				}
				projects[s.Name] = true
				cmd, stops, err := m.Docker.TakeDown(ctx, s, !home)
				if err != nil {
					pl.Blocked = joinBlocked(pl.Blocked, "The stack "+s.Name+" uses the pool: "+err.Error()+".")
					continue
				}
				for _, n := range stops {
					settled[n] = true
				}
				if home {
					pl.Uses = append(pl.Uses, Use{Kind: "stack", Name: s.Name, Detail: "Its compose file is in " + s.Dir + ", so it goes with the pool",
						Action: map[bool]string{true: "Taken down (docker compose down) and forgotten", false: "Taken down (docker compose down)"}[s.Managed]})
					pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: cmd, Why: "Take down the stack " + s.Name + " (its files are on the pool)"})
					if s.Managed {
						forget = append(forget, s.Name)
					}
				} else {
					pl.Uses = append(pl.Uses, Use{Kind: "stack", Name: s.Name, Detail: "Mounts " + short(used, 3) + "; its compose file is in " + s.Dir,
						Action: "Stopped. Its compose file isn't changed, so it won't start again until you edit that volume"})
					pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: cmd, Why: "Stop the stack " + s.Name + " (it mounts the pool)"})
				}
			}
			// What the plan doesn't stop would go on with the pool mounted
			// inside it, also after it's unmounted here (#474)
			names, err := m.Docker.Mounting(ctx, onPool)
			if err != nil {
				pl.Blocked = joinBlocked(pl.Blocked, "Packrat can't check which containers use the pool ("+err.Error()+").")
			}
			names = slices.DeleteFunc(names, func(n string) bool { return settled[n] })
			if len(names) > 0 {
				pl.Blocked = joinBlocked(pl.Blocked, plural(len(names), "A container runs", "Containers run")+" with a folder of the pool mounted, and the plan doesn't stop "+plural(len(names), "it", "them")+": "+strings.Join(names, ", ")+". Stop "+plural(len(names), "it", "them")+" first (docker stop "+strings.Join(names, " ")+").")
			}
			for _, n := range names {
				settled[n] = true // said once
			}
		}
	}
	// Packrat's own stack records on the pool, read whether or not Docker
	// runs (#133): with Docker stopped, their containers would come back
	// when it starts, pointing at a pool that's gone.
	recs, err := m.Store.Stacks()
	if err != nil {
		pl.Warnings = append(pl.Warnings, "cannot read stacks.toml: "+err.Error())
	}
	var stopped []string
	for _, r := range recs.Stacks {
		if slices.Contains(forget, r.Name) || projects[r.Name] {
			continue
		}
		onIt := r.Dir != "" && onPool(r.Dir)
		for _, f := range r.Files {
			onIt = onIt || onPool(f)
		}
		if !onIt {
			continue
		}
		switch {
		case dockerUp:
			// Docker runs but has no containers for it: only the record goes
			pl.Uses = append(pl.Uses, Use{Kind: "stack", Name: r.Name, Detail: "Its compose file is in " + r.Dir + "; it has no containers", Action: "Forgotten"})
			forget = append(forget, r.Name)
		case dockerInstalled:
			stopped = append(stopped, r.Name)
		default:
			pl.Uses = append(pl.Uses, Use{Kind: "stack", Name: r.Name, Detail: "Its compose file is in " + r.Dir + " (Docker isn't installed)", Action: "Forgotten"})
			forget = append(forget, r.Name)
		}
	}
	if len(stopped) > 0 {
		pl.Blocked = joinBlocked(pl.Blocked, "Docker isn't running, and Packrat manages "+plural(len(stopped), "a stack", "stacks")+" on "+d.me.Name+" ("+strings.Join(stopped, ", ")+"): their containers would come back when Docker starts. Start Docker (on the Docker page) so Packrat can take them down first.")
	}
	if len(forget) > 0 {
		names := append([]string(nil), forget...)
		var ports []string
		pl.Ops = append(pl.Ops, Op{Kind: "settings", Path: m.Store.Dir + "/stacks.toml", Why: "Forget the stacks that were on the pool",
			Diff: prefixed("- stack ", names), apply: func() error {
				c, err := m.Store.Stacks()
				if err != nil {
					return err
				}
				c.Stacks = slices.DeleteFunc(c.Stacks, func(s config.Stack) bool { return slices.Contains(names, s.Name) })
				return m.Store.SaveStacks(c)
			}})
		if c, err := m.Store.Stacks(); err == nil {
			for _, s := range c.Stacks {
				if slices.Contains(names, s.Name) {
					ports = append(ports, s.Ports...)
				}
			}
		}
		if len(ports) > 0 {
			pl.Notes = append(pl.Notes, "The firewall ports Packrat opened for those stacks ("+strings.Join(ports, ", ")+") stay open: close them on the Network page if nothing else needs them.")
		}
	}

	// Snapshot and backup plans
	// prune takes the pool out of the plans: at review, and again on the
	// plans as they are when backups.toml is written, so a plan saved
	// meanwhile stays (#169).
	// goneJobs: the rclone jobs the destroy removes (see pruneSyncs)
	goneJobs := func() map[string]bool {
		out := map[string]bool{}
		if y, err := m.Store.Syncs(); err == nil {
			for _, j := range y.Rclone {
				if onPool(j.From) || onPool(j.To) {
					out[j.Name] = true
				}
			}
		}
		return out
	}
	// a surviving plan that ran after a removed rclone job goes back to
	// Manual, as deleting the job does (#253)
	follow := func(rp *config.ResticPlan, gone map[string]bool, uses *[]Use, diff *[]string) {
		if rp.Every == "after" && gone[rp.After] {
			*uses = append(*uses, Use{Kind: "backup", Name: rp.Name, Detail: rp.Repo.Tool() + " plan that runs after the rclone job " + rp.After, Action: "Back to Manual: that job is removed"})
			*diff = append(*diff, "~ "+rp.Repo.Tool()+" plan "+rp.Name+": runs after rclone job "+rp.After+", which is removed: now Manual")
			rp.Every, rp.After = "manual", ""
		}
	}
	prune := func(b config.Backups, gone map[string]bool, uses *[]Use) (config.Backups, []string) {
		nb := b
		nb.Snapshots, nb.Restic, nb.Replication = nil, nil, nil
		var diff []string
		for _, sp := range b.Snapshots {
			keepDS := slices.DeleteFunc(slices.Clone(sp.Datasets), zfsDS)
			keepSV := slices.DeleteFunc(slices.Clone(sp.Subvolumes), poolSV)
			if len(keepDS) == len(sp.Datasets) && len(keepSV) == len(sp.Subvolumes) {
				nb.Snapshots = append(nb.Snapshots, sp)
				continue
			}
			if len(keepDS)+len(keepSV) == 0 {
				*uses = append(*uses, Use{Kind: "snapshots", Name: sp.Name, Detail: "Snapshot plan, " + sp.Every, Action: "Removed"})
				diff = append(diff, "- snapshot plan "+sp.Name)
				continue
			}
			*uses = append(*uses, Use{Kind: "snapshots", Name: sp.Name, Detail: "Snapshot plan; it also covers other pools", Action: "This pool taken out of it; the rest stays"})
			diff = append(diff, "~ snapshot plan "+sp.Name+": this pool taken out")
			sp.Datasets, sp.Subvolumes = keepDS, keepSV
			nb.Snapshots = append(nb.Snapshots, sp)
		}
		for _, rp := range b.Restic {
			repoHere := rp.Repo.Kind == "local" && onPool(rp.Repo.Path)
			keep := slices.DeleteFunc(slices.Clone(rp.Sources), onPool)
			// a stack forgotten here would fail every later run of the plan,
			// its other sources included (#458)
			forgotten := func(s config.PlanStack) bool { return slices.Contains(forget, s.Name) }
			keepStacks := slices.DeleteFunc(slices.Clone(rp.Stacks), forgotten)
			if !repoHere && len(keep) == len(rp.Sources) && len(keepStacks) == len(rp.Stacks) {
				follow(&rp, gone, uses, &diff)
				nb.Restic = append(nb.Restic, rp)
				continue
			}
			if repoHere || len(keep)+len(keepStacks) == 0 {
				act := "Plan removed"
				if !repoHere {
					act += "; its repository and snapshots stay (" + repoText(rp.Repo) + "), and so does its password file"
				}
				from := slices.Clone(rp.Sources)
				for _, s := range rp.Stacks {
					from = append(from, "stack "+s.Name)
				}
				det := rp.Repo.Tool() + " plan, sources " + short(from, 3)
				if repoHere {
					det = rp.Repo.Tool() + " plan whose repository is on the pool (" + rp.Repo.Path + ")"
				}
				*uses = append(*uses, Use{Kind: "backup", Name: rp.Name, Detail: det, Action: act})
				diff = append(diff, "- "+rp.Repo.Tool()+" plan "+rp.Name)
				continue
			}
			lost := slices.DeleteFunc(slices.Clone(rp.Sources), func(s string) bool { return !onPool(s) })
			det, act := " plan; it also backs up folders on other pools", "This pool's folders taken out of it; the rest stays"
			if len(keepStacks) < len(rp.Stacks) {
				for _, s := range rp.Stacks {
					if forgotten(s) {
						lost = append(lost, "stack "+s.Name)
					}
				}
				det, act = " plan; it also backs up other things", "Taken out of it: "+strings.Join(lost, ", ")+". The rest stays"
			}
			*uses = append(*uses, Use{Kind: "backup", Name: rp.Name, Detail: rp.Repo.Tool() + det, Action: act})
			diff = append(diff, "~ "+rp.Repo.Tool()+" plan "+rp.Name+": "+strings.Join(prefixed("- ", lost), ", "))
			rp.Sources, rp.Stacks = keep, keepStacks
			follow(&rp, gone, uses, &diff)
			nb.Restic = append(nb.Restic, rp)
		}
		// A folder repository on the pool goes with it (its plans went
		// above), so Packrat stops offering it (Phase 13).
		nb.Repos = nil
		for _, r := range b.Repos {
			if r.Repo.Kind == "local" && onPool(r.Repo.Path) {
				act := "Removed with the pool; its password file stays"
				if b.SettingsUses(r.Name) {
					act += ". This NAS's settings are no longer backed up there"
				}
				*uses = append(*uses, Use{Kind: "backup", Name: r.Name, Detail: r.Repo.Tool() + " repository on the pool (" + r.Repo.Path + ")", Action: act})
				diff = append(diff, "- "+r.Repo.Tool()+" repository "+r.Name)
				continue
			}
			nb.Repos = append(nb.Repos, r)
		}
		// a second copy needs both its repositories (Phase 24)
		nb.Copies = nil
		for _, c := range b.Copies {
			_, from := nb.Repo(c.From)
			_, to := nb.Repo(c.To)
			if from && to {
				nb.Copies = append(nb.Copies, c)
				continue
			}
			act := "Removed: the snapshots it copied to " + c.To + " stay"
			if !to {
				act = "Removed: its repository goes with the pool"
			}
			*uses = append(*uses, Use{Kind: "backup", Name: c.Name, Detail: "second copy of " + c.From + " in " + c.To, Action: act})
			diff = append(diff, "- restic copy "+c.Name)
		}
		// Replication plans: a copy kept on this pool goes with it, so the
		// plan does too; sources on it are taken out of the plan.
		for _, rp := range b.Replication {
			targetHere := rp.Target.Kind == "local" && (zfsDS(rp.Target.Dataset) || rp.Target.Path != "" && onPool(rp.Target.Path))
			here, what := zfsDS, "datasets"
			if rp.Btrfs() {
				here, what = poolSV, "subvolumes"
			}
			keep := slices.DeleteFunc(slices.Clone(rp.Sources()), here)
			if !targetHere && len(keep) == len(rp.Sources()) {
				nb.Replication = append(nb.Replication, rp)
				continue
			}
			if targetHere || len(keep) == 0 {
				det, act := "Replication plan, "+what+" "+short(rp.Sources(), 3), "Plan removed"
				if targetHere {
					det = "Replication plan whose copies are on the pool (" + rp.Target.Place() + ")"
				} else {
					act += "; its copies on " + replTarget(rp.Target) + " stay"
				}
				*uses = append(*uses, Use{Kind: "backup", Name: rp.Name, Detail: det, Action: act})
				diff = append(diff, "- replication plan "+rp.Name)
				continue
			}
			*uses = append(*uses, Use{Kind: "backup", Name: rp.Name, Detail: "Replication plan; it also sends " + what + " on other pools", Action: "This pool's " + what + " taken out of it; the rest stays"})
			diff = append(diff, "~ replication plan "+rp.Name+": "+strings.Join(prefixed("- ", slices.DeleteFunc(slices.Clone(rp.Sources()), func(s string) bool { return !here(s) })), ", "))
			if rp.Btrfs() {
				rp.Subvolumes = keep
			} else {
				rp.Datasets = keep
			}
			nb.Replication = append(nb.Replication, rp)
		}
		return nb, diff
	}
	if b, err := m.Store.Backups(); err != nil {
		pl.Warnings = append(pl.Warnings, "cannot read backups.toml: "+err.Error())
	} else if _, diff := prune(b, goneJobs(), &pl.Uses); len(diff) > 0 {
		pl.Ops = append(pl.Ops, Op{Kind: "settings", Path: m.Store.Dir + "/backups.toml", Why: "Remove the snapshot and backup plans for the pool", Diff: diff,
			apply: func() error {
				gone := goneJobs() // read before the backups lock
				return m.Store.UpdateBackups(func(b *config.Backups) (bool, error) {
					nb, diff := prune(*b, gone, new([]Use))
					*b = nb
					return len(diff) > 0, nil
				})
			}})
	}

	// Copies this pool holds for linked systems (Phase 20): they go with it
	if c, err := m.Store.Copies(); err != nil {
		pl.Warnings = append(pl.Warnings, "cannot read copies.toml: "+err.Error())
	} else {
		var diff []string
		for _, s := range c.Senders {
			if zfsDS(s.Dataset) {
				pl.Uses = append(pl.Uses, Use{Kind: "backup", Name: s.Name, Detail: "Copies the linked system " + s.Name + " stores here (" + s.Dataset + ")", Action: "Destroyed with the pool; " + s.Name + " may no longer store copies here"})
				diff = append(diff, "- copies from "+s.Name)
			}
		}
		if len(diff) > 0 {
			// a note: a warning would refuse the destroy (see Apply)
			pl.Notes = append(pl.Notes, "This pool holds another system's copies. If that system has lost its data, they may be the only ones left.")
			pl.Ops = append(pl.Ops, Op{Kind: "settings", Path: m.Store.Dir + "/copies.toml", Why: "Forget the linked systems' copies on the pool", Diff: diff,
				apply: func() error {
					return m.Store.UpdateCopies(func(c *config.Copies) error {
						c.Senders = slices.DeleteFunc(c.Senders, func(s config.CopySender) bool { return zfsDS(s.Dataset) })
						return nil
					})
				}})
		}
	}

	// Other computers' backups (Phase 24): the server stops first, as its
	// dataset can't be unmounted under it
	if c, err := m.Store.Computers(); err != nil {
		pl.Warnings = append(pl.Warnings, "cannot read computers.toml: "+err.Error())
	} else if c.Dataset != "" && zfsDS(c.Dataset) {
		var diff []string
		for _, x := range c.List {
			pl.Uses = append(pl.Uses, Use{Kind: "backup", Name: x.Name, Detail: "Backups of the computer " + x.Name + " (" + c.Dataset + "/" + x.Name + ")", Action: "Destroyed with the pool; " + x.Name + " can no longer back up here"})
			diff = append(diff, "- backups of "+x.Name)
		}
		if len(c.List) > 0 {
			pl.Notes = append(pl.Notes, "This pool holds other computers' backups. If one of them has lost its data, they may be the only copy left.")
		}
		if c.On {
			diff = append(diff, "- the restic server")
			pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"systemctl", "disable", "--now", sys.ComputersUnit}, Why: "Stop the restic server other computers back up to (its dataset is on the pool)"})
			pl.Notes = append(pl.Notes, "The restic server's port stays open in the firewall until Packrat next changes the firewall for a share, a user or that server.")
		}
		pl.Ops = append(pl.Ops, Op{Kind: "settings", Path: m.Store.Dir + "/computers.toml", Why: "Forget the restic server and its computers", Diff: diff,
			apply: func() error {
				return m.Store.UpdateComputers(func(c *config.Computers) error {
					if zfsDS(c.Dataset) {
						*c = config.Computers{}
					}
					return nil
				})
			}})
	}

	// Sync jobs
	// pruneSyncs takes the pool's jobs out: at review, and again on the
	// jobs as they are when syncs.toml is written (#169)
	pruneSyncs := func(y config.Syncs, uses *[]Use) (config.Syncs, []string) {
		ny := y
		ny.Rsync, ny.Rclone = nil, nil
		var diff []string
		for _, j := range y.Rsync {
			if onPool(j.Local) {
				*uses = append(*uses, Use{Kind: "sync", Name: j.Name, Detail: "rsync " + j.Direction + ", " + j.Local, Action: "Removed"})
				diff = append(diff, "- rsync job "+j.Name)
				continue
			}
			ny.Rsync = append(ny.Rsync, j)
		}
		for _, j := range y.Rclone {
			if onPool(j.From) || onPool(j.To) {
				*uses = append(*uses, Use{Kind: "sync", Name: j.Name, Detail: "rclone " + j.Mode + ", " + j.From + " → " + j.To, Action: "Removed"})
				diff = append(diff, "- rclone job "+j.Name)
				continue
			}
			ny.Rclone = append(ny.Rclone, j)
		}
		return ny, diff
	}
	if y, err := m.Store.Syncs(); err != nil {
		pl.Warnings = append(pl.Warnings, "cannot read syncs.toml: "+err.Error())
	} else if _, diff := pruneSyncs(y, &pl.Uses); len(diff) > 0 {
		pl.Ops = append(pl.Ops, Op{Kind: "settings", Path: m.Store.Dir + "/syncs.toml", Why: "Remove the sync jobs for the pool", Diff: diff,
			apply: func() error {
				return m.Store.UpdateSyncs(func(y *config.Syncs) (bool, error) {
					ny, diff := pruneSyncs(*y, new([]Use))
					*y = ny
					return len(diff) > 0, nil
				})
			}})
	}

	// Maintenance
	if mt, err := m.Store.Maintenance(); err == nil {
		if d.old != nil && slices.ContainsFunc(mt.Pools, func(pm config.PoolMaintenance) bool { return pm.ID == d.old.ID }) {
			id := d.old.ID
			pl.Ops = append(pl.Ops, Op{Kind: "settings", Path: m.Store.Dir + "/maintenance.toml", Why: "Remove the filesystem's own scrub schedule",
				Diff: []string{"- [[pool]] id = " + strconv.Quote(id)}, apply: func() error {
					c, err := m.Store.Maintenance()
					if err != nil {
						return err
					}
					c.Pools = slices.DeleteFunc(c.Pools, func(pm config.PoolMaintenance) bool { return pm.ID == id })
					return m.Store.SaveMaintenance(c)
				}})
		}
		i := slices.IndexFunc(mt.Pools, func(pm config.PoolMaintenance) bool { return pm.ID == d.me.ID })
		if (d.me.Maintenance != "off" && d.me.Maintenance != "") || i >= 0 {
			var tasks []string
			if i >= 0 {
				for _, t := range mt.Pools[i].Tasks {
					tasks = append(tasks, t.Task)
				}
			}
			det := "Packrat's maintenance"
			if len(tasks) > 0 {
				det = strings.Join(tasks, ", ")
			}
			name := map[string]string{"zfs": "Scrub and TRIM", "mdadm": "Check", "snapraid": "Sync and scrub", "btrfs": "Scrub"}[d.p.Engine]
			if d.p.Engine == "mdadm" && d.p.Btrfs() {
				name = "Check and scrub"
			}
			pl.Uses = append(pl.Uses, Use{Kind: "maintenance", Name: name, Detail: det, Action: "Schedule removed"})
		}
		if i >= 0 {
			id := d.me.ID
			pl.Ops = append(pl.Ops, Op{Kind: "settings", Path: m.Store.Dir + "/maintenance.toml", Why: "Remove the pool's maintenance schedule",
				Diff: []string{"- [[pool]] id = " + strconv.Quote(id)}, apply: func() error {
					c, err := m.Store.Maintenance()
					if err != nil {
						return err
					}
					c.Pools = slices.DeleteFunc(c.Pools, func(pm config.PoolMaintenance) bool { return pm.ID == id })
					return m.Store.SaveMaintenance(c)
				}})
		}
	}
	if len(d.me.Disabled) > 0 {
		pl.Notes = append(pl.Notes, fmt.Sprintf("The %d old schedule %s Packrat turned off for this pool stay off.", len(d.me.Disabled), plural(len(d.me.Disabled), "entry", "entries")))
	}
	return settled
}

// destroyOpen lists who has files open on the pool. SMB clients of its
// shares are disconnected with them, and the containers in settled are
// stopped by the plan or block it already; anything else blocks the plan.
func (m *Manager) destroyOpen(ctx context.Context, pl *Plan, d *destroyCtx, settled map[string]bool) {
	if m.Holders == nil {
		return
	}
	var hs []datasets.Holder
	if d.p.Engine == "zfs" {
		var err error
		if hs, err = m.Holders.Holders(ctx, d.p.Name); err != nil {
			pl.Blocked = joinBlocked(pl.Blocked, "Packrat can't check what uses the pool: its mount points can't be read ("+err.Error()+").")
			return
		}
	} else {
		for _, mp := range d.mounts {
			hs = append(hs, m.Holders.HoldersAt(ctx, mp)...)
		}
	}
	var smb, block []string
	seen := map[string]bool{}
	for _, h := range hs {
		k := h.Kind + "\x00" + h.Name
		if seen[k] {
			continue
		}
		seen[k] = true
		switch h.Kind {
		case "share":
			// a step already
		case "smb":
			smb = append(smb, h.Name)
		case "container":
			if !settled[h.Name] {
				block = append(block, "container "+h.Name+" (stop it on the Docker page)")
			}
		case "export":
			block = append(block, "the NFS export "+h.Name+" (not from a Packrat share: remove it from /etc/exports)")
		default:
			block = append(block, h.Name+" (a program with files open on the pool: close it, or stop its service)")
		}
	}
	if len(smb) > 0 {
		pl.Uses = append(pl.Uses, Use{Kind: "open", Name: fmt.Sprintf("%d SMB %s", len(smb), plural(len(smb), "client", "clients")),
			Detail: short(smb, 4) + " " + plural(len(smb), "has", "have") + " files open", Action: "Disconnected when the share stops"})
	}
	if len(block) > 0 {
		pl.Blocked = joinBlocked(pl.Blocked, "In use by "+strings.Join(block, "; ")+". Packrat can't stop these for you, and the pool can't be destroyed while they use it.")
	}
}

// otherFilesystem: an fstab line at one of the pool's mount points whose
// source or type shows it's another filesystem: for Btrfs, a UUID other
// than the pool's, or a type other than btrfs; for SnapRAID, a UUID
// other than the one Packrat recorded at that mount point.
func otherFilesystem(d *destroyCtx, f []string, mp string) bool {
	uuid, isUUID := strings.CutPrefix(f[0], "UUID=")
	switch d.p.Engine {
	case "btrfs", "mdadm":
		if !d.p.Btrfs() {
			// mounted there, it's the array's; else its filesystem isn't known
			return d.p.Mountpoint == "" && elsewhere(f[0], d.inv)
		}
		if len(f) > 2 && f[2] != "btrfs" && f[2] != "auto" {
			return true
		}
		return isUUID && d.p.FSUUID() != "" && !strings.EqualFold(uuid, d.p.FSUUID())
	case "snapraid":
		rec := recordedAt(&d.me, mp)
		return isUUID && rec != nil && !strings.EqualFold(uuid, rec.UUID)
	}
	return false
}

// destroyFiles removes the pool from fstab, mdadm.conf and snapraid.conf,
// and says whether systemd and the initramfs must look again afterwards.
func (m *Manager) destroyFiles(pl *Plan, d *destroyCtx) (reload, initramfs bool) {
	backup := func(f string) string {
		return "/etc/packrat/backup/" + strings.ReplaceAll(strings.TrimPrefix(f, "/"), "/", "_") + "." + pl.stamp
	}
	if d.p.Engine != "zfs" {
		b, err := m.Host.ReadFile("/etc/fstab")
		if err != nil && !sys.IsNotExist(err) {
			pl.Warnings = append(pl.Warnings, "cannot read /etc/fstab: "+err.Error())
		}
		before := string(b)
		after, diff := dropLines(before, func(l string) bool {
			f := strings.Fields(l)
			if len(f) < 2 || strings.HasPrefix(f[0], "#") {
				return false
			}
			// a Btrfs filesystem's every entry (subvolumes too, #131), by its UUID
			if u := d.p.FSUUID(); u != "" && strings.EqualFold(f[0], "UUID="+u) {
				return true
			}
			mp := path.Clean(unescapeMount(f[1]))
			if !slices.Contains(d.boot, mp) {
				return false
			}
			// at the pool's mount point, but another filesystem's line
			// (#140): kept
			return !otherFilesystem(d, f, mp)
		})
		if after != before {
			pl.Ops = append(pl.Ops, Op{Kind: "file", Path: "/etc/fstab", before: before, after: after, Diff: append(diff, "  backup: "+backup("/etc/fstab")),
				Why: "Stop mounting the pool at boot"})
			reload = true
		}
	}
	if d.p.Engine == "mdadm" {
		for _, conf := range []string{"/etc/mdadm.conf", "/etc/mdadm/mdadm.conf"} {
			b, err := m.Host.ReadFile(conf)
			if err != nil {
				continue
			}
			before := string(b)
			after, diff := dropLines(before, func(l string) bool {
				f := strings.Fields(l)
				if len(f) < 2 || f[0] != "ARRAY" {
					return false
				}
				if f[1] == "/dev/md/"+d.p.Name || f[1] == "/dev/md/"+d.me.Name {
					return true
				}
				for _, x := range f[2:] {
					if d.p.UUID != "" && strings.EqualFold(x, "UUID="+d.p.UUID) {
						return true
					}
				}
				return false
			})
			if after != before {
				pl.Ops = append(pl.Ops, Op{Kind: "file", Path: conf, before: before, after: after, Diff: append(diff, "  backup: "+backup(conf)),
					Why: "Forget the array in mdadm.conf"})
				initramfs = true
			}
		}
	}
	if d.p.Engine == "snapraid" {
		if b, err := m.Host.ReadFile("/etc/snapraid.conf"); err == nil && len(b) > 0 {
			// emptied, not rewritten: the pool builder makes a new array
			// only where snapraid.conf is empty (one array per system)
			pl.Ops = append(pl.Ops, Op{Kind: "file", Path: "/etc/snapraid.conf", before: string(b), after: "",
				Diff: []string{"- (the array's configuration: the file is left empty)", "  backup: " + backup("/etc/snapraid.conf")}, Why: "Empty the SnapRAID configuration"})
		}
	}
	return reload, initramfs
}

// dropLines removes the lines drop picks and returns the diff.
func dropLines(content string, drop func(string) bool) (string, []string) {
	if content == "" {
		return content, nil
	}
	var keep, diff []string
	ls := strings.Split(content, "\n")
	for i, l := range ls {
		if i == len(ls)-1 && l == "" {
			break
		}
		if drop(l) {
			diff = append(diff, "- "+strings.TrimSpace(l))
			continue
		}
		keep = append(keep, l)
	}
	out := strings.Join(keep, "\n")
	if strings.HasSuffix(content, "\n") && out != "" {
		out += "\n"
	}
	return out, diff
}

// destroyWipe clears the labels on the pool's partitions, then each disk.
func (m *Manager) destroyWipe(pl *Plan, d *destroyCtx, parts map[string][]string) {
	names := make([]string, 0, len(parts))
	for n := range parts {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		for _, pt := range parts[n] {
			switch d.p.Engine {
			case "zfs":
				pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"zpool", "labelclear", "-f", pt}, Why: "Clear the ZFS labels on " + n})
			case "mdadm":
				pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"mdadm", "--zero-superblock", pt}, Why: "Clear the mdadm superblock on " + n})
			}
		}
	}
	for _, n := range names {
		var whole bool
		var byID string
		for _, pd := range pl.Disks {
			if pd.Name == n {
				whole, byID = pd.Whole, pd.ByID
			}
		}
		for _, pt := range parts[n] {
			pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"wipefs", "-a", pt}, Why: "Erase what's left of the filesystem on " + n})
		}
		if whole && !slices.Contains(parts[n], byID) {
			pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"wipefs", "-a", byID}, Why: "Erase the partition table on " + n})
		} else if whole {
			// the member was the disk itself, wiped above
		} else {
			pl.Notes = append(pl.Notes, n+" has partitions that aren't part of "+d.p.Name+": only the pool's partitions on it are wiped, the rest stays.")
		}
	}
	pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"udevadm", "settle"}, Why: "Let the system see the blank disks"})
}

func joinBlocked(a, b string) string {
	if a == "" {
		return b
	}
	return a + " " + b
}

func prefixed(p string, xs []string) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = p + x
	}
	return out
}

func shareWhat(s config.Share) string {
	var ps []string
	if s.SMB.On {
		ps = append(ps, "SMB")
	}
	if s.NFS.On {
		ps = append(ps, "NFS")
	}
	if s.Rsync {
		ps = append(ps, "rsync")
	}
	w := strings.Join(ps, " and ")
	if w == "" {
		w = "no protocol on"
	}
	return w + " · " + s.Path
}

func repoText(r config.Repo) string {
	switch r.Kind {
	case "local":
		return r.Path
	case "rclone":
		return r.Remote + ":" + r.Path
	case "b2":
		return "B2 " + r.Bucket
	case "s3":
		return r.Endpoint + "/" + r.Bucket
	}
	return r.Kind
}

// runShareDelete removes one share through the shares manager: its own
// plan, applied at once (smb.conf, exports and keys follow).
func (m *Manager) runShareDelete(ctx context.Context, name string) ([]byte, error) {
	if m.Shares == nil {
		return nil, fmt.Errorf("shares aren't available")
	}
	q := shares.Request{Action: "delete", Name: name}
	sp, err := m.Shares.Plan(ctx, q)
	if err != nil {
		return nil, err
	}
	q.Revision = sp.Revision
	r, err := m.Shares.Apply(ctx, q)
	if err != nil {
		return nil, err
	}
	out := strings.Join(r.Log, "\n")
	if !r.OK {
		return []byte(out), fmt.Errorf("%s", r.Error)
	}
	return []byte(out), nil
}

// destroyFailed says where a failed destroy left things, and stage by
// stage what's left to do (#132). Before the pool is taken apart, the
// boot files it edited are put back, so the pool comes up as before;
// after, nothing is undone.
func (m *Manager) destroyFailed(ctx context.Context, pl *Plan, did []done, res *Result) {
	has := func(f func(Op) bool) bool { return slices.ContainsFunc(did, func(x done) bool { return f(x.op) }) }
	forgot := has(func(op Op) bool { return op.Kind == "config" && op.remove != "" })
	gone := has(func(op Op) bool { return op.last })
	torn := has(func(op Op) bool { return op.teardown })
	var failed Op
	if len(did) < len(pl.Ops) {
		failed = pl.Ops[len(did)]
	}
	wipes := slices.ContainsFunc(pl.Ops, func(op Op) bool { return op.Kind == "run" && len(op.Cmd) > 0 && op.Cmd[0] == "wipefs" })
	notWiped := ""
	if wipes {
		notWiped = " Its disks weren't wiped: wipe them from the pool builder (it asks for each disk's serial)."
	}
	if !gone && !forgot {
		// put back the boot files written so far
		for i := len(did) - 1; i >= 0; i-- {
			op := did[i].op
			if op.Kind != "file" {
				continue
			}
			cur, err := m.Host.ReadFile(op.Path)
			l := LogLine{Op: "restore " + op.Path}
			switch {
			case err != nil || string(cur) != op.after:
				l.Error = "changed since Packrat wrote it; left as it is"
			default:
				if err := m.Host.WriteFile(op.Path, []byte(op.before)); err != nil {
					l.Error = err.Error()
				}
			}
			res.Undone = append(res.Undone, l)
		}
	}
	cmd := strings.Join(failed.Cmd, " ")
	switch {
	case forgot && failed.Kind == "run" && len(failed.Cmd) > 0 && (failed.Cmd[0] == "wipefs" || failed.Cmd[0] == "zpool" || failed.Cmd[0] == "mdadm" || failed.Cmd[0] == "udevadm"):
		res.Summary = pl.Name + " is destroyed and Packrat has forgotten it, but wiping its disks stopped at the step that failed. Wipe what's left from the pool builder (it asks for each disk's serial)."
	case forgot:
		res.Summary = pl.Name + " is destroyed and Packrat has forgotten it, but " + cmd + " failed: run it by hand (as root) to finish." + notWiped
	case gone:
		res.Summary = pl.Name + " is destroyed, but Packrat couldn't forget it. Remove it from Packrat with Stop managing (pkr pool unmanage " + pl.Name + ")."
		if slices.ContainsFunc(pl.Ops, func(op Op) bool { return op.Kind == "run" && len(op.Cmd) == 2 && op.Cmd[1] == "daemon-reload" }) {
			res.Summary += " Then run systemctl daemon-reload."
		}
		if slices.ContainsFunc(pl.Ops, func(op Op) bool {
			return op.Kind == "run" && len(op.Cmd) > 0 && (op.Cmd[0] == "dracut" || op.Cmd[0] == "update-initramfs")
		}) {
			res.Summary += " Then rebuild the initramfs (" + strings.Join(m.Platform.InitramfsCmd(), " ") + ")."
		}
		res.Summary += notWiped
	case torn:
		res.Summary = "Stopped at the failure. " + pl.Name + " still has all its data, but the steps above that unmount or stop it took effect, so it's partly taken apart; its boot files were put back, so it comes up again at boot (or with mount -a). The shares, stacks or plans removed above stay removed. Fix the problem (often something still uses the pool) and destroy it again to finish."
	case len(did) == 0:
		res.Summary = "Stopped at the first step: nothing was changed."
	default:
		res.Summary = "Stopped at the failure, before " + pl.Name + " itself was touched: it's still there with all its data, and the boot files written were put back. The shares, stacks or plans removed above stay removed. Fix the problem (often something still has files open on the pool) and destroy it again."
	}
}

// replTarget names a replication plan's target for people.
func replTarget(t config.ReplTarget) string {
	if t.Kind == "ssh" {
		return t.User + "@" + t.Host + ":" + t.Place()
	}
	if t.Kind == "linked" {
		return t.System
	}
	return t.Place()
}

var linkPartRe = regexp.MustCompile(`-part([0-9]+)$`)

// partNo is the partition number a by-id link names (…-part3: "3"), or "".
func partNo(link string) string {
	if m := linkPartRe.FindStringSubmatch(link); m != nil {
		return m[1]
	}
	return ""
}

// ptNo is a partition's number on its disk: from its by-id link, or from
// its name (sdb1, nvme0n1p1).
func ptNo(dk *disks.Disk, pt disks.Partition) string {
	if n := partNo(pt.ByID); n != "" {
		return n
	}
	if s, ok := strings.CutPrefix(pt.Name, dk.Name); ok && s != "" {
		s = strings.TrimPrefix(s, "p")
		if _, err := strconv.Atoi(s); err == nil {
			return s
		}
	}
	return ""
}
