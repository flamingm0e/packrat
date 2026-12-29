package restic

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/sys"
)

type fakeLinks struct {
	l     SettingsLink
	setUp int
	told  []string
	fail  error
}

func (f *fakeLinks) SettingsLinks(context.Context, bool) []SettingsLink {
	return []SettingsLink{f.l}
}
func (f *fakeLinks) SettingsLink(_ context.Context, s string) (SettingsLink, error) {
	if s != f.l.Name {
		return SettingsLink{}, inputErr("%s isn't linked", s)
	}
	return f.l, nil
}
func (f *fakeLinks) SetUpCommands(context.Context, string) []string { return []string{"ssh-keygen"} }
func (f *fakeLinks) SetUp(context.Context, string, func(string)) error {
	f.setUp++
	return f.fail
}
func (f *fakeLinks) TellSettings(_ context.Context, s string, on bool, at string) error {
	f.told = append(f.told, s+map[bool]string{true: " on ", false: " off "}[on]+at)
	f.l.On, f.l.Time = on, at
	return nil
}

var reached = config.SettingsSystem{Name: "backup-02", User: "packrat-copies-1", Host: "backup-02.lan", Port: 22}

func linkedSetup(t *testing.T) (*Manager, *sys.Fake, *fakeLinks, config.ResticRepo) {
	m, f := settingsSetup(t)
	l := &fakeLinks{l: SettingsLink{Name: "backup-02", Access: "watch", OK: true, Free: 1 << 40, Address: "192.0.2.40:8484", Fingerprint: "C4:19", As: "vault-01", Reached: reached}}
	m.Linked = l
	r := config.ResticRepo{Name: sys.LinkedRepo("backup-02"), Repo: config.LinkedRepo(reached)}
	f.Commands[cmd(append(repoCommon(r), "snapshots", "--json", "--no-lock")...)] = "settings-snapshots.json"
	f.OK = append(f.OK, "restic")
	return m, f, l, r
}

