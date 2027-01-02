package files

// Copies between shares, pools and disks (Phase 16, owner 2026-12-24):
// the review (size, room, what keeps its owners) and, once rsync is done,
// what it left out. A file whose name is taken there is skipped, unless
// the review was asked to replace it (Q55, owner 2026-12-25): then the old
// one goes to its recycle bin (copyreplace.go).

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"packrat/internal/sys"
)

// CopyRequest is what to copy: items of one place into a folder of a place.
type CopyRequest struct {
	Place   string   `json:"place"`
	Paths   []string `json:"paths"`
	ToPlace string   `json:"to_place"`
	To      string   `json:"to"`
	// Replace is what happens to a different file that has the name:
	// "" skips it, ReplaceNewer or ReplaceDiffer replace it.
	Replace string `json:"replace,omitempty"`
	// Move removes the originals once they're copied (move.go).
	Move bool `json:"move,omitempty"`
}

// CopyPlan is a copy's review.
type CopyPlan struct {
	CopyRequest
	From  string `json:"from"` // the folder on the NAS the items are in ("" when they're in several)
	Into  string `json:"into"` // the folder on the NAS they go to
	Files int64  `json:"files"`
	Bytes int64  `json:"bytes"`
	// NewFiles and NewBytes are what isn't there yet; Free the room there.
	NewFiles int64  `json:"new_files"`
	NewBytes int64  `json:"new_bytes"`
	Free     int64  `json:"free"`
	Owners   string `json:"owners"`
	// Differ: names taken by a different file that stays (the first ones,
	// and how many). Same: files already there.
	Differ      []string `json:"differ"`
	DifferCount int64    `json:"differ_count"`
	Same        int64    `json:"same"`
	// Replaces: the files replaced (the first ones, how many, and the size
	// of what replaces them), and the folders whose recycle bin the old
	// ones go to.
	Replaces      []string `json:"replaces"`
	ReplacesCount int64    `json:"replaces_count"`
	ReplacesBytes int64    `json:"replaces_bytes"`
	Bins          []string `json:"bins"`
	// CanNewer and CanDiffer are how many each choice would replace.
	// Stays: a move's items that can't go, each with why: they aren't
	// copied either. OriginBins: the folders whose recycle bins take the
	// originals of the others.
	Stays      []string `json:"stays,omitempty"`
	OriginBins []string `json:"origin_bins,omitempty"`
	CanNewer   int64    `json:"can_newer"`
	CanDiffer  int64    `json:"can_differ"`
	Notes      []string `json:"notes"`
	Warnings   []string `json:"warnings"`
	// Problem says why it can't be copied ("" = it can).
	Problem  string `json:"problem,omitempty"`
	Command  string `json:"command"`
	Pkr      string `json:"pkr"`
	Revision string `json:"revision"`

	Job CopyJob `json:"-"`
}

// CopyJob is what the job runs: absolute paths, resolved.
type CopyJob struct {
	Mode string   `json:"mode"` // sys.CopyModes
	Srcs []string `json:"srcs"`
	Dst  string   `json:"dst"`
	Root string   `json:"root"` // the place written to
	// SrcFS and DstFS are the filesystems reviewed: a disk unplugged (or
	// another one mounted there) before the job starts is noticed.
	SrcFS string `json:"src_fs"`
	DstFS string `json:"dst_fs"`
	Need  int64  `json:"need"` // room, in whole blocks
	Files int64  `json:"files"`
	Bytes int64  `json:"bytes"` // to copy
	Same  int64  `json:"same"`
	// SameBytes: the size of the files already there.
	SameBytes int64 `json:"same_bytes"`
	// Replace is the request's; Steps are the replacing rsyncs, one for
	// each recycle bin, and Kept how many different files stay.
	Replace string        `json:"replace,omitempty"`
	Steps   []CopyReplace `json:"steps,omitempty"`
	Kept    int64         `json:"kept,omitempty"`
	// BinUser is the folder in the recycle bins the old ones go to.
	BinUser string `json:"bin_user,omitempty"`
	// Move: then the originals go, each from its Origin (as Srcs). User is
	// the share user it all runs as ("" = root).
	Move    bool         `json:"move,omitempty"`
	Origins []CopyOrigin `json:"origins,omitempty"`
	User    string       `json:"user,omitempty"`
}

