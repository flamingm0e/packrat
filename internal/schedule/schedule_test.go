package schedule

import (
	"strings"
	"testing"

	"packrat/internal/sys"
)

// Issue #25 and run-parts scripts (the reference NAS's crontab runs
// run-parts /etc/periodic/daily, …).
func TestDetectSnapRAIDWithConfigAndScripts(t *testing.T) {
	f := &sys.Fake{Dir: "testdata",
		Files: map[string]string{
			"/var/spool/cron/root":                       "crontab",
			"/etc/systemd/system/snapraid-scrub.service": "snapraid-scrub.service",
			"/etc/periodic/daily/snapraid":               "periodic-snapraid",
			"/etc/cron.daily/raid-check":                 "cron-daily-raid",
			"/etc/cron.daily/logrotate":                  "cron-daily-other",
		},
		Globs: map[string][]string{
			"/etc/systemd/system/*.wants/*.timer": {"/etc/systemd/system/timers.target.wants/snapraid-scrub.timer"},
			"/etc/periodic/daily/*":               {"/etc/periodic/daily/snapraid"},
			"/etc/cron.daily/*":                   {"/etc/cron.daily/logrotate", "/etc/cron.daily/raid-check"},
		},
	}
	var got []string
	for _, e := range Detect(f) {
		got = append(got, e.Kind+" "+e.Engine+" "+e.Task+" "+e.File)
	}
	all := strings.Join(got, "\n")
	for _, want := range []string{
		"cron snapraid sync /var/spool/cron/root",
		"timer snapraid scrub snapraid-scrub.timer",
		"script snapraid sync /etc/periodic/daily/snapraid",
		"script mdadm check /etc/cron.daily/raid-check",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in:\n%s", want, all)
		}
	}
	if strings.Contains(all, "logrotate") {
		t.Errorf("unrelated script matched:\n%s", all)
	}
}

// Snapshot schedules (the reference NAS has one, owner 2026-12-05): found
// with their tool and pool, and never treated as a pool's maintenance.
func TestDetectSnapshotTools(t *testing.T) {
	f := &sys.Fake{Dir: "testdata",
		Files: map[string]string{
			"/var/spool/cron/root":                   "crontab-snap",
			"/etc/cron.d/zfs-auto-snapshot":          "cron.d-zfs-auto-snapshot",
			"/usr/lib/systemd/system/sanoid.service": "sanoid.service",
		},
		Globs: map[string][]string{
			"/etc/cron.d/*":                       {"/etc/cron.d/zfs-auto-snapshot"},
			"/etc/systemd/system/*.wants/*.timer": {"/etc/systemd/system/timers.target.wants/sanoid.timer"},
		},
	}
	all := Detect(f)
	var got []string
	for _, e := range Snapshots(all, "tank") {
		got = append(got, e.Kind+" "+e.Tool+" "+e.Pool+" · "+e.What())
	}
	want := "cron zfs snapshot tank · snapshots (zfs snapshot) · tank\ncron zfs-auto-snapshot  · snapshots (zfs-auto-snapshot) · every ZFS pool\ntimer sanoid  · snapshots (sanoid) · every ZFS pool"
	if strings.Join(got, "\n") != want {
		t.Errorf("snapshot schedules:\n%s", strings.Join(got, "\n"))
	}
	if len(Snapshots(all, "other")) != 2 {
		t.Error("tank's own cron line doesn't cover pool other")
	}
	if p := ForPool(all, Target{Engine: "zfs", Name: "tank"}); len(p) != 0 {
		t.Errorf("snapshot tools aren't maintenance: %+v", p)
	}
}

// sanoid.conf says which datasets sanoid snapshots (the reference NAS
// uses sanoid, owner 2026-12-05).
func TestSanoidCovers(t *testing.T) {
	f := &sys.Fake{Dir: "testdata",
		Files: map[string]string{
			"/usr/lib/systemd/system/sanoid.service": "sanoid.service",
			"/etc/sanoid/sanoid.conf":                "sanoid.conf",
		},
		Globs: map[string][]string{"/etc/systemd/system/*.wants/*.timer": {"/etc/systemd/system/timers.target.wants/sanoid.timer"}},
	}
	es := Snapshots(Detect(f), "")
	if len(es) != 1 || es[0].What() != "snapshots (sanoid) · NASPool/photos (+ inside), NASPool/apps" {
		t.Fatalf("entries = %+v", es)
	}
	e := es[0]
	for ds, want := range map[string]bool{"NASPool/photos": true, "NASPool/photos/2026": true, "NASPool/apps": true, "NASPool/apps/x": false,
		"NASPool/backups": false, "NASPool/vm-disk": false, "NASPool/family": false} {
		if e.CoversDataset(ds, false) != want {
			t.Errorf("%s: covered = %v", ds, !want)
		}
	}
	if !e.CoversDataset("NASPool", true) || e.CoversDataset("NASPool", false) {
		t.Error("a recursive plan on NASPool overlaps sanoid's datasets; NASPool alone doesn't")
	}
	if len(Snapshots(Detect(f), "other")) != 0 {
		t.Error("sanoid covers nothing in pool other")
	}
}

