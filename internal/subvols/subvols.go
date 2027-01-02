// Package subvols manages the subvolumes and snapshots of a Btrfs pool:
// list them with their settings, create (with presets), change
// compression and read-only, snapshot, rename and delete. Every change is
// a plan first, applied only as reviewed (design: Phase 6; design:
// BtrfsSubvolumes.dc.html). Snapshots are read-only and live in
// <pool>/.snapshots/<subvolume>/<name>.
package subvols

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/datasets"
	"packrat/internal/gone"
	"packrat/internal/inventory"
	"packrat/internal/shares"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Manager plans and applies subvolume changes.
type Manager struct {
	Host      sys.Runner
	Store     *config.Store
	Inventory func(ctx context.Context) (*inventory.Inventory, error)
	Refresh   func() // drop cached inventory after a change
	// Holders finds what uses a folder (shares, containers, open files).
	Holders *datasets.Manager
	// Shares moves Packrat shares along when a subvolume is renamed
	// (owner 2026-12-06; nil: they aren't moved).
	Shares *shares.Manager
	Now    func() time.Time
	mu     sync.Mutex
}

// Subvol is one subvolume (not a snapshot).
type Subvol struct {
	Path string `json:"path"` // relative to the pool's mount point: photos/2025
	ID   int64  `json:"id"`
	UUID string `json:"uuid"`
	// Compression is the subvolume's own setting ("" = the mount's).
	Compression string     `json:"compression"`
	NoCOW       bool       `json:"nocow"`
	ReadOnly    bool       `json:"read_only"`
	Snapshots   int        `json:"snapshots"`
	Newest      *time.Time `json:"newest,omitempty"`
}

// Snap is one snapshot: a read-only copy of a subvolume.
type Snap struct {
	Path    string     `json:"path"` // .snapshots/photos/before-cleanup
	Of      string     `json:"of"`   // the subvolume it was taken of ("" = unknown or gone)
	UUID    string     `json:"uuid"`
	Created *time.Time `json:"created,omitempty"`
	// ReadOnly: a read-only snapshot (as Packrat takes them).
	ReadOnly bool `json:"read_only"`
}

// Overview is GET /api/v1/subvolumes?pool=…
type Overview struct {
	Pool string `json:"pool"` // managed pool ID ("" = not managed: changes refused)
	Name string `json:"name"`
	// FSUUID is the filesystem's UUID: a plan is bound to it (#117).
	FSUUID string `json:"fs_uuid"`
	Mount  string `json:"mount"`
	// MountCompression is the compression the mount gives every file.
	MountCompression string   `json:"mount_compression"`
	Layout           string   `json:"layout"`
	UsedBytes        int64    `json:"used_bytes"`
	SizeBytes        int64    `json:"size_bytes"`
	Subvolumes       []Subvol `json:"subvolumes"`
	Snapshots        []Snap   `json:"snapshots"`
	// ReadOnly says why changes aren't possible here ("" = they are).
	ReadOnly string `json:"read_only_reason,omitempty"`
}

// Presets ("Tuned for", design): the commands after btrfs subvolume create.
var Presets = map[string][]string{"general": nil, "media": {"compression", "none"}, "vm": {"nocow"}, "backup": {"compression", "zstd:3"}}

// PresetNames in display order, with their labels.
var PresetNames = [][2]string{{"general", "General files"}, {"media", "Photos & media"}, {"vm", "VM images & databases"}, {"backup", "Backups"}}

// Request is a change.
type Request struct {
	Action string `json:"action"` // create, set, snapshot, rename, delete
	Pool   string `json:"pool"`   // pool ID or name
	Path   string `json:"path"`   // the subvolume (or, to delete one, a snapshot), relative to the mount
	// create
	Preset string `json:"preset,omitempty"`
	// set: nil = unchanged; compression "" = from the mount
	Compression *string `json:"compression,omitempty"`
	ReadOnly    *bool   `json:"read_only,omitempty"`
	// snapshot
	Name string `json:"name,omitempty"`
	// rename
	NewPath string `json:"new_path,omitempty"`
	// delete: its snapshots too; Confirm must be <pool>/<path>
	WithSnapshots bool   `json:"with_snapshots,omitempty"`
	Confirm       string `json:"confirm,omitempty"`
	Revision      string `json:"revision,omitempty"`
}

// Plan is what a change will do.
type Plan struct {
	Action   string   `json:"action"`
	Pool     string   `json:"pool"`
	Path     string   `json:"path"`
	Commands []string `json:"commands"`
	Pkr      string   `json:"pkr"`
	Warnings []string `json:"warnings,omitempty"`
	Notes    []string `json:"notes,omitempty"`
	Deletes  []string `json:"deletes,omitempty"` // delete: every subvolume and snapshot that goes
	// Following: rename: plans and jobs that name it and follow it.
	Following []string `json:"following,omitempty"`
	// Shares: rename: the Packrat shares Packrat points at the new path.
	Shares   []string `json:"shares,omitempty"`
	move     *shares.Request
	InUse    []datasets.Holder `json:"in_use"`
	Blocked  string            `json:"blocked,omitempty"`
	Revision string            `json:"revision"`
	ops      [][]string
	extra    []string // shown after the commands (the shares that follow)
	// gone: delete: what leaves the backup plans and sync jobs
	gone   *gone.Gone
	fs     string   // the filesystem's UUID
	idents []string // path=uuid of every subvolume and snapshot it touches
}

