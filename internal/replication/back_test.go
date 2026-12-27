package replication

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/copies"
)

// token resumes older (below) of photos.
const token = "1-10f4ea2a6e-128-789c636064000310a500c4ec50360710e72765a52697303030419460caa7a515a7968064dae0f26c48f2499525a9c540fa454c0756fd25f9e9a599290c0c4b6ffd9238b566d2c10424794eb07c5e626e2ad09cc4e4ecd202fda2d4829ccce4c462fdb2c4d29c125d0343fd828cfc92fc628702a07c5162892e48812ec8519925a9ba46064666864646e6ba0646060606c620fb25a0f6c2fc9b9a9b949a929f0d7617379278727e6e41516a7131500a0e00a1483365"

const (
	newer = "packrat-repl-offsite-20261228-020003"
	older = "packrat-repl-offsite-20261227-020003"
)

func backRig(t *testing.T) (*Manager, *linkedHost, *fakeLink) {
	t.Helper()
	m, h, l, q := linkedRig(t)
	q.Target.Dataset = there
	if err := m.Store.SaveBackups(config.Backups{Replication: []config.ReplicationPlan{q.ReplicationPlan}}); err != nil {
		t.Fatal(err)
	}
	h.live = map[string]bool{"tank/photos": true}
	h.halves, h.clock = map[string]string{}, time.Now()
	day := time.Date(2026, 12, 28, 2, 0, 3, 0, time.Local)
	both := []copies.HeldCopy{{Name: newer, Created: day, Size: 5000}, {Name: older, Created: day.AddDate(0, 0, -1), Size: 4000}}
	l.held = copies.Held{Datasets: []copies.HeldDataset{
		{Name: "documents", Dataset: there + "/documents", Encrypted: true, Copies: both[:1]},
		{Name: "photos", Dataset: there + "/photos", Source: "tank/photos", Copies: both},
		{Name: "photos/raw", Dataset: there + "/photos/raw", Source: "tank/photos/raw", Copies: both[1:]},
	}}
	backWait = time.Millisecond
	return m, h, l
}

