package syncs

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

func init() { time.Local = time.UTC }

func setup(t *testing.T) (*Manager, *sys.Fake) {
	f := &sys.Fake{Dir: "testdata", Exit: map[string]int{},
		Commands: map[string]string{"findmnt -J -T /NASPool/photos -o TARGET,FSTYPE,UUID,SOURCE,FSROOT": "photos-mount.json", "findmnt -J -T /NASPool -o TARGET,FSTYPE,UUID,SOURCE,FSROOT": "pool-mount.json", "ssh-keyscan -p 22 -t ed25519,ecdsa,rsa backup-02": "keyscan.txt"},
		Files:    map[string]string{}, Globs: map[string][]string{},
		ModTimes: map[string]time.Time{"/NASPool/photos": {}, "/NASPool": {}},
		OK:       []string{"mkdir -p -m 700 ", "ssh-keygen ", "mv -T "}}
	m := &Manager{Host: f, Store: &config.Store{Dir: t.TempDir()}, Now: func() time.Time { return time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC) }}
	return m, f
}

func push() config.RsyncJob {
	return config.RsyncJob{Name: "photos", Direction: "push", Local: "/NASPool/photos", Every: "6h", Enabled: true, Delete: true, Excludes: []string{"*.tmp"},
		Remote: config.Remote{Kind: "ssh", Host: "backup-02", User: "backup", Path: "/data/photos"}}
}

func apply(t *testing.T, m *Manager, q Request) (*Plan, *Result) {
	t.Helper()
	pl, err := m.Plan(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	res, err := m.Apply(context.Background(), q)
	if err != nil || !res.OK {
		t.Fatalf("apply = %+v %v", res, err)
	}
	return pl, res
}

// A new host: the plan shows its key; saving needs it confirmed, and the
// key goes to Packrat's known_hosts. The sync key is made once.
func TestPushOverSSH(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	q := Request{Action: "create", RsyncJob: push()}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	fp := "SHA256:" // the ed25519 key's fingerprint
	if len(pl.HostKeys) != 1 || pl.HostKeys[0].Type != "ED25519" || !strings.HasPrefix(pl.HostKeys[0].Fingerprint, fp) || len(pl.Warnings) == 0 {
		t.Fatalf("plan = %+v", pl)
	}
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q); !errors.Is(err, ErrInput) {
		t.Errorf("saving without confirming the host key: %v", err)
	}
	q.TrustKey = pl.HostKeys[0].Fingerprint
	pl, _ = apply(t, m, q)
	if !slices.Contains(pl.Commands, "ssh-keygen -q -t ed25519 -N  -C packrat-sync -f /etc/packrat/keys/sync_ed25519") {
		t.Errorf("commands = %q", pl.Commands)
	}
	if kh := f.Written[sys.SyncKnownHosts]; !strings.HasPrefix(kh, "backup-02 ssh-ed25519 AAAA") {
		t.Errorf("known_hosts = %q", kh)
	}
	if pl.Pkr != "pkr sync create photos --push --local /NASPool/photos --remote backup@backup-02:/data/photos --every 6h --delete --exclude *.tmp" {
		t.Errorf("pkr = %s", pl.Pkr)
	}
	cmd, err := m.Command(map[string]string{"sync": "photos"})
	want := []string{"rsync", "-a", "--info=progress2", "--mkpath", "--delete-after", "--exclude=*.tmp", "-e", sys.SSHCommand(22), "/NASPool/photos/", "backup@backup-02:/data/photos/"}
	if err != nil || !slices.Equal(cmd, want) {
		t.Errorf("command = %q", cmd)
	}
	unit := sys.JobUnitArgs(sys.JobUnit(1, "rsync"), "Packrat job 1: rsync · photos", append([]string{"env"}, cmd...))
	if err := sys.AllowedWrite("systemd-run", unit); err != nil {
		t.Errorf("the allowlist refuses the job's own command: %v", err)
	}
	// once trusted, the host isn't asked about again
	f.Files[sys.SyncKey+".pub"] = "sync.pub"
	q = Request{Action: "set", RsyncJob: push()}
	q.Every = "daily"
	q.Time = "03:00"
	pl, _ = apply(t, m, q)
	if len(pl.HostKeys) != 0 || slices.ContainsFunc(pl.Commands, func(c string) bool { return strings.HasPrefix(c, "ssh-keygen") }) {
		t.Errorf("set = %+v", pl)
	}
}

