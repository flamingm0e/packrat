package storage

// Btrfs (Phase 6, owner 2026-12-06): mounted filesystems are read with
// btrfs-progs (the kernel answers for a mounted filesystem, so disks that
// are part of it are already awake); unmounted ones are known from lsblk
// only (blkid's label, UUID and members), never scanned.

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/sys"
	"packrat/internal/tz"
)

// BtrFS is one mounted Btrfs filesystem.
type BtrFS struct {
	UUID       string `json:"uuid"`
	Label      string `json:"label,omitempty"`
	Mountpoint string `json:"mountpoint"`
	// Mountpoints are all the places it's mounted (its subvolumes at /,
	// /home, … and the top under /mnt), so a system's own filesystem is
	// known whichever mount shows it (#179).
	Mountpoints []string `json:"mountpoints,omitempty"`
	// MountOptions are the options it's mounted with; Degraded: mounted
	// with -o degraded (a device is missing and it was forced).
	MountOptions string `json:"mount_options,omitempty"`
	Degraded     bool   `json:"degraded,omitempty"`
	// TotalDevices is how many devices the filesystem has; Missing: some
	// of them aren't present.
	TotalDevices int         `json:"total_devices"`
	Missing      bool        `json:"missing,omitempty"`
	Devices      []BtrDevice `json:"devices"`
	// Sizes from `btrfs filesystem usage -b`: raw device size and use
	// (all copies), and the estimated free space for new data.
	DeviceSize int64   `json:"device_size"`
	Used       int64   `json:"used"`
	Free       int64   `json:"free"`
	DataRatio  float64 `json:"data_ratio,omitempty"`
	// Profiles: single, dup, raid0, raid1, raid1c3, raid1c4, raid10,
	// raid5, raid6 (lowercase); several when a conversion was left half done.
	Data         []string `json:"data"`
	Metadata     []string `json:"metadata"`
	MetadataSize int64    `json:"metadata_size"`
	MetadataUsed int64    `json:"metadata_used"`
	Scrub        BtrScrub `json:"scrub"`
	Subvolumes   []Subvol `json:"subvolumes,omitempty"`
}

// BtrDevice is one device of a filesystem with its error counters.
type BtrDevice struct {
	ID     int              `json:"id"`
	Path   string           `json:"path"`
	Size   int64            `json:"size"`
	Used   int64            `json:"used"`
	Errors map[string]int64 `json:"errors,omitempty"` // write_io, read_io, flush_io, corruption, generation (only non-zero)
}

// BtrScrub is the last scrub.
type BtrScrub struct {
	Status   string     `json:"status"` // never, running, finished, aborted, interrupted
	Started  *time.Time `json:"started,omitempty"`
	Duration string     `json:"duration,omitempty"`
	// Errors found by the last scrub (read, checksum, verify, super);
	// Uncorrectable: those it couldn't repair from another copy.
	Errors        int64 `json:"errors"`
	Uncorrectable int64 `json:"uncorrectable"`
}

// Subvol is a subvolume (or a snapshot of one).
type Subvol struct {
	ID       int64  `json:"id"`
	Path     string `json:"path"` // relative to the top of the filesystem
	UUID     string `json:"uuid"`
	Parent   string `json:"parent_uuid,omitempty"` // a snapshot's source
	ReadOnly bool   `json:"read_only,omitempty"`
}

// ErrorCount sums a device's error counters.
func (d BtrDevice) ErrorCount() int64 {
	var n int64
	for _, v := range d.Errors {
		n += v
	}
	return n
}

// Profile is the filesystem's data profile when there is one ("raid1"),
// or the profiles joined with "+" during a conversion.
func (f BtrFS) Profile() string { return strings.Join(f.Data, "+") }

// btrfsMount is a Btrfs line of /proc/mounts; all: every target of
// that source.
type btrfsMount struct {
	source, target, opts string
	all                  []string
}

