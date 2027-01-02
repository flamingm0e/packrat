package config

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Syncs is syncs.toml: Packrat's sync jobs. rsync first (Phase 4).
type Syncs struct {
	Rsync  []RsyncJob  `toml:"rsync"`
	Rclone []RcloneJob `toml:"rclone"`
}

// RcloneJob copies between a pool folder and an rclone remote, or between
// two remotes (#115, owner 2026-12-06). Copy never deletes; sync makes the
// destination match (its first run is a dry run, later runs stop past
// Guard deletions); bisync goes both ways (its first run is a resync).
type RcloneJob struct {
	// SourceFS is the filesystem of the folder here that a run must find
	// mounted (Guarded), recorded by the daemon (#386, #490).
	SourceFS  string   `toml:"source_fs,omitempty" json:"-"`
	Name      string   `toml:"name" json:"name"`
	Mode      string   `toml:"mode" json:"mode"` // copy, sync, bisync
	From      string   `toml:"from" json:"from"` // /pool/folder or remote:path
	To        string   `toml:"to" json:"to"`
	Every     string   `toml:"every" json:"every"` // manual, hourly, 6h, daily
	Time      string   `toml:"time,omitempty" json:"time,omitempty"`
	Enabled   bool     `toml:"enabled" json:"enabled"`
	BWLimit   string   `toml:"bwlimit,omitempty" json:"bwlimit,omitempty"`     // 20M
	Transfers int      `toml:"transfers,omitempty" json:"transfers,omitempty"` // default 4
	Excludes  []string `toml:"excludes,omitempty" json:"excludes"`
	Flags     []string `toml:"flags,omitempty" json:"flags"` // known flags only
	// Guard: sync stops before deleting more than this many files (rclone
	// --max-delete); 0 means the default, 50.
	Guard int `toml:"guard,omitempty" json:"guard,omitempty"`
	// Checked: a sync's first run (a dry run) has happened; Resynced: a
	// bisync's first run (--resync) has.
	Checked  bool   `toml:"checked,omitempty" json:"checked"`
	Resynced bool   `toml:"resynced,omitempty" json:"resynced"`
	Created  string `toml:"created,omitempty" json:"created,omitempty"`
}

// Followable says whether a restic plan can run after the job: a copy or
// sync from a remote into a folder on a pool (owner, 2026-12-12, #215).
// "" when it can, otherwise why not.
func (j RcloneJob) Followable() string {
	if j.Mode != "copy" && j.Mode != "sync" {
		return "it's a bisync: a plan can only run after a copy or sync into a pool folder"
	}
	if !strings.HasPrefix(j.To, "/") || strings.HasPrefix(j.From, "/") {
		return "it doesn't copy from a remote into a folder on a pool"
	}
	return ""
}

// MirrorSource is the folder on this NAS whose missing files a run
// deletes at the other end: a sync's source, or a bisync's side here. ""
// when there is none.
func (j RcloneJob) MirrorSource() string {
	switch {
	case (j.Mode == "sync" || j.Mode == "bisync") && path.IsAbs(j.From):
		return j.From
	case j.Mode == "bisync" && path.IsAbs(j.To):
		return j.To
	}
	return ""
}

// Guarded is the folder on this NAS whose filesystem is checked before a
// run: the one mirrored from (MirrorSource), or else the one copied into,
// which would fill the system disk while its own isn't mounted (#490).
func (j RcloneJob) Guarded() string {
	if s := j.MirrorSource(); s != "" {
		return s
	}
	if path.IsAbs(j.To) {
		return j.To
	}
	return ""
}

