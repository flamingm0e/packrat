package docker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/registry"
	"packrat/internal/sys"
)

type memKV struct {
	mu sync.Mutex
	m  map[string]string
}

func (k *memKV) Value(s string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.m[s], nil
}

func (k *memKV) SetValue(s, v string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.m[s] = v
	return nil
}

func hex64(c string) string { return strings.Repeat(c, 64) }

const (
	dozzleID = "4d6e6c851d304e7268c5a7b82cc20ca5c181d767dd56b5dfb36e8764987d5b0e"
	whoamiID = "e54ccda776d7cb1dd9635f9112035426a869f3ca638a0443864806de2c989a83"
)

// updRig: dozzle and whoami managed, each from an image with one digest.
type updRig struct {
	m     *Manager
	f     *sys.Fake
	now   time.Time
	reg   map[string]string // what the registries answer, by repository
	asked []string
	sent  []string
}

// runs sets the image each container was made from, as repository@ID, and
// the digests Docker has for the images.
func (g *updRig) runs(t *testing.T, dozzle, whoami string, digests map[string]string) {
	t.Helper()
	ctr := func(id, x string) string {
		name, img, _ := strings.Cut(x, " ")
		return fmt.Sprintf(`{"Id":%q,"Image":"sha256:%s","Config":{"Image":%q}}`, id, hex64(img), name)
	}
	g.fixture(t, "docker container inspect "+dozzleID+" "+whoamiID, "["+ctr(dozzleID, dozzle)+","+ctr(whoamiID, whoami)+"]")
	_, a, _ := strings.Cut(dozzle, " ")
	_, b, _ := strings.Cut(whoami, " ")
	var is []string
	for _, x := range []string{a, b} {
		if d := digests[x]; d != "" {
			is = append(is, fmt.Sprintf(`{"Id":"sha256:%s","RepoDigests":["x@sha256:%s"]}`, hex64(x), hex64(d)))
		} else {
			is = append(is, fmt.Sprintf(`{"Id":"sha256:%s","RepoTags":["x:1"],"RepoDigests":[]}`, hex64(x)))
		}
	}
	g.fixture(t, "docker image inspect sha256:"+hex64(a)+" sha256:"+hex64(b), "["+strings.Join(is, ",")+"]")
}

func (g *updRig) fixture(t *testing.T, cmd, out string) {
	t.Helper()
	f := filepath.Join(t.TempDir(), "out")
	if err := os.WriteFile(f, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	wd, _ := filepath.Abs("testdata")
	rel, err := filepath.Rel(wd, f)
	if err != nil {
		t.Fatal(err)
	}
	g.f.Commands[cmd] = rel
}

func (g *updRig) states(t *testing.T) string {
	t.Helper()
	ov, err := g.m.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range ov.Stacks {
		if s.Managed {
			out = append(out, s.Name+"="+s.Update)
		}
	}
	return strings.Join(out, " ")
}

func newUpdRig(t *testing.T) *updRig {
	m, f := setup(t)
	g := &updRig{m: m, f: f, now: time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC), reg: map[string]string{}}
	m.Now = func() time.Time { return g.now }
	m.KV = &memKV{m: map[string]string{}}
	var mu sync.Mutex
	m.lookup = func(_ context.Context, r registry.Ref) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		g.asked = append(g.asked, r.Repo)
		switch d := g.reg[r.Repo]; d {
		case "":
			return "", errors.New("can't reach " + r.Host)
		case "limited":
			return "", registry.ErrLimited
		default:
			return d, nil
		}
	}
	m.Notify = func(_ context.Context, title, detail string) error {
		g.sent = append(g.sent, title+"|"+detail)
		return nil
	}
	if err := m.Store.SaveStacks(config.Stacks{Stacks: []config.Stack{
		{Name: "dozzle", Dir: stacks + "/dozzle", Files: []string{stacks + "/dozzle/compose.yaml"}},
		{Name: "whoami", Dir: stacks + "/whoami", Files: []string{stacks + "/whoami/compose.yaml"}}}}); err != nil {
		t.Fatal(err)
	}
	return g
}

const doz, who = "amir20/dozzle", "traefik/whoami"