func bring(t *testing.T, m *Manager, h *linkedHost, l *fakeLink, q BackRequest) (string, error) {
	t.Helper()
	pl, err := m.PlanBack(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	var log []string
	err = RunBack(context.Background(), h, l, pl.System, pl.From(), pl.As, func(s string) { log = append(log, s) })
	return strings.Join(log, "\n"), err
}

func TestBringBack(t *testing.T) {
	m, h, l := backRig(t)
	ctx := context.Background()
	pl, err := m.PlanBack(ctx, BackRequest{Plan: "offsite"})
	if err != nil {
		t.Fatal(err)
	}
	if pl.As != "tank/photos-from-backup-02" || !pl.Newest || pl.Copy != newer || pl.Size != 5000 || pl.Resumes || len(pl.Parts) != 1 {
		t.Errorf("%+v", pl)
	}
	if want := "pkr replication bring-back offsite --dataset tank/photos --as tank/photos-from-backup-02"; pl.Pkr != want {
		t.Errorf("%s", pl.Pkr)
	}
	log, err := bring(t, m, h, l, BackRequest{Plan: "offsite"})
	if err != nil || !strings.Contains(log, "$ zfs mount -R tank/photos-from-backup-02") || !strings.Contains(log, ResultLine+"Brought back photos from backup-02 as tank/photos-from-backup-02") {
		t.Fatalf("%v\n%s", err, log)
	}
	if h.here["tank/photos"] != nil || len(h.here[pl.As]) != 1 {
		t.Errorf("here %v", h.here)
	}
	// it's there now: never over it
	if _, err := m.PlanBack(ctx, BackRequest{Plan: "offsite"}); err == nil || !strings.Contains(err.Error(), "brought back already") {
		t.Errorf("%v", err)
	}
	for _, c := range h.calls {
		if strings.Contains(c, "destroy") || strings.Contains(c, "receive") && strings.Contains(c, "-F") {
			t.Errorf("ran %s", c)
		}
	}
	// an older one brings what's inside it, and says so in its commands
	pl, err = m.PlanBack(ctx, BackRequest{Plan: "offsite", Copy: older, As: "tank/old"})
	if err != nil || len(pl.Parts) != 2 || pl.Parts[1].As != "tank/old/raw" || pl.Newest || !strings.Contains(pl.Pkr, "--snapshot "+older) {
		t.Fatalf("%+v %v", pl, err)
	}
}

// A NAS that was reinstalled has no plan: the linked system and the name
// there are enough. An encrypted one arrives locked.
func TestBringBackWithoutAPlan(t *testing.T) {
	m, h, l := backRig(t)
	if err := m.Store.SaveBackups(config.Backups{}); err != nil {
		t.Fatal(err)
	}
	log, err := bring(t, m, h, l, BackRequest{System: "backup-02", Dataset: "documents", As: "tank/documents"})
	if err != nil || strings.Contains(log, "mount -R") || !strings.Contains(log, "It's locked") {
		t.Fatalf("%v\n%s", err, log)
	}
	in := l.in
	l.in.Allowed, l.in.Waits, l.in.Reason = false, true, "Waits for its admin."
	if v, err := m.Held(context.Background()); err != nil || len(v.Systems) != 1 || v.Systems[0].OK || !v.Systems[0].Waits || v.Systems[0].Reason == "" {
		t.Errorf("waiting: %+v %v", v, err)
	}
	l.in = in
	v, err := m.Held(context.Background())
	if err != nil || len(v.Systems) != 1 || !v.Systems[0].OK || len(v.Systems[0].Datasets) != 3 || v.Systems[0].Datasets[0].Plan != "" || len(v.Pools) != 2 {
		t.Errorf("%+v %v", v, err)
	}
}

// A lost connection is tried again from where it stopped; after the job
// ended, asking again goes on too.
func TestBringBackGoesOn(t *testing.T) {
	m, h, l := backRig(t)
	h.lose = 2
	log, err := bring(t, m, h, l, BackRequest{Plan: "offsite", Copy: older, As: "tank/old"})
	if err != nil || !h.resumed || strings.Count(log, "Trying again") != 2 || strings.Contains(log, "12:00:00") {
		t.Fatalf("%v\n%s", err, log)
	}
	m, h, l = backRig(t)
	h.lose = backTries
	if _, err = bring(t, m, h, l, BackRequest{Plan: "offsite", Copy: older, As: "tank/old"}); err == nil || !strings.Contains(err.Error(), "bringing it back again goes on from there") {
		t.Fatalf("%v", err)
	}
	pl, err := m.PlanBack(context.Background(), BackRequest{Plan: "offsite", Copy: older, As: "tank/old"})
	if err != nil || !pl.Resumes {
		t.Fatalf("%+v %v", pl, err)
	}
	// another copy into that half: refused
	if _, err := m.PlanBack(context.Background(), BackRequest{Plan: "offsite", As: "tank/old"}); err == nil || !strings.Contains(err.Error(), "part of another copy") {
		t.Errorf("%v", err)
	}
	if log, err := bring(t, m, h, l, BackRequest{Plan: "offsite", Copy: older, As: "tank/old"}); err != nil || len(h.here["tank/old/raw"]) != 1 {
		t.Errorf("%v\n%s", err, log)
	}
}

func TestBringBackRefuses(t *testing.T) {
	old := errors.New("backup-02 needs Packrat 1.12.1 or newer to send copies back (it has 1.12.0): update it first")
	for name, c := range map[string]struct {
		q      BackRequest
		change func(*Manager, *linkedHost, *fakeLink)
		want   string
	}{
		"exists":        {BackRequest{Plan: "offsite", As: "tank/photos"}, nil, "exists already"},
		"the pool":      {BackRequest{Plan: "offsite", As: "tank"}, nil, "isn't a dataset name"},
		"no such pool":  {BackRequest{Plan: "offsite", As: "other/x"}, nil, "no ZFS pool other"},
		"no parent":     {BackRequest{Plan: "offsite", As: "tank/a/b"}, nil, "tank/a doesn't exist"},
		"others' place": {BackRequest{Plan: "offsite", As: "tank/replicas/x"}, nil, "linked systems store here"},
		"too small":     {BackRequest{Plan: "offsite", As: "vault/x"}, nil, "vault has 10 B free"},
		"no such copy":  {BackRequest{Plan: "offsite", Copy: "packrat-repl-offsite-20200101-000000"}, nil, "has no copy"},
		"no dataset":    {BackRequest{System: "backup-02", Dataset: "music"}, nil, "has no copies of music"},
		"no system":     {BackRequest{System: "other", Dataset: "photos"}, nil, "no linked system named other"},
		"nothing":       {BackRequest{}, nil, "choose the linked system"},
		"old Packrat":   {BackRequest{Plan: "offsite"}, func(_ *Manager, _ *linkedHost, l *fakeLink) { l.heldErr = old }, "needs Packrat 1.12.1"},
		"ssh is off":    {BackRequest{Plan: "offsite"}, func(_ *Manager, h *linkedHost, _ *fakeLink) { h.scan = "" }, "SSH doesn't answer"},
		"another host": {BackRequest{Plan: "offsite"}, func(m *Manager, _ *linkedHost, _ *fakeLink) {
			m.Store.SaveBackups(config.Backups{Replication: []config.ReplicationPlan{photos("ssh")}}) //nolint:errcheck
		}, "from linked systems only"},
	} {
		m, h, l := backRig(t)
		if c.change != nil {
			c.change(m, h, l)
		}
		if _, err := m.PlanBack(context.Background(), c.q); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// the dataset the copy was made of has the same snapshot, and misses
	// one inside it: still never received into
	m, h, l := backRig(t)
	h.here["tank/photos"] = []snapAt{{older, h.clock}}
	if pl, err := m.PlanBack(context.Background(), BackRequest{Plan: "offsite", Copy: older, As: "tank/photos"}); err == nil || !strings.Contains(err.Error(), "exists already") {
		t.Errorf("into the live one: %+v %v", pl, err)
	}
	// the copy went between the review and the run
	m, h, l = backRig(t)
	pl, _ := m.PlanBack(context.Background(), BackRequest{Plan: "offsite"})
	l.held.Datasets[1].Copies = l.held.Datasets[1].Copies[1:]
	if err := RunBack(context.Background(), h, l, pl.System, pl.From(), pl.As, func(string) {}); err == nil || !strings.Contains(err.Error(), "no longer has this copy") {
		t.Errorf("%v", err)
	}
	if slices.ContainsFunc(h.calls, func(c string) bool { return strings.Contains(c, "receive") }) {
		t.Error("something was sent")
	}
}

func TestRunSpeed(t *testing.T) {
	for r, want := range map[string]int64{
		"Replicated tank/photos to backup-02 (linked) · x: 1.0 GiB sent (snapshot s)": 1 << 30 / 100,
		"Replicated tank/photos to x: 5.0 MiB sent (snapshot s)":                      0,
		"Replicated nothing": 0,
	} {
		if got := RunSpeed(r, 100*time.Second); got != want {
			t.Errorf("%s: %d", r, got)
		}
	}
}
