package files

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"packrat/internal/sys"
)

func planMoveOf(t *testing.T, m *Manager, q CopyRequest) *CopyPlan {
	t.Helper()
	q.Move = true
	pl, err := m.PlanCopy(context.Background(), root, q)
	must(t, err)
	return pl
}

func rsync(t *testing.T, j CopyJob) {
	t.Helper()
	if _, err := exec.LookPath("rsync"); err != nil {
		t.Skip("no rsync")
	}
	// as the test's user: owners can't be kept
	if out, err := exec.Command("rsync", sys.CopyArgs(sys.CopyShare, j.Srcs, j.Dst)...).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
}

func there(p string) bool { _, err := os.Lstat(p); return err == nil }

func yes() bool { return true }

// A move: the originals go to the bin once they're whole at the other end.
func TestMove(t *testing.T) {
	m, dir := copyBox(t)
	pl := planMoveOf(t, m, CopyRequest{Place: "pool/tank", Paths: []string{"old/Documents", "old/it's $HOME"}, ToPlace: "pool/archive", To: "imports"})
	if len(pl.Stays) != 0 || pl.Problem != "" || len(pl.Job.Origins) != 2 || len(pl.OriginBins) != 1 || pl.OriginBins[0] != dir+"/tank" || !strings.HasPrefix(pl.Pkr, "pkr files mv ") {
		t.Fatalf("%+v", pl)
	}
	begun := time.Now()
	// nothing copied yet: nothing goes
	mv, err := FinishMove(context.Background(), pl.Job, begun, begun, yes)
	if err != nil || mv.Moved != 0 || len(mv.Stays) != 2 || !there(dir+"/tank/old/Documents/a.txt") {
		t.Fatalf("before the copy: %+v %v", mv, err)
	}
	rsync(t, pl.Job)
	// read-only mode: nothing goes
	if mv, err := FinishMove(context.Background(), pl.Job, begun, begun, func() bool { return false }); err == nil || mv.Moved != 0 || !there(dir+"/tank/old/Documents") {
		t.Fatalf("read-only: %+v %v", mv, err)
	}
	mv, err = FinishMove(context.Background(), pl.Job, begun, begun, yes)
	if err != nil || mv.Moved != 2 || len(mv.Stays) != 0 {
		t.Fatalf("%+v %v", mv, err)
	}
	if there(dir+"/tank/old/Documents") || !there(dir+"/archive/imports/Documents/sub/hard.txt") {
		t.Error("not moved")
	}
	if got, _ := filepath.Glob(dir + "/tank/.recycle/admin-admin/*/old/Documents/a.txt"); len(got) != 1 {
		t.Errorf("not in the bin: %v", got)
	}
	// packratd restarted there: it says the same again
	if mv, err := FinishMove(context.Background(), pl.Job, begun, begun, yes); err != nil || mv.Moved != 2 || len(mv.Stays) != 0 {
		t.Errorf("again: %+v %v", mv, err)
	}
}

// An original that isn't exactly what was copied stays.
func TestMoveStays(t *testing.T) {
	for name, c := range map[string]struct {
		do   func(dir string) error
		want string
	}{
		"added to":       {func(d string) error { return os.WriteFile(d+"/tank/old/Documents/late.txt", nil, 0o644) }, "changed while"},
		"changed":        {func(d string) error { return os.WriteFile(d+"/tank/old/Documents/a.txt", []byte("zzzz"), 0o600) }, "changed while"},
		"lost there":     {func(d string) error { return os.Remove(d + "/archive/imports/Documents/a.txt") }, "there"},
		"different size": {func(d string) error { return os.WriteFile(d+"/archive/imports/Documents/a.txt", []byte("a"), 0o644) }, "taken by something different"},
	} {
		m, dir := copyBox(t)
		pl := planMoveOf(t, m, CopyRequest{Place: "pool/tank", Paths: []string{"old/Documents", "old/it's $HOME"}, ToPlace: "pool/archive", To: "imports"})
		begun := time.Now()
		rsync(t, pl.Job)
		time.Sleep(20 * time.Millisecond) // the kernel's clock for files is coarse
		must(t, c.do(dir))
		mv, err := FinishMove(context.Background(), pl.Job, begun, begun, yes)
		if err != nil || mv.Moved != 1 || len(mv.Stays) != 1 || !strings.Contains(mv.Stays[0], "Documents: ") || !strings.Contains(mv.Stays[0], c.want) {
			t.Errorf("%s: %+v %v", name, mv, err)
		}
		if !there(dir+"/tank/old/Documents/sub") || there(dir+"/tank/old/it's $HOME") {
			t.Errorf("%s: the wrong one went", name)
		}
	}
}

