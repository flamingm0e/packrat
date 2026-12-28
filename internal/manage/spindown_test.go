package manage

import (
	"context"
	"strings"
	"testing"

	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/spindown"
)

// The box for a new SnapRAID pool (Phase 22, Q65): off unless asked for,
// in the plan and its command, and saved after the pool's record.
func TestCreateSpindown(t *testing.T) {
	m, f := builderSetup(t)
	g := withJobs(t, m, f)
	get := m.Inventory
	ata := map[string]bool{"sdb": true, "sdd": true, "sde": true}
	inv := func(ctx context.Context) (*inventory.Inventory, error) {
		inv, err := get(ctx)
		for i := range inv.Disks {
			if d := &inv.Disks[i]; ata[d.Name] {
				d.Rotational, d.Transport, d.SMART = true, "sata", &disks.SMART{Available: true, Protocol: "ATA"}
			} else {
				d.Rotational, d.SMART = true, nil
			}
		}
		return inv, err
	}
	m.Inventory = inv
	o := Options{Action: "create", Engine: "snapraid", Pool: "media2", Parity: 1, Disks: []string{"sdd", "sdb", "sde"}}
	plan := func() (*Plan, error) { return m.Plan(context.Background(), o) }
	pl, err := plan()
	if err != nil || strings.Contains(pl.Text, "spindown.toml") {
		t.Fatalf("not asked for: %v\n%s", err, pl.Text)
	}
	off := pl.Revision
	o.SpindownMinutes = 20
	if pl, err = plan(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pl.Text, "/spindown.toml\n") || !strings.Contains(pl.Text, "after_minutes = 20") || !strings.Contains(pl.Pkr, " --spindown 20m") || pl.Revision == off {
		t.Errorf("the plan doesn't say it: %s\n%s", pl.Pkr, pl.Text)
	}
	steps := pl.Ops[len(pl.Ops)-1].Steps
	if s := steps[len(steps)-1]; s.Kind != "pool-spindown" || s.After != 20 || s.Pool != pl.Record.ID || steps[len(steps)-2].Kind != "pool-record" {
		t.Errorf("last steps: %+v", steps[len(steps)-2:])
	}
	o.Revision = pl.Revision
	res, err := m.Apply(context.Background(), o, "admin")
	if err != nil || !res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	g.finish(t, res.Plan.JobID)
	if s, err := m.Store.Spindown(); err != nil || s.Pool(pl.Record.ID) != 20 {
		t.Errorf("saved: %+v %v", s, err)
	}

	m, _ = builderSetup(t) // a system without the new array
	get = m.Inventory
	m.Inventory = inv
	o.Revision = ""
	ata["sde"] = false // one that can't: said, not refused
	if pl, err = plan(); err != nil || !strings.Contains(strings.Join(pl.Notes, " "), "stay awake: sde (") {
		t.Errorf("one disk can't: %v %q", err, pl.Notes)
	}
	check := func(want string) {
		t.Helper()
		if _, err := plan(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want a refusal with %q, got %v", want, err)
		}
	}
	o.SpindownMinutes = 15
	check("minutes, not 15")
	o.SpindownMinutes = 20
	m.SpinsDown = func(context.Context) spindown.Other { return spindown.Other{Name: "hd-idle", Fix: "stop it"} }
	check("hd-idle already")
	m.SpinsDown = nil
	clear(ata)
	check("can be spun down")
	o.Engine, o.Layout, o.Parity, o.Disks = "mdadm", "raid1", 0, []string{"sdb", "sdd"}
	check("SnapRAID pool")
}
