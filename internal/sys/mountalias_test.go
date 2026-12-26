package sys

import "testing"

// Image mode: /mnt → /var/mnt. Mount units are named after the resolved
// path, the allowlist takes them for /mnt dirs, and paths read from the
// system map back (Phase 7, the first ISO install).
func TestMountAliases(t *testing.T) {
	SetMountAliases(map[string]string{"/mnt": "/var/mnt", "/srv": "/var/srv", "/media": "/run/media"})
	defer SetMountAliases(nil)
	if got := MountUnit("/mnt/btrfs"); got != "var-mnt-btrfs.mount" {
		t.Errorf("unit: %s", got)
	}
	if err := AllowedWrite("systemctl", []string{"start", "var-mnt-btrfs.mount"}); err != nil {
		t.Errorf("the aliased unit was refused: %v", err)
	}
	if err := AllowedWrite("systemctl", []string{"start", "var-lib-x.mount"}); err == nil {
		t.Error("a unit outside the mount roots was allowed")
	}
	for in, want := range map[string]string{"/var/mnt/fastPool": "/mnt/fastPool", "/var/mnt": "/mnt", "/run/media/usb": "/media/usb", "/var/lib/x": "/var/lib/x", "/var/mntx": "/var/mntx"} {
		if got := ShownMount(in); got != want {
			t.Errorf("ShownMount(%s) = %s, want %s", in, got, want)
		}
	}
	if got := RealMount("/srv/data"); got != "/var/srv/data" {
		t.Errorf("RealMount: %s", got)
	}
	SetMountAliases(nil)
	if MountUnit("/mnt/btrfs") != "mnt-btrfs.mount" || ShownMount("/var/mnt/x") != "/var/mnt/x" {
		t.Error("package mode changed")
	}
}
