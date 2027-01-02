// Package manage brings pools under Packrat's care: adopting pools that
// are already running, importing exported or unassembled ones, and
// letting go of them again. Every change is a Plan first (the exact
// commands and file edits), and Apply runs exactly that plan
// (design: 03-architecture.md, plan → apply).
package manage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"packrat/internal/config"
	"packrat/internal/datasets"
	"packrat/internal/docker"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
	"packrat/internal/platform"
	"packrat/internal/schedule"
	"packrat/internal/shares"
	"packrat/internal/spindown"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Host is what Manager needs from the system: reading, running and, for
// Apply, writing files. sys.Host and sys.Fake implement it.
type Host interface {
	sys.Runner
	sys.InputRunner
	sys.Writer
}

// Manager plans and applies pool changes.
type Manager struct {
	Host      Host
	Store     *config.Store
	Inventory func(ctx context.Context) (*inventory.Inventory, error)
	Refresh   func() // drop cached inventory after a change
	Platform  platform.Info
	Now       func() time.Time
	// Busy names a maintenance job running for a pool ("" = none).
	Busy func(poolID string) (string, error)
	// Queue starts a disk job (the long part of adding or replacing a
	// disk) and returns its ID.
	Queue func(ctx context.Context, d jobs.DiskJob, user string) (int64, error)
	// Destroying a pool removes what uses it: its shares (through
	// Shares), the stacks on it (Docker), and checks for open files
	// (Holders). nil: that part is skipped (Shares: refused).
	Shares  *shares.Manager
	Docker  *docker.Manager
	Holders *datasets.Manager
	// SpinsDown is something else on the NAS that spins disks down (nil:
	// not looked for).
	SpinsDown func(ctx context.Context) spindown.Other

	// Creating is the job making a pool, with its disks (nil: none).
	Creating func() (*jobs.Job, []string)
	making   atomic.Pointer[inventory.Setup] // the create Apply runs now

	mu sync.Mutex // one apply (or disk probe) at a time

	pmu   sync.Mutex
	probe *Probe // last disk probe
}

// Candidate is a pool and what Packrat can do with it.
type Candidate struct {
	Pool      inventory.Pool      `json:"pool"`
	Action    string              `json:"action"` // adopt | import | "" (already managed)
	Managed   *config.ManagedPool `json:"managed,omitempty"`
	Schedules []schedule.Entry    `json:"schedules"`
	// SnapRAID is set for arrays found by the disk probe.
	SnapRAID *SnapCandidate `json:"snapraid,omitempty"`
}

// Scan is GET /api/v1/imports.
type Scan struct {
	ScannedAt  time.Time   `json:"scanned_at"`
	Candidates []Candidate `json:"candidates"`
	Warnings   []string    `json:"warnings,omitempty"`
	// Unmounted counts the XFS/ext4 filesystems the disk probe would look
	// into; Probe is its last result (nil: not run since packratd started).
	Unmounted int    `json:"unmounted"`
	Probe     *Probe `json:"probe,omitempty"`
}

// Options say what to do. Alerts and Maintenance default to on.
type Options struct {
	Action      string `json:"action"` // adopt | import | mount | merge | unmanage
	Pool        string `json:"pool"`   // pool ID or name
	Alerts      *bool  `json:"alerts,omitempty"`
	Maintenance *bool  `json:"maintenance,omitempty"`
	DisableOld  bool   `json:"disable_old_schedule,omitempty"`
	// Import only.
	As       string `json:"as,omitempty"`        // new name (ZFS rename / mdadm name)
	ReadOnly bool   `json:"read_only,omitempty"` // ZFS readonly=on; mdadm mount -o ro
	Force    bool   `json:"force,omitempty"`     // ZFS pool last used by another host
	Upgrade  bool   `json:"upgrade,omitempty"`   // ZFS feature upgrade
	Mount    string `json:"mount,omitempty"`     // mdadm mount point (adopt and mount: of a running array)
	Fsck     bool   `json:"fsck,omitempty"`      // mdadm: fsck -n before mounting
	Persist  bool   `json:"persist,omitempty"`   // mdadm: mdadm.conf, fstab, initramfs
	LoadKeys bool   `json:"load_keys,omitempty"` // ZFS: unlock encrypted datasets after import
	// SnapRAID from disks. Source: found (ConfigOn names the partition),
	// content, upload (Config is the file, ConfigName its name), manual
	// (Map: partition → data disk name, "parity", "2-parity", …).
	Source     string            `json:"source,omitempty"`
	ConfigOn   string            `json:"config_on,omitempty"`
	Config     string            `json:"config,omitempty"`
	ConfigName string            `json:"config_name,omitempty"`
	Map        map[string]string `json:"map,omitempty"`
	Policy     string            `json:"policy,omitempty"`   // mergerfs create policy
	MinFree    string            `json:"min_free,omitempty"` // mergerfs minfreespace
	Diff       bool              `json:"diff,omitempty"`     // snapraid diff after mounting
	// Unlock: Dataset limits it to one encryption root; Keys holds
	// passphrases by encryption root. Keys are never stored or logged.
	Dataset string            `json:"dataset,omitempty"`
	Keys    map[string]string `json:"keys,omitempty"`
	// Create (the pool builder): Pool is the new pool's name.
	Engine      string            `json:"engine,omitempty"`      // zfs | mdadm | snapraid | btrfs
	Layout      string            `json:"layout,omitempty"`      // mirror, raidz1-3; raid1, raid5, raid6, raid10; btrfs: single, raid1, raid1c3
	Disks       []string          `json:"disks,omitempty"`       // disk names (sdb) or by-id paths
	Wipe        map[string]string `json:"wipe,omitempty"`        // old disk → its serial, typed to wipe it
	Compression string            `json:"compression,omitempty"` // zfs: lz4 | zstd | off; btrfs: zstd:1 | zstd:3 | lzo | off
	Metadata    string            `json:"metadata,omitempty"`    // btrfs: the metadata profile (single, dup, raid1, raid1c3, raid1c4)
	Passphrase  string            `json:"passphrase,omitempty"`  // zfs: encrypt with this; never stored or logged
	FS          string            `json:"fs,omitempty"`          // mdadm: xfs | ext4
	Chunk       string            `json:"chunk,omitempty"`       // mdadm: 256K | 512K | 1M
	Parity      int               `json:"parity,omitempty"`      // snapraid: 1 or 2 parity disks
	// create and import, snapraid: spin its idle disks down after this
	// many minutes (0: never)
	SpindownMinutes int `json:"spindown_minutes,omitempty"`
	// destroy: wipe the disks afterwards; the pool's name, typed.
	WipeDisks bool   `json:"wipe_disks,omitempty"`
	Confirm   string `json:"confirm,omitempty"`
	// Add and replace disks: Purpose (add: data, parity, vdev, attach,
	// spare, grow); Old is the disk replaced, Mode copy or rebuild.
	Purpose string `json:"purpose,omitempty"`
	Old     string `json:"old,omitempty"`
	Mode    string `json:"mode,omitempty"`
	// Revision is the plan the operator reviewed (Plan.Revision). Apply
	// refuses to run anything else.
	// mount-disk: which partition, when the disk has several filesystems
	Partition string `json:"partition,omitempty"`
	Revision  string `json:"revision,omitempty"`
}

// Plan is everything an action will do, in order.
type Plan struct {
	source    string             // by-id identity of a persistent single-disk mount
	Action    string             `json:"action"`
	Pool      string             `json:"pool"` // inventory pool ID
	Name      string             `json:"name"` // name after the action
	Engine    string             `json:"engine"`
	Ops       []Op               `json:"ops"`
	Text      string             `json:"text"` // Ops as shown to people
	Pkr       string             `json:"pkr"`
	Warnings  []string           `json:"warnings,omitempty"`
	Notes     []string           `json:"notes,omitempty"`
	Schedules []schedule.Entry   `json:"schedules"`
	Record    config.ManagedPool `json:"record"`
	// RunsCommands is false for adopt and unmanage: no storage commands.
	RunsCommands bool `json:"runs_commands"`
	// Change: before/after lines (adding and replacing disks).
	Change []Change `json:"change,omitempty"`
	// Job is the disk job Apply queues after the instant steps, shown
	// step by step; JobID is its ID once queued (in the result).
	JobID int64 `json:"job_id,omitempty"`
	// destroy: what will be lost, what uses the pool and what happens to
	// each, the pool's disks; Blocked says why it can't go ahead now.
	Lost    []inventory.Fact `json:"lost,omitempty"`
	Uses    []Use            `json:"uses,omitempty"`
	Disks   []PlanDisk       `json:"disks,omitempty"`
	Blocked string           `json:"blocked,omitempty"`
	// NeedsKeys lists encryption roots that need a passphrase (unlock).
	NeedsKeys []string `json:"needs_keys,omitempty"`
	// Revision identifies exactly what this plan does: its commands, the
	// file contents it starts from and writes, and the record it saves.
	// Apply needs it back and refuses if the plan would now be different.
	Revision string `json:"revision"`
	// stamp names the backups of edited files; the revision leaves it
	// out, so a plan reviewed a while ago still matches.
	stamp string
	// jobDisks: the disks a queued disk job uses.
	jobDisks []string
}

