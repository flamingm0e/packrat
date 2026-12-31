package replication

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/subvols"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// btrfsModel is a tiny Btrfs, here and on one SSH target: folders with
// their snapshots, enough for runs. Every command goes through the
// allowlist. What it answers is what btrfs-progs 6.12 answered
// (testdata/show.txt).
type btrfsModel struct {
	here, there map[string]*vol // by path
	calls       []string
	n           int
	fs          string // the target folder's filesystem
	breakAt     bool   // the next transfer breaks off
	unreachable bool   // …and the target can't be reached after it
	full        bool   // the next transfer finds the target full
	power       bool   // the target loses power right after the next transfer
}

type vol struct{ uuid, received, state string } // state: source, whole, writable, part

func (b *btrfsModel) side(c []string) (map[string]*vol, []string, bool) {
	if c[0] == "ssh" {
		return b.there, c[slices.Index(c, "root@backup-02")+1:], true
	}
	return b.here, c, false
}

func fail(cmd, msg string, code int) error { return &sys.ExitError{Cmd: cmd, Code: code, Stderr: msg} }

func (b *btrfsModel) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	c := append([]string{name}, args...)
	if sys.Allowed(name, args) != nil && sys.AllowedWrite(name, args) != nil {
		return nil, fmt.Errorf("not allowed: %s", strings.Join(c, " "))
	}
	b.calls = append(b.calls, strings.Join(c, " "))
	m, a, far := b.side(c)
	if far && b.unreachable {
		return nil, fail("ssh", "ssh: connect to host backup-02 port 22: No route to host", 255)
	}
	last := a[len(a)-1]
	switch strings.Join(a[:len(a)-1], " ") {
	case "stat -f -c %T":
		return []byte(b.fs + "\n"), nil
	case "mkdir -p":
		if strings.HasSuffix(last, sys.Unfinished) {
			m[last] = &vol{state: "marker"}
		}
		return nil, nil
	case "rmdir":
		delete(m, last)
		return nil, nil
	case "btrfs filesystem sync":
		if b.power {
			b.power = false
			return nil, fail("ssh", "Connection reset by peer", 255)
		}
		return nil, nil
	case "ls -1":
		var l []string
		for p := range m {
			if path.Dir(p) == last {
				l = append(l, path.Base(p))
			}
		}
		if len(l) == 0 {
			return nil, fail(a[0], "ls: cannot access '"+last+"': No such file or directory", 2)
		}
		slices.Sort(l)
		return []byte(strings.Join(l, "\n") + "\n"), nil
	case "btrfs subvolume show":
		v := m[last]
		if v == nil {
			return nil, fail(a[0], "ERROR: cannot find real path for '"+last+"': No such file or directory", 1)
		}
		return []byte(show(v)), nil
	case "btrfs subvolume delete":
		if m[last] == nil {
			return nil, fail(a[0], "ERROR: cannot find real path", 1)
		}
		delete(m, last)
		return nil, nil
	case "btrfs filesystem du -s --raw":
		return []byte("     Total   Exclusive  Set shared  Filename\n   8388608     8388608           0  x\n"), nil
	}
	if strings.HasPrefix(strings.Join(a, " "), "btrfs subvolume snapshot -r ") {
		b.n++
		m[last] = &vol{uuid: uuidOf(b.n), state: "source"}
		return nil, nil
	}
	return nil, fmt.Errorf("the model doesn't know %v", a)
}

// the files are no part of the model
func (b *btrfsModel) ReadFile(string) ([]byte, error)      { return nil, os.ErrNotExist }
func (b *btrfsModel) ReadHead(string, int) ([]byte, error) { return nil, os.ErrNotExist }
func (b *btrfsModel) ReadTail(string, int) ([]byte, error) { return nil, os.ErrNotExist }
func (b *btrfsModel) ModTime(string) (time.Time, error)    { return time.Time{}, os.ErrNotExist }
func (b *btrfsModel) Glob(string) ([]string, error)        { return nil, nil }
func (b *btrfsModel) WriteFile(string, []byte) error       { return nil }

func uuidOf(n int) string { return fmt.Sprintf("d7863b00-cbb9-5349-8675-%012d", n) }

var shown = func() map[string]string {
	raw, err := os.ReadFile("testdata/show.txt")
	if err != nil {
		panic(err)
	}
	out := map[string]string{}
	for _, s := range strings.Split(string(raw), "== ")[1:] {
		k, v, _ := strings.Cut(s, "\n")
		out[k] = v
	}
	return out
}()

