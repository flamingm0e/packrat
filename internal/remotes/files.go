package remotes

// Remotes in Files (#115): list, download, upload, new folder, rename and
// delete on a remote, through rclone with Packrat's config. Admins only;
// rclone runs as root with the remote's own credentials.

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/sys"
)

// Streamer runs a command with streamed stdin and stdout.
type Streamer interface {
	Stream(ctx context.Context, stdin io.Reader, stdout io.Writer, name string, args ...string) error
}

// Entry is a file or folder on a remote.
type Entry struct {
	Name  string    `json:"name"`
	Dir   bool      `json:"dir"`
	Size  int64     `json:"size"`
	MTime time.Time `json:"mtime"`
}

type lsjson struct {
	Path    string    `json:"Path"`
	Name    string    `json:"Name"`
	Size    int64     `json:"Size"`
	ModTime time.Time `json:"ModTime"`
	IsDir   bool      `json:"IsDir"`
}

// Target is "remote:path" for a remote and a path inside it.
func Target(remote, p string) (string, error) {
	p = strings.Trim(path.Clean("/"+p), "/")
	if !sys.RcloneRemoteName(remote) || slices.Contains(strings.Split(p, "/"), "..") {
		return "", inputErr("no remote path %s:%s", remote, p)
	}
	return remote + ":" + p, nil
}

func (m *Manager) has(name string) error {
	secs, err := m.read()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(secs, func(s Section) bool { return s.Name == name }) {
		return inputErr("no remote %q", name)
	}
	return nil
}

// Ls lists a folder of a remote, folders first; hidden: with the names
// starting with a dot, except Packrat's unfinished uploads.
func (m *Manager) Ls(ctx context.Context, remote, p string, hidden bool) ([]Entry, error) {
	es, err := m.ls(ctx, remote, p, hidden)
	return slices.DeleteFunc(es, func(e Entry) bool { return strings.HasPrefix(e.Name, UploadPrefix) }), err
}

// IsDir reports whether p on a remote is a folder, hidden names included;
// an error when that can't be told.
func (m *Manager) IsDir(ctx context.Context, remote, p string) (bool, error) {
	dir, name := path.Split(strings.Trim(p, "/"))
	es, err := m.ls(ctx, remote, dir, true)
	if err != nil {
		return false, err
	}
	for _, e := range es {
		if e.Name == name {
			return e.Dir, nil
		}
	}
	return false, fmt.Errorf("%s isn't there", p)
}

