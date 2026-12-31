package docker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/storage"
	"packrat/internal/sys"
)

const stacks = "/NASPool/apps/dockge/stacks"

// The dev VM: dozzle and whoami running from Dockge's stacks folder, and
// a stopped media stack beside them that uses the GPU and writes to the
// SnapRAID pool.
func setup(t *testing.T) (*Manager, *sys.Fake) {
	cmd := func(s, file string) string { return "docker compose -p " + s + " -f " + file + " config --format json" }
	f := &sys.Fake{Dir: "testdata", Exit: map[string]int{},
		Commands: map[string]string{
			"docker version --format json":                      "version.json",
			"docker info --format {{json .}}":                   "info.json",
			"docker compose version --short":                    "compose-version.txt",
			"docker compose ls --all --format json":             "compose-ls.json",
			"docker ps -a --no-trunc --format json":             "ps.json",
			"docker stats --no-stream --no-trunc --format json": "stats.json",
			cmd("dozzle", stacks+"/dozzle/compose.yaml"):        "config-dozzle.json",
			cmd("whoami", stacks+"/whoami/compose.yaml"):        "config-whoami.json",
			cmd("media", stacks+"/media/compose.yaml"):          "config-media.json",
		},
		Globs:    map[string][]string{stacks + "/*/compose.yaml": {stacks + "/dozzle/compose.yaml", stacks + "/media/compose.yaml", stacks + "/whoami/compose.yaml"}},
		Files:    map[string]string{stacks + "/media/compose.yaml": "media-compose.yaml", "/proc/self/mountinfo": "move/mountinfo"},
		ModTimes: map[string]time.Time{stacks + "/media/compose.yaml": time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)},
	}
	inv := &inventory.Inventory{Pools: []inventory.Pool{
		{Name: "NASPool", Engine: "zfs", Mountpoint: "/NASPool", Datasets: []storage.Dataset{{Name: "NASPool", Mountpoint: "/NASPool"}, {Name: "NASPool/apps", Mountpoint: "/NASPool/apps"}}},
		{Name: "mediaPool", Engine: "snapraid", Mountpoint: "/mnt/media", Members: []inventory.Member{{Device: "/mnt/data/disk1/", Role: "data"}}},
	}}
	m := &Manager{Host: f, Store: &config.Store{Dir: t.TempDir()}, Inventory: func(context.Context) (*inventory.Inventory, error) { return inv, nil },
		Now: func() time.Time { return time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC) }}
	return m, f
}

func TestOverview(t *testing.T) {
	m, _ := setup(t)
	ov, err := m.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !ov.Running || ov.Engine != "29.10.1" || ov.Compose != "5.8.1" || ov.DataRoot != "/var/lib/docker" || ov.Containers != 2 {
		t.Fatalf("overview = %+v", ov)
	}
	var names []string
	for _, s := range ov.Stacks {
		names = append(names, s.Name+":"+s.State)
	}
	if !slices.Equal(names, []string{"dozzle:running", "media:none", "whoami:running"}) {
		t.Fatalf("stacks = %v", names)
	}
	dz := ov.Stacks[0]
	c := dz.Containers[0]
	if c.Name != "dozzle-dozzle-1" || c.Service != "dozzle" || c.Ports != "8082→8080/tcp" || c.Memory != "81.95MiB" || c.CPU != "0.00%" || c.Shell != "docker exec -it dozzle-dozzle-1 sh" {
		t.Errorf("container = %+v", c)
	}
	if len(dz.Mounts) != 1 || dz.Mounts[0].Host != "/var/run/docker.sock" || dz.Mounts[0].Where != "not on a pool" || !dz.Mounts[0].ReadOnly {
		t.Errorf("dozzle mounts = %+v", dz.Mounts)
	}
	md := ov.Stacks[1]
	where := map[string]string{}
	for _, mt := range md.Mounts {
		where[mt.Host] = mt.Where
	}
	if where[stacks+"/media/config"] != "NASPool/apps · ZFS dataset" || where["/mnt/media"] != "mediaPool · SnapRAID + mergerfs" || where["media_cache"] != "Docker volume" {
		t.Errorf("media mounts = %v", where)
	}
	// only the read-write SnapRAID folder warns
	if len(md.Warnings) != 1 || !strings.Contains(md.Warnings[0], "/mnt/media/downloads") {
		t.Errorf("warnings = %q", md.Warnings)
	}
	if len(md.Devices) != 1 || !md.Devices[0].GPU || md.Devices[0].Host != "/dev/dri" || !strings.Contains(md.Compose, "jellyfin") || md.ComposeChanged == nil {
		t.Errorf("media = %+v", md)
	}
}

