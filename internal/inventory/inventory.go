// Package inventory joins disks and storage engines into one read-only
// picture: every pool with its member disks and roles, and every disk
// with what it is used for.
package inventory

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"packrat/internal/disks"
	"packrat/internal/storage"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Inventory is the full picture at one moment.
type Inventory struct {
	CollectedAt time.Time    `json:"collected_at"`
	Disks       []disks.Disk `json:"disks"`
	Pools       []Pool       `json:"pools"`
	Warnings    []string     `json:"warnings,omitempty"` // detectors that failed
	// Unread: the engines whose pools couldn't be read this time (zfs,
	// mdadm, snapraid, mergerfs, btrfs), so their pools are unknown, not
	// missing (a zpool that failed during an update)
	Unread []string `json:"unread,omitempty"`
}

// Pool is a storage pool of any engine.
type Pool struct {
	ID          string            `json:"id"` // engine-name, URL-safe
	Name        string            `json:"name"`
	Device      string            `json:"device,omitempty"` // a running mdadm array's kernel name (md127)
	Engine      string            `json:"engine"`           // zfs, mdadm, snapraid, mergerfs, btrfs
	Health      string            `json:"health"`           // healthy, degraded, failed, warning, unknown
	State       string            `json:"state"`            // the engine's own word (ONLINE, active, …)
	Imported    bool              `json:"imported"`
	Mountpoint  string            `json:"mountpoint,omitempty"`
	NotExported bool              `json:"-"`                   // storage.ZPool.NotExported
	UUID        string            `json:"uuid,omitempty"`      // mdadm array UUID; ZFS pool id (zpool import)
	Status      string            `json:"status,omitempty"`    // engine's status text (zpool "status:")
	Locked      []string          `json:"locked,omitempty"`    // ZFS encryption roots whose key is not loaded
	LastSync    *time.Time        `json:"last_sync,omitempty"` // SnapRAID: newest content file on an awake disk
	SizeBytes   int64             `json:"size_bytes"`
	UsedBytes   int64             `json:"used_bytes"`
	Layout      string            `json:"layout"`
	Members     []Member          `json:"members"`
	Facts       []Fact            `json:"facts"`
	Datasets    []storage.Dataset `json:"datasets,omitempty"`
	// Filesystem is what's directly on a running mdadm array.
	Filesystem *Filesystem `json:"filesystem,omitempty"`
}

// Filesystem is the filesystem on a pool's device.
type Filesystem struct {
	Type  string `json:"type"` // ext4, xfs, btrfs, LVM2_member, …
	UUID  string `json:"uuid,omitempty"`
	Label string `json:"label,omitempty"`
	// Btrfs, when mounted: its profile, its device error counters added up,
	// and its last scrub (Phase 15)
	Profile      string     `json:"profile,omitempty"`
	DeviceErrors int64      `json:"device_errors,omitempty"`
	LastScrub    *time.Time `json:"last_scrub,omitempty"`
	ScrubErrors  int64      `json:"scrub_errors,omitempty"`
}

// Btrfs: the pool is a Btrfs filesystem, or an mdadm array holding one
// (Phase 15, Q35), so it has subvolumes, snapshots and a scrub.
func (p Pool) Btrfs() bool {
	return p.Engine == "btrfs" || (p.Engine == "mdadm" && p.Imported && p.Filesystem != nil && p.Filesystem.Type == "btrfs")
}

// FSUUID is the Btrfs filesystem's UUID (an array's pool has the array's in UUID).
func (p Pool) FSUUID() string {
	if p.Engine == "btrfs" {
		return p.UUID
	}
	if p.Btrfs() {
		return p.Filesystem.UUID
	}
	return ""
}

// FSName is what Packrat called an array's Btrfs filesystem while it was
// listed as a pool of its own: its label, or the start of its UUID. Snapshot
// plans may still say it. "" for any other pool.
func (p Pool) FSName() string {
	if p.Engine != "mdadm" || !p.Btrfs() {
		return ""
	}
	if p.Filesystem.Label != "" {
		return p.Filesystem.Label
	}
	return p.Filesystem.UUID[:min(8, len(p.Filesystem.UUID))]
}

// ArrayWith finds the running array holding the Btrfs filesystem with this
// UUID: the pool a Btrfs record made before Phase 15 means now.
func (inv *Inventory) ArrayWith(fsUUID string) (Pool, bool) {
	for _, p := range inv.Pools {
		if p.Engine == "mdadm" && fsUUID != "" && strings.EqualFold(p.FSUUID(), fsUUID) {
			return p, true
		}
	}
	return Pool{}, false
}

// PoolAt finds the running pool a folder is on (its mount point or a ZFS
// dataset's), and that mount point.
func (inv *Inventory) PoolAt(dir string) (pool Pool, mount string, ok bool) {
	under := func(mp string) bool {
		mp = path.Clean(mp)
		return strings.HasPrefix(mp, "/") && mp != "/" && (dir == mp || strings.HasPrefix(dir, mp+"/"))
	}
	for _, p := range inv.Pools {
		if !p.Imported {
			continue
		}
		if p.Mountpoint != "" && under(p.Mountpoint) {
			return p, path.Clean(p.Mountpoint), true
		}
		for _, d := range p.Datasets {
			if under(d.Mountpoint) {
				return p, path.Clean(d.Mountpoint), true
			}
		}
	}
	return Pool{}, "", false
}

// NotMounted: a running array with a filesystem Packrat can mount that
// isn't mounted, so its files are out of reach (Phase 15).
func (p Pool) NotMounted() bool {
	return p.Engine == "mdadm" && p.Imported && p.Mountpoint == "" && p.Filesystem != nil &&
		slices.Contains([]string{"ext4", "xfs", "btrfs"}, p.Filesystem.Type)
}

