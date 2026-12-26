package docker

// Moving a stack to a pool (owner, 2026-12-22). A stack adopted where it
// was, such as Dockge's in /opt/stacks, can stay there for good; or its
// folder is copied to a pool while it runs, the stack stopped for the last
// changes, its compose file's full paths rewritten, and started again from
// the new folder. If it doesn't run there, the job goes back. The folder it
// came from stays, whole, until someone deletes it here.
//
// Dockge sees only the stacks inside its one stacks folder, so that folder
// also moves as a whole, with Dockge's own setting.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"packrat/internal/composepath"
	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Size is a folder's content. Partial: counting took too long, there is
// more.
type Size struct {
	Bytes   int64
	Files   int64
	Partial bool
}

type measured struct {
	Size
	at time.Time
}

// MovePlan is the part of a plan about folders: what moves, or what is
// deleted (To is empty).
type MovePlan struct {
	From    string `json:"from"`
	To      string `json:"to,omitempty"`
	Bytes   int64  `json:"bytes"`
	Files   int64  `json:"files"`
	Partial bool   `json:"partial,omitempty"` // there is more than Bytes
	Free    int64  `json:"free,omitempty"`    // where it goes
	// Stacks that move; Stopped: those that stop for the last changes.
	Stacks  []string     `json:"stacks"`
	Stopped []string     `json:"stopped,omitempty"`
	Changes []FileChange `json:"changes,omitempty"`
	// Stays: the folders outside that the stacks go on using as they are.
	Stays []string `json:"stays,omitempty"`
	// Volumes: Docker's own, which stay in its data root.
	Volumes []string `json:"volumes,omitempty"`
}

// FileChange is what changes in one file, by its new place.
type FileChange struct {
	File string   `json:"file"`
	Diff []string `json:"diff"`
}

