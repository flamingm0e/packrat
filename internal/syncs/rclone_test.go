package syncs

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/sys"
)

func TestRcloneJobs(t *testing.T) {
	m, _ := setup(t)
	m.RemoteNames = func(context.Context) []string { return []string{"b2-backup", "gdrive"} }
	ctx := context.Background()
	q := Request{Action: "create", Rclone: &config.RcloneJob{Name: "photos-offsite", Mode: "sync", From: "/NASPool/photos", To: "b2-backup:nas-photos",
		Every: "daily", Time: "02:30", Enabled: true, BWLimit: "20M", Excludes: []string{"*.tmp"}, Flags: []string{"--fast-list"}}}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(pl.Commands, "\n"), "rclone sync /NASPool/photos b2-backup:nas-photos --dry-run") || !strings.Contains(strings.Join(pl.Notes, " "), "dry run") {
		t.Errorf("plan = %+v", pl)
	}
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q); err != nil || !res.OK {
		t.Fatalf("apply = %+v %v", res, err)
	}
	// the first run is a dry run; every command passes the allowlist
	title, _, params, err := m.Prepare("photos-offsite", time.Now())
	if err != nil || !strings.HasSuffix(title, "(dry run)") || params["first"] != "1" || params["tool"] != "rclone" {
		t.Fatalf("prepare = %q %v %v", title, params, err)
	}
	cmd, _ := m.Command(params)
	if !sys.RcloneJobArgs(cmd[1:]) || !strings.Contains(strings.Join(cmd, " "), "--dry-run") {
		t.Errorf("first command %v not allowed", cmd)
	}
	if _, res, err := m.Finished(ctx, params, true, func(string) {}); err != nil || !strings.HasPrefix(res, "Dry run done") {
		t.Errorf("finished = %q %v", res, err)
	}
	_, _, params, _ = m.Prepare("photos-offsite", time.Now())
	cmd, _ = m.Command(params)
	if params["first"] != "" || !sys.RcloneJobArgs(cmd[1:]) || !strings.Contains(strings.Join(cmd, " "), "--max-delete 50") || strings.Contains(strings.Join(cmd, " "), "--dry-run") {
		t.Errorf("later command %v", cmd)
	}
	ov, _ := m.Read(ctx)
	if len(ov.Rclone) != 1 || !ov.Rclone[0].Checked || !strings.Contains(ov.Rclone[0].Schedule, "stops past 50 deletions") {
		t.Errorf("view = %+v", ov.Rclone)
	}
	if due, err := m.Due(time.Date(2026, 12, 6, 2, 0, 0, 0, time.Local), time.Date(2026, 12, 6, 3, 0, 0, 0, time.Local)); err != nil || len(due) != 1 {
		t.Error("not due at 02:30")
	}
	for _, bad := range []config.RcloneJob{
		{Name: "a", Mode: "copy", From: "/NASPool/a", To: "/NASPool/b", Every: "manual"},  // pool to pool
		{Name: "a", Mode: "copy", From: "/NASPool/a", To: "nope:x", Every: "manual"},      // unknown remote
		{Name: "a", Mode: "move", From: "/NASPool/a", To: "gdrive:x", Every: "manual"},    // mode
		{Name: "a", Mode: "copy", From: "/etc", To: "gdrive:x", Every: "manual"},          // system folder
		{Name: "a", Mode: "copy", From: "/NASPool/a", To: "gdrive:../x", Every: "manual"}, // ..
		{Name: "a", Mode: "copy", From: "/NASPool/a", To: "gdrive:x", Every: "manual", Flags: []string{"--config=/tmp/x"}},
		{Name: "a", Mode: "copy", From: "/NASPool/a", To: "gdrive:x", Every: "manual", BWLimit: "lots"},
		{Name: "photos-offsite", Mode: "copy", From: "/NASPool/a", To: "gdrive:x", Every: "manual"}, // exists
	} {
		b := bad
		if _, err := m.Plan(ctx, Request{Action: "create", Rclone: &b}); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	// bisync: the first run resyncs
	q2 := Request{Action: "create", Rclone: &config.RcloneJob{Name: "phone", Mode: "bisync", From: "gdrive:Phone", To: "/NASPool/phone", Every: "hourly", Enabled: true}}
	pl2, _ := m.Plan(ctx, q2)
	q2.Revision = pl2.Revision
	m.Apply(ctx, q2)
	_, _, p2, _ := m.Prepare("phone", time.Now())
	c2, _ := m.Command(p2)
	if !strings.Contains(strings.Join(c2, " "), "--resync") || !sys.RcloneJobArgs(c2[1:]) {
		t.Errorf("bisync first = %v", c2)
	}
	// #118: an edit while a run is queued or running
	edit := func(to string) {
		t.Helper()
		ov, _ := m.Read(ctx)
		var j config.RcloneJob
		for _, x := range ov.Rclone {
			if x.Name == "photos-offsite" {
				j = x.RcloneJob
			}
		}
		j.To = to
		q := Request{Action: "set", Rclone: &j}
		pl, err := m.Plan(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		q.Revision = pl.Revision
		if r, err := m.Apply(ctx, q); err != nil || !r.OK {
			t.Fatalf("edit: %v %+v", err, r)
		}
	}
	checked := func() bool {
		ov, _ := m.Read(ctx)
		for _, x := range ov.Rclone {
			if x.Name == "photos-offsite" {
				return x.Checked
			}
		}
		return false
	}
	// a dry run for one destination doesn't approve another
	edit("b2-backup:other")
	_, _, dry, _ := m.Prepare("photos-offsite", time.Now())
	edit("gdrive:photos")
	if _, err := m.Command(dry); err == nil {
		t.Error("a dry run planned for b2-backup:other ran against gdrive:photos")
	}
	m.Finished(ctx, dry, true, func(string) {}) //nolint:errcheck
	if checked() {
		t.Error("the old dry run approved the new destination")
	}
	// a live run queued before an edit doesn't run against the new destination
	_, _, dry2, _ := m.Prepare("photos-offsite", time.Now())
	m.Finished(ctx, dry2, true, func(string) {}) //nolint:errcheck
	_, _, live, _ := m.Prepare("photos-offsite", time.Now())
	if live["first"] != "" || !checked() {
		t.Fatalf("expected a live run after the dry run: %v", live)
	}
	edit("b2-backup:third")
	if _, err := m.Command(live); err == nil {
		t.Error("a live run queued for gdrive:photos ran against b2-backup:third")
	}
	// #286: a live run queued before the destination went away and came
	// back doesn't skip the new dry run, and one queued before a guard or
	// filter edit doesn't run with the new settings
	_, _, dry3, _ := m.Prepare("photos-offsite", time.Now())
	m.Finished(ctx, dry3, true, func(string) {}) //nolint:errcheck
	_, _, live2, _ := m.Prepare("photos-offsite", time.Now())
	edit("b2-backup:fourth")
	edit("b2-backup:third")
	if _, err := m.Command(live2); err == nil {
		t.Error("a live run queued before an end round trip ran without the new dry run")
	}
	_, _, dry4, _ := m.Prepare("photos-offsite", time.Now())
	m.Finished(ctx, dry4, true, func(string) {}) //nolint:errcheck
	_, _, live3, _ := m.Prepare("photos-offsite", time.Now())
	ov, _ = m.Read(ctx)
	for _, x := range ov.Rclone {
		if x.Name == "photos-offsite" {
			j := x.RcloneJob
			j.Guard, j.Excludes = 200, nil
			q := Request{Action: "set", Rclone: &j}
			pl, err := m.Plan(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			q.Revision = pl.Revision
			m.Apply(ctx, q) //nolint:errcheck
		}
	}
	if cmd, err := m.Command(live3); err == nil {
		t.Errorf("a run queued with guard 50 and *.tmp left out ran as %v", cmd)
	}
	if pl, err := m.Plan(ctx, Request{Action: "delete", RsyncJob: config.RsyncJob{Name: "phone"}}); err != nil || pl.Pkr != "pkr sync delete phone" {
		t.Errorf("delete = %+v %v", pl, err)
	}
}

func TestRcloneJobArgsShapes(t *testing.T) {
	ok := append(append([]string{"copy", "/NASPool/a", "b2:x"}, sys.RcloneCopySuffix...), "--transfers", "4")
	if !sys.RcloneJobArgs(ok) {
		t.Error("plain copy refused")
	}
	for _, extra := range [][]string{{"--delete-before"}, {"--max-delete", "5"}, {"--exclude", "--config=/x"}, {"--bwlimit", "1M;rm"}, {"--dry-run"}} {
		a := append(append([]string{}, ok...), extra...)
		if sys.RcloneJobArgs(a) {
			t.Errorf("%v allowed", extra)
		}
	}
}

// A restic plan that runs after an rclone job (#215): the job shows it;
// a new folder warns, or is backed up instead when asked; an edit it can't
// follow (bisync) or a delete sends the plan back to Manual.
func TestRcloneFollowers(t *testing.T) {
	m, _ := setup(t)
	m.RemoteNames = func(context.Context) []string { return []string{"gdrive"} }
	ctx := context.Background()
	job := config.RcloneJob{Name: "gdrive-copy", Mode: "copy", From: "gdrive:", To: "/NASPool/gdrive-copy", Every: "daily", Time: "02:30", Enabled: true}
	if err := m.Store.SaveSyncs(config.Syncs{Rclone: []config.RcloneJob{job}}); err != nil {
		t.Fatal(err)
	}
	plan := config.ResticPlan{Name: "gdrive", Sources: []string{"/NASPool/gdrive-copy", "/NASPool/photos"}, Every: "after", After: "gdrive-copy", Enabled: true,
		Repo: config.Repo{Kind: "b2", Bucket: "b"}, Keep: config.Keep{Daily: 7}}
	if err := m.Store.SaveBackups(config.Backups{Restic: []config.ResticPlan{plan, {Name: "other", Sources: []string{"/NASPool/x"}, Every: "daily", Time: "01:00"}}}); err != nil {
		t.Fatal(err)
	}
	ov, _ := m.Read(ctx)
	if len(ov.Rclone[0].FollowedBy) != 1 || ov.Rclone[0].FollowedBy[0] != "gdrive" {
		t.Errorf("followed by %v", ov.Rclone[0].FollowedBy)
	}
	saved := func() config.ResticPlan {
		b, _ := m.Store.Backups()
		return b.Restic[0]
	}
	apply := func(q Request) *Plan {
		t.Helper()
		pl, err := m.Plan(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		q.Revision = pl.Revision
		if res, err := m.Apply(ctx, q); err != nil || !res.OK {
			t.Fatalf("apply = %+v %v", res, err)
		}
		return pl
	}

	moved := job
	moved.To = "/NASPool/drive"
	pl, err := m.Plan(ctx, Request{Action: "set", Rclone: &moved})
	if err != nil || len(pl.Warnings) != 1 || !strings.Contains(pl.Warnings[0], "still backs up /NASPool/gdrive-copy") || strings.Contains(pl.Pkr, "--backup-new-folder") {
		t.Fatalf("plan = %+v %v", pl, err)
	}
	pl = apply(Request{Action: "set", Rclone: &moved, BackupNewFolder: true})
	if !strings.Contains(strings.Join(pl.Notes, " "), "backs up /NASPool/drive instead of /NASPool/gdrive-copy") || !strings.HasSuffix(pl.Pkr, " --backup-new-folder") {
		t.Errorf("plan = %+v", pl)
	}
	if p := saved(); strings.Join(p.Sources, ",") != "/NASPool/drive,/NASPool/photos" || p.After != "gdrive-copy" {
		t.Errorf("plan after the move = %+v", p)
	}

	two := moved
	two.Mode = "bisync"
	pl = apply(Request{Action: "set", Rclone: &two})
	if len(pl.Warnings) != 1 || !strings.Contains(pl.Warnings[0], "it's a bisync") {
		t.Errorf("warnings = %v", pl.Warnings)
	}
	if p := saved(); p.Every != "manual" || p.After != "" {
		t.Errorf("after bisync = %+v", p)
	}

	// back to a copy, followed again, then deleted
	apply(Request{Action: "set", Rclone: &moved})
	if err := m.Store.UpdateBackups(func(b *config.Backups) (bool, error) {
		b.Restic[0].Every, b.Restic[0].After = "after", "gdrive-copy"
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	pl = apply(Request{Action: "delete", RsyncJob: config.RsyncJob{Name: "gdrive-copy"}})
	if !strings.Contains(strings.Join(pl.Notes, " "), "The restic plan gdrive runs after this job: it goes back to Manual") {
		t.Errorf("notes = %v", pl.Notes)
	}
	if p := saved(); p.Every != "manual" || p.After != "" {
		t.Errorf("after delete = %+v", p)
	}
	if b, _ := m.Store.Backups(); b.Restic[1].Every != "daily" {
		t.Errorf("another plan changed: %+v", b.Restic[1])
	}
}

func TestChangedRcloneRun(t *testing.T) {
	m, _ := setup(t)
	job := config.RcloneJob{Name: "daily", From: "gdrive:", To: "/NASPool/old", Mode: "copy", Enabled: true}
	_, _, params := rclonePrepare(job, time.Now())
	job.To = "/NASPool/new"
	if _, err := m.rcloneFinished(job, params); err == nil {
		t.Error("old run reported success for new destination")
	}
}
func TestProtectFollowerRepository(t *testing.T) {
	m, _ := setup(t)
	j := config.RcloneJob{Name: "daily", From: "gdrive:", To: "/NASPool/old", Mode: "copy", Enabled: true}
	if err := m.Store.SaveSyncs(config.Syncs{Rclone: []config.RcloneJob{j}}); err != nil {
		t.Fatal(err)
	}
	p := config.ResticPlan{Name: "offsite", Every: "after", After: j.Name, Sources: []string{j.To}, Repo: config.Repo{Kind: "local", Path: "/NASPool/new/repo"}}
	if err := m.Store.SaveBackups(config.Backups{Restic: []config.ResticPlan{p}}); err != nil {
		t.Fatal(err)
	}
	j.To = "/NASPool/new"
	if _, err := m.Plan(context.Background(), Request{Action: "set", Rclone: &j, BackupNewFolder: true}); err == nil {
		t.Fatal("moved source over the repository")
	}
}

func TestUnreadableFollowerSettings(t *testing.T) {
	m, _ := setup(t)
	if err := m.Store.SaveSyncs(config.Syncs{Rclone: []config.RcloneJob{{Name: "daily"}}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.Store.Dir+"/backups.toml", []byte("[bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Plan(context.Background(), Request{Action: "delete", RsyncJob: config.RsyncJob{Name: "daily"}}); err == nil {
		t.Fatal("deletion ignored unreadable backup plans")
	}
}

func TestRestoreJobWhenFollowerSaveFails(t *testing.T) {
	m, _ := setup(t)
	original := config.Syncs{Rclone: []config.RcloneJob{{Name: "daily"}}}
	if err := m.Store.SaveSyncs(original); err != nil {
		t.Fatal(err)
	}
	err := m.Store.UpdateLinked(func(cfg config.Syncs, b *config.Backups) (*config.Syncs, bool, error) {
		// Fail the second rename after both files have been read.
		if err := os.Mkdir(m.Store.Dir+"/backups.toml", 0700); err != nil {
			t.Fatal(err)
		}
		return &config.Syncs{}, true, nil
	})
	if err == nil {
		t.Fatal("expected backup write failure")
	}
	got, err := m.Store.Syncs()
	if err != nil || !config.SamePlans(got.Rclone, original.Rclone) {
		t.Fatalf("job lost: %+v %v", got, err)
	}
}

// #254: rsync and rclone jobs share one set of names (runs and deletes
// find a job by name); two jobs with one name, from before, refuse to run.
func TestSharedJobNames(t *testing.T) {
	m, _ := setup(t)
	m.RemoteNames = func(context.Context) []string { return []string{"gdrive"} }
	ctx := context.Background()
	q := Request{Action: "create", Rclone: &config.RcloneJob{Name: "drive", Mode: "copy", From: "gdrive:", To: "/NASPool/drive", Every: "manual"}}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Plan(ctx, Request{Action: "create", RsyncJob: config.RsyncJob{Name: "drive"}}); err == nil || !strings.Contains(err.Error(), "already a sync job called drive") {
		t.Fatalf("rsync create with an rclone job's name: %v", err)
	}
	cfg, _ := m.Store.Syncs()
	j := push()
	j.Name = "drive"
	cfg.Rsync = append(cfg.Rsync, j)
	if err := m.Store.SaveSyncs(cfg); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := m.Prepare("drive", time.Now()); err == nil || !strings.Contains(err.Error(), "both called drive") {
		t.Fatalf("run with two jobs called drive: %v", err)
	}
	if _, err := m.Plan(ctx, Request{Action: "delete", RsyncJob: config.RsyncJob{Name: "drive"}}); err == nil || !strings.Contains(err.Error(), "both called drive") {
		t.Fatalf("delete with two jobs called drive: %v", err)
	}
}

// #255: creating a job with checked/resynced set still starts with the
// safe first run.
func TestNewRcloneJobUnchecked(t *testing.T) {
	m, _ := setup(t)
	m.RemoteNames = func(context.Context) []string { return []string{"b2"} }
	ctx := context.Background()
	q := Request{Action: "create", Rclone: &config.RcloneJob{Name: "off", Mode: "sync", From: "/NASPool/photos", To: "b2:p", Every: "manual", Checked: true, Resynced: true}}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q); err != nil {
		t.Fatal(err)
	}
	if title, _, params, _ := m.Prepare("off", time.Now()); params["first"] != "1" || !strings.HasSuffix(title, "(dry run)") {
		t.Fatalf("first run = %q %v", title, params)
	}
}

// #274: the review's pkr command carries every setting the job saves.
func TestRclonePkrFull(t *testing.T) {
	j := config.RcloneJob{Name: "photos", Mode: "sync", From: "/NASPool/Family Photos", To: "b2:p", Every: "daily", Time: "02:30", Enabled: false,
		Guard: 20, Excludes: []string{"*.tmp", "cache/"}, BWLimit: "20M", Transfers: 8, Flags: []string{"--fast-list"}}
	want := "pkr sync create photos --rclone sync --from '/NASPool/Family Photos' --to b2:p --every daily --at 02:30 --off --guard 20 --exclude '*.tmp,cache/' --bwlimit 20M --transfers 8 --flags --fast-list"
	if got := rclonePkr("create", j); got != want {
		t.Errorf("pkr =\n%s\nwant\n%s", got, want)
	}
}

// #289: pkr sync set keeps what a flag doesn't name, so the set command
// names every setting, a cleared one as its reset.
func TestRclonePkrSetResets(t *testing.T) {
	j := config.RcloneJob{Name: "photos", Mode: "sync", From: "/NASPool/photos", To: "b2:p", Every: "manual", Enabled: true}
	got := rclonePkr("set", j)
	if !strings.HasSuffix(got, "--guard 0 --exclude '' --bwlimit '' --transfers 0 --flags ''") {
		t.Errorf("set = %s", got)
	}
	if strings.Contains(rclonePkr("create", j), "--exclude") {
		t.Error("create names defaults it doesn't need")
	}
}

// #290: a name with spaces around it is saved under the trimmed name.
func TestRcloneNameTrimmed(t *testing.T) {
	m, _ := setup(t)
	m.RemoteNames = func(context.Context) []string { return []string{"gdrive"} }
	ctx := context.Background()
	q := Request{Action: "create", Rclone: &config.RcloneJob{Name: " another ", Mode: "copy", From: "gdrive:docs", To: "/NASPool/docs", Every: "manual", Enabled: true}}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q); err != nil || !res.OK {
		t.Fatalf("apply = %+v %v", res, err)
	}
	if _, ok := m.rcloneJob("another"); !ok || !strings.Contains(pl.Pkr, "create another ") {
		t.Errorf("not saved as another (pkr %s)", pl.Pkr)
	}
}

// A daily job's time is a real HH:MM, on create and on edit (#390: 12:75
// was accepted and ran at 13:15).
func TestRcloneDailyTime(t *testing.T) {
	m, _ := setup(t)
	m.RemoteNames = func(context.Context) []string { return []string{"gdrive"} }
	job := func(at string) *config.RcloneJob {
		return &config.RcloneJob{Name: "docs", Mode: "copy", From: "/NASPool/docs", To: "gdrive:docs", Every: "daily", Time: at}
	}
	plan := func(action, at string) error {
		_, err := m.Plan(context.Background(), Request{Action: action, Rclone: job(at)})
		return err
	}
	check := func(action string) {
		t.Helper()
		for _, bad := range []string{"", "12:75", "24:00", "-1:00", "2:30", "02:30x", "02:30:00"} {
			if err := plan(action, bad); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "need a time") {
				t.Errorf("%s at %q: %v", action, bad, err)
			}
		}
		for _, ok := range []string{"00:00", "02:30", "23:59"} {
			if err := plan(action, ok); err != nil {
				t.Errorf("%s at %q: %v", action, ok, err)
			}
		}
	}
	check("create")
	apply(t, m, Request{Action: "create", Rclone: job("02:30")})
	check("set")
}

// mountAt says what findmnt reports for a folder: a mount's JSON.
func mountAt(t *testing.T, f *sys.Fake, dir, data string) {
	t.Helper()
	name := "mount" + strings.ReplaceAll(dir, "/", "-") + ".json"
	if err := os.WriteFile(f.Dir+"/"+name, []byte(`{"filesystems":[`+data+`]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f.Commands["findmnt -J -T "+dir+" -o TARGET,FSTYPE,UUID,SOURCE,FSROOT"] = name
	f.ModTimes[dir] = time.Time{}
}

const (
	photosFS = `{"target":"/NASPool/photos","fstype":"zfs","uuid":null,"source":"NASPool/photos","fsroot":"/"}`
	otherFS  = `{"target":"/NASPool/photos","fstype":"zfs","uuid":null,"source":"tank/photos","fsroot":"/"}`
	rootFS   = `{"target":"/","fstype":"xfs","uuid":"cccc","source":"/dev/sda3","fsroot":"/"}`
)

// A sync or bisync whose folder here isn't on the filesystem it was saved
// with never starts, dry runs included: rclone would delete the other
// copy to match an empty folder (#386).
func TestRcloneMirrorNeedsItsMount(t *testing.T) {
	for _, c := range []struct {
		mode, from, to string
		blocked        bool
	}{
		{"sync", "/NASPool/photos", "gdrive:photos", true},
		{"bisync", "/NASPool/photos", "gdrive:photos", true},
		{"bisync", "gdrive:photos", "/NASPool/photos", true},
		{"copy", "/NASPool/photos", "gdrive:photos", false}, // deletes nothing
		{"sync", "gdrive:photos", "/NASPool/photos", true},  // it would fill the system disk (#490)
		{"copy", "gdrive:photos", "/NASPool/photos", true},
	} {
		for _, first := range []bool{true, false} {
			m, f := setup(t)
			f.Dir = t.TempDir()
			m.RemoteNames = func(context.Context) []string { return []string{"gdrive"} }
			mountAt(t, f, "/NASPool/photos", photosFS)
			apply(t, m, Request{Action: "create", Rclone: &config.RcloneJob{Name: "p", Mode: c.mode, From: c.from, To: c.to, Every: "hourly", Enabled: true}})
			run := func() map[string]string {
				_, _, p, err := m.Prepare("p", m.now())
				if err != nil {
					t.Fatal(err)
				}
				return p
			}
			p := run()
			if !first {
				if _, _, err := m.Finished(context.Background(), p, true, func(string) {}); err != nil {
					t.Fatal(err)
				}
				p = run()
			}
			if _, err := m.Command(p); err != nil {
				t.Errorf("%s %s first=%v, mounted: %v", c.mode, c.from, first, err)
			}
			for what, data := range map[string]string{"missing": rootFS, "replaced": otherFS, "unverifiable": ""} {
				mountAt(t, f, "/NASPool/photos", data)
				cmd, err := m.Command(p)
				if (err != nil) != c.blocked {
					t.Errorf("%s %s first=%v, %s: %v %v", c.mode, c.from, first, what, cmd, err)
				}
			}
		}
	}
}

// A job saved before its filesystem was recorded gets it recorded on its
// next run, but never the system disk's; edits keep it, and accepting a
// changed one starts over with a dry run (#386).
func TestRcloneMirrorRecordsItsMount(t *testing.T) {
	m, f := setup(t)
	f.Dir = t.TempDir()
	m.RemoteNames = func(context.Context) []string { return []string{"gdrive"} }
	j := config.RcloneJob{Name: "p", Mode: "sync", From: "/NASPool/photos", To: "gdrive:photos", Every: "hourly", Enabled: true, Checked: true}
	if err := m.Store.SaveSyncs(config.Syncs{Rclone: []config.RcloneJob{j}}); err != nil {
		t.Fatal(err)
	}
	saved := func() config.RcloneJob { x, _ := m.rcloneJob("p"); return x }
	_, _, p, _ := m.Prepare("p", m.now())
	mountAt(t, f, "/NASPool/photos", rootFS)
	if _, err := m.Command(p); err == nil || saved().SourceFS != "" {
		t.Errorf("on the system disk: %v, recorded %q", err, saved().SourceFS)
	}
	mountAt(t, f, "/NASPool/photos", photosFS)
	if _, err := m.Command(p); err != nil {
		t.Fatal(err)
	}
	want := "/NASPool/photos|zfs|NASPool/photos|/"
	if s := saved(); s.SourceFS != want || !s.Checked {
		t.Fatalf("recorded = %+v", s)
	}
	set := func(change func(*config.RcloneJob)) *Plan {
		t.Helper()
		k := saved()
		k.SourceFS = "" // never sent by a client
		change(&k)
		pl, _ := apply(t, m, Request{Action: "set", Rclone: &k})
		return pl
	}
	// unmounted: the job can still be paused, and keeps what's recorded
	mountAt(t, f, "/NASPool/photos", rootFS)
	pl := set(func(k *config.RcloneJob) { k.Enabled = false })
	if s := saved(); s.SourceFS != want || !s.Checked || s.Enabled || !strings.Contains(strings.Join(pl.Warnings, " "), "isn't mounted") {
		t.Errorf("paused = %+v %q", s, pl.Warnings)
	}
	delete(f.ModTimes, "/NASPool/photos") // the folder is gone too
	set(func(k *config.RcloneJob) { k.Guard = 20 })
	if s := saved(); s.SourceFS != want || !s.Checked {
		t.Errorf("without the folder = %+v", s)
	}
	mountAt(t, f, "/NASPool/photos", otherFS)
	pl = set(func(k *config.RcloneJob) { k.Enabled = true })
	if s := saved(); s.SourceFS == want || s.Checked || !strings.Contains(strings.Join(pl.Warnings, " "), "changed since") {
		t.Errorf("another filesystem accepted = %+v %q", s, pl.Warnings)
	}
}
