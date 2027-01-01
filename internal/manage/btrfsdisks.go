package manage

// Btrfs disks (Phase 6): add a disk (then balance, or convert single →
// raid1), replace one (btrfs replace), remove one (btrfs device remove).
// New disks get one partition, as in the builder. The long steps run in
// a disk job's transient unit, so they outlive a packratd restart; devices
// are named by btrfs's device ID, never by /dev/sdX.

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
	"packrat/internal/sys"
)

// btrfsCopies: copies of each block a profile keeps; btrfsMinDevs: the
// fewest devices it can live on.
var (
	btrfsCopies  = map[string]int{"single": 1, "dup": 1, "raid0": 1, "raid1": 2, "raid1c3": 3, "raid1c4": 4, "raid10": 2, "raid5": 1, "raid6": 1}
	btrfsMinDevs = map[string]int{"single": 1, "dup": 1, "raid0": 1, "raid1": 2, "raid1c3": 3, "raid1c4": 4, "raid10": 2, "raid5": 2, "raid6": 3}
	reBtrLayout  = regexp.MustCompile(`^data (\S+), metadata (\S+) ·`)
)

// btrfsProfile reads the data and metadata profiles from the pool's
// layout ("raid1 · 2 devices", "data single, metadata dup · 1 devices").
func btrfsProfile(p inventory.Pool) (data, meta string) {
	if m := reBtrLayout.FindStringSubmatch(p.Layout); m != nil {
		return m[1], m[2]
	}
	f := strings.Fields(p.Layout)
	if len(f) >= 2 && f[1] == "·" {
		return f[0], f[0]
	}
	return "", ""
}

// btrfsUsable estimates the space for data on these devices with this
// many copies, the way Btrfs allocates: each chunk on the devices with the
// most room. Mixed sizes count in full until the largest outweigh the rest.
func btrfsUsable(sizes []int64, copies int) int64 {
	if copies < 1 {
		copies = 1
	}
	if len(sizes) < copies {
		return 0
	}
	free := slices.Clone(sizes)
	var total int64
	for _, s := range free {
		total += s
	}
	chunk := max(total/4000, 1)
	var n int64
	for {
		sort.Slice(free, func(i, k int) bool { return free[i] > free[k] })
		if free[copies-1] < chunk {
			return n
		}
		for i := 0; i < copies; i++ {
			free[i] -= chunk
		}
		n += chunk
	}
}

func present(ms []PoolMember) []PoolMember {
	var out []PoolMember
	for _, m := range ms {
		if m.State != "missing" {
			out = append(out, m)
		}
	}
	return out
}

func sizesOf(ms []PoolMember) []int64 {
	var out []int64
	for _, m := range ms {
		out = append(out, m.SizeBytes)
	}
	return out
}

// btrfsDevid is a member's btrfs device ID ("" when unknown).
func btrfsDevid(m PoolMember) string {
	id := strings.TrimPrefix(m.Group, "devid ")
	if _, err := strconv.Atoi(id); err != nil || id == "0" {
		return ""
	}
	return id
}

// btrfsMount is where Packrat may change the pool: a mount point under
// /mnt, /srv or /media (never /, /home or another system path).
func btrfsMount(p inventory.Pool) (string, error) {
	if !sys.MountDir(p.Mountpoint) {
		return "", inputErr("Packrat changes the disks of Btrfs pools mounted under /mnt, /srv or /media; %s is mounted at %s", p.Name, orStr(p.Mountpoint, "no mount point"))
	}
	return p.Mountpoint, nil
}

// btrfsSettle: the kernel writes and wipes Btrfs devices itself (replace,
// device add, device remove), and udev doesn't notice. Without a re-probe
// the pool's by-UUID device isn't ready to systemd (it couldn't mount the
// pool again), and the mount stays bound to the device it first came up
// on: wiping or pulling that old disk would make systemd unmount the pool.
// So: re-probe the partitions, wait, and reload systemd's view.
func btrfsSettle(reload bool, devs ...string) []jobs.Step {
	var out []jobs.Step
	for _, d := range devs {
		if d != "" && sys.ByIDPath(d) {
			out = append(out, jobs.Step{Kind: "run", Label: "Let udev look at " + path.Base(d) + " again", Cmd: []string{"udevadm", "trigger", "--action=change", d}})
		}
	}
	out = append(out, jobs.Step{Kind: "run", Label: "Wait for udev", Cmd: []string{"udevadm", "settle"}})
	if reload {
		out = append(out, jobs.Step{Kind: "run", Label: "Let systemd see the pool's devices as they are now", Cmd: []string{"systemctl", "daemon-reload"}})
	}
	return out
}

