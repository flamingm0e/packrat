package sys

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Phase 13: restores stage on the target's pool and move into place, never
// over a name that's there.
func TestRestoreStage(t *testing.T) {
	for p, want := range map[string]bool{
		"/NASPool/.packrat-restore/job-12":  true,
		"/mnt/media/.packrat-restore/job-3": true,
		"/NASPool/.packrat-restore":         false,
		"/NASPool/.packrat-restore/../etc":  false,
		"/etc/.packrat-restore/job-1":       false,
		"/NASPool/.packrat-restore/job-x":   false,
	} {
		if IsRestoreStage(p) != want {
			t.Errorf("%s: %v", p, !want)
		}
	}
	if RestoreStage("/NASPool", 12) != "/NASPool/.packrat-restore/job-12" {
		t.Error("stage path")
	}
	taken := map[string]bool{"a.txt": true, "a (restored).txt": true, "docs": true}
	for in, want := range map[string]string{"a.txt": "a (restored 2).txt", "docs": "docs (restored)", "new.pdf": "new.pdf", ".bashrc": ".bashrc"} {
		if got := RestoredName(in, func(n string) bool { return taken[n] }); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
	h := Host{ReadOnly: func() bool { return false }}
	if _, err := h.MoveRestored("/NASPool/photos/x", "/NASPool/docs"); err == nil {
		t.Error("moved from outside a staging folder")
	}
	if _, err := h.MoveRestored("/NASPool/.packrat-restore/job-1/NASPool/x", "/etc"); err == nil {
		t.Error("moved into a system folder")
	}
	if err := h.RemoveStage("/NASPool/photos"); err == nil {
		t.Error("removed something that isn't a staging folder")
	}
	if err := (Host{}).PrepareStage("/NASPool/.packrat-restore/job-1"); err == nil {
		t.Error("made a staging folder in read-only mode")
	}
}

// #368: a file made in the folder after the name was looked for, and
// before the move, is never replaced: the restore takes the next name.
func TestMoveRestoredNeverReplaces(t *testing.T) {
	dir, stage := t.TempDir(), t.TempDir()
	from := filepath.Join(stage, "photo.jpg")
	if err := os.WriteFile(from, []byte("restored"), 0o600); err != nil {
		t.Fatal(err)
	}
	real := renameNew
	defer func() { renameNew = real }()
	raced := 0
	renameNew = func(a, b string) error {
		// The second writer, on the first two names the restore tries.
		if raced < 2 {
			raced++
			if err := os.WriteFile(b, []byte("theirs"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return real(a, b)
	}
	to, err := moveNew(from, dir)
	if err != nil || to != filepath.Join(dir, "photo (restored 2).jpg") {
		t.Fatalf("moved to %q: %v", to, err)
	}
	for name, want := range map[string]string{"photo.jpg": "theirs", "photo (restored).jpg": "theirs", "photo (restored 2).jpg": "restored"} {
		if b, _ := os.ReadFile(filepath.Join(dir, name)); string(b) != want {
			t.Errorf("%s holds %q, want %q", name, b, want)
		}
	}
	if _, err := os.Lstat(from); err == nil {
		t.Error("the restored file is still in the staging folder")
	}
}

// #382: the job's staging folder is made new; a file or a folder already
// at its path is refused and left as it was.
func TestMakeStageExclusive(t *testing.T) {
	root := t.TempDir()
	stage := filepath.Join(root, RestoreStageDir, "job-1")
	if err := makeStage(stage); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(stage); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("made %v %v", fi, err)
	}
	// a folder with someone's files in it
	if err := os.WriteFile(filepath.Join(stage, "theirs"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := makeStage(stage); !errors.Is(err, ErrStageTaken) {
		t.Fatalf("a populated folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stage, "theirs")); err != nil {
		t.Error("the folder's files went")
	}
	// a file where the folder would be
	file := filepath.Join(root, RestoreStageDir, "job-2")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := makeStage(file); !errors.Is(err, ErrStageTaken) {
		t.Fatalf("a file: %v", err)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "x" {
		t.Error("the file changed")
	}
	// .packrat-restore that is a link isn't followed
	other := t.TempDir()
	linked := filepath.Join(t.TempDir(), "pool")
	if err := os.MkdirAll(linked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(linked, RestoreStageDir)); err != nil {
		t.Fatal(err)
	}
	if err := makeStage(filepath.Join(linked, RestoreStageDir, "job-3")); err == nil {
		t.Error("made a staging folder through a link")
	}
}
