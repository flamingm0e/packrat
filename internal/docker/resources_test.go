package docker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/sys"
)

// recorded on the dev VM: dozzle and whoami running; busybox and
// hello-world unused; the volume old_postgres-data unused; test_net
// unused and inside the LAN 192.168.122.0/24.
func resRig(t *testing.T) (*Manager, *sys.Fake) {
	t.Helper()
	ids := func(file string) string {
		b, _ := os.ReadFile("testdata/res/" + file)
		var out []string
		for _, l := range strings.Split(string(b), "\n") {
			var x struct{ ID string }
			if json.Unmarshal([]byte(l), &x) == nil && x.ID != "" {
				out = append(out, x.ID)
			}
		}
		return strings.Join(out, " ")
	}
	f := &sys.Fake{Dir: "testdata/res", Commands: map[string]string{
		"docker volume inspect old_postgres-data":     "volume.json",
		"docker system df -v --format json":           "df.json",
		"docker ps -a --no-trunc --format json":       "ps.json",
		"docker container inspect " + ids("ps.json"):  "ctr.json",
		"docker network ls --no-trunc --format json":  "netls.json",
		"docker network inspect " + ids("netls.json"): "net.json",
		"docker info --format {{json .}}":             "info.json",
	}}
	f.Commands["docker version --format json"] = "version.json"
	return &Manager{Host: f, Store: &config.Store{Dir: t.TempDir()}, LAN: func() string { return "192.168.122.0/24" }}, f
}

func TestReadResources(t *testing.T) {
	m, _ := resRig(t)
	r, err := m.ReadResources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !r.Running || len(r.Images) != 4 || len(r.Volumes) != 1 || len(r.Networks) != 6 {
		t.Fatalf("resources = %+v", r)
	}
	used := map[string]int{}
	for _, im := range r.Images {
		used[strings.Join(im.Tags, ",")] = len(im.Used)
		if im.Size <= 0 || im.Created.IsZero() {
			t.Errorf("image %+v", im)
		}
	}
	if used["amir20/dozzle:latest"] != 1 || used["traefik/whoami:latest"] != 1 || used["busybox:latest"] != 0 || used["hello-world:latest"] != 0 {
		t.Errorf("used = %v", used)
	}
	for _, im := range r.Images {
		if len(im.Used) > 0 && (im.Used[0].Stack == "" || im.Used[0].State != "running") {
			t.Errorf("use = %+v", im.Used[0])
		}
	}
	if v := r.Volumes[0]; v.Name != "old_postgres-data" || v.Size != 20970000 || len(v.Used) != 0 {
		t.Errorf("volume = %+v", v)
	}
	if r.Space.VolumesUnused != 20970000 || r.Space.ImagesUnused <= 0 || r.Space.ImagesUnused >= r.Space.Images {
		t.Errorf("space = %+v", r.Space)
	}
	var test, dozzle *Network
	for i, n := range r.Networks {
		switch n.Name {
		case "test_net":
			test = &r.Networks[i]
		case "dozzle_default":
			dozzle = &r.Networks[i]
		}
	}
	if !r.Networks[0].Builtin || test == nil || test.Clash == "" || len(test.Used) != 0 || dozzle == nil || len(dozzle.Used) != 1 || dozzle.Clash != "" {
		t.Errorf("networks = %+v", r.Networks)
	}
}

