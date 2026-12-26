package docker

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/appdata"
	"packrat/internal/config"
)

// What a restic plan can take of the managed stacks (Phase 18 part 3).
func TestAppData(t *testing.T) {
	m, f, _ := deleteSetup(t)
	f.ModTimes = map[string]time.Time{"/mnt/media": {}, "/opt/stacks/app": {}}
	ctx := context.Background()
	part := func(plan, id string) (appdata.Stack, appdata.Part) {
		t.Helper()
		ss, err := m.AppData(ctx, plan, false)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(ss, func(s appdata.Stack) bool { return s.Name == "app" })
		if i < 0 || slices.ContainsFunc(ss, func(s appdata.Stack) bool { return s.Name == "web" }) {
			t.Fatalf("only managed stacks: %+v", ss)
		}
		j := slices.IndexFunc(ss[i].Parts, func(p appdata.Part) bool { return p.ID == id })
		if j < 0 {
			t.Fatalf("no %s in %+v", id, ss[i])
		}
		return ss[i], ss[i].Parts[j]
	}
	s, dir := part("", "/opt/stacks/app")
	if !dir.In || dir.Kind != appdata.Compose || s.Problem != "" {
		t.Errorf("compose folder = %+v, %q", dir, s.Problem)
	}
	// what's inside the compose folder goes with it, and isn't listed
	for _, p := range s.Parts {
		if strings.HasPrefix(p.ID, "/opt/stacks/app/") {
			t.Errorf("listed twice: %+v", p)
		}
	}
	// the volume and the folder are left to the plan that has them already: a
	// volume is there by its name
	b, err := m.Store.Backups()
	if err != nil {
		t.Fatal(err)
	}
	b.Restic = []config.ResticPlan{{Name: "apps", Enabled: true, Stacks: []config.PlanStack{{Name: "app", Folders: []string{"/opt/stacks/app", "app_cache"}}}}}
	if err := m.Store.SaveBackups(b); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"/opt/stacks/app", "app_cache"} {
		if _, p := part("new", id); p.In || p.Why != "already backed up by the plan apps" {
			t.Errorf("%s in another plan: %+v", id, p)
		}
		if _, p := part("apps", id); !p.In {
			t.Errorf("%s in the plan itself: %+v", id, p)
		}
	}
}
