package docker

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/platform"
	"packrat/internal/storage"
	"packrat/internal/sys"
)

func createSetup(t *testing.T) (*Manager, func() *inventory.Inventory) {
	m, f := setup(t)
	inv, _ := m.Inventory(context.Background())
	for i := range inv.Pools {
		inv.Pools[i].Imported = true
	}
	f.Commands["docker compose -p jelly --project-directory /NASPool/apps/jelly -f - config --format json"] = "config-new.json"
	f.Commands["docker compose -p jelly --project-directory /NASPool/apps/jelly --env-file /run/packrat/stack-check.env -f - config --format json"] = "config-new.json"
	f.OK = append(f.OK, "zfs create", "mkdir ", "docker compose -p jelly -f", "firewall-cmd")
	return m, func() *inventory.Inventory { return inv }
}

const jellyCompose = "services:\n  jelly:\n    image: jellyfin/jellyfin:10.10\n"

func TestCreateStack(t *testing.T) {
	m, _ := createSetup(t)
	ctx := context.Background()
	q := Request{Action: "create", Name: "jelly", Dir: "/NASPool/apps/jelly", NewDataset: "NASPool/apps/jelly", Compose: jellyCompose, Env: "TZ=UTC"}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(pl.Commands, "\n")
	for _, w := range []string{"zfs create", "NASPool/apps/jelly   (a new dataset", "~ /NASPool/apps/jelly/compose.yaml", "~ /NASPool/apps/jelly/.env", "~ /etc/packrat/stacks.toml", "docker compose -p jelly -f /NASPool/apps/jelly/compose.yaml up -d"} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in\n%s", w, got)
		}
	}
	if strings.Contains(got, "mkdir -p /NASPool/apps/jelly\n") {
		t.Errorf("the new dataset is the folder: no mkdir\n%s", got)
	}
	// recorded before it starts
	if strings.Index(got, "stacks.toml") > strings.Index(got, "up -d") {
		t.Errorf("the record must come before up -d:\n%s", got)
	}
	ws := strings.Join(pl.Warnings, " ")
	if pl.Check == nil || len(pl.Check.Services) != 1 || pl.Check.Services[0].Ports[0] != "8096→8096" || !strings.Contains(ws, "SnapRAID") || !strings.Contains(ws, "Docker's socket") {
		t.Errorf("check: %+v · %s", pl.Check, ws)
	}
	for _, mt := range pl.Check.Mounts {
		if mt.Host == "/NASPool/apps/jelly/config" && !strings.Contains(mt.Where, "(new)") {
			t.Errorf("./config lands in the new dataset: %+v", mt)
		}
	}
	// apply: files written, the stack managed
	q.Revision = pl.Revision
	res, err := m.Apply(ctx, q, "")
	if err != nil || !res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	rec, _ := m.Store.Stacks()
	if len(rec.Stacks) == 0 || rec.Stacks[len(rec.Stacks)-1].Name != "jelly" {
		t.Errorf("not recorded: %+v", rec)
	}
	// a reviewed revision doesn't apply to another stack
	if _, err := m.Apply(ctx, Request{Action: "create", Name: "jelly2", Dir: "/NASPool/apps/jelly2", Compose: jellyCompose, Revision: pl.Revision}, ""); err == nil {
		t.Error("an old revision was accepted for another stack")
	}
}

func TestCreateRefuses(t *testing.T) {
	m, _ := createSetup(t)
	ctx := context.Background()
	for _, c := range []struct {
		q    Request
		want string
	}{
		{Request{Name: "jelly", Dir: "/opt/jelly", Compose: jellyCompose}, "isn't on a pool or a single disk"},
		{Request{Name: "jelly", Dir: "/NASPool", Compose: jellyCompose}, "not the top of it"},
		{Request{Name: "Jelly!", Dir: "/NASPool/apps/x", Compose: jellyCompose}, "isn't a stack name"},
		{Request{Name: "jelly", Dir: "/NASPool/apps/jelly"}, "give the compose file"},
		{Request{Name: "jelly", Dir: "/NASPool/apps/other", NewDataset: "NASPool/apps/jelly", Compose: jellyCompose}, "must be in the new dataset"},
		{Request{Name: "jelly", Dir: "/NASPool/apps/jelly", NewDataset: "NASPool/apps", Compose: jellyCompose}, "exists already"},
		{Request{Name: "jelly", Dir: "/NASPool/apps/jelly", Compose: jellyCompose, Env: "not a pair"}, ".env line 1"},
		{Request{Name: "dozzle", Dir: "/NASPool/apps/d2", Compose: jellyCompose}, "exists already"},
	} {
		c.q.Action = "create"
		if _, err := m.Plan(ctx, c.q); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.q, err, c.want)
		}
	}
}

