package manage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
	"packrat/internal/platform"
	"packrat/internal/schedule"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Replacing a disk (design DiskReplace.dc.html). Mode copy: the old disk
// still works, so it stays in the pool until the new one holds its data
// (ZFS replace, mdadm --replace, a SnapRAID copy). Mode rebuild: the old
// disk failed or is gone; the pool rebuilds the new one from redundancy.

// ReplaceInfo is GET /api/v1/pools/{pool}/replace/{disk}.
type ReplaceInfo struct {
	Pool     string        `json:"pool"`
	Name     string        `json:"name"`
	Engine   string        `json:"engine"`
	Old      PoolMember    `json:"old"`
	MinBytes int64         `json:"min_bytes"`
	MaxBytes int64         `json:"max_bytes,omitempty"`
	CanCopy  string        `json:"can_copy,omitempty"` // why copy mode isn't possible ("" = it is)
	Disks    []BuilderDisk `json:"disks"`
}

// oldMember finds the member being replaced, by disk name or device.
func oldMember(ms []PoolMember, key string) (PoolMember, bool) {
	for _, m := range ms {
		if key != "" && (m.Disk == key || m.Device == key || path.Base(m.Device) == key) {
			return m, true
		}
	}
	return PoolMember{}, false
}

// replaceLimits: how large the new disk must (and may) be.
func replaceLimits(p inventory.Pool, ms []PoolMember, old PoolMember) (lo, hi int64) {
	lo = old.SizeBytes
	if p.Engine == "mdadm" || p.Engine == "zfs" {
		if lo == 0 {
			lo = minSize(ms)
		}
	}
	if p.Engine == "btrfs" && old.Disk != "" && path.Base(old.Device) == old.Disk {
		lo += 16 << 20 // the old one is a whole disk; the new one gets a partition
	}
	if p.Engine == "snapraid" {
		if old.Role == "data" {
			hi = minSize(byRole(ms, "parity"))
		} else {
			lo = max(lo, maxSize(byRole(ms, "data")))
		}
	}
	return
}

// copyable says whether the old disk can be copied from ("" = yes).
func copyable(p inventory.Pool, old PoolMember) string {
	if old.Disk == "" {
		return "the disk isn't connected"
	}
	st := strings.ToUpper(old.State)
	switch p.Engine {
	case "zfs":
		if st != "ONLINE" && st != "DEGRADED" {
			return "ZFS reports it " + old.State
		}
	case "mdadm":
		if strings.Contains(strings.ToLower(old.State), "fault") || strings.Contains(strings.ToLower(old.State), "removed") {
			return "mdadm reports it " + old.State
		}
	case "snapraid":
		if old.State != "mounted" {
			return "it isn't mounted"
		}
	}
	return ""
}

// ReplaceInfo lists what replacing a disk takes.
func (m *Manager) ReplaceInfo(ctx context.Context, pool, disk string) (*ReplaceInfo, error) {
	inv, err := m.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	managed, err := m.Store.Pools()
	if err != nil {
		return nil, err
	}
	p, mp, err := m.poolFor(inv, managed, pool)
	if err != nil {
		return nil, err
	}
	ms := members(p, inv)
	old, ok := oldMember(ms, disk)
	if !ok {
		return nil, inputErr("%s is not a disk of %s", disk, mp.Name)
	}
	lo, hi := replaceLimits(p, ms, old)
	ri := &ReplaceInfo{Pool: mp.ID, Name: mp.Name, Engine: p.Engine, Old: old, MinBytes: lo, MaxBytes: hi, CanCopy: copyable(p, old), Disks: []BuilderDisk{}}
	for _, d := range inv.Disks {
		ri.Disks = append(ri.Disks, m.builderDisk(d, managed, inv))
	}
	return ri, nil
}