// Result is what Apply did.
type Result struct {
	OK    bool     `json:"ok"`
	Plan  Plan     `json:"plan"`
	Log   []string `json:"log"`
	Error string   `json:"error,omitempty"`
}

// ErrInput is a problem with the request (400); ErrStale: the plan changed (409).
var (
	ErrInput = errors.New("invalid request")
	ErrStale = errors.New("the plan changed since you reviewed it; review the new plan and apply again")
)

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

var (
	segment   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	reOtime   = regexp.MustCompile(`^ID (\d+) .* otime (\S+ \S+) path (.+)$`)
	reSubList = regexp.MustCompile(`^ID (\d+) .*?parent_uuid (\S+)\s+received_uuid \S+\s+uuid (\S+)\s+path (.+)$`)
	reRO      = regexp.MustCompile(`^ID (\d+) .* path (.+)$`)
)

// relPath checks a path inside the pool: segments of letters, digits,
// . _ -, at most 8 deep, never in .snapshots.
func relPath(p string) error {
	if p == "" || strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
		return inputErr("%q: give a path inside the pool, like photos or photos/2025", p)
	}
	parts := strings.Split(p, "/")
	if len(parts) > 8 {
		return inputErr("%q: at most 8 levels deep", p)
	}
	for _, s := range parts {
		if !segment.MatchString(s) {
			return inputErr("%q: each part is letters, digits, . _ and -, starting with a letter or digit", p)
		}
	}
	return nil
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// pool finds a mounted Btrfs pool, and whether Packrat may change it.
func (m *Manager) pool(ctx context.Context, key string) (inventory.Pool, string, string, error) {
	inv, err := m.Inventory(ctx)
	if err != nil {
		return inventory.Pool{}, "", "", err
	}
	var p inventory.Pool
	found := false
	for _, x := range inv.Pools {
		if x.Btrfs() && (x.ID == key || x.Name == key) {
			p, found = x, true
		}
	}
	// The name an array's filesystem had as a pool of its own (Phase 15):
	// snapshot plans may still use it.
	for _, x := range inv.Pools {
		if n := x.FSName(); !found && n != "" && (n == key || inventory.ID("btrfs", n) == key) {
			p, found = x, true
		}
	}
	if !found {
		return p, "", "", inputErr("no Btrfs pool %q", key)
	}
	if !p.Imported || p.Mountpoint == "" {
		return p, "", "", inputErr("%s isn't mounted", p.Name)
	}
	managed := ""
	if m.Store != nil {
		if ms, err := m.Store.Pools(); err == nil {
			for _, mp := range ms {
				if mp.Is(p.ID, p.Engine, p.UUID) {
					managed = mp.ID
				}
			}
		}
	}
	why := ""
	switch {
	case managed == "":
		why = p.Name + " isn't managed by Packrat: adopt it (Storage › Import or adopt) to change its subvolumes."
	case !sys.MountDir(p.Mountpoint):
		why = "Packrat changes Btrfs pools mounted under /mnt, /srv or /media; " + p.Name + " is mounted at " + p.Mountpoint + "."
	}
	return p, managed, why, nil
}

