package manage

// Mount a single disk (Phase 10, owner 2026-12-12; design
// DiskMount.dc.html): a disk in no pool, used on its own. mount-disk
// mounts the filesystem already on it, as it is; format-disk makes one
// partition and one filesystem (XFS, ext4 or exFAT) on a blank disk, or an
// old one after its serial is typed; unmount-disk takes either off again.
// No records of Packrat's own: the inventory shows a mounted filesystem
// under Other, and /etc/fstab keeps it at boot. NTFS is left out.

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
	"packrat/internal/sys"
)

// mountable: filesystems Packrat mounts from a single disk. Btrfs isn't
// one: it can span disks, so it comes in through Storage › Import.
var mountable = []string{"xfs", "ext4", "ext3", "ext2", "exfat", "vfat"}

// fatLike: no Linux owners or modes; root writes, everyone else reads.
func fatLike(fs string) bool { return fs == "exfat" || fs == "vfat" }

// mountOpts is the mount options for a single disk.
func mountOpts(fs string, ro bool) string {
	// Docker waits for it, so a stack kept on it never starts on the empty
	// mount point (owner, 2026-12-22)
	o := "defaults,nofail,x-systemd.device-timeout=10s," + sys.BeforeDocker
	if fatLike(fs) {
		o += ",umask=0022"
	}
	if ro {
		o += "," + roOpts(fs)
	}
	return o
}

// roOpts: read-only that never writes to the disk (#248). Plain ro still
// replays an XFS log or an ext3/ext4 journal left by an unclean shutdown;
// norecovery and noload skip it, as the probe already does.
func roOpts(fs string) string {
	switch fs {
	case "xfs":
		return "ro,norecovery"
	case "ext3", "ext4":
		return "ro,noload"
	}
	return "ro"
}

// singleDisk finds a disk that is in no pool and not the system's.
func singleDisk(inv *inventory.Inventory, key string) (disks.Disk, error) {
	d, ok := findDisk(inv, key)
	switch {
	case !ok:
		return d, inputErr("no disk %q", key)
	case d.System:
		return d, inputErr("%s holds the system", d.Name)
	case d.Usage != nil && d.Usage.Engine == "filesystem":
		return d, inputErr("%s is mounted already, at %s", d.Name, d.Usage.Pool)
	case d.Usage != nil && d.Usage.Role == inventory.RoleSetup:
		return d, inputErr("%s is being set up for the pool %s", d.Name, d.Usage.Pool)
	case d.Usage != nil:
		return d, inputErr("%s is in the pool %s: it isn't a single disk", d.Name, d.Usage.Pool)
	case !sys.ByIDPath(d.ByID):
		return d, inputErr("%s has no stable /dev/disk/by-id name", d.Name)
	case len(d.Holders) > 0:
		return d, inputErr("%s holds %s", d.Name, strings.Join(d.Holders, ", "))
	}
	return d, nil
}

// mountDir checks a mount point for a single disk.
func (m *Manager) mountDir(ctx context.Context, dir string) error {
	if !sys.MountDir(dir) {
		return inputErr("mount point %q must be a clean path under /mnt, /srv or /media", dir)
	}
	if why := m.mountTaken(ctx, dir); why != "" {
		return inputErr("%s: pick another mount point", why)
	}
	return nil
}

// diskName is a name for a mount point from a label: lowercase letters,
// digits, - and _.
func diskName(label, fallback string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(label) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == ' ' || r == '.':
			b.WriteRune('-')
		}
	}
	if s := strings.Trim(b.String(), "-"); s != "" {
		return s
	}
	return fallback
}