// CopyResult is what a finished copy left behind.
type CopyResult struct {
	Copied   int64    `json:"copied"`   // files that are there now and weren't
	Replaced int64    `json:"replaced"` // files replaced: the old ones are in a recycle bin
	Bytes    int64    `json:"bytes"`    // the size of both
	Differ   []string `json:"differ"`
	DifferN  int64    `json:"differ_count"`
	Missing  []string `json:"missing"`
	MissN    int64    `json:"missing_count"`
	Links    int64    `json:"links"` // left out where links can't be kept
	// Moved: a move's items whose originals are in the recycle bins of
	// OriginBins; Stays: those that stayed, and why.
	Moved      int64    `json:"moved,omitempty"`
	Stays      []string `json:"stays,omitempty"`
	OriginBins []string `json:"origin_bins,omitempty"`
}

// ErrCopy is a copy that can't be planned as asked.
var ErrCopy = errors.New("can't copy")

func copyErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrCopy, fmt.Sprintf(format, a...))
}

const copyShown = 20 // names listed

// where copies may read and write (tests use /tmp)
var copyRoot, copyPath = sys.CopyRoot, sys.CopyPath

// fatFS are the filesystems that keep no owners, permissions or links.
var fatFS = map[int64]string{0x4d44: "FAT", 0x2011bab0: "exFAT", 0x5346544e: "NTFS", 0x7366746e: "NTFS"}

var fatName = regexp.MustCompile(`["*:<>?\\|\x00-\x1f]`)

