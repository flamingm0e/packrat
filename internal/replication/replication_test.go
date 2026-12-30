package replication

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// zfsModel is a tiny ZFS: datasets with their snapshots (oldest first),
// here and on one SSH target, enough for runs. Every command goes through
// the allowlist, as on a real host.
type zfsModel struct {
	here, there map[string][]snapAt
	calls       []string
	clock       time.Time
	failRecv    bool   // receive fails (no space)
	token       string // a resume token on the target
	resumed     bool
	lose        int               // copies coming back that lose their connection first
	live        map[string]bool   // here: written to, not a copy
	halves      map[string]string // here: half a copy → its resume token
}

type snapAt struct {
	name string
	at   time.Time
}

func (z *zfsModel) side(cmd []string) (map[string][]snapAt, []string) {
	if cmd[0] == "ssh" { // after ssh's options, user@host and zfs
		return z.there, cmd[slices.Index(cmd, "zfs")+1:]
	}
	if cmd[0] == "zfs" {
		return z.here, cmd[1:]
	}
	panic(cmd)
}

func (z *zfsModel) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	c := append([]string{name}, args...)
	if sys.Allowed(name, args) != nil && sys.AllowedWrite(name, args) != nil {
		return nil, fmt.Errorf("not allowed: %s", strings.Join(c, " "))
	}
	z.calls = append(z.calls, strings.Join(c, " "))
	m, a := z.side(c)
	last := a[len(a)-1]
	missing := &sys.ExitError{Cmd: name, Code: 1, Stderr: "cannot open '" + last + "': dataset does not exist"}
	switch a[0] {
	case "list":
		snaps, ok := m[last]
		if !ok && !slices.Contains(a, "name,available") {
			return nil, missing
		}
		if slices.Contains(a, "name,available") {
			return []byte("tank\t9000\nvault\t10\n"), nil
		}
		if !slices.Contains(a, "snapshot") {
			return []byte(last + "\n"), nil
		}
		var b strings.Builder
		for _, s := range snaps {
			fmt.Fprintf(&b, "%s@%s\t%d\t%d\n", last, s.name, s.at.Unix(), 4096)
		}
		return []byte(b.String()), nil
	case "get":
		if _, ok := m[last]; !ok {
			return nil, missing
		}
		if slices.Contains(a, "readonly") {
			if z.live[last] {
				return []byte("off\n"), nil
			}
			return []byte("on\n"), nil
		}
		if t := z.halves[last]; t != "" && name == "zfs" {
			return []byte(t + "\n"), nil
		}
		if z.token != "" {
			return []byte(z.token + "\n"), nil
		}
		return []byte("-\n"), nil
	case "snapshot":
		for _, x := range a[1:] {
			if x == "-r" {
				continue
			}
			ds, s, _ := strings.Cut(x, "@")
			m[ds] = append(m[ds], snapAt{s, z.clock})
		}
	case "destroy":
		ds, list, _ := strings.Cut(last, "@")
		for _, s := range strings.Split(list, ",") {
			m[ds] = slices.DeleteFunc(m[ds], func(x snapAt) bool { return x.name == s })
		}
	case "receive":
		if a[1] == "-A" {
			z.token = ""
		}
	}
	return nil, nil
}

