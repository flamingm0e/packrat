package manage

// Btrfs imports (Phase 6): a filesystem found on attached disks but not
// mounted is mounted by its UUID (the kernel assembles every device of it;
// udev has registered them), optionally read-only, and remembered at boot
// with an fstab line by UUID.

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"packrat/internal/inventory"
	"packrat/internal/sys"
)

func (m *Manager) planBtrfs(ctx context.Context, p inventory.Pool, o Options) (*Plan, error) {
	if !sys.FSUUID(p.UUID) {
		return nil, inputErr("%s has no filesystem UUID; cannot mount it safely", p.Name)
	}
	if why := m.btrfsMissing(); why != "" {
		return nil, inputErr("%s", why) // #135
	}
	mount := o.Mount
	if mount == "" {
		mount = "/mnt/" + p.Name
	}
	if !sys.MountDir(mount) {
		return nil, inputErr("mount point %q must be a clean path under /mnt, /srv or /media", mount)
	}
	if why := m.mountTakenBut(ctx, mount, "UUID="+p.UUID); why != "" {
		return nil, inputErr("can't mount %s at %s: %s", p.Name, mount, why)
	}
	dev := "/dev/disk/by-uuid/" + p.UUID
	pl := &Plan{Action: "import", Pool: p.ID, Name: p.Name, Engine: "btrfs", RunsCommands: true}
	pl.Ops = append(pl.Ops,
		Op{Kind: "run", Cmd: []string{"modprobe", "btrfs"}, Why: "Load the kernel's Btrfs module (#135: nothing changes if it can't)"},
		// a module loaded after the disks appeared hasn't seen them: a
		// raid1 then mounts only once every device is registered (#135)
		Op{Kind: "run", Cmd: []string{"btrfs", "device", "scan"}, Why: "Let the kernel find every device of the filesystem"},
		Op{Kind: "run", Cmd: []string{"mkdir", "-p", mount}, Why: "Create the mount point"})
	mc := []string{"mount"}
	if o.ReadOnly {
		// ro alone still replays a pending tree log, which writes (#120)
		mc = append(mc, "-o", "ro,rescue=nologreplay")
	}
	why := "Mount it (Btrfs brings in all its devices)"
	if o.ReadOnly {
		why = "Mount it read-only, without replaying its log, so nothing is written (remount it read-write later)"
	}
	pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: append(mc, "-t", "btrfs", dev, mount), Why: why})
	fstabNow, _ := m.Host.ReadFile("/etc/fstab")
	own := slices.ContainsFunc(strings.Split(string(fstabNow), "\n"), func(l string) bool {
		f := strings.Fields(l)
		return len(f) >= 2 && f[0] == "UUID="+p.UUID && path.Clean(f[1]) == path.Clean(mount)
	})
	if own {
		pl.Notes = append(pl.Notes, "Already remembered at boot: its /etc/fstab line stays as it is.")
	} else if o.Persist {
		fstab := fstabNow
		switch {
		case fstabHas(string(fstab), mount):
			pl.Warnings = append(pl.Warnings, "/etc/fstab already has an entry for "+mount+"; it is left as it is.")
		case strings.Contains(string(fstab), "UUID="+p.UUID):
			pl.Warnings = append(pl.Warnings, "/etc/fstab already mounts this filesystem elsewhere; it is left as it is.")
		default:
			opts := "defaults,nofail"
			if o.ReadOnly {
				opts += ",ro,rescue=nologreplay"
			}
			line := fmt.Sprintf("UUID=%s %s btrfs %s 0 0", p.UUID, mount, opts)
			pl.Ops = append(pl.Ops, Op{Kind: "file", Path: "/etc/fstab", before: string(fstab), after: appendLine(string(fstab), line),
				Diff: []string{"+ " + line}, Why: "Mount it at boot (nofail: a missing disk never blocks booting)"})
			pl.Ops = append(pl.Ops, Op{Kind: "run", Cmd: []string{"systemctl", "daemon-reload"}, Why: "Let systemd see the new fstab entry"})
		}
	} else {
		pl.Notes = append(pl.Notes, "Not remembered at boot (Persist adds an /etc/fstab line by UUID).")
	}
	pl.Notes = append(pl.Notes, fmt.Sprintf("Subvolumes and snapshots come across as they are, under %s. If a device is missing, the mount fails and nothing changes: Packrat doesn't mount a Btrfs filesystem degraded.", mount))
	pl.Record = m.record(p.ID, p.Name, "btrfs", "imported", o)
	pl.Record.UUID, pl.Record.Mount = p.UUID, mount
	pl.Pkr = "pkr pool import " + p.Name + " --mount " + mount
	for _, f := range []struct {
		on   bool
		flag string
	}{{o.ReadOnly, " --read-only"}, {o.Persist, " --persist"}} {
		if f.on {
			pl.Pkr += f.flag
		}
	}
	return pl, nil
}
