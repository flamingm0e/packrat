package coverage

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/appdata"
	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/remotes"
	"packrat/internal/storage"
)

var now = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

type kv map[string]string

func (k kv) Value(s string) (string, error) { return k[s], nil }
func (k kv) SetValue(s, v string) error     { k[s] = v; return nil }

type world struct {
	m      *Manager
	inv    *inventory.Inventory
	stacks []appdata.Stack
	runs   map[string]Copied
	fails  map[string]int
	b      config.Backups
	s      config.Syncs
	t      *testing.T
}

func ds(name string, refer int64) storage.Dataset {
	return storage.Dataset{Name: name, Type: "filesystem", Mounted: true, Mountpoint: "/" + name, Refer: refer}
}

func setup(t *testing.T) *world {
	const g = 1 << 30
	w := &world{t: t, runs: map[string]Copied{}, fails: map[string]int{}}
	w.inv = &inventory.Inventory{Pools: []inventory.Pool{
		{ID: "zfs-tank", Name: "tank", Engine: "zfs", Imported: true, Mountpoint: "/tank", Datasets: []storage.Dataset{ds("tank", 1<<17), ds("tank/photos", g), ds("tank/photos/raw", g), ds("tank/docs", g), ds("tank/lone", g), ds("tank/apps", g),
			{Name: "tank/vm", Type: "volume", Refer: g}, {Name: "tank/var", Type: "filesystem", Mounted: true, Mountpoint: "/var/lib/docker", Refer: g}}},
		{ID: "zfs-vault", Name: "vault", Engine: "zfs", Imported: true, Mountpoint: "/vault", Datasets: []storage.Dataset{ds("vault", 1<<17), ds("vault/copies", 1<<17), ds("vault/copies/photos", g)}},
		{ID: "snapraid-media", Name: "media", Engine: "snapraid", Imported: true, Mountpoint: "/mnt/media", UsedBytes: 9 * g, Members: []inventory.Member{{Device: "/mnt/data/disk1/"}}},
	}}
	store := &config.Store{Dir: t.TempDir()}
	if err := store.SaveShares(config.Shares{Shares: []config.Share{{Name: "photos", Path: "/tank/photos"}, {Name: "docs", Path: "/tank/docs"}, {Name: "media", Path: "/mnt/media"}}}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveStacks(config.Stacks{Stacks: []config.Stack{{Name: "web", Dir: "/tank/apps/web"}}}); err != nil {
		t.Fatal(err)
	}
	w.stacks = []appdata.Stack{{Name: "web", Parts: []appdata.Part{
		{ID: "/tank/apps/web", Path: "/tank/apps/web", In: true}, {ID: "web_db", Path: "/var/lib/other/web_db/_data", In: true}, {ID: "/mnt/media", Path: "/mnt/media", Why: "used by 2 stacks"}}}}
	w.b.Repos = []config.ResticRepo{
		{Name: "near", Repo: config.Repo{Kind: "local", Path: "/mnt/media/restic"}}, {Name: "same", Repo: config.Repo{Kind: "local", Path: "/tank/restic"}},
		{Name: "far", Repo: config.Repo{Kind: "b2", Bucket: "x"}}, {Name: "rest", Repo: config.Repo{Kind: "rest", URL: "https://backup.example.net:8000/nas/"}}, {Name: "loop", Repo: config.Repo{Kind: "rest", URL: "http://localhost:8000/"}}}
	w.m = &Manager{Store: store, KV: kv{}, Now: func() time.Time { return now },
		Inventory: func(context.Context) (*inventory.Inventory, error) { return w.inv, nil },
		Stacks:    func(context.Context, string, bool) ([]appdata.Stack, error) { return w.stacks, nil },
		Remotes: func(context.Context) ([]remotes.Remote, error) {
			return []remotes.Remote{{Name: "gd", Type: "drive"}, {Name: "secret", Type: "crypt", Fields: map[string]string{"remote": "gd:enc"}}, {Name: "disk", Type: "local"},
				{Name: "garage", Type: "s3", Fields: map[string]string{"endpoint": "http://10.0.0.5:3900"}}, {Name: "aws", Type: "s3", Fields: map[string]string{}}, {Name: "box2", Type: "sftp", Fields: map[string]string{"host": "nas-parents.example.net"}}}, nil
		},
		LastCopy: func(pool, _ string) (Copied, bool) { c, ok := w.runs[pool]; return c, ok },
		Failing:  func(pool, _ string, _ time.Time) (int, string) { return w.fails[pool], "the repository is locked" }}
	return w
}

// ran: the plan or job last copied everything it has now, so long ago.
func (w *world) ran(pool string, ago time.Duration, stackPaths ...string) {
	b := w.b
	for i := range b.Restic {
		if r, ok := b.Repo(b.Restic[i].Repository); ok {
			b.Restic[i].Repo = r.Repo
		}
	}
	reads, dest := Ends(b, w.s, pool)
	w.runs[pool] = Copied{At: now.Add(-ago), Known: true, Reads: append(slices.Clone(reads), stackPaths...), Dest: dest}
}

func (w *world) read() *View {
	w.t.Helper()
	cov, _ := w.m.Store.Backups()
	w.b.Coverage = cov.Coverage
	if err := w.m.Store.SaveBackups(w.b); err != nil {
		w.t.Fatal(err)
	}
	if err := w.m.Store.SaveSyncs(w.s); err != nil {
		w.t.Fatal(err)
	}
	v, err := w.m.Read(context.Background(), false)
	if err != nil {
		w.t.Fatal(err)
	}
	return v
}

func (w *world) item(id string) Item {
	w.t.Helper()
	v := w.read()
	i := slices.IndexFunc(v.Items, func(i Item) bool { return i.ID == id })
	if i < 0 {
		w.t.Fatalf("no %s in %+v", id, v.Items)
	}
	return v.Items[i]
}

func plan(name, repo string, sources ...string) config.ResticPlan {
	return config.ResticPlan{Name: name, Repository: repo, Sources: sources, Every: "daily", Time: "03:00", Enabled: true}
}

func (w *world) want(id, state, verdict string) Item {
	w.t.Helper()
	i := w.item(id)
	if i.State != state || i.Verdict != verdict {
		w.t.Errorf("%s = %s, %q (%s); want %s, %q\n%+v", id, i.State, i.Verdict, i.Summary, state, verdict, i.Copies)
	}
	return i
}

func TestWhatIsListed(t *testing.T) {
	w := setup(t)
	w.b.Replication = []config.ReplicationPlan{{Name: "v", Datasets: []string{"tank/photos"}, Recursive: true, Target: config.ReplTarget{Kind: "local", Dataset: "vault/copies"}, Every: "daily", Enabled: true}}
	var ids []string
	for _, i := range w.read().Items {
		ids = append(ids, i.ID)
	}
	slices.Sort(ids)
	// not: datasets in or holding a share or stack, Docker's own, an empty
	// parent, and what replication made
	if want := []string{"dataset:tank/lone", "share:docs", "share:media", "share:photos", "stack:web", "volume:tank/vm"}; !slices.Equal(ids, want) {
		t.Errorf("items = %v, want %v", ids, want)
	}
}

func TestCopies(t *testing.T) {
	w := setup(t)
	i := w.want("share:media", "bad", "Only on media")
	if i.Summary != "Nothing else has it" || len(i.Notes) != 1 || !strings.HasPrefix(i.Notes[0], "Parity") {
		t.Errorf("media = %+v", i)
	}
	// the same pool, or a server on this NAS, is no copy
	w.b.Restic = []config.ResticPlan{plan("a", "same", "/tank/docs"), plan("l", "loop", "/tank/docs")}
	w.ran("restic-a", time.Hour)
	w.ran("restic-l", time.Hour)
	w.want("share:docs", "bad", "Only on tank")
	// a plan that hasn't run is none yet
	w.b.Restic = []config.ResticPlan{plan("docs", "near", "/tank")}
	if i := w.want("share:docs", "bad", "Only on tank"); i.Copies[1].Label != "Not yet" {
		t.Errorf("not run = %+v", i.Copies)
	}
	w.ran("restic-docs", time.Hour)
	w.want("share:docs", "ok", "2 copies, none offsite")
	w.b.Restic = append(w.b.Restic, plan("far", "far", "/tank/docs"))
	w.ran("restic-far", time.Hour)
	w.want("share:docs", "ok", "3 copies, 1 offsite")
	// two plans to one place are one copy
	w.b.Restic = append(w.b.Restic, plan("again", "far", "/tank/docs"))
	w.ran("restic-again", time.Hour)
	w.want("share:docs", "ok", "3 copies, 1 offsite")
	// a folder added since the last run isn't copied
	w.b.Restic[2].Sources = []string{"/tank/docs", "/mnt/media"}
	if i := w.want("share:media", "bad", "Only on media"); !strings.Contains(i.Copies[1].Note, "since this was added") {
		t.Errorf("added = %+v", i.Copies)
	}
	// nor to a place the plan goes to since
	w.b.Restic = []config.ResticPlan{plan("far", "rest", "/tank/docs")}
	w.want("share:docs", "bad", "Only on tank")
	// a run from before this was noted counts
	w.runs["restic-far"] = Copied{At: now.Add(-time.Hour)}
	w.want("share:docs", "ok", "2 copies, none offsite")
	// a part isn't all of it
	w.b.Restic = []config.ResticPlan{plan("far", "far", "/tank/docs/2026")}
	w.ran("restic-far", time.Hour)
	w.want("share:docs", "bad", "Only a part has a copy")
}

func TestLate(t *testing.T) {
	w := setup(t)
	w.b.Restic = []config.ResticPlan{plan("far", "far", "/tank/docs"), plan("near", "near", "/tank/docs")}
	w.ran("restic-far", 12*24*time.Hour)
	w.ran("restic-near", time.Hour)
	w.fails["restic-far"] = 12
	i := w.want("share:docs", "late", "Offsite copy is 12 days old")
	if !slices.Contains(i.Notes, "The last 12 runs of far failed: the repository is locked.") || !i.Copies[1].Late {
		t.Errorf("late = %+v", i)
	}
	// by hand is as often as the owner likes
	w.b.Restic[0].Every = "manual"
	w.want("share:docs", "ok", "3 copies, 1 offsite")
	// after a sync job: as often as that one
	w.s.Rclone = []config.RcloneJob{{Name: "pull", Mode: "copy", From: "gd:x", To: "/tank/docs/x", Every: "daily", Enabled: true}}
	w.b.Restic[0].Every, w.b.Restic[0].After = "after", "pull"
	w.want("share:docs", "late", "Offsite copy is 12 days old")
}

func TestReplicationNeedsWhatIsInside(t *testing.T) {
	w := setup(t)
	p := config.ReplicationPlan{Name: "v", Datasets: []string{"tank/photos"}, Target: config.ReplTarget{Kind: "local", Dataset: "vault/copies"}, Every: "daily", Enabled: true}
	w.b.Replication = []config.ReplicationPlan{p}
	w.ran("repl-v", time.Hour)
	w.want("share:photos", "bad", "Only a part has a copy")
	w.b.Replication[0].Recursive = true
	w.ran("repl-v", time.Hour)
	w.want("share:photos", "ok", "2 copies, none offsite")
	w.b.Replication[0].Datasets = []string{"tank/vm"}
	w.b.Replication[0].Target = config.ReplTarget{Kind: "ssh", Host: "nas2.example.net", Dataset: "b/c"}
	w.ran("repl-v", time.Hour)
	w.want("volume:tank/vm", "ok", "2 copies, none offsite")
}

func TestStacks(t *testing.T) {
	w := setup(t)
	db := "/var/lib/other/web_db/_data"
	w.want("stack:web", "bad", "Only on tank and the system disk")
	p := plan("apps", "far")
	p.Stacks = []config.PlanStack{{Name: "web", Folders: []string{"/tank/apps/web", "web_db"}}}
	w.b.Restic = []config.ResticPlan{p}
	w.ran("restic-apps", time.Hour, "/tank/apps/web", db)
	w.want("stack:web", "ok", "2 copies, 1 offsite")
	// a volume the last run didn't have
	w.ran("restic-apps", time.Hour, "/tank/apps/web")
	w.want("stack:web", "bad", "Only a part has a copy")
	// two plans can have it together, and leaving a part out was a choice
	w.b.Restic = []config.ResticPlan{plan("dir", "far", "/tank/apps"), plan("vol", "far", "/var/lib/other")}
	w.ran("restic-dir", time.Hour)
	w.ran("restic-vol", time.Hour)
	w.want("stack:web", "ok", "2 copies, 1 offsite")
	p.Stacks = []config.PlanStack{{Name: "web", Folders: []string{"/tank/apps/web"}, LeftOut: []string{"web_db"}}}
	w.b.Restic = []config.ResticPlan{p}
	w.ran("restic-apps", time.Hour, "/tank/apps/web")
	if i := w.want("stack:web", "ok", "2 copies, 1 offsite"); !slices.Contains(i.Notes, "web_db was left out of the plan apps.") {
		t.Errorf("notes = %v", i.Notes)
	}
	w.stacks[0].Problem = "no such file"
	w.want("stack:web", "unknown", "Can’t tell")
}

func TestSyncJobsAndPlaces(t *testing.T) {
	w := setup(t)
	w.s.Rsync = []config.RsyncJob{{Name: "out", Direction: "push", Local: "/tank/docs", Remote: config.Remote{Kind: "ssh", Host: "nas-parents.example.net"}, Every: "daily", Enabled: true, Delete: true}}
	w.ran("rsync-out", time.Hour)
	i := w.want("share:docs", "ok", "2 copies, none offsite")
	if len(i.Notes) != 1 || !strings.Contains(i.Notes[0], "mirrors") {
		t.Errorf("notes = %v", i.Notes)
	}
	on, off := true, false
	set := func(q Mark) error { w.read(); return w.m.Set(context.Background(), q) }
	if err := set(Mark{Destination: "host:nas-parents.example.net", Offsite: &on}); err != nil {
		t.Fatal(err)
	}
	w.want("share:docs", "ok", "2 copies, 1 offsite")
	for to, offsite := range map[string]string{"gd:d": "1 offsite", "secret:d": "1 offsite", "aws:b": "1 offsite", "garage:b": "none offsite", "box2:d": "none offsite", "disk:srv/x": "none offsite"} {
		w.s.Rsync, w.s.Rclone = nil, []config.RcloneJob{{Name: "up", Mode: "copy", From: "/tank/docs", To: to, Every: "daily", Enabled: true}}
		w.ran("rsync-up", time.Hour)
		w.want("share:docs", "ok", "2 copies, "+offsite)
	}
	// a local remote on the same pool
	w.s.Rclone[0].To = "disk:tank/lone/x"
	w.ran("rsync-up", time.Hour)
	w.want("share:docs", "bad", "Only on tank")
	if err := set(Mark{Destination: "remote:disk", Offsite: &on}); !errors.Is(err, ErrInput) {
		t.Errorf("offsite on this NAS: %v", err)
	}
	// what's brought here has its original there
	w.s.Rclone[0] = config.RcloneJob{Name: "down", Mode: "sync", From: "gd:d", To: "/tank/docs", Every: "daily", Enabled: true}
	w.ran("rsync-down", time.Hour)
	if i := w.want("share:docs", "ok", "2 copies, 1 offsite"); i.Copies[1].Label != "Comes from" || len(i.Notes) != 0 {
		t.Errorf("pulled = %+v", i)
	}
	if err := set(Mark{Item: "share:media", Needed: &off}); err != nil {
		t.Fatal(err)
	}
	w.want("share:media", "skip", "Not needed")
	if err := set(Mark{Item: "share:media", Needed: &on}); err != nil {
		t.Fatal(err)
	}
	w.want("share:media", "bad", "Only on media")
	for _, q := range []Mark{{}, {Item: "share:gone", Needed: &off}, {Destination: "repo:none", Offsite: &on}, {Item: "share:media", Needed: &on, Destination: "x", Offsite: &on}} {
		if err := set(q); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", q, err)
		}
	}
}

