package sys

import "testing"

func TestUpdateShapes(t *testing.T) {
	reads := [][]string{
		{"dnf", "-q", "check-update"},
		{"dnf", "-q", "check-update", "--refresh"},
		{"dnf", "-q", "updateinfo", "list", "--updates"},
		{"dnf", "history", "list"},
		{"dnf", "needs-restarting", "-r"},
		{"rpm", "-qa", "--qf", RPMQueryFormat},
	}
	for _, c := range reads {
		if err := Allowed(c[0], c[1:]); err != nil {
			t.Errorf("read %v: %v", c, err)
		}
	}
	unit := JobUnit(7, "upgrade")
	writes := [][]string{
		{"systemctl", "reboot"},
		{"systemctl", "poweroff"},
		append([]string{"systemd-run"}, JobUnitArgs(unit, "Packrat job 7: upgrade · system", UpgradeCmd(false))...),
		append([]string{"systemd-run"}, JobUnitArgs(unit, "Packrat job 7: upgrade · system", UpgradeCmd(true))...),
		append([]string{"systemd-run"}, JobUnitArgsPrivate(JobUnit(7, "backup"), "Packrat job 7: backup · system", EtcBackupCmd(EtcBackupFile("20261205-141000")))...),
	}
	for _, c := range writes {
		if err := AllowedWrite(c[0], c[1:]); err != nil {
			t.Errorf("write %v: %v", c, err)
		}
		if Allowed(c[0], c[1:]) == nil {
			t.Errorf("%v must not be allowed in read-only mode", c)
		}
	}
	bad := [][]string{
		{"dnf", "upgrade", "-y"},
		{"dnf", "-q", "check-update", "--refresh", "--setopt=x"},
		{"dnf", "history", "undo", "41"},
		{"dnf", "remove", "-y", "zfs"},
		{"rpm", "-e", "zfs"},
		{"rpm", "-qa"},
		{"systemctl", "halt"},
		{"systemctl", "poweroff", "--force"},
		{"systemctl", "reboot", "--force"},
		append([]string{"systemd-run"}, JobUnitArgs(unit, "Packrat job 7: x", []string{"dnf", "upgrade", "-y", "--refresh", "--allowerasing"})...),
		append([]string{"systemd-run"}, JobUnitArgs(unit, "Packrat job 7: x", []string{"dnf", "remove", "-y", "zfs"})...),
		append([]string{"systemd-run"}, JobUnitArgs(unit, "Packrat job 7: x", EtcBackupCmd("/tmp/etc.tar.gz"))...),
		append([]string{"systemd-run"}, JobUnitArgs(unit, "Packrat job 7: x", EtcBackupCmd("/etc/packrat/backup/../../shadow.tar.gz"))...),
		append([]string{"systemd-run"}, JobUnitArgs(unit, "Packrat job 7: x", []string{"tar", "-xzf", EtcBackupFile("20261205-141000"), "-C", "/", "etc", "x"})...),
		append([]string{"systemd-run"}, JobUnitArgs(unit, "Packrat job 7: x", []string{"tar", "-czf", EtcBackupFile("20261205-141000"), "--exclude=etc/packrat/backup", "-C", "/", "root"})...),
	}
	for _, c := range bad {
		if AllowedWrite(c[0], c[1:]) == nil || Allowed(c[0], c[1:]) == nil {
			t.Errorf("%v should be refused", c)
		}
	}
}
