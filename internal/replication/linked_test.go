package replication

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/copies"
	"packrat/internal/sys"
	"packrat/internal/systems"
)

const (
	hostKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHOST"
	myKey   = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMINE"
	there   = "backup/replicas/vault-01"
)

// linkedHost is zfsModel with files, ssh-keygen and ssh-keyscan.
type linkedHost struct {
	*zfsModel
	files map[string]string
	scan  string // the host key that answers ("" none)
}

func (h *linkedHost) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	switch name {
	case "mkdir", "ssh-keygen", "ssh-keyscan":
		if sys.Allowed(name, args) != nil && sys.AllowedWrite(name, args) != nil {
			return nil, errors.New("not allowed: " + strings.Join(args, " "))
		}
		if name == "mkdir" {
			h.files["dir "+args[len(args)-1]] = ""
			return nil, nil
		}
		if name == "ssh-keygen" {
			if _, ok := h.files["dir "+sys.KeysDir]; !ok { // a NAS that never had a key
				return nil, &sys.ExitError{Cmd: name, Code: 1, Stderr: "No such file or directory"}
			}
			h.files[args[len(args)-1]+".pub"] = myKey + " packrat-copies\n"
			return nil, nil
		}
		if h.scan == "" {
			return nil, &sys.ExitError{Cmd: name, Code: 1}
		}
		return []byte("# comment\nbackup-02.lan " + h.scan + "\n"), nil
	}
	return h.zfsModel.Run(ctx, name, args...)
}
func (h *linkedHost) ReadFile(p string) ([]byte, error) {
	if s, ok := h.files[p]; ok {
		return []byte(s), nil
	}
	return nil, os.ErrNotExist
}
func (h *linkedHost) WriteFile(p string, b []byte) error {
	if err := sys.AllowedFile(p); err != nil {
		return err
	}
	h.files[p] = string(b)
	return nil
}

// fakeLink is a linked system that stores this NAS's copies.
type fakeLink struct {
	in      copies.Info
	err     error
	plans   []config.CopyPlan
	ran     []string
	dropped []string
	held    copies.Held
	heldErr error
}

func (f *fakeLink) Links() ([]systems.Link, error) {
	return []systems.Link{{Name: "backup-02", Access: systems.Watch, Color: 3}}, nil
}
func (f *fakeLink) CopyInfo(context.Context, string) (copies.Info, string, error) {
	return f.in, "backup-02.lan", f.err
}
func (f *fakeLink) CopyKey(_ context.Context, _, k string) error { f.in.Key = k; return f.err }
func (f *fakeLink) CopyPlans(_ context.Context, _ string, ps []config.CopyPlan) error {
	if f.err == nil {
		f.plans, f.in.Plans = ps, copies.PlansDigest(ps)
	}
	return f.err
}
func (f *fakeLink) CopiesRan(_ context.Context, _, p string) (copies.Pruned, error) {
	f.ran = append(f.ran, p)
	return copies.Pruned{Removed: 1}, nil
}
func (f *fakeLink) CopyDrop(_ context.Context, _, ds string) error {
	f.dropped = append(f.dropped, ds)
	return nil
}

func (f *fakeLink) CopySettings(_ context.Context, _ string, on bool, at string) error {
	f.in.Settings.On, f.in.Settings.Time = on, at
	return f.err
}
func (f *fakeLink) CopiesHeld(context.Context, string) (copies.Held, error) { return f.held, f.heldErr }

func linkedRig(t *testing.T) (*Manager, *linkedHost, *fakeLink, Request) {
	t.Helper()
	h := &linkedHost{zfsModel: &zfsModel{here: map[string][]snapAt{"tank/photos": nil}, there: map[string][]snapAt{there: nil}}, files: map[string]string{}, scan: hostKey}
	l := &fakeLink{in: copies.Info{Name: "backup-02", Allowed: true, Pool: "backup", Dataset: there, Account: "packrat-copies-1", Port: 22, HostKeys: []string{hostKey}, AlwaysKeep: "7 daily"}}
	m := &Manager{Host: h, Store: &config.Store{Dir: t.TempDir()}, Linked: l}
	q := Request{Action: "create", ReplicationPlan: photos("")}
	q.Target = config.ReplTarget{Kind: "linked", System: "backup-02"}
	return m, h, l, q
}