func apply(t *testing.T, m *Manager, q SettingsRequest) (*SettingsPlan, *SettingsResult) {
	t.Helper()
	pl, err := m.PlanSettings(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	res, err := m.ApplySettings(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	return pl, res
}

func TestSettingsToLinked(t *testing.T) {
	m, f, l, r := linkedSetup(t)
	ctx := context.Background()
	q := SettingsRequest{Action: "set", Repositories: []string{"home-nas"}, Systems: []string{"backup-02"}, Time: "03:10", Keep: config.Keep{Daily: 14}}
	// there's no repository there yet
	cat := cmd(append(repoCommon(r), "cat", "config")...)
	f.Commands[cat], f.Exit[cat] = "", 10
	pl, res := apply(t, m, q)
	if !res.OK || l.setUp != 1 {
		t.Fatalf("%+v", res)
	}
	if pl.Pkr != "pkr settings backup --repository home-nas --to-system backup-02 --at 03:10 --keep daily=14" {
		t.Errorf("pkr = %s", pl.Pkr)
	}
	if !slices.ContainsFunc(f.Calls, func(c string) bool { return c == cmd(append(repoCommon(r), "init")...) }) {
		t.Errorf("no repository was made: %q", f.Calls)
	}
	pw := f.Written[sys.ResticPasswordFile(r.Name)]
	if len(pw) < 32 {
		t.Errorf("password %q", pw)
	}
	for _, c := range res.Log {
		if strings.Contains(c, strings.TrimSpace(pw)) {
			t.Errorf("the log has the password: %s", c)
		}
	}
	// its way there is saved, and isn't part of what a run is checked by
	c, _ := m.Store.Backups()
	if c.Settings.Systems[0] != reached {
		t.Errorf("saved %+v", c.Settings.Systems)
	}
	run := SettingsRun(r.Name)
	rev := m.Revision(run)
	if err := m.Reached(run, []string{"x", `Reached ["packrat-copies-7","192.0.2.41",2222]`}); err != nil {
		t.Fatal(err)
	}
	if c, _ = m.Store.Backups(); c.Settings.Systems[0].User != "packrat-copies-7" || m.Revision(run) != rev || rev == "" {
		t.Errorf("reached: %+v, revision %s, then %s", c.Settings.Systems, rev, m.Revision(run))
	}
	// nothing is ever deleted there
	if !m.AppendOnly(run) || m.PruneDue(run) {
		t.Error("a run there would forget or prune")
	}
	args, env, err := m.Step(run, "backup")
	if err != nil || env != "" {
		t.Fatal(err, env)
	}
	if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgsEnv(sys.JobUnit(1, "backup"), "Packrat job 1: backup · settings", env, args)); err != nil {
		t.Errorf("%v (%q)", err, args)
	}
	title, cmds, err := m.Prepare(run, false)
	if err != nil || title != "Backup · this NAS's settings to backup-02" || strings.Contains(strings.Join(cmds, "\n"), "forget") {
		t.Errorf("%s %q %v", title, cmds, err)
	}
	if m.Reach(SettingsRun("home-nas")) != nil || m.Reach("family") != nil {
		t.Error("a repository's run has a reach step")
	}
	// both places are due, and shown
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	if slots, err := m.Due(now, now.Add(4*time.Hour)); err != nil || !slices.ContainsFunc(slots, func(s Slot) bool { return s.Name == run }) {
		t.Errorf("due %+v %v", slots, err)
	}
	// a plan of folders can't use it
	if _, err := m.Plan(ctx, Request{Action: "create", ResticPlan: config.ResticPlan{Name: "docs", Repository: r.Name, Sources: []string{"/NASPool/photos"}, Every: "daily", Time: "03:30", Keep: config.Keep{Daily: 7}}}); !errors.Is(err, ErrInput) {
		t.Errorf("a plan took it: %v", err)
	}
	// the sheet opens it
	sh, err := m.SettingsSheet(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, s := range sh.Repos {
		if s.Name == "backup-02" {
			for _, x := range s.Lines {
				lines = append(lines, x.Label+"="+x.Value)
			}
		}
	}
	for _, w := range []string{"Address=192.0.2.40:8484", "Its certificate=C4:19", "This NAS's name=vault-01", "Password=" + strings.TrimSpace(pw)} {
		if !slices.Contains(lines, w) {
			t.Errorf("the sheet doesn't have %q: %q", w, lines)
		}
	}
	// told when it runs, and that it's off once the link is gone
	m.TellLinked(ctx)
	if off, err := m.LinkRemoved("backup-02"); err != nil || !off {
		t.Errorf("link removed: %v %v", off, err)
	}
	if c, _ = m.Store.Backups(); c.Settings == nil || len(c.Settings.Systems) != 0 || len(c.Settings.Repositories) != 1 {
		t.Errorf("after the link went: %+v", c.Settings)
	}
	m.TellLinked(ctx)
	if strings.Join(l.told, ",") != "backup-02 on 03:10,backup-02 off " {
		t.Errorf("told %q", l.told)
	}
}

func TestSettingsLinkedOnly(t *testing.T) {
	m, f, l, r := linkedSetup(t)
	ctx := context.Background()
	q := SettingsRequest{Action: "set", Systems: []string{"backup-02"}, Time: "03:10", Keep: config.Keep{Daily: 14}}
	// not yet, and full: each says so, and nothing is set up
	l.l.OK, l.l.Reason = false, "Takes this NAS's copies, but not its settings yet."
	if _, err := m.PlanSettings(ctx, q); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "not its settings yet") {
		t.Errorf("not allowed: %v", err)
	}
	l.l.OK, l.l.Reason, l.l.Free, l.l.Limit = true, "", 1<<20, "12T"
	if _, err := m.PlanSettings(ctx, q); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "their limit (12T)") {
		t.Errorf("full: %v", err)
	}
	l.l.Free = 1 << 40
	// copies there made with a password that's gone here
	cat := cmd(append(repoCommon(r), "cat", "config")...)
	f.Commands[cat], f.Exit[cat] = "", 12
	if _, res := apply(t, m, q); res.OK || !strings.Contains(res.Error, "another password") {
		t.Errorf("wrong password: %+v", res)
	}
	if c, _ := m.Store.Backups(); c.Settings != nil {
		t.Errorf("saved though it can't be opened: %+v", c.Settings)
	}
	delete(f.Exit, cat)
	if _, res := apply(t, m, q); !res.OK {
		t.Fatalf("%+v", res)
	}
	// a run: its admin removed the copies, so a new repository is made
	f.Exit[cat] = 10
	f.Calls = nil
	var said []string
	if err := m.ReachLinked(ctx, "backup-02", func(s string) { said = append(said, s) }); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.Calls, cmd(append(repoCommon(r), "init")...)) || said[len(said)-1] != `Reached ["packrat-copies-1","backup-02.lan",22]` {
		t.Errorf("ran %q, said %q", f.Calls, said)
	}
	// it's off for now: the plan can still change, and says so
	l.l.OK, l.l.Reason = false, "backup-02 isn't answering."
	q.Time = "04:00"
	if pl, res := apply(t, m, q); !res.OK || !strings.Contains(strings.Join(pl.Warnings, " "), "isn't answering") {
		t.Errorf("%+v %+v", pl, res)
	}
	if c, _ := m.Store.Backups(); c.Settings.Time != "04:00" || c.Settings.Systems[0] != reached {
		t.Errorf("%+v", c.Settings)
	}
	if err := m.ReachLinked(ctx, "backup-02", func(string) {}); err == nil || !strings.Contains(err.Error(), "isn't answering") {
		t.Errorf("a run: %v", err)
	}
	// overdue by its own name
	m.LastGood = func(string) (time.Time, bool) { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), true }
	c, _ := m.Store.Backups()
	c.Settings.Created = ""
	if err := m.Store.SaveBackups(c); err != nil {
		t.Fatal(err)
	}
	if o := m.SettingsOverdue(); o["backup-02"] == 0 {
		t.Errorf("overdue: %v", o)
	}
	// gone with its only link
	if off, _ := m.LinkRemoved("backup-02"); !off {
		t.Error("still on")
	}
	if c, _ := m.Store.Backups(); c.Settings != nil {
		t.Errorf("%+v", c.Settings)
	}
}