func lines(es []Entry) string {
	var got []string
	for _, e := range es {
		got = append(got, strings.TrimSpace(e.Kind+" "+e.Engine+" "+e.Task+" "+e.Pool))
	}
	return strings.Join(got, "\n")
}

// Several pools in one command, and every pool (#442).
func TestDetectSeveralPools(t *testing.T) {
	for text, want := range map[string]string{
		"0 3 * * 0 zpool scrub tank archive":                          "zfs scrub tank,zfs scrub archive",
		"0 4 * * 0 zpool scrub -a":                                    "zfs scrub",
		"0 4 * * 0 /sbin/zpool scrub -w tank archive >/dev/null 2>&1": "zfs scrub tank,zfs scrub archive",
		"zpool scrub tank; zpool scrub cold # both":                   "zfs scrub tank,zfs scrub cold",
		"sh -c 'zpool status tank && exec zpool scrub tank' other":    "zfs scrub tank",
		"zpool trim -r 100M tank sda sdb":                             "zfs trim tank",
		"zpool trim -a":                                               "zfs trim",
		"zpool scrub $p":                                              "",
		"zpool status tank":                                           "",
	} {
		var got []string
		for _, e := range match(text, &sys.Fake{}) {
			got = append(got, strings.TrimSpace(e.Engine+" "+e.Task+" "+e.Pool))
		}
		if strings.Join(got, ",") != want {
			t.Errorf("%s\n  got  %v\n  want %s", text, got, want)
		}
	}
}

// An instance's own service file comes before the template (#440).
func TestTimerInstanceService(t *testing.T) {
	f := &sys.Fake{Dir: "testdata",
		Files: map[string]string{"/etc/systemd/system/weekly@cold.service": "weekly@cold.service"},
		Globs: map[string][]string{"/etc/systemd/system/*.wants/*.timer": {"/etc/systemd/system/timers.target.wants/weekly@cold.timer"}},
	}
	if got := lines(Detect(f)); got != "timer zfs scrub cold" {
		t.Errorf("no template: %q", got)
	}
	f.Files["/etc/systemd/system/weekly@.service"] = "weekly@.service"
	if got := lines(Detect(f)); got != "timer zfs scrub cold" {
		t.Errorf("both: %q", got)
	}
	delete(f.Files, "/etc/systemd/system/weekly@cold.service")
	if got := lines(Detect(f)); got != "timer zfs trim cold" {
		t.Errorf("the template alone: %q", got)
	}
}

// Btrfs scrubs in cron and timers, and the filesystem each is of (#439).
func TestDetectBtrfs(t *testing.T) {
	f := &sys.Fake{Dir: "testdata",
		Files: map[string]string{"/var/spool/cron/root": "crontab-btrfs", "/etc/fstab": "fstab-btrfs",
			"/usr/lib/systemd/system/btrfs-scrub@.service": "btrfs-scrub@.service"},
		Commands: map[string]string{"findmnt -rn -o TARGET,SOURCE,UUID": "findmnt-btrfs"},
		Globs:    map[string][]string{"/etc/systemd/system/*.wants/*.timer": {`/etc/systemd/system/timers.target.wants/btrfs-scrub@mnt-big\x2darray.timer`}},
	}
	all := Detect(f)
	want := "cron btrfs scrub /mnt/media\ncron btrfs scrub /mnt/media/photos\ncron btrfs scrub /dev/sdc1\ncron btrfs scrub /mnt/away\ncron btrfs scrub /mnt/gone\ntimer btrfs scrub /mnt/big-array"
	if got := lines(all); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	for _, tc := range []struct {
		t    Target
		want int
	}{
		{Target{Engine: "btrfs", Name: "media", FSUUID: "aaaa-1", Mount: "/mnt/media"}, 2},
		{Target{Engine: "btrfs", Name: "media", FSUUID: "AAAA-1"}, 2}, // mounted elsewhere
		{Target{Engine: "btrfs", Name: "scratch", FSUUID: "cccc-3"}, 1},
		{Target{Engine: "btrfs", Name: "away", FSUUID: "dddd-4"}, 1},                     // only in fstab
		{Target{Engine: "btrfs", Name: "gone", Mount: "/mnt/gone", FSUUID: "ffff-6"}, 1}, // to be mounted there
		{Target{Engine: "mdadm", Name: "md127", FSUUID: "bbbb-2"}, 1},                    // on an array
		{Target{Engine: "mdadm", Name: "md1", Mount: "/mnt/other"}, 0},                   // an array with something else
		{Target{Engine: "btrfs", Name: "root", FSUUID: "eeee-5", Mount: "/"}, 1},         // what /mnt/gone is on until then
		{Target{Engine: "zfs", Name: "media", Mount: "/mnt/media"}, 0},
	} {
		if got := ForPool(all, tc.t); len(got) != tc.want {
			t.Errorf("%+v: %d entries, want %d: %s", tc.t, len(got), tc.want, lines(got))
		}
	}
}

