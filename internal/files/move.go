package files

// Moving between places (owner, 2027-01-02): a copy, and then the originals
// go to the recycle bin a delete of them would use. An item moves whole or
// not at all: one with anything in it that can't be copied isn't touched,
// and an original goes only when everything in it is at the destination and
// none of it changed since the copy began.
//
// A share user moves as themself: the look at the files, rsync and the
// delete all run with their own account, so the system decides what they
// may read, write and remove.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"packrat/internal/sys"
)

// CopyOrigin is where an original is deleted from: Path in Root, whose
// recycle bin takes it.
type CopyOrigin struct {
	Root string `json:"root"`
	Path string `json:"path"`
}

// ScanReq asks for a look at both sides of a copy: before it, or, with
// Since (when it began), whether each item may go.
type ScanReq struct {
	Srcs    []string  `json:"srcs"`
	Dst     string    `json:"dst"`
	FAT     bool      `json:"fat,omitempty"`
	FAT4G   bool      `json:"fat4g,omitempty"`
	ACLs    bool      `json:"acls,omitempty"`
	Replace string    `json:"replace,omitempty"`
	Block   int64     `json:"block,omitempty"`
	Move    bool      `json:"move,omitempty"`
	User    bool      `json:"user,omitempty"` // not root: look whether it may read and remove
	Since   time.Time `json:"since,omitzero"`
	Compare bool      `json:"compare,omitempty"` // CompareCopy's look, after the copy
}

// ScanRes is the answer, which a share user's helper sends back.
type ScanRes struct {
	Files     int64    `json:"files"`
	Bytes     int64    `json:"bytes"`
	NewFiles  int64    `json:"new_files"`
	NewDirs   int64    `json:"new_dirs"`
	NewBytes  int64    `json:"new_bytes"`
	Need      int64    `json:"need"`
	Same      int64    `json:"same"`
	SameBytes int64    `json:"same_bytes"`
	DifferN   int64    `json:"differ_n"`
	MissN     int64    `json:"miss_n"`
	LinksOut  int64    `json:"links_out"`
	Differ    []string `json:"differ,omitempty"`
	Missing   []string `json:"missing,omitempty"`
	Merged    string   `json:"merged,omitempty"`
	NoWrite   bool     `json:"no_write,omitempty"`
	// Stays says for each item why it can't move ("" = it can), or, with
	// Since, why it can't go now; movedAway for one that's gone already.
	Stays []string `json:"stays,omitempty"`
}

const movedAway = "gone"

func newScan(ctx context.Context, q ScanReq) *copyScan {
	return &copyScan{ctx: ctx, fat: q.FAT, fat4G: q.FAT4G, replace: q.Replace, block: max(q.Block, 1), user: q.User, acls: q.ACLs,
		links: map[[2]uint64]bool{}, relinks: map[[2]uint64]bool{}}
}

// scanCopy looks at both sides. For a move, only the items that can go
// count in what it returns.
func scanCopy(ctx context.Context, q ScanReq) (*copyScan, []string, error) {
	var stays []string
	var newer, differ int64 // in the items that stay: replacing them may let those go
	srcs := q.Srcs
	if q.Move {
		srcs = nil
		for _, src := range q.Srcs {
			why, one, err := whyStays(ctx, q, src)
			if err != nil {
				return nil, nil, err
			}
			if stays = append(stays, why); why == "" {
				srcs = append(srcs, src)
			} else if one != nil {
				newer, differ = newer+one.canNewer, differ+one.canDiffer
			}
		}
	}
	s := newScan(ctx, q)
	if q.Compare {
		s.since = q.Since
	}
	for _, src := range srcs {
		if err := s.walk(src, path.Join(q.Dst, path.Base(src)), path.Base(src)); err != nil {
			return nil, nil, err
		}
	}
	s.canNewer, s.canDiffer = s.canNewer+newer, s.canDiffer+differ
	s.noWrite = q.User && unix.Access(q.Dst, unix.W_OK|unix.X_OK) != nil
	return s, stays, nil
}

