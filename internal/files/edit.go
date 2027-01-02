package files

// Saving a file edited in Files (owner, 2027-01-02): never over a change
// someone else made since it was opened, and the old content goes to the
// recycle bin a delete of it would use.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// errChanged: the file isn't the one that was opened.
var errChanged = errors.New("changed since you opened it")

// publishEdit puts tmp in p's place and p's old content in the recycle
// bin, which it names. The file there must be the one q.IfMatch names.
func publishEdit(r *os.Root, tmp, p string, q Req) (string, error) {
	d, err := lockShare(r)
	if err != nil {
		return "", err
	}
	defer d.Close()
	old, err := r.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("%s %w: it was renamed or deleted, so nothing was saved", path.Base(p), errChanged)
	case err != nil:
		return "", err
	case !old.Mode().IsRegular():
		return "", fmt.Errorf("%w: %s is a link or not a file: open the file it points to", errInvalid, p)
	case q.IfMatch == "" || ETag(entryOf(path.Base(p), old)) != q.IfMatch:
		return "", fmt.Errorf("%s %w, so nothing was saved over it", path.Base(p), errChanged)
	}
	// being allowed to change the folder isn't being allowed to change the
	// file: opening it for writing asks the system
	w, err := r.OpenFile(p, os.O_WRONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrPermission) {
		return "", fmt.Errorf("%w: you can read %s but not change it", fs.ErrPermission, path.Base(p))
	} else if err != nil {
		return "", err
	}
	defer w.Close()
	bin, kept, err := keepOld(r, p, q.Recycle)
	if err != nil {
		return "", fmt.Errorf("the old version couldn't go to the recycle bin, so nothing was saved: %w", err)
	}
	if keepAttrs(r, p, tmp, old) {
		err = r.Rename(tmp, p)
	} else {
		// the file's owner or access list can't be given to a new one (only
		// root may), so its content is replaced instead
		if err = refill(r, tmp, w); err != nil {
			err = fmt.Errorf("writing %s failed, and it may be cut short: its old version is in the recycle bin: %w", p, err)
			return bin, err
		}
		r.Remove(tmp) //nolint:errcheck // the next upload's sweep takes it
	}
	if err != nil { // still the old file: it isn't deleted
		r.Remove(kept)                     //nolint:errcheck
		r.Remove(path.Join(bin, Manifest)) //nolint:errcheck
		removeEmpty(r, bin)
		return "", err
	}
	return bin, nil
}

// keepOld copies p into a new recycle bin: the one of the dataset it's on.
// It returns the bin and the copy in it.
func keepOld(r *os.Root, p, recycle string) (bin, kept string, err error) {
	want, err := clean(recycle)
	if err != nil || !strings.HasPrefix(want, RecycleDir+"/") {
		return "", "", fmt.Errorf("%w: recycle bin %q", errInvalid, recycle)
	}
	top := "."
	share, err := devOf(r, ".")
	if err != nil {
		return "", "", err
	}
	if dev, err := devOf(r, p); err != nil {
		return "", "", err
	} else if dev != share {
		if top, err = datasetTop(r, p); err != nil {
			return "", "", err
		}
	}
	if bin, err = newBin(r, path.Join(top, want)); err != nil {
		return "", "", err
	}
	rel := p
	if top != "." {
		rel = strings.TrimPrefix(p, top+"/")
	}
	kept = path.Join(bin, rel)
	if err = r.MkdirAll(path.Dir(kept), 0o770); err == nil {
		err = copyOld(r, p, kept)
	}
	if err != nil {
		r.Remove(kept) //nolint:errcheck
		removeEmpty(r, bin)
		return "", "", err
	}
	writeManifest(r, bin, []string{rel})
	return bin, kept, nil
}

// copyOld copies a file with its date and permissions (the owner where
// it's allowed).
func copyOld(r *os.Root, from, to string) error {
	in, err := r.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := r.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if st, ok := info.Sys().(*syscall.Stat_t); ok && err == nil {
		out.Chown(int(st.Uid), int(st.Gid)) //nolint:errcheck // not root: the user's own
	}
	if err == nil {
		out.Chmod(info.Mode().Perm()) //nolint:errcheck // exFAT has none
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		r.Chtimes(to, info.ModTime(), info.ModTime()) //nolint:errcheck // the content is what counts
	}
	return err
}

// keepAttrs gives tmp the owner, permissions, access list and attributes
// of p, and reports whether it has them all.
func keepAttrs(r *os.Root, p, tmp string, old fs.FileInfo) bool {
	st, ok := old.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	a, err := r.Open(p)
	if err != nil {
		return false
	}
	defer a.Close()
	b, err := r.OpenFile(tmp, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer b.Close()
	if err := b.Chown(int(st.Uid), int(st.Gid)); err != nil {
		return false
	}
	if err := b.Chmod(old.Mode().Perm() | old.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky)); err != nil {
		return false
	}
	want, ok := xattrs(a)
	if !ok {
		return false
	}
	have, ok := xattrs(b)
	if !ok {
		return false
	}
	for n := range have { // such as an access list the folder gave it
		if _, ok := want[n]; !ok && unix.Fremovexattr(int(b.Fd()), n) != nil {
			return false
		}
	}
	for n, v := range want {
		if have[n] != v && unix.Fsetxattr(int(b.Fd()), n, []byte(v), 0) != nil {
			return false
		}
	}
	info, err := b.Stat()
	if err != nil {
		return false
	}
	now, ok := info.Sys().(*syscall.Stat_t)
	return ok && now.Uid == st.Uid && now.Gid == st.Gid && info.Mode() == old.Mode() && b.Sync() == nil
}

// xattrs reads a file's attributes, without its SELinux label: a new file
// gets the one of where it is. A filesystem without any has none.
func xattrs(f *os.File) (map[string]string, bool) {
	out := map[string]string{}
	fd := int(f.Fd())
	n, err := unix.Flistxattr(fd, nil)
	if errors.Is(err, unix.ENOTSUP) {
		return out, true
	}
	buf := make([]byte, n)
	if err == nil && n > 0 {
		n, err = unix.Flistxattr(fd, buf)
	}
	if err != nil {
		return nil, false
	}
	for _, name := range strings.Split(strings.TrimSuffix(string(buf[:n]), "\x00"), "\x00") {
		if name == "" || name == "security.selinux" {
			continue
		}
		v := make([]byte, 64<<10)
		k, err := unix.Fgetxattr(fd, name, v)
		if err != nil {
			return nil, false
		}
		out[name] = string(v[:k])
	}
	return out, true
}

// refill replaces w's content with tmp's.
func refill(r *os.Root, tmp string, w *os.File) error {
	in, err := r.Open(tmp)
	if err != nil {
		return err
	}
	defer in.Close()
	n, err := io.Copy(w, in)
	if err != nil {
		return err
	}
	if err := w.Truncate(n); err != nil {
		return err
	}
	return w.Sync()
}
