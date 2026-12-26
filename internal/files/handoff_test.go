package files

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The test binary is the helper too, so tests can go through the same
// handoff as packratd: Stream starts "<exe> files-helper".
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "files-helper" {
		os.Exit(RunHelper(os.Stdin, os.Stdout))
	}
	os.Exit(m.Run())
}

// cutOff gives some of an upload, then fails as a body cut short does.
type cutOff struct{ sent bool }

func (c *cutOff) Read(p []byte) (int, error) {
	if !c.sent {
		c.sent = true
		return copy(p, "partial"), nil
	}
	return 0, io.ErrUnexpectedEOF
}

// An upload whose body fails partway commits nothing: a new file isn't
// created, and a file it was to replace keeps its contents (#166).
func TestUploadCutOffCommitsNothing(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{Exe: exe}
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "old.txt"), []byte("the whole old file"), 0o644)
	ctx := context.Background()
	admin := Who{Name: "admin", Admin: true}
	for _, c := range []struct {
		path    string
		replace bool
	}{{"new.txt", false}, {"old.txt", true}} {
		_, err := m.Run(ctx, admin, Req{Op: "put", Root: root, Path: c.path, Replace: c.replace}, &cutOff{})
		if err == nil || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("%s: err = %v", c.path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); !os.IsNotExist(err) {
		t.Errorf("a cut-off new upload left a file: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "old.txt")); string(b) != "the whole old file" {
		t.Errorf("a cut-off replacement changed the file: %q", b)
	}
	// a whole upload still lands, and a refusal still answers
	if r, err := m.Run(ctx, admin, Req{Op: "put", Root: root, Path: "new.txt"}, strings.NewReader("all of it")); err != nil || r.Done != 1 {
		t.Fatalf("whole upload = %+v %v", r, err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "new.txt")); string(b) != "all of it" {
		t.Errorf("new.txt = %q", b)
	}
	if _, err := m.Run(ctx, admin, Req{Op: "put", Root: root, Path: "new.txt"}, bytes.NewReader(make([]byte, 1<<20))); err == nil || !strings.Contains(err.Error(), "exist") {
		t.Errorf("existing without replace: %v", err)
	}
}
