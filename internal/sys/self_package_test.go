package sys

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadInstallConf(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "install.conf")
	if ReadInstallConf(p) != "" {
		t.Error("no file: not a package install")
	}
	for body, want := range map[string]string{"# Packrat\npackage=rpm\n": "rpm", "package = deb\n": "deb", "package=tar\n": ""} {
		os.WriteFile(p, []byte(body), 0o644)
		if got := ReadInstallConf(p); got != want {
			t.Errorf("%q = %q, want %q", body, got, want)
		}
	}
}

func TestReleasePackageCommands(t *testing.T) {
	for _, n := range []string{"packrat-0.12.0-1.x86_64.rpm", "packrat-0.12.0~beta.1-1.x86_64.rpm", "packrat_0.12.0-1_amd64.deb", "packrat_0.12.0~beta.1-1_amd64.deb"} {
		p := ReleasePackagePath(n)
		if p != ReleaseDir+"/"+n {
			t.Fatalf("%s: path %q", n, p)
		}
		for _, down := range []bool{false, true} {
			args := JobUnitArgs("packrat-job-3-package.service", "Packrat job 3: package · system", PackageInstallCmd(p, down))
			if err := AllowedWrite("systemd-run", args); err != nil {
				t.Errorf("%s (downgrade %v): %v", n, down, err)
			}
		}
	}
	for _, n := range []string{"../etc/passwd", "packrat-0.12.0-1.x86_64.rpm/../../x", "other-1.0-1.x86_64.rpm", "packrat_0.12.0-1_amd64.deb;rm"} {
		if ReleasePackagePath(n) != "" {
			t.Errorf("%q accepted", n)
		}
	}
	bad := [][]string{
		{"dnf", "install", "-y", "/tmp/packrat-0.12.0-1.x86_64.rpm"},
		{"dnf", "install", "-y", ReleaseDir + "/evil-1-1.x86_64.rpm"},
		{"dnf", "remove", "-y", ReleaseDir + "/packrat-0.12.0-1.x86_64.rpm"},
		{"apt-get", "install", "-y", ReleaseDir + "/packrat_0.12.0-1_amd64.deb"},
	}
	for _, c := range bad {
		if AllowedWrite("systemd-run", JobUnitArgs("packrat-job-3-package.service", "Packrat job 3: package · system", c)) == nil {
			t.Errorf("%v allowed", c)
		}
	}
	if got := PackageInstallCmd(ReleaseDir+"/packrat-0.12.0-1.x86_64.rpm", true); got[1] != "downgrade" {
		t.Errorf("rpm downgrade = %v", got)
	}
}

func TestKeepReleasePackage(t *testing.T) {
	f := &Fake{}
	p, err := f.KeepReleasePackage("packrat_0.12.0-1_amd64.deb", []byte("deb"))
	if err != nil || p != ReleaseDir+"/packrat_0.12.0-1_amd64.deb" || f.Written[p] != "deb" {
		t.Errorf("keep = %q %v", p, err)
	}
	if _, err := f.KeepReleasePackage("../x.deb", []byte("x")); err == nil {
		t.Error("a bad name was kept")
	}
	f.ReadOnly = true
	if _, err := f.KeepReleasePackage("packrat_0.12.0-1_amd64.deb", []byte("deb")); err == nil {
		t.Error("kept in read-only mode")
	}
}
