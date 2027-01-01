package docker

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"packrat/internal/composepath"
	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/registry"
	"packrat/internal/tz"
)

// Updating a stack as a job, and going back to the images from before
// (Phase 17 part 2, owner 2026-12-25; design canvas/docker-updates). The
// pull and the start run in units (internal/jobs); what is kept in between
// is here.

const (
	stacksKey = "docker.stacks"
	// keepSnaps: snapshots from before updates kept per stack (Q47).
	keepSnaps = 3
	// upFor is how long the containers are watched; upMost how long one
	// that is still starting may take.
	upFor, upMost = 2 * time.Minute, 10 * time.Minute
)

// past is what's remembered of a stack's updates, in KV.
type past struct {
	At  time.Time `json:"at"`
	Job int64     `json:"job"`
	// State: updating, ok, failed, or back (it runs the images from before).
	State   string   `json:"state"`
	Trouble string   `json:"trouble,omitempty"`
	Rest    string   `json:"rest,omitempty"`
	Log     []string `json:"log,omitempty"`
	// Auto: it was an automatic update; Left why Packrat didn't go back
	// after it. Undo: Job was going back. Failed is the update an
	// automatic way back came after.
	Auto   bool   `json:"auto,omitempty"`
	Left   string `json:"left,omitempty"`
	Undo   bool   `json:"undo,omitempty"`
	Failed int64  `json:"failed,omitempty"`
	// New are the digests of the images the last update brought, by name:
	// after one that failed or was taken back, an automatic update doesn't
	// bring them again.
	New map[string][]string `json:"new,omitempty"`
	// Old are the images to go back to, Ran the services that ran then.
	Old []oldImage `json:"old,omitempty"`
	Ran []string   `json:"ran,omitempty"`
	// Stale go at the next update that comes up.
	Stale []string `json:"stale,omitempty"`
	// Snaps are the snapshots Packrat took before updates, oldest first.
	Snaps []snap `json:"snaps,omitempty"`
}

type oldImage struct {
	Name     string   `json:"name"` // as the compose file has it
	ID       string   `json:"id"`
	Services []string `json:"services"`
}

// snap is a dataset's or subvolume's snapshot.
type snap struct {
	Name string `json:"name"` // tank/apps/x@packrat-update-…, or a Btrfs snapshot's folder
	Kind string `json:"kind"` // zfs, btrfs
	Of   string `json:"of"`   // the dataset, or the subvolume's folder
}

// UpdatePlan is an update's review (Plan.Update).
type UpdatePlan struct {
	Changes []string `json:"changes"` // containers whose image has a newer build
	Images  []string `json:"images"`  // those images
	Stays   []string `json:"stays"`   // the others
	Stopped bool     `json:"stopped,omitempty"`
	// Snapshot is the dataset or subvolume a snapshot is taken of first;
	// NotIn what the stack writes elsewhere. NoSnapshot says why there's none.
	Snapshot   string   `json:"snapshot,omitempty"`
	NotIn      []string `json:"not_in,omitempty"`
	NoSnapshot string   `json:"no_snapshot,omitempty"`
	Database   bool     `json:"database,omitempty"`
	NoBack     string   `json:"no_back,omitempty"` // why it can't go back afterwards
}

// Updated is a stack's last update, on its page.
type Updated struct {
	At    time.Time `json:"at"`
	Job   int64     `json:"job"`
	State string    `json:"state"` // ok, failed, back
	// Trouble: what's wrong after a failed update, with the last lines the
	// container wrote. Seen: someone dismissed it.
	Trouble string   `json:"trouble,omitempty"`
	Rest    string   `json:"rest,omitempty"`
	Log     []string `json:"log,omitempty"`
	Seen    bool     `json:"seen,omitempty"`
	// Auto: it was an automatic update. With state back, Packrat went back
	// by itself: Job is the update, and Trouble what was wrong. Left: why
	// it didn't. Undo: what failed was going back.
	Auto bool   `json:"auto,omitempty"`
	Left string `json:"left,omitempty"`
	Undo bool   `json:"undo,omitempty"`
	// Back: the images it can go back to.
	Back      []string `json:"back,omitempty"`
	Snapshots int      `json:"snapshots"`
	Snapshot  string   `json:"snapshot,omitempty"` // the newest
}

func (m *Manager) pasts() map[string]*past {
	out := map[string]*past{}
	if m.KV != nil {
		if s, err := m.KV.Value(stacksKey); err == nil && s != "" {
			_ = json.Unmarshal([]byte(s), &out)
		}
	}
	return out
}

