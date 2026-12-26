package appdata

import (
	"slices"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/sys"
)

const mountinfo = `22 1 252:4 / / rw - xfs /dev/vda4 rw
30 22 0:40 / /tank rw - zfs tank rw
31 30 0:41 / /tank/apps rw - zfs tank/apps rw
32 31 0:42 / /tank/apps/immich/db rw - zfs tank/apps/immichdb rw
33 31 0:43 / /tank/apps/remote rw - nfs4 other:/x rw
34 22 0:44 / /mnt/fast rw - btrfs /dev/sdw1 rw
35 22 0:45 / /mnt/media rw - fuse.mergerfs media rw
36 22 8:1 / /var/lib/docker rw - ext4 /dev/sdj1 rw
37 22 0:46 /@data /mnt/sub rw - btrfs /dev/sdx1 rw
38 31 0:47 / /tank/apps/.zfs/snapshot/daily rw - zfs tank/apps@daily rw
`

func placer() *Placer {
	return &Placer{Mounts: ParseMounts(mountinfo), Name: SnapName(7, "20261226-0400"),
		Subvols: func(string) ([]string, error) {
			return []string{"apps", "apps/web/db", ".snapshots/apps/x", "other"}, nil
		}}
}

func TestPlace(t *testing.T) {
	const n = "packrat-restic-job7-20261226-0400"
	for _, c := range []struct {
		dir   string
		of    []string
		binds []string
		live  string
	}{
		{"/tank/apps/web", []string{"tank/apps"}, []string{"/tank/apps/.zfs/snapshot/" + n + "/web:/tank/apps/web"}, ""},
		// a dataset in the folder needs a snapshot of its own
		{"/tank/apps/immich", []string{"tank/apps", "tank/apps/immichdb"}, []string{"/tank/apps/.zfs/snapshot/" + n + "/immich:/tank/apps/immich", "/tank/apps/immich/db/.zfs/snapshot/" + n + ":/tank/apps/immich/db"}, ""},
		// what has none is put back over the empty folder in the snapshot
		{"/tank/apps", []string{"tank/apps", "tank/apps/immichdb"}, []string{"/tank/apps/.zfs/snapshot/" + n + ":/tank/apps", "/tank/apps/immich/db/.zfs/snapshot/" + n + ":/tank/apps/immich/db", "/tank/apps/remote:/tank/apps/remote"}, "/tank/apps/remote has no snapshots"},
		// a subvolume in a Btrfs folder isn't a mount, and isn't in the snapshot either
		{"/mnt/fast/apps/web", []string{"/mnt/fast/apps", "/mnt/fast/apps/web/db"}, []string{"/mnt/fast/.snapshots/packrat-backup/" + n + "-apps/web:/mnt/fast/apps/web", "/mnt/fast/.snapshots/packrat-backup/" + n + "-apps_web_db:/mnt/fast/apps/web/db"}, ""},
		{"/mnt/fast/plain", []string{"/mnt/fast"}, []string{"/mnt/fast/.snapshots/packrat-backup/" + n + "/plain:/mnt/fast/plain"}, ""},
		{"/mnt/media/films", nil, nil, "/mnt/media has no snapshots"},
		{"/var/lib/docker/volumes/x/_data", nil, nil, "/var/lib/docker has no snapshots"},
		{"/opt/stacks/web", nil, nil, "it’s on the system disk"},
		{"/mnt/sub/x", nil, nil, "because of how /mnt/sub is mounted"},
		{"/tank/apps/my app", nil, nil, "its name has characters a snapshot can’t be used with"},
	} {
		at := placer().At(c.dir)
		var of []string
		for _, s := range at.Snaps {
			of = append(of, s.Of)
		}
		if !slices.Equal(of, c.of) || !slices.Equal(at.Binds, c.binds) || at.Live != c.live {
			t.Errorf("%s:\n of %q\n binds %q\n live %q", c.dir, of, at.Binds, at.Live)
		}
		// the allowlist takes what is made here
		for _, b := range at.Binds {
			src, dir, _ := strings.Cut(b, ":")
			if !sys.BackupBind(src, dir) {
				t.Errorf("not allowed: %s", b)
			}
		}
	}
	// a pool's datasets are snapshotted together, at one moment
	at := placer().At("/tank/apps/immich")
	if c := TakeCommands(append(at.Snaps, placer().At("/mnt/fast/plain").Snaps...)); len(c) != 3 || strings.Join(c[0], " ") != "zfs snapshot tank/apps@"+n+" tank/apps/immichdb@"+n || c[1][0] != "mkdir" || c[2][0] != "btrfs" {
		t.Errorf("take = %q", c)
	}
}

