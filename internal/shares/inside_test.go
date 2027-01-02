package shares

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/sys"
	"packrat/internal/treeacl"
)

func insideSetup(t *testing.T) (*Manager, *sys.Fake, string) {
	m, f := setup(t)
	root := t.TempDir()
	m.SavedDir = t.TempDir()
	m.Lookup = func(n string) (treeacl.Who, error) {
		switch n {
		case "robin":
			return treeacl.Who{Name: n, ID: 41001}, nil
		case "@family":
			return treeacl.Who{Name: n, Group: true, ID: 43000}, nil
		}
		return treeacl.Who{}, errors.New("there is no user " + n + " on this system")
	}
	if err := os.Mkdir(filepath.Join(root, "Documents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "own"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.ModTimes[root] = m.now()
	f.Commands["findmnt -n -o SOURCE,FSTYPE -T "+root] = "findmnt-zfs.txt"
	save(t, m, config.Share{Name: "family", Path: root, Access: map[string]string{"robin": "rw", "@family": "r"}, SMB: config.SMBShare{On: true}},
		config.Share{Name: "own", Path: root + "/own", Access: map[string]string{"robin": "r"}, SMB: config.SMBShare{On: true}})
	return m, f, root
}

func save(t *testing.T, m *Manager, s ...config.Share) {
	t.Helper()
	if err := m.Store.SaveShares(config.Shares{SMBManaged: true, Shares: s}); err != nil {
		t.Fatal(err)
	}
}

func TestInside(t *testing.T) {
	sys.SetSelfDir("/usr/bin")
	defer sys.SetSelfDir("")
	m, _, root := insideSetup(t)
	ctx := context.Background()
	pl, err := m.PlanInside(ctx, InsideRequest{Name: "family"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(pl.Problem, "POSIX ACLs") {
		t.Skip("no POSIX ACLs here")
	}
	if pl.Problem != "" || pl.Nothing() || pl.Found.ChangeFolders != 2 || pl.Folders != "g:family:r-x,u:robin:rwx" || pl.Files != "g:family:r,u:robin:rw" || pl.UndoAt != nil {
		t.Fatalf("plan = %+v %+v", pl, pl.Found)
	}
	if n := strings.Join(pl.Notes, "\n"); !strings.Contains(n, "shares with their own access: own.") {
		t.Errorf("notes = %s", n)
	}
	q := InsideRequest{Name: "family", Revision: pl.Revision, Of: 2}
	cmd, err := m.InsideCommand(ctx, q)
	if got := strings.Join(cmd, " "); err != nil || got != "/usr/bin/packratd -share-access family -rev "+pl.Revision+" -of 2" || got != pl.Commands[0] {
		t.Errorf("command = %s, %v", got, err)
	}
	if _, err := m.InsideCommand(ctx, InsideRequest{Name: "family"}); !errors.Is(err, ErrInput) {
		t.Errorf("no revision: %v", err)
	}
	// the access changed since the review
	save(t, m, config.Share{Name: "family", Path: root, Access: map[string]string{"robin": "r"}, SMB: config.SMBShare{On: true}})
	if _, err := m.InsideCommand(ctx, q); !errors.Is(err, ErrStale) {
		t.Errorf("other access: %v", err)
	}
	if err := m.RunInside(ctx, q, func(string) {}); !errors.Is(err, ErrStale) {
		t.Errorf("run with other access: %v", err)
	}
	if st, _ := os.Stat(root + "/Documents"); st.Mode().Perm() != 0o755 {
		t.Errorf("a stale run changed something: %v", st.Mode())
	}

	pl, _ = m.PlanInside(ctx, InsideRequest{Name: "family"})
	var said []string
	if err := m.RunInside(ctx, InsideRequest{Name: "family", Revision: pl.Revision, Of: 2}, func(l string) { said = append(said, l) }); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(said, "\n"); !strings.Contains(got, "Added the share's access to 3 folders and 0 files.") || !strings.Contains(got, "50%") {
		t.Errorf("said:\n%s", got)
	}
	if pl, _ = m.PlanInside(ctx, InsideRequest{Name: "family"}); !pl.Nothing() || pl.UndoAt == nil || !strings.Contains(pl.Summary[0], "Everything inside has") {
		t.Errorf("after = %+v", pl)
	}
	un, err := m.PlanInside(ctx, InsideRequest{Name: "family", Undo: true})
	if err != nil || un.Nothing() || !strings.HasSuffix(un.Commands[0], " -undo") {
		t.Fatalf("undo = %+v, %v", un, err)
	}
	if err := m.RunInside(ctx, InsideRequest{Name: "family", Revision: un.Revision, Undo: true}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.PlanInside(ctx, InsideRequest{Name: "family", Undo: true}); !errors.Is(err, ErrInput) {
		t.Errorf("nothing to undo: %v", err)
	}
}

func TestInsideProblems(t *testing.T) {
	m, f, root := insideSetup(t)
	ctx := context.Background()
	for want, s := range map[string]config.Share{
		"Nobody has access":      {},
		"Samba works as media":   {Access: map[string]string{"robin": "rw"}, SMB: config.SMBShare{On: true, Extra: []string{"force user = media"}}},
		"there is no user ghost": {Access: map[string]string{"ghost": "rw"}},
		"can't show as users":    {SMB: config.SMBShare{On: true, Raw: []string{"path = " + root, "valid users = %S"}}},
	} {
		s.Name, s.Path = "x", root
		save(t, m, s)
		pl, err := m.PlanInside(ctx, InsideRequest{Name: "x"})
		if err != nil || !strings.Contains(pl.Problem, want) || !pl.Nothing() {
			t.Errorf("%s: %+v, %v", want, pl, err)
		}
	}
	if _, err := m.PlanInside(ctx, InsideRequest{Name: "gone"}); !errors.Is(err, ErrInput) {
		t.Errorf("no such share: %v", err)
	}
	_ = f
}

func TestLookInside(t *testing.T) {
	m, _, _ := insideSetup(t)
	ctx := context.Background()
	q := Request{Action: "set", Name: "family", Access: map[string]string{"robin": "rw"}}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	rev := pl.Revision
	m.LookInside(ctx, pl, q)
	if got := strings.Join(pl.Inside, "\n"); !strings.Contains(got, "1 place inside doesn't give robin the share's access: Documents.") {
		t.Errorf("inside = %s", got)
	}
	if pl.Revision != rev {
		t.Error("looking changed the revision")
	}
	q = Request{Action: "set", Name: "family", Comment: ptr("x")}
	if pl, err = m.Plan(ctx, q); err != nil {
		t.Fatal(err)
	}
	if m.LookInside(ctx, pl, q); pl.Inside != nil {
		t.Errorf("the access stays: %v", pl.Inside)
	}
}