// List reads a pool's subvolumes and snapshots.
func (m *Manager) List(ctx context.Context, key string) (*Overview, error) {
	p, managed, why, err := m.pool(ctx, key)
	if err != nil {
		return nil, err
	}
	mnt := p.Mountpoint
	ov := &Overview{Pool: managed, Name: p.Name, FSUUID: p.FSUUID(), Mount: mnt, Layout: p.Layout, UsedBytes: p.UsedBytes, SizeBytes: p.SizeBytes, ReadOnly: why, Subvolumes: []Subvol{}, Snapshots: []Snap{}}
	if out, err := m.Host.Run(ctx, "findmnt", "-n", "-o", "OPTIONS", mnt); err == nil {
		for _, o := range strings.Split(strings.TrimSpace(string(out)), ",") {
			if v, ok := strings.CutPrefix(o, "compress="); ok {
				ov.MountCompression = v
			}
			if v, ok := strings.CutPrefix(o, "compress-force="); ok {
				ov.MountCompression = v
			}
			if v, ok := strings.CutPrefix(o, "subvol="); ok && v != "/" && ov.ReadOnly == "" {
				ov.ReadOnly = p.Name + " is mounted from the subvolume " + v + ", not the top of the filesystem: Packrat changes subvolumes only when the whole filesystem is mounted."
			}
		}
	}
	out, err := m.Host.Run(ctx, "btrfs", "subvolume", "list", "-p", "-u", "-q", "-R", mnt)
	if err != nil {
		return nil, fmt.Errorf("btrfs subvolume list: %w", err)
	}
	type raw struct {
		id                 int64
		path, uuid, parent string
	}
	var all []raw
	for _, l := range strings.Split(string(out), "\n") {
		if mm := reSubList.FindStringSubmatch(strings.TrimSpace(l)); mm != nil {
			id, _ := strconv.ParseInt(mm[1], 10, 64)
			par := mm[2]
			if par == "-" {
				par = ""
			}
			all = append(all, raw{id, mm[4], mm[3], par})
		}
	}
	ro := map[int64]bool{}
	if out, err := m.Host.Run(ctx, "btrfs", "subvolume", "list", "-r", mnt); err == nil {
		for _, l := range strings.Split(string(out), "\n") {
			if mm := reRO.FindStringSubmatch(strings.TrimSpace(l)); mm != nil {
				id, _ := strconv.ParseInt(mm[1], 10, 64)
				ro[id] = true
			}
		}
	}
	otime := map[int64]time.Time{}
	if out, err := m.Host.Run(ctx, "btrfs", "subvolume", "list", "-s", mnt); err == nil {
		for _, l := range strings.Split(string(out), "\n") {
			if mm := reOtime.FindStringSubmatch(strings.TrimSpace(l)); mm != nil {
				id, _ := strconv.ParseInt(mm[1], 10, 64)
				if t, err := time.ParseInLocation("2006-01-02 15:04:05", mm[2], tz.Local()); err == nil {
					otime[id] = t
				}
			}
		}
	}
	byUUID := map[string]string{}
	for _, r := range all {
		if !isSnap(r.path, r.parent, ro[r.id]) {
			byUUID[r.uuid] = r.path
		}
	}
	idx := map[string]int{}
	for _, r := range all {
		if isSnap(r.path, r.parent, ro[r.id]) {
			continue
		}
		s := Subvol{Path: r.path, ID: r.id, UUID: r.uuid, ReadOnly: ro[r.id]}
		abs := mnt + "/" + r.path
		if out, err := m.Host.Run(ctx, "btrfs", "property", "get", abs, "compression"); err == nil {
			s.Compression = strings.TrimPrefix(strings.TrimSpace(string(out)), "compression=")
		}
		if out, err := m.Host.Run(ctx, "lsattr", "-d", abs); err == nil {
			if f := strings.Fields(string(out)); len(f) > 0 && strings.Contains(f[0], "C") {
				s.NoCOW = true
			}
		}
		idx[r.path] = len(ov.Subvolumes)
		ov.Subvolumes = append(ov.Subvolumes, s)
	}
	for _, r := range all {
		if !isSnap(r.path, r.parent, ro[r.id]) {
			continue
		}
		sn := Snap{Path: r.path, Of: byUUID[r.parent], UUID: r.uuid, ReadOnly: ro[r.id]}
		if t, ok := otime[r.id]; ok {
			sn.Created = &t
		}
		ov.Snapshots = append(ov.Snapshots, sn)
		if i, ok := idx[sn.Of]; ok {
			ov.Subvolumes[i].Snapshots++
			if sn.Created != nil && (ov.Subvolumes[i].Newest == nil || sn.Created.After(*ov.Subvolumes[i].Newest)) {
				ov.Subvolumes[i].Newest = sn.Created
			}
		}
	}
	sort.Slice(ov.Subvolumes, func(i, k int) bool { return ov.Subvolumes[i].Path < ov.Subvolumes[k].Path })
	sort.SliceStable(ov.Snapshots, func(i, k int) bool {
		a, b := ov.Snapshots[i].Created, ov.Snapshots[k].Created
		return a != nil && (b == nil || a.After(*b))
	})
	return ov, nil
}

// All lists every subvolume Packrat may change, as <pool>/<path>, for
// snapshot plans.
func (m *Manager) All(ctx context.Context) []string {
	out := []string{}
	inv, err := m.Inventory(ctx)
	if err != nil {
		return out
	}
	for _, p := range inv.Pools {
		if !p.Btrfs() || !p.Imported || p.Mountpoint == "" {
			continue
		}
		ov, err := m.List(ctx, p.Name)
		if err != nil || ov.ReadOnly != "" {
			continue
		}
		for _, s := range ov.Subvolumes {
			out = append(out, ov.Name+"/"+s.Path)
		}
	}
	return out
}

// At is the Btrfs pool mounted where dir is (the deepest mount point).
func (m *Manager) At(ctx context.Context, dir string) (*Overview, error) {
	inv, err := m.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	name, top := "", ""
	for _, p := range inv.Pools {
		mnt := strings.TrimSuffix(p.Mountpoint, "/")
		if mnt != "" && p.Imported && len(mnt) > len(top) && (dir == mnt || strings.HasPrefix(dir, mnt+"/")) {
			name, top = "", mnt
			if p.Btrfs() {
				name = p.Name
			}
		}
	}
	if name == "" {
		return nil, inputErr("%s isn't on a Btrfs pool of this NAS", dir)
	}
	return m.List(ctx, name)
}

