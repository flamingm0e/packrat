package copies

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/sys"
)

// nas is a small ZFS and its files. Every command goes through the
// allowlist, as on a real host.
type nas struct {
	ds       map[string][]string // dataset → its snapshots, oldest first ("name created")
	quota    map[string]string
	enc      string // the one encrypted dataset
	accounts map[string]bool
	files    map[string]string
	ran      []string
	fail     string
}

func (n *nas) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	c := strings.Join(append([]string{name}, args...), " ")
	read := sys.Allowed(name, args) == nil
	if !read && sys.AllowedWrite(name, args) != nil {
		return nil, fmt.Errorf("not allowed: %s", c)
	}
	if !read {
		n.ran = append(n.ran, c)
	}
	if n.fail != "" && strings.HasPrefix(c, n.fail) {
		return nil, errors.New("exit status 1")
	}
	last := args[len(args)-1]
	gone := &sys.ExitError{Cmd: name, Code: 1, Stderr: "cannot open '" + last + "': dataset does not exist"}
	switch name {
	case "getent":
		if !n.accounts[last] {
			return nil, &sys.ExitError{Cmd: name, Code: 2}
		}
	case "useradd":
		n.accounts[last] = true
	case "userdel":
		delete(n.accounts, last)
	case "systemctl":
		return []byte("active\n"), nil
	case "zfs":
		var b strings.Builder
		switch args[0] {
		case "list":
			if slices.Contains(args, "name,available") {
				return []byte("backup\t1000000\n"), nil
			}
			if _, ok := n.ds[last]; !ok {
				return nil, gone
			}
			for _, d := range slices.Sorted(maps.Keys(n.ds)) {
				snaps, enc := n.ds[d], "off"
				if d == n.enc {
					enc = "aes-256-gcm"
				}
				if d != last && !(slices.Contains(args, "-r") && strings.HasPrefix(d, last+"/")) {
					continue
				}
				if slices.Contains(args, "filesystem,volume,snapshot") {
					fmt.Fprintf(&b, "%s\t1\t4096\t%s\n", d, enc)
					for _, s := range snaps {
						f := strings.Fields(s)
						fmt.Fprintf(&b, "%s@%s\t%s\t2048\t%s\n", d, f[0], f[1], enc)
					}
					continue
				}
				if !slices.Contains(args, "snapshot") {
					fmt.Fprintf(&b, "%s\t4096\t%s\n", d, enc)
					continue
				}
				for _, s := range snaps {
					f := strings.Fields(s)
					fmt.Fprintf(&b, "%s@%s\t%s\t10\n", d, f[0], f[1])
				}
			}
			return []byte(b.String()), nil
		case "get":
			return []byte("4096\n"), nil
		case "create":
			n.ds[last] = nil
		case "destroy":
			d, snaps, one := strings.Cut(last, "@")
			if one {
				n.ds[d] = slices.DeleteFunc(n.ds[d], func(s string) bool { return slices.Contains(strings.Split(snaps, ","), strings.Fields(s)[0]) })
				break
			}
			for x := range n.ds {
				if x == d || strings.HasPrefix(x, d+"/") {
					delete(n.ds, x)
				}
			}
		}
	}
	return nil, nil
}
func (n *nas) ReadFile(p string) ([]byte, error) {
	if s, ok := n.files[p]; ok {
		return []byte(s), nil
	}
	return nil, os.ErrNotExist
}
func (n *nas) WriteFile(p string, b []byte) error {
	if err := sys.AllowedFile(p); err != nil {
		return err
	}
	n.files[p] = string(b)
	return nil
}
func (n *nas) ReadHead(string, int) ([]byte, error) { return nil, os.ErrNotExist }
func (n *nas) ReadTail(string, int) ([]byte, error) { return nil, os.ErrNotExist }
func (n *nas) ModTime(string) (time.Time, error)    { return time.Time{}, os.ErrNotExist }
func (n *nas) Glob(string) ([]string, error)        { return nil, nil }

