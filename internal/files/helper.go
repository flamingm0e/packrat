package files

// The Files helper (owner, 2026-12-06): packratd runs each file operation
// in a short-lived copy of itself started with the signed-in user's UID,
// GID and groups, so the kernel checks every permission exactly as it
// would over SMB. The helper opens the share's folder with os.Root, so
// neither ".." nor a symlink can reach outside it. The request comes in
// the PACKRAT_FILES_REQ environment variable (readable by root and that
// user only); file data comes on stdin (put) or goes to stdout (get, zip).

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"packrat/internal/tz"

	"packrat/internal/sys"
)

// HelperEnv carries the request to the helper.
const HelperEnv = "PACKRAT_FILES_REQ"

// Req is one operation. Root is the share's folder (absolute); paths are
// relative to it ("." is the root). From is set for restore and copy: the
// root to read from (a snapshot's folder, or another share).
type Req struct {
	Op   string `json:"op"` // ls, stat, mkdir, rename, trash, get, put, zip, copy; rm, moveto, copyto (WebDAV); binls, binrestore, binrm
	Root string `json:"root"`
	Path string `json:"path,omitempty"`
	// Follow: stat what a link points to (in Root), as get reads it
	Follow bool     `json:"follow,omitempty"`
	Paths  []string `json:"paths,omitempty"`
	To     string   `json:"to,omitempty"`   // rename/copy destination (relative to Root)
	From   string   `json:"from,omitempty"` // copy: the root to read Paths from
	// Recycle: trash: the bin. put: the old file goes to it, and the new one
	// keeps its owner and permissions (the editor, edit.go)
	Recycle     string `json:"recycle,omitempty"`
	IfMatch     string `json:"if_match,omitempty"`
	IfNoneMatch string `json:"if_none_match,omitempty"`
	Replace     bool   `json:"replace,omitempty"` // put/copy: replace a file that exists
	// put: the file's own date, which a WebDAV client sent (nil: now)
	MTime *time.Time `json:"mtime,omitempty"`
	// get: from Offset, Length bytes (0: to the end): WebDAV's ranges
	Offset int64 `json:"offset,omitempty"`
	Length int64 `json:"length,omitempty"`
	// the recycle bin: Tops are the folders with a bin (paths in Root, "."
	// its own), User whose folder in them ("" for root: everyone's), IDs
	// the deletes to restore or remove (bin.go)
	Tops []string `json:"tops,omitempty"`
	User string   `json:"user,omitempty"`
	IDs  []string `json:"ids,omitempty"`
	// Hidden: ls: with the names starting with a dot
	Hidden bool `json:"hidden,omitempty"`
	// scan: a share user's move, both sides of it (move.go); not in Root
	Scan *ScanReq `json:"scan,omitempty"`
}

// Entry is one file or folder.
type Entry struct {
	Name  string    `json:"name"`
	Dir   bool      `json:"dir"`
	Size  int64     `json:"size"`
	Items int       `json:"items,omitempty"` // folders: entries inside (-1 unreadable)
	MTime time.Time `json:"mtime"`
	// CTime: when the file last changed in any way, which nobody can set
	// (nanoseconds since 1970), for ETag
	CTime int64  `json:"ctime,omitempty"`
	Mode  string `json:"mode"` // -rw-rw-r--
	UID   int    `json:"uid"`
	GID   int    `json:"gid"`
	Link  bool   `json:"link,omitempty"`
	// Mount: a folder that is another filesystem's top (a ZFS dataset, a
	// disk mounted there), told by its device (ls only)
	Mount bool `json:"mount,omitempty"`
}

// Resp is a JSON answer (not for get and zip, which stream bytes).
type Resp struct {
	Entries []Entry `json:"entries,omitempty"`
	Entry   *Entry  `json:"entry,omitempty"`
	// Hidden: ls: how many hidden ones were left out
	Hidden int    `json:"hidden,omitempty"`
	Done   int    `json:"done,omitempty"` // items handled
	Error  string `json:"error,omitempty"`
	Code   string `json:"code,omitempty"` // not_found, denied, exists, changed, invalid
	// Recycle: trash: the recycle bin folder the files went to
	Recycle string `json:"recycle,omitempty"`
	// ETag: put: the new file's, to save it again with IfMatch
	ETag string `json:"etag,omitempty"`
	// Bin: binls: the deletes; Left: binrestore: what stayed in the bin,
	// with something in its place now
	Bin  []BinDelete `json:"bin,omitempty"`
	Left []string    `json:"left,omitempty"`
	Scan *ScanRes    `json:"scan,omitempty"`
}