func (m *Manager) planReplace(ctx context.Context, o Options, inv *inventory.Inventory, managed []config.ManagedPool) (*Plan, error) {
	p, mp, err := m.poolFor(inv, managed, o.Pool)
	if err != nil {
		return nil, err
	}
	if !p.Imported {
		return nil, inputErr("%s isn't running on this system", p.Name)
	}
	if b, err := m.busy(mp.ID); err != nil {
		return nil, err
	} else if b != "" {
		return nil, inputErr("%s is busy with %s: replace the disk when it ends", mp.Name, b)
	}
	ms := members(p, inv)
	old, ok := oldMember(ms, o.Old)
	if !ok {
		return nil, inputErr("%s is not a disk of %s", o.Old, mp.Name)
	}
	mode := orStr(o.Mode, "copy")
	if mode != "copy" && mode != "rebuild" {
		return nil, inputErr("mode is copy or rebuild")
	}
	if mode == "copy" {
		if why := copyable(p, old); why != "" {
			return nil, inputErr("%s can't be copied from (%s): rebuild instead", orStr(old.Disk, old.Device), why)
		}
	}
	picked, olds, err := m.pickDisks(inv, managed, o)
	if err != nil {
		return nil, err
	}
	if len(picked) != 1 {
		return nil, inputErr("pick one new disk")
	}
	nd := picked[0]
	lo, hi := replaceLimits(p, ms, old)
	if err := sizeCheck(nd, lo, hi, "the replacement"); err != nil {
		return nil, err
	}
	oldName := orStr(old.Disk, path.Base(old.Device))
	pl := &Plan{Action: "replace-disk", Pool: mp.ID, Name: mp.Name, Engine: p.Engine, RunsCommands: true, Record: *mp,
		stamp: m.now().UTC().Format("20060102-150405"), Schedules: []schedule.Entry{}}
	pl.Ops = append(pl.Ops, wipeOps(picked, olds)...)
	pl.Pkr = fmt.Sprintf("pkr pool replace-disk %s %s --with %s --%s%s", mp.Name, oldName, nd.Name, mode, wipeFlag(olds))
	switch p.Engine {
	case "zfs":
		err = m.replaceZFS(pl, p, old, nd, mode)
	case "mdadm":
		err = m.replaceMD(pl, p, old, nd, mode)
	case "snapraid":
		err = m.replaceSnapRAID(pl, p, mp, old, nd, mode)
	case "btrfs":
		err = m.replaceBtrfs(pl, p, old, nd, mode)
	default:
		err = inputErr("replacing disks in %s pools isn't supported", p.Engine)
	}
	if err != nil {
		return nil, err
	}
	if len(olds) > 0 {
		pl.Warnings = append(pl.Warnings, wipeWarning(olds))
	}
	pl.jobDisks = jobDisks(ms, picked)
	pl.Text = text(pl.Ops)
	if missing := m.lacks(ctx, opTools(pl.Ops)...); len(missing) > 0 {
		return nil, missingErr(missing, "this can't be done")
	}
	return pl, nil
}

func (m *Manager) replaceZFS(pl *Plan, p inventory.Pool, old PoolMember, nd disks.Disk, mode string) error {
	dev := old.Device
	if !sys.ByIDPath(dev) && !strings.HasPrefix(dev, "/dev/") {
		// A missing member shows as its GUID.
		dev = path.Base(dev)
	}
	pl.Ops = append(pl.Ops,
		Op{Kind: "run", Cmd: []string{"zpool", "replace", p.Name, dev, nd.ByID}, Why: "Replace the disk (ZFS copies onto the new one, then lets the old one go)"},
		Op{Kind: "job", Why: "Follow the resilver", Steps: []jobs.Step{{Kind: "zpool-wait", Member: nd.ByID, Label: "Resilvering " + nd.Name, Pool: p.Name}}})
	if mode == "copy" {
		pl.Notes = append(pl.Notes, p.Name+" keeps its redundancy: the old disk stays in until the new one has a full copy.")
	} else {
		pl.Warnings = append(pl.Warnings, "Until the resilver ends, "+old.Group+" has less redundancy than usual.")
	}
	pl.Change = []Change{{"Disk", orStr(old.Disk, "missing"), nd.Name}, {"Usable", human(p.SizeBytes), human(p.SizeBytes)}}
	pl.Notes = append(pl.Notes, "Scrub the pool after the resilver (Maintenance page): it checks every copy.")
	return nil
}

