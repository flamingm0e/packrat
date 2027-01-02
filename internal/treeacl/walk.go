package treeacl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"packrat/internal/tz"
)

const (
	xAccess  = "system.posix_acl_access"
	xDefault = "system.posix_acl_default"
)

// Skipped are the folders left alone wherever they are: snapshots, the
// recycle bins (each user's is their own) and a restore's scratch folder.
var Skipped = []string{".zfs", ".snapshots", ".recycle", ".packrat-restore"}

// ErrNoACL: the filesystem keeps no POSIX ACLs.
var ErrNoACL = errors.New("this filesystem keeps no per-user permissions (POSIX ACLs)")

// beneath opens name in dir: never through a link, never into another
// mount.
func beneath(dir int, name string, flags uint64) (int, error) {
	for {
		fd, err := unix.Openat2(dir, name, &unix.OpenHow{Flags: flags | unix.O_CLOEXEC | unix.O_NOFOLLOW,
			Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV | unix.RESOLVE_BENEATH | unix.RESOLVE_NO_MAGICLINKS})
		if err != unix.EINTR && err != unix.EAGAIN {
			return fd, err
		}
	}
}

// openRoot opens a share's folder. Only its first part (/mnt, /srv) may be
// a link, which the system made: anybody could have made one further down.
func openRoot(p string) (int, error) {
	if p != path.Clean(p) || !strings.HasPrefix(p, "/") || p == "/" {
		return -1, fmt.Errorf("%q isn't a folder to work in", p)
	}
	first, rest, _ := strings.Cut(p[1:], "/")
	top, err := unix.Open("/"+first, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, &os.PathError{Op: "open", Path: "/" + first, Err: err}
	}
	defer unix.Close(top)
	if rest == "" {
		rest = "."
	}
	fd, err := unix.Openat2(top, rest, &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS})
	if err != nil {
		return -1, &os.PathError{Op: "open", Path: p, Err: err}
	}
	return fd, nil
}

// An O_PATH file takes no xattr calls itself, but its name in /proc leads
// to the very file that is open, wherever it was moved.
func proc(fd int) string { return fmt.Sprintf("/proc/self/fd/%d", fd) }

func getACL(fd int, name string) (acl, error) {
	buf := make([]byte, 1024)
	for {
		n, err := unix.Getxattr(proc(fd), name, buf)
		switch {
		case err == unix.ERANGE && len(buf) < 1<<16:
			buf = make([]byte, 1<<16)
			continue
		case err == unix.EINTR:
			continue
		case err == unix.ENODATA:
			return nil, nil
		case err == unix.EOPNOTSUPP:
			return nil, ErrNoACL
		case err != nil:
			return nil, err
		case n == 4: // an empty default ACL
			return nil, nil
		}
		return parseACL(buf[:n])
	}
}

func setACL(fd int, name string, a acl) error {
	if a == nil {
		if err := unix.Removexattr(proc(fd), name); err != unix.ENODATA {
			return err
		}
		return nil
	}
	return unix.Setxattr(proc(fd), name, a.bytes(), 0)
}

func readNode(fd int, st *unix.Stat_t, modes bool) (*node, error) {
	get := func(name string) (acl, error) {
		a, err := getACL(fd, name)
		if modes && errors.Is(err, ErrNoACL) {
			return nil, nil
		}
		return a, err
	}
	n := &node{dir: st.Mode&unix.S_IFMT == unix.S_IFDIR, mode: st.Mode, uid: st.Uid, gid: st.Gid}
	var err error
	if n.access, err = get(xAccess); err != nil {
		return nil, err
	}
	if n.access == nil {
		n.access = modeACL(st.Mode)
	}
	if n.dir {
		n.def, err = get(xDefault)
	}
	return n, err
}

