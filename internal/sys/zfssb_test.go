package sys

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// #136: Secure Boot keeps a DKMS-built ZFS module out until its key is
// enrolled; the state comes from sysfs, the lockdown file and mokutil.
func TestZFSSecureBoot(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) string { os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644); return name }
	locked := write("lockdown", "none [integrity] confidentiality\n")
	open := write("lockdown-none", "[none] integrity confidentiality\n")
	not := write("not-enrolled", "/var/lib/dkms/mok.pub is not enrolled\n")
	queued := write("queued", "/var/lib/dkms/mok.pub is already in the enrollment request\n")
	enrolled := write("enrolled", "/var/lib/dkms/mok.pub is already enrolled\n")
	key := map[string]time.Time{ZFSKey: time.Unix(1, 0)}
	for _, c := range []struct {
		name     string
		loaded   bool
		lockdown string
		mok      string
		want     string
	}{
		{"loaded", true, locked, not, ZFSKeyOK},
		{"no lockdown", false, open, not, ZFSKeyOK},
		{"not enrolled", false, locked, not, ZFSKeyUnenrolled},
		{"queued", false, locked, queued, ZFSKeyPending},
		{"enrolled", false, locked, enrolled, ZFSKeyOK},
	} {
		f := &Fake{Dir: dir, Files: map[string]string{"/sys/kernel/security/lockdown": c.lockdown},
			Commands: map[string]string{"mokutil --test-key " + ZFSKey: c.mok}, ModTimes: map[string]time.Time{}}
		for k, v := range key {
			f.ModTimes[k] = v
		}
		if c.loaded {
			f.ModTimes["/sys/module/zfs"] = time.Unix(1, 0)
		}
		if got := ZFSSecureBoot(f); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// the allowlist: only these mokutil shapes
	for c, want := range map[string]bool{
		"mokutil --test-key /var/lib/dkms/mok.pub":                                 true,
		"mokutil --generate-hash":                                                  true,
		"mokutil --import /var/lib/dkms/mok.pub --hash-file /run/packrat/mok.hash": true,
		"mokutil --generate-hash=secret":                                           false,
		"mokutil --import /tmp/evil.der --hash-file /run/packrat/mok.hash":         false,
		"mokutil --disable-validation":                                             false,
		"mokutil --import /var/lib/dkms/mok.pub --hash-file /tmp/h":                false,
	} {
		f := splitFields(c)
		got := Allowed(f[0], f[1:]) == nil || AllowedWrite(f[0], f[1:]) == nil
		if got != want {
			t.Errorf("%q allowed = %v, want %v", c, got, want)
		}
	}
}

func splitFields(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == ' ' {
			if cur != "" {
				out = append(out, cur)
			}
			cur = ""
			continue
		}
		cur += string(r)
	}
	return append(out, cur)
}
