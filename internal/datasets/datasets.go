// Package datasets manages ZFS datasets and volumes inside a pool:
// create (with presets), change properties, rename, destroy, and list
// snapshots. Every change is a plan first, applied only as reviewed
// (design: 02-features.md, Dataset management; design: Datasets.dc.html).
package datasets

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/gone"
	"packrat/internal/sys"
)

// Host is what datasets need from the system.
type Host interface {
	sys.Runner
	sys.InputRunner
	sys.Writer
}

// Manager plans and applies dataset changes.
type Manager struct {
	Host    Host
	Refresh func() // drop cached inventory after a change
	// Shares reads the shares Packrat manages (nil: not checked): a
	// dataset a share uses isn't destroyed under it.
	Shares func() (config.Shares, error)
	// Store holds the backup plans and sync jobs (nil: not updated): a
	// destroy takes the dataset out of them (owner, 2026-12-07).
	Store *config.Store
	// ProcRoot is where /proc is read to find processes with files open
	// in a dataset ("" = "/"; tests: a fixture tree).
	ProcRoot string
	mu       sync.Mutex
}

// Props shown and edited (design: Properties).
var Props = []string{"used", "available", "referenced", "mountpoint", "compression", "recordsize", "atime", "quota", "reservation",
	"volsize", "volblocksize", "logbias", "xattr", "acltype", "encryption", "encryptionroot", "keystatus", "keylocation", "type", "mounted"}

// Prop is one property value and where it comes from.
type Prop struct {
	Value  string `json:"value"`
	Source string `json:"source"` // local, inherited from X, default, -
}

// Dataset is one filesystem or volume.
type Dataset struct {
	Name      string          `json:"name"`
	Type      string          `json:"type"` // filesystem, volume
	Props     map[string]Prop `json:"props"`
	Snapshots int             `json:"snapshots"`
}

// Snapshot is one snapshot of a dataset.
type Snapshot struct {
	Name       string    `json:"name"`
	Created    time.Time `json:"created"`
	Used       int64     `json:"used_bytes"`
	Referenced int64     `json:"referenced_bytes"`
}

// List returns every dataset of a pool, parents before children.
func (m *Manager) List(ctx context.Context, pool string) ([]Dataset, error) {
	if !sys.PoolName(pool) {
		return nil, inputErr("%q is not a pool name", pool)
	}
	out, err := m.Host.Run(ctx, "zfs", "get", "-Hp", "-t", "filesystem,volume", "-r", "-o", "name,property,value,source", strings.Join(Props, ","), pool)
	if err != nil {
		return nil, err
	}
	byName := map[string]*Dataset{}
	var order []string
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, "\t")
		if len(f) < 4 {
			continue
		}
		d, ok := byName[f[0]]
		if !ok {
			d = &Dataset{Name: f[0], Props: map[string]Prop{}}
			byName[f[0]] = d
			order = append(order, f[0])
		}
		d.Props[f[1]] = Prop{Value: f[2], Source: f[3]}
		if f[1] == "type" {
			d.Type = f[2]
		}
	}
	if snaps, err := m.Host.Run(ctx, "zfs", "list", "-H", "-t", "snapshot", "-o", "name", "-r", pool); err == nil {
		for _, l := range strings.Split(string(snaps), "\n") {
			if ds, _, ok := strings.Cut(l, "@"); ok && byName[ds] != nil {
				byName[ds].Snapshots++
			}
		}
	}
	sort.Strings(order)
	res := make([]Dataset, 0, len(order))
	for _, n := range order {
		res = append(res, *byName[n])
	}
	return res, nil
}

// Snapshots lists a dataset's own snapshots, newest first.
func (m *Manager) Snapshots(ctx context.Context, ds string) ([]Snapshot, error) {
	if !sys.DatasetName(ds) {
		return nil, inputErr("%q is not a dataset name", ds)
	}
	out, err := m.Host.Run(ctx, "zfs", "list", "-Hp", "-t", "snapshot", "-d", "1", "-o", "name,creation,used,referenced", ds)
	if err != nil {
		return nil, err
	}
	res := []Snapshot{}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, "\t")
		if len(f) < 4 {
			continue
		}
		c, _ := strconv.ParseInt(f[1], 10, 64)
		u, _ := strconv.ParseInt(f[2], 10, 64)
		r, _ := strconv.ParseInt(f[3], 10, 64)
		res = append(res, Snapshot{Name: f[0], Created: time.Unix(c, 0).UTC(), Used: u, Referenced: r})
	}
	sort.Slice(res, func(i, j int) bool { return res[i].Created.After(res[j].Created) })
	return res, nil
}

