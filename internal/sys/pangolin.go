package sys

import (
	"regexp"
	"slices"
	"strings"
)

// Newt is Pangolin's site connector (Network › Services › Pangolin,
// owner 2026-12-16): one release, pinned here with its checksums, is
// downloaded from GitHub and run as packrat-newt.service. A newer Newt
// comes with a newer Packrat.
const (
	NewtVersion = "1.22.2"
	// NewtDir holds the downloaded Newt.
	NewtDir      = "/usr/local/libexec/packrat"
	NewtBin      = NewtDir + "/newt"
	NewtDownload = NewtBin + ".download"
	// NewtSumFile is the checksum sha256sum -c checks the download
	// against, written beside it.
	NewtSumFile  = NewtBin + ".sha256"
	NewtUnit     = "packrat-newt.service"
	NewtUnitFile = "/etc/systemd/system/" + NewtUnit
	// NewtEnvFile holds the site's endpoint, ID and secret (root only);
	// systemd hands them to Newt.
	NewtEnvFile = SecretsDir + "/pangolin.env"
	// PangolinKeyFile is the organization API key (root only).
	PangolinKeyFile = SecretsDir + "/pangolin-api.key"
	// NewtHealthFile is there while Newt's tunnel is up (Newt writes it
	// when its pings get through and removes it when they stop).
	NewtHealthFile = "/run/packrat-newt/healthy"
	// NewtStateDir is the service's own state (Newt saves its settings
	// there); systemd keeps it root only.
	NewtStateDir = "/var/lib/private/packrat-newt"
)

// newtSHA256 is each release file's sha256, as GitHub lists it for the
// release (asset digests).
var newtSHA256 = map[string]string{
	"amd64": "334b44de3c1de86e00317e913c5341c800bb68ff58de91b4cd0f3e732be83b18",
	"arm64": "0213e092b9f9f1df5efd3390a94df3911b5fe987d019ac77a88e0e2aaed9b35c",
}

// NewtArch reports whether there's a Newt for this architecture (GOARCH).
func NewtArch(arch string) bool { return newtSHA256[arch] != "" }

// NewtURL is the release file for an architecture.
func NewtURL(arch string) string {
	return "https://github.com/fosrl/newt/releases/download/" + NewtVersion + "/newt_linux_" + arch
}

// NewtSum is the checksum file's text: the release file's sha256 and the
// download's path.
func NewtSum(arch string) string { return newtSHA256[arch] + "  " + NewtDownload + "\n" }

// NewtFetch is the download.
func NewtFetch(arch string) []string {
	return []string{"curl", "-fsSL", "--proto", "=https", "--create-dirs", "-o", NewtDownload, NewtURL(arch)}
}

// NewtUnitText is packrat-newt.service. Newt runs as a user of its own
// with no privileges (its WireGuard runs inside the process, so it needs
// no network interface), sees the system read-only, and can't replace
// itself (Pangolin's auto-update fails: Packrat updates it).
func NewtUnitText() string {
	return `# Network > Services > Pangolin: Newt, this NAS's Pangolin site. Written by packratd.
[Unit]
Description=Packrat: Newt, this NAS's Pangolin site
After=network-online.target
Wants=network-online.target

[Service]
EnvironmentFile=` + NewtEnvFile + `
Environment=CONFIG_FILE=/var/lib/packrat-newt/config.json HEALTH_FILE=` + NewtHealthFile + ` DISABLE_SSH=true
ExecStart=` + NewtBin + `
DynamicUser=yes
StateDirectory=packrat-newt
RuntimeDirectory=packrat-newt
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
NoNewPrivileges=yes
CapabilityBoundingSet=
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
`
}

// NewtDirCmd makes NewtDir open to Newt's own user (curl --create-dirs
// would make it 0750, root's only, and the service couldn't start).
var NewtDirCmd = []string{"install", "-d", "-m", "0755", NewtDir}

// NewtLogArgs: the service's log, as the panel shows it.
var NewtLogArgs = NewtLogFor(NewtUnit)

// NewtLogFor is a Newt service's log: Packrat's, or one set up outside
// Packrat (OtherNewtUnit).
func NewtLogFor(unit string) []string {
	return []string{"-u", unit, "-o", "short-iso", "--no-pager", "-n", "200"}
}