func (m *Manager) btrfsPurposes(p inventory.Pool, ms []PoolMember) []Purpose {
	data, _ := btrfsProfile(p)
	grow := Purpose{Key: "grow", Title: "Add a disk", Gain: "more space", Count: 1,
		Text: "Any size. The disk joins " + p.Name + ", then Packrat spreads the existing data onto it (a balance: it rewrites everything, hours on a full pool; the pool stays usable)."}
	conv := Purpose{Key: "convert", Title: "Make it raid1", Gain: "survive a disk failing", Count: 1, MinBytes: p.UsedBytes,
		Text: "The disk joins and Packrat converts the data and metadata to raid1: two copies of everything, on different disks. About half of all the disks' space is usable afterwards."}
	if data != "single" {
		conv.Off = fmt.Sprintf("%s already keeps copies on different disks (data %s).", p.Name, orStr(data, "unknown"))
		conv.Text = conv.Off
	}
	if p.Health == "degraded" || len(present(ms)) < len(ms) {
		why := "A device is missing: replace it instead (Replace on its row)."
		grow.Off, grow.Text, conv.Off, conv.Text = why, why, why, why
	}
	return []Purpose{grow, conv}
}

func (m *Manager) addBtrfs(pl *Plan, p inventory.Pool, ms []PoolMember, pur *Purpose, d disks.Disk) error {
	mount, err := btrfsMount(p)
	if err != nil {
		return err
	}
	data, _ := btrfsProfile(p)
	part := d.ByID + "-part1"
	pl.Ops = append(pl.Ops,
		Op{Kind: "run", Cmd: []string{"sgdisk", "-n1:0:0", "-t1:8300", d.ByID}, Why: "One partition across " + d.Name},
		Op{Kind: "run", Cmd: []string{"udevadm", "settle"}, Why: "Wait for the new partition to appear"},
		Op{Kind: "run", Cmd: []string{"btrfs", "device", "add", part, mount}, Why: "Add the disk to " + p.Name},
		Op{Kind: "run", Cmd: []string{"udevadm", "trigger", "--action=change", part}, Why: "Let udev see the new disk is part of " + p.Name},
		Op{Kind: "run", Cmd: []string{"udevadm", "settle"}, Why: "Wait for udev"})
	sizes := sizesOf(present(ms))
	n := len(sizes)
	before := btrfsUsable(sizes, btrfsCopies[data])
	switch pur.Key {
	case "grow":
		after := btrfsUsable(append(slices.Clone(sizes), d.SizeBytes), btrfsCopies[data])
		pl.Ops = append(pl.Ops, Op{Kind: "job", Why: "Spread the data onto the new disk", Steps: []jobs.Step{
			{Kind: "unit", Label: "Spreading the data onto " + d.Name + " (balance)", Cmd: []string{"btrfs", "balance", "start", "--full-balance", mount}}}})
		pl.Change = []Change{{"Usable", human(p.SizeBytes), "about " + human(p.SizeBytes+max(after-before, 0))}, {"Disks", strconv.Itoa(n), strconv.Itoa(n + 1)}}
		pl.Notes = append(pl.Notes, "The space is there as soon as the disk joins. The balance then rewrites every block so the data sits evenly on all the disks: hours on a full pool, and the pool stays usable. It continues after a restart of Packrat.")
	case "convert":
		after := btrfsUsable(append(slices.Clone(sizes), d.SizeBytes), 2)
		if after < p.UsedBytes {
			return inputErr("in raid1 the data (%s) wouldn't fit: about %s would be usable. Pick a larger disk", human(p.UsedBytes), human(after))
		}
		pl.Ops = append(pl.Ops, Op{Kind: "job", Why: "Convert to raid1", Steps: []jobs.Step{
			{Kind: "unit", Label: "Converting " + p.Name + " to raid1", Cmd: []string{"btrfs", "balance", "start", "-dconvert=raid1", "-mconvert=raid1", mount}}}})
		pl.Change = []Change{{"Profile", "data " + data, "raid1"}, {"Usable", human(p.SizeBytes), "about " + human(after)}, {"Disks", strconv.Itoa(n), strconv.Itoa(n + 1)}}
		pl.Warnings = append(pl.Warnings, "Until the conversion ends, data not yet converted still has one copy. It rewrites everything: hours on a full pool.")
	}
	return nil
}

