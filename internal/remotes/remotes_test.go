package remotes

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"packrat/internal/sys"
)

func rig(t *testing.T) (*Manager, *sys.Fake) {
	t.Helper()
	f := &sys.Fake{Dir: "testdata", Commands: map[string]string{
		"rclone config providers": "providers.json",
		"rclone obscure -":        "obscured.txt",
	}, Files: map[string]string{}}
	return &Manager{Host: f}, f
}

func TestAddListRemove(t *testing.T) {
	m, f := rig(t)
	ctx := context.Background()
	if err := m.Add(ctx, AddRequest{Name: "b2-backup", Type: "b2", Options: map[string]string{"account": "0024a1", "key": "K0024secret"}}); err != nil {
		t.Fatal(err)
	}
	if err := m.Add(ctx, AddRequest{Name: "nas2", Type: "sftp", Options: map[string]string{"host": "192.168.1.40", "user": "nas", "pass": "hunter2"}}); err != nil {
		t.Fatal(err)
	}
	conf := f.Written[sys.RcloneConfig]
	if !strings.Contains(conf, "[b2-backup]\ntype = b2\naccount = 0024a1\nkey = K0024secret\n") || !strings.Contains(conf, "pass = OBSCURED-hunter2") {
		t.Errorf("config:\n%s", conf)
	}
	if strings.Contains(strings.Join(f.Calls, " "), "hunter2") {
		t.Error("a password went on a command line")
	}
	if f.Stdin["rclone obscure -"] != "hunter2" {
		t.Errorf("obscure stdin = %q", f.Stdin["rclone obscure -"])
	}
	rs, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 2 || rs[0].Fields["key"] != "••••" || rs[0].Fields["account"] != "0024a1" || rs[1].Fields["pass"] != "••••" || rs[1].Fields["host"] != "192.168.1.40" || rs[1].Detail != "host: 192.168.1.40" {
		t.Errorf("list = %+v", rs)
	}
	if err := m.Add(ctx, AddRequest{Name: "b2-backup", Type: "b2", Options: map[string]string{"account": "x", "key": "y"}}); !errors.Is(err, ErrExists) {
		t.Errorf("duplicate = %v", err)
	}
	for _, bad := range []AddRequest{{Name: "bad name", Type: "b2"}, {Name: "x", Type: "nope"}, {Name: "x", Type: "b2", Options: map[string]string{"account": "a"}}, {Name: "x", Type: "b2", Options: map[string]string{"account": "a", "key": "b", "evil": "c"}}, {Name: "x", Type: "b2", Options: map[string]string{"account": "a\n[evil]", "key": "b"}}} {
		if err := m.Add(ctx, bad); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	m.UsedBy = func(n string) ([]string, error) {
		if n == "nas2" {
			return []string{"sync job docs-mirror"}, nil
		}
		if n == "b2-backup" {
			return nil, errors.New("backups.toml: bad line") // #312
		}
		return nil, nil
	}
	if err := m.Remove("b2-backup"); err == nil || !strings.Contains(f.Written[sys.RcloneConfig], "b2-backup") {
		t.Errorf("removed while its users couldn't be read: %v", err)
	}
	if rs, _ := m.List(ctx); !slices.ContainsFunc(rs[0].UsedBy, func(u string) bool { return strings.Contains(u, "not all checked") }) {
		t.Errorf("list doesn't warn: %+v", rs[0].UsedBy)
	}
	m.UsedBy = func(n string) ([]string, error) {
		if n == "nas2" {
			return []string{"sync job docs-mirror"}, nil
		}
		return nil, nil
	}
	if err := m.Remove("nas2"); err == nil {
		t.Error("removed a remote in use")
	}
	if err := m.Remove("b2-backup"); err != nil || strings.Contains(f.Written[sys.RcloneConfig], "b2-backup") {
		t.Errorf("remove: %v\n%s", err, f.Written[sys.RcloneConfig])
	}
}

func TestImport(t *testing.T) {
	m, f := rig(t)
	f.Written = map[string]string{sys.RcloneConfig: "[gdrive]\ntype = drive\ntoken = {\"a\":1}\n"}
	file := "[gdrive]\ntype = drive\n\n[b2-backup]\ntype = b2\naccount = 1\nkey = 2\n\n[wasabi]\ntype = s3\nprovider = Wasabi\n"
	pv, _, err := m.PreviewImport(file)
	if err != nil || len(pv.Remotes) != 3 || !pv.Remotes[0].Exists || pv.Remotes[1].Exists {
		t.Fatalf("preview = %+v %v", pv, err)
	}
	added, err := m.Import(file, []string{"b2-backup"})
	if err != nil || len(added) != 1 || added[0] != "b2-backup" {
		t.Fatalf("import = %v %v", added, err)
	}
	if c := f.Written[sys.RcloneConfig]; !strings.Contains(c, "[gdrive]") || !strings.Contains(c, "[b2-backup]") || strings.Contains(c, "wasabi") {
		t.Errorf("config:\n%s", c)
	}
	if _, _, err := m.PreviewImport("# Encrypted rclone configuration File\n\nRCLONE_ENCRYPT_V0:\nabc"); err == nil || !strings.Contains(err.Error(), "encrypted") {
		t.Errorf("encrypted = %v", err)
	}
	if _, _, err := m.PreviewImport("[bad name]\ntype = b2\n"); err == nil {
		t.Error("bad name imported")
	}
}

func TestLastLine(t *testing.T) {
	out := "2026/12/06 07:24:24 CRITICAL: Failed to create file system for \"nas2:\": NewFs: couldn't connect SSH: ssh: handshake failed"
	if got := lastLine(out, errors.New("exit 1")); got != "couldn't connect SSH: ssh: handshake failed" {
		t.Errorf("lastLine = %q", got)
	}
}

type catStreamer struct{}

func (catStreamer) Stream(_ context.Context, _ io.Reader, w io.Writer, _ string, args ...string) error {
	_, err := io.WriteString(w, "content of "+args[1])
	return err
}

// #273: a folder holding only a file of its own name stays a folder in the
// .zip (docs/docs), and a plain file is one entry.
func TestRemoteZipFolderSameName(t *testing.T) {
	m, f := rig(t)
	if f.Written == nil {
		f.Written = map[string]string{}
	}
	f.Written[sys.RcloneConfig] = "[gdrive]\ntype = drive\n"
	f.Commands["rclone lsjson gdrive:x --max-depth 1 --config "+sys.RcloneConfig] = "zip-parent.json"
	f.Commands["rclone lsjson gdrive:x/docs -R --files-only --config "+sys.RcloneConfig] = "zip-docs.json"
	var buf bytes.Buffer
	if err := m.Zip(context.Background(), catStreamer{}, "gdrive", "x", []string{"docs"}, &buf); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil || len(zr.File) != 1 || zr.File[0].Name != "docs/docs" {
		t.Fatalf("zip = %v %v", zr, err)
	}
}

// #309: a file holding a remote twice is refused; a config that already
// holds one twice loses both on Remove.
func TestImportDuplicates(t *testing.T) {
	m, f := rig(t)
	if _, _, err := m.PreviewImport("[repeat]\ntype = local\n\n[repeat]\ntype = b2\n"); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "twice") {
		t.Errorf("duplicate import: %v", err)
	}
	f.Written = map[string]string{sys.RcloneConfig: "[repeat]\ntype = local\n\n[repeat]\ntype = b2\n\n[keep]\ntype = local\n"}
	if err := m.Remove("repeat"); err != nil {
		t.Fatal(err)
	}
	if c := f.Written[sys.RcloneConfig]; strings.Contains(c, "repeat") || !strings.Contains(c, "[keep]") {
		t.Errorf("after remove:\n%s", c)
	}
}

// #308: an import while Add works out its options isn't lost when Add
// saves.
func TestAddKeepsConcurrentImport(t *testing.T) {
	m, f := rig(t)
	ctx := context.Background()
	imported := false
	f.OnRun = func(line string) {
		if line == "rclone obscure -" && !imported {
			imported = true
			if _, err := m.Import("[second]\ntype = local\n", nil); err != nil {
				t.Error(err)
			}
		}
	}
	if err := m.Add(ctx, AddRequest{Name: "first", Type: "sftp", Options: map[string]string{"host": "h", "user": "u", "pass": "p"}}); err != nil {
		t.Fatal(err)
	}
	if c := f.Written[sys.RcloneConfig]; !strings.Contains(c, "[first]") || !strings.Contains(c, "[second]") {
		t.Errorf("config:\n%s", c)
	}
}
