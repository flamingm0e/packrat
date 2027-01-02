package files

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func run(t *testing.T, q Req, stdin string) (Resp, []byte, int) {
	t.Helper()
	b, _ := json.Marshal(q)
	t.Setenv(HelperEnv, string(b))
	var out bytes.Buffer
	code := RunHelper(strings.NewReader(stdin), &out)
	var r Resp
	json.Unmarshal(out.Bytes(), &r) //nolint:errcheck
	return r, out.Bytes(), code
}

func TestHelper(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "Finance", "Taxes"), 0o755)
	os.WriteFile(filepath.Join(root, "Finance", "budget.ods"), []byte("budget"), 0o644)
	os.WriteFile(filepath.Join(root, "notes.txt"), []byte("hello"), 0o644)
	os.MkdirAll(filepath.Join(root, ".recycle"), 0o770)
	secret := t.TempDir()
	os.WriteFile(filepath.Join(secret, "passwd"), []byte("root:x"), 0o644)
	os.Symlink(secret, filepath.Join(root, "escape"))

	r, _, code := run(t, Req{Op: "ls", Root: root, Path: "."}, "")
	if code != 0 || len(r.Entries) != 3 || r.Entries[0].Name != "escape" && r.Entries[0].Name != "Finance" {
		t.Fatalf("ls = %d %+v", code, r)
	}
	if r, _, _ := run(t, Req{Op: "ls", Root: root, Path: "Finance"}, ""); len(r.Entries) != 2 || !r.Entries[0].Dir || r.Entries[1].Size != 6 {
		t.Errorf("ls Finance = %+v", r)
	}
	// never outside the share
	for _, p := range []string{"escape", "escape/passwd", "../x", "/etc/passwd", "Finance/../../x"} {
		if r, _, code := run(t, Req{Op: "get", Root: root, Path: p}, ""); code == 0 {
			t.Errorf("get %s worked: %+v", p, r)
		}
	}
	if _, data, code := run(t, Req{Op: "get", Root: root, Path: "Finance/budget.ods"}, ""); code != 0 || string(data) != "budget" {
		t.Errorf("get = %d %q", code, data)
	}
	if _, _, code := run(t, Req{Op: "put", Root: root, Path: "Finance/new.txt"}, "uploaded"); code != 0 {
		t.Error("put")
	}
	if b, _ := os.ReadFile(filepath.Join(root, "Finance", "new.txt")); string(b) != "uploaded" {
		t.Errorf("put wrote %q", b)
	}
	if r, _, code := run(t, Req{Op: "put", Root: root, Path: "Finance/new.txt"}, "again"); code == 0 || r.Code != "exists" {
		t.Errorf("put over a file without replace: %+v", r)
	}
	if _, _, code := run(t, Req{Op: "mkdir", Root: root, Path: "Finance/2027"}, ""); code != 0 {
		t.Error("mkdir")
	}
	if _, _, code := run(t, Req{Op: "rename", Root: root, Path: "notes.txt", To: "Finance/notes.txt"}, ""); code != 0 {
		t.Error("rename")
	}
	r, _, code = run(t, Req{Op: "trash", Root: root, Paths: []string{"Finance/notes.txt"}, Recycle: ".recycle/robin/2026-12-06-0900"}, "")
	if code != 0 || r.Done != 1 {
		t.Errorf("trash = %+v", r)
	}
	if _, err := os.Stat(filepath.Join(root, ".recycle/robin/2026-12-06-0900/Finance/notes.txt")); err != nil {
		t.Errorf("not in the recycle bin: %v", err)
	}
	// #116: a second delete of the same path in the same second keeps both
	for _, v := range []string{"one", "two"} {
		os.WriteFile(filepath.Join(root, "Finance/twice.txt"), []byte(v), 0o644) //nolint:errcheck
		if r, _, code := run(t, Req{Op: "trash", Root: root, Paths: []string{"Finance/twice.txt"}, Recycle: ".recycle/robin/20261206-090000"}, ""); code != 0 || r.Done != 1 {
			t.Fatalf("trash %s = %+v", v, r)
		}
	}
	a, _ := os.ReadFile(filepath.Join(root, ".recycle/robin/20261206-090000/Finance/twice.txt"))
	b2, _ := os.ReadFile(filepath.Join(root, ".recycle/robin/20261206-090000-2/Finance/twice.txt"))
	if string(a) != "one" || string(b2) != "two" {
		t.Errorf("both versions kept: %q %q", a, b2)
	}
	if _, _, code := run(t, Req{Op: "trash", Root: root, Paths: []string{"Finance"}, Recycle: "../outside"}, ""); code == 0 {
		t.Error("a recycle bin outside .recycle")
	}
	_, data, code := run(t, Req{Op: "zip", Root: root, Paths: []string{"Finance"}}, "")
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if code != 0 || err != nil || len(zr.File) != 2 {
		t.Errorf("zip = %d %v", code, err)
	}
	// restore from a "snapshot" folder: the name exists, so it gets " (restored)"
	snap := t.TempDir()
	os.MkdirAll(filepath.Join(snap, "Finance"), 0o755)
	os.WriteFile(filepath.Join(snap, "Finance", "budget.ods"), []byte("old budget"), 0o644)
	if r, _, code := run(t, Req{Op: "copy", Root: root, From: snap, Paths: []string{"Finance/budget.ods"}, To: "Finance"}, ""); code != 0 || r.Done != 1 {
		t.Errorf("copy = %+v", r)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "Finance", "budget (restored).ods")); string(b) != "old budget" {
		t.Errorf("restored = %q", b)
	}
}

