package manage

import (
	"slices"
	"strconv"
	"strings"

	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/schedule"
)

// Btrfs on an mdadm array is the array's pool (Phase 15, Q35). Before that
// it was a pool of its own, so an array adopted then can have two records.
// The array's counts; "merge" takes the other one away, and moves what
// refers to it. Nothing is done to the array or its files.

// oldBtrfsRecord finds the record of the Btrfs filesystem on this array.
func oldBtrfsRecord(p inventory.Pool, managed []config.ManagedPool) *config.ManagedPool {
	if p.Engine != "mdadm" || p.FSUUID() == "" {
		return nil
	}
	for i := range managed {
		if managed[i].Engine == "btrfs" && strings.EqualFold(managed[i].UUID, p.FSUUID()) {
			return &managed[i]
		}
	}
	return nil
}

// planMerge is the plan for an array that already has its own record.
func (m *Manager) planMerge(p inventory.Pool, mp *config.ManagedPool, managed []config.ManagedPool) (*Plan, error) {
	old := oldBtrfsRecord(p, managed)
	if mp == nil || old == nil {
		return nil, inputErr("%s has no second record to merge", p.Name)
	}
	pl := &Plan{Action: "merge", Pool: p.ID, Name: mp.Name, Engine: p.Engine, Record: *mp, Schedules: []schedule.Entry{}, Pkr: "pkr pool merge " + mp.Name}
	rec, diff := *mp, []string{}
	if rec.Mount == "" && p.Mountpoint != "" {
		rec.Mount = p.Mountpoint
		diff = append(diff, "+   mount = "+strconv.Quote(rec.Mount))
	}
	diff = append(diff, takeDisabled(&rec, old)...)
	if len(diff) > 0 {
		pl.Record = rec
		pl.Ops = append(pl.Ops, Op{Kind: "config", Path: m.Store.Dir + "/pools.toml", record: &pl.Record, keepBy: true, Why: "Complete the array's record", Diff: diff})
	}
	if err := m.mergeOps(pl, p, mp.ID, mp.Name, managed); err != nil {
		return nil, err
	}
	pl.Notes = append(pl.Notes, "Nothing is done to the array or its files: "+old.Name+" is the Btrfs filesystem on "+mp.Name+", listed a second time.")
	pl.Text = text(pl.Ops)
	return pl, nil
}

// takeDisabled moves the old schedules turned off for the filesystem to
// the array's record: they come back when the array is let go of, as they
// would have with it. It returns what changed.
func takeDisabled(rec, old *config.ManagedPool) []string {
	var diff []string
	if old == nil {
		return nil
	}
	for _, d := range old.Disabled {
		if d.Engine == "" { // it said "the owner's engine", which is about to change
			d.Engine = old.Engine
			if d.Kind != "timer" || strings.Contains(d.File, "@") {
				d.Pool = old.Name
			}
		}
		if slices.ContainsFunc(rec.Disabled, func(x config.DisabledSchedule) bool { return x.Kind == d.Kind && x.File == d.File && x.Text == d.Text }) {
			continue
		}
		rec.Disabled = append(slices.Clone(rec.Disabled), d)
		diff = append(diff, "+   disabled_schedule = "+strconv.Quote(d.Text))
	}
	return diff
}

// mergeOps moves what refers to the filesystem's own record to the array's
// (its scrub schedule, its subvolumes in snapshot plans), then removes it.
func (m *Manager) mergeOps(pl *Plan, p inventory.Pool, id, name string, managed []config.ManagedPool) error {
	old := oldBtrfsRecord(p, managed)
	if old == nil {
		return nil
	}
	if b, err := m.busy(old.ID); err != nil {
		return err
	} else if b != "" {
		return inputErr("%s is running for %s: let it finish first", b, old.Name)
	}
	mt, err := m.Store.Maintenance()
	if err != nil {
		return err
	}
	arrayTasks := func(mt config.Maintenance) config.PoolMaintenance {
		return mt.ArrayScrub(mt.PoolTasks(id, "mdadm"), []config.ManagedPool{*old}, p.FSUUID())
	}
	saved := slices.ContainsFunc(mt.Pools, func(x config.PoolMaintenance) bool { return x.ID == old.ID })
	if saved || old.Maintenance == "off" {
		diff := []string{}
		for _, t := range arrayTasks(mt).Tasks {
			if t.Task == "scrub" {
				diff = append(diff, "+ "+name+" scrub: "+map[bool]string{true: t.Describe(), false: "off"}[t.Enabled])
			}
		}
		if saved {
			diff = append(diff, "- [[pool]] id = "+strconv.Quote(old.ID))
		}
		pl.Ops = append(pl.Ops, Op{Kind: "settings", Path: m.Store.Dir + "/maintenance.toml", Why: "Keep the filesystem's scrub schedule", Diff: diff, apply: func() error {
			mt, err := m.Store.Maintenance()
			if err != nil {
				return err
			}
			t := arrayTasks(mt)
			mt.Pools = append(slices.DeleteFunc(mt.Pools, func(x config.PoolMaintenance) bool { return x.ID == old.ID || x.ID == id }), t)
			return m.Store.SaveMaintenance(mt)
		}})
	}
	b, err := m.Store.Backups()
	if err != nil {
		return err
	}
	if diff := renameSubvols(&b, old.Name, name); len(diff) > 0 {
		pl.Ops = append(pl.Ops, Op{Kind: "settings", Path: m.Store.Dir + "/backups.toml", Why: "Name its subvolumes by the array in snapshot plans", Diff: diff, apply: func() error {
			return m.Store.UpdateBackups(func(b *config.Backups) (bool, error) {
				return len(renameSubvols(b, old.Name, name)) > 0, nil
			})
		}})
	}
	pl.Ops = append(pl.Ops, Op{Kind: "config", Path: m.Store.Dir + "/pools.toml", remove: old.ID, Why: "Remove the filesystem's own record: it's part of the array's pool",
		Diff: []string{"- [[pool]] name = " + strconv.Quote(old.Name) + `  engine = "btrfs"`}})
	return nil
}

// renameSubvols points snapshot plans at the array's name; it returns what changed.
func renameSubvols(b *config.Backups, from, to string) []string {
	var diff []string
	if from == to {
		return nil
	}
	b.Snapshots = slices.Clone(b.Snapshots)
	for i := range b.Snapshots {
		sv := slices.Clone(b.Snapshots[i].Subvolumes)
		for k, s := range sv {
			if rest, ok := strings.CutPrefix(s, from+"/"); ok {
				sv[k] = to + "/" + rest
				diff = append(diff, "~ snapshot plan "+b.Snapshots[i].Name+": "+s+" → "+sv[k])
			}
		}
		b.Snapshots[i].Subvolumes = sv
	}
	return diff
}