// SnapshotsOf finds the subvolume holding dir (the deepest one) and
// returns its snapshots, each with dir's place inside it ("" when dir
// isn't in a subvolume of a Btrfs pool).
func (m *Manager) SnapshotsOf(ctx context.Context, dir string) []struct {
	ID    string
	Taken time.Time
	Root  string
} {
	var out []struct {
		ID    string
		Taken time.Time
		Root  string
	}
	inv, err := m.Inventory(ctx)
	if err != nil {
		return out
	}
	for _, p := range inv.Pools {
		mnt := strings.TrimSuffix(p.Mountpoint, "/")
		if !p.Btrfs() || mnt == "" || !strings.HasPrefix(dir+"/", mnt+"/") {
			continue
		}
		ov, err := m.List(ctx, p.Name)
		if err != nil {
			return out
		}
		holder := ""
		for _, s := range ov.Subvolumes {
			if strings.HasPrefix(dir+"/", mnt+"/"+s.Path+"/") && len(s.Path) > len(holder) {
				holder = s.Path
			}
		}
		if holder == "" {
			return out
		}
		rel := strings.TrimPrefix(dir, mnt+"/"+holder)
		for _, s := range ov.Snapshots {
			if s.Of == holder && s.Created != nil {
				out = append(out, struct {
					ID    string
					Taken time.Time
					Root  string
				}{path.Base(s.Path), *s.Created, mnt + "/" + s.Path + rel})
			}
		}
		return out
	}
	return out
}

// isSnap: a snapshot is read-only with a source, or anything in .snapshots,
// or a copy a replication plan put here (Phase 24).
func isSnap(p, parent string, ro bool) bool {
	return p == ".snapshots" || strings.HasPrefix(p, ".snapshots/") || (parent != "" && ro) || (ro && sys.ReplSnapshot(path.Base(p)))
}

// Plan works out a change. Allowed in read-only mode.
func (m *Manager) Plan(ctx context.Context, q Request) (*Plan, error) {
	pl, err := m.plan(ctx, q)
	if err != nil {
		return nil, err
	}
	// bound to the filesystem and to what is at each path it touches: a
	// subvolume replaced at the same path needs a new review (#117)
	b, _ := json.Marshal(struct {
		A, P, F string
		C, D, I []string
	}{pl.Action, pl.Path, pl.fs, pl.Commands, pl.Deletes, pl.idents})
	h := sha256.Sum256(b)
	pl.Revision = hex.EncodeToString(h[:])[:16]
	return pl, nil
}

