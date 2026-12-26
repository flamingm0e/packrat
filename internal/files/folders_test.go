package files

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFolders(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"Movies/4K", "Movies/Kids", "TV", ".zfs/snapshot", "music"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	os.WriteFile(filepath.Join(root, "Movies", "a.mkv"), nil, 0o644)
	os.WriteFile(filepath.Join(root, "readme.txt"), nil, 0o644)
	outside := t.TempDir()
	os.Symlink(outside, filepath.Join(root, "escape"))                   // points outside: never listed or followed
	os.Symlink(filepath.Join(root, "TV"), filepath.Join(root, "tv-abs")) // absolute target: os.Root refuses it
	os.Symlink("TV", filepath.Join(root, "tv-link"))                     // relative, inside: listed

	got, err := Folders(root, root, map[string]string{filepath.Join(root, "TV"): "tv"})
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, f := range got {
		names = append(names, f.Name)
	}
	if len(got) != 4 || got[0].Name != "Movies" || got[0].Items != 3 || got[1].Name != "music" || got[2].Name != "TV" || got[2].SharedAs != "tv" || got[3].Name != "tv-link" {
		t.Errorf("folders = %+v", got)
	}
	if sub, _ := Folders(root, filepath.Join(root, "Movies"), nil); len(sub) != 2 {
		t.Errorf("Movies = %+v", sub)
	}
	for _, bad := range []string{"/etc", root + "/../x", filepath.Dir(root), filepath.Join(root, "escape")} {
		if _, err := Folders(root, bad, nil); err == nil {
			t.Errorf("%s was listed", bad)
		}
	}
	if _, err := Rel(root, "relative/path"); !errors.Is(err, ErrOutside) {
		t.Error("relative path accepted")
	}
}