func (m *Manager) replaceMD(pl *Plan, p inventory.Pool, old PoolMember, nd disks.Disk, mode string) error {
	dev := m.mdDevice(p)
	if !sys.MDDevice(dev) {
		return inputErr("%s has no md device name Packrat can use", p.Name)
	}
	md := path.Base(dev)
	// Never take a working disk out of an array that can't spare it (#87).
	level := strings.ToLower(strings.Fields(p.Layout + " ?")[0])
	working := copyable(p, old) == ""
	busy := slices.IndexFunc(p.Facts, func(f inventory.Fact) bool { return f.Label == "In progress" })
	switch {
	case level == "raid0" || level == "linear":
		return inputErr("%s is %s, which has no redundancy: a disk can't be replaced in it. Copy the data off and make the array again", p.Name, strings.ToUpper(level))
	case mode == "rebuild" && working && busy >= 0:
		// until a resync ends, the disk's data can't be made from the others
		return inputErr("%s is still working on this: %s. %s can't be taken out until that ends: wait for it, or copy the disk instead (--copy)", p.Name, p.Facts[busy].Value, old.Disk)
	case mode == "rebuild" && working && p.Health != "healthy":
		return inputErr("%s is already %s, and %s still works: rebuilding would take a working disk out of an array that may not survive it. Copy it instead (--copy)", p.Name, orStr(p.Health, "not healthy"), old.Disk)
	}
	if mode == "copy" {
		oldDev := m.memberByID(old)
		if !sys.ByIDPath(oldDev) {
			return inputErr("the old disk has no by-id name to name it by")
		}
		pl.Ops = append(pl.Ops,
			Op{Kind: "run", Cmd: []string{"mdadm", dev, "--add", nd.ByID}, Why: "Add the new disk as a spare"},
			Op{Kind: "run", Cmd: []string{"mdadm", dev, "--replace", oldDev, "--with", nd.ByID}, Why: "Copy the old disk onto it; the array is never degraded"},
			Op{Kind: "job", Why: "Follow the copy, then take the old disk out", Steps: []jobs.Step{
				{Kind: "md-wait", Label: "Copying " + orStr(old.Disk, "the old disk") + " to " + nd.Name, MD: md, Member: nd.ByID, Old: oldDev},
				{Kind: "run", Label: "Take the old disk out of the array", Cmd: []string{"mdadm", dev, "--remove", "failed"}}}})
		pl.Notes = append(pl.Notes, p.Name+" is never degraded: the old disk keeps working until the new one holds a full copy.")
	} else {
		if old.Disk != "" {
			od := m.memberByID(old)
			if sys.ByIDPath(od) {
				why := "Take the failed disk out of the array"
				if working {
					why = "Take the old disk out of the array (it still works: the array runs without it until the rebuild ends)"
				}
				pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"mdadm", dev, "--fail", od, "--remove", od}, Why: why})
			}
		}
		pl.Ops = append(pl.Ops,
			Op{Kind: "run", Cmd: []string{"mdadm", dev, "--add", nd.ByID}, Why: "Add the new disk; the array rebuilds onto it"},
			Op{Kind: "job", Why: "Follow the rebuild", Steps: []jobs.Step{{Kind: "md-wait", Label: "Rebuilding onto " + nd.Name, MD: md, Member: nd.ByID}}})
		pl.Warnings = append(pl.Warnings, p.Name+" runs degraded until the rebuild ends: another disk failure then can lose the array.")
	}
	pl.Change = []Change{{"Disk", orStr(old.Disk, "missing"), nd.Name}, {"Usable", human(p.SizeBytes), human(p.SizeBytes)}}
	return nil
}

// memberByID is the by-id path an md member is known by (the disk, or
// its partition when the array is on partitions).
func (m *Manager) memberByID(old PoolMember) string {
	if sys.ByIDPath(old.Device) {
		return old.Device
	}
	inv, err := m.Inventory(context.Background())
	if err != nil {
		return ""
	}
	return memberPath(old.Device, inv)
}