func TestNoDocker(t *testing.T) {
	m, f := setup(t)
	f.Missing = map[string]bool{"docker": true}
	if ov, err := m.Read(context.Background()); err != nil || ov.Installed || len(ov.Stacks) != 0 {
		t.Errorf("no docker = %+v %v", ov, err)
	}
}

func TestAdoptThenRedeploy(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	if _, err := m.Plan(ctx, Request{Action: "restart", Name: "dozzle"}); !errors.Is(err, ErrInput) {
		t.Errorf("acting on a stack Packrat doesn't manage: %v", err)
	}
	q := Request{Action: "adopt", Name: "dozzle"}
	pl, err := m.Plan(ctx, q)
	if err != nil || len(pl.Commands) != 0 || pl.Pkr != "pkr stack adopt dozzle" {
		t.Fatalf("adopt = %+v %v", pl, err)
	}
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q, ""); err != nil || !res.OK {
		t.Fatalf("apply = %+v %v", res, err)
	}
	rec, _ := m.Store.Stacks()
	if len(rec.Stacks) != 1 || rec.Stacks[0].Dir != stacks+"/dozzle" || rec.Stacks[0].Files[0] != stacks+"/dozzle/compose.yaml" {
		t.Errorf("record = %+v", rec)
	}
	if _, err := m.Plan(ctx, q); !errors.Is(err, ErrInput) {
		t.Error("adopting twice should be refused")
	}
	// Redeploy: the files as they are now, without a pull
	up := "docker compose -p dozzle -f " + stacks + "/dozzle/compose.yaml up -d"
	plain, err := m.Plan(ctx, Request{Action: "up", Name: "dozzle"})
	if err != nil || !slices.Equal(plain.Commands, []string{up}) || plain.Pkr != "pkr stack up dozzle" {
		t.Errorf("up = %+v %v", plain, err)
	}
	all := Request{Action: "up", Name: "dozzle", Recreate: true}
	if pl, err = m.Plan(ctx, all); err != nil || !slices.Equal(pl.Commands, []string{up + " --force-recreate"}) || pl.Pkr != "pkr stack up dozzle --recreate" {
		t.Errorf("up, every container = %+v %v", pl, err)
	}
	f.Commands[up+" --force-recreate"] = ""
	all.Revision = plain.Revision
	if _, err := m.Apply(ctx, all, ""); err != ErrStale {
		t.Errorf("the review was without recreate: %v", err)
	}
	all.Revision = pl.Revision
	if res, err := m.Apply(ctx, all, ""); err != nil || !res.OK || res.Job != nil || !slices.Contains(f.Calls, up+" --force-recreate") {
		t.Errorf("up = %+v %v", res, err)
	}
	q = Request{Action: "redeploy", Name: "dozzle"}
	pl, _ = m.Plan(ctx, q)
	want := []string{"docker compose -p dozzle -f " + stacks + "/dozzle/compose.yaml pull", "docker compose -p dozzle -f " + stacks + "/dozzle/compose.yaml up -d"}
	if !slices.Equal(pl.Commands, want) {
		t.Fatalf("redeploy = %q", pl.Commands)
	}
	// it runs as a job, not here
	j := &fakeJobs{}
	m.Jobs = j
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q, ""); err != nil || res.Job == nil || j.got.Task != "update-stack" || slices.Contains(f.Calls, want[0]) {
		t.Errorf("update = %+v %v", res, err)
	}
	// adopt a stack by its folder, and stop managing it again
	f.Globs["/NASPool/apps/dockhand/compose.yaml"] = nil
	f.Globs["/NASPool/apps/dockhand/compose.yml"] = []string{"/NASPool/apps/dockhand/compose.yml"}
	pl, err = m.Plan(ctx, Request{Action: "adopt", Dir: "/NASPool/apps/dockhand"})
	if err != nil || pl.Name != "dockhand" || pl.Pkr != "pkr stack adopt --dir /NASPool/apps/dockhand" {
		t.Errorf("adopt by folder = %+v %v", pl, err)
	}
	// a folder named like a running project elsewhere is refused (#70)
	f.Globs["/NASPool/apps/whoami/compose.yaml"] = []string{"/NASPool/apps/whoami/compose.yaml"}
	if _, err := m.Plan(ctx, Request{Action: "adopt", Dir: "/NASPool/apps/whoami"}); !errors.Is(err, ErrInput) || !strings.Contains(fmt.Sprint(err), "already lives in") {
		t.Errorf("same name elsewhere: %v", err)
	}
	q = Request{Action: "unmanage", Name: "dozzle"}
	pl, _ = m.Plan(ctx, q)
	q.Revision = pl.Revision
	if res, _ := m.Apply(ctx, q, ""); !res.OK {
		t.Errorf("unmanage = %+v", res)
	}
	if rec, _ := m.Store.Stacks(); len(rec.Stacks) != 0 {
		t.Errorf("record = %+v", rec)
	}
}

