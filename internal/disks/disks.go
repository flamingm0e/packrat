// Package disks builds the disk inventory from lsblk and smartctl.
package disks

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"packrat/internal/sys"
)

// Disk is one physical (or virtual) disk.
type Disk struct {
	Name       string `json:"name"`  // sda, nvme0n1
	Path       string `json:"path"`  // /dev/sda
	ByID       string `json:"by_id"` // /dev/disk/by-id/wwn-0x… (preferred) or another stable link
	WWN        string `json:"wwn,omitempty"`
	Serial     string `json:"serial,omitempty"`
	Model      string `json:"model,omitempty"`
	Vendor     string `json:"vendor,omitempty"`
	Transport  string `json:"transport,omitempty"` // sata, nvme, sas, usb, virtio, scsi
	Rotational bool   `json:"rotational"`
	SizeBytes  int64  `json:"size_bytes"`
	System     bool   `json:"system"` // holds the running OS (/, /boot, swap)
	// PTType: the partition table (gpt, dos), "" when there is none.
	PTType string `json:"pttype,omitempty"`
	// Holders: devices built on this disk or its partitions (LVM volumes,
	// opened LUKS, md arrays), each with where it's mounted.
	Holders    []string    `json:"holders,omitempty"`
	Partitions []Partition `json:"partitions"`
	// Arrays: the md arrays built on this disk or its partitions, each with
	// the filesystem directly on it (for the inventory).
	Arrays []Partition `json:"-"`
	SMART  *SMART      `json:"smart,omitempty"`
	Usage  *Usage      `json:"usage,omitempty"` // set by the inventory
}

// Partition is a partition (or the whole disk when it has a filesystem).
type Partition struct {
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	ByID        string   `json:"by_id,omitempty"`
	SizeBytes   int64    `json:"size_bytes"`
	FSType      string   `json:"fstype,omitempty"`
	Label       string   `json:"label,omitempty"`
	PartUUID    string   `json:"-"`
	UUID        string   `json:"uuid,omitempty"`
	Mountpoints []string `json:"mountpoints,omitempty"`
	FSSize      int64    `json:"fs_size_bytes,omitempty"`
	FSUsed      int64    `json:"fs_used_bytes,omitempty"`
}

// Usage says which pool a disk belongs to and in what role.
type Usage struct {
	Pool   string `json:"pool"`
	Engine string `json:"engine"`
	Role   string `json:"role"` // data, parity, mirror, raidz2, member, docker, system…
}

// lsblk -J -b -O output (the fields we use).
type lsblkOut struct {
	BlockDevices []lsblkDev `json:"blockdevices"`
}

type lsblkDev struct {
	Name        string     `json:"name"`
	Path        string     `json:"path"`
	Type        string     `json:"type"`
	Size        int64      `json:"size"`
	FSType      *string    `json:"fstype"`
	Label       *string    `json:"label"`
	PartUUID    *string    `json:"partuuid"`
	UUID        *string    `json:"uuid"`
	Mountpoints []*string  `json:"mountpoints"`
	FSSize      *int64     `json:"fssize"`
	FSUsed      *int64     `json:"fsused"`
	WWN         *string    `json:"wwn"`
	Serial      *string    `json:"serial"`
	Model       *string    `json:"model"`
	Vendor      *string    `json:"vendor"`
	Tran        *string    `json:"tran"`
	Rota        bool       `json:"rota"`
	IDLink      *string    `json:"id-link"`
	PTType      *string    `json:"pttype"`
	Children    []lsblkDev `json:"children"`
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func i64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// skip lists kernel devices that are not disks in the NAS sense.
func skip(d lsblkDev) bool {
	if d.Type != "disk" {
		return true
	}
	for _, p := range []string{"zd", "loop", "ram", "zram", "nbd", "sr", "md", "dm-"} {
		if strings.HasPrefix(d.Name, p) {
			return true
		}
	}
	return false
}

// ParseLsblk turns lsblk JSON into disks (without SMART).
func ParseLsblk(data []byte) ([]Disk, error) {
	var out lsblkOut
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("lsblk: %w", err)
	}
	var disks []Disk
	for _, d := range out.BlockDevices {
		if skip(d) {
			continue
		}
		disk := Disk{
			Name: d.Name, Path: d.Path, WWN: str(d.WWN), Serial: str(d.Serial),
			Model: str(d.Model), Vendor: str(d.Vendor), Transport: str(d.Tran),
			Rotational: d.Rota, SizeBytes: d.Size,
		}
		if disk.Path == "" {
			disk.Path = "/dev/" + d.Name
		}
		if disk.Transport == "" && strings.HasPrefix(d.Name, "vd") {
			disk.Transport = "virtio"
		}
		disk.ByID = byID(disk.WWN, str(d.IDLink))
		disk.System = holdsSystem(d)
		disk.PTType = str(d.PTType)
		for _, c := range d.Children {
			if c.Type != "part" {
				disk.Holders = append(disk.Holders, holders(c)...)
				continue
			}
			for _, g := range c.Children {
				disk.Holders = append(disk.Holders, holders(g)...)
			}
		}
		disk.Arrays = arrays(d.Children)
		if str(d.FSType) != "" { // filesystem directly on the disk
			disk.Partitions = append(disk.Partitions, partition(d, disk))
		}
		for _, c := range d.Children {
			if c.Type == "part" {
				disk.Partitions = append(disk.Partitions, partition(c, disk))
			}
		}
		disks = append(disks, disk)
	}
	slices.SortFunc(disks, func(a, b Disk) int { return naturalCmp(a.Name, b.Name) })
	return disks, nil
}