func TestTemplateCompose(t *testing.T) {
	c, err := TemplateCompose("dockge", 5002, "/NASPool/apps/stacks")
	if err != nil || !strings.Contains(c, "louislam/dockge:1") || !strings.Contains(c, `"5002:5001"`) || !strings.Contains(c, "DOCKGE_STACKS_DIR=/NASPool/apps/stacks") || !strings.Contains(c, "/NASPool/apps/stacks:/NASPool/apps/stacks") {
		t.Errorf("dockge:\n%s %v", c, err)
	}
	if c, _ := TemplateCompose("dockhand", 0, ""); !strings.Contains(c, "fnsys/dockhand:latest") || !strings.Contains(c, `"3000:3000"`) || strings.Contains(c, "DOCKGE") {
		t.Errorf("dockhand:\n%s", c)
	}
}

func TestWebPorts(t *testing.T) {
	got := webPorts("0.0.0.0:8082->8080/tcp, [::]:8082->8080/tcp, 127.0.0.1:9000->9000/tcp, 0.0.0.0:8443->443/tcp, 0.0.0.0:53->53/udp, 9001/tcp")
	if len(got) != 2 || got[0] != (Web{8082, "http"}) || got[1] != (Web{8443, "https"}) {
		t.Errorf("%+v", got)
	}
}