func TestLsMode(t *testing.T) {
	for m, want := range map[fs.FileMode]string{fs.ModeDir | fs.ModeSetgid | 0o770: "drwxrws---", 0o644: "-rw-r--r--", fs.ModeDir | fs.ModeSticky | 0o777: "drwxrwxrwt", fs.ModeSetgid | 0o640: "-rw-r-S---", fs.ModeSymlink | 0o777: "lrwxrwxrwx"} {
		if got := LsMode(m); got != want {
			t.Errorf("LsMode(%v) = %s, want %s", m, got, want)
		}
	}
}

// racer creates a file at path on its first read, like a second writer
// that wins while an upload streams.
type racer struct {
	path, data string
	done       bool
}

func (r *racer) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	os.WriteFile(r.path, []byte("theirs"), 0o644) //nolint:errcheck
	return copy(p, r.data), nil
}

// An upload without Replace never replaces a file that appeared while it
// streamed (#146); with Replace it does.
func TestPutRace(t *testing.T) {
	root := t.TempDir()
	dst := filepath.Join(root, "report.txt")
	b, _ := json.Marshal(Req{Op: "put", Root: root, Path: "report.txt"})
	t.Setenv(HelperEnv, string(b))
	var out bytes.Buffer
	if code := RunHelper(&racer{path: dst, data: "mine"}, &out); code == 0 {
		t.Errorf("put over a concurrent file worked: %s", out.Bytes())
	}
	if got, _ := os.ReadFile(dst); string(got) != "theirs" {
		t.Errorf("report.txt = %q", got)
	}
	if left, _ := filepath.Glob(filepath.Join(root, ".packrat-upload-*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	os.Remove(dst)
	b, _ = json.Marshal(Req{Op: "put", Root: root, Path: "report.txt", Replace: true})
	t.Setenv(HelperEnv, string(b))
	if code := RunHelper(&racer{path: dst, data: "mine"}, &out); code != 0 {
		t.Errorf("put with replace = %d", code)
	}
	if got, _ := os.ReadFile(dst); string(got) != "mine" {
		t.Errorf("replaced report.txt = %q", got)
	}
}

// An upload cut off before it could clean up (packratd kills the helper
// when the browser goes away) leaves its temporary file behind. That
// doesn't block the next upload of the name, and leftovers older than a
// day are swept from the folder; recent ones may be uploads still running
// (#160).
func TestPutAfterCutOffUpload(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "Finance"), 0o755)
	old := time.Now().Add(-2 * StaleUpload)
	// another upload's, about to be put in place: it has the old date its
	// client sent (#502)
	stale := filepath.Join(root, "Finance", UploadPrefix+"report.txt")
	os.WriteFile(stale, []byte("half"), 0o644)
	os.Chtimes(stale, old, old)
	// another upload's, still running
	running := filepath.Join(root, "Finance", UploadPrefix+"0123456789abcdef")
	os.WriteFile(running, []byte("part"), 0o644)
	// not a temporary file, though old and named like one: a folder
	os.Mkdir(filepath.Join(root, "Finance", UploadPrefix+"dir"), 0o755)
	os.Chtimes(filepath.Join(root, "Finance", UploadPrefix+"dir"), old, old)

	if r, out, code := run(t, Req{Op: "put", Root: root, Path: "Finance/report.txt"}, "whole"); code != 0 || r.Done != 1 {
		t.Fatalf("put after a cut-off upload: %d %s", code, out)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "Finance", "report.txt")); string(got) != "whole" {
		t.Errorf("report.txt = %q", got)
	}
	if _, err := os.Lstat(stale); err != nil {
		t.Error("an upload with an old date was swept")
	}
	if _, err := os.Lstat(running); err != nil {
		t.Error("a running upload's temporary file was swept")
	}
	if _, err := os.Lstat(filepath.Join(root, "Finance", UploadPrefix+"dir")); err != nil {
		t.Error("a folder was swept")
	}
	// two days later, both are leftovers of cut-off uploads
	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	sweepUploads(r, "Finance", time.Now().Add(2*StaleUpload))
	for _, p := range []string{stale, running} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("a leftover wasn't swept: %s", p)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "Finance", UploadPrefix+"dir")); err != nil {
		t.Error("a folder was swept")
	}
}

