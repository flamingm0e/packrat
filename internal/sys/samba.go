package sys

import (
	"path"
	"regexp"
	"strings"
)

// Samba's registry (owner decision 2026-12-05): Cockpit File Sharing keeps
// SMB shares there. Packrat lists it, removes the sections it adopted into
// smb.conf, and on stop managing imports them back from its backup.

var regShare = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.$-]{0,79}$`)

// RegistryBackupPath is where the registry is exported before adopting.
func RegistryBackupPath(stamp string) string { return "/etc/packrat/backup/samba-registry." + stamp }

var regBackup = regexp.MustCompile(`^/etc/packrat/backup/samba-registry\.[0-9]{8}-[0-9]{6}$`)

func sambaRead(args []string) bool {
	return len(args) == 2 && args[0] == "conf" && args[1] == "list"
}

func sambaWrite(args []string) bool {
	switch {
	case len(args) == 3 && args[0] == "conf" && args[1] == "delshare":
		return regShare.MatchString(args[2]) && !strings.EqualFold(args[2], "global")
	case len(args) == 4 && args[0] == "conf" && args[1] == "import":
		return regBackup.MatchString(args[2]) && regShare.MatchString(args[3]) && !strings.EqualFold(args[3], "global")
	}
	return false
}

// ExportsDropIn is an /etc/exports.d/<name>.exports file (not ZFS's own).
func ExportsDropIn(p string) bool {
	return path.Dir(p) == "/etc/exports.d" && strings.HasSuffix(p, ".exports") && path.Base(p) != "zfs.exports" &&
		regShare.MatchString(strings.TrimSuffix(path.Base(p), ".exports")) && !strings.Contains(p, " ")
}

var smbShareName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,79}$`)

// SMBShareName is a share name Packrat creates (letters, digits, _ . -),
// never a special section.
func SMBShareName(s string) bool {
	l := strings.ToLower(s)
	return smbShareName.MatchString(s) && l != "global" && l != "homes" && l != "printers" && l != "ipc$"
}
