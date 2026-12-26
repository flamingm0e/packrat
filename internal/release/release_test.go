package release

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

func testManifest(t *testing.T, body []byte) []byte {
	t.Helper()
	sum := sha256.Sum256(body)
	m := Manifest{
		Version: "0.5.0", Channel: Stable, Commit: "abc1234", Date: "2026-12-05T00:00:00Z",
		Files: []File{{Name: "packratd-linux-amd64", OS: "linux", Arch: "amd64", Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:])}},
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestVerify(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("binary")
	man := testManifest(t, body)
	sig := Sign(priv, man)

	m, err := VerifyWith(pub, man, sig)
	if err != nil {
		t.Fatalf("good release refused: %v", err)
	}
	f, ok := m.File("packratd-linux-amd64")
	if !ok {
		t.Fatal("file missing")
	}
	if err := CheckFile(f, bytes.NewReader(body)); err != nil {
		t.Fatalf("good file refused: %v", err)
	}
	if err := CheckFile(f, strings.NewReader("binarY")); err == nil {
		t.Fatal("changed file accepted")
	}
	if err := CheckFile(f, strings.NewReader("short")); err == nil {
		t.Fatal("short file accepted")
	}

	tampered := bytes.Replace(man, []byte("0.5.0"), []byte("0.6.0"), 1)
	if _, err := VerifyWith(pub, tampered, sig); err == nil {
		t.Fatal("tampered manifest accepted")
	}
	otherPub, _, _ := ed25519.GenerateKey(nil)
	if _, err := VerifyWith(otherPub, man, sig); err == nil {
		t.Fatal("manifest accepted with another key")
	}
	if _, err := VerifyWith(nil, man, sig); err == nil {
		t.Fatal("manifest accepted with no key")
	}
	if _, err := VerifyWith(pub, man, []byte("not base64!")); err == nil {
		t.Fatal("garbage signature accepted")
	}
}

func TestCheck(t *testing.T) {
	good := File{Name: "pkr", SHA256: strings.Repeat("ab", 32)}
	for name, m := range map[string]Manifest{
		"no version":  {Channel: Stable, Files: []File{good}},
		"bad channel": {Version: "1", Channel: "nightly", Files: []File{good}},
		"no files":    {Version: "1", Channel: Beta},
		"path name":   {Version: "1", Channel: Beta, Files: []File{{Name: "../pkr", SHA256: good.SHA256}}},
		"bad sum":     {Version: "1", Channel: Beta, Files: []File{{Name: "pkr", SHA256: "xyz"}}},
		"twice":       {Version: "1", Channel: Beta, Files: []File{good, good}},
	} {
		if err := m.Check(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	m := Manifest{Version: "1", Channel: Beta, Files: []File{good}}
	if err := m.Check(); err != nil {
		t.Errorf("good manifest refused: %v", err)
	}
}

func TestPublicKeyBuiltIn(t *testing.T) {
	if len(PublicKey) != ed25519.PublicKeySize {
		t.Fatalf("built-in release key is %d bytes", len(PublicKey))
	}
}

func TestDescribeFile(t *testing.T) {
	for name, want := range map[string][3]string{
		"packratd-linux-amd64":               {"linux", "amd64", ""},
		"pkr-linux-arm64":                    {"linux", "arm64", ""},
		"packrat-0.12.0-1.x86_64.rpm":        {"linux", "amd64", "rpm"},
		"packrat-0.12.0~beta.1-1.x86_64.rpm": {"linux", "amd64", "rpm"},
		"packrat_0.12.0-1_amd64.deb":         {"linux", "amd64", "deb"},
		"packrat_0.12.0~beta.1-1_amd64.deb":  {"linux", "amd64", "deb"},
	} {
		o, a, p := DescribeFile(name)
		if [3]string{o, a, p} != want {
			t.Errorf("%s = %s %s %q, want %v", name, o, a, p, want)
		}
	}
	m := Manifest{Files: []File{{Name: "packrat_0.12.0-1_amd64.deb", Arch: "amd64", Package: Deb}, {Name: "packrat-0.12.0-1.x86_64.rpm", Arch: "amd64", Package: RPM}}}
	if f, ok := m.PackageFile(RPM, "amd64"); !ok || f.Name != "packrat-0.12.0-1.x86_64.rpm" {
		t.Errorf("rpm = %v %v", f, ok)
	}
	if _, ok := m.PackageFile(Deb, "arm64"); ok {
		t.Error("no arm64 deb")
	}
}