// FilesystemsWith counts the devices holding a filesystem with this UUID.
// RAID members don't count: theirs is the array's UUID, which some systems
// (ZimaOS) give the filesystem on it too.
func (inv *Inventory) FilesystemsWith(uuid string) int {
	seen := map[string]bool{}
	for _, d := range inv.Disks {
		for _, p := range append(slices.Clone(d.Partitions), d.Arrays...) {
			if strings.EqualFold(p.UUID, uuid) && p.FSType != "linux_raid_member" {
				seen[p.Path] = true
			}
		}
	}
	return len(seen)
}

// Member is one disk (or missing device) in a pool.
type Member struct {
	Disk   string `json:"disk,omitempty"` // disk name if found (sda)
	Device string `json:"device"`         // what the engine calls it
	Role   string `json:"role"`           // data, parity, mirror, raidz2, spare, log, cache, member
	Group  string `json:"group,omitempty"`
	State  string `json:"state,omitempty"`
}

// Fact is a labeled line shown on pool cards ("Last scrub", …).
type Fact struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// Collect runs every detector. A failing detector becomes a warning;
// only a failing disk listing fails the whole collection.
func Collect(ctx context.Context, r sys.Runner) (*Inventory, error) {
	return collect(ctx, r, &labels{})
}

// collect is Collect with what earlier collections read from the labels.
func collect(ctx context.Context, r sys.Runner, known *labels) (*Inventory, error) {
	ds, err := disks.Collect(ctx, r)
	if err != nil {
		return nil, fmt.Errorf("listing disks: %w", err)
	}
	inv := &Inventory{CollectedAt: tz.Now().UTC()}
	// Rule: never read from a disk without a reason. Spun-down disks stay
	// asleep (see labels and the candidate lists below).
	zp, err := storage.DetectZFS(ctx, r)
	if err != nil {
		inv.Warnings = append(inv.Warnings, "ZFS: "+err.Error())
		inv.Unread = append(inv.Unread, "zfs")
	}
	var running []storage.MDArray
	if data, err := r.ReadFile("/proc/mdstat"); err == nil {
		running = storage.ParseMdstat(data)
	}
	candidates := mdCandidates(running, ds)
	known.use(ds, zp, running, candidates)
	if strayMembers(ds, "zfs_member", zfsMemberPaths(zp)) {
		zp = append(zp, storage.ScanImportable(ctx, labelReader{r, known})...)
	}
	md, err := storage.DetectMD(ctx, labelReader{r, known}, candidates)
	if err != nil {
		inv.Warnings = append(inv.Warnings, "mdadm: "+err.Error())
		inv.Unread = append(inv.Unread, "mdadm")
	}
	sr, err := storage.DetectSnapRAID(r)
	if err != nil {
		inv.Warnings = append(inv.Warnings, "SnapRAID: "+err.Error())
		inv.Unread = append(inv.Unread, "snapraid")
	}
	if sr != nil {
		sr.SetLastSync(r, safeContentFiles(sr, ds))
	}
	mf, err := storage.DetectMergerFS(r)
	if err != nil {
		inv.Warnings = append(inv.Warnings, "mergerfs: "+err.Error())
		inv.Unread = append(inv.Unread, "mergerfs")
	}
	bt, err := storage.DetectBtrfs(ctx, r)
	if err != nil {
		inv.Warnings = append(inv.Warnings, "Btrfs: "+err.Error())
		inv.Unread = append(inv.Unread, "btrfs")
	}
	inv.Disks, inv.Pools = BuildAll(ds, zp, md, sr, mf, bt, inv.CollectedAt)
	return inv, nil
}

// strayMembers reports whether lsblk shows partitions of the given type
// that are not among the known member paths.
func strayMembers(ds []disks.Disk, fstype string, known map[string]bool) bool {
	ix := newIndex(ds)
	knownDisks := map[string]bool{}
	for p := range known {
		if n := ix.disk(p); n != "" {
			knownDisks[n] = true
		}
	}
	for _, d := range ds {
		for _, p := range d.Partitions {
			if p.FSType == fstype && !knownDisks[d.Name] {
				return true
			}
		}
	}
	return false
}

func zfsMemberPaths(zp []storage.ZPool) map[string]bool {
	out := map[string]bool{}
	for _, p := range zp {
		for _, v := range p.Vdevs {
			for _, m := range v.Devices {
				out[m.Path] = true
			}
		}
	}
	return out
}

// mdCandidates returns linux_raid_member partitions that are in no
// assembled array: the only devices worth an `mdadm --examine`.
func mdCandidates(running []storage.MDArray, ds []disks.Disk) []string {
	assembled := map[string]bool{}
	for _, a := range running {
		for _, m := range a.Members {
			assembled[m.Device] = true
		}
	}
	var out []string
	for _, d := range ds {
		for _, p := range d.Partitions {
			if p.FSType == "linux_raid_member" && !assembled[p.Name] {
				out = append(out, p.Path)
			}
		}
	}
	return out
}

