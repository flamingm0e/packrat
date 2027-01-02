package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNoLinks(t *testing.T) {
	root, out := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a/b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out, filepath.Join(root, "a/away")); err != nil {
		t.Fatal(err)
	}
	for p, ok := range map[string]bool{"": true, "a/b": true, "a/new/folder": true, "a/away": false, "a/away/sub": false, "../a/away": false} {
		if err := NoLinks(root, p); (err == nil) != ok {
			t.Errorf("%q: %v", p, err)
		}
	}
}

// A file of a mergerfs pool and the same file on one of its disks are one
// file: moving it there would delete the only copy.
func TestSameThing(t *testing.T) {
	d := t.TempDir()
	disk, pool, other := filepath.Join(d, "disk.txt"), filepath.Join(d, "pool.txt"), filepath.Join(d, "other.txt")
	for _, f := range []string{disk, pool, other} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hard := filepath.Join(d, "hard.txt")
	if err := os.Link(disk, hard); err != nil {
		t.Fatal(err)
	}
	was := mergerPaths
	defer func() { mergerPaths = was }()
	mergerPaths = func(p string) []string {
		if strings.HasSuffix(p, "pool.txt") {
			return []string{disk}
		}
		return nil
	}
	for _, c := range []struct {
		src, dst string
		same     bool
	}{{pool, disk, true}, {disk, pool, true}, {disk, hard, true}, {other, disk, false}, {disk, other, false}, {disk, d + "/new", false}} {
		fi, err := os.Lstat(c.src)
		if err != nil {
			t.Fatal(err)
		}
		if got := sameThing(c.src, c.dst, fi); got != c.same {
			t.Errorf("%s and %s: %v", c.src, c.dst, got)
		}
	}
}