func TestValidation(t *testing.T) {
	m, _ := setup(t)
	for _, mod := range []func(*config.RsyncJob){
		func(j *config.RsyncJob) { j.Name = "Photos" },
		func(j *config.RsyncJob) { j.Local = "/etc" },
		func(j *config.RsyncJob) { j.Remote.Path = "/data/../etc" },
		func(j *config.RsyncJob) { j.Remote.Path = "/data photos" },
		func(j *config.RsyncJob) { j.Remote.User = "" },
		func(j *config.RsyncJob) { j.Remote.Host = "bad host" },
		func(j *config.RsyncJob) { j.Every = "weekly" },
		func(j *config.RsyncJob) { j.Versions = &config.Keep{Daily: 7} }, // versions are for pulls
		func(j *config.RsyncJob) { j.Direction = "both" },
	} {
		j := push()
		mod(&j)
		if _, err := m.Plan(context.Background(), Request{Action: "create", RsyncJob: j}); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", j, err)
		}
	}
}

// A pull that keeps versions: each run goes to a dated .incomplete folder
// linked to the newest version, is renamed when rsync succeeds, and old
// versions are removed by retention.
func TestPullWithVersions(t *testing.T) {
	m, f := setup(t)
	j := config.RsyncJob{Name: "laptop", Direction: "pull", Local: "/NASPool/backups/laptop", Every: "daily", Time: "02:00", Enabled: true,
		Remote: config.Remote{Kind: "daemon", Host: "laptop", Module: "home", Path: "alex"}, Versions: &config.Keep{Daily: 2}}
	apply(t, m, Request{Action: "create", RsyncJob: j, Password: "s3cret"})
	if f.Written["/etc/packrat/secrets/rsync-laptop"] != "s3cret\n" {
		t.Error("the daemon password goes to the secrets folder")
	}
	pattern := "/NASPool/backups/laptop/[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]-[0-9][0-9][0-9][0-9]/."
	f.Globs[pattern] = []string{"/NASPool/backups/laptop/20261203-0200", "/NASPool/backups/laptop/20261204-0200"}
	at := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	_, cmds, params, err := m.Prepare("laptop", at)
	if err != nil || params["version"] != "/NASPool/backups/laptop/20261205-0200.incomplete" || params["link"] != "/NASPool/backups/laptop/20261204-0200" || len(cmds) != 3 {
		t.Fatalf("prepare = %q %v %v", cmds, params, err)
	}
	cmd, _ := m.Command(params)
	want := []string{"rsync", "-a", "--info=progress2", "--mkpath", "--delete-after", "--link-dest=/NASPool/backups/laptop/20261204-0200", "--password-file=/etc/packrat/secrets/rsync-laptop",
		"rsync://laptop/home/alex/", "/NASPool/backups/laptop/20261205-0200.incomplete/"}
	if !slices.Equal(cmd, want) {
		t.Errorf("command = %q", cmd)
	}
	if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgs(sys.JobUnit(2, "rsync"), "Packrat job 2: rsync · laptop", append([]string{"env"}, cmd...))); err != nil {
		t.Errorf("allowlist: %v", err)
	}
	// after rsync: renamed, and the oldest of three falls out of 2 daily
	f.Globs[pattern] = append(f.Globs[pattern], "/NASPool/backups/laptop/20261205-0200")
	prune, res, err := m.Finished(context.Background(), params, true, func(string) {})
	if err != nil || !slices.Equal(prune, []string{"rm", "-rf", "--one-file-system", "--", "/NASPool/backups/laptop/20261203-0200"}) || !strings.Contains(res, "removed 1 old version") {
		t.Errorf("finished = %q %q %v", prune, res, err)
	}
	// #387: files vanished during the copy: the version is finished, and
	// no older one goes, whatever retention says
	f.Calls = nil
	keptAll, res, err := m.Finished(context.Background(), params, false, func(string) {})
	if err != nil || keptAll != nil || !strings.HasSuffix(res, "20261205-0200; old versions were kept") || len(f.Calls) != 1 || !strings.HasPrefix(f.Calls[0], "mv -T -- ") {
		t.Errorf("incomplete run = %q %q %v %q", keptAll, res, err, f.Calls)
	}
	// #498: what failed runs left is linked to, newest first, never this
	// run's own folder, and goes once a run copied everything
	dir := "/NASPool/backups/laptop/"
	f.Globs[strings.TrimSuffix(pattern, "/.")+".incomplete/."] = []string{dir + "20261204-1400.incomplete", dir + "20261204-1800.incomplete", dir + "20261205-0200.incomplete"}
	cmd, _ = m.Command(params)
	if got := cmd[5:8]; !slices.Equal(got, []string{"--link-dest=" + dir + "20261204-0200", "--link-dest=" + dir + "20261204-1800.incomplete", "--link-dest=" + dir + "20261204-1400.incomplete"}) {
		t.Errorf("links = %q", got)
	}
	if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgs(sys.JobUnit(2, "rsync"), "x", append([]string{"env"}, cmd...))); err != nil {
		t.Errorf("allowlist: %v", err)
	}
	if kept, _, _ := m.Finished(context.Background(), params, false, func(string) {}); kept != nil {
		t.Errorf("removed after an incomplete run: %q", kept)
	}
	prune, res, err = m.Finished(context.Background(), params, true, func(string) {})
	if err != nil || !slices.Equal(prune[4:], []string{dir + "20261203-0200", dir + "20261204-1800.incomplete", dir + "20261204-1400.incomplete"}) || !strings.HasSuffix(res, "removed what 2 failed runs left") {
		t.Errorf("finished = %q %q %v", prune, res, err)
	}
	f.Calls = append(f.Calls[:0], f.Calls[0])
	// the allowlist removes it: it's inside this job's folder (#165)
	if got := m.VersionFolders(); !slices.Equal(got, []string{"/NASPool/backups/laptop"}) {
		t.Errorf("version folders = %v", got)
	}
	sys.SetSyncVersionFolders(m.VersionFolders)
	t.Cleanup(func() { sys.SetSyncVersionFolders(nil) })
	if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgs(sys.JobUnit(2, "prune"), "x", prune)); err != nil {
		t.Errorf("allowlist on the prune: %v", err)
	}
	if !slices.Contains(f.Calls, "mv -T -- /NASPool/backups/laptop/20261205-0200.incomplete /NASPool/backups/laptop/20261205-0200") {
		t.Errorf("calls = %v", f.Calls)
	}
}

