package files

// The recycle bin in Files (owner, 2026-12-19): list what each delete put
// in a share's bins, put it back, or delete it for good, before the purge
// does after RecycleDays. These run in the helper like every other Files
// operation: as a share user only on that user's own folder in each bin,
// with their own permissions; as an admin (root) on anyone's, after the
// purge's checks (#157): each bin's top, .recycle and the user's folder
// must be real folders, the user's folder must belong to that user, and
// what's moved or removed is reached through folders opened and checked,
// never through a path a share user could swap for a symlink meanwhile.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// BinDelete is one delete in a recycle bin: the folder it made there.
type BinDelete struct {
	// ID names it in requests: its folder, as a path in the share
	// (.recycle/robin/20261219-010203, or projects/www/.recycle/… in the
	// bin of a dataset inside the share).
	ID      string    `json:"id"`
	User    string    `json:"user"` // the bin folder's name: robin, admin-alex
	Deleted time.Time `json:"deleted"`
	Expires time.Time `json:"expires"` // when the purge empties it
	// Dataset is the folder of the dataset whose bin it's in, as a path in
	// the share ("" for the share's own bin).
	Dataset string `json:"dataset,omitempty"`
	// Items are what was deleted, as paths in the share where they were
	// (the first binItems); More counts the rest.
	Items []string `json:"items"`
	More  int      `json:"more,omitempty"`
}

// binItems is how many of a delete's items a listing names.
const binItems = 20

// stampLayout is the time a delete's folder is named after (UTC).
const stampLayout = "20060102-150405"

// stampTime reads a delete folder's name: 20261219-010203, or …-2 for
// a second delete in the same second.
func stampTime(s string) (time.Time, bool) {
	stamp := s
	if len(stamp) > 15 && stamp[15] == '-' {
		if _, err := strconv.Atoi(stamp[16:]); err != nil {
			return time.Time{}, false
		}
		stamp = stamp[:15]
	}
	t, err := time.Parse(stampLayout, stamp)
	return t, err == nil
}

// helperUID and binOwnerUID are the helper's own UID and the UID a user's
// bin folder must belong to (variables, so tests can stand in for root).
var (
	helperUID   = os.Getuid
	binOwnerUID = func(name string) (int, bool) {
		if strings.HasPrefix(name, "admin-") {
			return 0, true
		}
		u, err := user.Lookup(name)
		if err != nil {
			return 0, false
		}
		uid, err := strconv.Atoi(u.Uid)
		return uid, err == nil
	}
)

// binUsers is whose folders a request may reach: a share user only their
// own (q.User, which packratd sets), with the helper's own UID; root
// q.User's, or everyone's when it's "".
func binUsers(q Req, names []string) map[string]int {
	out := map[string]int{}
	if uid := helperUID(); uid != 0 {
		if q.User != "" && slices.Contains(names, q.User) {
			out[q.User] = uid
		}
		return out
	}
	for _, n := range names {
		if q.User != "" && n != q.User {
			continue
		}
		if uid, ok := binOwnerUID(n); ok {
			out[n] = uid
		}
	}
	return out
}

// openTop opens a bin's top (a path in the share; "." is the share's
// folder) only through real folders.
func openTop(r *os.Root, top string, tops []string) (*os.Root, error) {
	top, err := clean(top)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(tops, top) {
		return nil, fmt.Errorf("%w: %s has no recycle bin", errInvalid, top)
	}
	cur, err := r.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	if top == "." {
		return cur, nil
	}
	for _, c := range strings.Split(top, "/") {
		next, ok := openDir(cur, c, -1)
		cur.Close()
		if !ok {
			return nil, fmt.Errorf("%w: %s isn't a folder", errInvalid, top)
		}
		cur = next
	}
	return cur, nil
}

// splitID parses a delete's ID into its bin's top, user and stamp.
func splitID(id string) (top, who, stamp string, err error) {
	id, err = clean(id)
	if err != nil {
		return "", "", "", err
	}
	rest := id
	if i := strings.LastIndex(id, "/"+RecycleDir+"/"); i >= 0 {
		top, rest = id[:i], id[i+len(RecycleDir)+2:]
	} else if r, ok := strings.CutPrefix(id, RecycleDir+"/"); ok {
		top, rest = ".", r
	} else {
		return "", "", "", fmt.Errorf("%w: %s isn't in a recycle bin", errInvalid, id)
	}
	who, stamp, ok := strings.Cut(rest, "/")
	if _, good := stampTime(stamp); !ok || who == "" || strings.Contains(stamp, "/") || !good {
		return "", "", "", fmt.Errorf("%w: %s isn't a delete in a recycle bin", errInvalid, id)
	}
	return top, who, stamp, nil
}

