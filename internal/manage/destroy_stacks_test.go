package manage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/docker"
)

// #474: a pool isn't destroyed under a container that keeps running with it
// mounted. Stacks on the pool go with their renamed services' containers;
// what the plan doesn't stop blocks it.
func TestDestroyLeavesNoContainerOnThePool(t *testing.T) {
	ctx := context.Background()
	m, f, _ := destroySetup(t)
	const home, away = "/mnt/vault/home/compose.yaml", "/srv/away/compose.yaml"
	if err := m.Store.SaveStacks(config.Stacks{Stacks: []config.Stack{{Name: "home", Dir: "/mnt/vault/home", Files: []string{home}}, {Name: "away", Dir: "/srv/away", Files: []string{away}}}}); err != nil {
		t.Fatal(err)
	}
	m.Docker = &docker.Manager{Host: f, Store: m.Store}
	n := 0
	say := func(cmd, out string) {
		t.Helper()
		n++
		p := filepath.Join(t.TempDir(), fmt.Sprint(n))
		if err := os.WriteFile(p, []byte(out), 0o600); err != nil {
			t.Fatal(err)
		}
		wd, _ := filepath.Abs("testdata")
		rel, err := filepath.Rel(wd, p)
		if err != nil {
			t.Fatal(err)
		}
		f.Commands[cmd] = rel
	}
	type ctr struct{ project, service, file, state, mount string }
	containers := func(cs ...ctr) {
		var ps, ids []string
		var ins []map[string]any
		for i, c := range cs {
			id, name := strings.Repeat(fmt.Sprint(i+1), 64), c.project+"-"+c.service+"-1"
			b, _ := json.Marshal(map[string]string{"ID": id, "Names": name, "Image": "x", "State": c.state,
				"Labels": "com.docker.compose.project=" + c.project + ",com.docker.compose.service=" + c.service + ",com.docker.compose.project.config_files=" + c.file})
			ps, ids = append(ps, string(b)), append(ids, id)
			ins = append(ins, map[string]any{"Id": id, "Name": "/" + name, "Image": "x", "State": map[string]string{"Status": c.state},
				"Mounts": []map[string]string{{"Type": "bind", "Source": c.mount}}, "NetworkSettings": map[string]any{"Networks": map[string]any{}}})
		}
		b, _ := json.Marshal(ins)
		say("docker ps -a --no-trunc --format json", strings.Join(ps, "\n"))
		say("docker container inspect "+strings.Join(ids, " "), string(b))
	}
	say("docker version --format json", `{"Server":{"Version":"29"}}`)
	say("docker compose ls --all --format json", "[]")
	for file, src := range map[string]string{home: "/mnt/vault/data", away: "/mnt/vault/away"} {
		name := strings.Split(file, "/")[len(strings.Split(file, "/"))-2]
		for _, p := range []string{"", "--profile * "} {
			say("docker compose -p "+name+" -f "+file+" "+p+"config --format json", `{"services":{"site":{"image":"x","volumes":[{"type":"bind","source":"`+src+`","target":"/d"}]}}}`)
		}
	}
	plan := func() *Plan {
		t.Helper()
		pl, err := m.Plan(ctx, Options{Action: "destroy", Pool: "vault"})
		if err != nil {
			t.Fatal(err)
		}
		return pl
	}
	all := []ctr{{"home", "site", home, "running", "/mnt/vault/data"}, {"home", "web", home, "running", "/mnt/vault/data"}, {"away", "site", away, "running", "/mnt/vault/away"},
		{"away", "old", away, "exited", "/mnt/vault/away"}, {"other", "x", "/srv/o/compose.yaml", "running", "/srv/vault"}}
	containers(all...)
	pl := plan()
	if pl.Blocked != "" || !strings.Contains(pl.Text, "-f "+home+" --profile * down --remove-orphans") || !strings.Contains(pl.Text, "-f "+away+" --profile * stop") {
		t.Fatalf("blocked %q\n%s", pl.Blocked, pl.Text)
	}
	// the renamed service of a stack that is only stopped, and a container
	// of no stack here, go on with the pool mounted
	all[3].state, all[4].mount = "running", "/mnt/vault/x"
	containers(all...)
	if pl = plan(); !strings.Contains(pl.Blocked, "docker stop away-old-1 other-x-1)") || strings.Contains(pl.Blocked, "home-") || strings.Contains(pl.Blocked, "away-site") {
		t.Errorf("blocked %q", pl.Blocked)
	}
	// Docker doesn't say what they mount
	f.Exit = map[string]int{"docker container inspect " + strings.Join([]string{strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64), strings.Repeat("4", 64), strings.Repeat("5", 64)}, " "): 1}
	if pl = plan(); !strings.Contains(pl.Blocked, "can't check which containers use the pool") {
		t.Errorf("unreadable: %q", pl.Blocked)
	}
}