// clean checks a relative path from a request: no absolute paths, no "..".
func clean(p string) (string, error) {
	if p == "" || p == "." {
		return ".", nil
	}
	if strings.HasPrefix(p, "/") || slices.Contains(strings.Split(p, "/"), "..") || strings.ContainsRune(p, 0) {
		return "", fmt.Errorf("%w: %q", errInvalid, p)
	}
	return path.Clean(p), nil
}

var errInvalid = errors.New("invalid path")

func entryOf(name string, info fs.FileInfo) Entry {
	e := Entry{Name: name, Dir: info.IsDir(), Size: info.Size(), MTime: info.ModTime().UTC(), Mode: LsMode(info.Mode()), Link: info.Mode()&fs.ModeSymlink != 0}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		e.UID, e.GID, e.CTime = int(st.Uid), int(st.Gid), st.Ctim.Nano()
	}
	if e.Dir {
		e.Size = 0
	}
	return e
}

// LsMode writes a mode the way ls does: drwxrws---, -rw-r--r--, lrwxrwxrwx.
func LsMode(m fs.FileMode) string {
	b := []byte("----------")
	switch {
	case m.IsDir():
		b[0] = 'd'
	case m&fs.ModeSymlink != 0:
		b[0] = 'l'
	}
	for i, c := range "rwxrwxrwx" {
		if m&(1<<uint(8-i)) != 0 {
			b[i+1] = byte(c)
		}
	}
	set := func(i int, on bool, x, noX byte) {
		if on {
			if b[i] == 'x' {
				b[i] = x
			} else {
				b[i] = noX
			}
		}
	}
	set(3, m&fs.ModeSetuid != 0, 's', 'S')
	set(6, m&fs.ModeSetgid != 0, 's', 'S')
	set(9, m&fs.ModeSticky != 0, 't', 'T')
	return string(b)
}

