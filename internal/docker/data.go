package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"packrat/internal/appdata"
	"packrat/internal/config"
	"packrat/internal/sys"
)

// AppData lists the managed stacks with the folders and volumes a restic
// plan can back up (Phase 18 part 3). sizes: measured too, a few seconds at
// most. plan is the one being made or edited: what the other plans back up
// is left out of a new one's choice.
func (m *Manager) AppData(ctx context.Context, plan string, sizes bool) ([]appdata.Stack, error) {
	ov, err := m.Read(ctx)
	if err != nil {
		return nil, err
	}
	if !ov.Installed {
		return []appdata.Stack{}, nil
	}
	if !ov.Running {
		return nil, fmt.Errorf("the stacks can't be read: %s", ov.Error)
	}
	mi, err := m.Host.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	backups, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	ctrs, err := m.usage(ctx)
	if err != nil {
		return nil, err
	}
	pl := &appdata.Placer{Mounts: appdata.ParseMounts(string(mi)), Subvols: appdata.Subvols(ctx, m.Host), Name: appdata.SnapName(0, "00000000-0000")}
	vols := map[string]volumeAt{}
	users := map[string][]string{} // a folder's or volume's stacks
	for _, s := range ov.Stacks {
		for _, mt := range s.Mounts {
			id := mt.Host
			if mt.Kind == "volume" {
				id = mt.volume
			}
			if id != "" && !slices.Contains(users[id], s.Name) {
				users[id] = append(users[id], s.Name)
			}
		}
	}
	out := []appdata.Stack{}
	for i := range ov.Stacks {
		s := &ov.Stacks[i]
		if !s.Managed {
			continue
		}
		a := appdata.Stack{Name: s.Name, Database: s.Database, Files: s.Files, Parts: []appdata.Part{}}
		for _, c := range s.Containers {
			if c.State == "running" && c.Service != "" && !slices.Contains(a.Services, c.Service) {
				a.Services = append(a.Services, c.Service)
			}
		}
		if s.ConfigError != "" {
			a.Problem = s.ConfigError
		}
		if len(s.Files) == 0 {
			a.Problem = "it has no compose file on record"
			out = append(out, a)
			continue
		}
		dir := path.Dir(s.Files[0])
		add := func(p appdata.Part) {
			if slices.ContainsFunc(a.Parts, func(x appdata.Part) bool { return x.ID == p.ID }) {
				return
			}
			p.Path = m.realPath(p.Path)
			if p.Path == "/" || !sys.BackupSource(p.Path) {
				a.Missed = append(a.Missed, p.ID+" is one of the system’s own folders, so a plan doesn’t take it.")
				return
			}
			p.Live = pl.At(p.Path).Live
			if other := planWith(backups, plan, p.ID, p.Path); p.In && other != "" {
				p.In, p.Plan, p.Why = false, other, "already backed up by the plan "+other
			}
			a.Parts = append(a.Parts, p)
		}
		add(appdata.Part{ID: dir, Path: dir, Kind: appdata.Compose, In: true, Why: "compose folder"})
		for _, mt := range s.Mounts {
			switch {
			case mt.Kind == "bind" && (systemPath(mt.Host) || under(mt.Host, dir)):
			case mt.Kind == "bind":
				p := appdata.Part{ID: mt.Host, Path: mt.Host, Kind: appdata.Folder, In: true}
				if _, err := m.Host.ModTime(mt.Host); err != nil {
					// Docker makes it when the stack starts; or its disk is away
					a.Gone = append(a.Gone, mt.Host)
					a.Missed = append(a.Missed, mt.Host+" doesn’t exist now.")
					continue
				}
				if n := len(users[mt.Host]); n > 1 {
					p.In, p.Why = false, fmt.Sprintf("used by %d stacks", n)
				} else if !writes(s, mt.Host) {
					p.In, p.Why = false, "only read by its containers"
				}
				add(p)
			case mt.volume == "":
				// told below, from the containers
			default:
				v, ok := vols[mt.volume]
				if !ok {
					v = m.volumeAt(ctx, mt.volume)
					vols[mt.volume] = v
				}
				if v.why != "" {
					a.Missed = append(a.Missed, "The volume "+mt.volume+" can’t be backed up: "+v.why+".")
					continue
				}
				p := appdata.Part{ID: mt.volume, Path: v.path, Kind: appdata.Volume, In: true, Why: "Docker volume"}
				if n := len(users[mt.volume]); n > 1 {
					p.Why += fmt.Sprintf(" · used by %d stacks", n)
				}
				add(p)
			}
		}
		// a volume without a name gets a new one when its container is made
		// again: no plan can follow it
		for _, c := range ctrs {
			if c.Config.Labels["com.docker.compose.project"] != s.Name {
				continue
			}
			for _, x := range c.Mounts {
				if t := fmt.Sprintf("%s keeps data in a volume without a name, at %s, which can’t be backed up: name it in the compose file.", strings.TrimPrefix(c.Name, "/"), x.Destination); x.Type == "volume" && hexID.MatchString(x.Name) && !slices.Contains(a.Missed, t) {
					a.Missed = append(a.Missed, t)
				}
			}
		}
		slices.Sort(a.Missed)
		a.Missed = slices.Compact(a.Missed)
		out = append(out, a)
	}
	if sizes {
		m.sizesOf(ctx, out, pl.Mounts)
	}
	return out, nil
}