func TestUpdateCheck(t *testing.T) {
	g := newUpdRig(t)
	ctx := context.Background()
	g.runs(t, doz+":latest a", who+":latest b", map[string]string{"a": "1", "b": "2"})
	if s := g.states(t); s != "dozzle= whoami=" {
		t.Errorf("before: %s", s)
	}
	g.reg[doz], g.reg[who] = "sha256:"+hex64("9"), "sha256:"+hex64("2")
	if err := g.m.check(ctx, checkFor{tell: true}); err != nil {
		t.Fatal(err)
	}
	if s := g.states(t); s != "dozzle=newer whoami=current" {
		t.Errorf("checked: %s", s)
	}
	if len(g.sent) != 1 || g.sent[0] != "dozzle has a newer image|dozzle: amir20/dozzle:latest" {
		t.Errorf("sent %q", g.sent)
	}
	// nothing new: no second message; not due for a day
	if g.m.due() {
		t.Error("due at once")
	}
	g.now = g.now.Add(24 * time.Hour)
	if !g.m.due() {
		t.Error("not due after a day")
	}
	if err := g.m.check(ctx, checkFor{tell: true}); err != nil || len(g.sent) != 1 {
		t.Errorf("%v, sent %q", err, g.sent)
	}
	// updated, to an image newer still than the one the check found: not
	// "newer", but not known until it's looked up
	g.runs(t, doz+":latest c", who+":latest b", map[string]string{"c": "a", "b": "2"})
	if s := g.states(t); s != "dozzle= whoami=current" {
		t.Errorf("updated: %s", s)
	}
	g.reg[doz], g.asked = "sha256:"+hex64("a"), nil
	g.m.checkNew(ctx)
	if s := g.states(t); s != "dozzle=current whoami=current" || len(g.asked) != 1 {
		t.Errorf("after: %s, asked %v", s, g.asked)
	}
	for _, c := range g.f.Calls {
		if strings.Contains(c, "pull") {
			t.Errorf("ran %s", c)
		}
	}
}

func TestUpdateCheckSaysWhatItCannotTell(t *testing.T) {
	g := newUpdRig(t)
	ctx := context.Background()
	// built here, and pinned: never looked up
	g.runs(t, "notes:latest a", who+"@sha256:"+hex64("2")+" b", map[string]string{"b": "2"})
	if err := g.m.check(ctx, checkFor{tell: true}); err != nil {
		t.Fatal(err)
	}
	if s := g.states(t); s != "dozzle=built whoami=pinned" || len(g.asked) != 0 {
		t.Errorf("%s, asked %v", s, g.asked)
	}
	// no registry answers: says so, isn't a check, and tries again in an hour
	g.now = g.now.Add(25 * time.Hour)
	g.runs(t, doz+":latest a", who+":latest b", map[string]string{"a": "1", "b": "2"})
	before := g.m.kept().Checked
	if err := g.m.check(ctx, checkFor{tell: true}); err != nil {
		t.Fatal(err)
	}
	if s := g.states(t); s != "dozzle=unchecked whoami=unchecked" || !g.m.kept().Checked.Equal(before) || g.m.due() {
		t.Errorf("offline: %s", s)
	}
	g.now = g.now.Add(time.Hour)
	if !g.m.due() {
		t.Error("not tried again")
	}
	// too many requests: that registry is left alone until the next day,
	// also by hand
	g.reg[doz], g.reg[who] = "limited", "limited"
	if err := g.m.CheckUpdates(ctx); err != nil {
		t.Fatal(err)
	}
	g.asked = nil
	if err := g.m.CheckUpdates(ctx); err != nil || len(g.asked) != 0 {
		t.Errorf("%v, asked %v", err, g.asked)
	}
	ov, _ := g.m.Read(ctx)
	if n := ov.Stacks[0].Containers[0].UpdateNote; !strings.Contains(n, "tries again tomorrow") {
		t.Errorf("note %q", n)
	}
	if ov.Updates.Unchecked != 2 || ov.Updates.Stacks != 0 || !ov.Updates.Daily {
		t.Errorf("%+v", ov.Updates)
	}
	if len(g.sent) != 0 {
		t.Errorf("sent %q", g.sent)
	}
}

