package network

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"packrat/internal/sys"
)

// Recorded in the dev VM: eth0 (DHCP, the VM's address 192.168.122.55),
// eth1 and eth2 (extra ports, DHCP), Docker bridges and veths (left out).
const (
	eth0 = "1dd9a779-d327-56e1-8454-c65e2556c12c"
	eth1 = "3cb4a086-7c1b-3c14-86aa-5fdc4c362b35"
	eth2 = "58f6a583-0b83-31e1-a9b2-8728ec94f582"
	ck   = "/org/freedesktop/NetworkManager/Checkpoint/3"
)

func setup(t *testing.T) (*Manager, *sys.Fake) {
	t.Helper()
	f := &sys.Fake{Dir: "testdata", Exit: map[string]int{}, Files: map[string]string{}, Commands: map[string]string{
		"nmcli -t -f DEVICE,TYPE,STATE,CONNECTION,CON-UUID device": "devices.txt",
		"nmcli -t -f UUID,TYPE connection show":                    "connections.txt",
		"ip -j route show default":                                 "ip-route.json",
		"busctl call org.freedesktop.NetworkManager /org/freedesktop/NetworkManager org.freedesktop.NetworkManager CheckpointCreate aouu 0 60 6": "checkpoint.txt",
		"busctl call org.freedesktop.NetworkManager /org/freedesktop/NetworkManager org.freedesktop.NetworkManager CheckpointDestroy o " + ck:    "",
		"busctl call org.freedesktop.NetworkManager /org/freedesktop/NetworkManager org.freedesktop.NetworkManager CheckpointRollback o " + ck:   "checkpoint-rollback.txt",
	}, OK: []string{"nmcli connection "}}
	for _, u := range []string{eth0, eth1, eth2} {
		f.Commands["nmcli -t -f "+profileFields+" connection show uuid "+u] = "profile-" + u + ".txt"
	}
	for _, d := range []string{"eth0", "eth1", "eth2"} {
		f.Commands["nmcli -t -f "+deviceFields+" device show "+d] = "device-" + d + ".txt"
	}
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	m := &Manager{Host: f, Now: func() time.Time { return now }, Start: func(fn func()) { fn() }}
	return m, f
}

func TestOverview(t *testing.T) {
	m, _ := setup(t)
	ov, err := m.Overview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !ov.Handled || len(ov.Interfaces) != 3 || ov.Gateway != "192.168.122.1" || ov.RollbackSeconds != 60 {
		t.Fatalf("overview = %+v", ov)
	}
	e := ov.Interfaces[0]
	if e.Name != "eth0" || e.Mode != "dhcp" || e.UUID != eth0 || !e.Default || e.Driver != "virtio_net" || e.MTUNow != 1500 ||
		!slices.Equal(e.Addresses, []string{"192.168.122.55/24"}) || e.MAC != "52:54:00:39:B7:58" || !e.Link {
		t.Errorf("eth0 = %+v", e)
	}
	if ov.Interfaces[1].Default {
		t.Error("only one port carries the default route")
	}
}

func TestNoNetworkManager(t *testing.T) {
	m, f := setup(t)
	f.Missing = map[string]bool{"nmcli": true}
	ov, err := m.Overview(context.Background())
	if err != nil || ov.Handled || ov.Why == "" {
		t.Fatalf("overview = %+v %v", ov, err)
	}
	if _, err := m.Plan(context.Background(), Request{Action: "set", Interface: "eth0", Mode: "dhcp"}); !errors.Is(err, ErrInput) {
		t.Errorf("plan without NetworkManager: %v", err)
	}
}

