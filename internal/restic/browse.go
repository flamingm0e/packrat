package restic

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"packrat/internal/config"
	"packrat/internal/sys"
)

// Restore points (Phase 13, owner 2026-12-16; Q25-Q30): a repository's
// snapshots, browsed folder by folder, downloaded and restored. Reads use
// --no-lock (Q30): they work in read-only mode, during a backup and on an
// append-only server. Folder listings are cached for good by snapshot
// (snapshots never change), so a cloud repository answers once (Q26).

// RepoSnapshot is a snapshot in a repository: a plan's (tagged
// packrat-<plan>), or another restic client's (Plan "").
type RepoSnapshot struct {
	ID    string    `json:"id"`   // short
	Full  string    `json:"full"` // the whole ID
	Time  time.Time `json:"time"`
	Paths []string  `json:"paths"`
	Plan  string    `json:"plan,omitempty"`
	Host  string    `json:"host,omitempty"`
	Added int64     `json:"added_bytes,omitempty"`
	Files int64     `json:"files,omitempty"`
	// Size is what the snapshot holds.
	Size int64 `json:"size_bytes,omitempty"`
	// Settings: a backup of a NAS's settings (Phase 18), Host's.
	Settings bool `json:"settings,omitempty"`
}

// Node is a file or folder in a snapshot. Now compares it with what's at
// the same path on the NAS: gone, different or same ("" when unknown).
type Node struct {
	Name  string    `json:"name"`
	Path  string    `json:"path"`
	Dir   bool      `json:"dir"`
	Type  string    `json:"type"`
	Size  int64     `json:"size"`
	MTime time.Time `json:"mtime"`
	UID   int       `json:"uid"`
	GID   int       `json:"gid"`
	User  string    `json:"user,omitempty"`
	Group string    `json:"group,omitempty"`
	Perms string    `json:"permissions,omitempty"`
	Now   string    `json:"now,omitempty"`
}

// repoNamed finds a repository.
func (m *Manager) repoNamed(name string) (config.ResticRepo, config.Backups, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return config.ResticRepo{}, cfg, err
	}
	r, ok := cfg.Repo(name)
	if !ok {
		return r, cfg, inputErr("there is no restic repository %s", name)
	}
	return r, cfg, nil
}

// RepoSnapshots lists every snapshot in a repository, newest first. The
// list is kept like a plan's (snapshotsFor): an older one is returned and
// read again behind the request; fresh reads again and waits.
func (m *Manager) RepoSnapshots(ctx context.Context, name string, fresh bool) ([]RepoSnapshot, error) {
	snaps, _, err := m.RepoSnapshotsWithin(ctx, name, fresh, nil)
	return snaps, err
}

// RepoSnapshotsWithin is RepoSnapshots that stops waiting at late: ready
// is false when the repository hasn't answered by then, and the list is
// the one from before (none the first time). For pages that show a
// repository's snapshots beside other things and mustn't wait for it.
func (m *Manager) RepoSnapshotsWithin(ctx context.Context, name string, fresh bool, late <-chan time.Time) (snaps []RepoSnapshot, ready bool, err error) {
	r, _, err := m.repoNamed(name)
	if err != nil {
		return nil, true, err
	}
	ctx = context.WithoutCancel(ctx) // the read outlives the request that started it
	c, ready := m.repos.GetWithin(name, m.now(), snapshotsFor, fresh, late, func() cachedRepo { return m.readRepoSnapshots(ctx, r) })
	if c.snaps == nil {
		c.snaps = []RepoSnapshot{}
	}
	return c.snaps, ready, c.err
}