func (m *Manager) planMountDisk(ctx context.Context, o Options, inv *inventory.Inventory) (*Plan, error) {
	if len(o.Disks) != 1 {
		return nil, inputErr("give one disk")
	}
	d, err := singleDisk(inv, o.Disks[0])
	if err != nil {
		return nil, err
	}
	var cands []disks.Partition
	for _, p := range d.Partitions {
		if slices.Contains(mountable, p.FSType) && (o.Partition == "" || o.Partition == p.Name) {
			cands = append(cands, p)
		}
	}
	switch {
	case len(cands) == 0 && o.Partition != "":
		return nil, inputErr("%s has no filesystem Packrat mounts on %s", d.Name, o.Partition)
	case len(cands) == 0:
		var what []string
		for _, p := range d.Partitions {
			if p.FSType != "" {
				what = append(what, p.Name+" ("+p.FSType+")")
			}
		}
		if len(what) > 0 {
			return nil, inputErr("%s has no filesystem Packrat mounts (it has %s; Packrat mounts %s; Btrfs, and an array or pool member, come in through Storage › Import)", d.Name, strings.Join(what, ", "), strings.Join(mountable, ", "))
		}
		return nil, inputErr("%s has no filesystem: format it instead", d.Name)
	case len(cands) > 1:
		var names []string
		for _, p := range cands {
			names = append(names, p.Name)
		}
		return nil, inputErr("%s has %d filesystems (%s): say which with its partition", d.Name, len(cands), strings.Join(names, ", "))
	}
	p := cands[0]
	if len(p.Mountpoints) > 0 {
		return nil, inputErr("%s is mounted already, at %s", p.Name, p.Mountpoints[0])
	}
	fstab, err := m.Host.ReadFile("/etc/fstab")
	if err != nil && !sys.IsNotExist(err) {
		return nil, fmt.Errorf("reading /etc/fstab: %w", err)
	}
	if at := fstabMount(string(fstab), d, p); at != "" {
		return nil, inputErr("/etc/fstab already mounts %s at %s", p.Name, at)
	}
	dev := p.ByID
	if dev == "" && p.Name == d.Name {
		dev = d.ByID
	}
	if !sys.ByIDPath(dev) {
		return nil, inputErr("%s has no stable /dev/disk/by-id name", p.Name)
	}
	name := diskName(p.Label, d.Name)
	dir := orStr(o.Mount, "/mnt/disk/"+name)
	if err := m.mountDir(ctx, dir); err != nil {
		return nil, err
	}
	pl := &Plan{Action: "mount-disk", Pool: d.Name, Name: dir, Engine: "filesystem", RunsCommands: true, stamp: m.now().UTC().Format("20060102-150405")}
	pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"mkdir", "-p", dir}, Why: "Create the mount point"})
	if o.Persist {
		if p.UUID == "" {
			return nil, inputErr("%s's filesystem has no UUID, so it can't be mounted at boot: mount it only until restart", p.Name)
		}
		matches := 0
		for _, disk := range inv.Disks {
			for _, part := range disk.Partitions {
				if strings.EqualFold(p.UUID, part.UUID) {
					matches++
				}
			}
		}
		if matches != 1 {
			return nil, inputErr("filesystem UUID %s is not unique: mount it only until restart by its by-id path", p.UUID)
		}
		pl.source = dev
		line := fmt.Sprintf("UUID=%s %s %s %s 0 0", p.UUID, dir, p.FSType, mountOpts(p.FSType, o.ReadOnly))
		pl.Ops = append(pl.Ops,
			backup(pl, Op{Kind: "file", Path: "/etc/fstab", before: string(fstab), after: appendLine(string(fstab), line), Diff: []string{"+ " + line},
				Why: "Mount it at boot (nofail: a disk that isn't there never blocks booting)"}),
			Op{Kind: "run", Cmd: []string{"systemctl", "daemon-reload"}, Why: "Let systemd see the new fstab entry"},
			Op{Kind: "run", Cmd: []string{"mount", dir}, Why: "Mount it"})
	} else {
		cmd := []string{"mount"}
		if o.ReadOnly {
			cmd = append(cmd, "-o", roOpts(p.FSType))
		}
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: append(cmd, "-t", p.FSType, dev, dir), Why: "Mount it until the next restart"})
	}
	pl.Notes = append(pl.Notes, "Nothing on the disk changes. It shows under Storage › Other, where it can be shared, opened in Files and used for backups.")
	if fatLike(p.FSType) {
		pl.Notes = append(pl.Notes, p.FSType+" keeps no Linux owners: root writes, and everyone who can open it reads. It suits copying files off or moving them between computers.")
	}
	if o.ReadOnly {
		pl.Notes = append(pl.Notes, "Read-only: nothing can change the files on it.")
	}
	pl.Pkr = "pkr disk mount " + d.Name + " --mount " + dir
	if o.ReadOnly {
		pl.Pkr += " --read-only"
		if roOpts(p.FSType) != "ro" {
			pl.Notes = append(pl.Notes, "Read-only skips replaying the "+p.FSType+" journal, which would write to the disk: if it wasn't cleanly unmounted, the newest changes may be missing until it's mounted read-write.")
		}
	}
	if !o.Persist {
		pl.Pkr += " --once"
	}
	if o.Partition != "" {
		pl.Pkr += " --partition " + o.Partition
	}
	return pl, nil
}