// A subvolume that can't be put over the empty folder in its parent's
// snapshot: the whole folder is read as it is, or its files would be missing
// from the backup (#399).
func TestPlaceSubvolumeNoBind(t *testing.T) {
	for _, c := range []struct {
		dir, mounts string
		subs        []string
	}{
		{"/mnt/fast/apps", mountinfo, []string{"apps", "apps/db data"}},
		{"/mnt/fast/apps", mountinfo, []string{"apps", "apps/a", "apps/a/db data"}},
		// in a filesystem mounted inside the folder
		{"/mnt/zfs", mountinfo + "39 22 0:48 / /mnt/zfs rw - zfs z rw\n40 39 0:49 / /mnt/zfs/fast rw - btrfs /dev/sdy1 rw\n", []string{"db data"}},
	} {
		pl := placer()
		pl.Mounts = ParseMounts(c.mounts)
		pl.Subvols = func(string) ([]string, error) { return c.subs, nil }
		if at := pl.At(c.dir); len(at.Snaps) != 0 || len(at.Binds) != 0 || !strings.Contains(at.Live, "db data has characters") {
			t.Errorf("%s with %q: %+v", c.dir, c.subs, at)
		}
	}
}

// Each subvolume has a snapshot of its own, whatever its path (#402).
func TestPlaceSnapshotNames(t *testing.T) {
	pl := placer()
	subs := []string{"apps", "apps/db_data", "apps/db/data", "apps/db+udata", "apps/db+data", "apps/db", "apps/db-", "apps/db/_x", "apps/db_/x"}
	pl.Subvols = func(string) ([]string, error) { return subs, nil }
	at := pl.At("/mnt/fast/apps")
	if at.Live != "" || len(at.Snaps) != len(subs) || len(at.Binds) != len(subs) {
		t.Fatalf("%+v", at)
	}
	of := map[string]string{}
	for i, s := range at.Snaps {
		if was := of[s.Name]; was != "" {
			t.Errorf("%s and %s share %s", was, s.Of, s.Name)
		}
		of[s.Name] = s.Of
		if at.Binds[i] != s.Name+":"+s.Of {
			t.Errorf("%s is read from %s", s.Of, at.Binds[i])
		}
		take := TakeCommands([]Snap{s})
		for _, c := range append(take, DropCommand(s)) {
			if err := sys.AllowedWrite(c[0], c[1:]); err != nil {
				t.Errorf("%q: %v", c, err)
			}
		}
	}
	// the filesystem's own top, and a subvolume called "-"
	pl.Subvols = func(string) ([]string, error) { return []string{"-"}, nil }
	if at := pl.At("/mnt/fast"); len(at.Snaps) != 2 || at.Snaps[0].Name == at.Snaps[1].Name {
		t.Errorf("%+v", at.Snaps)
	}
}

func TestPicksAndNote(t *testing.T) {
	ps := config.PlanStack{Folders: []string{"/a"}, LeftOut: []string{"/b"}}
	for id, want := range map[string][2]bool{"/a": {true, true}, "/b": {false, true}, "/new": {true, false}} {
		if in, known := Picks(ps, Part{ID: id, In: true}); in != want[0] || known != want[1] {
			t.Errorf("%s = %v %v", id, in, known)
		}
	}
	if in, _ := Picks(ps, Part{ID: "/media"}); in {
		t.Error("a new folder several stacks use is taken")
	}
	live := []Part{{ID: "/a"}, {ID: "pgdata", Live: "it’s on the system disk"}}
	for _, c := range []struct {
		db, stop bool
		parts    []Part
		has      string
		warn     bool
	}{
		{false, false, live[:1], "It keeps running. The backup reads a snapshot.", false},
		{true, false, live[:1], "as after a power cut", false},
		{true, true, live[:1], "usually seconds to a minute", false},
		{true, false, live, "pgdata can’t be in a snapshot (it’s on the system disk), so it’s read while it changes: its database may not be usable", true},
		{false, false, live, "read while it changes.", false},
		{true, true, live, "also if the backup fails", true},
	} {
		if s, w := Note(Stack{Database: c.db}, c.parts, c.stop); !strings.Contains(s, c.has) || w != c.warn {
			t.Errorf("note = %q %v", s, w)
		}
	}
	if o := Outermost([]string{"/a/b", "/a", "/ab", "/a"}); !slices.Equal(o, []string{"/a", "/ab"}) {
		t.Errorf("outermost = %q", o)
	}
}
