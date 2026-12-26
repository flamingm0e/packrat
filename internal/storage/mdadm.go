package storage

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"packrat/internal/sys"
)

// MDArray is a Linux software RAID array.
type MDArray struct {
	Name      string     `json:"name"`  // md0, or md/fast for unassembled arrays
	State     string     `json:"state"` // active, inactive, not assembled
	Level     string     `json:"level"` // raid1, raid5, raid6, raid10, …
	Assembled bool       `json:"assembled"`
	Members   []MDMember `json:"members"`
	Status    string     `json:"status,omitempty"` // [UU] / [U_]
	Degraded  bool       `json:"degraded"`
	Progress  string     `json:"progress,omitempty"` // resync/recovery/check line
	UUID      string     `json:"uuid,omitempty"`
	// Mountpoint is where the array itself is mounted (from /proc/mounts).
	Mountpoint string `json:"mountpoint,omitempty"`
	// FSSize and FSUsed: the mounted filesystem's size and use, in bytes.
	FSSize int64 `json:"fs_size,omitempty"`
	FSUsed int64 `json:"fs_used,omitempty"`
}

// MDMember is one member device of an array.
type MDMember struct {
	Device string `json:"device"` // sda1
	Slot   string `json:"slot"`
	Faulty bool   `json:"faulty"`
	Spare  bool   `json:"spare"`
}

var mdLine = regexp.MustCompile(`^(md\S+)\s*:\s*(\S+)\s+(.*)$`)
var mdMember = regexp.MustCompile(`^(\S+?)\[(\d+)\](\([A-Z]\))*$`)
var mdStatus = regexp.MustCompile(`\[(\d+)/(\d+)\]\s+\[([U_]+)\]`)

// DetectMD reads /proc/mdstat and, for the given candidate devices only,
// looks for arrays that are not assembled. `mdadm --examine` reads the
// device, which wakes a spun-down disk, so candidates should be just the
// partitions lsblk labels linux_raid_member that are in no assembled array.
func DetectMD(ctx context.Context, r sys.Runner, candidates []string) ([]MDArray, error) {
	var arrays []MDArray
	if data, err := r.ReadFile("/proc/mdstat"); err == nil {
		arrays = ParseMdstat(data)
	} else if !sys.IsNotExist(err) {
		return nil, err
	}
	if data, err := r.ReadFile("/proc/mounts"); err == nil {
		for _, l := range lines(data) {
			f := strings.Fields(l)
			for i := range arrays {
				if len(f) >= 2 && f[0] == "/dev/"+arrays[i].Name && arrays[i].Mountpoint == "" {
					arrays[i].Mountpoint = sys.ShownMount(strings.ReplaceAll(f[1], `\040`, " "))
				}
			}
		}
	}
	// The size and use of a mounted array's filesystem (lsblk reads them
	// from the kernel; nothing touches the disks).
	for i := range arrays {
		if arrays[i].Mountpoint == "" {
			continue
		}
		if out, err := r.Run(ctx, "lsblk", "-b", "-n", "-d", "-o", "FSSIZE,FSUSED", "/dev/"+arrays[i].Name); err == nil {
			if f := strings.Fields(string(out)); len(f) == 2 {
				arrays[i].FSSize, _ = strconv.ParseInt(f[0], 10, 64)
				arrays[i].FSUsed, _ = strconv.ParseInt(f[1], 10, 64)
			}
		}
	}
	// UUIDs of assembled arrays, so they are not listed twice below.
	for i := range arrays {
		if out, err := r.Run(ctx, "mdadm", "--detail", "--export", "/dev/"+arrays[i].Name); err == nil {
			for _, l := range lines(out) {
				if v, ok := strings.CutPrefix(l, "MD_UUID="); ok {
					arrays[i].UUID = v
				}
			}
		}
	}
	// Unassembled arrays: one entry per UUID, with every candidate device
	// that belongs to it as a member.
	byUUID := map[string]int{}
	for i, a := range arrays {
		if a.UUID != "" {
			byUUID[a.UUID] = -1 - i // assembled: never add members here
		}
	}
	for _, dev := range candidates {
		out, err := r.Run(ctx, "mdadm", "--examine", "--export", dev)
		if err != nil && len(out) == 0 {
			continue // mdadm missing or not an md member
		}
		for _, a := range ParseExamineExport(out) {
			i, seen := byUUID[a.UUID]
			if seen && i < 0 {
				continue
			}
			if !seen || a.UUID == "" {
				arrays = append(arrays, a)
				i = len(arrays) - 1
				if a.UUID != "" {
					byUUID[a.UUID] = i
				}
			}
			arrays[i].Members = append(arrays[i].Members, MDMember{Device: strings.TrimPrefix(dev, "/dev/"), Slot: strconv.Itoa(len(arrays[i].Members))})
		}
	}
	return arrays, nil
}

// ParseMdstat parses /proc/mdstat.
func ParseMdstat(data []byte) []MDArray {
	var arrays []MDArray
	var cur *MDArray
	for _, line := range strings.Split(string(data), "\n") {
		if m := mdLine.FindStringSubmatch(line); m != nil {
			a := MDArray{Name: m[1], State: m[2], Assembled: true}
			for _, f := range strings.Fields(m[3]) {
				if mm := mdMember.FindStringSubmatch(f); mm != nil {
					a.Members = append(a.Members, MDMember{Device: mm[1], Slot: mm[2], Faulty: strings.Contains(f, "(F)"), Spare: strings.Contains(f, "(S)")})
				} else if strings.HasPrefix(f, "raid") || f == "linear" {
					a.Level = f
				}
			}
			arrays = append(arrays, a)
			cur = &arrays[len(arrays)-1]
			continue
		}
		if cur == nil {
			continue
		}
		t := strings.TrimSpace(line)
		if m := mdStatus.FindStringSubmatch(t); m != nil {
			cur.Status = "[" + m[3] + "]"
			cur.Degraded = strings.Contains(m[3], "_")
		}
		for _, w := range []string{"resync", "recovery", "check", "reshape"} {
			if strings.Contains(t, w+" =") || strings.Contains(t, w+"=") {
				cur.Progress = t
			}
		}
		if t == "" {
			cur = nil
		}
	}
	return arrays
}

// ParseExamineExport parses `mdadm --examine --export <member>`
// (KEY=value lines for one member). The array is named md/<name> after
// MD_NAME without its "host:" prefix.
func ParseExamineExport(data []byte) []MDArray {
	kv := map[string]string{}
	for _, l := range lines(data) {
		if k, v, ok := strings.Cut(l, "="); ok {
			kv[k] = v
		}
	}
	if kv["MD_UUID"] == "" {
		return nil
	}
	name := kv["MD_NAME"]
	if _, n, ok := strings.Cut(name, ":"); ok {
		name = n
	}
	if name == "" {
		name = kv["MD_UUID"][:8]
	}
	return []MDArray{{Name: "md/" + name, State: "not assembled", Level: kv["MD_LEVEL"], UUID: kv["MD_UUID"]}}
}

// ParseExamineScan parses `mdadm --examine --scan` (ARRAY lines).
func ParseExamineScan(data []byte) []MDArray {
	var out []MDArray
	for _, line := range lines(data) {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "ARRAY" {
			continue
		}
		a := MDArray{Name: strings.TrimPrefix(f[1], "/dev/"), State: "not assembled"}
		for _, kv := range f[2:] {
			k, v, _ := strings.Cut(kv, "=")
			switch k {
			case "UUID":
				a.UUID = v
			case "level":
				a.Level = v
			}
		}
		out = append(out, a)
	}
	return out
}