// Opts bound a walk.
type Opts struct {
	// Except are folders with their own access (shares inside this one),
	// relative to the root.
	Except []string
	Depth  int       // levels below the root (0: all)
	Until  time.Time // stop looking then (zero: never)
	// Modes: on a filesystem that keeps no ACLs (yet), go by the modes
	Modes bool
	// Inner leaves the root itself out
	Inner bool
}

// item is a file or folder the walk reached; fd is the walk's own.
type item struct {
	rel string
	fd  int
	st  unix.Stat_t
	n   *node
}

// Skips are what a walk left alone.
type Skips struct {
	Links  int      `json:"links,omitempty"`
	Mounts []string `json:"mounts,omitempty"` // other datasets, disks and subvolumes
	Shares []string `json:"shares,omitempty"` // shares inside with their own access
	Kept   []string `json:"kept,omitempty"`   // snapshots, recycle bins
	// Unread could not be looked at
	Unread int `json:"unread,omitempty"`
}

var errTime = errors.New("out of time")

const maxNames = 20

func note(l *[]string, s string) {
	if len(*l) < maxNames {
		*l = append(*l, s)
	}
}

// walk visits root and everything in it, folders before what they hold.
func walk(ctx context.Context, root string, o Opts, sk *Skips, visit func(*item) error) error {
	fd, err := openRoot(root)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	n, err := readNode(fd, &st, o.Modes)
	if err != nil {
		return err
	}
	if !o.Inner {
		if err := visit(&item{".", fd, st, n}); err != nil {
			return err
		}
	}
	return walkDir(ctx, fd, ".", 1, st.Dev, o, sk, visit)
}

func walkDir(ctx context.Context, dir int, rel string, depth int, dev uint64, o Opts, sk *Skips, visit func(*item) error) error {
	dup, err := unix.FcntlInt(uintptr(dir), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(dup), rel)
	names, err := f.Readdirnames(-1)
	f.Close()
	if err != nil {
		sk.Unread++
		return nil
	}
	slices.Sort(names)
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !o.Until.IsZero() && tz.Now().After(o.Until) {
			return errTime
		}
		p := path.Join(rel, name)
		if slices.Contains(Skipped, name) {
			note(&sk.Kept, p)
			continue
		}
		if slices.Contains(o.Except, p) {
			note(&sk.Shares, p)
			continue
		}
		if err := walkOne(ctx, dir, name, p, depth, dev, o, sk, visit); err != nil {
			return err
		}
	}
	return nil
}

func walkOne(ctx context.Context, dir int, name, p string, depth int, dev uint64, o Opts, sk *Skips, visit func(*item) error) error {
	fd, err := beneath(dir, name, unix.O_PATH)
	switch {
	case err == unix.ENOENT: // deleted meanwhile
		return nil
	case err == unix.EXDEV:
		note(&sk.Mounts, p)
		return nil
	case err == unix.ELOOP:
		sk.Links++
		return nil
	case err == unix.EMFILE || err == unix.ENFILE:
		return fmt.Errorf("%s: %w", p, err)
	case err != nil:
		sk.Unread++
		return nil
	}
	defer func() { unix.Close(fd) }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		sk.Unread++
		return nil
	}
	kind := st.Mode & unix.S_IFMT
	switch {
	case kind == unix.S_IFLNK:
		sk.Links++
		return nil
	case kind != unix.S_IFDIR && kind != unix.S_IFREG:
		return nil // sockets, pipes, devices
	case st.Dev != dev: // a Btrfs subvolume, which is no mount
		note(&sk.Mounts, p)
		return nil
	}
	if kind == unix.S_IFDIR {
		// to list it; "." of the folder that is open, so still the same one
		rd, err := beneath(fd, ".", unix.O_RDONLY|unix.O_DIRECTORY)
		if err != nil {
			sk.Unread++
			return nil
		}
		unix.Close(fd)
		fd = rd
	}
	n, err := readNode(fd, &st, o.Modes)
	if errors.Is(err, ErrNoACL) {
		return err
	}
	if err != nil {
		sk.Unread++
		return nil
	}
	if err := visit(&item{p, fd, st, n}); err != nil {
		return err
	}
	if kind == unix.S_IFDIR && (o.Depth == 0 || depth < o.Depth) {
		return walkDir(ctx, fd, p, depth+1, dev, o, sk, visit)
	}
	return nil
}

