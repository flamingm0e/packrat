package main

import (
	"context"
	"path/filepath"
	"strings"

	"packrat/internal/inventory"
	"packrat/internal/network"
	"packrat/internal/platform"
	"packrat/internal/restic"
	"packrat/internal/sys"
	"packrat/internal/version"
)

// engineLabel is an engine's name for people.
func engineLabel(e string) string {
	if n := map[string]string{"zfs": "ZFS", "btrfs": "Btrfs", "snapraid": "SnapRAID"}[e]; n != "" {
		return n
	}
	return e
}

// describe is the machine for the settings backup (Phase 18): what can't
// be read is named, not left out quietly.
func describe(ctx context.Context, host sys.Runner, plat platform.Info, get func(context.Context) (*inventory.Inventory, error), net *network.Manager) restic.Machine {
	m := restic.Machine{Distribution: plat.PrettyName, Packrat: version.Version, Pools: []restic.MachinePool{}, Network: []restic.MachinePort{}}
	inv, err := get(ctx)
	if err != nil {
		m.Unknown = append(m.Unknown, "pools: "+err.Error())
	} else {
		for _, e := range inv.Unread {
			m.Unknown = append(m.Unknown, engineLabel(e)+" pools couldn't be read")
		}
		ids, err := inventory.ZFSIDs(ctx, host, inv.Pools)
		if err != nil {
			m.Unknown = append(m.Unknown, "the ZFS pools' IDs: "+err.Error())
		}
		for _, p := range inv.Pools {
			x := restic.MachinePool{Name: p.Name, Engine: p.Engine, UUID: p.UUID, Mountpoint: p.Mountpoint, Layout: p.Layout, Disks: []restic.MachineDisk{}}
			if p.Filesystem != nil {
				x.Filesystem, x.FSUUID = p.Filesystem.Type, p.Filesystem.UUID
			}
			if p.Engine == "zfs" && p.Imported {
				x.UUID = ids[p.Name]
			}
			for _, d := range p.Datasets {
				in := strings.TrimSuffix(p.Mountpoint, "/") + "/"
				if strings.HasPrefix(d.Mountpoint, "/") && d.Mountpoint != p.Mountpoint && (p.Mountpoint == "" || !strings.HasPrefix(d.Mountpoint, in)) {
					x.Mounts = append(x.Mounts, d.Mountpoint)
				}
			}
			for _, mb := range p.Members {
				d := restic.MachineDisk{Role: mb.Role}
				for _, k := range inv.Disks {
					if mb.Disk != "" && k.Name == mb.Disk {
						d.ByID, d.Model, d.Serial, d.SizeBytes = k.ByID, k.Model, k.Serial, k.SizeBytes
					}
				}
				if d.ByID == "" {
					d.ByID = filepath.Base(mb.Device) // missing, or a disk without an ID
				}
				x.Disks = append(x.Disks, d)
			}
			m.Pools = append(m.Pools, x)
		}
	}
	if b, err := host.ReadFile("/etc/snapraid.conf"); err == nil {
		m.SnapRAIDConf = string(b)
	} else if !sys.IsNotExist(err) {
		m.Unknown = append(m.Unknown, "/etc/snapraid.conf: "+err.Error())
	}
	ov, err := net.Overview(ctx)
	if err != nil {
		m.Unknown = append(m.Unknown, "network: "+err.Error())
		return m
	}
	for _, i := range ov.Interfaces {
		p := restic.MachinePort{Name: i.Name, Kind: i.Kind, MAC: i.MAC, Mode: i.Mode, Address: i.Address, Gateway: i.Gateway, DNS: i.DNS, Search: i.Search, MTU: i.MTU}
		if i.Bond != nil {
			p.Bond, p.Members = i.Bond.Mode, i.Bond.Members
		}
		if i.VLAN != nil {
			p.Parent, p.VLAN = i.VLAN.Parent, i.VLAN.ID
		}
		m.Network = append(m.Network, p)
	}
	return m
}