var otherUnitName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@._:\\-]{0,120}\.service$`)

// OtherNewtUnit: a service, not Packrat's own, whose name says newt or
// pangolin: Packrat may read its log, restart it, and stop it when it
// takes the site over. A Newt service with another name is shown, but
// left to the owner.
func OtherNewtUnit(u string) bool {
	l := strings.ToLower(u)
	return u != NewtUnit && otherUnitName.MatchString(u) && (strings.Contains(l, "newt") || strings.Contains(l, "pangolin"))
}

// newtJobCommand: the steps of installing or updating Newt, run in a
// job's units.
func newtJobCommand(c []string) bool {
	for arch := range newtSHA256 {
		if slices.Equal(c, NewtFetch(arch)) {
			return true
		}
	}
	return slices.Equal(c, []string{"sha256sum", "-c", "--strict", NewtSumFile}) || newtWrite(c[0], c[1:])
}

// newtWrite: putting the checked download in place, the service, and
// taking it all away again.
func newtWrite(name string, args []string) bool {
	c := append([]string{name}, args...)
	switch {
	case slices.Equal(c, NewtDirCmd),
		slices.Equal(c, []string{"chmod", "0755", NewtDownload}),
		slices.Equal(c, []string{"mv", "-f", NewtDownload, NewtBin}),
		slices.Equal(c, []string{"systemctl", "daemon-reload"}),
		slices.Equal(c, []string{"systemctl", "enable", NewtUnit}),
		slices.Equal(c, []string{"systemctl", "restart", NewtUnit}),
		slices.Equal(c, []string{"systemctl", "disable", "--now", NewtUnit}),
		slices.Equal(c, []string{"rm", "-rf", NewtStateDir}):
		return true
	}
	// a Newt set up outside Packrat: restart it, or stop it for good when
	// Packrat takes its site over
	if name == "systemctl" && (len(args) == 2 && args[0] == "restart" || len(args) == 3 && args[0] == "disable" && args[1] == "--now") && OtherNewtUnit(args[len(args)-1]) {
		return true
	}
	if u, ok := clearsFailed(name, args); ok {
		return OtherNewtUnit(u)
	}
	if name == "rm" && len(args) == 2 && args[0] == "-f" {
		switch args[1] {
		case NewtBin, NewtDownload, NewtSumFile, NewtUnitFile, NewtEnvFile, PangolinKeyFile:
			return true
		}
	}
	return false
}

func newtRead(name string, args []string) bool {
	return name == NewtBin && slices.Equal(args, []string{"--version"}) ||
		name == "systemctl" && slices.Equal(args, []string{"is-active", NewtUnit}) ||
		name == "systemctl" && slices.Equal(args, ServicesArgs) ||
		name == "journalctl" && slices.Equal(args, NewtLogArgs) ||
		name == "journalctl" && len(args) == 7 && OtherNewtUnit(args[1]) && slices.Equal(args, NewtLogFor(args[1]))
}

// newtFile: the checksum file and the service's unit.
func newtFile(p string) bool { return p == NewtSumFile || p == NewtUnitFile }

// PangolinEnv is the env file systemd hands Newt: the site's endpoint,
// ID and secret. Values with anything but plain characters are refused
// by the caller (PangolinValue).
func PangolinEnv(endpoint, id, secret string) string {
	return "# Network > Services > Pangolin: this NAS's site. Written by packratd; root only.\nPANGOLIN_ENDPOINT=" + endpoint + "\nNEWT_ID=" + id + "\nNEWT_SECRET=" + secret + "\n"
}

// PangolinValue: a Newt ID or secret: letters and digits only (Pangolin
// makes them so), so they can't break the env file.
func PangolinValue(s string) bool {
	if len(s) < 8 || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// PangolinEndpoint: an https address with a host and, maybe, a port:
// the Pangolin server's dashboard (Newt's endpoint), or the API's.
func PangolinEndpoint(s string, path bool) bool {
	rest, ok := strings.CutPrefix(s, "https://")
	if !ok || len(s) > 200 {
		return false
	}
	host, p, _ := strings.Cut(rest, "/")
	if p != "" && !path {
		return false
	}
	if h, port, ok := strings.Cut(host, ":"); ok {
		host = h
		if port == "" || len(port) > 5 || strings.Trim(port, "0123456789") != "" {
			return false
		}
	}
	return Hostname(strings.ToLower(host)) && strings.Contains(host, ".") && !strings.ContainsAny(p, " \t\r\n\"'\\")
}
