package manage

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
	"packrat/internal/inventory"
	"packrat/internal/storage"
	"packrat/internal/sys"
)

// SnapCandidate is a SnapRAID array found by the disk probe, with the
// ways its snapraid.conf can be had.
type SnapCandidate struct {
	// Sources: found (a snapraid.conf on one of the disks), content
	// (rebuilt from the content files), upload, manual. Default first.
	Sources     []SnapSource `json:"sources"`
	ContentTime *time.Time   `json:"content_time,omitempty"`
	// Filesystems are all the probed filesystems, for mapping by hand.
	Filesystems []ProbedFS `json:"filesystems"`
}

// SnapSource is one way to get the config.
type SnapSource struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	On    string `json:"on,omitempty"` // partition holding the config (found)
}

// snapArray is an array put together from probed filesystems.
type snapArray struct {
	id     string
	name   string
	header *storage.ContentHeader
	time   *time.Time
	conf   []ProbedFS // filesystems with a snapraid.conf (any array)
	all    []ProbedFS
}

// snapArrays groups probed filesystems into arrays by their content
// file header. Filesystems with no content file but a snapraid.conf, or
// none at all, still count for "map by hand". With no content file at
// all but something probed, one "unmounted disks" candidate remains so
// the array can be mapped by hand or from an uploaded config.
func snapArrays(pr *Probe) []snapArray {
	if pr == nil || len(pr.Filesystems) == 0 {
		return nil
	}
	var out []snapArray
	var confs []ProbedFS
	for _, f := range pr.Filesystems {
		if f.Config != "" {
			confs = append(confs, f)
		}
	}
	seen := map[string]int{}
	for _, f := range pr.Filesystems {
		if f.Content == nil {
			continue
		}
		var ids []string
		for _, d := range f.Content.Data {
			ids = append(ids, d.UUID)
		}
		key := strings.Join(ids, ",")
		if i, ok := seen[key]; ok {
			if f.ContentTime != nil && (out[i].time == nil || f.ContentTime.After(*out[i].time)) {
				out[i].time = f.ContentTime
			}
			continue
		}
		seen[key] = len(out)
		id := "snapraid-ondisk-" + strings.ReplaceAll(firstN(f.Content.Data[0].UUID, 8), "-", "")
		out = append(out, snapArray{id: id, header: f.Content, time: f.ContentTime})
	}
	if len(out) == 0 {
		out = append(out, snapArray{id: "snapraid-ondisk-unknown"})
	}
	for i := range out {
		out[i].name = "snapraid"
		if i > 0 {
			out[i].name = fmt.Sprintf("snapraid-%d", i+1)
		}
		out[i].conf, out[i].all = confs, pr.Filesystems
	}
	return out
}

