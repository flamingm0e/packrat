package manage

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/spindown"
)

// planSpindown adds the spin-down time chosen for a new or imported
// SnapRAID pool (Phase 22, Q65): off unless asked for, saved right after
// the pool's record. Other engines have it on the pool's card only.
func (m *Manager) planSpindown(ctx context.Context, pl *Plan, o Options, ds []disks.Disk) error {
	if o.SpindownMinutes == 0 {
		return nil
	}
	if pl.Engine != "snapraid" || o.Action != "create" && o.Action != "import" {
		return inputErr("spin-down can be chosen here only for a new or imported SnapRAID pool; for others, set it on the pool")
	}
	if !slices.Contains(config.SpindownTimes, o.SpindownMinutes) {
		return inputErr("idle disks can be spun down after 10, 20, 30, 60 or 120 minutes, not %d", o.SpindownMinutes)
	}
	if m.SpinsDown != nil {
		if other := m.SpinsDown(ctx); other.Name != "" {
			return inputErr("%s already spins disks down here, and two timers would get in each other's way. Turn it off first (%s), or leave spin-down off", other.Name, other.Fix)
		}
	}
	var cannot []string
	can := 0
	for i := range ds {
		if why := spindown.Why(&ds[i]); why == "" {
			can++
		} else if ds[i].Rotational {
			cannot = append(cannot, ds[i].Name+" ("+why+")")
		}
	}
	if can == 0 {
		if len(cannot) == 0 {
			return inputErr("this pool has no spinning disks to spin down")
		}
		return inputErr("none of this pool's disks can be spun down: %s", strings.Join(cannot, ", "))
	}
	if len(cannot) > 0 {
		pl.Notes = append(pl.Notes, "These disks can't be spun down and stay awake: "+strings.Join(cannot, ", ")+".")
	}
	pl.Ops = append(pl.Ops, Op{Kind: "settings", Path: m.Store.Dir + "/spindown.toml", Why: fmt.Sprintf("Spin its disks down after %d idle minutes", o.SpindownMinutes),
		Diff:   []string{fmt.Sprintf("+ [[pool]] id = %q", pl.Record.ID), fmt.Sprintf("+   after_minutes = %d", o.SpindownMinutes)},
		spinID: pl.Record.ID, spinAfter: o.SpindownMinutes,
		apply: func() error { return m.Store.SetSpindownPool(pl.Record.ID, o.SpindownMinutes) }})
	pl.Pkr += fmt.Sprintf(" --spindown %dm", o.SpindownMinutes)
	return nil
}

// poolDisks is the disks a pool is on.
func poolDisks(p inventory.Pool, inv *inventory.Inventory) []disks.Disk {
	var out []disks.Disk
	for _, mb := range p.Members {
		if d, ok := disks.Find(inv.Disks, mb.Disk); ok && mb.Disk != "" && !slices.ContainsFunc(out, func(x disks.Disk) bool { return x.Name == d.Name }) {
			out = append(out, d)
		}
	}
	return out
}
