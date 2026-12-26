package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/remotes"
	"packrat/internal/sys"
)

func manager(t *testing.T, extra map[string]string) (*Manager, *sys.Fake) {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{}
	for k, v := range oldFiles {
		files[k] = v
	}
	for k, v := range extra {
		files[k] = v
	}
	m := &Manager{Version: "1.9.0", Root: root, Dir: filepath.Join(root, "var/lib/packrat/recovery"),
		Store:     &config.Store{Dir: filepath.Join(root, "etc/packrat")},
		Inventory: func(context.Context) (*inventory.Inventory, error) { return &inventory.Inventory{}, nil },
		Managing:  func() bool { return true }, Secrets: func(map[string]string) error { return nil }}
	if err := os.MkdirAll(m.Store.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	pw := filepath.Join(root, "passwd")
	if err := os.WriteFile(pw, []byte("root:x:0:0::/root:/bin/bash\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &sys.Fake{Dir: root, Files: map[string]string{"/etc/passwd": "passwd", "/etc/group": "passwd"}, Missing: map[string]bool{"pdbedit": true}}
	m.Host, m.Remotes = h, &remotes.Manager{Host: h}
	if _, err := unpack(t, m.Dir, files, "1.9.0"); err != nil {
		t.Fatal(err)
	}
	return m, h
}

// restoreAll runs the job's work to its end, as the runner follows it.
func restoreAll(t *testing.T, m *Manager, id int64, c Choices) (Progress, []string) {
	t.Helper()
	b, _ := json.Marshal(c)
	if err := os.WriteFile(filepath.Join(m.Dir, "choices.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	var log []string
	for range 500 {
		st := m.Follow(id)
		log = append(log, st.Log...)
		if st.Done {
			p, err := m.Progress()
			if err != nil {
				t.Fatal(err)
			}
			return *p, log
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the restore didn't end")
	return Progress{}, nil
}

var moreFiles = map[string]string{
	"etc/packrat/backups.toml": "[[snapshot]]\nname = \"daily\"\ndatasets = [\"tank/photos\"]\nenabled = true\n[[snapshot]]\nname = \"off\"\ndatasets = [\"tank/x\"]\nenabled = false\n" +
		"[[restic_repo]]\nname = \"cloud\"\n[restic_repo.repo]\nkind = \"b2\"\nbucket = \"nas-backup\"\n" +
		"[[restic]]\nname = \"docs\"\nsources = [\"/tank/docs\"]\nrepository = \"cloud\"\nevery = \"daily\"\ntime = \"01:00\"\nenabled = true\n" +
		"[[replication]]\nname = \"copy\"\ndatasets = [\"tank/photos\"]\nevery = \"daily\"\nenabled = true\n[replication.target]\nkind = \"local\"\ndataset = \"tank/copy\"\n" +
		"[settings]\nrepositories = [\"cloud\"]\ntime = \"03:10\"\n",
	"etc/packrat/syncs.toml":                                          "[[rclone]]\nname = \"both\"\nmode = \"bisync\"\nfrom = \"/tank/a\"\nto = \"box:a\"\nevery = \"daily\"\nenabled = true\nresynced = true\n[[rclone]]\nname = \"up\"\nmode = \"sync\"\nfrom = \"/tank/a\"\nto = \"box:b\"\nevery = \"daily\"\nenabled = true\nchecked = true\n",
	"etc/packrat/secrets/restic-cloud.password":                       "repo-secret\n",
	"etc/packrat/secrets/restic-other.password":                       "not asked for\n",
	"etc/packrat/secrets/rclone.conf":                                 "[box]\ntype = sftp\nhost = box.lan\n",
	"etc/packrat/secrets/ddns.token":                                  "dns-secret\n",
	"etc/packrat/wireguard.toml":                                      "port = 51820\nnetwork = \"10.8.0.0/24\"\nendpoint = \"home.duckdns.org\"\npublic_key = \"pub\"\n[[peer]]\nname = \"phone\"\naddress = \"10.8.0.2\"\npublic_key = \"p\"\n",
	"etc/wireguard/wg0.conf":                                          "[Interface]\nPrivateKey = wg-secret=\nAddress = 10.8.0.1/24\n",
	"etc/packrat/proxy.toml":                                          "on = true\n[[route]]\nname = \"photos.lan\"\nto = \"127.0.0.1:80\"\ncert = \"home\"\n",
	"etc/packrat/stacks.toml":                                         "[[stack]]\nname = \"web\"\ndir = \"/opt/web\"\nfiles = [\"/opt/web/compose.yaml\"]\nauto_update = true\n",
	"etc/packrat/desktops/default.toml":                               "home = \"icons\"\n",
	"var/lib/caddy/.local/share/caddy/pki/authorities/local/root.key": "ca-secret",
	"var/lib/packrat/settings-backup/stacks/web/compose.yaml":         "services: {}\n",
}

func TestRestore(t *testing.T) {
	m, h := manager(t, moreFiles)
	c := Choices{LeaveOut: []string{GroupPools, GroupUsers, GroupShares}}
	// pools are left out: what's on them would wait, so say they're here
	m.Inventory = func(context.Context) (*inventory.Inventory, error) {
		return &inventory.Inventory{Pools: []inventory.Pool{{ID: "zfs-tank", Name: "tank", Engine: "zfs", UUID: "111", Imported: true}}}, nil
	}
	h.Commands = map[string]string{"zpool get -H -o name,value guid": "guid"}
	if err := os.WriteFile(filepath.Join(m.Root, "guid"), []byte("tank\t111\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, log := restoreAll(t, m, 7, c)
	text := strings.Join(log, "\n")
	if p.Outcome != "ok" {
		t.Fatalf("%s: %s\n%v\n%s", p.Outcome, p.Result, p.Problems, text)
	}
	// nothing runs by itself
	b, err := m.Store.Backups()
	if err != nil {
		t.Fatal(err)
	}
	y, err := m.Store.Syncs()
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Snapshots) != 2 || len(b.Restic) != 1 || len(b.Replication) != 1 || len(y.Rclone) != 2 {
		t.Fatalf("%+v\n%+v", b, y)
	}
	if b.Snapshots[0].Enabled || b.Restic[0].Enabled || b.Replication[0].Enabled || b.Settings != nil || y.Rclone[0].Enabled || y.Rclone[1].Enabled {
		t.Error("something came back on")
	}
	if y.Rclone[0].Resynced || y.Rclone[1].Checked {
		t.Error("a sync would skip its careful first run")
	}
	mt, _ := m.Store.Maintenance()
	up, _ := m.Store.Updates()
	st, _ := m.Store.Stacks()
	px, _ := m.Store.Proxy()
	wg, _ := m.Store.WireGuard()
	dd, _ := m.Store.DDNS()
	if mt.SMART.Short.Enabled || mt.SMART.Long.Enabled || up.Security() || st.Stacks[0].AutoUpdate || px.On || wg != nil || dd != nil {
		t.Errorf("on: smart %+v, updates %v, stacks %+v, proxy %v, wg %v, ddns %v", mt.SMART, up.Security(), st.Stacks, px.On, wg, dd)
	}
	// secrets: only those of what came back, never in the log
	if h.Written[sys.ResticPasswordFile("cloud")] != "repo-secret\n" || h.Written[sys.ResticPasswordFile("other")] != "" {
		t.Errorf("secrets written: %v", h.Written)
	}
	for _, s := range []string{"repo-secret", "dns-secret", "wg-secret", "ca-secret"} {
		if strings.Contains(text, s) {
			t.Errorf("%s is in the log", s)
		}
	}
	filepath.WalkDir(filepath.Join(m.Store.Dir, "held"), func(p string, e os.DirEntry, _ error) error { //nolint:errcheck
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s is open to others", p)
		}
		return nil
	})
	if h.StackFiles["/opt/web/compose.yaml"] != "services: {}\n" {
		t.Errorf("stack files: %v", h.StackFiles)
	}
	for _, l := range h.Calls {
		if strings.Contains(l, "compose") && strings.Contains(l, " up") {
			t.Errorf("a stack was started: %s", l)
		}
	}
	if u, _ := m.Store.Users(); len(u) != 1 || u[0].TOTPSecret != "s" {
		t.Errorf("admins %+v", u)
	}

	// again: all of it is here
	before, _ := json.Marshal([]any{b, y})
	rec, _ := m.Store.Restored()
	if p, log = restoreAll(t, m, 8, c); p.Outcome != "ok" {
		t.Fatalf("again: %s %v\n%s", p.Result, p.Problems, strings.Join(log, "\n"))
	}
	b, _ = m.Store.Backups()
	y, _ = m.Store.Syncs()
	if after, _ := json.Marshal([]any{b, y}); string(after) != string(before) {
		t.Errorf("running it again changed the plans:\n%s\n%s", before, after)
	}
	if r2, _ := m.Store.Restored(); len(r2.Paused) != len(rec.Paused) || len(r2.Off) != len(rec.Off) {
		t.Errorf("paused twice: %+v, then %+v", rec, r2)
	}

	resumeChecks(t, m)

	// a pool that comes later has its maintenance paused, and only that:
	// the disk tests were resumed
	if err := m.Store.UpdateRestored(func(r *config.Restored) error {
		r.Paused = append(r.Paused, config.PausedJob{Kind: "maintenance", Name: "zfs-late"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	restoreAll(t, m, 9, c)
	if mt, _ := m.Store.Maintenance(); !mt.SMART.Short.Enabled {
		t.Error("the disk tests were paused again")
	}
}

// A stack whose file can't be written isn't listed, so the next run brings
// back what is missing (#400).
func TestRestoreStackAgain(t *testing.T) {
	files := map[string]string{"var/lib/packrat/settings-backup/stacks/web/.env": "A=1\n"}
	for k, v := range moreFiles {
		files[k] = v
	}
	files[machine] = strings.Replace(oldFiles[machine], `"/opt/web/compose.yaml"`, `"/opt/web/compose.yaml",".env":"/opt/web/.env"`, 1)
	m, h := manager(t, files)
	c := Choices{LeaveOut: []string{GroupPools, GroupUsers, GroupShares, GroupJobs, GroupNotify, GroupRemote, GroupAdmin}}
	const compose = "/opt/web/compose.yaml"
	h.WriteErr = map[string]error{compose: errors.New("no space left on device")}
	p, _ := restoreAll(t, m, 1, c)
	if p.Outcome != "warn" || !strings.Contains(strings.Join(p.Problems, "\n"), compose+": no space left on device") {
		t.Errorf("%s: %v", p.Outcome, p.Problems)
	}
	if st, _ := m.Store.Stacks(); len(st.Stacks) != 0 {
		t.Errorf("listed without its file: %+v", st.Stacks)
	}
	if r, _ := m.Store.Restored(); r != nil && len(r.Paused) != 0 {
		t.Errorf("paused: %+v", r.Paused)
	}
	// what was written, and changed since, stays
	h.WriteErr = nil
	h.ModTimes = map[string]time.Time{"/opt/web/.env": time.Unix(1, 0)}
	h.StackFiles["/opt/web/.env"] = "A=2\n"
	if p, _ = restoreAll(t, m, 2, c); p.Outcome != "ok" {
		t.Errorf("again: %s %v", p.Outcome, p.Problems)
	}
	if h.StackFiles[compose] != "services: {}\n" || h.StackFiles["/opt/web/.env"] != "A=2\n" {
		t.Errorf("files: %v", h.StackFiles)
	}
	st, _ := m.Store.Stacks()
	if r, _ := m.Store.Restored(); len(st.Stacks) != 1 || len(r.Paused) != 1 {
		t.Errorf("stacks %+v, paused %+v", st.Stacks, r)
	}
}

func resumeChecks(t *testing.T, m *Manager) {
	ctx := context.Background()
	st, err := m.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var off []string
	for _, o := range st.Off {
		off = append(off, o.Kind)
	}
	slices.Sort(off)
	if got := strings.Join(off, " "); got != "bisync ddns proxy replication wireguard" {
		t.Errorf("off: %s", got)
	}
	if _, err := m.Resume(ctx, []config.PausedJob{{Kind: "snapshot", Name: "off"}}); err == nil {
		t.Error("a plan that was off on the old NAS was resumed")
	}
	did, err := m.Resume(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := m.Store.Backups()
	y, _ := m.Store.Syncs()
	up, _ := m.Store.Updates()
	mt, _ := m.Store.Maintenance()
	if !b.Snapshots[0].Enabled || b.Snapshots[1].Enabled || !b.Restic[0].Enabled || b.Settings == nil || !up.Security() || !mt.SMART.Short.Enabled {
		t.Errorf("resumed %v: %+v", did, b)
	}
	if b.Replication[0].Enabled || y.Rclone[0].Enabled {
		t.Error("Resume turned on what must not run twice")
	}
	if _, err := m.TurnOn(ctx, []config.HeldAccess{{Kind: "replication", Name: "copy"}}, false, "admin"); err == nil {
		t.Error("turned on without a word about the old NAS")
	}
	if _, err := m.TurnOn(ctx, []config.HeldAccess{{Kind: "replication", Name: "copy"}}, true, "admin"); err != nil {
		t.Error(err)
	}
	if b, _ = m.Store.Backups(); !b.Replication[0].Enabled {
		t.Error("replication stayed off")
	}
	if st, _ = m.Status(ctx); len(st.Paused) != 0 || len(st.Off) != 4 {
		t.Errorf("left: %+v %+v", st.Paused, st.Off)
	}
}
