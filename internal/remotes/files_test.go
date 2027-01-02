package remotes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"packrat/internal/sys"
)

// stream records what Put streams; err makes the upload fail.
type stream struct {
	calls []string
	err   error
}

func (s *stream) Stream(_ context.Context, in io.Reader, _ io.Writer, name string, args ...string) error {
	s.calls = append(s.calls, name+" "+strings.Join(args, " "))
	if in != nil {
		io.Copy(io.Discard, in) //nolint:errcheck
	}
	return s.err
}

// An upload to a remote never replaces a file without replace, and never
// replaces a folder; it goes to a temporary file that takes the name
// only once it's whole, and a failed one is removed (#167).
func TestPutRefusesExisting(t *testing.T) {
	m, f := rig(t)
	ctx := context.Background()
	if err := m.Add(ctx, AddRequest{Name: "nas2", Type: "sftp", Options: map[string]string{"host": "192.168.1.40"}}); err != nil {
		t.Fatal(err)
	}
	ls := "rclone lsjson nas2:pics --max-depth 1 --config " + sys.RcloneConfig
	f.Commands[ls] = "ls-pics.json"
	f.OK = []string{"rclone moveto ", "rclone deletefile "}
	moved := func() []string {
		var out []string
		for _, c := range f.Calls {
			if strings.HasPrefix(c, "rclone moveto ") || strings.HasPrefix(c, "rclone deletefile ") {
				out = append(out, strings.Fields(c)[1])
			}
		}
		return out
	}
	for _, c := range []struct {
		name    string
		replace bool
	}{{"photo.jpg", false}, {"Albums", false}, {"Albums", true}} {
		st := &stream{}
		err := m.Put(ctx, st, "nas2", "pics/"+c.name, strings.NewReader("new"), c.replace)
		if !errors.Is(err, fs.ErrExist) || len(st.calls) != 0 {
			t.Errorf("%s (replace %v): err %v, streamed %q", c.name, c.replace, err, st.calls)
		}
	}
	if len(moved()) != 0 {
		t.Fatalf("something moved: %q", f.Calls)
	}
	// replace: through a temporary file, then moved over the old one
	st := &stream{}
	if err := m.Put(ctx, st, "nas2", "pics/photo.jpg", strings.NewReader("new"), true); err != nil {
		t.Fatal(err)
	}
	if len(st.calls) != 1 || !strings.HasPrefix(st.calls[0], "rclone rcat nas2:pics/"+UploadPrefix) {
		t.Errorf("streamed %q", st.calls)
	}
	tmp := strings.Fields(st.calls[0])[2]
	if got := moved(); !slices.Equal(got, []string{"moveto"}) || !slices.Contains(f.Calls, "rclone moveto "+tmp+" nas2:pics/photo.jpg --config "+sys.RcloneConfig) {
		t.Errorf("calls = %q", f.Calls)
	}
	// a new name lands; a failed upload removes its temporary file
	if err := m.Put(ctx, &stream{}, "nas2", "pics/new.jpg", strings.NewReader("new"), false); err != nil {
		t.Errorf("new: %v", err)
	}
	f.Calls = nil
	st = &stream{err: errors.New("unexpected EOF")}
	if err := m.Put(ctx, st, "nas2", "pics/cut.jpg", strings.NewReader("part"), false); err == nil {
		t.Error("a failed upload succeeded")
	}
	if tmp := strings.Fields(st.calls[0])[2]; !slices.Contains(f.Calls, "rclone deletefile "+tmp+" --config "+sys.RcloneConfig) || slices.ContainsFunc(f.Calls, func(c string) bool { return strings.HasPrefix(c, "rclone moveto") }) {
		t.Errorf("after a failed upload: %q", f.Calls)
	}
}