func under(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

// moved maps a path in from to its place in to.
func moved(p, from, to string) string {
	if !under(p, from) {
		return p
	}
	return to + strings.TrimPrefix(p, from)
}

// dockgeFolder is where a stack keeps other stacks: Dockge's setting.
func dockgeFolder(cfg *composeConfig) string {
	for _, sv := range cfg.Services {
		if v := sv.Env["DOCKGE_STACKS_DIR"]; v != nil && strings.HasPrefix(*v, "/") {
			return path.Clean(*v)
		}
	}
	return ""
}

// reviewStep is the first step of a stack's job: a job can wait, and what
// was reviewed can change meanwhile, so it plans again as it starts
// (Recheck). Apply fills in what was reviewed (bind).
func reviewStep() jobs.Step {
	return jobs.Step{Kind: "stack-review", Label: "Check again that everything is as reviewed"}
}

// bind gives the job's review step the request and its revision.
func (pl *Plan) bind(q Request) error {
	b, err := json.Marshal(Request{Action: q.Action, Name: q.Name, Dir: q.Dir, NewDataset: q.NewDataset, NewSubvolume: q.NewSubvolume,
		StacksFolder: q.StacksFolder, Folder: q.Folder, Volumes: q.Volumes, Revision: pl.Revision})
	if err != nil {
		return err
	}
	for i := range pl.job.Steps {
		if pl.job.Steps[i].Kind == "stack-review" {
			pl.job.Steps[i].Review = string(b)
		}
	}
	return nil
}

// Recheck plans a stack's move or delete again for its job, right before
// its first change: the volumes that go, the folder it copies into, what
// is mounted and what uses what must be as reviewed (#391, #392). It
// doesn't take m.mu: the job runner calls it under its own lock, which
// Apply takes while holding m.mu.
func (m *Manager) Recheck(ctx context.Context, job int64, review string) error {
	var q Request
	if err := json.Unmarshal([]byte(review), &q); err != nil || q.Revision == "" {
		return errors.New("the job doesn't say what was reviewed: review it again")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	q.self = job
	pl, err := m.Plan(ctx, q)
	if err != nil {
		return errors.New(strings.TrimPrefix(err.Error(), ErrInput.Error()+": "))
	}
	if pl.Revision != q.Revision {
		return ErrStale
	}
	return nil
}

// folderFree refuses folders that another stack's job copies from or to, or
// deletes: the last pass of a copy removes what isn't its own (#392). self
// is the job that asks, if one does.
func (m *Manager) folderFree(self int64, dirs ...string) error {
	if m.Jobs == nil {
		return nil
	}
	held, err := m.Jobs.StackFolders()
	if err != nil {
		return err
	}
	for _, h := range slices.Sorted(maps.Keys(held)) {
		j := held[h]
		if j.ID == self {
			continue
		}
		for _, dir := range dirs {
			if under(dir, h) || under(h, dir) {
				return inputErr("job %d is working in %s (%s): wait for it to end, or pick another folder", j.ID, h, j.Title)
			}
		}
	}
	return nil
}

// free refuses a stack that a job other than self holds.
func (m *Manager) free(name string, self int64) error {
	if m.Jobs == nil || name == "" {
		return nil
	}
	held, err := m.Jobs.StackJobs()
	if err != nil {
		return err
	}
	if j := held[name]; j != nil && j.ID != self {
		return inputErr("job %d is working on %s (%s): wait for it to end", j.ID, name, j.Title)
	}
	return nil
}

func (m *Manager) movedFrom(name string) string {
	rec, _ := m.Store.Stacks()
	for _, s := range rec.Stacks {
		if s.Name == name {
			return s.MovedFrom
		}
	}
	return ""
}

// saveRecord writes a plan's stack to stacks.toml, and only it: a move job
// may have changed another since the plan read the file.
func (m *Manager) saveRecord(pl *Plan) error {
	for _, s := range pl.record.Stacks {
		if s.Name == pl.Name {
			return m.Store.PutStacks([]config.Stack{s}, nil)
		}
	}
	return m.Store.PutStacks(nil, []string{pl.Name})
}

func (m *Manager) planMove(ctx context.Context, q Request, pl *Plan, rec config.Stacks) error {
	ov, me, err := m.managed(ctx, q.Name)
	if err != nil {
		return err
	}
	if len(me.Files) == 0 {
		return inputErr("%s has no compose file on record", q.Name)
	}
	root, name := path.Dir(me.Files[0]), q.Name
	if q.StacksFolder {
		if root, name = me.StacksDir, "stacks"; root == "" {
			return inputErr("%s has no stacks folder of its own: that is for Dockge, whose compose file sets DOCKGE_STACKS_DIR", q.Name)
		}
	}
	if !sys.StackHome(root) || strings.Count(root, "/") < 2 {
		return inputErr("Packrat can't move %s: it moves folders such as /opt/stacks/%s, not system folders, the top of a disk, or paths with spaces", root, q.Name)
	}
	if to := filepath.Clean(q.Dir); under(to, root) || under(root, to) {
		return inputErr("%s and %s are inside each other: pick another folder", root, to)
	}
	if err := m.folderFree(q.self, root); err != nil {
		return err
	}
	inv, newRoot, dst, err := m.destination(ctx, q, name, pl)
	if err != nil {
		return err
	}
	if p, ok := onPool(inv, dst); ok && p.Engine == "snapraid" {
		pl.Warnings = append(pl.Warnings, p.Name+" is SnapRAID: an app's folder changes all the time, and changes are protected only after the next sync. A ZFS or Btrfs pool suits app data better.")
	}
	// not known is not none: the copy would take a mounted disk along (#396)
	mt, err := m.mountsUnder(root)
	if err != nil {
		return fmt.Errorf("reading what is mounted in %s, to not copy another disk along: %w", root, err)
	}
	for _, p := range mt {
		if p != root {
			return inputErr("another disk or share is mounted at %s, inside the folder: unmount it, or move the stack by hand", p)
		}
	}
	// the stacks that move, and Dockge when it lives outside its folder
	var in []Stack
	var dockge *Stack
	for _, s := range ov.Stacks {
		if len(s.Files) == 0 {
			continue
		}
		inside := under(path.Dir(s.Files[0]), root)
		switch {
		case !q.StacksFolder && s.Name == me.Name:
			in = append(in, s)
		case !q.StacksFolder && inside:
			return inputErr("%s is in the same folder (%s): Packrat can't move %s alone", s.Name, path.Dir(s.Files[0]), q.Name)
		case inside:
			in = append(in, s)
		case q.StacksFolder && s.Name == me.Name:
			d := s
			dockge = &d
		}
	}
	mv := &MovePlan{From: root, To: dst, Stacks: []string{}}
	pl.Move = mv
	var adopts, running []string
	for _, s := range in {
		if s.Job != nil && s.Job.ID != q.self {
			return inputErr("job %d is working on %s: wait for it to end", s.Job.ID, s.Name)
		}
		if s.ConfigError != "" && (s.Name == me.Name || len(s.Containers) > 0) {
			return inputErr("%s's compose file can't be read, so Packrat can't check the move: fix it first (%s)", s.Name, s.ConfigError)
		}
		mv.Stacks = append(mv.Stacks, s.Name)
		if !s.Managed {
			adopts = append(adopts, s.Name)
		}
		if s.Running > 0 {
			mv.Stopped = append(mv.Stopped, s.Name)
		}
		if s.MovedFrom != "" {
			pl.Notes = append(pl.Notes, s.Name+" was moved before: Packrat stops offering to delete "+s.MovedFrom+". Delete it yourself when you no longer need it.")
		}
	}
	if dockge != nil && dockge.Running > 0 {
		mv.Stopped = append(mv.Stopped, dockge.Name)
	}
	// what uses which folders
	for _, s := range ov.Stacks {
		if s.MovedFrom != "" && s.MovedFrom != root && under(s.MovedFrom, root) && !slices.Contains(mv.Stacks, s.Name) {
			pl.Warnings = append(pl.Warnings, s.MovedFrom+" is what "+s.Name+" left behind when it was moved, and is copied too: Dockge would list that old copy in the new folder. If you no longer need it, delete it first (from "+s.Name+"'s page).")
		}
		mine := slices.Contains(mv.Stacks, s.Name)
		for _, mt := range s.Mounts {
			switch {
			case mine && mt.Kind == "volume" && !slices.Contains(mv.Volumes, mt.Host):
				mv.Volumes = append(mv.Volumes, mt.Host)
			case mine && mt.Kind == "bind" && !under(mt.Host, root) && !systemPath(mt.Host) && !slices.Contains(mv.Stays, mt.Host):
				mv.Stays = append(mv.Stays, mt.Host)
			case !mine && (dockge == nil || s.Name != dockge.Name) && mt.Kind == "bind" && under(mt.Host, root):
				pl.Warnings = append(pl.Warnings, s.Name+" uses "+mt.Host+" too. It goes on using the old folder: change its compose file after the move.")
			}
		}
		if !q.StacksFolder && s.StacksDir != "" && under(root, s.StacksDir) && !under(dst, s.StacksDir) {
			pl.Warnings = append(pl.Warnings, fmt.Sprintf("Dockge sees only stacks in %s. After the move it still lists %s from the old folder, and starting or updating it there would run the old copy: manage it here from then on. To keep it in Dockge, move the whole stacks folder instead (from %s's page).", s.StacksDir, q.Name, s.Name))
		}
	}
	// size and space
	size, err := m.measure(ctx, q, root)
	if err != nil {
		return fmt.Errorf("measuring %s: %w", root, err)
	}
	mv.Bytes, mv.Files, mv.Partial = size.Bytes, size.Files, size.Partial
	at := dst
	if newRoot != "" {
		at = path.Dir(newRoot)
	}
	if mv.Free, err = m.space(at); err != nil {
		return fmt.Errorf("reading the free space at %s: %w", at, err)
	}
	if mv.Bytes+mv.Bytes/50 >= mv.Free {
		return inputErr("%s holds %s and only %s is free at %s", root, humanSize(mv.Bytes), humanSize(mv.Free), dst)
	}
	if mv.Partial {
		pl.Warnings = append(pl.Warnings, "Counting "+root+" took too long: it holds more than "+humanSize(mv.Bytes)+". Check that it fits yourself. If the copy runs out of space, the stacks go on running from "+root+".")
	}
	// the files to change
	var files []jobs.Step
	var hashes []string
	change := func(s Stack, f string, mo composepath.Move, to string, must bool) error {
		b, err := m.Host.ReadFile(f)
		if err != nil {
			if must {
				return fmt.Errorf("reading %s: %w", f, err)
			}
			return nil // no .env
		}
		text, left := composepath.Rewrite(string(b), mo)
		h := composepath.Hash(b)
		hashes = append(hashes, h)
		if len(left) > 0 && !strings.HasSuffix(f, ".env") {
			pl.Notes = append(pl.Notes, fmt.Sprintf("%s still names %s in line %s. Those are paths inside the containers, so they stay.", to, mo.From, lineList(left)))
		}
		if text == string(b) {
			return nil
		}
		if !sys.StackFile(to) && !sys.StackHomeFile(to) {
			return inputErr("%s names %s, and Packrat can't write a file of that name: use paths like ./data in it first", f, mo.From)
		}
		mv.Changes = append(mv.Changes, FileChange{File: to, Diff: composepath.Diff(string(b), text)})
		files = append(files, jobs.Step{Kind: "stack-file", Label: "Rewrite the paths in " + path.Base(to) + " (" + s.Name + ")", Dir: to,
			File: &jobs.StackFile{Move: mo, Before: h, After: composepath.Hash([]byte(text))}})
		return nil
	}
	put, old, drop := []config.Stack{}, []config.Stack{}, []string{}
	news := map[string]Stack{}
	for _, s := range in {
		dir := path.Dir(s.Files[0])
		mo := composepath.Move{From: root, To: dst, Dir: dir, Both: s.StacksDir != "" && under(s.StacksDir, root)}
		n := Stack{Name: s.Name}
		for _, f := range s.Files {
			n.Files = append(n.Files, moved(f, root, dst))
			if under(f, root) {
				if err := change(s, f, mo, moved(f, root, dst), true); err != nil {
					return err
				}
			}
		}
		if err := change(s, dir+"/.env", mo, moved(dir, root, dst)+"/.env", false); err != nil {
			return err
		}
		news[s.Name] = n
		r := config.Stack{Name: s.Name, Adopted: m.now().UTC().Format(time.RFC3339)}
		if i := slices.IndexFunc(rec.Stacks, func(x config.Stack) bool { return x.Name == s.Name }); i >= 0 {
			r = rec.Stacks[i]
			old = append(old, r)
		} else {
			drop = append(drop, s.Name)
		}
		r.Dir, r.Files, r.MovedFrom = path.Dir(n.Files[0]), n.Files, dir
		put = append(put, r)
	}
	var back []jobs.Step
	if dockge != nil {
		mo := composepath.Move{From: root, To: dst, Both: true}
		n := len(files)
		dir := path.Dir(dockge.Files[0])
		for _, f := range append(slices.Clone(dockge.Files), dir+"/.env") {
			if b, err := m.Host.ReadFile(f); err == nil {
				if t, _ := composepath.Rewrite(string(b), composepath.Move{From: dst, To: root, Both: true}); t != string(b) {
					return inputErr("%s names %s already: pick another folder", f, dst)
				}
			}
			if err := change(*dockge, f, mo, f, !strings.HasSuffix(f, ".env")); err != nil {
				return err
			}
		}
		if len(files) == n {
			return inputErr("%s's compose file doesn't name %s, so Packrat can't point it at a new folder: set DOCKGE_STACKS_DIR there first", dockge.Name, root)
		}
		for _, s := range files[n:] {
			back = append(back, jobs.Step{Kind: "stack-file", Label: "Put " + path.Base(s.Dir) + " back (" + dockge.Name + ")", Dir: s.Dir,
				File: &jobs.StackFile{Move: composepath.Move{From: dst, To: root, Both: true}, Before: s.File.After, After: s.File.Before}})
		}
	}
	// the job
	job := &jobs.DiskJob{Task: "move-stack", Title: "Move " + q.Name + " to " + dst, Disks: []string{jobs.StackFolder(root), jobs.StackFolder(dst)},
		Steps: []jobs.Step{reviewStep()}}
	if q.StacksFolder {
		job.Title = "Move Dockge's stacks to " + dst
	}
	add := func(s jobs.Step) { job.Steps = append(job.Steps, s) }
	unit := func(label string, cmd []string) { add(jobs.Step{Kind: "unit", Label: label, Cmd: cmd}) }
	compose := func(s Stack, rest ...string) []string { return append([]string{"docker"}, s.args(rest...)...) }
	for _, o := range pl.sops {
		add(jobs.Step{Kind: "run", Label: "Make the new folder", Cmd: o.cmd})
	}
	pl.sops = nil
	if len(mv.Stopped) > 0 {
		unit("Copy "+root+" while it runs", sys.StackCopyCmd(root, dst, false))
		job.UndoFrom = len(job.Steps)
		if dockge != nil && dockge.Running > 0 {
			unit("Stop "+dockge.Name, compose(*dockge, "stop"))
		}
		for _, s := range in {
			if s.Running > 0 {
				unit("Stop "+s.Name, compose(s, "stop"))
			}
		}
		unit("Copy the last changes", sys.StackCopyCmd(root, dst, true))
	} else {
		unit("Copy "+root, sys.StackCopyCmd(root, dst, true))
		job.UndoFrom = len(job.Steps)
	}
	job.Steps = append(job.Steps, files...)
	add(jobs.Step{Kind: "stack-record", Label: "Record the new folder", Record: &jobs.StackRecord{Put: put}})
	job.Undo = append(back, jobs.Step{Kind: "stack-record", Label: "Record the old folder", Record: &jobs.StackRecord{Put: old, Drop: drop}})
	start := func(now, was Stack) {
		if was.ConfigError == "" {
			add(jobs.Step{Kind: "stack-check", Label: "Check " + was.Name, Cmd: compose(now, "config", "--format", "json"), Old: root})
		}
		if len(was.Containers) == 0 {
			return
		}
		verb, how := "Start ", []string{"up", "-d", "--force-recreate"}
		if was.Running == 0 {
			verb, how = "Make the stopped containers of ", []string{"create", "--force-recreate"}
		}
		unit(verb+was.Name, compose(now, how...))
		job.Undo = append(job.Undo, jobs.Step{Kind: "unit", Label: verb + was.Name + " from the old folder", Cmd: compose(was, how...)})
		for _, c := range was.Containers {
			if c.State == "running" {
				running = append(running, was.Name+"/"+c.Service)
			}
		}
	}
	for _, s := range in {
		start(news[s.Name], s)
		job.Disks = append(job.Disks, jobs.StackLock(s.Name))
	}
	if dockge != nil {
		start(*dockge, *dockge)
		job.Disks = append(job.Disks, jobs.StackLock(dockge.Name))
	}
	if len(running) > 0 {
		slices.Sort(running)
		add(jobs.Step{Kind: "stack-wait", Label: "Wait until everything runs", Services: slices.Compact(running)})
	}
	who := q.Name
	if q.StacksFolder {
		who = "everything"
	}
	job.UndoDone = "Packrat went back: " + who + " runs from " + root + " again, as before. Delete what was copied to " + dst + " (in Files) before you try that folder again"
	if len(mv.Stopped) == 0 {
		job.UndoDone = "Packrat went back: nothing changed in " + root + ". Delete what was copied to " + dst + " (in Files) before you try that folder again"
	}
	pl.job = job
	// what to know
	if len(mv.Stopped) > 0 {
		pl.Notes = append(pl.Notes, "Most of the copy is made while everything runs. Then Packrat stops "+strings.Join(mv.Stopped, ", ")+", copies the last changes and starts from the new folder. If something doesn't run there, Packrat goes back to the old folder.")
	}
	for _, s := range in {
		if s.State == "partial" {
			pl.Notes = append(pl.Notes, s.Name+" has stopped containers: they start too.")
		}
	}
	if len(adopts) > 0 {
		pl.Notes = append(pl.Notes, "Packrat also adopts "+strings.Join(adopts, ", ")+": they move with the folder.")
	}
	if len(mv.Volumes) > 0 {
		pl.Notes = append(pl.Notes, "Docker volumes aren't moved: "+strings.Join(mv.Volumes, ", ")+". They stay in Docker's data root ("+ov.DataRoot+") and go on working.")
	}
	pl.Notes = append(pl.Notes, "Nothing in "+root+" is changed or deleted. It stays as it was, so you can go back to it, with or without Packrat, until you delete it from the stack's page.")
	pl.Pkr = "pkr stack move " + q.Name
	if q.StacksFolder {
		pl.Pkr += " --stacks-folder"
	}
	if q.NewDataset != "" {
		pl.Pkr += " --new-dataset " + q.NewDataset
	}
	if q.NewSubvolume != "" {
		pl.Pkr += " --new-subvolume " + q.NewSubvolume
	}
	pl.Pkr += " --dir " + dst
	for _, s := range job.Steps {
		pl.Commands = append(pl.Commands, s.Text())
	}
	pl.content = strings.Join(hashes, " ")
	return nil
}

func (m *Manager) planDeleteOld(ctx context.Context, q Request, pl *Plan, rec config.Stacks) error {
	i := slices.IndexFunc(rec.Stacks, func(s config.Stack) bool { return s.Name == q.Name })
	if i < 0 || rec.Stacks[i].MovedFrom == "" {
		return inputErr("%s has no old folder to delete", q.Name)
	}
	r := rec.Stacks[i]
	old := r.MovedFrom
	r.MovedFrom = ""
	pl.Pkr = "pkr stack delete-old " + q.Name
	pl.Move = &MovePlan{From: old, Stacks: []string{q.Name}}
	if _, err := m.Host.ModTime(old); err != nil {
		rec.Stacks = slices.Clone(rec.Stacks)
		rec.Stacks[i] = r
		pl.record = &rec
		pl.Notes = append(pl.Notes, old+" is gone already: Packrat only forgets it.")
		return nil
	}
	if !sys.StackHome(old) || strings.Count(old, "/") < 2 || under(r.Dir, old) || under(old, r.Dir) {
		return inputErr("Packrat can't delete %s: do it by hand", old)
	}
	ov, _, err := m.managed(ctx, q.Name)
	if err != nil {
		return err
	}
	for _, s := range ov.Stacks {
		if s.oldCopy && s.Name == q.Name {
			return inputErr("%s runs from %s: start it from its new folder first (Update stack)", s.Name, old)
		}
	}
	mount, err := m.unused(ctx, q, ov, old, "")
	if err != nil {
		return inputErr("%s can't be deleted: %s", old, strings.TrimPrefix(err.Error(), ErrInput.Error()+": "))
	}
	if mount {
		return inputErr("something is mounted at %s: unmount it first", old)
	}
	size, err := m.measure(ctx, q, old)
	if err != nil {
		return fmt.Errorf("measuring %s: %w", old, err)
	}
	pl.Move.Bytes, pl.Move.Files, pl.Move.Partial = size.Bytes, size.Files, size.Partial
	pl.job = &jobs.DiskJob{Task: "delete-old-stack", Title: "Delete " + q.Name + "'s old folder", Disks: []string{jobs.StackLock(q.Name), jobs.StackFolder(old)}, Steps: []jobs.Step{
		reviewStep(),
		{Kind: "unit", Label: "Delete " + old, Cmd: sys.StackRemoveCmd(old)},
		{Kind: "stack-record", Label: "Forget the old folder", Record: &jobs.StackRecord{Put: []config.Stack{r}}},
	}}
	for _, s := range pl.job.Steps {
		pl.Commands = append(pl.Commands, s.Text())
	}
	pl.Warnings = append(pl.Warnings, "Deletes "+old+" and everything in it. "+q.Name+" runs from "+r.Dir+" and keeps its data there. There is no way back to the old folder afterwards.")
	return nil
}

// managed reads the page and picks a stack Packrat manages from it.
func (m *Manager) managed(ctx context.Context, name string) (*Overview, *Stack, error) {
	ov, err := m.Read(ctx)
	if err != nil {
		return nil, nil, err
	}
	if !ov.Running {
		return nil, nil, inputErr("Docker isn't running: start it first")
	}
	for i, s := range ov.Stacks {
		if s.Name == name && s.Managed {
			return ov, &ov.Stacks[i], nil
		}
	}
	return nil, nil, inputErr("Packrat doesn't manage %s yet: adopt it first (pkr stack adopt %s)", name, name)
}

// unused refuses a folder that anything uses: a stack, a container, a
// share, another job or a mount inside it. The stack in except may (it is being deleted).
// mount: the folder itself is a mount point.
func (m *Manager) unused(ctx context.Context, q Request, ov *Overview, dir, except string) (mount bool, err error) {
	if err := m.folderFree(q.self, dir); err != nil {
		return false, err
	}
	for _, s := range ov.Stacks {
		if s.Name == except {
			continue
		}
		if s.ConfigError != "" {
			return false, inputErr("%s's compose file can't be read, so Packrat can't tell whether it uses %s: fix it first (%s)", s.Name, dir, s.ConfigError)
		}
		for _, f := range append(slices.Clone(s.Files), s.Dir, s.StacksDir) {
			if f != "" && under(f, dir) {
				return false, inputErr("%s lives in %s", s.Name, dir)
			}
		}
		for _, mt := range s.Mounts {
			if mt.Kind == "bind" && under(mt.Host, dir) {
				return false, inputErr("%s uses %s", s.Name, mt.Host)
			}
		}
	}
	ctrs, err := m.usage(ctx)
	if err != nil {
		return false, fmt.Errorf("checking what the containers use: %w", err)
	}
	for _, c := range ctrs {
		if except != "" && c.Config.Labels["com.docker.compose.project"] == except {
			continue
		}
		for _, mt := range c.Mounts {
			if mt.Type == "bind" && under(mt.Source, dir) {
				return false, inputErr("the container %s uses %s", strings.TrimPrefix(c.Name, "/"), mt.Source)
			}
		}
	}
	if m.Shared != nil {
		if s := m.Shared(ctx, dir); len(s) > 0 {
			return false, inputErr("%s is shared (%s): remove the share first", dir, strings.Join(s, ", "))
		}
	}
	mts, err := m.mountsUnder(dir)
	if err != nil {
		return false, fmt.Errorf("reading the mounts: %w", err)
	}
	for _, p := range mts {
		if p != dir {
			return false, inputErr("something is mounted at %s: unmount it first", p)
		}
		mount = true
	}
	return mount, nil
}

// mountsUnder: what is mounted at dir or inside it.
func (m *Manager) mountsUnder(dir string) ([]string, error) {
	b, err := m.Host.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) > 4 {
			if p := strings.ReplaceAll(f[4], `\040`, " "); under(p, dir) {
				out = append(out, p)
			}
		}
	}
	return out, nil
}