// #378: the second 01:00 of the autumn clock change (Chicago, 1 November
// 2026) is a slot of its own, and its version has a folder of its own
// beside the first 01:00's, which it links to and never replaces.
func TestPullWithVersionsWhenClocksGoBack(t *testing.T) {
	chi, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Skip(err)
	}
	defer tz.Use(chi)()
	m, f := setup(t)
	j := config.RsyncJob{Name: "laptop", Direction: "pull", Local: "/NASPool/backups/laptop", Every: "hourly", Enabled: true,
		Remote: config.Remote{Kind: "daemon", Host: "laptop", Module: "home", Path: "alex"}, Versions: &config.Keep{Hourly: 3}}
	apply(t, m, Request{Action: "create", RsyncJob: j})
	dir := "/NASPool/backups/laptop/"
	pattern := dir + "[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]-[0-9][0-9][0-9][0-9]"
	f.Globs[pattern+"/."] = []string{dir + "20261031-2300", dir + "20261101-0000", dir + "20261101-0100"}
	first := time.Date(2026, 11, 1, 6, 0, 0, 0, time.UTC) // 01:00 CDT, done
	due, err := m.Due(first, first.Add(time.Hour))
	if err != nil || len(due) != 1 || !due[0].At.Equal(first.Add(time.Hour)) {
		t.Fatalf("due = %+v %v", due, err)
	}
	_, _, params, err := m.Prepare("laptop", due[0].At)
	if err != nil || params["version"] != dir+"20261101-0100b.incomplete" || params["link"] != dir+"20261101-0100" {
		t.Fatalf("the second 01:00 = %v %v", params, err)
	}
	cmd, _ := m.Command(params)
	if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgs(sys.JobUnit(2, "rsync"), "Packrat job 2: rsync · laptop", append([]string{"env"}, cmd...))); err != nil {
		t.Errorf("allowlist: %v", err)
	}
	// finished: four versions, three kept, the oldest by time goes
	f.Globs[pattern+"b/."] = []string{dir + "20261101-0100b"}
	prune, _, err := m.Finished(context.Background(), params, true, func(string) {})
	if err != nil || !slices.Equal(prune, []string{"rm", "-rf", "--one-file-system", "--", dir + "20261031-2300"}) {
		t.Errorf("pruned = %q %v", prune, err)
	}
	sys.SetSyncVersionFolders(m.VersionFolders)
	t.Cleanup(func() { sys.SetSyncVersionFolders(nil) })
	if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgs(sys.JobUnit(2, "prune"), "x", []string{"rm", "-rf", "--one-file-system", "--", dir + "20261101-0100b"})); err != nil {
		t.Errorf("allowlist on pruning the repeated hour's version: %v", err)
	}
	// 02:00 links to the second 01:00, the newest by time
	_, _, params, err = m.Prepare("laptop", first.Add(2*time.Hour))
	if err != nil || params["version"] != dir+"20261101-0200.incomplete" || params["link"] != dir+"20261101-0100b" {
		t.Errorf("02:00 = %v %v", params, err)
	}
	// the same slot twice is still refused
	if _, _, _, err := m.Prepare("laptop", first.Add(time.Hour)); err == nil || !strings.Contains(err.Error(), "already has a version from this minute") {
		t.Errorf("the second 01:00 again = %v", err)
	}
}