// PlanCopy reviews a copy. It reads every folder copied, so it can take a
// while on a large one; ctx stops it.
func (m *Manager) PlanCopy(ctx context.Context, who Who, q CopyRequest) (*CopyPlan, error) {
	if !who.Admin && !q.Move {
		return nil, copyErr("copying between shares, pools and disks is for admins")
	}
	if len(q.Paths) == 0 || len(q.Paths) > 200 {
		return nil, copyErr("copy 1 to 200 items at a time, or the folder they're in")
	}
	if !slices.Contains([]string{"", ReplaceNewer, ReplaceDiffer}, q.Replace) {
		return nil, copyErr("replace is %s or %s, or left out to replace nothing", ReplaceNewer, ReplaceDiffer)
	}
	from, err := m.Place(ctx, who, q.Place)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", q.Place, err)
	}
	to, err := m.Place(ctx, who, q.ToPlace)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", q.ToPlace, err)
	}
	pl := &CopyPlan{CopyRequest: q, Differ: []string{}, Replaces: []string{}, Bins: []string{}, Notes: []string{}, Warnings: []string{}}
	j := &pl.Job
	if q.Move {
		if err := m.planMove(ctx, who, from, to, pl); err != nil {
			return nil, err
		}
	}
	if j.Root, pl.Into, err = realFolder(to, q.To); err != nil {
		return nil, err
	}
	j.Dst = pl.Into
	if !copyRoot(j.Root) || !copyPath(j.Dst) {
		return nil, copyErr("Packrat doesn't copy into %s", j.Dst)
	}
	var st unix.Statfs_t
	if err := unix.Statfs(j.Dst, &st); err != nil {
		return nil, err
	}
	if to.MountReadOnly || st.Flags&unix.ST_RDONLY != 0 {
		return nil, copyErr("%s is mounted read-only", to.Name)
	}
	pl.Free = int64(st.Bavail) * blockSize(&st)
	j.DstFS = fsID(&st)

	names, dirs := map[string]bool{}, map[string]bool{}
	for i, p := range q.Paths {
		p, err := clean(strings.Trim(p, "/"))
		if err != nil || p == "." {
			return nil, copyErr("pick items inside %s, not all of it", from.Name)
		}
		pl.Paths[i] = p
		base := path.Base(p)
		if slices.Contains(sys.CopySkipped, base) {
			return nil, copyErr("%s holds snapshots or deleted files: Packrat doesn't copy it", base)
		}
		if names[base] {
			return nil, copyErr("two of the items are called %s: copy them one at a time", base)
		}
		names[base] = true
		_, dir, err := realFolder(from, path.Dir(p))
		if err != nil {
			return nil, err
		}
		dirs[dir] = true
		src := path.Join(dir, base)
		if !copyPath(src) {
			return nil, copyErr("Packrat can't copy %q: copy the folder it's in", base)
		}
		fi, err := os.Lstat(src)
		if err != nil {
			return nil, copyErr("there is no %s in %s", p, from.Name)
		}
		if sameFile(dir, j.Dst) {
			return nil, copyErr("%s is in this folder already: pick another one", base)
		}
		// the destination inside what's copied, by any path to it
		if fi.IsDir() {
			for d := j.Dst; d != "/"; d = path.Dir(d) {
				if sameFile(d, src) {
					return nil, copyErr("%s can't be copied into itself: pick a folder outside it", base)
				}
			}
		}
		j.Srcs = append(j.Srcs, src)
		if q.Move {
			o, err := m.origin(ctx, from, p, src)
			if err != nil {
				return nil, err
			}
			j.Origins = append(j.Origins, o)
		}
		var ss unix.Statfs_t
		if err := unix.Statfs(dir, &ss); err != nil {
			return nil, err
		}
		if id := fsID(&ss); !strings.Contains(j.SrcFS+" ", id+" ") {
			j.SrcFS = strings.TrimSpace(j.SrcFS + " " + id)
		}
	}
	if len(dirs) == 1 {
		pl.From = path.Dir(j.Srcs[0])
	}

	fat := fatFS[int64(uint32(st.Type))]
	if fat == "" && slices.Contains([]string{"ntfs", "ntfs3", "fuseblk"}, to.Engine) {
		fat = "NTFS"
	}
	share := m.shareOver(ctx, j.Dst)
	switch {
	case fat != "":
		j.Mode, pl.Owners = sys.CopyFAT, "Not kept"
		pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s is %s, which can't keep owners, permissions or links. Files and their dates are copied; links are left out.", to.Name, fat))
	case share != "":
		j.Mode, pl.Owners = sys.CopyShare, "The files get the share's own owner and permissions, as an upload does"
		if j.User != "" {
			j.Mode, pl.Owners = sys.CopyUser, "The files become yours, with the share's permissions, as an upload does"
		}
		if to.Name != share || to.Kind != "share" {
			pl.Notes = append(pl.Notes, "This folder is in the share "+share+", so the files get the share's own permissions.")
		}
	default:
		j.Mode, pl.Owners = sys.CopyKeep, "Kept as they are, with permissions, dates and links"
		if !hasXattr(j.Dst, "system.posix_acl_access") {
			j.Mode = sys.CopyNoACL
			if !hasXattr(j.Dst, "user.packrat") {
				j.Mode = sys.CopyNoXattr
			}
		}
	}

	s, stays, err := scanAs(ctx, m, j.User, j.Root, ScanReq{Srcs: j.Srcs, Dst: j.Dst, FAT: fat != "", FAT4G: fat == "FAT", Replace: q.Replace, Block: blockSize(&st),
		ACLs: j.Mode == sys.CopyNoACL || j.Mode == sys.CopyNoXattr, Move: q.Move})
	if err != nil {
		return nil, err
	}
	if s.noWrite {
		return nil, copyErr("you may not add files to %s", j.Dst)
	}
	if q.Move {
		srcs, origins := j.Srcs, j.Origins
		j.Srcs, j.Origins = nil, nil
		for i, why := range stays {
			if why == movedAway {
				why = "it's gone"
			}
			if why != "" {
				pl.Stays = append(pl.Stays, shownName(path.Base(srcs[i]))+": "+why)
				continue
			}
			j.Srcs, j.Origins = append(j.Srcs, srcs[i]), append(j.Origins, origins[i])
			if !slices.Contains(pl.OriginBins, origins[i].Root) {
				pl.OriginBins = append(pl.OriginBins, origins[i].Root)
			}
		}
		pl.Notes = append(pl.Notes, "Each original goes to the recycle bin once everything in it is there and nothing in it changed meanwhile. It can be restored from there for 14 days, and takes up its space until then.")
	}
	pl.Files, pl.Bytes, pl.NewFiles, pl.NewBytes, pl.Same = s.files, s.bytes, s.newFiles, s.newBytes, s.same
	pl.Differ, pl.DifferCount = append(pl.Differ, s.differ...), s.differN
	pl.Replaces, pl.ReplacesCount, pl.ReplacesBytes = append(pl.Replaces, s.replaces...), int64(len(s.pairs)), s.replBytes
	pl.CanNewer, pl.CanDiffer = s.canNewer, s.canDiffer
	j.Need, j.Files, j.Bytes, j.Same, j.SameBytes = s.need, s.files, s.newBytes+s.replBytes, s.same, s.sameBytes
	if len(s.pairs) > 0 {
		j.Replace, j.Kept, j.BinUser = q.Replace, s.differN, strings.Split(m.RecycleFor(who), "/")[1]
		j.Steps = copySteps(s.pairs, j.Dst, m.copyBins(ctx, to, j.Root))
		for _, st := range j.Steps {
			pl.Bins = append(pl.Bins, st.Top)
		}
	}

	if s.merged != "" && j.Mode != sys.CopyFAT && j.Mode != sys.CopyShare && j.Mode != sys.CopyUser {
		stay := "The files in it stay as they are"
		if len(s.pairs) > 0 {
			stay = "Files only it has stay as they are"
		}
		pl.Notes = append(pl.Notes, fmt.Sprintf("%s is there already, so the copy goes into it. "+stay+", but folders on both sides get the owner, permissions and date of the ones copied.", s.merged))
	}
	if s.skipped > 0 {
		pl.Notes = append(pl.Notes, "Snapshots and recycle bins inside the folders are left out.")
	}
	if s.hasACL {
		pl.Warnings = append(pl.Warnings, to.Name+" can't keep access lists (ACLs), and some of these files have them. Owners and permissions are kept.")
	}
	if s.linksOut > 0 {
		pl.Warnings = append(pl.Warnings, plural(s.linksOut, "link", "links")+" will be left out.")
	}
	if s.badNames > 0 {
		pl.Warnings = append(pl.Warnings, fmt.Sprintf(`%s can't be stored on %s, because of a character such as : ? * or ". They won't be copied. The first: %s`, plural(s.badNames, "name", "names"), fat, s.badName))
	}
	if s.tooBig > 0 && fat == "FAT" {
		pl.Warnings = append(pl.Warnings, plural(s.tooBig, "file is", "files are")+" 4 GiB or larger, which FAT can't hold. They won't be copied.")
	}
	switch {
	case q.Move && len(j.Srcs) == 0:
		pl.Problem = "Nothing can be moved as it is."
	case q.Move && s.need <= pl.Free: // also when it's all there already: then only the originals go
	case s.newFiles == 0 && s.newDirs == 0 && s.differN == 0 && len(s.pairs) == 0:
		pl.Problem = "Everything is there already: there's nothing to copy."
	case s.newFiles == 0 && s.newDirs == 0 && len(s.pairs) == 0 && q.Replace == ReplaceNewer:
		pl.Problem = "There's nothing to copy: every name is taken there already, and no file here is newer."
	case s.newFiles == 0 && s.newDirs == 0 && len(s.pairs) == 0 && q.Replace == "" && s.canDiffer > 0:
		pl.Problem = "There's nothing to copy unless files are replaced: every name is taken there already."
	case s.newFiles == 0 && s.newDirs == 0 && len(s.pairs) == 0:
		pl.Problem = "There's nothing to copy: every name is taken there already."
	case s.need > pl.Free:
		pl.Problem = fmt.Sprintf("It doesn't fit: %s to copy, %s free on %s. Nothing was copied. Free some space, or pick another place.", Size(s.need), Size(pl.Free), to.Name)
	}
	args := sys.CopyArgs(j.Mode, j.Srcs, j.Dst)
	pl.Command = "rsync"
	if j.User != "" {
		pl.Command = "sudo -u " + j.User + " rsync"
	}
	for _, a := range args {
		pl.Command += " " + shellQuote(a)
	}
	for i, st := range j.Steps {
		pl.Command += fmt.Sprintf("\n# then replace %s; the old ones go to the recycle bin (JOB: the job's number, TIME: when it starts)\nrsync", plural(int64(len(st.Names)), "file", "files"))
		list := strings.Replace(sys.CopyList(0, i), "-0-", "-JOB-", 1)
		for _, a := range sys.ReplaceArgs(j.Mode, j.Replace == ReplaceNewer, list, st.Backup(path.Join(st.Top, RecycleDir, j.BinUser, "TIME")), st.Base) {
			pl.Command += " " + shellQuote(a)
		}
	}
	if q.Move {
		pl.Command += "\n# then look at both sides, and put each original that is whole there in the recycle bin of " + strings.Join(pl.OriginBins, ", ")
	}
	if q.Move && len(j.Srcs) == 0 {
		pl.Command = ""
	}
	pl.Pkr = "pkr files cp"
	if q.Move {
		pl.Pkr = "pkr files mv"
	}
	for _, p := range pl.Paths {
		pl.Pkr += " " + shellQuote(q.Place+":"+p)
	}
	pl.Pkr += " " + shellQuote(q.ToPlace+":"+strings.Trim(q.To, "/"))
	if q.Replace != "" {
		pl.Pkr += " --replace " + q.Replace
	}
	h := sha256.New()
	json.NewEncoder(h).Encode([]any{pl.CopyRequest, j, pl.Differ, pl.Stays}) //nolint:errcheck // a hash takes everything
	for _, st := range j.Steps {
		io.WriteString(h, strings.Join(st.Names, "\x00")) //nolint:errcheck
	}
	pl.Revision = fmt.Sprintf("%x", h.Sum(nil))[:24]
	return pl, nil
}