var fsLabelMax = map[string]int{"xfs": 12, "ext4": 16, "exfat": 11}

func (m *Manager) planFormatDisk(ctx context.Context, o Options, inv *inventory.Inventory, managed []config.ManagedPool) (*Plan, error) {
	if len(o.Disks) != 1 {
		return nil, inputErr("give one disk")
	}
	d, err := singleDisk(inv, o.Disks[0])
	if err != nil {
		return nil, err
	}
	name := o.Pool
	if !sys.PoolName(name) || strings.ContainsAny(name, ".:") {
		return nil, inputErr("%q isn't a valid name: letters, digits, - and _, starting with a letter", name)
	}
	fs := orStr(o.FS, "xfs")
	max, ok := fsLabelMax[fs]
	if !ok {
		return nil, inputErr("filesystem: xfs, ext4 or exfat")
	}
	label := name
	if len(label) > max {
		label = label[:max]
	}
	bd := m.builderDisk(d, managed, inv)
	var olds []disks.Disk
	switch bd.State {
	case "in-use":
		return nil, inputErr("%s can't be formatted (%s)", d.Name, bd.Reason)
	case "old":
		typed := strings.TrimSpace(o.Wipe[d.Name])
		if typed == "" {
			typed = strings.TrimSpace(o.Wipe[d.ByID])
		}
		if !strings.EqualFold(typed, bd.Confirm) {
			return nil, inputErr("%s has old data (%s): type its serial, %s, to erase it", d.Name, bd.Old, bd.Confirm)
		}
		olds = append(olds, d)
	}
	dir := orStr(o.Mount, "/mnt/disk/"+name)
	if err := m.mountDir(ctx, dir); err != nil {
		return nil, err
	}
	pl := &Plan{Action: "format-disk", Pool: d.Name, Name: dir, Engine: "filesystem", RunsCommands: true, stamp: m.now().UTC().Format("20060102-150405")}
	if fs == "exfat" {
		// (mkfs.exfat exits 1 even for -V, so look for the program itself)
		if _, err := m.Host.ModTime("/usr/sbin/mkfs.exfat"); err != nil {
			pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: m.Platform.InstallCmd("exfatprogs"), Why: "Install exfatprogs, which makes exFAT filesystems"})
		}
	}
	need := []string{"wipefs", "sgdisk", "udevadm"}
	if fs != "exfat" {
		need = append(need, "mkfs."+fs)
	}
	if missing := m.lacks(ctx, need...); len(missing) > 0 {
		return nil, inputErr("cannot format without %s: install the storage tools first", strings.Join(missing, ", "))
	}
	pl.Ops = append(pl.Ops, wipeOps([]disks.Disk{d}, olds)...)
	guid := fsUUID("single", d.ByID, name)
	ptype := "8300" // Linux filesystem
	if fs == "exfat" {
		ptype = "0700" // basic data: Windows and macOS see it
	}
	part := d.ByID + "-part1"
	mkfs := map[string][]string{
		"xfs":   {"mkfs.xfs", "-L", label, part},
		"ext4":  {"mkfs.ext4", "-q", "-L", label, part},
		"exfat": {"mkfs.exfat", "-L", label, part},
	}[fs]
	fstab, err := m.Host.ReadFile("/etc/fstab")
	if err != nil && !sys.IsNotExist(err) {
		return nil, fmt.Errorf("reading /etc/fstab: %w", err)
	}
	line := fmt.Sprintf("PARTUUID=%s %s %s %s 0 0", guid, dir, fs, mountOpts(fs, false))
	pl.Ops = append(pl.Ops,
		Op{Kind: "run", Cmd: []string{"sgdisk", "-n1:0:0", "-t1:" + ptype, "-u1:" + guid, d.ByID}, Why: "Make one partition over the whole disk"},
		Op{Kind: "run", Cmd: []string{"udevadm", "settle"}, Why: "Wait for the system to see the new partition"},
		Op{Kind: "run", Cmd: mkfs, Why: "Format it with " + fs},
		Op{Kind: "run", Cmd: []string{"mkdir", "-p", dir}, Why: "Create the mount point"},
		backup(pl, Op{Kind: "file", Path: "/etc/fstab", before: string(fstab), after: appendLine(string(fstab), line), Diff: []string{"+ " + line},
			Why: "Mount it at boot (nofail: a disk that isn't there never blocks booting)"}),
		Op{Kind: "run", Cmd: []string{"systemctl", "daemon-reload"}, Why: "Let systemd see the new fstab entry"},
		Op{Kind: "run", Cmd: []string{"mount", dir}, Why: "Mount it"})
	pl.Warnings = append(pl.Warnings, "Erases everything on "+d.Name+". A single disk has no redundancy: if it fails, what's on it is lost.")
	if fatLike(fs) {
		pl.Notes = append(pl.Notes, "exFAT keeps no Linux owners: root writes, and everyone who can open it reads. Windows and macOS read and write it too.")
	}
	pl.Notes = append(pl.Notes, "It shows under Storage › Other, where it can be shared, opened in Files and used for backups.")
	pl.Pkr = "pkr disk format " + d.Name + " --name " + name + " --fs " + fs
	if dir != "/mnt/disk/"+name {
		pl.Pkr += " --mount " + dir
	}
	if len(olds) > 0 {
		pl.Pkr += wipeFlag(olds)
	}
	return pl, nil
}