// Turning the daemon password off sticks; leaving it on with no new
// password keeps the saved one (#69).
func TestDaemonPasswordOff(t *testing.T) {
	m, f := setup(t)
	j := config.RsyncJob{Name: "laptop", Direction: "pull", Local: "/NASPool/backups/laptop", Every: "manual", Enabled: true,
		Remote: config.Remote{Kind: "daemon", Host: "laptop", Module: "home"}}
	apply(t, m, Request{Action: "create", RsyncJob: j, Password: "s3cret"})
	f.ModTimes["/etc/packrat/secrets/rsync-laptop"] = time.Time{}
	j.Remote.Password = true
	apply(t, m, Request{Action: "set", RsyncJob: j})
	if cmd, _ := m.Command(map[string]string{"sync": "laptop"}); !slices.Contains(cmd, "--password-file=/etc/packrat/secrets/rsync-laptop") {
		t.Errorf("kept: %q", cmd)
	}
	j.Remote.Password = false
	apply(t, m, Request{Action: "set", RsyncJob: j})
	if cmd, _ := m.Command(map[string]string{"sync": "laptop"}); slices.ContainsFunc(cmd, func(a string) bool { return strings.HasPrefix(a, "--password-file") }) {
		t.Errorf("off: %q", cmd)
	}
	// on again with nothing saved for a new job is refused
	j.Name, j.Remote.Password = "other", true
	if _, err := m.Plan(context.Background(), Request{Action: "create", RsyncJob: j}); !errors.Is(err, ErrInput) {
		t.Errorf("password on, none given: %v", err)
	}
}

// Only the confirmed host key is trusted, not every key the scan returned
// (#41).
func TestTrustOnlyConfirmedKey(t *testing.T) {
	m, f := setup(t)
	f.Commands["ssh-keyscan -p 22 -t ed25519,ecdsa,rsa backup-02"] = "keyscan-two.txt"
	q := Request{Action: "create", RsyncJob: push()}
	pl, err := m.Plan(context.Background(), q)
	if err != nil || len(pl.HostKeys) != 2 {
		t.Fatalf("plan = %+v %v", pl, err)
	}
	q.TrustKey = pl.HostKeys[0].Fingerprint
	apply(t, m, q)
	if kh := f.Written[sys.SyncKnownHosts]; strings.Contains(kh, "ssh-rsa") || !strings.Contains(kh, "ssh-ed25519") {
		t.Errorf("known_hosts = %q", kh)
	}
}

func TestNext(t *testing.T) {
	at := time.Date(2026, 12, 5, 7, 30, 0, 0, time.UTC)
	for every, want := range map[string]string{"hourly": "08:00", "6h": "12:00", "daily": "03:00"} {
		n, ok := Next(config.RsyncJob{Every: every, Time: "03:00"}, at)
		if !ok || n.Format("15:04") != want {
			t.Errorf("%s: %v", every, n)
		}
	}
	if _, ok := Next(config.RsyncJob{Every: "manual"}, at); ok {
		t.Error("manual jobs have no schedule")
	}
}

