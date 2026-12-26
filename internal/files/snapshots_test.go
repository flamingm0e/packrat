package files

import (
	"context"
	"errors"
	"strings"
	"testing"

	"packrat/internal/sys"
)

// zfsHost answers zfs list for a pool whose share spans datasets, like a
// share on /NASPool with NASPool/apps/dockge inside it.
type zfsHost struct{ sys.Runner }

func (zfsHost) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	if name != "zfs" {
		return nil, errors.New("unexpected " + name)
	}
	if strings.Contains(strings.Join(args, " "), "-t filesystem") {
		return []byte("tank\t/tank\ntank/apps\t/tank/apps\ntank/apps/dockge\t/tank/apps/dockge\ntank/users\t/tank/users\ntank/legacy\tlegacy\n"), nil
	}
	switch args[len(args)-1] {
	case "tank":
		return nil, nil // the pool's own dataset has no snapshots
	case "tank/apps":
		return []byte("tank/apps@autosnap_1\t1700000000\n"), nil
	case "tank/apps/dockge":
		return []byte("tank/apps/dockge@packrat-hourly-1\t1700000000\ntank/apps/dockge@packrat-hourly-2\t1700003600\n"), nil
	case "tank/users":
		return []byte("tank/users@packrat-hourly-2\t1700003600\n"), nil
	}
	return nil, errors.New("no such dataset")
}

func ids(snaps []Snapshot) string {
	var out []string
	for _, s := range snaps {
		out = append(out, s.ID)
	}
	return strings.Join(out, " ")
}

// A folder's snapshots are those of the dataset the folder is on, not of
// the dataset the share's own folder is on.
func TestSnapshotsFollowTheFolder(t *testing.T) {
	m := &Manager{Host: zfsHost{}}
	ctx := context.Background()
	pool := Place{Name: "tank", Root: "/tank"}
	for _, c := range []struct{ rel, want string }{
		{"", ""},
		{"apps", "autosnap_1"},
		{"apps/dockge", "packrat-hourly-2 packrat-hourly-1"},
		{"apps/dockge/data/deep", "packrat-hourly-2 packrat-hourly-1"},
		{"apps/dockge/../../users", "packrat-hourly-2"},
		{"../../etc", ""}, // never above the share
	} {
		if got := ids(m.Snapshots(ctx, pool, c.rel)); got != c.want {
			t.Errorf("snapshots of %q = %q, want %q", c.rel, got, c.want)
		}
	}

	for _, c := range []struct{ rel, root, in string }{
		{"apps/dockge", "/tank/apps/dockge/.zfs/snapshot/packrat-hourly-1", ""},
		{"apps/dockge/data", "/tank/apps/dockge/.zfs/snapshot/packrat-hourly-1", "data"},
	} {
		root, in, err := m.SnapshotFolder(ctx, pool, "packrat-hourly-1", c.rel)
		if err != nil || root != c.root || in != c.in {
			t.Errorf("folder %q = %q, %q, %v; want %q, %q", c.rel, root, in, err, c.root, c.in)
		}
	}
	// a file is read where its folder's listing shows it
	root, in, err := m.SnapshotItem(ctx, pool, "packrat-hourly-1", "apps/dockge/data/db.json")
	if err != nil || root != "/tank/apps/dockge/.zfs/snapshot/packrat-hourly-1" || in != "data/db.json" {
		t.Errorf("item = %q, %q, %v", root, in, err)
	}
	// the dataset's own folder, picked in the folder above it, is the
	// (empty) folder that folder's snapshot holds
	root, in, err = m.SnapshotItem(ctx, pool, "autosnap_1", "apps/dockge")
	if err != nil || root != "/tank/apps/.zfs/snapshot/autosnap_1" || in != "dockge" {
		t.Errorf("mount point = %q, %q, %v", root, in, err)
	}

	// a snapshot of another dataset isn't one of this folder's
	_, _, err = m.SnapshotFolder(ctx, pool, "packrat-hourly-1", "apps")
	if !errors.Is(err, ErrNoSnap) || !strings.Contains(err.Error(), "tank/apps, the dataset this folder is on, has no snapshot packrat-hourly-1") {
		t.Errorf("err = %v", err)
	}
}

// A share inside a dataset still reads its own folder in the snapshot.
func TestSnapshotsOfAShareInsideADataset(t *testing.T) {
	m := &Manager{Host: zfsHost{}}
	ctx := context.Background()
	p := Place{Name: "robin", Root: "/tank/users/robin"}
	if got := ids(m.Snapshots(ctx, p, "Finance")); got != "packrat-hourly-2" {
		t.Fatalf("snapshots = %q", got)
	}
	root, in, err := m.SnapshotItem(ctx, p, "packrat-hourly-2", "Finance/budget.ods")
	if err != nil || root != "/tank/users/.zfs/snapshot/packrat-hourly-2/robin" || in != "Finance/budget.ods" {
		t.Errorf("item = %q, %q, %v", root, in, err)
	}
}
