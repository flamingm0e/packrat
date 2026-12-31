package restic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/sys"
)

// twoRepos is a host with two repositories that copy and forget as restic does.
type twoRepos struct {
	*sys.Fake
	mu        sync.Mutex         // both repositories are asked at once (matched)
	repos     map[string][]point // by restic -r
	said      []string           // commands on them
	copyErr   error
	forgetErr error // after the first is gone
	from      []sys.ResticFrom
	ls        string
	restore   error
	config    map[string]string
}

func (h *twoRepos) RunEnv(_ context.Context, _, name string, args ...string) ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	repo, rest := args[1], args[6:]
	h.said = append(h.said, repo+" "+strings.Join(rest, " "))
	switch rest[0] {
	case "snapshots":
		return json.Marshal(h.repos[repo])
	case "cat":
		if h.config[repo] == "" {
			return nil, &sys.ExitError{Cmd: "restic", Code: 10}
		}
		return []byte(`{"chunker_polynomial":"` + h.config[repo] + `"}`), nil
	case "forget":
		if h.forgetErr != nil {
			h.repos[repo] = slices.DeleteFunc(slices.Clone(h.repos[repo]), func(p point) bool { return p.ID == rest[1] })
			return nil, h.forgetErr
		}
		h.repos[repo] = slices.DeleteFunc(slices.Clone(h.repos[repo]), func(p point) bool { return slices.Contains(rest[1:], p.ID) })
	}
	return nil, sys.AllowedWrite(name, args)
}

func (h *twoRepos) ResticTwo(_ context.Context, from sys.ResticFrom, out io.Writer, args ...string) error {
	h.from = append(h.from, from)
	h.said = append(h.said, args[1]+" "+strings.Join(args[6:], " "))
	if args[6] == "init" {
		return nil
	}
	for i, id := range args[9:] {
		if h.copyErr != nil && i > 0 {
			return h.copyErr
		}
		for _, p := range h.repos[from.Repo] {
			if p.ID == id {
				p.Original, p.ID = p.ID, fmt.Sprintf("%064x", 1000000+len(h.repos[args[1]])+i)
				h.repos[args[1]] = append(h.repos[args[1]], p)
				fmt.Fprintf(out, "[0:01] 50.00%%  1 / 2 packs copied\nsnapshot %s saved, copied from source snapshot %s\n", p.ID[:8], id[:8])
			}
		}
	}
	return h.copyErr
}

func (h *twoRepos) StreamEnv(_ context.Context, _ string, out io.Writer, _ string, args ...string) error {
	h.said = append(h.said, args[1]+" "+strings.Join(args[6:], " "))
	if args[6] == "ls" {
		io.WriteString(out, h.ls) //nolint:errcheck
		return nil
	}
	return h.restore
}

const mainAt, offsiteAt = "/NASPool/restic", "b2:nas-offsite:restic"

func copyRig(t *testing.T) (*Manager, *twoRepos) {
	m, f := setup(t)
	h := &twoRepos{Fake: f, repos: map[string][]point{}, config: map[string]string{mainAt: "aa", offsiteAt: "aa"}}
	m.Host = h
	docs := config.ResticPlan{Name: "docs", Sources: []string{"/NASPool/photos"}, Repository: "main", Every: "daily", Time: "03:30", Enabled: true, Keep: config.Keep{Daily: 7}}
	apps := docs
	apps.Name = "apps"
	withRepos(t, m, []config.ResticRepo{{Name: "main", Repo: config.Repo{Kind: "local", Path: mainAt}}, {Name: "offsite", Repo: config.Repo{Kind: "b2", Bucket: "nas-offsite", Prefix: "restic"}},
		{Name: "again", Repo: config.Repo{Kind: "local", Path: mainAt}}}, docs, apps)
	return m, h
}

func copyReq() CopyRequest {
	return CopyRequest{Action: "create", ResticCopy: config.ResticCopy{Name: "main-offsite", From: "main", To: "offsite", Every: "after", Enabled: true, Keep: config.Keep{Daily: 3, Monthly: 2}}}
}