type kv map[string]string

func (k kv) Value(n string) (string, error) { return k[n], nil }
func (k kv) SetValue(n, v string) error     { k[n] = v; return nil }

const (
	pub     = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f"
	acc     = "packrat-copies-1"
	senderD = "backup/replicas/vault-01"
)

type rig struct {
	*Manager
	n      *nas
	clock  time.Time
	manage bool
}

func setup(t *testing.T) *rig {
	t.Helper()
	r := &rig{n: &nas{ds: map[string][]string{"backup": nil}, accounts: map[string]bool{}, files: map[string]string{}}, clock: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC), manage: true}
	st := &config.Store{Dir: t.TempDir()}
	r.Manager = &Manager{Host: r.n, Store: st, KV: kv{}, Managing: func() bool { return r.manage }, Self: func() string { return "backup-02" }, GateDir: filepath.Join(t.TempDir(), "copies"), Now: func() time.Time { return r.clock }}
	r.link(t, "token1")
	return r
}

func (r *rig) link(t *testing.T, hash string) {
	t.Helper()
	if err := r.Store.UpdateSystems(func(c *config.Systems) error {
		c.Peers = nil
		if hash != "" {
			c.Peers = []config.SystemPeer{{Name: "vault-01", TokenHash: hash, Access: "watch", Cap: "watch"}}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.Sync(); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) do(t *testing.T, q Request) *Result {
	t.Helper()
	pl, err := r.Plan(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	res, err := r.Apply(context.Background(), q)
	if err != nil || !res.OK {
		t.Fatalf("%v %+v", err, res)
	}
	return res
}

func (r *rig) allow(t *testing.T) *Result {
	return r.do(t, Request{Action: "allow", Name: "vault-01", Pool: "backup", Limit: "12T"})
}

func (r *rig) gate() string {
	b, _ := os.ReadFile(filepath.Join(r.GateDir, acc))
	return strings.TrimSpace(string(b))
}

func TestAllowAndEnd(t *testing.T) {
	r := setup(t)
	ctx := context.Background()
	if in, err := r.Info(ctx, "vault-01"); err != nil || in.Allowed || !strings.Contains(in.Reason, "Allow it on backup-02") {
		t.Fatalf("off to start with: %+v %v", in, err)
	}
	if err := r.SetKey("vault-01", pub); err == nil {
		t.Fatal("a key before it's allowed")
	}
	r.allow(t)
	want := []string{
		"useradd --system --no-create-home --home-dir / --shell /bin/sh " + acc,
		"zfs create -o canmount=off -o mountpoint=none backup/replicas",
		"zfs create -o canmount=off -o mountpoint=none -o quota=12T " + senderD,
		"zfs allow -u " + acc + " " + strings.Join(sys.CopiesRights, ",") + " " + senderD,
	}
	if len(r.n.ran) < 4 || !slices.Equal(r.n.ran[:4], want) {
		t.Fatalf("ran %q", r.n.ran)
	}
	if r.gate() != senderD {
		t.Fatalf("gate %q", r.gate())
	}
	if err := r.SetKey("vault-01", pub+" x@y"); err != nil {
		t.Fatal(err)
	}
	key := sys.CopiesKeysDir + acc
	if !strings.Contains(r.n.files[key], "\nrestrict "+pub+"\n") {
		t.Fatalf("key file %q", r.n.files[key])
	}
	if err := r.SetKey("vault-01", "command=\"sh\" "+pub); err == nil {
		t.Error("a key with options")
	}
	if in, _ := r.Info(ctx, "vault-01"); !in.Allowed || in.Dataset != senderD || in.Account != acc || in.Key != pub {
		t.Errorf("info %+v", in)
	}
	closed := func(what string) {
		t.Helper()
		if r.gate() != "" {
			t.Errorf("%s: the gate is open", what)
		}
		if in, _ := r.Info(ctx, "vault-01"); in.Allowed {
			t.Errorf("%s: still allowed", what)
		}
	}
	// read-only mode closes it, and changes no file
	r.manage = false
	r.Sync() //nolint:errcheck
	closed("read-only")
	r.manage = true
	r.Sync() //nolint:errcheck
	if r.gate() == "" {
		t.Error("managing again: closed")
	}
	// revoked: the key goes, the copies stay
	r.link(t, "")
	closed("revoked")
	if strings.Contains(r.n.files[key], "ssh-") {
		t.Error("the key is still there")
	}
	if _, ok := r.n.ds[senderD]; !ok {
		t.Error("the copies went")
	}
	// another system under the same name isn't let in
	r.link(t, "token2")
	closed("linked again")
	if err := r.SetPlans("vault-01", nil); err == nil {
		t.Error("linked again: plans taken")
	}
	r.allow(t) // nothing was stored yet: nothing to hand over
	if in, _ := r.Info(ctx, "vault-01"); !in.Allowed || in.Key != "" {
		t.Errorf("allowed again, with the old key: %+v", in)
	}
	r.do(t, Request{Action: "stop", Name: "vault-01"})
	closed("stopped")
	// remove asks for the name
	pl, _ := r.Plan(ctx, Request{Action: "remove", Name: "vault-01"})
	if _, err := r.Apply(ctx, Request{Action: "remove", Name: "vault-01", Revision: pl.Revision}); err == nil {
		t.Fatal("removed without the name")
	}
	r.do(t, Request{Action: "remove", Name: "vault-01", Confirm: "vault-01"})
	if _, ok := r.n.ds[senderD]; ok || r.n.accounts[acc] {
		t.Error("something stayed")
	}
	if c, _ := r.Store.Copies(); len(c.Senders) != 0 {
		t.Errorf("still in copies.toml: %+v", c)
	}
}

func TestAllowRefuses(t *testing.T) {
	r := setup(t)
	for _, q := range []Request{
		{Action: "allow", Name: "stranger", Pool: "backup"},
		{Action: "allow", Name: "vault-01"},
		{Action: "allow", Name: "vault-01", Pool: "other"},
		{Action: "allow", Name: "vault-01", Pool: "backup", Limit: "lots"},
		{Action: "allow", Name: "vault-01", Pool: "backup", Limit: "5M"},
		{Action: "allow", Name: "vault-01", Pool: "backup", AlwaysKeep: &config.Keep{}},
		{Action: "remove", Name: "vault-01"},
	} {
		if _, err := r.Plan(context.Background(), q); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", q, err)
		}
	}
}

func snapOf(at time.Time) string {
	return fmt.Sprintf("packrat-repl-photos-%s %d", at.Format("20060102-150405"), at.Unix())
}

func plan(keep config.Keep) []config.CopyPlan {
	return []config.CopyPlan{{Name: "photos", Datasets: []string{"tank/photos"}, Every: "daily", Time: "02:00", Enabled: true, Keep: keep}}
}

// Old copies go by the sender's rules, but never below what's always kept,
// even when the sender asks for less and invents dates.
func TestPrune(t *testing.T) {
	r := setup(t)
	r.allow(t)
	ctx := context.Background()
	ds := senderD + "/photos"
	if err := r.SetPlans("vault-01", plan(config.Keep{Frequent: 1})); err != nil {
		t.Fatal(err)
	}
	r.n.ds[ds] = []string{"manual 1"} // not Packrat's: never touched
	for range 20 {
		r.clock = r.clock.Add(24 * time.Hour)
		r.n.ds[ds] = append(r.n.ds[ds], snapOf(r.clock))
		if p, err := r.Ran(ctx, "vault-01", "photos"); err != nil || p.Problem != "" {
			t.Fatal(p, err)
		}
	}
	if n := len(r.n.ds[ds]); n != 8 {
		t.Fatalf("%d snapshots, want the 7 always kept and the manual one: %v", n, r.n.ds[ds])
	}
	good := slices.Clone(r.n.ds[ds])
	// 50 snapshots at once, dated years ahead
	for i := range 50 {
		r.clock = r.clock.Add(time.Second)
		r.n.ds[ds] = append(r.n.ds[ds], snapOf(r.clock.AddDate(3, 0, i)))
	}
	if _, err := r.Ran(ctx, "vault-01", "photos"); err != nil {
		t.Fatal(err)
	}
	left := 0
	for _, s := range good {
		if slices.Contains(r.n.ds[ds], s) {
			left++
		}
	}
	if left < 7 { // of the 7, only today's may give way
		t.Errorf("invented dates pushed good copies out: %v", r.n.ds[ds])
	}
	// one dataset's name in another plan, or outside: refused
	if err := r.DropPartial(ctx, "vault-01", "backup/replicas/other/photos"); err == nil {
		t.Error("dropped another sender's")
	}
	if err := r.DropPartial(ctx, "vault-01", ds); err != nil {
		t.Error(err)
	}
}

func TestOverdue(t *testing.T) {
	r := setup(t)
	r.allow(t)
	ctx := context.Background()
	if err := r.SetPlans("vault-01", plan(config.Keep{Daily: 14})); err != nil {
		t.Fatal(err)
	}
	overdue := func() bool { return len(r.Conditions(ctx)) > 0 }
	r.clock = r.clock.Add(47 * time.Hour)
	if overdue() {
		t.Error("overdue before anything was due for two days")
	}
	r.n.ds[senderD+"/photos"] = []string{snapOf(r.clock)}
	r.Conditions(ctx)
	r.clock = r.clock.Add(3 * 24 * time.Hour)
	c := r.Conditions(ctx)
	if len(c) != 1 || c[0].Key != "copies_overdue:vault-01/photos" || !strings.Contains(c[0].Detail, "for 3 days; it's due every day") {
		t.Fatalf("%+v", c)
	}
	v, _ := r.Read(ctx)
	if s := v.Senders[0]; s.State != "overdue" || len(s.Datasets) != 1 || s.Datasets[0].Source != "tank/photos" || s.Datasets[0].Copies != 1 {
		t.Errorf("%+v", s)
	}
	// turned off there, or not allowed here: nothing is due
	off := plan(config.Keep{Daily: 14})
	off[0].Enabled = false
	r.SetPlans("vault-01", off) //nolint:errcheck
	if overdue() {
		t.Error("a paused plan is overdue")
	}
	r.SetPlans("vault-01", plan(config.Keep{Daily: 14})) //nolint:errcheck
	if overdue() {
		t.Error("overdue right after it was turned on again")
	}
	r.clock = r.clock.Add(3 * 24 * time.Hour)
	if !overdue() {
		t.Error("not overdue after 3 more days")
	}
	r.do(t, Request{Action: "stop", Name: "vault-01"})
	if overdue() {
		t.Error("overdue though it may not send")
	}
}

func TestServed(t *testing.T) {
	r := setup(t)
	r.allow(t)
	ask := "zfs " + strings.Join(sys.ReplReceiveArgs(senderD+"/photos"), " ")
	if a, err := served(r.GateDir, acc, ask); err != nil || a[0] != "receive" {
		t.Errorf("%v %v", a, err)
	}
	for _, c := range [][2]string{{acc, ""}, {acc, "sh -c id"}, {acc, "zfs destroy -r " + senderD}, {acc, ask + "; id"}, {"packrat-copies-2", ask}, {"../../etc/passwd", ask}, {"alex", ask}} {
		if _, err := served(r.GateDir, c[0], c[1]); err == nil {
			t.Errorf("served %q", c)
		}
	}
	r.link(t, "")
	if _, err := served(r.GateDir, acc, ask); err == nil {
		t.Error("served after the link was revoked")
	}
}