// binOf opens the user folder a delete is in, checked, with the bin's
// top (for a restore) and the delete's folder name.
func binOf(r *os.Root, q Req, id string) (topR, bin *os.Root, stamp, top string, err error) {
	top, who, stamp, err := splitID(id)
	if err != nil {
		return nil, nil, "", "", err
	}
	topR, err = openTop(r, top, q.Tops)
	if err != nil {
		return nil, nil, "", "", err
	}
	fail := func(e error) (*os.Root, *os.Root, string, string, error) {
		topR.Close()
		return nil, nil, "", "", e
	}
	uid, ok := binUsers(q, []string{who})[who]
	if !ok {
		return fail(fmt.Errorf("%w: %s isn't in your recycle bin", fs.ErrPermission, id))
	}
	bins, ok := openDir(topR, RecycleDir, -1)
	if !ok {
		return fail(fmt.Errorf("%w: %s", fs.ErrNotExist, id))
	}
	defer bins.Close()
	bin, ok = openDir(bins, who, uid)
	if !ok {
		return fail(fmt.Errorf("%w: %s", fs.ErrNotExist, id))
	}
	if fi, err := bin.Lstat(stamp); err != nil || !fi.IsDir() {
		bin.Close()
		return fail(fmt.Errorf("%w: %s", fs.ErrNotExist, id))
	}
	return topR, bin, stamp, top, nil
}

// binList lists the deletes in the bins at q.Tops, newest first.
func binList(r *os.Root, q Req) (*Resp, error) {
	out := []BinDelete{}
	for _, top := range q.Tops {
		topR, err := openTop(r, top, q.Tops)
		if err != nil {
			continue // a dataset unmounted meanwhile
		}
		top, _ = clean(top)
		bins, ok := openDir(topR, RecycleDir, -1)
		if !ok {
			topR.Close()
			continue
		}
		names, _ := readNames(bins, ".")
		for who, uid := range binUsers(q, names) {
			bin, ok := openDir(bins, who, uid)
			if !ok {
				continue
			}
			stamps, _ := readNames(bin, ".")
			for _, s := range stamps {
				t, ok := stampTime(s)
				if fi, err := bin.Lstat(s); !ok || err != nil || !fi.IsDir() {
					continue
				}
				d := BinDelete{ID: path.Join(top, RecycleDir, who, s), User: who, Deleted: t, Expires: t.Add(RecycleDays * 24 * time.Hour)}
				if top != "." {
					d.Dataset = top
				}
				items := binItemsOf(bin, s)
				for i, it := range items {
					if i == binItems {
						d.More = len(items) - binItems
						break
					}
					p := it
					if top != "." {
						p = path.Join(top, it)
					}
					d.Items = append(d.Items, p)
				}
				if d.Items == nil {
					d.Items = []string{}
				}
				out = append(out, d)
			}
			bin.Close()
		}
		bins.Close()
		topR.Close()
	}
	slices.SortFunc(out, func(a, b BinDelete) int {
		if c := b.Deleted.Compare(a.Deleted); c != 0 {
			return c
		}
		return strings.Compare(b.ID, a.ID)
	})
	return &Resp{Bin: out}, nil
}

// Manifest is the file in a delete's folder naming what it holds, as
// paths below its bin's top (JSON), written by trash. Deletes made before
// it have none.
const Manifest = ".packrat-items"

func writeManifest(r *os.Root, bin string, items []string) {
	f, err := r.OpenFile(path.Join(bin, Manifest), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o660)
	if err != nil {
		return
	}
	json.NewEncoder(f).Encode(items) //nolint:errcheck // without it the list is worked out
	f.Close()
}

// manifestOf reads a delete's manifest: the items still in it.
func manifestOf(bin *os.Root, stamp string) ([]string, bool) {
	f, err := bin.Open(path.Join(stamp, Manifest))
	if err != nil {
		return nil, false
	}
	defer f.Close()
	var items []string
	if json.NewDecoder(io.LimitReader(f, 8<<20)).Decode(&items) != nil {
		return nil, false
	}
	out := []string{}
	for _, it := range items {
		if c, err := clean(it); err == nil && c != "." {
			if _, err := bin.Lstat(path.Join(stamp, c)); err == nil {
				out = append(out, c)
			}
		}
	}
	slices.Sort(out)
	return out, true
}

// binItemsOf names what one delete holds, as paths below its bin's top:
// from its manifest, or for a delete without one, worked out: it keeps the folders the items were in, so the folders it holds one
// inside another are taken for those, down to the first that holds more
// than one thing (or a file): photos/2026/IMG_0001.jpg, or the items of
// photos/2026 when several were deleted from there.
func binItemsOf(bin *os.Root, stamp string) []string {
	if items, ok := manifestOf(bin, stamp); ok {
		return items
	}
	dir := stamp
	for {
		names, err := readNames(bin, dir)
		if dir == stamp {
			names = slices.DeleteFunc(names, func(n string) bool { return n == Manifest })
		}
		if err != nil || len(names) == 0 {
			return nil
		}
		if len(names) == 1 {
			if fi, err := bin.Lstat(path.Join(dir, names[0])); err == nil && fi.IsDir() {
				if sub, err := readNames(bin, path.Join(dir, names[0])); err == nil && len(sub) > 0 {
					dir = path.Join(dir, names[0])
					continue
				}
			}
		}
		slices.Sort(names)
		out := make([]string, len(names))
		for i, n := range names {
			out[i] = strings.TrimPrefix(path.Join(dir, n), stamp+"/")
		}
		return out
	}
}

