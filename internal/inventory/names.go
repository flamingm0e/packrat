package inventory

import (
	"path"
	"slices"
	"strings"
)

// MDName is the kernel's name of a running mdadm array (md127), which is
// what its device and /sys go by, whatever name the pool shows.
func (p Pool) MDName() string {
	if p.Device != "" {
		return p.Device
	}
	return path.Base(strings.TrimPrefix(p.Name, "/dev/"))
}

// Recorded is what Packrat recorded for an mdadm array: its record's ID
// and the name it gave it.
type Recorded struct{ ID, Name string }

// Rename returns the inventory with the running mdadm arrays named as
// Packrat recorded them (array UUID → record): the kernel lists an array
// created as "fast" as md127. Device keeps the kernel's name. The ID stays,
// except when the kernel swapped names at a restart and it now belongs to
// another array's record: an ID never leads to the wrong array. The cached
// inventory is shared, so it's never changed.
func (inv *Inventory) Rename(recs map[string]Recorded) *Inventory {
	if inv == nil {
		return nil
	}
	named := func(p Pool) bool { return p.Engine == "mdadm" && p.Imported && p.UUID != "" }
	taken := map[string]string{} // record ID → its array's UUID
	for uuid, r := range recs {
		if r.ID != "" {
			taken[r.ID] = uuid
		}
	}
	names := make([]string, len(inv.Pools)) // what each pool ends up called
	for i, p := range inv.Pools {
		names[i] = p.Name
		if named(p) && recs[p.UUID].Name != "" {
			names[i] = recs[p.UUID].Name
		}
	}
	// Another pool has that name: they must stay apart. Going back to the
	// kernel's name can clash in turn, so look again until nothing changes.
	for again := true; again; {
		again = false
		for i, p := range inv.Pools {
			if names[i] == p.Name {
				continue
			}
			for j := range names {
				if j != i && names[j] == names[i] {
					names[i], again = p.Name, true
					break
				}
			}
		}
	}
	c := *inv
	c.Pools, c.Disks = slices.Clone(inv.Pools), slices.Clone(inv.Disks)
	was := map[string]string{} // an array's old name → its new one
	for i, p := range inv.Pools {
		if !named(p) {
			continue
		}
		if owner, ok := taken[p.ID]; ok && owner != p.UUID {
			if id := recs[p.UUID].ID; id != "" {
				c.Pools[i].ID = id
			} else {
				c.Pools[i].ID = p.ID + "-" + slug(strings.ReplaceAll(p.UUID, ":", ""))
			}
		}
		if names[i] != p.Name {
			c.Pools[i].Name, c.Pools[i].Device = names[i], p.MDName()
			was[p.Name] = names[i]
		}
	}
	for j, d := range c.Disks {
		if d.Usage != nil && d.Usage.Engine == "mdadm" && was[d.Usage.Pool] != "" {
			u := *d.Usage
			u.Pool = was[u.Pool]
			c.Disks[j].Usage = &u
		}
	}
	return &c
}