func (m *Manager) replaceBtrfs(pl *Plan, p inventory.Pool, old PoolMember, nd disks.Disk, mode string) error {
	mount, err := btrfsMount(p)
	if err != nil {
		return err
	}
	id := btrfsDevid(old)
	if id == "" {
		return inputErr("Packrat can't tell btrfs's device ID for %s", orStr(old.Disk, old.Device))
	}
	part := nd.ByID + "-part1"
	cmd := []string{"btrfs", "replace", "start", "-B"}
	if mode == "rebuild" && old.Device != "missing" {
		cmd = append(cmd, "-r") // read from the other copies, not the failing disk
	}
	cmd = append(cmd, id, part, mount)
	steps := []jobs.Step{{Kind: "unit", Label: "Copying onto " + nd.Name + " (btrfs replace)", Cmd: cmd}}
	oldDev := ""
	if old.Device != "missing" {
		oldDev = m.memberByID(old)
	}
	steps = append(steps, btrfsSettle(true, part, oldDev)...)
	if nd.SizeBytes > old.SizeBytes+64<<20 {
		steps = append(steps, jobs.Step{Kind: "run", Label: "Use all of " + nd.Name, Cmd: []string{"btrfs", "filesystem", "resize", id + ":max", mount}})
	}
	pl.Ops = append(pl.Ops,
		Op{Kind: "run", Cmd: []string{"sgdisk", "-n1:0:0", "-t1:8300", nd.ByID}, Why: "One partition across " + nd.Name},
		Op{Kind: "run", Cmd: []string{"udevadm", "settle"}, Why: "Wait for the new partition to appear"},
		Op{Kind: "job", Why: "Replace the disk", Steps: steps})
	if mode == "copy" {
		pl.Notes = append(pl.Notes, p.Name+" keeps its copies the whole time: the old disk stays in until the new one holds its data, then Btrfs lets it go.")
	} else {
		pl.Warnings = append(pl.Warnings, "Until the replace ends, the data that was on "+orStr(old.Disk, "the missing disk")+" has one copy fewer.")
	}
	pl.Change = []Change{{"Disk", orStr(old.Disk, "missing"), nd.Name}, {"Usable", human(p.SizeBytes), human(p.SizeBytes)}}
	pl.Notes = append(pl.Notes, "Scrub the pool after the replace (Maintenance page): it checks every copy.")
	return nil
}