// RunHelper serves one request (packratd files-helper). It returns the
// process exit code.
func RunHelper(stdin io.Reader, stdout io.Writer) int {
	var q Req
	if err := json.Unmarshal([]byte(os.Getenv(HelperEnv)), &q); err != nil || !strings.HasPrefix(q.Root, "/") {
		return answer(stdout, nil, fmt.Errorf("%w: bad request", errInvalid))
	}
	r, err := os.OpenRoot(q.Root)
	if err != nil {
		return answer(stdout, nil, err)
	}
	defer r.Close()
	switch q.Op {
	case "ls":
		resp, err := ls(r, q.Path, q.Hidden)
		return answer(stdout, resp, err)
	case "stat":
		p, err := clean(q.Path)
		if err != nil {
			return answer(stdout, nil, err)
		}
		look := r.Lstat
		if q.Follow {
			look = r.Stat
		}
		info, err := look(p)
		if err != nil {
			return answer(stdout, nil, err)
		}
		e := entryOf(path.Base(p), info)
		return answer(stdout, &Resp{Entry: &e}, nil)
	case "mkdir":
		p, err := clean(q.Path)
		if err == nil {
			err = r.Mkdir(p, 0o775)
		}
		return answer(stdout, &Resp{Done: 1}, err)
	case "rename":
		a, err := clean(q.Path)
		if err != nil {
			return answer(stdout, nil, err)
		}
		b, err := clean(q.To)
		if err != nil {
			return answer(stdout, nil, err)
		}
		err = renameNew(r, a, b)
		if errors.Is(err, syscall.EXDEV) {
			err = errOtherFS{fmt.Sprintf("%s and the folder %s are on different datasets or disks, so it can't just be renamed: give the folder with its place in front (PLACE:FOLDER) to move it as a job", path.Base(a), path.Dir(b))}
		}
		return answer(stdout, &Resp{Done: 1}, err)
	case "scan":
		if q.Scan == nil {
			return answer(stdout, nil, errInvalid)
		}
		s, stays, err := scanCopy(context.Background(), *q.Scan)
		if err != nil {
			return answer(stdout, nil, err)
		}
		return answer(stdout, &Resp{Scan: s.result(stays)}, nil)
	case "trash":
		resp, err := trash(r, q)
		return answer(stdout, resp, err)
	case "get":
		p, err := clean(q.Path)
		if err != nil {
			return answer(stdout, nil, err)
		}
		f, err := r.Open(p)
		if err != nil {
			return answer(stdout, nil, err)
		}
		defer f.Close()
		if info, err := f.Stat(); err != nil || info.IsDir() {
			return answer(stdout, nil, fmt.Errorf("%w: %s is a folder", errInvalid, p))
		}
		var src io.Reader = f
		if q.Offset > 0 {
			if _, err := f.Seek(q.Offset, io.SeekStart); err != nil {
				return answer(stdout, nil, err)
			}
		}
		if q.Length > 0 {
			src = io.LimitReader(f, q.Length)
		}
		if _, err := io.Copy(stdout, src); err != nil {
			return 1
		}
		return 0
	case "rm":
		// WebDAV's DELETE: gone for good, a folder with what's in it (Files
		// uses trash instead)
		p, err := clean(q.Path)
		if err != nil || p == "." {
			return answer(stdout, nil, fmt.Errorf("%w: %q", errInvalid, q.Path))
		}
		d, err := lockShare(r)
		if err != nil {
			return answer(stdout, nil, err)
		}
		defer d.Close()
		if err := checkConditions(r, p, q); err != nil {
			return answer(stdout, nil, err)
		}
		if err := notMounted(r, p); err != nil {
			return answer(stdout, nil, err)
		}
		return answer(stdout, &Resp{Done: 1}, r.RemoveAll(p))
	case "moveto", "copyto":
		n, err := transfer(r, q)
		return answer(stdout, &Resp{Done: n}, err)
	case "put":
		resp, err := put(r, q, stdin)
		return answer(stdout, resp, err)
	case "zip":
		return zipTo(r, q, stdout)
	case "binls":
		resp, err := binList(r, q)
		return answer(stdout, resp, err)
	case "binrestore":
		resp, err := binRestore(r, q)
		return answer(stdout, resp, err)
	case "binrm":
		resp, err := binRemove(r, q)
		return answer(stdout, resp, err)
	case "copy":
		resp, err := copyIn(r, q)
		return answer(stdout, resp, err)
	}
	return answer(stdout, nil, fmt.Errorf("%w: unknown operation %q", errInvalid, q.Op))
}

func answer(w io.Writer, resp *Resp, err error) int {
	if resp == nil {
		resp = &Resp{}
	}
	code := 0
	if err != nil {
		resp = &Resp{Done: resp.Done, Error: err.Error(), Code: codeOf(err)}
		code = 1
	}
	json.NewEncoder(w).Encode(resp) //nolint:errcheck
	return code
}

func codeOf(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "not_found"
	case errors.Is(err, fs.ErrPermission):
		return "denied"
	case errors.Is(err, errChanged):
		return "changed"
	case errors.Is(err, fs.ErrExist):
		return "exists"
	case errors.Is(err, errInvalid), errors.Is(err, errMounted):
		return "invalid"
	case errors.Is(err, syscall.EDQUOT), errors.Is(err, syscall.ENOSPC):
		return "full" // the user's limit (a quota), or the filesystem
	case errors.Is(err, syscall.EXDEV):
		return "other_fs"
	}
	return "failed"
}

// errOtherFS is EXDEV in words.
type errOtherFS struct{ msg string }

func (e errOtherFS) Error() string { return e.msg }
func (e errOtherFS) Unwrap() error { return syscall.EXDEV }

// neverListed are names a listing leaves out even with the hidden ones:
// snapshots and the recycle bin have their own views, and an upload under
// way isn't a file yet.
func neverListed(name string) bool {
	return slices.Contains(sys.CopySkipped, name) || strings.HasPrefix(name, UploadPrefix)
}