func TestLogs(t *testing.T) {
	m, f := setup(t)
	c := "docker compose -p whoami -f " + stacks + "/whoami/compose.yaml logs --no-color --no-log-prefix --timestamps --tail 50 whoami"
	f.Commands[c] = "compose-version.txt"
	if out, err := m.Logs(context.Background(), "whoami", "whoami", 50); err != nil || out == "" {
		t.Errorf("logs = %q %v", out, err)
	}
	if _, err := m.Logs(context.Background(), "nope", "x", 50); !errors.Is(err, ErrInput) {
		t.Errorf("unknown stack: %v", err)
	}
	f.Commands["docker compose -p whoami -f "+stacks+"/whoami/compose.yaml --profile * logs --no-color --timestamps --tail 100"] = "logs-stack.txt"
	out, err := m.Logs(context.Background(), "whoami", "", 0)
	if err != nil || !strings.HasPrefix(out, "whoami ") || strings.Contains(out, "whoami-1") {
		t.Errorf("stack logs = %q %v", out, err)
	}
	var at []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		_, text, _ := strings.Cut(l, " | ")
		at = append(at, strings.Fields(text)[0])
	}
	if len(at) != 8 || !slices.IsSorted(at) {
		t.Errorf("not in time order: %q", out)
	}
	if _, err := m.Logs(context.Background(), "nope", "", 0); !errors.Is(err, ErrInput) {
		t.Errorf("unknown stack: %v", err)
	}
}

func TestMergeLogs(t *testing.T) {
	cs := []Container{{Name: "photos-database", Service: "db"}, {Name: "demo-web-1", Service: "web"}, {Name: "demo-web-2", Service: "web"}}
	in := "photos-database  | 2026-12-28T15:20:25Z a | b\nphotos-database  | no time\nweb-1            | 2026-12-28T15:20:24.5Z one\nweb-2            | 2026-12-28T15:20:26Z two\n"
	want := "web-1 | 2026-12-28T15:20:24.5Z one\ndb    | 2026-12-28T15:20:25Z a | b\ndb    | no time\nweb-2 | 2026-12-28T15:20:26Z two\n"
	if got := mergeLogs(in, logNames("demo", cs)); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if got := mergeLogs("", nil); got != "" {
		t.Errorf("nothing = %q", got)
	}
}

// WebPorts: the running containers' published web ports, by stack and
// service, from docker ps alone (the reverse proxy's apps).
func TestRunningWebPorts(t *testing.T) {
	m, f := setup(t)
	ps, _ := m.ProxyView(context.Background())
	n := 0
	for _, c := range f.Calls {
		if strings.HasPrefix(c, "docker ps") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("docker ps ran %d times", n)
	}
	if len(ps) == 0 {
		t.Fatal("no ports")
	}
	found := false
	for _, p := range ps {
		if p.Service == "" || p.Port == 0 {
			t.Errorf("incomplete: %+v", p)
		}
		if p.Port == 8082 && p.Stack == "dozzle" {
			found = true
		}
	}
	if !found {
		t.Errorf("dozzle's 8082 missing: %+v", ps)
	}
}