// CheckCopy looks again as the job starts: the same filesystems, no
// folder swapped for a link, and still room.
func CheckCopy(j CopyJob) error {
	if _, err := exec.LookPath("rsync"); err != nil {
		return errors.New("rsync isn't installed")
	}
	if r, err := filepath.EvalSymlinks(j.Dst); err != nil || r != j.Dst {
		return fmt.Errorf("%s changed or is gone: nothing was copied. Review the copy again", j.Dst)
	}
	var st unix.Statfs_t
	if err := unix.Statfs(j.Dst, &st); err != nil {
		return err
	}
	if fsID(&st) != j.DstFS {
		return fmt.Errorf("another filesystem is at %s now: nothing was copied. Review the copy again", j.Dst)
	}
	if free := int64(st.Bavail) * blockSize(&st); j.Need > free {
		return fmt.Errorf("it doesn't fit anymore: %s to copy, %s free. Nothing was copied", Size(j.Need), Size(free))
	}
	for _, s := range j.Srcs {
		dir := path.Dir(s)
		if r, err := filepath.EvalSymlinks(dir); err != nil || r != dir {
			return fmt.Errorf("%s changed or is gone: nothing was copied. Review the copy again", dir)
		}
		var ss unix.Statfs_t
		if err := unix.Statfs(dir, &ss); err != nil {
			return err
		}
		if !strings.Contains(j.SrcFS+" ", fsID(&ss)+" ") {
			return fmt.Errorf("another filesystem is at %s now: nothing was copied. Review the copy again", dir)
		}
	}
	return nil
}