func TestLinkedPlanAndRun(t *testing.T) {
	m, h, l, q := linkedRig(t)
	ctx := context.Background()
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(pl.Commands, "\n")
	if strings.Contains(all, "destroy -r "+there) || strings.Contains(all, there+"/photos@packrat-repl-offsite-…") {
		t.Errorf("the plan destroys there:\n%s", all)
	}
	if !strings.Contains(pl.Pkr, "--to-system backup-02") || strings.Contains(pl.Pkr, " --to ") {
		t.Errorf("pkr: %s", pl.Pkr)
	}
	q.Revision = pl.Revision
	res, err := m.Apply(ctx, q)
	if err != nil || !res.OK {
		t.Fatalf("%v %+v", err, res)
	}
	b, _ := m.Store.Backups()
	// how to reach it isn't saved: the link knows
	if got := b.Replication[0].Target; got != (config.ReplTarget{Kind: "linked", System: "backup-02", Dataset: there}) {
		t.Errorf("saved %+v", got)
	}
	if l.in.Key != myKey || len(l.plans) != 1 || l.plans[0].Name != "offsite" {
		t.Errorf("told: key %q plans %+v", l.in.Key, l.plans)
	}
	if h.files[sys.CopiesKnownHosts("backup-02")] == "" {
		t.Error("no host keys")
	}
	rev := m.Revision("offsite")
	var log []string
	day := time.Date(2026, 12, 5, 2, 0, 0, 0, time.Local)
	for d := range 3 {
		h.clock = day.AddDate(0, 0, d)
		if err := Run(ctx, h, m.Store, l, nil, "offsite", rev, h.clock, func(s string) { log = append(log, s) }); err != nil {
			t.Fatalf("%v\n%s", err, strings.Join(log, "\n"))
		}
	}
	if len(h.there[there+"/photos"]) != 3 || len(h.here["tank/photos"]) != 1 || len(l.ran) != 3 {
		t.Errorf("there %v, here %v, ran %v", h.there, h.here, l.ran)
	}
	for _, c := range h.calls {
		if strings.HasPrefix(c, "ssh ") && strings.Contains(c, " destroy ") {
			t.Errorf("destroyed there: %s", c)
		}
	}
	if ov, err := m.Read(ctx, true); err != nil || len(ov.Plans[0].Points) != 3 || ov.Plans[0].Where != "backup-02 (linked) · "+there {
		t.Errorf("%+v %v", ov, err)
	}
	// the permission ended there: nothing is snapshotted or sent
	l.in.Allowed, l.in.Reason = false, "Doesn't store copies for this NAS yet."
	before := len(h.calls)
	if err := Run(ctx, h, m.Store, l, nil, "offsite", rev, h.clock, func(string) {}); err == nil || err.Error() != "backup-02: doesn't store copies for this NAS yet." {
		t.Errorf("err = %v", err)
	}
	if len(h.calls) != before {
		t.Errorf("ran %v", h.calls[before:])
	}
	// it can still be turned off here
	q2 := Request{Action: "set", ReplicationPlan: b.Replication[0]}
	q2.Enabled = false
	pl, err = m.Plan(ctx, q2)
	if err != nil || len(pl.Warnings) == 0 {
		t.Fatalf("%+v %v", pl, err)
	}
	q2.Revision = pl.Revision
	if res, err := m.Apply(ctx, q2); err != nil || !res.OK {
		t.Fatalf("%v %+v", err, res)
	}
	b, _ = m.Store.Backups()
	if b.Replication[0].Enabled || b.Replication[0].Target.Dataset != there {
		t.Errorf("%+v", b.Replication[0])
	}
}

func TestLinkedRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*linkedHost, *fakeLink, *Request)
		want   string
	}{
		"not allowed":     {func(_ *linkedHost, l *fakeLink, _ *Request) { l.in.Allowed, l.in.Reason = false, "Has no ZFS pool." }, "backup-02: has no ZFS pool"},
		"ssh is off":      {func(h *linkedHost, _ *fakeLink, _ *Request) { h.scan = "" }, "SSH doesn't answer"},
		"another machine": {func(h *linkedHost, _ *fakeLink, _ *Request) { h.scan = hostKey + "X" }, "isn't backup-02"},
		"not answering":   {func(_ *linkedHost, l *fakeLink, _ *Request) { l.err = errors.New("backup-02 isn't answering") }, "isn't answering"},
		"odd account":     {func(_ *linkedHost, l *fakeLink, _ *Request) { l.in.Account = "root" }, "account"},
		"no system":       {func(_ *linkedHost, _ *fakeLink, q *Request) { q.Target.System = "" }, "choose the linked system"},
	} {
		m, h, l, q := linkedRig(t)
		c.change(h, l, &q)
		if _, err := m.Plan(context.Background(), q); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A second plan can't bring a dataset of the same name to the same system.
func TestLinkedClashAndRemoval(t *testing.T) {
	m, h, l, q := linkedRig(t)
	ctx := context.Background()
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q); err != nil {
		t.Fatal(err)
	}
	h.here["vault/photos"] = nil
	q2 := q
	q2.Name, q2.Datasets = "second", []string{"vault/photos"}
	if _, err := m.Plan(ctx, q2); err == nil || !strings.Contains(err.Error(), "already sends a dataset called photos") {
		t.Errorf("clash: %v", err)
	}
	// it didn't hear of a change: it's told again
	l.plans, l.in.Plans = nil, "stale"
	m.TellPlans(ctx)
	if len(l.plans) != 1 {
		t.Error("not told again")
	}
	if off, err := m.LinkRemoved("backup-02"); err != nil || !slices.Equal(off, []string{"offsite"}) {
		t.Errorf("%v %v", off, err)
	}
	if b, _ := m.Store.Backups(); b.Replication[0].Enabled {
		t.Error("still on after the link went")
	}
}

func TestLinkedDropsAPartialOverTheLink(t *testing.T) {
	m, h, l, q := linkedRig(t)
	q.Target.Dataset = there
	if err := m.Store.SaveBackups(config.Backups{Replication: []config.ReplicationPlan{q.ReplicationPlan}}); err != nil {
		t.Fatal(err)
	}
	h.there[there+"/photos"] = nil
	h.token = "1-a-b-0123"
	fh := &failResume{h, errors.New("cannot resume")}
	h.clock = time.Now()
	Run(context.Background(), fh, m.Store, l, nil, "offsite", m.Revision("offsite"), h.clock, func(string) {}) //nolint:errcheck
	if !slices.Equal(l.dropped, []string{there + "/photos"}) {
		t.Errorf("dropped %v", l.dropped)
	}
}

type failResume struct {
	*linkedHost
	err error
}

func (f *failResume) Pipe(ctx context.Context, from, to []string, p func(string)) error {
	if slices.Contains(from, "-t") {
		return f.err
	}
	return f.linkedHost.Pipe(ctx, from, to, p)
}

