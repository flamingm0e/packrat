// Package storage detects storage engines read-only: ZFS, mdadm,
// SnapRAID and mergerfs. (Btrfs is detected from lsblk in the inventory.)
package storage

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"packrat/internal/sys"
)

// ZPool is a ZFS pool, imported or available for import.
type ZPool struct {
	Name     string `json:"name"`
	State    string `json:"state"` // ONLINE, DEGRADED, FAULTED, …
	Imported bool   `json:"imported"`
	GUID     string `json:"guid,omitempty"` // zpool import's numeric "id:"
	Size     int64  `json:"size_bytes,omitempty"`
	Alloc    int64  `json:"alloc_bytes,omitempty"`
	Free     int64  `json:"free_bytes,omitempty"`
	Frag     int    `json:"frag_percent,omitempty"`
	Cap      int    `json:"cap_percent,omitempty"`
	Status   string `json:"status,omitempty"` // zpool's "status:" text
	// NotExported: not imported here, and the system that used it last never
	// let go of it. It may still be using it.
	NotExported bool      `json:"-"`
	Scan        string    `json:"scan,omitempty"`
	Errors      string    `json:"errors,omitempty"`
	Vdevs       []VDev    `json:"vdevs"`
	Datasets    []Dataset `json:"datasets,omitempty"`
}

// VDev is a top-level vdev, or a section such as logs, cache or spares.
type VDev struct {
	Name    string       `json:"name"`  // mirror-0, raidz2-0, or a disk for a plain stripe
	Type    string       `json:"type"`  // mirror, raidz1, raidz2, raidz3, draid1, draid2, draid3, disk
	Class   string       `json:"class"` // data, log, cache, spare, special, dedup
	State   string       `json:"state"`
	Devices []VDevMember `json:"devices"`
}

// VDevMember is a leaf device in a vdev.
type VDevMember struct {
	Path  string `json:"path"` // /dev/disk/by-id/…-part1 (with -P) or a name
	State string `json:"state"`
	Read  string `json:"read"`
	Write string `json:"write"`
	Cksum string `json:"cksum"`
	Note  string `json:"note,omitempty"` // e.g. "was /dev/…" or "(resilvering)"
}

// Dataset is a ZFS filesystem or volume.
type Dataset struct {
	Name        string `json:"name"`
	Type        string `json:"type"` // filesystem, volume
	Used        int64  `json:"used_bytes"`
	Avail       int64  `json:"avail_bytes"`
	Refer       int64  `json:"refer_bytes"`
	VolSize     int64  `json:"volsize_bytes,omitempty"`
	Mountpoint  string `json:"mountpoint,omitempty"`
	Compression string `json:"compression,omitempty"`
	// Encryption: the dataset whose key unlocks this one ("" = not
	// encrypted), whether that key is loaded (available / unavailable),
	// passphrase / hex / raw, and where the key comes from (prompt or
	// file:///…).
	EncryptionRoot string `json:"encryption_root,omitempty"`
	KeyStatus      string `json:"key_status,omitempty"`
	KeyFormat      string `json:"key_format,omitempty"`
	KeyLocation    string `json:"key_location,omitempty"`
	Mounted        bool   `json:"mounted"`
}

// Locked reports whether the dataset is an encryption root whose key is
// not loaded.
func (d Dataset) Locked() bool {
	return d.EncryptionRoot == d.Name && d.KeyStatus == "unavailable"
}