// setPast changes what is remembered of one stack; f returns nil to forget it.
func (m *Manager) setPast(name string, f func(*past) *past) error {
	if m.KV == nil {
		return errors.New("there's nowhere to keep the images from before")
	}
	m.pastMu.Lock()
	defer m.pastMu.Unlock()
	all := m.pasts()
	p := all[name]
	if p == nil {
		p = &past{}
	}
	if p = f(p); p == nil {
		delete(all, name)
	} else {
		all[name] = p
	}
	b, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return m.KV.SetValue(stacksKey, string(b))
}

func (m *Manager) forgetPast(name string) {
	if m.KV != nil && m.pasts()[name] != nil {
		if err := m.setPast(name, func(*past) *past { return nil }); err != nil {
			slog.Warn("docker: forgetting a stack's updates", "err", err)
		}
	}
}

// databases are images that keep a database, by the last part of the name.
var databases = []string{"postgres", "postgresql", "postgis", "pgvector", "timescaledb", "pgvecto-rs", "mysql", "mariadb", "percona", "mongo", "mongodb", "couchdb",
	"influxdb", "clickhouse-server", "cassandra", "elasticsearch", "opensearch", "neo4j", "cockroach", "mssql-server", "server-mssql", "rethinkdb", "arangodb"}

// isDatabase recognizes the usual databases by image name (Q49).
func isDatabase(image string) bool {
	image, _, _ = strings.Cut(image, "@")
	b := path.Base(image)
	b, _, _ = strings.Cut(b, ":")
	return slices.Contains(databases, strings.ToLower(b))
}

// one reads a managed stack: its containers and compose file, without the
// other stacks'.
func (m *Manager) one(ctx context.Context, r config.Stack) (*Stack, *composeConfig, string, error) {
	s := &Stack{Name: r.Name, Dir: r.Dir, Files: r.Files, Managed: true, Mounts: []Mount{}, Devices: []Device{}, Warnings: []string{}}
	ctrs, err := m.listContainers(ctx, false, false)
	if err != nil {
		return nil, nil, "", err
	}
	s.Containers = ctrs[r.Name]
	for _, c := range s.Containers {
		if c.State == "running" {
			s.Running++
		}
	}
	out, err := m.Host.Run(ctx, "docker", s.args("config", "--format", "json")...)
	if err != nil {
		return nil, nil, "", inputErr("%s's compose file can't be read: %s", r.Name, strings.TrimSpace(err.Error()))
	}
	var cfg composeConfig
	if err := json.Unmarshal(out, &cfg); err != nil {
		return nil, nil, "", fmt.Errorf("reading the compose config: %w", err)
	}
	placeConfig(&cfg, s, m.locator(ctx, ""))
	// the resolved file, passwords included: only its hash is kept
	return s, &cfg, composepath.Hash(out), nil
}

