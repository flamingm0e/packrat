package restic

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/snapshots"
	"packrat/internal/sys"
)

// settingsSetup: two repositories, one in a folder on a pool and one on a
// REST server, both answering with no snapshots.
func settingsSetup(t *testing.T) (*Manager, *sys.Fake) {
	m, f := setup(t)
	m.Hostname = func() string { return "vault-01" }
	home := config.ResticRepo{Name: "home-nas", Repo: config.Repo{Kind: "local", Path: "/NASPool/photos/restic"}}
	away := config.ResticRepo{Name: "away", Repo: config.Repo{Kind: "rest", URL: "https://backup.lan:8000/nas/"}}
	withRepos(t, m, []config.ResticRepo{home, away}, config.ResticPlan{Name: "family", Repository: "away", Sources: []string{"/NASPool/photos"}, Every: "daily", Time: "03:30", Enabled: true, Keep: config.Keep{Daily: 7}})
	f.Commands[findmnt(home.Repo.Path)] = "mount-naspool.json"
	f.Commands["pdbedit -L"] = "pdbedit-users.txt"
	f.Globs = map[string][]string{sys.KeysDir + "/*": {sys.KeysDir + "/NASPool_private.key"}}
	for _, r := range []config.ResticRepo{home, away} {
		f.Commands[cmd(append(repoCommon(r), "snapshots", "--json", "--no-lock")...)] = "settings-snapshots.json"
	}
	f.Written = map[string]string{sys.ResticPasswordFile("home-nas"): "local-pw\n", sys.ResticPasswordFile("away"): "away-pw\n",
		sys.ResticEnvPath("away"): restEnv("away", "nas", "login-pw", false)}
	m.PoolAt = func(_ context.Context, dir string) (PoolPlace, bool) {
		return PoolPlace{"NASPool", "ZFS", "/NASPool"}, strings.HasPrefix(dir, "/NASPool/")
	}
	return m, f
}

