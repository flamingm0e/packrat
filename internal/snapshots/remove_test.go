package snapshots

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"packrat/internal/config"
)

const heldList = "zfs list -Hp -t snapshot -o name,creation,used,userrefs,clones -s creation"

func removeSetup(t *testing.T) (*Manager, func() []string) {
	m, f := setup(t)
	f.Commands[heldList] = "held-snaps.txt"
	if err := m.Store.SaveBackups(config.Backups{
		Snapshots:   []config.SnapshotPlan{{Name: "hourly", Datasets: []string{"NASPool/photos"}, Every: "hourly", Enabled: true, Keep: config.Keep{Hourly: 24}}},
		Replication: []config.ReplicationPlan{{Name: "offsite"}},
	}); err != nil {
		t.Fatal(err)
	}
	return m, func() []string {
		var d []string
		for _, c := range f.Calls {
			if strings.HasPrefix(c, "zfs destroy ") {
				d = append(d, c)
			}
		}
		return d
	}
}

// A group is every snapshot of another tool with that start of a name,
// and nothing of Packrat's; held and cloned ones stay, with why.
func TestRemoveGroup(t *testing.T) {
	m, destroyed := removeSetup(t)
	ctx := context.Background()
	pl, err := m.RemovePlan(ctx, RemoveRequest{Group: "autosnap_"})
	if err != nil {
		t.Fatal(err)
	}
	if pl.Count != 46 || len(pl.Datasets) != 2 || pl.Datasets[0].Name != "NASPool/apps" || pl.Datasets[1].Count != 45 || pl.Used != 45500 || pl.Confirm != "46" {
		t.Fatalf("plan = %d snapshots, %+v, %d bytes, confirm %q", pl.Count, pl.Datasets, pl.Used, pl.Confirm)
	}
	if len(pl.Kept) != 2 || !strings.Contains(pl.Kept[0].Why+pl.Kept[1].Why, "has a hold") || !strings.Contains(pl.Kept[0].Why+pl.Kept[1].Why, "NASPool/apps-copy") {
		t.Fatalf("kept = %+v", pl.Kept)
	}
	if pl.Pkr != "pkr snapshot remove --group autosnap_" || len(destroyed()) != 0 {
		t.Fatalf("pkr = %q, destroyed while planning: %v", pl.Pkr, destroyed())
	}

	// the confirmation is the count, and the revision the reviewed plan's
	for _, q := range []RemoveRequest{
		{Group: "autosnap_", Revision: pl.Revision},
		{Group: "autosnap_", Revision: pl.Revision, Confirm: "45"},
		{Group: "autosnap_", Confirm: "46"},
	} {
		if _, err := m.RemoveApply(ctx, q); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: err = %v", q, err)
		}
	}
	if _, err := m.RemoveApply(ctx, RemoveRequest{Group: "autosnap_", Confirm: "46", Revision: "0123456789abcdef"}); !errors.Is(err, ErrStale) {
		t.Errorf("stale: %v", err)
	}
	if len(destroyed()) != 0 {
		t.Fatalf("destroyed without a valid apply: %v", destroyed())
	}

	res, err := m.RemoveApply(ctx, RemoveRequest{Group: "autosnap_", Confirm: "46", Revision: pl.Revision})
	if err != nil || !res.OK || res.Removed != 46 {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	d := destroyed()
	if len(d) != 3 || d[0] != "zfs destroy NASPool/apps@autosnap_2026-11-01_00:00:00_daily" || strings.Count(d[1], ",") != 39 || strings.Count(d[2], ",") != 4 {
		t.Fatalf("commands:\n%s", strings.Join(d, "\n"))
	}
	for _, c := range d {
		if strings.Contains(c, "packrat-") || strings.Contains(c, "held") || strings.Contains(c, "cloned") || strings.Contains(c, "migrate") || strings.Contains(c, " -") {
			t.Errorf("removed more than the group: %s", c)
		}
	}
}

func TestRemoveGroupOfOneDataset(t *testing.T) {
	m, _ := removeSetup(t)
	pl, err := m.RemovePlan(context.Background(), RemoveRequest{Group: "autosnap_", Dataset: "NASPool/photos"})
	if err != nil || pl.Count != 45 || len(pl.Kept) != 0 || pl.Pkr != "pkr snapshot remove --group autosnap_ --dataset NASPool/photos" {
		t.Fatalf("plan = %+v, %v", pl, err)
	}
	if pl, err := m.RemovePlan(context.Background(), RemoveRequest{Group: "(starts with a digit)"}); err != nil || pl.Count != 1 || pl.Confirm != "NASPool/apps@2026-old" || pl.Pkr != "pkr snapshot remove --group '(starts with a digit)'" {
		t.Fatalf("digits = %+v, %v", pl, err)
	}
	// a plan's snapshots are in no group
	for _, g := range []string{"packrat-hourly-", "packrat-", "nothing_"} {
		if _, err := m.RemovePlan(context.Background(), RemoveRequest{Group: g}); !errors.Is(err, ErrInput) {
			t.Errorf("group %q: %v", g, err)
		}
	}
}