func (m *Manager) plan(ctx context.Context, q Request) (*Plan, error) {
	ov, err := m.List(ctx, q.Pool)
	if err != nil {
		return nil, err
	}
	if ov.ReadOnly != "" {
		return nil, inputErr("%s", ov.ReadOnly)
	}
	mnt := ov.Mount
	pl := &Plan{Action: q.Action, Pool: ov.Name, Path: q.Path, Commands: []string{}, InUse: []datasets.Holder{}, fs: ov.FSUUID}
	find := func(p string) *Subvol {
		for i := range ov.Subvolumes {
			if ov.Subvolumes[i].Path == p {
				return &ov.Subvolumes[i]
			}
		}
		return nil
	}
	exists := func(p string) bool { _, err := m.Host.ModTime(mnt + "/" + p); return err == nil }
	label := ov.Name + "/" + q.Path
	switch q.Action {
	case "create":
		if err := relPath(q.Path); err != nil {
			return nil, err
		}
		if strings.HasPrefix(q.Path, ".") {
			return nil, inputErr("names starting with . are kept for Packrat (.snapshots)")
		}
		if exists(q.Path) {
			return nil, inputErr("%s already exists", label)
		}
		if dir := path.Dir(q.Path); dir != "." && !exists(dir) {
			return nil, inputErr("%s/%s doesn't exist: create it first", ov.Name, dir)
		}
		preset := orStr(q.Preset, "general")
		pr, ok := Presets[preset]
		if !ok {
			return nil, inputErr("unknown preset %q (general, media, vm, backup)", preset)
		}
		abs := mnt + "/" + q.Path
		pl.ops = append(pl.ops, []string{"btrfs", "subvolume", "create", abs})
		switch {
		case len(pr) == 2:
			pl.ops = append(pl.ops, []string{"btrfs", "property", "set", abs, pr[0], pr[1]})
		case len(pr) == 1:
			pl.ops = append(pl.ops, []string{"chattr", "+C", abs})
			pl.Warnings = append(pl.Warnings, "Copy-on-write off also turns off checksums and compression for these files: a scrub can't find or repair damage in them. raid1 still keeps two copies. Snapshots of it work, but copy the changed blocks once.")
		}
		pl.Pkr = "pkr subvolume create " + label
		if preset != "general" {
			pl.Pkr += " --preset " + preset
		}
	case "set":
		s := find(q.Path)
		if s == nil {
			return nil, inputErr("%s isn't a subvolume", label)
		}
		abs := mnt + "/" + q.Path
		var flags []string
		if q.Compression != nil && *q.Compression != s.Compression {
			c := *q.Compression
			if c == "inherit" {
				c = ""
			}
			if !map[string]bool{"": true, "none": true, "zstd:1": true, "zstd:3": true, "lzo": true}[c] {
				return nil, inputErr("compression: none, zstd:1, zstd:3, lzo, or empty for the mount's (%s)", orStr(ov.MountCompression, "none"))
			}
			pl.ops = append(pl.ops, []string{"btrfs", "property", "set", abs, "compression", c})
			pl.Notes = append(pl.Notes, "Compression applies to files written from now on; existing files stay as they are.")
			flags = append(flags, "compression="+orStr(c, "inherit"))
		}
		if q.ReadOnly != nil && *q.ReadOnly != s.ReadOnly {
			pl.ops = append(pl.ops, []string{"btrfs", "property", "set", abs, "ro", strconv.FormatBool(*q.ReadOnly)})
			if *q.ReadOnly {
				pl.Warnings = append(pl.Warnings, "A read-only subvolume refuses every write, from shares and containers too.")
			}
			flags = append(flags, "read-only="+strconv.FormatBool(*q.ReadOnly))
		}
		if len(pl.ops) == 0 {
			return nil, inputErr("nothing to change")
		}
		pl.Pkr = "pkr subvolume set " + label + " " + strings.Join(flags, " ")
	case "snapshot":
		s := find(q.Path)
		if s == nil {
			return nil, inputErr("%s isn't a subvolume", label)
		}
		name := q.Name
		if name == "" {
			name = "manual-" + m.now().Format("2006-01-02-1504")
		}
		if !segment.MatchString(name) {
			return nil, inputErr("snapshot name %q: letters, digits, . _ and -", name)
		}
		dir := ".snapshots/" + q.Path
		if exists(dir + "/" + name) {
			return nil, inputErr("there is already a snapshot %s/%s", dir, name)
		}
		pl.ops = append(pl.ops, []string{"mkdir", "-p", mnt + "/" + dir}, []string{"btrfs", "subvolume", "snapshot", "-r", mnt + "/" + q.Path, mnt + "/" + dir + "/" + name})
		pl.Notes = append(pl.Notes, "A read-only snapshot takes no time and no space at first; it grows as the files change.")
		for _, x := range ov.Subvolumes {
			if strings.HasPrefix(x.Path, q.Path+"/") {
				pl.Notes = append(pl.Notes, "Subvolumes inside "+q.Path+" aren't part of it (Btrfs snapshots stop at subvolumes).")
				break
			}
		}
		pl.Pkr = "pkr subvolume snapshot " + label + " --name " + name
	case "rename":
		s := find(q.Path)
		if s == nil {
			return nil, inputErr("%s isn't a subvolume", label)
		}
		if err := relPath(q.NewPath); err != nil {
			return nil, err
		}
		if q.NewPath == q.Path || strings.HasPrefix(q.NewPath, q.Path+"/") || strings.HasPrefix(q.NewPath, ".") {
			return nil, inputErr("pick another name, not inside %s", q.Path)
		}
		if exists(q.NewPath) {
			return nil, inputErr("%s/%s already exists", ov.Name, q.NewPath)
		}
		if dir := path.Dir(q.NewPath); dir != "." && !exists(dir) {
			return nil, inputErr("%s/%s doesn't exist: create it first", ov.Name, dir)
		}
		pl.ops = append(pl.ops, []string{"mv", "-T", mnt + "/" + q.Path, mnt + "/" + q.NewPath})
		if m.Holders != nil {
			pl.InUse = orEmpty(m.Holders.HoldersAt(ctx, mnt+"/"+q.Path))
		}
		var others []string
		for _, h := range pl.InUse {
			if h.Kind != "share" {
				others = append(others, h.Name)
			}
		}
		if m.Shares != nil {
			mq := shares.Request{Action: "move", Path: mnt + "/" + q.Path, NewPath: mnt + "/" + q.NewPath}
			if sp, err := m.Shares.Plan(ctx, mq); err == nil {
				pl.move = &mq
				pl.Shares = strings.Split(sp.Name, ", ")
				pl.extra = append(pl.extra, "# then the shares follow it:")
				pl.extra = append(pl.extra, sp.Commands...)
				for _, f := range sp.Files {
					pl.extra = append(pl.extra, "~ "+f.Path)
					for _, d := range f.Diff {
						pl.extra = append(pl.extra, "    "+d)
					}
				}
				pl.Notes = append(pl.Notes, sp.Notes...)
			} else if !strings.Contains(err.Error(), "no Packrat share") {
				return nil, err
			}
		}
		if m.Store != nil {
			bk, _ := m.Store.Backups()
			sy, _ := m.Store.Syncs()
			nb, ny, bl, yl := follow(bk, sy, ov.Name, q.Path, q.NewPath, mnt+"/"+q.Path, mnt+"/"+q.NewPath)
			// the moved plans must not put a repository inside a mirror
			// (#292; the store checks again when saving)
			if p := config.NewLinkProblem(sy, bk, ny, nb); p != nil {
				return nil, inputErr("after the rename, %s", p.Text)
			}
			if len(bl)+len(yl) > 0 {
				pl.Following = append(bl, yl...)
				for _, x := range []struct {
					f string
					l []string
				}{{"/etc/packrat/backups.toml", bl}, {"/etc/packrat/syncs.toml", yl}} {
					if len(x.l) > 0 {
						pl.extra = append(pl.extra, "~ "+x.f)
						for _, l := range x.l {
							pl.extra = append(pl.extra, "    "+l)
						}
					}
				}
			}
		}
		if len(others) > 0 {
			pl.Warnings = append(pl.Warnings, "The folder moves to "+mnt+"/"+q.NewPath+": "+strings.Join(others, ", ")+" use the old path and need updating (a container's compose file needs your edit).")
		} else if pl.move == nil {
			pl.Notes = append(pl.Notes, "The folder moves to "+mnt+"/"+q.NewPath+".")
		}
		if exists(".snapshots/"+q.Path) && !exists(".snapshots/"+q.NewPath) {
			if dir := path.Dir(".snapshots/" + q.NewPath); dir != ".snapshots" && !exists(dir) {
				pl.ops = append(pl.ops, []string{"mkdir", "-p", mnt + "/" + dir})
			}
			pl.ops = append(pl.ops, []string{"mv", "-T", mnt + "/.snapshots/" + q.Path, mnt + "/.snapshots/" + q.NewPath})
			pl.Notes = append(pl.Notes, "Its snapshots move along, to .snapshots/"+q.NewPath+", and keep their names.")
		} else if s.Snapshots > 0 {
			pl.Notes = append(pl.Notes, "Its snapshots stay where they are and keep their names.")
		}
		pl.Pkr = "pkr subvolume rename " + label + " " + ov.Name + "/" + q.NewPath
	case "delete":
		snapshot := (strings.HasPrefix(q.Path, ".snapshots/") || sys.ReplSnapshot(path.Base(q.Path))) && slices.ContainsFunc(ov.Snapshots, func(x Snap) bool { return x.Path == q.Path })
		s := find(q.Path)
		if s == nil && !snapshot {
			return nil, inputErr("%s isn't a subvolume or snapshot", label)
		}
		var del []string
		if s != nil {
			// children first, deepest first; then it; then its snapshots
			var kids []string
			for _, x := range ov.Subvolumes {
				if strings.HasPrefix(x.Path, q.Path+"/") {
					kids = append(kids, x.Path)
				}
			}
			for _, x := range ov.Snapshots { // like the copies a replication plan put in it
				if strings.HasPrefix(x.Path, q.Path+"/") {
					kids = append(kids, x.Path)
				}
			}
			sort.Slice(kids, func(i, k int) bool { return strings.Count(kids[i], "/") > strings.Count(kids[k], "/") })
			del = append(kids, q.Path)
			mine := map[string]bool{}
			for _, d := range del {
				mine[d] = true
			}
			var snaps []string
			oldest := ""
			for _, x := range ov.Snapshots {
				if mine[x.Of] && !mine[x.Path] {
					snaps = append(snaps, x.Path)
					if x.Created != nil {
						oldest = x.Created.Format("2 Jan 2006")
					}
				}
			}
			if q.WithSnapshots {
				del = append(del, snaps...)
			} else if len(snaps) > 0 {
				pl.Notes = append(pl.Notes, fmt.Sprintf("%d %s of it stay (the oldest from %s): delete them too to free their space, or keep them to still have a copy.", len(snaps), plural(len(snaps), "snapshot", "snapshots"), orStr(oldest, "an unknown date")))
			}
			if m.Holders != nil {
				pl.InUse = orEmpty(m.Holders.HoldersAt(ctx, mnt+"/"+q.Path))
			}
			var shares []string
			for _, h := range pl.InUse {
				if h.Kind == "share" {
					shares = append(shares, orStr(h.Share, h.Name))
				}
			}
			if len(shares) > 0 {
				pl.Blocked = "Packrat shares it as " + strings.Join(shares, ", ") + ": stop sharing it first, or the share would point at a folder that no longer exists."
			}
			pl.Warnings = append(pl.Warnings, "This deletes the files for good.")
			// the plans and jobs that use it lose it (owner, 2026-12-07)
			if m.Store != nil {
				g := &gone.Gone{Subvolume: ov.Name + "/" + q.Path, Paths: []string{mnt + "/" + q.Path}}
				bk, err1 := m.Store.Backups()
				sy, err2 := m.Store.Syncs()
				if err1 == nil && err2 == nil {
					_, _, bl, yl := g.Apply(bk, sy)
					for _, x := range []struct {
						f string
						l []string
					}{{"/etc/packrat/backups.toml", bl}, {"/etc/packrat/syncs.toml", yl}} {
						if len(x.l) > 0 {
							pl.extra = append(pl.extra, "~ "+x.f)
							for _, l := range x.l {
								pl.extra = append(pl.extra, "    "+l)
							}
						}
					}
					if len(bl)+len(yl) > 0 {
						pl.Notes = append(pl.Notes, "The backup plans and sync jobs that use it are updated once it's gone, so none points at a subvolume that no longer exists.")
					}
				}
				pl.gone = g
			}
		} else {
			del = []string{q.Path}
			if m.Store != nil {
				if bk, err := m.Store.Backups(); err == nil {
					for _, p := range bk.Replication {
						if p.Btrfs() && strings.HasPrefix(q.Path, ".snapshots/") && sys.ReplSnapshotOf(p.Name, path.Base(q.Path)) {
							pl.Blocked = "The replication plan " + p.Name + " made it, and its next run starts from the newest: the plan removes its own."
						}
					}
				}
			}
			pl.Warnings = append(pl.Warnings, "The snapshot is gone for good; the subvolume itself stays.")
		}
		for _, d := range del {
			pl.ops = append(pl.ops, []string{"btrfs", "subvolume", "delete", mnt + "/" + d})
			pl.Deletes = append(pl.Deletes, ov.Name+"/"+d)
		}
		pl.Pkr = "pkr subvolume delete " + label
		if slices.ContainsFunc(pl.Deletes, func(d string) bool { return strings.HasPrefix(d, label+"/") }) {
			pl.Pkr += " --recursive"
		}
		if q.WithSnapshots {
			pl.Pkr += " --with-snapshots"
		}
	default:
		return nil, inputErr("unknown action %q (create, set, snapshot, rename, delete)", q.Action)
	}
	// what is at each path the plan touches, by UUID
	uuidAt := func(p string) string {
		for _, x := range ov.Subvolumes {
			if x.Path == p {
				return x.UUID
			}
		}
		for _, x := range ov.Snapshots {
			if x.Path == p {
				return x.UUID
			}
		}
		return "-"
	}
	touched := []string{q.Path}
	for _, d := range pl.Deletes {
		touched = append(touched, strings.TrimPrefix(d, ov.Name+"/"))
	}
	for _, p := range touched {
		pl.idents = append(pl.idents, p+"="+uuidAt(p))
	}
	for _, o := range pl.ops {
		c := make([]string, len(o))
		for i, a := range o {
			c[i] = a
			if a == "" {
				c[i] = `""`
			}
		}
		pl.Commands = append(pl.Commands, strings.Join(c, " "))
	}
	pl.Commands = append(pl.Commands, pl.extra...)
	return pl, nil
}

