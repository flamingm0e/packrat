package beszel

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/sys"
)

// The log fixtures are agent 0.21.2's own lines on the dev VM, with a hub
// in Docker (dev/vm/scenarios/beszel-hub.sh).

const (
	hub    = "http://localhost:8090"
	pubKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEx4bXBsZUV4YW1wbGVFeGFtcGxlRXhhbXBsZUV4"
	token  = "AbCdEfGhIjKlMnOpQrSt"
	fs     = "/NASPool__NASPool,/mnt/media__mediaPool,/mnt/my pool__my pool"
)

func rig(t *testing.T, connected bool) (*Manager, *sys.Fake, *inventory.Inventory) {
	t.Helper()
	inv := &inventory.Inventory{Pools: []inventory.Pool{
		{Name: "NASPool", Engine: "zfs", Mountpoint: "/NASPool"},
		{Name: "mediaPool", Engine: "mergerfs", Mountpoint: "/mnt/media"},
		{Name: "media", Engine: "snapraid"},
		{Name: "my pool", Engine: "btrfs", Mountpoint: "/mnt/my pool"},
		{Name: "ab", Engine: "btrfs", Mountpoint: "/mnt/a,b"},
		{Name: "locked", Engine: "zfs", Mountpoint: "/locked"},
	}}
	f := &sys.Fake{Dir: "testdata", ModTimes: map[string]time.Time{}, OK: []string{"systemctl ", "rm ", "install "},
		Commands: map[string]string{sys.BeszelBin + " --version": "version.txt", "systemctl is-active " + sys.BeszelUnit: "active.txt",
			"journalctl " + strings.Join(sys.BeszelLogArgs, " "): "up.txt", "tar --version": ""},
		Files:   map[string]string{"/proc/self/mountinfo": "mountinfo", "/etc/group": "group", "/sys/class/dmi/id/product_uuid": "uuid", "/proc/uptime": "uptime"},
		Written: map[string]string{}}
	st := &config.Store{Dir: t.TempDir()}
	if connected {
		if err := st.SaveBeszel(&config.Beszel{Hub: hub}); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{sys.BeszelBin, sys.BeszelUnitFile, sys.BeszelFingerprint} {
			f.ModTimes[p] = time.Unix(1, 0)
		}
		f.Written[sys.BeszelEnvFile] = sys.BeszelEnv(sys.BeszelSettings{Hub: hub, Key: pubKey, Token: token, Filesystems: fs})
	}
	return &Manager{Host: f, Store: st, Arch: "amd64", Inventory: func(context.Context) (*inventory.Inventory, error) { return inv, nil }}, f, inv
}

func logs(f *sys.Fake, file string) {
	f.Commands["journalctl "+strings.Join(sys.BeszelLogArgs, " ")] = file
}