// safeContentFiles picks the SnapRAID content files whose modification time
// can be read without waking a disk: those on disks outside the array
// (usually the system disk), else those on array disks that are awake.
func safeContentFiles(sr *storage.SnapRAID, ds []disks.Disk) []string {
	ix := newIndex(ds)
	arrayDisks := map[string]bool{}
	for _, d := range sr.Data {
		arrayDisks[ix.mounts[ix.mountOf(d.Path)]] = true
	}
	for _, dirs := range sr.ParityDirs() {
		for _, dir := range dirs {
			arrayDisks[ix.mounts[ix.mountOf(dir)]] = true
		}
	}
	var outside, awake []string
	for _, c := range sr.Content {
		name := ix.mounts[ix.mountOf(c)]
		d := ix.byName[name]
		switch {
		case name == "" || !arrayDisks[name]:
			outside = append(outside, c)
		case d != nil && d.SMART != nil && !d.SMART.Standby:
			awake = append(awake, c)
		}
	}
	if len(outside) > 0 {
		return outside
	}
	return awake
}

// Build is the pure join step (no I/O), so it can be tested directly.
// Build is BuildAll without mounted Btrfs details.
func Build(ds []disks.Disk, zp []storage.ZPool, md []storage.MDArray, sr *storage.SnapRAID, mf []storage.MergerFS, now time.Time) ([]disks.Disk, []Pool) {
	return BuildAll(ds, zp, md, sr, mf, nil, now)
}

// BuildAll turns what the detectors found into pools and marks each disk's use.
func BuildAll(ds []disks.Disk, zp []storage.ZPool, md []storage.MDArray, sr *storage.SnapRAID, mf []storage.MergerFS, bt []storage.BtrFS, now time.Time) ([]disks.Disk, []Pool) {
	idx := newIndex(ds)
	var pools []Pool
	for _, p := range zp {
		pools = append(pools, zfsPool(p, idx))
	}
	// An exported pool named like another one (an old NAS's tank next to
	// the running tank) gets its numeric id in its ID, so both can be told
	// apart and the old one imported under a new name (#50).
	for i := range pools {
		if pools[i].Imported || pools[i].UUID == "" {
			continue
		}
		for j := range pools {
			if j != i && pools[j].Name == pools[i].Name {
				pools[i].ID += "-" + pools[i].UUID
				break
			}
		}
	}
	onArray := map[string]bool{} // Btrfs filesystems that are an array's: no pool of their own
	for _, a := range md {
		p := mdPool(a, idx)
		if uuid := arrayFS(&p, ds, bt, idx); uuid != "" {
			onArray[uuid] = true
		}
		pools = append(pools, p)
	}
	usedMergers := map[int]bool{}
	if sr != nil {
		mi := matchMerger(sr, mf)
		if mi >= 0 {
			usedMergers[mi] = true
		}
		var m *storage.MergerFS
		if mi >= 0 {
			m = &mf[mi]
		}
		pools = append(pools, snapraidPool(sr, m, idx, now))
	}
	for i, m := range mf {
		if !usedMergers[i] {
			pools = append(pools, mergerPool(m, idx))
		}
	}
	pools = append(pools, btrfsPools(ds, idx, slices.DeleteFunc(slices.Clone(bt), func(f storage.BtrFS) bool { return onArray[f.UUID] }))...)
	// Mark disk usage from pool membership, then plain filesystems.
	for _, p := range pools {
		for _, m := range p.Members {
			if d := idx.byName[m.Disk]; d != nil && d.Usage == nil {
				d.Usage = &disks.Usage{Pool: p.Name, Engine: p.Engine, Role: m.Role}
			}
		}
	}
	for i := range ds {
		d := &ds[i]
		if d.Usage != nil {
			continue
		}
		if d.System {
			d.Usage = &disks.Usage{Pool: "system", Engine: "system", Role: "system"}
			continue
		}
		for _, p := range d.Partitions {
			if len(p.Mountpoints) > 0 {
				d.Usage = &disks.Usage{Pool: p.Mountpoints[0], Engine: "filesystem", Role: p.FSType}
				break
			}
		}
	}
	return ds, pools
}

// index finds disks by any device name an engine may use.
type index struct {
	byName  map[string]*disks.Disk
	byDev   map[string]string // any path/link/partition → disk name
	mounts  map[string]string // mountpoint → disk name
	fsSize  map[string][2]int64
	mpPaths []string
}

func newIndex(ds []disks.Disk) *index {
	ix := &index{byName: map[string]*disks.Disk{}, byDev: map[string]string{}, mounts: map[string]string{}, fsSize: map[string][2]int64{}}
	for i := range ds {
		d := &ds[i]
		ix.byName[d.Name] = d
		for _, k := range []string{d.Name, d.Path, d.ByID, strings.TrimPrefix(d.ByID, "/dev/disk/by-id/")} {
			if k != "" {
				ix.byDev[k] = d.Name
			}
		}
		for _, p := range d.Partitions {
			for _, k := range []string{p.Name, p.Path, p.ByID, strings.TrimPrefix(p.ByID, "/dev/disk/by-id/")} {
				if k != "" {
					ix.byDev[k] = d.Name
				}
			}
			for _, mp := range p.Mountpoints {
				ix.mounts[mp] = d.Name
				ix.fsSize[mp] = [2]int64{p.FSSize, p.FSUsed}
				ix.mpPaths = append(ix.mpPaths, mp)
			}
		}
	}
	// Longest mountpoint first, for prefix matching.
	slices.SortFunc(ix.mpPaths, func(a, b string) int { return len(b) - len(a) })
	return ix
}

func (ix *index) disk(dev string) string {
	if n, ok := ix.byDev[dev]; ok {
		return n
	}
	if n, ok := ix.byDev[strings.TrimPrefix(dev, "/dev/")]; ok {
		return n
	}
	return ix.byLink(dev)
}

var (
	partSuffix = regexp.MustCompile(`-part[0-9]+$`)
	nvmeNS     = regexp.MustCompile(`_[0-9]{1,4}$`)
)