// readRepoSnapshots asks restic for a repository's snapshots, for at most
// connectTimeout (see readSnapshots).
func (m *Manager) readRepoSnapshots(ctx context.Context, r config.ResticRepo) cachedRepo {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	out, err := m.Host.RunEnv(ctx, repoEnv(r), "restic", append(repoCommon(r), "snapshots", "--json", "--no-lock")...)
	c := cachedRepo{snaps: []RepoSnapshot{}}
	if err != nil {
		c.err = errors.New(explain(err))
		var ee *sys.ExitError
		if ctx.Err() != nil && !(errors.As(err, &ee) && serverWords(ee.Stderr) != "") {
			c.err = errors.New(unreachable())
		} else if r.Repo.Kind == "linked" {
			c.err = linkedWords(r.Repo.System, err)
		}
	} else {
		var raw []struct {
			ID       string    `json:"id"`
			ShortID  string    `json:"short_id"`
			Time     time.Time `json:"time"`
			Paths    []string  `json:"paths"`
			Tags     []string  `json:"tags"`
			Hostname string    `json:"hostname"`
			Summary  *struct {
				DataAdded       int64 `json:"data_added"`
				TotalFilesProcd int64 `json:"total_files_processed"`
				TotalBytes      int64 `json:"total_bytes_processed"`
			} `json:"summary"`
		}
		if err := json.Unmarshal(out, &raw); err != nil {
			c.err = fmt.Errorf("restic snapshots: %w", err)
		}
		for _, s := range raw {
			v := RepoSnapshot{ID: s.ShortID, Full: s.ID, Time: s.Time, Paths: s.Paths, Host: s.Hostname}
			for _, t := range s.Tags {
				if p, ok := strings.CutPrefix(t, "packrat-"); ok {
					v.Plan = p
				}
				v.Settings = v.Settings || t == sys.SettingsTag
			}
			if s.Summary != nil {
				v.Added, v.Files, v.Size = s.Summary.DataAdded, s.Summary.TotalFilesProcd, s.Summary.TotalBytes
			}
			c.snaps = append(c.snaps, v)
		}
		sort.Slice(c.snaps, func(i, j int) bool { return c.snaps[i].Time.After(c.snaps[j].Time) })
	}
	return c
}

type cachedRepo struct {
	snaps []RepoSnapshot
	err   error
}

// snapshotID checks a snapshot ID as restic prints it (short or whole).
func snapshotID(id string) error {
	if !sys.ResticSnapshotID(id) {
		return inputErr("%q isn't a snapshot ID", id)
	}
	return nil
}

// cleanPath checks an absolute path in a snapshot.
func cleanPath(p string) (string, error) {
	if !strings.HasPrefix(p, "/") {
		return "", inputErr("give the full path of a folder in the snapshot, like /NASPool/photos")
	}
	c := path.Clean(p)
	if !sys.ResticPath(c) {
		return "", inputErr("%q can't be read from a snapshot", p)
	}
	return c, nil
}

// maxListings is how many folder listings are kept (each snapshot's
// folders never change).
const maxListings = 500

// Ls lists a folder in a snapshot: its folders first, then files, by
// name. Each entry says how it compares with the NAS now.
func (m *Manager) Ls(ctx context.Context, repo, id, dir string) ([]Node, error) {
	r, _, err := m.repoNamed(repo)
	if err != nil {
		return nil, err
	}
	if err := snapshotID(id); err != nil {
		return nil, err
	}
	if dir, err = cleanPath(dir); err != nil {
		return nil, err
	}
	key := repo + "|" + RepoArg(r.Repo) + "|" + id + "|" + dir
	m.cacheMu.Lock()
	nodes, ok := m.listings[key]
	m.cacheMu.Unlock()
	if !ok {
		out, err := m.Host.RunEnv(ctx, repoEnv(r), "restic", append(repoCommon(r), "ls", "--json", "--no-lock", id, dir)...)
		if err != nil {
			return nil, errors.New(explain(err))
		}
		nodes = parseLs(out, dir)
		m.cacheMu.Lock()
		if m.listings == nil || len(m.listings) >= maxListings {
			m.listings = map[string][]Node{}
		}
		m.listings[key] = nodes
		m.cacheMu.Unlock()
	}
	out := slices.Clone(nodes)
	for i := range out {
		out[i].Now = m.compare(out[i])
	}
	return out, nil
}

