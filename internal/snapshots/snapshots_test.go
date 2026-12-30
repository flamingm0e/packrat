package snapshots

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Days and hours are counted in local time: the tests use UTC so they
// don't depend on the machine's zone.
func init() { time.Local = time.UTC }

func TestKeeps(t *testing.T) {
	// hourly snapshots for 3 days, newest last
	base := time.Date(2026, 12, 5, 13, 0, 0, 0, time.Local)
	var times []time.Time
	for h := 71; h >= 0; h-- {
		times = append(times, base.Add(-time.Duration(h)*time.Hour))
	}
	count := func(k config.Keep) int {
		n := 0
		for _, b := range Keeps(times, k) {
			if b {
				n++
			}
		}
		return n
	}
	if n := count(config.Keep{Hourly: 24}); n != 24 {
		t.Errorf("24 hourly kept %d", n)
	}
	// the last 24 hours already hold today's and yesterday's newest; the
	// third day adds one
	if n := count(config.Keep{Hourly: 24, Daily: 3}); n != 25 {
		t.Errorf("24 hourly + 3 daily kept %d", n)
	}
	k := Keeps(times, config.Keep{Daily: 1})
	if !k[len(k)-1] || slices.Index(k, true) != len(k)-1 {
		t.Errorf("1 daily keeps only the newest: %v", k)
	}
	if n := count(config.Keep{Frequent: 5}); n != 5 {
		t.Errorf("5 frequent kept %d", n)
	}
}

func TestNext(t *testing.T) {
	at := time.Date(2026, 12, 5, 14, 7, 30, 0, time.Local)
	for every, want := range map[string]string{"15min": "14:15", "hourly": "15:00", "daily": "02:30"} {
		n, ok := Next(config.SnapshotPlan{Every: every, Time: "02:30"}, at)
		if !ok || n.Format("15:04") != want {
			t.Errorf("%s: next = %v", every, n)
		}
	}
	if n, _ := Next(config.SnapshotPlan{Every: "daily", Time: "02:30"}, at); n.Day() != 6 {
		t.Errorf("daily 02:30 after 14:07 is tomorrow: %v", n)
	}
}

func setup(t *testing.T) (*Manager, *sys.Fake) {
	f := &sys.Fake{Dir: "testdata", Exit: map[string]int{},
		Commands: map[string]string{
			"zfs list -H -o name -t filesystem,volume":                                       "datasets.txt",
			"zfs list -H -o name NASPool/photos":                                             "",
			"zfs list -H -o name NASPool/apps":                                               "",
			"zfs list -Hp -t snapshot -o name,creation,used -s creation":                     "photos-snaps.txt",
			"zfs list -Hp -t snapshot -o name,creation,used -s creation -d 1 NASPool/photos": "photos-snaps.txt",
		},
		Files: map[string]string{}, Globs: map[string][]string{}, OK: []string{"zfs destroy ", "zfs snapshot "}}
	m := &Manager{Host: f, Store: &config.Store{Dir: t.TempDir()}, Now: func() time.Time { return time.Date(2026, 12, 5, 14, 0, 30, 0, time.UTC) }}
	return m, f
}

func apply(t *testing.T, m *Manager, q Request) *Plan {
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
	return pl
}

func hourly() config.SnapshotPlan {
	return config.SnapshotPlan{Name: "hourly", Datasets: []string{"NASPool/photos"}, Every: "hourly", Enabled: true, Keep: config.Keep{Hourly: 24, Daily: 7}}
}

func TestTakeAndPrune(t *testing.T) {
	m, f := setup(t)
	pl := apply(t, m, Request{Action: "create", SnapshotPlan: hourly()})
	if pl.Pkr != "pkr snapshot create hourly --datasets NASPool/photos --every hourly --keep hourly=24,daily=7" {
		t.Errorf("pkr = %s", pl.Pkr)
	}
	at := time.Date(2026, 12, 5, 14, 0, 0, 0, time.Local)
	var log []string
	outcome, result, err := m.Take(context.Background(), "hourly", at, func(l string) { log = append(log, l) })
	// 72 hourly snapshots: the last 24 hours and the newest of 2 more days stay
	if err != nil || outcome != "ok" || !strings.Contains(result, "removed 46 old snapshots") {
		t.Fatalf("take = %s %q %v\n%s", outcome, result, err, strings.Join(log, "\n"))
	}
	if !slices.Contains(f.Calls, "zfs snapshot NASPool/photos@"+SnapName("hourly", at)) {
		t.Errorf("calls = %v", f.Calls)
	}
	destroys := 0
	for _, c := range f.Calls {
		if strings.HasPrefix(c, "zfs destroy") {
			destroys++
		}
		if strings.Contains(c, "autosnap") || strings.Contains(c, "before-upgrade") {
			t.Errorf("touched another snapshot: %s", c)
		}
	}
	if destroys != 2 { // batches of 40
		t.Errorf("destroy calls = %d", destroys)
	}
	// the snapshot already there (taken before a restart): prune only
	f.Exit["zfs snapshot NASPool/photos@"+SnapName("hourly", at)] = 1
	f.Commands["zfs snapshot NASPool/photos@"+SnapName("hourly", at)] = ""
	if _, _, err := m.Take(context.Background(), "hourly", at, func(string) {}); err == nil {
		t.Error("a failing snapshot is an error (exit 1 without 'dataset already exists')")
	}
}

