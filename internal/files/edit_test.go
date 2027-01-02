package files

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEditKeepsOld(t *testing.T) {
	root := t.TempDir()
	f := filepath.Join(root, "conf", "app.yaml")
	os.MkdirAll(filepath.Dir(f), 0o755)
	os.WriteFile(f, []byte("old"), 0o640)
	os.Chmod(f, 0o640)
	tag := func() string {
		r, _, _ := run(t, Req{Op: "stat", Root: root, Path: "conf/app.yaml"}, "")
		return ETag(*r.Entry)
	}
	save := func(match, body string) (Resp, int) {
		r, _, code := run(t, Req{Op: "put", Root: root, Path: "conf/app.yaml", Replace: true, IfMatch: match, Recycle: ".recycle/alex/20270102-030405"}, body)
		return r, code
	}
	opened := tag()
	r, code := save(opened, "new")
	if code != 0 || r.Recycle == "" || r.ETag != tag() {
		t.Fatalf("save: %d %+v", code, r)
	}
	if b, _ := os.ReadFile(f); string(b) != "new" {
		t.Errorf("content %q", b)
	}
	if fi, _ := os.Stat(f); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", fi.Mode())
	}
	if b, _ := os.ReadFile(filepath.Join(root, r.Recycle, "conf", "app.yaml")); string(b) != "old" {
		t.Errorf("the bin has %q", b)
	}
	// again with the first tag: someone else saved meanwhile
	if r, _ := save(opened, "mine"); r.Code != "changed" {
		t.Errorf("a stale save: %+v", r)
	}
	if b, _ := os.ReadFile(f); string(b) != "new" {
		t.Errorf("a stale save wrote %q", b)
	}
	// the tag a save answers is good for the next one
	if r, code := save(r.ETag, ""); code != 0 {
		t.Errorf("second save: %+v", r)
	}
	// a file the user may not write, in a folder they may
	if os.Getuid() != 0 {
		os.Chmod(f, 0o440)
		if r, _ := save(tag(), "x"); r.Code != "denied" {
			t.Errorf("read-only file: %+v", r)
		}
	}
	// gone, and a link
	os.Remove(f)
	if r, _ := save(opened, "x"); r.Code != "changed" {
		t.Errorf("deleted: %+v", r)
	}
	os.WriteFile(filepath.Join(root, "other"), []byte("o"), 0o644)
	os.Symlink("../other", f)
	if r, _ := save(tag(), "x"); r.Code != "invalid" {
		t.Errorf("link: %+v", r)
	}
	// nothing but the two good saves is in the bin, and no leftovers
	if es, _ := os.ReadDir(filepath.Join(root, ".recycle", "alex")); len(es) != 2 {
		t.Errorf("bins: %v", es)
	}
	if es, _ := os.ReadDir(filepath.Dir(f)); len(es) != 1 {
		t.Errorf("leftovers: %v", es)
	}
}

// Where a new file can't have the old one's owner, the content is replaced.
func TestRefill(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a"), []byte("a much longer old text"), 0o644)
	os.WriteFile(filepath.Join(dir, "tmp"), []byte("short"), 0o644)
	r, _ := os.OpenRoot(dir)
	defer r.Close()
	w, _ := r.OpenFile("a", os.O_WRONLY, 0)
	if err := refill(r, "tmp", w); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a")); string(b) != "short" {
		t.Errorf("%q", b)
	}
}

func TestViewType(t *testing.T) {
	for name, want := range map[string]string{"a.JPG": "image/jpeg", "x.svg": "image/svg+xml", "p.pdf": "application/pdf",
		"index.html": "", "a.xhtml": "", "a.xml": "", "a.js": "", "README": "", "a.pdf.html": ""} {
		if got := ViewType(name); got != want {
			t.Errorf("%s: %q", name, got)
		}
	}
	if IsText([]byte("a\x00b")) || IsText([]byte{0xff, 0xfe}) || !IsText([]byte("\ufeffhé\r\n")) || !IsText(nil) {
		t.Error("IsText")
	}
}
