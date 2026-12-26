package files

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/sys"
)

// replaceBox: tank/src has files older, newer and the same as the ones in
// archive/imports/src, and names taken by something else.
func replaceBox(t *testing.T) (*Manager, string) {
	t.Helper()
	m, dir := copyBox(t)
	file := func(p, s string, at int64) {
		must(t, os.MkdirAll(filepath.Dir(dir+p), 0o755))
		must(t, os.WriteFile(dir+p, []byte(s), 0o644))
		must(t, os.Chtimes(dir+p, time.Unix(at, 0), time.Unix(at, 0)))
	}
	S, D := "/tank/src/", "/archive/imports/src/"
	file(S+"newer", "new text", 2e9)
	file(D+"newer", "old", 1e9)
	file(S+"older", "from the past", 1e9)
	file(D+"older", "today", 2e9)
	file(S+"same", "same", 1e9)
	file(D+"same", "same", 1e9)
	must(t, os.Chmod(dir+D+"same", 0o600))
	file(S+"fresh", "f", 1e9)
	file(D+"theirs", "only there", 1e9)
	file(S+"was-folder", "file", 2e9)
	must(t, os.MkdirAll(dir+D+"was-folder", 0o755)) // empty: rsync would remove it
	file(S+"was-file/x", "x", 2e9)
	file(D+"was-file", "a file", 1e9)
	file(S+"set/new\nline [1]*", "odd new", 2e9)
	file(D+"set/new\nline [1]*", "odd", 1e9)
	must(t, os.Symlink("new-target", dir+S+"link"))
	must(t, os.Symlink("old-target", dir+D+"link"))
	return m, dir
}

func TestPlanReplace(t *testing.T) {
	m, dir := replaceBox(t)
	plan := func(replace string) *CopyPlan {
		pl, err := m.PlanCopy(context.Background(), root, CopyRequest{Place: "pool/tank", Paths: []string{"src"}, ToPlace: "pool/archive", To: "imports", Replace: replace})
		must(t, err)
		return pl
	}
	skip, differ := plan(""), plan(ReplaceDiffer)
	if skip.ReplacesCount != 0 || skip.DifferCount != 6 || skip.CanDiffer != 4 || len(skip.Job.Steps) != 0 || strings.Contains(skip.Command, "--backup") {
		t.Errorf("skip: %+v", skip)
	}
	if differ.ReplacesCount != 4 || !slices.Equal(differ.Differ, []string{"src/was-file/", "src/was-folder"}) || differ.Job.Kept != 2 || differ.Revision == skip.Revision {
		t.Errorf("differ: %+v", differ)
	}
	if !slices.Equal(differ.Bins, []string{dir + "/archive"}) || !strings.HasSuffix(differ.Pkr, "--replace differ") || differ.Job.Need <= skip.Job.Need {
		t.Errorf("differ: %v %q %d", differ.Bins, differ.Pkr, differ.Job.Need)
	}
	if newer := plan(ReplaceNewer); newer.ReplacesCount != newer.CanNewer || slices.Contains(newer.Replaces, "src/older") || !slices.Contains(newer.Replaces, "src/newer") {
		t.Errorf("newer: %+v", newer)
	}
	// nothing new, and every different file replaced: still something to do
	one, err := m.PlanCopy(context.Background(), root, CopyRequest{Place: "pool/tank", Paths: []string{"src/newer"}, ToPlace: "pool/archive", To: "imports/src", Replace: ReplaceDiffer})
	if must(t, err); one.Problem != "" || one.ReplacesCount != 1 || one.DifferCount != 0 {
		t.Errorf("only replacing: %+v", one)
	}
	// a file that changes after the review changes the revision
	must(t, os.WriteFile(dir+"/archive/imports/src/same", []byte("changed"), 0o644))
	if plan(ReplaceDiffer).Revision == differ.Revision {
		t.Error("another list of files has the same revision")
	}
	if _, err := m.PlanCopy(context.Background(), root, CopyRequest{Place: "pool/tank", Paths: []string{"src"}, ToPlace: "pool/archive", Replace: "all"}); err == nil {
		t.Error("an unknown choice passes")
	}
}

// Files go to the bin a delete of them would: the share's, or the
// dataset's.
func TestCopySteps(t *testing.T) {
	pairs := []copyPair{{"/tank/old/a", "/pool/a"}, {"/tank/old/docs/in/b", "/pool/docs/in/b"}, {"/tank/old/c", "/pool/c"}}
	st := copySteps(pairs, "/pool", []string{"/pool", "/pool/docs"})
	if len(st) != 2 || !slices.Equal(st[0].Names, []string{"tank/old/./a", "tank/old/./c"}) || st[0].Count != 2 ||
		st[1].Top != "/pool/docs" || st[1].Base != "/pool/docs" || !slices.Equal(st[1].Names, []string{"tank/old/docs/./in/b"}) || st[1].binItem(st[1].Names[0]) != "in/b" {
		t.Errorf("%+v", st)
	}
	st = copySteps([]copyPair{{"/tank/old/a", "/pool/x/y/a"}}, "/pool/x/y", []string{"/pool"})
	if st[0].Base != "/pool/x/y" || st[0].binItem(st[0].Names[0]) != "x/y/a" || st[0].Backup("/pool/.recycle/u/t") != "/pool/.recycle/u/t/x/y" {
		t.Errorf("%+v", st)
	}
}

