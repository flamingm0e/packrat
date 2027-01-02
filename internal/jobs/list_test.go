package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/sys"
)

func TestGroup(t *testing.T) {
	for _, c := range []struct {
		j    Job
		want string
	}{
		{Job{Kind: "scrub"}, "storage"}, {Job{Kind: "smart", Task: "smart-long"}, "storage"},
		{Job{Kind: "snapshot"}, "backups"}, {Job{Kind: "backup", Pool: "restic-family"}, "backups"},
		{Job{Kind: "rsync"}, "sync"}, {Job{Kind: "update"}, "system"},
		{Job{Kind: "disk", Task: "install-tools"}, "system"}, {Job{Kind: "disk", Task: "copy-files"}, "files"},
		{Job{Kind: "disk", Task: "replace-disk", PoolName: "vault"}, "disks"},
	} {
		if g := Group(&c.j); g != c.want {
			t.Errorf("%+v: %s, want %s", c.j, g, c.want)
		}
	}
	if f, h := From(&Job{Kind: "disk", Task: "remove-disk", PoolName: "vault"}); f != "Storage › vault" || h != "/storage" {
		t.Errorf("from: %s %s", f, h)
	}
}

func TestFoldRepeats(t *testing.T) {
	t0 := time.Date(2026, 12, 6, 17, 0, 0, 0, time.UTC)
	var in []Coming
	for h := 0; h < 5; h++ {
		in = append(in, Coming{At: t0.Add(time.Duration(h) * time.Hour), Title: "Snapshots · btr"})
	}
	in = append(in, Coming{At: t0.Add(30 * time.Minute), Title: "Scrub · tank"})
	sort.SliceStable(in, func(i, k int) bool { return in[i].At.Before(in[k].At) })
	out := foldRepeats(in)
	if len(out) != 2 || out[0].Title != "Snapshots · btr, then every hour" || out[1].Title != "Scrub · tank" {
		t.Errorf("%+v", out)
	}
}

// #123: an old match is found behind more than 5,000 newer jobs.
func TestSearchOldJob(t *testing.T) {
	st, err := OpenStore(t.TempDir() + "/p.db")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().AddDate(0, -6, 0)
	j := &Job{Kind: "backup", Task: "backup", Pool: "restic-family", PoolName: "family", Title: "Backup · family-cloud", State: Done, Due: old, Finished: &old}
	if err := st.Save(j); err != nil {
		t.Fatal(err)
	}
	tx, _ := st.db.Begin()
	for i := 0; i < 5001; i++ {
		f := time.Now().Add(-time.Duration(i) * time.Minute)
		b, _ := json.Marshal(&Job{Kind: "scrub", Title: "Scrub · tank", State: Done, Due: f, Finished: &f})
		if _, err := tx.Exec(`INSERT INTO jobs(state, slot, due, finished, data) VALUES(?,?,?,?,?)`, Done, "", f.Unix(), f.Unix(), string(b)); err != nil {
			t.Fatal(err)
		}
	}
	tx.Commit() //nolint:errcheck
	for _, c := range []struct {
		text string
		keep func(*Job) bool
	}{{"family", nil}, {"", func(j *Job) bool { return Group(j) == "backups" }}, {"FAMILY-cloud", nil}} {
		got, err := st.Search(c.text, "", c.keep, 200)
		if err != nil || len(got) != 1 || got[0].Title != "Backup · family-cloud" {
			t.Errorf("%q: %d found, %v", c.text, len(got), err)
		}
	}
	if got, err := st.Search("", "backups", nil, 200); err != nil || len(got) != 1 {
		t.Errorf("group backups: %d found, %v", len(got), err)
	}
	if got, _ := st.Search("100%", "", nil, 10); len(got) != 0 {
		t.Errorf("%% is a character, not a wildcard: %d", len(got))
	}
}