// Only what was covered and no longer is warns (Q53), once, and a NAS that
// was off gets an hour to catch up.
func TestAlerts(t *testing.T) {
	w := setup(t)
	at := now
	w.m.Now = func() time.Time { return at }
	alerts := func() map[string]Alert {
		w.read()
		at = at.Add(settle)
		return w.m.Alerts(context.Background())
	}
	w.b.Restic = []config.ResticPlan{plan("far", "far", "/tank/docs", "/tank/photos")}
	w.ran("restic-far", 72*time.Hour)
	if a := w.m.Alerts(context.Background()); len(a) != 0 {
		t.Errorf("at the start: %v", a)
	}
	a := alerts()
	if len(a) != 1 || !strings.Contains(a["restic-far"].Detail, "docs and photos") {
		t.Errorf("overdue: %v", a)
	}
	w.runs["restic-far"] = Copied{At: at, Known: false}
	if a := alerts(); len(a) != 0 {
		t.Errorf("caught up: %v", a)
	}
	// the plan is gone: both had a copy; media never had one
	w.b.Restic = nil
	if a := alerts(); len(a) != 2 || a["share:docs"].Title != "The share docs has no copy off its pool any more" {
		t.Errorf("gone: %v", a)
	}
	// a restart keeps them, and the pool being away decides nothing
	w.m.started, w.m.checked = time.Time{}, time.Time{}
	if a := w.m.Alerts(context.Background()); len(a) != 2 {
		t.Errorf("after a restart: %v", a)
	}
	w.inv.Pools[0].Imported = false
	if err := w.m.Store.SavePool(config.ManagedPool{ID: "zfs-tank", Name: "tank", Engine: "zfs"}); err != nil {
		t.Fatal(err)
	}
	w.want("share:docs", "unknown", "Can’t tell")
	if a := alerts(); len(a) != 2 {
		t.Errorf("pool away: %v", a)
	}
	w.inv.Pools[0].Imported = true
	off := false
	for _, n := range []string{"share:docs", "share:photos"} {
		if err := w.m.Set(context.Background(), Mark{Item: n, Needed: &off}); err != nil {
			t.Fatal(err)
		}
	}
	if a := alerts(); len(a) != 0 {
		t.Errorf("not needed: %v", a)
	}
}