// With Docker's containerd store an image built here has a digest too, and
// one whose tag moved on is known by its ID alone.
func TestUpdateCheckContainerdStore(t *testing.T) {
	g := newUpdRig(t)
	ctx := context.Background()
	g.runs(t, "handmade:1 a", who+":latest b", map[string]string{"a": "a", "b": "b"})
	img := func(id, identity string) string {
		return fmt.Sprintf(`{"Id":"sha256:%[1]s","RepoDigests":["x@sha256:%[1]s"],"Identity":{%[2]s}}`, hex64(id), identity)
	}
	insp := "docker image inspect sha256:" + hex64("a") + " sha256:" + hex64("b")
	g.fixture(t, insp, "["+img("a", `"Build":[{"Ref":"r"}]`)+","+img("b", `"Pull":[{"Repository":"r"}],"Build":[{"Ref":"r"}]`)+"]")
	g.reg[who] = "sha256:" + hex64("b")
	if err := g.m.check(ctx, checkFor{tell: true}); err != nil {
		t.Fatal(err)
	}
	if s := g.states(t); s != "dozzle=built whoami=current" {
		t.Error(s)
	}
	// a newer whoami was pulled by hand, and the container not recreated:
	// the old image has neither tag nor digest left, and wasn't built here
	g.fixture(t, insp, "["+img("a", `"Build":[{"Ref":"r"}]`)+fmt.Sprintf(`,{"Id":"sha256:%s","RepoTags":[],"RepoDigests":[],"Identity":{"Pull":[{"Repository":"r"}]}}]`, hex64("b")))
	g.reg[who] = "sha256:" + hex64("c")
	if err := g.m.check(ctx, checkFor{tell: true}); err != nil {
		t.Fatal(err)
	}
	if s := g.states(t); s != "dozzle=built whoami=newer" {
		t.Error(s)
	}
	g.reg[who] = "sha256:" + hex64("b")
	if err := g.m.check(ctx, checkFor{tell: true}); err != nil {
		t.Fatal(err)
	}
	// both images gone from the list: inspect fails, and prints []
	g.fixture(t, insp, "[]")
	g.f.Exit[insp] = 1
	if s := g.states(t); s != "dozzle= whoami=current" {
		t.Error(s)
	}
}

func TestUpdateCheckOff(t *testing.T) {
	g := newUpdRig(t)
	ctx := context.Background()
	g.runs(t, doz+":latest a", who+":latest b", map[string]string{"a": "1", "b": "2"})
	g.reg[doz], g.reg[who] = "sha256:"+hex64("9"), "sha256:"+hex64("9")
	if err := g.m.SetDaily(false); err != nil {
		t.Fatal(err)
	}
	g.m.checkNew(ctx)
	if g.m.due() || len(g.asked) != 0 {
		t.Errorf("asked %v with the check off", g.asked)
	}
	if rec, _ := g.m.Store.Stacks(); len(rec.Stacks) != 2 {
		t.Error("the stacks' records are gone")
	}
	// adopting another stack keeps the setting
	if err := g.m.Store.PutStacks([]config.Stack{{Name: "x", Dir: "/x", Files: []string{"/x/compose.yaml"}}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := g.m.Store.PutStacks(nil, []string{"x"}); err != nil {
		t.Fatal(err)
	}
	if rec, _ := g.m.Store.Stacks(); !rec.NoUpdateCheck {
		t.Error("the daily check came back on")
	}
	// by hand it still works, and whoever ran it needs no message later
	if err := g.m.CheckUpdates(ctx); err != nil {
		t.Fatal(err)
	}
	if s := g.states(t); s != "dozzle=newer whoami=newer" {
		t.Error(s)
	}
	if err := g.m.SetDaily(true); err != nil {
		t.Fatal(err)
	}
	if err := g.m.check(ctx, checkFor{tell: true}); err != nil || len(g.sent) != 0 {
		t.Errorf("%v, sent %q", err, g.sent)
	}
	// a message that couldn't be saved is said next time
	g.reg[doz] = "sha256:" + hex64("8")
	notify := g.m.Notify
	g.m.Notify = func(context.Context, string, string) error { return errors.New("no") }
	_ = g.m.check(ctx, checkFor{tell: true})
	g.m.Notify = notify
	if err := g.m.check(ctx, checkFor{tell: true}); err != nil || len(g.sent) != 1 {
		t.Errorf("%v, sent %q", err, g.sent)
	}
}
