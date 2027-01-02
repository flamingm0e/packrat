package treeacl

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const (
	robin, kids, sam = 41001, 41003, 41005
	family, staff    = 43000, 43001
)

func want() Want {
	return Want{Who: []Who{{Name: "@family", Group: true, ID: family, Write: true}, {Name: "kids", ID: kids, Groups: []uint32{kids, family}}, {Name: "robin", ID: robin, Groups: []uint32{robin}, Write: true}}}
}

// tree makes folders (ending in /) and files with their modes.
func tree(t *testing.T, modes map[string]os.FileMode) string {
	t.Helper()
	root := t.TempDir()
	var names []string
	for n := range modes {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		p := filepath.Join(root, n)
		var err error
		if strings.HasSuffix(n, "/") {
			err = os.MkdirAll(p, 0o755)
		} else {
			err = os.WriteFile(p, []byte(n), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, modes[n]); err != nil {
			t.Fatal(err)
		}
	}
	if err := unix.Setxattr(root, xDefault, modeACL(0o700).bytes(), 0); err == unix.EOPNOTSUPP {
		t.Skip("no POSIX ACLs here")
	}
	_ = unix.Removexattr(root, xDefault)
	return root
}

func nodeAt(t *testing.T, p string) *node {
	t.Helper()
	fd, err := unix.Open(p, unix.O_PATH|unix.O_NOFOLLOW, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		t.Fatal(err)
	}
	n, err := readNode(fd, &st, false)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// snap is the permissions of everything in root.
func snap(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type()&os.ModeSymlink == 0 {
			n := nodeAt(t, p)
			out[p] = string(n.access.bytes()) + "|" + string(encode(n.def))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCheckApplyUndo(t *testing.T) {
	ctx := context.Background()
	root := tree(t, map[string]os.FileMode{
		"Documents/": 0o755, "Documents/a.txt": 0o644, "Documents/sub/": 0o700, "Documents/sub/key": 0o600, "Documents/run.sh": 0o755,
		"nested/": 0o700, "nested/x": 0o600, ".recycle/": 0o700, ".recycle/robin": 0o600, "top.txt": 0o600})
	outside := tree(t, map[string]os.FileMode{"secret": 0o600, "dir/": 0o700, "dir/f": 0o600})
	for from, to := range map[string]string{"link": "secret", "dirlink": "dir"} {
		if err := os.Symlink(filepath.Join(outside, to), filepath.Join(root, from)); err != nil {
			t.Fatal(err)
		}
	}
	o := Opts{Except: []string{"nested"}}
	f, err := Check(ctx, root, want(), o)
	if err != nil {
		t.Fatal(err)
	}
	if f.Folders != 3 || f.Files != 4 || f.ChangeFolders != 3 || f.ChangeFiles != 4 || f.Skips.Links != 2 || f.Private != 3 ||
		!slices.Equal(f.Skips.Shares, []string{"nested"}) || !slices.Equal(f.Skips.Kept, []string{".recycle"}) {
		t.Errorf("found = %+v", f)
	}
	if f, _ := Check(ctx, root, want(), Opts{Except: o.Except, Inner: true}); len(f.Refused) != 3 || !slices.Equal(f.Refused[2].Top, []string{"Documents", "top.txt"}) || f.Refused[2].TopCount != 2 {
		t.Errorf("refused = %+v", f.Refused)
	}
	was, far := snap(t, root), snap(t, outside)

	dir := filepath.Join(t.TempDir(), "saved")
	now := time.Date(2027, 1, 2, 8, 0, 0, 0, time.UTC)
	r, err := Apply(ctx, dir, "family", root, want(), o, now, nil)
	if err != nil || r.Folders != 3 || r.Files != 4 || r.Failed != 0 {
		t.Fatalf("run = %+v, %v", r, err)
	}
	if f, _ := Check(ctx, root, want(), o); f.Changes() != 0 || len(f.Refused) != 0 {
		t.Errorf("after: %+v", f)
	}
	is := snap(t, root)
	for p := range was {
		if in := strings.Contains(p, "/nested") || strings.Contains(p, "/.recycle"); in != (is[p] == was[p]) {
			t.Errorf("%s: left alone %v", p, is[p] == was[p])
		}
	}
	for p, s := range snap(t, outside) {
		if far[p] != s {
			t.Errorf("%s changed through a link", p)
		}
	}
	// a program stays one, a text file doesn't become one
	w := want().Who[2]
	if g := nodeAt(t, root+"/Documents/run.sh").access.has(w, 0); g != 7 {
		t.Errorf("run.sh: robin has %o", g)
	}
	if g := nodeAt(t, root+"/Documents/a.txt").access.has(w, 0); g != 6 {
		t.Errorf("a.txt: robin has %o", g)
	}
	// kids are in family, which writes, but may only read
	if g := nodeAt(t, root+"/Documents/a.txt").access.has(want().Who[1], 0); g != 4 {
		t.Errorf("a.txt: kids has %o", g)
	}
	// others keep what they had and no more
	if g := nodeAt(t, root+"/Documents/sub/key").access.has(Who{ID: sam}, 0); g != 0 {
		t.Errorf("key: sam has %o", g)
	}
	// new files get it too
	if err := os.WriteFile(root+"/Documents/sub/new", nil, 0o660); err != nil {
		t.Fatal(err)
	}
	if g := nodeAt(t, root+"/Documents/sub/new").access.has(w, 0); g != 6 {
		t.Errorf("new: robin has %o", g)
	}

	// undo: not what was changed since, or is gone
	if err := os.Chmod(root+"/top.txt", 0o604); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(root + "/Documents/a.txt"); err != nil {
		t.Fatal(err)
	}
	l := List(dir, "family")
	if len(l) != 1 || l[0].Path != root || !l[0].At.Equal(now) || len(List(dir, "fam")) != 0 {
		t.Fatalf("saved = %+v", l)
	}
	u, err := Undo(ctx, l[0].File, nil)
	if err != nil || u.Gone != 1 || u.Since != 1 || u.Folders != 3 || u.Files != 2 {
		t.Errorf("undo = %+v, %v", u, err)
	}
	for p, s := range snap(t, root) {
		if b, ok := was[p]; ok && !strings.HasSuffix(p, "top.txt") && b != s {
			t.Errorf("%s isn't back", p)
		}
	}
	if len(List(dir, "family")) != 0 {
		t.Error("the saved permissions are still there")
	}
}

// What a mask held back stays held back when it has to open for others.
func TestMaskKeepsOthersOut(t *testing.T) {
	root := tree(t, map[string]os.FileMode{"f": 0o640})
	held := acl{{tagUserObj, 6, noID}, {tagUser, 6, sam}, {tagGroupObj, 6, noID}, {tagGroup, 7, staff}, {tagMask, 4, noID}, {tagOther, 0, noID}}
	if err := unix.Setxattr(root+"/f", xAccess, held.bytes(), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(context.Background(), t.TempDir(), "s", root, want(), Opts{}, time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	n := nodeAt(t, root+"/f")
	for name, c := range map[string]struct {
		w    Who
		have uint16
	}{"sam": {Who{ID: sam}, 4}, "staff": {Who{Group: true, ID: staff}, 4}, "family": {want().Who[0], 6}, "robin": {want().Who[2], 6}} {
		if g := n.access.has(c.w, 0); g != c.have {
			t.Errorf("%s has %o, want %o", name, g, c.have)
		}
	}
}

func TestEveryone(t *testing.T) {
	root := tree(t, map[string]os.FileMode{"d/": 0o750, "d/f": 0o640})
	w := Want{Everyone: "r"}
	if _, err := Apply(context.Background(), t.TempDir(), "s", root, w, Opts{}, time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	for p, m := range map[string]os.FileMode{"d": 0o755, "d/f": 0o644} {
		if st, _ := os.Stat(filepath.Join(root, p)); st.Mode().Perm() != m {
			t.Errorf("%s: %v", p, st.Mode())
		}
	}
	if f, _ := Check(context.Background(), root, w, Opts{}); f.Changes() != 0 {
		t.Errorf("after: %+v", f)
	}
}

// The owner's own read-only file isn't the share's business; a folder they
// can't write in is.
func TestOwner(t *testing.T) {
	w := Want{Who: []Who{{Name: "me", ID: 500, Write: true}}}
	if r := (&node{uid: 500, access: modeACL(0o444)}).refused(w); len(r) != 0 {
		t.Errorf("file: %v", r)
	}
	n := &node{dir: true, uid: 500, access: modeACL(0o555)}
	if r := n.refused(w); len(r) != 1 {
		t.Errorf("folder: %v", r)
	}
	if a, _, _ := n.fix(w); a.perm(tagUserObj) != 7 {
		t.Errorf("fixed: %v", a)
	}
}

// Reading in one group and writing in another is not read-write: the
// kernel wants one entry that allows both.
func TestGroupsApart(t *testing.T) {
	a := acl{{tagUserObj, 6, noID}, {tagGroupObj, 0, noID}, {tagGroup, 4, family}, {tagGroup, 2, staff}, {tagMask, 6, noID}, {tagOther, 0, noID}}
	w := Who{ID: sam, Groups: []uint32{family, staff}}
	if a.lets(w, 0, 6) || !a.lets(w, 0, 4) {
		t.Error("the groups were added together")
	}
}

func TestStopsAndKeeps(t *testing.T) {
	root := tree(t, map[string]os.FileMode{"a/": 0o700, "a/f": 0o600})
	dir := t.TempDir()
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if _, err := Apply(ctx, dir, "s", root, want(), Opts{}, time.Now(), nil); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	if len(List(dir, "s")) != 0 {
		t.Error("a run that changed nothing left a file")
	}
	for i := range Keep + 2 {
		if err := os.Mkdir(filepath.Join(root, string(rune('m'+i))), 0o700); err != nil {
			t.Fatal(err)
		}
		_ = unix.Removexattr(filepath.Join(root, string(rune('m'+i))), xDefault)
		_ = os.Chmod(filepath.Join(root, string(rune('m'+i))), 0o700)
		if _, err := Apply(context.Background(), dir, "s", root, want(), Opts{}, time.Date(2027, 1, 2, 8, i, 0, 0, time.UTC), nil); err != nil {
			t.Fatal(err)
		}
	}
	if l := List(dir, "s"); len(l) != Keep || l[0].At.Minute() != Keep+1 {
		t.Errorf("kept %+v", l)
	}
	if f, err := Quick(context.Background(), root, Want{Everyone: "rw"}, Opts{}, time.Minute); err != nil || f.Partial || f.Files != 1 {
		t.Errorf("quick = %+v, %v", f, err)
	}
	if f, err := Quick(context.Background(), root, Want{Everyone: "rw"}, Opts{}, -1); err != nil || !f.Partial {
		t.Errorf("no time = %+v, %v", f, err)
	}
}
