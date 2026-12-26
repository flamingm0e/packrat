package manage

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"packrat/internal/disks"
	"packrat/internal/storage"
	"packrat/internal/sys"
)

// The disk probe looks for SnapRAID arrays on disks that are not mounted:
// after a reinstall, the array's disks are all that is left. Each
// candidate filesystem is mounted read-only with journal replay off (so
// nothing on the disk is written), in a private folder under
// /run/packrat/probe, for as long as it takes to list its top folder and
// read the start of a content file; then it is unmounted. It wakes the
// disks, so it runs only when someone asks (owner decision 2026-12-04:
// allowed in read-only mode too).

// Probe is the result of the last disk probe.
type Probe struct {
	At          time.Time  `json:"at"`
	Filesystems []ProbedFS `json:"filesystems"`
	Skipped     []string   `json:"skipped,omitempty"` // filesystems not looked into, and why
}

// ProbedFS is one unmounted filesystem and what is at its top level.
type ProbedFS struct {
	Disk      string `json:"disk"`      // sdb
	Partition string `json:"partition"` // sdb1
	ByID      string `json:"by_id"`
	FSType    string `json:"fstype"`
	Label     string `json:"label,omitempty"`
	UUID      string `json:"uuid,omitempty"`
	SizeBytes int64  `json:"size_bytes"`
	// Config is a snapraid.conf found at the top level.
	Config string `json:"config,omitempty"`
	// Content is the header of a SnapRAID content file found there.
	Content     *storage.ContentHeader `json:"content,omitempty"`
	ContentFile string                 `json:"content_file,omitempty"`
	ContentTime *time.Time             `json:"content_time,omitempty"`
	ParityFiles []string               `json:"parity_files,omitempty"`
	Error       string                 `json:"error,omitempty"`
}

// Found says what the probe found on this filesystem, for people.
func (f ProbedFS) Found() string {
	var b []string
	if f.Config != "" {
		b = append(b, "snapraid.conf")
	}
	if f.ContentFile != "" {
		b = append(b, f.ContentFile)
	}
	b = append(b, f.ParityFiles...)
	if f.Error != "" {
		b = append(b, "error: "+f.Error)
	}
	if len(b) == 0 {
		return "no SnapRAID files"
	}
	return strings.Join(b, ", ")
}

var partName = regexp.MustCompile(`^[a-z0-9]{1,32}$`)

// ProbeDisks looks into every unmounted XFS or ext4 filesystem that is in
// no pool and not on the system disk. Other filesystem types are listed
// as skipped.
func (m *Manager) ProbeDisks(ctx context.Context) (*Probe, error) {
	m.mu.Lock() // never while an import is running
	defer m.mu.Unlock()
	ctx = context.WithoutCancel(ctx) // every probe mount must be unmounted again
	if m.Refresh != nil {
		m.Refresh() // disks may have been unmounted since the last look
	}
	inv, err := m.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	pr := &Probe{At: m.now().UTC(), Filesystems: []ProbedFS{}}
	for _, d := range inv.Disks {
		if d.System || d.Usage != nil {
			continue
		}
		for _, p := range d.Partitions {
			if len(p.Mountpoints) > 0 || p.FSType == "" {
				continue
			}
			switch p.FSType {
			case "xfs", "ext4":
			case "zfs_member", "linux_raid_member", "swap", "LVM2_member", "crypto_LUKS":
				continue // other engines, or nothing to read
			default:
				pr.Skipped = append(pr.Skipped, fmt.Sprintf("%s (%s): only XFS and ext4 are looked into", p.Name, p.FSType))
				continue
			}
			if p.ByID == "" || !sys.ByIDPath(p.ByID) || !partName.MatchString(p.Name) {
				pr.Skipped = append(pr.Skipped, p.Name+": no stable /dev/disk/by-id name")
				continue
			}
			pr.Filesystems = append(pr.Filesystems, m.probeOne(ctx, d, p))
		}
	}
	m.pmu.Lock()
	m.probe = pr
	m.pmu.Unlock()
	return pr, nil
}

// LastProbe returns the last probe result, or nil.
func (m *Manager) LastProbe() *Probe {
	m.pmu.Lock()
	defer m.pmu.Unlock()
	return m.probe
}

func (m *Manager) probeOne(ctx context.Context, d disks.Disk, p disks.Partition) (f ProbedFS) {
	f = ProbedFS{Disk: d.Name, Partition: p.Name, ByID: p.ByID, FSType: p.FSType, Label: p.Label, UUID: p.UUID, SizeBytes: p.SizeBytes}
	dir := sys.ProbeDir(p.Name)
	if _, err := m.Host.Run(ctx, "mkdir", "-p", dir); err != nil {
		f.Error = err.Error()
		return f
	}
	defer m.Host.Run(context.WithoutCancel(ctx), "rmdir", dir) //nolint:errcheck // best effort; an empty folder in /run
	opts := "ro,norecovery,nouuid"
	if p.FSType == "ext4" {
		opts = "ro,noload"
	}
	if _, err := m.Host.Run(ctx, "mount", "-o", opts, "-t", p.FSType, p.ByID, dir); err != nil {
		f.Error = "could not mount it read-only: " + err.Error()
		return f
	}
	defer func() {
		if _, err := m.Host.Run(context.WithoutCancel(ctx), "umount", dir); err != nil {
			f.Error = strings.TrimSpace(f.Error + " · could not unmount " + dir + ": " + err.Error())
		}
	}()
	names, _ := m.Host.Glob(dir + "/*")
	sort.Strings(names)
	for _, full := range names {
		base := path.Base(full)
		switch {
		case base == "snapraid.conf":
			if b, err := m.Host.ReadHead(full, 1<<20); err == nil {
				f.Config = string(b)
			}
		case strings.HasSuffix(base, ".content") && f.Content == nil:
			b, err := m.Host.ReadHead(full, storage.ContentHeadBytes)
			if err != nil {
				continue
			}
			if h, err := storage.ParseContentHeader(b); err == nil {
				f.Content, f.ContentFile = h, base
				if t, err := m.Host.ModTime(full); err == nil {
					t = t.UTC()
					f.ContentTime = &t
				}
			}
		case strings.HasSuffix(base, ".parity"):
			f.ParityFiles = append(f.ParityFiles, base)
		}
	}
	return f
}
