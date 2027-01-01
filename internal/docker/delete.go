package docker

// Deleting a stack (owner, 2026-12-22): its containers and network go and
// Packrat forgets it; its folder and its Docker volumes only when asked,
// each with its size, and never while something else uses them. A folder
// that is a ZFS dataset of its own is destroyed, with its snapshots (owner,
// 2026-12-31). Folders outside the stack's own are never touched.

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"

	"packrat/internal/config"
	"packrat/internal/datasets"
	"packrat/internal/jobs"
	"packrat/internal/sys"
)

// DeletePlan is what goes with a stack, and what could.
type DeletePlan struct {
	Containers []string `json:"containers"`
	// Dir is its own folder; NoFolder says why it can't be deleted.
	Dir      string `json:"dir"`
	Bytes    int64  `json:"bytes"`
	Files    int64  `json:"files"`
	Partial  bool   `json:"partial,omitempty"`
	NoFolder string `json:"no_folder,omitempty"`
	// Dataset is the ZFS dataset the folder is, destroyed with it, and its
	// snapshots.
	Dataset   string `json:"dataset,omitempty"`
	Snapshots int    `json:"snapshots,omitempty"`
	Oldest    string `json:"oldest_snapshot,omitempty"`
	// Volumes are its own Docker volumes; NoVolumes says why they can't be
	// deleted.
	Volumes   []DeleteVolume `json:"volumes"`
	NoVolumes string         `json:"no_volumes,omitempty"`
	// Stays: folders outside its own that it used.
	Stays []string `json:"stays,omitempty"`
}

// DeleteVolume is one of the stack's volumes. Bytes: -1 when not known.
type DeleteVolume struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

