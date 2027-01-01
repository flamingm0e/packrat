package docker

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/sys"
)

// A service renamed in the compose file: its old container is named in the
// review and goes with the redeploy; what Compose keeps, or what came from
// another file, doesn't (#472).
func TestRenamedServiceLeavesNoContainer(t *testing.T) {
	g := newUpRig(t)
	ctx := context.Background()
	m, file := g.m, stacks+"/dozzle/compose.yaml"
	base := "docker compose -p dozzle -f " + file
	ps := func(more ...string) {
		lines := []string{psLine("1", "dozzle-site-1", "site", "running", "False", file), psLine("2", "dozzle-web-1", "web", "restarting", "False", file),
			psLine("3", "dozzle-extra-1", "extra", "running", "False", file), psLine("4", "dozzle-site-run-1", "site", "running", "True", file)}
		g.fixture(t, "docker ps -a --no-trunc --format json", strings.Join(append(lines, more...), "\n"))
	}
	ps()
	g.fixture(t, base+" config --format json", `{"services":{"site":{"image":"x"}}}`)
	g.fixture(t, base+" --profile * config --format json", `{"services":{"site":{"image":"x"},"extra":{"image":"x"}}}`)
	warned := func(pl *Plan) string {
		for _, w := range pl.Warnings {
			if strings.Contains(w, "dozzle-web-1") {
				return w
			}
		}
		return ""
	}
	q := Request{Action: "up", Name: "dozzle", Recreate: true}
	pl, err := m.Plan(ctx, q)
	if err != nil || !slices.Equal(pl.Commands, []string{base + " up -d --force-recreate --remove-orphans"}) {
		t.Fatalf("up = %+v %v", pl, err)
	}
	if w := warned(pl); !strings.HasPrefix(w, "Redeploying removes dozzle-web-1: ") || strings.Contains(w, "extra") || strings.Contains(w, "run") {
		t.Errorf("warning = %q", w)
	}
	rev := pl.Revision
	// Update stack: the same, and the allowlist takes it
	pl, err = m.Plan(ctx, Request{Action: "redeploy", Name: "dozzle"})
	if err != nil || !slices.Contains(pl.Commands, base+" up -d --remove-orphans") || !strings.HasPrefix(warned(pl), "Updating removes") {
		t.Errorf("update = %+v %v", pl, err)
	}
	for _, c := range []string{" up -d --remove-orphans", " up -d --force-recreate --remove-orphans"} {
		if err := sys.AllowedWrite("docker", strings.Fields(base + c)[1:]); err != nil {
			t.Error(err)
		}
	}
	// another leftover since the review, and an ended one-off: reviewed again
	ps(psLine("5", "dozzle-old-1", "old", "exited", "False", file), psLine("6", "dozzle-site-run-2", "site", "exited", "True", file))
	q.Revision = rev
	if _, err := m.Apply(ctx, q, ""); err != ErrStale {
		t.Errorf("other containers than reviewed: %v", err)
	}
	if pl, _ = m.Plan(ctx, q); !strings.Contains(warned(pl), "dozzle-old-1, dozzle-web-1") || !strings.Contains(warned(pl), "dozzle-site-run-2") {
		t.Errorf("warning = %q", warned(pl))
	}
	// one made from another folder's file: nothing is removed
	ps(psLine("7", "dozzle-db-1", "db", "running", "False", "/NASPool/other/compose.yaml"))
	if pl, _ = m.Plan(ctx, q); strings.Contains(pl.Commands[0], "orphans") || !strings.Contains(warned(pl), "leaves it: dozzle-db-1") {
		t.Errorf("foreign = %+v", pl)
	}
	// the files can't be read: nothing is removed, and the review says so
	ps()
	g.f.Exit[base+" --profile * config --format json"] = 1
	if pl, _ = m.Plan(ctx, q); strings.Contains(pl.Commands[0], "orphans") || !strings.Contains(strings.Join(pl.Notes, " "), "couldn't check") {
		t.Errorf("unreadable = %+v", pl)
	}
}

// Save and redeploy takes the names from the new text; both reviews of an
// edit (Save, Save and redeploy) give the same warnings, as the page needs.
func TestEditRenamesAService(t *testing.T) {
	g := newUpRig(t)
	m, file := g.m, stacks+"/dozzle/compose.yaml"
	if err := m.Store.SaveStacks(config.Stacks{Stacks: []config.Stack{{Name: "dozzle", Dir: stacks + "/dozzle", Files: []string{file}}}}); err != nil {
		t.Fatal(err)
	}
	g.fixture(t, "docker ps -a --no-trunc --format json", psLine("1", "dozzle-web-1", "web", "running", "False", file))
	g.f.Written = map[string]string{file: "services:\n  web:\n    image: x\n"}
	check := "docker compose -p dozzle --project-directory " + stacks + "/dozzle -f -"
	for _, p := range []string{"", " --profile *"} {
		g.fixture(t, check+p+" config --format json", `{"services":{"site":{"image":"x"}}}`)
	}
	q := Request{Action: "edit", Name: "dozzle", Compose: "services:\n  site:\n    image: x\n"}
	save, err := m.Plan(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.Redeploy = true
	up, err := m.Plan(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if len(up.Warnings) != 1 || !slices.Equal(save.Warnings, up.Warnings) || !strings.Contains(up.Warnings[0], "dozzle-web-1") {
		t.Errorf("warnings: %q, %q", save.Warnings, up.Warnings)
	}
	if got := strings.Join(save.Commands, "\n"); strings.Contains(got, "up -d") {
		t.Errorf("save only runs %s", got)
	}
	if c := up.Commands[len(up.Commands)-1]; !strings.HasSuffix(c, " up -d --remove-orphans") {
		t.Errorf("redeploy runs %s", c)
	}
}

// An update that removes a renamed service's container doesn't wait for it
// to come up again.
func TestUpdateDoesNotWaitForARemovedService(t *testing.T) {
	g := newUpRig(t)
	g.pulled(t, "a")
	g.fixture(t, "docker compose -p dozzle -f "+stacks+"/dozzle/compose.yaml --profile * config --format json", `{"services":{"site":{"image":"x"}}}`)
	if _, err := g.step("stack-swap", 7); err != nil {
		t.Fatal(err)
	}
	g.now = g.now.Add(3 * time.Minute)
	if ok, err := g.step("stack-watch", 7); !ok || err != nil {
		t.Errorf("watch = %v %v", ok, err)
	}
	if strings.Contains(g.keep["stack-was"], "dozzle") {
		t.Errorf("waits for %s", g.keep["stack-was"])
	}
}

func psLine(id, name, service, state, oneOff, file string) string {
	return fmt.Sprintf(`{"ID":"%s","Names":%q,"Image":"x","State":%q,"Status":"","Ports":"","Labels":"com.docker.compose.project=dozzle,com.docker.compose.service=%s,com.docker.compose.oneoff=%s,com.docker.compose.project.config_files=%s"}`,
		strings.Repeat(id, 64), name, state, service, oneOff, file)
}
