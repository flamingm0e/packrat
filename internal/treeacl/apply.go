package treeacl

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Saved is the head of a file with the permissions from before a run.
type Saved struct {
	Share string    `json:"share"`
	Path  string    `json:"path"`
	At    time.Time `json:"at"`
	File  string    `json:"-"`
}

// before is one file's or folder's permissions, before and after.
type before struct {
	Rel    string `json:"p"`
	Ino    uint64 `json:"i"`
	Access []byte `json:"a"`
	Def    []byte `json:"d,omitempty"`
	// what the run sets, so that undoing leaves alone what was changed since
	NewAccess []byte `json:"na"`
	NewDef    []byte `json:"nd,omitempty"`
}

// Keep is how many runs of a share can be undone.
const Keep = 3

// batch is how many changes are on disk before the first of them is made.
const batch = 200

const stampForm = "20060102-150405"

func savedGlob(dir, share string) []string {
	l, _ := filepath.Glob(filepath.Join(dir, share+"@*.gz"))
	slices.Sort(l)
	return l
}

// List is the runs of a share that can be undone, newest first.
func List(dir, share string) []Saved {
	var out []Saved
	for _, f := range savedGlob(dir, share) {
		s, _, closeIt, err := openSaved(f)
		if err != nil {
			continue
		}
		closeIt()
		if s.Share == share {
			out = append(out, *s)
		}
	}
	slices.Reverse(out)
	return out
}

func openSaved(file string) (*Saved, *json.Decoder, func(), error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, nil, nil, err
	}
	z, err := gzip.NewReader(bufio.NewReader(f))
	if err != nil {
		f.Close()
		return nil, nil, nil, err
	}
	d := json.NewDecoder(z)
	s := &Saved{}
	if err := d.Decode(s); err != nil {
		f.Close()
		return nil, nil, nil, err
	}
	s.File = file
	return s, d, func() { f.Close() }, nil
}

// Run says what a run did.
type Run struct {
	Folders, Files int
	// Failed couldn't be changed; Errors says why, for the first
	Failed int
	Errors []string
	// Undo: Gone were deleted or moved since, Since changed since
	Gone, Since int
	Skips       Skips
}

func (r *Run) fail(rel string, err error) {
	r.Failed++
	note(&r.Errors, rel+": "+err.Error())
}

func encode(a acl) []byte {
	if a == nil {
		return nil
	}
	return a.bytes()
}

// Apply adds the share's access to everything in root that doesn't match
// it. What each had is written to a file in dir, and is on disk, before it
// changes. seen is told how many files and folders were looked at.
func Apply(ctx context.Context, dir, share, root string, want Want, o Opts, now time.Time, seen func(int)) (*Run, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	name := filepath.Join(dir, share+"@"+now.UTC().Format(stampForm)+".gz")
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z := gzip.NewWriter(f)
	enc := json.NewEncoder(z)
	if err := enc.Encode(Saved{Share: share, Path: root, At: now.UTC()}); err != nil {
		return nil, err
	}

	r := &Run{}
	type change struct {
		fd  int
		dir bool
		b   before
	}
	var todo []change
	drop := func() {
		for _, c := range todo {
			unix.Close(c.fd)
		}
		todo = nil
	}
	defer drop()
	flush := func() error {
		if len(todo) == 0 {
			return nil
		}
		for _, c := range todo {
			if err := enc.Encode(c.b); err != nil {
				return err
			}
		}
		if err := errors.Join(z.Flush(), f.Sync()); err != nil {
			return fmt.Errorf("saving the permissions from before: %w", err)
		}
		for _, c := range todo {
			if err := c.b.set(c.fd, c.b.Access, c.b.Def, c.b.NewAccess, c.b.NewDef); err != nil {
				if err == unix.EOPNOTSUPP {
					return ErrNoACL
				}
				r.fail(c.b.Rel, err)
			} else if c.dir {
				r.Folders++
			} else {
				r.Files++
			}
		}
		drop()
		return nil
	}
	n := 0
	err = walk(ctx, root, o, &r.Skips, func(it *item) error {
		if n++; seen != nil {
			seen(n)
		}
		access, def, changed := it.n.fix(want)
		if !changed {
			return nil
		}
		fd, err := unix.FcntlInt(uintptr(it.fd), unix.F_DUPFD_CLOEXEC, 0)
		if err != nil {
			return err
		}
		todo = append(todo, change{fd, it.n.dir, before{Rel: it.rel, Ino: it.st.Ino, Access: encode(it.n.access), Def: encode(it.n.def), NewAccess: encode(access), NewDef: encode(def)}})
		if len(todo) >= batch {
			return flush()
		}
		return nil
	})
	if err == nil {
		err = flush()
	}
	err = errors.Join(err, z.Close(), f.Sync())
	// one that failed may have been changed halfway (its own list, not the
	// one for new files): the file to undo it stays
	if r.Folders+r.Files+r.Failed == 0 {
		os.Remove(name)
	} else if l := savedGlob(dir, share); len(l) > Keep {
		for _, old := range l[:len(l)-Keep] {
			os.Remove(old)
		}
	}
	return r, err
}