// interrupter starts a second upload of the same name while the first is
// streaming.
type interrupter struct {
	r      *os.Root
	second error
	done   bool
}

func (i *interrupter) Read(p []byte) (int, error) {
	if i.done {
		return 0, io.EOF
	}
	i.done = true
	_, i.second = put(i.r, Req{Path: "report.txt"}, strings.NewReader("second"))
	return copy(p, "first"), nil
}

// Two uploads of one name at once each get their own temporary file: the
// second isn't refused because the first's is there (#160).
func TestPutTwoAtOnce(t *testing.T) {
	root := t.TempDir()
	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	in := &interrupter{r: r}
	_, first := put(r, Req{Path: "report.txt"}, in)
	if in.second != nil {
		t.Errorf("the second upload: %v", in.second)
	}
	if !errors.Is(first, fs.ErrExist) {
		t.Errorf("the first upload: %v, want exists (the second finished first)", first)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "report.txt")); string(got) != "second" {
		t.Errorf("report.txt = %q", got)
	}
	if left, _ := filepath.Glob(filepath.Join(root, UploadPrefix+"*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// A full limit or disk is "full" (Files and WebDAV answer 507).
func TestCodeFull(t *testing.T) {
	for _, err := range []error{syscall.EDQUOT, &os.PathError{Op: "open", Path: "x", Err: syscall.ENOSPC}} {
		if c := codeOf(err); c != "full" {
			t.Errorf("%v: %s", err, c)
		}
	}
}

// #210: a COPY whose destination resolves, through a symlink, to a folder
// inside the source would stage the copy inside the tree being walked.
func TestCopyIntoItselfThroughSymlink(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "dir", "inner"), 0o755)
	os.WriteFile(filepath.Join(root, "dir", "a.txt"), []byte("a"), 0o644)
	os.Symlink("dir/inner", filepath.Join(root, "link"))
	if r, _, code := run(t, Req{Op: "copyto", Root: root, Path: "dir", To: "link/x"}, ""); code == 0 {
		t.Fatalf("copy into itself worked: %+v", r)
	}
	if _, err := os.Lstat(filepath.Join(root, "dir", "inner", "x")); err == nil {
		t.Error("the copy was published")
	}
	if ents, _ := os.ReadDir(filepath.Join(root, "dir", "inner")); len(ents) != 0 {
		t.Errorf("left behind %v", ents)
	}
	// a sibling destination is still fine
	if r, _, code := run(t, Req{Op: "copyto", Root: root, Path: "dir", To: "copy"}, ""); code != 0 {
		t.Errorf("copy to a sibling = %d %+v", code, r)
	}
}

