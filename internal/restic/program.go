package restic

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/sys"
)

// program is a backup program (Phase 24 part 4): what differs between
// restic and Borg. Plans, schedules, reviews, jobs, the folders' checks,
// stacks and restores are the same for both, and don't ask which it is.
//
// Commands are arguments, without the program's own name. A nil command is
// a step the program doesn't need.
type program interface {
	name() string  // its command, and its name in pkr and Storage tools
	title() string // for people
	pkg() string
	version() []string
	// password is where a repository's password is, and env its settings or
	// keys ("" for none).
	password(repo string) string
	env(r config.ResticRepo) string

	open(r config.ResticRepo) []string
	create(r config.ResticRepo) []string
	absent(err error) bool // open says there's no repository there

	backup(p config.ResticPlan, host string) []string
	forget(p config.ResticPlan, host string) []string
	prune(r config.ResticRepo) []string
	check(r config.ResticRepo) []string
	checkAll(r config.ResticRepo) []string
	unlock(r config.ResticRepo) []string
	restore(r config.ResticRepo, pt RepoSnapshot, stage string, paths []string) []string

	// words explains an error, and said what a server or a connection had
	// to do with it ("" for nothing).
	words(err error) string
	said(stderr string) string

	points(ctx context.Context, h Host, r config.ResticRepo) ([]RepoSnapshot, error)
	folder(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, dir string) ([]Node, error)
	// size is what the files in a folder of a restore point take.
	size(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, dir string) (int64, error)
	// dump writes a file, or a folder's contents as a .zip.
	dump(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, p string, dir bool, w io.Writer) error
	// walk writes every file of a restore point as lines, and item reads one;
	// tryRestore restores these files into a scratch folder and checks them: the
	// ones that went wrong, and what the program said.
	walk(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, w io.Writer) error
	item(line []byte) (p string, size int64, file bool)
	tryRestore(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, stage string, files []string, say func(string)) (bad, other []string, err error)
	// find looks for a file in these restore points.
	find(ctx context.Context, h Host, r config.ResticRepo, pts []RepoSnapshot, p string) ([]Found, error)
}

// of is a repository's program.
func of(r config.Repo) program {
	if r.Program == "borg" {
		return borgProgram{}
	}
	return resticProgram{}
}

// Title is a repository's program, for people.
func Title(r config.Repo) string { return of(r).title() }

// Command is its command, which is also its name in pkr.
func Command(r config.Repo) string { return of(r).name() }

// pointWord is what a restore point is called.
func pointWord(r config.Repo) string {
	if r.Program == "borg" {
		return "archive"
	}
	return "snapshot"
}

// words explains an error of a repository's program.
func words(r config.Repo, err error) string { return of(r).words(err) }

// line is a command as people read it.
func line(p program, args []string) string { return p.name() + " " + strings.Join(args, " ") }

type resticProgram struct{}

func (resticProgram) name() string                   { return "restic" }
func (resticProgram) title() string                  { return "restic" }
func (resticProgram) pkg() string                    { return "restic" }
func (resticProgram) version() []string              { return []string{"version"} }
func (resticProgram) password(repo string) string    { return sys.ResticPasswordFile(repo) }
func (resticProgram) env(r config.ResticRepo) string { return repoEnv(r) }

func (resticProgram) open(r config.ResticRepo) []string {
	return append(repoCommon(r), "cat", "config")
}
func (resticProgram) create(r config.ResticRepo) []string { return initCmd(r, nil) }
func (resticProgram) absent(err error) bool {
	var ee *sys.ExitError
	return errors.As(err, &ee) && ee.Code == 10
}

func (resticProgram) backup(p config.ResticPlan, host string) []string { return backupCmd(p, host) }
func (resticProgram) forget(p config.ResticPlan, host string) []string { return forgetCmd(p, host) }
func (resticProgram) prune(r config.ResticRepo) []string               { return pruneCmd(r) }
func (resticProgram) check(r config.ResticRepo) []string               { return checkCmd(r) }
func (resticProgram) checkAll(r config.ResticRepo) []string            { return checkFullCmd(r) }
func (resticProgram) unlock(r config.ResticRepo) []string              { return unlockCmd(r) }

func (resticProgram) restore(r config.ResticRepo, pt RepoSnapshot, stage string, paths []string) []string {
	// never the SELinux label: restic can't set it on what it makes
	// (permission denied, so the restore failed on the dev VM); restored
	// files take the label of the pool they're restored onto. Other
	// attributes, ACLs too, come back.
	args := append(repoCommon(r), "restore", pt.ID, "--target", stage, "--exclude-xattr", "security.selinux")
	for _, p := range paths {
		args = append(args, "--include", literal(p))
	}
	return args
}

func (resticProgram) words(err error) string    { return explain(err) }
func (resticProgram) said(stderr string) string { return serverWords(stderr) }