// Apply runs the reviewed plan. Managing mode is checked by the caller
// and again by the host.
func (m *Manager) Apply(ctx context.Context, q Request) (*Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	pl, err := m.Plan(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" {
		return nil, inputErr("apply needs the revision of the plan you reviewed")
	}
	if q.Revision != pl.Revision {
		return nil, ErrStale
	}
	if q.Action == "delete" && q.Confirm != pl.Pool+"/"+q.Path {
		return nil, inputErr("type %s/%s to confirm", pl.Pool, q.Path)
	}
	if pl.Blocked != "" {
		return nil, inputErr("%s", pl.Blocked)
	}
	res := &Result{Plan: *pl, OK: true, Log: []string{}}
	defer func() {
		if m.Refresh != nil {
			m.Refresh()
		}
	}()
	for i, o := range pl.ops {
		res.Log = append(res.Log, "$ "+pl.Commands[i])
		if _, err := m.Host.Run(ctx, o[0], o[1:]...); err != nil {
			res.OK, res.Error = false, err.Error()
			if q.Action == "rename" {
				m.putBack(ctx, pl.ops[:i], res) // the moves that ran (#121)
			}
			return res, nil
		}
	}
	var undoCfg func()
	if q.Action == "rename" && len(pl.Following) > 0 && m.Store != nil {
		from, to := pl.ops[0][2], pl.ops[0][3]
		fwd := gone.FollowFunc(func(b config.Backups, y config.Syncs) (config.Backups, config.Syncs, []string, []string) {
			return follow(b, y, pl.Pool, q.Path, q.NewPath, from, to)
		})
		// the undo follows the rename back, on the plans as they are
		// then: never a copy that would drop a plan saved meanwhile (#169)
		back := gone.FollowFunc(func(b config.Backups, y config.Syncs) (config.Backups, config.Syncs, []string, []string) {
			return follow(b, y, pl.Pool, q.NewPath, q.Path, to, from)
		})
		if bl, err := gone.UpdateBackups(m.Store, fwd); err != nil {
			res.OK, res.Error = false, "updating backups.toml: "+err.Error()
		} else if len(bl) > 0 {
			res.Log = append(res.Log, "~ /etc/packrat/backups.toml")
		}
		if res.OK {
			if yl, err := gone.UpdateSyncs(m.Store, fwd); err != nil {
				res.OK, res.Error = false, "updating syncs.toml: "+err.Error()
			} else if len(yl) > 0 {
				res.Log = append(res.Log, "~ /etc/packrat/syncs.toml")
			}
		}
		undoCfg = func() { _, _ = gone.UpdateBackups(m.Store, back); _, _ = gone.UpdateSyncs(m.Store, back) }
	}
	if !res.OK {
		m.putBack(ctx, pl.ops, res)
		if undoCfg != nil {
			undoCfg()
		}
		return res, nil
	}
	if pl.gone != nil {
		// on each file as it is when it's written: the plans and jobs may
		// have changed since the review (#169)
		if bl, err := gone.UpdateBackups(m.Store, pl.gone); err != nil {
			res.Log = append(res.Log, "(updating backups.toml failed: "+err.Error()+"; check the plans that used it)")
		} else if len(bl) > 0 {
			res.Log = append(res.Log, "~ /etc/packrat/backups.toml")
		}
		if yl, err := gone.UpdateSyncs(m.Store, pl.gone); err != nil {
			res.Log = append(res.Log, "(updating syncs.toml failed: "+err.Error()+"; check the sync jobs that used it)")
		} else if len(yl) > 0 {
			res.Log = append(res.Log, "~ /etc/packrat/syncs.toml")
		}
	}
	if pl.move != nil {
		// the files are at the new path now: the shares follow
		err := func() error {
			sp, err := m.Shares.Plan(ctx, *pl.move)
			if err != nil {
				return err
			}
			mq := *pl.move
			mq.Revision = sp.Revision
			r, err := m.Shares.Apply(ctx, mq)
			if err != nil {
				return err
			}
			res.Log = append(res.Log, r.Log...)
			if !r.OK {
				return errors.New(r.Error)
			}
			return nil
		}()
		if err != nil {
			res.OK, res.Error = false, "moving the shares: "+err.Error()
			m.putBack(ctx, pl.ops, res)
			if undoCfg != nil {
				undoCfg()
			}
		}
	}
	return res, nil
}