func ls(r *os.Root, p string, hidden bool) (*Resp, error) {
	p, err := clean(p)
	if err != nil {
		return nil, err
	}
	d, err := r.Open(p)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	ents, err := d.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	var dev uint64
	if fi, err := d.Stat(); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			dev = uint64(st.Dev)
		}
	}
	out, left := []Entry{}, 0
	for _, de := range ents {
		if neverListed(de.Name()) {
			continue
		}
		if strings.HasPrefix(de.Name(), ".") && !hidden {
			left++
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		e := entryOf(de.Name(), info)
		if st, ok := info.Sys().(*syscall.Stat_t); ok && e.Dir && dev != 0 && uint64(st.Dev) != dev {
			e.Mount = true
		}
		if e.Dir {
			e.Items = -1
			if sub, err := r.Open(path.Join(p, de.Name())); err == nil {
				if names, err := sub.Readdirnames(-1); err == nil {
					e.Items = len(names)
				}
				sub.Close()
			}
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b Entry) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return &Resp{Entries: out, Hidden: left}, nil
}

// trash moves files into the share's recycle bin (q.Recycle, a folder
// under .recycle), keeping their folders, instead of deleting them. A
// file on a dataset inside the share can't be moved there (a move between
// datasets is a copy): it goes to the same bin folder at the top of its
// own dataset (owner, 2026-12-19), kept and emptied the same way. A bin
// folder is made only for what goes into it: an empty one would be listed
// as a delete of nothing (#483).
func trash(r *os.Root, q Req) (*Resp, error) {
	bin, err := clean(q.Recycle)
	if err != nil || !strings.HasPrefix(bin, ".recycle/") {
		return nil, fmt.Errorf("%w: recycle bin %q", errInvalid, q.Recycle)
	}
	// the bins made for this delete, by the folder they're at the top of
	bins := map[string]string{}
	binIn := func(top string) (string, error) {
		if b, ok := bins[top]; ok {
			return b, nil
		}
		b, err := newBin(r, path.Join(top, bin))
		if err != nil {
			return "", err
		}
		bins[top] = b
		return b, nil
	}
	// what went into each bin, recorded there for the recycle bin's list
	moved := map[string][]string{}
	defer func() {
		for b, items := range moved {
			writeManifest(r, b, items)
		}
		for _, b := range bins {
			if len(moved[b]) == 0 { // the delete failed
				removeEmpty(r, b)
			}
		}
	}()
	shareDev, err := devOf(r, ".")
	if err != nil {
		return nil, err
	}
	n, used := 0, "" // used: the share's bin if anything went there, else the first dataset's
	for _, p := range q.Paths {
		p, err := clean(p)
		if err != nil || p == "." {
			return &Resp{Done: n, Recycle: used}, fmt.Errorf("%w: %q", errInvalid, p)
		}
		if err := notMounted(r, p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return &Resp{Done: n, Recycle: used}, err
		}
		// on another dataset than the share's folder: straight to that
		// dataset's bin, leaving no empty folders in the share's
		shareBin := ""
		if dp, derr := devOf(r, p); derr == nil && dp != shareDev {
			err = syscall.EXDEV
		} else if shareBin, err = binIn("."); err == nil {
			err = trashIn(r, p, shareBin, ".")
		}
		if errors.Is(err, syscall.EXDEV) {
			// on a dataset of its own: that dataset's bin
			top, terr := datasetTop(r, p)
			switch {
			case terr != nil:
				err = terr
			case top == p:
				err = fmt.Errorf("%s is a dataset of its own: delete it under Storage › Datasets", p)
			default:
				b, berr := binIn(top)
				if berr != nil {
					err = berr
				} else if err = trashIn(r, p, b, top); err == nil {
					moved[b] = append(moved[b], strings.TrimPrefix(p, top+"/"))
					if used == "" {
						used = b
					}
				}
			}
		} else if err == nil {
			moved[shareBin] = append(moved[shareBin], p)
			used = shareBin
		}
		if err != nil {
			return &Resp{Done: n, Recycle: used}, err
		}
		n++
	}
	return &Resp{Done: n, Recycle: used}, nil
}

// removeEmpty removes the folder dir if it holds nothing but empty folders
// (which go too, as far as it gets); a file in it stays, and its folders.
func removeEmpty(r *os.Root, dir string) {
	names, err := readNames(r, dir)
	if err != nil {
		return
	}
	for _, n := range names {
		if fi, err := r.Lstat(path.Join(dir, n)); err != nil || !fi.IsDir() {
			return
		}
		removeEmpty(r, path.Join(dir, n))
	}
	r.Remove(dir) //nolint:errcheck // not empty: it stays
}

// newBin makes a delete's recycle folder, new: two deletes in the same
// second get -2, -3… and never share one (#116).
func newBin(r *os.Root, bin string) (string, error) {
	if err := r.MkdirAll(path.Dir(bin), 0o770); err != nil {
		return "", err
	}
	base := bin
	for i := 2; ; i++ {
		err := r.Mkdir(bin, 0o770)
		if err == nil {
			return bin, nil
		}
		if !errors.Is(err, fs.ErrExist) || i > 1000 {
			return "", err
		}
		bin = fmt.Sprintf("%s-%d", base, i)
	}
}

// trashIn moves p into bin, a recycle folder at the top of the folder
// top, keeping its folders below top.
func trashIn(r *os.Root, p, bin, top string) error {
	rel := p
	if top != "." {
		rel = strings.TrimPrefix(p, top+"/")
	}
	dst := path.Join(bin, rel)
	if err := r.MkdirAll(path.Dir(dst), 0o770); err != nil {
		return err
	}
	// never replace something already in the bin
	if _, err := r.Lstat(dst); err == nil {
		return fmt.Errorf("%s is in the recycle bin already (%s): nothing was replaced", p, bin)
	}
	return renameIn(r, p, dst)
}

// renameIn and devOf are the filesystem calls trash makes (tests stand in
// a dataset of their own).
var (
	renameIn = func(r *os.Root, from, to string) error { return r.Rename(from, to) }
	devOf    = func(r *os.Root, p string) (uint64, error) {
		fi, err := r.Lstat(p)
		if err != nil {
			return 0, err
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return 0, fmt.Errorf("%s: no device", p)
		}
		return uint64(st.Dev), nil
	}
)

// datasetTop is the top folder of the dataset p is on, inside the share:
// the highest folder above p on the same filesystem.
func datasetTop(r *os.Root, p string) (string, error) {
	dev, err := devOf(r, p)
	if err != nil {
		return "", err
	}
	top := p
	for d := path.Dir(p); d != "."; d = path.Dir(d) {
		dd, err := devOf(r, d)
		if err != nil {
			return "", err
		}
		if dd != dev {
			break
		}
		top = d
	}
	return top, nil
}

// UploadPrefix starts the name of an upload's temporary file, in the
// folder it's uploaded to. Each upload's name has a random part, so two
// uploads of one name don't collide, and an upload that was cut off
// doesn't block the next (#160): packratd kills the helper when the
// browser goes away, so a cut-off stream is never taken for a whole file,
// but the temporary file stays behind.
const UploadPrefix = ".packrat-upload-"

// StaleUpload is how old a temporary upload file must be to count as left
// behind by an upload that was cut off.
const StaleUpload = 24 * time.Hour

// put writes stdin to a new file (or replaces one with q.Replace),
// through a temporary file renamed into place.
func put(r *os.Root, q Req, in io.Reader) (*Resp, error) {
	p, err := clean(q.Path)
	if err != nil || p == "." {
		return nil, fmt.Errorf("%w: %q", errInvalid, q.Path)
	}
	if _, err := r.Lstat(p); err == nil && !q.Replace {
		return nil, fmt.Errorf("%w: %s", fs.ErrExist, p)
	}
	sweepUploads(r, path.Dir(p), tz.Now())
	rnd := make([]byte, 8)
	if _, err := rand.Read(rnd); err != nil {
		return nil, err
	}
	tmp := path.Join(path.Dir(p), UploadPrefix+hex.EncodeToString(rnd))
	f, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o664)
	if err != nil {
		if q.Recycle != "" && errors.Is(err, fs.ErrPermission) {
			err = fmt.Errorf("%w: you can't save here, because you may not add files to this folder", fs.ErrPermission)
		}
		return nil, err
	}
	if _, err := io.Copy(f, in); err != nil {
		f.Close()
		r.Remove(tmp) //nolint:errcheck
		return nil, err
	}
	if err := f.Close(); err != nil {
		r.Remove(tmp) //nolint:errcheck
		return nil, err
	}
	if q.MTime != nil {
		if err := r.Chtimes(tmp, *q.MTime, *q.MTime); err != nil {
			r.Remove(tmp) //nolint:errcheck
			return nil, err
		}
	}
	resp := &Resp{Done: 1}
	if q.Recycle != "" {
		resp.Recycle, err = publishEdit(r, tmp, p, q)
	} else {
		err = publishUpload(r, tmp, p, q)
	}
	if err != nil {
		r.Remove(tmp) //nolint:errcheck
		return nil, err
	}
	if info, err := r.Lstat(p); err == nil {
		resp.ETag = ETag(entryOf(path.Base(p), info))
	}
	return resp, nil
}