// CompareCopy looks at both sides once rsync is done: what's there now,
// and what isn't (a name taken by a different file, a file that couldn't
// be copied). Files changed since the copy started aren't reported.
func CompareCopy(ctx context.Context, j CopyJob, since time.Time) (*CopyResult, error) {
	s, _, err := scanAs(ctx, &Manager{}, j.User, j.Root, ScanReq{Srcs: j.Srcs, Dst: j.Dst, FAT: j.Mode == sys.CopyFAT, Compare: true, Since: since})
	if err != nil {
		return nil, err
	}
	return &CopyResult{Copied: max(s.same-j.Same, 0), Bytes: max(s.sameBytes-j.SameBytes, 0), Differ: append([]string{}, s.differ...), DifferN: s.differN,
		Missing: append([]string{}, s.missing...), MissN: s.missN, Links: s.linksOut}, nil
}

// copyScan walks what's copied next to where it goes.
type copyScan struct {
	ctx   context.Context
	fat   bool // no links; dates to 2 seconds
	acls  bool // look for ACLs
	fat4G bool // no file of 4 GiB or more
	block int64
	// replace is the review's choice: pairs are the files it replaces.
	replace string
	since   time.Time // the comparison after a copy: when it started

	// late: count what changed after it; user: count what can't be read;
	// other: neither files, folders nor links
	late                 time.Time
	user                 bool
	noWrite              bool // user may not add files to the destination
	lateN, unread, other int64

	files, bytes, newFiles, newDirs, newBytes, need, same, sameBytes int64
	differ, missing                                                  []string
	differN, missN, linksOut, skipped, badNames, tooBig              int64
	badName, merged                                                  string
	hasACL                                                           bool
	links                                                            map[[2]uint64]bool // hard links seen

	pairs                          []copyPair
	replaces                       []string // the first ones' names
	replBytes, canNewer, canDiffer int64
	relinks                        map[[2]uint64]bool // hard links seen among them
}

