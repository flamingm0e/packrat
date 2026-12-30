package manage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/schedule"
	"packrat/internal/sys"
)

// The pool builder (Phase 5): new ZFS pools, mdadm arrays and SnapRAID +
// mergerfs arrays on disks nothing uses. Owner decisions 2026-12-05: blank
// disks, or disks with old signatures (not mounted, in no pool) once the
// operator types the disk's serial, wiped in the plan; SnapRAID disks get
// ext4 (parity with no reserved blocks).

// BuilderDisk is a disk and whether the builder may use it.
type BuilderDisk struct {
	Name       string `json:"name"`
	ByID       string `json:"by_id"`
	Model      string `json:"model,omitempty"`
	Serial     string `json:"serial,omitempty"`
	SizeBytes  int64  `json:"size_bytes"`
	Rotational bool   `json:"rotational"`
	Transport  string `json:"transport,omitempty"`
	// State: blank (nothing on it), old (old signatures: usable after
	// typing Confirm), in-use (never offered; Reason says why).
	State  string `json:"state"`
	Old    string `json:"old,omitempty"`    // what's on an old disk
	Reason string `json:"reason,omitempty"` // why an in-use disk can't be used
	// Confirm is what to type to wipe an old disk: its serial (or its
	// name when the disk reports no serial).
	Confirm string `json:"confirm,omitempty"`
}

// Builder is GET /api/v1/builder.
type Builder struct {
	Disks []BuilderDisk `json:"disks"`
	// SnapRAID is "" when a SnapRAID array can be created, else why not
	// (one array per system).
	SnapRAID string `json:"snapraid,omitempty"`
	// Btrfs is "" when this kernel can mount Btrfs, else why not (Rocky
	// Linux and RHEL leave the module out).
	Btrfs string `json:"btrfs,omitempty"`
	// Creating is the pool being made right now: no other can be started
	// until it is done.
	Creating *inventory.Setup `json:"creating,omitempty"`
}

// Layouts each engine offers, with the fewest disks each needs.
var layouts = map[string][]struct {
	Name string
	Min  int
}{
	"zfs":   {{"mirror", 2}, {"raidz1", 3}, {"raidz2", 4}, {"raidz3", 5}},
	"mdadm": {{"raid1", 2}, {"raid5", 3}, {"raid6", 4}, {"raid10", 4}},
	// Btrfs RAID5/6 are never offered: they can lose data after a crash
	// (architecture, Btrfs row).
	"btrfs": {{"single", 1}, {"raid1", 2}, {"raid1c3", 3}},
}

// btrfsMeta: the metadata profiles each data profile may use, the
// default first, with the fewest devices each needs.
var btrfsMeta = map[string][]string{"single": {"raid1", "dup", "single"}, "raid1": {"raid1", "raid1c3"}, "raid1c3": {"raid1c3", "raid1c4"}}
var btrfsMetaMin = map[string]int{"single": 1, "dup": 1, "raid1": 2, "raid1c3": 3, "raid1c4": 4}

// btrfsMissing says why this kernel can't mount Btrfs ("" when it can).
func (m *Manager) btrfsMissing() string {
	switch state, kernel := sys.BtrfsModule(m.Host); state {
	case sys.BtrfsModuleOK:
		return ""
	case sys.BtrfsModuleMissing:
		return "The running kernel's Btrfs module isn't installed (it comes with the kernel-modules package), so a Btrfs pool can't be mounted yet. Install Btrfs again from System › Storage tools, or run dnf install (or, if it's installed, dnf reinstall) kernel-modules-" + kernel + "."
	case sys.BtrfsModuleUnindexed:
		return "The running kernel's Btrfs module is there, but the kernel's module index doesn't list it (depmod hasn't run for this kernel), so it can't be loaded. Install Btrfs again from System › Storage tools, or run depmod -a " + kernel + "."
	}
	return "This system's kernel has no Btrfs module (Rocky Linux and RHEL leave it out), so a Btrfs pool can't be made here."
}

// BuilderDisks lists every disk with what the builder may do with it.
func (m *Manager) BuilderDisks(ctx context.Context) (*Builder, error) {
	inv, err := m.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	managed, err := m.Store.Pools()
	if err != nil {
		return nil, err
	}
	b := &Builder{Disks: []BuilderDisk{}, SnapRAID: m.snapraidBlocked(inv), Btrfs: m.btrfsMissing(), Creating: m.SettingUp()}
	for _, d := range inv.Disks {
		b.Disks = append(b.Disks, m.builderDisk(d, managed, inv))
	}
	return b, nil
}

func (m *Manager) snapraidBlocked(inv *inventory.Inventory) string {
	for _, p := range inv.Pools {
		if p.Engine == "snapraid" {
			return "This system already has a SnapRAID array (" + p.Name + "). SnapRAID runs one array per system: add disks to it instead."
		}
	}
	if cur, err := m.Host.ReadFile("/etc/snapraid.conf"); err == nil && len(strings.TrimSpace(string(cur))) > 0 {
		return "This system already has /etc/snapraid.conf. SnapRAID runs one array per system."
	}
	return ""
}

// unreadOwners: the warnings of storage engines that couldn't be read and
// could own this disk, going by the signatures on it (blkid's, through
// lsblk). A disk with nothing Packrat recognizes could be anyone's.
func unreadOwners(warnings []string, d disks.Disk) []string {
	var fs []string
	unknown := len(d.Partitions) == 0 && d.PTType != "" // a partition table, nothing in it
	for _, p := range d.Partitions {
		if p.FSType == "" {
			unknown = true
			continue
		}
		fs = append(fs, p.FSType)
	}
	claims := map[string][]string{ // engine (warning prefix) → signatures it could own
		"ZFS: ":      {"zfs_member"},
		"mdadm: ":    {"linux_raid_member"},
		"Btrfs: ":    {"btrfs"},
		"SnapRAID: ": {"xfs", "ext4"},
		"mergerfs: ": {"xfs", "ext4"},
	}
	var out []string
	for _, w := range warnings {
		owns := unknown
		matched := false
		for prefix, sigs := range claims {
			if strings.HasPrefix(w, prefix) {
				matched = true
				for _, f := range fs {
					if slices.Contains(sigs, f) {
						owns = true
					}
				}
			}
		}
		if !matched || owns { // a warning Packrat can't place blocks every disk
			out = append(out, w)
		}
	}
	return out
}

