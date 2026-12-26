package files

// Replacing what's already there in Copy to… (Q55, owner 2026-12-25): the
// review lists the different files a copy replaces, and only those are. A
// second rsync replaces them once everything new is copied, moving each old
// file to the recycle bin a delete of it in Files would use, where it's
// kept RecycleDays and can be put back.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"
	"time"
)

// What a copy replaces (CopyRequest.Replace; "" replaces nothing).
const (
	ReplaceNewer  = "newer"  // files older than the copy
	ReplaceDiffer = "differ" // files with another size or date
)

// CopyReplace is one replacing rsync: the files that go to one bin.
type CopyReplace struct {
	Top   string `json:"top"`   // the folder whose .recycle takes the old ones
	Base  string `json:"base"`  // the folder the names are below
	Count int64  `json:"count"` // how many files
	// Names are the originals, without the first slash, with /./ before
	// the part below Base: what rsync's --files-from reads. They're saved
	// beside the job, not in it.
	Names []string `json:"-"`
}

// Backup is where the old files go, given the bin made for them.
func (c CopyReplace) Backup(bin string) string {
	return path.Join(bin, strings.TrimPrefix(c.Base, c.Top))
}

// copyPair is a file to replace: the original, and the one there.
type copyPair struct{ src, dst string }

// window is how far apart, in seconds, dates still count as the same.
func (s *copyScan) window() int64 {
	if s.fat {
		return 2
	}
	return 0
}

// replaceable counts a different file with the name for both choices, and
// reports whether the one made replaces it. A file or link replaces a file
// or link: never a folder, nor something else.
func (s *copyScan) replaceable(src, dst, shown string, fi, di fs.FileInfo) bool {
	plain := func(x fs.FileInfo) bool { return x.Mode().IsRegular() || x.Mode()&fs.ModeSymlink != 0 }
	if !plain(fi) || !plain(di) || s.fat && fatName.MatchString(path.Base(src)) || s.fat4G && fi.Size() >= 4<<30 {
		return false
	}
	newer := fi.ModTime().Unix()-di.ModTime().Unix() > s.window()
	s.canDiffer++
	if newer {
		s.canNewer++
	}
	if s.replace != ReplaceDiffer && (s.replace != ReplaceNewer || !newer) {
		return false
	}
	size := int64(0)
	if fi.Mode().IsRegular() {
		size = fi.Size()
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 && !s.fat {
			k := [2]uint64{uint64(st.Dev), st.Ino}
			if s.relinks[k] {
				size = 0 // a hard link to one already counted
			}
			s.relinks[k] = true
		}
	}
	// the old one stays in the bin, so the new one needs room of its own
	s.replBytes += size
	s.need += (size + s.block - 1) / s.block * s.block
	s.pairs = append(s.pairs, copyPair{src, dst})
	if len(s.replaces) < copyShown {
		s.replaces = append(s.replaces, shownName(shown))
	}
	return true
}

// copyBins are the folders in a place whose recycle bins take what's
// replaced there: its top, and each share and dataset in it.
func (m *Manager) copyBins(ctx context.Context, to Place, root string) []string {
	to.Root = root
	var out []string
	for _, t := range m.BinTops(ctx, to) {
		out = append(out, path.Join(root, t))
	}
	return out
}

// copySteps groups files by the bin they go to: the innermost of tops.
func copySteps(pairs []copyPair, dst string, tops []string) []CopyReplace {
	var out []CopyReplace
	at := map[string]int{}
	for _, p := range pairs {
		top := ""
		for _, t := range tops {
			if strings.HasPrefix(p.dst, strings.TrimSuffix(t, "/")+"/") && len(t) > len(top) {
				top = t
			}
		}
		i, ok := at[top]
		if !ok {
			// the names are below the folder copied into, or below the bin's
			// when that's further in: what's in the bin is named from its top
			base := dst
			if len(top) > len(dst) {
				base = top
			}
			i = len(out)
			at[top] = i
			out = append(out, CopyReplace{Top: top, Base: base})
		}
		rel := strings.TrimPrefix(p.dst, out[i].Base+"/")
		out[i].Names = append(out[i].Names, strings.TrimPrefix(strings.TrimSuffix(p.src, rel), "/")+"./"+rel)
		out[i].Count++
	}
	return out
}

// binItem is where a name of the step is, below its bin's top.
func (c CopyReplace) binItem(name string) string {
	_, rel, _ := strings.Cut(name, "/./")
	return path.Join(strings.TrimPrefix(strings.TrimPrefix(c.Base, c.Top), "/"), rel)
}

// MakeCopyBin makes a step's folder in the recycle bin of its Top, as a
// delete by who (admin-NAME) at now, and returns it. It runs as root: the
// folders above it must be real ones, and root's (as the purge checks).
func MakeCopyBin(c CopyReplace, who string, now time.Time, names []string) (string, error) {
	r, err := os.OpenRoot(c.Top)
	if err != nil {
		return "", err
	}
	defer r.Close()
	bin, err := newBin(r, path.Join(RecycleDir, who, now.UTC().Format(stampLayout)))
	if err != nil {
		return "", fmt.Errorf("making a recycle bin in %s: %w", c.Top, err)
	}
	if !realBin(r, who) {
		return "", fmt.Errorf("%s isn't a recycle bin Packrat can use: nothing was replaced", path.Join(c.Top, RecycleDir, who))
	}
	items := make([]string, len(names))
	for i, n := range names {
		items[i] = c.binItem(n)
	}
	writeManifest(r, bin, items)
	return path.Join(c.Top, bin), nil
}

func realBin(r *os.Root, who string) bool {
	bins, ok := openDir(r, RecycleDir, -1)
	if !ok {
		return false
	}
	defer bins.Close()
	b, ok := openDir(bins, who, helperUID())
	if ok {
		b.Close()
	}
	return ok
}

// CloseCopyBin counts the files a step replaced: the old ones in bin. A
// bin that took none is removed again.
func CloseCopyBin(c CopyReplace, bin string, names []string) int64 {
	r, err := os.OpenRoot(c.Top)
	if err != nil {
		return 0
	}
	defer r.Close()
	rel := strings.TrimPrefix(strings.TrimPrefix(bin, c.Top), "/")
	n := int64(0)
	for _, name := range names {
		if _, err := r.Lstat(path.Join(rel, c.binItem(name))); err == nil {
			n++
		}
	}
	if n == 0 && onlyFolders(r, rel) {
		r.RemoveAll(rel) //nolint:errcheck // an empty delete in the list otherwise
	}
	return n
}

var errFile = errors.New("a file")

// onlyFolders reports whether nothing but folders and the manifest is in
// dir.
func onlyFolders(r *os.Root, dir string) bool {
	return fs.WalkDir(r.FS(), dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && p != path.Join(dir, Manifest) {
			return errFile
		}
		return nil
	}) == nil
}