// ErrStale means the plan changed since it was reviewed (HTTP 409).
var ErrStale = errors.New("the plan changed since you reviewed it (something on the system changed); review the new plan and apply again")

// revision hashes everything a plan would do. The record's timestamp
// and user are left out: they are filled in when it is applied.
func revision(pl *Plan) string {
	h := &hashed{stamp: pl.stamp}
	rec := pl.Record
	rec.Since, rec.By = time.Time{}, ""
	b, _ := json.Marshal(struct {
		Action, Pool, Name, Engine string
		Ops                        []Op
		Record                     config.ManagedPool
	}{pl.Action, pl.Pool, pl.Name, pl.Engine, pl.Ops, rec})
	h.Write(b)
	if pl.source != "" {
		fmt.Fprintf(h, "\x00source=%s", pl.source)
	}
	for _, op := range pl.Ops {
		fmt.Fprintf(h, "\x00%s\x00%s\x00%s\x00%v", op.before, op.after, op.unlockPool, op.okExit)
		if op.record != nil {
			r := *op.record
			r.Since, r.By = time.Time{}, ""
			b, _ := json.Marshal(r)
			h.Write(b)
		}
		fmt.Fprintf(h, "\x00%s", op.remove)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// hashed is a sha256 that drops the backup time from what it hashes.
type hashed struct {
	stamp string
	h     hash.Hash
}

func (x *hashed) Write(p []byte) (int, error) {
	if x.h == nil {
		x.h = sha256.New()
	}
	if x.stamp != "" {
		x.h.Write(bytes.ReplaceAll(p, []byte(x.stamp), nil))
	} else {
		x.h.Write(p)
	}
	return len(p), nil
}

func (x *hashed) Sum(b []byte) []byte {
	if x.h == nil {
		x.h = sha256.New()
	}
	return x.h.Sum(b)
}

// Op is one step: a command, a file edit, or Packrat's own config.
type Op struct {
	Kind string   `json:"kind"` // run | file | config
	Cmd  []string `json:"cmd,omitempty"`
	Path string   `json:"path,omitempty"`
	Diff []string `json:"diff,omitempty"` // "+ line" / "- line" / "  note"
	Why  string   `json:"why"`
	// job: the disk job's steps
	Steps []jobs.Step `json:"steps,omitempty"`
	// job: the way back, and what to say when it stops (jobs.DiskJob)
	undo           []jobs.Step
	undoFrom       int
	undoDone, note string

	before, after string // file content
	record        *config.ManagedPool
	keepBy        bool   // config: update an existing record; keep its Since and By
	remove        string // config: forget this pool ID
	okExit        []int  // run: exit codes that still mean success
	showOutput    bool   // run: keep the command's output in the result
	input         string // run: stdin (a passphrase); never shown
	unlockPool    string // unlock: the pool to unlock after an import
	keys          map[string]string
	apply         func() error // settings: change Packrat's own settings
	spinID        string       // settings: this pool's spin-down time
	spinAfter     int
	teardown      bool // destroy: a step that takes the pool apart
	last          bool // destroy: the step after which the pool is gone
}

// Result is what Apply did.
type Result struct {
	OK   bool      `json:"ok"`
	Plan Plan      `json:"plan"`
	Log  []LogLine `json:"log"`
	// After a failure: the steps undone (newest first), and where that
	// leaves the system.
	Undone  []LogLine `json:"undone,omitempty"`
	Summary string    `json:"summary,omitempty"`
}

// LogLine is the outcome of one op.
type LogLine struct {
	Op     string `json:"op"`
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}

// ErrInput is a problem with the request (HTTP 400).
var ErrInput = errors.New("invalid request")

func inputErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(format, a...))
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// Scan lists every pool with what can be done with it.
func (m *Manager) Scan(ctx context.Context) (*Scan, error) {
	inv, err := m.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	managed, err := m.Store.Pools()
	if err != nil {
		return nil, err
	}
	all := schedule.Detect(m.Host)
	sc := &Scan{ScannedAt: inv.CollectedAt, Warnings: inv.Warnings, Candidates: []Candidate{}}
	for _, p := range inv.Pools {
		c := Candidate{Pool: p, Schedules: orEmpty(schedule.ForPool(all, schedTarget(p)))}
		if mp := findManaged(p, managed); mp != nil {
			c.Managed = mp
			if !p.Imported && (p.Engine == "zfs" || p.Engine == "mdadm" || p.Engine == "btrfs") {
				c.Action = "import" // not running: Import brings it back with its record
			} else if p.NotMounted() {
				c.Action = "mount" // running, its files out of reach
			} else if oldBtrfsRecord(p, managed) != nil {
				c.Action = "merge" // its Btrfs filesystem has a record of its own (before Phase 15)
			}
		} else if p.Imported {
			c.Action = "adopt"
		} else if p.Engine == "zfs" || p.Engine == "mdadm" || p.Engine == "btrfs" {
			c.Action = "import"
		}
		sc.Candidates = append(sc.Candidates, c)
	}
	sc.Probe = m.LastProbe()
	for _, a := range snapArrays(sc.Probe) {
		c := Candidate{Pool: a.pool(), Action: "import", SnapRAID: a.candidate(), Schedules: []schedule.Entry{}}
		sc.Candidates = append(sc.Candidates, c)
	}
	for _, d := range inv.Disks {
		if d.System || d.Usage != nil {
			continue
		}
		for _, p := range d.Partitions {
			if len(p.Mountpoints) == 0 && (p.FSType == "xfs" || p.FSType == "ext4") {
				sc.Unmounted++
			}
		}
	}
	return sc, nil
}

// snapArray returns the probed SnapRAID array with this ID or name.
func (m *Manager) snapArray(id string) (snapArray, bool) {
	for _, a := range snapArrays(m.LastProbe()) {
		if a.id == id || a.name == id {
			return a, true
		}
	}
	return snapArray{}, false
}

// ArrayNames are the records of the mdadm arrays Packrat manages, by UUID.
func (m *Manager) ArrayNames() map[string]inventory.Recorded {
	ms, err := m.Store.Pools()
	if err != nil {
		return nil // the names the kernel gives them then
	}
	names := map[string]inventory.Recorded{}
	for _, p := range ms {
		if p.Engine == "mdadm" && p.UUID != "" {
			names[p.UUID] = inventory.Recorded{ID: p.ID, Name: p.Name}
		}
	}
	return names
}

// Managed returns the managed record for a pool, if any.
func (m *Manager) Managed(p inventory.Pool) *config.ManagedPool {
	ms, err := m.Store.Pools()
	if err != nil {
		return nil
	}
	return findManaged(p, ms)
}

func findManaged(p inventory.Pool, ms []config.ManagedPool) *config.ManagedPool {
	for i := range ms {
		if ms[i].Is(p.ID, p.Engine, p.UUID) {
			return &ms[i]
		}
	}
	return nil
}

// schedTarget is a pool as the old-schedule scan looks for it.
func schedTarget(p inventory.Pool) schedule.Target {
	return schedule.Target{Engine: p.Engine, Name: p.Name, FSUUID: p.FSUUID(), Mount: p.Mountpoint}
}

// recordTarget is a managed pool as the scan looks for it.
func recordTarget(mp config.ManagedPool, inv *inventory.Inventory) schedule.Target {
	for _, p := range inv.Pools {
		if mp.Is(p.ID, p.Engine, p.UUID) {
			t := schedTarget(p)
			if t.Mount == "" {
				t.Mount = mp.Mount
			}
			return t
		}
	}
	t := schedule.Target{Engine: mp.Engine, Name: mp.Name, Mount: mp.Mount}
	if mp.Engine == "btrfs" {
		t.FSUUID = mp.UUID
	}
	return t
}

// covers reports whether an old schedule Packrat turned off for owner
// maintained the pool t too: it named every pool of the engine, or t among
// others (zpool scrub tank archive, #442).
func (m *Manager) covers(d config.DisabledSchedule, owner config.ManagedPool, t schedule.Target) bool {
	if eng, shared := d.Shared(owner); shared {
		return eng == t.Engine
	}
	var es []schedule.Entry
	if d.Kind == "timer" {
		es = schedule.Timer(m.Host, d.File) // as systemd reads it
	}
	if len(es) == 0 {
		es = schedule.Parse(m.Host, d.Text)
	}
	return len(schedule.ForPool(es, t)) > 0
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// Plan works out what an action would do. It never changes anything, so
// it is allowed in read-only mode.
func (m *Manager) Plan(ctx context.Context, o Options) (*Plan, error) {
	pl, err := m.plan(ctx, o)
	if err != nil {
		return nil, err
	}
	pl.Revision = revision(pl)
	return pl, nil
}

func (m *Manager) plan(ctx context.Context, o Options) (*Plan, error) {
	if err := m.beingMade(o); err != nil {
		return nil, err
	}
	inv, err := m.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	managed, err := m.Store.Pools()
	if err != nil {
		return nil, err
	}
	if o.Action == "unmanage" {
		return m.planUnmanage(o, inv, managed)
	}
	if o.Action == "create" {
		return m.planCreate(ctx, o, inv, managed)
	}
	if o.Action == "add-disk" {
		return m.planAddDisk(ctx, o, inv, managed)
	}
	if o.Action == "replace-disk" {
		return m.planReplace(ctx, o, inv, managed)
	}
	if o.Action == "remove-disk" {
		return m.planRemoveDisk(ctx, o, inv, managed)
	}
	if o.Action == "destroy" {
		return m.planDestroy(ctx, o, inv, managed)
	}
	if o.Action == "mount-disk" || o.Action == "format-disk" || o.Action == "unmount-disk" { // a single disk (single.go)
		var pl *Plan
		switch o.Action {
		case "mount-disk":
			pl, err = m.planMountDisk(ctx, o, inv)
		case "format-disk":
			pl, err = m.planFormatDisk(ctx, o, inv, managed)
		default:
			pl, err = m.planUnmountDisk(ctx, o, inv)
		}
		if err != nil {
			return nil, err
		}
		pl.Text = text(pl.Ops)
		return pl, nil
	}
	p, ok := inv.Pool(o.Pool)
	if o.Action == "import" {
		p, ok = inv.Importable(o.Pool)
	}
	if !ok {
		a, found := m.snapArray(o.Pool)
		if !found || o.Action != "import" {
			if m.LastProbe() == nil && o.Action == "import" {
				return nil, inputErr("no pool %q. To import a SnapRAID array from its disks, look for it first: Scan disks on the Import screen, or pkr pool scan --probe", o.Pool)
			}
			return nil, inputErr("no pool %q", o.Pool)
		}
		pl, err := m.planSnapRAID(ctx, a, o)
		if err != nil {
			return nil, err
		}
		all := schedule.Detect(m.Host)
		pl.Schedules = orEmpty(schedule.ForPool(all, schedule.Target{Engine: "snapraid", Name: pl.Name}))
		m.planSchedules(pl, o, managed, inv, all, schedule.Target{Engine: "snapraid", Name: pl.Name})
		pl.Pkr += pkrCommon(o)
		pl.Ops = append(pl.Ops, Op{Kind: "config", Path: m.Store.Dir + "/pools.toml", record: &pl.Record,
			Why: "Record the pool as managed by Packrat", Diff: recordDiff(pl.Record)})
		if err := m.planSpindown(ctx, pl, o, poolDisks(a.pool(), inv)); err != nil {
			return nil, err
		}
		pl.Text = text(pl.Ops)
		return pl, nil
	}
	if o.Action == "unlock" {
		return m.planUnlock(p, o)
	}
	// A pool Packrat manages that isn't running (exported, not assembled,
	// not mounted: it didn't come up at boot) is brought back with Import,
	// keeping its record; anything else managed is refused.
	mp := findManaged(p, managed)
	if o.Action == "merge" {
		return m.planMerge(p, mp, managed)
	}
	if mp != nil && o.Action != "mount" && (o.Action != "import" || p.Imported) {
		return nil, inputErr("%s is already managed by Packrat (%s %s)", p.Name, mp.How, mp.Since.Format("2006-01-02"))
	}
	all := schedule.Detect(m.Host)
	var pl *Plan
	switch o.Action {
	case "adopt":
		if !p.Imported {
			return nil, inputErr("%s is not running on this system; import it instead", p.Name)
		}
		name, err := arrayName(p, inv, managed, o.As)
		if err != nil {
			return nil, err
		}
		pl = &Plan{Action: "adopt", Pool: p.ID, Name: name, Engine: p.Engine}
		pl.Record = m.record(p.ID, name, p.Engine, "adopted", o)
		pl.Record.UUID = p.UUID
		if p.Engine == "snapraid" {
			m.snapIdentities(ctx, pl)
		}
		pl.Pkr = "pkr pool adopt " + p.Name
		if name != p.Name {
			pl.Pkr += " --as " + name
		}
		if o.Mount != "" {
			if err := m.planMountArray(ctx, pl, p, inv, o); err != nil {
				return nil, err
			}
			pl.Pkr += mountFlags(o)
			break
		}
		if o.ReadOnly || o.Persist {
			return nil, inputErr("mounting read-only or at boot needs a mount point (--mount DIR)")
		}
		pl.Notes = append(pl.Notes, "No commands run on the pool. Packrat records it and starts looking after it.")
		if p.NotMounted() {
			pl.Notes = append(pl.Notes, "The array isn't mounted, so its files can't be seen: add a mount point (--mount DIR), or mount it later with Mount… on Storage or pkr pool mount "+name+".")
		}
	case "mount":
		if mp == nil {
			return nil, inputErr("Packrat doesn't manage %s yet: adopt it with a mount point instead (pkr pool adopt %s --mount DIR)", p.Name, p.Name)
		}
		if !p.Imported {
			return nil, inputErr("%s is not running on this system; import it instead", p.Name)
		}
		if o.Mount == "" {
			o.Mount = "/mnt/" + mp.Name
		}
		pl = &Plan{Action: "mount", Pool: p.ID, Name: mp.Name, Engine: p.Engine, Schedules: []schedule.Entry{}}
		if err := m.planMountArray(ctx, pl, p, inv, o); err != nil {
			return nil, err
		}
		pl.Record = keepRecord(*mp, config.ManagedPool{Mount: o.Mount, UUID: p.UUID, ParityReadOnly: mp.ParityReadOnly}, o)
		pl.Pkr = "pkr pool mount " + mp.Name + mountFlags(o)
		diff := []string{fmt.Sprintf("+   mount = %q", o.Mount)}
		if pl.Record.Maintenance != mp.Maintenance {
			diff = append(diff, fmt.Sprintf("+   maintenance = %q  # until the pool is read-write", pl.Record.Maintenance))
		}
		diff = append(diff, takeDisabled(&pl.Record, oldBtrfsRecord(p, managed))...)
		pl.Ops = append(pl.Ops, Op{Kind: "config", Path: m.Store.Dir + "/pools.toml", record: &pl.Record, keepBy: true,
			Why: "Remember where it's mounted", Diff: diff})
		if err := m.mergeOps(pl, p, mp.ID, mp.Name, managed); err != nil {
			return nil, err
		}
		pl.Text = text(pl.Ops)
		return pl, nil
	case "import":
		if p.Imported {
			return nil, inputErr("%s is already running; adopt it instead", p.Name)
		}
		switch p.Engine {
		case "zfs":
			pl, err = m.planZFS(p, inv, o)
		case "mdadm":
			pl, err = m.planMD(ctx, p, inv, o)
		case "btrfs":
			pl, err = m.planBtrfs(ctx, p, o)
		default:
			return nil, inputErr("importing %s pools is not supported yet", p.Engine)
		}
		if err != nil {
			return nil, err
		}
	default:
		return nil, inputErr("unknown action %q (adopt, import, mount, merge or unmanage)", o.Action)
	}
	if mp != nil {
		pl.Record = keepRecord(*mp, pl.Record, o)
		pl.Name = mp.Name
		pl.Notes = append(pl.Notes, "Packrat already manages "+mp.Name+": importing brings it back with its settings (alerts, maintenance, and the old schedules it turned off), as recorded since "+mp.Since.Format("2006-01-02")+".")
		pl.Pkr += pkrCommon(o)
		pl.Ops = append(pl.Ops, Op{Kind: "config", Path: m.Store.Dir + "/pools.toml", record: &pl.Record,
			Why: "Update the pool's record (how it's mounted now)", Diff: recordDiff(pl.Record)})
		pl.Text = text(pl.Ops)
		return pl, nil
	}
	known := schedTarget(p)
	if o.Action != "adopt" {
		known.Name = pl.Name // adopted, old schedules name the array, not the name it gets here
	}
	if known.Mount == "" {
		known.Mount = pl.Record.Mount
	}
	pl.Schedules = orEmpty(schedule.ForPool(all, known))
	m.planSchedules(pl, o, managed, inv, all, known)
	pl.Pkr += pkrCommon(o)
	var kept []string
	if o.Action == "adopt" {
		kept = takeDisabled(&pl.Record, oldBtrfsRecord(p, managed))
	}
	pl.Ops = append(pl.Ops, Op{Kind: "config", Path: m.Store.Dir + "/pools.toml", record: &pl.Record,
		Why: "Record the pool as managed by Packrat", Diff: append(recordDiff(pl.Record), kept...)})
	if err := m.planSpindown(ctx, pl, o, poolDisks(p, inv)); err != nil {
		return nil, err
	}
	if o.Action == "adopt" {
		if err := m.mergeOps(pl, p, pl.Record.ID, pl.Record.Name, managed); err != nil {
			return nil, err
		}
	}
	pl.Text = text(pl.Ops)
	return pl, nil
}

// keepRecord is a managed pool's record after it's imported again: its
// identity and settings stay; what the import determines (where it's
// mounted, the array's UUID) is updated. Imported read-only, maintenance
// waits until it's read-write, as for a first import.
func keepRecord(was, now config.ManagedPool, o Options) config.ManagedPool {
	r := was
	if now.Mount != "" {
		r.Mount = now.Mount
	}
	if now.UUID != "" {
		r.UUID = now.UUID
	}
	if len(now.Disks) > 0 {
		r.Disks = now.Disks
	}
	r.ParityReadOnly = now.ParityReadOnly
	if o.ReadOnly && r.Maintenance != "off" {
		r.Maintenance = "read-only"
	}
	return r
}

func (m *Manager) record(id, name, engine, how string, o Options) config.ManagedPool {
	return config.ManagedPool{ID: id, Name: name, Engine: engine, How: how, Since: m.now().UTC().Truncate(time.Second),
		Alerts: o.Alerts == nil || *o.Alerts, Maintenance: "off"}
}

// planSchedules decides the maintenance state and, when asked, the edits
// that turn old schedules off. Never two schedulers at once.
// all is every schedule found, t the pool as they name it.
func (m *Manager) planSchedules(pl *Plan, o Options, managed []config.ManagedPool, inv *inventory.Inventory, all []schedule.Entry, t schedule.Target) {
	maint := o.Maintenance == nil || *o.Maintenance
	// Shared timers another managed pool turned off cover this pool too,
	// but a disabled timer is invisible to the scan: take them over from
	// the records, so this pool keeps them off when the other one goes.
	for _, mp := range managed {
		if mp.ID == pl.Record.ID {
			continue
		}
		for _, d := range mp.Disabled {
			if d.Kind != "timer" || slices.ContainsFunc(pl.Schedules, func(e schedule.Entry) bool { return e.Kind == "timer" && e.File == d.File }) ||
				!m.covers(d, mp, t) {
				continue
			}
			eng, _ := d.Shared(mp)
			pl.Schedules = append(pl.Schedules, schedule.Entry{Kind: "timer", Source: d.File, File: d.File, Text: d.Text, Engine: eng, Pool: d.Pool, Task: "turned off for " + mp.Name, DisabledFor: mp.ID})
		}
	}
	var active []schedule.Entry
	for _, e := range pl.Schedules {
		if e.DisabledFor != "" {
			// Already turned off for another managed pool: keep it off, but
			// not for a pool Packrat won't maintain (#447).
			if !maint {
				continue
			}
			pl.Record.Disabled = append(pl.Record.Disabled, config.DisabledSchedule{Kind: e.Kind, File: e.File, Text: e.Text, Engine: e.Engine, Pool: e.Pool})
			continue
		}
		active = append(active, e)
	}
	running := slices.ContainsFunc(active, func(e schedule.Entry) bool { return e.Active() })
	// Scripts run by cron (run-parts directories) are never edited by
	// Packrat: while one is active, maintenance waits for it to go.
	var scripts []string
	for _, e := range active {
		if e.Kind == "script" && e.Active() && !slices.Contains(scripts, e.File) {
			scripts = append(scripts, e.File)
		}
	}
	if maint && o.DisableOld && len(scripts) > 0 {
		pl.Warnings = append(pl.Warnings, "Packrat doesn't edit scripts: remove the "+pl.Engine+" lines from "+strings.Join(scripts, ", ")+" yourself. Until then Packrat's maintenance waits; it starts by itself within a minute after.")
	}
	switch {
	case !maint:
		pl.Record.Maintenance = "off"
		if len(active) > 0 {
			pl.Notes = append(pl.Notes, "Packrat maintenance is off for this pool, so the existing schedules stay as they are.")
		}
		return
	case running && !o.DisableOld:
		pl.Record.Maintenance = "waiting"
		pl.Notes = append(pl.Notes, "Packrat maintenance stays off until the existing schedules are disabled, so the pool is never maintained by two schedulers.")
		return
	}
	pl.Record.Maintenance = "packrat"
	if len(scripts) > 0 {
		pl.Record.Maintenance = "waiting"
	}
	if o.ReadOnly {
		// Nothing that writes runs on a pool imported read-only first: a
		// SnapRAID sync would switch parity to read-write and then fail on
		// the read-only data disks (#66). Packrat starts once it's
		// read-write.
		pl.Record.Maintenance = "read-only"
		pl.Notes = append(pl.Notes, "Packrat maintenance waits while the pool is read-only, and starts by itself within a minute once it's mounted read-write.")
	}
	if !o.DisableOld || len(active) == 0 {
		return
	}
	stamp := pl.stamp // one for the whole plan: the revision leaves it out
	if stamp == "" {
		stamp = m.now().UTC().Format("20060102-150405")
		pl.stamp = stamp
	}
	pl.Notes = append(pl.Notes, alsoStops(active, managed, inv, all, pl.Record.ID, t)...)
	byFile := map[string][]string{}
	var files []string
	for _, e := range active {
		if e.Kind == "script" {
			continue // see above: left as it is
		}
		pl.Record.Disabled = append(pl.Record.Disabled, config.DisabledSchedule{Kind: e.Kind, File: e.File, Text: e.Text, Engine: e.Engine, Pool: e.Pool})
		if e.Kind == "timer" {
			pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"systemctl", "disable", "--now", e.File}, Why: "Turn off the old " + e.Task + " timer"})
			continue
		}
		if _, ok := byFile[e.File]; !ok {
			files = append(files, e.File)
		}
		if !slices.Contains(byFile[e.File], e.Text) {
			byFile[e.File] = append(byFile[e.File], e.Text)
		}
	}
	for _, f := range files {
		before, err := m.Host.ReadFile(f)
		if err != nil {
			pl.Warnings = append(pl.Warnings, "cannot read "+f+": "+err.Error())
			continue
		}
		after, _ := schedule.DisableLines(string(before), byFile[f], pl.Record.ID)
		backup := "/etc/packrat/backup/" + strings.ReplaceAll(strings.TrimPrefix(f, "/"), "/", "_") + "." + stamp
		diff := []string{}
		for _, l := range byFile[f] {
			diff = append(diff, "- "+l, "+ "+schedule.Marker+pl.Record.ID+") "+l)
		}
		diff = append(diff, "  backup: "+backup)
		for i := range pl.Record.Disabled {
			if pl.Record.Disabled[i].File == f {
				pl.Record.Disabled[i].Backup = backup
			}
		}
		pl.Ops = append(pl.Ops, Op{Kind: "file", Path: f, before: string(before), after: after, Diff: diff,
			Why: fmt.Sprintf("Comment out %d old schedule line(s)", len(byFile[f]))})
	}
}

