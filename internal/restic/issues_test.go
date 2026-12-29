package restic

import (
	"context"
	"slices"
	"strings"
	"testing"

	"packrat/internal/config"
)

// A plan can't start to back up the repository its own second copies go to:
// not when it's changed, and not when it's new and a copy takes every plan
// (#429). A run with such settings copies nothing.
func TestCopyInsideItsSource(t *testing.T) {
	m, h := copyRig(t)
	const at = "/mnt/media/music/copy"
	cfg, err := m.Store.Backups()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Repos = append(cfg.Repos, config.ResticRepo{Name: "near", Repo: config.Repo{Kind: "local", Path: at}})
	cfg.Copies = []config.ResticCopy{{Name: "main-near", From: "main", To: "near", Every: "after", Enabled: true, Keep: config.Keep{Daily: 3}}}
	if err := m.Store.SaveBackups(cfg); err != nil {
		t.Fatal(err)
	}
	h.config[at] = "aa"
	docs := cfg.Restic[slices.IndexFunc(cfg.Restic, func(p config.ResticPlan) bool { return p.Name == "docs" })]
	try := func(action, name string, src ...string) error {
		p := docs
		p.Name, p.Sources = name, src
		_, err := m.Plan(t.Context(), Request{Action: action, ResticPlan: p})
		return err
	}
	for _, action := range []string{"set", "create"} {
		name := map[string]string{"set": "docs", "create": "music"}[action]
		if err := try(action, name, "/NASPool/photos", "/mnt/media/music"); err == nil || !strings.Contains(err.Error(), "go to the repository near inside it") {
			t.Errorf("%s: %v", action, err)
		}
	}
	if err := try("set", "docs", "/NASPool/photos"); err != nil {
		t.Errorf("another folder: %v", err)
	}
	// one that only takes the other plan
	cfg.Copies[0].Plans = []string{"apps"}
	if err := m.Store.SaveBackups(cfg); err != nil {
		t.Fatal(err)
	}
	if err := try("set", "docs", "/mnt/media/music"); err != nil {
		t.Errorf("a copy of another plan: %v", err)
	}
	// saved before this was checked
	cfg.Copies[0].Plans = nil
	for i := range cfg.Restic {
		cfg.Restic[i].Sources = []string{"/mnt/media/music"}
	}
	if err := m.Store.SaveBackups(cfg); err != nil {
		t.Fatal(err)
	}
	h.repos[mainAt] = snapshotsOf("docs", 2)
	h.said = nil
	if err := m.RunCopy(t.Context(), "main-near", m.CopyRevision("main-near"), true, func(string) {}); err == nil || !strings.Contains(err.Error(), "nothing was copied") || len(h.said) != 0 {
		t.Errorf("run: %v, %q", err, h.said)
	}
}

// Every good run says how new its newest copy of each plan is, one that had
// nothing to copy too (#430).
func TestRunCopyHolds(t *testing.T) {
	m, h := copyRig(t)
	makeCopy(t, m, copyReq())
	h.repos[mainAt] = snapshotsOf("docs", 5)
	newest := newestOf("docs", h.repos[mainAt])
	for range 2 {
		var said []string
		if err := m.RunCopy(t.Context(), "main-offsite", m.CopyRevision("main-offsite"), false, func(l string) { said = append(said, l) }); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(said, "holds docs "+newest) || !slices.Contains(said, "holds apps -") || newest == "-" {
			t.Errorf("said %q", said)
		}
	}
}

// IDs that begin alike are listed longer, and a short one that fits several
// is refused, never guessed (#435).
func TestShortIDsAlike(t *testing.T) {
	id := func(s string) string { return s + strings.Repeat("0", 64-len(s)) }
	l := []RepoSnapshot{{ID: "b7673c15", Full: id("b7673c15aa1")}, {ID: "11111111", Full: id("11111111")}, {ID: "b7673c15", Full: id("b7673c15ab")}, {ID: "b7673c15", Full: id("b7673c15aa2")}}
	lengthen(l)
	var got []string
	for _, s := range l {
		got = append(got, s.ID)
	}
	if want := []string{"b7673c15aa1", "11111111", "b7673c15ab", "b7673c15aa2"}; !slices.Equal(got, want) {
		t.Errorf("listed %v, want %v", got, want)
	}

	// borg-list.json, with the first eight characters of one ID as another's
	m, f := borgSetup(t)
	f.Commands[borgList] = "borg-list-alike.json"
	withRepos(t, m, []config.ResticRepo{borgRepo("")})
	snaps, err := m.RepoSnapshots(context.Background(), "attic", true)
	if err != nil {
		t.Fatal(err)
	}
	step := func(id string) (string, error) {
		c, _, err := m.RestoreStep("attic", id, "/tank/.packrat-restore/job-1", []string{"/tank/docs"})
		return strings.Join(c, " "), err
	}
	alike := 0
	for _, s := range snaps {
		if strings.HasPrefix(s.Full, "b7673c15") {
			alike++
			if len(s.ID) == 8 {
				t.Errorf("%s is listed as %s", s.Archive, s.ID)
			}
		}
		for _, id := range []string{s.ID, s.Full} {
			if c, err := step(id); err != nil || !strings.Contains(c, "::"+s.Archive+" ") {
				t.Errorf("%s: %q %v", id, c, err)
			}
		}
	}
	if c, err := step("b7673c15"); alike != 2 || err == nil || !strings.Contains(err.Error(), "more than one snapshot") {
		t.Errorf("%d alike, short: %q %v", alike, c, err)
	}
}

// A file's name is never a pattern: album[1].jpg isn't album1.jpg (#436).
func TestRestoreLiteralNames(t *testing.T) {
	m, _ := copyRig(t)
	for name, want := range map[string]string{
		`album[1].jpg`: `album\[1].jpg`, `album1.jpg`: `album1.jpg`, `what?.txt`: `what\?.txt`, `a*b`: `a\*b`, `back\slash`: `back\\slash`, `$HOME`: `$HOME`,
	} {
		c, _, err := m.RestoreStep("main", "a41f9c02", "/NASPool/.packrat-restore/job-1", []string{"/NASPool/photos/" + name})
		if err != nil || c[len(c)-1] != "/NASPool/photos/"+want || c[len(c)-2] != "--include" {
			t.Errorf("%s: %q %v", name, c, err)
		}
	}
	if got := pattern("/a/$x[1]"); got != `/a/$$x\[1]` {
		t.Errorf("a line of a file: %s", got)
	}
}