// One cloud account is one place, also through a crypt remote (#412).
func TestWrappedRemoteIsOnePlace(t *testing.T) {
	w := setup(t)
	w.s.Rclone = []config.RcloneJob{
		{Name: "up", Mode: "copy", From: "/tank/docs", To: "gd:enc/docs", Every: "daily", Enabled: true},
		{Name: "hidden", Mode: "copy", From: "/tank/docs", To: "secret:docs", Every: "daily", Enabled: true}}
	w.ran("rsync-up", time.Hour)
	w.ran("rsync-hidden", time.Hour)
	if v := w.item("share:docs").Verdict; v != "2 copies, 1 offsite" {
		t.Errorf("one account twice = %q", v)
	}
	w.s.Rclone[1].To = "aws:docs" // another one
	w.ran("rsync-hidden", time.Hour)
	if v := w.item("share:docs").Verdict; v != "3 copies, 2 offsite" {
		t.Errorf("two accounts = %q", v)
	}
}

// The same snapshots in a second repository are a copy of their own, as old
// as the backups it copied, and a plan says when a restore was last tested
// (Phase 24).
func TestSecondCopy(t *testing.T) {
	w := setup(t)
	w.b.Restic = []config.ResticPlan{plan("docs", "near", "/tank/docs")}
	w.ran("restic-docs", 2*time.Hour)
	w.want("share:docs", "ok", "2 copies, none offsite")
	w.b.Copies = []config.ResticCopy{{Name: "near-far", From: "near", To: "far", Every: "after", Enabled: true, Keep: config.Keep{Daily: 7}}}
	i := w.want("share:docs", "ok", "2 copies, none offsite")
	if c := i.Copies[2]; c.Label != "Not yet" {
		t.Errorf("before its first run: %+v", c)
	}
	ran := func(ago time.Duration) {
		_, dest := Ends(w.b, w.s, "restic-copy.near-far")
		w.runs["restic-copy.near-far"] = Copied{At: now.Add(-ago), Known: true, Reads: []string{"/tank/docs"}, Dest: dest}
	}
	ran(time.Hour)
	tested := now.Add(-48 * time.Hour)
	w.m.LastTest = func(plan string) (*time.Time, bool) { return &tested, true }
	i = w.want("share:docs", "ok", "3 copies, 1 offsite")
	if c := i.Copies[1]; c.Tested == nil || !strings.Contains(c.Note, "last test restore failed") {
		t.Errorf("tested: %+v", c)
	}
	if c := i.Copies[2]; c.Label != "Offsite" || c.Tested != nil {
		t.Errorf("second copy: %+v", c)
	}
	// it runs, but the backups it copies stopped
	w.ran("restic-docs", 10*24*time.Hour)
	if i = w.item("share:docs"); i.State != "late" {
		t.Errorf("state %s %s", i.State, i.Verdict)
	}
}

