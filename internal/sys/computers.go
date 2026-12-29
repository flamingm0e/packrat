package sys

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The restic server other computers back up to (Phase 24, part 2): rclone
// serve restic, append-only, as a user of its own that owns nothing but the
// computers' datasets. Q78's checks are in the roadmap.
const (
	ComputersUser = "packrat-computers"
	// ComputersDir is where the dataset is mounted: apart from its pool, so
	// that a share on the pool can't show it.
	ComputersDir      = "/var/lib/packrat-computers"
	ComputersUnit     = "packrat-computers.service"
	ComputersUnitFile = "/etc/systemd/system/" + ComputersUnit
	// ComputersPasswords is the server's password file: root and its own
	// group. The server reads it again when it changes.
	ComputersPasswords = "/etc/packrat/computers.htpasswd"
	// ComputersCert and ComputersKey are the server's own certificate, not
	// the web UI's: rclone never holds that one's key.
	ComputersCert = "/etc/packrat/tls/computers.crt"
	ComputersKey  = SecretsDir + "/computers.key"
)

var computerName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// ComputerName is a computer's name: its login, and its dataset's.
func ComputerName(s string) bool { return computerName.MatchString(s) }

func computersParent(ds string) bool {
	p := strings.Split(ds, "/")
	return len(p) == 2 && DatasetName(ds) && p[1] != CopiesParent
}

func computerDataset(ds string) bool {
	return computersParent(path.Dir(ds)) && ComputerName(path.Base(ds))
}

// ComputersPort is a port the server may listen on.
func ComputersPort(p int) bool { return p >= 1024 && p <= 65535 }

// ComputersUseradd makes the server's user: no password, home or shell.
var ComputersUseradd = []string{"useradd", "--system", "--no-create-home", "--home-dir", "/", "--shell", "/usr/sbin/nologin", ComputersUser}

// ComputersCreate makes the dataset that holds every computer's.
func ComputersCreate(ds string) []string {
	return []string{"zfs", "create", "-o", "mountpoint=" + ComputersDir, "-o", "setuid=off", "-o", "exec=off", "-o", "devices=off", ds}
}

// ComputersOwn: the server may pass through the folder, but write only in
// a computer's own (so nothing lands on the system disk when a dataset
// isn't mounted).
var ComputersOwn = [][]string{{"chown", "root:" + ComputersUser, ComputersDir}, {"chmod", "750", ComputersDir}}

// ComputerCreate makes a computer's dataset, with its space.
func ComputerCreate(ds, space string) []string {
	return []string{"zfs", "create", "-o", "quota=" + space, ds}
}

// ComputerOwn gives a computer's folder to the server.
func ComputerOwn(name string) [][]string {
	d := ComputersDir + "/" + name
	return [][]string{{"chown", "-R", ComputersUser + ":" + ComputersUser, d}, {"chmod", "700", d}}
}

// ComputersUnitText is the service. certs: the certificate and key files,
// which systemd hands to the server (only root can read them). Without
// --cache-objects=false the server goes on believing in the files of a
// computer that was removed, and refuses it when it's added again.
func ComputersUnitText(port int, cert, key string) string {
	return `# Backups > Other computers. Written by packratd.
[Unit]
Description=Packrat: other computers' backups (restic server)
After=network-online.target local-fs.target zfs-mount.service
Wants=network-online.target
ConditionPathIsMountPoint=` + ComputersDir + `

[Service]
User=` + ComputersUser + `
Group=` + ComputersUser + `
LoadCredential=cert:` + cert + `
LoadCredential=key:` + key + `
Environment=RCLONE_CONFIG=/dev/null
ExecStart=/usr/bin/rclone serve restic --addr :` + strconv.Itoa(port) + ` --cert ${CREDENTIALS_DIRECTORY}/cert --key ${CREDENTIALS_DIRECTORY}/key --htpasswd ` + ComputersPasswords + ` --private-repos --append-only --cache-objects=false ` + ComputersDir + `
UMask=0077
ProtectSystem=strict
ReadWritePaths=` + ComputersDir + `
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictNamespaces=yes
LockPersonality=yes
NoNewPrivileges=yes
CapabilityBoundingSet=
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
Restart=on-failure
RestartSec=5
SuccessExitStatus=143

[Install]
WantedBy=multi-user.target
`
}

// ComputersLogArgs are the server's last lines, for when it doesn't start.
var ComputersLogArgs = []string{"-u", ComputersUnit, "-o", "cat", "--no-pager", "-n", "20"}

func computersWrite(name string, args []string) bool {
	c := append([]string{name}, args...)
	for _, ok := range append([][]string{ComputersUseradd,
		{"systemctl", "daemon-reload"},
		{"systemctl", "enable", ComputersUnit},
		{"systemctl", "restart", ComputersUnit},
		{"systemctl", "disable", "--now", ComputersUnit},
		{"systemctl", "reset-failed", ComputersUnit},
		{"rm", "-f", ComputersUnitFile}}, ComputersOwn...) {
		if slices.Equal(c, ok) {
			return true
		}
	}
	if len(args) == 0 {
		return false
	}
	last := args[len(args)-1]
	switch name {
	case "zfs":
		if args[0] == "mount" {
			return len(args) == 2 && (computersParent(last) || computerDataset(last))
		}
		if args[0] != "create" {
			return false
		}
		if computersParent(last) && slices.Equal(c, ComputersCreate(last)) {
			return true
		}
		if len(args) == 4 && computerDataset(last) {
			q, ok := strings.CutPrefix(args[2], "quota=")
			return ok && sizeVal.MatchString(q) && slices.Equal(c, ComputerCreate(last, q))
		}
	case "chown", "chmod":
		if n, ok := strings.CutPrefix(last, ComputersDir+"/"); ok && ComputerName(n) {
			own := ComputerOwn(n)
			return slices.Equal(c, own[0]) || slices.Equal(c, own[1])
		}
	}
	return false
}

func computersRead(name string, args []string) bool {
	return name == "systemctl" && slices.Equal(args, []string{"is-active", ComputersUnit}) ||
		name == "journalctl" && slices.Equal(args, ComputersLogArgs) ||
		name == "getent" && slices.Equal(args, []string{"passwd", ComputersUser}) ||
		name == "ss" && (slices.Equal(args, []string{"-Hltnp"}) || slices.Equal(args, []string{"-Htn", "state", "established"}))
}

func computersFile(p string) bool {
	return p == ComputersUnitFile || p == ComputersPasswords || p == ComputersCert
}