// A system with nothing scheduled and no jobs: every list is [] in JSON,
// never null (the Jobs page failed reading null's length).
func TestListEmptyIsNotNull(t *testing.T) {
	st, err := OpenStore(t.TempDir() + "/p.db")
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{Host: &sys.Fake{Dir: "testdata", Commands: map[string]string{}}, Store: st, Config: &config.Store{Dir: t.TempDir()},
		Inventory: func(context.Context) (*inventory.Inventory, error) { return &inventory.Inventory{}, nil }}
	for _, g := range []string{"", "backups"} {
		v, err := r.List(context.Background(), g, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(v)
		for _, k := range []string{`"now":[]`, `"next":[]`, `"history":[]`} {
			if !strings.Contains(string(b), k) {
				t.Errorf("group %q: no %s in %s", g, k, b)
			}
		}
	}
}

// rclone's lines reach the job log as it runs: once each, file lines
// bounded, and the rest counted at the end.
func TestFollowLog(t *testing.T) {
	r := &Runner{Now: func() time.Time { return time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC) }}
	j := &Job{Params: map[string]string{}}
	out := []string{"2026/12/06 12:00:00 INFO  : a.txt: Copied (new)", "2026/12/06 12:00:30 NOTICE:   10 MiB / 100 MiB, 10%, 1 MiB/s, ETA 1m30s"}
	r.followLog(j, "u1", out, false)
	r.followLog(j, "u1", out, false) // nothing new
	out = append(out, "2026/12/06 12:01:00 INFO  : b.txt: Copied (new)", "2026/12/06 12:01:00 INFO+2:   300 MiB / 1000 MiB, 30%, 10 MiB/s, ETA 1m9s")
	r.followLog(j, "u1", out, false)
	got := strings.Join(j.Log, "\n")
	if strings.Count(got, "a.txt") != 1 || strings.Count(got, "b.txt") != 1 || !strings.Contains(got, "progress: 10 MiB / 100 MiB, 10%") || !strings.Contains(got, "progress: 300 MiB") || strings.Contains(got, "INFO+2") || strings.Contains(got, "2026/12/06") {
		t.Errorf("log:\n%s", got)
	}
	// more than maxFileLines files: the rest are counted
	var many []string
	for i := 0; i < maxFileLines+5; i++ {
		many = append(many, fmt.Sprintf("INFO  : f%d: Copied (new)", i))
	}
	j2 := &Job{Params: map[string]string{}}
	r.followLog(j2, "u2", many, true)
	if n := len(j2.Log); n != maxFileLines+1 || !strings.Contains(j2.Log[n-1], "and 5 more file lines") {
		t.Errorf("%d lines, last %q", n, j2.Log[len(j2.Log)-1])
	}
}

func TestLogKeepsHead(t *testing.T) {
	j := &Job{}
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 2500; i++ {
		j.logf(now, fmt.Sprintf("line %d", i))
	}
	if len(j.Log) != 1000 || !strings.HasSuffix(j.Log[0], "line 0") || !strings.HasSuffix(j.Log[29], "line 29") || strings.Count(strings.Join(j.Log, "\n"), "…") != 1 || !strings.HasSuffix(j.Log[999], "line 2499") {
		t.Errorf("%d lines: %q … %q", len(j.Log), j.Log[0], j.Log[len(j.Log)-1])
	}
}

func TestSMARTAttentionByDevice(t *testing.T) {
	st, e := OpenStore(t.TempDir() + "/review.db")
	if e != nil {
		t.Fatal(e)
	}
	defer st.Close()
	now := time.Now()
	r := &Runner{Store: st, Now: func() time.Time { return now }}
	failed := now.Add(-2 * time.Hour)
	ok := now.Add(-time.Hour)
	j := &Job{Params: map[string]string{"dev": "/dev/disk/by-id/test-a"}, Kind: "smart", Task: "smart-short", Disk: "sdb", State: Failed, Outcome: "error", Due: failed, Finished: &failed}
	if e := st.Save(j); e != nil {
		t.Fatal(e)
	}

	for _, dev := range []string{"test-b", "test-a"} {
		if err := st.Save(&Job{Kind: "smart", Task: "smart-short", Disk: "sdc", Params: map[string]string{"dev": "/dev/disk/by-id/" + dev}, State: Done, Outcome: "ok", Due: ok, Finished: &ok}); err != nil {
			t.Fatal(err)
		}
		l := listed(j)
		r.attention(&l, lastOKs{})
		if l.Attention != (dev == "test-b") {
			t.Fatalf("%s attention=%v", dev, l.Attention)
		}
	}
}