// pullsAgain names the services whose pull_policy fetches the newest image
// at each start: they can't be held on an older one.
func pullsAgain(cfg *composeConfig) []string {
	var out []string
	for n, sv := range cfg.Services {
		if !slices.Contains([]string{"", "missing", "if_not_present", "never"}, sv.PullPolicy) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

func noBack(cfg *composeConfig) string {
	n := pullsAgain(cfg)
	if len(n) == 0 {
		return ""
	}
	return "the compose file has pull_policy set for " + strings.Join(n, ", ") + ", so each start fetches the newest image again"
}

func hasDatabase(cfg *composeConfig) bool {
	for _, sv := range cfg.Services {
		if isDatabase(sv.Image) {
			return true
		}
	}
	return false
}

// snapshotOf finds the dataset or subvolume that is the stack's folder.
func (m *Manager) snapshotOf(ctx context.Context, dir string) (snap, string) {
	if m.Inventory != nil {
		if inv, err := m.Inventory(ctx); err == nil {
			for _, p := range inv.Pools {
				for _, d := range p.Datasets {
					if d.Mountpoint == dir && d.Type != "volume" && strings.Contains(d.Name, "/") {
						return snap{Kind: "zfs", Of: d.Name}, ""
					}
				}
			}
		}
	}
	if m.Subvolume != nil && m.Subvolume(ctx, dir) != "" {
		return snap{Kind: "btrfs", Of: dir}, ""
	}
	return snap{}, "its folder isn't a dataset or subvolume of its own"
}

// outside lists what the stack writes that a snapshot of its folder doesn't
// hold.
func (m *Manager) outside(ctx context.Context, s *Stack, dir string) []string {
	var out []string
	where := m.locator(ctx, "")
	in, _ := where(dir)
	for _, mt := range s.Mounts {
		h := mt.Host
		switch {
		case mt.ReadOnly:
			continue
		case mt.Kind == "volume":
			h = "the Docker volume " + mt.Host
		case systemPath(mt.Host):
			continue
		case under(mt.Host, dir):
			if w, _ := where(mt.Host); w == in {
				continue
			}
		}
		if !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	return out
}

const updateSnap = "packrat-update-"

func (sn snap) cmd(stamp string) [][]string {
	if sn.Kind == "zfs" {
		return [][]string{{"zfs", "snapshot", sn.Of + "@" + updateSnap + stamp}}
	}
	d := path.Dir(sn.Name)
	return [][]string{{"mkdir", "-p", d}, {"btrfs", "subvolume", "snapshot", "-r", sn.Of, d + "/" + updateSnap + stamp}}
}

func (m *Manager) stackRecord(rec config.Stacks, name string) (config.Stack, error) {
	i := slices.IndexFunc(rec.Stacks, func(s config.Stack) bool { return s.Name == name })
	if i < 0 {
		return config.Stack{}, inputErr("Packrat doesn't manage %s yet: adopt it first (pkr stack adopt %s)", name, name)
	}
	if len(rec.Stacks[i].Files) == 0 {
		return config.Stack{}, inputErr("%s has no compose file on record", name)
	}
	return rec.Stacks[i], nil
}

// planUpdate: Update stack. The revision holds the resolved compose file and
// the commands, not which images are newer: those are the registry's.
func (m *Manager) planUpdate(ctx context.Context, q Request, pl *Plan, rec config.Stacks) error {
	r, err := m.stackRecord(rec, q.Name)
	if err != nil {
		return err
	}
	s, cfg, hash, err := m.one(ctx, r)
	if err != nil {
		return err
	}
	dir := path.Dir(r.Files[0])
	up := &UpdatePlan{Changes: []string{}, Images: []string{}, Stays: []string{}, Stopped: s.Running == 0}
	pl.Update = up
	m.markStack(ctx, s)
	for _, c := range s.Containers {
		if c.Update == "newer" {
			up.Changes = append(up.Changes, c.Name)
			if !slices.Contains(up.Images, c.Image) {
				up.Images = append(up.Images, c.Image)
			}
		} else {
			up.Stays = append(up.Stays, c.Name)
		}
	}
	up.Database, up.NoBack = hasDatabase(cfg), noBack(cfg)
	sn, why := m.snapshotOf(ctx, dir)
	up.NoSnapshot = why
	swap := jobs.Step{Kind: "stack-swap", Label: "Keep the previous images", Pool: q.Name}
	if sn.Of != "" {
		up.Snapshot, up.NotIn = sn.Of, m.outside(ctx, s, dir)
		sn.Name = m.btrfsSnapDir(ctx, sn)
		cmds := sn.cmd("<date>-<time>")
		swap.New = strings.Join(cmds[len(cmds)-1], " ")
	}
	docker := func(rest ...string) []string { return append([]string{"docker"}, s.args(rest...)...) }
	start := docker("up", "-d")
	if m.leftovers(ctx, pl, r, "Updating", func() ([]string, error) { return m.services(ctx, r) }) {
		start = append(start, removeOrphans)
	}
	pl.job = &jobs.DiskJob{Task: jobs.UpdateStack, Title: "Update " + q.Name, Disks: []string{jobs.StackLock(q.Name), jobs.StackFolder(dir), jobs.StackUpdates}, Steps: []jobs.Step{
		reviewStep(),
		{Kind: "unit", Label: "Download the images", Cmd: docker("pull")},
		swap,
		{Kind: "unit", Label: "Start the new containers", Cmd: start},
		{Kind: "stack-watch", Label: "Watch the containers", Pool: q.Name},
		{Kind: "stack-updated", Label: "Clean up", Pool: q.Name},
	}}
	pl.show()
	pl.content = hash
	pl.Pkr = "pkr stack redeploy " + q.Name
	pl.Notes = append(pl.Notes, "It runs as a job. Afterwards Packrat watches the containers for two minutes, and keeps the old images so you can go back. Data in volumes and folders stays.")
	if up.Stopped && len(s.Containers) > 0 {
		pl.Notes = append(pl.Notes, "The stack is stopped: updating starts it.")
	}
	if up.Database {
		pl.Warnings = append(pl.Warnings, q.Name+" has a database. A new version may upgrade its data when it starts, and the older version may not run on that data afterwards.")
	}
	if up.NoBack != "" {
		pl.Warnings = append(pl.Warnings, "Packrat can't go back to the previous images afterwards: "+up.NoBack+".")
	}
	return nil
}

// show lists the steps that change something as the plan's commands.
func (pl *Plan) show() {
	for _, st := range pl.job.Steps {
		if st.Kind == "unit" || st.Kind == "run" || st.Kind == "stack-swap" && st.New != "" {
			pl.Commands = append(pl.Commands, st.Text())
		}
	}
}

// btrfsSnapDir is a name in the folder a subvolume's snapshots go in.
func (m *Manager) btrfsSnapDir(ctx context.Context, sn snap) string {
	if sn.Kind != "btrfs" {
		return ""
	}
	mnt := m.Subvolume(ctx, sn.Of)
	return mnt + "/.snapshots/" + strings.TrimPrefix(sn.Of, mnt+"/") + "/x"
}

// planRollback: Go back to the previous images.
func (m *Manager) planRollback(ctx context.Context, q Request, pl *Plan, rec config.Stacks) error {
	r, err := m.stackRecord(rec, q.Name)
	if err != nil {
		return err
	}
	p := m.pasts()[q.Name]
	if p == nil || len(p.Old) == 0 {
		return inputErr("%s has no previous images to go back to: Packrat keeps them from its next update on", q.Name)
	}
	s, cfg, hash, err := m.one(ctx, r)
	if err != nil {
		return err
	}
	if why := noBack(cfg); why != "" {
		return inputErr("%s can't go back: %s", q.Name, why)
	}
	ids := []string{"image", "inspect"}
	var names []string
	for _, o := range p.Old {
		for _, sv := range o.Services {
			if c, ok := cfg.Services[sv]; !ok || c.Image != o.Name {
				return inputErr("%s can't go back: its compose file no longer has %s for %s. Put that back first", q.Name, o.Name, sv)
			}
		}
		ids, names = append(ids, o.ID), append(names, o.Name)
	}
	if _, err := m.Host.Run(ctx, "docker", ids...); err != nil {
		return inputErr("%s can't go back: an image from before the update isn't here any more (%s)", q.Name, strings.TrimSpace(err.Error()))
	}
	steps := []jobs.Step{reviewStep(), {Kind: "stack-note", Label: "Note the images it runs now", Pool: q.Name}}
	for _, o := range p.Old {
		steps = append(steps, jobs.Step{Kind: "run", Label: "Point " + o.Name + " at the previous image", Cmd: []string{"docker", "tag", o.ID, o.Name}})
	}
	steps = append(steps, jobs.Step{Kind: "unit", Label: "Start the previous containers", Cmd: append([]string{"docker"}, s.args("up", "-d")...)},
		jobs.Step{Kind: "stack-watch", Label: "Watch the containers", Pool: q.Name},
		jobs.Step{Kind: "stack-updated", Label: "Finish", Pool: q.Name})
	pl.job = &jobs.DiskJob{Task: jobs.RollbackStack, Title: "Go back to the previous images of " + q.Name,
		Disks: []string{jobs.StackLock(q.Name), jobs.StackFolder(path.Dir(r.Files[0]))}, Steps: steps}
	pl.show()
	pl.content = hash
	pl.Pkr = "pkr stack rollback " + q.Name
	pl.Rollback = &RollbackPlan{Images: names}
	pl.Warnings = append(pl.Warnings, "This brings back the program, not its data. If the new version changed its data when it started, the older one may not run, or may damage it. Check the app's own notes on going back first.")
	if n := len(p.Snaps); n > 0 {
		pl.Rollback.Snapshot = p.Snaps[n-1].Name
		pl.Notes = append(pl.Notes, p.Snaps[n-1].Name+" holds the data from just before the update. Packrat doesn't put it back; you can, from the pool's page.")
	}
	return nil
}

// RollbackPlan is what going back brings (Plan.Rollback).
type RollbackPlan struct {
	Images   []string `json:"images"`
	Snapshot string   `json:"snapshot,omitempty"`
}

// StackStep runs an update's own steps for the job runner, which holds its
// lock meanwhile: nothing here waits, or takes m.mu.
func (m *Manager) StackStep(ctx context.Context, st jobs.StackStep) (bool, error) {
	rec, err := m.Store.Stacks()
	if err != nil {
		return false, err
	}
	r, err := m.stackRecord(rec, st.Name)
	if err != nil {
		return false, errors.New(strings.TrimPrefix(err.Error(), ErrInput.Error()+": "))
	}
	switch st.Kind {
	case "stack-note":
		return true, m.note(ctx, st)
	case "stack-swap":
		return true, m.swap(ctx, st, r)
	case "stack-watch":
		return m.watch(ctx, st, r)
	case "stack-updated":
		return true, m.updated(ctx, st)
	}
	return false, fmt.Errorf("unknown step %q", st.Kind)
}

// live is one of a stack's containers, as docker container inspect has it.
type live struct {
	ID           string `json:"Id"`
	Name         string
	Image        string
	RestartCount int
	State        struct {
		Status, StartedAt string
		ExitCode          int
		Health            *struct{ Status string }
	}
	Config struct {
		Image  string
		Labels map[string]string
	}
}

func (c live) service() string { return c.Config.Labels["com.docker.compose.service"] }

func (c live) runs() bool { return c.State.Status == "running" || c.State.Status == "restarting" }

func (m *Manager) live(ctx context.Context, name string) ([]live, error) {
	out, err := m.Host.Run(ctx, "docker", "ps", "-a", "--no-trunc", "--format", "json")
	if err != nil {
		return nil, err
	}
	ids := []string{"container", "inspect"}
	for _, l := range strings.Split(string(out), "\n") {
		var c struct{ ID, Labels string }
		if json.Unmarshal([]byte(l), &c) == nil && c.ID != "" && labels(c.Labels)["com.docker.compose.project"] == name {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 2 {
		return nil, nil
	}
	out, err = m.Host.Run(ctx, "docker", ids...)
	var cs []live
	if json.Unmarshal(out, &cs) != nil {
		return nil, cmp.Or(err, errors.New("reading the containers"))
	}
	return cs, nil
}

// was is what a watch compares with (StackStep.Keep).
type was struct {
	Services []string       `json:"services"`
	Restarts map[string]int `json:"restarts"`
}

func remember(st jobs.StackStep, cs []live, services []string) {
	w := was{Services: services, Restarts: map[string]int{}}
	for _, c := range cs {
		w.Restarts[c.ID] = c.RestartCount
	}
	b, _ := json.Marshal(w)
	st.Keep["stack-was"] = string(b)
}

func running(cs []live) []string {
	var out []string
	for _, c := range cs {
		if c.runs() && !slices.Contains(out, c.service()) {
			out = append(out, c.service())
		}
	}
	slices.Sort(out)
	return out
}

// swap comes after the pull and before the new containers: it notes the
// images the old ones run, and takes the snapshot. Without a new image
// there is nothing to go back from, and what was kept stays.
func (m *Manager) swap(ctx context.Context, st jobs.StackStep, r config.Stack) error {
	cs, err := m.live(ctx, r.Name)
	if err != nil {
		return err
	}
	ran := running(cs)
	// a service that is gone from the compose file isn't waited for (#472)
	if have, err := m.services(ctx, r); err == nil {
		ran = slices.DeleteFunc(ran, func(s string) bool { return !slices.Contains(have, s) })
	}
	remember(st, cs, ran)
	var old []oldImage
	brought := map[string][]string{}
	changed := false
	for _, c := range cs {
		name := c.Config.Image
		if registry.Pinned(name) {
			continue
		}
		if i := slices.IndexFunc(old, func(o oldImage) bool { return o.Name == name }); i >= 0 {
			if !slices.Contains(old[i].Services, c.service()) {
				old[i].Services = append(old[i].Services, c.service())
			}
			continue
		}
		out, err := m.Host.Run(ctx, "docker", "image", "inspect", name)
		var im []struct {
			ID          string `json:"Id"`
			RepoDigests []string
		}
		if json.Unmarshal(out, &im) != nil || len(im) != 1 {
			if err != nil {
				st.Log("  " + name + ": " + strings.TrimSpace(err.Error()))
			}
			continue // the compose file names another image now
		}
		if im[0].ID != c.Image {
			changed = true
			brought[name] = []string{im[0].ID}
			for _, d := range im[0].RepoDigests {
				if _, d, ok := strings.Cut(d, "@"); ok {
					brought[name] = append(brought[name], d)
				}
			}
			old = append(old, oldImage{Name: name, ID: c.Image, Services: []string{c.service()}})
		}
	}
	if !changed {
		st.Log("No image changed: nothing newer was downloaded")
		return nil
	}
	p := m.pasts()[r.Name]
	if p == nil {
		p = &past{}
	}
	sn, _ := m.snapshotOf(ctx, path.Dir(r.Files[0]))
	if sn.Of != "" {
		stamp := tz.Stamp(m.now())
		sn.Name = m.btrfsSnapDir(ctx, sn)
		cmds := sn.cmd(stamp)
		if sn.Name = sn.Of + "@" + updateSnap + stamp; sn.Kind == "btrfs" {
			sn.Name = cmds[len(cmds)-1][5]
		}
		// (there already: taken before a restart of packratd)
		if !slices.Contains(p.Snaps, sn) {
			for _, c := range cmds {
				st.Log("$ " + strings.Join(c, " "))
				if _, err := m.Host.Run(ctx, c[0], c[1:]...); err != nil {
					return fmt.Errorf("the snapshot couldn't be taken, so the containers were left as they are: %w", err)
				}
			}
			if err := m.setPast(r.Name, func(p *past) *past { p.Snaps = append(p.Snaps, sn); return p }); err != nil {
				return err
			}
		}
	}
	return m.setPast(r.Name, func(p *past) *past {
		if p.State == "failed" && len(p.Old) > 0 {
			// the images that run now never came up: the ones from before
			// them are still what to go back to
			for i, o := range old {
				for _, b := range p.Old {
					if b.Name == o.Name && b.ID != o.ID {
						p.Stale = append(p.Stale, o.ID)
						old[i].ID = b.ID
					}
				}
			}
			for n, d := range p.New {
				if brought[n] == nil {
					brought[n] = d
				}
			}
			for _, b := range p.Old {
				if !slices.ContainsFunc(old, func(o oldImage) bool { return o.Name == b.Name }) {
					old = append(old, b)
				}
			}
		} else {
			for _, o := range p.Old {
				p.Stale = append(p.Stale, o.ID)
			}
		}
		p.Old, p.Ran, p.New = old, ran, brought
		p.Auto, p.Left, p.Undo, p.Failed = st.Keep[jobs.StackAuto] == "1", "", false, 0
		p.At, p.Job, p.State, p.Trouble, p.Rest, p.Log = m.now(), st.Job, "updating", "", "", nil
		return p
	})
}

// note comes before going back: the images that run now go at the next
// update that comes up.
func (m *Manager) note(ctx context.Context, st jobs.StackStep) error {
	cs, err := m.live(ctx, st.Name)
	if err != nil {
		return err
	}
	return m.setPast(st.Name, func(p *past) *past {
		services := running(cs)
		for _, s := range p.Ran { // one that crashed since the update counts
			if !slices.Contains(services, s) {
				services = append(services, s)
			}
		}
		remember(st, cs, services)
		st.Keep["stack-back"] = "1"
		for _, c := range cs {
			if slices.ContainsFunc(p.Old, func(o oldImage) bool { return o.Name == c.Config.Image && o.ID != c.Image }) && !slices.Contains(p.Stale, c.Image) {
				p.Stale = append(p.Stale, c.Image)
			}
		}
		p.Auto, p.Left, p.Undo = st.Keep[jobs.StackAuto] == "1", "", true
		if p.Failed = p.Job; !p.Auto { // else what was wrong stays to be read
			p.Failed, p.Trouble, p.Rest, p.Log = 0, "", "", nil
		}
		p.At, p.Job, p.State = m.now(), st.Job, "updating"
		return p
	})
}

// watch says whether every service that ran before runs again: up, not
// restarting over and over, and healthy if it has a health check.
func (m *Manager) watch(ctx context.Context, st jobs.StackStep, r config.Stack) (bool, error) {
	var w was
	_ = json.Unmarshal([]byte(st.Keep["stack-was"]), &w)
	since, err := time.Parse(time.RFC3339, st.Keep["stack-since"])
	if err != nil {
		return false, errors.New("the job lost track of when the containers started")
	}
	now := m.now()
	if now.Sub(since) < upFor {
		return false, nil
	}
	if len(w.Services) == 0 {
		st.Log("Nothing ran before, so there is nothing to compare with")
		return true, nil
	}
	cs, err := m.live(ctx, r.Name)
	if err != nil {
		if now.Sub(since) < upMost {
			return false, nil // Docker may be restarting
		}
		return false, fmt.Errorf("the update is installed, but Packrat couldn't see whether it runs: %w", err)
	}
	type bad struct{ service, name, why string }
	var bads []bad
	wait, good := false, 0
	for _, s := range w.Services {
		found := false
		for _, c := range cs {
			if c.service() != s {
				continue
			}
			found = true
			name := strings.TrimPrefix(c.Name, "/")
			n := c.RestartCount - w.Restarts[c.ID]
			started, _ := time.Parse(time.RFC3339Nano, c.State.StartedAt)
			up := now.Sub(started)
			times := fmt.Sprintf("it restarted %d times", n)
			switch {
			case !c.runs():
				bads = append(bads, bad{s, name, fmt.Sprintf("it stopped (exit code %d)", c.State.ExitCode)})
			case n >= 3 && (c.State.Status == "restarting" || up < upFor):
				bads = append(bads, bad{s, name, times})
			case c.State.Health != nil && c.State.Health.Status == "unhealthy":
				bads = append(bads, bad{s, name, "its health check fails"})
			case c.State.Status == "restarting" || up < 30*time.Second:
				wait = true
				if now.Sub(since) >= upMost {
					bads = append(bads, bad{s, name, times})
				}
			case c.State.Health != nil && c.State.Health.Status == "starting":
				wait = true
				if now.Sub(since) >= upMost {
					bads = append(bads, bad{s, name, "its health check still says starting after 10 minutes"})
				}
			default:
				good++
			}
		}
		if !found {
			bads = append(bads, bad{s, s, "it has no container"})
		}
	}
	if len(bads) == 0 {
		if wait {
			return false, nil
		}
		st.Log(fmt.Sprintf("%d of %d containers up after %d minutes", good, good, int(now.Sub(since).Minutes())))
		return true, nil
	}
	b := bads[0]
	trouble := b.name + " doesn't stay up"
	rest := strings.ToUpper(b.why[:1]) + b.why[1:] + "."
	if len(bads) > 1 {
		trouble = fmt.Sprintf("%d containers don't stay up", len(bads))
		var l []string
		for _, x := range bads {
			l = append(l, x.name+" ("+x.why+")")
		}
		rest = strings.Join(l, ", ") + "."
	}
	switch {
	case good == 1:
		rest += " The other container runs."
	case good > 1:
		rest += fmt.Sprintf(" The other %d containers run.", good)
	}
	s := Stack{Name: r.Name, Files: r.Files}
	var tail []string
	if out, err := m.Host.Run(ctx, "docker", s.args("logs", "--no-color", "--no-log-prefix", "--timestamps", "--tail", "8", b.service)...); err == nil {
		for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if _, x, ok := strings.Cut(l, " "); ok { // without its time
				l = x
			}
			tail = append(tail, l[:min(len(l), 300)])
			st.Log("  " + l)
		}
	}
	if err := m.setPast(r.Name, func(p *past) *past {
		p.At, p.Job, p.State, p.Trouble, p.Rest, p.Log = now, st.Job, "failed", trouble, rest, tail
		return p
	}); err != nil {
		slog.Warn("docker: keeping an update's result", "err", err)
	}
	if st.Keep[jobs.StackAuto] == "1" {
		return false, fmt.Errorf("%s. %s", trouble, strings.TrimSuffix(rest, "."))
	}
	return false, fmt.Errorf("%s. %s Packrat left it as it is", trouble, rest)
}

// updated ends an update that came up: the images from the update before go,
// and all but the newest snapshots.
func (m *Manager) updated(ctx context.Context, st jobs.StackStep) error {
	p := m.pasts()[st.Name]
	if p == nil {
		return nil
	}
	if p.Job != st.Job { // no image changed, and everything runs
		if p.State != "failed" {
			return nil
		}
		return m.setPast(st.Name, func(p *past) *past {
			p.State, p.Trouble, p.Rest, p.Log = "ok", "", "", nil
			return p
		})
	}
	back := st.Keep["stack-back"] == "1"
	var stale []string
	if !back {
		for _, id := range p.Stale {
			if slices.ContainsFunc(p.Old, func(o oldImage) bool { return o.ID == id }) || m.neededElsewhere(id, st.Name) {
				continue
			}
			if left := m.removeImage(ctx, id, st.Log); left {
				stale = append(stale, id)
			}
		}
	} else {
		stale = p.Stale
	}
	snaps := p.Snaps
	for len(snaps) > keepSnaps {
		c := []string{"zfs", "destroy", snaps[0].Name}
		if snaps[0].Kind == "btrfs" {
			c = []string{"btrfs", "subvolume", "delete", snaps[0].Name}
		}
		st.Log("$ " + strings.Join(c, " "))
		if _, err := m.Host.Run(ctx, c[0], c[1:]...); err != nil {
			st.Log("  " + strings.TrimSpace(err.Error()))
		}
		snaps = snaps[1:] // tried once: one deleted by hand, or held, isn't tried for ever
	}
	return m.setPast(st.Name, func(p *past) *past {
		p.At, p.State, p.Stale, p.Snaps = m.now(), "ok", stale, snaps
		if back {
			p.State, p.Old = "back", nil
		}
		return p
	})
}

// neededElsewhere: another stack can still go back to the image.
func (m *Manager) neededElsewhere(id, except string) bool {
	for n, p := range m.pasts() {
		if n != except && slices.ContainsFunc(p.Old, func(o oldImage) bool { return o.ID == id }) {
			return true
		}
	}
	return false
}

// removeImage removes an old image that has no name left. One with a name
// was pulled for something else, and stays; one in use is tried again after
// the next update.
func (m *Manager) removeImage(ctx context.Context, id string, log func(string)) (left bool) {
	out, _ := m.Host.Run(ctx, "docker", "image", "inspect", id)
	var im []struct{ RepoTags []string }
	if json.Unmarshal(out, &im) != nil || len(im) != 1 || len(im[0].RepoTags) > 0 {
		return false
	}
	log("$ docker image rm " + id)
	if _, err := m.Host.Run(ctx, "docker", "image", "rm", id); err != nil {
		log("  " + strings.TrimSpace(err.Error()))
		return true
	}
	return false
}

// keptImages are the images stacks can go back to: Remove untagged and
// Remove unused leave them.
func (m *Manager) keptImages() map[string]string {
	out := map[string]string{}
	rec, err := m.Store.Stacks()
	if err != nil {
		return out
	}
	all := m.pasts()
	for _, s := range rec.Stacks {
		if p := all[s.Name]; p != nil {
			for _, o := range p.Old {
				out[o.ID] = s.Name
			}
		}
	}
	return out
}

// JobDone follows up on an update that ended: one that stopped before the
// watch says so on the stack's page, and new images are looked up.
func (m *Manager) JobDone(j *jobs.Job) {
	if !jobs.UpdatesStack(j) {
		return
	}
	m.unfinished(j)
	m.checkNew(context.Background())
}

// unfinished marks an update whose job ended before its watch did.
func (m *Manager) unfinished(j *jobs.Job) {
	for n, p := range m.pasts() {
		if p.Job == j.ID && p.State == "updating" {
			if err := m.setPast(n, func(p *past) *past {
				if p.Job != j.ID || p.State != "updating" {
					return p
				}
				p.State, p.Trouble, p.Rest = "failed", "it didn't finish", strings.TrimSuffix(j.Result, ".")+"."
				return p
			}); err != nil {
				slog.Warn("docker: keeping an update's result", "err", err)
			}
		}
	}
}

// lastUpdate is what the stack's page says about its last update.
func (m *Manager) lastUpdate(s *Stack, p *past) *Updated {
	if p == nil || p.At.IsZero() {
		return nil
	}
	u := &Updated{At: p.At, Job: p.Job, State: p.State, Trouble: p.Trouble, Rest: p.Rest, Log: p.Log, Snapshots: len(p.Snaps), Auto: p.Auto, Left: p.Left, Undo: p.Undo}
	if len(p.Snaps) > 0 {
		u.Snapshot = p.Snaps[len(p.Snaps)-1].Name
	}
	for _, o := range p.Old {
		u.Back = append(u.Back, o.Name)
	}
	if u.State == "updating" {
		if s.Job != nil {
			return nil // the job says it
		}
		u.State, u.Trouble, u.Rest = "failed", "it didn't finish", "Packrat lost track of the job."
	}
	if u.State == "back" && u.Auto && p.Failed != 0 {
		u.Job = p.Failed
	}
	if (u.State == "failed" || u.State == "back" && u.Auto) && m.Jobs != nil {
		if j, err := m.Jobs.Get(u.Job); err == nil && j != nil {
			u.Seen = j.Dismissed != nil
		}
	}
	return u
}

// forgetGone drops what is remembered of stacks Packrat no longer manages.
func (m *Manager) forgetGone() {
	rec, err := m.Store.Stacks()
	if err != nil {
		return
	}
	for _, n := range slices.Sorted(maps.Keys(m.pasts())) {
		if !slices.ContainsFunc(rec.Stacks, func(s config.Stack) bool { return s.Name == n }) {
			m.forgetPast(n)
		}
	}
}