// alsoStops says which other pools lose their old maintenance when these
// schedules are turned off: the ones they cover that Packrat doesn't
// maintain (#442).
func alsoStops(off []schedule.Entry, managed []config.ManagedPool, inv *inventory.Inventory, all []schedule.Entry, id string, t schedule.Target) []string {
	var notes []string
	seen := map[string]bool{}
	for _, e := range off {
		if e.Kind == "script" || !e.Active() || seen[e.File+"\n"+e.Text] || (e.Kind == "timer" && seen[e.File]) {
			continue
		}
		seen[e.File+"\n"+e.Text], seen[e.File] = true, e.Kind == "timer"
		var names []string
		add := func(n string) {
			if !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
		for _, x := range all {
			if x.Kind != e.Kind || x.File != e.File || (e.Kind == "cron" && x.Text != e.Text) || x.Task == "snapshot" {
				continue
			}
			known := x.Covered(t)
			for _, p := range inv.Pools {
				if p.ID == id || !x.Covered(schedTarget(p)) || p.Engine == t.Engine && p.Name == t.Name {
					continue
				}
				known = true
				if mp := findManaged(p, managed); mp == nil || mp.Maintenance == "off" {
					add(p.Name)
				}
			}
			if !known && x.Pool != "" {
				add(x.Pool) // named, and not on this system now
			}
		}
		if len(names) > 0 {
			notes = append(notes, "Turning off \""+e.Text+"\" ("+e.Source+") also stops it for "+strings.Join(names, ", ")+", which Packrat doesn't maintain. Adopt "+map[bool]string{true: "it", false: "them"}[len(names) == 1]+" too, or schedule that yourself.")
		}
	}
	return notes
}

func pkrCommon(o Options) string {
	s := ""
	if o.Maintenance != nil && !*o.Maintenance {
		s += " --no-maintenance"
	}
	if o.Alerts != nil && !*o.Alerts {
		s += " --no-alerts"
	}
	if o.DisableOld {
		s += " --disable-old-schedule"
	}
	return s
}

func recordDiff(r config.ManagedPool) []string {
	d := []string{
		fmt.Sprintf(`+ [[pool]] name = %q  engine = %q  how = %q`, r.Name, r.Engine, r.How),
		fmt.Sprintf(`+   alerts = %t  maintenance = %q`, r.Alerts, r.Maintenance),
	}
	if r.Maintenance == "read-only" {
		d[1] += "  # until the pool is read-write"
	}
	if r.Maintenance == "waiting" {
		d[1] += "  # until the old schedules are disabled"
	}
	if r.Mount != "" {
		d = append(d, fmt.Sprintf(`+   mount = %q`, r.Mount))
	}
	for _, k := range r.Disks {
		id := k.UUID
		if id == "" {
			id = "(learned when it is mounted)"
		}
		d = append(d, fmt.Sprintf(`+   disk %s  %s  filesystem %s`, k.Label, k.Dir, id))
	}
	return d
}

// ---- import ---------------------------------------------------------------

func (m *Manager) planZFS(p inventory.Pool, inv *inventory.Inventory, o Options) (*Plan, error) {
	name := p.Name
	if o.As != "" {
		name = o.As
	}
	if !sys.PoolName(name) || !sys.PoolName(p.Name) {
		return nil, inputErr("%q is not a valid pool name", name)
	}
	if o.Upgrade && o.ReadOnly {
		return nil, inputErr("a pool imported read-only cannot be upgraded; import it read-write first")
	}
	pl := &Plan{Action: "import", Pool: p.ID, Name: name, Engine: "zfs", RunsCommands: true}
	cmd := []string{"zpool", "import", "-d", "/dev/disk/by-id"}
	if o.Force {
		cmd = append(cmd, "-f")
	}
	if o.ReadOnly {
		cmd = append(cmd, "-o", "readonly=on")
	}
	if p.ID != inventory.ID("zfs", p.Name) && p.UUID != "" {
		// another pool has this name: import by the numeric id (#50)
		cmd = append(cmd, p.UUID)
		// only a pool that is really running takes the name: two exported
		// pools called the same can each be imported as they are (#96)
		running := slices.ContainsFunc(inv.Pools, func(q inventory.Pool) bool { return q.Engine == "zfs" && q.Imported && q.Name == name })
		if running {
			return nil, inputErr("a pool called %s is already running: import this one under another name (As)", name)
		}
	} else {
		cmd = append(cmd, p.Name)
	}
	if name != p.Name {
		cmd = append(cmd, name)
	}
	why := "Import the pool"
	if o.ReadOnly {
		why += " read-only (switch to read-write later from the pool page)"
	}
	pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: cmd, Why: why})
	if o.Upgrade {
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"zpool", "upgrade", name}, Why: "Turn on new pool features (the pool may not import on older systems again)"})
	}
	if p.State != "" && p.State != "ONLINE" {
		pl.Warnings = append(pl.Warnings, fmt.Sprintf("The pool reports %s. Check the disks before importing.", p.State))
	}
	st := strings.ToLower(p.Status)
	if strings.Contains(st, "another system") || strings.Contains(st, "last accessed by") {
		if o.Force {
			pl.Warnings = append(pl.Warnings, "This pool was last used by another system and not exported. Make sure that machine is powered off before forcing the import, or the pool can be damaged.")
		} else {
			pl.Warnings = append(pl.Warnings, "This pool was last used by another system. The import will fail without Force; first make sure that machine is powered off.")
		}
	}
	if o.LoadKeys {
		pl.Ops = append(pl.Ops, Op{Kind: "unlock", unlockPool: name, keys: o.Keys, Why: "Unlock encrypted datasets: keys from key files now; passphrases are asked for after the import"})
	}
	pl.Notes = append(pl.Notes, "Datasets, snapshots and properties come across as they are, with their own mount points. ZFS remembers the pool at boot (zpool.cache).")
	pl.Record = m.record(inventory.ID("zfs", name), name, "zfs", "imported", o)
	pl.Pkr = "pkr pool import " + p.Name
	if name != p.Name {
		pl.Pkr += " --as " + name
	}
	for _, f := range []struct {
		on   bool
		flag string
	}{{o.ReadOnly, " --read-only"}, {o.Force, " --force"}, {o.Upgrade, " --upgrade"}, {o.LoadKeys, " --load-keys"}} {
		if f.on {
			pl.Pkr += f.flag
		}
	}
	return pl, nil
}