func firstN(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// byUUID finds a probed filesystem by its filesystem UUID.
func byUUID(fs []ProbedFS, id string) *ProbedFS {
	for i := range fs {
		if id != "" && strings.EqualFold(fs[i].UUID, id) {
			return &fs[i]
		}
	}
	return nil
}

// pool turns an array into an inventory pool for the candidates list.
func (a snapArray) pool() inventory.Pool {
	p := inventory.Pool{ID: a.id, Name: a.name, Engine: "snapraid", Health: "unknown", State: "not mounted", Members: []inventory.Member{}, Facts: []inventory.Fact{}}
	if a.header == nil {
		p.Layout = fmt.Sprintf("%d unmounted %s, no content file", len(a.all), plural(len(a.all), "filesystem", "filesystems"))
		for _, f := range a.all {
			p.Members = append(p.Members, inventory.Member{Disk: f.Disk, Device: f.ByID, Role: "unknown", State: f.Found()})
			p.SizeBytes += f.SizeBytes
		}
		return p
	}
	p.Layout = fmt.Sprintf("%d data + %d parity", len(a.header.Data), len(a.header.Parity))
	for _, d := range a.header.Data {
		m := inventory.Member{Role: "data", Group: d.Name, Device: d.UUID, State: "missing"}
		if f := byUUID(a.all, d.UUID); f != nil {
			m.Disk, m.Device, m.State = f.Disk, f.ByID, "found"
			if f.Content != nil {
				m.State = "content ✓"
			}
			p.SizeBytes += f.SizeBytes
		}
		p.Members = append(p.Members, m)
	}
	for _, d := range a.header.Parity {
		m := inventory.Member{Role: "parity", Group: parityKey(d.Level), Device: d.UUID, State: "missing"}
		if f := byUUID(a.all, d.UUID); f != nil {
			m.Disk, m.Device, m.State = f.Disk, f.ByID, "found"
			if len(f.ParityFiles) > 0 {
				m.State = f.ParityFiles[0] + " ✓"
			}
		}
		p.Members = append(p.Members, m)
	}
	if a.time != nil {
		p.Facts = append(p.Facts, inventory.Fact{Label: "Last sync", Value: a.time.Format(time.RFC3339) + " (content file)"})
	}
	return p
}

func (a snapArray) candidate() *SnapCandidate {
	c := &SnapCandidate{ContentTime: a.time, Filesystems: a.all}
	for _, f := range a.conf {
		c.Sources = append(c.Sources, SnapSource{Kind: "found", Label: "Found on " + f.Partition, On: f.Partition})
	}
	if a.header != nil {
		c.Sources = append(c.Sources, SnapSource{Kind: "content", Label: "From content files"})
	}
	c.Sources = append(c.Sources, SnapSource{Kind: "upload", Label: "Upload file"}, SnapSource{Kind: "manual", Label: "Map by hand"})
	return c
}

func parityKey(level int) string {
	if level <= 1 {
		return "parity"
	}
	return strconv.Itoa(level) + "-parity"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// slot is one disk of the array with where it will be mounted.
type slot struct {
	parity int    // 0 = data
	name   string // data disk name
	fs     *ProbedFS
	dir    string
	file   string // parity file path
}

var (
	dataName       = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	mergerFree     = regexp.MustCompile(`^[0-9]{1,6}[KMGT]?$`)
	mergerPolicies = []string{"epmfs", "eplfs", "eplus", "epff", "eprand", "mfs", "lfs", "lus", "ff", "rand", "pfrd", "msplfs", "msplus", "mspmfs", "msppfrd", "newest"}
)

// defaultMinFree is mergerfs's keep-free for an imported array, as for a
// new one (create.go): 20G, or 1G when a data disk is under 400 GB, where
// 20G would leave no disk able to take a file.
func defaultMinFree(slots []slot) string {
	for _, s := range slots {
		if s.parity == 0 && s.fs != nil && s.fs.SizeBytes > 0 && s.fs.SizeBytes < 400e9 {
			return "1G"
		}
	}
	return "20G"
}

// planSnapRAID plans mounting a probed SnapRAID array, pooling its data
// disks with mergerfs, writing /etc/snapraid.conf and fstab.
func (m *Manager) planSnapRAID(ctx context.Context, a snapArray, o Options) (*Plan, error) {
	name := o.As
	if name == "" {
		name = "media"
	}
	if !sys.PoolName(name) {
		return nil, inputErr("%q is not a valid pool name", name)
	}
	mount := o.Mount
	if mount == "" {
		mount = "/mnt/" + name
	}
	if !sys.MountDir(mount) {
		return nil, inputErr("pooled mount point %q must be a clean path under /mnt, /srv or /media", mount)
	}
	policy := o.Policy
	if policy == "" {
		policy = "epmfs"
	}
	if !slices.Contains(mergerPolicies, policy) {
		return nil, inputErr("unknown mergerfs create policy %q", policy)
	}
	minFree := o.MinFree // default: below, from the data disks' sizes
	if minFree != "" && !mergerFree.MatchString(minFree) {
		return nil, inputErr("keep-free %q must be a size such as 20G", minFree)
	}
	if cur, err := m.Host.ReadFile("/etc/snapraid.conf"); err == nil && len(strings.TrimSpace(string(cur))) > 0 {
		return nil, inputErr("this system already has /etc/snapraid.conf (one SnapRAID array per system); adopt that array instead, or move the file away first")
	}
	src := o.Source
	if src == "" {
		src = a.candidate().Sources[0].Kind
	}
	pl := &Plan{Action: "import", Pool: a.id, Name: name, Engine: "snapraid", RunsCommands: true}
	var slots []slot
	var conf string
	var err error
	switch src {
	case "found", "upload":
		text := o.Config
		if src == "found" {
			var on *ProbedFS
			for i := range a.conf {
				if o.ConfigOn == "" || a.conf[i].Partition == o.ConfigOn {
					on = &a.conf[i]
					break
				}
			}
			if on == nil {
				return nil, inputErr("no snapraid.conf was found on %s", orStr(o.ConfigOn, "the disks"))
			}
			text = on.Config
		} else if strings.TrimSpace(text) == "" {
			return nil, inputErr("upload a snapraid.conf, or pick another source")
		}
		conf = text
		slots, err = slotsFromConfig(a, storage.ParseSnapRAIDConf([]byte(text)), pl)
	case "content":
		if a.header == nil {
			return nil, inputErr("no content file was found on the disks; map them by hand")
		}
		slots, err = slotsFromContent(a)
	case "manual":
		slots, err = slotsFromMap(a, o.Map)
	default:
		return nil, inputErr("unknown config source %q (found, content, upload or manual)", src)
	}
	if err != nil {
		return nil, err
	}
	if conf == "" {
		conf = genConf(name, src, slots, m.now())
		pl.Notes = append(pl.Notes, "Packrat writes a new snapraid.conf. Exclude rules from your old config are not stored on the disks: check the excludes before the first sync.")
	}
	// Checks shared by every source.
	used := map[string]string{}
	fstab, _ := m.Host.ReadFile("/etc/fstab")
	for _, s := range slots {
		if s.fs == nil {
			return nil, inputErr("%s is missing: connect it, or map the disks by hand", s.label())
		}
		if prev, ok := used[s.fs.ByID]; ok {
			return nil, inputErr("%s and %s are the same disk (%s)", prev, s.label(), s.fs.Partition)
		}
		used[s.fs.ByID] = s.label()
		if !sys.MountDir(s.dir) {
			return nil, inputErr("%s would be mounted at %q, outside /mnt, /srv and /media; upload an edited config or map the disks by hand", s.label(), s.dir)
		}
		if s.dir == mount || strings.HasPrefix(mount+"/", s.dir+"/") || strings.HasPrefix(s.dir+"/", mount+"/") {
			return nil, inputErr("the pooled mount point %s overlaps %s's mount point %s", mount, s.label(), s.dir)
		}
		if s.fs.Error != "" {
			pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s (%s): %s", s.label(), s.fs.Partition, s.fs.Error))
		}
	}
	// Nor over anything that's in use already.
	if why := m.mountTakenBy(ctx, mount, func(f []string) bool { return len(f) > 2 && strings.Contains(f[2], "mergerfs") }); why != "" {
		return nil, inputErr("can't mount the pool at %s: %s", mount, why)
	}
	for _, s := range slots {
		own := func(f []string) bool {
			u := strings.TrimPrefix(strings.TrimPrefix(f[0], "UUID="), "/dev/disk/by-uuid/")
			return f[0] == s.fs.ByID || s.fs.UUID != "" && strings.EqualFold(u, s.fs.UUID) || s.fs.Label != "" && f[0] == "LABEL="+s.fs.Label
		}
		if why := m.mountTakenBy(ctx, s.dir, own); why != "" {
			return nil, inputErr("can't mount %s at %s: %s", s.label(), s.dir, why)
		}
	}
	// No two disks on the same or nested mount points.
	for i := range slots {
		for k := i + 1; k < len(slots); k++ {
			a, b := slots[i].dir, slots[k].dir
			if a == b || strings.HasPrefix(a+"/", b+"/") || strings.HasPrefix(b+"/", a+"/") {
				return nil, inputErr("%s (%s) and %s (%s) would be mounted on the same or nested folders", slots[i].label(), a, slots[k].label(), b)
			}
		}
	}
	// Mount every disk: data as asked, parity always read-only for now.
	var branches []string
	for _, s := range slots {
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"mkdir", "-p", s.dir}, Why: "Create the mount point for " + s.label()})
	}
	for _, s := range slots {
		cmd := []string{"mount"}
		why := "Mount " + s.label()
		switch {
		case s.parity == 0 && o.ReadOnly:
			// Read-only first: not even the journal is replayed.
			cmd = append(cmd, "-o", "ro,norecovery")
			why += " read-only (no journal replay)"
		case s.parity > 0:
			// Read-only until Packrat's first sync, which remounts it rw.
			cmd = append(cmd, "-o", "ro")
			why += " read-only until the first sync"
		}
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: append(cmd, "-t", s.fs.FSType, s.fs.ByID, s.dir), Why: why})
		if s.parity == 0 {
			branches = append(branches, s.dir)
		}
	}
	if minFree == "" {
		minFree = defaultMinFree(slots)
	}
	mopts := fmt.Sprintf("cache.files=off,category.create=%s,moveonenospc=true,minfreespace=%s,posix_acl=true,fsname=%s", policy, minFree, name)
	pl.Ops = append(pl.Ops,
		Op{Kind: "run", Cmd: []string{"mkdir", "-p", mount}, Why: "Create the pooled mount point"})
	pl.Ops = append(pl.Ops, Op{Kind: "file", Path: "/etc/snapraid.conf", after: conf, Diff: confDiff(conf), Why: "Write the SnapRAID config"})
	for _, c := range storage.ParseSnapRAIDConf([]byte(conf)).Content {
		dir := path.Dir(c)
		switch {
		case dir == "/var/snapraid" || dir == "/var/lib/snapraid":
			pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"mkdir", "-p", dir}, Why: "Folder for the copy of the content file on the system disk"})
		case !slices.ContainsFunc(slots, func(s slot) bool { return strings.HasPrefix(c, strings.TrimSuffix(s.dir, "/")+"/") }):
			pl.Warnings = append(pl.Warnings, "The config keeps a content file at "+c+", which is not on the array's disks. SnapRAID needs its folder to exist before the first sync.")
		}
	}
	// Mount at boot.
	var lines []string
	for _, s := range slots {
		opts := "defaults,nofail"
		switch {
		case s.parity == 0 && o.ReadOnly:
			opts += ",ro,norecovery"
		case s.parity > 0:
			opts += ",ro"
		}
		if fstabHas(string(fstab), s.dir) {
			pl.Warnings = append(pl.Warnings, "/etc/fstab already has an entry for "+s.dir+"; it is left as it is.")
			continue
		}
		lines = append(lines, fmt.Sprintf("%s %s %s %s 0 0", s.fs.ByID, s.dir, s.fs.FSType, opts))
	}
	if fstabHas(string(fstab), mount) {
		pl.Warnings = append(pl.Warnings, "/etc/fstab already has an entry for "+mount+"; it is left as it is.")
	} else {
		lines = append(lines, fmt.Sprintf("%s %s mergerfs %s,nofail 0 0", strings.Join(branches, ":"), mount, mopts))
	}
	if len(lines) > 0 {
		after := string(fstab)
		diff := []string{}
		for _, l := range append([]string{"# Packrat: SnapRAID " + name}, lines...) {
			after = appendLine(after, l)
			diff = append(diff, "+ "+l)
		}
		pl.Ops = append(pl.Ops,
			Op{Kind: "file", Path: "/etc/fstab", before: string(fstab), after: after, Diff: diff, Why: "Mount the disks and the pool at boot (nofail: a missing disk never blocks booting)"},
			Op{Kind: "run", Cmd: []string{"systemctl", "daemon-reload"}, Why: "Let systemd see the new fstab entries"})
	}
	// systemd runs mergerfs (a FUSE daemon) under its mount unit, from the
	// fstab entry: started by packratd, it would stop whenever packratd
	// restarts.
	pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"systemctl", "start", sys.MountUnit(mount)}, Why: "Pool the data disks into one folder tree (mergerfs, from the fstab entry)"})
	if o.Diff {
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"snapraid", "diff"}, okExit: []int{2}, showOutput: true, Why: "Show what changed since the last sync (reads the disks, changes nothing)"})
	}
	pl.Notes = append(pl.Notes, "Parity disks stay read-only until Packrat's first sync, which switches them to read-write.")
	if a.time != nil {
		days := int(m.now().Sub(*a.time).Hours() / 24)
		when := "today"
		if days == 1 {
			when = "1 day ago"
		} else if days > 1 {
			when = fmt.Sprintf("%d days ago", days)
		}
		pl.Warnings = append(pl.Warnings, "The last sync was "+when+". Files changed since then are not covered by parity until the next sync.")
	}
	pl.Record = m.record(inventory.ID("snapraid", name), name, "snapraid", "imported", o)
	pl.Record.Mount, pl.Record.ParityReadOnly = mount, true
	for _, s := range slots {
		pl.Record.Disks = append(pl.Record.Disks, config.PoolDisk{Label: s.label(), Dir: s.dir, UUID: s.fs.UUID})
	}
	pl.Pkr = "pkr pool import " + a.name
	if name != a.name {
		pl.Pkr += " --as " + name
	}
	pl.Pkr += " --mount " + mount
	switch src {
	case "found":
		pl.Pkr += " --snapraid-config " + orStr(o.ConfigOn, a.conf[0].Partition) + ":/snapraid.conf"
	case "upload":
		pl.Pkr += " --snapraid-config " + orStr(o.ConfigName, "snapraid.conf")
	case "content":
		pl.Pkr += " --from-content"
	case "manual":
		pl.Pkr += " --map " + mapFlag(slots)
	}
	if policy != "epmfs" {
		pl.Pkr += " --policy " + policy
	}
	if o.MinFree != "" {
		pl.Pkr += " --min-free " + minFree
	}
	if o.ReadOnly {
		pl.Pkr += " --read-only"
	}
	if o.Diff {
		pl.Pkr += " --diff-first"
	}
	return pl, nil
}

func orStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func (s slot) label() string {
	if s.parity > 0 {
		return parityKey(s.parity) + " disk"
	}
	return "data disk " + s.name
}

// slotsFromConfig maps a snapraid.conf onto the probed disks: by the
// content file's name → UUID records first, then by filesystem label.
func slotsFromConfig(a snapArray, c *storage.SnapRAID, pl *Plan) ([]slot, error) {
	if len(c.Data) == 0 || len(c.Parity) == 0 {
		return nil, inputErr("the config has no data or no parity lines")
	}
	var out []slot
	for _, d := range c.Data {
		s := slot{name: d.Name, dir: path.Clean(d.Path)}
		// A disk the content file knows is found by its UUID only: a
		// replacement with the old label is never taken for it.
		known := false
		if a.header != nil {
			for _, h := range a.header.Data {
				if h.Name == d.Name {
					known, s.fs = true, byUUID(a.all, h.UUID)
				}
			}
		}
		if !known {
			s.fs = byLabel(a.all, d.Name, path.Base(s.dir))
			if a.header != nil && s.fs != nil {
				pl.Warnings = append(pl.Warnings, "The content files don't know a data disk called "+d.Name+"; it was matched by its label.")
			}
		}
		out = append(out, s)
	}
	for _, p := range c.Parity {
		if len(p.Files) != 1 {
			return nil, inputErr("split parity (several files for %s) is not supported yet", parityKey(p.Level))
		}
		s := slot{parity: p.Level, file: p.Files[0], dir: path.Dir(p.Files[0])}
		known := false
		if a.header != nil {
			for _, h := range a.header.Parity {
				if h.Level == p.Level {
					known, s.fs = true, byUUID(a.all, h.UUID)
				}
			}
		}
		if !known {
			s.fs = byLabel(a.all, parityKey(p.Level), path.Base(s.dir))
		}
		out = append(out, s)
	}
	return out, nil
}