// show is the recorded answer, with this one's UUIDs.
func show(v *vol) string {
	var l []string
	for _, x := range strings.Split(shown[v.state], "\n") {
		k, val, _ := strings.Cut(x, ":")
		switch val = strings.TrimSpace(val); {
		case strings.TrimSpace(k) == "UUID":
			x = strings.Replace(x, val, v.uuid, 1)
		case strings.TrimSpace(k) == "Received UUID" && v.received != "":
			x = strings.Replace(x, val, v.received, 1)
		}
		l = append(l, x)
	}
	return strings.Join(l, "\n")
}

func (b *btrfsModel) Pipe(ctx context.Context, from, to []string, progress func(string)) error {
	if err := sys.AllowedWrite(from[0], from[1:]); err != nil {
		return err
	}
	if err := sys.AllowedWrite(to[0], to[1:]); err != nil {
		return err
	}
	b.calls = append(b.calls, strings.Join(from, " ")+" | "+strings.Join(to, " "))
	m, a, _ := b.side(to)
	src := b.here[from[len(from)-1]]
	at := a[len(a)-1] + "/" + path.Base(from[len(from)-1])
	if m[at] != nil {
		return fail("btrfs receive on backup-02", "ERROR: creating subvolume failed: File exists", 1)
	}
	if len(from) == 5 {
		base := b.here[from[3]]
		if !slices.ContainsFunc(values(m), func(v *vol) bool { return v.received == base.uuid }) {
			return fail("btrfs receive on backup-02", "ERROR: cannot find parent subvolume "+base.uuid, 1)
		}
	}
	b.n++
	v := &vol{uuid: uuidOf(b.n), received: src.uuid, state: "whole"}
	m[at] = v
	progress("sent 4194304")
	switch {
	case b.breakAt:
		b.breakAt, v.received, v.state = false, "", "part"
		return fail("btrfs receive on backup-02", "client_loop: send disconnect: Broken pipe", 255)
	case b.full:
		b.full, v.received, v.state = false, "", "part"
		return fail("btrfs receive on backup-02", "ERROR: writing to a failed: No space left on device", 1)
	}
	progress("sent 8388608")
	return nil
}

func values(m map[string]*vol) []*vol {
	var l []*vol
	for _, v := range m {
		l = append(l, v)
	}
	return l
}

type fakeSubvols struct{}

func (fakeSubvols) All(context.Context) []string {
	return []string{"shelf/apps", "shelf/apps/db", "shelf/photos", "cold/nas"}
}
func (f fakeSubvols) List(ctx context.Context, pool string) (*subvols.Overview, error) {
	ov := &subvols.Overview{Name: pool, Mount: "/mnt/" + pool}
	for _, s := range f.All(ctx) {
		if p, rel, _ := strings.Cut(s, "/"); p == pool {
			ov.Subvolumes = append(ov.Subvolumes, subvols.Subvol{Path: rel})
		}
	}
	if len(ov.Subvolumes) == 0 {
		return nil, fmt.Errorf("%w: no Btrfs pool %q", subvols.ErrInput, pool)
	}
	return ov, nil
}
func (f fakeSubvols) At(ctx context.Context, dir string) (*subvols.Overview, error) {
	l := strings.Split(dir, "/")
	if len(l) < 3 || l[1] != "mnt" {
		return nil, fmt.Errorf("%s isn't on a Btrfs pool of this NAS", dir)
	}
	return f.List(ctx, l[2])
}

func btrfsPlan(kind string) config.ReplicationPlan {
	p := config.ReplicationPlan{Name: "cold", Subvolumes: []string{"shelf/photos"}, Every: "daily", Time: "02:00", Enabled: true, Keep: config.Keep{Daily: 2},
		Target: config.ReplTarget{Kind: kind, Path: "/mnt/cold/nas"}}
	if kind == "ssh" {
		p.Target.Host, p.Target.User = "backup-02", "root"
	}
	return p
}

type btrfsRuns struct {
	t   *testing.T
	b   *btrfsModel
	p   config.ReplicationPlan
	st  *config.Store
	log []string
	day int
}

func newRuns(t *testing.T, kind string) *btrfsRuns {
	b := &btrfsModel{here: map[string]*vol{}, fs: "btrfs"}
	b.there = b.here
	if kind == "ssh" {
		b.there = map[string]*vol{}
	}
	p := btrfsPlan(kind)
	return &btrfsRuns{t: t, b: b, p: p, st: storeWith(t, p)}
}

