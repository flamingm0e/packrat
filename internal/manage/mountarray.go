package manage

import (
	"context"
	"fmt"
	"path"
	"strings"

	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/sys"
)

// Mounting an mdadm array that already runs (Phase 15). A system assembles
// the arrays it finds at boot without mounting them, so Import, which
// assembles, has nothing to do: adopting one offers to mount it (Q36), and
// "mount" does it for one Packrat already manages. The array is never
// stopped, reassembled or renamed.

// roMount is read-only that writes nothing to the array: no journal or
// log replay. Btrfs replays its tree log on a plain ro mount too (#120).
func roMount(fs string) string {
	if fs == "btrfs" {
		return "ro,rescue=nologreplay"
	}
	return roOpts(fs)
}

// arrayName is the name a running array gets in Packrat (Q39): the record's
// only, the array keeps the one in its superblocks.
func arrayName(p inventory.Pool, inv *inventory.Inventory, managed []config.ManagedPool, as string) (string, error) {
	if as == "" || as == p.Name {
		return p.Name, nil
	}
	if p.Engine != "mdadm" {
		return "", inputErr("only an mdadm array gets a name when it's adopted: %s keeps its own", p.Name)
	}
	if !sys.PoolName(as) {
		return "", inputErr("%q is not a valid pool name", as)
	}
	for _, o := range inv.Pools {
		if o.ID != p.ID && (strings.EqualFold(o.Name, as) || strings.EqualFold(strings.TrimPrefix(o.Name, "md/"), as) || strings.EqualFold(o.Device, as)) {
			return "", inputErr("there is already a pool named %s", as)
		}
	}
	for _, mp := range managed {
		if mp.ID != p.ID && strings.EqualFold(mp.Name, as) {
			return "", inputErr("Packrat already manages a pool named %s", as)
		}
	}
	return as, nil
}

// planMountArray adds to the plan what mounts a running array's filesystem
// at o.Mount: now, and with o.Persist at boot.
func (m *Manager) planMountArray(ctx context.Context, pl *Plan, p inventory.Pool, inv *inventory.Inventory, o Options) error {
	if p.Engine != "mdadm" {
		return inputErr("Packrat only mounts mdadm arrays this way, and %s is %s", p.Name, p.Engine)
	}
	if p.Mountpoint != "" {
		return inputErr("%s is already mounted at %s", p.Name, p.Mountpoint)
	}
	if p.State != "active" || p.Health == "failed" {
		return inputErr("%s isn't running properly (%s), so Packrat won't mount it", p.Name, p.State)
	}
	fs := p.Filesystem
	if !p.NotMounted() {
		what := "no filesystem Packrat can see"
		if fs != nil {
			what = fs.Type
		}
		return inputErr("%s can't be mounted: it holds %s (Packrat mounts ext4, XFS and Btrfs)", p.Name, what)
	}
	if !sys.FSUUID(fs.UUID) {
		return inputErr("%s's filesystem has no UUID; cannot mount it safely", p.Name)
	}
	if n := inv.FilesystemsWith(fs.UUID); n > 1 {
		return inputErr("%d devices have the filesystem UUID %s (a copy, or one Btrfs filesystem over several arrays), so Packrat can't tell which one to mount", n, fs.UUID)
	}
	if fs.Type == "btrfs" {
		if why := m.btrfsMissing(); why != "" {
			return inputErr("%s", why)
		}
	}
	dir := o.Mount
	if !sys.MountDir(dir) {
		return inputErr("mount point %q must be a clean path under /mnt, /srv or /media", dir)
	}
	// The filesystem's own /etc/fstab line is used, never doubled.
	fstab, err := m.Host.ReadFile("/etc/fstab")
	if err != nil && !sys.IsNotExist(err) {
		return err
	}
	own := ""
	for _, l := range strings.Split(string(fstab), "\n") {
		f := strings.Fields(l)
		if len(f) < 2 || !strings.EqualFold(strings.TrimPrefix(strings.TrimPrefix(f[0], "UUID="), "/dev/disk/by-uuid/"), fs.UUID) {
			continue
		}
		if path.Clean(f[1]) != path.Clean(dir) {
			return inputErr("/etc/fstab already mounts %s at %s: mount it there, or remove that line first", p.Name, f[1])
		}
		own = f[0]
	}
	if why := m.mountTakenBut(ctx, dir, own); why != "" {
		return inputErr("can't mount %s at %s: %s", p.Name, dir, why)
	}
	pl.RunsCommands = true
	pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"mkdir", "-p", dir}, Why: "Create the mount point"})
	cmd := []string{"mount"}
	if o.ReadOnly {
		cmd = append(cmd, "-o", roMount(fs.Type))
	}
	pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: append(cmd, "-t", fs.Type, "/dev/disk/by-uuid/"+fs.UUID, dir), Why: "Mount it"})
	switch {
	case own != "":
		pl.Notes = append(pl.Notes, "Already remembered at boot: its /etc/fstab line stays as it is.")
	case o.Persist:
		opts := "defaults,nofail,x-systemd.device-timeout=10s," + sys.BeforeDocker
		if o.ReadOnly {
			opts += "," + roMount(fs.Type)
		}
		line := fmt.Sprintf("UUID=%s %s %s %s 0 0", fs.UUID, dir, fs.Type, opts)
		pl.Ops = append(pl.Ops,
			Op{Kind: "file", Path: "/etc/fstab", before: string(fstab), after: appendLine(string(fstab), line), Diff: []string{"+ " + line},
				Why: "Mount it at boot (nofail: a missing array never blocks booting)"},
			Op{Kind: "run", Cmd: []string{"systemctl", "daemon-reload"}, Why: "Let systemd see the new fstab entry"})
	default:
		pl.Notes = append(pl.Notes, "Mounted only until the next restart.")
	}
	if o.ReadOnly {
		pl.Notes = append(pl.Notes, "Read-only writes nothing to the array, so changes from just before an unclean shutdown may be missing. To write to it later, unmount it, take the read-only options out of its /etc/fstab line if it has one, and mount it again.")
	}
	if p.Health == "degraded" {
		pl.Warnings = append(pl.Warnings, p.Name+" is degraded: it can be mounted, but another failed disk may lose its data. Replace the missing disk soon.")
	}
	pl.Record.Mount = dir
	return nil
}

func mountFlags(o Options) string {
	if o.Mount == "" {
		return ""
	}
	s := " --mount " + o.Mount
	if o.ReadOnly {
		s += " --read-only"
	}
	if o.Persist {
		s += " --persist"
	}
	return s
}