// measure counts a folder, for at most 20 seconds; a count is good for two
// minutes. A job that plans again doesn't count: the size isn't in the
// revision, and the other jobs would wait.
func (m *Manager) measure(ctx context.Context, q Request, dir string) (Size, error) {
	if q.self != 0 {
		return Size{}, nil
	}
	m.sizeMu.Lock()
	c, ok := m.sizes[dir]
	m.sizeMu.Unlock()
	if ok && m.now().Sub(c.at) < 2*time.Minute {
		return c.Size, nil
	}
	tree := m.Tree
	if tree == nil {
		tree = treeSize
	}
	s, err := tree(ctx, dir)
	if err != nil {
		return s, err
	}
	m.sizeMu.Lock()
	defer m.sizeMu.Unlock()
	if m.sizes == nil {
		m.sizes = map[string]measured{}
	}
	m.sizes[dir] = measured{s, m.now()}
	return s, nil
}

func treeSize(ctx context.Context, dir string) (Size, error) {
	var s Size
	until := tz.Now().Add(20 * time.Second)
	// the slash: a stacks folder can be a symlink
	err := filepath.WalkDir(dir+"/", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == dir+"/" {
				return err
			}
			return nil // gone since it was listed: the stack runs
		}
		if ctx.Err() != nil || tz.Now().After(until) {
			s.Partial = true
			return fs.SkipAll
		}
		if d.Type().IsRegular() {
			if i, err := d.Info(); err == nil {
				s.Bytes += i.Size()
				s.Files++
			}
		}
		return nil
	})
	return s, err
}

// space is what is free where dir is, or will be.
func (m *Manager) space(dir string) (int64, error) {
	if m.Free != nil {
		return m.Free(dir)
	}
	for {
		var st syscall.Statfs_t
		err := syscall.Statfs(dir, &st)
		if err == nil {
			return int64(st.Bavail) * int64(st.Bsize), nil
		}
		if err != syscall.ENOENT || dir == "/" {
			return 0, err
		}
		dir = path.Dir(dir)
	}
}

// systemPath: what every other stack mounts from the system itself, not
// worth a line in the review.
func systemPath(p string) bool {
	for _, d := range []string{"/etc", "/dev", "/proc", "/sys", "/run", "/var/run", "/usr"} {
		if under(p, d) {
			return true
		}
	}
	return false
}

func lineList(n []int) string {
	var s []string
	for _, x := range n {
		s = append(s, fmt.Sprint(x))
	}
	return strings.Join(s, ", ")
}