// deadBtrfs: the disk's "pool" is a Btrfs filesystem that isn't mounted,
// on a system whose kernel can't mount Btrfs at all (Rocky Linux, RHEL).
// Nothing can use it here, so it can't be imported, managed or destroyed
// either: it's old data, offered for wiping after the typed serial like
// any other (#135: the owner was left with disks nothing could free).
func (m *Manager) deadBtrfs(d disks.Disk, inv *inventory.Inventory) bool {
	if d.Usage == nil || d.Usage.Engine != "btrfs" || inv == nil {
		return false
	}
	for _, p := range inv.Pools {
		if p.Engine == "btrfs" && p.Name == d.Usage.Pool && p.Imported {
			return false
		}
	}
	state, _ := sys.BtrfsModule(m.Host)
	return state == sys.BtrfsModuleAbsent
}

// builderDisk decides whether a disk is blank, old or in use. Anything
// unsure counts as in use: the builder never offers a disk it can't
// account for.
func (m *Manager) builderDisk(d disks.Disk, managed []config.ManagedPool, inv *inventory.Inventory) BuilderDisk {
	bd := BuilderDisk{Name: d.Name, ByID: d.ByID, Model: d.Model, Serial: d.Serial, SizeBytes: d.SizeBytes,
		Rotational: d.Rotational, Transport: d.Transport, State: "blank"}
	inUse := func(why string) BuilderDisk {
		bd.State, bd.Reason = "in-use", why
		return bd
	}
	switch {
	case d.System:
		return inUse("holds the system")
	case d.Usage != nil && d.Usage.Role == inventory.RoleSetup:
		return inUse("being set up for " + d.Usage.Pool)
	case d.Usage != nil && d.Usage.Engine == "filesystem":
		return inUse("mounted at " + d.Usage.Pool)
	case d.Usage != nil && !m.deadBtrfs(d, inv):
		return inUse(fmt.Sprintf("in pool %s (%s)", d.Usage.Pool, d.Usage.Role))
	case !sys.ByIDPath(d.ByID):
		return inUse("has no stable /dev/disk/by-id name")
	case d.SizeBytes < 1<<30:
		return inUse("smaller than 1 GB")
	}
	// Something is built on it: an LVM volume, opened LUKS, an md array
	// (#83). Mounted or not, the disk is somebody's.
	if len(d.Holders) > 0 {
		return inUse("holds " + strings.Join(d.Holders, ", "))
	}
	// No /etc/fstab means nothing in it; one Packrat can't read could
	// mount this disk at boot, and unsure counts as in use (#165).
	fstab, err := m.Host.ReadFile("/etc/fstab")
	if err != nil && !errors.Is(err, fs.ErrNotExist) && len(d.Partitions) > 0 {
		return inUse("/etc/fstab can't be read to check that it doesn't mount this disk: " + err.Error())
	}
	for _, p := range d.Partitions {
		if len(p.Mountpoints) > 0 {
			return inUse("mounted at " + p.Mountpoints[0])
		}
		// Not mounted right now, but this system mounts it (a SnapRAID
		// disk that is offline, a backup disk mounted on demand).
		if at := fstabMount(string(fstab), d, p); at != "" {
			return inUse("listed in /etc/fstab (" + at + "): remove that line first if the disk is free")
		}
		for _, mp := range managed {
			for _, k := range mp.Disks {
				if k.UUID != "" && strings.EqualFold(k.UUID, p.UUID) {
					return inUse("a disk of " + mp.Name + ", managed by Packrat")
				}
			}
		}
	}
	var what []string
	for _, p := range d.Partitions {
		if p.FSType == "" {
			continue
		}
		s := p.FSType
		if p.Label != "" {
			s += " “" + p.Label + "”"
		}
		if p.FSUsed > 0 {
			s += ", " + human(p.FSUsed) + " used"
		}
		what = append(what, s)
	}
	// SnapRAID data the disk scan found makes the warning plainer.
	if pr := m.LastProbe(); pr != nil {
		for _, f := range pr.Filesystems {
			if f.Disk == d.Name && (f.Content != nil || f.Config != "" || len(f.ParityFiles) > 0) {
				what = append(what, "SnapRAID files on "+f.Partition+" (found by the disk scan)")
				break
			}
		}
	}
	parts := 0
	for _, p := range d.Partitions {
		if p.Name != d.Name {
			parts++
		}
	}
	switch {
	case len(what) > 0:
		bd.Old = strings.Join(what, "; ")
	case parts > 0:
		bd.Old = plural(parts, "1 partition", fmt.Sprintf("%d partitions", parts)) + ", no filesystem Packrat recognizes"
	case d.PTType != "":
		// an empty partition table still isn't blank: it's wiped like
		// any other old disk, so partitioning starts clean (#86)
		bd.Old = "an empty " + ptName(d.PTType) + " partition table"
	default:
		return bd
	}
	// A storage engine couldn't be read: a disk with something on it that
	// engine could own isn't offered for wiping (#83). What's on it says
	// which engines could: a btrfs disk can't be a ZFS member (#135, a
	// host whose ZFS module wasn't loaded kept a dead Btrfs pool's disks).
	if inv != nil {
		if ws := unreadOwners(inv.Warnings, d); len(ws) > 0 {
			return inUse("has old data (" + bd.Old + "), and Packrat couldn't read all the storage on this system (" + strings.Join(ws, "; ") + "), so it can't tell whether the disk is in use")
		}
	}
	bd.State, bd.Confirm = "old", d.Serial
	if bd.Confirm == "" {
		bd.Confirm = d.Name
	}
	return bd
}