// ---- plans ------------------------------------------------------------------

// Presets ("Tuned for", design). Filesystems also get xattr=sa and POSIX
// ACLs, which Samba and NFS shares use.
var Presets = map[string][]string{
	"general": {"compression=lz4", "xattr=sa", "acltype=posixacl"},
	"media":   {"compression=lz4", "recordsize=1M", "atime=off", "xattr=sa", "acltype=posixacl"},
	"db":      {"compression=lz4", "recordsize=16K", "atime=off", "logbias=throughput", "xattr=sa", "acltype=posixacl"},
	"backup":  {"compression=zstd", "recordsize=1M", "atime=off", "xattr=sa", "acltype=posixacl"},
}

// PresetNames are the presets in display order, with their labels.
var PresetNames = [][2]string{{"general", "General files"}, {"media", "Photos & media"}, {"db", "Databases & apps"}, {"backup", "Backups"}}

// Request is a dataset change.
type Request struct {
	Action string `json:"action"` // create, set, rename, destroy
	Name   string `json:"name"`
	// create
	Volume  string `json:"volume,omitempty"` // size: a volume (zvol) instead of a filesystem
	Preset  string `json:"preset,omitempty"`
	Quota   string `json:"quota,omitempty"`
	Encrypt string `json:"encrypt,omitempty"` // "", passphrase, keyfile
	// Passphrase for encrypt=passphrase: sent to zfs on stdin, never stored.
	Passphrase string `json:"passphrase,omitempty"`
	// set: prop → value ("inherit" to drop the local value)
	Props map[string]string `json:"props,omitempty"`
	// rename
	NewName string `json:"new_name,omitempty"`
	// destroy: must equal Name
	Confirm string `json:"confirm,omitempty"`
	// apply: the reviewed plan's revision
	Revision string `json:"revision,omitempty"`
}

// Plan is what a change will do.
type Plan struct {
	Action   string   `json:"action"`
	Name     string   `json:"name"`
	Commands []string `json:"commands"` // as shown to people
	Pkr      string   `json:"pkr"`
	Warnings []string `json:"warnings,omitempty"`
	Notes    []string `json:"notes,omitempty"`
	// Destroy: everything that will be lost.
	Loses *Loss `json:"loses,omitempty"`
	// InUse: destroy and rename: what uses the dataset now. A Packrat
	// share on it blocks a destroy (stop sharing it first); anything with
	// files open makes zfs refuse ("dataset is busy").
	InUse []Holder `json:"in_use"`
	// Blocked says why the plan can't be applied yet ("" = it can).
	Blocked  string `json:"blocked,omitempty"`
	Revision string `json:"revision"`
	ops      []op
	// follow: destroy and rename: what the backup plans and sync jobs
	// lose (gone.Gone) or where they follow it (gone.Move)
	follow follower
}

// Destroy is a planned destroy, for a job that runs it as one of its own
// steps (deleting a stack with its dataset).
type Destroy struct {
	Cmd []string
	// Gone takes the dataset out of the backup plans and sync jobs, once
	// it's destroyed; Follows says what changes in them (none: nothing).
	Gone    gone.Gone
	Follows []string
	// Identity: the datasets and snapshots that go, by name and creation
	// time.
	Identity []string
	// Busy says what has files open in it, besides containers ("": nothing).
	Busy string
}

// Destroy returns the steps of a destroy plan.
func (p *Plan) Destroy() (Destroy, bool) {
	if p.Action != "destroy" || p.Loses == nil || len(p.ops) != 1 {
		return Destroy{}, false
	}
	d := Destroy{Cmd: p.ops[0].cmd, Follows: p.Commands[1:], Identity: slices.Clone(p.Loses.identity)}
	if g, ok := p.follow.(*gone.Gone); ok {
		d.Gone = *g
	}
	d.Busy = describe(slices.DeleteFunc(onlyBusy(p.InUse), func(h Holder) bool { return h.Kind == "container" }))
	return d, true
}

// follower updates the backup plans and sync jobs after a change.
type follower interface {
	Apply(config.Backups, config.Syncs) (config.Backups, config.Syncs, []string, []string)
}