// No space there, or a connection lost again, while resuming: the partial
// copy stays, for the next run.
func TestLinkedKeepsAPartialThatCanGoOn(t *testing.T) {
	for _, e := range []*sys.ExitError{
		{Cmd: "zfs receive on backup-02.lan", Code: 1, Stderr: "cannot receive resume stream: destination x space quota exceeded."},
		{Cmd: "zfs receive on backup-02.lan", Code: 255, Stderr: "client_loop: send disconnect: Broken pipe"},
	} {
		m, h, l, q := linkedRig(t)
		q.Target.Dataset = there
		if err := m.Store.SaveBackups(config.Backups{Replication: []config.ReplicationPlan{q.ReplicationPlan}}); err != nil {
			t.Fatal(err)
		}
		h.there[there+"/photos"], h.token, h.clock = nil, "1-a-b-0123", time.Now()
		if err := Run(context.Background(), &failResume{h, e}, m.Store, l, nil, "offsite", m.Revision("offsite"), h.clock, func(string) {}); err == nil {
			t.Error("no error")
		}
		if len(l.dropped) != 0 {
			t.Errorf("dropped %v after %q", l.dropped, e.Stderr)
		}
	}
}

func TestExplainLinked(t *testing.T) {
	tgt := config.ReplTarget{Kind: "linked", System: "backup-02"}
	recv := "zfs receive on backup-02.lan"
	for _, c := range []struct{ cmd, msg, want string }{
		{recv, "cannot receive new filesystem stream: destination x space quota exceeded.", "reached the limit backup-02 set"},
		{recv, "cannot receive new filesystem stream: stream has unsupported feature, feature flags = 1", "the ZFS on backup-02 is older"},
		{"zfs", "cannot create snapshot: out of space", "cannot create snapshot: out of space"},
		{"ssh", "packrat: this NAS doesn't store copies for that system now", "backup-02: this NAS doesn't store"},
	} {
		if got := explain(tgt, &sys.ExitError{Cmd: c.cmd, Code: 1, Stderr: c.msg}).Error(); !strings.HasPrefix(got, c.want) && !strings.Contains(got, c.want) {
			t.Errorf("%s: %s", c.msg, got)
		}
	}
	for _, e := range []sys.ExitError{{Code: 255}, {Code: -1}, {Code: 255, Stderr: "client_loop: send disconnect: Broken pipe"}} {
		e.Cmd = recv
		if got := explain(tgt, &e).Error(); !strings.HasPrefix(got, "the connection to backup-02 was lost") {
			t.Error(got)
		}
	}
	if got := explain(tgt, &sys.ExitError{Cmd: "ssh", Code: 255, Stderr: "Connection refused"}).Error(); !strings.Contains(got, "on backup-02, SSH has to be on") {
		t.Error(got)
	}
}

// failProps stores the copy, then fails as zfs does for the account there.
type failProps struct {
	*linkedHost
	words string
	drop  bool
}

func (f *failProps) Pipe(ctx context.Context, from, to []string, p func(string)) error {
	if !f.drop {
		if err := f.linkedHost.Pipe(ctx, from, to, p); err != nil {
			return err
		}
	}
	return &sys.ExitError{Cmd: "zfs receive on backup-02.lan", Code: 1, Stderr: f.words}
}

// An encrypted dataset sent with the ones inside it: zfs there stores it
// and then may not set where its key is. That's a run that worked, if the
// copy is there.
func TestLinkedPropertiesNotSet(t *testing.T) {
	const denied = "cannot set property for 'backup/replicas/vault-01/photos': permission denied\n"
	for _, c := range []struct {
		words string
		drop  bool
		want  string
	}{
		{denied, false, ""},
		{denied, true, "didn't arrive"},
		{denied + "cannot receive new filesystem stream: out of space\n", false, "out of space"},
	} {
		m, h, l, q := linkedRig(t)
		q.Target.Dataset = there
		if err := m.Store.SaveBackups(config.Backups{Replication: []config.ReplicationPlan{q.ReplicationPlan}}); err != nil {
			t.Fatal(err)
		}
		h.clock = time.Now()
		err := Run(context.Background(), &failProps{h, c.words, c.drop}, m.Store, l, nil, "offsite", m.Revision("offsite"), h.clock, func(string) {})
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v", c.words, err)
		}
	}
}