func (z *zfsModel) Pipe(_ context.Context, from, to []string, progress func(string)) error {
	for _, c := range [][]string{from, to} {
		if sys.Allowed(c[0], c[1:]) != nil && sys.AllowedWrite(c[0], c[1:]) != nil {
			return fmt.Errorf("not allowed: %s", strings.Join(c, " "))
		}
	}
	z.calls = append(z.calls, strings.Join(from, " ")+" | "+strings.Join(to, " "))
	if from[0] == "ssh" { // a copy comes back
		tgt, what := to[len(to)-1], from[len(from)-1]
		if _, ok := z.here[tgt]; ok && z.halves[tgt] != what {
			return &sys.ExitError{Cmd: "zfs receive", Code: 1, Stderr: "destination exists"}
		}
		if z.lose > 0 {
			z.lose--
			z.here[tgt], z.halves[tgt] = nil, token
			return &sys.ExitError{Cmd: "zfs send on backup-02.lan", Code: 255, Stderr: "size\t5\n12:00:00\t1\tx\nclient_loop: Connection reset"}
		}
		if what == token {
			what = sys.ResumeCopy(token)
			z.resumed = true
		}
		delete(z.halves, tgt)
		_, s, _ := strings.Cut(what, "@")
		z.here[tgt] = []snapAt{{s, z.clock}}
		progress("size\t1048576")
		return nil
	}
	if slices.Contains(from, "-t") {
		z.token, z.resumed = "", true
		return nil
	}
	if z.failRecv {
		return &sys.ExitError{Cmd: "zfs receive", Code: 1, Stderr: "cannot receive new filesystem stream: out of space"}
	}
	progress("size\t1048576")
	progress("12:00:01\t524288\tx")
	m, ra := z.side(to)
	tgt := ra[len(ra)-1]
	ds, s, _ := strings.Cut(from[len(from)-1], "@")
	src := z.here[ds]
	at := src[slices.IndexFunc(src, func(x snapAt) bool { return x.name == s })].at
	if i := slices.Index(from, "-i"); i >= 0 {
		base := strings.TrimPrefix(from[i+1], "@")
		if !slices.ContainsFunc(m[tgt], func(x snapAt) bool { return x.name == base }) {
			return &sys.ExitError{Cmd: "zfs receive", Code: 1, Stderr: "most recent snapshot does not match incremental source"}
		}
	} else if _, ok := m[tgt]; ok {
		return &sys.ExitError{Cmd: "zfs receive", Code: 1, Stderr: "destination exists"}
	}
	m[tgt] = append(m[tgt], snapAt{s, at})
	return nil
}

func (z *zfsModel) ReadFile(string) ([]byte, error)       { return nil, fmt.Errorf("no") }
func (z *zfsModel) ReadHead(string, int) ([]byte, error)  { return nil, fmt.Errorf("no") }
func (z *zfsModel) ReadTail(string, int) ([]byte, error)  { return nil, fmt.Errorf("no") }
func (z *zfsModel) ModTime(string) (time.Time, error)     { return time.Time{}, fmt.Errorf("no") }
func (z *zfsModel) Glob(string) ([]string, error)         { return nil, nil }
func (z *zfsModel) WriteFile(p string, data []byte) error { return nil }

func storeWith(t *testing.T, p config.ReplicationPlan) *config.Store {
	t.Helper()
	st := &config.Store{Dir: t.TempDir()}
	if err := st.SaveBackups(config.Backups{Replication: []config.ReplicationPlan{p}}); err != nil {
		t.Fatal(err)
	}
	return st
}

func photos(kind string) config.ReplicationPlan {
	p := config.ReplicationPlan{Name: "offsite", Datasets: []string{"tank/photos"}, Every: "daily", Time: "02:00", Enabled: true,
		Target: config.ReplTarget{Kind: "local", Dataset: "backup/vault01"}, Keep: config.Keep{Daily: 2}}
	if kind == "ssh" {
		p.Target = config.ReplTarget{Kind: "ssh", User: "root", Host: "backup-02", Dataset: "rpool/vault01"}
	}
	return p
}

// A first run sends everything, the next ones only what changed; here only
// the newest snapshot stays, the target keeps the plan's keep rules.
func TestRunFullThenIncremental(t *testing.T) {
	for _, kind := range []string{"local", "ssh"} {
		t.Run(kind, func(t *testing.T) {
			p := photos(kind)
			z := &zfsModel{here: map[string][]snapAt{"tank/photos": {{"packrat-hourly-20261205-0100", time.Now()}}}, there: map[string][]snapAt{"rpool/vault01": nil}}
			if kind == "local" {
				z.here["backup/vault01"] = nil
				z.there = z.here
			}
			st := storeWith(t, p)
			rev := revision(p)
			tgt := TargetOf(p, "tank/photos")
			var log []string
			out := func(l string) { log = append(log, l) }
			day := time.Date(2026, 12, 5, 2, 0, 0, 0, time.Local)
			for d := 0; d < 4; d++ {
				z.clock = day.AddDate(0, 0, d)
				if err := Run(context.Background(), z, st, nil, nil, "offsite", rev, z.clock, out); err != nil {
					t.Fatalf("run %d: %v\n%s", d, err, strings.Join(log, "\n"))
				}
			}
			sends := 0
			for _, c := range z.calls {
				if strings.Contains(c, " | ") {
					sends++
					send, _, _ := strings.Cut(c, " | ")
					if (sends == 1) == strings.Contains(send, " -i ") {
						t.Errorf("send %d: %s", sends, c)
					}
				}
			}
			if sends != 4 {
				t.Errorf("%d sends", sends)
			}
			// here: the snapshot plan's snapshot and only the newest of ours
			if got := z.here["tank/photos"]; len(got) != 2 || got[0].name != "packrat-hourly-20261205-0100" || got[1].name != "packrat-repl-offsite-20261208-020000" {
				t.Errorf("here = %v", got)
			}
			// there: keep daily=2
			if got := z.there[tgt]; len(got) != 2 || got[1].name != "packrat-repl-offsite-20261208-020000" {
				t.Errorf("there = %v", got)
			}
			if !strings.HasPrefix(log[len(log)-1], ResultLine+"Replicated tank/photos to ") {
				t.Errorf("result = %q", log[len(log)-1])
			}
		})
	}
}

