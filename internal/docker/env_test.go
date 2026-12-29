package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/sys"
)

const envCheck = "docker compose -p media --project-directory " + stacks + "/media --env-file /run/packrat/stack-check.env -f - config --format json"

func envSetup(t *testing.T, env string) (*Manager, *sys.Fake, string) {
	t.Helper()
	m, f := setup(t)
	if err := m.Store.SaveStacks(config.Stacks{Stacks: []config.Stack{{Name: "media", Dir: stacks + "/media", Files: []string{stacks + "/media/compose.yaml"}}}}); err != nil {
		t.Fatal(err)
	}
	file := stacks + "/media/.env"
	f.Written = map[string]string{}
	if env != "" {
		f.Written[file] = env
	}
	f.Commands[envCheck] = "config-media.json"
	f.Commands["docker compose -p media -f "+stacks+"/media/compose.yaml up -d"] = ""
	return m, f, file
}

func TestParseEnv(t *testing.T) {
	got := envNames(parseEnv("# c\nA=1\nexport B='two'\n\nC=\"line\nSECRET=x\n\\\" still\"\nD: 4\nE\nA=5\r\nnot a name=1\n"))
	if !slices.Equal(got, []string{"A", "B", "C", "D", "E"}) {
		t.Errorf("names = %q", got)
	}
	d, gone := envDiff("A=1\nB=2\nC=3\n", "A=1\nB=hunter2\nD=4\n")
	if !slices.Equal(d, []string{"~ B   (new value)", "- C", "+ D"}) || !slices.Equal(gone, []string{"C"}) {
		t.Errorf("diff = %q, gone = %q", d, gone)
	}
	if d, _ := envDiff("A=1\n", "# a\nA=1\n"); !slices.Equal(d, []string{"~ comments, order or spacing only"}) {
		t.Errorf("comment: %q", d)
	}
}

// Editing a .env: the values are in nothing that is shown, the version
// before is kept, and the staged copy is emptied.
func TestEditEnv(t *testing.T) {
	m, f, file := envSetup(t, "TZ=UTC\nPASS=oldsecret\n")
	ctx := context.Background()
	e, err := m.Env("media", false)
	if err != nil || !e.Exists || e.Text != nil || !slices.Equal(e.Names, []string{"TZ", "PASS"}) {
		t.Fatalf("names: %+v %v", e, err)
	}
	if v, err := m.Env("media", true); err != nil || v.Text == nil || *v.Text != "TZ=UTC\nPASS=oldsecret\n" {
		t.Fatalf("values: %+v %v", v, err)
	}
	next := "TZ=UTC\nPASS=newsecret\n"
	q := Request{Action: "env", Name: "media", Env: next, Base: e.Hash, Redeploy: true}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if f.Written["/run/packrat/stack-check.env"] != "" {
		t.Error("the staged values stay behind")
	}
	if pl.Check == nil || !strings.Contains(strings.Join(pl.Commands, "\n"), "up -d") {
		t.Errorf("plan: %+v", pl)
	}
	q.Revision = pl.Revision
	res, err := m.Apply(ctx, q, "")
	if err != nil || !res.OK {
		t.Fatalf("apply: %+v %v", res, err)
	}
	for _, v := range []any{pl, res} {
		if j, _ := json.Marshal(v); strings.Contains(string(j), "secret") {
			t.Errorf("a value is shown: %s", j)
		}
	}
	bk := "/etc/packrat/backup/stack-media-.env.20261205-100000"
	if f.Written[file] != next || f.Written[bk] != "TZ=UTC\nPASS=oldsecret\n" {
		t.Errorf("written: %v", f.Written)
	}
	if err := sys.AllowedFile(bk); err != nil {
		t.Error(err)
	}
	if err := sys.AllowedWrite("rm", []string{"-f", bk}); err != nil {
		t.Error(err)
	}
	if _, err := m.Plan(ctx, q); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "changed on disk") {
		t.Errorf("stale: %v", err)
	}
	if _, err := m.Plan(ctx, Request{Action: "env", Name: "media", Env: next}); !errors.Is(err, ErrInput) {
		t.Errorf("unchanged: %v", err)
	}
	if _, err := m.Plan(ctx, Request{Action: "env", Name: "dozzle", Env: "A=1"}); !errors.Is(err, ErrInput) {
		t.Errorf("not managed: %v", err)
	}
	if _, err := m.Env("dozzle", true); !errors.Is(err, ErrInput) {
		t.Errorf("read, not managed: %v", err)
	}
}