// Only that system's own ssh may stand in for rclone.
func TestLinkedCommand(t *testing.T) {
	r := config.ResticRepo{Name: sys.LinkedRepo("backup-02"), Repo: config.LinkedRepo(reached)}
	good := append(repoCommon(r), "snapshots", "--json", "--no-lock")
	if err := sys.Allowed("restic", good); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(c []string){
		"another program":     func(c []string) { c[7] = "rclone.program=sh -c id" },
		"a command after it":  func(c []string) { c[7] += " id" },
		"a proxy command":     func(c []string) { c[7] = strings.Replace(c[7], "-o BatchMode=yes", "-o ProxyCommand=id", 1) },
		"another system":      func(c []string) { c[1] = "rclone:other:" },
		"another's password":  func(c []string) { c[3] = sys.ResticPasswordFile(sys.LinkedRepo("other")) },
		"a repository's":      func(c []string) { c[3] = sys.ResticPasswordFile("home-nas") },
		"another option":      func(c []string) { c[7] = strings.Replace(c[7], "rclone.program", "sftp.command", 1) },
		"a path on that side": func(c []string) { c[1] += "/etc" },
	} {
		c := slices.Clone(good)
		change(c)
		if slices.Equal(c, good) {
			t.Errorf("%s: nothing changed", name)
		}
		if sys.Allowed("restic", c) == nil {
			t.Errorf("%s: allowed %q", name, c)
		}
	}
	if sys.Allowed("restic", append(slices.Clone(good[:6]), "snapshots", "--json", "--no-lock")) == nil {
		t.Error("without its ssh: allowed")
	}
}

// What the page says when it can't be read, not restic's JSON (found on the
// dev VMs, once the copies there were handed to another system).
func TestOverLink(t *testing.T) {
	gone := `{"message_type":"exit_error","code":1,"message":"Fatal: unable to open repository at rclone:vault-02:: error talking HTTP to rclone: exit status 255"}`
	for in, want := range map[string]string{
		gone: "SSH there didn't answer, or no longer takes this NAS's key",
		"rclone: packrat@vault-02: Permission denied (publickey).\n" + gone:                 "SSH there didn't answer, or no longer takes this NAS's key",
		"rclone: packrat: rclone isn't installed here\n" + gone:                             "rclone isn't installed here",
		`{"message_type":"exit_error","code":1,"message":"Fatal: config cannot be loaded"}`: "config cannot be loaded",
		"Fatal: unable to open repository at rclone:vault-02:: exit status 255":             "SSH there didn't answer, or no longer takes this NAS's key",
	} {
		if got := overLink(in); got != want {
			t.Errorf("%q\n got %q\nwant %q", in, got, want)
		}
	}
}