// The check resolves variables from the .env given, as the started stack
// will, and the values don't stay behind (#134).
func TestCreateChecksWithEnv(t *testing.T) {
	m, _ := createSetup(t)
	f := m.Host.(*sys.Fake)
	q := Request{Action: "create", Name: "jelly", Dir: "/NASPool/apps/jelly", Compose: jellyCompose, Env: "TAG=10.10\nPASS=secret"}
	if _, err := m.Plan(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	calls := strings.Join(f.Calls, "\n")
	check := "docker compose -p jelly --project-directory /NASPool/apps/jelly --env-file /run/packrat/stack-check.env -f - config --format json"
	w := strings.Index(calls, "write /run/packrat/stack-check.env")
	c := strings.Index(calls, check)
	if w < 0 || c < 0 || w > c || strings.LastIndex(calls, "write /run/packrat/stack-check.env") < c {
		t.Errorf("written before the check and emptied after:\n%s", calls)
	}
	if got, ok := f.Written["/run/packrat/stack-check.env"]; !ok || got != "" {
		t.Errorf("the values stayed behind: %q", got)
	}
	// without a .env, the check is as before
	f.Calls = nil
	q.Env = ""
	if _, err := m.Plan(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(f.Calls, "\n"), "--env-file") {
		t.Error("an --env-file without a .env")
	}
	// read-only mode: no file can be written, so the check runs without it and says so
	f.ReadOnly = true
	q.Env = "TAG=10.10"
	pl, err := m.Plan(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(pl.Notes, " "), "without the .env values") {
		t.Errorf("read-only: %v", pl.Notes)
	}
}

// #143: in managing mode, a .env that can't be staged for the check stops
// the plan (and so Apply): the stack never starts with values the review
// didn't use. Read-only mode still previews without them.
func TestCreateEnvStagingFails(t *testing.T) {
	m, _ := createSetup(t)
	f := m.Host.(*sys.Fake)
	f.Commands["docker compose -p jelly --project-directory /NASPool/apps/jelly -f - config --format json"] = "config-new.json"
	q := Request{Action: "create", Name: "jelly", Dir: "/NASPool/apps/jelly", Compose: jellyCompose, Env: "TAG=10.10"}
	f.WriteErr = map[string]error{"/run/packrat/stack-check.env": errors.New("no space left on device")}
	if _, err := m.Plan(context.Background(), q); err == nil || !strings.Contains(err.Error(), "no space left") {
		t.Errorf("plan: %v", err)
	}
	if _, err := m.Apply(context.Background(), q, ""); err == nil {
		t.Error("apply went ahead")
	}
	f.WriteErr = map[string]error{"/run/packrat/stack-check.env": &sys.ErrNotAllowed{Cmd: "write /run/packrat/stack-check.env (read-only mode)"}}
	pl, err := m.Plan(context.Background(), q)
	if err != nil || !strings.Contains(strings.Join(pl.Notes, " "), "read-only mode") {
		t.Errorf("read-only preview: %v %+v", err, pl)
	}
}

// With ufw as the firewall (Debian), Open port on the LAN adds no rule:
// Docker publishes ports past ufw's rules, and the plan says so rather
// than claiming no firewall runs.
func TestCreateOpenPortWithUfw(t *testing.T) {
	m, _ := createSetup(t)
	f := m.Host.(*sys.Fake)
	m.Platform = platform.Info{Family: platform.FamilyDebian}
	f.ModTimes["/usr/sbin/ufw"] = time.Time{}
	f.Commands["ufw status"] = "ufw-status.txt"
	pl, err := m.Plan(context.Background(), Request{Action: "create", Name: "jelly", Dir: "/NASPool/apps/jelly", NewDataset: "NASPool/apps/jelly", Compose: jellyCompose, OpenPort: true, Port: 8096})
	if err != nil {
		t.Fatal(err)
	}
	notes := strings.Join(pl.Notes, " ")
	if !strings.Contains(notes, "Docker publishes container ports past ufw's rules, so 8096/tcp is reachable already") || strings.Contains(notes, "firewalld isn't running") {
		t.Errorf("notes = %s", notes)
	}
	if got := strings.Join(pl.Commands, "\n"); strings.Contains(got, "ufw ") || strings.Contains(got, "firewall-cmd") {
		t.Errorf("a firewall rule was planned:\n%s", got)
	}
}

// A stack on a disk mounted on its own (owner, 2026-12-22): allowed with
// warnings, never on exFAT, a read-only mount or the top of the disk.
func TestCreateOnASingleDisk(t *testing.T) {
	m, inv := createSetup(t)
	f := m.Host.(*sys.Fake)
	ctx := context.Background()
	inv().Disks = append(inv().Disks,
		disks.Disk{Name: "sdy", Usage: &disks.Usage{Engine: "filesystem"}, Partitions: []disks.Partition{{FSType: "xfs", Mountpoints: []string{"/mnt/disk/scratch"}}}},
		disks.Disk{Name: "sdz", Usage: &disks.Usage{Engine: "filesystem"}, Partitions: []disks.Partition{{FSType: "exfat", Mountpoints: []string{"/mnt/disk/travel"}}}})
	f.Commands["docker compose -p jelly --project-directory /mnt/disk/scratch/jelly -f - config --format json"] = "config-new.json"
	plan := func(dir string) (*Plan, error) {
		return m.Plan(ctx, Request{Action: "create", Name: "jelly", Dir: dir, Compose: jellyCompose})
	}
	for _, c := range []struct{ fstab, want string }{
		{"fstab-disk-early", "may start before"},
		{"fstab-disk-ordered", "Keep the disk connected"},
		{"fstab-disk-none", "isn't in /etc/fstab"},
	} {
		f.Files["/etc/fstab"] = c.fstab
		pl, err := plan("/mnt/disk/scratch/jelly")
		if err != nil {
			t.Fatal(err)
		}
		if ws := strings.Join(pl.Warnings, "\n"); !strings.Contains(ws, "no redundancy") || !strings.Contains(ws, c.want) {
			t.Errorf("%s: %s", c.fstab, ws)
		}
	}
	f.Commands["findmnt -n -o OPTIONS -T /mnt/disk/scratch"] = "findmnt-ro.txt"
	for dir, want := range map[string]string{"/mnt/disk/scratch/jelly": "read-only", "/mnt/disk/travel/jelly": "exFAT", "/var/lib/jelly": "isn't on a pool or a single disk"} {
		if _, err := plan(dir); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", dir, err)
		}
	}
	delete(f.Commands, "findmnt -n -o OPTIONS -T /mnt/disk/scratch")
	if _, err := plan("/mnt/disk/scratch"); !errors.Is(err, ErrInput) {
		t.Errorf("the top of the disk: %v", err)
	}
}