// run is the next day's.
func (r *btrfsRuns) run() error {
	r.day++
	r.log = nil
	return Run(context.Background(), r.b, r.st, nil, fakeSubvols{}, "cold", revision(r.p), time.Date(2026, 12, r.day, 2, 0, 0, 0, time.Local), func(l string) { r.log = append(r.log, l) })
}

func (r *btrfsRuns) ok() {
	r.t.Helper()
	if err := r.run(); err != nil {
		r.t.Fatalf("day %d: %v\n%s", r.day, err, strings.Join(r.log, "\n"))
	}
}

func in(m map[string]*vol, dir string) []string {
	var l []string
	for p, v := range m {
		if path.Dir(p) == dir {
			l = append(l, strings.TrimPrefix(path.Base(p), "packrat-repl-cold-202612")+" "+v.state)
		}
	}
	slices.Sort(l)
	return l
}

func (r *btrfsRuns) want(copies string) {
	r.t.Helper()
	if got := strings.Join(in(r.b.there, "/mnt/cold/nas/photos"), ", "); got != copies {
		r.t.Errorf("day %d: copies %q, want %q", r.day, got, copies)
	}
}

func (r *btrfsRuns) lastSend() string {
	for i := len(r.b.calls) - 1; i >= 0; i-- {
		if strings.Contains(r.b.calls[i], " | ") {
			return r.b.calls[i]
		}
	}
	return ""
}

// The first run sends everything, the next ones what changed; here only
// the newest snapshot stays, there what the keep rules say.
func TestBtrfsFullThenIncremental(t *testing.T) {
	for _, kind := range []string{"local", "ssh"} {
		r := newRuns(t, kind)
		for range 4 {
			r.ok()
			if inc := strings.HasPrefix(r.lastSend(), "btrfs send -p "); inc == (r.day == 1) {
				t.Errorf("%s day %d: %s", kind, r.day, r.lastSend())
			}
		}
		r.want("03-020000 whole, 04-020000 whole")
		if got := in(r.b.here, "/mnt/shelf/.snapshots/photos"); len(got) != 1 || got[0] != "04-020000 source" {
			t.Errorf("%s: here %v", kind, got)
		}
		if l := r.log[len(r.log)-1]; !strings.HasPrefix(l, "result Replicated shelf/photos to ") || !strings.Contains(l, "8.0 MiB sent") {
			t.Errorf("result: %s", l)
		}
	}
}

// A transfer that broke off is cleaned up at once, or by the next run when
// the target can't be reached; that run starts from the last whole copy.
func TestBtrfsInterrupted(t *testing.T) {
	for _, gone := range []bool{false, true} {
		r := newRuns(t, "ssh")
		r.ok()
		r.b.breakAt = true
		if gone {
			// it answers until the transfer, then not at all
			r.p = btrfsPlan("ssh")
		}
		b := r.b
		var err error
		if gone {
			err = Run(context.Background(), &cutOff{b}, r.st, nil, fakeSubvols{}, "cold", revision(r.p), time.Date(2026, 12, 2, 2, 0, 0, 0, time.Local), func(string) {})
			r.day++
			r.want("01-020000 whole, 02-020000 part, 02-020000.unfinished marker")
			b.unreachable = false
		} else {
			err = r.run()
			r.want("01-020000 whole")
		}
		if err == nil || !strings.Contains(err.Error(), "again from the beginning") {
			t.Fatalf("broken off: %v", err)
		}
		r.ok()
		r.want("01-020000 whole, 03-020000 whole")
		if !strings.Contains(r.lastSend(), "-p /mnt/shelf/.snapshots/photos/packrat-repl-cold-20261201-020000 ") {
			t.Errorf("not from the last whole copy: %s", r.lastSend())
		}
	}
}

// cutOff loses the target for good once a transfer breaks.
type cutOff struct{ *btrfsModel }

func (c *cutOff) Pipe(ctx context.Context, from, to []string, progress func(string)) error {
	err := c.btrfsModel.Pipe(ctx, from, to, progress)
	c.unreachable = true
	return err
}

func TestBtrfsFullTarget(t *testing.T) {
	r := newRuns(t, "ssh")
	r.ok()
	r.b.full = true
	if err := r.run(); err == nil || !strings.Contains(err.Error(), "the target is full") {
		t.Fatalf("full: %v", err)
	}
	r.want("01-020000 whole")
	r.ok()
	r.want("01-020000 whole, 03-020000 whole")
}