// A pull of several folders from one machine (owner, 2026-12-08): one run,
// each folder in its own folder of the version, like rsnapshot's backup
// points.
func TestPullSeveralFolders(t *testing.T) {
	m, _ := setup(t)
	j := config.RsyncJob{Name: "laptop", Direction: "pull", Local: "/NASPool/backups/laptop", Every: "daily", Time: "02:00", Enabled: true,
		Remote:   config.Remote{Kind: "ssh", Host: "backup-02", User: "alex", Paths: []string{"/home/alex/docs/", "/etc/nginx"}},
		Versions: &config.Keep{Daily: 7}}
	q := Request{Action: "create", RsyncJob: j}
	pl, err := m.Plan(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.TrustKey = pl.HostKeys[0].Fingerprint
	pl, _ = apply(t, m, q)
	if pl.Pkr != "pkr sync create laptop --pull --local /NASPool/backups/laptop --remote alex@backup-02:/home/alex/docs,/etc/nginx --every daily --at 02:00 --keep daily=7" {
		t.Errorf("pkr = %s", pl.Pkr)
	}
	if !slices.ContainsFunc(pl.Notes, func(n string) bool { return strings.Contains(n, "its own folder in each version: docs, nginx") }) {
		t.Errorf("notes = %q", pl.Notes)
	}
	_, _, params, err := m.Prepare("laptop", time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	cmd, _ := m.Command(params)
	want := []string{"rsync", "-a", "--info=progress2", "--mkpath", "--delete-after", "-e", sys.SSHCommand(22),
		"alex@backup-02:/home/alex/docs", "alex@backup-02:/etc/nginx", "/NASPool/backups/laptop/20261205-0200.incomplete/"}
	if !slices.Equal(cmd, want) {
		t.Errorf("command = %q", cmd)
	}
	if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgs(sys.JobUnit(3, "rsync"), "Packrat job 3: rsync · laptop", append([]string{"env"}, cmd...))); err != nil {
		t.Errorf("allowlist: %v", err)
	}
	// one folder in the list is the job's path
	j.Name, j.Remote.Paths, j.Local = "one", []string{"/home/alex/docs"}, "/NASPool/backups/one" // a folder of its own (#259)
	pl, _ = apply(t, m, Request{Action: "create", RsyncJob: j})
	cfg, _ := m.Store.Syncs()
	if r := cfg.Rsync[1].Remote; r.Path != "/home/alex/docs" || r.Paths != nil {
		t.Errorf("one folder = %+v", r)
	}
	for _, mod := range []func(*config.RsyncJob){
		func(j *config.RsyncJob) { j.Direction, j.Versions = "push", nil },                      // a push copies one folder
		func(j *config.RsyncJob) { j.Remote.Paths = []string{"/a/docs", "/b/docs"} },            // the same folder name twice
		func(j *config.RsyncJob) { j.Remote.Paths = []string{"/a/docs", "/"} },                  // no name
		func(j *config.RsyncJob) { j.Remote.Paths = []string{"/a/docs", "/b/../etc"} },          // ..
		func(j *config.RsyncJob) { j.Remote.Path, j.Remote.Paths = "/x", []string{"/a", "/b"} }, // both
	} {
		j := j
		j.Name, j.Remote.Paths = "bad", []string{"/home/alex/docs", "/etc/nginx"}
		mod(&j)
		if _, err := m.Plan(context.Background(), Request{Action: "create", RsyncJob: j}); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", j.Remote, err)
		}
	}
}

// A job saved while another job's change is applied stays: Apply writes
// only its own job onto syncs.toml as it is then. A change whose own job
// was saved meanwhile is refused (#169).
func TestApplyKeepsOtherJobs(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	other := config.RcloneJob{Name: "offsite", Mode: "copy", From: "/NASPool/photos", To: "b2:photos", Every: "manual"}
	f.OnRun = func(line string) {
		if strings.HasPrefix(line, "ssh-keygen -q -t ed25519") {
			m.Store.UpdateSyncs(func(y *config.Syncs) (bool, error) { //nolint:errcheck
				y.Rclone = append(y.Rclone, other)
				return true, nil
			})
		}
	}
	q := Request{Action: "create", RsyncJob: push()}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.TrustKey = pl.HostKeys[0].Fingerprint
	pl, _ = m.Plan(ctx, q) // reviewed with the key confirmed
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q); err != nil || !res.OK {
		t.Fatalf("apply = %+v %v", res, err)
	}
	y, _ := m.Store.Syncs()
	if len(y.Rsync) != 1 || len(y.Rclone) != 1 || y.Rclone[0].Name != "offsite" {
		t.Errorf("saved = %+v", y)
	}
	// the same name created meanwhile: refused, nothing saved over it
	m.Store.SaveSyncs(config.Syncs{}) //nolint:errcheck
	f.Written = map[string]string{}
	f.OnRun = func(line string) {
		if strings.HasPrefix(line, "ssh-keygen -q -t ed25519") {
			m.Store.UpdateSyncs(func(y *config.Syncs) (bool, error) { //nolint:errcheck
				y.Rclone = append(y.Rclone, config.RcloneJob{Name: "photos", Mode: "copy", From: "/NASPool/photos", To: "b2:x", Every: "manual"})
				return true, nil
			})
		}
	}
	q = Request{Action: "create", RsyncJob: push(), TrustKey: q.TrustKey}
	pl, _ = m.Plan(ctx, q)
	q.Revision = pl.Revision
	res, _ := m.Apply(ctx, q)
	y, _ = m.Store.Syncs()
	if res == nil || res.OK || !strings.Contains(res.Error, "review it again") || len(y.Rsync) != 0 || len(y.Rclone) != 1 {
		t.Errorf("same name meanwhile = %+v, saved %+v", res, y)
	}
}

