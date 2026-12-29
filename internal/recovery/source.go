package recovery

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
	"packrat/internal/manage"
	"packrat/internal/restic"
	"packrat/internal/sys"
	"packrat/internal/tools"
)

// ---- A backup on a pool here ------------------------------------------------

// Source is a pool a settings backup can be read from.
type Source struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Engine string `json:"engine"`
	Disks  int    `json:"disks"`
	Found  int    `json:"found"`
	// InUse: mounted already, and read where it is.
	InUse bool `json:"in_use,omitempty"`
	// OtherSystem: the old NAS never let go of it, so reading it needs the
	// person's word that the old NAS is off.
	OtherSystem bool   `json:"other_system,omitempty"`
	Cannot      string `json:"cannot,omitempty"`
}

func source(p inventory.Pool) Source {
	s := Source{ID: p.ID, Name: p.Name, Engine: p.Engine, Disks: len(p.Members), InUse: p.Imported && p.Mountpoint != "", OtherSystem: OtherSystem(p)}
	for _, d := range p.Members {
		if d.Disk != "" {
			s.Found++
		}
	}
	switch {
	case s.InUse:
	case p.Engine != "zfs" && p.Engine != "mdadm" && p.Engine != "btrfs":
		s.Cannot = "import it under Storage first"
	case p.Engine == "zfs" && p.Imported:
		s.Cannot = "it isn't mounted"
	case p.UUID == "":
		s.Cannot = "it has no ID, so it can't be told from another"
	}
	return s
}

// Sources lists the pools here a backup could be on.
func (m *Manager) Sources(ctx context.Context) ([]Source, error) {
	if m.Refresh != nil {
		m.Refresh()
	}
	inv, err := m.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	out := []Source{}
	for _, p := range inv.Pools {
		if p.Name != sys.RecoveryPool {
			out = append(out, source(p))
		}
	}
	return out, nil
}

// Request is where the backup is, as the first step asks.
type Request struct {
	restic.Access
	// Pool is a pool here (Source.ID), with the folder in Repo.Path.
	Pool string `json:"pool,omitempty"`
	// OldOff: the old NAS is off or no longer has these disks.
	OldOff bool `json:"old_off,omitempty"`
}

