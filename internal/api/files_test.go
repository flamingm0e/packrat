package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/restic"
)

func TestListFolders(t *testing.T) {
	media := t.TempDir()
	os.MkdirAll(filepath.Join(media, "Movies", "Kids"), 0o755)
	os.MkdirAll(filepath.Join(media, "TV"), 0o755)
	s := testServer()
	inv := &inventory.Inventory{Pools: []inventory.Pool{
		{Name: "media", Engine: "snapraid", Imported: true, Mountpoint: media},
		{Name: "md/fast", Engine: "mdadm"}, // not mounted: never a root
	}, Disks: []disks.Disk{
		// single disks: one under /mnt, one where Packrat never mounts any
		{Name: "sdj", Usage: &disks.Usage{Engine: "filesystem"}, Partitions: []disks.Partition{{FSType: "xfs", Mountpoints: []string{"/mnt/disk/scratch"}}}},
		{Name: "sdk", Usage: &disks.Usage{Engine: "filesystem"}, Partitions: []disks.Partition{{FSType: "xfs", Mountpoints: []string{"/var/lib/data"}}}},
	}}
	s.Inventory = func(context.Context) (*inventory.Inventory, error) { return inv, nil }
	var fl FolderList
	rec := get(t, s, "/api/v1/files/folders?path="+url.QueryEscape(media))
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &fl) != nil || fl.Pool != "media" || len(fl.Folders) != 2 || fl.Folders[0].Name != "Movies" || fl.Folders[0].Items != 1 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	// files and hidden entries count: a folder with only those isn't empty
	os.WriteFile(filepath.Join(media, "TV", ".hidden"), nil, 0o644)
	os.WriteFile(filepath.Join(media, "TV", "a.mkv"), nil, 0o644)
	if rec := get(t, s, "/api/v1/files/folders?path="+url.QueryEscape(filepath.Join(media, "TV"))); json.Unmarshal(rec.Body.Bytes(), &fl) != nil || fl.Items != 2 || len(fl.Folders) != 0 {
		t.Errorf("TV: %s", rec.Body)
	}
	if rec := get(t, s, "/api/v1/files/folders?path="+url.QueryEscape(filepath.Join(media, "Movies"))); rec.Code != 200 {
		t.Errorf("Movies: %d %s", rec.Code, rec.Body)
	}
	if pl, ok := diskRoot(inv, "/mnt/disk/scratch/photos"); !ok || pl.Name != "scratch" || pl.Mountpoint != "/mnt/disk/scratch" {
		t.Errorf("a folder on a single disk: %+v %v", pl, ok)
	}
	for _, p := range []string{"/mnt/disk/scratch2", "/mnt/disk", "/var/lib/data"} {
		if pl, ok := diskRoot(inv, p); ok {
			t.Errorf("%s: in %+v", p, pl)
		}
	}
	for _, bad := range []string{"/etc", "/var/lib/data", "/", media + "/../..", filepath.Join(media, "nope")} {
		if rec := get(t, s, "/api/v1/files/folders?path="+url.QueryEscape(bad)); rec.Code == 200 {
			t.Errorf("%s listed: %s", bad, rec.Body)
		}
	}
}

// A restore goes to a pool or a single disk, never onto exFAT (it can't
// keep the files' owners) or a folder that is on neither.
func TestPoolFreeSingleDisk(t *testing.T) {
	pool := t.TempDir()
	s := testServer()
	s.Inventory = func(context.Context) (*inventory.Inventory, error) {
		return &inventory.Inventory{Pools: []inventory.Pool{{Name: "tank", Engine: "zfs", Imported: true, Mountpoint: pool}}, Disks: []disks.Disk{
			{Name: "sdj", Usage: &disks.Usage{Engine: "filesystem"}, Partitions: []disks.Partition{{FSType: "exfat", Mountpoints: []string{"/mnt/disk/travel"}}}},
		}}, nil
	}
	if mp, free, err := s.poolFree(context.Background(), pool); err != nil || mp != pool || free <= 0 {
		t.Errorf("a pool: %s %d %v", mp, free, err)
	}
	for dir, want := range map[string]string{"/mnt/disk/travel/x": "exFAT", "/var/lib/x": "isn't on a pool or a single disk"} {
		if _, _, err := s.poolFree(context.Background(), dir); !errors.Is(err, restic.ErrInput) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", dir, err)
		}
	}
}

// #119: picks from two folders are deleted each in its own folder.
func TestByFolder(t *testing.T) {
	g := byFolder([]string{"a/report.pdf", "b/report.pdf", "a/x.txt", "top.txt"})
	if len(g) != 3 || g[0].dir != "a" || len(g[0].names) != 2 || g[0].names[1] != "x.txt" || g[1].dir != "b" || g[1].names[0] != "report.pdf" || g[2].dir != "" || g[2].names[0] != "top.txt" {
		t.Errorf("%+v", g)
	}
}

// #122: a share and a remote both named archive.
func TestPickRemote(t *testing.T) {
	rs := []string{"archive", "b2"}
	for _, c := range []struct {
		place  string
		share  bool
		name   string
		remote bool
	}{
		{"archive", true, "", false},               // the share wins a plain name
		{"remote:archive", false, "archive", true}, // the remote, asked for by kind
		{"b2", false, "b2", true},                  // an older client, no share of that name
		{"remote:nope", false, "", false},
	} {
		if n, ok := pickRemote(c.place, c.share, rs); n != c.name || ok != c.remote {
			t.Errorf("%s: %q %v", c.place, n, ok)
		}
	}
}
