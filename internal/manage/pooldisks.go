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

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
	"packrat/internal/schedule"
	"packrat/internal/storage"
	"packrat/internal/sys"
)

// Adding and replacing disks in a managed pool (Phase 5; designs
// DiskAdd.dc.html, DiskReplace.dc.html). The same disk rules as the pool
// builder: blank disks, or old ones after typing the serial. Instant steps
// run in the plan; long ones (a copy, a rebuild, a reshape) become a disk
// job the plan shows step by step.

// Purpose is one thing a new disk can do in a pool.
type Purpose struct {
	Key      string `json:"key"` // data, parity · mirror, attach, spare, expand · grow, spare, level
	Title    string `json:"title"`
	Gain     string `json:"gain"`
	Text     string `json:"text"`
	Off      string `json:"off,omitempty"` // why it isn't offered ("" = it is)
	Count    int    `json:"count"`         // how many disks it takes
	MinBytes int64  `json:"min_bytes,omitempty"`
	MaxBytes int64  `json:"max_bytes,omitempty"`
}

// PoolMember is a disk in a pool, for the add and replace screens.
type PoolMember struct {
	Disk      string `json:"disk,omitempty"`
	Device    string `json:"device"`
	Role      string `json:"role"`
	Group     string `json:"group,omitempty"`
	State     string `json:"state,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	Serial    string `json:"serial,omitempty"`
	Model     string `json:"model,omitempty"`
}

// PoolDisks is GET /api/v1/pools/{pool}/disks: what the pool can take.
type PoolDisks struct {
	Pool      string        `json:"pool"` // managed pool ID
	Name      string        `json:"name"`
	Engine    string        `json:"engine"`
	Layout    string        `json:"layout"`
	SizeBytes int64         `json:"size_bytes"`
	Members   []PoolMember  `json:"members"`
	Purposes  []Purpose     `json:"purposes"`
	Disks     []BuilderDisk `json:"disks"`
}

// Change is one before/after line of a plan (usable space, layout…).
type Change struct {
	Label  string `json:"label"`
	Before string `json:"before"`
	After  string `json:"after"`
}

var mdLevel = regexp.MustCompile(`(?i)^raid(\d+)`)

// poolFor finds a managed pool in the inventory.
// FindPool finds a managed pool by the name Packrat gave it: an mdadm
// array created as "fast" runs as md127 (Phase 12); both names work.
func (m *Manager) FindPool(inv *inventory.Inventory, key string) (inventory.Pool, bool) {
	ms, err := m.Store.Pools()
	if err != nil {
		return inventory.Pool{}, false
	}
	p, mp, err := m.poolFor(inv, ms, key)
	return p, err == nil && mp != nil
}

func (m *Manager) poolFor(inv *inventory.Inventory, managed []config.ManagedPool, key string) (inventory.Pool, *config.ManagedPool, error) {
	// What the pool is listed as comes first: a record's own name or ID can
	// be what another array goes by now (md126 and md127 swap).
	// Of two pools with one name (#50) it's the managed one.
	var other *inventory.Pool
	for _, as := range []func(inventory.Pool) string{
		func(p inventory.Pool) string { return p.ID },
		func(p inventory.Pool) string { return p.Name },
		func(p inventory.Pool) string { return p.Device },
	} {
		for _, p := range inv.Pools {
			if key == "" || as(p) != key {
				continue
			}
			if mp := findManaged(p, managed); mp != nil {
				return p, mp, nil
			}
			if other == nil {
				other = &p
			}
		}
	}
	if other != nil {
		return *other, nil, inputErr("%s is not managed by Packrat: adopt or import it first", other.Name)
	}
	for _, p := range inv.Pools {
		if mp := findManaged(p, managed); mp != nil && (mp.ID == key || mp.Name == key) {
			return p, mp, nil
		}
	}
	for _, mp := range managed {
		if p, ok := inv.ArrayWith(mp.UUID); ok && mp.Engine == "btrfs" && (mp.ID == key || mp.Name == key) {
			return inventory.Pool{}, nil, inputErr("%s is the Btrfs filesystem on %s, not a pool of its own: use %s", mp.Name, p.Name, p.Name)
		}
	}
	return inventory.Pool{}, nil, inputErr("no pool %q", key)
}

func diskOf(inv *inventory.Inventory, name string) *disks.Disk {
	for i := range inv.Disks {
		if inv.Disks[i].Name == name {
			return &inv.Disks[i]
		}
	}
	return nil
}

func members(p inventory.Pool, inv *inventory.Inventory) []PoolMember {
	var out []PoolMember
	for _, mb := range p.Members {
		pm := PoolMember{Disk: mb.Disk, Device: mb.Device, Role: mb.Role, Group: mb.Group, State: mb.State}
		if d := diskOf(inv, mb.Disk); d != nil {
			pm.SizeBytes, pm.Serial, pm.Model = d.SizeBytes, d.Serial, d.Model
		}
		out = append(out, pm)
	}
	return out
}

// zfsVdevs groups a ZFS pool's data members by top-level vdev.
func zfsVdevs(ms []PoolMember) (groups map[string][]PoolMember, order []string, kind string) {
	groups = map[string][]PoolMember{}
	for _, mb := range ms {
		if mb.Role == "spare" || mb.Role == "log" || mb.Role == "cache" || mb.Role == "special" {
			continue
		}
		g := mb.Group
		if g == "" {
			g = mb.Device
		}
		if _, ok := groups[g]; !ok {
			order = append(order, g)
		}
		groups[g] = append(groups[g], mb)
		r := mb.Role
		if !strings.HasPrefix(r, "raidz") && r != "mirror" {
			r = "disk"
		}
		if kind == "" {
			kind = r
		} else if kind != r {
			kind = "mixed"
		}
	}
	return
}

func maxSize(ms []PoolMember) (n int64) {
	for _, m := range ms {
		n = max(n, m.SizeBytes)
	}
	return
}

func minSize(ms []PoolMember) int64 {
	var n int64
	for _, m := range ms {
		if m.SizeBytes > 0 && (n == 0 || m.SizeBytes < n) {
			n = m.SizeBytes
		}
	}
	return n
}

func byRole(ms []PoolMember, roles ...string) []PoolMember {
	var out []PoolMember
	for _, m := range ms {
		if slices.Contains(roles, m.Role) {
			out = append(out, m)
		}
	}
	return out
}

// purposes lists what a new disk can do in a pool.
func (m *Manager) purposes(p inventory.Pool, ms []PoolMember) []Purpose {
	switch p.Engine {
	case "btrfs":
		return m.btrfsPurposes(p, ms)
	case "snapraid":
		data, par := byRole(ms, "data"), byRole(ms, "parity")
		dp := Purpose{Key: "data", Title: "Data disk", Gain: "more space", Count: 1, MaxBytes: minSize(par),
			Text: "Formatted ext4 and added to the mergerfs pool right away (no remount) and to snapraid.conf. Its files are protected after the next sync."}
		if dp.MaxBytes > 0 {
			dp.Text += " It can be at most " + human(dp.MaxBytes) + ": no data disk may be larger than the smallest parity disk."
		}
		pp := Purpose{Key: "parity", Title: "Parity disk", Gain: "survive one more failure", Count: 1, MinBytes: maxSize(data),
			Text: "Formatted ext4 (no reserved blocks) as the next parity level. The next sync builds its parity, which reads every data disk."}
		if len(par) >= 2 {
			pp.Off, pp.Text = p.Name+" already has 2 parity disks, the most Packrat sets up.", p.Name+" already has 2 parity disks, the most Packrat sets up."
		}
		return []Purpose{dp, pp}
	case "zfs":
		groups, order, kind := zfsVdevs(ms)
		var out []Purpose
		vd := Purpose{Key: "vdev", Gain: "more space"}
		switch kind {
		case "mirror", "raidz1", "raidz2", "raidz3":
			w := len(groups[order[0]])
			vd.Title, vd.Count = "Another "+kind, w
			vd.Text = fmt.Sprintf("%d disks of the same size join the pool as another %s. New writes spread across all of them. A vdev can't be taken out again later while the pool is full.", w, kind)
		default:
			vd.Title, vd.Count = "Another vdev", 2
			vd.Off = "Packrat adds vdevs only to pools made of mirrors or of one raidz type."
			vd.Text = vd.Off
		}
		out = append(out, vd)
		at := Purpose{Key: "attach", Title: "Another copy in a mirror", Gain: "more redundancy", Count: 1}
		if kind == "mirror" || kind == "disk" {
			g := order[0]
			for _, k := range order {
				if len(groups[k]) < len(groups[g]) {
					g = k
				}
			}
			at.MinBytes = maxSize(groups[g])
			at.Text = fmt.Sprintf("The disk joins %s, which then holds %d copies. It copies the data first (resilver). No extra space.", g, len(groups[g])+1)
		} else {
			at.Off, at.Text = p.Name+" has no mirrors.", p.Name+" has no mirrors."
		}
		out = append(out, at)
		out = append(out, Purpose{Key: "spare", Title: "Hot spare", Gain: "automatic replacement", Count: 1, MinBytes: maxSize(ms),
			Text: "Sits idle until a disk fails, then ZFS rebuilds onto it straight away."})
		ex := Purpose{Key: "expand", Title: "Expand a raidz", Gain: "+1 disk of space", Count: 1}
		if strings.HasPrefix(kind, "raidz") {
			ex.Off = "Expanding a raidz needs OpenZFS 2.3 or later."
		} else {
			ex.Off = p.Name + " has no raidz."
		}
		ex.Text = ex.Off
		return append(out, ex)
	case "mdadm":
		lvl := ""
		if mm := mdLevel.FindStringSubmatch(p.Layout); mm != nil {
			lvl = mm[1]
		}
		act := byRole(ms, "member", "active", "")
		if len(act) == 0 {
			act = ms
		}
		g := Purpose{Key: "grow", Title: "Grow the array", Count: 1, MinBytes: minSize(act)}
		width := mdWidth(p, len(act))
		switch lvl {
		case "5", "6", "4":
			g.Gain = "+" + human(minSize(act))
			g.Text = fmt.Sprintf("The disk joins and the array reshapes onto %d disks. It stays usable, slower, the whole time. When the reshape ends Packrat grows the filesystem.", width+1)
		case "1":
			g.Title, g.Gain = "Another copy", "more redundancy"
			g.Text = fmt.Sprintf("The array becomes RAID 1 with %d copies. It copies the data first. No extra space.", width+1)
		default:
			g.Gain, g.Off = "more space", "Growing RAID "+lvl+" isn't offered."
			g.Text = g.Off
		}
		spare := Purpose{Key: "spare", Title: "Spare", Gain: "automatic rebuild", Count: 1, MinBytes: minSize(act), Text: "Idle until a disk fails, then mdadm rebuilds onto it."}
		if p.Health == "degraded" || p.Health == "failed" {
			// A missing member still holds its slot: growing would only fill
			// it (#111). The disk belongs in the rebuild.
			g.Off = "The array is degraded (a disk is missing): it can't grow until it's whole. Add the disk as a spare: mdadm rebuilds onto it right away."
			g.Text, g.Gain = g.Off, ""
			spare.Gain, spare.Text = "rebuilds now", "The array is missing a disk: mdadm rebuilds onto this one right away, and the array is whole again."
		}
		return []Purpose{g,
			spare,
			{Key: "level", Title: "Change the RAID level", Gain: "", Count: 1, Off: "Not offered yet: a level change is a long reshape with its own risks. Do it from a terminal for now.", Text: "Not offered yet: a level change is a long reshape with its own risks. Do it from a terminal for now."}}
	}
	return nil
}

// PoolDisks lists what a managed pool can take and the disks offered.
func (m *Manager) PoolDisks(ctx context.Context, key string) (*PoolDisks, error) {
	inv, err := m.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	managed, err := m.Store.Pools()
	if err != nil {
		return nil, err
	}
	p, mp, err := m.poolFor(inv, managed, key)
	if err != nil {
		return nil, err
	}
	ms := members(p, inv)
	out := &PoolDisks{Pool: mp.ID, Name: mp.Name, Engine: p.Engine, Layout: p.Layout, SizeBytes: p.SizeBytes, Members: ms, Purposes: m.purposes(p, ms), Disks: []BuilderDisk{}}
	for _, d := range inv.Disks {
		out.Disks = append(out.Disks, m.builderDisk(d, managed, inv))
	}
	return out, nil
}

// pickDisks resolves the new disks and checks them like the builder does.
func (m *Manager) pickDisks(inv *inventory.Inventory, managed []config.ManagedPool, o Options) (picked, olds []disks.Disk, err error) {
	seen := map[string]bool{}
	for _, key := range o.Disks {
		d, ok := findDisk(inv, key)
		if !ok {
			return nil, nil, inputErr("no disk %q", key)
		}
		if seen[d.ByID] {
			return nil, nil, inputErr("%s is listed twice", d.Name)
		}
		seen[d.ByID] = true
		bd := m.builderDisk(d, managed, inv)
		switch bd.State {
		case "in-use":
			return nil, nil, inputErr("%s can't be used (%s)", d.Name, bd.Reason)
		case "old":
			typed := strings.TrimSpace(o.Wipe[d.Name])
			if typed == "" {
				typed = strings.TrimSpace(o.Wipe[d.ByID])
			}
			if !strings.EqualFold(typed, bd.Confirm) {
				return nil, nil, inputErr("%s has old data (%s): type its serial, %s, to wipe it", d.Name, bd.Old, bd.Confirm)
			}
			olds = append(olds, d)
		}
		picked = append(picked, d)
	}
	for k := range o.Wipe {
		if !slices.ContainsFunc(picked, func(d disks.Disk) bool { return d.Name == k || d.ByID == k }) {
			return nil, nil, inputErr("--wipe names %s, which is not one of the new disks", k)
		}
	}
	return picked, olds, nil
}

// wipeOps erases the old disks among the picked ones. Before anything is
// erased, every picked disk is opened the way wipefs opens it to erase
// (exclusively, --no-act): a disk that something still uses stops the plan
// while all the disks are untouched (#83).
func wipeOps(picked, olds []disks.Disk) []Op {
	var ops []Op
	for _, d := range picked {
		ops = append(ops, Op{Kind: "run", Cmd: []string{"wipefs", "--no-act", "-q", "-a", d.ByID}, Why: "Check that nothing is using " + d.Name + " (erases nothing)"})
	}
	for _, d := range olds {
		for _, p := range d.Partitions {
			if p.Name != d.Name && p.ByID != "" && p.FSType != "" {
				ops = append(ops, Op{Kind: "run", Cmd: []string{"wipefs", "-a", p.ByID}, Why: "Erase the old signatures on " + p.Name})
			}
		}
		ops = append(ops, Op{Kind: "run", Cmd: []string{"wipefs", "-a", d.ByID}, Why: "Erase the old signatures on " + d.Name + " (serial typed)"},
			Op{Kind: "run", Cmd: []string{"sgdisk", "--zap-all", d.ByID}, Why: "Erase " + d.Name + "'s partition tables"})
	}
	if len(olds) > 0 {
		ops = append(ops, Op{Kind: "run", Cmd: []string{"udevadm", "settle"}, Why: "Wait for the system to see the wiped disks"})
	}
	return ops
}

func wipeFlag(olds []disks.Disk) string {
	var w []string
	for _, d := range olds {
		c := d.Serial
		if c == "" {
			c = d.Name
		}
		w = append(w, d.Name+"="+c)
	}
	if len(w) == 0 {
		return ""
	}
	return " --wipe " + strings.Join(w, ",")
}

// sizeCheck refuses a disk outside a purpose's limits.
func sizeCheck(d disks.Disk, lo, hi int64, why string) error {
	if lo > 0 && d.SizeBytes < lo-16<<20 {
		return inputErr("%s (%s) is too small: %s needs at least %s", d.Name, human(d.SizeBytes), why, human(lo))
	}
	if hi > 0 && d.SizeBytes > hi+16<<20 {
		return inputErr("%s (%s) is too large: %s can be at most %s", d.Name, human(d.SizeBytes), why, human(hi))
	}
	return nil
}

// planAddDisk plans adding disks to a managed pool.
func (m *Manager) planAddDisk(ctx context.Context, o Options, inv *inventory.Inventory, managed []config.ManagedPool) (*Plan, error) {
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
		return nil, inputErr("%s is busy with %s: add the disk when it ends", mp.Name, b)
	}
	ms := members(p, inv)
	var pur *Purpose
	for _, x := range m.purposes(p, ms) {
		if x.Key == o.Purpose {
			pur = &x
		}
	}
	if pur == nil {
		return nil, inputErr("unknown purpose %q for a %s pool", o.Purpose, p.Engine)
	}
	if pur.Off != "" {
		return nil, inputErr("%s", pur.Off)
	}
	picked, olds, err := m.pickDisks(inv, managed, o)
	if err != nil {
		return nil, err
	}
	if len(picked) != pur.Count {
		return nil, inputErr("%s takes %d %s", strings.ToLower(pur.Title), pur.Count, plural(pur.Count, "disk", "disks"))
	}
	for _, d := range picked {
		if err := sizeCheck(d, pur.MinBytes, pur.MaxBytes, "a "+strings.ToLower(pur.Title)); err != nil {
			return nil, err
		}
	}
	pl := &Plan{Action: "add-disk", Pool: mp.ID, Name: mp.Name, Engine: p.Engine, RunsCommands: true, Record: *mp,
		stamp: m.now().UTC().Format("20060102-150405")}
	pl.Ops = append(pl.Ops, wipeOps(picked, olds)...)
	var names []string
	for _, d := range picked {
		names = append(names, d.Name)
	}
	pl.Pkr = fmt.Sprintf("pkr pool add-disk %s --for %s --disks %s%s", mp.Name, pur.Key, strings.Join(names, ","), wipeFlag(olds))
	switch p.Engine {
	case "zfs":
		err = m.addZFS(pl, p, ms, pur, picked)
	case "mdadm":
		err = m.addMD(ctx, pl, p, ms, pur, picked[0])
	case "snapraid":
		err = m.addSnapRAID(pl, p, mp, ms, pur, picked[0])
	case "btrfs":
		err = m.addBtrfs(pl, p, ms, pur, picked[0])
	default:
		err = inputErr("adding disks to %s pools isn't supported", p.Engine)
	}
	if err != nil {
		return nil, err
	}
	if len(olds) > 0 {
		pl.Warnings = append(pl.Warnings, wipeWarning(olds))
	}
	pl.jobDisks = jobDisks(ms, picked)
	pl.Schedules = []schedule.Entry{}
	pl.Text = text(pl.Ops)
	if missing := m.lacks(ctx, opTools(pl.Ops)...); len(missing) > 0 {
		return nil, missingErr(missing, "this can't be done")
	}
	return pl, nil
}

func (m *Manager) addZFS(pl *Plan, p inventory.Pool, ms []PoolMember, pur *Purpose, ds []disks.Disk) error {
	groups, order, kind := zfsVdevs(ms)
	usable := p.SizeBytes
	switch pur.Key {
	case "vdev":
		small, large := ds[0].SizeBytes, ds[0].SizeBytes
		for _, d := range ds {
			small, large = min(small, d.SizeBytes), max(large, d.SizeBytes)
		}
		if large-small > 16<<20 {
			return inputErr("the disks of a new %s must be the same size (these range from %s to %s)", kind, human(small), human(large))
		}
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: append([]string{"zpool", "add", p.Name, kind}, byIDs(ds)...), Why: "Add the disks as another " + kind})
		add := small
		if strings.HasPrefix(kind, "raidz") {
			k, _ := strconv.Atoi(strings.TrimPrefix(kind, "raidz"))
			add = small * int64(len(ds)-k)
		}
		pl.Change = []Change{{"Usable", human(usable), "about " + human(usable+add)}, {"Layout", fmt.Sprintf("%d × %s", len(order), kind), fmt.Sprintf("%d × %s", len(order)+1, kind)}}
		pl.Notes = append(pl.Notes, "Existing data stays where it is; new writes spread over every vdev.")
	case "attach":
		g := order[0]
		for _, k := range order {
			if len(groups[k]) < len(groups[g]) {
				g = k
			}
		}
		target := groups[g][0].Device
		if !sys.ByIDPath(target) {
			return inputErr("%s's member %s has no by-id name", g, target)
		}
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"zpool", "attach", p.Name, target, ds[0].ByID}, Why: "Add the disk to " + g + " (ZFS copies the data onto it)"})
		pl.Change = []Change{{"Copies in " + g, strconv.Itoa(len(groups[g])), strconv.Itoa(len(groups[g]) + 1)}, {"Usable", human(usable), human(usable)}}
		pl.Ops = append(pl.Ops, Op{Kind: "job", Why: "Follow the resilver", Steps: []jobs.Step{{Kind: "zpool-wait", Member: ds[0].ByID, Label: "Resilvering " + ds[0].Name, Pool: p.Name}}})
	case "spare":
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"zpool", "add", p.Name, "spare", ds[0].ByID}, Why: "Add the disk as a hot spare"})
		pl.Change = []Change{{"Spares", strconv.Itoa(len(byRole(ms, "spare"))), strconv.Itoa(len(byRole(ms, "spare")) + 1)}, {"Usable", human(usable), human(usable)}}
		pl.Notes = append(pl.Notes, "ZFS swaps the spare in when a disk faults, and Packrat alerts you.")
	}
	return nil
}

func (m *Manager) mdDevice(p inventory.Pool) string {
	return "/dev/" + p.MDName()
}

func (m *Manager) addMD(ctx context.Context, pl *Plan, p inventory.Pool, ms []PoolMember, pur *Purpose, d disks.Disk) error {
	dev := m.mdDevice(p)
	if !sys.MDDevice(dev) {
		return inputErr("%s has no md device name Packrat can use", p.Name)
	}
	act := byRole(ms, "member", "active", "")
	if len(act) == 0 {
		act = ms
	}
	pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"mdadm", dev, "--add", d.ByID}, Why: "Add the disk to the array"})
	if pur.Key == "spare" {
		pl.Change = []Change{{"Spares", "0", "1"}, {"Usable", human(p.SizeBytes), human(p.SizeBytes)}}
		pl.Notes = append(pl.Notes, "mdadm rebuilds onto the spare when a disk fails, and Packrat alerts you.")
		return nil
	}
	if p.Health == "degraded" || p.Health == "failed" {
		return inputErr("%s is degraded (a disk is missing): it can't grow until it's whole. Add the disk as a spare instead: mdadm rebuilds onto it", p.Name)
	}
	n := mdWidth(p, len(act)) + 1 // the configured width: a missing member still holds a slot
	pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"mdadm", "--grow", dev, "--raid-devices=" + strconv.Itoa(n)}, Why: fmt.Sprintf("Spread the array over %d disks (a reshape: hours)", n)})
	md := path.Base(dev)
	steps := []jobs.Step{{Kind: "md-wait", Label: "Reshaping " + p.Name + " onto " + strconv.Itoa(n) + " disks", MD: md, Member: d.ByID}}
	lvl := ""
	if mm := mdLevel.FindStringSubmatch(p.Layout); mm != nil {
		lvl = mm[1]
	}
	if lvl != "1" {
		fs := ""
		if p.Mountpoint != "" {
			out, _ := m.Host.Run(ctx, "findmnt", "-n", "-o", "FSTYPE", p.Mountpoint)
			fs = strings.TrimSpace(string(out))
		}
		switch fs {
		case "xfs":
			steps = append(steps, jobs.Step{Kind: "run", Label: "Grow XFS to the new size", Cmd: []string{"xfs_growfs", p.Mountpoint}})
		case "ext4", "ext3":
			steps = append(steps, jobs.Step{Kind: "run", Label: "Grow ext4 to the new size", Cmd: []string{"resize2fs", dev}})
		case "btrfs":
			if !p.Btrfs() || !sys.MountDir(p.Mountpoint) {
				pl.Warnings = append(pl.Warnings, "The array's Btrfs filesystem isn't one Packrat can grow (it's on several devices, or mounted outside /mnt, /srv and /media): grow it yourself when the reshape ends.")
				break
			}
			steps = append(steps, jobs.Step{Kind: "run", Label: "Grow Btrfs to the new size", Cmd: []string{"btrfs", "filesystem", "resize", "max", p.Mountpoint}})
		default:
			pl.Warnings = append(pl.Warnings, "Packrat can't tell the array's filesystem (not mounted, or not XFS, ext4 or Btrfs): grow it yourself when the reshape ends.")
		}
		pl.Change = []Change{{"Usable", human(p.SizeBytes), "about " + human(p.SizeBytes+minSize(act))}, {"Disks", strconv.Itoa(len(act)), strconv.Itoa(n)}}
		pl.Notes = append(pl.Notes, "The reshape takes hours. The array stays usable but slower, and a disk failure during the reshape is still survived. If the power goes, it continues after the restart.")
	} else {
		pl.Change = []Change{{"Copies", strconv.Itoa(len(act)), strconv.Itoa(n)}, {"Usable", human(p.SizeBytes), human(p.SizeBytes)}}
	}
	pl.Ops = append(pl.Ops, Op{Kind: "job", Why: "Follow the reshape and finish it", Steps: steps})
	return nil
}

// snapLayout reads the SnapRAID config and the pool's fstab lines.
type snapLayout struct {
	conf    *storage.SnapRAID
	text    string // snapraid.conf
	fstab   string
	merger  string // the mergerfs fstab line ("" if none)
	pattern string // its branch spec
}

// poolMount is where a SnapRAID pool's mergerfs is mounted: the record's
// (imported and created pools), else the running pool's (adopted ones).
func poolMount(p inventory.Pool, mp *config.ManagedPool) (string, error) {
	mnt := orStr(mp.Mount, p.Mountpoint)
	if !sys.MountDir(mnt) {
		return "", inputErr("can't tell where %s's mergerfs pool is mounted (%q)", mp.Name, mnt)
	}
	return mnt, nil
}

func (m *Manager) snapLayout(mp *config.ManagedPool, mount string) (*snapLayout, error) {
	sr, err := storage.DetectSnapRAID(m.Host)
	if err != nil || sr == nil {
		return nil, inputErr("no snapraid.conf found")
	}
	t, err := m.Host.ReadFile(sr.ConfigPath)
	if err != nil {
		return nil, err
	}
	fstab, _ := m.Host.ReadFile("/etc/fstab")
	l := &snapLayout{conf: sr, text: string(t), fstab: string(fstab)}
	for _, line := range strings.Split(string(fstab), "\n") {
		f := strings.Fields(line)
		if len(f) >= 3 && !strings.HasPrefix(f[0], "#") && path.Clean(f[1]) == mount && strings.Contains(f[2], "mergerfs") {
			l.merger, l.pattern = line, f[0]
		}
	}
	return l, nil
}

// insertAfter puts a line after the last line starting with prefix (or
// at the end).
func insertAfter(text, prefix, line string) string {
	ls := strings.Split(strings.TrimRight(text, "\n"), "\n")
	at := len(ls)
	key := strings.TrimSpace(prefix)
	for i, l := range ls {
		if f := strings.Fields(l); len(f) > 0 && f[0] == key { // spaces or tabs
			at = i + 1
		}
	}
	ls = slices.Insert(ls, at, line)
	return strings.Join(ls, "\n") + "\n"
}

var trailingNum = regexp.MustCompile(`^(.*?)(\d+)$`)

// nextDir names a new disk's mount point after its siblings
// (/mnt/data/disk6 → disk7, /mnt/disks/d3 → d4).
func nextDir(siblings []string, n int, fallback string) string {
	if len(siblings) == 0 {
		return fallback
	}
	parent := path.Dir(siblings[0])
	base := path.Base(siblings[0])
	if mm := trailingNum.FindStringSubmatch(base); mm != nil {
		return parent + "/" + mm[1] + strconv.Itoa(n)
	}
	return parent + "/" + fallback
}

func (m *Manager) addSnapRAID(pl *Plan, p inventory.Pool, mp *config.ManagedPool, ms []PoolMember, pur *Purpose, d disks.Disk) error {
	mount, err := poolMount(p, mp)
	if err != nil {
		return err
	}
	l, err := m.snapLayout(mp, mount)
	if err != nil {
		return err
	}
	part := d.ByID + "-part1"
	var name, dir, label, confLine, confPrefix, why string
	parity := pur.Key == "parity"
	if parity {
		lvl := len(l.conf.Parity) + 1
		var pdirs []string
		for _, pd := range l.conf.Parity {
			for _, f := range pd.Files {
				pdirs = append(pdirs, path.Dir(f))
			}
		}
		sort.Strings(pdirs)
		name = parityKey(lvl)
		dir = nextDir(pdirs, lvl, "parity"+strconv.Itoa(lvl))
		if len(pdirs) > 0 && strings.Contains(path.Base(pdirs[0]), "1") && !trailingNum.MatchString(path.Base(pdirs[0])) {
			dir = path.Dir(pdirs[0]) + "/" + strings.Replace(path.Base(pdirs[0]), "1", strconv.Itoa(lvl), 1)
		}
		confLine, confPrefix = name+" "+dir+"/snapraid.parity", "parity"
		if lvl > 1 {
			confPrefix = parityKey(lvl - 1)
		}
		why = "parity (no reserved blocks, few inodes: it holds one big file)"
	} else {
		top := 0
		var ddirs []string
		for _, dd := range l.conf.Data {
			ddirs = append(ddirs, path.Clean(dd.Path))
			if mm := regexp.MustCompile(`^d(\d+)$`).FindStringSubmatch(dd.Name); mm != nil {
				k, _ := strconv.Atoi(mm[1])
				top = max(top, k)
			}
		}
		if top == 0 {
			top = len(l.conf.Data)
		}
		name = "d" + strconv.Itoa(top+1)
		for slices.ContainsFunc(l.conf.Data, func(x storage.DataDisk) bool { return x.Name == name }) {
			top++
			name = "d" + strconv.Itoa(top+1)
		}
		sort.Strings(ddirs)
		k := top + 1
		if mm := trailingNum.FindStringSubmatch(path.Base(ddirs[len(ddirs)-1])); mm != nil {
			last, _ := strconv.Atoi(mm[2])
			k = max(k, last+1)
		}
		dir = nextDir(ddirs, k, name)
		confLine, confPrefix = "data "+name+" "+dir+"/", "data "
		why = "data disk " + name
	}
	if !sys.MountDir(dir) {
		return inputErr("the new disk's mount point %s isn't under /mnt, /srv or /media", dir)
	}
	if fstabHas(l.fstab, dir) {
		return inputErr("/etc/fstab already mounts something at %s", dir)
	}
	label = mp.Name + "-" + name
	if len(label) > 16 {
		label = name
	}
	uuid := fsUUID("add", mp.ID, name, d.ByID)
	mk := []string{"mkfs.ext4", "-q", "-U", uuid, "-L", label}
	if parity {
		mk = append(mk, "-m", "0", "-T", "largefile4")
	}
	pl.Ops = append(pl.Ops,
		Op{Kind: "run", Cmd: []string{"sgdisk", "-n1:0:0", "-t1:8300", d.ByID}, Why: "One partition across " + d.Name},
		Op{Kind: "run", Cmd: []string{"udevadm", "settle"}, Why: "Wait for the new partition to appear"},
		Op{Kind: "run", Cmd: append(mk, part), Why: "Format " + d.Name + " with ext4 as " + why},
		Op{Kind: "run", Cmd: []string{"mkdir", "-p", dir}, Why: "Create its mount point"},
		Op{Kind: "run", Cmd: []string{"mount", "-t", "ext4", part, dir}, Why: "Mount it"})
	conf := insertAfter(l.text, confPrefix, confLine)
	diff := []string{"+ " + confLine}
	if !parity && slices.ContainsFunc(l.conf.Content, func(c string) bool {
		return slices.ContainsFunc(l.conf.Data, func(x storage.DataDisk) bool { return strings.HasPrefix(c, path.Clean(x.Path)+"/") })
	}) {
		cl := "content " + dir + "/snapraid.content"
		conf = insertAfter(conf, "content ", cl)
		diff = append([]string{"+ " + cl}, diff...)
	}
	pl.Ops = append(pl.Ops, backup(pl, Op{Kind: "file", Path: l.conf.ConfigPath, before: l.text, after: conf, Diff: diff, Why: "Add the disk to the SnapRAID config"}))
	after := appendLine(l.fstab, fmt.Sprintf("%s %s ext4 defaults,nofail 0 0", part, dir))
	fd := []string{"+ " + fmt.Sprintf("%s %s ext4 defaults,nofail 0 0", part, dir)}
	if !parity && l.merger != "" {
		if ok, _ := path.Match(l.pattern, dir); !ok && !strings.Contains(l.pattern, "*") {
			newLine := strings.Replace(l.merger, l.pattern, l.pattern+":"+dir, 1)
			after = strings.Replace(after, l.merger, newLine, 1)
			fd = append(fd, "- "+l.merger, "+ "+newLine)
		} else if !ok {
			pl.Warnings = append(pl.Warnings, "The mergerfs line in /etc/fstab ("+l.pattern+") doesn't take in "+dir+": after a restart the pool won't include it until you add it there.")
		}
	}
	pl.Ops = append(pl.Ops,
		backup(pl, Op{Kind: "file", Path: "/etc/fstab", before: l.fstab, after: after, Diff: fd, Why: "Mount it at boot (nofail)"}),
		Op{Kind: "run", Cmd: []string{"systemctl", "daemon-reload"}, Why: "Let systemd see the new fstab entry"})
	if !parity {
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"setfattr", "-n", "user.mergerfs.branches", "-v", "+>" + dir, mount + "/.mergerfs"}, Why: "Add it to the mergerfs pool now, without a remount"})
	}
	rec := *mp
	rec.Disks = append(slices.Clone(rec.Disks), config.PoolDisk{Label: map[bool]string{true: parityKey(len(l.conf.Parity)+1) + " disk", false: "data disk " + name}[parity], Dir: dir, UUID: uuid})
	pl.Record = rec
	pl.Ops = append(pl.Ops, Op{Kind: "config", Path: m.Store.Dir + "/pools.toml", record: &pl.Record, keepBy: true, Why: "Record the new disk",
		Diff: []string{fmt.Sprintf("+   disk %s  %s  filesystem %s", rec.Disks[len(rec.Disks)-1].Label, dir, uuid)}})
	data := len(l.conf.Data)
	if parity {
		pl.Change = []Change{{"Survives", plural(len(l.conf.Parity), "1 disk", fmt.Sprintf("%d disks", len(l.conf.Parity))), fmt.Sprintf("%d disks", len(l.conf.Parity)+1)}, {"Usable", human(p.SizeBytes), human(p.SizeBytes)}}
		pl.Notes = append(pl.Notes, "The new parity protects the array after the next sync, which builds it from every data disk (hours). Run it from the Maintenance page or let the nightly sync do it.")
	} else {
		pl.Change = []Change{{"Usable", human(p.SizeBytes), "about " + human(p.SizeBytes+d.SizeBytes)}, {"Disks", fmt.Sprintf("%d data + %d parity", data, len(l.conf.Parity)), fmt.Sprintf("%d data + %d parity", data+1, len(l.conf.Parity))}}
		pl.Notes = append(pl.Notes, "New files can land on "+name+" straight away. They are protected after the next sync (nightly, or Sync now on the Maintenance page).")
	}
	return nil
}

// jobDisks: the pool's disks and the new ones, which a disk job keeps
// other jobs away from.
func jobDisks(ms []PoolMember, picked []disks.Disk) []string {
	var out []string
	for _, m := range ms {
		if m.Disk != "" && !slices.Contains(out, m.Disk) {
			out = append(out, m.Disk)
		}
	}
	for _, d := range picked {
		out = append(out, d.Name)
	}
	return out
}

// mdWidth is an array's configured number of devices, from mdstat's status
// ([UU_] is 3 slots, one missing), or have when it isn't known.
func mdWidth(p inventory.Pool, have int) int {
	for _, f := range p.Facts {
		if f.Label == "Array" {
			st := strings.TrimSpace(f.Value)
			if strings.HasPrefix(st, "[") && strings.HasSuffix(st, "]") && len(st) > 2 {
				return len(st) - 2
			}
		}
	}
	return have
}