// The target lost power right after a transfer: the copy says it's
// complete, but its files may be empty. It's sent again, never built on.
func TestBtrfsPowerCut(t *testing.T) {
	r := newRuns(t, "ssh")
	r.b.power = true
	if err := r.run(); err == nil {
		t.Fatal("no error")
	}
	r.want("01-020000 whole, 01-020000.unfinished marker")
	r.ok()
	r.want("02-020000 whole")
	if strings.HasPrefix(r.lastSend(), "btrfs send -p") {
		t.Errorf("built on a copy that may be empty: %s", r.lastSend())
	}
	r.b.power = true
	if err := r.run(); err == nil {
		t.Fatal("no error")
	}
	r.ok()
	r.want("02-020000 whole, 04-020000 whole")
	if !strings.HasPrefix(r.lastSend(), "btrfs send -p /mnt/shelf/.snapshots/photos/packrat-repl-cold-20261202-020000 ") {
		t.Errorf("%s", r.lastSend())
	}
}

// A copy someone made writable has their files in it: it's never deleted,
// and never taken for a broken transfer.
func TestBtrfsWritableCopyStays(t *testing.T) {
	r := newRuns(t, "ssh")
	r.ok()
	r.ok()
	v := r.b.there["/mnt/cold/nas/photos/packrat-repl-cold-20261201-020000"]
	v.state, v.received = "writable", ""
	r.ok()
	r.ok()
	r.want("01-020000 writable, 03-020000 whole, 04-020000 whole")

	// the newest one: nothing left to send on top of
	r = newRuns(t, "ssh")
	r.ok()
	v = r.b.there["/mnt/cold/nas/photos/packrat-repl-cold-20261201-020000"]
	v.state, v.received = "writable", ""
	if err := r.run(); err == nil || !strings.Contains(err.Error(), "come from none of the snapshots") {
		t.Fatalf("no common snapshot: %v", err)
	}
	r.want("01-020000 writable")
}

// A snapshot here that someone made writable has their files in it: it's
// never deleted, and nothing is sent on top of it (#427).
func TestBtrfsWritableSourceStays(t *testing.T) {
	const day = "/mnt/shelf/.snapshots/photos/packrat-repl-cold-202612"
	// a stranded older one, with a newer usable base
	r := newRuns(t, "ssh")
	r.ok()
	r.b.breakAt = true
	if err := r.run(); err == nil {
		t.Fatal("no error")
	}
	r.b.here[day+"02-020000"].state = "writable"
	r.ok()
	if r.b.here[day+"02-020000"] == nil || r.b.here[day+"01-020000"] != nil {
		t.Errorf("here %v", in(r.b.here, "/mnt/shelf/.snapshots/photos"))
	}
	if !strings.Contains(strings.Join(r.log, "\n"), "02-020000 isn't the read-only snapshot Packrat took any more") {
		t.Errorf("not reported: %q", r.log)
	}
	if !strings.HasPrefix(r.lastSend(), "btrfs send -p "+day+"01-020000 ") {
		t.Errorf("%s", r.lastSend())
	}

	// the only base: nothing is sent on top of it
	for _, state := range []string{"writable", "part"} { // received once, and a plain snapshot
		r = newRuns(t, "ssh")
		r.ok()
		r.b.here[day+"01-020000"].state = state
		n := len(r.b.calls)
		if err := r.run(); err == nil || !strings.Contains(err.Error(), "come from none of the snapshots") {
			t.Fatalf("%s: %v", state, err)
		}
		if c := strings.Join(r.b.calls[n:], "\n"); r.b.here[day+"01-020000"] == nil || strings.Contains(c, "btrfs send") || strings.Contains(c, "delete") {
			t.Errorf("%s: %s", state, c)
		}
	}

	// made writable while the transfer ran
	r = newRuns(t, "ssh")
	r.ok()
	r.day++
	err := Run(context.Background(), &meanwhile{r.b, func() { r.b.here[day+"01-020000"].state = "part" }}, r.st, nil, fakeSubvols{}, "cold", revision(r.p), time.Date(2026, 12, 2, 2, 0, 0, 0, time.Local), func(string) {})
	if err != nil || r.b.here[day+"01-020000"] == nil {
		t.Errorf("%v, here %v", err, in(r.b.here, "/mnt/shelf/.snapshots/photos"))
	}
}

// meanwhile does something during a transfer.
type meanwhile struct {
	*btrfsModel
	do func()
}

