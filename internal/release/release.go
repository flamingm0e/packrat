// Package release reads and checks Packrat release manifests.
//
// A release is published on packrat.jmf.tech (and the owner's Gitea) as its files plus
// release.json (the manifest) and release.json.sig (an ed25519 signature
// of the manifest's exact bytes, base64). packratd trusts a manifest only
// when the signature checks against PublicKey, which is built in
// (pubkey.go, written by `go run ./dev/release keygen`), and a file only
// when its sha256 matches the manifest.
package release

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Channels a release can be on.
const (
	Stable = "stable"
	Beta   = "beta"
)

// ManifestName and SignatureName are the asset names on a release.
const (
	ManifestName  = "release.json"
	SignatureName = "release.json.sig"
)

// Manifest describes one release.
type Manifest struct {
	Version string `json:"version"`
	Channel string `json:"channel"`
	Commit  string `json:"commit"`
	Date    string `json:"date"` // RFC 3339, UTC
	Notes   string `json:"notes"`
	Files   []File `json:"files"`
}

// File is one released file, by name, with its size and sha256 (hex).
// Package is "rpm" or "deb" for a package (Phase 7), "" for a program.
type File struct {
	Name    string `json:"name"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	Package string `json:"package,omitempty"`
}

// Package formats.
const (
	RPM = "rpm"
	Deb = "deb"
)

// Check reports what is wrong with a manifest's fields, if anything.
func (m *Manifest) Check() error {
	if m.Version == "" {
		return errors.New("release manifest has no version")
	}
	if m.Channel != Stable && m.Channel != Beta {
		return fmt.Errorf("release manifest channel %q is not %q or %q", m.Channel, Stable, Beta)
	}
	if len(m.Files) == 0 {
		return errors.New("release manifest lists no files")
	}
	seen := map[string]bool{}
	for _, f := range m.Files {
		if f.Name == "" || strings.ContainsAny(f.Name, `/\`) || f.Name == "." || f.Name == ".." {
			return fmt.Errorf("release manifest has a bad file name %q", f.Name)
		}
		if seen[f.Name] {
			return fmt.Errorf("release manifest lists %s twice", f.Name)
		}
		seen[f.Name] = true
		if b, err := hex.DecodeString(f.SHA256); err != nil || len(b) != sha256.Size {
			return fmt.Errorf("release manifest has a bad sha256 for %s", f.Name)
		}
	}
	return nil
}

// File returns the manifest entry with that name.
func (m *Manifest) File(name string) (File, bool) {
	for _, f := range m.Files {
		if f.Name == name {
			return f, true
		}
	}
	return File{}, false
}

// PackageFile returns the package of that format ("rpm", "deb") for a Go
// architecture (amd64).
func (m *Manifest) PackageFile(format, arch string) (File, bool) {
	for _, f := range m.Files {
		if f.Package == format && f.Arch == arch {
			return f, true
		}
	}
	return File{}, false
}

// DescribeFile names a released file's OS, architecture and package
// format from its name: packratd-linux-amd64 (a program),
// packrat-0.12.0-1.x86_64.rpm or packrat_0.12.0-1_amd64.deb (packages).
func DescribeFile(name string) (os, arch, pkg string) {
	switch {
	case strings.HasSuffix(name, ".rpm"):
		a := strings.TrimSuffix(name, ".rpm")
		a = a[strings.LastIndex(a, ".")+1:]
		return "linux", map[string]string{"x86_64": "amd64", "aarch64": "arm64"}[a], RPM
	case strings.HasSuffix(name, ".deb"):
		a := strings.TrimSuffix(name, ".deb")
		return "linux", a[strings.LastIndex(a, "_")+1:], Deb
	}
	if parts := strings.Split(name, "-"); len(parts) >= 3 {
		return parts[len(parts)-2], parts[len(parts)-1], ""
	}
	return "", "", ""
}

// Sign returns the base64 signature file contents for manifest bytes.
func Sign(key ed25519.PrivateKey, manifest []byte) []byte {
	return []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, manifest)) + "\n")
}

// Verify checks sig against manifest with the built-in PublicKey and
// returns the parsed, checked manifest.
func Verify(manifest, sig []byte) (*Manifest, error) {
	return VerifyWith(PublicKey, manifest, sig)
}

// VerifyWith is Verify with a given public key.
func VerifyWith(pub ed25519.PublicKey, manifest, sig []byte) (*Manifest, error) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("no release signing key is built into this Packrat")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil || len(raw) != ed25519.SignatureSize {
		return nil, errors.New("release signature is not a base64 ed25519 signature")
	}
	if !ed25519.Verify(pub, manifest, raw) {
		return nil, errors.New("release signature does not match: the manifest was not signed by the Packrat release key")
	}
	var m Manifest
	if err := json.Unmarshal(manifest, &m); err != nil {
		return nil, fmt.Errorf("release manifest: %w", err)
	}
	if err := m.Check(); err != nil {
		return nil, err
	}
	return &m, nil
}

// CheckFile reads r to the end and checks its size and sha256 against f.
func CheckFile(f File, r io.Reader) error {
	h := sha256.New()
	n, err := io.Copy(h, r)
	if err != nil {
		return fmt.Errorf("%s: %w", f.Name, err)
	}
	if n != f.Size {
		return fmt.Errorf("%s is %d bytes, the release says %d", f.Name, n, f.Size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != f.SHA256 {
		return fmt.Errorf("%s does not match the release (sha256 %s, expected %s)", f.Name, got, f.SHA256)
	}
	return nil
}