// byLink finds the disk behind a /dev/disk/by-id link other than the one
// lsblk names (#38): ata-MODEL_SERIAL, scsi-SATA_MODEL_SERIAL,
// nvme-MODEL_SERIAL, usb-…_SERIAL-0:0 end in the disk's serial, and
// scsi-3<wwn> holds its WWN.
func (ix *index) byLink(dev string) string {
	name, ok := strings.CutPrefix(dev, "/dev/disk/by-id/")
	if !ok {
		name = dev
	}
	name = partSuffix.ReplaceAllString(name, "")
	kind, rest, ok := strings.Cut(name, "-")
	if !ok {
		return ""
	}
	switch kind {
	case "ata", "scsi", "nvme", "usb":
	default:
		return ""
	}
	if kind == "usb" {
		rest = strings.TrimSuffix(rest, "-0:0")
	}
	names := []string{rest}
	if kind == "nvme" {
		// newer udev also links nvme-MODEL_SERIAL_<namespace> (#93)
		names = append(names, nvmeNS.ReplaceAllString(rest, ""))
	}
	found := ""
	for n, d := range ix.byName {
		w := strings.TrimPrefix(d.WWN, "0x")
		bySerial := d.Serial != "" && slices.ContainsFunc(names, func(r string) bool { return r == d.Serial || strings.HasSuffix(r, "_"+d.Serial) })
		if bySerial || (kind == "scsi" && w != "" && rest == "3"+w) {
			if found != "" && found != n {
				return "" // two disks claim it: don't guess
			}
			found = n
		}
	}
	return found
}

// mountOf returns the mountpoint that contains p (longest prefix).
func (ix *index) mountOf(p string) string {
	p = path.Clean(p)
	for _, mp := range ix.mpPaths {
		if p == mp || strings.HasPrefix(p, strings.TrimSuffix(mp, "/")+"/") {
			return mp
		}
	}
	return ""
}

func zfsPool(p storage.ZPool, ix *index) Pool {
	pool := Pool{ID: "zfs-" + slug(p.Name), Name: p.Name, Engine: "zfs", State: p.State, Imported: p.Imported, Datasets: p.Datasets, Status: p.Status, UUID: p.GUID, NotExported: p.NotExported}
	switch p.State {
	case "ONLINE":
		pool.Health = "healthy"
	case "DEGRADED":
		pool.Health = "degraded"
	case "FAULTED", "UNAVAIL", "SUSPENDED", "REMOVED":
		pool.Health = "failed"
	default:
		pool.Health = "unknown"
	}
	if !p.Imported {
		pool.Health = "unknown"
		pool.Facts = append(pool.Facts, Fact{"Status", "Not imported (found on attached disks)"})
	}
	// Usable size from the root dataset (used + avail), which accounts for
	// redundancy; fall back to zpool's raw numbers.
	for _, d := range p.Datasets {
		if d.Name == p.Name {
			pool.SizeBytes, pool.UsedBytes, pool.Mountpoint = d.Used+d.Avail, d.Used, d.Mountpoint
		}
	}
	if pool.SizeBytes == 0 {
		pool.SizeBytes, pool.UsedBytes = p.Size, p.Alloc
	}
	for _, d := range p.Datasets {
		if d.Locked() {
			pool.Locked = append(pool.Locked, d.Name)
		}
	}
	if n := len(pool.Locked); n > 0 {
		pool.Facts = append(pool.Facts, Fact{"Locked", fmt.Sprintf("%d encrypted %s waiting for %s", n, plural(n, "dataset", "datasets"), plural(n, "its key", "their keys"))})
	}
	groups := map[string]int{}
	ndisks := 0
	inVdev := map[string]bool{}
	for _, v := range p.Vdevs {
		if v.Class != "spare" {
			for _, m := range v.Devices {
				inVdev[m.Path] = true
			}
		}
	}
	for _, v := range p.Vdevs {
		role := v.Type
		if v.Class != "data" {
			role = v.Class
		}
		if v.Class == "data" {
			groups[v.Type]++
		}
		for _, m := range v.Devices {
			if v.Class == "spare" && inVdev[m.Path] {
				continue // a spare in use is listed where it stands in (#52)
			}
			pool.Members = append(pool.Members, Member{Disk: ix.disk(m.Path), Device: m.Path, Role: role, Group: v.Name, State: m.State})
			ndisks++
		}
	}
	pool.Layout = zfsLayout(groups, ndisks)
	if p.Scan != "" {
		pool.Facts = append(pool.Facts, Fact{"Last scan", p.Scan})
	}
	if p.Errors != "" {
		pool.Facts = append(pool.Facts, Fact{"Errors", p.Errors})
	}
	var fs, vols int
	for _, d := range p.Datasets {
		if d.Type == "volume" {
			vols++
		} else {
			fs++
		}
	}
	if fs+vols > 0 {
		pool.Facts = append(pool.Facts, Fact{"Datasets", fmt.Sprintf("%d filesystems, %d volumes", fs, vols)})
	}
	if p.Frag > 0 || p.Cap > 0 {
		pool.Facts = append(pool.Facts, Fact{"Fragmentation", fmt.Sprintf("%d%%", p.Frag)})
	}
	return pool
}

func zfsLayout(groups map[string]int, ndisks int) string {
	var parts []string
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		n := groups[k]
		if k == "disk" {
			parts = append(parts, fmt.Sprintf("%d-disk stripe", n))
		} else if n == 1 {
			parts = append(parts, k)
		} else {
			parts = append(parts, fmt.Sprintf("%d × %s", n, k))
		}
	}
	return fmt.Sprintf("%s · %d disks", strings.Join(parts, " + "), ndisks)
}