func (m *meanwhile) Pipe(ctx context.Context, from, to []string, progress func(string)) error {
	err := m.btrfsModel.Pipe(ctx, from, to, progress)
	m.do()
	return err
}

// A writable subvolume there without a marker is someone's own, whatever
// its name: it's no broken transfer, and no old copy (#428).
func TestBtrfsUnmarkedWritableStays(t *testing.T) {
	r := newRuns(t, "ssh")
	r.ok()
	r.day++ // the run of day 2 never was
	r.b.there["/mnt/cold/nas/photos/packrat-repl-cold-20261202-020000"] = &vol{uuid: uuidOf(99), state: "part"}
	r.ok()
	r.want("02-020000 part, 03-020000 whole") // it counts as a day the rule keeps
	r.ok()
	r.ok() // now the keep rules would take it
	r.want("02-020000 part, 04-020000 whole, 05-020000 whole")
	if !strings.Contains(strings.Join(r.log, "\n"), "02-020000 isn't a read-only copy Packrat sent") {
		t.Errorf("not reported: %q", r.log)
	}
	// one in the place of the copy to come
	r.b.there["/mnt/cold/nas/photos/packrat-repl-cold-20261206-020000"] = &vol{uuid: uuidOf(98), state: "part"}
	if err := r.run(); err == nil || !strings.Contains(err.Error(), "is there already") {
		t.Fatalf("in the way: %v", err)
	}
	r.want("02-020000 part, 04-020000 whole, 05-020000 whole, 06-020000 part")
}

// An answer that isn't understood is no reason to delete.
func TestBtrfsUnknownAnswer(t *testing.T) {
	for state, want := range map[string]copyState{"source": copyOther, "whole": copyWhole, "writable": copyOther, "part": copyPart} {
		b := &btrfsModel{here: map[string]*vol{"/mnt/x/packrat-repl-a-20261201-020000": {uuid: uuidOf(1), state: state}}}
		if state == "whole" {
			b.here["/mnt/x/packrat-repl-a-20261201-020000"].received = uuidOf(2)
		}
		if got, err := showCopy(context.Background(), b, here, "/mnt/x/packrat-repl-a-20261201-020000"); err != nil || got.state != want {
			t.Errorf("%s: %v %v", state, got, err)
		}
	}
	shown["empty"] = "something else\n"
	b := &btrfsModel{here: map[string]*vol{"/mnt/x/packrat-repl-a-20261201-020000": {state: "empty"}}}
	if got, _ := showCopy(context.Background(), b, here, "/mnt/x/packrat-repl-a-20261201-020000"); got.state != copyOther || got.sent() != "" {
		t.Errorf("not understood: %v", got)
	}
}

// The target's disk isn't mounted: nothing is written, no snapshot taken.
func TestBtrfsFolderNotMounted(t *testing.T) {
	r := newRuns(t, "ssh")
	r.b.fs = "ext2/ext3"
	if err := r.run(); err == nil || !strings.Contains(err.Error(), "isn't on a Btrfs filesystem") {
		t.Fatal(err)
	}
	if len(r.b.here)+len(r.b.there) > 0 {
		t.Errorf("left behind: %v %v", r.b.here, r.b.there)
	}
}