// MemberPath is a member device's /dev/disk/by-id name ("" none).
func MemberPath(dev string, inv *inventory.Inventory) string { return memberPath(dev, inv) }

// elsewhere reports whether an /etc/fstab source is a filesystem on a disk
// or device other than an md array, as far as can be told.
func elsewhere(src string, inv *inventory.Inventory) bool {
	if strings.HasPrefix(src, "/dev/") && !strings.HasPrefix(src, "/dev/md") && !strings.HasPrefix(src, "/dev/disk/by-") {
		return true
	}
	if strings.HasPrefix(src, "/dev/disk/by-id/") && !strings.HasPrefix(src, "/dev/disk/by-id/md-") {
		return true
	}
	key, v, ok := strings.Cut(src, "=")
	if d, by := strings.CutPrefix(src, "/dev/disk/by-uuid/"); by {
		key, v, ok = "UUID", d, true
	}
	if !ok {
		return !strings.HasPrefix(src, "/dev/")
	}
	for _, d := range inv.Disks {
		for _, pt := range d.Partitions {
			if strings.HasPrefix(pt.Path, "/dev/md") || pt.FSType == "linux_raid_member" {
				continue
			}
			if key == "UUID" && strings.EqualFold(pt.UUID, v) || key == "LABEL" && pt.Label == v {
				return true
			}
		}
	}
	return false
}