// ls lists a folder; hidden: with the names starting with "." (Files
// hides them; an upload's checks need them, #177).
func (m *Manager) ls(ctx context.Context, remote, p string, hidden bool) ([]Entry, error) {
	if err := m.has(remote); err != nil {
		return nil, err
	}
	t, err := Target(remote, p)
	if err != nil {
		return nil, err
	}
	out, err := m.Host.Run(ctx, "rclone", "lsjson", t, "--max-depth", "1", "--config", sys.RcloneConfig)
	if err != nil {
		return nil, fmt.Errorf("%s", lastLine(string(out), err))
	}
	var ls []lsjson
	if err := json.Unmarshal(out, &ls); err != nil {
		return nil, err
	}
	es := []Entry{}
	for _, e := range ls {
		if strings.HasPrefix(e.Name, ".") && !hidden {
			continue
		}
		if e.IsDir {
			e.Size = 0
		}
		es = append(es, Entry{Name: e.Name, Dir: e.IsDir, Size: max(e.Size, 0), MTime: e.ModTime.UTC()})
	}
	slices.SortFunc(es, func(a, b Entry) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return es, nil
}

// Get streams one file of a remote to w.
func (m *Manager) Get(ctx context.Context, st Streamer, remote, p string, w io.Writer) error {
	if err := m.has(remote); err != nil {
		return err
	}
	t, err := Target(remote, p)
	if err != nil {
		return err
	}
	return st.Stream(ctx, nil, w, "rclone", "cat", t, "--config", sys.RcloneConfig)
}

// GetPart streams length bytes of a file on a remote, from offset.
func (m *Manager) GetPart(ctx context.Context, st Streamer, remote, p string, offset, length int64, w io.Writer) error {
	if err := m.has(remote); err != nil {
		return err
	}
	t, err := Target(remote, p)
	if err != nil {
		return err
	}
	return st.Stream(ctx, nil, w, "rclone", "cat", t, "--offset", strconv.FormatInt(offset, 10), "--count", strconv.FormatInt(length, 10), "--config", sys.RcloneConfig)
}

// Zip streams files and folders of a remote as a zip archive.
func (m *Manager) Zip(ctx context.Context, st Streamer, remote, dir string, names []string, w io.Writer) error {
	if err := m.has(remote); err != nil {
		return err
	}
	// what each name is comes from the folder's own listing (#273): from
	// the recursive one, a folder holding only a file of its own name
	// looked like a file
	pt, err := Target(remote, strings.Trim(dir, "/"))
	if err != nil {
		return err
	}
	lout, err := m.Host.Run(ctx, "rclone", "lsjson", pt, "--max-depth", "1", "--config", sys.RcloneConfig)
	if err != nil {
		return fmt.Errorf("%s", lastLine(string(lout), err))
	}
	var here []lsjson
	if err := json.Unmarshal(lout, &here); err != nil {
		return err
	}
	isFile := map[string]bool{}
	for _, e := range here {
		isFile[e.Name] = !e.IsDir
	}
	z := zip.NewWriter(w)
	for _, n := range names {
		p := strings.Trim(path.Join(dir, n), "/")
		t, err := Target(remote, p)
		if err != nil {
			return err
		}
		out, err := m.Host.Run(ctx, "rclone", "lsjson", t, "-R", "--files-only", "--config", sys.RcloneConfig)
		if err != nil {
			return fmt.Errorf("%s", lastLine(string(out), err))
		}
		var ls []lsjson
		if err := json.Unmarshal(out, &ls); err != nil {
			return err
		}
		if isFile[path.Base(n)] && len(ls) == 1 { // a file, not a folder
			ls[0].Path = ""
		}
		for _, e := range ls {
			src, name := path.Join(p, e.Path), path.Join(n, e.Path)
			if e.Path == "" {
				src, name = p, n
			}
			ft, err := Target(remote, src)
			if err != nil {
				return err
			}
			hw, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: e.ModTime})
			if err != nil {
				return err
			}
			if err := st.Stream(ctx, nil, hw, "rclone", "cat", ft, "--config", sys.RcloneConfig); err != nil {
				return err
			}
		}
	}
	return z.Close()
}

// UploadPrefix starts the name of an upload's temporary file on a
// remote, beside the file it becomes (as in a share, ".packrat-upload-").
const UploadPrefix = ".packrat-upload-"