// arrayFS adds what lsblk says is on a running array. A Btrfs filesystem
// whose only device is the array becomes part of the array's pool (Q35),
// and its UUID is returned. One over several devices stays a pool of its
// own, so its arrays say nothing about it.
func arrayFS(p *Pool, ds []disks.Disk, bt []storage.BtrFS, ix *index) string {
	if !p.Imported {
		return ""
	}
	for _, d := range ds {
		for _, a := range d.Arrays {
			if a.Name != p.Device || a.FSType == "" {
				continue
			}
			i := slices.IndexFunc(bt, func(f storage.BtrFS) bool { return a.UUID != "" && strings.EqualFold(f.UUID, a.UUID) })
			if a.FSType == "btrfs" && (i >= 0 || p.Mountpoint != "" || len(a.Mountpoints) > 0) {
				twins := (&Inventory{Disks: ds}).FilesystemsWith(a.UUID) > 1
				if twins || (i >= 0 && (bt[i].TotalDevices > 1 || slices.ContainsFunc(append([]string{bt[i].Mountpoint}, bt[i].Mountpoints...), systemMount))) {
					return ""
				}
			}
			if p.Mountpoint == "" && len(a.Mountpoints) > 0 {
				p.Mountpoint, p.SizeBytes, p.UsedBytes = a.Mountpoints[0], a.FSSize, a.FSUsed
			}
			p.Filesystem = &Filesystem{Type: a.FSType, UUID: a.UUID, Label: a.Label}
			if a.FSType == "btrfs" {
				p.Layout += " · Btrfs"
			}
			if i >= 0 {
				foldBtrfs(p, bt[i], ix)
				return bt[i].UUID
			}
			if p.NotMounted() {
				p.Facts = append(p.Facts, Fact{"Filesystem", map[string]string{"btrfs": "Btrfs", "xfs": "XFS"}[a.FSType] + map[bool]string{true: "ext4"}[a.FSType == "ext4"] + " · not mounted"})
			}
			return ""
		}
	}
	return ""
}

// foldBtrfs puts a mounted Btrfs filesystem's details on the array it's on:
// Btrfs's own size and use, the worse health of the two, with a reason that
// names the layer.
func foldBtrfs(p *Pool, f storage.BtrFS, ix *index) {
	var b Pool
	btrfsDetails(&b, f, ix)
	p.Mountpoint = b.Mountpoint
	if b.SizeBytes > 0 {
		p.SizeBytes, p.UsedBytes = b.SizeBytes, b.UsedBytes
	}
	fs := p.Filesystem
	fs.Label = f.Label // lsblk keeps the old one until udev looks again
	fs.Profile = f.Profile()
	if meta := strings.Join(f.Metadata, "+"); fs.Profile != "" && meta != fs.Profile {
		fs.Profile = "data " + fs.Profile + ", metadata " + meta
	}
	fs.LastScrub, fs.ScrubErrors = f.Scrub.Started, int64(f.Scrub.Errors)
	for _, d := range f.Devices {
		fs.DeviceErrors += d.ErrorCount()
	}
	rank := []string{"healthy", "unknown", "warning", "degraded", "failed"}
	if slices.Index(rank, b.Health) > slices.Index(rank, p.Health) {
		p.Health = b.Health
	}
	if b.Status != "" {
		p.Status = "Btrfs: " + b.Status
		if f.Scrub.Uncorrectable > 0 && f.Profile() == "single" {
			p.Status += ". It keeps one copy of file data, so restore the damaged files from a backup; the kernel's log (dmesg) names them"
		}
	}
	if fs.Profile != "" {
		p.Facts = append(p.Facts, Fact{"Btrfs", fs.Profile})
	}
	for _, x := range b.Facts {
		if x.Label != "Profile" {
			p.Facts = append(p.Facts, x)
		}
	}
}

func mdPool(a storage.MDArray, ix *index) Pool {
	p := Pool{ID: "mdadm-" + slug(a.Name), Name: a.Name, Engine: "mdadm", State: a.State, Imported: a.Assembled, UUID: a.UUID}
	if a.Assembled {
		p.Device = a.Name
	}
	switch {
	case !a.Assembled:
		p.Health = "unknown"
		p.Facts = append(p.Facts, Fact{"Status", "Not assembled (found on attached disks)"})
	case a.Degraded:
		p.Health = "degraded"
	case a.State == "active":
		p.Health = "healthy"
	default:
		p.Health = "warning"
	}
	for _, m := range a.Members {
		role := "member"
		if m.Spare {
			role = "spare"
		}
		state := "active"
		if m.Faulty {
			state = "faulty"
		}
		p.Members = append(p.Members, Member{Disk: ix.disk(m.Device), Device: m.Device, Role: role, State: state})
	}
	level := strings.Replace(a.Level, "raid", "RAID", 1)
	if level == "" {
		level = "unknown level"
	}
	p.Layout = fmt.Sprintf("%s · %d disks", level, len(a.Members))
	if a.Status != "" {
		p.Facts = append(p.Facts, Fact{"Array", a.Status})
	}
	if a.Progress != "" {
		p.Facts = append(p.Facts, Fact{"In progress", a.Progress})
	}
	p.Mountpoint = a.Mountpoint
	p.SizeBytes, p.UsedBytes = a.FSSize, a.FSUsed
	return p
}