func human(n int64) string {
	// Binary units, as the web UI and pkr show sizes (GiB, TiB).
	const tib, gib = 1 << 40, 1 << 30
	switch {
	case n >= tib:
		return strconv.FormatFloat(float64(n)/tib, 'f', 1, 64) + " TiB"
	case n >= gib:
		return strconv.FormatFloat(float64(n)/gib, 'f', 1, 64) + " GiB"
	}
	return strconv.FormatFloat(float64(n)/(1<<20), 'f', 0, 64) + " MiB"
}

// derived returns a stable identifier for a new array or filesystem, so
// the plan (and its revision) is the same when it is planned again at
// apply time.
func derived(parts ...string) []byte {
	h := sha256.Sum256([]byte("packrat-create\x00" + strings.Join(parts, "\x00")))
	return h[:16]
}

func fsUUID(parts ...string) string {
	b := derived(parts...)
	b[6] = b[6]&0x0f | 0x40 // version 4 shape
	b[8] = b[8]&0x3f | 0x80
	x := hex.EncodeToString(b)
	return x[0:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:32]
}

func mdUUIDFor(parts ...string) string {
	x := hex.EncodeToString(derived(parts...))
	return x[0:8] + ":" + x[8:16] + ":" + x[16:24] + ":" + x[24:32]
}

// planCreate plans a new pool.
func (m *Manager) planCreate(ctx context.Context, o Options, inv *inventory.Inventory, managed []config.ManagedPool) (*Plan, error) {
	name := o.Pool
	if !sys.PoolName(name) || strings.ContainsAny(name, ".:") {
		return nil, inputErr("%q is not a valid pool name: letters, digits, - and _, starting with a letter", name)
	}
	for _, p := range inv.Pools {
		if strings.EqualFold(p.Name, name) || strings.EqualFold(strings.TrimPrefix(p.Name, "md/"), name) || strings.EqualFold(p.Device, name) {
			return nil, inputErr("there is already a pool named %s", p.Name)
		}
	}
	for _, mp := range managed {
		if strings.EqualFold(mp.Name, name) {
			return nil, inputErr("Packrat already manages a pool named %s", mp.Name)
		}
	}
	if len(o.Disks) == 0 {
		return nil, inputErr("pick the disks for the pool")
	}
	// Resolve and check every disk, in the order given.
	var picked []disks.Disk
	var olds []disks.Disk
	seen := map[string]bool{}
	for _, key := range o.Disks {
		d, ok := findDisk(inv, key)
		if !ok {
			return nil, inputErr("no disk %q", key)
		}
		if seen[d.ByID] {
			return nil, inputErr("%s is listed twice", d.Name)
		}
		seen[d.ByID] = true
		bd := m.builderDisk(d, managed, inv)
		switch bd.State {
		case "in-use":
			return nil, inputErr("%s can't be used (%s)", d.Name, bd.Reason)
		case "old":
			typed := strings.TrimSpace(o.Wipe[d.Name])
			if typed == "" {
				typed = strings.TrimSpace(o.Wipe[d.ByID])
			}
			if !strings.EqualFold(typed, bd.Confirm) {
				return nil, inputErr("%s has old data (%s): type its serial, %s, to wipe it", d.Name, bd.Old, bd.Confirm)
			}
			olds = append(olds, d)
		}
		picked = append(picked, d)
	}
	for k := range o.Wipe {
		if !slices.ContainsFunc(picked, func(d disks.Disk) bool { return d.Name == k || d.ByID == k }) {
			return nil, inputErr("--wipe names %s, which is not one of the pool's disks", k)
		}
	}
	pl := &Plan{Action: "create", Name: name, Engine: o.Engine, RunsCommands: true, stamp: m.now().UTC().Format("20060102-150405")}
	if o.Engine == "btrfs" && m.btrfsMissing() != "" {
		return nil, inputErr("%s", m.btrfsMissing())
	}
	if missing := m.missingTools(ctx, o, len(olds) > 0); len(missing) > 0 {
		return nil, missingErr(missing, "the pool can't be made")
	}
	if o.Engine == "btrfs" {
		// the kernel must load Btrfs before any disk is touched (#135)
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"modprobe", "btrfs"}, Why: "Load the kernel's Btrfs module (nothing is touched if it can't)"})
	}
	pl.Ops = append(pl.Ops, wipeOps(picked, olds)...)
	var err error
	switch o.Engine {
	case "zfs":
		err = m.createZFS(ctx, pl, o, picked)
	case "mdadm":
		err = m.createMD(ctx, pl, o, picked)
	case "snapraid":
		if why := m.snapraidBlocked(inv); why != "" {
			return nil, inputErr("%s", why)
		}
		err = m.createSnapRAID(ctx, pl, o, picked)
	case "btrfs":
		if why := m.btrfsMissing(); why != "" {
			return nil, inputErr("%s", why)
		}
		err = m.createBtrfs(ctx, pl, o, picked)
	default:
		return nil, inputErr("unknown engine %q (zfs, mdadm, snapraid or btrfs)", o.Engine)
	}
	if err != nil {
		return nil, err
	}
	pl.Pool = pl.Record.ID
	var sizes []int64
	for _, d := range picked {
		sizes = append(sizes, d.SizeBytes)
	}
	slices.Sort(sizes)
	if o.Engine == "mdadm" && sizes[len(sizes)-1] > sizes[0]+sizes[0]/10 {
		pl.Warnings = append(pl.Warnings, fmt.Sprintf("The disks differ in size: every disk counts as the smallest (%s), so the larger ones waste space.", human(sizes[0])))
	}
	if len(olds) > 0 {
		var n []string
		for _, d := range olds {
			n = append(n, d.Name)
		}
		pl.Warnings = append(pl.Warnings, "Wipes the old data on "+strings.Join(n, ", ")+". It can't be recovered afterwards.")
	}
	var names, wipes []string
	for _, d := range picked {
		names = append(names, d.Name)
	}
	for _, d := range olds {
		c := d.Serial
		if c == "" {
			c = d.Name
		}
		wipes = append(wipes, d.Name+"="+c)
	}
	pl.Pkr = "pkr pool create " + name + " --engine " + o.Engine + pl.Pkr + " --disks " + strings.Join(names, ",")
	if len(wipes) > 0 {
		pl.Pkr += " --wipe " + strings.Join(wipes, ",")
	}
	all := schedule.Detect(m.Host)
	t := schedule.Target{Engine: pl.Engine, Name: pl.Name, Mount: pl.Record.Mount}
	pl.Schedules = orEmpty(schedule.ForPool(all, t))
	m.planSchedules(pl, o, managed, inv, all, t)
	pl.Pkr += pkrCommon(o)
	pl.Ops = append(pl.Ops, Op{Kind: "config", Path: m.Store.Dir + "/pools.toml", record: &pl.Record,
		Why: "Record the pool as managed by Packrat", Diff: recordDiff(pl.Record)})
	if err := m.planSpindown(ctx, pl, o, picked); err != nil {
		return nil, err
	}
	if o.Engine == "snapraid" || o.Engine == "mdadm" {
		if err := createAsJob(pl, picked); err != nil {
			return nil, err
		}
	}
	pl.Text = text(pl.Ops)
	return pl, nil
}

