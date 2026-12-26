package files

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// binShare is a share with robin's files, as the helper sees it.
func binShare(t *testing.T) (string, *os.Root) {
	t.Helper()
	dir := t.TempDir()
	for _, f := range []string{"photos/2026/a.jpg", "photos/2026/b.jpg", "docs/x.txt", "projects/www/web-2/etc/hosts"} {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(f)), 0o755)
		os.WriteFile(filepath.Join(dir, f), []byte(f), 0o644)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return dir, r
}

func binReq(op string, ids ...string) Req {
	return Req{Op: op, Tops: []string{"."}, User: "robin", IDs: ids}
}

func TestBinListRestoreRemove(t *testing.T) {
	dir, r := binShare(t)
	if _, err := trash(r, Req{Recycle: ".recycle/robin/20261219-010203", Paths: []string{"photos/2026/a.jpg"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := trash(r, Req{Recycle: ".recycle/robin/20261219-020000", Paths: []string{"docs/x.txt", "photos/2026/b.jpg"}}); err != nil {
		t.Fatal(err)
	}
	res, err := binList(r, binReq("binls"))
	if err != nil || len(res.Bin) != 2 {
		t.Fatalf("binls: %+v %v", res, err)
	}
	newest, older := res.Bin[0], res.Bin[1]
	if newest.ID != ".recycle/robin/20261219-020000" || !slices.Equal(newest.Items, []string{"docs/x.txt", "photos/2026/b.jpg"}) {
		t.Errorf("newest: %+v", newest)
	}
	if older.ID != ".recycle/robin/20261219-010203" || !slices.Equal(older.Items, []string{"photos/2026/a.jpg"}) || older.User != "robin" {
		t.Errorf("older: %+v", older)
	}
	if got := older.Expires.Sub(older.Deleted).Hours(); got != RecycleDays*24 {
		t.Errorf("expires after %vh", got)
	}

	// something has a.jpg's place now: it stays in the bin, b.jpg and
	// x.txt come back into folders that exist again
	os.WriteFile(filepath.Join(dir, "photos/2026/b.jpg"), []byte("new"), 0o644)
	out, err := binRestore(r, binReq("binrestore", newest.ID))
	if err != nil {
		t.Fatal(err)
	}
	if out.Done != 1 || !slices.Equal(out.Left, []string{"photos/2026/b.jpg"}) {
		t.Errorf("restore: %+v", out)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "photos/2026/b.jpg")); string(b) != "new" {
		t.Errorf("b.jpg replaced: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "docs/x.txt")); string(b) != "docs/x.txt" {
		t.Errorf("x.txt not back: %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, ".recycle/robin/20261219-020000/photos/2026/b.jpg")); err != nil {
		t.Errorf("b.jpg left the bin: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".recycle/robin/20261219-020000/docs")); !os.IsNotExist(err) {
		t.Errorf("an emptied folder stayed in the bin: %v", err)
	}
	if res, _ := binList(r, binReq("binls")); len(res.Bin) != 2 || !slices.Equal(res.Bin[0].Items, []string{"photos/2026/b.jpg"}) {
		t.Errorf("after a part restored: %+v", res.Bin)
	}

	// a whole delete back: its folder goes
	if out, err := binRestore(r, binReq("binrestore", older.ID)); err != nil || out.Done != 1 || len(out.Left) != 0 {
		t.Fatalf("restore a.jpg: %+v %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".recycle/robin/20261219-010203")); !os.IsNotExist(err) {
		t.Errorf("an empty delete stayed: %v", err)
	}

	if out, err := binRemove(r, binReq("binrm", newest.ID)); err != nil || out.Done != 1 {
		t.Fatalf("binrm: %+v %v", out, err)
	}
	if res, _ := binList(r, binReq("binls")); len(res.Bin) != 0 {
		t.Errorf("bin not empty: %+v", res.Bin)
	}
}

func TestBinOnlyOwnFolder(t *testing.T) {
	dir, r := binShare(t)
	trash(r, Req{Recycle: ".recycle/robin/20261219-010203", Paths: []string{"docs/x.txt"}}) //nolint:errcheck
	q := binReq("binls")
	q.User = "sam"
	if res, _ := binList(r, q); len(res.Bin) != 0 {
		t.Errorf("sam sees robin's deletes: %+v", res.Bin)
	}
	q = binReq("binrm", ".recycle/robin/20261219-010203")
	q.User = "sam"
	if _, err := binRemove(r, q); err == nil || codeOf(err) != "denied" {
		t.Errorf("sam removed robin's delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".recycle/robin/20261219-010203/docs/x.txt")); err != nil {
		t.Error(err)
	}
}

func TestBinNeverThroughLinks(t *testing.T) {
	dir, r := binShare(t)
	// robin's folder in the bin swapped for a link to docs: never emptied
	os.MkdirAll(filepath.Join(dir, ".recycle"), 0o770)
	os.MkdirAll(filepath.Join(dir, "docs/20261219-010203"), 0o755)
	os.Symlink("../docs", filepath.Join(dir, ".recycle/robin"))
	if res, _ := binList(r, binReq("binls")); len(res.Bin) != 0 {
		t.Errorf("listed through a link: %+v", res.Bin)
	}
	if _, err := binRemove(r, binReq("binrm", ".recycle/robin/20261219-010203")); err == nil {
		t.Error("removed through a link")
	}
	if _, err := os.Stat(filepath.Join(dir, "docs/20261219-010203")); err != nil {
		t.Error(err)
	}
	// and a bin's top must be one of the share's tops, through real folders
	if _, err := binRemove(r, Req{Tops: []string{"."}, User: "robin", IDs: []string{"docs/.recycle/robin/20261219-010203"}}); err == nil || !strings.Contains(err.Error(), "has no recycle bin") {
		t.Errorf("a top that isn't one: %v", err)
	}
}

func TestBinOnInnerDataset(t *testing.T) {
	dir, r := binShare(t)
	stamp := "projects/www/.recycle/robin/20261219-010203"
	os.MkdirAll(filepath.Join(dir, stamp, "web-2"), 0o770)
	os.Rename(filepath.Join(dir, "projects/www/web-2/etc"), filepath.Join(dir, stamp, "web-2/etc"))
	q := Req{Tops: []string{".", "projects/www"}, User: "robin"}
	res, _ := binList(r, q)
	if len(res.Bin) != 1 || res.Bin[0].ID != stamp || res.Bin[0].Dataset != "projects/www" || !slices.Equal(res.Bin[0].Items, []string{"projects/www/web-2/etc/hosts"}) {
		t.Fatalf("inner bin: %+v", res.Bin)
	}
	q.IDs = []string{stamp}
	if out, err := binRestore(r, q); err != nil || out.Done != 1 {
		t.Fatalf("restore: %+v %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "projects/www/web-2/etc/hosts")); err != nil {
		t.Error(err)
	}
}

func TestSplitID(t *testing.T) {
	for id, want := range map[string][3]string{
		".recycle/robin/20261219-010203":                     {".", "robin", "20261219-010203"},
		"projects/www/.recycle/admin-alex/20261219-010203-2": {"projects/www", "admin-alex", "20261219-010203-2"},
	} {
		top, who, stamp, err := splitID(id)
		if err != nil || [3]string{top, who, stamp} != want {
			t.Errorf("%s: %s %s %s %v", id, top, who, stamp, err)
		}
	}
	for _, bad := range []string{"docs/x.txt", ".recycle/robin", ".recycle/robin/notatime", ".recycle/robin/20261219-010203/docs", "../.recycle/robin/20261219-010203", "/x/.recycle/robin/20261219-010203"} {
		if _, _, _, err := splitID(bad); err == nil {
			t.Errorf("%s: taken", bad)
		}
	}
}

func TestBinTops(t *testing.T) {
	mi := "36 25 0:33 / /NASPool/backups rw - zfs NASPool/backups rw\n37 36 0:34 / /NASPool/backups/projects/www rw - zfs NASPool/backups/projects/www rw\n38 36 0:35 / /NASPool/backups/My\\040Mac rw - zfs x rw\n"
	m := &Manager{Mountinfo: func() []byte { return []byte(mi) }}
	got := m.BinTops(context.Background(), Place{Root: "/NASPool/backups"})
	if !slices.Equal(got, []string{".", "projects/www", "My Mac"}) {
		t.Errorf("tops: %q", got)
	}
	if BinUser(Who{Name: "robin"}, "sam") != "robin" || BinUser(Who{Name: "alex", Admin: true}, "sam") != "sam" {
		t.Error("BinUser")
	}
}

func TestBinNamesAFolder(t *testing.T) {
	dir, r := binShare(t)
	if _, err := trash(r, Req{Recycle: ".recycle/robin/20261219-010203", Paths: []string{"photos/2026"}}); err != nil {
		t.Fatal(err)
	}
	res, _ := binList(r, binReq("binls"))
	if len(res.Bin) != 1 || !slices.Equal(res.Bin[0].Items, []string{"photos/2026"}) {
		t.Fatalf("a folder: %+v", res.Bin)
	}
	if out, err := binRestore(r, binReq("binrestore", res.Bin[0].ID)); err != nil || out.Done != 1 {
		t.Fatalf("restore: %+v %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "photos/2026/a.jpg")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".recycle/robin/20261219-010203")); !os.IsNotExist(err) {
		t.Errorf("the delete stayed, with its manifest: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "photos", Manifest)); !os.IsNotExist(err) {
		t.Errorf("the manifest was restored: %v", err)
	}
}
