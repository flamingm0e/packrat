package files

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A folder with a dataset mounted inside it is never deleted, nor emptied
// from the bin: the dataset is live.
func TestMountedInside(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	at := func(p string) { // something is mounted at p
		readMounts = func() ([]byte, error) { return []byte("36 35 0:5 / " + p + " rw - zfs tank/data rw\n"), nil }
	}
	old := readMounts
	defer func() { readMounts = old }()
	os.MkdirAll(filepath.Join(root, "projects", "a", "data"), 0o755)
	os.WriteFile(filepath.Join(root, "projects", "a", "data", "precious"), nil, 0o644)
	os.MkdirAll(filepath.Join(root, "projects2"), 0o755)
	at(root + "/projects/a/data")
	trash := func(p string) Resp {
		r, _, _ := run(t, Req{Op: "trash", Root: root, Paths: []string{p}, Recycle: ".recycle/robin/20270102-030405"}, "")
		return r
	}
	if r := trash("projects"); r.Code != "invalid" || r.Done != 0 {
		t.Errorf("deleted: %+v", r)
	}
	if es, _ := os.ReadDir(filepath.Join(root, ".recycle", "robin")); len(es) != 0 {
		t.Errorf("left in the bin: %v", es)
	}
	if r := trash("projects2"); r.Done != 1 { // only the name begins the same
		t.Errorf("projects2: %+v", r)
	}
	// one already in the bin, from an earlier version
	stamp := "20260101-000000"
	in := filepath.Join(root, ".recycle", "robin", stamp, "projects")
	os.MkdirAll(filepath.Dir(in), 0o755)
	os.Rename(filepath.Join(root, "projects"), in)
	at(in + "/a/data")
	if n, err := purgeManager(root, time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)).Purge(context.Background()); n != 0 || err != nil {
		t.Errorf("purged %d %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(in, "a", "data", "precious")); err != nil {
		t.Errorf("emptied: %v", err)
	}
	r, _, _ := run(t, Req{Op: "binrm", Root: root, Tops: []string{"."}, User: "robin", IDs: []string{".recycle/robin/" + stamp}}, "")
	if r.Code != "invalid" {
		t.Errorf("deleted for good: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(in, "a", "data", "precious")); err != nil {
		t.Errorf("deleted for good: %v", err)
	}
}