// RsyncJob copies a folder to or from another machine (owner decisions
// 2026-12-05): push or pull, over SSH or to an rsync daemon. A pull may
// keep versions: dated folders hard-linked to the previous one.
type RsyncJob struct {
	// Backing filesystem of a deleting push's source or of a pull's
	// destination (#490), determined by the daemon.
	SourceFS  string `toml:"source_fs,omitempty" json:"-"`
	Name      string `toml:"name" json:"name"`
	Direction string `toml:"direction" json:"direction"` // push, pull
	Local     string `toml:"local" json:"local"`         // the folder on the NAS
	Remote    Remote `toml:"remote" json:"remote"`
	// Every: manual, hourly, 6h or daily (at Time).
	Every    string   `toml:"every" json:"every"`
	Time     string   `toml:"time,omitempty" json:"time,omitempty"`
	Enabled  bool     `toml:"enabled" json:"enabled"`
	Delete   bool     `toml:"delete,omitempty" json:"delete"` // mirror: remove what's gone from the source
	Excludes []string `toml:"excludes,omitempty" json:"excludes"`
	// Versions (pull only): keep dated copies; nil keeps one mirror.
	Versions *Keep  `toml:"versions,omitempty" json:"versions,omitempty"`
	Created  string `toml:"created,omitempty" json:"created,omitempty"`
}

// Remote is the other machine.
type Remote struct {
	Kind string `toml:"kind" json:"kind"` // ssh, daemon
	Host string `toml:"host" json:"host"`
	Port int    `toml:"port,omitempty" json:"port,omitempty"`
	User string `toml:"user,omitempty" json:"user,omitempty"`
	// Module: the rsync daemon's module (daemon only).
	Module string `toml:"module,omitempty" json:"module,omitempty"`
	Path   string `toml:"path,omitempty" json:"path,omitempty"`
	// Paths: two or more folders a pull copies in one run (owner,
	// 2026-12-08), each into its own folder named after it, like
	// rsnapshot's backup points; Path is empty then.
	Paths []string `toml:"paths,omitempty" json:"paths"`
	// Password: a daemon password is saved in /etc/packrat/secrets.
	Password bool `toml:"password,omitempty" json:"password"`
}

// Syncs loads syncs.toml (missing: none).
func (s *Store) Syncs() (Syncs, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readSyncs()
}

func (s *Store) readSyncs() (Syncs, error) {
	var c Syncs
	if _, err := toml.DecodeFile(s.path("syncs.toml"), &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Syncs{}, fmt.Errorf("syncs.toml: %w", err)
	}
	return c, nil
}

// SaveSyncs replaces syncs.toml.
func (s *Store) SaveSyncs(c Syncs) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeSyncs(c)
}

func (s *Store) writeSyncs(c Syncs) error {
	return s.write("syncs.toml", c, 0o644, "# Packrat's sync jobs. Written by packratd; use the UI or pkr sync.\n")
}

