package sys

import "testing"

func TestRecoverySource(t *testing.T) {
	uuid := "aaaaaaaa:bbbbbbbb:cccccccc:dddddddd"
	mnt, _ := RecoveryMountCmd("ext4", "11111111-2222-3333-4444-555555555555")
	for _, c := range [][]string{RecoveryZFSImport("123", false), RecoveryZFSImport("123", true), {"zpool", "export", RecoveryPool},
		append(RecoveryAssemble(uuid), "/dev/disk/by-id/ata-X-part1"), {"mdadm", "--stop", RecoveryArray}, mnt, {"umount", RecoveryMount}} {
		if err := Allowed(c[0], c[1:]); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	rw := RecoveryZFSImport("123", true)
	rw[5] = "readonly=off"
	for _, c := range [][]string{rw, {"zpool", "export", "tank"}, {"zpool", "import", "-f", "123", RecoveryPool}, {"mdadm", "--stop", "/dev/md/raid1"},
		append(RecoveryAssemble(uuid), "/dev/sda1"), {"umount", "/mnt/tank"}, {"mount", "-o", "rw", "-t", "ext4", mnt[5], RecoveryMount}} {
		if Allowed(c[0], c[1:]) == nil {
			t.Errorf("allowed in read-only mode: %v", c)
		}
	}
}