func partition(p lsblkDev, disk Disk) Partition {
	part := Partition{
		Name: p.Name, Path: p.Path, SizeBytes: p.Size, FSType: str(p.FSType),
		Label: str(p.Label), UUID: str(p.UUID), PartUUID: str(p.PartUUID), FSSize: i64(p.FSSize), FSUsed: i64(p.FSUsed),
	}
	if part.Path == "" {
		part.Path = "/dev/" + p.Name
	}
	for _, m := range p.Mountpoints {
		if s := str(m); s != "" {
			part.Mountpoints = append(part.Mountpoints, sys.ShownMount(s))
		}
	}
	// Bind mounts (e.g. Docker plugins) also appear here; the shortest
	// path is the real mountpoint, so list it first.
	slices.SortStableFunc(part.Mountpoints, func(a, b string) int { return len(a) - len(b) })
	switch suffix, ok := strings.CutPrefix(p.Name, disk.Name); {
	case p.Name == disk.Name:
		part.ByID = disk.ByID // a filesystem on the whole disk
	case strings.HasPrefix(disk.ByID, "/dev/disk/by-id/wwn-") && ok:
		part.ByID = disk.ByID + "-part" + strings.TrimPrefix(suffix, "p")
	case str(p.IDLink) != "":
		part.ByID = "/dev/disk/by-id/" + str(p.IDLink) // lsblk's own link (NVMe: nvme-eui.…-part1)
	case ok && disk.ByID != "":
		part.ByID = disk.ByID + "-part" + strings.TrimPrefix(suffix, "p")
	}
	return part
}

// byID prefers the WWN link, which is what fstab and zpool use on the
// reference NAS, then lsblk's own choice. Only a SCSI/ATA WWN (0x…) has a
// wwn- link; NVMe reports an EUI or NGUID (eui.…), whose link is
// nvme-eui.… (lsblk's ID-LINK).
func byID(wwn, idLink string) string {
	switch {
	case strings.HasPrefix(wwn, "0x"):
		return "/dev/disk/by-id/wwn-" + wwn
	case idLink != "":
		return "/dev/disk/by-id/" + idLink
	}
	return ""
}

// holders describes a device stacked on a disk or partition, and
// everything stacked on that in turn.
// arrays finds the md arrays among a disk's children and theirs.
func arrays(children []lsblkDev) []Partition {
	var out []Partition
	for _, c := range children {
		if strings.HasPrefix(c.Name, "md") && c.Type != "part" {
			out = append(out, partition(c, Disk{}))
		} else if c.Type == "part" {
			out = append(out, arrays(c.Children)...)
		}
	}
	return out
}

func holders(d lsblkDev) []string {
	s := d.Name + " (" + d.Type
	for _, m := range d.Mountpoints {
		if mp := str(m); mp != "" {
			s += ", mounted at " + sys.ShownMount(mp)
			break
		}
	}
	out := []string{s + ")"}
	for _, c := range d.Children {
		out = append(out, holders(c)...)
	}
	return out
}

func holdsSystem(d lsblkDev) bool {
	for _, m := range d.Mountpoints {
		switch str(m) {
		case "/", "/boot", "/boot/efi", "[SWAP]", "/usr", "/var", "/sysroot":
			return true
		}
	}
	for _, c := range d.Children {
		if holdsSystem(c) {
			return true
		}
	}
	return false
}

// naturalCmp sorts sda < sdb < sdz < sdaa and nvme0n1 < nvme1n1.
func naturalCmp(a, b string) int {
	if len(a) != len(b) && strings.TrimRight(a, "abcdefghijklmnopqrstuvwxyz") == strings.TrimRight(b, "abcdefghijklmnopqrstuvwxyz") {
		return len(a) - len(b)
	}
	return strings.Compare(a, b)
}

// Collect lists disks and reads SMART for each, without waking disks
// that are spun down.
func Collect(ctx context.Context, r sys.Runner) ([]Disk, error) {
	out, err := r.Run(ctx, "lsblk", "-J", "-b", "-O")
	if err != nil {
		return nil, err
	}
	disks, err := ParseLsblk(out)
	if err != nil {
		return nil, err
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i := range disks {
		wg.Add(1)
		go func(d *Disk) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			d.SMART = ReadSMART(ctx, r, d.Path)
		}(&disks[i])
	}
	wg.Wait()
	return disks, nil
}

// Find returns the disk matching a name, path, by-id link, WWN or serial.
func Find(disks []Disk, key string) (Disk, bool) {
	k := strings.TrimPrefix(key, "/dev/")
	for _, d := range disks {
		if d.Name == k || d.Path == key || d.ByID == key || strings.TrimPrefix(d.ByID, "/dev/disk/by-id/") == k ||
			(d.WWN != "" && d.WWN == key) || (d.Serial != "" && d.Serial == key) {
			return d, true
		}
	}
	return Disk{}, false
}