// DetectZFS lists imported pools with vdevs and datasets. It reads only
// kernel state, never disk labels. A missing zpool command means no ZFS.
func DetectZFS(ctx context.Context, r sys.Runner) ([]ZPool, error) {
	// Secure Boot rejects the module: every zpool would make the kernel
	// try again and log it (#136). No module, no imported pools.
	if why := sys.ZFSBlockedReason(sys.ZFSSecureBoot(r)); why != "" {
		return nil, errors.New(why)
	}
	list, err := r.Run(ctx, "zpool", "list", "-Hp", "-o", "name,size,alloc,free,frag,cap,health,altroot")
	if sys.IsNotInstalled(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	pools := ParseZpoolList(list)
	if len(pools) > 0 {
		status, err := r.Run(ctx, "zpool", "status", "-P")
		if err != nil {
			return nil, err
		}
		byName := map[string]ZPool{}
		for _, p := range ParseZpoolStatus(status) {
			byName[p.Name] = p
		}
		ds, err := r.Run(ctx, "zfs", "list", "-Hp", "-t", "filesystem,volume", "-o", "name,type,used,avail,refer,mountpoint,volsize,compression,encryptionroot,keystatus,keyformat,keylocation,mounted")
		if err != nil {
			return nil, err
		}
		datasets := ParseZfsList(ds)
		for i := range pools {
			st := byName[pools[i].Name]
			pools[i].Status, pools[i].Scan, pools[i].Errors, pools[i].Vdevs = st.Status, st.Scan, st.Errors, st.Vdevs
			for _, d := range datasets {
				if d.Name == pools[i].Name || strings.HasPrefix(d.Name, pools[i].Name+"/") {
					pools[i].Datasets = append(pools[i].Datasets, d)
				}
			}
		}
	}
	return pools, nil
}

// ScanImportable lists pools on attached disks that are not imported.
// `zpool import` reads the label of every ZFS member disk, so callers run
// it only when lsblk shows ZFS members outside the imported pools.
func ScanImportable(ctx context.Context, r sys.Runner) []ZPool {
	if sys.ZFSSecureBoot(r) != sys.ZFSKeyOK {
		return nil // the module can't load (#136)
	}
	imp, err := r.Run(ctx, "zpool", "import")
	if err != nil && len(imp) == 0 {
		return nil
	}
	var pools []ZPool
	for _, p := range ParseZpoolStatus(imp) {
		p.Imported = false
		lastUse(ctx, r, &p)
		pools = append(pools, p)
	}
	return pools
}

// lastUse asks the pool's own label who used it last. zpool import has one
// status for each pool, so a pool with features to upgrade doesn't say that
// another system never exported it (Phase 18 part 2).
func lastUse(ctx context.Context, r sys.Runner, p *ZPool) {
	st := strings.ToLower(p.Status)
	if strings.Contains(st, "another system") || strings.Contains(st, "last accessed by") {
		p.NotExported = true
		return
	}
	i := slices.IndexFunc(p.Vdevs, func(v VDev) bool { return v.Class == "data" && len(v.Devices) > 0 })
	if i < 0 {
		return
	}
	dev := p.Vdevs[i].Devices[0].Path
	out, err := r.Run(ctx, "zdb", "-l", dev)
	if err != nil && len(out) == 0 {
		return // no label to read: the import says why
	}
	label := map[string]string{}
	for _, l := range lines(out) {
		// the pool's own fields: the vdevs' are deeper
		if k, v, ok := strings.Cut(strings.TrimPrefix(l, "    "), ": "); ok && strings.HasPrefix(l, "    ") && !strings.HasPrefix(k, " ") && label[k] == "" {
			label[k] = strings.Trim(v, "'")
		}
	}
	if label["state"] != "0" { // POOL_STATE_ACTIVE
		return
	}
	p.NotExported = true
	own := "0"
	if b, err := r.ReadFile("/etc/hostid"); err == nil && len(b) == 4 {
		own = strconv.FormatUint(uint64(binary.LittleEndian.Uint32(b)), 10)
	}
	// ZFS refuses such a pool unless it was this system's
	if id := cmp.Or(label["hostid"], "0"); id != own {
		p.Status = strings.TrimSpace("The pool was last accessed by another system (" + label["hostname"] + ") and not exported. " + p.Status)
	}
}

// ParseZpoolList parses `zpool list -Hp -o name,size,alloc,free,frag,cap,health,altroot`.
func ParseZpoolList(data []byte) []ZPool {
	var pools []ZPool
	for _, line := range lines(data) {
		f := strings.Split(line, "\t")
		if len(f) < 7 {
			continue
		}
		pools = append(pools, ZPool{Name: f[0], Size: atoi64(f[1]), Alloc: atoi64(f[2]), Free: atoi64(f[3]),
			Frag: int(atoi64(f[4])), Cap: int(atoi64(f[5])), State: f[6], Imported: true})
	}
	return pools
}

// ParseZfsList parses `zfs list -Hp -o name,type,used,avail,refer,mountpoint,volsize,compression,encryptionroot,keystatus,keyformat,keylocation,mounted`.
func ParseZfsList(data []byte) []Dataset {
	var out []Dataset
	for _, line := range lines(data) {
		f := strings.Split(line, "\t")
		if len(f) < 8 {
			continue
		}
		d := Dataset{Name: f[0], Type: f[1], Used: atoi64(f[2]), Avail: atoi64(f[3]), Refer: atoi64(f[4]),
			VolSize: atoi64(f[6]), Compression: f[7]}
		if f[5] != "-" && f[5] != "none" {
			d.Mountpoint = f[5]
		}
		if len(f) >= 13 {
			if f[8] != "-" {
				d.EncryptionRoot, d.KeyStatus, d.KeyFormat, d.KeyLocation = f[8], f[9], f[10], f[11]
			}
			d.Mounted = f[12] == "yes"
		}
		out = append(out, d)
	}
	return out
}

// ParseZpoolStatus parses `zpool status [-P]` and `zpool import` text.
func ParseZpoolStatus(data []byte) []ZPool {
	var pools []ZPool
	var cur *ZPool
	var key string // current multi-line field
	inConfig := false
	var vdev *VDev
	class := "data"
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		raw := sc.Text()
		trim := strings.TrimSpace(raw)
		if k, v, ok := fieldLine(raw); ok {
			key = k
			switch k {
			case "pool":
				pools = append(pools, ZPool{Name: v, Imported: true})
				cur = &pools[len(pools)-1]
				inConfig, vdev, class = false, nil, "data"
			case "id":
				if cur != nil {
					cur.GUID = v
				}
			case "state":
				if cur != nil {
					cur.State = v
				}
			case "status":
				if cur != nil {
					cur.Status = v
				}
			case "scan":
				if cur != nil {
					cur.Scan = v
				}
			case "errors":
				if cur != nil {
					cur.Errors = v
				}
				inConfig = false
			case "config":
				inConfig = true
			}
			continue
		}
		if cur == nil || trim == "" {
			continue
		}
		if !inConfig {
			// continuation of a multi-line field
			switch key {
			case "status":
				cur.Status += " " + trim
			case "scan":
				cur.Scan += "; " + trim
			}
			continue
		}
		if strings.HasPrefix(trim, "NAME ") {
			continue
		}
		depth := indent(raw)
		f := strings.Fields(trim)
		name := f[0]
		state, rd, wr, ck, note := "", "", "", "", ""
		if len(f) > 1 {
			state = f[1]
		}
		if len(f) > 4 {
			rd, wr, ck = f[2], f[3], f[4]
		}
		if len(f) > 5 {
			note = strings.Join(f[5:], " ")
		}
		switch {
		case depth == 0:
			// the pool root line, or a section header (logs, cache, spares…)
			class, vdev = "data", nil
			if isSection(name) {
				class = sectionClass(name)
			}
		case depth == 1:
			// spares are always devices: a dRAID distributed spare
			// (draid2-0-0) only looks like a group (#53)
			if isGroup(name) && class != "spare" {
				cur.Vdevs = append(cur.Vdevs, VDev{Name: name, Type: groupType(name), Class: class, State: state})
				vdev = &cur.Vdevs[len(cur.Vdevs)-1]
			} else {
				// a plain disk vdev (stripe, or a log/cache/spare device)
				cur.Vdevs = append(cur.Vdevs, VDev{Name: name, Type: "disk", Class: class, State: state,
					Devices: []VDevMember{{Path: name, State: state, Read: rd, Write: wr, Cksum: ck, Note: note}}})
				vdev = nil
			}
		default:
			// a member (depth 2), or a device inside replacing-N/spare-N (depth 3)
			if vdev != nil && !isGroup(name) {
				vdev.Devices = append(vdev.Devices, VDevMember{Path: name, State: state, Read: rd, Write: wr, Cksum: ck, Note: note})
			}
		}
	}
	return pools
}