// Put streams r into a new file on a remote, or with replace into a file
// that may exist. rclone rcat writes over whatever is there, so the
// upload goes to a temporary file beside it, which takes the file's name
// only once it's whole and, without replace, only if no file or folder
// has that name then (#167). A failed upload removes the temporary file.
// Without replace the move itself is create-only as far as rclone can
// make it (#177): moveto --ignore-existing skips the move when the name
// exists by then, checked by rclone just before it moves, and leaves the
// temporary file, which Packrat removes and reports as a conflict. A
// backend that can't move without overwriting (most can't atomically)
// still leaves a moment inside rclone, between its check and the move.
func (m *Manager) Put(ctx context.Context, st Streamer, remote, p string, r io.Reader, replace bool) error {
	if err := m.has(remote); err != nil {
		return err
	}
	t, err := Target(remote, p)
	if err != nil || strings.HasSuffix(t, ":") {
		return inputErr("give the file's name on %s", remote)
	}
	rel := strings.TrimPrefix(t, remote+":")
	dir, name := path.Dir(rel), path.Base(rel)
	if dir == "." {
		dir = ""
	}
	// refused before anything is sent, when the folder can be read (a new
	// folder can't yet: the look after the upload decides)
	if es, err := m.ls(ctx, remote, dir, true); err == nil {
		if err := taken(es, name, replace, rel); err != nil {
			return err
		}
	}
	rnd := make([]byte, 8)
	if _, err := rand.Read(rnd); err != nil {
		return err
	}
	tmp, err := Target(remote, path.Join(dir, UploadPrefix+hex.EncodeToString(rnd)))
	if err != nil {
		return err
	}
	drop := func() {
		m.Host.Run(context.WithoutCancel(ctx), "rclone", "deletefile", tmp, "--config", sys.RcloneConfig)
	} //nolint:errcheck
	if err := st.Stream(ctx, r, io.Discard, "rclone", "rcat", tmp, "--config", sys.RcloneConfig); err != nil {
		drop()
		return err
	}
	es, err := m.ls(ctx, remote, dir, true)
	if err == nil {
		err = taken(es, name, replace, rel)
	}
	if err != nil {
		drop()
		return err
	}
	move := []string{"moveto", tmp, t, "--config", sys.RcloneConfig}
	if !replace {
		move = []string{"moveto", "--ignore-existing", tmp, t, "--config", sys.RcloneConfig}
	}
	if out, err := m.Host.Run(ctx, "rclone", move...); err != nil {
		drop()
		return fmt.Errorf("%s", lastLine(string(out), err))
	}
	if !replace {
		// skipped because the name appeared after the last look: the
		// temporary file is still there; the other file stays
		es, err := m.ls(ctx, remote, dir, true)
		if err != nil {
			return fmt.Errorf("checking the upload took its name: %w", err)
		}
		if slices.ContainsFunc(es, func(e Entry) bool { return e.Name == path.Base(strings.TrimPrefix(tmp, remote+":")) }) {
			drop()
			return fmt.Errorf("%w: %s (it appeared on %s while the upload ran; nothing was replaced)", fs.ErrExist, rel, remote)
		}
	}
	return nil
}

// taken: name in a folder's entries is a folder, or a file and replace
// isn't asked for.
func taken(es []Entry, name string, replace bool, rel string) error {
	i := slices.IndexFunc(es, func(e Entry) bool { return e.Name == name })
	if i >= 0 && (es[i].Dir || !replace) {
		return fmt.Errorf("%w: %s", fs.ErrExist, rel)
	}
	return nil
}

// Mkdir makes a folder on a remote.
func (m *Manager) Mkdir(ctx context.Context, remote, p string) error {
	return m.change(ctx, remote, "mkdir", p)
}

// Rename moves a file or folder inside a remote.
func (m *Manager) Rename(ctx context.Context, remote, from, to string) error {
	if err := m.has(remote); err != nil {
		return err
	}
	a, err := Target(remote, from)
	if err != nil {
		return err
	}
	b, err := Target(remote, to)
	if err != nil {
		return err
	}
	out, err := m.Host.Run(ctx, "rclone", "moveto", a, b, "--config", sys.RcloneConfig)
	if err != nil {
		return fmt.Errorf("%s", lastLine(string(out), err))
	}
	return nil
}

// Delete removes files (deletefile) and folders (purge) on a remote. It
// is permanent unless the provider keeps old versions itself.
func (m *Manager) Delete(ctx context.Context, remote, dir string, names []string) (int, error) {
	if err := m.has(remote); err != nil {
		return 0, err
	}
	es, err := m.ls(ctx, remote, dir, true)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, name := range names {
		i := slices.IndexFunc(es, func(e Entry) bool { return e.Name == name })
		if i < 0 {
			return n, inputErr("%s isn't in %s:%s", name, remote, dir)
		}
		op := "deletefile"
		if es[i].Dir {
			op = "purge"
		}
		if err := m.change(ctx, remote, op, path.Join(dir, name)); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func (m *Manager) change(ctx context.Context, remote, op, p string) error {
	if err := m.has(remote); err != nil {
		return err
	}
	t, err := Target(remote, p)
	if err != nil {
		return err
	}
	out, err := m.Host.Run(ctx, "rclone", op, t, "--config", sys.RcloneConfig)
	if err != nil {
		return fmt.Errorf("%s", lastLine(string(out), err))
	}
	return nil
}