// whyStays looks at one item on its own. With q.Since the copy is done.
func whyStays(ctx context.Context, q ScanReq, src string) (string, *copyScan, error) {
	fi, err := os.Lstat(src)
	if errors.Is(err, fs.ErrNotExist) {
		return movedAway, nil, nil
	} else if err != nil {
		return "", nil, err
	}
	// the same thing under another path (a bind mount, a disk of a mergerfs
	// pool): all of it is "there", and its only copy would be deleted
	if sameThing(src, path.Join(q.Dst, path.Base(src)), fi) {
		return "it's the same file or folder there, reached another way", nil, nil
	}
	for p := path.Clean(q.Dst); fi.IsDir() && p != "/" && p != "."; p = path.Dir(p) {
		if sameThing(src, p, fi) {
			return "the destination is inside it, reached another way", nil, nil
		}
	}
	after := !q.Since.IsZero()
	if after {
		q.Replace = "" // what was to be replaced has been
	}
	s := newScan(ctx, q)
	s.late = q.Since
	if err := s.walk(src, path.Join(q.Dst, path.Base(src)), path.Base(src)); err != nil {
		return "", nil, err
	}
	// a folder's own ".." changes when it moves, so it must be writable too
	denied := q.User && (unix.Access(path.Dir(src), unix.W_OK|unix.X_OK) != nil || fi.IsDir() && unix.Access(src, unix.W_OK) != nil)
	in := "it is"
	if fi.IsDir() {
		in = "it holds"
	}
	switch {
	case denied:
		return "you may not remove it from its folder", s, nil
	case s.unread > 0:
		return "you can't read everything in it", s, nil
	case s.skipped > 0:
		return "it holds a recycle bin or snapshots, which don't move: pick what's in it instead", s, nil
	case s.other > 0:
		return in + " something that isn't a file, such as a socket", s, nil
	case s.lateN > 0:
		return "it changed while it was copied", s, nil
	case s.differN > 0 && fi.IsDir():
		return plural(s.differN, "name in it is", "names in it are") + " taken by something different there", s, nil
	case s.differN > 0:
		return "something different has its name there", s, nil
	case s.linksOut > 0:
		return in + " " + plural(s.linksOut, "link", "links") + ", which can't be kept there", s, nil
	case s.badNames > 0:
		return plural(s.badNames, "name", "names") + " can't be stored there, such as " + s.badName, s, nil
	case s.tooBig > 0 && s.fat4G:
		return in + " a file of 4 GiB or more, which FAT can't hold", s, nil
	case after && s.newFiles+s.newDirs > 0:
		return plural(s.newFiles+s.newDirs, "file or folder of it isn't", "files and folders of it aren't") + " there", s, nil
	}
	return "", s, nil
}

// sameThing reports whether two paths are one file or folder: the same
// inode, or one is on a disk of a mergerfs pool and the other is the pool's.
func sameThing(src, dst string, fi fs.FileInfo) bool {
	di, err := os.Lstat(dst)
	if err != nil {
		return false
	}
	if os.SameFile(fi, di) {
		return true
	}
	under := func(pooled, other string) bool {
		for _, p := range mergerPaths(pooled) {
			if pi, err := os.Lstat(p); err == nil {
				if oi, err := os.Lstat(other); err == nil && os.SameFile(pi, oi) {
					return true
				}
			}
		}
		return false
	}
	return under(dst, src) || under(src, dst)
}

// mergerPaths are where a path of a mergerfs pool is on its disks (none for
// any other path). Tests stand in their own.
var mergerPaths = func(p string) []string {
	b := make([]byte, 1<<16)
	n, err := unix.Lgetxattr(p, "user.mergerfs.allpaths", b)
	if err != nil || n == 0 {
		return nil
	}
	return strings.Split(strings.TrimRight(string(b[:n]), "\x00"), "\x00")
}

func (s *copyScan) result(stays []string) *ScanRes {
	return &ScanRes{Files: s.files, Bytes: s.bytes, NewFiles: s.newFiles, NewDirs: s.newDirs, NewBytes: s.newBytes, Need: s.need, Same: s.same, SameBytes: s.sameBytes,
		DifferN: s.differN, MissN: s.missN, LinksOut: s.linksOut, Differ: s.differ, Missing: s.missing, Merged: s.merged, NoWrite: s.noWrite, Stays: stays}
}

// scanAs is scanCopy as user ("" = root).
func scanAs(ctx context.Context, m *Manager, user, root string, q ScanReq) (*copyScan, []string, error) {
	if user == "" {
		return scanCopy(ctx, q)
	}
	q.User = true
	res, err := m.Run(ctx, Who{Name: user}, Req{Op: "scan", Root: root, Scan: &q}, nil)
	if err != nil {
		return nil, nil, err
	}
	r := res.Scan
	if r == nil || q.Move && len(r.Stays) != len(q.Srcs) {
		return nil, nil, errors.New("the files helper gave no answer")
	}
	return &copyScan{files: r.Files, bytes: r.Bytes, newFiles: r.NewFiles, newDirs: r.NewDirs, newBytes: r.NewBytes, need: r.Need, same: r.Same, sameBytes: r.SameBytes,
		differN: r.DifferN, missN: r.MissN, linksOut: r.LinksOut, differ: r.Differ, missing: r.Missing, merged: r.Merged, noWrite: r.NoWrite}, r.Stays, nil
}

// planMove checks what a move needs beyond a copy. It fills in where each
// original goes.
func (m *Manager) planMove(ctx context.Context, who Who, from, to Place, pl *CopyPlan) error {
	if from.MountReadOnly {
		return copyErr("%s is mounted read-only, so nothing can be moved out of it: copy it instead", from.Name)
	}
	for _, p := range []Place{from, to} {
		if !m.CanWrite(who, p) {
			return copyErr("you can read %s but not change it", p.Name)
		}
	}
	if !who.Admin {
		if from.Kind != "share" || to.Kind != "share" {
			return copyErr("you can move between shares only")
		}
		if pl.Replace != "" {
			return copyErr("replacing files while moving is for admins: rename or delete the ones there first")
		}
		pl.Job.User = who.Name
		// what they can't see doesn't show, not even by another error
		for _, x := range append([][2]string{{to.Root, pl.To}}, func() (out [][2]string) {
			for _, p := range pl.Paths {
				out = append(out, [2]string{from.Root, strings.Trim(p, "/")})
			}
			return out
		}()...) {
			if _, err := m.Run(ctx, who, Req{Op: "stat", Root: x[0], Path: strings.Trim(x[1], "/")}, nil); err != nil {
				return copyErr("you can't open %s", orPlace(x[1], to.Name))
			}
		}
	}
	pl.Job.Move = true
	pl.Job.BinUser = strings.Split(m.RecycleFor(who), "/")[1]
	return nil
}

