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

var root = Who{Name: "admin", Admin: true}

// copyBox is a pool "tank", a share "docs" on it, and a pool "archive".
func copyBox(t *testing.T) (*Manager, string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	copyRoot, copyPath = func(string) bool { return true }, func(string) bool { return true }
	t.Cleanup(func() { copyRoot, copyPath = sys.CopyRoot, sys.CopyPath })
	for _, d := range []string{"tank/docs/in", "tank/old/Documents/sub", "archive/imports"} {
		must(t, os.MkdirAll(filepath.Join(dir, d), 0o755))
	}
	must(t, os.WriteFile(dir+"/tank/old/Documents/a.txt", []byte("aaaa"), 0o600))
	must(t, os.Link(dir+"/tank/old/Documents/a.txt", dir+"/tank/old/Documents/sub/hard.txt"))
	must(t, os.Symlink("/etc/hostname", dir+"/tank/old/Documents/link"))
	must(t, os.WriteFile(dir+"/tank/old/Documents/new\nline", []byte("b"), 0o644))
	must(t, os.WriteFile(dir+"/tank/old/it's $HOME", []byte("cc"), 0o644))
	m := &Manager{
		Places: func(context.Context) ([]Place, error) {
			return []Place{{Name: "docs", Kind: "share", Root: dir + "/tank/docs"}}, nil
		},
		MountList: func(context.Context) ([]Place, error) {
			return []Place{{ID: "pool/tank", Name: "tank", Kind: KindPool, Root: dir + "/tank"}, {ID: "pool/archive", Name: "archive", Kind: KindPool, Root: dir + "/archive"},
				{ID: "disk/usb", Name: "usb", Kind: KindDisk, Engine: "ntfs3", Root: dir + "/archive"}}, nil
		},
		Mountinfo: func() []byte { return nil },
	}
	return m, dir
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestPlanCopy(t *testing.T) {
	m, dir := copyBox(t)
	q := CopyRequest{Place: "pool/tank", Paths: []string{"old/Documents", "old/it's $HOME"}, ToPlace: "pool/archive", To: "imports"}
	pl, err := m.PlanCopy(context.Background(), root, q)
	must(t, err)
	// the hard link's data counts once
	if pl.Files != 5 || pl.Bytes != 7 || pl.NewFiles != 5 || pl.Problem != "" || pl.From != dir+"/tank/old" || pl.Into != dir+"/archive/imports" {
		t.Errorf("plan: %+v", pl)
	}
	if pl.Pkr != `pkr files cp pool/tank:old/Documents 'pool/tank:old/it'\''s $HOME' pool/archive:imports` {
		t.Error(pl.Pkr)
	}
	if !strings.HasPrefix(pl.Job.Mode, "keep") || !strings.Contains(pl.Command, "--ignore-existing") || strings.Contains(pl.Command, "delete") {
		t.Error(pl.Job.Mode, pl.Command)
	}
	// a taken name is listed, never copied; the plan's revision changes
	must(t, os.MkdirAll(dir+"/archive/imports/Documents/sub", 0o755))
	must(t, os.WriteFile(dir+"/archive/imports/Documents/a.txt", []byte("other one"), 0o644))
	p2, err := m.PlanCopy(context.Background(), root, q)
	must(t, err)
	if !slices.Equal(p2.Differ, []string{"Documents/a.txt"}) || p2.DifferCount != 1 || p2.NewFiles != 4 || p2.Revision == pl.Revision || len(p2.Notes) == 0 {
		t.Errorf("taken: %+v", p2)
	}
	// into a share, by its own name or through the pool: as an upload
	for _, to := range [][2]string{{"docs", ""}, {"pool/tank", "docs/in"}} {
		pl, err := m.PlanCopy(context.Background(), root, CopyRequest{Place: "pool/tank", Paths: []string{"old/Documents"}, ToPlace: to[0], To: to[1]})
		must(t, err)
		if pl.Job.Mode != sys.CopyShare {
			t.Errorf("%v: %s", to, pl.Job.Mode)
		}
	}
	// where owners can't be kept, the review says so, and links stay behind
	pl, err = m.PlanCopy(context.Background(), root, CopyRequest{Place: "pool/tank", Paths: []string{"old/Documents"}, ToPlace: "disk/usb", To: "imports"})
	must(t, err)
	if pl.Job.Mode != sys.CopyFAT || pl.Owners != "Not kept" || !strings.Contains(strings.Join(pl.Warnings, "\n"), "1 link will be left out") || !strings.Contains(strings.Join(pl.Warnings, "\n"), "1 name can't be stored") {
		t.Errorf("ntfs: %+v", pl)
	}
}

func TestPlanCopyRefuses(t *testing.T) {
	m, dir := copyBox(t)
	must(t, os.Symlink("/etc", dir+"/archive/esc"))
	must(t, os.Symlink("/etc", dir+"/tank/esc"))
	must(t, os.MkdirAll(dir+"/tank/other/Documents", 0o755))
	must(t, os.MkdirAll(dir+"/tank/old/.recycle", 0o755))
	req := func(to, folder string, paths ...string) CopyRequest {
		return CopyRequest{Place: "pool/tank", Paths: paths, ToPlace: to, To: folder}
	}
	for name, c := range map[string]struct {
		q    CopyRequest
		want string
	}{
		"into itself":           {req("pool/tank", "old/Documents/sub", "old/Documents"), "into itself"},
		"same folder":           {req("pool/tank", "old", "old/Documents"), "already"},
		"share is the same":     {req("docs", "", "docs/in"), "already"},
		"link at destination":   {req("pool/archive", "esc", "old"), "through a link"},
		"link at the source":    {req("pool/archive", "", "esc/hostname"), "through a link"},
		"dots":                  {req("pool/archive", "../tank", "old"), "isn't a folder"},
		"dots in the source":    {req("pool/archive", "", "../archive/imports"), "pick items inside"},
		"the whole pool":        {req("pool/archive", "", ""), "pick items inside"},
		"no such item":          {req("pool/archive", "", "nope"), "there is no nope"},
		"no such folder":        {req("pool/archive", "nope", "old"), "no folder nope"},
		"two of one name":       {req("pool/archive", "", "old/Documents", "other/Documents"), "called Documents"},
		"recycle bin":           {req("pool/archive", "", "old/.recycle"), "deleted files"},
		"nothing picked":        {req("pool/archive", ""), "1 to 200"},
		"a pool that isn't one": {req("pool/nope", "", "old"), "no such share"},
	} {
		if _, err := m.PlanCopy(context.Background(), root, c.q); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := m.PlanCopy(context.Background(), Who{Name: "sam"}, req("pool/archive", "", "old")); err == nil {
		t.Error("a share user planned a copy")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.PlanCopy(ctx, root, req("pool/archive", "", "old")); err == nil {
		t.Error("a review nobody waits for goes on")
	}
}

func TestCheckCopy(t *testing.T) {
	if _, err := exec.LookPath("rsync"); err != nil {
		t.Skip("no rsync")
	}
	m, dir := copyBox(t)
	pl, err := m.PlanCopy(context.Background(), root, CopyRequest{Place: "pool/tank", Paths: []string{"old/Documents"}, ToPlace: "pool/archive", To: "imports"})
	must(t, err)
	must(t, CheckCopy(pl.Job))
	full := pl.Job
	full.Need = 1 << 62
	if err := CheckCopy(full); err == nil || !strings.Contains(err.Error(), "fit") {
		t.Error(err)
	}
	other := pl.Job
	other.DstFS = "1-2-3"
	if err := CheckCopy(other); err == nil || !strings.Contains(err.Error(), "another filesystem") {
		t.Error(err)
	}
	must(t, os.Remove(dir+"/archive/imports"))
	must(t, os.Symlink("/etc", dir+"/archive/imports"))
	if err := CheckCopy(pl.Job); err == nil {
		t.Error("a folder swapped for a link passes")
	}
}

// The real rsync, with each mode's real arguments: nothing is replaced,
// and the comparison tells what was left out.
func TestCopyRuns(t *testing.T) {
	if _, err := exec.LookPath("rsync"); err != nil {
		t.Skip("no rsync")
	}
	for _, mode := range []string{sys.CopyNoXattr, sys.CopyShare, sys.CopyFAT} {
		m, dir := copyBox(t)
		must(t, os.MkdirAll(dir+"/archive/imports/Documents", 0o755))
		must(t, os.WriteFile(dir+"/archive/imports/Documents/a.txt", []byte("mine"), 0o644))
		must(t, os.Chtimes(dir+"/archive/imports/Documents/a.txt", time.Unix(1e9, 0), time.Unix(1e9, 0)))
		pl, err := m.PlanCopy(context.Background(), root, CopyRequest{Place: "pool/tank", Paths: []string{"old/Documents", "old/it's $HOME"}, ToPlace: "pool/archive", To: "imports"})
		must(t, err)
		j := pl.Job
		j.Mode = mode
		time.Sleep(20 * time.Millisecond)
		start := time.Now()
		if out, err := exec.Command("rsync", sys.CopyArgs(mode, j.Srcs, j.Dst)...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", mode, err, out)
		}
		if b, _ := os.ReadFile(dir + "/archive/imports/Documents/a.txt"); string(b) != "mine" {
			t.Errorf("%s: a file was replaced: %q", mode, b)
		}
		res, err := CompareCopy(context.Background(), j, start)
		must(t, err)
		links := map[string]int64{sys.CopyFAT: 1}[mode]
		if !slices.Equal(res.Differ, []string{"Documents/a.txt"}) || res.MissN != 0 || res.Links != links || res.Copied != 4-links || res.Bytes != map[bool]int64{true: 7, false: 3}[mode == sys.CopyFAT] {
			t.Errorf("%s: %+v", mode, res)
		}
		// one lost at the destination is reported, one changed since isn't
		must(t, os.Remove(dir+"/archive/imports/it's $HOME"))
		must(t, os.WriteFile(dir+"/tank/old/Documents/new\nline", []byte("changed"), 0o644))
		res, err = CompareCopy(context.Background(), j, start)
		must(t, err)
		if !slices.Equal(res.Missing, []string{"it's $HOME"}) || res.DifferN != 1 {
			t.Errorf("%s, later: %+v", mode, res)
		}
	}
}