func (m *Manager) planMD(ctx context.Context, p inventory.Pool, inv *inventory.Inventory, o Options) (*Plan, error) {
	if p.UUID == "" {
		return nil, inputErr("%s has no array UUID; cannot assemble it safely", p.Name)
	}
	name := o.As
	if name == "" {
		name = strings.TrimPrefix(p.Name, "md/")
	}
	if !sys.PoolName(name) {
		return nil, inputErr("%q is not a valid array name", name)
	}
	if o.Mount != "" && !sys.MountDir(o.Mount) {
		return nil, inputErr("mount point %q must be a clean path under /mnt, /srv or /media", o.Mount)
	}
	if o.Mount != "" {
		if why := m.mountTakenBy(ctx, o.Mount, func(f []string) bool { return !elsewhere(f[0], inv) }); why != "" {
			return nil, inputErr("can't mount %s at %s: %s", p.Name, o.Mount, why)
		}
	}
	dev := "/dev/md/" + name
	pl := &Plan{Action: "import", Pool: p.ID, Name: name, Engine: "mdadm", RunsCommands: true}
	cmd := []string{"mdadm", "--assemble", dev, "--uuid=" + p.UUID}
	for _, mb := range p.Members {
		by := memberPath(mb.Device, inv)
		if by == "" {
			return nil, inputErr("member %s of %s has no /dev/disk/by-id name, so Packrat can't name it safely (/dev/sdX names can point at another disk after a reboot)", path.Base(mb.Device), p.Name)
		}
		cmd = append(cmd, by)
	}
	pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: cmd, Why: "Assemble the array from its members only (no other disk is read)"})
	if o.Fsck {
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"fsck", "-n", dev}, Why: "Check the filesystem without changing anything"})
	}
	if o.Mount != "" {
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"mkdir", "-p", o.Mount}, Why: "Create the mount point"})
		mc := []string{"mount"}
		if o.ReadOnly {
			// Read-only first: no journal replay either (ext4 and XFS
			// both take norecovery; other filesystems refuse to mount).
			mc = append(mc, "-o", "ro,norecovery")
		}
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: append(mc, dev, o.Mount), Why: "Mount it"})
	}
	if o.Persist {
		conf := m.Platform.MDAdmConf()
		before, _ := m.Host.ReadFile(conf)
		if strings.Contains(string(before), p.UUID) {
			pl.Notes = append(pl.Notes, conf+" already lists this array.")
		} else {
			line := fmt.Sprintf("ARRAY %s UUID=%s", dev, p.UUID)
			pl.Ops = append(pl.Ops, Op{Kind: "file", Path: conf, before: string(before), after: appendLine(string(before), line),
				Diff: []string{"+ " + line}, Why: "Remember the array and its name at boot"})
		}
		if o.Mount != "" {
			fstab, _ := m.Host.ReadFile("/etc/fstab")
			if fstabHas(string(fstab), o.Mount) {
				pl.Warnings = append(pl.Warnings, "/etc/fstab already has an entry for "+o.Mount+"; it is left as it is.")
			} else {
				opts := "defaults,nofail"
				if o.ReadOnly {
					opts += ",ro,norecovery"
				}
				line := fmt.Sprintf("%s %s auto %s 0 0", dev, o.Mount, opts)
				pl.Ops = append(pl.Ops, Op{Kind: "file", Path: "/etc/fstab", before: string(fstab), after: appendLine(string(fstab), line),
					Diff: []string{"+ " + line}, Why: "Mount it at boot (nofail: a missing array never blocks booting)"})
				pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"systemctl", "daemon-reload"}, Why: "Let systemd see the new fstab entry"})
			}
		}
		pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: m.Platform.InitramfsCmd(), Why: "Rebuild the initramfs so the array keeps its name after reboots"})
	}
	pl.Record = m.record(inventory.ID("mdadm", name), name, "mdadm", "imported", o)
	pl.Record.UUID, pl.Record.Mount = p.UUID, o.Mount
	pl.Pkr = "pkr pool import " + p.Name + " --as " + name
	if o.Mount != "" {
		pl.Pkr += " --mount " + o.Mount
	}
	for _, f := range []struct {
		on   bool
		flag string
	}{{o.ReadOnly, " --read-only"}, {o.Fsck, " --fsck"}, {o.Persist, " --persist"}} {
		if f.on {
			pl.Pkr += f.flag
		}
	}
	return pl, nil
}

// memberPath turns an mdadm member (sda1, /dev/sda1) into its stable
// /dev/disk/by-id path; "" when the inventory knows none. Disks are never
// named as /dev/sdX in a command (the names move between boots).
func memberPath(dev string, inv *inventory.Inventory) string {
	base := path.Base(dev)
	for _, d := range inv.Disks {
		for _, pt := range d.Partitions {
			if pt.Name == base && pt.ByID != "" {
				return pt.ByID
			}
		}
		if d.Name == base && d.ByID != "" {
			return d.ByID
		}
	}
	return ""
}