func (m *Manager) planDelete(ctx context.Context, q Request, pl *Plan, rec config.Stacks) error {
	ov, s, err := m.managed(ctx, q.Name)
	if err != nil {
		return err
	}
	if len(s.Files) == 0 {
		return inputErr("%s has no compose file on record", q.Name)
	}
	if s.ConfigError != "" && len(s.Containers) > 0 {
		return inputErr("%s's compose file can't be read, so Docker can't take its containers down: fix it first (%s)", q.Name, s.ConfigError)
	}
	dir := path.Dir(s.Files[0])
	d := &DeletePlan{Dir: dir, Containers: []string{}, Volumes: []DeleteVolume{}}
	pl.Delete = d
	down, err := m.planDown(ctx, pl, s)
	if err != nil {
		return err
	}
	for _, mt := range s.Mounts {
		if mt.Kind == "bind" && !under(mt.Host, dir) && !systemPath(mt.Host) && !slices.Contains(d.Stays, mt.Host) {
			d.Stays = append(d.Stays, mt.Host)
		}
	}
	m.deleteVolumes(ctx, ov, s, d)
	if q.Volumes && d.NoVolumes != "" {
		return inputErr("%s: its volumes can't be deleted", d.NoVolumes)
	}
	if q.Volumes {
		// the revision holds which volumes go, and that they are the same
		// ones (#391)
		if pl.content, err = m.volumesIdentity(ctx, s, d); err != nil {
			return err
		}
	}
	// its folder
	mount := false
	if d.NoFolder != "" {
		// said by planDown
	} else if !sys.StackHome(dir) || strings.Count(dir, "/") < 2 {
		d.NoFolder = dir + " is a system folder, or the top of a disk"
	} else if mount, err = m.unused(ctx, q, ov, dir, s.Name); err != nil {
		d.NoFolder = strings.TrimPrefix(err.Error(), ErrInput.Error()+": ")
	}
	var destroy *datasets.Destroy
	if mount && d.NoFolder == "" {
		if destroy, err = m.ownDataset(ctx, dir, d); err != nil {
			return err
		}
	}
	if q.Folder && d.NoFolder != "" {
		return inputErr("the folder can't be deleted: %s", d.NoFolder)
	}
	if d.NoFolder == "" {
		size, err := m.measure(ctx, q, dir)
		if err != nil && q.Folder {
			return fmt.Errorf("measuring %s: %w", dir, err)
		}
		d.Bytes, d.Files, d.Partial = size.Bytes, size.Files, size.Partial
	}
	job := &jobs.DiskJob{Task: "delete-stack", Title: "Delete " + q.Name, Disks: []string{jobs.StackLock(q.Name)}, Steps: []jobs.Step{reviewStep()}}
	pl.Pkr = "pkr stack delete " + q.Name
	if s.ConfigError == "" {
		job.Steps = append(job.Steps, jobs.Step{Kind: "unit", Label: "Remove the containers of " + q.Name, Cmd: append([]string{"docker"}, s.args(down...)...)})
		if q.Volumes {
			// by name, not down --volumes: what that takes depends on
			// whether the stack has containers just then
			for _, v := range d.Volumes {
				job.Steps = append(job.Steps, jobs.Step{Kind: "unit", Label: "Delete the volume " + v.Name, Cmd: []string{"docker", "volume", "rm", v.Name}})
			}
		}
	} else if q.Volumes {
		return inputErr("%s's compose file can't be read, so Docker can't tell which volumes are its own: fix it first, or delete the stack and its folder, and then its volumes on the Volumes tab", q.Name)
	}
	if q.Volumes {
		pl.Pkr += " --volumes"
	}
	if q.Folder {
		job.Disks = append(job.Disks, jobs.StackFolder(dir))
		pl.Pkr += " --folder"
		cmd, label := sys.StackRemoveCmd(dir), "Delete "+dir
		if destroy != nil {
			cmd, label = destroy.Cmd, "Destroy "+d.Dataset
			// the datasets and snapshots that go are the reviewed ones
			ids, err := json.Marshal(destroy.Identity)
			if err != nil {
				return err
			}
			pl.content += string(ids)
			note := dir + " is the ZFS dataset " + d.Dataset + ": it is destroyed, with everything in it."
			if d.Snapshots > 0 {
				note = dir + " is the ZFS dataset " + d.Dataset + ": it is destroyed, with everything in it and its " + count(d.Snapshots, "snapshot") + ", so nothing can be restored from them."
			}
			pl.Notes = append(pl.Notes, note)
			if destroy.Busy != "" {
				pl.Warnings = append(pl.Warnings, "In use now: "+destroy.Busy+". ZFS can't destroy a dataset with files open: close them first, or the stack ends up down with its dataset still there.")
			}
		} else if mount {
			cmd = sys.StackEmptyCmd(dir)
			pl.Notes = append(pl.Notes, dir+" is a mount point: its files go, and it stays, empty.")
		}
		job.Steps = append(job.Steps, jobs.Step{Kind: "unit", Label: label, Cmd: cmd})
		if destroy == nil {
			pl.Notes = append(pl.Notes, "Snapshots taken earlier keep what they hold.")
		} else if len(destroy.Follows) > 0 {
			job.Steps = append(job.Steps, jobs.Step{Kind: "plans-gone", Label: "Update the backup plans and sync jobs", Gone: &destroy.Gone, New: strings.Join(destroy.Follows, "\n")})
			pl.Notes = append(pl.Notes, "The backup plans and sync jobs that use the dataset are updated once it's gone.")
		}
	} else {
		pl.Notes = append(pl.Notes, "Its folder stays: "+dir+". You can start it again from there, or with New stack.")
	}
	if len(d.Volumes) > 0 && !q.Volumes {
		pl.Notes = append(pl.Notes, "Its Docker volumes stay. You can delete them later on the Volumes tab, once no stack's compose file names them.")
	}
	if len(d.Stays) > 0 {
		pl.Notes = append(pl.Notes, "Not touched: "+strings.Join(d.Stays, ", ")+". Folders outside the stack's own always stay.")
	}
	if s.MovedFrom != "" {
		pl.Notes = append(pl.Notes, "The folder it was moved from, "+s.MovedFrom+", stays too. To have Packrat delete it, do that first.")
	}
	if i := slices.IndexFunc(rec.Stacks, func(x config.Stack) bool { return x.Name == q.Name }); i >= 0 && len(rec.Stacks[i].Ports) > 0 {
		pl.Notes = append(pl.Notes, "The firewall ports Packrat opened for it ("+strings.Join(rec.Stacks[i].Ports, ", ")+") stay open: close them on the Network page if nothing else needs them.")
	}
	if q.Folder || q.Volumes {
		pl.Warnings = append(pl.Warnings, "This deletes data for good: there is no undo.")
	}
	job.Steps = append(job.Steps, jobs.Step{Kind: "stack-record", Label: "Forget " + q.Name, Record: &jobs.StackRecord{Drop: []string{q.Name}}})
	for _, x := range job.Steps {
		pl.Commands = append(pl.Commands, x.Text())
	}
	pl.job = job
	return nil
}

// planDown is the docker compose command that takes a stack's containers
// down, and puts on the plan which go (see takeDown). When some stay, so do
// the folder and the volumes, which they may use.
func (m *Manager) planDown(ctx context.Context, pl *Plan, s *Stack) ([]string, error) {
	d := pl.Delete
	t, err := m.takeDown(ctx, s)
	if err != nil {
		return nil, err
	}
	if len(t.foreign) == 0 {
		if len(t.runs) > 0 {
			return nil, inputErr("still running: %s, made with docker compose run for a service the compose file no longer has. Docker doesn't take that down with the stack: stop it first (docker stop %s)", strings.Join(t.runs, ", "), strings.Join(t.runs, " "))
		}
		d.Containers, pl.leftovers = append(t.own, t.rest...), t.rest
		return t.down(), nil
	}
	d.Containers, pl.leftovers = append(d.Containers, t.own...), append(t.rest, t.foreign...)
	why := strings.Join(t.foreign, ", ") + " in the same Compose project came from another compose file"
	pl.Warnings = append(pl.Warnings, "These containers stay: "+strings.Join(pl.leftovers, ", ")+". "+why+", and Docker can't remove the stack's own leftovers without it. Remove what you don't need with docker rm.")
	d.NoFolder = why + ", so Packrat can't tell what still uses it"
	d.NoVolumes = d.NoFolder
	return t.down(), nil
}

