package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/jobs"
)

// ctr is a container as docker container inspect has it.
type ctr struct {
	id, service, name, image, status, health string
	restarts                                 int
	started                                  time.Time
}

// upRig: dozzle's stack, whose container runs image a of amir20/dozzle.
type upRig struct {
	*updRig
	j    *fakeJobs
	keep map[string]string
	log  []string
}

func newUpRig(t *testing.T) *upRig {
	g := &upRig{updRig: newUpdRig(t), j: &fakeJobs{}, keep: map[string]string{}}
	g.m.Jobs = g.j
	g.runs(t, doz+":latest a", who+":latest b", map[string]string{"a": "1", "b": "2"})
	g.f.OK = []string{"zfs ", "docker tag ", "docker image rm "}
	g.is(t, ctr{image: "a", status: "running", started: g.now.Add(-time.Hour)})
	g.f.Commands["docker compose -p dozzle -f "+stacks+"/dozzle/compose.yaml logs --no-color --no-log-prefix --timestamps --tail 8 dozzle"] = ""
	return g
}

func (g *upRig) is(t *testing.T, c ctr) {
	t.Helper()
	health := ""
	if c.health != "" {
		health = fmt.Sprintf(`,"Health":{"Status":%q}`, c.health)
	}
	g.fixture(t, "docker container inspect "+dozzleID, fmt.Sprintf(`[{"Id":%q,"Name":"/dozzle-dozzle-1","Image":"sha256:%s","RestartCount":%d,"State":{"Status":%q,"StartedAt":%q,"ExitCode":1%s},
		"Config":{"Image":"amir20/dozzle:latest","Labels":{"com.docker.compose.service":"dozzle","com.docker.compose.project":"dozzle"}}}]`,
		dozzleID, hex64(c.image), c.restarts, c.status, c.started.Format(time.RFC3339Nano), health))
}

func (g *upRig) pulled(t *testing.T, image string) {
	g.fixture(t, "docker image inspect amir20/dozzle:latest", fmt.Sprintf(`[{"Id":"sha256:%s"}]`, hex64(image)))
}

func (g *upRig) step(kind string, job int64) (bool, error) {
	if g.keep["stack-since"] == "" {
		g.keep["stack-since"] = g.now.UTC().Format(time.RFC3339)
	}
	return g.m.StackStep(context.Background(), jobs.StackStep{Job: job, Name: "dozzle", Kind: kind, Keep: g.keep, Log: func(l string) { g.log = append(g.log, l) }})
}

func (g *upRig) next() { g.keep, g.log = map[string]string{}, nil }

func (g *upRig) past() *past { return g.m.pasts()["dozzle"] }

// update runs an update that brings image to, which then is as c says.
func (g *upRig) update(t *testing.T, job int64, to string, c ctr) error {
	t.Helper()
	g.next()
	g.pulled(t, to)
	if _, err := g.step("stack-swap", job); err != nil {
		t.Fatal(err)
	}
	g.keep["stack-since"] = g.now.UTC().Format(time.RFC3339)
	c.image = to
	c.started = g.now
	g.is(t, c)
	if done, err := g.step("stack-watch", job); done || err != nil {
		t.Fatalf("watched for no time: %v %v", done, err)
	}
	g.now = g.now.Add(2*time.Minute + time.Second)
	done, err := g.step("stack-watch", job)
	if err != nil {
		return err
	}
	if !done {
		return fmt.Errorf("still waiting")
	}
	_, err = g.step("stack-updated", job)
	return err
}

func (g *upRig) imageRm() []string {
	var out []string
	for _, c := range g.f.Calls {
		if strings.HasPrefix(c, "docker image rm ") {
			out = append(out, c[len("docker image rm sha256:"):][:1])
		}
	}
	return out
}

func (g *upRig) untagged(t *testing.T, ids ...string) {
	for _, id := range ids {
		g.fixture(t, "docker image inspect sha256:"+hex64(id), fmt.Sprintf(`[{"Id":"sha256:%s","RepoTags":[]}]`, hex64(id)))
	}
}

func TestUpdateKeepsThePreviousImages(t *testing.T) {
	g := newUpRig(t)
	ok := ctr{status: "running"}
	g.untagged(t, "a", "b", "c", "d")
	// nothing newer: nothing to go back from
	if err := g.update(t, 1, "a", ok); err != nil || g.past() != nil {
		t.Fatalf("no change: %v %+v", err, g.past())
	}
	if err := g.update(t, 2, "c", ok); err != nil {
		t.Fatal(err)
	}
	if p := g.past(); p.State != "ok" || len(p.Old) != 1 || p.Old[0].ID != "sha256:"+hex64("a") || p.Old[0].Name != doz+":latest" || len(g.imageRm()) != 0 {
		t.Fatalf("after an update: %+v, removed %v", p, g.imageRm())
	}
	// Remove untagged leaves it
	if k := g.m.keptImages(); k["sha256:"+hex64("a")] != "dozzle" {
		t.Errorf("kept %v", k)
	}
	// the next one that comes up removes it
	if err := g.update(t, 3, "d", ok); err != nil {
		t.Fatal(err)
	}
	if p := g.past(); p.Old[0].ID != "sha256:"+hex64("c") || !slices.Equal(g.imageRm(), []string{"a"}) {
		t.Fatalf("after two: %+v, removed %v", p, g.imageRm())
	}
}