func appendLine(content, line string) string {
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return content + line + "\n"
}

// mountTaken says why a new pool can't mount at dir ("" = it can): an
// /etc/fstab line, a live mount at it or inside it, a ZFS dataset whose
// mount point is there (mounted or not: ZFS mounts without fstab), or a
// folder with files in it (#103). Plans run again at apply, before any
// disk is wiped, so this is checked then too.
func (m *Manager) mountTaken(ctx context.Context, dir string) string {
	return m.mountTakenBy(ctx, dir, nil)
}

// mountTakenBut is mountTaken, where an /etc/fstab line that mounts own
// (UUID=…) at dir itself doesn't count: the pool's own line, from when it
// was remembered at boot, on its way back (a managed pool that didn't
// come up).
func (m *Manager) mountTakenBut(ctx context.Context, dir, own string) string {
	return m.mountTakenBy(ctx, dir, func(f []string) bool { return own != "" && f[0] == own })
}

// mountTakenBy is mountTaken, where own tells the pool's own /etc/fstab
// line at dir (its fields) from another's.
func (m *Manager) mountTakenBy(ctx context.Context, dir string, own func([]string) bool) string {
	dir = path.Clean(dir)
	inside := func(p string) bool { p = path.Clean(p); return p == dir || strings.HasPrefix(p, dir+"/") }
	if fstab, err := m.Host.ReadFile("/etc/fstab"); err == nil {
		for _, l := range strings.Split(string(fstab), "\n") {
			if f := strings.Fields(l); len(f) >= 2 && own != nil && path.Clean(f[1]) == dir && own(f) {
				continue
			}
			if f := strings.Fields(l); len(f) >= 2 && !strings.HasPrefix(f[0], "#") && inside(f[1]) {
				return "/etc/fstab already mounts something at " + f[1]
			}
		}
	}
	if out, err := m.Host.Run(ctx, "findmnt", "-rn", "-o", "TARGET,SOURCE"); err == nil {
		for _, l := range strings.Split(string(out), "\n") {
			if f := strings.Fields(l); len(f) >= 1 && inside(sys.ShownMount(unescapeMount(f[0]))) {
				src := ""
				if len(f) > 1 {
					src = " (" + f[1] + ")"
				}
				return "something is mounted at " + sys.ShownMount(unescapeMount(f[0])) + src
			}
		}
	}
	if out, err := m.Host.Run(ctx, "zfs", "list", "-H", "-t", "filesystem", "-o", "name,mountpoint"); err == nil {
		for _, l := range strings.Split(string(out), "\n") {
			if f := strings.Split(l, "\t"); len(f) == 2 && strings.HasPrefix(f[1], "/") && inside(f[1]) {
				return "the ZFS dataset " + f[0] + " mounts at " + f[1]
			}
		}
	}
	if entries, _ := m.Host.Glob(dir + "/*"); len(entries) > 0 && !m.oldMountPoints(dir, entries) {
		return dir + " already has files in it"
	}
	return ""
}

// oldMountPoints reports whether all a SnapRAID pool's disk folder holds is
// the empty mount points (d1, parity1, …) of a pool of that name that was
// destroyed, or whose creation failed: they don't stop a new one.
func (m *Manager) oldMountPoints(dir string, entries []string) bool {
	if path.Dir(dir) != "/mnt/disks" {
		return false
	}
	for _, e := range entries {
		if isDir, _ := m.Host.Glob(e + "/."); !diskFolder.MatchString(path.Base(e)) || len(isDir) == 0 {
			return false
		}
		for _, p := range []string{"/*", "/.[!.]*"} {
			if in, _ := m.Host.Glob(e + p); len(in) > 0 {
				return false
			}
		}
	}
	return true
}

var diskFolder = regexp.MustCompile(`^(d|parity)[0-9]+$`)