// backup adds a backup of a file the builder changes to its op, named
// like the other backups (/etc/packrat/backup/etc_fstab.<time>).
func backup(pl *Plan, op Op) Op {
	if op.before != "" {
		op.Diff = append(op.Diff, "  backup: /etc/packrat/backup/"+strings.ReplaceAll(strings.TrimPrefix(op.Path, "/"), "/", "_")+"."+pl.stamp)
	}
	return op
}

// findDisk finds a disk by name (sdb), /dev path or by-id path.
func findDisk(inv *inventory.Inventory, key string) (disks.Disk, bool) {
	for _, d := range inv.Disks {
		if d.Name == key || d.Path == key || (d.ByID != "" && d.ByID == key) || "/dev/"+d.Name == key {
			return d, true
		}
	}
	return disks.Disk{}, false
}

func layoutMin(engine, layout string) (int, bool) {
	for _, l := range layouts[engine] {
		if l.Name == layout {
			return l.Min, true
		}
	}
	return 0, false
}

func byIDs(ds []disks.Disk) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.ByID)
	}
	return out
}

func (m *Manager) createZFS(ctx context.Context, pl *Plan, o Options, ds []disks.Disk) error {
	layout := orStr(o.Layout, "raidz2")
	need, ok := layoutMin("zfs", layout)
	if !ok {
		return inputErr("unknown ZFS layout %q (mirror, raidz1, raidz2 or raidz3)", layout)
	}
	if len(ds) < need {
		return inputErr("%s needs at least %d disks", layout, need)
	}
	// zpool create refuses a mirror or raidz whose disks differ by more
	// than 16 MiB (ZPOOL_FUZZ) unless forced, and forcing would also skip
	// its in-use checks: refuse here, before any disk is wiped.
	small, large := ds[0].SizeBytes, ds[0].SizeBytes
	for _, d := range ds {
		small, large = min(small, d.SizeBytes), max(large, d.SizeBytes)
	}
	if large-small > 16<<20 {
		return inputErr("ZFS needs disks of the same size in a %s (these range from %s to %s): pick same-size disks, or use SnapRAID for mixed sizes", layout, human(small), human(large))
	}
	comp := orStr(o.Compression, "lz4")
	if !slices.Contains([]string{"lz4", "zstd", "off"}, comp) {
		return inputErr("unknown compression %q (lz4, zstd or off)", comp)
	}
	def := m.defaultMount(ctx, "zfs", pl.Name)
	mount := orStr(o.Mount, def)
	if mount != "/"+pl.Name && !sys.MountDir(mount) {
		return inputErr("mount point %q must be /%s or a clean path under /mnt, /srv or /media", mount, pl.Name)
	}
	if why := m.mountTaken(ctx, mount); why != "" {
		return inputErr("%s: pick another mount point", why)
	}
	cmd := []string{"zpool", "create", "-o", "ashift=12", "-O", "compression=" + comp, "-O", "xattr=sa", "-O", "acltype=posixacl", "-O", "atime=off"}
	op := Op{Kind: "run", Why: "Create the pool"}
	if o.Passphrase != "" {
		if len(o.Passphrase) < 8 || len(o.Passphrase) > 512 || strings.ContainsAny(o.Passphrase, "\n\r") {
			return inputErr("the passphrase must be 8 to 512 characters on one line")
		}
		cmd = append(cmd, "-O", "encryption=on", "-O", "keyformat=passphrase", "-O", "keylocation=prompt")
		op.input = o.Passphrase + "\n"
		op.Why += ", encrypted (the passphrase is asked for after each restart: unlock it on the Storage page)"
	}
	cmd = append(cmd, "-m", mount, pl.Name, layout)
	op.Cmd = append(cmd, byIDs(ds)...)
	pl.Ops = append(pl.Ops, op)
	pl.Notes = append(pl.Notes, "Datasets go inside the pool: add them on its Datasets page.")
	pl.Record = m.record(inventory.ID("zfs", pl.Name), pl.Name, "zfs", "created", o)
	pl.Pkr = " --layout " + layout
	if comp != "lz4" {
		pl.Pkr += " --compression " + comp
	}
	if mount != def {
		pl.Pkr += " --mount " + mount
	}
	if o.Passphrase != "" {
		pl.Pkr += " --encrypt passphrase"
	}
	return nil
}