// sweepUploads removes temporary upload files in dir that uploads cut off
// more than StaleUpload ago left behind. It runs in the helper, as the
// user uploading, so it can remove only what that user could anyway; a
// sweep of whole shares would wake every disk. Errors are ignored. A file's
// age is from its change time: an upload about to be put in place may
// already have the old date its client sent (#502).
func sweepUploads(r *os.Root, dir string, now time.Time) {
	d, err := r.Open(dir)
	if err != nil {
		return
	}
	names, _ := d.Readdirnames(-1)
	d.Close()
	for _, n := range names {
		if !strings.HasPrefix(n, UploadPrefix) {
			continue
		}
		p := path.Join(dir, n)
		if fi, err := r.Lstat(p); err == nil && fi.Mode().IsRegular() && now.Sub(time.Unix(0, entryOf(n, fi).CTime)) > StaleUpload {
			r.Remove(p) //nolint:errcheck
		}
	}
}

// commit moves an upload's temporary file to p. Without replace it must
// not replace a file that appeared at p while the upload ran (#146): a
// hard link is created only if p doesn't exist, atomically. A filesystem
// without hard links falls back to checking first.
func commit(r *os.Root, tmp, p string, replace bool) error {
	if replace {
		return r.Rename(tmp, p)
	}
	err := r.Link(tmp, p)
	switch {
	case err == nil:
		return r.Remove(tmp)
	case errors.Is(err, fs.ErrExist):
		return fmt.Errorf("%w: %s", fs.ErrExist, p)
	case errors.Is(err, syscall.EPERM), errors.Is(err, syscall.ENOTSUP), errors.Is(err, syscall.EOPNOTSUPP), errors.Is(err, syscall.EMLINK):
		return renameNew(r, tmp, p)
	}
	return err
}