// #250: a run is bound to the job as it was queued. Edited while it waits,
// it doesn't run; edited during the run, the new version is finished
// where it was made and nothing is pruned by the new settings.
func TestEditedRsyncRun(t *testing.T) {
	m, f := setup(t)
	j := config.RsyncJob{Name: "laptop", Direction: "pull", Local: "/NASPool/backups/laptop", Every: "daily", Time: "02:00", Enabled: true,
		Remote: config.Remote{Kind: "daemon", Host: "laptop", Module: "home", Path: "alex"}, Versions: &config.Keep{Daily: 1}}
	apply(t, m, Request{Action: "create", RsyncJob: j, Password: "s3cret"})
	at := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	_, _, params, err := m.Prepare("laptop", at)
	if err != nil {
		t.Fatal(err)
	}
	// a schedule change isn't a different run
	cfg, _ := m.Store.Syncs()
	cfg.Rsync[0].Time = "03:00"
	m.Store.SaveSyncs(cfg)
	if _, err := m.Command(params); err != nil {
		t.Fatalf("schedule edit refused the run: %v", err)
	}
	// moved to another folder: the queued run doesn't start
	cfg.Rsync[0].Local = "/NASPool/other"
	m.Store.SaveSyncs(cfg)
	if _, err := m.Command(params); err == nil || !strings.Contains(err.Error(), "changed after this run was queued") {
		t.Fatalf("command after the edit: %v", err)
	}
	// ...and if it had started, nothing in the new folder is pruned
	f.Globs["/NASPool/other/[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]-[0-9][0-9][0-9][0-9]/."] = []string{"/NASPool/other/20200101-0000", "/NASPool/other/20200102-0000"}
	prune, res, err := m.Finished(context.Background(), params, true, func(string) {})
	if err != nil || prune != nil || !strings.Contains(res, "changed during the run") {
		t.Fatalf("finished = %q %q %v", prune, res, err)
	}
	if !slices.Contains(f.Calls, "mv -T -- /NASPool/backups/laptop/20261205-0200.incomplete /NASPool/backups/laptop/20261205-0200") {
		t.Errorf("the version wasn't finished where it was made: %v", f.Calls)
	}
}

// #258: a review is of the job as it was: if someone else saves that job
// after it, applying the review saves nothing.
func TestStaleReviewSavesNothing(t *testing.T) {
	m, _ := setup(t)
	ctx := context.Background()
	j := config.RsyncJob{Name: "laptop", Direction: "pull", Local: "/NASPool/backups/laptop", Every: "manual",
		Remote: config.Remote{Kind: "daemon", Host: "laptop", Module: "home", Path: "alex"}}
	apply(t, m, Request{Action: "create", RsyncJob: j})
	j.Excludes = []string{"*.tmp"}
	q := Request{Action: "set", RsyncJob: j}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	// someone else changes the same job meanwhile
	cfg, _ := m.Store.Syncs()
	cfg.Rsync[0].Excludes = []string{"*.iso"}
	m.Store.SaveSyncs(cfg)
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q); err == nil {
		t.Fatal("a stale review overwrote someone else's edit")
	}
	cfg, _ = m.Store.Syncs()
	if !slices.Equal(cfg.Rsync[0].Excludes, []string{"*.iso"}) {
		t.Fatalf("excludes = %q", cfg.Rsync[0].Excludes)
	}
	// a stale delete too
	pl, _ = m.Plan(ctx, Request{Action: "delete", RsyncJob: config.RsyncJob{Name: j.Name}})
	cfg.Rsync[0].Excludes = []string{"*.bak"}
	m.Store.SaveSyncs(cfg)
	if _, err := m.Apply(ctx, Request{Action: "delete", RsyncJob: config.RsyncJob{Name: j.Name}, Revision: pl.Revision}); err == nil {
		t.Fatal("a stale delete removed a job edited after the review")
	}
}