func makeCopy(t *testing.T, m *Manager, q CopyRequest) *CopyPlan {
	t.Helper()
	pl, err := m.PlanCopy(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	res, err := m.ApplyCopy(t.Context(), q)
	if err != nil || !res.OK {
		t.Fatalf("%v %+v", err, res)
	}
	return pl
}

func TestPlanCopy(t *testing.T) {
	m, h := copyRig(t)
	pl := makeCopy(t, m, copyReq())
	if pl.Pkr != "pkr restic copy create main-offsite --from main --to offsite --after-backups --keep daily=3,monthly=2" || pl.Matched == nil || !*pl.Matched {
		t.Errorf("plan = %+v", pl)
	}
	if got := m.CopiesAfter("docs"); !slices.Equal(got, []string{"main-offsite"}) {
		t.Errorf("after docs: %v", got)
	}
	for name, change := range map[string]func(*CopyRequest){
		"already copies":     func(q *CopyRequest) { q.Name = "two" },
		"there is already":   func(q *CopyRequest) {},
		"the same place":     func(q *CopyRequest) { q.Name, q.To = "two", "again" },
		"no plan backs up":   func(q *CopyRequest) { q.Name, q.From, q.To = "two", "offsite", "main" },
		"no plan x backs":    func(q *CopyRequest) { q.Name, q.Plans = "two", []string{"x"} },
		"no restic repo":     func(q *CopyRequest) { q.Name, q.To = "two", "nowhere" },
		"at least one snaps": func(q *CopyRequest) { q.Action, q.Keep = "set", config.Keep{} },
		"needs a time":       func(q *CopyRequest) { q.Action, q.Every = "set", "daily" },
	} {
		q := copyReq()
		change(&q)
		if _, err := m.PlanCopy(t.Context(), q); err == nil || !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// its repositories can't go while it copies
	for _, n := range []string{"main", "offsite"} {
		if _, err := m.PlanRepo(t.Context(), RepoRequest{Action: "delete", ResticRepo: config.ResticRepo{Name: n}}); err == nil {
			t.Errorf("%s could be removed", n)
		}
	}
	// a repository made elsewhere isn't cut the same way
	h.config[offsiteAt] = "bb"
	m.chunkers.Clear()
	q := copyReq()
	q.Action = "set"
	if pl, err := m.PlanCopy(t.Context(), q); err != nil || pl.Matched == nil || *pl.Matched {
		t.Errorf("matched = %+v %v", pl, err)
	}
	// the weekly check covers it
	cfg, _ := m.Store.Backups()
	if _, ok := nextCheck(cfg, "offsite", m.now()); !ok {
		t.Error("the second repository is never checked")
	}
}

func snapshotsOf(plan string, n int) []point {
	l := daily(n, time.Date(2026, 11, 1, 3, 30, 0, 0, time.UTC))
	for i := range l {
		l[i].Tags = []string{"packrat-" + plan}
		l[i].ID = fmt.Sprintf("%032x%032x", len(plan)*1000+int(plan[0]), i)
	}
	return l
}

func TestRunCopy(t *testing.T) {
	m, h := copyRig(t)
	makeCopy(t, m, copyReq())
	other := snapshotsOf("docs", 3)
	for i := range other {
		other[i].Hostname, other[i].ID = "another-nas", "f"+other[i].ID[1:]
	}
	h.repos[mainAt] = slices.Concat(snapshotsOf("docs", 20), snapshotsOf("gone", 2), other)
	var said []string
	run := func(prune bool) error {
		said = nil
		return m.RunCopy(t.Context(), "main-offsite", m.CopyRevision("main-offsite"), prune, func(l string) { said = append(said, l) })
	}
	if err := run(true); err != nil {
		t.Fatal(err, said)
	}
	// 3 daily; monthly has the newest one, and the oldest while it has room
	if n := len(h.repos[offsiteAt]); n != 4 {
		t.Errorf("%d copied\n%s", n, strings.Join(said, "\n"))
	}
	if last := said[len(said)-1]; last != "result Copied 4 snapshots to offsite; pruned offsite" {
		t.Errorf("last line %q", last)
	}
	if h.from[0] != (sys.ResticFrom{Name: "main", Repo: mainAt}) {
		t.Errorf("from %+v", h.from)
	}
	for _, c := range h.said {
		if strings.Contains(c, "backup") || (strings.HasPrefix(c, mainAt) && (strings.Contains(c, " forget") || strings.Contains(c, " prune"))) {
			t.Errorf("ran %q", c)
		}
	}
	if err := run(false); err != nil || said[len(said)-1] != "result Nothing new to copy: offsite has everything it keeps" {
		t.Errorf("again: %v %q", err, said[len(said)-1])
	}
	// a day later: one new, one old one goes
	h.repos[mainAt] = snapshotsOf("docs", 21)[7:]
	if err := run(false); err != nil || said[len(said)-1] != "result Copied 1 snapshot to offsite; removed 1 old one" {
		t.Errorf("a day later: %v %q", err, said[len(said)-1])
	}
	if err := m.RunCopy(t.Context(), "main-offsite", "0000000000000000", false, func(string) {}); err == nil {
		t.Error("ran with an old revision")
	}
}

// A damaged source stops the copy, says so, and removes nothing.
func TestRunCopyDamaged(t *testing.T) {
	m, h := copyRig(t)
	makeCopy(t, m, copyReq())
	h.repos[mainAt] = snapshotsOf("docs", 20)
	h.copyErr = &sys.ExitError{Cmd: "restic", Code: 1, Stderr: "Fatal: decrypting blob 1234 failed: ciphertext verification failed\n"}
	err := m.RunCopy(t.Context(), "main-offsite", m.CopyRevision("main-offsite"), true, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "1 of 4 snapshots arrived in offsite") || !strings.Contains(err.Error(), "a part of main is damaged") {
		t.Errorf("err = %v", err)
	}
	for _, c := range h.said {
		if strings.Contains(c, " forget") || strings.Contains(c, " prune") {
			t.Errorf("ran %q after the failure", c)
		}
	}
}

func TestRunTest(t *testing.T) {
	m, h := copyRig(t)
	h.repos[mainAt] = snapshotsOf("docs", 3)
	h.ls = `{"message_type":"snapshot"}
{"message_type":"node","type":"file","path":"/NASPool/photos/a.jpg","size":10}
{"message_type":"node","type":"file","path":"/NASPool/photos/b [1].jpg","size":20}
{"message_type":"node","type":"dir","path":"/NASPool/photos"}
`
	stage := sys.RestoreStage("/NASPool", 7)
	m.Free = func(string) (int64, error) { return 1 << 40, nil }
	sizes := map[string]int64{"/NASPool/photos/a.jpg": 10, "/NASPool/photos/b [1].jpg": 20}
	m.SizeOf = func(p string) (int64, error) {
		if n, ok := sizes[strings.TrimPrefix(p, stage)]; ok {
			return n, nil
		}
		return 0, errors.New("no such file " + path.Base(p))
	}
	var said []string
	run := func() error {
		said = nil
		return m.RunTest(t.Context(), "docs", m.Revision("docs"), stage, func(l string) { said = append(said, l) })
	}
	if err := run(); err != nil || !strings.HasPrefix(said[len(said)-1], "result Restored 2 files, 30 B, from snapshot ") {
		t.Errorf("good: %v\n%s", err, strings.Join(said, "\n"))
	}
	if got := h.Written[sys.TestInclude(stage)]; got != "/NASPool/photos/a.jpg\n/NASPool/photos/b \\[1].jpg\n" {
		t.Errorf("list %q", got)
	}
	// restic names a damaged file
	h.restore = &sys.ExitError{Cmd: "restic", Code: 1, Stderr: `{"message_type":"error","error":{"message":"ciphertext verification failed"},"during":"restore","item":"/NASPool/photos/a.jpg"}` + "\nFatal: There were 1 errors\n"}
	if err := run(); err == nil || err.Error() != "1 of 2 files couldn’t be restored from main" || !slices.Contains(said, "didn't restore /NASPool/photos/a.jpg") {
		t.Errorf("damaged: %v\n%s", err, strings.Join(said, "\n"))
	}
	// a file that didn't come, without a word from restic
	h.restore = nil
	delete(sizes, "/NASPool/photos/b [1].jpg")
	if err := run(); err == nil || !slices.Contains(said, "didn't restore /NASPool/photos/b [1].jpg") {
		t.Errorf("missing: %v", err)
	}
	// nothing there yet
	h.repos[mainAt] = nil
	if err := run(); err != nil || said[len(said)-1] != "result No snapshots yet" {
		t.Errorf("empty: %v %v", err, said)
	}
}

func TestNextTest(t *testing.T) {
	m, _ := copyRig(t)
	p := b2()
	if _, ok := nextTest(p, m.now()); ok {
		t.Error("a plan that never asked gets tests")
	}
	p.Test = "monthly"
	got, _ := nextTest(p, m.now())
	if got.Format("2006-01-02 15:04") != "2027-01-01 04:10" {
		t.Errorf("next %v", got)
	}
	if next, _ := nextTest(p, got); next.Format("2006-01-02") != "2027-02-01" {
		t.Errorf("then %v", next)
	}
}

// A repository made to match another one takes its chunker number.
func TestRepoMatch(t *testing.T) {
	m, h := copyRig(t)
	q := RepoRequest{Action: "create", ResticRepo: config.ResticRepo{Name: "usb", Repo: config.Repo{Kind: "local", Path: "/mnt/usb/restic"}}, Match: "main"}
	pl, err := m.PlanRepo(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(pl.Pkr, " --match main") {
		t.Errorf("pkr %q", pl.Pkr)
	}
	q.Revision = pl.Revision
	res, err := m.ApplyRepo(t.Context(), q)
	if err != nil || !res.OK || res.Repository != "created" {
		t.Fatalf("%v %+v", err, res)
	}
	if last := h.said[len(h.said)-1]; last != "/mnt/usb/restic init --copy-chunker-params --from-password-file /etc/packrat/secrets/restic-main.password" {
		t.Errorf("last %q", last)
	}
}

// Two plans of the same folders: each keeps its own copies, and what the
// copy says it holds is what is left (#446).
func TestCopyKeepsEachPlans(t *testing.T) {
	m, h := copyRig(t)
	q := copyReq()
	q.Keep = config.Keep{Daily: 1}
	makeCopy(t, m, q)
	at := time.Date(2026, 12, 1, 3, 30, 0, 0, time.UTC)
	snap := func(plan string, n int, at time.Time) point {
		return point{ID: fmt.Sprintf("%064x", n), Time: at, Hostname: m.host(), Paths: []string{"/NASPool/photos"}, Tags: []string{"packrat-" + plan}}
	}
	var said []string
	run := func() {
		t.Helper()
		said = nil
		if err := m.RunCopy(t.Context(), "main-offsite", m.CopyRevision("main-offsite"), false, func(l string) { said = append(said, l) }); err != nil {
			t.Fatal(err, said)
		}
		// what it says is what is there
		for _, p := range []string{"docs", "apps"} {
			if want := runHolds + p + " " + newestOf(p, h.repos[offsiteAt]); !slices.Contains(said, want) {
				t.Errorf("no %q in\n%s", want, strings.Join(said, "\n"))
			}
		}
	}
	h.repos[mainAt] = []point{snap("docs", 1, at)}
	run()
	h.repos[mainAt] = append(h.repos[mainAt], snap("apps", 2, at.Add(time.Hour)))
	run()
	if newestOf("docs", h.repos[offsiteAt]) == "-" || newestOf("apps", h.repos[offsiteAt]) == "-" {
		t.Errorf("a plan's only copy is gone: %+v", h.repos[offsiteAt])
	}
	h.repos[mainAt] = append(h.repos[mainAt], snap("docs", 3, at.AddDate(0, 0, 1)))
	run() // removes the first
	if n := len(h.repos[offsiteAt]); n != 2 {
		t.Errorf("%d copies, want 2", n)
	}
	// some removed, then an error: what is left is what counts
	h.repos[mainAt] = append(h.repos[mainAt], snap("docs", 4, at.AddDate(0, 0, 2)))
	h.forgetErr = errors.New("connection reset")
	run()
}

// A repository takes one copy (#450), whatever the plans. Settings that
// have two already can still be changed.
func TestOneCopyPerRepository(t *testing.T) {
	m, _ := copyRig(t)
	cfg, err := m.Store.Backups()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Repos = append(cfg.Repos, config.ResticRepo{Name: "extra", Repo: config.Repo{Kind: "local", Path: "/NASPool/extra"}},
		config.ResticRepo{Name: "offsite-too", Repo: config.Repo{Kind: "b2", Bucket: "nas-offsite", Prefix: "restic"}},
		config.ResticRepo{Name: "third", Repo: config.Repo{Kind: "local", Path: "/NASPool/third"}})
	for i := range cfg.Restic {
		if cfg.Restic[i].Name == "apps" {
			cfg.Restic[i].Repository = "extra"
		}
	}
	if err := m.Store.SaveBackups(cfg); err != nil {
		t.Fatal(err)
	}
	makeCopy(t, m, copyReq())
	try := func(change func(*CopyRequest)) error {
		q := copyReq()
		q.Name, q.From = "extra-offsite", "extra"
		change(&q)
		_, err := m.PlanCopy(t.Context(), q)
		return err
	}
	for _, to := range []string{"offsite", "offsite-too"} { // two names, one place
		if err := try(func(q *CopyRequest) { q.To = to }); err == nil || !strings.Contains(err.Error(), "already takes the copy main-offsite") {
			t.Errorf("to %s: %v", to, err)
		}
	}
	// the copy itself can change
	q := copyReq()
	q.Action, q.Keep = "set", config.Keep{Daily: 9}
	makeCopy(t, m, q)
	// another can't be pointed there
	q = copyReq()
	q.Name, q.From, q.To = "extra-third", "extra", "third"
	makeCopy(t, m, q)
	q.Action, q.To = "set", "offsite"
	if _, err := m.PlanCopy(t.Context(), q); err == nil || !strings.Contains(err.Error(), "already takes the copy") {
		t.Errorf("edited to offsite: %v", err)
	}
	// two, from before this was checked
	if cfg, err = m.Store.Backups(); err != nil {
		t.Fatal(err)
	}
	cfg.Copies[slices.IndexFunc(cfg.Copies, func(c config.ResticCopy) bool { return c.Name == "extra-third" })].To = "offsite"
	if err := m.Store.SaveBackups(cfg); err != nil {
		t.Fatal(err)
	}
	q.Enabled = false
	makeCopy(t, m, q)
}
