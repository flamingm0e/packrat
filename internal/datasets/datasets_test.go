package datasets

import (
	"context"
	"errors"
	"os"
	"packrat/internal/config"
	"path/filepath"
	"strings"
	"testing"

	"packrat/internal/sys"
)

// fixtures from the dev VM's NASPool
func setup() (*Manager, *sys.Fake) {
	f := &sys.Fake{Dir: "testdata", Exit: map[string]int{}, Commands: map[string]string{
		"zfs get -Hp -t filesystem,volume -r -o name,property,value,source " + strings.Join(Props, ",") + " NASPool": "zfs-get.txt",
		"zfs list -H -t snapshot -o name -r NASPool":                                                                 "snaps.txt",
		"zfs list -Hp -t snapshot -d 1 -o name,creation,used,referenced NASPool/photos":                              "photos-snaps.txt",
		"zfs list -Hp -t filesystem,volume,snapshot -r -o name,used,creation,guid NASPool/photos":                    "photos-loss.txt",
		"zfs list -H -r -t filesystem,volume -o name,mountpoint,mounted NASPool/photos":                              "photos-unmounted.txt",
		"zfs list -H -o name NASPool":                     "",
		"zfs list -H -o name NASPool/photos":              "",
		"zfs list -H -o name NASPool/apps":                "",
		"zfs list -H -o name NASPool/new":                 "",
		"zfs list -H -o name NASPool/pics":                "",
		"zfs list -H -o name NASPool/secret":              "",
		"zfs list -H -o name NASPool/keyed":               "",
		"zfs list -H -o name NASPool/vm2":                 "",
		"zfs list -H -o name NASPool/x/y":                 "",
		"zfs list -H -o name NASPool/x":                   "",
		"zfs list -H -t filesystem,volume -o keylocation": "keylocations.txt",
	}}
	for _, missing := range []string{"NASPool/new", "NASPool/pics", "NASPool/secret", "NASPool/keyed", "NASPool/vm2", "NASPool/x/y", "NASPool/x"} {
		f.Exit["zfs list -H -o name "+missing] = 1
	}
	return &Manager{Host: f}, f
}

func TestListAndSnapshots(t *testing.T) {
	m, _ := setup()
	ds, err := m.List(context.Background(), "NASPool")
	if err != nil {
		t.Fatal(err)
	}
	var photos *Dataset
	for i := range ds {
		if ds[i].Name == "NASPool/photos" {
			photos = &ds[i]
		}
	}
	if ds[0].Name != "NASPool" || photos == nil || photos.Snapshots != 2 || photos.Type != "filesystem" {
		t.Fatalf("datasets = %+v", ds)
	}
	if p := photos.Props["compression"]; p.Value != "lz4" || !strings.HasPrefix(p.Source, "inherited") {
		t.Errorf("compression = %+v", p)
	}
	sn, err := m.Snapshots(context.Background(), "NASPool/photos")
	if err != nil || len(sn) != 2 || !strings.HasPrefix(sn[0].Name, "NASPool/photos@") {
		t.Errorf("snapshots = %+v %v", sn, err)
	}
}