// groupSQL finds one group's history in SQL: it must say what Group says,
// for every way a job gets its group.
func TestGroupSQLMatchesGroup(t *testing.T) {
	st, err := OpenStore(t.TempDir() + "/p.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	js := []*Job{
		{Kind: "snapshot", Task: "snapshot", Pool: "snapshot-hourly"}, {Kind: "replication", Task: "replication"},
		{Kind: "backup", Task: "restic", Pool: "restic-family"}, {Kind: "backup", Task: "restic-check", Pool: "restic-repo-b2"},
		{Kind: "scrub", Task: "scrub", Pool: "RESTIC-tank"}, {Kind: "scrub", Task: "scrub", Pool: "resticXtank"}, // not LIKE: the case and "-" count
		{Kind: "rsync", Task: "rsync", Pool: "rsync-laptop"}, {Kind: "update", Task: "security"},
		{Kind: "disk", Task: "copy-files"}, {Kind: "disk", Task: "add"}, {Kind: "disk", Task: "install-tools"},
		{Kind: "scrub", Task: "scrub", Pool: "zfs-tank"}, {Kind: "smart", Task: "smart-short"}, {Kind: "sync", Task: "sync"},
	}
	for _, task := range systemTasks {
		js = append(js, &Job{Kind: "tools", Task: task})
	}
	seen := map[string]bool{}
	for _, j := range js {
		j.State, j.Due, j.Finished = Done, now, &now
		if err := st.Save(j); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := st.db.QueryRow(`SELECT `+groupSQL+` FROM jobs WHERE id=?`, j.ID).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != Group(j) {
			t.Errorf("%s/%s/%s: SQL says %s, Group says %s", j.Kind, j.Task, j.Pool, got, Group(j))
		}
		seen[got] = true
	}
	for _, g := range Groups {
		if !seen[g[0]] {
			t.Errorf("no job of group %s was checked", g[0])
		}
		got, err := st.Search("", g[0], nil, 1000)
		if err != nil {
			t.Fatal(err)
		}
		for _, j := range got {
			if Group(j) != g[0] {
				t.Errorf("Search(%s) found %s", g[0], j.Task)
			}
		}
	}
}

// The Jobs page asks for the last run of a pool's task once per row: those
// lookups read an index, never the whole history, and so does one group's
// history (the page took seconds on a NAS with a year of jobs).
func TestLastRunLookupsUseAnIndex(t *testing.T) {
	st, err := OpenStore(t.TempDir() + "/p.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var seen []string
	groupHistory := `SELECT id,data FROM jobs WHERE state NOT IN ('waiting','running') AND ` + groupSQL + `=? AND ?<>'' ORDER BY finished DESC, id DESC`
	for _, q := range []string{lastFinishedSQL, lastOKSQL, lastSMARTSQL, groupHistory, lastPrunedSQL} {
		rows, err := st.db.Query("EXPLAIN QUERY PLAN "+q, []any{"a", "b"}[:strings.Count(q, "?")]...)
		if err != nil {
			t.Fatal(err)
		}
		plan := ""
		for rows.Next() {
			var a, b, c int
			var d string
			if err := rows.Scan(&a, &b, &c, &d); err != nil {
				t.Fatal(err)
			}
			plan += d + "; "
		}
		rows.Close()
		seen = append(seen, plan)
	}
	for i, plan := range seen {
		if !strings.Contains(plan, "jobs_pool_task") && !strings.Contains(plan, "jobs_smart_dev") && !strings.Contains(plan, "jobs_group") && !strings.Contains(plan, "jobs_pruned") || strings.Contains(plan, "TEMP B-TREE") {
			t.Errorf("lookup %d reads the history without its index: %s", i, plan)
		}
	}
}

// jobs_group is on groupSQL: an index left by a version whose groups were
// different is built again when the database opens.
func TestGroupIndexFollowsGroupSQL(t *testing.T) {
	p := t.TempDir() + "/p.db"
	st, err := OpenStore(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`DROP INDEX jobs_group; CREATE INDEX jobs_group ON jobs(json_extract(data,'$.kind'), finished)`); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if st, err = OpenStore(p); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var have string
	if err := st.db.QueryRow(`SELECT sql FROM sqlite_master WHERE name='jobs_group'`).Scan(&have); err != nil || !strings.Contains(have, groupSQL) {
		t.Errorf("jobs_group is on %q (%v)", have, err)
	}
}

type everyHours struct {
	fakeRestic
	asked *int
}

func (f everyHours) DueCopies(from, to time.Time) ([]SnapshotSlot, error) {
	*f.asked++
	var out []SnapshotSlot
	for plan, n := range map[string]int{"offsite": 6, "weekly": 20} {
		var hit time.Time
		for h := n; h <= 48; h += n {
			if at := time.Date(2026, 12, 4, h, 0, 0, 0, time.UTC); at.After(from) && !at.After(to) {
				hit = at
			}
		}
		if !hit.IsZero() {
			out = append(out, SnapshotSlot{Plan: plan, At: hit})
		}
	}
	return out, nil
}

// #500: second copies are in Coming up, every run of them, and the
// settings are read about once per run.
func TestComingAsksOncePerRun(t *testing.T) {
	g := setup(t)
	g.tick(t, "2026-12-04 00:30")
	asked := 0
	g.r.Restic = everyHours{asked: &asked}
	var got []string
	for _, c := range g.r.coming(context.Background(), 24*time.Hour) {
		if strings.HasPrefix(c.Title, "Copy · ") {
			got = append(got, c.At.UTC().Format("02 15:04")+" "+c.Title)
		}
	}
	if len(got) != 5 || asked > 6 {
		t.Errorf("coming = %q, asked %d times", got, asked)
	}
}
