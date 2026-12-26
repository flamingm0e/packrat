package docker

import (
	"context"
	"errors"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/sys"
)

// Editing media's compose.yaml: checked with docker compose config in
// its folder, the change shown, the version before kept, saved (and with
// --redeploy, up -d); refused when the file changed since it was opened,
// when the text doesn't check out, and for a stack Packrat doesn't manage.
func TestEditCompose(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	file := stacks + "/media/compose.yaml"
	if err := m.Store.SaveStacks(config.Stacks{Stacks: []config.Stack{{Name: "media", Dir: stacks + "/media", Files: []string{file}}}}); err != nil {
		t.Fatal(err)
	}
	ov, _ := m.Read(ctx)
	var base string
	for _, s := range ov.Stacks {
		if s.Name == "media" {
			base = s.ComposeHash
		}
	}
	if base == "" {
		t.Fatal("no compose hash")
	}
	cur, _ := f.ReadFile(file)
	next := strings.Replace(string(cur), "jellyfin/jellyfin:10.10", "jellyfin/jellyfin:10.11", 1)
	check := "docker compose -p media --project-directory " + stacks + "/media -f - config --format json"
	f.Commands[check] = "config-media.json"
	q := Request{Action: "edit", Name: "media", Compose: next, Base: base, Redeploy: true}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	d := strings.Join(pl.Diff, "\n")
	if !strings.Contains(d, "- \t") && !strings.Contains(d, "-     image: jellyfin/jellyfin:10.10") && !strings.Contains(d, "10.10") {
		t.Errorf("diff:\n%s", d)
	}
	if !strings.Contains(d, "10.11") || pl.Check == nil || len(pl.Warnings) == 0 {
		t.Errorf("plan: %+v", pl)
	}
	all := strings.Join(pl.Commands, "\n")
	for _, w := range []string{"~ /etc/packrat/backup/stack-media-compose.yaml.<time>", "~ " + file, "up -d"} {
		if !strings.Contains(all, w) {
			t.Errorf("commands lack %q:\n%s", w, all)
		}
	}
	if pl.Pkr != "pkr stack edit media --file compose.yaml --redeploy" {
		t.Errorf("pkr = %s", pl.Pkr)
	}
	for _, o := range pl.sops {
		if o.file != "" {
			if err := sys.AllowedFile(o.file); err != nil {
				t.Errorf("file: %v", err)
			}
		} else if err := sys.AllowedWrite(o.cmd[0], o.cmd[1:]); err != nil {
			t.Errorf("cmd: %v", err)
		}
	}
	// apply: the revision matches (the backup's time isn't in it)
	q.Revision = pl.Revision
	f.Commands["docker compose -p media -f "+file+" up -d"] = ""
	res, err := m.Apply(ctx, q, "")
	if err != nil || !res.OK {
		t.Fatalf("apply: %+v %v", res, err)
	}
	if f.Written[file] != next || f.Written["/etc/packrat/backup/stack-media-compose.yaml.20261205-100000"] != string(cur) {
		t.Errorf("written: %v", f.Written)
	}
	// the file changed since it was opened (it was just saved)
	if _, err := m.Plan(ctx, Request{Action: "edit", Name: "media", Compose: next + "# x\n", Base: base}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "changed on disk") {
		t.Errorf("stale: %v", err)
	}
	// doesn't check out
	f.Exit[check] = 1
	f.Stderr = map[string]string{check: "services.jellyfin.ports must be a list"}
	if _, err := m.Plan(ctx, Request{Action: "edit", Name: "media", Compose: next + "# y\n"}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "must be a list") {
		t.Errorf("bad compose: %v", err)
	}
	// not managed; nothing changed
	if _, err := m.Plan(ctx, Request{Action: "edit", Name: "dozzle", Compose: "services: {}\n"}); !errors.Is(err, ErrInput) {
		t.Errorf("not managed: %v", err)
	}
	if _, err := m.Plan(ctx, Request{Action: "edit", Name: "media", Compose: next}); !errors.Is(err, ErrInput) {
		t.Errorf("unchanged: %v", err)
	}
	// the oldest kept version goes once there are 10
	var olds []string
	for i := range 10 {
		olds = append(olds, "/etc/packrat/backup/stack-media-compose.yaml.202612"+string(rune('0'+i/10))+string(rune('0'+i%10))+"-090000")
	}
	f.Globs["/etc/packrat/backup/stack-media-compose.yaml.*"] = olds
	delete(f.Exit, check)
	pl, err = m.Plan(ctx, Request{Action: "edit", Name: "media", Compose: next + "# z\n"})
	if err != nil || !strings.Contains(strings.Join(pl.Commands, "\n"), "rm -f "+olds[0]) {
		t.Errorf("prune: %v %v", err, pl)
	}
	for _, o := range pl.sops {
		if len(o.cmd) > 0 && o.cmd[0] == "rm" {
			if err := sys.AllowedWrite("rm", o.cmd[1:]); err != nil {
				t.Error(err)
			}
		}
	}
}

func TestConcurrentComposeChange(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	file := stacks + "/media/compose.yaml"
	m.Store.SaveStacks(config.Stacks{Stacks: []config.Stack{{Name: "media", Dir: stacks + "/media", Files: []string{file}}}})
	cur, _ := f.ReadFile(file)
	q := Request{Action: "edit", Name: "media", Base: ComposeHash(cur), Compose: string(cur) + "# edit\n"}
	check := "docker compose -p media --project-directory " + stacks + "/media -f - config --format json"
	f.Commands[check] = "config-media.json"
	p, e := m.Plan(ctx, q)
	if e != nil {
		t.Fatal(e)
	}
	q.Revision = p.Revision
	f.OnRun = func(cmd string) {
		if cmd == check {
			f.Written = map[string]string{file: string(cur) + "# change on disk\n"}
		}
	}
	res, e := m.Apply(ctx, q, "")
	if e != nil {
		t.Fatal(e)
	}
	if res.OK || !strings.Contains(f.Written[file], "change on disk") {
		t.Fatal("overwrote external change")
	}
}

func TestEditChecksOverrides(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	dir := stacks + "/media"
	file := dir + "/compose.yaml"
	override := dir + "/override.yaml"
	if err := m.Store.SaveStacks(config.Stacks{Stacks: []config.Stack{{Name: "media", Dir: dir, Files: []string{file, override}}}}); err != nil {
		t.Fatal(err)
	}
	cur, _ := f.ReadFile(file)
	q := Request{Action: "edit", Name: "media", Base: ComposeHash(cur), Compose: string(cur) + "# updated\n", Redeploy: true}
	check := "docker compose -p media --project-directory " + dir + " -f - -f " + override + " config --format json"
	f.Commands[check] = "config-media.json"
	p, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = p.Revision
	f.Commands[check] = "config-dozzle.json"
	if _, err := m.Apply(ctx, q, ""); !errors.Is(err, ErrStale) {
		t.Fatalf("different resolved config: %v", err)
	}
}