func byLabel(fs []ProbedFS, names ...string) *ProbedFS {
	for i := range fs {
		for _, n := range names {
			if fs[i].Label != "" && strings.EqualFold(fs[i].Label, n) {
				return &fs[i]
			}
		}
	}
	return nil
}

// slotsFromContent lays the array out from the content file header, with
// Packrat's usual mount points: /mnt/disks/<name> and /mnt/parity/<level>.
func slotsFromContent(a snapArray) ([]slot, error) {
	var out []slot
	for _, d := range a.header.Data {
		if !dataName.MatchString(d.Name) {
			return nil, inputErr("data disk name %q can't be used as a folder name; map the disks by hand", d.Name)
		}
		out = append(out, slot{name: d.Name, fs: byUUID(a.all, d.UUID), dir: "/mnt/disks/" + d.Name})
	}
	for _, p := range a.header.Parity {
		s := slot{parity: p.Level, fs: byUUID(a.all, p.UUID), dir: fmt.Sprintf("/mnt/parity/%d", p.Level)}
		s.file = s.dir + "/" + parityFile(s.fs)
		out = append(out, s)
	}
	return out, nil
}

func parityFile(f *ProbedFS) string {
	if f != nil && len(f.ParityFiles) == 1 {
		return f.ParityFiles[0]
	}
	return "snapraid.parity"
}