// planRemoveDisk takes a disk out of a Btrfs pool: Btrfs moves its data
// onto the other disks first.
func (m *Manager) planRemoveDisk(ctx context.Context, o Options, inv *inventory.Inventory, managed []config.ManagedPool) (*Plan, error) {
	p, mp, err := m.poolFor(inv, managed, o.Pool)
	if err != nil {
		return nil, err
	}
	if p.Engine != "btrfs" {
		return nil, inputErr("removing a disk is offered for Btrfs pools only (for %s, replace it)", p.Engine)
	}
	if !p.Imported {
		return nil, inputErr("%s isn't running on this system", p.Name)
	}
	if b, err := m.busy(mp.ID); err != nil {
		return nil, err
	} else if b != "" {
		return nil, inputErr("%s is busy with %s: remove the disk when it ends", mp.Name, b)
	}
	mount, err := btrfsMount(p)
	if err != nil {
		return nil, err
	}
	ms := members(p, inv)
	old, ok := oldMember(ms, o.Old)
	if !ok {
		return nil, inputErr("%s is not a disk of %s", o.Old, mp.Name)
	}
	arg := btrfsDevid(old)
	if old.Device == "missing" {
		arg = "missing"
	}
	if arg == "" {
		return nil, inputErr("Packrat can't tell btrfs's device ID for %s", orStr(old.Disk, old.Device))
	}
	data, meta := btrfsProfile(p)
	need := max(btrfsMinDevs[data], btrfsMinDevs[meta], 1)
	if len(ms)-1 < need {
		return nil, inputErr("%s keeps data %s, metadata %s: that needs at least %d disks, and it would have %d. Add a disk first, or replace this one", p.Name, data, meta, need, len(ms)-1)
	}
	var rest []PoolMember
	for _, x := range present(ms) {
		if x.Device != old.Device {
			rest = append(rest, x)
		}
	}
	fit := btrfsUsable(sizesOf(rest), btrfsCopies[data])
	if p.UsedBytes > fit*95/100 {
		return nil, inputErr("the data on %s (%s) wouldn't fit on the other disks (about %s usable): free up space or add a disk first", p.Name, human(p.UsedBytes), human(fit))
	}
	name := orStr(old.Disk, path.Base(old.Device))
	pl := &Plan{Action: "remove-disk", Pool: mp.ID, Name: mp.Name, Engine: p.Engine, RunsCommands: true, Record: *mp,
		stamp: m.now().UTC().Format("20060102-150405"), Schedules: []schedule.Entry{}}
	steps := []jobs.Step{{Kind: "unit", Label: "Moving the data off " + name + " (btrfs device remove)", Cmd: []string{"btrfs", "device", "remove", arg, mount}}}
	oldDev := ""
	if old.Device != "missing" {
		oldDev = m.memberByID(old)
	}
	steps = append(steps, btrfsSettle(true, oldDev)...)
	pl.Ops = append(pl.Ops, Op{Kind: "job", Why: "Move the data off " + name + " and take it out", Steps: steps})
	pl.Change = []Change{{"Usable", human(p.SizeBytes), "about " + human(min(fit, p.SizeBytes))}, {"Disks", strconv.Itoa(len(ms)), strconv.Itoa(len(ms) - 1)}}
	pl.Notes = append(pl.Notes, "Btrfs first moves everything on "+name+" onto the other disks: hours on a full disk, and the pool stays usable. Then the disk is blank and free for something else.")
	pl.Pkr = "pkr pool remove-disk " + mp.Name + " " + name
	pl.jobDisks = jobDisks(ms, nil)
	pl.Text = text(pl.Ops)
	if missing := m.lacks(ctx, opTools(pl.Ops)...); len(missing) > 0 {
		return nil, missingErr(missing, "this can't be done")
	}
	return pl, nil
}

// RemoveCheck is one thing removing a disk depends on (design: DiskRemove.dc.html).
type RemoveCheck struct {
	OK    bool   `json:"ok"`
	Title string `json:"title"`
	Text  string `json:"text"`
}

// RemoveInfo is GET /api/v1/pools/{pool}/remove/{disk}: whether a Btrfs
// pool can do without a disk, and the pool now and without it.
type RemoveInfo struct {
	Pool    string        `json:"pool"`
	Name    string        `json:"name"`
	Mount   string        `json:"mount"`
	Old     PoolMember    `json:"old"`
	Devid   string        `json:"devid"`
	Data    string        `json:"data"`     // data profile
	Meta    string        `json:"metadata"` // metadata profile
	OnDisk  int64         `json:"on_disk_bytes"`
	Used    int64         `json:"used_bytes"`
	Disks   []int64       `json:"disk_sizes"`  // now
	After   []int64       `json:"after_sizes"` // without it
	Usable  int64         `json:"usable_bytes"`
	UsableA int64         `json:"usable_after_bytes"`
	Copies  int           `json:"copies"`
	Checks  []RemoveCheck `json:"checks"`
	OK      bool          `json:"ok"`
	// Refused: why, and what to do instead ("" when it can be removed).
	Refused string `json:"refused,omitempty"`
}

var reShowRaw = regexp.MustCompile(`^\s*devid\s+(\d+)\s+size\s+(\d+)\s+used\s+(\d+)\s+path`)

// btrfsDevUsed reads how much a device holds (btrfs filesystem show --raw).
func btrfsDevUsed(ctx context.Context, h sys.Runner, mount, devid string) (int64, bool) {
	out, err := h.Run(ctx, "btrfs", "filesystem", "show", "--raw", mount)
	if err != nil {
		return 0, false
	}
	for _, l := range strings.Split(string(out), "\n") {
		if m := reShowRaw.FindStringSubmatch(l); m != nil && m[1] == devid {
			n, _ := strconv.ParseInt(m[3], 10, 64)
			return n, true
		}
	}
	return 0, false
}