// #259: a job that keeps versions has its folder to itself.
func TestVersionedFolderOwn(t *testing.T) {
	m, _ := setup(t)
	j := config.RsyncJob{Name: "a", Direction: "pull", Local: "/NASPool/backups/laptop", Every: "manual",
		Remote: config.Remote{Kind: "daemon", Host: "laptop", Module: "home", Path: "alex"}, Versions: &config.Keep{Daily: 2}}
	apply(t, m, Request{Action: "create", RsyncJob: j})
	for _, local := range []string{"/NASPool/backups/laptop", "/NASPool/backups", "/NASPool/backups/laptop/sub"} {
		k := j
		k.Name, k.Local, k.Versions = "b", local, nil // even without versions of its own
		if _, err := m.Plan(context.Background(), Request{Action: "create", RsyncJob: k}); err == nil || !strings.Contains(err.Error(), "folder of its own") {
			t.Errorf("%s: %v", local, err)
		}
	}
	k := j
	k.Name, k.Local = "b", "/NASPool/backups/laptop-old" // a lookalike name is another folder
	if _, err := m.Plan(context.Background(), Request{Action: "create", RsyncJob: k}); err != nil {
		t.Errorf("lookalike: %v", err)
	}
}

func TestMirrorRequiresReviewedMount(t *testing.T) {
	m, f := setup(t)
	q := Request{Action: "create", RsyncJob: push()}
	pl, err := m.Plan(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.TrustKey = pl.HostKeys[0].Fingerprint
	apply(t, m, q)
	_, _, p, err := m.Prepare("photos", m.now())
	if err != nil {
		t.Fatal(err)
	}
	f.Dir = t.TempDir()
	for _, data := range []string{
		`{"filesystems":[{"target":"/","fstype":"xfs","uuid":"root"}]}`,
		`{"filesystems":[{"target":"/NASPool","fstype":"zfs","source":"other","fsroot":"/"}]}`,
		`{}`} {
		if err := os.WriteFile(f.Dir+"/photos-mount.json", []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if c, e := m.Command(p); e == nil {
			t.Fatalf("unsafe mirror: %v", c)
		}
	}
}

// noGlob is a host whose folders must not be listed.
type noGlob struct {
	*sys.Fake
	t *testing.T
}

func (h noGlob) Glob(p string) ([]string, error) {
	h.t.Errorf("listed %s: a title must not read a job's folders", p)
	return nil, nil
}

// The Jobs page lists what runs next with Title: it is Prepare's title,
// and it never looks for versions on the job's disks (a sleeping disk
// made the page wait).
func TestTitleReadsNoFolders(t *testing.T) {
	m, f := setup(t)
	versioned := push()
	versioned.Name, versioned.Versions = "laptop", &config.Keep{Daily: 2}
	cfg := config.Syncs{Rsync: []config.RsyncJob{push(), versioned},
		Rclone: []config.RcloneJob{{Name: "mirror", Enabled: true, Mode: "sync", From: "/tank/docs", To: "backup:docs", Every: "hourly"}}}
	if err := m.Store.SaveSyncs(cfg); err != nil {
		t.Fatal(err)
	}
	at := m.Now()
	want := map[string]string{}
	for _, name := range []string{"photos", "laptop", "mirror"} {
		title, _, _, err := m.Prepare(name, at)
		if err != nil {
			t.Fatal(err)
		}
		want[name] = title
	}
	if want["mirror"] != "Sync · mirror (dry run)" {
		t.Errorf("an rclone sync's first run is a dry run: %q", want["mirror"])
	}
	m.Host = noGlob{f, t}
	for name, title := range want {
		if got := m.Title(name); got != title {
			t.Errorf("Title(%s) = %q, Prepare says %q", name, got, title)
		}
	}
	if got := m.Title("gone"); got != "Sync · gone" {
		t.Errorf("Title of no job = %q", got)
	}
}

// A job that stops keeping versions says what becomes of the ones already
// in its folder: a mirror's next run removes them all; otherwise they stay.
func TestVersionsTurnedOff(t *testing.T) {
	m, f := setup(t)
	j := config.RsyncJob{Name: "laptop", Direction: "pull", Local: "/NASPool/backups/laptop", Every: "daily", Time: "02:00", Enabled: true,
		Remote: config.Remote{Kind: "daemon", Host: "laptop", Module: "home", Path: "alex"}, Versions: &config.Keep{Daily: 2}}
	apply(t, m, Request{Action: "create", RsyncJob: j, Password: "s3cret"})
	f.Globs["/NASPool/backups/laptop/[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]-[0-9][0-9][0-9][0-9]/."] = []string{"/NASPool/backups/laptop/20261203-0200/.", "/NASPool/backups/laptop/20261204-0200/."}
	off := j
	off.Versions, off.Delete = nil, true
	pl, err := m.Plan(context.Background(), Request{Action: "set", RsyncJob: off})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(pl.Warnings, func(w string) bool {
		return strings.Contains(w, "holds 2 versions (20261203-0200 to 20261204-0200)") && strings.Contains(w, "next run removes them all")
	}) || strings.Contains(pl.Pkr, "--keep") {
		t.Errorf("a mirror: %+v", pl)
	}
	stays := func(pl *Plan) bool {
		return slices.ContainsFunc(pl.Notes, func(n string) bool { return strings.Contains(n, "they stay, and the job never removes them") }) &&
			!slices.ContainsFunc(pl.Warnings, func(w string) bool { return strings.Contains(w, "removes them all") })
	}
	off.Delete = false
	if pl, _ = m.Plan(context.Background(), Request{Action: "set", RsyncJob: off}); !stays(pl) {
		t.Errorf("not a mirror: %+v %+v", pl.Notes, pl.Warnings)
	}
	// a pull of several folders copies each into the job's folder: its
	// mirroring stays inside them, and the versions stay (as on the
	// owner's NAS, 2026-12-19)
	off.Delete, off.Remote = true, config.Remote{Kind: "daemon", Host: "laptop", Module: "home", Paths: []string{"docs", "music"}}
	if pl, _ = m.Plan(context.Background(), Request{Action: "set", RsyncJob: off}); !stays(pl) {
		t.Errorf("several folders: %+v %+v", pl.Notes, pl.Warnings)
	}
}

// #441: on the local hour in India too, and every 6 hours at 0, 6, 12, 18.
func TestNextOnTheLocalHour(t *testing.T) {
	l, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 25, 0, 5, 0, 0, l)
	for every, want := range map[string]string{"hourly": "01:00", "6h": "06:00"} {
		if n, _ := Next(config.RsyncJob{Every: every}, at); n.Format("15:04") != want {
			t.Errorf("%s: %v", every, n)
		}
	}
}

// A pull whose pool isn't mounted never starts: rsync would make the folder
// on the system disk and fill it (#490).
func TestPullNeedsItsMount(t *testing.T) {
	m, f := setup(t)
	f.Dir = t.TempDir()
	mountAt(t, f, "/NASPool", `{"target":"/NASPool","fstype":"zfs","uuid":null,"source":"NASPool","fsroot":"/"}`)
	mountAt(t, f, "/", rootFS)
	j := config.RsyncJob{Name: "laptop", Direction: "pull", Local: "/NASPool/backups/laptop", Every: "manual", Versions: &config.Keep{Daily: 7},
		Remote: config.Remote{Kind: "daemon", Host: "backup-02", Module: "home"}}
	apply(t, m, Request{Action: "create", RsyncJob: j})
	run := func() error {
		_, _, p, err := m.Prepare("laptop", m.now())
		if err != nil {
			t.Fatal(err)
		}
		if _, err = m.Command(p); err != nil {
			return err
		}
		if s, _ := m.job("laptop"); !rsyncSame(s, p) {
			t.Error("recording the filesystem changed what the run is bound to")
		}
		return nil
	}
	saved := func() string { s, _ := m.job("laptop"); return s.SourceFS }
	const want = "/NASPool|zfs|NASPool|/"
	if err := run(); err != nil || saved() != want {
		t.Fatalf("mounted: %v, recorded %q", err, saved())
	}
	delete(f.ModTimes, "/NASPool") // the pool isn't imported
	if err := run(); err == nil || !strings.Contains(err.Error(), "Nothing was synced") {
		t.Errorf("not mounted: %v", err)
	}
	// a job saved before this check, the same, and recorded once mounted
	if err := m.Store.UpdateSyncs(func(c *config.Syncs) (bool, error) { c.Rsync[0].SourceFS = ""; return true, nil }); err != nil {
		t.Fatal(err)
	}
	if err := run(); err == nil || saved() != "" {
		t.Errorf("nothing recorded, not mounted: %v %q", err, saved())
	}
	f.ModTimes["/NASPool"] = time.Time{}
	if err := run(); err != nil || saved() != want {
		t.Errorf("nothing recorded, mounted: %v %q", err, saved())
	}
}
