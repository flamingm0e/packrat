package storage

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"packrat/internal/sys"
)

// SnapRAID is a parsed snapraid.conf plus what can be learned without
// running snapraid (which would read every content file).
type SnapRAID struct {
	ConfigPath string        `json:"config_path"`
	Parity     []ParityLevel `json:"parity"`
	Content    []string      `json:"content"`
	Data       []DataDisk    `json:"data"`
	Excludes   []string      `json:"excludes,omitempty"`
	Includes   []string      `json:"includes,omitempty"`
	BlockSize  int           `json:"blocksize_kib,omitempty"`
	Autosave   int           `json:"autosave_gb,omitempty"`
	// LastSync is approximated by the newest content file's modification
	// time: snapraid rewrites content files at the end of every sync.
	LastSync *time.Time `json:"last_sync,omitempty"`
}

// ParityLevel is one parity level (1 = "parity", 2 = "2-parity", …).
type ParityLevel struct {
	Level int      `json:"level"`
	Files []string `json:"files"` // split parity has several, comma-separated
}

// DataDisk is a "data NAME PATH" line.
type DataDisk struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// SnapRAIDConfigPaths are tried in order.
var SnapRAIDConfigPaths = []string{"/etc/snapraid.conf", "/etc/snapraid/snapraid.conf", "/usr/local/etc/snapraid.conf"}

// DetectSnapRAID reads the first snapraid.conf found. No config → nil.
// It does not touch the array's disks; see SetLastSync.
func DetectSnapRAID(r sys.Runner) (*SnapRAID, error) {
	for _, p := range SnapRAIDConfigPaths {
		data, err := r.ReadFile(p)
		if sys.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		s := ParseSnapRAIDConf(data)
		if len(s.Data) == 0 && len(s.Parity) == 0 {
			continue // empty (a destroyed array's) or only comments: no array
		}
		s.ConfigPath = p
		return s, nil
	}
	return nil, nil
}

// SetLastSync sets LastSync from the newest of the given content files.
// Checking a file's time can read its disk, so callers pass only content
// files on disks that are awake (ideally the system disk).
func (s *SnapRAID) SetLastSync(r sys.Runner, paths []string) {
	for _, c := range paths {
		if t, err := r.ModTime(c); err == nil && (s.LastSync == nil || t.After(*s.LastSync)) {
			t := t
			s.LastSync = &t
		}
	}
}

// cutSpace splits off the first word at any run of spaces or tabs.
func cutSpace(s string) (string, string) {
	i := strings.IndexAny(s, " \t")
	if i < 0 {
		return s, ""
	}
	return s[:i], strings.TrimSpace(s[i:])
}

// ParseSnapRAIDConf parses snapraid.conf.
func ParseSnapRAIDConf(data []byte) *SnapRAID {
	s := &SnapRAID{}
	for _, line := range lines(data) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, rest := cutSpace(line) // SnapRAID splits on any whitespace (#51)
		switch {
		case key == "parity" || strings.HasSuffix(key, "-parity"):
			level := 1
			if key != "parity" {
				if key == "z-parity" {
					level = 3
				} else if n, err := strconv.Atoi(strings.TrimSuffix(key, "-parity")); err == nil {
					level = n
				}
			}
			s.Parity = append(s.Parity, ParityLevel{Level: level, Files: splitComma(rest)})
		case key == "content":
			s.Content = append(s.Content, rest)
		case key == "data" || key == "disk":
			name, p := cutSpace(rest)
			s.Data = append(s.Data, DataDisk{Name: name, Path: p})
		case key == "exclude":
			s.Excludes = append(s.Excludes, rest)
		case key == "include":
			s.Includes = append(s.Includes, rest)
		case key == "blocksize":
			s.BlockSize, _ = strconv.Atoi(rest)
		case key == "autosave":
			s.Autosave, _ = strconv.Atoi(rest)
		}
	}
	return s
}

// ParityDirs returns the directory of each parity file (its mountpoint).
func (s *SnapRAID) ParityDirs() map[int][]string {
	out := map[int][]string{}
	for _, p := range s.Parity {
		for _, f := range p.Files {
			out[p.Level] = append(out[p.Level], path.Dir(f))
		}
	}
	return out
}