// matchMerger finds the mergerfs pool whose branches are the SnapRAID
// data disks.
func matchMerger(sr *storage.SnapRAID, mf []storage.MergerFS) int {
	want := map[string]bool{}
	for _, d := range sr.Data {
		want[path.Clean(d.Path)] = true
	}
	best, bestN := -1, 0
	for i, m := range mf {
		n := 0
		for _, b := range m.Branches {
			if want[path.Clean(b)] {
				n++
			}
		}
		if n > bestN {
			best, bestN = i, n
		}
	}
	return best
}

func snapraidPool(sr *storage.SnapRAID, m *storage.MergerFS, ix *index, now time.Time) Pool {
	p := Pool{Engine: "snapraid", State: "configured", Imported: true, Health: "healthy"}
	p.Name = "snapraid"
	if m != nil {
		p.Name, p.Mountpoint = m.FSName, m.Mountpoint
		if p.Name == "" {
			p.Name = path.Base(m.Mountpoint)
		}
	}
	p.ID = "snapraid-" + slug(p.Name)
	missing := 0
	for _, d := range sr.Data {
		mp := ix.mountOf(d.Path)
		disk := ix.mounts[mp]
		state := "mounted"
		if mp == "" || mp == "/" {
			state, disk = "not mounted", ""
			missing++
		} else {
			sz := ix.fsSize[mp]
			p.SizeBytes += sz[0]
			p.UsedBytes += sz[1]
		}
		p.Members = append(p.Members, Member{Disk: disk, Device: d.Path, Role: "data", Group: d.Name, State: state})
	}
	for _, lvl := range sr.Parity {
		for _, f := range lvl.Files {
			mp := ix.mountOf(path.Dir(f))
			disk, state := ix.mounts[mp], "mounted"
			if mp == "" || mp == "/" {
				disk, state = "", "not mounted"
				missing++
			}
			name := "parity"
			if lvl.Level > 1 {
				name = fmt.Sprintf("%d-parity", lvl.Level)
			}
			p.Members = append(p.Members, Member{Disk: disk, Device: f, Role: "parity", Group: name, State: state})
		}
	}
	if missing > 0 {
		p.Health = "degraded"
	}
	if m != nil && !m.Mounted {
		if p.Health == "healthy" { // a missing disk (degraded) stays the headline
			p.Health = "warning"
		}
		p.Facts = append(p.Facts, Fact{"mergerfs", "not mounted"})
	}
	p.LastSync = sr.LastSync
	p.Layout = fmt.Sprintf("%d data + %d parity · mergerfs", len(sr.Data), len(sr.Parity))
	if m == nil {
		p.Layout = fmt.Sprintf("%d data + %d parity", len(sr.Data), len(sr.Parity))
	}
	if sr.LastSync != nil {
		p.Facts = append(p.Facts, Fact{"Last sync", ago(now.Sub(*sr.LastSync)) + " (content file updated)"})
	} else {
		p.Facts = append(p.Facts, Fact{"Last sync", "unknown"})
	}
	if m != nil {
		pol := m.CreatePolicy
		if m.MinFreeSpace != "" {
			pol += " · minfreespace " + m.MinFreeSpace
		}
		p.Facts = append(p.Facts, Fact{"mergerfs policy", pol})
	}
	p.Facts = append(p.Facts, Fact{"Config", sr.ConfigPath})
	return p
}

func mergerPool(m storage.MergerFS, ix *index) Pool {
	name := m.FSName
	if name == "" {
		name = path.Base(m.Mountpoint)
	}
	p := Pool{ID: "mergerfs-" + slug(name), Name: name, Engine: "mergerfs", Mountpoint: m.Mountpoint, Imported: m.Mounted, Health: "healthy", State: "mounted"}
	if !m.Mounted {
		p.Health, p.State = "warning", "not mounted"
	}
	for _, b := range m.Branches {
		mp := ix.mountOf(b)
		sz := ix.fsSize[mp]
		p.SizeBytes += sz[0]
		p.UsedBytes += sz[1]
		p.Members = append(p.Members, Member{Disk: ix.mounts[mp], Device: b, Role: "branch"})
	}
	p.Layout = fmt.Sprintf("%d branches · %s", len(m.Branches), m.CreatePolicy)
	return p
}

// btrfsPools: every Btrfs filesystem lsblk shows (by UUID, with its
// devices), with the details of the mounted ones; a mounted filesystem on
// devices lsblk doesn't list (LUKS, LVM) still appears.
//
// The system's own Btrfs (Fedora's root, with /home and /boot as its
// subvolumes) is never a pool: it's on the system disk, or mounted at a
// system folder, and Packrat must never offer to adopt, import or
// destroy it.
func btrfsPools(ds []disks.Disk, ix *index, bt []storage.BtrFS) []Pool {
	system := map[string]bool{}
	for _, d := range ds {
		for _, part := range d.Partitions {
			if part.FSType == "btrfs" && part.UUID != "" && (d.System || slices.ContainsFunc(part.Mountpoints, systemMount)) {
				system[part.UUID] = true
			}
		}
	}
	for _, f := range bt {
		if f.UUID != "" && (systemMount(f.Mountpoint) || slices.ContainsFunc(f.Mountpoints, systemMount)) {
			system[f.UUID] = true
		}
	}
	byUUID := map[string]*Pool{}
	var order []string
	add := func(uuid, label string) *Pool {
		if p, ok := byUUID[uuid]; ok {
			return p
		}
		name := label
		if name == "" {
			name = uuid[:min(8, len(uuid))]
		}
		p := &Pool{ID: "btrfs-" + slug(name), Name: name, Engine: "btrfs", Health: "unknown", State: "not mounted", UUID: uuid}
		byUUID[uuid] = p
		order = append(order, uuid)
		return p
	}
	for _, d := range ds {
		for _, part := range d.Partitions {
			if part.FSType != "btrfs" || part.UUID == "" || system[part.UUID] {
				continue
			}
			p := add(part.UUID, part.Label)
			if len(part.Mountpoints) > 0 && p.Mountpoint == "" {
				p.Mountpoint, p.Imported, p.State = part.Mountpoints[0], true, "mounted"
				p.SizeBytes, p.UsedBytes = part.FSSize, part.FSUsed
			}
			p.Members = append(p.Members, Member{Disk: d.Name, Device: part.Path, Role: "member"})
		}
	}
	for _, f := range bt {
		if f.UUID == "" || system[f.UUID] {
			continue
		}
		btrfsDetails(add(f.UUID, f.Label), f, ix)
	}
	var out []Pool
	for _, u := range order {
		p := byUUID[u]
		if p.Layout == "" {
			p.Layout = fmt.Sprintf("%d devices", len(p.Members))
		}
		if !p.Imported {
			p.Facts = append(p.Facts, Fact{"Status", "Not mounted (found on attached disks)"})
		}
		out = append(out, *p)
	}
	return out
}