// Copies made before an update still count after it: destinations as v1.14.4
// and v1.14.5 noted them.
func TestDestinationsOfEarlierVersions(t *testing.T) {
	for _, c := range []struct {
		repo  config.Repo
		noted []string
	}{
		{config.Repo{Kind: "local", Path: "/mnt/media/restic"}, []string{"local|/mnt/media/restic|||||", "local|/mnt/media/restic||||||||0"}},
		{config.Repo{Kind: "b2", Bucket: "nas-offsite", Prefix: "restic"}, []string{"b2||||nas-offsite|restic|", "b2||||nas-offsite|restic||||0"}},
		{config.Repo{Kind: "s3", Endpoint: "https://s3.example.com", Bucket: "nas"}, []string{"s3|||https://s3.example.com|nas||", "s3|||https://s3.example.com|nas|||||0"}},
		{config.Repo{Kind: "rclone", Remote: "cloud", Path: "restic"}, []string{"rclone|restic|cloud||||", "rclone|restic|cloud|||||||0"}},
		{config.Repo{Kind: "rest", URL: "https://backup.example.com:8000/nas/"}, []string{"rest||||||https://backup.example.com:8000/nas/", "rest||||||https://backup.example.com:8000/nas/|||0"}},
		{config.Repo{Kind: "ssh", Program: "borg", User: "robin", Host: "backup.example.com", Port: 22, Path: "/srv/borg"}, []string{"ssh|/srv/borg||||||robin|backup.example.com|22"}},
	} {
		for _, n := range c.noted {
			if !sameDest(n, repoDest(c.repo)) {
				t.Errorf("%s: noted %q, now %q", c.repo.Kind, n, repoDest(c.repo))
			}
		}
		other := c.repo
		other.Path += "/other"
		if sameDest(c.noted[0], repoDest(other)) {
			t.Errorf("%s: another folder is the same", c.repo.Kind)
		}
	}

	w := setup(t)
	w.b.Restic = []config.ResticPlan{plan("docs", "near", "/tank/docs")}
	w.ran("restic-docs", 2*time.Hour)
	w.m.started = now.Add(-2 * time.Hour)
	for _, end := range []string{"", "|||0"} {
		c := w.runs["restic-docs"]
		c.Dest = strings.TrimSuffix(c.Dest, "|||0") + end
		w.runs["restic-docs"] = c
		w.want("share:docs", "ok", "2 copies, none offsite")
		w.m.checked = time.Time{}
		if a := w.m.Alerts(context.Background()); len(a) != 0 {
			t.Errorf("%q: %v", end, a)
		}
	}
}