// renameNew renames a to b only if b doesn't exist, in one step
// (RENAME_NOREPLACE), so a file made at b meanwhile is never replaced
// (#272). Where the filesystem can't (EINVAL, ENOSYS, ENOTSUP: some FUSE
// ones), it checks first, as before.
func renameNew(r *os.Root, a, b string) error {
	err := renameAt(r, a, b, unix.RENAME_NOREPLACE)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, syscall.EEXIST):
		return fmt.Errorf("%w: %s", fs.ErrExist, b)
	case errors.Is(err, syscall.EINVAL), errors.Is(err, syscall.ENOSYS), errors.Is(err, syscall.ENOTSUP), errors.Is(err, syscall.EOPNOTSUPP):
		if _, err := r.Lstat(b); err == nil {
			return fmt.Errorf("%w: %s", fs.ErrExist, b)
		}
		return r.Rename(a, b)
	}
	return err
}

// zipTo streams the files and folders in q.Paths as a zip archive.
func zipTo(r *os.Root, q Req, w io.Writer) int {
	z := zip.NewWriter(w)
	var walk func(p string) error
	walk = func(p string) error {
		info, err := r.Lstat(p)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			return nil // links aren't followed into the archive
		case info.IsDir():
			d, err := r.Open(p)
			if err != nil {
				return err
			}
			names, err := d.Readdirnames(-1)
			d.Close()
			if err != nil {
				return err
			}
			slices.Sort(names)
			for _, n := range names {
				if err := walk(path.Join(p, n)); err != nil {
					return err
				}
			}
			return nil
		}
		h, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		h.Name, h.Method = p, zip.Deflate
		out, err := z.CreateHeader(h)
		if err != nil {
			return err
		}
		f, err := r.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(out, f)
		return err
	}
	for _, p := range q.Paths {
		p, err := clean(p)
		if err != nil {
			return 1
		}
		if err := walk(p); err != nil {
			return 1 // the archive is cut short; the client sees a broken download
		}
	}
	if z.Close() != nil {
		return 1
	}
	return 0
}