// walk compares src with dst; shown is its name in lists. It opens each
// folder without following links, and never leaves it.
func (s *copyScan) walk(src, dst, shown string) error {
	fi, err := os.Lstat(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // gone meanwhile
	} else if err != nil {
		return err
	}
	return s.item(src, dst, shown, fi, true)
}

func (s *copyScan) item(src, dst, shown string, fi fs.FileInfo, dstDir bool) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if !s.late.IsZero() && changed(fi).After(s.late) {
		s.lateN++
	}
	var di fs.FileInfo
	if dstDir { // the folder it goes into is there
		if x, err := os.Lstat(dst); err == nil {
			di = x
		}
	}
	if s.fat && fatName.MatchString(path.Base(src)) {
		if s.badNames++; s.badName == "" {
			s.badName = shownName(shown)
		}
	}
	if s.acls && !s.hasACL && fi.Mode()&fs.ModeSymlink == 0 {
		n, err := unix.Lgetxattr(src, "system.posix_acl_access", nil)
		s.hasACL = err == nil && n > 0
	}
	switch {
	case fi.IsDir():
		if di != nil && !di.IsDir() {
			s.taken(shown + "/")
			return nil
		}
		if di == nil {
			if s.newDirs++; !s.since.IsZero() {
				s.lost(shown+"/", fi)
				return nil
			}
		} else if s.merged == "" {
			s.merged = shown
		}
		ents, err := readDirNoLink(src)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		} else if s.user && errors.Is(err, fs.ErrPermission) {
			s.unread++
			return nil
		} else if err != nil {
			return fmt.Errorf("reading %s: %w", shown, err)
		}
		for _, e := range ents {
			if slices.Contains(sys.CopySkipped, e.Name()) {
				s.skipped++
				continue
			}
			ci, err := e.Info()
			if err != nil {
				continue // gone meanwhile
			}
			if err := s.item(path.Join(src, e.Name()), path.Join(dst, e.Name()), path.Join(shown, e.Name()), ci, di != nil); err != nil {
				return err
			}
		}
		return nil
	case fi.Mode()&fs.ModeSymlink != 0:
		if s.fat {
			s.linksOut++
			return nil
		}
	case !fi.Mode().IsRegular():
		s.other++
		return nil // sockets, devices: not files people miss
	}
	if s.user && fi.Mode().IsRegular() && unix.Access(src, unix.R_OK) != nil {
		s.unread++
	}
	s.files++
	size := int64(0)
	if fi.Mode().IsRegular() {
		size = fi.Size()
		if size >= 4<<30 {
			s.tooBig++
		}
		// a hard link's data is copied once, where links are kept
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 && !s.fat {
			k := [2]uint64{uint64(st.Dev), st.Ino}
			if s.links[k] {
				size = 0
			}
			s.links[k] = true
		}
	}
	s.bytes += size
	switch {
	case di == nil && !s.since.IsZero():
		s.lost(shown, fi)
	case di == nil:
		s.newFiles++
		s.newBytes += size
		s.need += (size + s.block - 1) / s.block * s.block
	case s.equal(src, dst, fi, di):
		s.same++
		s.sameBytes += size
	case !s.since.IsZero() && changed(fi).After(s.since):
		s.same++ // written to since it was copied
		s.sameBytes += size
	case s.since.IsZero() && s.replaceable(src, dst, shown, fi, di):
	default:
		s.taken(shown)
	}
	return nil
}

func (s *copyScan) taken(name string) {
	if s.differN++; len(s.differ) < copyShown {
		s.differ = append(s.differ, shownName(name))
	}
}

func (s *copyScan) lost(name string, fi fs.FileInfo) {
	if changed(fi).After(s.since) {
		return // made since the copy started
	}
	if s.missN++; len(s.missing) < copyShown {
		s.missing = append(s.missing, shownName(name))
	}
}

