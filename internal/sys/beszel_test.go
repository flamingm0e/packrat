package sys

import (
	"strings"
	"testing"
)

func TestBeszelValues(t *testing.T) {
	for s, want := range map[string]bool{
		"http://localhost:8090": true, "https://beszel.example.com": true, "http://192.0.2.7:8090": true, "http://[::1]:8090": true, "https://example.com/beszel": true,
		"localhost:8090": false, "ftp://x": false, "http://": false, "http://a b": false, "http://u:p@x": false, "http://x/\"": false, "http://x?a=b": false, "http://x/#": false, "http://x:": false,
		"http://x/a\nTOKEN=b": false, "http://x/$(id)": false,
	} {
		if BeszelHub(s) != want {
			t.Errorf("%q: %v", s, !want)
		}
	}
	for s, want := range map[string]string{"/tank": "/tank__n", "/mnt/my pool": "/mnt/my pool__n", "/a,b": "", "/a__b": "", "/a\"b": "", "/a$b": "", "/a\nb": "", "rel": ""} {
		if got, _ := BeszelFilesystem(s, "n"); got != want {
			t.Errorf("%q: %q", s, got)
		}
	}
	if got, ok := BeszelFilesystem("/tank", `a"b`); got != "/tank" || !ok {
		t.Errorf("a name that can't be said: %q %v", got, ok)
	}
	in := BeszelSettings{Hub: "http://localhost:8090", Key: "ssh-ed25519 AAAA", Token: "tok", Filesystems: "/a__a,/b__b"}
	if got := ParseBeszelEnv(BeszelEnv(in)); got != in {
		t.Errorf("%+v", got)
	}
}

func TestBeszelUnit(t *testing.T) {
	off, on := BeszelUnitText(false), BeszelUnitText(true)
	for _, u := range []string{off, on} {
		for _, want := range []string{"DynamicUser=yes", "DISABLE_SSH=true", "PrivateDevices=yes", "NoNewPrivileges=yes"} {
			if !strings.Contains(u, want) {
				t.Errorf("no %s", want)
			}
		}
	}
	if strings.Contains(off, "SupplementaryGroups") || !strings.Contains(on, "\nSupplementaryGroups=docker\n") || strings.Contains(on, "DOCKER_HOST") {
		t.Error("the switch and Docker's socket don't agree")
	}
}

func TestBeszelAllowed(t *testing.T) {
	for _, c := range append([][]string{{"systemctl", "try-restart", BeszelUnit}, BeszelDirCmd, BeszelStateCmd, BeszelPrivateCmd}, BeszelRemoveCmds...) {
		if err := AllowedWrite(c[0], c[1:]); err != nil {
			t.Error(err)
		}
	}
	for _, c := range [][]string{{"rm", "-rf", "/var/lib/private"}, {"rm", "-rf", BeszelDir}, {"install", "-d", "-m", "0755", "/var/lib/private"}, {"systemctl", "stop", BeszelUnit + "x"}} {
		if AllowedWrite(c[0], c[1:]) == nil {
			t.Errorf("allowed: %v", c)
		}
	}
	if AllowedFile(BeszelFingerprint) != nil || AllowedFile(BeszelStateDir+"/other") == nil {
		t.Error("the state folder: only the fingerprint")
	}
}