// Refusal is who can't use what is inside as the share says.
type Refusal struct {
	Name string `json:"name"`
	// Folders and Files refuse them; Top are the folders and files of
	// those that aren't inside another one of them, and TopCount how many
	// there are (Top names the first).
	Folders  int      `json:"folders"`
	Files    int      `json:"files"`
	Top      []string `json:"top"`
	TopCount int      `json:"top_count"`
}

// Found is what a check found.
type Found struct {
	// Folders and Files looked at
	Folders int `json:"folders"`
	Files   int `json:"files"`
	// ChangeFolders and ChangeFiles don't match the share's access: they
	// refuse somebody, or (folders) new files in them would
	ChangeFolders int       `json:"change_folders"`
	ChangeFiles   int       `json:"change_files"`
	Refused       []Refusal `json:"refused"`
	// Private of those are open to their owner only
	Private int `json:"private,omitempty"`
	// Linked of those files have another name somewhere (hard links),
	// which gets the access too
	Linked int   `json:"linked,omitempty"`
	Skips  Skips `json:"skipped"`
	// Partial: the check stopped before the end
	Partial bool `json:"partial,omitempty"`
}

// Changes is how many files and folders don't match.
func (f *Found) Changes() int { return f.ChangeFolders + f.ChangeFiles }

// Check looks at everything in root. It changes nothing.
func Check(ctx context.Context, root string, want Want, o Opts) (*Found, error) {
	f := &Found{Refused: []Refusal{}}
	by, last := map[string]*Refusal{}, map[string]string{}
	err := walk(ctx, root, o, &f.Skips, func(it *item) error {
		if it.n.dir {
			f.Folders++
		} else {
			f.Files++
		}
		for _, who := range it.n.refused(want) {
			r := by[who]
			if r == nil {
				r = &Refusal{Name: who, Top: []string{}}
				by[who] = r
			}
			if it.n.dir {
				r.Folders++
			} else {
				r.Files++
			}
			if up, ok := last[who]; !ok || (up != "." && !strings.HasPrefix(it.rel, up+"/")) {
				note(&r.Top, it.rel)
				r.TopCount++
				if last[who] = it.rel; !it.n.dir {
					last[who] = it.rel + "/"
				}
			}
		}
		if _, _, changed := it.n.fix(want); changed {
			if it.n.dir {
				f.ChangeFolders++
			} else if f.ChangeFiles++; it.st.Nlink > 1 {
				f.Linked++
			}
			if it.n.mode&0o077 == 0 {
				f.Private++
			}
		}
		return nil
	})
	if errors.Is(err, errTime) {
		err, f.Partial = nil, true
	}
	for _, w := range want.Who {
		if r := by[w.Name]; r != nil {
			f.Refused = append(f.Refused, *r)
		}
	}
	if r := by["everyone"]; r != nil {
		f.Refused = append(f.Refused, *r)
	}
	return f, err
}

// Quick checks for at most the time given, the upper levels first: those
// are what somebody who opens the share runs into.
func Quick(ctx context.Context, root string, want Want, o Opts, most time.Duration) (*Found, error) {
	o.Until = tz.Now().Add(most)
	var best *Found
	for _, o.Depth = range []int{1, 3, 0} {
		f, err := Check(ctx, root, want, o)
		if err != nil {
			return nil, err
		}
		if best == nil || !f.Partial || f.Changes() > best.Changes() {
			best = f
		}
		if f.Partial {
			best.Partial = true
			break
		}
	}
	return best, nil
}