// shownName writes a name on one line: one with a line break is quoted.
func shownName(n string) string {
	if strings.ContainsFunc(n, unicode.IsControl) || !utf8.ValidString(n) {
		return strconv.Quote(n)
	}
	return n
}

// changed is when a file last changed at all (its ctime).
func changed(fi fs.FileInfo) time.Time {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return time.Unix(st.Ctim.Unix())
	}
	return fi.ModTime()
}

// equal is rsync's own quick check: the same kind, size and date.
func (s *copyScan) equal(src, dst string, a, b fs.FileInfo) bool {
	if a.Mode().Type() != b.Mode().Type() {
		return false
	}
	if a.Mode()&fs.ModeSymlink != 0 {
		x, e1 := os.Readlink(src)
		y, e2 := os.Readlink(dst)
		return e1 == nil && e2 == nil && x == y
	}
	d := a.ModTime().Unix() - b.ModTime().Unix()
	return a.Size() == b.Size() && d >= -s.window() && d <= s.window()
}

// readDirNoLink lists a folder, refusing a link put in its place.
func readDirNoLink(p string) ([]fs.DirEntry, error) {
	fd, err := unix.Open(p, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), p)
	defer f.Close()
	return f.ReadDir(-1)
}

// realFolder is a place's top and a folder in it, with links resolved. A
// link on the way inside the place is refused: it could lead anywhere.
func realFolder(p Place, rel string) (root, dir string, err error) {
	asked := rel
	if rel, err = clean(strings.Trim(rel, "/")); err != nil {
		return "", "", copyErr("%q isn't a folder in %s", asked, p.Name)
	}
	if root, err = filepath.EvalSymlinks(p.Root); err != nil {
		return "", "", copyErr("%s isn't there: is it mounted?", p.Name)
	}
	dir = path.Join(root, rel)
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", "", copyErr("there is no folder %s in %s", rel, p.Name)
	}
	if real != dir {
		return "", "", copyErr("%s goes through a link: open the folder it points to instead", rel)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return "", "", copyErr("%s isn't a folder", rel)
	}
	return root, dir, nil
}

// shareOver names the share whose folder is dir or holds it ("" = none).
func (m *Manager) shareOver(ctx context.Context, dir string) string {
	ps, err := m.Places(ctx)
	if err != nil {
		return ""
	}
	name, best := "", ""
	for _, p := range ps {
		root, err := filepath.EvalSymlinks(p.Root)
		if err == nil && (dir == root || strings.HasPrefix(dir, root+"/")) && len(root) > len(best) {
			name, best = p.Name, root
		}
	}
	return name
}

func sameFile(a, b string) bool {
	x, e1 := os.Stat(a)
	y, e2 := os.Stat(b)
	return e1 == nil && e2 == nil && os.SameFile(x, y)
}

func blockSize(st *unix.Statfs_t) int64 {
	if st.Frsize > 0 {
		return int64(st.Frsize)
	}
	return max(int64(st.Bsize), 1)
}

func fsID(st *unix.Statfs_t) string {
	return fmt.Sprintf("%x-%x-%x", uint32(st.Type), uint32(st.Fsid.Val[0]), uint32(st.Fsid.Val[1]))
}

// hasXattr reports whether files at dir can have the attribute.
func hasXattr(dir, name string) bool {
	_, err := unix.Getxattr(dir, name, nil)
	return err == nil || errors.Is(err, unix.ENODATA)
}

// Size writes bytes for people: 214 GiB, 1.5 MiB.
func Size(n int64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB"}
	f, i := float64(n), 0
	for f >= 1024 && i < len(units)-1 {
		f, i = f/1024, i+1
	}
	if i == 0 || f >= 100 {
		return fmt.Sprintf("%.0f %s", f, units[i])
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", f), ".0") + " " + units[i]
}

func plural(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_/.:@%+=,-]+$`)

func shellQuote(s string) string {
	if shellSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// FreeAt is the room on the filesystem at root (nil: unknown).
func FreeAt(root string) *int64 {
	var st unix.Statfs_t
	if unix.Statfs(root, &st) != nil {
		return nil
	}
	n := int64(st.Bavail) * st.Bsize
	return &n
}
