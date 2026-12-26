package sys

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func settingsArgs(more ...string) []string {
	a := []string{"-r", "/tank/backups/restic", "--password-file", SecretsDir + "/restic-home.password", "--cache-dir", ResticCache}
	return append(a, more...)
}

func TestSettingsBackupAllowed(t *testing.T) {
	head := append([]string{"backup", "--json", "--verbose=2", "--tag", SettingsTag, "--host", "vault-01"}, SettingsExcludes...)
	backup := func(src ...string) []string { return settingsArgs(append(append([]string{}, head...), src...)...) }
	for _, ok := range [][]string{
		backup("/etc/packrat"), backup(SettingsSources...),
		settingsArgs("forget", "--tag", SettingsTag, "--host", "vault-01", "--group-by", "host", "--keep-daily", "14", "--keep-monthly", "12"),
	} {
		if !ResticJob(ok) {
			t.Errorf("refused: %q", ok)
		}
	}
	for _, no := range [][]string{
		backup(), backup("/etc"), backup("/etc/shadow"), backup("/etc/packrat", "/root"),
		settingsArgs("backup", "--json", "--verbose=2", "--tag", SettingsTag, "--host", "vault-01", "/etc/packrat"), // without the excludes
		settingsArgs("backup", "--json", "--tag", SettingsTag, "/tank/photos"),
		settingsArgs("forget", "--tag", SettingsTag, "--keep-daily", "14"), // another NAS's too
		settingsArgs("forget", "--tag", SettingsTag, "--host", "vault-01", "--group-by", "host"),
		settingsArgs("forget", "--tag", SettingsTag, "--host", "--prune", "--group-by", "host", "--keep-daily", "1"),
	} {
		if ResticJob(no) {
			t.Errorf("allowed: %q", no)
		}
	}
	for _, no := range [][]string{{"-e", "smbpasswd:" + settingsSambaNew}, {"-e", "tdbsam:/tank/x"}, {"-L", "-w"}} {
		if Allowed("pdbedit", no) == nil {
			t.Errorf("allowed: pdbedit %q", no)
		}
	}
	if err := Allowed("pdbedit", SambaExport("robin")[1:]); err != nil {
		t.Error(err)
	}
}

func TestStageFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "stage")
	files := map[string][]byte{"machine.json": []byte("{}\n"), "stacks/web/compose.yaml": []byte("a"), "stacks/web/.env": []byte("S=1"), "stacks/old/compose.yaml": []byte("b")}
	for n := range files {
		if !StageFile(n) {
			t.Errorf("%s isn't a stage file", n)
		}
	}
	for _, n := range []string{"smbpasswd", "../x", "stacks/web/../../x", "stacks/web/..", "stacks/web/a/b", "/etc/passwd"} {
		if StageFile(n) {
			t.Errorf("%s is a stage file", n)
		}
	}
	if err := stageFiles(dir, files); err != nil {
		t.Fatal(err)
	}
	old := time.Unix(1000, 0)
	if err := os.Chtimes(filepath.Join(dir, "machine.json"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "smbpasswd"), []byte("samba"), 0o600); err != nil {
		t.Fatal(err)
	}
	delete(files, "stacks/old/compose.yaml")
	delete(files, "stacks/web/.env")
	if err := stageFiles(dir, files); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "machine.json")); !fi.ModTime().Equal(old) {
		t.Error("an unchanged file was written again")
	}
	for _, gone := range []string{"stacks/old", "stacks/web/.env"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); err == nil {
			t.Errorf("%s stayed", gone)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "smbpasswd")); string(b) != "samba" {
		t.Error("Samba's copy went")
	}
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if fi, _ := os.Stat(p); err != nil || fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s: others may read it (%v)", p, err)
		}
		if strings.HasSuffix(p, "~") {
			t.Errorf("%s stayed", p)
		}
		return nil
	})
	// a fresh copy that says the same doesn't replace the one there
	from, to := filepath.Join(dir, "new"), filepath.Join(dir, "smbpasswd")
	os.Chtimes(to, old, old)                   //nolint:errcheck
	os.WriteFile(from, []byte("samba"), 0o644) //nolint:errcheck
	if err := takePlace(from, to); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(to); !fi.ModTime().Equal(old) {
		t.Error("the same copy was replaced")
	}
	os.WriteFile(from, []byte("other"), 0o644) //nolint:errcheck
	if err := takePlace(from, to); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(to); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
}

// pdbedit -e left out users with an odd Samba number, so each is read with
// pdbedit -L -w: the line must be that user's, and whole.
func TestSambaLine(t *testing.T) {
	ash := "ash:1002:XXXX:0000:[DU         ]:LCT-00000000:"
	out := []byte("ashley:1003:XXXX:1111:[U          ]:LCT-00000000:\n" + ash + "\n")
	if l := sambaLine(out, "ash"); l != ash {
		t.Errorf("%q", l)
	}
	for _, none := range []string{"", "ash:1002:Ash Test\n", "Username not found!\n"} {
		if l := sambaLine([]byte(none), "ash"); l != "" {
			t.Errorf("%q from %q", l, none)
		}
	}
}