// parseLs reads restic ls --json: a snapshot line, then the folder itself
// and what's directly in it.
func parseLs(out []byte, dir string) []Node {
	nodes := []Node{}
	for _, l := range strings.Split(string(out), "\n") {
		var n struct {
			StructType string    `json:"struct_type"`
			Name       string    `json:"name"`
			Type       string    `json:"type"`
			Path       string    `json:"path"`
			Size       int64     `json:"size"`
			MTime      time.Time `json:"mtime"`
			UID        int       `json:"uid"`
			GID        int       `json:"gid"`
			User       string    `json:"user"`
			Group      string    `json:"group"`
			Perms      string    `json:"permissions"`
		}
		if json.Unmarshal([]byte(l), &n) != nil || n.StructType != "node" || n.Path == dir || path.Dir(n.Path) != dir {
			continue
		}
		nodes = append(nodes, Node{Name: n.Name, Path: n.Path, Dir: n.Type == "dir", Type: n.Type, Size: n.Size, MTime: n.MTime.UTC(), UID: n.UID, GID: n.GID, User: n.User, Group: n.Group, Perms: n.Perms})
	}
	sort.SliceStable(nodes, func(i, j int) bool {
		if nodes[i].Dir != nodes[j].Dir {
			return nodes[i].Dir
		}
		return strings.ToLower(nodes[i].Name) < strings.ToLower(nodes[j].Name)
	})
	return nodes
}

// compare says how a node compares with the same path on the NAS: gone,
// different (a file whose time changed) or same.
func (m *Manager) compare(n Node) string {
	t, err := m.Host.ModTime(n.Path)
	switch {
	case err != nil:
		return "gone"
	case n.Dir:
		return "same"
	case t.Truncate(time.Second).Equal(n.MTime.Truncate(time.Second)):
		return "same"
	}
	return "different"
}

// Stat is when a path on the NAS was last changed (for Earlier versions).
func (m *Manager) Stat(p string) (time.Time, error) { return m.Host.ModTime(p) }

// Dump streams a file from a snapshot, or a folder's contents as a .zip;
// it reports which.
func (m *Manager) Dump(ctx context.Context, repo, id, p string, isDir bool, w io.Writer) error {
	r, _, err := m.repoNamed(repo)
	if err != nil {
		return err
	}
	if err := snapshotID(id); err != nil {
		return err
	}
	if p, err = cleanPath(p); err != nil {
		return err
	}
	if err := m.notSettings(ctx, repo, id); err != nil {
		return err
	}
	args := append(repoCommon(r), "dump", "--no-lock", id, p)
	if isDir {
		// the folder's contents at the top of the archive
		args = append(repoCommon(r), "dump", "--no-lock", "--archive", "zip", id+":"+p, "/")
	}
	if err := m.Host.StreamEnv(ctx, repoEnv(r), w, "restic", args...); err != nil {
		return errors.New(explain(err))
	}
	return nil
}

// Found is a file's copy in one snapshot (restic find).
type Found struct {
	Snapshot string    `json:"snapshot"` // short ID
	Time     time.Time `json:"time"`     // the snapshot's
	Size     int64     `json:"size"`
	MTime    time.Time `json:"mtime"`
}