func (m *Manager) replaceSnapRAID(pl *Plan, p inventory.Pool, mp *config.ManagedPool, old PoolMember, nd disks.Disk, mode string) error {
	mount, err := poolMount(p, mp)
	if err != nil {
		return err
	}
	l, err := m.snapLayout(mp, mount)
	if err != nil {
		return err
	}
	name := old.Group // d3, parity, 2-parity
	var dir string
	if old.Role == "data" {
		for _, d := range l.conf.Data {
			if d.Name == name {
				dir = path.Clean(d.Path)
			}
		}
	} else {
		dir = path.Dir(old.Device) // the parity file's folder
		if mode == "copy" {
			return inputErr("parity disks are rebuilt, not copied: use rebuild (the array stays usable meanwhile)")
		}
	}
	if dir == "" || !sys.MountDir(dir) {
		return inputErr("can't tell where %s is mounted", name)
	}
	var oldLine string
	for _, line := range strings.Split(l.fstab, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && !strings.HasPrefix(f[0], "#") && path.Clean(f[1]) == dir {
			oldLine = line
		}
	}
	if oldLine == "" {
		return inputErr("/etc/fstab has no line for %s: add one, or mount it by hand, before replacing its disk", dir)
	}
	part := nd.ByID + "-part1"
	newLine := fmt.Sprintf("%s %s ext4 defaults,nofail 0 0", part, dir)
	label := mp.Name + "-" + name
	if len(label) > 16 {
		label = name
	}
	uuid := fsUUID("replace", mp.ID, name, nd.ByID)
	mk := []string{"mkfs.ext4", "-q", "-U", uuid, "-L", label}
	if old.Role != "data" {
		mk = append(mk, "-m", "0", "-T", "largefile4")
	}
	oldUUID := ""
	for _, d := range mp.Disks {
		if d.Dir == dir {
			oldUUID = d.UUID
		}
	}
	pl.Ops = append(pl.Ops,
		Op{Kind: "run", Cmd: []string{"sgdisk", "-n1:0:0", "-t1:8300", nd.ByID}, Why: "One partition across " + nd.Name},
		Op{Kind: "run", Cmd: []string{"udevadm", "settle"}, Why: "Wait for the new partition to appear"},
		Op{Kind: "run", Cmd: append(mk, part), Why: "Format " + nd.Name + " with ext4 for " + name})
	conf := l.conf.ConfigPath
	if mode == "copy" {
		tmp := path.Dir(dir) + "/.new-" + path.Base(dir)
		join := jobs.Step{Kind: "pool-branch", Label: "Put " + name + " back in the mergerfs pool", Dir: dir, Cmd: []string{"setfattr", "-n", "user.mergerfs.branches", "-v", "+>" + dir, mount + "/.mergerfs"}}
		pl.Ops = append(pl.Ops,
			Op{Kind: "run", Cmd: []string{"mkdir", "-p", tmp}, Why: "A temporary mount point for the new disk"},
			Op{Kind: "run", Cmd: []string{"mount", "-t", "ext4", part, tmp}, Why: "Mount the new disk there"},
			Op{Kind: "job", Why: "Copy " + name + ", then swap the disks", Steps: []jobs.Step{
				{Kind: "unit", Label: "Copying " + name + " (first pass)", Cmd: []string{"env", "rsync", "-aHAX", "--info=progress2", dir + "/", tmp + "/"}},
				{Kind: "run", Label: "Take " + name + " out of the mergerfs pool for the last pass", Cmd: []string{"setfattr", "-n", "user.mergerfs.branches", "-v", "-" + dir, mount + "/.mergerfs"}},
				{Kind: "unit", Label: "Copying " + name + " (last pass)", Cmd: []string{"env", "rsync", "-aHAX", "--delete", "--info=progress2", dir + "/", tmp + "/"}},
				{Kind: "run", Label: "Unmount the new disk from its temporary place", Cmd: []string{"umount", tmp}},
				{Kind: "run", Label: "Remove the temporary mount point", Cmd: []string{"rmdir", tmp}},
				{Kind: "run", Label: "Unmount the old disk", Cmd: []string{"umount", dir}},
				{Kind: "run", Label: "Mount the new disk as " + name, Cmd: []string{"mount", "-t", "ext4", part, dir}},
				{Kind: "fstab", Label: "Mount the new disk at boot", Old: oldLine, New: newLine},
				{Kind: "record", Label: "Record the new filesystem", Pool: mp.ID, Dir: dir, Old: oldUUID, New: uuid},
				join},
				// Nothing is written to the new disk through the pool before the
				// last step, so up to there the old disk can take its place again
				// with nothing lost (#499).
				undoFrom: 1, undo: []jobs.Step{
					{Kind: "unmount", Label: "Unmount the new disk from its temporary place", Dir: tmp},
					{Kind: "unmount", Label: "Unmount the new disk", Dir: dir, New: uuid},
					{Kind: "fstab", Label: "Mount the old disk at boot", Old: newLine, New: oldLine},
					{Kind: "record", Label: "Record the old filesystem", Pool: mp.ID, Dir: dir, Old: uuid, New: oldUUID},
					{Kind: "mount", Label: "Mount the old disk as " + name, Dir: dir, Cmd: []string{"mount", dir}},
					join},
				undoDone: "Packrat went back: the old disk is " + name + " as before, in the pool with all its files. If something was using " + dir + ", close it, then replace the disk again"})
		pl.Notes = append(pl.Notes, "Fully protected the whole time: parity still covers "+name+"'s files while they're copied. "+name+" leaves the mergerfs pool only for the last pass, so nothing new lands on it then.")
	} else {
		mounted := old.State == "mounted"
		if mounted {
			pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"umount", dir}, Why: "Unmount the old disk"})
		}
		fstab := replaceLine(l.fstab, oldLine, newLine)
		pl.Ops = append(pl.Ops,
			Op{Kind: "run", Cmd: []string{"mkdir", "-p", dir}, Why: "Its mount point"},
			Op{Kind: "run", Cmd: []string{"mount", "-t", "ext4", part, dir}, Why: "Mount the new disk as " + name},
			backup(pl, Op{Kind: "file", Path: "/etc/fstab", before: l.fstab, after: fstab, Diff: []string{"- " + oldLine, "+ " + newLine}, Why: "Mount the new disk at boot"}),
			Op{Kind: "run", Cmd: []string{"systemctl", "daemon-reload"}, Why: "Let systemd see the change"})
		rec := *mp
		rec.Disks = append([]config.PoolDisk(nil), mp.Disks...)
		known := false
		for i := range rec.Disks {
			if rec.Disks[i].Dir == dir {
				rec.Disks[i].UUID, rec.Disks[i].Rebuilding, known = uuid, true, true
			}
		}
		if !known {
			rec.Disks = append(rec.Disks, config.PoolDisk{Label: name, Dir: dir, UUID: uuid, Rebuilding: true})
		}
		pl.Record = rec
		pl.Ops = append(pl.Ops,
			Op{Kind: "config", Path: m.Store.Dir + "/pools.toml", record: &pl.Record, keepBy: true, Why: "Record the new filesystem", Diff: []string{"~   " + dir + "  filesystem " + uuid}},
			Op{Kind: "job", Why: "Rebuild " + name + " from parity, then check it", Steps: []jobs.Step{
				{Kind: "unit", Label: "Rebuilding " + name + " from parity", Cmd: []string{"snapraid", "-c", conf, "-d", name, "fix"}},
				{Kind: "unit", Label: "Checking what was rebuilt", Cmd: checkCmd(conf, name, old.Role == "data")},
				{Kind: "rebuilt", Label: "Let syncs run again", Pool: mp.ID, Dir: dir}}})
		if old.Role == "data" {
			when := "the last sync"
			if p.LastSync != nil {
				when += " (" + p.LastSync.In(tz.Local()).Format("Jan 2 15:04") + ")"
			}
			pl.Warnings = append(pl.Warnings, "Files changed on "+name+" since "+when+" can't be rebuilt from parity. "+name+"'s files are missing from "+mount+" until the rebuild ends.")
		}
		pl.Notes = append(pl.Notes, "No sync runs until the rebuild and its check have ended well: one in between would lose the files that aren't back yet.")
		pl.Notes = append(pl.Notes, "Run a sync after the rebuild (Maintenance page), so parity matches the new disk.")
	}
	pl.Change = []Change{{name, orStr(old.Disk, "missing"), nd.Name}, {"Usable", human(p.SizeBytes), human(p.SizeBytes)}}
	return nil
}