func TestCopyOverResolvedAncestor(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "family", "album"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("family/album", filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "family", "album", "photo")
	if err := os.WriteFile(file, []byte("photo"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, code := run(t, Req{Root: root, Op: "copyto", Path: "alias/photo", To: "family", Replace: true}, ""); code == 0 {
		t.Error("replaced an ancestor of the source")
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
}

// #263: restoring over a file replaces it with a new one: another hard
// link to the old file, and a symlink's target, keep their contents, and
// no temporary file is left behind.
func TestRestoreReplaceKeepsLinks(t *testing.T) {
	root, snap := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(root, "report.txt"), []byte("current"), 0o644)
	os.Link(filepath.Join(root, "report.txt"), filepath.Join(root, "linked.txt"))
	os.WriteFile(filepath.Join(snap, "report.txt"), []byte("from the snapshot"), 0o644)
	if r, out, code := run(t, Req{Op: "copy", Root: root, From: snap, Paths: []string{"report.txt"}, To: ".", Replace: true}, ""); code != 0 || r.Done != 1 {
		t.Fatalf("restore = %+v %s", r, out)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "report.txt")); string(b) != "from the snapshot" {
		t.Errorf("restored = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "linked.txt")); string(b) != "current" {
		t.Errorf("the other hard link changed: %q", b)
	}
	ents, _ := os.ReadDir(root)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), UploadPrefix) {
			t.Errorf("left %s behind", e.Name())
		}
	}
}

// #272: a rename never replaces a file at the new name (checked and done
// in one step).
func TestRenameNoReplace(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0o644)
	os.WriteFile(filepath.Join(root, "b.txt"), []byte("b"), 0o644)
	if _, _, code := run(t, Req{Op: "rename", Root: root, Path: "a.txt", To: "b.txt"}, ""); code == 0 {
		t.Fatal("renamed over an existing file")
	}
	if got, _ := os.ReadFile(filepath.Join(root, "b.txt")); string(got) != "b" {
		t.Fatalf("b.txt = %q", got)
	}
	if _, _, code := run(t, Req{Op: "rename", Root: root, Path: "a.txt", To: "c.txt"}, ""); code != 0 {
		t.Fatal("rename to a free name failed")
	}
}