// A dataset already at the target that isn't the plan's copy is never
// written to (no receive -F), and a failed receive fails the run.
func TestRunRefusesAndFails(t *testing.T) {
	p := photos("local")
	st := storeWith(t, p)
	z := &zfsModel{here: map[string][]snapAt{"tank/photos": nil, "backup/vault01": nil, "backup/vault01/photos": {{"mine", time.Now()}}}}
	z.there, z.clock = z.here, time.Now()
	err := Run(context.Background(), z, st, nil, nil, "offsite", revision(p), z.clock, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "isn't this plan's copy") {
		t.Errorf("existing target: %v", err)
	}
	if slices.ContainsFunc(z.calls, func(c string) bool { return strings.Contains(c, " | ") }) {
		t.Errorf("sent anyway: %v", z.calls)
	}
	delete(z.here, "backup/vault01/photos")
	z.failRecv = true
	if err := Run(context.Background(), z, st, nil, nil, "offsite", revision(p), z.clock, func(string) {}); err == nil || !strings.Contains(err.Error(), "out of space") {
		t.Errorf("failed receive: %v", err)
	}
	// edited since queued
	if err := Run(context.Background(), z, st, nil, nil, "offsite", "0000000000000000", z.clock, func(string) {}); err != ErrPlanChanged {
		t.Errorf("changed plan: %v", err)
	}
}

// An interrupted transfer is resumed first.
func TestRunResumes(t *testing.T) {
	p := photos("local")
	st := storeWith(t, p)
	z := &zfsModel{here: map[string][]snapAt{"tank/photos": nil, "backup/vault01": nil, "backup/vault01/photos": nil}, token: "1-e604ea4bf-e0-789c63a2"}
	z.there, z.clock = z.here, time.Now()
	_ = Run(context.Background(), z, st, nil, nil, "offsite", revision(p), z.clock, func(string) {})
	if !z.resumed || !strings.Contains(z.calls[2], "zfs send -P -v -t 1-e604ea4bf-e0-789c63a2 | zfs receive -s") {
		t.Errorf("calls = %v", z.calls)
	}
}

// Plans: what's checked, and what the review shows.
func TestPlan(t *testing.T) {
	f := &sys.Fake{Dir: "testdata", Exit: map[string]int{}, Commands: map[string]string{}, OK: []string{"zfs list -H -o name tank/", "zfs list -H -o name backup/"},
		Stderr: map[string]string{}}
	f.Commands["zfs list -Hp -t snapshot -o name,creation,used -s createtxg -d 1 backup/vault01/photos"] = ""
	f.Exit["zfs list -Hp -t snapshot -o name,creation,used -s createtxg -d 1 backup/vault01/photos"] = 1
	f.Stderr["zfs list -Hp -t snapshot -o name,creation,used -s createtxg -d 1 backup/vault01/photos"] = "dataset does not exist"
	m := &Manager{Host: f, Store: &config.Store{Dir: t.TempDir()}, Now: func() time.Time { return time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC) }}
	ctx := context.Background()
	q := Request{Action: "create", ReplicationPlan: photos("local")}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(pl.Commands, "\n")
	if !strings.Contains(all, "zfs send -w -P -v [-i @<the previous run's snapshot>] tank/photos@packrat-repl-offsite-<date>-<time> | zfs receive -s -u -x mountpoint -x sharenfs -x sharesmb -o readonly=on backup/vault01/photos") {
		t.Errorf("commands:\n%s", all)
	}
	if pl.Pkr != "pkr replication create offsite --datasets tank/photos --to backup/vault01 --every daily --at 02:00 --keep daily=2" {
		t.Errorf("pkr = %s", pl.Pkr)
	}
	if !strings.Contains(strings.Join(pl.Warnings, " "), "Both copies are on this NAS") {
		t.Errorf("warnings = %v", pl.Warnings)
	}
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q); err != nil || !res.OK {
		t.Fatalf("apply = %+v %v", res, err)
	}
	for _, bad := range []func(*config.ReplicationPlan){
		func(p *config.ReplicationPlan) { p.Datasets = nil },
		func(p *config.ReplicationPlan) { p.Datasets = []string{"tank"} },                         // a pool's root
		func(p *config.ReplicationPlan) { p.Datasets = []string{"tank/a/photos", "tank/photos"} }, // same name there
		func(p *config.ReplicationPlan) { p.Datasets = []string{"tank/photos", "tank/photos/2026"} },
		func(p *config.ReplicationPlan) { p.Target.Dataset = "tank/photos/copy" }, // inside the source
		func(p *config.ReplicationPlan) {
			p.Target = config.ReplTarget{Kind: "ssh", Host: "b;rm", User: "root", Dataset: "x/y"}
		},
		func(p *config.ReplicationPlan) { p.Keep = config.Keep{} },
		func(p *config.ReplicationPlan) { p.Every = "daily"; p.Time = "" },
	} {
		p := photos("local")
		p.Name = "other"
		bad(&p)
		if _, err := m.Plan(ctx, Request{Action: "create", ReplicationPlan: p}); err == nil {
			t.Errorf("accepted %+v", p)
		}
	}
	// a second plan can't write the same copy
	p := photos("local")
	p.Name = "again"
	if _, err := m.Plan(ctx, Request{Action: "create", ReplicationPlan: p}); err == nil || !strings.Contains(err.Error(), "already replicates") {
		t.Errorf("same copy = %v", err)
	}
}