// RemoveInfo checks what removing a disk from a Btrfs pool takes.
func (m *Manager) RemoveInfo(ctx context.Context, pool, disk string) (*RemoveInfo, error) {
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
	if p.Engine != "btrfs" {
		return nil, inputErr("removing a disk is offered for Btrfs pools only (for %s, replace it)", p.Engine)
	}
	ms := members(p, inv)
	old, ok := oldMember(ms, disk)
	if !ok {
		return nil, inputErr("%s is not a disk of %s", disk, mp.Name)
	}
	data, meta := btrfsProfile(p)
	ri := &RemoveInfo{Pool: mp.ID, Name: mp.Name, Mount: p.Mountpoint, Old: old, Devid: btrfsDevid(old), Data: data, Meta: meta, Used: p.UsedBytes, Copies: max(btrfsCopies[data], 1)}
	if ri.Devid != "" && sys.MountDir(p.Mountpoint) {
		ri.OnDisk, _ = btrfsDevUsed(ctx, m.Host, p.Mountpoint, ri.Devid)
	}
	for _, x := range present(ms) {
		ri.Disks = append(ri.Disks, x.SizeBytes)
		if x.Device != old.Device {
			ri.After = append(ri.After, x.SizeBytes)
		}
	}
	ri.Usable = p.SizeBytes
	ri.UsableA = btrfsUsable(ri.After, ri.Copies)
	need := max(btrfsMinDevs[data], btrfsMinDevs[meta], 1)
	left := len(ms) - 1
	enough := left >= need
	c1 := RemoveCheck{OK: enough, Title: fmt.Sprintf("Enough disks left for %s", data),
		Text: fmt.Sprintf("%s keeps data %s and metadata %s, which need at least %d %s; %d would be left.", p.Name, data, meta, need, plural(need, "disk", "disks"), left)}
	if !enough {
		c1.Title = fmt.Sprintf("%s needs at least %d %s", data, need, plural(need, "disk", "disks"))
	}
	fits := ri.Used <= ri.UsableA*95/100
	c2 := RemoveCheck{OK: !enough || fits, Title: "Room on the other disks"}
	switch {
	case !enough:
		c2.Text = "Not checked: the profile needs more disks first."
	case fits:
		c2.Text = fmt.Sprintf("%s holds %s. Without %s about %s is usable, so the data fits with %s to spare.", p.Name, human(ri.Used), orStr(old.Disk, "it"), human(ri.UsableA), human(ri.UsableA-ri.Used))
	default:
		c2.Title = "Not enough room on the other disks"
		c2.Text = fmt.Sprintf("%s holds %s, and without %s only about %s would be usable. Packrat wants 5%% to spare, so Btrfs never runs out of room halfway.", p.Name, human(ri.Used), orStr(old.Disk, "it"), human(ri.UsableA))
	}
	busy, err := m.busy(mp.ID)
	if err != nil {
		return nil, err
	}
	c3 := RemoveCheck{OK: busy == "", Title: "Nothing else is running on " + p.Name, Text: "No scrub, balance or other disk job."}
	if busy != "" {
		c3.Title, c3.Text = p.Name+" is busy", p.Name+" is busy with "+busy+": remove the disk when it ends."
	}
	c4 := RemoveCheck{OK: sys.MountDir(p.Mountpoint) && ri.Devid != "" || old.Device == "missing", Title: "Packrat can change it", Text: "Mounted at " + p.Mountpoint + "."}
	if !c4.OK {
		c4.Text = "Packrat changes Btrfs pools mounted under /mnt, /srv or /media, and needs btrfs's device ID."
	}
	ri.Checks = []RemoveCheck{c1, c2, c3}
	if !c4.OK {
		ri.Checks = append(ri.Checks, c4)
	}
	ri.OK = enough && fits && busy == "" && c4.OK
	switch {
	case !enough:
		ri.Refused = "Add a disk first (then remove this one), or replace it with another disk."
	case !fits:
		ri.Refused = fmt.Sprintf("Free up about %s (delete files or old snapshots), add a disk first, or replace it with a larger one.", human(ri.Used-ri.UsableA*95/100))
	case busy != "":
		ri.Refused = c3.Text
	case !c4.OK:
		ri.Refused = c4.Text
	}
	return ri, nil
}