// slotsFromMap lays the array out from a hand mapping: partition (or its
// by-id path) → data disk name, or "parity", "2-parity", ….
func slotsFromMap(a snapArray, mp map[string]string) ([]slot, error) {
	var out []slot
	levels := map[int]bool{}
	names := map[string]bool{}
	keys := make([]string, 0, len(mp))
	for k := range mp {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		role := strings.TrimSpace(mp[k])
		if role == "" {
			continue
		}
		var f *ProbedFS
		for i := range a.all {
			if a.all[i].Partition == k || a.all[i].ByID == k {
				f = &a.all[i]
			}
		}
		if f == nil {
			return nil, inputErr("%s is not one of the probed disks", k)
		}
		if lvl, ok := parseParity(role); ok {
			if levels[lvl] {
				return nil, inputErr("two disks are mapped as %s", role)
			}
			levels[lvl] = true
			s := slot{parity: lvl, fs: f, dir: fmt.Sprintf("/mnt/parity/%d", lvl)}
			s.file = s.dir + "/" + parityFile(f)
			out = append(out, s)
			continue
		}
		if !dataName.MatchString(role) {
			return nil, inputErr("%q is not a usable data disk name (letters, digits, - and _)", role)
		}
		if names[role] {
			return nil, inputErr("two disks are called %s", role)
		}
		names[role] = true
		out = append(out, slot{name: role, fs: f, dir: "/mnt/disks/" + role})
	}
	if len(names) == 0 || len(levels) == 0 {
		return nil, inputErr("map at least one data disk and one parity disk")
	}
	for l := 1; l <= len(levels); l++ {
		if !levels[l] {
			return nil, inputErr("parity levels must start at 1 with no gaps (parity, 2-parity, …)")
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].parity == 0) != (out[j].parity == 0) {
			return out[i].parity == 0
		}
		if out[i].parity != out[j].parity {
			return out[i].parity < out[j].parity
		}
		return out[i].name < out[j].name
	})
	return out, nil
}