func (resticProgram) points(ctx context.Context, h Host, r config.ResticRepo) ([]RepoSnapshot, error) {
	out, err := h.RunEnv(ctx, repoEnv(r), "restic", append(repoCommon(r), "snapshots", "--json", "--no-lock")...)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID       string    `json:"id"`
		ShortID  string    `json:"short_id"`
		Time     time.Time `json:"time"`
		Paths    []string  `json:"paths"`
		Tags     []string  `json:"tags"`
		Hostname string    `json:"hostname"`
		Original string    `json:"original"`
		Summary  *struct {
			DataAdded       int64 `json:"data_added"`
			TotalFilesProcd int64 `json:"total_files_processed"`
			TotalBytes      int64 `json:"total_bytes_processed"`
		} `json:"summary"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("restic snapshots: %w", err)
	}
	snaps := []RepoSnapshot{}
	for _, s := range raw {
		v := RepoSnapshot{ID: s.ShortID, Full: s.ID, Time: s.Time, Paths: s.Paths, Host: s.Hostname, Original: s.Original}
		for _, t := range s.Tags {
			if p, ok := strings.CutPrefix(t, "packrat-"); ok {
				v.Plan = p
			}
			v.Settings = v.Settings || t == sys.SettingsTag
		}
		if s.Summary != nil {
			v.Added, v.Files, v.Size = s.Summary.DataAdded, s.Summary.TotalFilesProcd, s.Summary.TotalBytes
		}
		snaps = append(snaps, v)
	}
	return snaps, nil
}

func (resticProgram) folder(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, dir string) ([]Node, error) {
	out, err := h.RunEnv(ctx, repoEnv(r), "restic", append(repoCommon(r), "ls", "--json", "--no-lock", pt.ID, dir)...)
	if err != nil {
		return nil, err
	}
	return parseLs(out, dir), nil
}

func (resticProgram) size(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, dir string) (int64, error) {
	out, err := h.RunEnv(ctx, repoEnv(r), "restic", append(repoCommon(r), "ls", "--json", "--no-lock", "--recursive", pt.ID, dir)...)
	if err != nil {
		return 0, err
	}
	var sum int64
	for _, l := range strings.Split(string(out), "\n") {
		var n struct {
			StructType string `json:"struct_type"`
			Type       string `json:"type"`
			Size       int64  `json:"size"`
		}
		if json.Unmarshal([]byte(l), &n) == nil && n.StructType == "node" && n.Type == "file" {
			sum += n.Size
		}
	}
	return sum, nil
}

func (resticProgram) dump(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, p string, dir bool, w io.Writer) error {
	args := append(repoCommon(r), "dump", "--no-lock", pt.ID, p)
	if dir {
		// the folder's contents at the top of the archive
		args = append(repoCommon(r), "dump", "--no-lock", "--archive", "zip", pt.ID+":"+p, "/")
	}
	return h.StreamEnv(ctx, repoEnv(r), w, "restic", args...)
}

func (resticProgram) find(ctx context.Context, h Host, r config.ResticRepo, pts []RepoSnapshot, p string) ([]Found, error) {
	args := append(repoCommon(r), "find", "--json", "--no-lock")
	of := map[string]RepoSnapshot{}
	for _, s := range pts {
		args = append(args, "--snapshot", s.ID)
		of[s.Full] = s
	}
	out, err := h.RunEnv(ctx, repoEnv(r), "restic", append(args, literal(p))...)
	if err != nil {
		return nil, err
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
				found = append(found, Found{Snapshot: cmp.Or(of[s.Snapshot].ID, s.Snapshot), Time: of[s.Snapshot].Time, Size: x.Size, MTime: x.MTime.UTC()})
			}
		}
	}
	return found, nil
}

func (resticProgram) walk(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, w io.Writer) error {
	return h.StreamEnv(ctx, repoEnv(r), w, "restic", append(repoCommon(r), "ls", "--json", "--no-lock", "--recursive", pt.Full, "/")...)
}

func (resticProgram) item(line []byte) (string, int64, bool) {
	var n struct {
		Path string `json:"path"`
		Type string `json:"type"`
		Size int64  `json:"size"`
	}
	ok := json.Unmarshal(line, &n) == nil && n.Type == "file"
	return n.Path, n.Size, ok
}

func (resticProgram) tryRestore(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, stage string, files []string, say func(string)) (bad, other []string, err error) {
	sw, ok := h.(ScratchWriter)
	if !ok {
		return nil, nil, errors.New("this host can't make scratch folders")
	}
	var list strings.Builder
	for _, f := range files {
		list.WriteString(pattern(f) + "\n")
	}
	if err := sw.WriteTestInclude(stage, []byte(list.String())); err != nil {
		return nil, nil, fmt.Errorf("writing into the scratch folder: %w", err)
	}
	args := append(repoCommon(r), "restore", pt.Full, "--json", "--target", stage, "--exclude-xattr", "security.selinux", "--include-file", sys.TestInclude(stage), "--verify")
	say("$ restic " + strings.Join(args, " "))
	var out bytes.Buffer
	err = h.StreamEnv(ctx, repoEnv(r), &out, "restic", args...)
	bad, other = restoreErrors(out.String(), err)
	return bad, other, err
}

// sortNodes puts folders first, then files, by name.
func sortNodes(nodes []Node) {
	sort.SliceStable(nodes, func(i, j int) bool {
		if nodes[i].Dir != nodes[j].Dir {
			return nodes[i].Dir
		}
		return strings.ToLower(nodes[i].Name) < strings.ToLower(nodes[j].Name)
	})
}

// under reports whether p is dir or something in it.
func under(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(path.Clean(dir), "/")+"/")
}

// RepoProgram is a repository's program, as jobs know it.
func (m *Manager) RepoProgram(repo string) string {
	r, _, err := m.repoNamed(repo)
	if err != nil {
		return "restic"
	}
	return of(r.Repo).name()
}