// removeLine drops /etc/fstab's lines that mount at dir.
// removeLine takes out the fstab lines that mount this filesystem at dir:
// the mount point and the source (UUID=, PARTUUID=, a by-id or device
// path) must both match (#267). A line for dir with another source is
// left and returned in others.
func removeLine(fstab, dir string, sources []string) (string, []string, []string) {
	var keep, gone, others []string
	for _, l := range strings.SplitAfter(fstab, "\n") {
		f := strings.Fields(l)
		if len(f) >= 2 && !strings.HasPrefix(f[0], "#") && path.Clean(unescapeMount(f[1])) == dir {
			if slices.Contains(sources, f[0]) {
				gone = append(gone, "- "+strings.TrimRight(l, "\n"))
				continue
			}
			others = append(others, strings.TrimRight(l, "\n"))
		}
		keep = append(keep, l)
	}
	return strings.Join(keep, ""), gone, others
}

// fsSources: the ways an fstab line can name the filesystem mounted at dir.
func fsSources(d *disks.Disk, dir string) (sources []string, byID string) {
	for _, p := range d.Partitions {
		if !slices.ContainsFunc(p.Mountpoints, func(m string) bool { return path.Clean(m) == dir }) {
			continue
		}
		if p.UUID != "" {
			sources = append(sources, "UUID="+p.UUID, "/dev/disk/by-uuid/"+p.UUID)
		}
		if p.PartUUID != "" {
			sources = append(sources, "PARTUUID="+p.PartUUID, "/dev/disk/by-partuuid/"+p.PartUUID)
		}
		if p.ByID != "" {
			sources = append(sources, p.ByID)
			byID = p.ByID
		}
		if p.Path != "" {
			sources = append(sources, p.Path)
		}
	}
	return sources, byID
}