func (m *Manager) createMD(ctx context.Context, pl *Plan, o Options, ds []disks.Disk) error {
	layout := orStr(o.Layout, "raid6")
	need, ok := layoutMin("mdadm", layout)
	if !ok {
		return inputErr("unknown RAID level %q (raid1, raid5, raid6 or raid10)", layout)
	}
	if len(ds) < need {
		return inputErr("%s needs at least %d disks", layout, need)
	}
	fs := orStr(o.FS, "xfs")
	if fs != "xfs" && fs != "ext4" {
		return inputErr("unknown filesystem %q (xfs or ext4)", fs)
	}
	chunk := orStr(o.Chunk, "512K")
	if !slices.Contains([]string{"256K", "512K", "1M"}, chunk) {
		return inputErr("unknown chunk size %q (256K, 512K or 1M)", chunk)
	}
	def := m.defaultMount(ctx, "mdadm", pl.Name)
	mount := orStr(o.Mount, def)
	if !sys.MountDir(mount) {
		return inputErr("mount point %q must be a clean path under /mnt, /srv or /media", mount)
	}
	if why := m.mountTaken(ctx, mount); why != "" {
		return inputErr("%s: pick another mount point", why)
	}
	dev := "/dev/md/" + pl.Name
	uuid := mdUUIDFor(append([]string{"md", pl.Name}, byIDs(ds)...)...)
	cmd := []string{"mdadm", "--create", dev, "--run", "--metadata=1.2", "--level=" + strings.TrimPrefix(layout, "raid"),
		"--raid-devices=" + strconv.Itoa(len(ds))}
	if layout != "raid1" {
		cmd = append(cmd, "--chunk="+chunk)
	}
	cmd = append(cmd, "--uuid="+uuid)
	label := pl.Name
	if len(label) > 12 {
		label = label[:12] // XFS labels hold 12 characters
	}
	mkfs := []string{"mkfs.xfs", "-L", label, dev}
	if fs == "ext4" {
		mkfs = []string{"mkfs.ext4", "-q", "-L", label, dev}
	}
	pl.Ops = append(pl.Ops,
		Op{Kind: "run", Cmd: append(cmd, byIDs(ds)...), Why: "Create the array (it builds its redundancy in the background)"},
		// Disks that held an array before can still have its filesystem at
		// the same place inside, where erasing them didn't reach: mkfs.xfs
		// then refuses.
		Op{Kind: "run", Cmd: []string{"wipefs", "-a", dev}, Why: "Erase what an earlier array on these disks left inside"},
		Op{Kind: "run", Cmd: mkfs, Why: "Format it with " + fs},
		Op{Kind: "run", Cmd: []string{"mkdir", "-p", mount}, Why: "Create the mount point"},
		Op{Kind: "run", Cmd: []string{"mount", dev, mount}, Why: "Mount it"})
	conf := m.Platform.MDAdmConf()
	before, _ := m.Host.ReadFile(conf)
	line := fmt.Sprintf("ARRAY %s metadata=1.2 UUID=%s", dev, uuid)
	pl.Ops = append(pl.Ops, backup(pl, Op{Kind: "file", Path: conf, before: string(before), after: appendLine(string(before), line),
		Diff: []string{"+ " + line}, Why: "Remember the array and its name at boot"}))
	fstab, _ := m.Host.ReadFile("/etc/fstab")
	if fstabHas(string(fstab), mount) {
		return inputErr("/etc/fstab already mounts something at %s; pick another mount point", mount)
	}
	fl := fmt.Sprintf("%s %s %s defaults,nofail 0 0", dev, mount, fs)
	pl.Ops = append(pl.Ops,
		backup(pl, Op{Kind: "file", Path: "/etc/fstab", before: string(fstab), after: appendLine(string(fstab), fl), Diff: []string{"+ " + fl},
			Why: "Mount it at boot (nofail: a missing array never blocks booting)"}),
		Op{Kind: "run", Cmd: []string{"systemctl", "daemon-reload"}, Why: "Let systemd see the new fstab entry"},
		Op{Kind: "run", Cmd: m.Platform.InitramfsCmd(), Why: "Rebuild the initramfs so the array keeps its name after reboots"})
	pl.Notes = append(pl.Notes, "The array can be used right away. It builds its redundancy in the background (resync), and is slower until that ends; the Storage page shows the progress.")
	pl.Record = m.record(inventory.ID("mdadm", pl.Name), pl.Name, "mdadm", "created", o)
	pl.Record.UUID, pl.Record.Mount = uuid, mount
	pl.Pkr = " --layout " + layout
	if fs != "xfs" {
		pl.Pkr += " --fs " + fs
	}
	if chunk != "512K" && layout != "raid1" {
		pl.Pkr += " --chunk " + chunk
	}
	if mount != def {
		pl.Pkr += " --mount " + mount
	}
	return nil
}