// btrfsMounts picks one mountpoint per filesystem source: the top
// (subvolid=5) when it is mounted, else the first.
func btrfsMounts(data []byte) []btrfsMount {
	var out []btrfsMount
	idx := map[string]int{}
	for _, l := range lines(data) {
		f := strings.Fields(l)
		if len(f) < 4 || f[2] != "btrfs" {
			continue
		}
		m := btrfsMount{source: f[0], target: sys.ShownMount(strings.ReplaceAll(f[1], `\040`, " ")), opts: f[3]}
		top := strings.Contains(","+m.opts+",", ",subvolid=5,")
		if i, ok := idx[m.source]; ok {
			all := append(out[i].all, m.target)
			if top {
				out[i] = m
			}
			out[i].all = all
			continue
		}
		m.all = []string{m.target}
		idx[m.source] = len(out)
		out = append(out, m)
	}
	// The top of a filesystem first: the same filesystem reached through
	// another device path (a subvolume mount) is then the one skipped.
	slices.SortStableFunc(out, func(a, b btrfsMount) int {
		at, bt := strings.Contains(","+a.opts+",", ",subvolid=5,"), strings.Contains(","+b.opts+",", ",subvolid=5,")
		switch {
		case at && !bt:
			return -1
		case bt && !at:
			return 1
		}
		return 0
	})
	return out
}

// DetectBtrfs reads every mounted Btrfs filesystem. A filesystem whose
// details can't be read still appears, with what /proc/mounts says.
func DetectBtrfs(ctx context.Context, r sys.Runner) ([]BtrFS, error) {
	data, err := r.ReadFile("/proc/mounts")
	if err != nil {
		return nil, err
	}
	var out []BtrFS
	seen := map[string]int{}
	for _, m := range btrfsMounts(data) {
		fs := BtrFS{Mountpoint: m.target, Mountpoints: m.all, MountOptions: m.opts, Devices: []BtrDevice{}, Data: []string{}, Metadata: []string{}}
		fs.Degraded = strings.Contains(","+m.opts+",", ",degraded,")
		if b, err := r.Run(ctx, "btrfs", "filesystem", "show", "--raw", m.target); err == nil {
			parseBtrfsShow(b, &fs)
		}
		if i, ok := seen[fs.UUID]; ok && fs.UUID != "" {
			// the same filesystem mounted from another device path: its
			// mounts are that filesystem's too
			out[i].Mountpoints = append(out[i].Mountpoints, m.all...)
			continue
		}
		seen[fs.UUID] = len(out)
		if b, err := r.Run(ctx, "btrfs", "filesystem", "usage", "-b", m.target); err == nil {
			parseBtrfsUsage(b, &fs)
		}
		if b, err := r.Run(ctx, "btrfs", "device", "stats", m.target); err == nil || len(b) > 0 {
			parseBtrfsStats(b, &fs) // exits non-zero with -c only; read whatever it printed
		}
		if b, err := r.Run(ctx, "btrfs", "scrub", "status", "-R", m.target); err == nil {
			fs.Scrub = ParseBtrfsScrub(b)
		} else {
			fs.Scrub = BtrScrub{Status: "never"}
		}
		if b, err := r.Run(ctx, "btrfs", "subvolume", "list", "-p", "-u", "-q", "-R", m.target); err == nil {
			fs.Subvolumes = parseBtrfsSubvolumes(b)
			if ro, err := r.Run(ctx, "btrfs", "subvolume", "list", "-r", m.target); err == nil {
				markReadOnly(fs.Subvolumes, ro)
			}
		}
		out = append(out, fs)
	}
	return out, nil
}

var (
	reBtrShowHead = regexp.MustCompile(`^Label:\s+(?:'(.*)'|none)\s+uuid:\s+(\S+)`)
	reBtrShowTot  = regexp.MustCompile(`^\s*Total devices (\d+)`)
	reBtrShowDev  = regexp.MustCompile(`^\s*devid\s+(\d+)\s+size\s+(\d+)\s+used\s+(\d+)\s+path\s+(\S+)`)
	reBtrProfile  = regexp.MustCompile(`^(Data|Metadata|System),(\S+?):\s+Size:(\d+),\s+Used:(\d+)`)
	reBtrStat     = regexp.MustCompile(`^\[(.+)\]\.(\w+)_errs\s+(\d+)$`)
	reBtrSubvol   = regexp.MustCompile(`^ID (\d+) .*?parent_uuid (\S+)\s+received_uuid \S+\s+uuid (\S+)\s+path (.+)$`)
)

func parseBtrfsShow(b []byte, fs *BtrFS) {
	for _, l := range lines(b) {
		switch {
		case reBtrShowHead.MatchString(l):
			m := reBtrShowHead.FindStringSubmatch(l)
			fs.Label, fs.UUID = m[1], m[2]
		case reBtrShowTot.MatchString(l):
			fs.TotalDevices, _ = strconv.Atoi(reBtrShowTot.FindStringSubmatch(l)[1])
		case reBtrShowDev.MatchString(l):
			m := reBtrShowDev.FindStringSubmatch(l)
			d := BtrDevice{Path: m[4]}
			d.ID, _ = strconv.Atoi(m[1])
			d.Size, _ = strconv.ParseInt(m[2], 10, 64)
			d.Used, _ = strconv.ParseInt(m[3], 10, 64)
			// mounted with a device gone: "path <missing disk> MISSING"
			if strings.HasSuffix(strings.TrimSpace(l), "MISSING") {
				d.Path, fs.Missing = "missing", true
			}
			fs.Devices = append(fs.Devices, d)
		case strings.Contains(l, "Some devices missing"):
			fs.Missing = true
		}
	}
	if fs.TotalDevices > len(fs.Devices) {
		fs.Missing = true
	}
}