// ownDataset plans destroying the ZFS dataset mounted at dir, and says in d
// what goes with it, or why it can't. Nil: dir isn't one (another
// filesystem, a pool's top dataset, or a dataset mounted elsewhere too).
func (m *Manager) ownDataset(ctx context.Context, dir string, d *DeletePlan) (*datasets.Destroy, error) {
	if m.Datasets == nil {
		return nil, nil
	}
	name, err := m.datasetAt(dir)
	if err != nil {
		return nil, fmt.Errorf("reading the mounts: %w", err)
	}
	if name == "" {
		return nil, nil
	}
	p, err := m.Datasets.Plan(ctx, datasets.Request{Action: "destroy", Name: name})
	if err != nil {
		d.NoFolder = "the dataset " + name + " can't be checked (" + strings.TrimPrefix(err.Error(), datasets.ErrInput.Error()+": ") + ")"
		return nil, nil
	}
	des, ok := p.Destroy()
	if !ok {
		return nil, fmt.Errorf("no plan to destroy %s", name)
	}
	d.Dataset, d.Snapshots, d.Oldest = name, p.Loses.Snapshots, p.Loses.Oldest
	switch {
	case len(p.Loses.Children) > 0:
		// not mounted here, or unused would have named their folders
		d.NoFolder = "other datasets are inside " + name + ": " + strings.Join(p.Loses.Children, ", ") + ". Move or destroy them first"
	case p.Blocked != "":
		d.NoFolder = name + ": " + p.Blocked
	}
	return &des, nil
}

// datasetAt is the ZFS dataset inside a pool that is mounted at dir, whole
// and nowhere else.
func (m *Manager) datasetAt(dir string) (string, error) {
	b, err := m.Host.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return "", err
	}
	name, at, of := "", 0, map[string]int{}
	for _, l := range strings.Split(string(b), "\n") {
		pre, post, ok := strings.Cut(l, " - ")
		f, g := strings.Fields(pre), strings.Fields(post)
		if !ok || len(f) < 5 || len(g) < 2 {
			continue
		}
		if g[0] == "zfs" {
			of[g[1]]++
		}
		if strings.ReplaceAll(f[4], `\040`, " ") == dir {
			at++
			name = ""
			if g[0] == "zfs" && f[3] == "/" && sys.ChildDataset(g[1]) {
				name = g[1]
			}
		}
	}
	if at != 1 || of[name] != 1 {
		return "", nil
	}
	return name, nil
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// deleteVolumes lists the volumes that go with a stack, the ones Compose
// made for it, and says why they can't when something else needs one, or
// when that can't be told.
func (m *Manager) deleteVolumes(ctx context.Context, ov *Overview, s *Stack, d *DeletePlan) {
	res, err := m.engineResources(ctx)
	if err != nil || !res.Running {
		// an empty list would look like a stack with no volumes, and down
		// --volumes would still delete them (#394)
		d.NoVolumes = "Docker's volumes can't be listed right now, so Packrat can't tell what would go"
		if err != nil {
			d.NoVolumes += " (" + err.Error() + ")"
		}
		return
	}
	m.nameVolumes(ctx, ov)
	for _, v := range res.Volumes {
		// every volume labeled as the stack's, also one its compose file no
		// longer names, or names behind a profile;
		// and the unnamed ones its containers made
		unnamed := hexID.MatchString(v.Name) && !slices.Contains(s.refs, v.Name) &&
			slices.ContainsFunc(v.Used, func(u Use) bool { return u.Stack == s.Name })
		if v.project != s.Name && !slices.Contains(s.volumes, v.Name) && !unnamed {
			continue
		}
		d.Volumes = append(d.Volumes, DeleteVolume{Name: v.Name, Bytes: v.Size})
		for _, u := range v.Used {
			if u.Stack != s.Name && d.NoVolumes == "" {
				d.NoVolumes = "the container " + u.Container + " uses the volume " + v.Name + " too"
			}
		}
	}
	if len(d.Volumes) == 0 || d.NoVolumes != "" {
		return
	}
	// a stack that is down has no container on its volumes, and needs them
	// at its next start (#395)
	for _, o := range ov.Stacks {
		if o.Name == s.Name {
			continue
		}
		if o.refsError != "" {
			d.NoVolumes = o.Name + "'s compose file can't be read, so Packrat can't tell whether it uses them: fix it first (" + o.refsError + ")"
			return
		}
		for _, v := range d.Volumes {
			if slices.Contains(o.refs, v.Name) {
				d.NoVolumes = "the stack " + o.Name + " uses the volume " + v.Name + " too"
				return
			}
		}
	}
}

// volumesIdentity is what the review says goes: the volumes Compose resolves
// for the stack, made yet or not, and which ones those are now.
func (m *Manager) volumesIdentity(ctx context.Context, s *Stack, d *DeletePlan) (string, error) {
	ids := append([]string{"compose"}, s.volumes...)
	slices.Sort(ids[1:])
	for _, v := range d.Volumes {
		id, err := m.volumeIdentity(ctx, v.Name)
		if err != nil {
			return "", err
		}
		ids = append(ids, id)
	}
	b, err := json.Marshal(ids)
	return string(b), err
}