// A new stack that doesn't start can be created again from the same
// dialog, with its files fixed; a stack that started can't.
func TestCreateAgainAfterFailedStart(t *testing.T) {
	m, _ := createSetup(t)
	f := m.Host.(*sys.Fake)
	ctx := context.Background()
	const up = "docker compose -p jelly -f /NASPool/apps/jelly/compose.yaml up -d"
	f.Commands[up] = ""
	f.Exit = map[string]int{up: 1}
	f.Stderr = map[string]string{up: "port is already allocated"}
	apply := func(q Request) (*Plan, *Result) {
		t.Helper()
		pl, err := m.Plan(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		q.Revision = pl.Revision
		res, err := m.Apply(ctx, q, "")
		if err != nil {
			t.Fatal(err)
		}
		return pl, res
	}
	q := Request{Action: "create", Name: "jelly", Dir: "/NASPool/apps/jelly", NewDataset: "NASPool/apps/jelly", Compose: jellyCompose, Env: "TZ=UTC"}
	if _, res := apply(q); res.OK || !strings.Contains(res.Error, "create it again") {
		t.Fatalf("the start should fail: %+v", res)
	}
	// the dataset and its files are there now
	inv, _ := m.Inventory(ctx)
	for i := range inv.Pools {
		if inv.Pools[i].Name == "NASPool" {
			inv.Pools[i].Datasets = append(inv.Pools[i].Datasets, storage.Dataset{Name: "NASPool/apps/jelly", Mountpoint: "/NASPool/apps/jelly"})
		}
	}
	f.ModTimes["/NASPool/apps/jelly"] = time.Time{}
	f.Globs["/NASPool/apps/jelly/*"] = []string{"/NASPool/apps/jelly/compose.yaml"}

	other := q
	other.Dir, other.NewDataset = "/NASPool/apps/other", ""
	if _, err := m.Plan(ctx, other); err == nil || !strings.Contains(err.Error(), "keep that folder") {
		t.Errorf("another folder: %v", err)
	}
	// still failing, with nothing changed (a port to free elsewhere)
	if _, res := apply(q); res.OK {
		t.Fatal("still no start")
	}
	// files changed by someone else are never saved over
	file := "/NASPool/apps/jelly/compose.yaml"
	was := f.Written[file]
	f.Written[file] = "services: {}\n"
	if _, err := m.Plan(ctx, q); err == nil || !strings.Contains(err.Error(), "changed since") {
		t.Errorf("changed on disk: %v", err)
	}
	f.Written[file] = was

	// fixed: it starts, once in the record, and the .env taken out is empty
	f.Exit = nil
	q.Compose, q.Env = jellyCompose+"    ports: [\"8097:8096\"]\n", ""
	pl, res := apply(q)
	if !res.OK {
		t.Fatalf("the second try: %+v", res)
	}
	if got := strings.Join(pl.Commands, "\n"); strings.Contains(got, "zfs create") || strings.Contains(got, "mkdir") || !strings.Contains(got, up) {
		t.Errorf("plan:\n%s", got)
	}
	if f.Written[file] != q.Compose || f.Written["/NASPool/apps/jelly/.env"] != "" {
		t.Errorf("files: %q %q", f.Written[file], f.Written["/NASPool/apps/jelly/.env"])
	}
	rec, _ := m.Store.Stacks()
	n := 0
	for _, s := range rec.Stacks {
		if s.Name == "jelly" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("recorded %d times", n)
	}
	// it started: no longer New stack's to replace
	if _, err := m.Plan(ctx, q); err == nil || !strings.Contains(err.Error(), "already manages a stack called jelly") {
		t.Errorf("after it started: %v", err)
	}
}

// Once anything else is done with a stack that didn't start, create leaves it alone.
func TestCreateAgainEndsWithAnotherAction(t *testing.T) {
	m, _ := createSetup(t)
	f := m.Host.(*sys.Fake)
	ctx := context.Background()
	const up = "docker compose -p jelly -f /NASPool/apps/jelly/compose.yaml up -d"
	f.Commands[up], f.Exit = "", map[string]int{up: 1}
	q := Request{Action: "create", Name: "jelly", Dir: "/NASPool/apps/jelly", Compose: jellyCompose}
	for _, r := range []Request{q, {Action: "start", Name: "jelly"}} {
		pl, err := m.Plan(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		r.Revision = pl.Revision
		if res, err := m.Apply(ctx, r, ""); err != nil || res.OK {
			t.Fatalf("%s: %v %+v", r.Action, err, res)
		}
	}
	if _, err := m.Plan(ctx, q); err == nil || !strings.Contains(err.Error(), "already manages") {
		t.Errorf("after a start: %v", err)
	}
}

// A new stack at the top of an empty dataset, as a move has it.
func TestCreateAtTheTopOfADataset(t *testing.T) {
	ctx := context.Background()
	m, _ := createSetup(t)
	f := m.Host.(*sys.Fake)
	f.Commands["docker compose -p jelly --project-directory /NASPool/apps -f - config --format json"] = f.Commands["docker compose -p jelly --project-directory /NASPool/apps/jelly -f - config --format json"]
	q := Request{Action: "create", Name: "jelly", Dir: "/NASPool/apps", Compose: jellyCompose}
	f.ModTimes["/NASPool/apps"] = time.Now()
	if err := m.Store.SaveShares(config.Shares{Shares: []config.Share{{Name: "apps", Path: "/NASPool/apps"}}}); err != nil {
		t.Fatal(err)
	}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if w := strings.Join(pl.Warnings, " "); !strings.Contains(w, "The share apps is this folder") || strings.Contains(w, "during the move") {
		t.Errorf("warnings: %s", w)
	}
	f.Globs["/NASPool/apps/*"] = []string{"/NASPool/apps/.keep"}
	if _, err := m.Plan(ctx, q); err == nil || !strings.Contains(err.Error(), "such as /NASPool/apps/jelly") {
		t.Errorf("not empty: %v", err)
	}
}