func TestUpdateThatDoesNotComeUp(t *testing.T) {
	g := newUpRig(t)
	g.untagged(t, "a", "c", "d")
	crash := ctr{status: "restarting", restarts: 4}
	err := g.update(t, 1, "c", crash)
	if err == nil || !strings.Contains(err.Error(), "dozzle-dozzle-1 doesn't stay up. It restarted 4 times") {
		t.Fatalf("crash loop: %v", err)
	}
	if p := g.past(); p.State != "failed" || p.Old[0].ID != "sha256:"+hex64("a") {
		t.Fatalf("%+v", p)
	}
	// a newer one fails too: the way back is still to the one that ran
	if err := g.update(t, 2, "d", ctr{status: "exited"}); err == nil || !strings.Contains(err.Error(), "It stopped (exit code 1)") {
		t.Fatalf("stopped: %v", err)
	}
	if p := g.past(); p.Old[0].ID != "sha256:"+hex64("a") || !slices.Equal(p.Stale, []string{"sha256:" + hex64("c")}) || len(g.imageRm()) != 0 {
		t.Fatalf("%+v, removed %v", p, g.imageRm())
	}
	ov, _ := g.m.Read(context.Background())
	if u := ov.Stacks[0].Updated; u == nil || u.State != "failed" || u.Trouble != "dozzle-dozzle-1 doesn't stay up" || !slices.Equal(u.Back, []string{doz + ":latest"}) {
		t.Fatalf("page: %+v", u)
	}

	// going back
	ctx := context.Background()
	cfg := `{"services":{"dozzle":{"image":"amir20/dozzle:latest"}}}`
	conf := "docker compose -p dozzle -f " + stacks + "/dozzle/compose.yaml config --format json"
	g.fixture(t, conf, cfg)
	q := Request{Action: "rollback", Name: "dozzle"}
	pl, err := g.m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if pl.Commands[0] != "docker tag sha256:"+hex64("a")+" amir20/dozzle:latest" || !strings.HasSuffix(pl.Commands[1], " up -d") || pl.Pkr != "pkr stack rollback dozzle" {
		t.Fatalf("rollback = %q", pl.Commands)
	}
	q.Revision = pl.Revision // it doesn't queue behind other stacks' updates
	if _, err := g.m.Apply(ctx, q, "x"); err != nil || slices.Contains(g.j.got.Disks, jobs.StackUpdates) {
		t.Fatalf("job = %+v %v", g.j.got, err)
	}
	g.next()
	if _, err := g.step("stack-note", 3); err != nil {
		t.Fatal(err)
	}
	g.is(t, ctr{image: "a", status: "running", started: g.now})
	g.now = g.now.Add(3 * time.Minute)
	if done, err := g.step("stack-watch", 3); !done || err != nil {
		t.Fatalf("back: %v %v", done, err)
	}
	if _, err := g.step("stack-updated", 3); err != nil {
		t.Fatal(err)
	}
	if p := g.past(); p.State != "back" || len(p.Old) != 0 || !slices.Contains(p.Stale, "sha256:"+hex64("d")) {
		t.Fatalf("%+v", p)
	}
	if _, err := g.m.Plan(ctx, q); err == nil {
		t.Error("offered twice")
	}
	// pull_policy: always fetches the newest at each start
	_ = g.m.setPast("dozzle", func(p *past) *past {
		p.Old = []oldImage{{Name: doz + ":latest", ID: "sha256:" + hex64("a"), Services: []string{"dozzle"}}}
		return p
	})
	g.fixture(t, conf, `{"services":{"dozzle":{"image":"amir20/dozzle:latest","pull_policy":"always"}}}`)
	if _, err := g.m.Plan(ctx, q); err == nil || !strings.Contains(err.Error(), "pull_policy") {
		t.Errorf("pull_policy: %v", err)
	}
	if pl, err := g.m.Plan(ctx, Request{Action: "redeploy", Name: "dozzle"}); err != nil || pl.Update.NoBack == "" {
		t.Errorf("the update's review doesn't say so: %+v %v", pl, err)
	}
	g.fixture(t, conf, `{"services":{"dozzle":{"image":"amir20/dozzle:v9"}}}`)
	if _, err := g.m.Plan(ctx, q); err == nil || !strings.Contains(err.Error(), "no longer has") {
		t.Errorf("another image: %v", err)
	}
}

