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
	if p := ForPool(all, "zfs", "tank"); len(p) != 0 {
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