func parseParity(role string) (int, bool) {
	if role == "parity" {
		return 1, true
	}
	if n, ok := strings.CutSuffix(role, "-parity"); ok {
		if l, err := strconv.Atoi(n); err == nil && l >= 2 && l <= 6 {
			return l, true
		}
	}
	return 0, false
}

func mapFlag(slots []slot) string {
	var b []string
	for _, s := range slots {
		role := s.name
		if s.parity > 0 {
			role = parityKey(s.parity)
		}
		b = append(b, s.fs.Partition+"="+role)
	}
	return strings.Join(b, ",")
}

// genConf writes a snapraid.conf for a layout.
func genConf(name, src string, slots []slot, now time.Time) string {
	from := "the content files on the disks"
	if src == "manual" {
		from = "a hand mapping of the disks"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# SnapRAID array %q. Written by Packrat on %s from %s.\n", name, now.UTC().Format("2006-01-02"), from)
	b.WriteString("# Exclude rules from an earlier config are not stored on the disks: add yours below.\n\n")
	for _, s := range slots {
		if s.parity > 0 {
			fmt.Fprintf(&b, "%s %s\n", parityKey(s.parity), s.file)
		}
	}
	b.WriteString("\ncontent /var/snapraid/snapraid.content\n")
	for _, s := range slots {
		if s.parity == 0 {
			name := "snapraid.content"
			if s.fs != nil && s.fs.ContentFile != "" {
				name = s.fs.ContentFile // keep the name the old array used
			}
			fmt.Fprintf(&b, "content %s/%s\n", s.dir, name)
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

func confDiff(conf string) []string {
	var d []string
	for _, l := range strings.Split(strings.TrimRight(conf, "\n"), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, "exclude") || strings.HasPrefix(l, "include") {
			continue
		}
		d = append(d, "+ "+l)
	}
	if n := strings.Count(conf, "\nexclude") + strings.Count(conf, "\ninclude"); n > 0 {
		d = append(d, fmt.Sprintf("  (and %d exclude/include rules)", n))
	}
	return d
}

// snapIdentities records which filesystem is mounted on each disk of an
// adopted SnapRAID array, so maintenance can tell when another one is.
func (m *Manager) snapIdentities(ctx context.Context, pl *Plan) {
	sr, err := storage.DetectSnapRAID(m.Host)
	if err != nil || sr == nil {
		return
	}
	mounts, err := storage.Mounts(ctx, m.Host)
	if err != nil {
		pl.Warnings = append(pl.Warnings, "Couldn't read the mount table: "+err.Error())
		return
	}
	for _, d := range sr.Dirs() {
		mt, ok := mounts[d[1]]
		if !ok || mt.UUID == "" {
			pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s (%s) is not mounted. Maintenance skips the array until it is; Packrat then records which filesystem it is.", d[0], d[1]))
		}
		pl.Record.Disks = append(pl.Record.Disks, config.PoolDisk{Label: d[0], Dir: d[1], UUID: mt.UUID})
	}
}
