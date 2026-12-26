package storage

import (
	"strings"

	"packrat/internal/sys"
)

// MergerFS is a mergerfs pool from /etc/fstab and/or /proc/mounts.
type MergerFS struct {
	Mountpoint   string            `json:"mountpoint"`
	FSName       string            `json:"fsname,omitempty"`
	BranchSpec   string            `json:"branch_spec,omitempty"` // as written, e.g. /mnt/data/*
	Branches     []string          `json:"branches"`              // expanded
	Options      map[string]string `json:"options"`
	CreatePolicy string            `json:"create_policy,omitempty"`
	MinFreeSpace string            `json:"min_free_space,omitempty"`
	MoveOnENOSPC bool              `json:"move_on_enospc"`
	Mounted      bool              `json:"mounted"`
	InFstab      bool              `json:"in_fstab"`
}

// DetectMergerFS finds mergerfs pools from fstab and the mount table.
func DetectMergerFS(r sys.Runner) ([]MergerFS, error) {
	var pools []MergerFS
	if fstab, err := r.ReadFile("/etc/fstab"); err == nil {
		for _, line := range lines(fstab) {
			f := strings.Fields(line)
			if len(f) < 4 || strings.HasPrefix(f[0], "#") || (f[2] != "mergerfs" && f[2] != "fuse.mergerfs") {
				continue
			}
			p := MergerFS{Mountpoint: unescape(f[1]), BranchSpec: f[0], Options: parseOpts(f[3]), InFstab: true}
			for _, b := range strings.Split(f[0], ":") {
				b, _, _ = strings.Cut(b, "=") // drop branch mode (=RW, =NC, …)
				if strings.ContainsAny(b, "*?[") {
					m, _ := r.Glob(b)
					p.Branches = append(p.Branches, m...)
				} else if b != "" {
					p.Branches = append(p.Branches, b)
				}
			}
			p.FSName = p.Options["fsname"]
			pools = append(pools, p)
		}
	} else if !sys.IsNotExist(err) {
		return nil, err
	}
	if mounts, err := r.ReadFile("/proc/mounts"); err == nil {
		for _, line := range lines(mounts) {
			f := strings.Fields(line)
			if len(f) < 3 || f[2] != "fuse.mergerfs" {
				continue
			}
			mp := sys.ShownMount(unescape(f[1]))
			found := false
			for i := range pools {
				if pools[i].Mountpoint == mp {
					pools[i].Mounted, found = true, true
					if pools[i].FSName == "" {
						pools[i].FSName = f[0]
					}
				}
			}
			if !found {
				pools = append(pools, MergerFS{Mountpoint: mp, FSName: f[0], Mounted: true, Options: map[string]string{}})
			}
		}
	}
	for i := range pools {
		o := pools[i].Options
		pools[i].CreatePolicy = o["category.create"]
		if pools[i].CreatePolicy == "" {
			pools[i].CreatePolicy = o["func.create"]
		}
		pools[i].MinFreeSpace = o["minfreespace"]
		_, pools[i].MoveOnENOSPC = o["moveonenospc"]
		if v := o["moveonenospc"]; v == "false" {
			pools[i].MoveOnENOSPC = false
		}
	}
	return pools, nil
}

func parseOpts(s string) map[string]string {
	m := map[string]string{}
	for _, kv := range strings.Split(s, ",") {
		k, v, _ := strings.Cut(kv, "=")
		if k != "" {
			m[k] = v
		}
	}
	return m
}

// unescape decodes the octal escapes used in fstab and /proc/mounts (\040 = space).
func unescape(s string) string {
	return strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(s)
}