func (m *Manager) planUnmountDisk(ctx context.Context, o Options, inv *inventory.Inventory) (*Plan, error) {
	dir := path.Clean(o.Pool)
	var d *disks.Disk
	for i := range inv.Disks {
		if u := inv.Disks[i].Usage; u != nil && u.Engine == "filesystem" && u.Pool == dir {
			d = &inv.Disks[i]
		}
	}
	if d == nil {
		return nil, inputErr("no single disk is mounted at %s", dir)
	}
	if d.System || !sys.MountDir(dir) {
		return nil, inputErr("%s isn't a single disk Packrat can unmount (only under /mnt, /srv or /media, never the system's)", dir)
	}
	if sh, err := m.Store.Shares(); err != nil {
		return nil, err
	} else {
		for _, s := range sh.Shares {
			if p := path.Clean(s.Path); p == dir || strings.HasPrefix(p, dir+"/") {
				return nil, inputErr("the share %s is on it: stop sharing it first", s.Name)
			}
		}
	}
	if st, err := m.Store.Stacks(); err != nil {
		return nil, err
	} else {
		for _, s := range st.Stacks {
			if strings.HasPrefix(path.Clean(s.Dir)+"/", dir+"/") {
				return nil, inputErr("the stack %s is on it: stop it and stop managing it first (Docker)", s.Name)
			}
		}
	}
	if b, err := m.busy(jobs.DiskUse(dir)); err != nil {
		return nil, err
	} else if b != "" {
		return nil, inputErr("%s uses this disk: cancel it on the Jobs page or let it finish first", b)
	}
	syncs, err := m.Store.Syncs()
	if err != nil {
		return nil, err
	}
	// busy: a job runs under this name; busyErr keeps a failed read
	var busyErr error
	busy := func(id string) bool {
		b, err := m.busy(id)
		if err != nil {
			busyErr = err
		}
		return b != ""
	}
	dependent := func(name, local string, enabled bool) bool {
		return strings.HasPrefix(path.Clean(local)+"/", dir+"/") && (enabled || busy("rsync-"+name))
	}
	for _, j := range syncs.Rsync {
		if dependent(j.Name, j.Local, j.Enabled) {
			return nil, inputErr("sync job %s uses this disk: pause it and wait for any running transfer before unmounting", j.Name)
		}
	}
	for _, j := range syncs.Rclone {
		if dependent(j.Name, j.From, j.Enabled) || dependent(j.Name, j.To, j.Enabled) {
			return nil, inputErr("rclone job %s uses this disk: pause it and wait for any running transfer before unmounting", j.Name)
		}
	}
	// a restic plan would back up the empty mount point, and its retention
	// could then drop the good snapshots (#393). Its folder may also hold
	// the mount point.
	bk, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	in := func(p, parent string) bool { return strings.HasPrefix(path.Clean(p)+"/", path.Clean(parent)+"/") }
	for _, p := range bk.Restic {
		uses := p.Repo.Kind == "local" && in(p.Repo.Path, dir)
		for _, s := range p.Reads() {
			uses = uses || in(s, dir) || in(dir, s)
		}
		if uses && (p.Enabled || busy("restic-"+p.Name)) {
			return nil, inputErr("the %s plan %s uses this disk: turn it off and wait for any running backup before unmounting", p.Repo.Tool(), p.Name)
		}
	}
	for _, r := range bk.Repos {
		if r.Repo.Kind == "local" && in(r.Repo.Path, dir) && bk.SettingsUses(r.Name) {
			return nil, inputErr("this NAS's settings are backed up to %s, on this disk: pick another repository for them, or turn that off, before unmounting (Backups › Settings)", r.Name)
		}
		if r.Repo.Kind == "local" && in(r.Repo.Path, dir) && busy("restic-repo-"+r.Name) {
			return nil, inputErr("a job is using the %s repository %s on this disk: wait until it's done", r.Repo.Tool(), r.Name)
		}
	}
	for _, c := range bk.Copies {
		for _, n := range []string{c.From, c.To} {
			if r, ok := bk.Repo(n); ok && r.Repo.Kind == "local" && in(r.Repo.Path, dir) && (c.Enabled || busy("restic-copy."+c.Name)) {
				return nil, inputErr("the restic copy %s uses this disk: turn it off and wait for any running copy before unmounting", c.Name)
			}
		}
	}
	if busyErr != nil {
		return nil, busyErr
	}
	// a container keeps a disk mounted that's unmounted here, and goes on
	// writing to it (#474)
	if m.Docker != nil {
		ov, err := m.Docker.Read(ctx)
		if err != nil {
			return nil, inputErr("Packrat can't check which containers use this disk (%v)", err)
		}
		if ov.Installed && !ov.Running && !m.Docker.Stopped(ctx) {
			return nil, inputErr("Packrat can't check which containers use this disk: Docker doesn't answer, and it isn't stopped. Start it again on the Docker page first")
		}
		if ov.Running {
			names, err := m.Docker.Mounting(ctx, func(p string) bool { return under(p, []string{dir}) })
			if err != nil {
				return nil, inputErr("Packrat can't check which containers use this disk (%v)", err)
			}
			if len(names) > 0 {
				return nil, inputErr("%s %s a folder on this disk mounted: stop %s first (docker stop %s)", strings.Join(names, ", "), plural(len(names), "has", "have"), plural(len(names), "it", "them"), strings.Join(names, " "))
			}
		}
	}
	pl := &Plan{Action: "unmount-disk", Pool: d.Name, Name: dir, Engine: "filesystem", RunsCommands: true, stamp: m.now().UTC().Format("20060102-150405")}
	sources, byID := fsSources(d, dir)
	// the review is of this filesystem: another disk mounted at the same
	// name and folder later is a different plan (#267)
	pl.source = byID
	if len(sources) > 0 {
		pl.source = byID + " " + sources[0]
	}
	pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"umount", dir}, Why: "Unmount it (refused while something has files open on it)"})
	fstab, err := m.Host.ReadFile("/etc/fstab")
	if err != nil && !sys.IsNotExist(err) {
		return nil, fmt.Errorf("reading /etc/fstab: %w", err)
	}
	after, gone, others := removeLine(string(fstab), dir, sources)
	if len(others) > 0 {
		pl.Warnings = append(pl.Warnings, "/etc/fstab also mounts something else at "+dir+" ("+strings.Join(others, "; ")+"): left as it is")
	}
	if len(gone) > 0 {
		pl.Ops = append(pl.Ops,
			backup(pl, Op{Kind: "file", Path: "/etc/fstab", before: string(fstab), after: after, Diff: gone, Why: "Stop mounting it at boot"}),
			Op{Kind: "run", Cmd: []string{"systemctl", "daemon-reload"}, Why: "Let systemd forget the fstab entry"})
	}
	pl.Notes = append(pl.Notes, "Nothing on the disk changes; the empty mount point stays. "+d.Name+" shows as Unassigned again, ready to unplug, mount again or use in a pool.")
	pl.Pkr = "pkr disk unmount " + dir
	return pl, nil
}