// Loss is what destroying a dataset takes with it.
type Loss struct {
	Used      int64    `json:"used_bytes"`
	Children  []string `json:"children"`
	Snapshots int      `json:"snapshots"`
	Oldest    string   `json:"oldest_snapshot,omitempty"`
	// Bind both destroy reviews to every dataset and snapshot, including
	// replacements made in the same second under the same name.
	identity []string
}

type op struct {
	cmd   []string
	input string // stdin (a passphrase)
	file  string // write this file first (a generated key)
	data  []byte
}

// Result is what Apply did.
type Result struct {
	OK   bool     `json:"ok"`
	Plan Plan     `json:"plan"`
	Log  []string `json:"log"`
	// Error of the failed step, if any.
	Error string `json:"error,omitempty"`
	// InUse: when zfs said the dataset is busy, what uses it now.
	InUse []Holder `json:"in_use,omitempty"`
}

// ErrInput is a problem with the request (HTTP 400); ErrStale means the
// plan changed since it was reviewed (409).
var (
	ErrInput = errors.New("invalid request")
	ErrStale = errors.New("the plan changed since you reviewed it; review the new plan and apply again")
)

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// keyFile picks the path for a new dataset's generated key: named after
// the dataset, with -2, -3… added when that path is taken. A path is taken
// when a file is there (even one no dataset uses: it may be a copy of a
// destroyed or renamed dataset's key) or when any dataset's keylocation
// names it. Names alone can't be trusted: a/b_c and a/b/c map to the same
// name, and a renamed dataset keeps its old key file.
func (m *Manager) keyFile(ctx context.Context, ds string) (string, error) {
	out, err := m.Host.Run(ctx, "zfs", "list", "-H", "-t", "filesystem,volume", "-o", "keylocation")
	if err != nil {
		return "", fmt.Errorf("checking which key files datasets use: %w", err)
	}
	used := map[string]bool{}
	for _, l := range strings.Split(string(out), "\n") {
		if p, ok := strings.CutPrefix(strings.TrimSpace(l), "file://"); ok {
			used[p] = true
		}
	}
	base := sys.KeysDir + "/" + strings.ReplaceAll(ds, "/", "_")
	for i := 1; i <= 1000; i++ {
		p := base + ".key"
		if i > 1 {
			p = base + "-" + strconv.Itoa(i) + ".key"
		}
		if used[p] {
			continue
		}
		if _, err := m.Host.ReadFile(p); err != nil && errors.Is(err, os.ErrNotExist) {
			return p, nil
		}
	}
	return "", fmt.Errorf("no free key file name for %s in %s", ds, sys.KeysDir)
}

// Plan works out a change. Allowed in read-only mode.
func (m *Manager) Plan(ctx context.Context, q Request) (*Plan, error) {
	pl, err := m.plan(ctx, q)
	if err != nil {
		return nil, err
	}
	var identity []string
	if pl.Loses != nil {
		identity = pl.Loses.identity
	}
	h := sha256.New()
	b, _ := json.Marshal(struct {
		A, N string
		C    []string
		L    *Loss
		I    []string
	}{pl.Action, pl.Name, pl.Commands, pl.Loses, identity})
	h.Write(b)
	pl.Revision = hex.EncodeToString(h.Sum(nil))[:16]
	return pl, nil
}

