package jobs

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/platform"
	"packrat/internal/syncs"
	"packrat/internal/sys"
)

type mirror struct{ *syncs.Manager }

func (mirror) Due(time.Time, time.Time) ([]SnapshotSlot, error) { return nil, nil }
func TestManualRcloneRequiresDisplayedRevision(t *testing.T) {
	g := setup(t)
	ctx := context.Background()
	m := &syncs.Manager{Host: g.f, Store: g.r.Config}
	g.r.Syncs = mirror{m}
	cfg := config.Syncs{Rclone: []config.RcloneJob{{Name: "mirror", Enabled: true, Mode: "sync", From: "/tank/docs", To: "backup:docs", Every: "hourly"}}}
	if err := g.r.Config.SaveSyncs(cfg); err != nil {
		t.Fatal(err)
	}
	q := Request{Task: "rsync", Pool: "mirror"}
	p, err := g.r.Prepare(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	ov, err := m.Read(ctx)
	if err != nil || p.Revision == "" || p.Revision != ov.Rclone[0].Revision {
		t.Fatal(err, p)
	}
	if _, err := g.r.Submit(ctx, q, "admin"); err == nil {
		t.Fatal("missing revision accepted")
	}
	q.Revision = p.Revision
	if _, _, err := m.Finished(ctx, p.Params, true, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.r.Submit(ctx, q, "admin"); err == nil {
		t.Fatal("stale dry run accepted")
	}
	live, err := g.r.Prepare(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = live.Revision
	if _, err := g.r.Submit(ctx, q, "admin"); err != nil {
		t.Fatal(err)
	}
}

func TestRecoveryAndInstallCannotBeInterrupted(t *testing.T) {
	for _, s := range []Step{{Kind: "zpool-wait", Pool: "tank"}, {Kind: "md-wait", MD: "md127"}, {Kind: "unit", Cmd: []string{"dnf", "install", "-y", "smartmontools"}}, {Kind: "unit", Cmd: platform.AptInstall("smartmontools")}} {
		g := setup(t)
		ctx := context.Background()
		g.f.OK = []string{"systemd-run "}
		j, err := g.r.SubmitDiskJob(ctx, DiskJob{Task: "replace-disk", Title: "Replace", Pool: "zfs-tank", Disks: []string{"sdi"}, Steps: []Step{s, {Kind: "run", Cmd: []string{"follow-up"}}}}, "admin")
		if err != nil {
			t.Fatal(err)
		}
		g.tick(t, "")
		n := len(g.f.Calls)
		if _, err := g.r.Cancel(ctx, j.ID, "admin"); err == nil || busyNow(g, j.Pool) == "" || len(g.f.Calls) != n {
			t.Fatal(s, err, g.f.Calls[n:])
		}
	}
}

func TestResilverCompletion(t *testing.T) {
	member := "/dev/disk/by-id/wwn-0x123"
	good := "state: ONLINE\nscan: resilvered 10G in 00:00:35 with 0 errors on Tue Dec 15\n wwn-0x123-part1 ONLINE 0 0 0\nerrors: No known data errors"
	if err := resilverResult(good, member); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"", strings.Replace(good, "0 errors", "5 errors", 1), strings.Replace(good, "ONLINE", "DEGRADED", 1), strings.Replace(good, "wwn-0x123", "other", 1), strings.Replace(good, "resilvered", "scrubbed", 1)} {
		if err := resilverResult(s, member); err == nil {
			t.Fatal(s)
		}
	}
}

func TestLegacyZeroIDQuarantined(t *testing.T) {
	p := filepath.Join(t.TempDir(), "jobs.db")
	s, err := OpenStore(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB().Exec(`INSERT INTO jobs(state,due,data) VALUES('waiting',1,'{"state":"waiting","id":0}')`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = OpenStore(p)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if a := must(s.Active()); len(a) != 0 {
		t.Fatal(a)
	}
	if h := must(s.History(1)); len(h) != 1 || h[0].State != Failed || h[0].ID != 1 {
		t.Fatal(h)
	}
}

func TestBridgeUsesNormalGuard(t *testing.T) {
	for _, tc := range []string{"many", "few", "none", "missing"} {
		t.Run(tc, func(t *testing.T) {
			g := setup(t)
			ctx := context.Background()
			diff := "diff-few.txt"
			if tc == "many" {
				diff = "diff-many-removed.txt"
			}
			snapFake(g, diff)
			if tc == "none" {
				g.f.Commands["systemctl show "+sys.JobUnit(1, "diff")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
				g.f.Commands["journalctl -u "+sys.JobUnit(1, "diff")+" -o cat --no-pager -n 2000"] = "empty"
			}
			rec := config.ManagedPool{ID: "snapraid-media", Engine: "snapraid", Name: "media", Maintenance: "packrat", Disks: []config.PoolDisk{{Dir: "/mnt/disks/d1", UUID: "aaaaaaaa-0000-4000-8000-0000000000d1"}, {Dir: "/mnt/parity/1", UUID: "bbbbbbbb-0000-4000-8000-000000000001"}}}
			if err := g.r.Config.SavePool(rec); err != nil {
				t.Fatal(err)
			}
			bridge, err := g.r.SnapRAIDBridge(ctx, "/etc/snapraid.conf")
			if err != nil {
				t.Fatal(err)
			}
			g.f.OK = []string{"systemctl daemon-reload"}
			j, err := g.r.SubmitDiskJob(ctx, DiskJob{Task: "install-tools", Title: "Upgrade", Disks: []string{"system packages"}, Bridge: bridge, Steps: []Step{{Kind: "snapraid-sync"}, {Kind: "run", Cmd: []string{"systemctl", "daemon-reload"}}}}, "admin")
			if err != nil || j.Pool != rec.ID || !slices.Equal(j.Disks, []string{"system packages", "sda", "sdb"}) {
				t.Fatal(err, j)
			}
			g.tick(t, "")
			if tc == "missing" {
				g.f.Commands["findmnt -rn -o TARGET,SOURCE,UUID"] = "empty"
			}
			g.tick(t, "")
			g.tick(t, "")
			got := must(g.r.Get(j.ID))
			success := tc == "few" || tc == "none"
			if (got.State == Done) != success || slices.Contains(g.f.Calls, "systemctl daemon-reload") != success || (got.Params["synced"] == "1") != success {
				t.Fatal(got.State, got.Log)
			}
		})
	}
}

// #381: a manual rsync run carries the job's settings as reviewed; one
// reviewed before deletion was turned on is refused.
func TestManualRsyncRequiresDisplayedRevision(t *testing.T) {
	g := setup(t)
	ctx := context.Background()
	m := &syncs.Manager{Host: g.f, Store: g.r.Config}
	g.r.Syncs = mirror{m}
	job := config.RsyncJob{Name: "pull", Enabled: true, Direction: "pull", Local: "/tank/pull", Remote: config.Remote{Kind: "ssh", Host: "nas2", User: "backup", Paths: []string{"/data"}}, Every: "daily", Time: "02:00"}
	if err := g.r.Config.SaveSyncs(config.Syncs{Rsync: []config.RsyncJob{job}}); err != nil {
		t.Fatal(err)
	}
	ov, err := m.Read(ctx)
	if err != nil || len(ov.Jobs) != 1 || ov.Jobs[0].Revision == "" {
		t.Fatal(err, ov)
	}
	reviewed := ov.Jobs[0].Revision
	q := Request{Task: "rsync", Pool: "pull"}
	if _, err := g.r.Submit(ctx, q, "admin"); err == nil {
		t.Fatal("a run with no revision accepted")
	}
	// deletion turned on after the review
	job.Delete = true
	if err := g.r.Config.SaveSyncs(config.Syncs{Rsync: []config.RsyncJob{job}}); err != nil {
		t.Fatal(err)
	}
	q.Revision = reviewed
	if _, err := g.r.Submit(ctx, q, "admin"); err == nil || !strings.Contains(err.Error(), "needs a review") {
		t.Fatalf("a stale review accepted: %v", err)
	}
	ov, _ = m.Read(ctx)
	q.Revision = ov.Jobs[0].Revision
	if q.Revision == reviewed {
		t.Fatal("the revision didn't change with the settings")
	}
	if _, err := g.r.Submit(ctx, q, "admin"); err != nil {
		t.Fatal(err)
	}
}

func busyNow(g *rig, pool string) string { b, _ := g.r.Busy(pool); return b }
