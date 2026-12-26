package sys

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// A pattern ending in "/." matches folders only, never a file or a link
// to a folder; filepath.Glob alone matches nothing for one (the sync
// jobs' versions went unseen, so every run was a full copy and none was
// ever removed).
func TestGlobFoldersOnly(t *testing.T) {
	d := t.TempDir()
	for _, f := range []string{"20261219-0100", "20261219-0200"} {
		if err := os.Mkdir(filepath.Join(d, f), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(d, "20261219-0300"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(d, "20261219-0100"), filepath.Join(d, "20261219-0400")); err != nil {
		t.Fatal(err)
	}
	stamp := "/[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]-[0-9][0-9][0-9][0-9]"
	got, err := Host{}.Glob(d + stamp + "/.")
	want := []string{d + "/20261219-0100/.", d + "/20261219-0200/."}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("folders: %q, %v; want %q", got, err, want)
	}
	all, _ := Host{}.Glob(d + stamp)
	if len(all) != 4 {
		t.Errorf("without /.: %q", all)
	}
}