func (m *Manager) plan(ctx context.Context, q Request) (*Plan, error) {
	if !sys.ChildDataset(q.Name) {
		return nil, inputErr("%q: give a dataset inside a pool, like tank/photos", q.Name)
	}
	pl := &Plan{Action: q.Action, Name: q.Name, Commands: []string{}}
	existing, _ := m.exists(ctx, q.Name)
	switch q.Action {
	case "create":
		if existing {
			return nil, inputErr("%s already exists", q.Name)
		}
		parent := q.Name[:strings.LastIndex(q.Name, "/")]
		if ok, _ := m.exists(ctx, parent); !ok {
			return nil, inputErr("%s doesn't exist: create it first", parent)
		}
		cmd := []string{"zfs", "create"}
		pk := "pkr dataset create " + q.Name
		if q.Volume != "" {
			cmd = append(cmd, "-V", q.Volume, "-o", "compression=lz4", "-o", "volblocksize=16K")
			pk += " --volume " + q.Volume
			pl.Notes = append(pl.Notes, "A volume is a block device (/dev/zvol/"+q.Name+") for a VM disk or iSCSI; it can't be shared over SMB or NFS.")
		} else {
			preset := q.Preset
			if preset == "" {
				preset = "general"
			}
			props, ok := Presets[preset]
			if !ok {
				return nil, inputErr("unknown preset %q (general, media, db, backup)", preset)
			}
			for _, p := range props {
				cmd = append(cmd, "-o", p)
			}
			pk += " --preset " + preset
		}
		if q.Quota != "" {
			cmd = append(cmd, "-o", "quota="+q.Quota)
			pk += " --quota " + q.Quota
		}
		o := op{}
		switch q.Encrypt {
		case "":
		case "passphrase":
			if len(q.Passphrase) < 8 && q.Passphrase != "" {
				return nil, inputErr("the passphrase needs at least 8 characters")
			}
			cmd = append(cmd, "-o", "encryption=on", "-o", "keyformat=passphrase", "-o", "keylocation=prompt")
			o.input = q.Passphrase + "\n"
			pk += " --encrypt passphrase"
			pl.Notes = append(pl.Notes, "After every restart the dataset stays locked until you enter the passphrase (Storage page or pkr pool unlock). Packrat never stores it: if it is lost, so is the data.")
		case "keyfile":
			key := make([]byte, 32)
			if _, err := rand.Read(key); err != nil {
				return nil, err
			}
			kf, err := m.keyFile(ctx, q.Name)
			if err != nil {
				return nil, err
			}
			o.file, o.data = kf, key
			cmd = append(cmd, "-o", "encryption=on", "-o", "keyformat=raw", "-o", "keylocation=file://"+kf)
			pk += " --encrypt keyfile"
			pl.Notes = append(pl.Notes, "Packrat generates a key in "+kf+" (root only). Keep a copy somewhere else: without it the data can't be read.")
		default:
			return nil, inputErr("encrypt: passphrase or keyfile")
		}
		cmd = append(cmd, q.Name)
		o.cmd = cmd
		pl.ops = append(pl.ops, o)
		pl.Pkr = pk
	case "set":
		if !existing {
			return nil, inputErr("%s doesn't exist", q.Name)
		}
		if len(q.Props) == 0 {
			return nil, inputErr("nothing to change")
		}
		keys := make([]string, 0, len(q.Props))
		for k := range q.Props {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		set := []string{"zfs", "set"}
		pk := "pkr dataset set " + q.Name
		for _, k := range keys {
			v := q.Props[k]
			if v == "inherit" {
				pl.ops = append(pl.ops, op{cmd: []string{"zfs", "inherit", k, q.Name}})
				pk += " " + k + "=inherit"
				continue
			}
			if !sys.DatasetProp(k+"="+v, false) {
				return nil, inputErr("%s=%s can't be set (check the value)", k, v)
			}
			set = append(set, k+"="+v)
			pk += " " + k + "=" + v
		}
		if len(set) > 2 {
			pl.ops = append([]op{{cmd: append(set, q.Name)}}, pl.ops...)
		}
		if _, ok := q.Props["mountpoint"]; ok {
			pl.Warnings = append(pl.Warnings, "Changing the mount point moves where the files appear: shares and containers using the old path stop finding them.")
		}
		pl.Pkr = pk
	case "rename":
		if !existing {
			return nil, inputErr("%s doesn't exist", q.Name)
		}
		if !sys.ChildDataset(q.NewName) || strings.SplitN(q.NewName, "/", 2)[0] != strings.SplitN(q.Name, "/", 2)[0] {
			return nil, inputErr("the new name must be in the same pool, like %s/new-name", strings.SplitN(q.Name, "/", 2)[0])
		}
		if ok, _ := m.exists(ctx, q.NewName); ok {
			return nil, inputErr("%s already exists", q.NewName)
		}
		if ok, _ := m.exists(ctx, q.NewName[:strings.LastIndex(q.NewName, "/")]); !ok {
			return nil, inputErr("%s doesn't exist: create it first", q.NewName[:strings.LastIndex(q.NewName, "/")])
		}
		pl.ops = append(pl.ops, op{cmd: []string{"zfs", "rename", q.Name, q.NewName}})
		pl.Warnings = append(pl.Warnings, "If its mount point is inherited, it moves with the name: shares and containers using the old path need updating.")
		var err error
		if pl.InUse, err = m.Holders(ctx, q.Name); err != nil {
			pl.Warnings = append(pl.Warnings, "Packrat can't check what uses it: its mount points can't be read ("+err.Error()+").")
		}
		pl.Pkr = "pkr dataset rename " + q.Name + " " + q.NewName
		if m.Store != nil {
			mv, warn := m.move(ctx, q.Name, q.NewName)
			pl.follow = mv
			if warn != "" {
				pl.Warnings = append(pl.Warnings, warn)
			}
		}
	case "destroy":
		if !existing {
			return nil, inputErr("%s doesn't exist", q.Name)
		}
		loss, err := m.loss(ctx, q.Name)
		if err != nil {
			return nil, err
		}
		pl.Loses = loss
		cmd := []string{"zfs", "destroy", q.Name}
		if len(loss.Children) > 0 || loss.Snapshots > 0 {
			cmd = []string{"zfs", "destroy", "-r", q.Name}
		}
		pl.ops = append(pl.ops, op{cmd: cmd})
		pl.Pkr = "pkr dataset destroy " + q.Name
		if len(cmd) == 4 {
			pl.Pkr += " --recursive"
		}
		pl.Warnings = append(pl.Warnings, "This deletes the data for good. Snapshots go with it, so nothing can be restored from them.")
		mounted, configured, err := m.mounts(ctx, q.Name)
		if err != nil {
			return nil, inputErr("cannot verify the mount points of %s: %v", q.Name, err)
		}
		if m.Store != nil {
			pl.follow = &gone.Gone{Datasets: []string{q.Name}, Paths: configured}
		}
		pl.InUse = m.holders(ctx, q.Name, mounted, configured)
		var shares []string
		busy, unread := 0, ""
		for _, h := range pl.InUse {
			switch {
			case h.Kind == "share" && h.Share == "":
				unread = h.Detail
			case h.Kind == "share":
				shares = append(shares, h.Share)
			default:
				busy++
			}
		}
		switch {
		case unread != "":
			pl.Blocked = unread + ": fix that first."
		case len(shares) > 0:
			pl.Blocked = "Packrat shares it as " + strings.Join(shares, ", ") + ": stop sharing it first, or the share would point at a folder that no longer exists."
		}
		if busy > 0 {
			pl.Warnings = append(pl.Warnings, "In use now: "+describe(onlyBusy(pl.InUse))+". ZFS can't unmount a dataset with files open, so the destroy fails until they're closed.")
		}
	default:
		return nil, inputErr("unknown action %q (create, set, rename, destroy)", q.Action)
	}
	if (q.Action == "destroy" || q.Action == "rename") && m.Store != nil {
		// copies held for linked systems (Phase 20)
		c, err := m.Store.Copies()
		if err != nil {
			return nil, err
		}
		// other computers' backups (Phase 24)
		pcs, err := m.Store.Computers()
		if err != nil {
			return nil, err
		}
		if names := pcs.HeldFor(q.Name); len(names) > 0 {
			pl.Blocked = fmt.Sprintf("It holds the backups of %s. To remove them, use Backups › Other computers (pkr computers remove %s).", strings.Join(names, ", "), names[0])
		} else if pcs.On && (pcs.Dataset == q.Name || strings.HasPrefix(pcs.Dataset, q.Name+"/")) {
			pl.Blocked = "The restic server for other computers uses it: turn that off first, under Backups › Other computers (pkr computers off)."
		}
		if names, whole := c.HeldFor(q.Name); len(names) > 0 {
			who := strings.Join(names, ", ")
			switch {
			case whole:
				pl.Blocked = fmt.Sprintf("It holds the copies %s stores here. To remove them, use Backups › Copies from other systems (pkr systems remove-copies %s).", who, names[0])
			case q.Action == "rename":
				pl.Blocked = fmt.Sprintf("It's a copy %s stores here: its next run looks for it under this name.", who)
			default:
				pl.Warnings = append(pl.Warnings, fmt.Sprintf("This is a copy that %s stores here, not data of this NAS. If %s has lost its data, it may be the only one left. The next run of its plan sends everything again.", who, who))
			}
		}
	}
	for _, o := range pl.ops {
		c := strings.Join(o.cmd, " ")
		if o.file != "" {
			pl.Commands = append(pl.Commands, "write a new random key to "+o.file+" (root only)")
		}
		if o.input != "" {
			c += "    (passphrase on stdin)"
		}
		pl.Commands = append(pl.Commands, c)
	}
	if pl.follow != nil {
		if b, y, ok := m.plans(); ok {
			nb, ny, bl, yl := pl.follow.Apply(b, y)
			// the moved plans must not put a repository inside a mirror
			// (#292; the store checks again when saving)
			if p := config.NewLinkProblem(y, b, ny, nb); p != nil {
				return nil, inputErr("after the rename, %s", p.Text)
			}
			for _, x := range []struct {
				f string
				l []string
			}{{"/etc/packrat/backups.toml", bl}, {"/etc/packrat/syncs.toml", yl}} {
				if len(x.l) > 0 {
					pl.Commands = append(pl.Commands, "~ "+x.f)
					for _, l := range x.l {
						pl.Commands = append(pl.Commands, "    "+l)
					}
				}
			}
			if len(bl)+len(yl) > 0 && q.Action == "destroy" {
				pl.Notes = append(pl.Notes, "The backup plans and sync jobs that use it are updated once it's gone, so none points at a dataset that no longer exists.")
			} else if len(bl)+len(yl) > 0 {
				pl.Notes = append(pl.Notes, "The backup plans and sync jobs that use it follow it to its new name once it's renamed.")
			}
		}
	}
	return pl, nil
}

// plans reads the backup plans and sync jobs.
func (m *Manager) plans() (config.Backups, config.Syncs, bool) {
	b, err1 := m.Store.Backups()
	y, err2 := m.Store.Syncs()
	return b, y, err1 == nil && err2 == nil
}

// move works out where a renamed dataset's folders go: a mountpoint that
// is inherited (or the default) follows the new name, one set on the
// dataset itself (or received) stays.
func (m *Manager) move(ctx context.Context, from, to string) (*gone.Move, string) {
	mv := &gone.Move{From: from, To: to, Paths: map[string]string{}}
	out, err := m.Host.Run(ctx, "zfs", "get", "-H", "-r", "-t", "filesystem", "-o", "name,value,source", "mountpoint", from)
	if err != nil {
		return mv, "Couldn't read its mount points, so the backup plans and sync jobs that use its folders aren't updated: check them after the rename."
	}
	parentMnt := ""
	if o, err := m.Host.Run(ctx, "zfs", "get", "-H", "-o", "value", "mountpoint", path.Dir(to)); err == nil {
		parentMnt = strings.TrimSpace(string(o))
	}
	newMnt := map[string]string{}
	lost := false
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(l, "\t")
		if len(f) != 3 || !strings.HasPrefix(f[1], "/") {
			continue
		}
		name, mnt, src := f[0], f[1], f[2]
		if src != "default" && !strings.HasPrefix(src, "inherited") {
			newMnt[name] = mnt // set on the dataset itself: stays
			mv.Paths[mnt] = mnt
			continue
		}
		up := parentMnt
		if name != from {
			up = newMnt[path.Dir(name)]
		}
		if !strings.HasPrefix(up, "/") {
			lost = true
			continue // under a dataset with no folder (none, legacy)
		}
		newMnt[name] = path.Join(up, path.Base(map[bool]string{true: to, false: name}[name == from]))
		mv.Paths[mnt] = newMnt[name]
	}
	if lost {
		return mv, "It will have no folder of its own under " + path.Dir(to) + " (its mountpoint is none or legacy): backup plans and sync jobs that use its folders aren't updated."
	}
	return mv, ""
}