func TestStates(t *testing.T) {
	m, f, _ := rig(t, true)
	for file, want := range map[string]struct{ state, problem, detail string }{
		"up.txt":        {"connected", "", ""},
		"back.txt":      {"connected", "", ""},
		"restarted.txt": {"connected", "", ""},
		"empty.txt":     {"connected", "", ""}, // the line about it is long gone; a lost hub logs every 10 seconds
		"starting.txt":  {"connecting", "", ""},
		"refused.txt":   {"down", "unreachable", "localhost:8090 refused the connection. Check that the hub's stack is running."},
		"token.txt":     {"down", "token", "doesn't know this token"},
		"key.txt":       {"down", "key", "public key"},
		"mismatch.txt":  {"down", "fingerprint", "another system's"},
	} {
		logs(f, file)
		st, err := m.Read(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if st.State != want.state || st.Problem != want.problem || !strings.Contains(st.Detail, want.detail) || (want.detail == "") != (st.Detail == "") {
			t.Errorf("%s: %s %s %q", file, st.State, st.Problem, st.Detail)
		}
		if file == "up.txt" && (st.Since == nil || !st.Since.Equal(time.Date(2026, 12, 26, 8, 12, 2, 0, time.UTC))) {
			t.Errorf("since: %v", st.Since)
		}
	}
	f.Commands["systemctl is-active "+sys.BeszelUnit] = "inactive.txt"
	if st, _ := m.Read(context.Background()); st.State != "down" || st.Problem != "stopped" || st.Running {
		t.Errorf("stopped: %+v", st)
	}
}

func TestReadPools(t *testing.T) {
	m, _, _ := rig(t, true)
	st, err := m.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Supported || !st.Installed || st.Version != "0.21.2" || st.UpdateAvailable || !st.Configured || !st.HubLocal || st.Containers {
		t.Errorf("%+v", st)
	}
	// mounted ones only, and why one can't be reported
	if len(st.Pools) != 4 || st.Pools[2].Path != "/mnt/my pool" || st.Pools[3].Skipped == "" || filesystems(st.Pools) != fs {
		t.Errorf("pools: %+v", st.Pools)
	}
}

func change(t *testing.T, m *Manager, q Request) (*Plan, *Result) {
	t.Helper()
	pl, err := m.PlanChange(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	r, err := m.Apply(context.Background(), q, "admin")
	if err != nil {
		t.Fatal(err)
	}
	return pl, r
}

func TestConnect(t *testing.T) {
	m, f, _ := rig(t, false)
	q := Request{Action: "connect", Hub: "localhost:8090/", Key: pubKey + " beszel", Token: token}
	pl, err := m.PlanChange(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(pl.Commands, "\n")
	for _, want := range []string{"HUB_URL=" + hub, sys.BeszelURL("amd64"), "sha256sum -c --strict", sys.BeszelFingerprint, "TOKEN=…", "EXTRA_FILESYSTEMS=" + fs} {
		if !strings.Contains(all, want) {
			t.Errorf("the plan lacks %s:\n%s", want, all)
		}
	}
	if strings.Contains(all+strings.Join(pl.Notes, "")+pl.Pkr, token) || !pl.job || pl.Warning != "" || pl.Pkr != "pkr beszel connect --hub "+hub {
		t.Errorf("plan: %+v", pl)
	}
	for _, s := range pl.steps { // every step is one a job may run
		if s.Kind == "file" {
			if err := f.WriteFile(s.Dir, []byte(s.New)); err != nil {
				t.Error(err)
			}
		} else if s.Kind == "run" {
			if err := sys.AllowedWrite(s.Cmd[0], s.Cmd[1:]); err != nil {
				t.Errorf("%v: %v", s.Cmd, err)
			}
		} else if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgs(sys.JobUnit(1, "a"), "Packrat job 1: x", s.Cmd)); err != nil {
			t.Errorf("%v: %v", s.Cmd, err)
		}
	}
	// the container agent's fingerprint: sha256 of the board's UUID in lower case
	if got := f.Written[sys.BeszelFingerprint]; len(got) != 48 {
		t.Errorf("fingerprint %q", got)
	}
	f.Missing = map[string]bool{"tar": true}
	if pl, _ = m.PlanChange(context.Background(), q); !slices.Equal(pl.steps[0].Cmd, sys.TarInstallCmd) {
		t.Errorf("no tar: %v", pl.steps[0])
	}
	for name, bad := range map[string]Request{
		"hub":   {Action: "connect", Hub: "ftp://x", Key: pubKey, Token: token},
		"quote": {Action: "connect", Hub: "http://x\"y", Key: pubKey, Token: token},
		"key":   {Action: "connect", Hub: hub, Key: "ssh-rsa AAAA", Token: token},
		"token": {Action: "connect", Hub: hub, Key: pubKey, Token: "a b"},
		"none":  {Action: "connect", Hub: hub},
	} {
		if _, err := m.PlanChange(context.Background(), bad); !errors.Is(err, ErrInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestChange(t *testing.T) {
	m, f, _ := rig(t, true)
	// a saved token never goes to another hub
	if _, err := m.PlanChange(context.Background(), Request{Action: "connect", Hub: "https://evil.example.com"}); !errors.Is(err, ErrInput) {
		t.Errorf("another hub with the saved token: %v", err)
	}
	on := true
	pl, r := change(t, m, Request{Action: "containers", Containers: &on})
	if pl.Warning != ContainersWarning || r.Status == nil || !r.Status.Containers || !strings.Contains(f.Written[sys.BeszelUnitFile], "SupplementaryGroups=docker") {
		t.Errorf("containers on: %+v %+v", pl, r.Status)
	}
	// the same hub keeps the key, the token and the switch
	change(t, m, Request{Action: "connect", Hub: hub})
	if s := sys.ParseBeszelEnv(f.Written[sys.BeszelEnvFile]); s.Token != token || s.Key != pubKey || s.Filesystems != fs {
		t.Errorf("env: %+v", s)
	}
	if c, _ := m.Store.Beszel(); !c.Containers {
		t.Error("the switch was lost")
	}
	off := false
	change(t, m, Request{Action: "containers", Containers: &off})
	if u := f.Written[sys.BeszelUnitFile]; strings.Contains(u, "SupplementaryGroups") || !strings.Contains(u, "DOCKER_HOST=\n") {
		t.Error("Docker's socket stays with the agent")
	}
	f.Files["/etc/group"] = "group-none"
	if _, err := m.PlanChange(context.Background(), Request{Action: "containers", Containers: &on}); !errors.Is(err, ErrInput) {
		t.Errorf("no Docker: %v", err)
	}
	if _, err := m.Apply(context.Background(), Request{Action: "restart", Revision: "old"}, "admin"); !errors.Is(err, ErrStale) {
		t.Errorf("stale: %v", err)
	}
	change(t, m, Request{Action: "remove"})
	if c, err := m.Store.Beszel(); c != nil || err != nil {
		t.Errorf("removed: %v %v", c, err)
	}
}

// A change of the containers switch that fails is never shown as done, and
// can be tried again (#401).
func TestContainersFails(t *testing.T) {
	ctx, on, off := context.Background(), true, false
	docker := func(f *sys.Fake) bool {
		return strings.Contains(f.Written[sys.BeszelUnitFile], "SupplementaryGroups=docker")
	}
	fail := func(m *Manager, q Request) {
		t.Helper()
		pl, err := m.PlanChange(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		q.Revision = pl.Revision
		if _, err := m.Apply(ctx, q, "admin"); err == nil {
			t.Fatal("it didn't fail")
		}
	}
	shown := func(m *Manager) bool {
		t.Helper()
		st, err := m.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return st.Containers
	}
	const reload, restart = "systemctl daemon-reload", "systemctl restart " + sys.BeszelUnit
	for _, step := range []string{"write", reload, restart} {
		for _, to := range []*bool{&off, &on} {
			m, f, _ := rig(t, true)
			if !*to {
				change(t, m, Request{Action: "containers", Containers: &on})
			}
			q := Request{Action: "containers", Containers: to}
			if step == "write" {
				f.WriteErr = map[string]error{sys.BeszelUnitFile: errors.New("disk full")}
			} else {
				f.Commands[step], f.Exit = "", map[string]int{step: 1}
			}
			fail(m, q)
			// off only when the agent can't have Docker's socket
			if want := !*to || step != "write"; shown(m) != want {
				t.Errorf("%s fails, to %v: shown %v", step, *to, !want)
			}
			f.WriteErr, f.Exit = nil, nil
			change(t, m, q)
			if c, _ := m.Store.Beszel(); shown(m) != *to || docker(f) != *to || c.Containers != *to {
				t.Errorf("%s, again to %v: shown %v, service %v, saved %v", step, *to, shown(m), docker(f), c.Containers)
			}
			if _, err := m.PlanChange(ctx, q); !errors.Is(err, ErrInput) {
				t.Errorf("already %v: %v", *to, err)
			}
		}
	}
	// connecting again saves its settings first
	m, f, _ := rig(t, true)
	change(t, m, Request{Action: "containers", Containers: &on})
	f.WriteErr = map[string]error{sys.BeszelUnitFile: errors.New("disk full")}
	fail(m, Request{Action: "connect", Hub: hub, Containers: &off})
	if !shown(m) {
		t.Error("connect: off, and the agent still has Docker's socket")
	}
	f.WriteErr = nil
	change(t, m, Request{Action: "containers", Containers: &off})
	if shown(m) || docker(f) {
		t.Error("connect: can't be tried again")
	}
}

func TestFollow(t *testing.T) {
	m, f, inv := rig(t, true)
	ran := func() int {
		n := 0
		for _, c := range f.Calls {
			if c == "systemctl try-restart "+sys.BeszelUnit {
				n++
			}
		}
		return n
	}
	look := func() {
		if err := m.Follow(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	look()
	look()
	if ran() != 0 {
		t.Fatal("restarted with nothing changed")
	}
	inv.Pools = inv.Pools[:2]
	look()
	if ran() != 0 {
		t.Fatal("one look isn't enough")
	}
	look()
	look()
	if s := sys.ParseBeszelEnv(f.Written[sys.BeszelEnvFile]); ran() != 1 || s.Filesystems != "/NASPool__NASPool,/mnt/media__mediaPool" || s.Token != token {
		t.Errorf("%d restarts, %+v", ran(), s)
	}
	// pools that couldn't be read aren't gone
	inv.Unread = []string{"zfs"}
	inv.Pools = nil
	m.Follow(context.Background()) //nolint:errcheck
	m.Follow(context.Background()) //nolint:errcheck
	if ran() != 1 {
		t.Error("unread pools were dropped")
	}
	// read-only mode changes nothing
	m.Managing = func() bool { return false }
	inv.Unread = nil
	look()
	look()
	if ran() != 1 {
		t.Error("changed in read-only mode")
	}
	// just after a start the agent may have missed its pools
	m, f, _ = rig(t, true)
	f.Files["/proc/uptime"] = "uptime-boot"
	look()
	look()
	if ran() != 1 {
		t.Errorf("after a start: %d restarts", ran())
	}
}
