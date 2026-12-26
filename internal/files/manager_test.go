package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// purgeManager purges the share at root at now, with robin as this test's
// own UID and sam as someone else's.
func purgeManager(root string, now time.Time) *Manager {
	return &Manager{
		Places: func(context.Context) ([]Place, error) { return []Place{{Name: "family", Root: root}}, nil },
		Now:    func() time.Time { return now },
		LookupUID: func(name string) (int, error) {
			switch name {
			case "robin":
				return os.Getuid(), nil
			case "sam":
				return os.Getuid() + 4242, nil
			}
			return 0, errors.New("no such user")
		},
	}
}

func mkdirs(t *testing.T, root string, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func exists(root, p string) bool {
	_, err := os.Lstat(filepath.Join(root, p))
	return err == nil
}

// Old deletes go, recent ones stay.
func TestPurge(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	mkdirs(t, root,
		".recycle/robin/20261101-090000/Finance",
		".recycle/robin/20261101-090000-2",
		".recycle/robin/20261207-090000",
		".recycle/robin/not-a-stamp",
	)
	os.WriteFile(filepath.Join(root, ".recycle/robin/20261101-090000/Finance/old.ods"), []byte("x"), 0o644)
	n, err := purgeManager(root, now).Purge(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("purged %d (%v), want 2", n, err)
	}
	for p, want := range map[string]bool{
		".recycle/robin/20261101-090000":   false,
		".recycle/robin/20261101-090000-2": false,
		".recycle/robin/20261207-090000":   true,
		".recycle/robin/not-a-stamp":       true,
	} {
		if exists(root, p) != want {
			t.Errorf("%s: exists %v, want %v", p, !want, want)
		}
	}
}

// #291: in read-only mode nothing is purged; back in managing mode, it is.
func TestPurgeReadOnly(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	mkdirs(t, root, ".recycle/robin/20261101-090000/Finance")
	m := purgeManager(root, now)
	ro := true
	m.Managing = func() bool { return !ro }
	if n, err := m.Purge(context.Background()); n != 0 || err != nil || !exists(root, ".recycle/robin/20261101-090000") {
		t.Fatalf("read-only purged %d (%v)", n, err)
	}
	ro = false
	if n, _ := m.Purge(context.Background()); n != 1 || exists(root, ".recycle/robin/20261101-090000") {
		t.Errorf("managing purged %d", n)
	}
}

// The purge runs as root, so it must not follow a symlink a share user
// planted to reach folders they can't delete themselves (#157).
func TestPurgeFollowsNoSymlinks(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	old := "20261101-090000"
	for _, c := range []struct {
		name   string
		target string // what the symlink reaches: must survive
		setup  func(root string)
	}{
		// .recycle itself points at Finance, which holds robin/<stamp>
		{".recycle is a symlink", "Finance/robin/" + old, func(root string) {
			os.Symlink("Finance", filepath.Join(root, ".recycle"))
		}},
		// a user's folder points at Finance, which holds <stamp>
		{"a user's folder is a symlink", "Finance/" + old, func(root string) {
			mkdirs(t, root, ".recycle")
			os.Symlink("../Finance", filepath.Join(root, ".recycle/robin"))
		}},
		// a delete in the bin points at Finance/<stamp>
		{"a delete is a symlink", "Finance/" + old, func(root string) {
			mkdirs(t, root, ".recycle/robin")
			os.Symlink("../../Finance/"+old, filepath.Join(root, ".recycle/robin/"+old))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			mkdirs(t, root, c.target)
			c.setup(root)
			n, err := purgeManager(root, now).Purge(context.Background())
			if err != nil || n != 0 {
				t.Errorf("purged %d (%v), want 0", n, err)
			}
			if !exists(root, c.target) {
				t.Errorf("%s was deleted through a symlink", c.target)
			}
		})
	}
}

// A user's folder must belong to that user, an admin's to root.
func TestPurgeChecksOwners(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	old := "20261101-090000"
	mkdirs(t, root,
		".recycle/sam/"+old,     // sam is another UID, but this test made it
		".recycle/admin-x/"+old, // an admin's, but not root's
		".recycle/gone/"+old,    // no such user any more
	)
	n, err := purgeManager(root, now).Purge(context.Background())
	if err != nil || n != 0 {
		t.Errorf("purged %d (%v), want 0", n, err)
	}
	for _, u := range []string{"sam", "admin-x", "gone"} {
		if !exists(root, ".recycle/"+u+"/"+old) {
			t.Errorf("%s's folder, not owned as expected, was purged", u)
		}
	}
}
