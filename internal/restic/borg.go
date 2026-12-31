package restic

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/appdata"
	"packrat/internal/config"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Borg 1.4 (Phase 24 part 4), as found in the dev VMs (04-roadmap, Checked
// for part 4). A plan's archives are named for it, its NAS and the time
// (sys.BorgNew), and only those are ever removed. Reads take no lock, so they
// work during a backup and in read-only mode.
type borgProgram struct{}

func (borgProgram) name() string                   { return "borg" }
func (borgProgram) title() string                  { return "Borg" }
func (borgProgram) pkg() string                    { return "borgbackup" }
func (borgProgram) version() []string              { return []string{"--version"} }
func (borgProgram) password(repo string) string    { return sys.BorgPasswordFile(repo) }
func (borgProgram) env(r config.ResticRepo) string { return sys.BorgEnvPath(r.Name) }

// borgWait is how long a run waits for another Borg to finish with the
// repository, in seconds; borgCheckFor how long a weekly check reads. The
// next one goes on where it stopped, as a Borg check reads everything.
const (
	borgWait     = "600"
	borgCheckFor = "3600"
)

func borgRead(args ...string) []string {
	return append([]string{"--log-json", "--bypass-lock"}, args...)
}
func borgRun(args ...string) []string {
	return append([]string{"--log-json", "--lock-wait", borgWait}, args...)
}

func (borgProgram) open(r config.ResticRepo) []string {
	return borgRead("list", "--json", "--format", sys.BorgListFormat, RepoArg(r.Repo))
}

// create keeps the key in the repository, encrypted with the password: the
// password alone opens it, as with restic.
func (borgProgram) create(r config.ResticRepo) []string {
	return borgRun("init", "-e", "repokey-blake2", "--make-parent-dirs", RepoArg(r.Repo))
}

// absent: Borg calls an empty folder an invalid repository, as it does one
// that holds something else. Creating tells them apart: borg init takes an
// empty folder and refuses any other (#462).
func (borgProgram) absent(err error) bool {
	id := borgError(err).id
	return id == "DoesNotExist" || id == "InvalidRepository"
}

func (borgProgram) backup(p config.ResticPlan, host string) []string {
	a := borgRun("create", "--json", "--exclude-caches", "--keep-exclude-tags", "--compression=auto,zstd")
	for _, e := range p.Excludes {
		a = append(a, "--exclude="+borgPattern(e))
	}
	return append(append(a, RepoArg(p.Repo)+"::"+sys.BorgNew(p.Name, host)), appdata.Outermost(p.Reads())...)
}

// borgPattern is an exclude as restic reads it, for Borg: a name (or *.tmp)
// anywhere, or a whole path. Archives have no / in front.
func borgPattern(e string) string {
	e = strings.TrimSuffix(e, "/")
	if p, ok := strings.CutPrefix(e, "/"); ok {
		return "sh:" + p
	}
	return "sh:**/" + e
}

func (borgProgram) forget(p config.ResticPlan, host string) []string {
	return append(append(borgRun("prune", "--list", "--glob-archives", sys.BorgOwn(p.Name, host)), keepFlags(p.Keep)...), RepoArg(p.Repo))
}

func (borgProgram) prune(r config.ResticRepo) []string { return borgRun("compact", RepoArg(r.Repo)) }
func (borgProgram) check(r config.ResticRepo) []string {
	return borgRun("check", "--repository-only", "--max-duration="+borgCheckFor, RepoArg(r.Repo))
}
func (borgProgram) checkAll(r config.ResticRepo) []string {
	return borgRun("check", "--verify-data", RepoArg(r.Repo))
}

// unlock: Borg removes this NAS's stale locks by itself, and can't tell
// about another machine's.
func (borgProgram) unlock(config.ResticRepo) []string { return nil }

func borgAt(r config.ResticRepo, pt RepoSnapshot) string { return RepoArg(r.Repo) + "::" + pt.Archive }

func (borgProgram) restore(r config.ResticRepo, pt RepoSnapshot, _ string, paths []string) []string {
	args := borgRun("extract", borgAt(r, pt))
	for _, p := range paths {
		args = append(args, "pp:"+strings.TrimPrefix(p, "/"))
	}
	return args
}

// borgSaid is what Borg logged as an error, and what ssh or the other
// machine said before it.
type borgSaid struct {
	id, text string
	remote   []string
	warned   []string
}

// borgLog reads --log-json lines.
func borgLog(text string) borgSaid {
	var s borgSaid
	for _, l := range strings.Split(text, "\n") {
		var m struct{ Type, Levelname, Message, Msgid string }
		if !strings.HasPrefix(l, "{") || json.Unmarshal([]byte(l), &m) != nil || m.Type != "log_message" {
			continue
		}
		if t, ok := strings.CutPrefix(m.Message, "Remote: "); ok {
			s.remote = append(s.remote, strings.TrimSpace(t))
			continue
		}
		switch m.Levelname {
		case "ERROR", "CRITICAL":
			if m.Msgid != "" || s.text == "" {
				// over SSH, Borg leaves Repository. off some of them (#462)
				s.id, s.text = strings.TrimPrefix(m.Msgid, "Repository."), m.Message
			}
			if strings.HasPrefix(m.Message, "Traceback") { // its last line says what went wrong
				ls := strings.Split(strings.TrimSpace(m.Message), "\n")
				for i, x := range ls {
					if strings.HasPrefix(x, "Platform:") && i > 0 {
						ls = ls[:i]
						break
					}
				}
				for len(ls) > 1 && strings.TrimSpace(ls[len(ls)-1]) == "" {
					ls = ls[:len(ls)-1]
				}
				s.text = ls[len(ls)-1]
			}
		case "WARNING":
			s.warned = append(s.warned, m.Message)
		}
	}
	return s
}

func borgError(err error) borgSaid {
	var ee *sys.ExitError
	if errors.As(err, &ee) {
		return borgLog(ee.Stderr)
	}
	return borgSaid{}
}

var borgWords = map[string]string{
	"PassphraseWrong":             "wrong repository password",
	"PasscommandFailure":          "the repository's password can't be read",
	"DoesNotExist":                "the repository doesn't exist",
	"InvalidRepository":           "there is no Borg repository in that folder",
	"AlreadyExists":               "the Borg repository in that folder is damaged: its config file is missing or can't be read",
	"PathAlreadyExists":           "that folder holds something else: give an empty one, or one that isn't there",
	"InsufficientFreeSpaceError":  "there isn't enough free space where the repository is",
	"StorageQuotaExceeded":        "the repository has reached the storage quota it has there",
	"LockTimeout":                 "the repository is locked by another borg (a run that's still going, or a lock a machine left behind)",
	"PathNotAllowed":              "that machine only lets this NAS's key into another folder: check the path, and the key's line in authorized_keys",
	"Cache.CacheInitAbortedError": "the repository isn't encrypted: Packrat only uses encrypted ones",
	"KeyfileNotFoundError":        "the repository's key is in a file on another machine: Packrat only uses repositories that keep it inside (repokey)",
}

func (b borgProgram) words(err error) string {
	var ee *sys.ExitError
	if !errors.As(err, &ee) {
		return err.Error()
	}
	if w := b.said(ee.Stderr); w != "" {
		return w
	}
	s := borgLog(ee.Stderr)
	if s.text != "" {
		return "borg: " + s.text
	}
	return err.Error()
}

func (borgProgram) said(stderr string) string {
	s := borgLog(stderr)
	if w := borgWords[s.id]; w != "" {
		return w
	}
	all := strings.Join(s.remote, "\n")
	switch {
	case strings.Contains(all, "Host key verification failed"):
		return "the machine's host key isn't the one Packrat trusts: if it was set up again, confirm its new key by saving the repository again"
	case strings.Contains(all, "Permission denied"):
		return "that machine refused Packrat's SSH key: is it in the user's authorized_keys there?"
	case strings.Contains(all, "command not found"), strings.Contains(all, "borg: not found"):
		return "Borg isn't installed on that machine"
	case strings.HasPrefix(s.id, "ConnectionClosed"):
		if len(s.remote) > 0 {
			return "can't reach the machine: " + strings.TrimPrefix(s.remote[len(s.remote)-1], "ssh: ")
		}
		return "the connection to the machine broke off"
	}
	return ""
}

// borgTime reads Borg's times, which are local and don't say so.
func borgTime(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02T15:04:05.999999", s, tz.Local())
	if err != nil {
		t, _ = time.Parse(time.RFC3339, s)
	}
	return t
}

func (borgProgram) points(ctx context.Context, h Host, r config.ResticRepo) ([]RepoSnapshot, error) {
	out, err := h.RunEnv(ctx, sys.BorgEnvPath(r.Name), "borg", borgProgram{}.open(r)...)
	if err != nil {
		return nil, err
	}
	var raw struct {
		Archives []struct {
			ID, Name, Start, Hostname string
			CommandLine               []string `json:"command_line"`
		} `json:"archives"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("borg list: %w", err)
	}
	snaps := []RepoSnapshot{}
	for _, a := range raw.Archives {
		plan, host, part := sys.BorgArchivePlan(a.Name)
		if part || len(a.ID) < 8 {
			continue // Borg's own, of a backup that didn't finish
		}
		if host == "" {
			host = a.Hostname
		}
		snaps = append(snaps, RepoSnapshot{ID: a.ID[:8], Full: a.ID, Archive: a.Name, Time: borgTime(a.Start), Plan: plan, Host: host, Paths: borgPaths(a.CommandLine)})
	}
	return snaps, nil
}

// borgPaths are the folders a borg create was given: what follows the
// archive's name. None when it can't be told, as after --paths-from-stdin.
func borgPaths(cmd []string) []string {
	out := []string{}
	i := slices.IndexFunc(cmd, func(s string) bool { return strings.Contains(s, "::") && !strings.HasPrefix(s, "-") })
	if i < 0 || !slices.Contains(cmd, "create") {
		return out
	}
	for k := i + 1; k < len(cmd); k++ {
		// an option may have a path of its own after it (--exclude /x)
		if strings.HasPrefix(cmd[k], "/") && !strings.HasPrefix(cmd[k-1], "-") && sys.ResticPath(path.Clean(cmd[k])) {
			out = append(out, path.Clean(cmd[k]))
		}
	}
	return out
}

// borgItem is a line of borg list --json-lines.
type borgItem struct {
	Type, Mode, Path, Mtime string
	User, Group             borgName
	// Source is what a link points to; for a further name of a file (a hard
	// link), the file's first name in the archive.
	Source   string
	UID, GID int
	Size     int64
}

// borgName is a file's user or group. Borg writes the number, as a number,
// for one without a name on the machine that was backed up, such as a
// database's in a container.
type borgName string

func (n *borgName) UnmarshalJSON(b []byte) error {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*n = ""
	if s, ok := v.(string); ok {
		*n = borgName(s)
	}
	return nil // a number is in uid or gid too
}

// again reports a further name of a file that's in the archive already. Borg
// lists it as an empty file, and extracts it as one to stdout: what's in it
// is under Source.
func (i borgItem) again() bool {
	return i.Type == "-" && i.Source != "" && strings.HasPrefix(i.Mode, "h")
}

func (i borgItem) node() Node {
	p := "/" + i.Path
	kind := map[string]string{"-": "file", "h": "file", "d": "dir", "l": "symlink"}[i.Type]
	if kind == "" {
		kind = "other"
	}
	if i.again() {
		i.Mode = "-" + i.Mode[1:]
	}
	return Node{Name: path.Base(p), Path: p, Dir: kind == "dir", Type: kind, Size: i.Size, MTime: borgTime(i.Mtime).UTC(), UID: i.UID, GID: i.GID, User: string(i.User), Group: string(i.Group), Perms: i.Mode}
}

// list reads an archive's items one by one: there can be millions.
func (borgProgram) list(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, f func(borgItem), what ...string) error {
	args := append(borgRead("list", "--json-lines", borgAt(r, pt)), what...)
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := h.StreamEnv(ctx, sys.BorgEnvPath(r.Name), pw, "borg", args...)
		pw.Close()
		done <- err
	}()
	br := bufio.NewReaderSize(pr, 1<<16)
	var unread error // a file must never be left out without a word
	for {
		l, err := br.ReadBytes('\n')
		var i borgItem
		if len(bytes.TrimSpace(l)) > 0 {
			if e := json.Unmarshal(l, &i); e != nil {
				unread = fmt.Errorf("a file in the archive can't be read from Borg's list: %w", e)
			} else if i.Path != "" {
				f(i)
			}
		}
		if err != nil {
			break
		}
	}
	pr.Close()
	if err := <-done; err != nil {
		return err
	}
	return unread
}

func (b borgProgram) folder(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, dir string) ([]Node, error) {
	in := strings.TrimPrefix(dir, "/")
	if in != "" {
		in = regexp.QuoteMeta(in) + "/"
	}
	nodes := []Node{}
	seen := map[string]bool{}
	add := func(n Node) {
		if !seen[n.Path] {
			seen[n.Path] = true
			nodes = append(nodes, n)
		}
	}
	again := map[string][]int{} // a file's first name → the nodes that are further names of it
	if err := b.list(ctx, h, r, pt, func(i borgItem) {
		if add(i.node()); i.again() {
			again[i.Source] = append(again[i.Source], len(nodes)-1)
		}
	}, "re:^"+in+"[^/]+$"); err != nil {
		return nil, err
	}
	for first := range slices.Chunk(slices.Sorted(maps.Keys(again)), 100) {
		for i := range first {
			first[i] = "pf:" + first[i]
		}
		if err := b.list(ctx, h, r, pt, func(i borgItem) {
			for _, n := range again[i.Path] {
				nodes[n].Size = i.Size
			}
		}, first...); err != nil {
			return nil, err
		}
	}
	// an archive has the folders it was given, not those they're in: show
	// the way to them
	way := func(p string) {
		if rest, ok := strings.CutPrefix(p, strings.TrimSuffix(dir, "/")+"/"); ok && rest != "" {
			name, _, _ := strings.Cut(rest, "/")
			add(Node{Name: name, Path: path.Join(dir, name), Dir: true, Type: "dir"})
		}
	}
	for _, p := range pt.Paths {
		way(p)
	}
	if len(nodes) == 0 && len(pt.Paths) == 0 {
		var what []string
		if dir != "/" {
			what = []string{"pp:" + strings.TrimPrefix(dir, "/")}
		}
		if err := b.list(ctx, h, r, pt, func(i borgItem) { way("/" + i.Path) }, what...); err != nil {
			return nil, err
		}
	}
	sortNodes(nodes)
	return nodes, nil
}

func (b borgProgram) size(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, dir string) (n int64, err error) {
	err = b.list(ctx, h, r, pt, func(i borgItem) {
		if i.Type == "-" {
			n += i.Size
		}
	}, "pp:"+strings.TrimPrefix(dir, "/"))
	return n, err
}

// first is a file's item, and its name in the archive that has what's in it.
func (b borgProgram) first(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, in string) (item borgItem, name string, size int64, err error) {
	at := func(p string) (i borgItem, err error) {
		err = b.list(ctx, h, r, pt, func(x borgItem) { i = x }, "pf:"+p)
		if err == nil && i.Path == "" {
			err = fmt.Errorf("%s isn't in the archive", "/"+p)
		}
		return i, err
	}
	if item, err = at(in); err != nil || !item.again() {
		return item, in, item.Size, err
	}
	i, err := at(item.Source)
	return item, item.Source, i.Size, err
}

// cat writes what's in a file.
func (b borgProgram) cat(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, in string, w io.Writer) error {
	_, name, _, err := b.first(ctx, h, r, pt, in)
	if err != nil {
		return err
	}
	return h.StreamEnv(ctx, sys.BorgEnvPath(r.Name), w, "borg", borgRead("extract", "--stdout", borgAt(r, pt), "pf:"+name)...)
}

func (b borgProgram) dump(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, p string, dir bool, w io.Writer) error {
	in := strings.TrimPrefix(p, "/")
	if !dir {
		return b.cat(ctx, h, r, pt, in, w)
	}
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := h.StreamEnv(ctx, sys.BorgEnvPath(r.Name), pw, "borg", borgRead("export-tar", "--strip-components="+strconv.Itoa(strings.Count(in, "/")+1), borgAt(r, pt), "-", "pp:"+in)...)
		pw.CloseWithError(err)
		done <- err
	}()
	zerr := tarToZip(pr, w, func(name string, w io.Writer) error { return b.cat(ctx, h, r, pt, path.Join(in, name), w) })
	pr.CloseWithError(io.ErrClosedPipe)
	if err := <-done; err != nil && !errors.Is(err, io.ErrClosedPipe) {
		return err
	}
	return zerr
}

// tarToZip writes a tar's folders, files and links as a .zip, which every
// computer opens. again writes a file that has a further name: a tar says
// only which one it is, and a .zip can't.
func tarToZip(r io.Reader, w io.Writer, again func(name string, w io.Writer) error) error {
	tr, zw := tar.NewReader(r), zip.NewWriter(w)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return zw.Close()
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(path.Clean("/"+h.Name), "/")
		if name == "" {
			continue
		}
		fh := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: h.ModTime}
		fh.SetMode(h.FileInfo().Mode())
		var body io.Reader
		switch h.Typeflag {
		case tar.TypeDir:
			fh.Name, fh.Method = name+"/", zip.Store
		case tar.TypeReg:
			body = tr
		case tar.TypeSymlink:
			body = strings.NewReader(h.Linkname)
		case tar.TypeLink:
		default:
			continue // devices
		}
		f, err := zw.CreateHeader(fh)
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeLink {
			if err := again(h.Linkname, f); err != nil {
				return err
			}
		}
		if body != nil {
			if _, err := io.Copy(f, body); err != nil {
				return err
			}
		}
	}
}

func (b borgProgram) find(ctx context.Context, h Host, r config.ResticRepo, pts []RepoSnapshot, p string) ([]Found, error) {
	// one archive at a time is slow over SSH; a few at once are fine
	found, errs := make([][]Found, len(pts)), make([]error, len(pts))
	var wg sync.WaitGroup
	slot := make(chan struct{}, 4)
	for k, pt := range pts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slot <- struct{}{}
			defer func() { <-slot }()
			var i borgItem
			in := strings.TrimPrefix(p, "/")
			if errs[k] = b.list(ctx, h, r, pt, func(x borgItem) { i = x }, "pf:"+in); errs[k] != nil || i.Path == "" {
				return
			}
			n := i.node()
			if i.again() {
				_, _, n.Size, errs[k] = b.first(ctx, h, r, pt, in)
			}
			if n.Type == "file" && errs[k] == nil {
				found[k] = []Found{{Snapshot: pt.ID, Time: pt.Time, Size: n.Size, MTime: n.MTime}}
			}
		}()
	}
	wg.Wait()
	return slices.Concat(found...), errors.Join(errs...)
}

func (borgProgram) walk(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, w io.Writer) error {
	return h.StreamEnv(ctx, sys.BorgEnvPath(r.Name), w, "borg", borgRead("list", "--json-lines", borgAt(r, pt))...)
}

func (borgProgram) item(line []byte) (string, int64, bool) {
	var i borgItem
	// (a further name of a file is listed as empty: its first name is tried)
	ok := json.Unmarshal(line, &i) == nil && i.Type == "-" && !i.again()
	return "/" + i.Path, i.Size, ok
}

// StageRunner runs a command in a staging folder (sys.Host).
type StageRunner interface {
	StreamIn(ctx context.Context, stage, envFile string, stdout io.Writer, name string, args ...string) error
}

// borgTries is how often a test restore starts Borg again to find the
// damaged files.
const borgTries = 40

// tryRestore: Borg checks every part of a file against its hash as it
// extracts it. At the first damaged part it stops, and the files after it
// aren't tried: those are then split in two, and so on, until the damaged
// files are on their own.
func (borgProgram) tryRestore(ctx context.Context, h Host, r config.ResticRepo, pt RepoSnapshot, stage string, files []string, say func(string)) (bad, other []string, err error) {
	sr, ok := h.(StageRunner)
	if !ok {
		return nil, nil, errors.New("this host can't restore into scratch folders")
	}
	args := borgRun("extract", borgAt(r, pt))
	say("in " + stage + ": borg " + strings.Join(args, " ") + " <those files>")
	tries := borgTries
	var try func(files []string) error
	try = func(files []string) error {
		tries--
		a := slices.Clone(args)
		for _, f := range files {
			a = append(a, "pf:"+strings.TrimPrefix(f, "/"))
		}
		err := sr.StreamIn(ctx, stage, sys.BorgEnvPath(r.Name), io.Discard, "borg", a...)
		if err == nil || ctx.Err() != nil {
			return err
		}
		s := borgError(err)
		if borgDamage(s) && len(files) > 1 && tries > 1 {
			return errors.Join(try(files[:len(files)/2]), try(files[len(files)/2:]))
		}
		said := s.warned
		if s.text != "" {
			said = append(said, s.text)
		}
		other = append(other, said...)
		for _, f := range files {
			in := strings.TrimPrefix(f, "/")
			if borgDamage(s) || slices.ContainsFunc(said, func(l string) bool { return strings.HasPrefix(l, in+": ") }) {
				bad = append(bad, f)
			}
		}
		return err
	}
	err = try(files)
	return bad, other, err
}

// borgDamage: a part of the repository isn't what it was, or is gone.
func borgDamage(s borgSaid) bool {
	return strings.Contains(s.id+s.text, "IntegrityError") || strings.Contains(s.id, "ObjectNotFound") || strings.Contains(s.text, "Data integrity error")
}