// The desktop's Containers widget reads often: docker ps alone, never a
// compose file, with the same states as the Docker page. A managed stack
// without containers is listed too.
func TestBrief(t *testing.T) {
	m, f := setup(t)
	if err := m.Store.SaveStacks(config.Stacks{Stacks: []config.Stack{{Name: "media", Dir: stacks + "/media", Files: []string{stacks + "/media/compose.yaml"}}}}); err != nil {
		t.Fatal(err)
	}
	ov, err := m.Brief(context.Background())
	if err != nil || !ov.Installed || !ov.Running {
		t.Fatalf("%+v %v", ov, err)
	}
	if want := []string{"docker ps -a --no-trunc --format json"}; !slices.Equal(f.Calls, want) {
		t.Fatalf("ran %q, want only %q", f.Calls, want)
	}
	full, err := m.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	brief := map[string]Stack{}
	for _, s := range ov.Stacks {
		brief[s.Name] = s
	}
	for _, s := range full.Stacks {
		if b, ok := brief[s.Name]; ok && (b.State != s.State || b.Running != s.Running || len(b.Containers) != len(s.Containers) || b.Managed != s.Managed) {
			t.Errorf("%s: brief %s %d of %d, the page %s %d of %d", s.Name, b.State, b.Running, len(b.Containers), s.State, s.Running, len(s.Containers))
		} else if !ok && (s.Managed || len(s.Containers) > 0) {
			t.Errorf("%s is missing", s.Name)
		}
	}
	if s := brief["media"]; !s.Managed || s.State != "none" {
		t.Errorf("media = %+v", s)
	}
	if ov, err := (&Manager{Host: &sys.Fake{Dir: "testdata", Missing: map[string]bool{"docker": true}}}).Brief(context.Background()); err != nil || ov.Installed {
		t.Errorf("not installed: %+v %v", ov, err)
	}
}

// Overview › Apps reads containers with docker ps alone: docker stats
// waits about a second for its samples, and the tiles don't need it.
func TestContainersQuick(t *testing.T) {
	m, f := setup(t)
	ov, err := m.Containers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !ov.Installed || !ov.Running || ov.Containers != 2 {
		t.Fatalf("overview = %+v", ov)
	}
	var got []string
	for _, s := range ov.Stacks {
		for _, c := range s.Containers {
			got = append(got, s.Name+"/"+c.Name+"/"+c.State)
			if c.CPU != "" || c.Memory != "" {
				t.Errorf("%s has CPU or memory: the quick read shouldn't run docker stats", c.Name)
			}
		}
	}
	if len(got) != 2 {
		t.Fatalf("containers %q", got)
	}
	if want := []string{"docker ps -a --no-trunc --format json"}; !slices.Equal(f.Calls, want) {
		t.Fatalf("ran %q, want only %q", f.Calls, want)
	}

	// no Docker, and an engine that's down
	f2 := &sys.Fake{Dir: "testdata", Missing: map[string]bool{"docker": true}}
	if ov, err := (&Manager{Host: f2}).Containers(context.Background()); err != nil || ov.Installed {
		t.Fatalf("not installed: %+v %v", ov, err)
	}
	f3 := &sys.Fake{Dir: "testdata", Exit: map[string]int{"docker ps -a --no-trunc --format json": 1}, Commands: map[string]string{"docker ps -a --no-trunc --format json": ""}}
	if ov, err := (&Manager{Host: f3}).Containers(context.Background()); err != nil || !ov.Installed || ov.Running {
		t.Fatalf("engine down: %+v %v", ov, err)
	}
}