// What can't move is said before, and isn't copied either.
func TestPlanMoveStays(t *testing.T) {
	m, dir := copyBox(t)
	must(t, os.MkdirAll(dir+"/tank/old/Documents/.recycle/x", 0o755))
	must(t, os.WriteFile(dir+"/archive/imports/it's $HOME", []byte("other"), 0o644))
	q := CopyRequest{Place: "pool/tank", Paths: []string{"old/Documents", "old/it's $HOME"}, ToPlace: "pool/archive", To: "imports"}
	pl := planMoveOf(t, m, q)
	if len(pl.Stays) != 2 || len(pl.Job.Srcs) != 0 || pl.Problem == "" || pl.CanDiffer != 1 {
		t.Fatalf("%q %q %d", pl.Stays, pl.Problem, pl.CanDiffer)
	}
	// replacing lets the second one go
	q.Replace = ReplaceDiffer
	pl = planMoveOf(t, m, q)
	if len(pl.Stays) != 1 || len(pl.Job.Srcs) != 1 || pl.Problem != "" || pl.ReplacesCount != 1 {
		t.Errorf("%q %q %+v", pl.Stays, pl.Problem, pl.Job)
	}
	// a copy still leaves the bin out and says so
	q.Replace = ""
	if cp, err := m.PlanCopy(context.Background(), root, q); err != nil || len(cp.Stays) != 0 || len(cp.Job.Srcs) != 2 {
		t.Errorf("%+v %v", cp, err)
	}
}

func TestPlanMoveRefuses(t *testing.T) {
	m, dir := copyBox(t)
	plan := func(who Who, q CopyRequest) error {
		q.Move = true
		_, err := m.PlanCopy(context.Background(), who, q)
		return err
	}
	refused := func(what string, err error, want string) {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", what, err)
		}
	}
	refused("a share's folder", plan(root, CopyRequest{Place: "pool/tank", Paths: []string{"docs"}, ToPlace: "pool/archive"}), "the folder of the share docs")
	m.Mountinfo = func() []byte { return []byte("36 35 0:5 / " + dir + "/tank/old/Documents/sub rw - zfs x rw\n") }
	refused("a dataset inside", plan(root, CopyRequest{Place: "pool/tank", Paths: []string{"old/Documents"}, ToPlace: "pool/archive"}), "mounted at or in")
	m.Mountinfo = func() []byte { return nil }
	m.Mountinfo = func() []byte { return []byte("36 35 0:5 / " + dir + "/tank ro - zfs x rw\n") }
	refused("a read-only source", plan(root, CopyRequest{Place: "pool/tank", Paths: []string{"old/Documents"}, ToPlace: "pool/archive"}), "mounted read-only")
	m.Mountinfo = func() []byte { return nil }
	// a share user: only shares, only where they may write, replacing nothing
	m.GroupsOf = func(string) []string { return nil }
	m.Places = func(context.Context) ([]Place, error) {
		return []Place{
			{ID: "docs", Name: "docs", Kind: "share", Root: dir + "/tank/docs", Access: map[string]string{"sam": "r"}},
			{ID: "in", Name: "in", Kind: "share", Root: dir + "/archive/imports", Access: map[string]string{"sam": "rw"}},
			{ID: "old", Name: "old", Kind: "share", Root: dir + "/tank/old", Access: map[string]string{"sam": "rw"}},
		}, nil
	}
	sam := Who{Name: "sam"}
	refused("their read-only share", plan(sam, CopyRequest{Place: "docs", Paths: []string{"in"}, ToPlace: "in"}), "not change it")
	refused("into a read-only share", plan(sam, CopyRequest{Place: "in", Paths: []string{"x"}, ToPlace: "docs"}), "not change it")
	refused("a pool", plan(sam, CopyRequest{Place: "pool/tank", Paths: []string{"old"}, ToPlace: "in"}), "")
	refused("replacing", plan(sam, CopyRequest{Place: "old", Paths: []string{"Documents"}, ToPlace: "in", Replace: ReplaceDiffer}), "for admins")
}

// A user who may not add files to the destination is told before.
func TestScanNoWrite(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes anywhere")
	}
	src, dst := t.TempDir(), t.TempDir()
	must(t, os.WriteFile(src+"/a", nil, 0o644))
	q := ScanReq{Srcs: []string{src + "/a"}, Dst: dst, Move: true, User: true}
	if r, _, _ := run(t, Req{Op: "scan", Root: dst, Scan: &q}, ""); r.Scan == nil || r.Scan.NoWrite || r.Scan.Stays[0] != "" {
		t.Errorf("%+v", r.Scan)
	}
	must(t, os.Chmod(dst, 0o555))
	if r, _, _ := run(t, Req{Op: "scan", Root: dst, Scan: &q}, ""); r.Scan == nil || !r.Scan.NoWrite {
		t.Errorf("%+v", r.Scan)
	}
}