// A second copy is as old as the newest backup it holds, not as the last one
// made here (#430).
func TestSecondCopyAge(t *testing.T) {
	const day = 24 * time.Hour
	w := setup(t)
	w.b.Restic = []config.ResticPlan{plan("docs", "near", "/tank/docs"), plan("pics", "near", "/tank/photos")}
	w.b.Copies = []config.ResticCopy{{Name: "near-far", From: "near", To: "far", Every: "daily", Time: "05:30", Enabled: true, Keep: config.Keep{Daily: 7}}}
	copied := func(ago time.Duration, holds map[string]time.Duration, lacks ...string) {
		_, dest := Ends(w.b, w.s, "restic-copy.near-far")
		c := Copied{At: now.Add(-ago), Known: true, Reads: []string{"/tank/docs", "/tank/photos"}, Dest: dest, Newest: map[string]time.Time{}, Lacks: lacks}
		for p, a := range holds {
			c.Newest[p] = now.Add(-a)
		}
		w.runs["restic-copy.near-far"] = c
	}
	second := func() Copy {
		t.Helper()
		i := w.item("share:docs")
		return i.Copies[2]
	}
	w.ran("restic-docs", 10*day)
	w.ran("restic-pics", 2*time.Hour)
	copied(time.Hour, map[string]time.Duration{"docs": 10 * day, "pics": 2 * time.Hour})
	if c := second(); !c.Late || !c.Last.Equal(now.Add(-10*day)) {
		t.Errorf("old: %+v", c)
	}
	// only the backup here ran since
	w.ran("restic-docs", time.Minute)
	if c := second(); !c.Late || !c.Last.Equal(now.Add(-10*day)) {
		t.Errorf("after a backup here: %+v", c)
	}
	if i := w.item("share:docs"); i.State != "late" || !strings.Contains(i.Verdict, "10 days old") {
		t.Errorf("%s %s", i.State, i.Verdict)
	}
	// the copy takes it
	copied(0, map[string]time.Duration{"docs": time.Minute, "pics": 2 * time.Hour}, "docs")
	if c := second(); c.Late || !strings.Contains(c.Note, "couldn’t be read") {
		t.Errorf("copied: %+v", c)
	}
	// a daily copy just before the daily backup holds one that is a day old
	// already: not late until the next one is missed
	copied(30*time.Hour, map[string]time.Duration{"docs": 53 * time.Hour})
	if c := second(); c.Late {
		t.Errorf("a day behind: %+v", c)
	}
	copied(49*time.Hour, map[string]time.Duration{"docs": 50 * time.Hour})
	if c := second(); !c.Late {
		t.Errorf("it stopped: %+v", c)
	}
	// no backup of the plan is in it
	copied(time.Hour, map[string]time.Duration{"pics": 2 * time.Hour})
	if c := second(); c.Label != "Not yet" {
		t.Errorf("none: %+v", c)
	}
	// a plan without a schedule: its copy isn't late when nothing is new
	w.b.Restic[0].Every = "manual"
	copied(time.Hour, map[string]time.Duration{"docs": 10 * day})
	if c := second(); c.Late {
		t.Errorf("by hand: %+v", c)
	}
}

