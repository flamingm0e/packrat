package files

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// ETag is the validator advertised by GET and PROPFIND. A client can set a
// file's date (#502), so two versions can have the same date and size: the
// change time tells them apart.
func ETag(e Entry) string {
	return fmt.Sprintf(`"%x-%x-%x"`, e.MTime.UnixNano(), e.CTime, e.Size)
}

func checkConditions(r *os.Root, p string, q Req) error {
	if q.IfMatch == "" && q.IfNoneMatch == "" {
		return nil
	}
	info, err := r.Lstat(p)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	matches := func(list string, weak bool) bool {
		if info == nil {
			return false
		}
		tag := ETag(entryOf(path.Base(p), info))
		for _, v := range strings.Split(list, ",") {
			v = strings.TrimSpace(v)
			if weak {
				v = strings.TrimPrefix(v, "W/")
			}
			if v == "*" || v == tag {
				return true
			}
		}
		return false
	}
	if (q.IfMatch != "" && !matches(q.IfMatch, false)) || matches(q.IfNoneMatch, true) {
		return fmt.Errorf("%w: WebDAV precondition failed for %s", fs.ErrExist, p)
	}
	return nil
}

// Serialize WebDAV mutations across helper processes. A share lock also
// covers moves between directories. Uploads acquire it after staging.
func lockShare(r *os.Root) (*os.File, error) {
	d, err := r.Open(".")
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(d.Fd()), unix.LOCK_EX); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

func publishUpload(r *os.Root, tmp, p string, q Req) error {
	d, err := lockShare(r)
	if err != nil {
		return err
	}
	defer d.Close()
	if err = checkConditions(r, p, q); err != nil {
		return err
	}
	if strings.TrimSpace(q.IfNoneMatch) == "*" {
		return renameAt(r, tmp, p, unix.RENAME_NOREPLACE)
	}
	return commit(r, tmp, p, q.Replace)
}

// Resolve both parents within os.Root. Only basenames reach renameat2.
func renameAt(r *os.Root, a, b string, flags uint) error {
	src, err := r.Open(path.Dir(a))
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := r.Open(path.Dir(b))
	if err != nil {
		return err
	}
	defer dst.Close()
	return unix.Renameat2(int(src.Fd()), path.Base(a), int(dst.Fd()), path.Base(b), flags)
}

// within reports whether directory p, once its symlinks are resolved, is dir
// or lies under it. It walks the real parents ("..") of p up to the root, so
// a symlink to a folder inside dir is caught too.
func within(r *os.Root, p string, dir fs.FileInfo) (bool, error) {
	want, ok := dir.Sys().(*syscall.Stat_t)
	if !ok {
		return false, fmt.Errorf("%w: unsupported copy source", errInvalid)
	}
	top, err := r.Stat(".")
	if err != nil {
		return false, err
	}
	stop, _ := top.Sys().(*syscall.Stat_t)
	f, err := r.Open(p)
	if err != nil {
		return false, err
	}
	fd, err := unix.Dup(int(f.Fd()))
	f.Close()
	if err != nil {
		return false, err
	}
	defer func() { unix.Close(fd) }()
	for {
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			return false, err
		}
		if uint64(st.Dev) == uint64(want.Dev) && st.Ino == want.Ino {
			return true, nil
		}
		if stop != nil && uint64(st.Dev) == uint64(stop.Dev) && st.Ino == stop.Ino {
			return false, nil
		}
		up, err := unix.Openat(fd, "..", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if err != nil {
			return false, err
		}
		var ust unix.Stat_t
		if err := unix.Fstat(up, &ust); err != nil {
			unix.Close(up)
			return false, err
		}
		unix.Close(fd)
		fd = up
		if ust.Dev == st.Dev && ust.Ino == st.Ino { // the filesystem root
			return false, nil
		}
	}
}

// transfer stages COPY beside the destination and publishes in one rename.
// MOVE operates directly on the source. Exchange also handles nonempty
// directory replacements without deleting the old tree before success.
func transfer(r *os.Root, q Req) (int, error) {
	a, err := clean(q.Path)
	if err != nil {
		return 0, err
	}
	b, err := clean(q.To)
	if err != nil {
		return 0, err
	}
	if a == "." || b == "." || a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/") {
		return 0, fmt.Errorf("%w: overlapping paths", errInvalid)
	}
	d, err := lockShare(r)
	if err != nil {
		return 0, err
	}
	defer d.Close()
	info, err := r.Lstat(a)
	if err != nil {
		return 0, err
	}
	if err = checkConditions(r, a, q); err != nil {
		return 0, err
	}
	n := 1
	if q.Op == "copyto" {
		if !info.IsDir() && !info.Mode().IsRegular() {
			return 0, fmt.Errorf("%w: unsupported copy source", errInvalid)
		}
		// A symlink in the destination path could otherwise put the staging
		// directory inside the source being walked.
		if info.IsDir() {
			inside, e := within(r, path.Dir(b), info)
			if e != nil {
				return 0, e
			}
			if inside {
				return 0, fmt.Errorf("%w: overlapping directories", errInvalid)
			}
		}
		// A source alias can also point into the tree about to be replaced.
		if dst, e := r.Lstat(b); e == nil {
			if os.SameFile(info, dst) {
				return 0, fmt.Errorf("%w: identical files", errInvalid)
			}
			if dst.IsDir() {
				inside, e := within(r, path.Dir(a), dst)
				if e != nil {
					return 0, e
				}
				if inside {
					return 0, fmt.Errorf("%w: overlapping directories", errInvalid)
				}
			}
		} else if !errors.Is(e, fs.ErrNotExist) {
			return 0, e
		}
		tmp := path.Join(path.Dir(b), UploadPrefix+rand.Text())
		if err = r.Mkdir(tmp, 0700); err != nil {
			return 0, err
		}
		defer r.RemoveAll(tmp)
		staged := path.Join(tmp, "copy")
		n = 0
		if err = copyTree(r, r, a, staged, false, &n); err != nil {
			return 0, err
		}
		a = staged
	}
	if !q.Replace {
		return n, renameAt(r, a, b, unix.RENAME_NOREPLACE)
	}
	if err = r.Rename(a, b); err == nil {
		return n, nil
	}
	if !errors.Is(err, unix.ENOTEMPTY) && !errors.Is(err, unix.EEXIST) && !errors.Is(err, unix.ENOTDIR) && !errors.Is(err, unix.EISDIR) {
		return 0, err
	}
	displaced, err := r.Lstat(b)
	if err != nil {
		return 0, err
	}
	if err = notMounted(r, b); err != nil {
		return 0, err
	}
	if err = renameAt(r, a, b, unix.RENAME_EXCHANGE); err != nil {
		return 0, err
	}
	// The replacement is committed. Only the displaced object remains.
	if q.Op == "moveto" {
		current, err := r.Lstat(a)
		if err != nil || !os.SameFile(current, displaced) {
			return n, fmt.Errorf("moved, but %s changed during cleanup", a)
		}
		return n, r.RemoveAll(a)
	}
	return n, nil
}