// A .env compose can't read isn't saved, and the piece of it that compose
// quotes isn't passed on.
func TestEditEnvBad(t *testing.T) {
	m, f, _ := envSetup(t, "A=1\n")
	f.Exit[envCheck] = 1
	for _, said := range []string{ // Compose 5.8.1's, and an older one's
		`failed to read /run/packrat/stack-check.env: line 2: unexpected character "!" in variable name "hunter2 !oops"`,
		`failed to read /run/packrat/stack-check.env: line 2: unexpected character "!" in variable name near "hunter2 !oops\n"`,
		`failed to read /run/packrat/stack-check.env: line 2: unterminated quoted value "hunter2`,
	} {
		f.Stderr = map[string]string{envCheck: said}
		_, err := m.Plan(context.Background(), Request{Action: "env", Name: "media", Env: "A=1\nhunter2 !oops\n"})
		if !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "line 2: un") || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("bad: %v", err)
		}
	}
}

// A new .env: nothing to keep, and one that appears after the review is
// never written over.
func TestNewEnv(t *testing.T) {
	m, f, file := envSetup(t, "")
	ctx := context.Background()
	q := Request{Action: "env", Name: "media", Env: "A=1", Base: NoEnv}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.Commands) != 1 || !strings.Contains(pl.Commands[0], "new, root only") {
		t.Errorf("commands: %q", pl.Commands)
	}
	q.Revision = pl.Revision
	f.OnRun = func(cmd string) {
		if cmd == envCheck {
			f.Written[file] = "B=2\n"
		}
	}
	if res, err := m.Apply(ctx, q, ""); err != nil || res.OK || f.Written[file] != "B=2\n" {
		t.Fatalf("wrote over a new file: %+v %v", res, err)
	}
	f.OnRun = nil
	if _, err := m.Plan(ctx, q); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "changed on disk") {
		t.Errorf("appeared: %v", err)
	}
	delete(f.Written, file)
	if res, err := m.Apply(ctx, q, ""); err != nil || !res.OK || f.Written[file] != "A=1\n" {
		t.Errorf("new: %+v %v", res, err)
	}
	// a service with env_file: .env can't be checked before it is there
	delete(f.Written, file)
	f.Exit[envCheck] = 1
	f.Stderr = map[string]string{envCheck: "env file " + file + " not found: stat " + file + ": no such file or directory"}
	if pl, err := m.Plan(ctx, q); err != nil || pl.Check != nil || !strings.Contains(strings.Join(pl.Notes, " "), "env_file") {
		t.Errorf("env_file: %+v %v", pl, err)
	}
}

func TestEnvStillUsed(t *testing.T) {
	m, f, _ := envSetup(t, "TAG=1\nTAGS=2\n")
	f.Written[stacks+"/media/compose.yaml"] = "services:\n  a:\n    image: x:${TAG:-latest}\n"
	pl, err := m.Plan(context.Background(), Request{Action: "env", Name: "media", Env: ""})
	if err != nil {
		t.Fatal(err)
	}
	w := strings.Join(pl.Warnings, "\n")
	if !strings.Contains(w, "still uses TAG,") || strings.Contains(w, "TAGS") {
		t.Errorf("warnings: %s", w)
	}
}

// Two edits within a second, or after the clock went back, each keep the
// version before; the newest ten stay (#437).
func TestVersionsWithinASecond(t *testing.T) {
	m, f, _ := envSetup(t, "A=0\n")
	const prefix = "/etc/packrat/backup/stack-media-.env."
	kept := func() []string {
		var l []string
		for p := range f.Written {
			if strings.HasPrefix(p, prefix) {
				l = append(l, p)
			}
		}
		slices.Sort(l)
		f.Globs[prefix+"*"] = l
		return l
	}
	if f.Globs == nil {
		f.Globs = map[string][]string{}
	}
	now := m.Now()
	m.Now = func() time.Time { return now }
	edit := func(i int) *Plan {
		t.Helper()
		kept()
		q := Request{Action: "env", Name: "media", Env: fmt.Sprintf("A=%d\n", i)}
		pl, err := m.Plan(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		q.Revision = pl.Revision
		if res, err := m.Apply(context.Background(), q, "alex"); err != nil || !res.OK {
			t.Fatalf("%+v %v", res, err)
		}
		return pl
	}
	for i := 1; i <= 3; i++ {
		edit(i)
	}
	now = now.Add(-time.Hour) // the clock went back
	edit(4)
	l := kept()
	if len(l) != 4 {
		t.Fatalf("kept %v", l)
	}
	for i, p := range l {
		if f.Written[p] != fmt.Sprintf("A=%d\n", i) {
			t.Errorf("%s: %q", p, f.Written[p])
		}
		if err := sys.AllowedFile(p); err != nil {
			t.Error(err)
		}
	}
	for i := 5; i <= 10; i++ {
		edit(i)
	}
	l = kept()
	f.OK = append(f.OK, "rm -f "+l[0])
	if pl := edit(11); !slices.Contains(pl.Commands, "rm -f "+l[0]+"   (keeps the last 10)") || strings.Contains(strings.Join(pl.Commands, "\n"), "rm -f "+l[1]) {
		t.Errorf("the oldest one goes: %v", pl.Commands)
	}
}