// reach makes the repository readable while f runs. A pool is mounted
// read-only for just that long: nothing is written to it.
func (m *Manager) reach(ctx context.Context, q Request, f func(a restic.Access) error) (err error) {
	if q.Pool == "" {
		if q.Repo.Kind == "local" {
			return inputErr("pick the pool the backup is on")
		}
		if q.Repo.Kind == "linked" {
			a, err := m.reachLinked(ctx, q.Access)
			if err != nil {
				return err
			}
			return f(a)
		}
		return f(q.Access)
	}
	folder := path.Clean("/" + q.Repo.Path)
	if strings.Contains(folder, "..") || strings.ContainsAny(folder, "\n\x00") {
		return inputErr("that isn't a folder")
	}
	if m.Refresh != nil {
		m.Refresh()
	}
	inv, err := m.Inventory(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(inv.Pools, func(p inventory.Pool) bool { return p.ID == q.Pool })
	if i < 0 {
		return inputErr("that pool isn't here any more")
	}
	p := inv.Pools[i]
	s := source(p)
	if s.Cannot != "" {
		return inputErr("%s: %s", p.Name, s.Cannot)
	}
	bases := []string{p.Mountpoint, ""}
	if !s.InUse {
		if s.OtherSystem && !q.OldOff {
			return inputErr("%s was last used by another system, which never let go of it: make sure the old NAS is off, or no longer has these disks, and say so", p.Name)
		}
		release, err2 := m.mountReadOnly(ctx, inv, p)
		if err2 != nil {
			return fmt.Errorf("mounting %s read-only: %w", p.Name, err2)
		}
		defer func() { err = errors.Join(err, release()) }()
		bases = []string{sys.RecoveryMount, sys.RecoveryMount + "/" + p.Name, sys.RecoveryMount + "/mnt/" + p.Name}
	}
	dir := ""
	parts := strings.Split(strings.Trim(folder, "/"), "/")
	for _, b := range bases {
		// the sheet's path starts with where the pool was mounted
		for k := 0; k <= len(parts) && dir == ""; k++ {
			d := path.Join(append([]string{"/", b}, parts[k:]...)...)
			if d == "/" {
				continue
			}
			if !sys.ResticRepo(d) {
				continue // never a folder of the system
			}
			if _, err := m.Host.ModTime(d + "/config"); err == nil {
				dir = d
			}
		}
	}
	if dir == "" {
		return inputErr("there's no restic repository in %s on %s", folder, p.Name)
	}
	a := q.Access
	a.Repo = config.Repo{Kind: "local", Path: dir}
	return f(a)
}

// mountReadOnly mounts a pool that isn't in use under sys.RecoveryMount and
// returns what takes it away again.
func (m *Manager) mountReadOnly(ctx context.Context, inv *inventory.Inventory, p inventory.Pool) (func() error, error) {
	m.release(ctx) // left by a packratd that stopped halfway
	undo := func() error { return m.release(context.WithoutCancel(ctx)) }
	run := func(cmd ...string) error {
		if _, err := m.Host.Run(ctx, cmd[0], cmd[1:]...); err != nil {
			return errors.Join(err, undo())
		}
		return nil
	}
	if p.Engine == "zfs" {
		return undo, run(sys.RecoveryZFSImport(p.UUID, OtherSystem(p))...)
	}
	fs, uuid := "btrfs", p.UUID
	if p.Engine == "mdadm" {
		if !p.Imported {
			cmd := sys.RecoveryAssemble(p.UUID)
			for _, d := range p.Members {
				by := manage.MemberPath(d.Device, inv)
				if by == "" {
					return nil, fmt.Errorf("%s has no /dev/disk/by-id name", path.Base(d.Device))
				}
				cmd = append(cmd, by)
			}
			if err := run(cmd...); err != nil {
				return nil, err
			}
			// what's on it shows once it runs
			for try := 0; ; try++ {
				if m.Refresh != nil {
					m.Refresh()
				}
				inv, err := m.Inventory(ctx)
				if err != nil {
					return nil, errors.Join(err, undo())
				}
				if i := slices.IndexFunc(inv.Pools, func(q inventory.Pool) bool { return q.Imported && strings.EqualFold(q.UUID, p.UUID) }); i >= 0 {
					if p = inv.Pools[i]; p.Filesystem != nil {
						break
					}
				}
				if try == 5 {
					return nil, errors.Join(errors.New("the array has no filesystem Packrat can see"), undo())
				}
				time.Sleep(time.Second)
			}
		}
		if p.Filesystem == nil {
			return nil, errors.New("the array has no filesystem Packrat can see")
		}
		fs, uuid = p.Filesystem.Type, p.Filesystem.UUID
	}
	cmd, ok := sys.RecoveryMountCmd(fs, uuid)
	if !ok {
		return nil, errors.Join(fmt.Errorf("it holds %s: Packrat reads ext4, XFS and Btrfs", fs), undo())
	}
	if err := run("mkdir", "-p", sys.RecoveryMount); err != nil {
		return nil, err
	}
	return undo, run(cmd...)
}

// release takes away whatever mountReadOnly made. It only ever names
// Packrat's own temporary pool, array and folder.
func (m *Manager) release(ctx context.Context) error {
	var errs []error
	if _, err := m.Host.Run(ctx, "zpool", "list", "-H", "-o", "name", sys.RecoveryPool); err == nil {
		_, err := m.Host.Run(ctx, "zpool", "export", sys.RecoveryPool)
		errs = append(errs, err)
	}
	if b, err := m.Host.ReadFile("/proc/self/mounts"); err == nil && strings.Contains(string(b), " "+sys.RecoveryMount+" ") {
		_, err := m.Host.Run(ctx, "umount", sys.RecoveryMount)
		errs = append(errs, err)
	}
	if _, err := m.Host.ModTime(sys.RecoveryArray); err == nil {
		_, err := m.Host.Run(ctx, "mdadm", "--stop", sys.RecoveryArray)
		errs = append(errs, err)
	}
	if m.Refresh != nil {
		m.Refresh()
	}
	return errors.Join(errs...)
}

// ---- Tools -----------------------------------------------------------------

// Needs is what has to be installed: to read a backup of this kind and see
// the pools here, or for what a review restores.
type Needs struct {
	Missing []Need `json:"missing"`
	// Plan installs them (nil: nothing is missing, or it can't be planned).
	Plan *tools.Plan `json:"plan,omitempty"`
	// Cannot is why Packrat can't install them.
	Cannot string `json:"cannot,omitempty"`
}

// Need is a missing tool.
type Need struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	Why  string `json:"why"`
}