// Locate turns a disk's bay LED on or off (ledctl, from the ledmon
// package, installed the first time). Owner decision 2026-12-05.
func (m *Manager) Locate(ctx context.Context, disk string, on bool) (string, error) {
	inv, err := m.Inventory(ctx)
	if err != nil {
		return "", err
	}
	d, ok := findDisk(inv, disk)
	if !ok || !sys.ByIDDisk(d.ByID) {
		return "", inputErr("no disk %q with a by-id name", disk)
	}
	arg := "locate=" + d.ByID
	if !on {
		arg = "locate_off=" + d.ByID
	}
	_, err = m.Host.Run(ctx, "ledctl", arg)
	if err != nil && errors.Is(err, sys.ErrNotInstalled) {
		inst := m.Platform.InstallCmd("ledmon")
		ipmiOff := m.Platform.Family == platform.FamilyDebian && sys.LedmonNeedsIPMIOff(m.Host)
		if _, ierr := m.Host.Run(ctx, inst[0], inst[1:]...); ierr != nil {
			return "", fmt.Errorf("installing ledmon (for ledctl): %w", ierr)
		}
		if ipmiOff {
			// not worth refusing to blink a light for
			if _, oerr := m.Host.Run(ctx, sys.OpenIPMIOffCmd[0], sys.OpenIPMIOffCmd[1:]...); oerr != nil {
				slog.Warn("turning openipmi's service off", "error", oerr)
			}
		}
		_, err = m.Host.Run(ctx, "ledctl", arg)
	}
	if err != nil {
		var ee *sys.ExitError
		if errors.As(err, &ee) {
			why := ""
			for _, l := range strings.Split(ee.Stderr, "\n") {
				if strings.Contains(l, "not supported") || strings.Contains(l, "not found") {
					why = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "ledctl:"))
					break
				}
			}
			if why == "" {
				why = "it refused"
			}
			return "", inputErr("this disk's bay has no LED Packrat can blink (%s). Not every backplane or controller has identify LEDs; find the disk by its serial, %s", why, orStr(d.Serial, d.Name))
		}
		return "", err
	}
	if on {
		return "The LED of " + d.Name + "'s bay is blinking (serial " + orStr(d.Serial, "unknown") + "). Turn it off when you've found it.", nil
	}
	return "The LED of " + d.Name + "'s bay is off.", nil
}

// replaceLine puts a line of a file in place of another. Whole lines only:
// the same text in a comment stays.
func replaceLine(text, old, line string) string {
	ls := strings.Split(text, "\n")
	if i := slices.Index(ls, old); i >= 0 {
		ls[i] = line
	}
	return strings.Join(ls, "\n")
}

// checkCmd checks a rebuilt SnapRAID disk. A data disk's files are checked
// against their hashes (-a: no need to read the parity again); a parity
// disk has no files, so its check reads the parity itself (#90).
func checkCmd(conf, name string, data bool) []string {
	if data {
		return []string{"snapraid", "-c", conf, "-d", name, "-a", "check"}
	}
	return []string{"snapraid", "-c", conf, "-d", name, "check"}
}

// wipeWarning names every old disk a plan wipes (#91).
func wipeWarning(olds []disks.Disk) string {
	names := make([]string, len(olds))
	for i, d := range olds {
		names[i] = d.Name
	}
	return "Wipes the old data on " + strings.Join(names, ", ") + ". It can't be recovered afterwards."
}