// binRemove deletes q.IDs for good.
func binRemove(r *os.Root, q Req) (*Resp, error) {
	n := 0
	for _, id := range q.IDs {
		topR, bin, stamp, _, err := binOf(r, q, id)
		if err != nil {
			return &Resp{Done: n}, err
		}
		if err = notMounted(bin, stamp); err == nil {
			err = bin.RemoveAll(stamp)
		}
		bin.Close()
		topR.Close()
		if err != nil {
			return &Resp{Done: n}, fmt.Errorf("%s: %w", id, err)
		}
		n++
	}
	return &Resp{Done: n}, nil
}

// binRestore puts q.IDs back where they were, below their bin's top,
// never replacing anything: a folder that exists again is gone into, and
// anything with something in its place now stays in the bin (Left). A
// delete left empty is removed.
func binRestore(r *os.Root, q Req) (*Resp, error) {
	res := &Resp{Left: []string{}}
	for _, id := range q.IDs {
		topR, bin, stamp, top, err := binOf(r, q, id)
		if err != nil {
			return res, err
		}
		err = restoreDelete(topR, bin, stamp, top, res)
		bin.Close()
		topR.Close()
		if err != nil {
			return res, fmt.Errorf("%s: %w", id, err)
		}
	}
	return res, nil
}

func restoreDelete(topR, bin *os.Root, stamp, top string, res *Resp) error {
	src, err := bin.Open(stamp)
	if err != nil {
		return err
	}
	defer src.Close()
	if err := restoreInto(topR, int(src.Fd()), ".", top, true, res); err != nil {
		return err
	}
	// the delete's folder, if nothing but its manifest is left in it
	if names, err := src.Readdirnames(-1); err == nil && len(slices.DeleteFunc(names, func(n string) bool { return n == Manifest })) == 0 {
		bin.Remove(path.Join(stamp, Manifest)) //nolint:errcheck
		bin.Remove(stamp)                      //nolint:errcheck
	}
	return nil
}

// restoreInto moves what the folder srcFD holds into rel, a folder below
// topR. Folders below srcFD are opened from it without following links.
func restoreInto(topR *os.Root, srcFD int, rel, top string, first bool, res *Resp) error {
	d, err := os.Open(fmt.Sprintf("/proc/self/fd/%d", srcFD))
	if err != nil {
		return err
	}
	names, err := d.Readdirnames(-1)
	d.Close()
	if err != nil {
		return err
	}
	slices.Sort(names)
	var dst *os.File
	for _, n := range names {
		if first && n == Manifest {
			continue
		}
		to := path.Join(rel, n)
		inShare := to
		if top != "." {
			inShare = path.Join(top, to)
		}
		var st unix.Stat_t
		if err := unix.Fstatat(srcFD, n, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return err
		}
		srcDir := st.Mode&unix.S_IFMT == unix.S_IFDIR
		li, err := topR.Lstat(to)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if dst == nil {
				if dst, err = topR.Open(rel); err != nil {
					return err
				}
				defer dst.Close()
			}
			if err := renameNoReplace(srcFD, n, int(dst.Fd()), n); err != nil {
				if errors.Is(err, fs.ErrExist) {
					res.Left = append(res.Left, inShare)
					continue
				}
				return fmt.Errorf("%s: %w", inShare, err)
			}
			res.Done++
		case err != nil:
			return err
		case li.IsDir() && srcDir:
			fd, err := unix.Openat(srcFD, n, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
			if err != nil {
				return err
			}
			err = restoreInto(topR, fd, to, top, false, res)
			if err == nil {
				unix.Unlinkat(srcFD, n, unix.AT_REMOVEDIR) //nolint:errcheck // left: something stayed in it
			}
			unix.Close(fd)
			if err != nil {
				return err
			}
		default:
			res.Left = append(res.Left, inShare)
		}
	}
	return nil
}

// renameNoReplace moves a name between folders only if nothing has it at
// the destination (Linux's RENAME_NOREPLACE); a filesystem without it
// gets a check first.
func renameNoReplace(fromFD int, from string, toFD int, to string) error {
	err := unix.Renameat2(fromFD, from, toFD, to, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) {
		var st unix.Stat_t
		if unix.Fstatat(toFD, to, &st, unix.AT_SYMLINK_NOFOLLOW) == nil {
			return fs.ErrExist
		}
		err = unix.Renameat(fromFD, from, toFD, to)
	}
	if errors.Is(err, unix.EEXIST) {
		return fs.ErrExist
	}
	if errors.Is(err, unix.EXDEV) {
		return errors.New("it's on another dataset than where it was now: move it back over SMB or SSH")
	}
	return err
}