func parseBtrfsUsage(b []byte, fs *BtrFS) {
	num := func(v string) int64 {
		n, _ := strconv.ParseInt(strings.Fields(v)[0], 10, 64)
		return n
	}
	for _, l := range lines(b) {
		t := strings.TrimSpace(l)
		if k, v, ok := strings.Cut(t, ":"); ok && strings.TrimSpace(v) != "" && !strings.Contains(k, ",") {
			v = strings.TrimSpace(v)
			switch k {
			case "Device size":
				fs.DeviceSize = num(v)
			case "Used":
				fs.Used = num(v)
			case "Free (estimated)":
				fs.Free = num(v)
			case "Device missing":
				if num(v) > 0 {
					fs.Missing = true
				}
			case "Data ratio":
				fs.DataRatio, _ = strconv.ParseFloat(strings.Fields(v)[0], 64)
			}
			continue
		}
		if m := reBtrProfile.FindStringSubmatch(t); m != nil {
			p := strings.ToLower(m[2])
			switch m[1] {
			case "Data":
				fs.Data = append(fs.Data, p)
			case "Metadata":
				fs.Metadata = append(fs.Metadata, p)
				s, _ := strconv.ParseInt(m[3], 10, 64)
				u, _ := strconv.ParseInt(m[4], 10, 64)
				fs.MetadataSize += s
				fs.MetadataUsed += u
			}
		}
	}
}

func parseBtrfsStats(b []byte, fs *BtrFS) {
	for _, l := range lines(b) {
		m := reBtrStat.FindStringSubmatch(strings.TrimSpace(l))
		if m == nil {
			continue
		}
		n, _ := strconv.ParseInt(m[3], 10, 64)
		if n == 0 {
			continue
		}
		for i := range fs.Devices {
			if fs.Devices[i].Path == m[1] {
				if fs.Devices[i].Errors == nil {
					fs.Devices[i].Errors = map[string]int64{}
				}
				fs.Devices[i].Errors[m[2]] = n
			}
		}
	}
}

// ParseBtrfsScrub reads `btrfs scrub status [-R]`.
func ParseBtrfsScrub(b []byte) BtrScrub {
	s := BtrScrub{Status: "never"}
	for _, l := range lines(b) {
		k, v, ok := strings.Cut(strings.TrimSpace(l), ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch k {
		case "Scrub started":
			if t, err := time.ParseInLocation("Mon Jan _2 15:04:05 2006", v, tz.Local()); err == nil {
				s.Started = &t
			}
		case "Status":
			s.Status = v
		case "Duration":
			s.Duration = v
		case "read_errors", "csum_errors", "verify_errors", "super_errors":
			n, _ := strconv.ParseInt(v, 10, 64)
			s.Errors += n
		case "uncorrectable_errors":
			s.Uncorrectable, _ = strconv.ParseInt(v, 10, 64)
		}
	}
	if s.Started == nil && s.Status != "running" {
		s.Status = "never"
	}
	return s
}

func parseBtrfsSubvolumes(b []byte) []Subvol {
	var out []Subvol
	for _, l := range lines(b) {
		m := reBtrSubvol.FindStringSubmatch(strings.TrimSpace(l))
		if m == nil {
			continue
		}
		v := Subvol{Path: m[4], UUID: m[3]}
		v.ID, _ = strconv.ParseInt(m[1], 10, 64)
		if m[2] != "-" {
			v.Parent = m[2]
		}
		out = append(out, v)
	}
	return out
}

var reBtrSubvolID = regexp.MustCompile(`^ID (\d+) `)

func markReadOnly(vs []Subvol, ro []byte) {
	ids := map[int64]bool{}
	for _, l := range lines(ro) {
		if m := reBtrSubvolID.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			n, _ := strconv.ParseInt(m[1], 10, 64)
			ids[n] = true
		}
	}
	for i := range vs {
		vs[i].ReadOnly = ids[vs[i].ID]
	}
}
