package platform

import "testing"

func TestDetect(t *testing.T) {
	cases := []struct {
		file      string
		family    Family
		supported bool
		pretty    string
	}{
		{"testdata/os-release-almalinux10", FamilyEL, true, "AlmaLinux 10.3 (Mauve Lion)"},
		{"testdata/os-release-rocky10", FamilyEL, true, "Rocky Linux 10.1 (Red Quartz)"},
		{"testdata/os-release-rhel10", FamilyEL, false, "Red Hat Enterprise Linux 10.1 (Coughlan)"},
		{"testdata/os-release-centos10", FamilyEL, false, "CentOS Stream 10 (Coughlan)"},
		{"testdata/os-release-oracle10", FamilyEL, false, "Oracle Linux Server 10.1"},
		{"testdata/os-release-debian13", FamilyDebian, true, "Debian GNU/Linux 13 (trixie)"},
		{"testdata/os-release-debian12", FamilyDebian, false, "Debian GNU/Linux 12 (bookworm)"},
		{"testdata/os-release-ubuntu2404", FamilyDebian, false, "Ubuntu 24.04.3 LTS"},
		{"testdata/os-release-fedora45", FamilyEL, true, "Fedora Linux 45 (Cloud Edition)"},
		{"testdata/os-release-fedora10", FamilyEL, false, "Fedora 10 (Cambridge)"},
		{"testdata/os-release-arch", FamilyUnknown, false, "Arch Linux"},
	}
	for _, c := range cases {
		info, err := Detect(c.file)
		if err != nil {
			t.Fatalf("%s: %v", c.file, err)
		}
		if info.Family != c.family || info.Supported != c.supported || info.PrettyName != c.pretty {
			t.Errorf("%s: got %+v", c.file, info)
		}
		// storage tools install only on supported platforms (RHEL is EL,
		// but not supported)
		if info.ToolsSupported() != c.supported {
			t.Errorf("%s: ToolsSupported = %v", c.file, info.ToolsSupported())
		}
	}
}

func TestDetectMissingFile(t *testing.T) {
	if _, err := Detect("testdata/does-not-exist"); err == nil {
		t.Fatal("expected an error for a missing file")
	}
}