// A linked system's repository isn't one to pick as a repository: saved so,
// it would vanish on the next write, and the backup with it (#407).
func TestLinkedIsNoRepository(t *testing.T) {
	m, _, _, _ := linkedSetup(t)
	keep := config.Keep{Daily: 14}
	apply(t, m, SettingsRequest{Action: "set", Systems: []string{"backup-02"}, Time: "04:00", Keep: keep})
	for _, systems := range [][]string{nil, {"backup-02"}} {
		_, err := m.PlanSettings(context.Background(), SettingsRequest{Action: "set", Repositories: []string{sys.LinkedRepo("backup-02")}, Systems: systems, Time: "04:00", Keep: keep})
		if !errors.Is(err, ErrInput) {
			t.Errorf("with systems %v: %v", systems, err)
		}
	}
	if c, _ := m.Store.Backups(); c.Settings == nil || !slices.Equal(c.Settings.SystemNames(), []string{"backup-02"}) {
		t.Errorf("settings = %+v", c.Settings)
	}
}

// What Apply would do or warn of changed since the review: review again,
// and nothing is set up before that (#408).
func TestSettingsReviewIsCurrent(t *testing.T) {
	m, _, l, _ := linkedSetup(t)
	ctx, keep := context.Background(), config.Keep{Daily: 14}
	apply(t, m, SettingsRequest{Action: "set", Systems: []string{"backup-02"}, Time: "04:00", Keep: keep})
	q := SettingsRequest{Action: "set", Systems: []string{"backup-02"}, Time: "05:00", Keep: keep}
	plan := func() string {
		t.Helper()
		pl, err := m.PlanSettings(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		return pl.Revision
	}
	if plan() != plan() {
		t.Fatal("the same review has two revisions")
	}
	set := l.setUp
	l.l.OK, l.l.Reason = false, "it doesn't answer"
	q.Revision = plan()
	l.l.OK, l.l.Reason = true, ""
	if _, err := m.ApplySettings(ctx, q); !errors.Is(err, ErrStale) {
		t.Errorf("answers again: %v", err)
	}
	q.Revision = plan()
	l.l.Access = "full"
	if _, err := m.ApplySettings(ctx, q); !errors.Is(err, ErrStale) {
		t.Errorf("full access: %v", err)
	}
	if l.setUp != set {
		t.Error("something was set up")
	}
	q.Revision = plan()
	if res, err := m.ApplySettings(ctx, q); err != nil || !res.OK {
		t.Errorf("reviewed again: %+v, %v", res, err)
	}
}

// Another place, or another order, doesn't start the others' two days
// again (#409).
func TestOverduePerPlace(t *testing.T) {
	m, _, _, _ := linkedSetup(t)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	m.Now = func() time.Time { return now }
	m.LastGood = func(string) (time.Time, bool) { return time.Time{}, false }
	set := func(repos ...string) {
		t.Helper()
		if _, res := apply(t, m, SettingsRequest{Action: "set", Repositories: repos, Systems: []string{"backup-02"}, Time: "04:00", Keep: config.Keep{Daily: 14}}); !res.OK {
			t.Fatal(res.Error)
		}
	}
	want := func(when string, hours map[string]int) {
		t.Helper()
		got := m.SettingsOverdue()
		for n, h := range hours {
			if got[n] != time.Duration(h)*time.Hour {
				t.Errorf("%s: %s = %v, want %dh", when, n, got[n], h)
			}
		}
		if len(got) != len(hours) {
			t.Errorf("%s: %v", when, got)
		}
	}
	set()
	now = now.Add(100 * time.Hour)
	set("home-nas")
	want("one added", map[string]int{"backup-02": 100})
	now = now.Add(24 * time.Hour)
	set("away", "home-nas")
	want("another, and first", map[string]int{"backup-02": 124})
	now = now.Add(30 * time.Hour)
	want("later", map[string]int{"backup-02": 154, "home-nas": 54})
	set("away")
	now = now.Add(24 * time.Hour)
	set("away", "home-nas") // gone and back: new again
	want("back", map[string]int{"backup-02": 178, "away": 54})
}

// A repository and a linked system may have one name: both are on the
// sheet, and both are overdue (#410).
func TestSameNameTwice(t *testing.T) {
	m, _, l, _ := linkedSetup(t)
	l.l.Name, l.l.Reached.Name = "home-nas", "home-nas"
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	m.Now = func() time.Time { return now }
	m.LastGood = func(string) (time.Time, bool) { return time.Time{}, false }
	apply(t, m, SettingsRequest{Action: "set", Repositories: []string{"home-nas"}, Systems: []string{"home-nas"}, Time: "04:00", Keep: config.Keep{Daily: 14}})
	s, err := m.SettingsSheet(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Repos) != 2 || s.Repos[0].Lines[0].Value == s.Repos[1].Lines[0].Value {
		t.Errorf("sheet = %+v", s.Repos)
	}
	now = now.Add(72 * time.Hour)
	if o := m.SettingsOverdue(); len(o) != 2 {
		t.Errorf("overdue = %v", o)
	}
}

// An rclone remote may be a folder on this NAS (#413).
func TestRemoteSurvives(t *testing.T) {
	m, f, _, _ := linkedSetup(t)
	f.Commands[findmnt("/NASPool/backups/restic")] = "mount-naspool.json"
	f.Commands[findmnt("/var/backups/restic")] = "mount-root.json"
	for conf, want := range map[string]string{
		"[back]\ntype = drive\n":                                                            "nas",
		"[back]\ntype = sftp\nhost = backup.example.net\n":                                  "nas",
		"[back]\ntype = sftp\nhost = localhost\n":                                           "unknown",
		"[back]\ntype = webdav\nurl = http://127.0.0.1:8080/dav\n":                          "unknown",
		"[back]\ntype = alias\nremote = /NASPool/backups\n":                                 "system",
		"[back]\ntype = crypt\nremote = in:\n\n[in]\ntype = alias\nremote = /var/backups\n": "nothing",
		"[back]\ntype = alias\nremote = gone:x\n":                                           "unknown",
		"[back]\ntype = union\nupstreams = d: /NASPool/backups\n\n[d]\ntype = drive\n":      "system",
		// #417: the settings written where it's used count
		"[back]\ntype = alias\nremote = base,host=127.0.0.1:/srv\n\n[base]\ntype = sftp\nhost = archive.example.com\n": "unknown",
		"[back]\ntype = alias\nremote = base:/srv\n\n[base]\ntype = sftp\nhost = archive.example.com\n":                "nas",
		"[other]\ntype = drive\n": "unknown",
	} {
		f.Written[sys.RcloneConfig] = conf
		if got := m.survives(context.Background(), config.Repo{Kind: "rclone", Remote: "back", Path: "restic"}); got != want {
			t.Errorf("%q survives %q, want %q", conf, got, want)
		}
	}
	// an alias on the system disk isn't enough on its own
	f.Written[sys.RcloneConfig] = "[back]\ntype = alias\nremote = /var/backups\n"
	if err := m.Store.UpdateBackups(func(b *config.Backups) (bool, error) {
		b.Repos = append(b.Repos, config.ResticRepo{Name: "aliased", Repo: config.Repo{Kind: "rclone", Remote: "back", Path: "restic"}})
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.PlanSettings(context.Background(), SettingsRequest{Action: "set", Repositories: []string{"aliased"}, Time: "04:00", Keep: config.Keep{Daily: 14}}); err == nil || !strings.Contains(err.Error(), "is on the system disk") {
		t.Errorf("only there: %v", err)
	}
}

// A change made here replaces a restored backup that still waits, and says
// so first (#415).
func TestSettingsReplaceWaiting(t *testing.T) {
	m, _, _, _ := linkedSetup(t)
	dropped := 0
	m.Waiting = func() []string { return []string{sys.LinkedRepo("backup-02"), "gone"} }
	m.DropWaiting = func() error { dropped++; return nil }
	pl, _ := apply(t, m, SettingsRequest{Action: "set", Systems: []string{"backup-02"}, Time: "04:00", Keep: config.Keep{Daily: 14}})
	if !slices.ContainsFunc(pl.Warnings, func(w string) bool { return strings.Contains(w, "isn't resumed to gone yet") }) || dropped != 1 {
		t.Errorf("dropped %d, warnings %q", dropped, pl.Warnings)
	}
}