func splitComma(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ContentHeader is what a SnapRAID content file says about its array:
// every data disk's name and filesystem UUID, and every parity level's
// UUID. All copies of the content file in one array say the same. It is
// read from the start of the file only (the disk records come first).
type ContentHeader struct {
	Data   []ContentDisk `json:"data"`
	Parity []ContentDisk `json:"parity"`
}

// ContentDisk is one disk in a content file. Name is the data disk's name
// in snapraid.conf ("d1"); Level is set for parity (1 = parity).
type ContentDisk struct {
	Name  string `json:"name,omitempty"`
	Level int    `json:"level,omitempty"`
	UUID  string `json:"uuid"`
}

// ContentHeadBytes is how much of a content file ParseContentHeader needs.
const ContentHeadBytes = 64 << 10

// ParseContentHeader reads the disk records ('M' data, 'P' parity) at the
// start of a SNAPCNT2/3 content file (SnapRAID 11–12). Numbers are 7-bit
// groups, least significant first, the last byte marked with the high bit;
// strings are a length and the bytes.
func ParseContentHeader(b []byte) (*ContentHeader, error) {
	// SNAPCNT3 from SnapRAID 11 ('y' hash size, 'Q' parity with its
	// split files), SNAPCNT4 from 15 (Phase 12: 15.2, which Packrat
	// installs, writes these; only SNAPCNT2 was read before)
	if len(b) < 12 || (string(b[:9]) != "SNAPCNT2\n" && string(b[:9]) != "SNAPCNT3\n" && string(b[:9]) != "SNAPCNT4\n") {
		return nil, fmt.Errorf("not a SnapRAID content file (or an unsupported version)")
	}
	r := &contentReader{b: b, i: 12} // signature + 3 bytes
	h := &ContentHeader{}
	for r.i < len(r.b) {
		tag := r.b[r.i]
		r.i++
		switch tag {
		case 'z', 'x', 'y': // block size; RAID mode (block count from 11); hash size
			r.num()
		case 'c', 'C': // hash kind and 16-byte seed (C: the previous one, mid-rehash)
			r.i += 17
		case 'M':
			name := r.str()
			r.num() // position in the parity
			r.num() // blocks
			r.num() // free blocks
			id := r.str()
			if r.err != nil {
				return nil, r.err
			}
			h.Data = append(h.Data, ContentDisk{Name: name, UUID: id})
		case 'P':
			lvl := int(r.num()) + 1
			r.num()
			r.num()
			id := r.str()
			if r.err != nil {
				return nil, r.err
			}
			h.Parity = append(h.Parity, ContentDisk{Level: lvl, UUID: id})
		case 'Q': // SnapRAID 11+: a parity level and its split files
			lvl := int(r.num()) + 1
			r.num() // blocks
			r.num() // free blocks
			n := int(r.num())
			if n > 64 {
				return nil, fmt.Errorf("content file header is damaged")
			}
			id := ""
			for s := 0; s < n; s++ {
				r.str() // the file's path
				if u := r.str(); id == "" {
					id = u // the first file's disk
				}
				r.num() // its size
			}
			if r.err != nil {
				return nil, r.err
			}
			h.Parity = append(h.Parity, ContentDisk{Level: lvl, UUID: id})
		default:
			// The first file or block record ends the header.
			if len(h.Data) == 0 {
				return nil, fmt.Errorf("content file has no disk records")
			}
			return h, nil
		}
	}
	if len(h.Data) == 0 {
		return nil, fmt.Errorf("content file has no disk records")
	}
	return h, nil
}

type contentReader struct {
	b   []byte
	i   int
	err error
}

func (r *contentReader) num() uint64 {
	var v uint64
	for shift := 0; shift < 64; shift += 7 {
		if r.i >= len(r.b) {
			r.err = fmt.Errorf("content file header is cut short")
			return 0
		}
		c := r.b[r.i]
		r.i++
		v |= uint64(c&0x7f) << shift
		if c&0x80 != 0 {
			return v
		}
	}
	r.err = fmt.Errorf("content file header is damaged")
	return 0
}

func (r *contentReader) str() string {
	n := int(r.num())
	if r.err != nil || n > 1024 || r.i+n > len(r.b) {
		if r.err == nil {
			r.err = fmt.Errorf("content file header is damaged")
		}
		return ""
	}
	s := string(r.b[r.i : r.i+n])
	r.i += n
	return s
}

// Dirs lists every SnapRAID disk's mount point with a label: data disks
// by name, parity disks by level.
func (s *SnapRAID) Dirs() [][2]string {
	var out [][2]string
	for _, d := range s.Data {
		out = append(out, [2]string{"data disk " + d.Name, path.Clean(d.Path)})
	}
	for lvl, ds := range s.ParityDirs() {
		for _, d := range ds {
			out = append(out, [2]string{fmt.Sprintf("parity %d", lvl), path.Clean(d)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0]+out[i][1] < out[j][0]+out[j][1] })
	return out
}

// Mounted is one mounted filesystem: what is mounted where.
type Mounted struct {
	Source string
	UUID   string
}

// Mounts reads the mount table with each filesystem's UUID (findmnt),
// keyed by mount point.
func Mounts(ctx context.Context, r sys.Runner) (map[string]Mounted, error) {
	out, err := r.Run(ctx, "findmnt", "-rn", "-o", "TARGET,SOURCE,UUID")
	if err != nil {
		return nil, err
	}
	return ParseMounts(out), nil
}

// ParseMounts reads `findmnt -rn -o TARGET,SOURCE,UUID` (raw: spaces in
// names are \x20).
func ParseMounts(b []byte) map[string]Mounted {
	m := map[string]Mounted{}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		mt := Mounted{Source: unhex(f[1])}
		if len(f) > 2 {
			mt.UUID = f[2]
		}
		m[sys.ShownMount(path.Clean(unhex(f[0])))] = mt
	}
	return m
}

func unhex(s string) string {
	if !strings.Contains(s, `\x`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) && s[i+1] == 'x' {
			if v, err := strconv.ParseUint(s[i+2:i+4], 16, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