func (m *Manager) createSnapRAID(ctx context.Context, pl *Plan, o Options, ds []disks.Disk) error {
	par := o.Parity
	if par == 0 {
		par = 1
		if len(ds) >= 5 {
			par = 2
		}
	}
	if par < 1 || par > 2 {
		return inputErr("parity must be 1 or 2 disks")
	}
	if len(ds) < par+1 {
		return inputErr("%d parity needs at least %d disks", par, par+1)
	}
	if len(pl.Name) > 12 {
		return inputErr("SnapRAID pool names are at most 12 characters (they name the disks' filesystems)")
	}
	def := m.defaultMount(ctx, "snapraid", pl.Name)
	mount := orStr(o.Mount, def)
	if !sys.MountDir(mount) {
		return inputErr("pooled mount point %q must be a clean path under /mnt, /srv or /media", mount)
	}
	base := "/mnt/disks/" + pl.Name
	if mount == base || strings.HasPrefix(mount+"/", base+"/") || strings.HasPrefix(base+"/", mount+"/") {
		return inputErr("the pooled mount point %s overlaps the disks' folder %s", mount, base)
	}
	for _, dir := range []string{mount, base} {
		if why := m.mountTaken(ctx, dir); why != "" {
			return inputErr("%s: pick another name or mount point", why)
		}
	}
	policy := orStr(o.Policy, "epmfs")
	if !slices.Contains(mergerPolicies, policy) {
		return inputErr("unknown mergerfs create policy %q", policy)
	}
	// Keep-free: 20G on real disks; small disks (under 400 GB) get 1G.
	smallest := ds[0].SizeBytes
	for _, d := range ds {
		smallest = min(smallest, d.SizeBytes)
	}
	minFree := o.MinFree
	if minFree == "" {
		minFree = "20G"
		if smallest < 400e9 {
			minFree = "1G"
		}
	}
	if !mergerFree.MatchString(minFree) {
		return inputErr("keep-free %q must be a size such as 20G", minFree)
	}
	if b := sizeBytes(minFree); b*2 > smallest {
		return inputErr("keep-free %s is more than half of the smallest disk (%s): nothing could be written to it; pick a smaller value", minFree, human(smallest))
	}
	// The copy of the content file on the system disk is named after the
	// pool, so an old array's file there is never read as this one's.
	content := "/var/snapraid/" + pl.Name + ".content"
	if _, err := m.Host.ReadHead(content, 1); err == nil {
		return inputErr("an old SnapRAID content file is in the way: %s. Move it away first, or pick another name", content)
	}
	fstab, _ := m.Host.ReadFile("/etc/fstab")
	if fstabHas(string(fstab), mount) {
		return inputErr("/etc/fstab already mounts something at %s; pick another mount point", mount)
	}
	// The largest disks hold parity: each parity disk must be at least
	// as large as the largest data disk.
	sorted := slices.Clone(ds)
	sort.SliceStable(sorted, func(i, k int) bool { return sorted[i].SizeBytes > sorted[k].SizeBytes })
	type nd struct {
		d      disks.Disk
		slot   slot
		label  string
		uuid   string
		part   string
		parity bool
	}
	var all []nd
	for i, d := range sorted {
		n := nd{d: d, part: d.ByID + "-part1"}
		if i < par {
			n.parity = true
			n.slot = slot{parity: i + 1, dir: fmt.Sprintf("%s/parity%d", base, i+1)}
			n.slot.file = n.slot.dir + "/snapraid.parity"
			n.label = fmt.Sprintf("%s-p%d", pl.Name, i+1)
		} else {
			k := i - par + 1
			n.slot = slot{name: fmt.Sprintf("d%d", k), dir: fmt.Sprintf("%s/d%d", base, k)}
			n.label = fmt.Sprintf("%s-d%d", pl.Name, k)
		}
		n.uuid = fsUUID("snapraid", pl.Name, n.label, d.ByID)
		all = append(all, n)
	}
	for _, n := range all {
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"sgdisk", "-n1:0:0", "-t1:8300", n.d.ByID}, Why: "One partition across " + n.d.Name})
	}
	pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"udevadm", "settle"}, Why: "Wait for the new partitions to appear"})
	for _, n := range all {
		cmd := []string{"mkfs.ext4", "-q", "-U", n.uuid, "-L", n.label}
		why := "Format " + n.d.Name + " (" + n.slot.label() + ") with ext4"
		if n.parity {
			cmd = append(cmd, "-m", "0", "-T", "largefile4")
			why += " (no reserved blocks, few inodes: it holds one big file)"
		}
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: append(cmd, n.part), Why: why})
	}
	var branches []string
	for _, n := range all {
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"mkdir", "-p", n.slot.dir}, Why: "Create the mount point for " + n.slot.label()})
	}
	for _, n := range all {
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"mount", "-t", "ext4", n.part, n.slot.dir}, Why: "Mount " + n.slot.label()})
		if !n.parity {
			branches = append(branches, n.slot.dir)
		}
	}
	mopts := fmt.Sprintf("cache.files=off,category.create=%s,moveonenospc=true,minfreespace=%s,posix_acl=true,fsname=%s", policy, minFree, pl.Name)
	pl.Ops = append(pl.Ops,
		Op{Kind: "run", Cmd: []string{"mkdir", "-p", mount}, Why: "Create the pooled mount point"},
		Op{Kind: "run", Cmd: []string{"mkdir", "-p", "/var/snapraid"}, Why: "Folder for the copy of the content file on the system disk"})
	var slots []slot
	for _, n := range all {
		slots = append(slots, n.slot)
	}
	conf := newConf(pl.Name, content, slots, m.now())
	oldConf, _ := m.Host.ReadFile("/etc/snapraid.conf") // empty, or the system wouldn't allow a new array
	pl.Ops = append(pl.Ops, backup(pl, Op{Kind: "file", Path: "/etc/snapraid.conf", before: string(oldConf), after: conf, Diff: confDiff(conf), Why: "Write the SnapRAID config"}))
	after := appendLine(string(fstab), "# Packrat: SnapRAID "+pl.Name)
	diff := []string{"+ # Packrat: SnapRAID " + pl.Name}
	for _, n := range all {
		l := fmt.Sprintf("%s %s ext4 defaults,nofail 0 0", n.part, n.slot.dir)
		after, diff = appendLine(after, l), append(diff, "+ "+l)
	}
	ml := fmt.Sprintf("%s %s mergerfs %s,nofail 0 0", strings.Join(branches, ":"), mount, mopts)
	after, diff = appendLine(after, ml), append(diff, "+ "+ml)
	pl.Ops = append(pl.Ops,
		backup(pl, Op{Kind: "file", Path: "/etc/fstab", before: string(fstab), after: after, Diff: diff, Why: "Mount the disks and the pool at boot (nofail: a missing disk never blocks booting)"}),
		Op{Kind: "run", Cmd: []string{"systemctl", "daemon-reload"}, Why: "Let systemd see the new fstab entries"},
		// systemd runs mergerfs (a FUSE daemon) under its mount unit: started
		// by packratd, it would stop whenever packratd restarts.
		Op{Kind: "run", Cmd: []string{"systemctl", "start", sys.MountUnit(mount)}, Why: "Pool the data disks into one folder tree (mergerfs, from the fstab entry)"})
	pl.Notes = append(pl.Notes, "Files are protected once the first sync has built the parity: run it from the Maintenance page (Sync now), or let the nightly sync do it.")
	pl.Record = m.record(inventory.ID("snapraid", pl.Name), pl.Name, "snapraid", "created", o)
	pl.Record.Mount = mount
	for _, n := range all {
		pl.Record.Disks = append(pl.Record.Disks, config.PoolDisk{Label: n.slot.label(), Dir: n.slot.dir, UUID: n.uuid})
	}
	pl.Pkr = fmt.Sprintf(" --parity %d", par)
	if policy != "epmfs" {
		pl.Pkr += " --policy " + policy
	}
	if o.MinFree != "" {
		pl.Pkr += " --min-free " + minFree
	}
	if mount != def {
		pl.Pkr += " --mount " + mount
	}
	return nil
}