// Find looks for a file in a repository's snapshots of one plan (Q27:
// the newest 12, in one restic find), newest first.
func (m *Manager) Find(ctx context.Context, repo, plan, p string) ([]Found, error) {
	r, _, err := m.repoNamed(repo)
	if err != nil {
		return nil, err
	}
	if p, err = cleanPath(p); err != nil {
		return nil, err
	}
	snaps, err := m.RepoSnapshots(ctx, repo, false)
	if err != nil {
		return nil, err
	}
	args := append(repoCommon(r), "find", "--json", "--no-lock")
	when := map[string]time.Time{}
	n := 0
	for _, s := range snaps {
		if s.Plan != plan || n == 12 {
			continue
		}
		args = append(args, "--snapshot", s.ID)
		when[s.Full] = s.Time
		n++
	}
	if n == 0 {
		return []Found{}, nil
	}
	out, err := m.Host.RunEnv(ctx, repoEnv(r), "restic", append(args, p)...)
	if err != nil {
		return nil, errors.New(explain(err))
	}
	var raw []struct {
		Snapshot string `json:"snapshot"`
		Matches  []struct {
			Path  string    `json:"path"`
			Type  string    `json:"type"`
			Size  int64     `json:"size"`
			MTime time.Time `json:"mtime"`
		} `json:"matches"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("restic find: %w", err)
	}
	found := []Found{}
	for _, s := range raw {
		for _, x := range s.Matches {
			if x.Path == p && x.Type == "file" {
				found = append(found, Found{Snapshot: s.Snapshot[:min(8, len(s.Snapshot))], Time: when[s.Snapshot], Size: x.Size, MTime: x.MTime.UTC()})
			}
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].Time.After(found[j].Time) })
	return found, nil
}

// SharePlans lists the restic plans whose snapshots belong to a share's
// folder (Q28: one of the plan's sources is the folder or above it), with
// their repositories.
func (m *Manager) SharePlans(folder string) []config.ResticPlan {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil
	}
	folder = path.Clean(folder)
	var out []config.ResticPlan
	for _, p := range cfg.Restic {
		if _, ok := cfg.Repo(p.Repository); !ok {
			continue
		}
		if slices.ContainsFunc(p.Reads(), func(s string) bool { return folder == s || strings.HasPrefix(folder, s+"/") }) {
			out = append(out, p)
		}
	}
	return out
}

// ---- Restore ------------------------------------------------------------------

// RestoreRequest restores files and folders from a snapshot: to where
// they were (To ""), or into another folder on a pool.
type RestoreRequest struct {
	Repository string   `json:"repository"`
	Snapshot   string   `json:"snapshot"`
	Paths      []string `json:"paths"`
	To         string   `json:"to,omitempty"`
	Revision   string   `json:"revision,omitempty"`
}

// RestorePlan is what a restore will do.
type RestorePlan struct {
	RestoreRequest
	Bytes    int64    `json:"bytes"`           // what's restored
	Free     int64    `json:"free"`            // free space where it goes
	Cloud    string   `json:"cloud,omitempty"` // where it downloads from, when that's not this NAS
	Commands []string `json:"commands"`
	Notes    []string `json:"notes,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Pkr      string   `json:"pkr"`
	Revision string   `json:"revision"`
	// Mount is the target pool's mount point: the staging folder is there.
	Mount string `json:"mount"`
	// Into: each path's folder it's restored into.
	Into map[string]string `json:"into"`
}

// PoolFree reports a folder's pool's mount point and free bytes (Q29).
type PoolFree func(ctx context.Context, dir string) (mount string, free int64, err error)

// PlanRestore reviews a restore: the selection's size (from restic ls
// --recursive for a folder), the room where it goes, the staging folder.
// Allowed in read-only mode.
func (m *Manager) PlanRestore(ctx context.Context, q RestoreRequest, pool PoolFree) (*RestorePlan, error) {
	r, _, err := m.repoNamed(q.Repository)
	if err != nil {
		return nil, err
	}
	if err := snapshotID(q.Snapshot); err != nil {
		return nil, err
	}
	if err := m.notSettings(ctx, q.Repository, q.Snapshot); err != nil {
		return nil, err
	}
	if len(q.Paths) == 0 {
		return nil, inputErr("pick the files and folders to restore")
	}
	if len(q.Paths) > 200 {
		return nil, inputErr("restore up to 200 items at a time (a folder counts as one)")
	}
	pl := &RestorePlan{RestoreRequest: q, Commands: []string{}, Into: map[string]string{}}
	pl.Paths = nil
	seen := map[string]bool{}
	for _, p := range q.Paths {
		c, err := cleanPath(p)
		if err != nil {
			return nil, err
		}
		if c == "/" || seen[c] {
			continue
		}
		seen[c] = true
		pl.Paths = append(pl.Paths, c)
	}
	sort.Strings(pl.Paths)
	// an item inside a picked folder comes back with it
	pl.Paths = slices.DeleteFunc(pl.Paths, func(p string) bool {
		return slices.ContainsFunc(pl.Paths, func(o string) bool { return strings.HasPrefix(p, o+"/") })
	})
	if q.To != "" {
		to := path.Clean(q.To)
		if !sys.ShareDir(to) && !sys.MountDir(to) {
			return nil, inputErr("restore into a folder on a pool or a single disk, like /NASPool/restored")
		}
		pl.To = to
	}
	// each item's size, and where it goes
	for _, p := range pl.Paths {
		nodes, err := m.Ls(ctx, q.Repository, q.Snapshot, path.Dir(p))
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(nodes, func(n Node) bool { return n.Path == p })
		if i < 0 {
			return nil, inputErr("%s isn't in the snapshot %s", p, q.Snapshot)
		}
		if nodes[i].Dir {
			out, err := m.Host.RunEnv(ctx, repoEnv(r), "restic", append(repoCommon(r), "ls", "--json", "--no-lock", "--recursive", q.Snapshot, p)...)
			if err != nil {
				return nil, errors.New(explain(err))
			}
			for _, l := range strings.Split(string(out), "\n") {
				var n struct {
					StructType string `json:"struct_type"`
					Type       string `json:"type"`
					Size       int64  `json:"size"`
				}
				if json.Unmarshal([]byte(l), &n) == nil && n.StructType == "node" && n.Type == "file" {
					pl.Bytes += n.Size
				}
			}
		} else {
			pl.Bytes += nodes[i].Size
		}
		into := pl.To
		if into == "" {
			into = path.Dir(p)
		}
		pl.Into[p] = into
	}
	// one filesystem takes it all: the staging folder is on it (a ZFS
	// dataset is a filesystem of its own), so the move is a rename that
	// keeps owners and ACLs
	mounts := map[string]bool{}
	for p, into := range pl.Into {
		// the move needs the folder: refused here, not after the download
		if _, err := m.Host.ModTime(into); err != nil {
			if pl.To != "" {
				return nil, inputErr("%s isn't there: make the folder first, or pick another", into)
			}
			return nil, inputErr("%s isn't there any more: restore the folder %s instead (it comes back with %s), or restore into another folder", into, into, path.Base(p))
		}
		dir := into
		poolMount, free, err := pool(ctx, dir)
		if err != nil {
			return nil, err
		}
		mount := m.fsMount(dir)
		if mount != poolMount && !strings.HasPrefix(mount, poolMount+"/") {
			mount = poolMount
		}
		if mount != poolMount {
			// a dataset is a filesystem of its own, and its quota may leave
			// less room than its pool has: the download lands there (#371)
			if free, err = m.free(mount); err != nil {
				return nil, fmt.Errorf("reading the free space on %s: %w", mount, err)
			}
		}
		mounts[mount] = true
		pl.Mount, pl.Free = mount, free
	}
	if len(mounts) > 1 {
		return nil, inputErr("these items were on different filesystems (datasets or pools): restore them in two goes, or into one folder")
	}
	if !sys.ShareDir(pl.Mount) && !sys.MountDir(pl.Mount) {
		return nil, inputErr("%s isn't on a pool or a single disk: restore into a folder on one", pl.Mount)
	}
	if room := pl.Free - pl.Free/50; pl.Bytes > room { // keep 2% free
		return nil, inputErr("the selection is %s and %s has %s free: restore less at a time, or somewhere else", human(pl.Bytes), pl.Mount, human(pl.Free))
	}
	stage := sys.RestoreStage(pl.Mount, 0)
	cmd := "restic -r " + RepoArg(r.Repo) + " restore " + q.Snapshot + " --target " + path.Dir(stage) + "/job-<id> --exclude-xattr security.selinux"
	for _, p := range pl.Paths {
		cmd += " --include " + p
	}
	pl.Commands = append(pl.Commands, cmd)
	for _, p := range pl.Paths {
		taken := map[string]bool{path.Base(p): true} // the name a taken one gets
		pl.Commands = append(pl.Commands, "move "+path.Dir(stage)+"/job-<id>"+p+" into "+pl.Into[p]+" (as "+path.Base(p)+", or "+sys.RestoredName(path.Base(p), func(n string) bool { return taken[n] })+" if that's taken)")
	}
	pl.Commands = append(pl.Commands, "remove "+path.Dir(stage)+"/job-<id>")
	if r.Repo.Kind != "local" {
		pl.Cloud = Where(r.Repo)
		what := map[string]string{"b2": "Backblaze B2 charges for downloads past its free allowance.", "s3": "Your S3 provider may charge for downloads."}[r.Repo.Kind]
		pl.Notes = append(pl.Notes, strings.TrimSpace("Downloads "+human(pl.Bytes)+" from "+Where(r.Repo)+". "+what))
	}
	pl.Notes = append(pl.Notes, fmt.Sprintf("Needs %s on %s: %s free.", human(pl.Bytes), pl.Mount, human(pl.Free)),
		"restic restores into "+path.Dir(stage)+" first (root only), keeping owners and permissions, then the files move into place. A name that's taken gets (restored): nothing is overwritten.",
		"Runs as a job: you can leave this page.")
	pl.Pkr = "pkr restic restore " + q.Repository + " " + q.Snapshot + " " + strings.Join(pl.Paths, " ")
	if pl.To != "" {
		pl.Pkr += " --to " + pl.To
	}
	h := sha256.New()
	b, _ := json.Marshal([]any{pl.Repository, RepoArg(r.Repo), pl.Snapshot, pl.Paths, pl.Into, pl.Mount, pl.Bytes})
	h.Write(b)
	pl.Revision = hex.EncodeToString(h.Sum(nil))[:16]
	return pl, nil
}

// free is the room on the filesystem mounted at mount.
func (m *Manager) free(mount string) (int64, error) {
	if m.Free != nil {
		return m.Free(mount)
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(mount, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

// fsMount is the mount point of the filesystem that holds dir: the
// deepest one in /proc/mounts ("" when it can't be read).
func (m *Manager) fsMount(dir string) string {
	b, err := m.Host.ReadFile("/proc/mounts")
	if err != nil {
		return ""
	}
	best := ""
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		mp := unescapeMount(f[1])
		if (dir == mp || strings.HasPrefix(dir, strings.TrimSuffix(mp, "/")+"/")) && len(mp) > len(best) {
			best = mp
		}
	}
	return best
}

// unescapeMount reads /proc/mounts' octal escapes (\040 is a space).
func unescapeMount(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// existing is dir, or its nearest folder that exists (a restored folder's
// parent may be gone too: it's made when the files move in).
func existing(h Host, dir string) string {
	for d := dir; d != "/"; d = path.Dir(d) {
		if _, err := h.ModTime(d); err == nil {
			return d
		}
	}
	return dir
}

// RestoreStep is the restic command that restores a plan's selection
// into its staging folder, and the credentials file its unit loads.
func (m *Manager) RestoreStep(repo, id, stage string, paths []string) ([]string, string, error) {
	r, _, err := m.repoNamed(repo)
	if err != nil {
		return nil, "", err
	}
	if err := snapshotID(id); err != nil {
		return nil, "", err
	}
	if !sys.IsRestoreStage(stage) {
		return nil, "", inputErr("%s isn't a staging folder", stage)
	}
	// never the SELinux label: restic can't set it on what it makes
	// (permission denied, so the restore failed on the dev VM); restored
	// files take the label of the pool they're restored onto. Other
	// attributes, ACLs too, come back.
	args := append(repoCommon(r), "restore", id, "--target", stage, "--exclude-xattr", "security.selinux")
	for _, p := range paths {
		c, err := cleanPath(p)
		if err != nil {
			return nil, "", err
		}
		args = append(args, "--include", c)
	}
	return append([]string{"restic"}, args...), repoEnv(r), nil
}

// human is a size for people.
func human(n int64) string {
	f, u := float64(n), "B"
	for _, x := range []string{"KB", "MB", "GB", "TB"} {
		if f < 1000 {
			break
		}
		f, u = f/1000, x
	}
	if u == "B" {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", f, u)
}