// A Btrfs plan copies a subvolume without the ones inside it (Phase 24).
func TestBtrfsReplicationNeedsWhatIsInside(t *testing.T) {
	w := setup(t)
	w.inv.Pools = append(w.inv.Pools, inventory.Pool{ID: "btrfs-shelf", Name: "shelf", Engine: "btrfs", Imported: true, Mountpoint: "/mnt/shelf"},
		inventory.Pool{ID: "btrfs-cold", Name: "cold", Engine: "btrfs", Imported: true, Mountpoint: "/mnt/cold"})
	w.m.Subvolumes = func(context.Context) []string { return []string{"shelf/apps", "shelf/apps/db", "shelf/photos"} }
	if err := w.m.Store.SaveShares(config.Shares{Shares: []config.Share{{Name: "apps", Path: "/mnt/shelf/apps"}, {Name: "raw", Path: "/mnt/shelf/photos/raw"}, {Name: "loose", Path: "/mnt/shelf/loose"}}}); err != nil {
		t.Fatal(err)
	}
	w.b.Replication = []config.ReplicationPlan{{Name: "c", Subvolumes: []string{"shelf/apps", "shelf/photos"}, Target: config.ReplTarget{Kind: "local", Path: "/mnt/cold/nas"}, Every: "daily", Enabled: true}}
	w.ran("repl-c", time.Hour)
	w.want("share:raw", "ok", "2 copies, none offsite")
	w.want("share:apps", "bad", "Only a part has a copy")
	w.want("share:loose", "bad", "Only on shelf")
	w.b.Replication[0].Subvolumes = append(w.b.Replication[0].Subvolumes, "shelf/apps/db")
	w.ran("repl-c", time.Hour)
	w.want("share:apps", "ok", "2 copies, none offsite")
	// the same pool is no copy
	w.b.Replication[0].Target.Path = "/mnt/shelf/copies"
	w.ran("repl-c", time.Hour)
	w.want("share:raw", "bad", "Only on shelf")
}