// createBtrfs: one partition per disk, mkfs.btrfs across them with a
// UUID Packrat picks (so fstab can name it before it exists), mounted by
// UUID from fstab with compression (design: PoolBuilder.dc.html, engine
// btrfs). Mixed sizes are fine.
func (m *Manager) createBtrfs(ctx context.Context, pl *Plan, o Options, ds []disks.Disk) error {
	layout := orStr(o.Layout, "raid1")
	if len(ds) == 1 && o.Layout == "" {
		layout = "single"
	}
	need, ok := layoutMin("btrfs", layout)
	if !ok {
		if layout == "raid5" || layout == "raid6" {
			return inputErr("Btrfs %s isn't offered: it can lose data after a crash. Use raid1 or raid1c3, or ZFS raidz", layout)
		}
		return inputErr("unknown Btrfs profile %q (single, raid1 or raid1c3)", layout)
	}
	if len(ds) < need {
		return inputErr("%s needs at least %d disks", layout, need)
	}
	meta := o.Metadata
	if meta == "" {
		meta = btrfsMeta[layout][0]
		if layout == "single" && len(ds) == 1 {
			meta = "dup" // two copies of the metadata on the one disk
		}
	}
	if !slices.Contains(btrfsMeta[layout], meta) {
		return inputErr("metadata %q doesn't go with data %s (%s)", meta, layout, strings.Join(btrfsMeta[layout], ", "))
	}
	if len(ds) < btrfsMetaMin[meta] {
		return inputErr("metadata %s needs at least %d disks", meta, btrfsMetaMin[meta])
	}
	comp := orStr(o.Compression, "zstd:1")
	if !slices.Contains([]string{"zstd:1", "zstd:3", "lzo", "off"}, comp) {
		return inputErr("unknown compression %q (zstd:1, zstd:3, lzo or off)", comp)
	}
	if len(pl.Name) > 16 {
		return inputErr("Btrfs pool names are at most 16 characters (the filesystem's label)")
	}
	def := m.defaultMount(ctx, "btrfs", pl.Name)
	mount := orStr(o.Mount, def)
	if !sys.MountDir(mount) {
		return inputErr("mount point %q must be a clean path under /mnt, /srv or /media", mount)
	}
	if why := m.mountTaken(ctx, mount); why != "" {
		return inputErr("%s: pick another mount point", why)
	}
	fstab, _ := m.Host.ReadFile("/etc/fstab")
	if fstabHas(string(fstab), mount) {
		return inputErr("/etc/fstab already mounts something at %s; pick another mount point", mount)
	}
	uuid := fsUUID(append([]string{"btrfs", pl.Name}, byIDs(ds)...)...)
	var parts []string
	for _, d := range ds {
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"sgdisk", "-n1:0:0", "-t1:8300", d.ByID}, Why: "One partition across " + d.Name})
		parts = append(parts, d.ByID+"-part1")
	}
	pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"udevadm", "settle"}, Why: "Wait for the new partitions to appear"})
	why := fmt.Sprintf("Make the filesystem: data %s, metadata %s", layout, meta)
	pl.Ops = append(pl.Ops,
		Op{Kind: "run", Cmd: append([]string{"mkfs.btrfs", "-q", "-U", uuid, "-L", pl.Name, "-d", layout, "-m", meta}, parts...), Why: why},
		Op{Kind: "run", Cmd: []string{"udevadm", "settle"}, Why: "Wait for the system to see the filesystem on every disk"},
		Op{Kind: "run", Cmd: []string{"mkdir", "-p", mount}, Why: "Create the mount point"})
	opts := "noatime,nofail"
	if comp != "off" {
		opts = "compress=" + comp + "," + opts
	}
	line := fmt.Sprintf("UUID=%s %s btrfs %s 0 0", uuid, mount, opts)
	pl.Ops = append(pl.Ops,
		backup(pl, Op{Kind: "file", Path: "/etc/fstab", before: string(fstab), after: appendLine(string(fstab), line), Diff: []string{"+ " + line},
			Why: "Mount it at boot, by UUID (nofail: a missing disk never blocks booting)"}),
		Op{Kind: "run", Cmd: []string{"systemctl", "daemon-reload"}, Why: "Let systemd see the new fstab entry"},
		Op{Kind: "run", Cmd: []string{"systemctl", "start", sys.MountUnit(mount)}, Why: "Mount it now, with the fstab options"})
	if layout == "single" {
		pl.Warnings = append(pl.Warnings, "single keeps one copy of your files: a failed disk loses the files on it. Checksums still find damage, but nothing can repair it.")
	}
	pl.Notes = append(pl.Notes, "Subvolumes go inside the pool: add them from its Subvolumes and snapshots link on the Storage page.")
	pl.Record = m.record(inventory.ID("btrfs", pl.Name), pl.Name, "btrfs", "created", o)
	pl.Record.UUID, pl.Record.Mount = uuid, mount
	pl.Pkr = " --layout " + layout
	if o.Metadata != "" && meta != btrfsMeta[layout][0] {
		pl.Pkr += " --metadata " + meta
	}
	if comp != "zstd:1" {
		pl.Pkr += " --compression " + comp
	}
	if mount != def {
		pl.Pkr += " --mount " + mount
	}
	return nil
}

// sizeBytes reads a mergerfs size (20G, 512M, 1T; no suffix = bytes).
func sizeBytes(s string) int64 {
	mult := map[byte]int64{'K': 1 << 10, 'M': 1 << 20, 'G': 1 << 30, 'T': 1 << 40}
	m := int64(1)
	if f, ok := mult[s[len(s)-1]]; ok {
		m, s = f, s[:len(s)-1]
	}
	n, _ := strconv.ParseInt(s, 10, 64)
	return n * m
}