func TestCreatePresetsAndEncryption(t *testing.T) {
	m, f := setup()
	ctx := context.Background()
	pl, err := m.Plan(ctx, Request{Action: "create", Name: "NASPool/new", Preset: "media", Quota: "2T"})
	if err != nil {
		t.Fatal(err)
	}
	want := "zfs create -o compression=lz4 -o recordsize=1M -o atime=off -o xattr=sa -o acltype=posixacl -o quota=2T NASPool/new"
	if pl.Commands[0] != want || pl.Pkr != "pkr dataset create NASPool/new --preset media --quota 2T" {
		t.Errorf("plan = %q / %q", pl.Commands, pl.Pkr)
	}
	if _, err := m.Plan(ctx, Request{Action: "create", Name: "NASPool/x/y"}); err == nil {
		t.Error("a missing parent should be refused")
	}
	if _, err := m.Plan(ctx, Request{Action: "create", Name: "NASPool/photos"}); err == nil {
		t.Error("an existing dataset should be refused")
	}
	// passphrase: on stdin only
	q := Request{Action: "create", Name: "NASPool/secret", Encrypt: "passphrase"}
	pl, _ = m.Plan(ctx, q)
	cmd := "zfs create -o compression=lz4 -o xattr=sa -o acltype=posixacl -o encryption=on -o keyformat=passphrase -o keylocation=prompt NASPool/secret"
	f.Commands[cmd] = ""
	q.Revision, q.Passphrase = pl.Revision, "correct horse"
	res, err := m.Apply(ctx, q)
	if err != nil || !res.OK || f.Stdin[cmd] != "correct horse\n" || strings.Contains(strings.Join(res.Log, " "), "horse") {
		t.Fatalf("apply = %+v %v stdin %q", res, err, f.Stdin)
	}
	// key file: generated, root-only path, referenced by keylocation
	q = Request{Action: "create", Name: "NASPool/keyed", Encrypt: "keyfile"}
	pl, _ = m.Plan(ctx, q)
	cmd = "zfs create -o compression=lz4 -o xattr=sa -o acltype=posixacl -o encryption=on -o keyformat=raw -o keylocation=file:///etc/packrat/keys/NASPool_keyed.key NASPool/keyed"
	f.Commands[cmd] = ""
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q); err != nil || !res.OK || len(f.Written["/etc/packrat/keys/NASPool_keyed.key"]) != 32 {
		t.Errorf("keyfile = %+v %v", res, err)
	}
}