// systemMount: the folders a system's own filesystem is mounted at.
func systemMount(mp string) bool {
	switch mp {
	case "/", "/boot", "/boot/efi", "/usr", "/var", "/home", "/sysroot":
		return true
	}
	return false
}

// btrfsDetails fills a mounted filesystem's pool from btrfs-progs.
func btrfsDetails(p *Pool, f storage.BtrFS, ix *index) {
	p.Mountpoint, p.Imported, p.State, p.Health = f.Mountpoint, true, "mounted", "healthy"
	ratio := f.DataRatio
	if ratio <= 0 {
		ratio = 1
	}
	if f.DeviceSize > 0 {
		p.UsedBytes = int64(float64(f.Used) / ratio)
		p.SizeBytes = p.UsedBytes + f.Free
	}
	// devices as btrfs names them, with their error counters
	p.Members = nil
	errs := int64(0)
	for _, d := range f.Devices {
		// Group carries btrfs's device ID: replace and remove name devices by it
		m := Member{Disk: ix.disk(d.Path), Device: d.Path, Role: "member", State: "ok", Group: fmt.Sprintf("devid %d", d.ID)}
		if d.Path == "missing" {
			m.Disk, m.State = "", "missing"
			p.Members = append(p.Members, m)
			continue
		}
		if n := d.ErrorCount(); n > 0 {
			m.State = fmt.Sprintf("%d errors", n)
			errs += n
		}
		p.Members = append(p.Members, m)
	}
	for i := len(f.Devices); i < f.TotalDevices; i++ {
		p.Members = append(p.Members, Member{Device: "missing", Role: "member", State: "missing"})
	}
	data, meta := f.Profile(), strings.Join(f.Metadata, "+")
	switch {
	case data == "":
		p.Layout = fmt.Sprintf("%d devices", f.TotalDevices)
	case meta == data:
		p.Layout = fmt.Sprintf("%s · %d devices", data, f.TotalDevices)
	default:
		p.Layout = fmt.Sprintf("data %s, metadata %s · %d devices", data, meta, f.TotalDevices)
	}
	var problems []string
	warn := func(s string) {
		problems = append(problems, s)
		if p.Health == "healthy" {
			p.Health = "warning"
		}
	}
	if f.Missing || f.Degraded {
		p.Health, p.State = "degraded", "degraded"
		problems = append(problems, "a device is missing")
	}
	if errs > 0 {
		warn(fmt.Sprintf("%d device %s (btrfs device stats)", errs, plural(int(errs), "error", "errors")))
	}
	if f.Scrub.Errors > 0 {
		s := fmt.Sprintf("the last scrub found %d %s", f.Scrub.Errors, plural(int(f.Scrub.Errors), "error", "errors"))
		if f.Scrub.Uncorrectable > 0 {
			s += fmt.Sprintf(", %d it couldn't repair", f.Scrub.Uncorrectable)
		}
		warn(s)
	}
	for _, x := range append(append([]string{}, f.Data...), f.Metadata...) {
		if x == "raid5" || x == "raid6" {
			warn("RAID5/6 on Btrfs can lose data after a crash (the write hole); Packrat won't create it")
			break
		}
	}
	if len(f.Data) > 1 || len(f.Metadata) > 1 {
		warn("more than one profile: a conversion (balance) was left unfinished")
	}
	if f.MetadataSize > 0 && float64(f.MetadataUsed)/float64(f.MetadataSize) > 0.9 && f.Free < 1<<30 {
		warn("metadata space is nearly full")
	}
	p.Status = strings.Join(problems, "; ")
	if data != "" {
		p.Facts = append(p.Facts, Fact{"Profile", p.Layout[:strings.Index(p.Layout+" ·", " ·")]})
	}
	switch sc := f.Scrub; {
	case sc.Status == "running":
		p.Facts = append(p.Facts, Fact{"Scrub", "running"})
	case sc.Started != nil:
		v := sc.Started.Format("2 Jan 2006")
		if sc.Errors == 0 {
			v += " · no errors"
		} else {
			v += fmt.Sprintf(" · %d errors", sc.Errors)
		}
		if sc.Status != "finished" {
			v += " · " + sc.Status
		}
		p.Facts = append(p.Facts, Fact{"Last scrub", v})
	default:
		p.Facts = append(p.Facts, Fact{"Last scrub", "never"})
	}
	subs, snaps := 0, 0
	for _, v := range f.Subvolumes {
		if v.Parent != "" {
			snaps++
		} else {
			subs++
		}
	}
	if subs+snaps > 0 {
		v := fmt.Sprintf("%d", subs)
		if snaps > 0 {
			v += fmt.Sprintf(" · %d snapshots", snaps)
		}
		p.Facts = append(p.Facts, Fact{"Subvolumes", v})
	}
}