// A command is read as the shell reads it (#449, #452): Parse's pools and
// folders, "" for none.
func TestQuotes(t *testing.T) {
	for text, want := range map[string]string{
		// #449: an option without its value, and what ended in a quote
		"0 2 * * 0 cmd='zpool scrub -S'":         "",
		"0 2 * * 0 zpool scrub -S":               "",
		`0 2 * * 0 sh -c "btrfs scrub start -c"`: "",
		"cmd='zpool scrub tank'":                 "tank",
		"zpool scrub 'tank' \"archive\"":         "tank,archive",
		"/sbin/zpool scrub tank 2>&1 # don't":    "tank",
		"echo $(date +%F); zpool scrub tank":     "tank",
		"r=$(zpool scrub tank)":                  "tank",
		`r="$(zpool scrub tank)"`:                "tank",
		"zpool scrub ta*":                        "",
		// #452: spaces
		`0 2 * * 0 btrfs scrub start "/mnt/Media Pool"`:                     "/mnt/Media Pool",
		`0 2 * * 0 btrfs scrub start -B '/mnt/Media Pool/'`:                 "/mnt/Media Pool",
		`0 2 * * 0 btrfs scrub start /mnt/Media\ Pool >/dev/null`:           "/mnt/Media Pool",
		`0 2 * * 0 btrfs scrub start /mnt/"Media Pool" && echo ok`:          "/mnt/Media Pool",
		`0 2 * * 0 sh -c "btrfs scrub start '/mnt/Media Pool'"`:             "/mnt/Media Pool",
		`0 2 * * 0 sh -c "btrfs scrub start \"/mnt/Media Pool\"; echo x" y`: "/mnt/Media Pool",
		`0 2 * * 0 sh -c 'btrfs scrub start '\''/mnt/Media Pool'\'' /mnt/x`: "/mnt/Media Pool",
		`0 2 * * 0 btrfs scrub start "/mnt/50\% off"`:                       "/mnt/50% off",
		`0 2 * * 0 btrfs scrub start "/mnt/a;b"`:                            "/mnt/a;b",
		// not known, so not taken for /mnt/Media or /mnt
		`btrfs scrub start "/mnt/Media Pool`: "",
		`btrfs scrub start "/mnt/$POOL"`:     "",
		`btrfs scrub start /mnt/$POOL`:       "",
		`btrfs scrub start /mnt/*`:           "",
		// the first and last lines of a longer quote
		"sh -c 'zpool scrub tank": "tank",
		"zpool scrub tank'":       "tank",
	} {
		var got []string
		for _, e := range Parse(&sys.Fake{}, text) {
			got = append(got, e.Pool)
		}
		if strings.Join(got, ",") != want {
			t.Errorf("%s\n  got  %q\n  want %q", text, got, want)
		}
	}
}

// Two filesystems whose folders start with the same word (#452), also by
// fstab and in a timer's instance name.
func TestSpacesInFolders(t *testing.T) {
	f := &sys.Fake{Dir: "testdata",
		Files: map[string]string{"/var/spool/cron/root": "crontab-spaces", "/etc/fstab": "fstab-spaces",
			"/usr/lib/systemd/system/btrfs-scrub@.service": "btrfs-scrub@.service"},
		Commands: map[string]string{"findmnt -rn -o TARGET,SOURCE,UUID": "findmnt-spaces"},
		Globs:    map[string][]string{"/etc/systemd/system/*.wants/*.timer": {`/etc/systemd/system/timers.target.wants/btrfs-scrub@mnt-Media\x20Pool.timer`}},
	}
	all := Detect(f)
	for id, want := range map[string]string{
		"aaaa-1": "cron btrfs scrub /mnt/Media",
		"bbbb-2": "cron btrfs scrub /mnt/Media Pool\ntimer btrfs scrub /mnt/Media Pool",
		"cccc-3": "cron btrfs scrub /mnt/Media Away",
	} {
		if got := lines(ForPool(all, Target{Engine: "btrfs", Name: "x", FSUUID: id})); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", id, got, want)
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{"cmd='zpool scrub -S'", `btrfs scrub start "/mnt/a b"`, `sh -c "zpool trim -r`, "\\"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) { match(s, &sys.Fake{}) })
}