func orStr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// putBack undoes the moves that ran, last first, when what follows failed.
func (m *Manager) putBack(ctx context.Context, ops [][]string, res *Result) {
	for i := len(ops) - 1; i >= 0; i-- {
		o := ops[i]
		if len(o) != 4 || o[0] != "mv" {
			continue
		}
		back := []string{"mv", "-T", o[3], o[2]}
		res.Log = append(res.Log, "$ "+strings.Join(back, " ")+"   (put back)")
		if _, err := m.Host.Run(ctx, back[0], back[1:]...); err != nil {
			res.Error += "; putting " + o[2] + " back failed too: " + err.Error()
		}
	}
}

// follow points Packrat's own settings that name the subvolume or a
// folder in it at its new place (owner 2026-12-06): snapshot plans
// (<pool>/<path>), restic plans' sources, rsync jobs' folders and rclone
// jobs' pool ends. It returns the changed settings and a line for each.
func follow(b config.Backups, y config.Syncs, pool, from, to, absFrom, absTo string) (config.Backups, config.Syncs, []string, []string) {
	move := func(p string) (string, bool) {
		c := path.Clean(p)
		if c == absFrom || strings.HasPrefix(c, absFrom+"/") {
			return absTo + strings.TrimPrefix(c, absFrom), true
		}
		return p, false
	}
	var bl, yl []string
	b.Snapshots = slices.Clone(b.Snapshots)
	for i, p := range b.Snapshots {
		p.Subvolumes = slices.Clone(p.Subvolumes)
		for k, sv := range p.Subvolumes {
			if sv == pool+"/"+from || strings.HasPrefix(sv, pool+"/"+from+"/") {
				p.Subvolumes[k] = pool + "/" + to + strings.TrimPrefix(sv, pool+"/"+from)
				bl = append(bl, "snapshot plan "+p.Name+": "+sv+" → "+p.Subvolumes[k])
			}
		}
		b.Snapshots[i] = p
	}
	b.Replication = slices.Clone(b.Replication)
	for i, p := range b.Replication {
		p.Subvolumes = slices.Clone(p.Subvolumes)
		for k, sv := range p.Subvolumes {
			if sv == pool+"/"+from || strings.HasPrefix(sv, pool+"/"+from+"/") {
				p.Subvolumes[k] = pool + "/" + to + strings.TrimPrefix(sv, pool+"/"+from)
				bl = append(bl, "replication plan "+p.Name+": "+sv+" → "+p.Subvolumes[k])
			}
		}
		if p.Target.Kind == "local" && p.Target.Path != "" {
			if n, ok := move(p.Target.Path); ok {
				bl = append(bl, "replication plan "+p.Name+": copies in "+p.Target.Path+" → "+n)
				p.Target.Path = n
			}
		}
		b.Replication[i] = p
	}
	b.Restic = slices.Clone(b.Restic)
	for i, p := range b.Restic {
		p.Sources = slices.Clone(p.Sources)
		for k, s := range p.Sources {
			if n, ok := move(s); ok {
				p.Sources[k] = n
				bl = append(bl, p.Repo.Tool()+" plan "+p.Name+": "+s+" → "+n)
			}
		}
		p.Stacks = slices.Clone(p.Stacks)
		for k, s := range p.Stacks {
			for _, l := range []*[]string{&s.Folders, &s.LeftOut} {
				*l = slices.Clone(*l)
				for x, f := range *l {
					if n, ok := move(f); ok {
						(*l)[x] = n
						bl = append(bl, p.Repo.Tool()+" plan "+p.Name+", stack "+s.Name+": "+f+" → "+n)
					}
				}
			}
			p.Stacks[k] = s
		}
		b.Restic[i] = p
	}
	// a folder repository moves once, for every plan that uses it (Phase 13)
	b.Repos = slices.Clone(b.Repos)
	for i, r := range b.Repos {
		if r.Repo.Kind == "local" {
			if n, ok := move(r.Repo.Path); ok {
				bl = append(bl, r.Repo.Tool()+" repository "+r.Name+": "+r.Repo.Path+" → "+n)
				r.Repo.Path = n
			}
		}
		b.Repos[i] = r
	}
	y.Rsync = slices.Clone(y.Rsync)
	for i, j := range y.Rsync {
		if n, ok := move(j.Local); ok {
			yl = append(yl, "sync job "+j.Name+": "+j.Local+" → "+n)
			j.Local = n
			if j.Direction == "pull" {
				j.SourceFS = "" // the next run records it again
			}
		}
		y.Rsync[i] = j
	}
	y.Rclone = slices.Clone(y.Rclone)
	for i, j := range y.Rclone {
		if src := j.Guarded(); src != "" {
			if _, ok := move(src); ok {
				j.SourceFS = "" // the next run records it again
			}
		}
		for _, e := range []*string{&j.From, &j.To} {
			if strings.HasPrefix(*e, "/") {
				if n, ok := move(*e); ok {
					yl = append(yl, "rclone job "+j.Name+": "+*e+" → "+n)
					*e = n
				}
			}
		}
		y.Rclone[i] = j
	}
	return b, y, bl, yl
}