// #476: Docker that doesn't answer isn't Docker that is stopped. Without
// knowing what its containers mount, the pool isn't destroyed.
func TestDestroyNeedsToKnowTheContainers(t *testing.T) {
	ctx := context.Background()
	m, f, _ := destroySetup(t)
	m.Docker = &docker.Manager{Host: f, Store: m.Store}
	const version, ps, active = "docker version --format json", "docker ps -a --no-trunc --format json", "systemctl is-active docker"
	state := filepath.Join(t.TempDir(), "state")
	wd, _ := filepath.Abs("testdata")
	rel, err := filepath.Rel(wd, state)
	if err != nil {
		t.Fatal(err)
	}
	is := func(s string) {
		t.Helper()
		if err := os.WriteFile(state, []byte(s+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.Commands[version], f.Commands[ps], f.Commands[active] = "", "", rel
	f.Exit = map[string]int{version: 1}
	o := Options{Action: "destroy", Pool: "vault", WipeDisks: true}
	is("inactive") // stopped: nothing of it runs
	pl, err := m.Plan(ctx, o)
	if err != nil || pl.Blocked != "" {
		t.Fatalf("stopped: %v %q", err, pl.Blocked)
	}
	for _, s := range []string{"active", "activating", "failed", ""} {
		is(s)
		if p, err := m.Plan(ctx, o); err != nil || !strings.Contains(p.Blocked, "can't check which containers use the pool") {
			t.Errorf("%q: %v %q", s, err, p.Blocked)
		}
	}
	// it stops answering between the review and the destroy
	n := len(f.Calls)
	o.Revision, o.Confirm = pl.Revision, "vault"
	if _, err := m.Apply(ctx, o, "admin"); err == nil {
		t.Error("destroyed without knowing the containers")
	}
	for _, c := range f.Calls[n:] {
		if strings.HasPrefix(c, "umount ") || strings.HasPrefix(c, "wipefs ") {
			t.Errorf("ran %s", c)
		}
	}
	// it answers, but not which containers there are
	if err := os.WriteFile(state, []byte(`{"Server":{"Version":"29"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f.Commands[version], f.Exit = rel, map[string]int{ps: 1}
	if p, err := m.Plan(ctx, Options{Action: "destroy", Pool: "vault"}); err != nil || !strings.Contains(p.Blocked, "can't check which containers use the pool") {
		t.Errorf("no list: %v %q", err, p.Blocked)
	}
}

// #479: when the jobs can't be read, a pool doesn't count as idle.
func TestUnreadableJobsRefuse(t *testing.T) {
	m, _, _ := destroySetup(t)
	m.Busy = func(string) (string, error) { return "", errors.New("the jobs can't be read: database is closed") }
	for _, a := range []string{"destroy", "unmanage"} {
		if _, err := m.Plan(context.Background(), Options{Action: a, Pool: "vault"}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "can't tell whether a job is using this") {
			t.Errorf("%s: %v", a, err)
		}
	}
	m.Busy = func(string) (string, error) { return "", nil }
	if _, err := m.Plan(context.Background(), Options{Action: "destroy", Pool: "vault"}); err != nil {
		t.Errorf("no jobs: %v", err)
	}
	s, _ := singleSetup(t)
	s.Busy = func(id string) (string, error) {
		if strings.HasPrefix(id, "rsync-") {
			return "", errors.New("database is closed")
		}
		return "", nil
	}
	if err := s.Store.SaveSyncs(config.Syncs{Rsync: []config.RsyncJob{{Name: "laptop", Direction: "pull", Local: "/mnt/disk/photos/laptop"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Plan(context.Background(), Options{Action: "unmount-disk", Pool: "/mnt/disk/photos"}); err == nil || !strings.Contains(err.Error(), "can't tell whether a job is using this") {
		t.Errorf("unmount: %v", err)
	}
}
