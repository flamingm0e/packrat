package recovery

import (
	"archive/zip"
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func archive(t *testing.T, files map[string]string) *bytes.Reader {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for n, s := range files {
		w, err := z.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(s)) //nolint:errcheck
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(b.Bytes())
}

const machine = "var/lib/packrat/settings-backup/machine.json"

func unpack(t *testing.T, dir string, files map[string]string, have string) (*Backup, error) {
	t.Helper()
	r := archive(t, files)
	return Unpack(r, r.Size(), dir, Info{ID: "abcd1234", Host: "vault"}, have)
}

func TestUnpack(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "recovery")
	b, err := unpack(t, dir, map[string]string{
		machine:                  `{"format":1,"hostname":"vault","packrat":"1.9.0"}`,
		"etc/packrat/users.toml": "[[user]]\nname = \"admin\"\nrole = \"admin\"\n",
		"etc/shadow":             "not ours",
	}, "1.9.0")
	if err != nil {
		t.Fatal(err)
	}
	u, err := b.Store.Users()
	if err != nil || len(u) != 1 || u[0].Name != "admin" || b.Machine.Hostname != "vault" || b.Info.ID != "abcd1234" {
		t.Fatalf("users %v, %v; %+v", u, err, b)
	}
	if _, err := os.Stat(b.Path("/etc/shadow")); !errors.Is(err, fs.ErrNotExist) {
		t.Error("a file outside the settings was unpacked")
	}
	if fi, _ := os.Stat(b.Path("/etc/packrat/users.toml")); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}

	// one that can't be used leaves the one before it
	for name, files := range map[string]map[string]string{
		"outside":    {machine: `{"format":1}`, "../../etc/packrat/x": "x"},
		"no machine": {"etc/packrat/users.toml": ""},
		"newer":      {machine: `{"format":1,"packrat":"2.0.0"}`},
		"format":     {machine: `{"format":2,"packrat":"1.9.0"}`},
	} {
		if _, err := unpack(t, dir, files, "1.9.0"); err == nil {
			t.Errorf("%s: accepted", name)
		} else if name == "newer" && (!errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "install 2.0.0")) {
			t.Errorf("%s: %v", name, err)
		}
		if b, err := Open(dir, "1.9.0"); err != nil || b.Machine.Hostname != "vault" {
			t.Errorf("%s: the earlier backup is gone: %v", name, err)
		}
	}
	if _, err := Open(t.TempDir(), "1.9.0"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("no backup: %v", err)
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"1.10.0", "1.9.0", true}, {"1.9.0", "1.10.0", false}, {"1.9.0", "1.9.0", false},
		{"1.9.0-5-g35f6414", "1.9.0", true}, {"1.9.0", "1.9.0-5-g35f6414", false}, {"1.9.0-12-gabc", "1.9.0-5-gabc", true},
		{"1.9.0", "1.9.0-beta.3", true}, {"1.9.0-beta.3", "1.9.0", false}, {"1.9.0-beta.10", "1.9.0-beta.9", true},
		{"2.0.0", "0.0.0-dev", false}, {"0.0.0-dev", "1.9.0", false}, {"v1.9.1", "1.9.0", true},
	} {
		if got := newer(c.a, c.b); got != c.want {
			t.Errorf("newer(%s, %s) = %v", c.a, c.b, got)
		}
	}
}