// Named snapshots: a plan's own and a deleted replication plan's can go;
// a live replication plan's can't.
func TestRemoveNamed(t *testing.T) {
	m, destroyed := removeSetup(t)
	ctx := context.Background()
	own := "NASPool/photos@packrat-hourly-20261205-1300"
	pl, err := m.RemovePlan(ctx, RemoveRequest{Snapshots: []string{own}})
	if err != nil || pl.Count != 1 || pl.Confirm != own || !slices.ContainsFunc(pl.Notes, func(n string) bool { return strings.Contains(n, "1 of snapshot plan hourly") }) {
		t.Fatalf("plan = %+v, %v", pl, err)
	}
	if _, err := m.RemoveApply(ctx, RemoveRequest{Snapshots: []string{own}, Revision: pl.Revision, Confirm: "1"}); !errors.Is(err, ErrInput) {
		t.Errorf("one snapshot is confirmed by its name: %v", err)
	}
	res, err := m.RemoveApply(ctx, RemoveRequest{Snapshots: []string{own}, Revision: pl.Revision, Confirm: own})
	if err != nil || !res.OK || !slices.Equal(destroyed(), []string{"zfs destroy " + own}) {
		t.Fatalf("apply = %+v, %v, %v", res, err, destroyed())
	}

	pl, err = m.RemovePlan(ctx, RemoveRequest{Snapshots: []string{"NASPool/photos@packrat-repl-offsite-20261205-130000"}})
	if err != nil || pl.Blocked == "" || !strings.Contains(pl.Blocked, "replication plan offsite") {
		t.Fatalf("a live replication plan's = %+v, %v", pl, err)
	}
	if _, err := m.RemoveApply(ctx, RemoveRequest{Snapshots: []string{"NASPool/photos@packrat-repl-offsite-20261205-130000"}, Revision: pl.Revision}); !errors.Is(err, ErrInput) {
		t.Errorf("blocked apply: %v", err)
	}
	if pl, err = m.RemovePlan(ctx, RemoveRequest{Snapshots: []string{"NASPool/photos@packrat-repl-gone-20261205-130000", "NASPool/apps@migrate-1"}}); err != nil || pl.Count != 2 || pl.Confirm != "2" {
		t.Fatalf("a deleted replication plan's = %+v, %v", pl, err)
	}

	for _, q := range []RemoveRequest{
		{},
		{Snapshots: []string{"NASPool/photos"}},
		{Snapshots: []string{"NASPool/photos@nope"}},
		{Snapshots: []string{"NASPool/photos@a,b"}},
		{Snapshots: []string{"NASPool/photos@a%b"}},
		{Snapshots: []string{"-r@a"}},
		{Snapshots: []string{own}, Group: "autosnap_"},
		{Dataset: "NASPool/photos"},
	} {
		if _, err := m.RemovePlan(ctx, q); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: err = %v", q, err)
		}
	}
}

// A snapshot zfs refuses doesn't stop the others, and is named with why.
func TestRemoveGoesOnPastARefusal(t *testing.T) {
	m, f := setup(t)
	f.Commands[heldList] = "held-snaps.txt"
	ctx := context.Background()
	a, b := "NASPool/apps@migrate-1", "NASPool/apps@2026-old"
	q := RemoveRequest{Snapshots: []string{a, b}}
	pl, err := m.RemovePlan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	f.Stderr = map[string]string{}
	for _, k := range []string{"zfs destroy NASPool/apps@migrate-1,2026-old", "zfs destroy " + a} {
		f.Commands[k], f.Exit[k], f.Stderr[k] = "", 1, "cannot destroy snapshot "+a+": dataset is busy"
	}
	q.Revision, q.Confirm = pl.Revision, "2"
	res, err := m.RemoveApply(ctx, q)
	if err != nil || res.OK || res.Removed != 1 || len(res.Failed) != 1 || res.Failed[0] != a+" (dataset is busy)" || !strings.HasPrefix(res.Error, "removed 1 of 2; couldn't remove "+a) {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	if !slices.Contains(f.Calls, "zfs destroy "+b) {
		t.Error("the other one wasn't removed")
	}
}
