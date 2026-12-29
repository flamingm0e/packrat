package computers

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

type ds struct {
	mountpoint         string
	used, avail, quota int64
	unmounted          bool
}

// nas is a small NAS. Every command and file goes through the allowlist,
// as on a real host.
type nas struct {
	ds     map[string]*ds
	files  map[string]string
	times  map[string]time.Time
	ran    []string
	user   bool
	active bool
	dead   bool // the server doesn't stay up
	listen string
	conns  string
	rich   map[string]bool
	fail   string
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
	switch name {
	case "getent":
		if !n.user {
			return nil, &sys.ExitError{Cmd: name, Code: 2}
		}
	case "useradd":
		n.user = true
	case "ss":
		if args[0] == "-Hltnp" {
			return []byte(n.listen), nil
		}
		return []byte(n.conns), nil
	case "ip":
		return []byte(`[{"ifname":"eth0","addr_info":[{"family":"inet","local":"192.168.1.10","prefixlen":24,"scope":"global"}]},{"ifname":"tailscale0","addr_info":[]}]`), nil
	case "systemctl":
		switch {
		case args[0] == "is-active" && last == "firewalld":
			return []byte("active\n"), nil
		case args[0] == "is-active":
			return []byte(map[bool]string{true: "active\n", false: "inactive\n"}[n.active]), nil
		case args[0] == "restart":
			n.active = !n.dead
		case args[0] == "disable":
			n.active = false
		}
	case "journalctl":
		return []byte("Failed to listen\n"), nil
	case "firewall-cmd":
		switch {
		case last == "--state":
			return []byte("running\n"), nil
		case last == "--get-default-zone":
			return []byte("public\n"), nil
		case last == "--list-rich-rules":
			return []byte(strings.Join(slices.Sorted(maps.Keys(n.rich)), "\n")), nil
		case strings.HasPrefix(last, "--add-rich-rule="):
			n.rich[strings.TrimPrefix(last, "--add-rich-rule=")] = true
		case strings.HasPrefix(last, "--remove-rich-rule="):
			if args[0] != "--permanent" {
				break
			}
			delete(n.rich, strings.TrimPrefix(last, "--remove-rich-rule="))
		}
	case "zfs":
		switch args[0] {
		case "list":
			if slices.Contains(args, "name,available") {
				return []byte("tank\t6000000000000\n"), nil
			}
			if n.ds[last] == nil {
				return nil, &sys.ExitError{Cmd: name, Code: 1, Stderr: "cannot open '" + last + "': dataset does not exist"}
			}
			var b strings.Builder
			if args[len(args)-2] == "name" {
				for _, k := range slices.Sorted(maps.Keys(n.ds)) {
					if k == last || strings.HasPrefix(k, last+"/") {
						b.WriteString(k + "\n")
					}
				}
				return []byte(b.String()), nil
			}
			for _, k := range slices.Sorted(maps.Keys(n.ds)) {
				if d := n.ds[k]; k == last || strings.HasPrefix(k, last+"/") {
					fmt.Fprintf(&b, "%s\t%s\t%s\t%d\t%d\t%d\n", k, d.mountpoint, map[bool]string{true: "no", false: "yes"}[d.unmounted], d.used, d.avail, d.quota)
				}
			}
			return []byte(b.String()), nil
		case "create":
			d := &ds{avail: 6e12, mountpoint: sys.ComputersDir}
			if strings.Count(last, "/") == 2 {
				d.mountpoint += last[strings.LastIndex(last, "/"):]
			}
			n.ds[last] = d
		case "destroy":
			delete(n.ds, last)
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
func (n *nas) ReadHead(p string, _ int) ([]byte, error) { return n.ReadFile(p) }
func (n *nas) ReadTail(p string, _ int) ([]byte, error) { return n.ReadFile(p) }
func (n *nas) WriteFile(p string, b []byte) error {
	if err := sys.AllowedFile(p); err != nil {
		return err
	}
	n.files[p] = string(b)
	return nil
}
func (n *nas) ModTime(p string) (time.Time, error) {
	if t, ok := n.times[p]; ok {
		return t, nil
	}
	if p == "/usr/bin/firewall-cmd" {
		return time.Time{}, nil
	}
	return time.Time{}, os.ErrNotExist
}
func (n *nas) Glob(p string) ([]string, error) {
	var out []string
	for f := range n.times {
		if strings.HasPrefix(f, strings.TrimSuffix(p, "*")) {
			out = append(out, f)
		}
	}
	return out, nil
}

type kv map[string]string

func (k kv) Value(s string) (string, error) { return k[s], nil }
func (k kv) SetValue(s, v string) error     { k[s] = v; return nil }

var t0 = time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

func newNAS(t *testing.T) (*nas, *Manager) {
	t.Helper()
	n := &nas{ds: map[string]*ds{}, files: map[string]string{}, times: map[string]time.Time{}, rich: map[string]bool{}}
	m := &Manager{Host: n, Store: &config.Store{Dir: t.TempDir()}, Platform: platform.Info{Family: platform.FamilyEL}, KV: kv{}, Managing: func() bool { return true },
		Self: func() string { return "vault-01" }, Now: func() time.Time { return t0 }, Settle: time.Nanosecond,
		Names: func() []string {
			return []string{"vault-01", "vault-01.local", "localhost", "127.0.0.1", "172.17.0.1", "192.168.1.10"}
		}}
	return n, m
}

func do(t *testing.T, m *Manager, q Request) *Result {
	t.Helper()
	pl, err := m.Plan(context.Background(), q)
	if err != nil {
		t.Fatalf("%s: %v", q.Action, err)
	}
	q.Revision = pl.Revision
	res, err := m.Apply(context.Background(), q)
	if err != nil {
		t.Fatalf("%s: %v", q.Action, err)
	}
	if !res.OK {
		t.Fatalf("%s: %s", q.Action, res.Error)
	}
	return res
}

func refused(t *testing.T, m *Manager, q Request, want string) {
	t.Helper()
	if _, err := m.Plan(context.Background(), q); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), want) {
		t.Errorf("%+v: %v, want %q", q, err, want)
	}
}

func TestServerAndComputers(t *testing.T) {
	n, m := newNAS(t)
	refused(t, m, Request{Action: "add", Name: "robin-laptop", Space: "500G"}, "off")
	refused(t, m, Request{Action: "on"}, "choose the pool")
	refused(t, m, Request{Action: "on", Pool: "vault"}, "no ZFS pool vault")
	refused(t, m, Request{Action: "on", Pool: "tank", Dataset: "a/b"}, "dataset's name")
	refused(t, m, Request{Action: "on", Pool: "tank", Port: 443}, "1024")
	refused(t, m, Request{Action: "on", Pool: "tank", Host: "localhost"}, "reach this NAS")
	refused(t, m, Request{Action: "on", Pool: "tank", Cert: "nas.example.com"}, "reverse proxy has no certificate")
	n.listen = "LISTEN 0 4096 *:8210 *:* users:((\"other\",pid=1,fd=3))\n"
	refused(t, m, Request{Action: "on", Pool: "tank"}, "by other")
	n.listen = ""

	res := do(t, m, Request{Action: "on", Pool: "tank"})
	if res.Plan.Address != "https://192.168.1.10:8210/" || res.Plan.Pkr != "pkr computers on --pool tank --dataset computers --port 8210" {
		t.Errorf("address %s, pkr %s", res.Plan.Address, res.Plan.Pkr)
	}
	for _, r := range []string{`rule family="ipv4" source address="192.168.1.0/24" port port="8210" protocol="tcp" accept`, `rule family="ipv4" source address="100.64.0.0/10" port port="8210" protocol="tcp" accept`} {
		if !n.rich[r] {
			t.Errorf("no %s in %v", r, n.rich)
		}
	}
	unit := n.files[sys.ComputersUnitFile]
	for _, w := range []string{"--append-only", "--private-repos", "--cache-objects=false", "User=packrat-computers", "ConditionPathIsMountPoint=" + sys.ComputersDir} {
		if !strings.Contains(unit, w) {
			t.Errorf("the unit lacks %s", w)
		}
	}
	// saving the same again starts nothing, and keeps the certificate
	crt := n.files[sys.ComputersCert]
	if pl, err := m.Plan(context.Background(), Request{Action: "on"}); err != nil || pl.starts || len(pl.fw.Steps) > 0 {
		t.Errorf("the same again: %v %v", pl.Commands, err)
	}

	for _, bad := range []string{"", "Robin", "../x", "a/b", "-x", strings.Repeat("a", 33)} {
		refused(t, m, Request{Action: "add", Name: bad, Space: "500G"}, "name")
	}
	refused(t, m, Request{Action: "add", Name: "robin-laptop"}, "how much space")
	refused(t, m, Request{Action: "add", Name: "robin-laptop", Space: "none"}, "isn't a size")
	res = do(t, m, Request{Action: "add", Name: "robin-laptop", Space: "500g"})
	l := res.Login
	if l == nil || l.Address != "https://192.168.1.10:8210/robin-laptop/" || len(l.Password) != 32 || l.Certificate != "vault-01.crt" {
		t.Fatalf("login %+v", l)
	}
	pw := n.files[sys.ComputersPasswords]
	if !strings.Contains(pw, "robin-laptop:"+hash(l.Password)+"\n") {
		t.Errorf("password file %q", pw)
	}
	// the password itself is nowhere but in the answer
	b, _ := os.ReadFile(m.Store.Dir + "/computers.toml")
	for _, s := range append([]string{string(b), strings.Join(res.Log, "\n"), strings.Join(res.Plan.Commands, "\n")}, slices.Collect(maps.Values(n.files))...) {
		if strings.Contains(s, l.Password) {
			t.Error("the password was written down")
		}
	}
	if n.ds["tank/computers/robin-laptop"] == nil || !slices.Contains(n.ran, "zfs create -o quota=500G tank/computers/robin-laptop") {
		t.Error("no dataset with a limit")
	}
	refused(t, m, Request{Action: "add", Name: "robin-laptop", Space: "1T"}, "here already")

	// a new login ends the old one
	res = do(t, m, Request{Action: "login", Name: "robin-laptop"})
	if res.Login.Password == l.Password || strings.Contains(n.files[sys.ComputersPasswords], hash(l.Password)) {
		t.Error("the old login still works")
	}
	// more space; never less than it takes
	n.ds["tank/computers/robin-laptop"].used, n.ds["tank/computers/robin-laptop"].quota = 200<<30, 500<<30
	refused(t, m, Request{Action: "set", Name: "robin-laptop", Space: "100G"}, "take 200 GiB already")
	do(t, m, Request{Action: "set", Name: "robin-laptop", Space: "1T"})
	if !slices.Contains(n.ran, "zfs set quota=1T tank/computers/robin-laptop") {
		t.Error("the limit wasn't changed")
	}
	refused(t, m, Request{Action: "on", Pool: "tank", Dataset: "other"}, "already")

	// another address: a new certificate, with a warning
	pl, err := m.Plan(context.Background(), Request{Action: "on", Host: "vault-01.lan"})
	if err != nil || len(pl.Warnings) != 1 || !strings.Contains(pl.Warnings[0], "needs the new vault-01.crt") || !strings.HasSuffix(pl.Pkr, "--host vault-01.lan") {
		t.Errorf("%v %v", pl, err)
	}
	do(t, m, Request{Action: "on", Host: "vault-01.lan"})
	if n.files[sys.ComputersCert] == crt || m.ownCert().VerifyHostname("vault-01.lan") != nil {
		t.Error("the certificate isn't for the new name")
	}

	// off keeps everything, on brings it back
	do(t, m, Request{Action: "off"})
	if n.active || len(n.rich) != 0 || n.ds["tank/computers/robin-laptop"] == nil {
		t.Errorf("off: active %v, firewall %v", n.active, n.rich)
	}
	do(t, m, Request{Action: "on"})
	if c, _ := m.Store.Computers(); !n.active || len(c.List) != 1 || !strings.Contains(n.files[sys.ComputersPasswords], "robin-laptop:") {
		t.Error("on again lost the computer")
	}

	// removing asks for the name, ends the login first, then deletes
	q := Request{Action: "remove", Name: "robin-laptop"}
	pl, _ = m.Plan(context.Background(), q)
	q.Revision = pl.Revision
	if _, err := m.Apply(context.Background(), q); !errors.Is(err, ErrInput) {
		t.Errorf("removed without its name: %v", err)
	}
	n.fail, q.Confirm = "zfs destroy", "robin-laptop"
	if r, err := m.Apply(context.Background(), q); err != nil || r.OK || strings.Contains(n.files[sys.ComputersPasswords], "robin-laptop:") {
		t.Errorf("a failed remove: %v %v", r, err)
	}
	n.fail = ""
	do(t, m, q)
	if c, _ := m.Store.Computers(); len(c.List) != 0 || n.ds["tank/computers/robin-laptop"] != nil {
		t.Error("not removed")
	}
}

// Backups that are there already (after a reinstall) are kept, and said.
func TestAdopts(t *testing.T) {
	n, m := newNAS(t)
	n.ds["tank/computers"] = &ds{mountpoint: "/tank/computers"}
	refused(t, m, Request{Action: "on", Pool: "tank"}, "for something else")
	n.ds["tank/computers"] = &ds{mountpoint: sys.ComputersDir, avail: 6e12, unmounted: true}
	n.ds["tank/computers/web-server"] = &ds{mountpoint: sys.ComputersDir + "/web-server", used: 38 << 30, quota: 200 << 30}
	pl, err := m.Plan(context.Background(), Request{Action: "on", Pool: "tank"})
	if err != nil || !strings.Contains(strings.Join(pl.Notes, "\n"), "of web-server") || !slices.Contains(pl.Commands, "zfs mount tank/computers") {
		t.Fatalf("%v %v", pl, err)
	}
	do(t, m, Request{Action: "on", Pool: "tank"})
	n.ds["tank/computers"].unmounted = false
	pl, err = m.Plan(context.Background(), Request{Action: "add", Name: "web-server", Space: "200G"})
	if err != nil || len(pl.Warnings) != 1 || strings.Contains(strings.Join(pl.Commands, "\n"), "zfs create") {
		t.Errorf("%v %v", pl, err)
	}
}

func TestStates(t *testing.T) {
	n, m := newNAS(t)
	do(t, m, Request{Action: "on", Pool: "tank"})
	never := 0
	for _, x := range []string{"late", "full", "fine", "new", "old", "quiet"} {
		q := Request{Action: "add", Name: x, Space: "100G"}
		if x == "quiet" {
			q.Overdue = &never
		}
		do(t, m, q)
	}
	snap := func(who string, i int, age time.Duration) {
		n.times[fmt.Sprintf("%s/%s/snapshots/%064x", sys.ComputersDir, who, i)] = t0.Add(-age)
	}
	day := 24 * time.Hour
	snap("late", 1, 9*day)
	snap("late", 2, 20*day)
	n.times[sys.ComputersDir+"/late/snapshots/junk"] = t0 // not a snapshot
	n.times[sys.ComputersDir+"/late/locks"] = t0.Add(-8 * day)
	snap("full", 1, time.Hour)
	n.ds["tank/computers/full"].used = 93 << 30
	snap("fine", 1, 2*day)
	snap("quiet", 1, 90*day)
	if err := m.Store.UpdateComputers(func(c *config.Computers) error {
		c.List[find(*c, "old")].Added = t0.Add(-5 * day) // added, and never came
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	v, err := m.Read(context.Background())
	if err != nil || !v.Running || v.Problem != "" || v.From != "LAN and Tailscale only" {
		t.Fatalf("%+v %v", v, err)
	}
	for _, x := range v.Computers {
		if want := map[string]string{"late": "overdue", "full": "full", "fine": "ok", "new": "waiting", "old": "overdue", "quiet": "ok"}[x.Name]; x.State != want {
			t.Errorf("%s: %s, want %s", x.Name, x.State, want)
		}
		if x.Name == "late" && (x.Snapshots != 2 || !x.Newest.Equal(t0.Add(-9*day)) || !x.Seen.Equal(t0.Add(-8*day)) || !strings.Contains(x.Detail, "for 9 days; you asked for a warning after 3")) {
			t.Errorf("late: %+v", x)
		}
	}
	keys := func() (k []string) {
		for _, c := range m.Conditions(context.Background()) {
			k = append(k, c.Key)
		}
		slices.Sort(k)
		return k
	}
	if k := keys(); !slices.Equal(k, []string{"computer_full:full", "computer_overdue:late", "computer_overdue:old"}) {
		t.Errorf("alerts %v", k)
	}
	// with the server down, that is the alert, and not each computer
	n.active = false
	if k := keys(); !slices.Equal(k, []string{"computer_full:full", "computers_down:server"}) {
		t.Errorf("alerts %v", k)
	}
	do(t, m, Request{Action: "off"})
	if k := keys(); k != nil {
		t.Errorf("off, and alerts %v", k)
	}
}

// A dataset with the right name that is mounted elsewhere is other storage:
// it's never given to a computer, limited or destroyed (#431).
func TestElsewhere(t *testing.T) {
	n, m := newNAS(t)
	do(t, m, Request{Action: "on", Pool: "tank"})
	n.ds["tank/computers/laptop"] = &ds{mountpoint: "/mnt/other", used: 5 << 30, avail: 6e12}
	refused(t, m, Request{Action: "add", Name: "laptop", Space: "100G"}, "has the mount point /mnt/other")
	delete(n.ds, "tank/computers/laptop")
	do(t, m, Request{Action: "add", Name: "laptop", Space: "100G"})
	// moved after it was added
	n.ds["tank/computers/laptop"].mountpoint = "/mnt/other"
	for _, a := range []string{"set", "login", "remove"} {
		refused(t, m, Request{Action: a, Name: "laptop", Space: "200G"}, "zfs set mountpoint="+sys.ComputersDir+"/laptop tank/computers/laptop")
	}
	if v, err := m.Read(context.Background()); err != nil || v.Computers[0].State != "unread" || !strings.Contains(v.Computers[0].Detail, "has the mount point /mnt/other") {
		t.Errorf("%+v %v", v, err)
	}
	n.ds["tank/computers/laptop"].mountpoint = sys.ComputersDir + "/laptop"
	// what someone made in it isn't destroyed with it
	n.ds["tank/computers/laptop/own"] = &ds{mountpoint: "/mnt/own"}
	refused(t, m, Request{Action: "remove", Name: "laptop"}, "tank/computers/laptop/own")
	delete(n.ds, "tank/computers/laptop/own")
	// the parent
	n.ds["tank/computers"].mountpoint = "/mnt/all"
	refused(t, m, Request{Action: "remove", Name: "laptop"}, "tank/computers has the mount point /mnt/all")
	if v, _ := m.Read(context.Background()); !strings.Contains(v.Problem, "/mnt/all") {
		t.Errorf("problem %q", v.Problem)
	}
	n.ds["tank/computers"].mountpoint = sys.ComputersDir
	do(t, m, Request{Action: "remove", Name: "laptop", Confirm: "laptop"})
	if n.ds["tank/computers/laptop"] != nil {
		t.Error("still there")
	}
}

// One computer's dataset away: said, and what is known of its space stays
// (#432). The others go on.
func TestOneAway(t *testing.T) {
	n, m := newNAS(t)
	do(t, m, Request{Action: "on", Pool: "tank"})
	for _, x := range []string{"laptop", "studio"} {
		do(t, m, Request{Action: "add", Name: x, Space: "100G"})
	}
	keys := func() string {
		var k []string
		for _, c := range m.Conditions(context.Background()) {
			k = append(k, c.Key)
		}
		slices.Sort(k)
		return strings.Join(k, " ")
	}
	n.ds["tank/computers/laptop"].used = 99 << 30
	if k := keys(); k != "computer_full:laptop" {
		t.Errorf("full: %s", k)
	}
	n.ds["tank/computers/laptop"].unmounted = true
	if k := keys(); k != "computer_full:laptop computers_down:laptop" {
		t.Errorf("unmounted: %s", k)
	}
	if v, _ := m.Read(context.Background()); v.Problem != "" || v.Computers[0].State != "unread" || v.Computers[1].State != "waiting" {
		t.Errorf("%+v", v)
	}
	// all of them: one alert, and the space
	n.ds["tank/computers"].unmounted = true
	if k := keys(); k != "computer_full:laptop computers_down:server" {
		t.Errorf("all unmounted: %s", k)
	}
	n.ds["tank/computers"].unmounted, n.ds["tank/computers/laptop"].unmounted = false, false
	if k := keys(); k != "computer_full:laptop" {
		t.Errorf("back: %s", k)
	}
	gone := n.ds["tank/computers/laptop"]
	delete(n.ds, "tank/computers/laptop")
	if k := keys(); k != "computers_down:laptop" {
		t.Errorf("gone: %s", k)
	}
	n.ds["tank/computers/laptop"] = gone
}

// A new login is no backup: the time since it was added goes on (#433).
func TestLoginKeepsTheDate(t *testing.T) {
	_, m := newNAS(t)
	do(t, m, Request{Action: "on", Pool: "tank"})
	do(t, m, Request{Action: "add", Name: "laptop", Space: "100G"})
	added := t0.Add(-5 * 24 * time.Hour)
	if err := m.Store.UpdateComputers(func(c *config.Computers) error { c.List[0].Added = added; return nil }); err != nil {
		t.Fatal(err)
	}
	was, _ := m.Store.Computers()
	do(t, m, Request{Action: "login", Name: "laptop"})
	c, _ := m.Store.Computers()
	if !c.List[0].Added.Equal(added) || c.List[0].Hash == was.List[0].Hash {
		t.Errorf("%+v", c.List[0])
	}
	if l := m.Conditions(context.Background()); len(l) != 1 || l[0].Key != "computer_overdue:laptop" {
		t.Errorf("%+v", l)
	}
}

func TestSync(t *testing.T) {
	n, m := newNAS(t)
	ctx := context.Background()
	do(t, m, Request{Action: "on", Pool: "tank"})
	restarts := func() (k int) {
		for _, c := range n.ran {
			if c == "systemctl restart "+sys.ComputersUnit {
				k++
			}
		}
		return k
	}
	sync := func(want int, why string) {
		t.Helper()
		if err := m.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		if got := restarts(); got != want {
			t.Errorf("%s: %d restarts, want %d", why, got, want)
		}
	}
	sync(1, "nothing changed")
	n.active, n.ds["tank/computers"].unmounted = false, true
	sync(1, "its dataset isn't mounted")
	n.ds["tank/computers"].unmounted = false
	sync(2, "its dataset is back")
	n.files[sys.ComputersCert] += "\n"
	n.conns = "0 0 192.168.1.10:8210 192.168.1.44:51000\n"
	sync(2, "a new certificate during a backup")
	n.conns = "0 0 192.168.1.10:22 192.168.1.44:8210\n"
	sync(3, "a new certificate")
	sync(3, "once")
	m.Managing = func() bool { return false }
	n.active = false
	sync(3, "read-only mode")
}

// A server that doesn't stay up says why, and can be turned off.
func TestDoesNotStart(t *testing.T) {
	n, m := newNAS(t)
	n.dead = true
	q := Request{Action: "on", Pool: "tank"}
	pl, err := m.Plan(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	res, err := m.Apply(context.Background(), q)
	if err != nil || res.OK || !strings.Contains(res.Error, "Failed to listen") {
		t.Fatalf("%+v %v", res, err)
	}
	if v, _ := m.Read(context.Background()); v.Problem == "" {
		t.Error("no problem shown")
	}
	do(t, m, Request{Action: "off"})
}