// The Docker page's CPU and memory come from the system monitor (owner,
// 2026-12-13); docker stats only for a running container it has nothing for.
func TestUsageFromMonitor(t *testing.T) {
	m, f := setup(t)
	m.Usage = func() map[string]Usage {
		return map[string]Usage{"4d6e6c851d30": {CPU: 1.25, Mem: 52 << 20}, "e54ccda776d7": {CPU: 0, Mem: 4 << 20}}
	}
	ov, err := m.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, s := range ov.Stacks {
		for _, c := range s.Containers {
			got[c.Name] = c.CPU + " " + c.Memory
		}
	}
	if got["dozzle-dozzle-1"] != "1.2% 52.0 MiB" || got["whoami-whoami-1"] != "0.0% 4.0 MiB" {
		t.Fatalf("usage %q", got)
	}
	if slices.ContainsFunc(f.Calls, func(c string) bool { return strings.HasPrefix(c, "docker stats") }) {
		t.Fatal("ran docker stats with the monitor's figures")
	}

	// whoami missing from the monitor: docker stats fills it in
	m, f = setup(t)
	m.Usage = func() map[string]Usage { return map[string]Usage{"4d6e6c851d30": {CPU: 1.25, Mem: 52 << 20}} }
	ov, _ = m.Read(context.Background())
	for _, s := range ov.Stacks {
		for _, c := range s.Containers {
			got[c.Name] = c.CPU + " " + c.Memory
		}
	}
	if !slices.ContainsFunc(f.Calls, func(c string) bool { return strings.HasPrefix(c, "docker stats") }) || got["dozzle-dozzle-1"] != "1.2% 52.0 MiB" || got["whoami-whoami-1"] == " " {
		t.Fatalf("fallback: %q %q", got, f.Calls)
	}
}

// A container on the host's own network has no published ports in
// docker ps: its ports are the ones its processes listen on (ss, matched
// by cgroup), so Apps and the reverse proxy can offer it. A port it binds
// only to loopback isn't offered as web.
func TestHostNetworkPorts(t *testing.T) {
	f := &sys.Fake{Dir: "testdata", Commands: map[string]string{
		"docker ps -a --no-trunc --format json": "ps-host.json",
		"ss -Hltnp":                             "ss-host.txt",
	}, Files: map[string]string{"/proc/4242/cgroup": "cgroup-ha.txt", "/proc/4243/cgroup": "cgroup-ha.txt", "/proc/812/cgroup": "cgroup-sshd.txt"}}
	m := &Manager{Host: f}
	ov, err := m.Containers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ha *Container
	for _, s := range ov.Stacks {
		for i := range s.Containers {
			if s.Containers[i].Name == "homeassistant" {
				ha = &s.Containers[i]
			}
		}
	}
	if ha == nil {
		t.Fatal("homeassistant missing")
	}
	if !strings.Contains(ha.Ports, "8123→8123/tcp") || !strings.Contains(ha.Ports, "21064→21064/tcp") || strings.Contains(ha.Ports, "22→") {
		t.Errorf("ports = %q", ha.Ports)
	}
	var web []int
	for _, w := range ha.Web {
		web = append(web, w.Port)
	}
	if !slices.Contains(web, 8123) || slices.Contains(web, 40000) {
		t.Errorf("web = %v", web)
	}
	ps := m.WebPorts(context.Background())
	if !slices.ContainsFunc(ps, func(p Published) bool { return p.Service == "homeassistant" && p.Port == 8123 }) {
		t.Errorf("reverse proxy apps = %+v", ps)
	}
}

// Open links use what a port answers, not what its number suggests; no
// answer keeps the guess.
func TestSetSchemes(t *testing.T) {
	ov := &Overview{Stacks: []Stack{{Name: "nvr", Containers: []Container{
		{Name: "frigate", Web: []Web{{8971, "http"}, {5000, "http"}}},
		{Name: "other", Web: []Web{{8443, "https"}, {9443, "https"}}},
		{Name: "stopped"},
	}}}}
	(&Manager{}).SetSchemes(context.Background(), ov) // no Probe: as it was
	m := &Manager{Probe: func(_ context.Context, addr string) string {
		return map[string]string{"127.0.0.1:8971": "https", "127.0.0.1:5000": "http", "127.0.0.1:8443": "http"}[addr]
	}}
	m.SetSchemes(context.Background(), ov)
	got := append(slices.Clone(ov.Stacks[0].Containers[0].Web), ov.Stacks[0].Containers[1].Web...)
	if want := []Web{{8971, "https"}, {5000, "http"}, {8443, "http"}, {9443, "https"}}; !slices.Equal(got, want) {
		t.Errorf("web = %v", got)
	}
}