func TestParseTarget(t *testing.T) {
	if tg, err := ParseTarget("root@backup-02:rpool/vault01", 2222); err != nil || tg.Kind != "ssh" || tg.Host != "backup-02" || tg.Port != 2222 || TargetArg(tg) != "root@backup-02:rpool/vault01" {
		t.Errorf("ssh = %+v %v", tg, err)
	}
	if tg, err := ParseTarget("backup/vault01", 0); err != nil || tg.Kind != "local" {
		t.Errorf("local = %+v %v", tg, err)
	}
	if _, err := ParseTarget("backup-02:rpool", 0); err == nil {
		t.Error("no user accepted")
	}
}

// When the clocks go back, two hourly runs at the same local second make
// two snapshots, and the second is sent on top of the first (#443).
func TestRepeatedHourRuns(t *testing.T) {
	l, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	defer tz.Use(l)()
	p := photos("local")
	z := &zfsModel{here: map[string][]snapAt{"tank/photos": nil, "backup/vault01": nil}}
	z.there = z.here
	st := storeWith(t, p)
	for _, h := range []int{5, 6, 7, 8} {
		z.clock = time.Date(2026, 11, 1, h, 0, 2, 0, time.UTC)
		if err := Run(context.Background(), z, st, nil, nil, "offsite", revision(p), z.clock, func(string) {}); err != nil {
			t.Fatalf("run at %d:00 UTC: %v", h, err)
		}
	}
	calls := strings.Join(z.calls, "\n")
	for _, want := range []string{"-20261101-000002", "-i @packrat-repl-offsite-20261101-010002 tank/photos@packrat-repl-offsite-20261101-010002b", "-i @packrat-repl-offsite-20261101-010002b tank/photos@packrat-repl-offsite-20261101-020002"} {
		if !strings.Contains(calls, want) {
			t.Errorf("no %q in:\n%s", want, calls)
		}
	}
}

// Btrfs copies are told apart by their names: in the repeated hour they are
// ordered by time, whatever they sort as (#443).
func TestBtrfsNamesInTime(t *testing.T) {
	l, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	defer tz.Use(l)()
	f := &sys.Fake{Dir: "testdata", Commands: map[string]string{"ls -1 /mnt/cold/nas/photos": "ls-fallback.txt"}}
	got, unfinished, err := btrfsNames(context.Background(), f, config.ReplTarget{Kind: "local", Path: "/mnt/cold/nas"}, "cold", "/mnt/cold/nas/photos")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range got {
		names = append(names, strings.TrimPrefix(s.name, "packrat-repl-cold-20261025-")+"="+s.created.UTC().Format("15:04"))
	}
	if want := "013000=23:30 020002=00:00 023000=00:30 020002b=01:00 030002=02:00"; strings.Join(names, " ") != want {
		t.Errorf("got  %v\nwant %s", names, want)
	}
	if !unfinished["packrat-repl-cold-20261025-020002b"] {
		t.Errorf("unfinished = %v", unfinished)
	}
}