// newConf writes the snapraid.conf of a new array.
func newConf(name, content string, slots []slot, now time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# SnapRAID array %q. Written by Packrat's pool builder on %s.\n\n", name, now.UTC().Format("2006-01-02"))
	for _, s := range slots {
		if s.parity > 0 {
			fmt.Fprintf(&b, "%s %s\n", parityKey(s.parity), s.file)
		}
	}
	fmt.Fprintf(&b, "\ncontent %s\n", content)
	for _, s := range slots {
		if s.parity == 0 {
			fmt.Fprintf(&b, "content %s/snapraid.content\n", s.dir)
		}
	}
	b.WriteString("\n")
	for _, s := range slots {
		if s.parity == 0 {
			fmt.Fprintf(&b, "data %s %s/\n", s.name, s.dir)
		}
	}
	b.WriteString("\nexclude *.unrecoverable\nexclude /tmp/\nexclude /lost+found/\n")
	return b.String()
}

func ptName(t string) string {
	if n := map[string]string{"dos": "MBR", "gpt": "GPT"}[t]; n != "" {
		return n
	}
	return t
}

// fstabMount: where /etc/fstab mounts a partition of d, "" if it doesn't.
func fstabMount(fstab string, d disks.Disk, p disks.Partition) string {
	for _, l := range strings.Split(fstab, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 || strings.HasPrefix(f[0], "#") {
			continue
		}
		spec := f[0]
		match := false
		switch {
		case strings.HasPrefix(spec, "PARTUUID="), strings.HasPrefix(spec, "/dev/disk/by-partuuid/"):
			id := strings.Trim(strings.TrimPrefix(strings.TrimPrefix(spec, "PARTUUID="), "/dev/disk/by-partuuid/"), "\"")
			match = p.PartUUID != "" && strings.EqualFold(id, p.PartUUID)
		case strings.HasPrefix(spec, "UUID="), strings.HasPrefix(spec, "/dev/disk/by-uuid/"):
			spec = strings.TrimPrefix(spec, "/dev/disk/by-uuid/")
			match = p.UUID != "" && strings.EqualFold(strings.Trim(strings.TrimPrefix(spec, "UUID="), `"`), p.UUID)
		case strings.HasPrefix(spec, "LABEL="), strings.HasPrefix(spec, "/dev/disk/by-label/"):
			spec = unescapeMount(strings.TrimPrefix(spec, "/dev/disk/by-label/"))
			match = p.Label != "" && strings.Trim(strings.TrimPrefix(spec, "LABEL="), `"`) == p.Label
		case strings.HasPrefix(spec, "/dev/"):
			match = spec == p.Path || (p.ByID != "" && spec == p.ByID) || spec == d.Path || (d.ByID != "" && spec == d.ByID)
		}
		if match {
			return f[1]
		}
	}
	return ""
}

// defaultMount is where a new pool mounts unless the operator picks
// another place (owner 2026-12-06): /mnt/zfs, /mnt/mdadm, /mnt/btrfs or
// /mnt/snap (SnapRAID's mergerfs folder), or /mnt/<type>-<name> when a
// pool of that type already uses it.
func (m *Manager) defaultMount(ctx context.Context, engine, name string) string {
	base := "/mnt/" + map[string]string{"zfs": "zfs", "mdadm": "mdadm", "btrfs": "btrfs", "snapraid": "snap"}[engine]
	if m.mountTaken(ctx, base) == "" {
		return base
	}
	return base + "-" + name
}

// missingTools names the commands a create needs that aren't installed,
// so the plan stops before any disk is wiped (#84).
func (m *Manager) missingTools(ctx context.Context, o Options, wipes bool) []string {
	need := map[string][]string{"zfs": {"zpool"}, "mdadm": {"mdadm", "mkfs." + orStr(o.FS, "xfs")}, "snapraid": {"sgdisk", "mkfs.ext4", "snapraid", "mergerfs"}, "btrfs": {"sgdisk", "mkfs.btrfs"}}[o.Engine]
	if wipes {
		need = append([]string{"wipefs", "sgdisk"}, need...)
	}
	return m.lacks(ctx, need...)
}

// toolOf: the Storage tools entry (pkr system tools install KEY) that
// provides a command.
var toolOf = map[string]string{"zpool": "zfs", "mdadm": "mdadm", "mkfs.btrfs": "btrfs", "btrfs": "btrfs", "snapraid": "snapraid", "mergerfs": "mergerfs",
	"sgdisk": "gdisk", "mkfs.xfs": "xfsprogs", "mkfs.ext4": "e2fsprogs", "setfattr": "attr", "rsync": "rsync"}

// missingErr says which commands are missing and what to install, under
// System › Storage tools or with pkr (owner 2026-12-06: it named sgdisk,
// which Storage tools didn't offer).
func missingErr(missing []string, what string) error {
	var keys []string
	for _, c := range missing {
		if k := toolOf[c]; k != "" && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	verb := map[bool]string{true: "isn't", false: "aren't"}[len(missing) == 1]
	if len(keys) == 0 {
		return inputErr("%s %s installed on this system, so %s (nothing was changed)", strings.Join(missing, ", "), verb, what)
	}
	return inputErr("%s %s installed on this system, so %s: install %s under System › Storage tools, or with pkr system tools install %s (nothing was changed)",
		strings.Join(missing, ", "), verb, what, strings.Join(keys, ", "), strings.Join(keys, ","))
}

// opTools: the commands a plan's steps run that come from a Storage
// tools entry, so a plan stops before anything runs when one is missing.
func opTools(ops []Op) []string {
	var out []string
	add := func(c []string) {
		if len(c) > 1 && c[0] == "env" {
			c = c[1:]
		}
		if len(c) > 0 && toolOf[c[0]] != "" && !slices.Contains(out, c[0]) {
			out = append(out, c[0])
		}
	}
	for _, o := range ops {
		add(o.Cmd)
		for _, st := range o.Steps {
			add(st.Cmd)
		}
	}
	return out
}

// lacks: the commands of need that aren't installed.
func (m *Manager) lacks(ctx context.Context, need ...string) []string {
	var missing []string
	for _, t := range need {
		if slices.Contains(missing, t) {
			continue
		}
		arg := "--version"
		if strings.HasPrefix(t, "mkfs.") && t != "mkfs.btrfs" {
			arg = "-V"
		}
		if _, err := m.Host.Run(ctx, t, arg); sys.IsNotInstalled(err) {
			missing = append(missing, t)
		}
	}
	return missing
}