// slug turns a pool name into the part of its ID after the engine. It is
// reversible, so two different names never share an ID (ZFS names are
// case-sensitive: Tank and tank are different pools). Letters, digits,
// "." and "-" stay; every other byte becomes "_" and two hex digits
// ("md/fast" → "md_2ffast").
func slug(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '-':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "_%02x", c)
		}
	}
	return b.String()
}

func ago(d time.Duration) string {
	switch {
	case d < 0:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

// Service caches the inventory so API calls don't rerun every command.
//
// A page never waits for a collection it doesn't need: an inventory older
// than the TTL is still returned, and collected again behind the answer,
// until it is staleFor TTLs old. Pages that poll as often as the TTL
// would otherwise wait for lsblk, SMART and every pool tool on each poll.
// After Invalidate the next Get always waits for a fresh look.
type Service struct {
	Runner sys.Runner
	TTL    time.Duration // default 30s
	// Setup is the pool being made right now (nil: none): its disks show
	// as in use, which nothing on them says yet. Set before the first Get.
	Setup func() *Setup
	// Names gives the names Packrat recorded for mdadm arrays (UUID →
	// name; see Rename). Set before the first Get.
	Names func() map[string]Recorded
	// KV keeps what sleeping disks last said across restarts (nil: in
	// memory only). Set before the first Get.
	KV KV

	readings readings
	mu       sync.Mutex
	last     *Inventory
	flight   *flight // the collection that runs now, if one does
	labels   *labels // what the disks of pools that aren't running said
}

// staleFor: an inventory up to this many TTLs old is served while a new
// one is collected (2 minutes with the default TTL).
const staleFor = 4

// flight is one collection; everyone who must wait for it shares it.
type flight struct {
	done chan struct{}
	inv  *Inventory
	err  error
}

// Get returns the cached inventory: as it is when younger than the TTL,
// and with a collection started behind it when older. It waits for a
// collection only when there is no inventory, or one too old to show.
func (s *Service) Get(ctx context.Context) (*Inventory, error) {
	inv, err := s.get(ctx)
	if err != nil {
		return inv, err
	}
	if s.Names != nil {
		inv = inv.Rename(s.Names())
	}
	if s.Setup != nil {
		inv = s.Setup().Mark(inv)
	}
	return inv, nil
}

func (s *Service) get(ctx context.Context) (*Inventory, error) {
	s.mu.Lock()
	ttl := s.TTL
	if ttl == 0 {
		ttl = 30 * time.Second
	}
	if s.last != nil {
		age := time.Since(s.last.CollectedAt)
		if age < ttl {
			defer s.mu.Unlock()
			return s.last, nil
		}
		if age < staleFor*ttl {
			defer s.mu.Unlock()
			s.collect(ctx)
			return s.last, nil
		}
	}
	f := s.collect(ctx)
	s.mu.Unlock()
	select {
	case <-f.done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if f.err != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.last != nil {
			return s.last, nil // serve stale data rather than nothing
		}
		return nil, f.err
	}
	return f.inv, nil
}

// collect starts a collection unless one runs, and returns it. s.mu is
// held. The collection outlives the request that started it: others wait
// for it too, and its answer is for the next request.
func (s *Service) collect(ctx context.Context) *flight {
	if s.flight != nil {
		return s.flight
	}
	f := &flight{done: make(chan struct{})}
	s.flight = f
	if s.labels == nil {
		s.labels = &labels{}
	}
	known := s.labels
	ctx = context.WithoutCancel(ctx)
	go func() {
		f.inv, f.err = collect(ctx, s.Runner, known)
		if f.err == nil {
			s.readings.use(s.KV, f.inv)
		}
		s.mu.Lock()
		// not after Invalidate: this look began before the change
		if s.flight == f {
			s.flight = nil
			if f.err == nil {
				s.last = f.inv
			}
		}
		s.mu.Unlock()
		close(f.done)
	}()
	return f
}

// ID is the pool ID the inventory gives a pool of this engine and name.
func ID(engine, name string) string { return engine + "-" + slug(name) }

// Invalidate drops the cached inventory, so the next Get collects afresh
// (after an import changed what is there). A collection that runs now
// began before the change: its answer is not kept. The labels of pools
// that aren't running are read again too.
func (s *Service) Invalidate() {
	s.mu.Lock()
	s.last, s.flight, s.labels = nil, nil, nil
	s.mu.Unlock()
}

// Pool returns one pool by ID or name.
// Pool finds a pool by ID, else by name.
func (inv *Inventory) Pool(key string) (Pool, bool) {
	for _, p := range inv.Pools {
		if p.ID == key {
			return p, true
		}
	}
	for _, p := range inv.Pools {
		if p.Name == key {
			return p, true
		}
	}
	for _, p := range inv.Pools {
		if p.Device != "" && p.Device == key {
			return p, true
		}
	}
	return Pool{}, false
}

// Importable finds a pool that isn't running by ID or name: for a name
// two pools share, the one not imported.
func (inv *Inventory) Importable(key string) (Pool, bool) {
	for _, p := range inv.Pools {
		if !p.Imported && (p.ID == key || p.Name == key) {
			return p, true
		}
	}
	return inv.Pool(key)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