// A static address for the port the person uses: the plan warns that the
// address moves, and every command passes the allowlist.
func TestPlanStatic(t *testing.T) {
	m, _ := setup(t)
	mtu := 9000
	q := Request{Action: "set", Interface: "eth0", Mode: "static", Address: "192.168.122.20/24", Gateway: "192.168.122.1", DNS: []string{"192.168.122.1", "9.9.9.9"}, Search: []string{"home.arpa"}, MTU: &mtu, Via: "192.168.122.55:8484"}
	pl, err := m.Plan(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	want := `nmcli connection modify uuid ` + eth0 + ` ipv4.method manual ipv4.addresses 192.168.122.20/24 ipv4.gateway 192.168.122.1 ipv4.ignore-auto-dns no ipv4.dns "192.168.122.1,9.9.9.9" ipv4.dns-search home.arpa 802-3-ethernet.mtu 9000`
	if len(pl.Commands) != 2 || pl.Commands[0] != want || pl.Commands[1] != "nmcli connection up uuid "+eth0 {
		t.Errorf("commands =\n%s", strings.Join(pl.Commands, "\n"))
	}
	if !pl.Moves || pl.NewAddress != "192.168.122.20" || !strings.Contains(strings.Join(pl.Warnings, " "), "https://192.168.122.20:8484") {
		t.Errorf("moves = %v %q %v", pl.Moves, pl.NewAddress, pl.Warnings)
	}
	if pl.Pkr != "pkr net set eth0 --static 192.168.122.20/24 --gateway 192.168.122.1 --dns 192.168.122.1,9.9.9.9 --search home.arpa --mtu 9000" {
		t.Errorf("pkr = %s", pl.Pkr)
	}
	for _, o := range pl.ops {
		if err := sys.AllowedWrite(o[0], o[1:]); err != nil {
			t.Errorf("allowlist: %v", err)
		}
	}
	for _, bad := range []Request{
		{Action: "set", Interface: "eth0", Mode: "static", Address: "192.168.122.20"},
		{Action: "set", Interface: "eth0", Mode: "static", Address: "192.168.122.0/24"},
		{Action: "set", Interface: "eth0", Mode: "static", Address: "192.168.122.20/24", Gateway: "x"},
		{Action: "set", Interface: "eth0", Mode: "dhcp", DNS: []string{"nope"}},
		{Action: "set", Interface: "eth0", Mode: "dhcp"}, // nothing to change
		{Action: "set", Interface: "eth9", Mode: "dhcp"},
	} {
		if _, err := m.Plan(context.Background(), bad); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

// Apply makes a checkpoint, runs the steps and waits; the token keeps it,
// and only the token.
func TestApplyConfirm(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	q := Request{Action: "set", Interface: "eth1", Mode: "static", Address: "192.168.122.30/24"}
	pl, _ := m.Plan(ctx, q)
	q.Revision = pl.Revision
	res, err := m.Apply(ctx, q)
	if err != nil || !res.OK || res.Pending.Token == "" {
		t.Fatalf("apply = %+v %v", res, err)
	}
	ov, _ := m.Overview(ctx)
	if ov.Pending == nil || ov.Pending.State != "waiting" || ov.Pending.Token != "" || ov.Pending.Left != 60 {
		t.Fatalf("pending = %+v", ov.Pending)
	}
	if !slices.Contains(f.Calls, "nmcli connection up uuid "+eth1) {
		t.Errorf("calls = %v", f.Calls)
	}
	if _, err := m.Apply(ctx, q); !errors.Is(err, ErrInput) {
		t.Error("a second change while one waits must be refused")
	}
	if _, err := m.Confirm(ctx, "wrong"); !errors.Is(err, ErrToken) {
		t.Errorf("wrong token: %v", err)
	}
	p, err := m.Confirm(ctx, res.Pending.Token)
	if err != nil || p.State != "kept" || !slices.Contains(f.Calls, "busctl call org.freedesktop.NetworkManager /org/freedesktop/NetworkManager org.freedesktop.NetworkManager CheckpointDestroy o "+ck) {
		t.Errorf("confirm = %+v %v", p, err)
	}
}

// A browser at the NAS's new address has a session but no token: Keep
// (session only) keeps the change. Without a change waiting, Keep says
// so, and the public Confirm says no more than "doesn't match".
func TestKeepWithASession(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	if _, err := m.Keep(ctx); !errors.Is(err, ErrInput) {
		t.Errorf("nothing waiting: %v", err)
	}
	if _, err := m.Confirm(ctx, "x"); !errors.Is(err, ErrToken) {
		t.Errorf("public confirm, nothing waiting: %v", err)
	}
	q := Request{Action: "set", Interface: "eth1", Mode: "static", Address: "192.168.122.30/24"}
	pl, _ := m.Plan(ctx, q)
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q); err != nil {
		t.Fatal(err)
	}
	p, err := m.Keep(ctx)
	if err != nil || p.State != "kept" || !slices.Contains(f.Calls, "busctl call org.freedesktop.NetworkManager /org/freedesktop/NetworkManager org.freedesktop.NetworkManager CheckpointDestroy o "+ck) {
		t.Errorf("keep = %+v %v", p, err)
	}
}

// Not confirmed in time: rolled back (by NetworkManager); a failing step
// rolls back at once; Undo rolls back on request.
func TestRollbacks(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	now := m.Now()
	m.Now = func() time.Time { return now }
	q := Request{Action: "set", Interface: "eth1", Mode: "static", Address: "192.168.122.30/24"}
	pl, _ := m.Plan(ctx, q)
	q.Revision = pl.Revision
	res, _ := m.Apply(ctx, q)
	now = now.Add(61 * time.Second)
	if p, err := m.Confirm(ctx, res.Pending.Token); err == nil || p.State != "failed" || !strings.Contains(p.Error, "expired") {
		t.Errorf("late confirm = %+v %v", p, err)
	}
	// a step fails
	f.Commands["nmcli connection up uuid "+eth1] = ""
	f.Exit["nmcli connection up uuid "+eth1] = 4
	res, _ = m.Apply(ctx, q)
	ov, _ := m.Overview(ctx)
	if ov.Pending.State != "failed" || !strings.Contains(ov.Pending.Error, "put back") || !slices.Contains(f.Calls, "busctl call org.freedesktop.NetworkManager /org/freedesktop/NetworkManager org.freedesktop.NetworkManager CheckpointRollback o "+ck) {
		t.Errorf("failed step = %+v", ov.Pending)
	}
	// #307: the step and the rollback both fail: no claim the old
	// settings are back, both failures said
	rb := "busctl call org.freedesktop.NetworkManager /org/freedesktop/NetworkManager org.freedesktop.NetworkManager CheckpointRollback o " + ck
	f.Exit[rb] = 1
	m.Apply(ctx, q) //nolint:errcheck
	ov, _ = m.Overview(ctx)
	if e := ov.Pending.Error; ov.Pending.State != "failed" || strings.Contains(e, "put back") || !strings.Contains(e, "failed (") || !strings.Contains(e, "Rolling back failed") {
		t.Errorf("double failure = %q", e)
	}
	delete(f.Exit, rb)
	// undo
	delete(f.Exit, "nmcli connection up uuid "+eth1)
	if _, err := m.Apply(ctx, q); err != nil {
		t.Fatal(err)
	}
	if p, err := m.Undo(ctx); err != nil || p.State != "rolled-back" {
		t.Errorf("undo = %+v %v", p, err)
	}
	// #264: an undo whose rollback fails says so, as an error
	if _, err := m.Apply(ctx, q); err != nil {
		t.Fatal(err)
	}
	f.Exit[rb] = 1
	if p, err := m.Undo(ctx); !errors.Is(err, ErrUndo) || p.State != "failed" || !strings.Contains(p.Error, "Rolling back failed") {
		t.Errorf("failed undo = %+v %v", p, err)
	}
	delete(f.Exit, rb)
	_ = res
}

func TestPlanBond(t *testing.T) {
	m, _ := setup(t)
	q := Request{Action: "bond", Name: "bond0", BondMode: "active-backup", Members: []string{"eth1", "eth2"}, Mode: "dhcp"}
	pl, err := m.Plan(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`nmcli connection add type bond con-name bond0 ifname bond0 bond.options mode=active-backup,miimon=100 ipv4.method auto ipv4.addresses "" ipv4.gateway "" ipv4.ignore-auto-dns no ipv4.dns "" ipv4.dns-search "" connection.autoconnect-ports 1`,
		"nmcli connection add type ethernet con-name bond0-eth1 ifname eth1 controller bond0 port-type bond",
		"nmcli connection add type ethernet con-name bond0-eth2 ifname eth2 controller bond0 port-type bond",
		"nmcli connection modify uuid " + eth1 + " connection.autoconnect no",
		"nmcli connection modify uuid " + eth2 + " connection.autoconnect no",
		"nmcli connection up id bond0",
		"nmcli connection up id bond0-eth1",
		"nmcli connection up id bond0-eth2",
	}
	if !slices.Equal(pl.Commands, want) {
		t.Errorf("commands =\n%s", strings.Join(pl.Commands, "\n"))
	}
	for _, o := range pl.ops {
		if err := sys.AllowedWrite(o[0], o[1:]); err != nil {
			t.Errorf("allowlist: %v", err)
		}
	}
	if pl.Pkr != "pkr net bond bond0 --ports eth1,eth2 --mode active-backup --dhcp" || pl.Moves {
		t.Errorf("pkr = %s moves %v", pl.Pkr, pl.Moves)
	}
	for _, bad := range []Request{
		{Action: "bond", Name: "team0", Members: []string{"eth1", "eth2"}, Mode: "dhcp"},
		{Action: "bond", Name: "bond0", Members: []string{"eth1"}, Mode: "dhcp"},
		{Action: "bond", Name: "bond0", Members: []string{"eth1", "eth1"}, Mode: "dhcp"},
		{Action: "bond", Name: "bond0", BondMode: "round-robin", Members: []string{"eth1", "eth2"}, Mode: "dhcp"},
		{Action: "bond", Name: "eth0", Members: []string{"eth1", "eth2"}, Mode: "dhcp"},
	} {
		if _, err := m.Plan(context.Background(), bad); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	// the person's own port in a bond with DHCP: the address may move
	q.Members, q.Via = []string{"eth0", "eth1"}, "192.168.122.55:8484"
	if pl, _ := m.Plan(context.Background(), q); !pl.Moves {
		t.Error("bonding the port in use should warn")
	}
}

func TestAllowlist(t *testing.T) {
	for _, bad := range [][]string{
		{"nmcli", "connection", "modify", "uuid", eth0, "ipv4.method", "shared"},
		{"nmcli", "connection", "modify", "uuid", eth0, "connection.id", "x"},
		{"nmcli", "connection", "modify", "uuid", eth0, "ipv4.addresses", "1.2.3.4/24,5.6.7.8/24"},
		{"nmcli", "connection", "modify", "uuid", eth0, "802-3-ethernet.mtu", "100"},
		{"nmcli", "connection", "modify", "id", "eth0", "ipv4.method", "auto"},
		{"nmcli", "connection", "delete", "id", "eth0"},
		{"nmcli", "connection", "up", "id", "eth0"},
		{"nmcli", "connection", "add", "type", "bond", "con-name", "bond0", "ifname", "bond1", "bond.options", "mode=active-backup,miimon=100"},
		{"nmcli", "connection", "add", "type", "bond", "con-name", "bond0", "ifname", "bond0", "bond.options", "mode=balance-rr,miimon=100"},
		{"nmcli", "connection", "add", "type", "ethernet", "con-name", "x", "ifname", "eth1", "controller", "bond0", "port-type", "bond"},
		{"busctl", "call", "org.freedesktop.NetworkManager", "/org/freedesktop/NetworkManager", "org.freedesktop.NetworkManager", "Sleep", "b", "true"},
		{"busctl", "call", "org.freedesktop.NetworkManager", "/org/freedesktop/NetworkManager", "org.freedesktop.NetworkManager", "CheckpointCreate", "aouu", "0", "0", "6"},
	} {
		if err := sys.AllowedWrite(bad[0], bad[1:]); err == nil {
			t.Errorf("allowed: %q", bad)
		}
	}
}

const ckProp = "busctl get-property org.freedesktop.NetworkManager /org/freedesktop/NetworkManager org.freedesktop.NetworkManager Checkpoints"

// A change NetworkManager still holds a checkpoint for (Packrat's own from
// before a restart, or Cockpit's) keeps its rollback: a new apply is
// refused, the checkpoint is never made with "destroy all", and two
// applies at once can't both start (#75).
func TestOtherCheckpointAndRace(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	q := Request{Action: "set", Interface: "eth1", Mode: "static", Address: "192.168.122.30/24"}
	pl, _ := m.Plan(ctx, q)
	q.Revision = pl.Revision

	f.Dir = t.TempDir()
	os.WriteFile(f.Dir+"/one.txt", []byte(`ao 1 "/org/freedesktop/NetworkManager/Checkpoint/9"`+"\n"), 0o644)
	f.Commands[ckProp] = "one.txt"
	if _, err := m.Apply(ctx, q); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "another network change") {
		t.Fatalf("apply over a foreign checkpoint: %v", err)
	}
	if ov := m.status(); ov != nil {
		t.Errorf("a refused apply left a pending change: %+v", ov)
	}
	for _, c := range f.Calls {
		if strings.Contains(c, "CheckpointCreate") {
			t.Errorf("made a checkpoint anyway: %s", c)
		}
	}
	if sys.AllowedWrite("busctl", []string{"call", nm, nmPath, nm, "CheckpointCreate", "aouu", "0", "60", "7"}) == nil {
		t.Error("the allowlist still takes flags 7 (destroy all checkpoints)")
	}

	// two at once: the second finds the place taken while the first plans
	m2, _ := setup(t)
	var second error
	m2.Start = func(fn func()) {
		_, second = m2.Apply(ctx, q)
		fn()
	}
	if _, err := m2.Apply(ctx, q); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(second, ErrInput) {
		t.Errorf("second apply while the first is applying: %v", second)
	}
}

// Static settings that can't work are refused in the plan (#77, #78), and
// a bond that drops the default route warns (#79).
func TestStaticChecks(t *testing.T) {
	m, _ := setup(t)
	ctx := context.Background()
	for _, q := range []Request{
		{Action: "set", Interface: "eth1", Mode: "static", Address: "192.168.122.30/24", Gateway: "10.0.0.1"},
		{Action: "set", Interface: "eth1", Mode: "static", Address: "192.168.122.30/24", Gateway: "192.168.122.30"},
		{Action: "set", Interface: "eth1", Mode: "static", Address: "192.168.122.30/24", Gateway: "192.168.122.255"},
		{Action: "set", Interface: "eth1", Mode: "static", Address: "192.168.122.255/24"},
		{Action: "set", Interface: "eth1", Mode: "static", Address: "192.168.122.30/24", DNS: []string{"2606:4700:4700::1111"}},
	} {
		if _, err := m.Plan(ctx, q); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v, want a refusal", q, err)
		}
	}
	for _, q := range []Request{
		{Action: "set", Interface: "eth1", Mode: "static", Address: "192.168.122.30/24", Gateway: "192.168.122.1", DNS: []string{"1.1.1.1"}},
		{Action: "set", Interface: "eth1", Mode: "static", Address: "10.0.0.1/31", Gateway: "10.0.0.0"},
	} {
		if _, err := m.Plan(ctx, q); err != nil {
			t.Errorf("%+v: %v", q, err)
		}
	}
	if sys.AllowedWrite("nmcli", []string{"connection", "modify", "uuid", eth0, "ipv4.dns", "2606:4700:4700::1111"}) == nil {
		t.Error("the allowlist takes an IPv6 server in ipv4.dns")
	}
	warns := func(q Request) bool {
		pl, err := m.Plan(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(pl.Warnings, func(w string) bool { return strings.Contains(w, "default route") })
	}
	if !warns(Request{Action: "bond", Name: "bond0", Members: []string{"eth0", "eth1"}, BondMode: "active-backup", Mode: "static", Address: "192.168.122.40/24"}) {
		t.Error("a static bond over the default-route port without a gateway must warn")
	}
	if warns(Request{Action: "bond", Name: "bond0", Members: []string{"eth0", "eth1"}, BondMode: "active-backup", Mode: "static", Address: "192.168.122.40/24", Gateway: "192.168.122.1"}) {
		t.Error("with a gateway there is nothing to warn about")
	}
}

// slowNM holds the first CheckpointDestroy until released; later ones
// fail, as NetworkManager does once the checkpoint is gone.
type slowNM struct {
	*sys.Fake
	started, release chan struct{}
	n                int32
}

func (s *slowNM) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if name == "busctl" && slices.Contains(args, "CheckpointDestroy") {
		if atomic.AddInt32(&s.n, 1) == 1 {
			close(s.started)
			<-s.release
			return nil, nil
		}
		return nil, &sys.ExitError{Cmd: name, Code: 1, Stderr: "no such checkpoint"}
	}
	return s.Fake.Run(ctx, name, args...)
}

// #112: two confirmations at once both report the change kept.
// Not confirmed in time: the old settings are back only once they are seen
// to be, and NetworkManager let go of the checkpoint (#469).
func TestExpiredIsChecked(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	now := m.Now()
	m.Now = func() time.Time { return now }
	const held = "busctl get-property org.freedesktop.NetworkManager /org/freedesktop/NetworkManager org.freedesktop.NetworkManager Checkpoints"
	show := "nmcli -t -f " + profileFields + " connection show uuid " + eth1
	old := f.Commands[show]
	q := Request{Action: "set", Interface: "eth1", Mode: "static", Address: "192.168.122.30/24"}
	pl, _ := m.Plan(ctx, q)
	q.Revision = pl.Revision
	res, err := m.Apply(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	see := func(what, state string) {
		t.Helper()
		ov, err := m.Overview(ctx)
		if err != nil || ov.Pending == nil || ov.Pending.State != state || (ov.Pending.Error != "") != (state == "failed") || ov.Pending.Left != 0 {
			t.Errorf("%s: %+v %v, want %s", what, ov.Pending, err, state)
		}
	}
	f.Commands[show] = "profile-" + eth1 + "-static.txt" // the change is in place
	f.Commands[held] = "checkpoints-held.txt"
	now = now.Add(61 * time.Second)
	see("just expired", "waiting")
	if _, err := m.Confirm(ctx, res.Pending.Token); !errors.Is(err, ErrInput) || strings.Contains(err.Error(), "are back") {
		t.Errorf("late confirm: %v", err)
	}
	now = now.Add(settleFor)
	see("never put back", "failed")
	f.Commands[show] = old
	see("settings back, checkpoint still held", "failed")
	f.Commands[held] = "checkpoints-none.txt"
	f.Commands[show] = "profile-" + eth1 + "-static.txt"
	see("checkpoint gone, settings not back", "failed")
	f.Commands[show] = old
	see("put back", "rolled-back")
	f.Exit[held] = 1 // and it isn't asked again
	see("afterwards", "rolled-back")
}

func TestOverlappingConfirmations(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	q := Request{Action: "set", Interface: "eth1", Mode: "static", Address: "192.168.122.30/24"}
	pl, _ := m.Plan(ctx, q)
	q.Revision = pl.Revision
	res, err := m.Apply(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	nm := &slowNM{Fake: f, started: make(chan struct{}), release: make(chan struct{})}
	m.Host = nm
	type out struct {
		p   *Pending
		err error
	}
	first, second := make(chan out, 1), make(chan out, 1)
	go func() { p, err := m.Confirm(ctx, res.Pending.Token); first <- out{p, err} }()
	<-nm.started
	go func() { p, err := m.Confirm(ctx, res.Pending.Token); second <- out{p, err} }()
	time.Sleep(50 * time.Millisecond) // the second one is waiting now
	close(nm.release)
	a, b := <-first, <-second
	if a.err != nil || a.p.State != "kept" || b.err != nil || b.p.State != "kept" {
		t.Errorf("first = %+v %v, second = %+v %v", a.p, a.err, b.p, b.err)
	}
	if ov, _ := m.Overview(ctx); ov.Pending == nil || ov.Pending.State != "kept" {
		t.Errorf("final state = %+v", ov.Pending)
	}
}

// A port with no NetworkManager profile (Debian's spare ports after the
// move): set makes its profile, with a fixed UUID so it comes up by it,
// and the checkpoint drops it again if the change isn't kept. It needs
// --dhcp or --static: there's nothing to start from.
func TestSetMakesAProfile(t *testing.T) {
	m, f := setup(t)
	f.Commands["nmcli -t -f DEVICE,TYPE,STATE,CONNECTION,CON-UUID device"] = "devices-noprofile.txt"
	ov, err := m.Overview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range ov.Interfaces {
		if it.Name == "eth2" && (it.UUID != "" || it.Why != "") {
			t.Errorf("eth2 = %+v", it)
		}
	}
	pl, err := m.Plan(context.Background(), Request{Action: "set", Interface: "eth2", Mode: "static", Address: "10.9.9.9/24"})
	if err != nil {
		t.Fatal(err)
	}
	u := MoveUUID("eth2")
	want := "nmcli connection add type ethernet con-name eth2 ifname eth2 connection.autoconnect yes connection.uuid " + u + " ipv4.method manual ipv4.addresses 10.9.9.9/24"
	if len(pl.Commands) != 2 || !strings.HasPrefix(pl.Commands[0], want) || pl.Commands[1] != "nmcli connection up uuid "+u {
		t.Errorf("commands =\n%s", strings.Join(pl.Commands, "\n"))
	}
	for _, o := range pl.ops {
		if err := sys.AllowedWrite(o[0], o[1:]); err != nil {
			t.Errorf("allowlist: %v", err)
		}
	}
	if _, err := m.Plan(context.Background(), Request{Action: "set", Interface: "eth2", DNS: []string{"9.9.9.9"}}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "no settings yet") {
		t.Errorf("no mode: %v", err)
	}
}

// A VLAN (Phase 10): on a port, named port.ID, with its own address; the
// parent keeps its settings; refused on a bond's port, with a bad ID, or
// twice.
func TestPlanVLAN(t *testing.T) {
	m, _ := setup(t)
	ctx := context.Background()
	q := Request{Action: "vlan", Interface: "eth0", VLANID: 20, Mode: "dhcp"}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`nmcli connection add type vlan con-name eth0.20 ifname eth0.20 dev eth0 id 20 ipv4.method auto ipv4.addresses "" ipv4.gateway "" ipv4.ignore-auto-dns no ipv4.dns "" ipv4.dns-search ""`,
		"nmcli connection up id eth0.20",
	}
	if !slices.Equal(pl.Commands, want) {
		t.Errorf("commands =\n%s", strings.Join(pl.Commands, "\n"))
	}
	for _, o := range pl.ops {
		if err := sys.AllowedWrite(o[0], o[1:]); err != nil {
			t.Errorf("allowlist: %v", err)
		}
	}
	if pl.Interface != "eth0.20" || pl.Pkr != "pkr net vlan eth0 --id 20 --dhcp" || pl.Moves {
		t.Errorf("plan = %+v", pl)
	}
	for _, bad := range []Request{
		{Action: "vlan", Interface: "eth0", VLANID: 0, Mode: "dhcp"},
		{Action: "vlan", Interface: "eth0", VLANID: 4095, Mode: "dhcp"},
		{Action: "vlan", Interface: "eth9", VLANID: 20, Mode: "dhcp"},
	} {
		if _, err := m.Plan(ctx, bad); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if sys.AllowedWrite("nmcli", []string{"connection", "add", "type", "vlan", "con-name", "eth0.20", "ifname", "eth0.20", "dev", "eth1", "id", "20"}) == nil {
		t.Error("a VLAN whose name doesn't match its port was allowed")
	}
	if v := vlanOf("bond0.120"); v == nil || v.Parent != "bond0" || v.ID != 120 {
		t.Errorf("vlanOf = %+v", v)
	}
}

func TestBondApplyStopsBeforeCheckpointExpires(t *testing.T) {
	m, f := setup(t)
	q := Request{Action: "bond", Name: "bond0", BondMode: "active-backup", Members: []string{"eth1", "eth2"}, Mode: "dhcp"}
	pl, err := m.Plan(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	now := m.Now()
	start := now
	m.Now = func() time.Time { return now }
	f.OnRun = func(s string) {
		if strings.HasPrefix(s, "nmcli connection ") {
			if now.Sub(start) >= time.Minute {
				t.Fatal("command after expiry", s)
			}
			now = now.Add(15 * time.Second)
		}
	}
	if _, err = m.Apply(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	if p := m.status(); p.State != "failed" || !strings.Contains(p.Error, "out of time") {
		t.Fatalf("%+v", p)
	}
}

func TestRollbackDeviceFailure(t *testing.T) {
	for _, out := range []string{"", "a{su} 0", "a{su} 1", "a{su} 2 /device/a 0 /device/b 2"} {
		if rollbackOK([]byte(out)) {
			t.Fatal(out)
		}
	}
}