// A file made on the remote after the last look, before the move: the move
// is create-only (moveto --ignore-existing), rclone skips it and leaves the
// staged file, and Packrat removes that and reports a conflict instead of
// replacing the other file (#177).
func TestPutLateConflict(t *testing.T) {
	m, f := rig(t)
	ctx := context.Background()
	if err := m.Add(ctx, AddRequest{Name: "nas2", Type: "sftp", Options: map[string]string{"host": "192.168.1.40"}}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, n := range []string{"providers.json", "obscured.txt", "ls-pics.json"} {
		b, _ := os.ReadFile("testdata/" + n)
		os.WriteFile(filepath.Join(dir, n), b, 0o644) //nolint:errcheck
	}
	f.Dir = dir
	ls := "rclone lsjson nas2:pics --max-depth 1 --config " + sys.RcloneConfig
	f.Commands[ls] = "ls-pics.json" // no late.jpg yet
	f.OK = []string{"rclone deletefile "}
	f.OnRun = func(line string) {
		if strings.HasPrefix(line, "rclone moveto --ignore-existing ") {
			tmp := strings.TrimPrefix(strings.Fields(line)[3], "nas2:pics/")
			// someone saved late.jpg meanwhile; rclone skipped the move
			list := `[{"Path":"late.jpg","Name":"late.jpg","Size":5,"IsDir":false},{"Path":"` + tmp + `","Name":"` + tmp + `","Size":3,"IsDir":false}]`
			os.WriteFile(filepath.Join(dir, "ls-after.json"), []byte(list), 0o644) //nolint:errcheck
			f.Commands[ls] = "ls-after.json"
			f.Commands[line] = ""
		}
	}
	st := &stream{}
	err := m.Put(ctx, st, "nas2", "pics/late.jpg", strings.NewReader("mine"), false)
	if !errors.Is(err, fs.ErrExist) || !strings.Contains(err.Error(), "appeared") {
		t.Fatalf("err = %v", err)
	}
	tmp := strings.Fields(st.calls[0])[2]
	if !slices.Contains(f.Calls, "rclone deletefile "+tmp+" --config "+sys.RcloneConfig) {
		t.Errorf("the staged file stays: %q", f.Calls)
	}
	if !slices.ContainsFunc(f.Calls, func(c string) bool {
		return strings.HasPrefix(c, "rclone moveto --ignore-existing "+tmp+" nas2:pics/late.jpg")
	}) {
		t.Errorf("the move wasn't create-only: %q", f.Calls)
	}
}

// A destination whose name starts with "." (Files hides those) still
// counts as taken: uploading .env without replace doesn't overwrite it.
func TestPutHiddenNameTaken(t *testing.T) {
	m, f := rig(t)
	ctx := context.Background()
	if err := m.Add(ctx, AddRequest{Name: "nas2", Type: "sftp", Options: map[string]string{"host": "192.168.1.40"}}); err != nil {
		t.Fatal(err)
	}
	f.Commands["rclone lsjson nas2:conf --max-depth 1 --config "+sys.RcloneConfig] = "ls-hidden.json"
	st := &stream{}
	if err := m.Put(ctx, st, "nas2", "conf/.env", strings.NewReader("new"), false); !errors.Is(err, fs.ErrExist) || len(st.calls) != 0 {
		t.Errorf("err = %v, streamed %q", err, st.calls)
	}
}

// A folder is told from a file, hidden names included; when it can't be
// told that is an error, never "a file" (#492).
func TestIsDir(t *testing.T) {
	f := &sys.Fake{Dir: t.TempDir(), Commands: map[string]string{"rclone lsjson nas2:pics --max-depth 1 --config " + sys.RcloneConfig: "ls"}, Written: map[string]string{sys.RcloneConfig: "[nas2]\ntype = sftp\n"}}
	if err := os.WriteFile(f.Dir+"/ls", []byte(`[{"Name":".cfg","IsDir":true},{"Name":"a.jpg","IsDir":false}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{Host: f}
	for p, want := range map[string]string{"pics/.cfg": "true <nil>", "/pics/a.jpg": "false <nil>", "pics/gone": "false pics/gone isn't there"} {
		if d, err := m.IsDir(context.Background(), "nas2", p); fmt.Sprint(d, " ", err) != want {
			t.Errorf("%s = %v %v", p, d, err)
		}
	}
	if _, err := m.IsDir(context.Background(), "nas2", "other/x"); err == nil {
		t.Error("a folder that can't be listed passed")
	}
}