func TestOverviewAndValidation(t *testing.T) {
	m, _ := setup(t)
	apply(t, m, Request{Action: "create", SnapshotPlan: hourly()})
	ov, err := m.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	p := ov.Plans[0]
	if p.Count != 72 || len(p.Recent) != 8 || p.Schedule != "Every hour" || p.KeepText != "24 hourly · 7 daily" || p.Next == nil {
		t.Errorf("plan = %+v", p)
	}
	var groups []string
	for _, g := range ov.Others {
		groups = append(groups, g.Prefix)
	}
	if !slices.Equal(groups, []string{"autosnap_", "before-upgrade"}) {
		t.Errorf("others = %v", groups)
	}
	for _, bad := range []config.SnapshotPlan{
		{Name: "Hourly", Datasets: []string{"NASPool/photos"}, Every: "hourly", Keep: config.Keep{Hourly: 1}},
		{Name: "x", Datasets: []string{"NASPool/nope"}, Every: "hourly", Keep: config.Keep{Hourly: 1}},
		{Name: "x", Datasets: []string{"NASPool/photos"}, Every: "weekly", Keep: config.Keep{Hourly: 1}},
		{Name: "x", Datasets: []string{"NASPool/photos"}, Every: "daily", Time: "25:00", Keep: config.Keep{Daily: 1}},
		{Name: "x", Datasets: []string{"NASPool/photos"}, Every: "hourly"},
		{Name: "hourly", Datasets: []string{"NASPool/photos"}, Every: "hourly", Keep: config.Keep{Hourly: 1}},
	} {
		if _, err := m.Plan(context.Background(), Request{Action: "create", SnapshotPlan: bad}); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

// Another tool's schedule covers the pool: the plan waits, or turns it
// off when asked, and deleting the plan turns it back on.
func TestOtherToolTurnedOffAndBack(t *testing.T) {
	m, f := setup(t)
	f.Files["/var/spool/cron/root"] = "crontab"
	q := Request{Action: "create", SnapshotPlan: hourly()}
	pl, err := m.Plan(context.Background(), q)
	if err != nil || len(pl.Warnings) != 1 || !strings.Contains(pl.Warnings[0], "zfs-auto-snapshot") {
		t.Fatalf("plan = %+v %v", pl, err)
	}
	apply(t, m, q)
	if d, err := m.Due(time.Date(2026, 12, 5, 13, 30, 0, 0, time.UTC), time.Date(2026, 12, 5, 14, 30, 0, 0, time.UTC)); err != nil || len(d) != 0 {
		t.Errorf("a waiting plan isn't due: %v", d)
	}
	q = Request{Action: "set", SnapshotPlan: hourly(), DisableOld: true}
	pl = apply(t, m, q)
	cron := f.Written["/var/spool/cron/root"]
	if !strings.Contains(cron, "#packrat-disabled(snapshots-hourly) */15 * * * * /usr/sbin/zfs-auto-snapshot") || len(pl.Files) != 1 || pl.Files[0].Backup == "" {
		t.Fatalf("cron:\n%s\nplan %+v", cron, pl)
	}
	if f.Written[pl.Files[0].Backup] == "" {
		t.Error("no backup of the crontab")
	}
	if d, err := m.Due(time.Date(2026, 12, 5, 13, 30, 0, 0, time.UTC), time.Date(2026, 12, 5, 14, 30, 0, 0, time.UTC)); err != nil || len(d) != 1 || d[0].Plan != "hourly" {
		t.Errorf("due = %v", d)
	}
	apply(t, m, Request{Action: "delete", SnapshotPlan: config.SnapshotPlan{Name: "hourly"}})
	if c := f.Written["/var/spool/cron/root"]; strings.Contains(c, "#packrat-disabled") || !strings.Contains(c, "zfs-auto-snapshot") {
		t.Errorf("cron after delete:\n%s", c)
	}
	if cfg, _ := m.Store.Backups(); len(cfg.Snapshots) != 0 {
		t.Errorf("plans = %+v", cfg)
	}
}

// #262: zfs snapshot is all or nothing. When the name exists on one
// dataset of the plan (added to the plan, run again in the same minute),
// a dataset without it fails the run, and nothing is pruned.
func TestSnapshotClashChecksAll(t *testing.T) {
	m, f := setup(t)
	apply(t, m, Request{Action: "create", SnapshotPlan: hourly()})
	b, _ := m.Store.Backups()
	b.Snapshots[0].Datasets = append(b.Snapshots[0].Datasets, "NASPool/docs")
	m.Store.SaveBackups(b)
	at := time.Date(2026, 12, 5, 14, 0, 0, 0, time.Local)
	snap := SnapName("hourly", at)
	if f.Stderr == nil {
		f.Stderr = map[string]string{}
	}
	if f.Exit == nil {
		f.Exit = map[string]int{}
	}
	take := "zfs snapshot NASPool/photos@" + snap + " NASPool/docs@" + snap
	f.Commands[take], f.Exit[take], f.Stderr[take] = "", 1, "cannot create snapshot 'NASPool/photos@"+snap+"': dataset already exists"
	f.Commands["zfs list -H -o name -t snapshot NASPool/photos@"+snap] = ""
	f.Commands["zfs list -H -o name -t snapshot NASPool/docs@"+snap] = ""
	f.Exit["zfs list -H -o name -t snapshot NASPool/docs@"+snap] = 1
	_, _, err := m.Take(context.Background(), "hourly", at, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "not on NASPool/docs") {
		t.Fatalf("take = %v", err)
	}
	for _, c := range f.Calls {
		if strings.HasPrefix(c, "zfs destroy") {
			t.Fatalf("pruned after a partial snapshot: %s", c)
		}
	}
	// on every dataset: it was taken before a restart, so prune only
	delete(f.Exit, "zfs list -H -o name -t snapshot NASPool/docs@"+snap)
	if _, _, err := m.Take(context.Background(), "hourly", at, func(string) {}); err != nil {
		t.Fatalf("take with the snapshot everywhere: %v", err)
	}
}

func (m *Manager) Take(ctx context.Context, name string, at time.Time, logf func(string)) (string, string, error) {
	_, _, rev, err := m.Commands(name, at)
	if err != nil {
		return "", "", err
	}
	return m.TakeReviewed(ctx, name, rev, at, logf)
}

func TestQueuedSnapshotRejectsChanges(t *testing.T) {
	m, _ := setup(t)
	for _, change := range []func(*config.SnapshotPlan){func(p *config.SnapshotPlan) { p.Datasets = []string{"tank/photos"} }, func(p *config.SnapshotPlan) { p.Keep.Daily = 1 }} {
		p := hourly()
		rev := snapshotRevision(p)
		change(&p)
		if err := m.Store.SaveBackups(config.Backups{Snapshots: []config.SnapshotPlan{p}}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := m.TakeReviewed(context.Background(), p.Name, rev, time.Now(), func(cmd string) { t.Fatal(cmd) }); err == nil || !strings.Contains(err.Error(), "changed") {
			t.Fatal(err)
		}
	}
}

// #367: a snapshot that can't be destroyed doesn't stop the others. A
// dataset whose snapshots can't be listed doesn't stop the next one; after
// a batch fails, its snapshots go one at a time; a busy one is reported
// with the container that has it mounted.
func TestPruneGoesOnPastBusySnapshot(t *testing.T) {
	m, f := setup(t)
	p := hourly()
	p.Datasets = []string{"NASPool/apps", "NASPool/photos"} // apps: no snapshot list
	apply(t, m, Request{Action: "create", SnapshotPlan: p})
	at := time.Date(2026, 12, 5, 14, 0, 0, 0, time.Local)

	// which snapshots the first batch removes
	var log []string
	m.Take(context.Background(), "hourly", at, func(l string) { log = append(log, l) })
	var first []string
	for _, l := range log {
		if s, ok := strings.CutPrefix(l, "$ zfs destroy NASPool/photos@"); ok {
			first = strings.Split(s, ",")
			break
		}
	}
	if len(first) != 40 {
		t.Fatalf("first batch = %d snapshots\n%s", len(first), strings.Join(log, "\n"))
	}

	m, f = setup(t)
	apply(t, m, Request{Action: "create", SnapshotPlan: p})
	stuck := "NASPool/photos@" + first[0]
	f.Stderr = map[string]string{}
	for _, k := range []string{"zfs destroy NASPool/photos@" + strings.Join(first, ","), "zfs destroy " + stuck} {
		f.Commands[k], f.Exit[k], f.Stderr[k] = "", 1, "cannot destroy snapshot "+stuck+": dataset is busy"
	}
	id := strings.Repeat("ab12cd34", 8)
	f.Globs["/proc/[0-9]*/mountinfo"] = []string{"/proc/1/mountinfo", "/proc/4242/mountinfo"}
	f.Written = map[string]string{
		"/proc/1/mountinfo":    "3648 3603 0:43 / /NASPool/photos rw,relatime shared:12 - zfs NASPool/photos rw,xattr\n",
		"/proc/4242/mountinfo": "3648 3603 0:43 / /NASPool/photos ro,relatime - zfs NASPool/photos rw,xattr\n3715 3648 0:128 / /NASPool/photos/.zfs/snapshot/x ro,relatime - zfs " + stuck + " ro,xattr\n",
		"/proc/4242/cgroup":    "0::/system.slice/docker-" + id + ".scope\n",
		"/var/lib/docker/containers/" + id + "/config.v2.json": `{"Name":"/immich_server","ID":"` + id + `"}`,
	}
	log = nil
	outcome, result, err := m.Take(context.Background(), "hourly", at, func(l string) { log = append(log, l) })
	want := "removed 45 old snapshots; couldn't remove 2: NASPool/apps (its snapshots couldn't be listed: "
	if err != nil || outcome != "warn" || !strings.Contains(result, want) ||
		!strings.HasSuffix(result, "; "+stuck+" (dataset is busy: mounted inside the Docker container immich_server (restart it to let go; it's tried again next run))") {
		t.Fatalf("take = %s %q %v\n%s", outcome, result, err, strings.Join(log, "\n"))
	}
	if !slices.Contains(f.Calls, "zfs destroy NASPool/photos@"+first[1]) {
		t.Error("the others in the failed batch weren't removed one at a time")
	}
}

func TestBusyText(t *testing.T) {
	if s := busyText([]string{"this NAS"}); s != "dataset is busy: mounted on this NAS (something has a file open in it); it's tried again next run" {
		t.Error(s)
	}
	if s := busyText([]string{"the process immich, PID 7"}); s != "dataset is busy: mounted inside the process immich, PID 7" {
		t.Error(s)
	}
	if s := busyText(nil); s != "dataset is busy" {
		t.Error(s)
	}
}

// #377: the hour the clocks repeat (1 November 2026 in Chicago) holds two
// hourly slots. The second takes a snapshot of its own, under its own
// name, instead of finding the first 01:00's and calling it taken; so do
// the 15-minute slots. A real retry of one slot says nothing new was taken.
func TestRepeatedHourTakesItsOwnSnapshot(t *testing.T) {
	chi, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Skip(err)
	}
	defer tz.Use(chi)()
	m, f := setup(t)
	apply(t, m, Request{Action: "create", SnapshotPlan: hourly()})
	first, ok := Next(hourly(), time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC).In(chi))
	second, ok2 := Next(hourly(), first)
	if !ok || !ok2 || first.Format("15:04 MST") != "01:00 CDT" || second.Format("15:04 MST") != "01:00 CST" {
		t.Fatalf("slots = %s, %s", first, second)
	}
	a, b := SnapName("hourly", first), SnapName("hourly", second)
	if a != "packrat-hourly-20261101-0100" || b != "packrat-hourly-20261101-0100b" {
		t.Fatalf("names = %s, %s", a, b)
	}
	if !own("NASPool/photos@"+b, "NASPool/photos", "hourly") || own("NASPool/photos@"+b, "NASPool/photos", "hourl") || !sys.OwnSnapshot(b) {
		t.Error("the repeated hour's snapshot isn't the plan's own")
	}
	q := hourly()
	q.Every = "15min"
	var names []string
	for at, i := first, 0; i < 8; i++ {
		names = append(names, strings.TrimPrefix(SnapName("q", at), "packrat-q-20261101-"))
		at, _ = Next(q, at)
	}
	if got := strings.Join(names, " "); got != "0100 0115 0130 0145 0100b 0115b 0130b 0145b" {
		t.Errorf("15-minute names = %s", got)
	}
	// retention: each of the two 01:00 hours is an hour of its own
	keep := Keeps([]time.Time{first.Add(-time.Hour), first, second, second.Add(time.Hour)}, config.Keep{Hourly: 3})
	if !slices.Equal(keep, []bool{false, true, true, true}) {
		t.Errorf("3 hourly across the change keeps %v", keep)
	}
	// the first 01:00's snapshot is there; the second slot takes its own
	if f.Stderr == nil {
		f.Stderr = map[string]string{}
	}
	if f.Exit == nil {
		f.Exit = map[string]int{}
	}
	ds := strings.Join(hourly().Datasets, " ")
	if len(hourly().Datasets) != 1 {
		t.Fatalf("the fixture plan has %s", ds)
	}
	f.Commands["zfs snapshot "+ds+"@"+b] = ""
	_, res, err := m.Take(context.Background(), "hourly", second, func(string) {})
	if err != nil || !strings.HasPrefix(res, "Took @"+b+" of ") || !slices.Contains(f.Calls, "zfs snapshot "+ds+"@"+b) {
		t.Errorf("the second 01:00 = %q %v", res, err)
	}
	// the same slot again (a restart): nothing new, and it says so
	again := "zfs snapshot " + ds + "@" + a
	f.Commands[again], f.Exit[again], f.Stderr[again] = "", 1, "cannot create snapshot '"+ds+"@"+a+"': dataset already exists"
	f.Commands["zfs list -H -o name -t snapshot "+ds+"@"+a] = ""
	_, res, err = m.Take(context.Background(), "hourly", first, func(string) {})
	if err != nil || strings.HasPrefix(res, "Took") || !strings.Contains(res, "@"+a+" of "+ds+" was there already") {
		t.Errorf("a retry = %q %v", res, err)
	}
}

// What the page shows as a plan's revision is what a run compares (#388),
// for a ZFS and for a Btrfs plan.
func TestOverviewRevisions(t *testing.T) {
	m, _ := setup(t)
	if err := m.Store.SaveBackups(config.Backups{Snapshots: []config.SnapshotPlan{
		{Name: "zfs", Datasets: []string{"tank/photos"}, Every: "hourly"},
		{Name: "btrfs", Subvolumes: []string{"fast/photos"}, Every: "hourly"}}}); err != nil {
		t.Fatal(err)
	}
	ov, err := m.Read(context.Background())
	if err != nil || len(ov.Plans) != 2 {
		t.Fatalf("%+v %v", ov, err)
	}
	for _, p := range ov.Plans {
		c, err := m.plan(p.Name)
		if err != nil || p.Revision == "" || p.Revision != snapshotRevision(c) {
			t.Errorf("%s: shown %q, compared %q (%v)", p.Name, p.Revision, snapshotRevision(c), err)
		}
	}
}

// Hourly is on the local hour, also in zones half or a quarter of an hour
// off UTC (#441), and an hour the clocks repeat has a slot each time.
func TestNextOnTheLocalHour(t *testing.T) {
	for _, tc := range []struct{ zone, every, from, want string }{
		{"Asia/Kolkata", "hourly", "2026-10-25T00:05:00+05:30", "01:00+0530 02:00+0530"},
		{"Asia/Kolkata", "15min", "2026-10-25T00:05:00+05:30", "00:15+0530 00:30+0530"},
		{"Asia/Kathmandu", "hourly", "2026-10-25T00:59:59+05:45", "01:00+0545 02:00+0545"},
		{"UTC", "hourly", "2026-10-25T01:00:00Z", "02:00+0000 03:00+0000"},
		{"America/Chicago", "hourly", "2026-11-01T00:30:00-05:00", "01:00-0500 01:00-0600 02:00-0600"},
		{"America/Chicago", "hourly", "2026-03-08T01:30:00-06:00", "03:00-0500 04:00-0500"},
		{"America/St_Johns", "hourly", "2026-11-01T00:30:00-02:30", "01:00-0230 01:00-0330 02:00-0330"},
		// half an hour back at 02:00, half an hour on at 02:00
		{"Australia/Lord_Howe", "hourly", "2026-04-05T00:30:00+11:00", "01:00+1100 02:00+1030 03:00+1030"},
		{"Australia/Lord_Howe", "hourly", "2026-10-04T01:30:00+10:30", "03:00+1100 04:00+1100"},
	} {
		l, err := time.LoadLocation(tc.zone)
		if err != nil {
			t.Fatal(err)
		}
		at, _ := time.Parse(time.RFC3339, tc.from)
		at = at.In(l)
		var got []string
		for range strings.Fields(tc.want) {
			n, ok := Next(config.SnapshotPlan{Every: tc.every}, at)
			if !ok || !n.After(at) {
				t.Fatalf("%s: %v after %v", tc.zone, n, at)
			}
			got, at = append(got, n.Format("15:04-0700")), n
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("%s %s from %s: %v, want %s", tc.zone, tc.every, tc.from, got, tc.want)
		}
	}
}