// dropPlans updates the backup plans and sync jobs after a destroy or a
// rename, on each file as it is when it's written (they may have changed
// since the review, #169).
func (m *Manager) dropPlans(g follower, res *Result) {
	if bl, err := gone.UpdateBackups(m.Store, g); err != nil {
		res.Log = append(res.Log, "(updating backups.toml failed: "+err.Error()+"; check the plans that used it)")
	} else if len(bl) > 0 {
		res.Log = append(res.Log, "~ /etc/packrat/backups.toml")
	}
	if yl, err := gone.UpdateSyncs(m.Store, g); err != nil {
		res.Log = append(res.Log, "(updating syncs.toml failed: "+err.Error()+"; check the sync jobs that used it)")
	} else if len(yl) > 0 {
		res.Log = append(res.Log, "~ /etc/packrat/syncs.toml")
	}
}

func (m *Manager) exists(ctx context.Context, ds string) (bool, error) {
	_, err := m.Host.Run(ctx, "zfs", "list", "-H", "-o", "name", ds)
	return err == nil, err
}

// loss lists what destroying ds takes with it.
func (m *Manager) loss(ctx context.Context, ds string) (*Loss, error) {
	out, err := m.Host.Run(ctx, "zfs", "list", "-Hp", "-t", "filesystem,volume,snapshot", "-r", "-o", "name,used,creation,guid", ds)
	if err != nil {
		return nil, err
	}
	l := &Loss{Children: []string{}}
	var oldest int64
	found := false
	for _, line := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 || f[3] == "" || f[3] == "-" {
			return nil, fmt.Errorf("incomplete ZFS inventory for %s", ds)
		}
		found = found || f[0] == ds
		l.identity = append(l.identity, f[0]+"@"+f[2]+":"+f[3])
		switch {
		case f[0] == ds:
			l.Used, _ = strconv.ParseInt(f[1], 10, 64)
		case strings.Contains(f[0], "@"):
			l.Snapshots++
			if c, _ := strconv.ParseInt(f[2], 10, 64); oldest == 0 || c < oldest {
				oldest = c
			}
		default:
			l.Children = append(l.Children, f[0])
		}
	}
	if !found {
		return nil, fmt.Errorf("missing %s in ZFS inventory", ds)
	}
	slices.Sort(l.identity)
	if oldest > 0 {
		l.Oldest = time.Unix(oldest, 0).UTC().Format(time.RFC3339)
	}
	return l, nil
}