func TestWatch(t *testing.T) {
	for _, c := range []struct {
		name string
		at   time.Duration // since the start
		c    ctr
		up   time.Duration // since the container last started
		want string        // ok, wait, or part of the error
	}{
		{"up", 2 * time.Minute, ctr{status: "running"}, 2 * time.Minute, "ok"},
		{"restarted once, and stayed", 2 * time.Minute, ctr{status: "running", restarts: 1}, 90 * time.Second, "ok"},
		{"just restarted", 2 * time.Minute, ctr{status: "running", restarts: 1}, 5 * time.Second, "wait"},
		{"up between two crashes", 2 * time.Minute, ctr{status: "running", restarts: 3}, 35 * time.Second, "restarted 3 times"},
		{"healthy", 2 * time.Minute, ctr{status: "running", health: "healthy"}, 2 * time.Minute, "ok"},
		{"unhealthy", 2 * time.Minute, ctr{status: "running", health: "unhealthy"}, 2 * time.Minute, "health check fails"},
		{"slow start", 5 * time.Minute, ctr{status: "running", health: "starting"}, 5 * time.Minute, "wait"},
		{"too slow", 10 * time.Minute, ctr{status: "running", health: "starting"}, 10 * time.Minute, "still says starting"},
	} {
		g := newUpRig(t)
		g.pulled(t, "c")
		if _, err := g.step("stack-swap", 1); err != nil {
			t.Fatal(err)
		}
		g.now = g.now.Add(c.at)
		c.c.image, c.c.started = "c", g.now.Add(-c.up)
		g.is(t, c.c)
		done, err := g.step("stack-watch", 1)
		got := map[bool]string{true: "ok", false: "wait"}[done]
		if err != nil {
			got = err.Error()
		}
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: %s", c.name, got)
		}
	}
}

// A stack in a dataset of its own: a snapshot before each update, the
// newest three kept.
func TestUpdateSnapshots(t *testing.T) {
	g := newUpRig(t)
	inv, _ := g.m.Inventory(context.Background())
	inv.Pools[0].Datasets = append(inv.Pools[0].Datasets, inv.Pools[0].Datasets[0])
	d := &inv.Pools[0].Datasets[len(inv.Pools[0].Datasets)-1]
	d.Name, d.Mountpoint = "NASPool/apps/dozzle", stacks+"/dozzle"
	pl, err := g.m.Plan(context.Background(), Request{Action: "redeploy", Name: "dozzle"})
	if err != nil || pl.Update.Snapshot != "NASPool/apps/dozzle" || len(pl.Commands) != 3 || pl.Commands[1] != "zfs snapshot NASPool/apps/dozzle@packrat-update-<date>-<time>" {
		t.Fatalf("%+v %v", pl, err)
	}
	g.untagged(t, "a", "c", "d", "e", "f")
	for i, to := range []string{"c", "d", "e", "f"} {
		if err := g.update(t, int64(i+1), to, ctr{status: "running"}); err != nil {
			t.Fatal(err)
		}
	}
	var took, gone []string
	for _, c := range g.f.Calls {
		if strings.HasPrefix(c, "zfs snapshot ") {
			took = append(took, strings.TrimPrefix(c, "zfs snapshot "))
		}
		if strings.HasPrefix(c, "zfs destroy ") {
			gone = append(gone, strings.TrimPrefix(c, "zfs destroy "))
		}
	}
	if len(took) != 4 || !slices.Equal(gone, took[:1]) || len(g.past().Snaps) != 3 {
		t.Errorf("took %v, removed %v", took, gone)
	}
	// no snapshot, no update: the containers are left as they are
	g.f.OK = []string{"docker image rm "}
	g.next()
	g.pulled(t, "a")
	if _, err := g.step("stack-swap", 9); err == nil || !strings.Contains(err.Error(), "left as they are") {
		t.Errorf("no snapshot: %v", err)
	}
}

func TestUpdateCutOff(t *testing.T) {
	g := newUpRig(t)
	g.pulled(t, "c")
	if _, err := g.step("stack-swap", 7); err != nil {
		t.Fatal(err)
	}
	g.m.JobDone(&jobs.Job{ID: 7, Task: jobs.UpdateStack, State: jobs.Failed, Result: "Start the new containers failed (exit 1): port is already allocated"})
	if p := g.past(); p.State != "failed" || !strings.Contains(p.Rest, "port is already allocated") || len(p.Old) != 1 {
		b, _ := json.Marshal(p)
		t.Errorf("%s", b)
	}
	// unmanaged: forgotten
	if err := g.m.Store.PutStacks(nil, []string{"dozzle"}); err != nil {
		t.Fatal(err)
	}
	g.m.forgetGone()
	if g.past() != nil {
		t.Error("still remembered")
	}
}

func TestDatabases(t *testing.T) {
	for in, want := range map[string]bool{"postgres:17": true, "ghcr.io/immich-app/postgres:14": true, "docker.io/library/mariadb": true, "valkey/valkey:8": false, "jellyfin/jellyfin": false, "postgres@sha256:00": true, "reg.lan:5000/mysql:8": true} {
		if isDatabase(in) != want {
			t.Error(in)
		}
	}
}