func TestBtrfsPlanReview(t *testing.T) {
	m := &Manager{Host: &btrfsModel{here: map[string]*vol{}, there: map[string]*vol{}, fs: "btrfs"}, Store: &config.Store{Dir: t.TempDir()}, Subvols: fakeSubvols{}}
	ctx := context.Background()
	p := btrfsPlan("local")
	p.Subvolumes = []string{"shelf/photos", "shelf/apps"}
	pl, err := m.Plan(ctx, Request{Action: "create", ReplicationPlan: p})
	if err != nil {
		t.Fatal(err)
	}
	if pl.Pkr != "pkr replication create cold --subvolumes shelf/photos,shelf/apps --to /mnt/cold/nas --every daily --at 02:00 --keep daily=2" {
		t.Error(pl.Pkr)
	}
	if w := strings.Join(pl.Warnings, "\n"); !strings.Contains(w, "Not part of shelf/apps's copy: shelf/apps/db") || !strings.Contains(w, "Both copies are on this NAS") {
		t.Error(w)
	}
	if n := strings.Join(pl.Notes, "\n"); !strings.Contains(n, "starts again from the beginning") {
		t.Error(n)
	}
	// once measured, the review says how much
	m.measure(ctx, fakeSubvols{}.All(ctx))
	if s := m.Sizes(ctx); s.Bytes["shelf/photos"] != 8<<20 || s.Bytes["shelf/apps"] != 0 || s.Measuring {
		t.Errorf("sizes %+v", s)
	}
	if pl, _ := m.Plan(ctx, Request{Action: "create", ReplicationPlan: p}); !strings.Contains(strings.Join(pl.Notes, "\n"), "The first run sends 8.0 MiB") {
		t.Error(pl.Notes)
	}
	for want, change := range map[string]func(p *config.ReplicationPlan){
		"not both":                func(p *config.ReplicationPlan) { p.Datasets = []string{"tank/a"} },
		"no subvolume shelf/nope": func(p *config.ReplicationPlan) { p.Subvolumes = []string{"shelf/nope"} },
		`no Btrfs pool "x"`:       func(p *config.ReplicationPlan) { p.Subvolumes = []string{"x/y"} },
		"is there twice":          func(p *config.ReplicationPlan) { p.Subvolumes = []string{"shelf/photos", "shelf/photos"} },
		"or inside it":            func(p *config.ReplicationPlan) { p.Target.Path = "/mnt/shelf/photos/x" },
		"can't be shelf/photos":   func(p *config.ReplicationPlan) { p.Target.Path = "/mnt/shelf" },
		".snapshots folder":       func(p *config.ReplicationPlan) { p.Target.Path = "/mnt/cold/.snapshots/x" },
		"isn't a folder":          func(p *config.ReplicationPlan) { p.Target.Path = "/mnt/a b" },
		"isn't a folder Packrat":  func(p *config.ReplicationPlan) { p.Target.Path = "/" },
		"ZFS copies only":         func(p *config.ReplicationPlan) { p.Target.Kind = "linked" },
		"as root": func(p *config.ReplicationPlan) {
			p.Target = config.ReplTarget{Kind: "ssh", Host: "backup-02", User: "alex", Path: "/mnt/cold/nas"}
		},
		"takes Btrfs subvolumes": func(p *config.ReplicationPlan) { p.Datasets, p.Subvolumes = []string{"tank/a"}, nil },
	} {
		q := btrfsPlan("local")
		change(&q)
		if _, err := m.Plan(ctx, Request{Action: "create", ReplicationPlan: q}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

// A ZFS plan's revision is what it was before Btrfs came: a job queued by
// the older version still runs after an update.
func TestRevisionUnchangedForZFS(t *testing.T) {
	if got := revision(config.ReplicationPlan{Name: "a", Datasets: []string{"tank/a"}, Target: config.ReplTarget{Kind: "local", Dataset: "b/c"}, Keep: config.Keep{Daily: 1}}); got != "ac7526e52bdd1ca4" {
		t.Errorf("revision %s", got)
	}
}

// A copy named in the hour the clocks repeat is still this plan's after the
// time zone changes: the next run builds on it (#451).
func TestBtrfsAfterZoneChange(t *testing.T) {
	was := tz.Local()
	t.Cleanup(func() { tz.Use(was) })
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	for _, frequent := range []int{1, 3} {
		tz.Use(berlin)
		r := newRuns(t, "local")
		r.p.Keep = config.Keep{Frequent: frequent}
		r.st = storeWith(t, r.p)
		run := func(at time.Time) {
			t.Helper()
			r.log = nil
			if err := Run(context.Background(), r.b, r.st, nil, fakeSubvols{}, "cold", revision(r.p), at, func(l string) { r.log = append(r.log, l) }); err != nil {
				t.Fatalf("keep %d: %v\n%s", frequent, err, strings.Join(r.log, "\n"))
			}
		}
		run(time.Date(2026, 10, 25, 0, 1, 0, 0, time.UTC))
		run(time.Date(2026, 10, 25, 1, 2, 0, 0, time.UTC))
		tz.Use(time.UTC)
		run(time.Date(2026, 10, 25, 2, 3, 0, 0, time.UTC))
		if log := strings.Join(r.log, "\n"); !strings.Contains(log, "-020200b") {
			t.Errorf("keep %d: didn't build on the last copy:\n%s", frequent, log)
		}
		run(time.Date(2026, 10, 26, 2, 3, 0, 0, time.UTC)) // the clock is past the old names
		if n := len(in(r.b.there, "/mnt/cold/nas/photos")); n != frequent {
			t.Errorf("keep %d: %d copies", frequent, n)
		}
	}
}