// Needs works in read-only mode: it changes nothing.
func (m *Manager) Needs(ctx context.Context, kind string) (*Needs, error) {
	why := map[string]string{"restic": "to read the backup"}
	if kind == "rclone" {
		why["rclone"] = "to reach the remote the backup is on"
	}
	inv, err := m.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range inv.Disks {
		for _, p := range d.Partitions {
			switch p.FSType {
			case "zfs_member":
				why["zfs"] = "there are ZFS disks here"
			case "linux_raid_member":
				why["mdadm"] = "there are mdadm disks here"
			case "btrfs":
				if !d.System {
					why["btrfs"] = "there are Btrfs disks here"
				}
			}
		}
	}
	return m.missing(ctx, why)
}

// packages is what a review needs installed first, for what it restores.
func (m *Manager) packages(ctx context.Context, b *Backup, r *Review) (*Needs, error) {
	why := map[string]string{}
	borg := map[string]bool{}
	old, err := b.Store.Backups()
	if err != nil {
		return nil, err
	}
	for _, r := range old.Repos {
		borg[r.Name] = r.Repo.Program == "borg"
	}
	for _, g := range r.Groups {
		if g.State == Left {
			continue
		}
		for _, i := range g.Items {
			if i.State != Restored {
				continue
			}
			switch i.Kind {
			case "pool":
				rec, _ := b.record(i.Name)
				for _, k := range map[string][]string{"zfs": {"zfs"}, "mdadm": {"mdadm"}, "btrfs": {"btrfs"}, "snapraid": {"snapraid", "mergerfs"}}[rec.Engine] {
					why[k] = "for the pool " + i.Name
				}
			case "rsync":
				why["rsync"] = "for the sync jobs"
			case "rclone", "bisync":
				why["rclone"] = "for the sync jobs"
			case "repository":
				if borg[i.Name] {
					why["borg"] = "for the backups to " + i.Name
				}
			case "stack":
				why["docker"] = "for the stacks"
			}
		}
	}
	return m.missing(ctx, why)
}

func (m *Manager) missing(ctx context.Context, why map[string]string) (*Needs, error) {
	n := &Needs{Missing: []Need{}}
	if m.Tools == nil {
		return n, nil
	}
	q := tools.Request{}
	for _, t := range m.Tools.List(ctx).Tools {
		if w := why[t.Key]; w != "" && !t.Installed {
			n.Missing = append(n.Missing, Need{Key: t.Key, Name: t.Name, Why: w})
			q.Install = append(q.Install, t.Key)
		}
	}
	if len(q.Install) == 0 {
		return n, nil
	}
	pl, err := m.Tools.Plan(ctx, q)
	if err != nil {
		n.Cannot = trim(err).Error()
		return n, nil
	}
	n.Plan = pl
	return n, nil
}

// Install installs what Needs lists, as planned.
func (m *Manager) Install(ctx context.Context, kind, revision, user string) (*jobs.Job, error) {
	n, err := m.Needs(ctx, kind)
	if err != nil {
		return nil, err
	}
	return m.install(ctx, n, revision, user)
}

func (m *Manager) install(ctx context.Context, n *Needs, revision, user string) (*jobs.Job, error) {
	if len(n.Missing) == 0 {
		return nil, inputErr("nothing is missing")
	}
	if n.Plan == nil {
		return nil, inputErr("%s", n.Cannot)
	}
	if revision != n.Plan.Revision {
		return nil, ErrStale
	}
	q := tools.Request{Revision: revision}
	for _, x := range n.Missing {
		q.Install = append(q.Install, x.Key)
	}
	return m.Tools.Apply(ctx, q, user)
}