// unescapeMount undoes findmnt -r's \x20 escapes.
func unescapeMount(s string) string {
	return strings.NewReplacer(`\x20`, " ", `\x09`, "\t", `\x5c`, `\`).Replace(s)
}

func fstabHas(fstab, mount string) bool {
	for _, l := range strings.Split(fstab, "\n") {
		f := strings.Fields(l)
		if len(f) >= 2 && !strings.HasPrefix(f[0], "#") && f[1] == mount {
			return true
		}
	}
	return false
}

// ---- unmanage --------------------------------------------------------------

func (m *Manager) planUnmanage(o Options, inv *inventory.Inventory, managed []config.ManagedPool) (*Plan, error) {
	var me *config.ManagedPool
	for i := range managed {
		if managed[i].ID == o.Pool || managed[i].Name == o.Pool {
			me = &managed[i]
		}
	}
	if me == nil {
		// the name the pool is listed by (an mdadm array created as
		// "fast" is md127: Phase 12)
		if p, ok := inv.Pool(o.Pool); ok {
			me = findManaged(p, managed)
		}
	}
	if me == nil {
		return nil, inputErr("%s is not managed by Packrat", o.Pool)
	}
	pl := &Plan{Action: "unmanage", Pool: me.ID, Name: me.Name, Engine: me.Engine, Record: *me, Schedules: []schedule.Entry{}}
	pl.Notes = append(pl.Notes, "Nothing is done to the pool itself: it stays imported and mounted. Packrat stops maintaining it and alerting on it.")
	if b, err := m.busy(me.ID); err != nil {
		return nil, err
	} else if b != "" {
		return nil, inputErr("%s is running for %s. Cancel it on the Jobs page (or let it finish) first, so it never runs next to the old schedule", b, me.Name)
	}
	// Old schedules come back, unless another managed pool also relies on
	// them being off: then they are handed over to that pool.
	other := func(d config.DisabledSchedule) string {
		for _, mp := range managed {
			if mp.ID == me.ID || mp.Maintenance == "off" {
				continue // off: it doesn't need them off (#447)
			}
			for _, x := range mp.Disabled {
				if x.Kind == d.Kind && x.File == d.File && x.Text == d.Text {
					return mp.ID
				}
			}
		}
		return ""
	}
	files := map[string]string{} // path → new content
	var order []string
	heirs := map[string]*config.ManagedPool{} // records handed a shared timer
	for _, d := range me.Disabled {
		heir := other(d)
		if heir == "" {
			// A schedule can still cover other pools Packrat maintains
			// (their records don't list it when they were adopted before,
			// or waited for it to go): hand it to one of them.
			for i := range managed {
				mp := &managed[i]
				if mp.ID == me.ID || mp.Maintenance == "off" || !m.covers(d, *me, recordTarget(*mp, inv)) {
					continue
				}
				heir = mp.ID
				if heirs[mp.ID] == nil {
					c := *mp
					heirs[mp.ID] = &c
				}
				h := heirs[mp.ID]
				h.Disabled = append(h.Disabled, d)
				break
			}
		}
		if heir != "" {
			what := d.File
			if d.Kind != "timer" {
				what = "\"" + d.Text + "\" in " + d.File
			}
			if n := what + " stays off: Packrat still maintains " + nameOf(managed, heir) + ", which it covers."; !slices.Contains(pl.Notes, n) {
				pl.Notes = append(pl.Notes, n)
			}
		}
		if d.Kind == "timer" {
			if heir == "" {
				pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"systemctl", "enable", "--now", d.File}, Why: "Turn the old timer back on"})
			}
			continue
		}
		cur, ok := files[d.File]
		if !ok {
			b, err := m.Host.ReadFile(d.File)
			if err != nil {
				pl.Warnings = append(pl.Warnings, "cannot read "+d.File+": "+err.Error())
				continue
			}
			cur = string(b)
			order = append(order, d.File)
		}
		marked := schedule.Marker + me.ID + ") " + d.Text
		repl := d.Text
		if heir != "" {
			repl = schedule.Marker + heir + ") " + d.Text
		}
		cur = strings.Replace(cur, marked, repl, 1)
		files[d.File] = cur
	}
	for _, f := range order {
		before, _ := m.Host.ReadFile(f)
		if string(before) == files[f] {
			continue
		}
		var diff []string
		old, nu := strings.Split(string(before), "\n"), strings.Split(files[f], "\n")
		for i := range old {
			if i < len(nu) && old[i] != nu[i] {
				diff = append(diff, "- "+strings.TrimSpace(old[i]), "+ "+strings.TrimSpace(nu[i]))
			}
		}
		pl.Ops = append(pl.Ops, Op{Kind: "file", Path: f, before: string(before), after: files[f], Diff: diff, Why: "Turn the old schedule lines back on"})
	}
	hids := make([]string, 0, len(heirs))
	for id := range heirs {
		hids = append(hids, id)
	}
	sort.Strings(hids)
	for _, id := range hids {
		h := heirs[id]
		pl.Ops = append(pl.Ops, Op{Kind: "config", Path: m.Store.Dir + "/pools.toml", record: h, keepBy: true,
			Why: "Hand the shared schedule over to " + h.Name, Diff: []string{fmt.Sprintf(`+ [[pool]] name = %q: disabled_schedule %s`, h.Name, h.Disabled[len(h.Disabled)-1].File)}})
	}
	pl.Ops = append(pl.Ops, Op{Kind: "config", Path: m.Store.Dir + "/pools.toml", remove: me.ID, Why: "Forget the pool",
		Diff: []string{fmt.Sprintf(`- [[pool]] name = %q  engine = %q  how = %q`, me.Name, me.Engine, me.How)}})
	pl.Pkr = "pkr pool unmanage " + me.Name
	pl.Text = text(pl.Ops)
	return pl, nil
}

// ---- apply -----------------------------------------------------------------

// Apply plans the action again and runs that plan, stopping at the first
// failure. Callers must have checked managing mode; the host refuses
// writes in read-only mode anyway.
func (m *Manager) Apply(ctx context.Context, o Options, user string) (*Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Once started, an apply runs to its end even if the client goes away:
	// stopping halfway would leave the system half changed.
	ctx = context.WithoutCancel(ctx)
	if (o.Action == "create" || o.Action == "add-disk" || o.Action == "replace-disk" || o.Action == "remove-disk" || o.Action == "destroy" ||
		o.Action == "mount-disk" || o.Action == "format-disk" || o.Action == "unmount-disk" || o.Action == "mount" || (o.Action == "adopt" && o.Mount != "")) && m.Refresh != nil {
		m.Refresh() // decide which disks are free on a fresh look, not a cached one
	}
	pl, err := m.Plan(ctx, o)
	if err != nil {
		return nil, err
	}
	if o.Revision == "" {
		return nil, inputErr("apply needs the revision of the plan you reviewed (plan first, then send its revision)")
	}
	if o.Revision != pl.Revision {
		return nil, ErrStale
	}
	if len(pl.Warnings) > 0 && slices.ContainsFunc(pl.Warnings, func(w string) bool { return strings.HasPrefix(w, "cannot read") }) {
		return nil, fmt.Errorf("cannot apply: %s", strings.Join(pl.Warnings, "; "))
	}
	if len(pl.NeedsKeys) > 0 {
		return nil, inputErr("enter the passphrase for %s", strings.Join(pl.NeedsKeys, ", "))
	}
	if pl.Action == "destroy" {
		if o.Confirm != pl.Name {
			return nil, inputErr("type %s to destroy it", pl.Name)
		}
		if pl.Blocked != "" {
			return nil, inputErr("%s", pl.Blocked)
		}
		if len(pl.Warnings) > 0 {
			return nil, fmt.Errorf("cannot apply: %s", strings.Join(pl.Warnings, "; "))
		}
	}
	res := &Result{Plan: *pl, OK: true, Log: []LogLine{}}
	if pl.Engine == "snapraid" && pl.Action == "import" {
		defer func() {
			if res.OK {
				m.pmu.Lock()
				m.probe = nil // the disks are mounted now; the probe is out of date
				m.pmu.Unlock()
			}
		}()
	}
	defer func() {
		if m.Refresh != nil {
			m.Refresh()
		}
	}()
	if o.Action == "create" {
		s := &inventory.Setup{Pool: pl.Name, Engine: pl.Engine, Progress: -1}
		for _, key := range o.Disks {
			if d, ok := m.byID(ctx, key); ok {
				s.Disks = append(s.Disks, d)
			}
		}
		m.making.Store(s)
		defer m.making.Store(nil)
	}
	var did []done
	checkExfat := o.Action == "format-disk" && o.FS == "exfat"
	for _, op := range pl.Ops {
		if checkExfat && len(op.Cmd) > 0 && (op.Cmd[0] == "wipefs" || op.Cmd[0] == "sgdisk") {
			if len(m.lacks(ctx, "mkfs.exfat")) > 0 {
				return nil, inputErr("mkfs.exfat is missing after installation. The disk was left untouched")
			}
			checkExfat = false
		}
		if op.Kind == "unlock" {
			lines, err := m.unlockAfterImport(ctx, op)
			res.Log = append(res.Log, lines...)
			if err != nil {
				// The pool is imported and recorded; only datasets stay
				// locked (unlock again). Nothing to roll back.
				res.OK = false
				res.Summary = pl.Name + " is imported and managed by Packrat, but some datasets are still locked: unlock them on the Storage page or with pkr pool unlock " + pl.Name + "."
				break
			}
			continue
		}
		if op.Kind == "job" {
			line := LogLine{Op: "queue a job: " + op.Why}
			id, err := m.queueJob(ctx, pl, op, user)
			if err != nil {
				line.Error = err.Error()
				res.Log = append(res.Log, line)
				res.OK = false
				res.Summary = "The steps above ran, but the job that finishes them couldn't start: " + err.Error()
				break
			}
			line.Op = fmt.Sprintf("job %d queued: %s", id, op.Why)
			res.Log = append(res.Log, line)
			res.Plan.JobID = id
			continue
		}
		var prev *config.ManagedPool
		if op.Kind == "config" && op.record != nil {
			prev = m.storedRecord(op.record.ID)
		}
		line := LogLine{Op: opLabel(op)}
		out, err := m.run(ctx, op, user)
		if op.showOutput && len(out) > 0 {
			line.Output = tail(string(out), 60)
		}
		if err != nil {
			line.Error = err.Error()
			var ee *sys.ExitError
			if errors.As(err, &ee) && ee.Stderr != "" {
				line.Output = strings.TrimSpace(ee.Stderr)
			}
		}
		res.Log = append(res.Log, line)
		if err != nil {
			res.OK = false
			if pl.Action == "destroy" {
				m.destroyFailed(ctx, pl, did, res) // boot files put back before the teardown only
			} else {
				m.rollback(ctx, pl, did, res)
			}
			break
		}
		did = append(did, done{op, prev})
	}
	return res, nil
}

// byID is the stable name of a disk an option names.
func (m *Manager) byID(ctx context.Context, key string) (string, bool) {
	inv, err := m.Inventory(ctx)
	if err != nil {
		return "", false
	}
	d, ok := findDisk(inv, key)
	return d.ByID, ok
}

// done is an applied step, kept to undo it if a later one fails.
type done struct {
	op   Op
	prev *config.ManagedPool // config: the record before this op
}

func (m *Manager) storedRecord(id string) *config.ManagedPool {
	ps, _ := m.Store.Pools()
	for i := range ps {
		if ps[i].ID == id {
			return &ps[i]
		}
	}
	return nil
}

// storageCmd: commands that bring storage up. They are not undone: an
// array or pool that came up stays up, and adopting it finishes the job.
func storageCmd(op Op) bool {
	if op.Kind != "run" || len(op.Cmd) == 0 {
		return false
	}
	switch op.Cmd[0] {
	case "zpool", "mdadm", "mount", "mergerfs", "zfs":
		return true
	case "systemctl":
		return len(op.Cmd) == 3 && op.Cmd[1] == "start" && strings.HasSuffix(op.Cmd[2], ".mount")
	}
	return false
}

// storageFile: files that describe storage that came up (kept with it).
func storageFile(p string) bool {
	return p == "/etc/fstab" || p == "/etc/snapraid.conf" || strings.HasSuffix(p, "mdadm.conf")
}

// rollback undoes, newest first, the steps of a failed apply that can be
// undone: old timers turned back on (or off), file edits restored, the
// pool record taken back. Storage that came up is left running; the
// summary says how to finish (#17).
func (m *Manager) rollback(ctx context.Context, pl *Plan, ops []done, res *Result) {
	up := slices.ContainsFunc(ops, func(d done) bool { return storageCmd(d.op) })
	// A SnapRAID array that failed partway isn't a pool anyone can adopt:
	// its disks are unmounted again and its files taken back, so the
	// create can be run again (#84).
	halfSnap := pl.Action == "create" && pl.Engine == "snapraid"
	// A Btrfs create that failed before its pool was mounted leaves an
	// empty filesystem behind, which would show as a pool to import: it's
	// taken off the disks again (they were wiped by the plan anyway), so
	// the create can simply be run again (#135).
	halfBtrfs := pl.Action == "create" && pl.Engine == "btrfs" && !up
	// An array that was running before (adopt, mount) goes back to how it
	// was: unmounted, its fstab line taken back.
	unmount := pl.Action == "adopt" || pl.Action == "mount"
	cleared := false
	var kept []string
	reload := false
	failed := 0
	undo := func(label string, err error) {
		l := LogLine{Op: label}
		if err != nil {
			l.Error = err.Error()
			failed++
		}
		res.Undone = append(res.Undone, l)
	}
	for i := len(ops) - 1; i >= 0; i-- {
		op, prev := ops[i].op, ops[i].prev
		switch {
		case op.Kind == "run" && len(op.Cmd) == 4 && op.Cmd[0] == "systemctl" && op.Cmd[2] == "--now" && strings.HasSuffix(op.Cmd[3], ".timer"):
			inv := map[string]string{"disable": "enable", "enable": "disable"}[op.Cmd[1]]
			if inv == "" {
				continue
			}
			_, err := m.Host.Run(ctx, "systemctl", inv, "--now", op.Cmd[3])
			undo("systemctl "+inv+" --now "+op.Cmd[3], err)
		case unmount && op.Kind == "run" && len(op.Cmd) > 2 && op.Cmd[0] == "mount":
			dir := op.Cmd[len(op.Cmd)-1]
			_, err := m.Host.Run(ctx, "umount", dir)
			undo("umount "+dir, err)
		case halfSnap && op.Kind == "run" && len(op.Cmd) == 5 && op.Cmd[0] == "mount":
			_, err := m.Host.Run(ctx, "umount", op.Cmd[4])
			undo("umount "+op.Cmd[4], err)
		case halfBtrfs && op.Kind == "run" && len(op.Cmd) == 4 && op.Cmd[0] == "sgdisk" && op.Cmd[1] == "-n1:0:0":
			disk := op.Cmd[3]
			_, err := m.Host.Run(ctx, "wipefs", "-a", disk+"-part1")
			undo("wipefs -a "+disk+"-part1", err)
			_, err = m.Host.Run(ctx, "wipefs", "-a", disk)
			undo("wipefs -a "+disk, err)
			cleared = true
		case op.Kind == "file":
			// What came up keeps its boot lines (it stays up), except when
			// adding a disk: the pool must not name a disk that isn't in it.
			if up && storageFile(op.Path) && pl.Action != "add-disk" && !halfSnap && !unmount {
				kept = append(kept, op.Path)
				continue
			}
			cur, err := m.Host.ReadFile(op.Path)
			if err != nil || string(cur) != op.after {
				undo("restore "+op.Path, fmt.Errorf("changed since Packrat wrote it; left as it is"))
				continue
			}
			undo("restore "+op.Path, m.Host.WriteFile(op.Path, []byte(op.before)))
			if op.Path == "/etc/fstab" {
				reload = true
			}
		case op.Kind == "config" && op.record != nil:
			if prev != nil {
				undo("put back the earlier record of "+prev.Name+" in pools.toml", m.Store.SavePool(*prev))
			} else {
				undo("forget "+op.record.Name+" in pools.toml", m.Store.RemovePool(op.record.ID))
			}
		case op.Kind == "config" && op.remove != "":
			// Always the last step: nothing after it can fail.
		}
	}
	if reload {
		_, err := m.Host.Run(ctx, "systemctl", "daemon-reload")
		undo("systemctl daemon-reload", err)
	}
	if cleared {
		_, err := m.Host.Run(ctx, "udevadm", "settle")
		undo("udevadm settle", err)
	}
	name := pl.Name
	if pl.Engine == "mdadm" {
		name = "md/" + name // as the array shows once assembled (/dev/md/<name>)
	}
	if unmount || (halfSnap && failed == 0) {
		up = false // unmounted again, files taken back
	}
	erased := slices.ContainsFunc(ops, func(d done) bool {
		return d.op.Kind == "run" && len(d.op.Cmd) > 0 && (d.op.Cmd[0] == "wipefs" || d.op.Cmd[0] == "sgdisk" || strings.HasPrefix(d.op.Cmd[0], "mkfs."))
	})
	switch {
	case cleared && failed == 0:
		res.Summary = "Stopped at the failure. The new Btrfs filesystem was taken off the disks again (they're blank, so the pool builder offers them as they were), and Packrat's records and file changes were undone. Fix the problem and create the pool again."
	case (pl.Action == "add-disk" || pl.Action == "replace-disk" || pl.Action == "remove-disk") && (up || erased):
		res.Summary = "Stopped at the failure. The disk and pool steps above already took effect and stay as they are"
		if len(kept) > 0 {
			res.Summary += "; " + strings.Join(kept, " and ") + " keep their new lines"
		}
		res.Summary += "; Packrat's records were not changed. Check the pool on the Storage page (and those files) before trying again."
	case pl.Action == "create" && (up || erased):
		res.Summary = "Stopped at the failure. The disk steps above already took effect (disks wiped, partitioned, formatted or pooled stay that way); Packrat's records were undone"
		if len(kept) > 0 {
			res.Summary += ", but " + strings.Join(kept, " and ") + " keep" + map[bool]string{true: "s its", false: " their"}[len(kept) == 1] + " new lines, because what came up needs them at boot (remove them by hand if you clear the disks)."
		} else {
			res.Summary += ", and so were the other file changes."
		}
		if up {
			res.Summary += " What came up isn't managed by Packrat: look at the log, then adopt it (Import or adopt), or clear the disks and create the pool again."
		} else {
			res.Summary += " Fix the problem and create the pool again."
		}
	case up:
		res.Summary = fmt.Sprintf("%s is running on this system (the storage steps above took effect), but Packrat doesn't manage it", name)
		if len(kept) > 0 {
			res.Summary += "; " + strings.Join(kept, " and ") + " keep their new lines so it comes up at boot"
		}
		res.Summary += ". To finish, adopt it: Import or adopt › Adopt, or pkr pool adopt " + name + "."
		if len(res.Undone) > 0 {
			res.Summary += " The other steps were undone."
		}
	case failed > 0:
		res.Summary = "Stopped at the failure. Some steps couldn't be undone (marked below): check them by hand."
	case len(res.Undone) > 0:
		res.Summary = "Stopped at the failure. The steps done before it were undone: nothing is left changed."
	case len(ops) > 0:
		res.Summary = "Stopped at the failure. The steps before it left nothing to undo (nothing on the disks was changed)."
	default:
		res.Summary = "Stopped at the first step: nothing was changed."
	}
}

func (m *Manager) run(ctx context.Context, op Op, user string) ([]byte, error) {
	switch op.Kind {
	case "run":
		var out []byte
		var err error
		if op.input != "" {
			out, err = m.Host.RunInput(ctx, []byte(op.input), op.Cmd[0], op.Cmd[1:]...)
		} else {
			out, err = m.Host.Run(ctx, op.Cmd[0], op.Cmd[1:]...)
		}
		var ee *sys.ExitError
		if errors.As(err, &ee) && slices.Contains(op.okExit, ee.Code) {
			return out, nil
		}
		return out, err
	case "file":
		cur, err := m.Host.ReadFile(op.Path)
		if err != nil && !sys.IsNotExist(err) {
			return nil, err
		}
		if string(cur) != op.before {
			return nil, fmt.Errorf("%s changed since the plan was made; nothing written", op.Path)
		}
		for _, d := range op.Diff {
			if b, ok := strings.CutPrefix(d, "  backup: "); ok {
				if err := m.Host.WriteFile(b, cur); err != nil {
					return nil, fmt.Errorf("backup: %w", err)
				}
			}
		}
		return nil, m.Host.WriteFile(op.Path, []byte(op.after))
	case "job":
		return nil, nil // queued by Apply
	case "share":
		return m.runShareDelete(ctx, op.Path)
	case "settings":
		return nil, op.apply()
	case "config":
		if op.remove != "" {
			return nil, m.Store.RemovePool(op.remove)
		}
		r := *op.record
		if !op.keepBy {
			r.By = user
		}
		return nil, m.Store.SavePool(r)
	}
	return nil, fmt.Errorf("unknown op %q", op.Kind)
}

// tail keeps the last n lines of command output.
func tail(s string, n int) string {
	l := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(l) > n {
		l = append([]string{fmt.Sprintf("… (%d lines before)", len(l)-n)}, l[len(l)-n:]...)
	}
	return strings.Join(l, "\n")
}

func opLabel(op Op) string {
	switch op.Kind {
	case "run":
		return "$ " + strings.Join(op.Cmd, " ")
	case "file":
		return "~ " + op.Path
	case "share":
		return "remove share " + op.Path
	}
	return "~ " + op.Path
}

// text renders ops the way the UI's "What Packrat will run" panel and
// pkr --dry-run show them.
func text(ops []Op) string {
	var b strings.Builder
	cmds := false
	for _, op := range ops {
		if op.Kind == "run" {
			cmds = true
		}
	}
	if !cmds {
		b.WriteString("# no commands on the pool\n")
	}
	for _, op := range ops {
		switch op.Kind {
		case "run":
			b.WriteString(strings.Join(op.Cmd, " ") + "\n")
		case "job":
			b.WriteString("# then as a job (it keeps running without this page; see Jobs):\n")
			for _, st := range op.Steps {
				b.WriteString(st.Text() + "\n")
			}
		case "share":
			b.WriteString("# remove the share " + op.Path + "\n")
			for _, d := range op.Diff {
				b.WriteString("  " + d + "\n")
			}
		case "unlock":
			b.WriteString("# then, for each locked encrypted dataset:\nzfs load-key <dataset>    (key file, or the passphrase you enter)\nzfs mount -R <dataset>\n")
		default:
			b.WriteString("~ " + op.Path + "\n")
			for _, d := range op.Diff {
				b.WriteString("  " + d + "\n")
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func nameOf(managed []config.ManagedPool, id string) string {
	for _, mp := range managed {
		if mp.ID == id {
			return mp.Name
		}
	}
	return id
}

// busy names the job using a pool, disk, sync job or plan now ("" = none).
// When the jobs can't be read, what needs it idle is refused (#479).
func (m *Manager) busy(id string) (string, error) {
	if m.Busy == nil {
		return "", nil
	}
	b, err := m.Busy(id)
	if err != nil {
		return "", inputErr("Packrat can't tell whether a job is using this (%v), so nothing was changed. Try again in a moment; if it goes on, restart packratd", err)
	}
	return b, nil
}