func turnOn(t *testing.T, m *Manager, repos ...string) {
	t.Helper()
	q := SettingsRequest{Action: "set", Repositories: repos, Time: "03:10", Keep: config.Keep{Daily: 14, Monthly: 12}}
	pl, err := m.PlanSettings(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	if res, err := m.ApplySettings(context.Background(), q); err != nil || !res.OK {
		t.Fatalf("apply = %+v %v", res, err)
	}
}

func TestSettingsPlan(t *testing.T) {
	m, f := settingsSetup(t)
	ctx := context.Background()
	q := SettingsRequest{Action: "set", Repositories: []string{"home-nas", "away"}, Time: "03:10", Keep: config.Keep{Daily: 14, Monthly: 12}}
	pl, err := m.PlanSettings(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if pl.Pkr != "pkr settings backup --repository home-nas,away --at 03:10 --keep daily=14,monthly=12" {
		t.Errorf("pkr = %s", pl.Pkr)
	}
	w := strings.Join(pl.Warnings, "\n")
	for _, s := range []string{"every secret", "away is also used by the plan family", "other computers: attic, laptop"} {
		if !strings.Contains(w, s) {
			t.Errorf("the warning doesn't say %q: %s", s, w)
		}
	}
	if _, err := m.ApplySettings(ctx, q); !errors.Is(err, ErrInput) {
		t.Errorf("without a review: %v", err)
	}
	q.Revision = "0000"
	if _, err := m.ApplySettings(ctx, q); !errors.Is(err, ErrStale) {
		t.Errorf("a stale review: %v", err)
	}
	for _, bad := range []SettingsRequest{
		{Action: "set", Time: "03:10", Keep: q.Keep},
		{Action: "set", Repositories: []string{"none"}, Time: "03:10", Keep: q.Keep},
		{Action: "set", Repositories: q.Repositories, Time: "3", Keep: q.Keep},
		{Action: "set", Repositories: q.Repositories, Time: "03:10"},
		{Action: "off"},
	} {
		if _, err := m.PlanSettings(ctx, bad); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	// a repository on the system disk alone would go with the settings
	f.Commands[findmnt("/NASPool/photos/restic")] = "mount-root.json"
	if _, err := m.PlanSettings(ctx, SettingsRequest{Action: "set", Repositories: []string{"home-nas"}, Time: "03:10", Keep: q.Keep}); !errors.Is(err, ErrInput) {
		t.Errorf("on the system disk only: %v", err)
	}
}

func TestSettingsRuns(t *testing.T) {
	m, _ := settingsSetup(t)
	turnOn(t, m, "home-nas", "away")
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	slots, err := m.Due(now, now.Add(3*time.Hour+15*time.Minute))
	if err != nil || len(slots) != 2 || slots[0].Name != "settings@home-nas" || slots[1].Name != "settings@away" {
		t.Fatalf("due = %+v %v", slots, err)
	}
	for _, s := range slots {
		for _, step := range []string{"backup", "forget"} {
			c, env, err := m.Step(s.Name, step)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(strings.Join(c, " "), "--tag packrat_settings --host vault-01") {
				t.Errorf("%s: %q", step, c)
			}
			if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgsEnv(sys.JobUnit(1, step), "Packrat job 1: "+step+" · settings", env, c)); err != nil {
				t.Errorf("%s %s: %v (%q)", s.Name, step, err, c)
			}
		}
	}
	// wallpapers were never made: naming them would make restic complain
	if c, _, _ := m.Step("settings@away", "backup"); strings.Contains(strings.Join(c, " "), "wallpapers") {
		t.Errorf("names a folder that isn't there: %q", c)
	}
	if !m.PruneDue("settings@home-nas") {
		t.Error("nothing else prunes home-nas")
	}
	if next, ok := func() (time.Time, bool) { c, _ := m.Store.Backups(); return nextCheck(c, "home-nas", now) }(); !ok || next.Weekday() != CheckDay {
		t.Error("its repository is checked weekly too")
	}
	// the repository can't be taken away under it
	if _, err := m.PlanRepo(context.Background(), RepoRequest{Action: "delete", ResticRepo: config.ResticRepo{Name: "home-nas"}}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "settings") {
		t.Errorf("delete = %v", err)
	}
	// but goes with its pool
	if err := m.Store.UpdateBackups(func(b *config.Backups) (bool, error) { b.Repos = b.Repos[1:]; return true, nil }); err != nil {
		t.Fatal(err)
	}
	if c, _ := m.Store.Backups(); c.Settings == nil || strings.Join(c.Settings.Repositories, ",") != "away" {
		t.Errorf("settings = %+v", c.Settings)
	}
}

func TestSettingsStage(t *testing.T) {
	m, f := settingsSetup(t)
	turnOn(t, m, "home-nas")
	dir := t.TempDir()
	write := func(p, s string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, p), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("web/compose.yaml", "services: {}")
	write("web/.env", "PW=1")
	write("web/dump.sql", strings.Repeat("x", stackFileMax+1))
	write("web/data/db", "data")
	write("extra.yaml", "more")
	write("pooled/compose.yaml", "services: {}")
	if err := m.Store.SaveStacks(config.Stacks{Stacks: []config.Stack{
		{Name: "web", Dir: dir + "/web", Files: []string{dir + "/web/compose.yaml", dir + "/extra.yaml"}},
		{Name: "pooled", Dir: dir + "/pooled"}, {Name: "gone", Dir: dir + "/gone"}}}); err != nil {
		t.Fatal(err)
	}
	f.Commands[findmnt(dir+"/web")] = "mount-root.json"
	f.Commands[findmnt(dir+"/pooled")] = "mount-naspool.json"
	if _, err := m.Stage(context.Background(), "settings@home-nas"); err != nil {
		t.Fatal(err)
	}
	if len(f.StagedFiles) != 5 || f.StagedFiles["stacks/web/.env"] != "PW=1" || f.StagedFiles["stacks/web/elsewhere-2-extra.yaml"] != "more" || f.StagedFiles["smbpasswd"] == "" {
		t.Errorf("staged = %v", f.StagedFiles)
	}
	var mc Machine
	if err := json.Unmarshal([]byte(f.StagedFiles["machine.json"]), &mc); err != nil || mc.Hostname != "vault-01" || len(mc.SMBUsers) != 2 || len(mc.Stacks) != 1 || strings.Join(mc.Stacks[0].LeftOut, "") != "dump.sql" {
		t.Errorf("machine = %+v %v", mc, err)
	}
	// Samba is there but can't be read: no backup rather than one without the passwords
	f.Exit["pdbedit -L"] = 1
	if _, err := m.Stage(context.Background(), "settings@home-nas"); err == nil {
		t.Error("a backup without the SMB passwords passed")
	}
	// nor is anything gathered for a plan
	if log, err := m.Stage(context.Background(), "family"); err != nil || log != nil {
		t.Errorf("a plan: %v %v", log, err)
	}
}

func TestSettingsReadAndSheet(t *testing.T) {
	m, f := settingsSetup(t)
	ctx := context.Background()
	if v, err := m.SettingsRead(ctx, false); err != nil || v.On || len(v.Repos) != 2 || v.Time != "03:10" {
		t.Fatalf("off = %+v %v", v, err)
	}
	if _, err := m.SettingsSheet(ctx); !errors.Is(err, ErrInput) {
		t.Errorf("a sheet while it's off: %v", err)
	}
	turnOn(t, m, "home-nas", "away")
	m.LastRun = func(n string) *snapshots.Run { return &snapshots.Run{Result: n} }
	v, err := m.SettingsRead(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	// vault-01's own copies in both; not another NAS's settings
	if !v.On || len(v.Copies) != 2 || v.Copies[0].SizeBytes != 48213 || v.InIt.DatasetKeys != 1 || v.InIt.SMBPasswords != 2 || v.InIt.WireGuard || v.InIt.Caddy || v.Sheet.Saved != "" {
		t.Errorf("view = %+v", v)
	}
	if p := v.Repos[0]; p.Survives != "system" || p.Run != "settings@home-nas" || p.Revision == "" || p.Last.Result != p.Run || strings.Join(p.Hosts, ",") != "attic,laptop" {
		t.Errorf("home-nas = %+v", p)
	}
	if v.Repos[1].Survives != "nas" {
		t.Errorf("away = %+v", v.Repos[1])
	}

	for url, want := range map[string]string{"http://localhost:8000/": "unknown", "http://127.0.0.1:8000/": "unknown", "http://VAULT-01:8000/": "unknown", "https://backup.lan/": "nas"} {
		if got := m.survives(ctx, config.Repo{Kind: "rest", URL: url}); got != want {
			t.Errorf("%s = %s, want %s", url, got, want)
		}
	}

	s, err := m.SettingsSheet(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(s.Repos)
	for _, x := range []string{"pool NASPool (ZFS), folder photos/restic", "local-pw", "rest:https://backup.lan:8000/nas/", `"nas"`, "login-pw", "away-pw"} {
		if !strings.Contains(string(b), x) {
			t.Errorf("the sheet doesn't say %s: %s", x, b)
		}
	}
	if err := m.SheetSaved(ctx, "other"); !errors.Is(err, ErrStale) {
		t.Errorf("another sheet: %v", err)
	}
	if err := m.SheetSaved(ctx, s.Hash); err != nil {
		t.Fatal(err)
	}
	if v, _ := m.SettingsRead(ctx, false); v.Sheet.Saved != "2026-12-05" || !v.Sheet.Current {
		t.Errorf("sheet = %+v", v.Sheet)
	}
	f.Written[sys.ResticPasswordFile("away")] = "new-pw\n"
	if v, _ := m.SettingsRead(ctx, false); v.Sheet.Current {
		t.Error("the password changed, so the saved sheet is wrong")
	}
}

// A signed-in session isn't a way around the sheet's password.
func TestSettingsFilesStayClosed(t *testing.T) {
	m, _ := settingsSetup(t)
	err := m.Dump(context.Background(), "home-nas", "5e771465", "/etc/packrat/secrets/restic-away.password", false, nil)
	if !errors.Is(err, ErrInput) {
		t.Errorf("dump = %v", err)
	}
	_, err = m.PlanRestore(context.Background(), RestoreRequest{Repository: "home-nas", Snapshot: "5e771465", Paths: []string{"/etc/packrat"}, To: "/NASPool/photos"}, nil)
	if !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "secrets") {
		t.Errorf("restore = %v", err)
	}
}

func TestSettingsOverdue(t *testing.T) {
	m, _ := settingsSetup(t)
	turnOn(t, m, "home-nas", "away")
	start := m.now()
	good := map[string]time.Time{}
	m.LastGood = func(n string) (time.Time, bool) { x, ok := good[n]; return x, ok }
	m.Now = func() time.Time { return start.Add(47 * time.Hour) }
	if o := m.SettingsOverdue(); len(o) != 0 {
		t.Errorf("just turned on: %v", o)
	}
	m.Now = func() time.Time { return start.Add(72 * time.Hour) }
	good["settings@away"] = start.Add(60 * time.Hour)
	if o := m.SettingsOverdue(); len(o) != 1 || o["home-nas"] != 72*time.Hour {
		t.Errorf("overdue = %v", o)
	}
}

func TestRcloneSections(t *testing.T) {
	conf := "[drive]\ntype = drive\ntoken = {\"access_token\":\"a\"}\n\n[other]\ntype = sftp\n\n[secret]\ntype = crypt\nremote = drive:nas\npassword = x\n"
	sections := func(conf, name string) string {
		t.Helper()
		s, err := rcloneSections(conf, name)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := sections(conf, "secret")
	if !strings.Contains(s, "[secret]") || !strings.Contains(s, "[drive]") || strings.Contains(s, "[other]") {
		t.Errorf("sections = %s", s)
	}
	sheet := func(c string) string {
		return sheetHash([]SheetRepo{{Name: "x", Lines: []SheetLine{{"rclone settings", sections(c, "secret")}}}})
	}
	if sheet(conf) != sheet(strings.Replace(conf, `"a"`, `"b"`, 1)) {
		t.Error("a renewed token doesn't make the sheet wrong")
	}
	if sheet(conf) == sheet(strings.Replace(conf, "password = x", "password = y", 1)) {
		t.Error("another password does")
	}

	// #416: every remote it needs, once, however it names them
	for _, wrap := range []string{
		"type = combine\nupstreams = cloud=base:c more=base:d",
		"type = alias\nremote = base,shared_with_me=true:x",
		"type = union\nupstreams = \"base:with space:nc\" /tank/u",
		"type = alias\nremote = :crypt,remote=\"base:x\":y",
	} {
		conf := "[base]\ntype = drive\nscope = a\n\n[other]\ntype = sftp\n\n[secret]\n" + wrap + "\n"
		s := sections(conf, "secret")
		if strings.Count(s, "[base]") != 1 || strings.Count(s, "[secret]") != 1 || strings.Contains(s, "[other]") {
			t.Errorf("%s: sections = %s", wrap, s)
		}
		if sheet(conf) == sheet(strings.Replace(conf, "scope = a", "scope = b", 1)) {
			t.Errorf("%s: a change under it leaves the sheet as good", wrap)
		}
	}
	if s := sections("[secret]\ntype = alias\nremote = secret:x\n", "secret"); strings.Count(s, "[secret]") != 1 {
		t.Errorf("a circle = %s", s)
	}
	if _, err := rcloneSections("not a config", "secret"); err == nil {
		t.Error("a config that can't be read gives half a sheet")
	}
}