// set puts an access ACL, and a folder's default one, in place of the
// other. An access ACL without names is the mode, and the kernel keeps it
// as that.
func (b *before) set(fd int, oldA, oldD, newA, newD []byte) error {
	if string(oldA) != string(newA) {
		if err := unix.Setxattr(proc(fd), xAccess, newA, 0); err != nil {
			return err
		}
	}
	if string(oldD) != string(newD) {
		if newD == nil {
			return setACL(fd, xDefault, nil)
		}
		return unix.Setxattr(proc(fd), xDefault, newD, 0)
	}
	return nil
}

// Undo puts back what a run changed, except what was changed again since.
// The file goes when everything is back.
func Undo(ctx context.Context, file string, seen func(int)) (*Run, error) {
	s, d, closeIt, err := openSaved(file)
	if err != nil {
		return nil, err
	}
	defer closeIt()
	root, err := openRoot(s.Path)
	if err != nil {
		return nil, err
	}
	defer unix.Close(root)
	r := &Run{}
	for n := 1; ; n++ {
		if err := ctx.Err(); err != nil {
			return r, err
		}
		var b before
		if err := d.Decode(&b); errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			break // cut short: what follows was never changed
		} else if err != nil {
			return r, err
		}
		if seen != nil {
			seen(n)
		}
		undoOne(root, &b, r)
	}
	if r.Failed == 0 {
		return r, os.Remove(file)
	}
	return r, nil
}

func undoOne(root int, b *before, r *Run) {
	if b.Rel != path.Clean(b.Rel) || strings.HasPrefix(b.Rel, "/") {
		r.fail(b.Rel, errors.New("not a path in the share"))
		return
	}
	fd, err := beneath(root, b.Rel, unix.O_PATH)
	if err == unix.ENOENT || err == unix.ELOOP || err == unix.ENOTDIR || err == unix.EXDEV {
		r.Gone++
		return
	}
	if err != nil {
		r.fail(b.Rel, err)
		return
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		r.fail(b.Rel, err)
		return
	}
	if kind := st.Mode & unix.S_IFMT; st.Ino != b.Ino || (kind != unix.S_IFDIR && kind != unix.S_IFREG) {
		r.Gone++
		return
	}
	n, err := readNode(fd, &st, false)
	if err != nil {
		r.fail(b.Rel, err)
		return
	}
	a, def := string(n.access.bytes()), string(encode(n.def))
	if a == string(b.Access) && def == string(b.Def) {
		return // never changed, or back already
	}
	if (a != string(b.NewAccess) && a != string(b.Access)) || (def != string(b.NewDef) && def != string(b.Def)) {
		r.Since++
		return
	}
	if err := b.set(fd, n.access.bytes(), encode(n.def), b.Access, b.Def); err != nil {
		r.fail(b.Rel, err)
		return
	}
	if n.dir {
		r.Folders++
	} else {
		r.Files++
	}
}

// Dir is where the permissions from before are kept.
const Dir = "/var/lib/packrat/share-access"