func TestSetRenameDestroy(t *testing.T) {
	m, f := setup()
	ctx := context.Background()
	pl, err := m.Plan(ctx, Request{Action: "set", Name: "NASPool/photos", Props: map[string]string{"recordsize": "1M", "atime": "off", "compression": "inherit"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(pl.Commands, "|") != "zfs set atime=off recordsize=1M NASPool/photos|zfs inherit compression NASPool/photos" {
		t.Errorf("set = %v", pl.Commands)
	}
	if _, err := m.Plan(ctx, Request{Action: "set", Name: "NASPool/photos", Props: map[string]string{"mountpoint": "/etc"}}); err == nil {
		t.Error("mountpoint=/etc must be refused")
	}
	if _, err := m.Plan(ctx, Request{Action: "rename", Name: "NASPool/photos", NewName: "other/photos"}); err == nil {
		t.Error("renaming to another pool must be refused")
	}
	if pl, err := m.Plan(ctx, Request{Action: "rename", Name: "NASPool/photos", NewName: "NASPool/pics"}); err != nil || pl.Commands[0] != "zfs rename NASPool/photos NASPool/pics" {
		t.Errorf("rename = %+v %v", pl, err)
	}
	if _, err := m.Plan(ctx, Request{Action: "destroy", Name: "NASPool"}); err == nil {
		t.Error("a pool's root can't be destroyed here")
	}
	q := Request{Action: "destroy", Name: "NASPool/photos"}
	pl, err = m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if pl.Loses == nil || pl.Loses.Snapshots != 2 || pl.Loses.Used != 2149031936 || pl.Commands[0] != "zfs destroy -r NASPool/photos" {
		t.Fatalf("destroy plan = %+v", pl)
	}
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q); err == nil || !strings.Contains(err.Error(), "type NASPool/photos") {
		t.Errorf("destroy without the typed name: %v", err)
	}
	q.Confirm = "NASPool/photos"
	q.Revision = "stale"
	if _, err := m.Apply(ctx, q); !errors.Is(err, ErrStale) {
		t.Errorf("stale revision: %v", err)
	}
	for _, c := range f.Calls {
		if strings.HasPrefix(c, "zfs destroy") {
			t.Errorf("destroy ran: %s", c)
		}
	}
}

// Two names that map to the same file, and a path a renamed dataset still
// uses, must each get their own key file; an existing key is never replaced
// (issue #31).
func TestKeyFilesNeverShared(t *testing.T) {
	m, f := setup()
	ctx := context.Background()
	f.Exit["zfs list -H -o name NASPool/x"] = 0 // NASPool/x exists
	for _, n := range []string{"NASPool/x_y", "NASPool/old"} {
		f.Commands["zfs list -H -o name "+n] = ""
		f.Exit["zfs list -H -o name "+n] = 1
	}
	create := func(name string) (string, *Result) {
		t.Helper()
		q := Request{Action: "create", Name: name, Encrypt: "keyfile"}
		pl, err := m.Plan(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		cmd := pl.Commands[len(pl.Commands)-1]
		f.Commands[cmd] = ""
		q.Revision = pl.Revision
		res, err := m.Apply(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		_, loc, _ := strings.Cut(cmd, "keylocation=file://")
		return strings.Fields(loc)[0], res
	}
	first, res := create("NASPool/x_y")
	if first != "/etc/packrat/keys/NASPool_x_y.key" || !res.OK {
		t.Fatalf("first = %s %+v", first, res)
	}
	key := f.Written[first]
	second, res := create("NASPool/x/y")
	if second != "/etc/packrat/keys/NASPool_x_y-2.key" || !res.OK {
		t.Fatalf("second = %s %+v", second, res)
	}
	if f.Written[first] != key || f.Written[second] == key {
		t.Error("the first dataset's key was replaced")
	}

	// NASPool/old was renamed; the renamed dataset still uses its key file
	// (the file itself isn't readable here, so only keylocation tells)
	f.Commands["zfs list -H -t filesystem,volume -o keylocation"] = "keylocations-renamed.txt"
	if p, _ := create("NASPool/old"); p != "/etc/packrat/keys/NASPool_old-2.key" {
		t.Errorf("reused name = %s", p)
	}

	// the write itself refuses to replace a key, whatever the planner did
	if err := f.WriteFile(first, []byte("new")); !errors.Is(err, os.ErrExist) || f.Written[first] != key {
		t.Errorf("overwrite = %v", err)
	}
}

// Destroying a shared dataset with files open: the plan names the share
// (and refuses until it stops) and everything that has files open.
func TestDestroySaysWhatUsesIt(t *testing.T) {
	m, f := setup()
	ctx := context.Background()
	f.Commands["zfs list -H -r -t filesystem,volume -o name,mountpoint,mounted NASPool/photos"] = "photos-mounts.txt"
	f.Commands["smbstatus --json"] = "smbstatus-open.json"
	f.Files = map[string]string{}
	root := t.TempDir()
	proc := func(pid, comm, cgroup string, links map[string]string) {
		d := filepath.Join(root, "proc", pid)
		os.MkdirAll(filepath.Join(d, "fd"), 0o755)
		os.WriteFile(filepath.Join(d, "comm"), []byte(comm+"\n"), 0o644)
		os.WriteFile(filepath.Join(d, "cgroup"), []byte("0::"+cgroup+"\n"), 0o644)
		os.WriteFile(filepath.Join(d, "status"), []byte("Uid:\t1000\t1000\t1000\t1000\n"), 0o644)
		for l, target := range links {
			os.Symlink(target, filepath.Join(d, l))
		}
	}
	id := strings.Repeat("ab", 32)
	proc("300", "rsync", "/system.slice/backup-photos.service", map[string]string{"cwd": "/NASPool/photos/2026"})
	proc("400", "immich", "/system.slice/docker-"+id+".scope", map[string]string{"cwd": "/", "fd/7": "/NASPool/photos/2026/a.jpg"})
	proc("500", "bash", "/user.slice/user-1000.slice/session-3.scope", map[string]string{"cwd": "/home/me"})
	proc("4100", "smbd", "/system.slice/smb.service", map[string]string{"cwd": "/NASPool/photos/2026"}) // named by smbstatus
	os.MkdirAll(filepath.Join(root, "var/lib/docker/containers", id), 0o755)
	os.WriteFile(filepath.Join(root, "var/lib/docker/containers", id, "config.v2.json"), []byte(`{"Name":"/immich_server","Config":{"Labels":{"com.docker.compose.project":"photos"}}}`), 0o644)
	m.ProcRoot = root
	m.Shares = func() (config.Shares, error) {
		return config.Shares{Shares: []config.Share{{Name: "photos", Path: "/NASPool/photos", Dataset: "NASPool/photos", SMB: config.SMBShare{On: true}}, {Name: "other", Path: "/NASPool/other"}}}, nil
	}
	pl, err := m.Plan(ctx, Request{Action: "destroy", Name: "NASPool/photos"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range pl.InUse {
		got = append(got, h.Kind+":"+h.Name)
	}
	want := []string{"share:photos", "smb:anna@192.168.1.42", "process:rsync", "container:immich_server"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("in use = %q", got)
	}
	if !strings.Contains(pl.InUse[3].Href, "stack=photos") || !strings.Contains(pl.InUse[2].Detail, "service backup-photos") || !strings.Contains(pl.InUse[1].Detail, "/NASPool/photos/2026") {
		t.Errorf("details = %+v", pl.InUse)
	}
	if !strings.Contains(pl.Blocked, "stop sharing it first") {
		t.Errorf("blocked = %q", pl.Blocked)
	}
	q := Request{Action: "destroy", Name: "NASPool/photos", Confirm: "NASPool/photos", Revision: pl.Revision}
	if _, err := m.Apply(ctx, q); err == nil || !strings.Contains(err.Error(), "stop sharing") {
		t.Errorf("destroy of a shared dataset = %v", err)
	}
	// the share stopped; zfs still says busy: the result says why
	m.Shares = func() (config.Shares, error) { return config.Shares{}, nil }
	f.Commands["zfs destroy -r NASPool/photos"] = ""
	f.Exit["zfs destroy -r NASPool/photos"] = 1
	f.Stderr = map[string]string{"zfs destroy -r NASPool/photos": "cannot unmount '/NASPool/photos/2026': pool or dataset is busy"}
	res, err := m.Apply(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || len(res.InUse) != 3 || !strings.Contains(res.Error, "in use by SMB client anna@192.168.1.42, process rsync, container immich_server") {
		t.Errorf("busy result = %+v", res)
	}
}

// #104: a share given by folder still blocks a destroy when the dataset
// is unmounted or locked; an unreadable share list blocks it too.
func TestDestroyBlockedByShareOnUnmountedDataset(t *testing.T) {
	m, f := setup()
	ctx := context.Background()
	f.Commands["zfs list -H -r -t filesystem,volume -o name,mountpoint,mounted NASPool/photos"] = "photos-unmounted.txt"
	f.Files = map[string]string{}
	m.ProcRoot = t.TempDir()
	m.Shares = func() (config.Shares, error) {
		return config.Shares{Shares: []config.Share{{Name: "pics", Path: "/NASPool/photos/2026", SMB: config.SMBShare{On: true}}}}, nil
	}
	pl, err := m.Plan(ctx, Request{Action: "destroy", Name: "NASPool/photos"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pl.Blocked, "pics") {
		t.Errorf("unmounted dataset with a share by folder: blocked = %q, in use = %+v", pl.Blocked, pl.InUse)
	}
	m.Shares = func() (config.Shares, error) { return config.Shares{}, errors.New("shares.toml: bad TOML") }
	if pl, _ = m.Plan(ctx, Request{Action: "destroy", Name: "NASPool/photos"}); !strings.Contains(pl.Blocked, "can't read its share list") {
		t.Errorf("unreadable share list: blocked = %q", pl.Blocked)
	}
}

// Destroying a dataset takes it out of the backup plans and sync jobs
// that use it (owner, 2026-12-07), and only once the destroy worked.
// Datasets that hold other computers' backups aren't destroyed or renamed
// here (Phase 24).
func TestComputersBlockDestroy(t *testing.T) {
	m, _ := setup()
	m.Store = &config.Store{Dir: t.TempDir()}
	if err := m.Store.UpdateComputers(func(c *config.Computers) error {
		*c = config.Computers{On: true, Pool: "NASPool", Dataset: "NASPool/photos", Port: 8210, List: []config.Computer{{Name: "robin-laptop", Space: "500G"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []Request{{Action: "destroy", Name: "NASPool/photos"}, {Action: "rename", Name: "NASPool/photos", NewName: "NASPool/pics"}} {
		if pl, err := m.Plan(context.Background(), q); err != nil || !strings.Contains(pl.Blocked, "robin-laptop") {
			t.Errorf("%s: %+v %v", q.Action, pl, err)
		}
	}
}

func TestDestroyUpdatesPlans(t *testing.T) {
	m, f := setup()
	ctx := context.Background()
	m.Store = &config.Store{Dir: t.TempDir()}

	f.Commands["zfs destroy -r NASPool/photos"] = ""
	m.Store.SaveBackups(config.Backups{ //nolint:errcheck
		Snapshots:   []config.SnapshotPlan{{Name: "hourly", Datasets: []string{"NASPool/photos", "NASPool/apps"}, Every: "hourly"}},
		Restic:      []config.ResticPlan{{Name: "cloud", Sources: []string{"/NASPool/photos/2026"}, Repo: config.Repo{Kind: "b2", Bucket: "b"}}},
		Replication: []config.ReplicationPlan{{Name: "vault", Datasets: []string{"NASPool/apps"}, Target: config.ReplTarget{Kind: "local", Dataset: "NASPool/photos/copies"}}},
	})
	m.Store.SaveSyncs(config.Syncs{Rsync: []config.RsyncJob{{Name: "laptop", Local: "/NASPool/photos/laptop"}, {Name: "keep", Local: "/NASPool/apps"}}}) //nolint:errcheck
	q := Request{Action: "destroy", Name: "NASPool/photos", Confirm: "NASPool/photos"}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(pl.Commands, "\n")
	for _, w := range []string{"~ /etc/packrat/backups.toml\n    ~ snapshot plan hourly: - NASPool/photos\n    - restic plan cloud", "- replication plan vault", "~ /etc/packrat/syncs.toml\n    - rsync job laptop"} {
		if !strings.Contains(all, w) {
			t.Errorf("missing %q in\n%s", w, all)
		}
	}
	// a failed destroy changes no plan
	f.Exit["zfs destroy -r NASPool/photos"] = 1
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q); err != nil || res.OK {
		t.Fatalf("failed destroy = %+v %v", res, err)
	}
	if b, _ := m.Store.Backups(); len(b.Restic) != 1 {
		t.Error("plans changed after a failed destroy")
	}
	delete(f.Exit, "zfs destroy -r NASPool/photos")
	if res, err := m.Apply(ctx, q); err != nil || !res.OK {
		t.Fatalf("destroy = %+v %v", res, err)
	}
	b, _ := m.Store.Backups()
	y, _ := m.Store.Syncs()
	if len(b.Snapshots) != 1 || strings.Join(b.Snapshots[0].Datasets, ",") != "NASPool/apps" || len(b.Restic) != 0 || len(b.Replication) != 0 || len(y.Rsync) != 1 || y.Rsync[0].Name != "keep" {
		t.Errorf("after: %+v %+v", b, y)
	}
}

// Renaming a dataset: the backup plans and sync jobs follow it; a child
// with a mountpoint of its own stays where it is (owner, 2026-12-07).
func TestRenameFollowsPlans(t *testing.T) {
	m, f := setup()
	ctx := context.Background()
	m.Store = &config.Store{Dir: t.TempDir()}
	f.Commands["zfs get -H -r -t filesystem -o name,value,source mountpoint NASPool/photos"] = "photos-mountpoint-sources.txt"
	f.Commands["zfs get -H -o value mountpoint NASPool"] = "naspool-mountpoint.txt"
	f.Commands["zfs rename NASPool/photos NASPool/pics"] = ""
	m.Store.SaveBackups(config.Backups{ //nolint:errcheck
		Snapshots:   []config.SnapshotPlan{{Name: "hourly", Datasets: []string{"NASPool/photos", "NASPool/apps"}, Every: "hourly"}},
		Restic:      []config.ResticPlan{{Name: "cloud", Sources: []string{"/NASPool/photos/2026", "/srv/raw/2026"}, Repo: config.Repo{Kind: "b2", Bucket: "b"}}},
		Replication: []config.ReplicationPlan{{Name: "vault", Datasets: []string{"NASPool/photos/2026"}, Target: config.ReplTarget{Kind: "ssh", Host: "b", User: "root", Dataset: "x/y"}}},
	})
	m.Store.SaveSyncs(config.Syncs{Rsync: []config.RsyncJob{{Name: "laptop", Local: "/NASPool/photos/laptop"}}}) //nolint:errcheck
	q := Request{Action: "rename", Name: "NASPool/photos", NewName: "NASPool/pics"}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(pl.Commands, "\n")
	for _, w := range []string{"snapshot plan hourly: NASPool/photos → NASPool/pics", "restic plan cloud: /NASPool/photos/2026 → /NASPool/pics/2026",
		"replication plan vault: NASPool/photos/2026 → NASPool/pics/2026", "sync job laptop: /NASPool/photos/laptop → /NASPool/pics/laptop"} {
		if !strings.Contains(all, w) {
			t.Errorf("missing %q in\n%s", w, all)
		}
	}
	if strings.Contains(all, "/srv/raw") {
		t.Errorf("a folder with its own mountpoint moved:\n%s", all)
	}
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q); err != nil || !res.OK {
		t.Fatalf("rename = %+v %v", res, err)
	}
	b, _ := m.Store.Backups()
	y, _ := m.Store.Syncs()
	if b.Snapshots[0].Datasets[0] != "NASPool/pics" || strings.Join(b.Restic[0].Sources, ",") != "/NASPool/pics/2026,/srv/raw/2026" || b.Replication[0].Datasets[0] != "NASPool/pics/2026" || y.Rsync[0].Local != "/NASPool/pics/laptop" {
		t.Errorf("after: %+v %+v", b, y)
	}
}

// #249: a destroy review is of that dataset: one destroyed and made again
// under the same name (same size, same snapshot summary) is another.
func TestDestroyReviewBindsDataset(t *testing.T) {
	m, f := setup()
	q := Request{Action: "destroy", Name: "NASPool/photos"}
	pl, err := m.Plan(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	f.Commands["zfs list -Hp -t filesystem,volume,snapshot -r -o name,used,creation,guid NASPool/photos"] = "photos-loss-recreated.txt"
	pl2, err := m.Plan(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if pl.Revision == pl2.Revision {
		t.Fatal("a recreated dataset got the same destroy revision")
	}
}

// #455: even a replacement with the same name and creation second is new.
func TestDestroySnapshotReplacement(t *testing.T) {
	m, f := setup()
	q := Request{Action: "destroy", Name: "NASPool/photos", Confirm: "NASPool/photos"}
	p, err := m.Plan(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = p.Revision
	f.Commands["zfs list -Hp -t filesystem,volume,snapshot -r -o name,used,creation,guid NASPool/photos"] = "photos-loss-replaced.txt"
	if _, err = m.Apply(t.Context(), q); !errors.Is(err, ErrStale) {
		t.Fatalf("replacement: %v", err)
	}
}

func TestDestroyMounts(t *testing.T) {
	m, f := setup()
	m.Store = &config.Store{Dir: t.TempDir()}
	const list = "zfs list -H -r -t filesystem,volume -o name,mountpoint,mounted NASPool/photos"
	q := Request{Action: "destroy", Name: "NASPool/photos", Confirm: "NASPool/photos"}
	if err := m.Store.SaveSyncs(config.Syncs{Rsync: []config.RsyncJob{{Name: "unrelated", Local: "/NASPool/family/other"}, {Name: "affected", Local: "/NASPool/family photos/album"}}}); err != nil {
		t.Fatal(err)
	}
	f.Commands[list] = "photos-mountpoints.txt"
	m.ProcRoot = t.TempDir()
	p, err := m.Plan(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	commands := strings.Join(p.Commands, "\n")
	if !strings.Contains(commands, "- rsync job affected") || strings.Contains(commands, "unrelated") {
		t.Fatal(commands)
	}
	q.Revision = p.Revision
	m.Shares = func() (config.Shares, error) {
		return config.Shares{Shares: []config.Share{{Name: "pics", Path: "/NASPool/family photos/album"}}}, nil
	}
	f.Exit[list] = 1
	if _, err = m.Apply(t.Context(), q); err == nil || !strings.Contains(err.Error(), "mount points") {
		t.Fatalf("failed lookup: %v", err)
	}
	f.Exit[list] = 0
	f.Commands[list] = ""
	if _, err = m.Plan(t.Context(), q); err == nil {
		t.Fatal("accepted an empty mount list")
	}
}

// #456: a rename whose mount points can't be read says so; it doesn't look
// like nothing uses the dataset.
func TestRenameUnreadMounts(t *testing.T) {
	m, f := setup()
	f.Exit["zfs list -H -r -t filesystem,volume -o name,mountpoint,mounted NASPool/photos"] = 1
	pl, err := m.Plan(t.Context(), Request{Action: "rename", Name: "NASPool/photos", NewName: "NASPool/pictures"})
	if err != nil || !strings.Contains(strings.Join(pl.Warnings, "\n"), "can't check what uses it") {
		t.Fatalf("%v %+v", err, pl)
	}
}