// planWith is a restic plan other than not that backs up the part id, at p:
// a volume is in it by its name.
func planWith(b config.Backups, not, id, p string) string {
	for _, r := range b.Restic {
		if r.Name != not && r.Enabled && (slices.ContainsFunc(r.Reads(), func(s string) bool { return under(p, s) }) ||
			slices.ContainsFunc(r.Stacks, func(s config.PlanStack) bool { return slices.Contains(s.Folders, id) })) {
			return r.Name
		}
	}
	return ""
}

// writes: a container of the stack can write to the folder.
func writes(s *Stack, host string) bool {
	return slices.ContainsFunc(s.Mounts, func(mt Mount) bool { return mt.Kind == "bind" && mt.Host == host && !mt.ReadOnly })
}

// realPath follows links: restic would store the link, not what it's to.
func (m *Manager) realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return path.Clean(p)
}

type volumeAt struct{ path, why string }

// volumeAt finds a volume's folder on this NAS.
func (m *Manager) volumeAt(ctx context.Context, name string) volumeAt {
	b, err := m.Host.Run(ctx, "docker", "volume", "inspect", name)
	if err != nil {
		return volumeAt{why: "Docker doesn’t have it yet, or can’t read it"}
	}
	var v []struct {
		Driver, Mountpoint string
		Options            map[string]string
	}
	if json.Unmarshal(b, &v) != nil || len(v) != 1 || v[0].Mountpoint == "" {
		return volumeAt{why: "Docker’s answer about it couldn’t be read"}
	}
	if d := v[0].Options["device"]; strings.HasPrefix(d, "/") && strings.Contains(v[0].Options["o"], "bind") {
		return volumeAt{path: path.Clean(d)} // a folder here, under a volume's name
	}
	if v[0].Driver != "local" || v[0].Options["device"] != "" {
		return volumeAt{why: "it isn’t kept on this NAS"}
	}
	return volumeAt{path: v[0].Mountpoint}
}

// Measure is a folder's size, as sizesOf has it (kept two minutes).
func (m *Manager) Measure(ctx context.Context, dir string) (Size, error) {
	return m.measure(ctx, Request{}, dir)
}

// sizesOf measures the parts for a few seconds. One that is a filesystem of
// its own is asked for what it holds; one a plan doesn't take isn't walked:
// a media folder would wake its disks for nothing.
func (m *Manager) sizesOf(ctx context.Context, ss []appdata.Stack, mounts []appdata.Mount) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i := range ss {
		for k := range ss[i].Parts {
			p := &ss[i].Parts[k]
			if slices.ContainsFunc(mounts, func(x appdata.Mount) bool { return x.Target == p.Path }) {
				var st syscall.Statfs_t
				if syscall.Statfs(p.Path, &st) == nil {
					n := int64(st.Blocks-st.Bfree) * st.Bsize
					p.Bytes = &n
				}
				continue
			}
			if !p.In {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if s, err := m.measure(ctx, Request{}, p.Path); err == nil && (!s.Partial || s.Bytes > 0) {
					p.Bytes, p.Partial = &s.Bytes, s.Partial
				}
			}()
		}
	}
	wg.Wait()
}