// Another port may be another machine (#453): what went to the old one isn't
// at the new one. The usual port, written or not, is the same place, and a
// run from before ports were noted still counts.
func TestAnotherPort(t *testing.T) {
	w := setup(t)
	w.b.Replication = []config.ReplicationPlan{{Name: "v", Datasets: []string{"tank/vm"}, Target: config.ReplTarget{Kind: "ssh", Host: "backup.example.com", Dataset: "b/c"}, Every: "daily", Enabled: true}}
	w.s.Rsync = []config.RsyncJob{{Name: "d", Direction: "push", Local: "/tank/docs", Remote: config.Remote{Kind: "ssh", Host: "backup.example.com", Path: "/srv/docs"}, Every: "daily", Enabled: true}}
	w.ran("repl-v", time.Hour)
	w.ran("rsync-d", time.Hour)
	port := func(p int) { w.b.Replication[0].Target.Port, w.s.Rsync[0].Remote.Port = p, p }
	seen := func() (out []string) {
		for _, id := range []string{"volume:tank/vm", "share:docs"} {
			out = append(out, w.item(id).State)
		}
		return
	}
	was := seen()
	port(22)
	if got := seen(); !slices.Equal(got, was) {
		t.Errorf("port 22 written out: %v, was %v", got, was)
	}
	port(2222)
	for i, s := range seen() {
		if s == was[i] {
			t.Errorf("item %d on another port: still %s", i, s)
		}
	}
	for pool, r := range w.runs { // as v1.14.12 noted them
		r.Dest = strings.TrimSuffix(r.Dest, "|port=22")
		w.runs[pool] = r
	}
	if got := seen(); !slices.Equal(got, was) {
		t.Errorf("runs from before: %v, was %v", got, was)
	}
	d := func(kind string, port int) string {
		return rsyncDest(config.Remote{Kind: kind, Host: "h", Module: "m", Port: port})
	}
	if d("daemon", 0) != d("daemon", 873) || d("daemon", 0) == d("daemon", 874) || d("ssh", 0) == d("ssh", 873) {
		t.Error("the daemon's usual port is 873")
	}
	if s := replDest(config.ReplTarget{Kind: "linked", System: "vault-01", Dataset: "b/c"}); strings.Contains(s, "port") {
		t.Errorf("linked: %s", s)
	}
}