// fieldLine matches "  pool: name", " state: ONLINE", "config:" etc.
func fieldLine(raw string) (string, string, bool) {
	if strings.HasPrefix(raw, "\t") {
		return "", "", false
	}
	k, v, ok := strings.Cut(strings.TrimSpace(raw), ":")
	if !ok {
		return "", "", false
	}
	switch k {
	case "pool", "id", "state", "status", "action", "see", "scan", "config", "errors", "remove":
		return k, strings.TrimSpace(v), true
	}
	return "", "", false
}

// indent returns the tree depth of a config line (tab, then 2 spaces per level).
func indent(raw string) int {
	s := strings.TrimPrefix(raw, "\t")
	n := len(s) - len(strings.TrimLeft(s, " "))
	return n / 2
}

func isSection(name string) bool {
	switch name {
	case "logs", "cache", "spares", "special", "dedup":
		return true
	}
	return false
}

func sectionClass(name string) string {
	switch name {
	case "logs":
		return "log"
	case "spares":
		return "spare"
	}
	return name
}

// distSpare is a dRAID distributed spare (draid2-0-0): a device, not a group.
var distSpare = regexp.MustCompile(`^draid[0-9]-[0-9]+-[0-9]+$`)

func isGroup(name string) bool {
	if distSpare.MatchString(name) {
		return false
	}
	for _, p := range []string{"mirror", "raidz", "draid", "replacing", "spare-"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func groupType(name string) string {
	if rest, ok := strings.CutPrefix(name, "draid"); ok {
		// draid2:4d:8c:1s-0 → draid2; the full spec stays in the vdev's name
		if len(rest) > 0 && rest[0] >= '1' && rest[0] <= '3' {
			return "draid" + rest[:1]
		}
		return "draid1"
	}
	if t, _, ok := strings.Cut(name, "-"); ok {
		if t == "raidz" {
			return "raidz1"
		}
		return t
	}
	return name
}

func lines(data []byte) []string {
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if l = strings.TrimRight(l, "\r"); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func atoi64(s string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n
}