// UpdateSyncs reads syncs.toml, lets change edit it, and writes it back
// if change reports a change, all under the store's lock: a job edit, a
// run marking its first run done and a storage change that updates the
// jobs must not drop each other's saves (as UpdateBackups, #169). change
// must not call the store. An error from change writes nothing.
func (s *Store) UpdateSyncs(change func(*Syncs) (bool, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.readSyncs()
	if err != nil {
		return err
	}
	changed, err := change(&c)
	if err != nil || !changed {
		return err
	}
	// checked here, on the files as they are, whatever made the change:
	// two saves at once, or a storage change moving folders (#285, #292)
	if err := s.checkLinked(nil, &c); err != nil {
		return err
	}
	return s.writeSyncs(c)
}

// ErrJobChanged: the sync job a change was reviewed against changed
// before it was saved.
var ErrJobChanged = errors.New("the sync job changed since you reviewed this change; nothing was saved: review it again")

// Job returns the sync jobs named name (rsync, rclone; one at most is
// set), as a value to compare with SamePlans.
func (c Syncs) Job(name string) ([]RsyncJob, []RcloneJob) {
	var r []RsyncJob
	var rc []RcloneJob
	for _, j := range c.Rsync {
		if j.Name == name {
			r = append(r, j)
		}
	}
	for _, j := range c.Rclone {
		if j.Name == name {
			rc = append(rc, j)
		}
	}
	return r, rc
}

// PutJob returns c with the jobs named name taken from from: replaced
// where they are, added at the end, or removed when from has none.
func (c Syncs) PutJob(name string, from Syncs) Syncs {
	r, rc := from.Job(name)
	c.Rsync = putNamed(c.Rsync, r, func(j RsyncJob) string { return j.Name }, name)
	c.Rclone = putNamed(c.Rclone, rc, func(j RcloneJob) string { return j.Name }, name)
	return c
}

func putNamed[T any](list, with []T, nameOf func(T) string, name string) []T {
	out := make([]T, 0, len(list)+len(with))
	put := false
	for _, j := range list {
		if nameOf(j) != name {
			out = append(out, j)
		} else if !put {
			out, put = append(out, with...), true
		}
	}
	if !put {
		out = append(out, with...)
	}
	return out
}

// OverlapsRepo reports whether a folder the job writes to and the
// repository contain one another: a local repository against a local
// folder, or an rclone repository against a remote:path on the same
// remote (#260). A sync to the repository's remote folder would delete
// its pack files.
func (j RcloneJob) OverlapsRepo(repo Repo) bool {
	dirs := []string{j.To}
	if j.Mode == "bisync" {
		dirs = append(dirs, j.From)
	}
	for _, dir := range dirs {
		switch {
		case repo.Kind == "local" && path.IsAbs(dir):
			if nested(dir, repo.Path) {
				return true
			}
		case repo.Kind == "rclone" && !path.IsAbs(dir):
			remote, p, ok := strings.Cut(dir, ":")
			if ok && remote == repo.Remote && nested("/"+p, "/"+repo.Path) {
				return true
			}
		}
	}
	return false
}

// OverlapsRepo reports whether an rsync pull could write over or delete a
// local repository (#251): its folder is the repository or inside it, or
// holds it and the pull mirrors into it. A versioned pull writes only into
// its dated folders, and removes old ones whole: a repository beside them
// (desk/repo) is safe, one inside a dated folder isn't (#287).
func (j RsyncJob) OverlapsRepo(repo Repo) bool {
	if j.Direction != "pull" || repo.Kind != "local" || !path.IsAbs(j.Local) || !path.IsAbs(repo.Path) {
		return false
	}
	if within(j.Local, repo.Path) {
		return true
	}
	if !within(repo.Path, j.Local) {
		return false
	}
	if j.Versions == nil {
		return true
	}
	rel := strings.TrimPrefix(path.Clean(repo.Path), strings.TrimSuffix(path.Clean(j.Local), "/")+"/")
	first, _, _ := strings.Cut(rel, "/")
	return versionFolder.MatchString(first)
}

// versionFolder is a versioned pull's dated folder (finished or not).
var versionFolder = regexp.MustCompile(`^[0-9]{8}-[0-9]{4}b?(\.incomplete)?$`)

// localWrites are the local folders an rclone job writes into.
func (j RcloneJob) localWrites() []string {
	var out []string
	for _, d := range []string{j.To, j.From} {
		if path.IsAbs(d) && (d == j.To || j.Mode == "bisync") {
			out = append(out, d)
		}
	}
	return out
}

// LinkProblem is two plans whose folders would destroy each other's data:
// Key names the pair, Text says it for people.
type LinkProblem struct{ Key, Text string }

// LinkProblems lists every such pair in the jobs and plans together: a
// sync job and a restic repository (#251, #260, #287), two rsync jobs
// one of which keeps versions (#259), an rclone job and a versioned
// pull's folder (#288).
func LinkProblems(y Syncs, b Backups) []LinkProblem {
	var out []LinkProblem
	add := func(key, text string) { out = append(out, LinkProblem{key, text}) }
	// the repositories (Phase 13), and any plan that still holds its own
	repos := slices.Clone(b.Repos)
	for _, p := range b.Restic {
		if p.Repository == "" && p.Repo.Kind != "" {
			repos = append(repos, ResticRepo{Name: p.Name, Repo: p.Repo})
		}
	}
	for _, r := range repos {
		for _, j := range y.Rclone {
			if j.OverlapsRepo(r.Repo) {
				add("rclone:"+j.Name+"|restic:"+r.Name, fmt.Sprintf("the sync job %s writes where the restic repository %s is: it could delete it", j.Name, r.Name))
			}
		}
		for _, j := range y.Rsync {
			if j.OverlapsRepo(r.Repo) {
				add("rsync:"+j.Name+"|restic:"+r.Name, fmt.Sprintf("the sync job %s's folder overlaps the restic repository %s: a pull could write over or delete it", j.Name, r.Name))
			}
		}
	}
	for i, a := range y.Rsync {
		if a.Direction != "pull" || !path.IsAbs(a.Local) {
			continue
		}
		for _, o := range y.Rsync[i+1:] {
			if o.Direction == "pull" && path.IsAbs(o.Local) && (a.Versions != nil || o.Versions != nil) && nested(a.Local, o.Local) {
				add("rsync:"+a.Name+"|rsync:"+o.Name, fmt.Sprintf("the sync jobs %s and %s share a folder (%s, %s): a job that keeps versions needs a folder of its own", a.Name, o.Name, a.Local, o.Local))
			}
		}
		if a.Versions == nil {
			continue
		}
		for _, j := range y.Rclone {
			for _, d := range j.localWrites() {
				if nested(d, a.Local) {
					add("rclone:"+j.Name+"|rsync:"+a.Name, fmt.Sprintf("the sync job %s writes into %s, which overlaps the versions the sync job %s keeps in %s: it could change or delete them", j.Name, d, a.Name, a.Local))
					break
				}
			}
		}
	}
	return out
}

// ErrOverlap: a change would make two plans' folders overlap.
var ErrOverlap = errors.New("folders overlap")

// NewLinkProblem is the first problem in the new jobs and plans that the
// old ones didn't have (nil: none). One already there doesn't stop an
// unrelated change.
func NewLinkProblem(oldY Syncs, oldB Backups, newY Syncs, newB Backups) *LinkProblem {
	before := map[string]bool{}
	for _, p := range LinkProblems(oldY, oldB) {
		before[p.Key] = true
	}
	for _, p := range LinkProblems(newY, newB) {
		if !before[p.Key] {
			return &p
		}
	}
	return nil
}

// within: child is parent or inside it (cleaned absolute paths).
func within(child, parent string) bool {
	c, p := path.Clean(child), path.Clean(parent)
	return c == p || strings.HasPrefix(c, strings.TrimSuffix(p, "/")+"/")
}

// nested: one of the two paths is the other or inside it.
func nested(a, b string) bool { return within(a, b) || within(b, a) }

// UpdateLinked checks both files under the same lock. The callback must
// return a replacement Syncs (without mutating the original) or nil to
// leave it unchanged. It can also edit the backup plans in place.
func (s *Store) UpdateLinked(change func(Syncs, *Backups) (next *Syncs, saveBackups bool, err error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, err := s.readSyncs()
	if err != nil {
		return err
	}
	b, err := s.readBackups()
	if err != nil {
		return err
	}
	next, save, err := change(old, &b)
	if err != nil {
		return err
	}
	if next != nil || save {
		y := old
		if next != nil {
			y = *next
		}
		if err := s.checkLinkedPair(y, b); err != nil {
			return err
		}
	}
	if next != nil {
		if err := s.writeSyncs(*next); err != nil {
			return err
		}
	}
	if save {
		if err := s.writeBackups(b); err != nil {
			if next != nil {
				if restore := s.writeSyncs(old); restore != nil {
					return errors.Join(err, fmt.Errorf("restoring syncs.toml: %w", restore))
				}
			}
			return err
		}
	}
	return nil
}

// checkLinked checks a change to one of syncs.toml and backups.toml
// against the other as it is (under the store's lock).
func (s *Store) checkLinked(b *Backups, y *Syncs) error {
	oldY, err := s.readSyncs()
	if err != nil {
		return err
	}
	oldB, err := s.readBackups()
	if err != nil {
		return err
	}
	newY, newB := oldY, oldB
	if y != nil {
		newY = *y
	}
	if b != nil {
		newB = *b
	}
	if p := NewLinkProblem(oldY, oldB, newY, newB); p != nil {
		return fmt.Errorf("%w: %s; nothing was saved", ErrOverlap, p.Text)
	}
	return nil
}

func (s *Store) checkLinkedPair(y Syncs, b Backups) error {
	return s.checkLinked(&b, &y)
}