func TestPlanResource(t *testing.T) {
	m, f := resRig(t)
	ctx := context.Background()
	allowed := func(pl *ResourcePlan) {
		t.Helper()
		for _, c := range pl.cmds {
			if err := sys.AllowedWrite(c[0], c[1:]); err != nil {
				t.Error(err)
			}
		}
	}
	pl, err := m.PlanResource(ctx, ResourceRequest{Action: "images-unused"})
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.cmds) != 1 || len(pl.cmds[0]) != 5 || !strings.Contains(pl.Lost, "busybox") || !strings.Contains(pl.Lost, "hello-world") {
		t.Errorf("images-unused = %+v", pl)
	}
	allowed(pl)
	if _, err := m.PlanResource(ctx, ResourceRequest{Action: "images-untagged"}); !errors.Is(err, ErrInput) {
		t.Errorf("no untagged images: %v", err)
	}
	// an image a container uses stays
	r, _ := m.ReadResources(ctx)
	for _, im := range r.Images {
		_, err := m.PlanResource(ctx, ResourceRequest{Action: "image-rm", ID: im.ID})
		if (len(im.Used) > 0) != errors.Is(err, ErrInput) {
			t.Errorf("image-rm %v: %v", im.Tags, err)
		}
	}
	// a short ID, as the list shows it
	for _, im := range r.Images {
		_, err := m.PlanResource(ctx, ResourceRequest{Action: "image-rm", ID: strings.TrimPrefix(im.ID, "sha256:")[:12]})
		if (len(im.Used) > 0) != errors.Is(err, ErrInput) {
			t.Errorf("image-rm short %v: %v", im.Tags, err)
		}
	}
	// a volume: by name, typed
	q := ResourceRequest{Action: "volume-rm", Name: "old_postgres-data"}
	pl, err = m.PlanResource(ctx, q)
	if err != nil || pl.Commands[0] != "docker volume rm old_postgres-data" || !strings.Contains(pl.Lost, "21.0 MB") && !strings.Contains(pl.Lost, "20.0 MiB") {
		t.Errorf("volume-rm: %v %+v", err, pl)
	}
	allowed(pl)
	q.Revision = pl.Revision
	if _, err := m.ApplyResource(ctx, q); !errors.Is(err, ErrInput) {
		t.Errorf("without the name typed: %v", err)
	}
	q.Confirm = q.Name
	f.Commands["docker volume rm old_postgres-data"] = ""
	if _, err := m.ApplyResource(ctx, q); err != nil {
		t.Errorf("typed: %v", err)
	}
	// networks: test_net only; Docker's own and used ones stay
	pl, err = m.PlanResource(ctx, ResourceRequest{Action: "networks-unused"})
	if err != nil || len(pl.cmds[0]) != 4 || !strings.Contains(pl.Lost, "test_net") {
		t.Errorf("networks-unused: %v %+v", err, pl)
	}
	allowed(pl)
	for _, n := range []string{"bridge", "dozzle_default"} {
		if _, err := m.PlanResource(ctx, ResourceRequest{Action: "network-rm", ID: n}); !errors.Is(err, ErrInput) {
			t.Errorf("network-rm %s: %v", n, err)
		}
	}
	pl, _ = m.PlanResource(ctx, ResourceRequest{Action: "build-cache"})
	allowed(pl)
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{"101.5MB": 101500000, "13.3kB": 13300, "0B": 0, "1.4GB": 1400000000, "x": -1} {
		if got := parseSize(in); got != want {
			t.Errorf("%q = %d", in, got)
		}
	}
}

func TestIncompleteUsageBlocksRemoval(t *testing.T) {
	for _, cmd := range []string{"docker ps", "docker container inspect"} {
		m, f := resRig(t)
		for k := range f.Commands {
			if strings.HasPrefix(k, cmd) {
				delete(f.Commands, k)
			}
		}
		if _, err := m.PlanResource(context.Background(), ResourceRequest{Action: "images-unused"}); err == nil {
			t.Fatalf("offered unused images after %s failed", cmd)
		}
	}
}

func TestVolumeChangedSinceReview(t *testing.T) {
	m, f := resRig(t)
	ctx := context.Background()
	q := ResourceRequest{Action: "volume-rm", Name: "old_postgres-data", Confirm: "old_postgres-data"}
	p, err := m.PlanResource(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = p.Revision
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(f.Dir)); err != nil {
		t.Fatal(err)
	}
	f.Dir = dir
	for _, change := range [][3]string{{"df.json", "20.97MB", "100GB"}, {"volume.json", "2026-12-06", "2026-12-10"}} {
		path := dir + "/" + change[0]
		old, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(old), change[1], change[2])), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := m.ApplyResource(ctx, q); err == nil || !strings.Contains(err.Error(), "changed") {
			t.Errorf("changed %s: %v", change[0], err)
		}
		if err := os.WriteFile(path, old, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProxyPorts(t *testing.T) {
	ports := proxyPorts("127.0.0.1:443->443/tcp, [::1]:79-81->79-81/tcp, 0.0.0.0:80->80/udp")
	if len(ports) != 2 || ports[0].Port != 443 || ports[1].Port != 80 {
		t.Fatal(ports)
	}
}

// #211: a container removed between docker ps and inspect (compose
// recreating it) is listed again, not reported as a failure.
func TestUsageRace(t *testing.T) {
	m, f := resRig(t)
	var inspect string
	for k := range f.Commands {
		if strings.HasPrefix(k, "docker container inspect") {
			inspect = k
		}
	}
	f.Exit = map[string]int{inspect: 1}
	f.Stderr = map[string]string{inspect: "Error: No such container: 0123"}
	n := 0
	f.OnRun = func(line string) {
		if line == inspect {
			if n++; n == 2 {
				delete(f.Exit, inspect)
			}
		}
	}
	if _, err := m.PlanResource(context.Background(), ResourceRequest{Action: "images-unused"}); err != nil {
		t.Fatalf("after one race: %v", err)
	}
	// a race that persists still fails, and so does any other inspect error
	for _, stderr := range []string{"Error: No such container: 0123", "Cannot connect to the Docker daemon"} {
		m, f := resRig(t)
		f.Exit = map[string]int{inspect: 1}
		f.Stderr = map[string]string{inspect: stderr}
		if _, err := m.PlanResource(context.Background(), ResourceRequest{Action: "images-unused"}); err == nil {
			t.Errorf("%q: offered unused images", stderr)
		}
	}
}
