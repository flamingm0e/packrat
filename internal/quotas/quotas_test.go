package quotas

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/sys"
)

// family and photos share the dataset NASPool/family; media is mergerfs,
// backups XFS. robin has 182 GiB of a 200 GiB limit there.
func rig(t *testing.T) (*Manager, *sys.Fake) {
	t.Helper()
	f := &sys.Fake{Dir: "testdata", Commands: map[string]string{
		"findmnt -n -o SOURCE,FSTYPE -T /NASPool/family":        "fm-family.txt",
		"findmnt -n -o SOURCE,FSTYPE -T /NASPool/family/photos": "fm-photos.txt",
		"findmnt -n -o SOURCE,FSTYPE -T /mnt/pool":              "fm-media.txt",
		"findmnt -n -o SOURCE,FSTYPE -T /srv/backups":           "fm-backups.txt",
		"zfs userspace -Hp -o name,used,quota NASPool/family":   "us-family.txt",
	}, Files: map[string]string{}}
	st := &config.Store{Dir: t.TempDir()}
	st.UpdateAccounts(func([]config.Account, []config.Group) ([]config.Account, []config.Group, error) { //nolint:errcheck
		return []config.Account{{Name: "robin", UID: 1001}, {Name: "sam", UID: 1002}, {Name: "kids", UID: 1003}}, nil, nil
	})
	st.SaveShares(config.Shares{Shares: []config.Share{ //nolint:errcheck
		{Name: "family", Path: "/NASPool/family", Access: map[string]string{"robin": "rw", "sam": "rw"}},
		{Name: "photos", Path: "/NASPool/family/photos", Access: map[string]string{"robin": "r"}},
		{Name: "media", Path: "/mnt/pool", Access: map[string]string{"everyone": "r"}},
		{Name: "backups", Path: "/srv/backups", Access: map[string]string{"robin": "rw"}},
	}})
	return &Manager{Host: f, Store: st, Level: func(user string, a map[string]string) string {
		if v := a[user]; v != "" {
			return v
		}
		return a["everyone"]
	}}, f
}

func TestForUser(t *testing.T) {
	m, _ := rig(t)
	us, err := m.ForUser(context.Background(), "robin")
	if err != nil {
		t.Fatal(err)
	}
	if len(us) != 4 {
		t.Fatalf("uses = %+v", us)
	}
	fam := us[0]
	if fam.Share != "family" || fam.Dataset != "NASPool/family" || fam.Used != 195421011968 || fam.Limit != 214748364800 || fam.Why != "" || !slices.Equal(fam.Shared, []string{"photos"}) {
		t.Errorf("family = %+v", fam)
	}
	if us[2].Why == "" || !strings.Contains(us[2].Why, "mergerfs") || !strings.Contains(us[3].Why, "XFS") {
		t.Errorf("why: %q %q", us[2].Why, us[3].Why)
	}
	// kids can open only media
	if us, _ := m.ForUser(context.Background(), "kids"); len(us) != 1 || us[0].Share != "media" {
		t.Errorf("kids = %+v", us)
	}
}

func TestForShareAndTotals(t *testing.T) {
	m, _ := rig(t)
	s, err := m.ForShare(context.Background(), "family")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Users) != 3 || s.Users[0] != (UserUse{"robin", 195421011968, 214748364800}) || s.Users[1].Limit != 0 || s.Others != 12884901888+1048576 {
		t.Errorf("family = %+v", s)
	}
	if s, _ := m.ForShare(context.Background(), "media"); s.Why == "" || len(s.Users) != 0 {
		t.Errorf("media = %+v", s)
	}
	tot, _ := m.Totals(context.Background())
	if tot["robin"] != (Total{195421011968, 1}) || tot["kids"] != (Total{}) {
		t.Errorf("totals = %+v (one dataset counted once)", tot)
	}
}

func TestPlan(t *testing.T) {
	m, f := rig(t)
	ctx := context.Background()
	pl, err := m.PlanChange(ctx, Request{User: "sam", Limits: map[string]string{"family": "150 GB"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pl.Commands, []string{"zfs set userquota@sam=161061273600 NASPool/family"}) || pl.Pkr != "pkr user quota sam family 150GB" {
		t.Errorf("plan = %+v", pl)
	}
	if !strings.Contains(strings.Join(pl.Notes, " "), "also holds the share photos") {
		t.Errorf("notes = %v", pl.Notes)
	}
	for _, c := range pl.Commands {
		a := strings.Fields(c)
		if err := sys.AllowedWrite(a[0], a[1:]); err != nil {
			t.Error(err)
		}
	}
	// lower than robin's use: warned; none: removed
	pl, _ = m.PlanChange(ctx, Request{User: "robin", Limits: map[string]string{"family": "100G"}})
	if pl == nil || len(pl.Warnings) != 1 {
		t.Errorf("below use: %+v", pl)
	}
	pl, _ = m.PlanChange(ctx, Request{User: "robin", Limits: map[string]string{"family": "none"}})
	if pl == nil || pl.Commands[0] != "zfs set userquota@robin=none NASPool/family" {
		t.Errorf("none: %+v", pl)
	}
	for _, bad := range []Request{
		{User: "robin", Limits: map[string]string{"family": "200G"}},                 // the same: nothing to change
		{User: "robin", Limits: map[string]string{"media": "10G"}},                   // mergerfs
		{User: "robin", Limits: map[string]string{"backups": "10G"}},                 // XFS
		{User: "robin", Limits: map[string]string{"family": "lots"}},                 // not a size
		{User: "robin", Limits: map[string]string{"family": "10G", "photos": "20G"}}, // one dataset, two limits
		{User: "nobody", Limits: map[string]string{"family": "10G"}},                 // not managed
		{User: "robin", Limits: map[string]string{"nope": "10G"}},                    // no share
	} {
		if _, err := m.PlanChange(ctx, bad); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	// apply checks the revision, then runs it
	q := Request{User: "sam", Limits: map[string]string{"family": "150G"}}
	if _, err := m.Apply(ctx, q); err == nil {
		t.Error("applied without a revision")
	}
	pl, _ = m.PlanChange(ctx, q)
	q.Revision = pl.Revision
	f.Commands[pl.Commands[0]] = ""
	if _, err := m.Apply(ctx, q); err != nil || !slices.Contains(f.Calls, pl.Commands[0]) {
		t.Errorf("apply: %v %v", err, f.Calls)
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{"200G": 200 << 30, "1.5 TB": 3 << 39, "500M": 500 << 20, "2TiB": 2 << 40, "none": 0, "": 0} {
		if got, err := ParseSize(in); err != nil || got != want {
			t.Errorf("%q = %d %v", in, got, err)
		}
	}
	for _, bad := range []string{"lots", "-5G", "10X", "512K"} {
		if _, err := ParseSize(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestMissingUserspaceIsNotZero(t *testing.T) {
	m, f := rig(t)
	f.Missing = map[string]bool{"zfs": true}
	if _, err := m.ForUser(context.Background(), "robin"); err == nil {
		t.Fatal("reported usage without zfs")
	}
}