// copyIn copies q.Paths from the q.From root (a snapshot's folder, or
// another share) into q.To under r. A name that exists gets " (restored)"
// added unless q.Replace.
func copyIn(r *os.Root, q Req) (*Resp, error) {
	if !strings.HasPrefix(q.From, "/") {
		return nil, fmt.Errorf("%w: copy needs a source", errInvalid)
	}
	src, err := os.OpenRoot(q.From)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	to, err := clean(q.To)
	if err != nil {
		return nil, err
	}
	n := 0
	cp := func(from, dst string) error { return copyTree(src, r, from, dst, q.Replace, &n) }
	for _, p := range q.Paths {
		p, err := clean(p)
		if err != nil || p == "." {
			return &Resp{Done: n}, fmt.Errorf("%w: %q", errInvalid, p)
		}
		dst := path.Join(to, path.Base(p))
		if _, err := r.Lstat(dst); err == nil && !q.Replace {
			ext := path.Ext(dst)
			dst = strings.TrimSuffix(dst, ext) + " (restored)" + ext
		}
		if err := cp(p, dst); err != nil {
			return &Resp{Done: n}, err
		}
	}
	return &Resp{Done: n}, nil
}

// copyTree copies from (a file or a folder with what's in it) in src to
// dst in r, keeping modes and times; symlinks are skipped. n counts files.
func copyTree(src, r *os.Root, from, dst string, replace bool, n *int) error {
	info, err := src.Lstat(from)
	if err != nil {
		return err
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return nil
	case info.IsDir():
		if err := r.Mkdir(dst, info.Mode().Perm()|0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		d, err := src.Open(from)
		if err != nil {
			return err
		}
		names, err := d.Readdirnames(-1)
		d.Close()
		if err != nil {
			return err
		}
		for _, nm := range names {
			if err := copyTree(src, r, path.Join(from, nm), path.Join(dst, nm), replace, n); err != nil {
				return err
			}
		}
		return nil
	}
	in, err := src.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	if !replace {
		out, err := r.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		*n++
		if err := out.Close(); err != nil {
			return err
		}
		return r.Chtimes(dst, info.ModTime(), info.ModTime())
	}
	// replacing: copy into a temporary file beside it, then rename it over,
	// as uploads do (#263). Writing into the old file changed every other
	// hard link to it (and a link's target), and a failed copy left it
	// cut short.
	rnd := make([]byte, 8)
	if _, err := rand.Read(rnd); err != nil {
		return err
	}
	tmp := path.Join(path.Dir(dst), UploadPrefix+hex.EncodeToString(rnd))
	out, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		r.Remove(tmp) //nolint:errcheck
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		r.Remove(tmp) //nolint:errcheck
		return err
	}
	if err := out.Close(); err != nil {
		r.Remove(tmp) //nolint:errcheck
		return err
	}
	if err := r.Chtimes(tmp, info.ModTime(), info.ModTime()); err != nil {
		r.Remove(tmp) //nolint:errcheck
		return err
	}
	if err := r.Rename(tmp, dst); err != nil {
		r.Remove(tmp) //nolint:errcheck
		return err
	}
	*n++
	return nil
}