// The real rsync, in each mode: exactly the files reviewed are replaced,
// and the bin lists the old ones.
func TestReplaceRuns(t *testing.T) {
	if _, err := exec.LookPath("rsync"); err != nil {
		t.Skip("no rsync")
	}
	for _, mode := range []string{sys.CopyNoXattr, sys.CopyShare, sys.CopyFAT} {
		for _, choice := range []string{ReplaceNewer, ReplaceDiffer} {
			t.Run(mode+" "+choice, func(t *testing.T) {
				m, dir := replaceBox(t)
				pl, err := m.PlanCopy(context.Background(), root, CopyRequest{Place: "pool/tank", Paths: []string{"src"}, ToPlace: "pool/archive", To: "imports", Replace: choice})
				must(t, err)
				j := pl.Job
				names := slices.DeleteFunc(slices.Clone(j.Steps[0].Names), func(n string) bool { return mode == sys.CopyFAT && strings.HasSuffix(n, "/link") })
				start := time.Now()
				run := func(a []string, ok ...int) {
					cmd := exec.Command("rsync", a...)
					if out, _ := cmd.CombinedOutput(); !slices.Contains(ok, cmd.ProcessState.ExitCode()) {
						t.Fatalf("exit %d\n%s", cmd.ProcessState.ExitCode(), out)
					}
				}
				run(sys.CopyArgs(mode, j.Srcs, j.Dst), 0, 23) // 23: a file is in was-file's way
				st := j.Steps[0]
				bin, err := MakeCopyBin(st, j.BinUser, start, names)
				must(t, err)
				list := filepath.Join(t.TempDir(), "list")
				must(t, os.WriteFile(list, []byte(strings.Join(names, "\x00")+"\x00"), 0o600))
				run(sys.ReplaceArgs(mode, choice == ReplaceNewer, list, st.Backup(bin), st.Base), 0)
				if n := CloseCopyBin(st, bin, names); n != int64(len(names)) {
					t.Errorf("%d of %d replaced", n, len(names))
				}
				want := map[string]string{"newer": "new text", "older": "today", "same": "same", "fresh": "f", "theirs": "only there", "was-file": "a file", "set/new\nline [1]*": "odd new"}
				if choice == ReplaceDiffer {
					want["older"] = "from the past"
				}
				D := dir + "/archive/imports/src/"
				for n, w := range want {
					if b, _ := os.ReadFile(D + n); string(b) != w {
						t.Errorf("%q: %q", n, b)
					}
				}
				if fi, err := os.Stat(D + "was-folder"); err != nil || !fi.IsDir() {
					t.Error("a file replaced a folder")
				}
				if fi, _ := os.Stat(D + "same"); fi.Mode().Perm() != 0o600 {
					t.Error("a file that stays got other permissions")
				}
				// the old ones, as a delete by the admin, named and listed
				r, err := os.OpenRoot(dir + "/archive")
				must(t, err)
				defer r.Close()
				if b, _ := os.ReadFile(bin + "/imports/src/newer"); string(b) != "old" {
					t.Errorf("in the bin: %q", b)
				}
				got := binItemsOf(must2(r.OpenRoot(RecycleDir+"/"+j.BinUser)), filepath.Base(bin))
				if len(got) != len(names) || !slices.Contains(got, "imports/src/newer") {
					t.Errorf("the bin lists %q", got)
				}
			})
		}
	}
}

func must2(r *os.Root, err error) *os.Root {
	if err != nil {
		panic(err)
	}
	return r
}

// A bin nothing went into isn't left in the list, and a link in its way
// stops the copy.
func TestCopyBin(t *testing.T) {
	top := t.TempDir()
	st := CopyReplace{Top: top, Base: top}
	bin, err := MakeCopyBin(st, "admin-alex", time.Unix(1e9, 0), []string{"tank/./a"})
	must(t, err)
	must(t, os.MkdirAll(bin+"/d", 0o755))
	if n := CloseCopyBin(st, bin, []string{"tank/./a"}); n != 0 {
		t.Error(n)
	}
	if _, err := os.Stat(bin); !os.IsNotExist(err) {
		t.Error("an empty delete is left")
	}
	must(t, os.RemoveAll(top+"/.recycle"))
	must(t, os.Mkdir(top+"/elsewhere", 0o755))
	must(t, os.Symlink("elsewhere", top+"/.recycle"))
	if _, err := MakeCopyBin(st, "admin-alex", time.Unix(1e9, 0), nil); err == nil {
		t.Error("a bin behind a link is used")
	}
}