func orPlace(p, place string) string {
	if p == "" {
		return place
	}
	return p
}

// origin is where item p of from, which is src on the NAS, is deleted
// from. What can't be deleted there can't be moved either.
func (m *Manager) origin(ctx context.Context, from Place, p, src string) (CopyOrigin, error) {
	base := path.Base(src)
	mi := m.mountinfo()
	if dev, err := devAt(src); err != nil {
		return CopyOrigin{}, err
	} else if up, err := devAt(path.Dir(src)); err != nil || up != dev {
		return CopyOrigin{}, copyErr("%s is a dataset or disk of its own: pick what's in it", base)
	}
	if in := mountsUnder(path.Dir(src), mi); slices.ContainsFunc(in, func(mp string) bool { return mp == src || strings.HasPrefix(mp, src+"/") }) {
		return CopyOrigin{}, copyErr("a dataset or disk is mounted at or in %s, and that can't move with it", base)
	}
	if ps, err := m.Places(ctx); err != nil {
		return CopyOrigin{}, err
	} else {
		for _, s := range ps {
			if r, err := filepath.EvalSymlinks(s.Root); err == nil && (r == src || strings.HasPrefix(r, src+"/")) {
				return CopyOrigin{}, copyErr("%s has the folder of the share %s in it: pick what's in the folder instead", base, s.Name)
			}
		}
	}
	if sh, in, ok := m.ShareAt(ctx, from, p); ok {
		return CopyOrigin{sh.Root, in}, nil
	}
	return CopyOrigin{from.Root, p}, nil
}

func devAt(p string) (uint64, error) {
	var st unix.Stat_t
	err := unix.Lstat(p, &st)
	return uint64(st.Dev), err
}

// Moved is how the last part of a move ended.
type Moved struct {
	Moved int64    // items
	Stays []string // items whose originals stayed, and why
	Bins  []string // the folders whose recycle bins took the originals
}

// FinishMove looks at each item again and puts the originals of those that
// are whole at the destination in the recycle bin. begun is when the copy
// started. managing is asked right before anything is removed.
func FinishMove(ctx context.Context, j CopyJob, begun, now time.Time, managing func() bool) (*Moved, error) {
	return (&Manager{}).finishMove(ctx, j, begun, now, managing)
}

func (m *Manager) finishMove(ctx context.Context, j CopyJob, begun, now time.Time, managing func() bool) (*Moved, error) {
	if len(j.Origins) != len(j.Srcs) || begun.IsZero() {
		return nil, errors.New("the move's record isn't whole")
	}
	_, stays, err := scanAs(ctx, m, j.User, j.Root, ScanReq{Srcs: j.Srcs, Dst: j.Dst, FAT: j.Mode == sys.CopyFAT, Move: true, Since: begun})
	if err != nil {
		return nil, err
	}
	out := &Moved{}
	stay := func(i int, why string) { out.Stays = append(out.Stays, shownName(path.Base(j.Srcs[i]))+": "+why) }
	byRoot, roots := map[string][]int{}, []string{}
	for i, why := range stays {
		switch why {
		case "":
			r := j.Origins[i].Root
			if byRoot[r] == nil {
				roots = append(roots, r)
			}
			byRoot[r] = append(byRoot[r], i)
		case movedAway: // by this move, before packratd restarted, or by someone: it isn't there either way
			out.Moved++
		default:
			stay(i, why)
		}
	}
	bin := path.Join(RecycleDir, j.BinUser, now.UTC().Format(stampLayout))
	for _, r := range roots {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if !managing() {
			return out, errors.New("Packrat was switched to read-only mode")
		}
		var paths []string
		for _, i := range byRoot[r] {
			paths = append(paths, j.Origins[i].Path)
		}
		// not ctx: a delete isn't cut off halfway
		res, err := m.Run(context.WithoutCancel(ctx), Who{Name: j.User, Admin: j.User == ""}, Req{Op: "trash", Root: r, Paths: paths, Recycle: bin}, nil)
		done := 0
		if res != nil {
			done = res.Done
		}
		if done > 0 {
			out.Moved += int64(done)
			out.Bins = append(out.Bins, r)
		}
		for n, i := range byRoot[r][min(done, len(paths)):] {
			why := "not removed, because the one before it couldn't be"
			if n == 0 && err != nil {
				why = fmt.Sprintf("it couldn't be removed: %v", err)
			}
			stay(i, why)
		}
	}
	return out, nil
}