// Apply runs the reviewed plan. Managing mode is checked by the caller and
// again by the host.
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
	if q.Action == "create" && q.Encrypt == "passphrase" && len(q.Passphrase) < 8 {
		return nil, inputErr("enter a passphrase of at least 8 characters")
	}
	if q.Action == "destroy" && q.Confirm != q.Name {
		return nil, inputErr("type %s to confirm", q.Name)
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
	for _, o := range pl.ops {
		if o.file != "" {
			if err := m.Host.WriteFile(o.file, o.data); err != nil {
				res.OK, res.Error = false, "writing the key: "+err.Error()
				return res, nil
			}
			res.Log = append(res.Log, "~ "+o.file)
		}
		line := "$ " + strings.Join(o.cmd, " ")
		var err error
		if o.input != "" {
			_, err = m.Host.RunInput(ctx, []byte(o.input), o.cmd[0], o.cmd[1:]...)
		} else {
			_, err = m.Host.Run(ctx, o.cmd[0], o.cmd[1:]...)
		}
		res.Log = append(res.Log, line)
		if err != nil {
			res.OK, res.Error = false, err.Error()
			if strings.Contains(err.Error(), "busy") && (q.Action == "destroy" || q.Action == "rename") {
				// say why: what has files open in it now
				hs, herr := m.Holders(ctx, q.Name)
				if res.InUse = onlyBusy(hs); len(res.InUse) > 0 {
					res.Error += " · in use by " + describe(res.InUse)
				} else if herr != nil {
					res.Error += " · Packrat can't check what uses it: " + herr.Error()
				} else {
					res.Error += " · nothing Packrat can see has files open in it now (a kernel user such as an NFS client, or something that just closed): try again"
				}
			}
			if o.file != "" {
				res.Error += " (the new key file " + o.file + " was left in place, unused; Packrat won't reuse or replace it)"
			}
			break
		}
	}
	if res.OK && pl.follow != nil {
		m.dropPlans(pl.follow, res)
	}
	return res, nil
}

// CreateArgs is the zfs command that creates a filesystem with a preset
// ("" = general), for callers that create a dataset as part of their own
// plan (a new share).
func CreateArgs(name, preset string) ([]string, error) {
	if preset == "" {
		preset = "general"
	}
	props, ok := Presets[preset]
	if !ok {
		return nil, inputErr("unknown preset %q (general, media, db, backup)", preset)
	}
	if !sys.ChildDataset(name) {
		return nil, inputErr("%q: give a dataset inside a pool, like tank/photos", name)
	}
	cmd := []string{"zfs", "create"}
	for _, p := range props {
		cmd = append(cmd, "-o", p)
	}
	return append(cmd, name), nil
}

// onlyBusy leaves out Packrat shares (they don't hold files open).
func onlyBusy(hs []Holder) []Holder {
	var out []Holder
	for _, h := range hs {
		if h.Kind != "share" {
			out = append(out, h)
		}
	}
	return out
}