// A file on a dataset inside the share (owner, 2026-12-19: "is on another
// dataset than the share's recycle bin: it can't be moved there") goes to
// the bin at the top of its own dataset; the top of a dataset itself is
// refused; files on the share's own dataset still go to the share's bin.
func TestTrashOnInnerDataset(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"projects/www/web-2/20261209-2300", "projects/docs"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"projects/www/web-2/20261209-2300/hosts", "projects/docs/a.txt"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// projects/www is a dataset of its own: a rename across it is EXDEV
	inner := func(p string) bool { return p == "projects/www" || strings.HasPrefix(p, "projects/www/") }
	realDev, realRename := devOf, renameIn
	defer func() { devOf, renameIn = realDev, realRename }()
	devOf = func(r *os.Root, p string) (uint64, error) {
		if inner(p) {
			return 2, nil
		}
		return 1, nil
	}
	renameIn = func(r *os.Root, from, to string) error {
		if inner(from) != inner(to) {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: syscall.EXDEV}
		}
		return r.Rename(from, to)
	}
	r, out, code := run(t, Req{Op: "trash", Root: root, Paths: []string{"projects/www/web-2/20261209-2300", "projects/docs/a.txt"}, Recycle: ".recycle/admin-alex/20261219-013000"}, "")
	if code != 0 || r.Done != 2 {
		t.Fatalf("trash: %d %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(root, "projects/www/.recycle/admin-alex/20261219-013000/web-2/20261209-2300/hosts")); err != nil {
		t.Errorf("the inner dataset's file isn't in its bin: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".recycle/admin-alex/20261219-013000/projects/docs/a.txt")); err != nil {
		t.Errorf("the share's file isn't in the share's bin: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".recycle/admin-alex/20261219-013000/projects/www")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("empty folders left in the share's bin: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "projects/www/web-2/20261209-2300")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the folder is still there: %v", err)
	}
	if _, out, code := run(t, Req{Op: "trash", Root: root, Paths: []string{"projects/www"}, Recycle: ".recycle/admin-alex/20261219-013100"}, ""); code == 0 || !strings.Contains(string(out), "dataset of its own") {
		t.Errorf("the top of a dataset: %d %s", code, out)
	}
	// only from the inner dataset, or nothing at all: no empty folder in the
	// share's bin, which would be listed as a delete of 0 items (#483)
	r, out, code = run(t, Req{Op: "trash", Root: root, Paths: []string{"projects/www/web-2"}, Recycle: ".recycle/admin-alex/20261219-013200"}, "")
	if code != 0 || r.Done != 1 || r.Recycle != "projects/www/.recycle/admin-alex/20261219-013200" {
		t.Fatalf("only the inner dataset's: %d %s", code, out)
	}
	renameIn = func(*os.Root, string, string) error { return syscall.EACCES }
	if _, _, code := run(t, Req{Op: "trash", Root: root, Paths: []string{"projects/docs"}, Recycle: ".recycle/admin-alex/20261219-013300"}, ""); code == 0 {
		t.Error("a delete that can't move anything said it did")
	}
	for _, s := range []string{"20261219-013100", "20261219-013200", "20261219-013300"} {
		if _, err := os.Stat(filepath.Join(root, ".recycle/admin-alex", s)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: an empty folder left in the share's bin: %v", s, err)
		}
	}
}

func TestMountsUnder(t *testing.T) {
	mi := []byte(`36 25 0:33 / /NASPool rw - zfs NASPool rw
37 36 0:34 / /NASPool/backups rw - zfs NASPool/backups rw
38 37 0:35 / /NASPool/backups/projects rw - zfs NASPool/backups/projects rw
39 38 0:36 / /NASPool/backups/projects/www rw - zfs NASPool/backups/projects/www rw
40 39 0:37 / /NASPool/backups/projects/www/.zfs/snapshot/x ro - zfs NASPool/backups/projects/www@x ro
41 36 0:38 / /NASPool/backups\040old rw - zfs NASPool/old rw
42 25 0:39 / /NASPool2/a rw - zfs NASPool2/a rw
`)
	got := mountsUnder("/NASPool/backups", mi)
	want := []string{"/NASPool/backups/projects", "/NASPool/backups/projects/www"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := mountsUnder("/NASPool", mi); len(got) != 4 || got[3] != "/NASPool/backups old" {
		t.Errorf("with a space: %q", got)
	}
}

// Hidden files are left out and counted, or listed; the bin, snapshot
// folders and unfinished uploads never are.
func TestListHidden(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"a", ".env", UploadPrefix + "x"} {
		os.WriteFile(filepath.Join(root, n), nil, 0o644)
	}
	for _, n := range []string{".config", ".recycle", ".snapshots", ".zfs"} {
		os.Mkdir(filepath.Join(root, n), 0o755)
	}
	r, _, _ := run(t, Req{Op: "ls", Root: root, Path: "."}, "")
	if len(r.Entries) != 1 || r.Hidden != 2 {
		t.Errorf("%+v", r)
	}
	r, _, _ = run(t, Req{Op: "ls", Root: root, Path: ".", Hidden: true}, "")
	if len(r.Entries) != 3 || r.Entries[0].Name != ".config" || r.Entries[1].Name != ".env" || r.Hidden != 0 {
		t.Errorf("%+v", r)
	}
}
