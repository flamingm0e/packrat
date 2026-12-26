package sys

import (
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Beszel's agent (System › Monitoring › Beszel agent, Phase 19, owner
// 2026-12-26): one release, pinned here with its checksums, is downloaded
// from GitHub and run as packrat-beszel-agent.service. It reports to the
// owner's Beszel hub. A newer agent comes with a newer Packrat.
const (
	BeszelVersion = "0.21.2"
	// BeszelDir holds the agent (Newt's folder too).
	BeszelDir      = NewtDir
	BeszelBin      = BeszelDir + "/beszel-agent"
	BeszelDownload = BeszelBin + ".tar.gz"
	// BeszelNew is the unpacked program, before it takes BeszelBin's place.
	BeszelNew = BeszelBin + ".new"
	// BeszelSumFile is the checksum sha256sum -c checks the download
	// against, written beside it.
	BeszelSumFile  = BeszelBin + ".sha256"
	BeszelUnit     = "packrat-beszel-agent.service"
	BeszelUnitFile = "/etc/systemd/system/" + BeszelUnit
	// BeszelEnvFile holds the hub's address, its key, the token and the
	// pools to report (root only); systemd hands them to the agent.
	BeszelEnvFile = SecretsDir + "/beszel.env"
	// BeszelStateDir is the service's own state: the agent's fingerprint,
	// which tells the hub which system it is. systemd reaches it through
	// the link BeszelStateLink.
	BeszelStateDir    = "/var/lib/private/packrat-beszel-agent"
	BeszelStateLink   = "/var/lib/packrat-beszel-agent"
	BeszelFingerprint = BeszelStateDir + "/fingerprint"
)

// beszelSHA256 is each release file's sha256, as GitHub lists it for the
// release (asset digests).
var beszelSHA256 = map[string]string{
	"amd64": "0359a4c3b9d800ba865b2be4081c7f0df8ba29a8c5c0ac76e72f490f28496909",
	"arm64": "4f5dcea27c3f9e2ba30218e7d7039f4df548ded1c470df9eefe00975722aad13",
}

// BeszelArch reports whether there's an agent for this architecture (GOARCH).
func BeszelArch(arch string) bool { return beszelSHA256[arch] != "" }

// BeszelURL is the release file for an architecture.
func BeszelURL(arch string) string {
	return "https://github.com/henrygd/beszel/releases/download/v" + BeszelVersion + "/beszel-agent_linux_" + arch + ".tar.gz"
}

// BeszelSum is the checksum file's text.
func BeszelSum(arch string) string { return beszelSHA256[arch] + "  " + BeszelDownload + "\n" }

// BeszelFetch is the download.
func BeszelFetch(arch string) []string {
	return []string{"curl", "-fsSL", "--proto", "=https", "--create-dirs", "-o", BeszelDownload, BeszelURL(arch)}
}

// The steps between the download and the service.
var (
	BeszelDirCmd = NewtDirCmd
	// BeszelUnpackCmd takes only the program out of the release file.
	BeszelUnpackCmd = []string{"tar", "-xzf", BeszelDownload, "-C", BeszelDir, "--no-same-owner", "--transform", "s/$/.new/", "beszel-agent"}
	// The state folder, made before the service first runs so that it can
	// hold the fingerprint. systemd wants its parent root only.
	BeszelPrivateCmd = []string{"install", "-d", "-m", "0700", "/var/lib/private"}
	BeszelStateCmd   = []string{"install", "-d", "-m", "0755", BeszelStateDir}
	// BeszelLogArgs: the service's log, as the panel shows it.
	BeszelLogArgs = BeszelLogFor(BeszelUnit)
	// BeszelRemoveCmds takes the service, the agent and all it kept away.
	BeszelRemoveCmds = [][]string{
		{"rm", "-f", BeszelEnvFile}, {"rm", "-f", BeszelBin}, {"rm", "-rf", BeszelStateDir}, {"rm", "-f", BeszelStateLink},
	}
)

// BeszelLogFor is an agent's log: Packrat's, or one set up outside Packrat
// (OtherBeszelUnit).
func BeszelLogFor(unit string) []string {
	return []string{"-u", unit, "-o", "short-iso", "--no-pager", "-n", "200"}
}

// OtherBeszelUnit: a service, not Packrat's own, whose name says beszel:
// Packrat may read its log, and stop it when it takes the agent over. An
// agent whose service has another name is shown, but left to the owner.
func OtherBeszelUnit(u string) bool {
	return u != BeszelUnit && otherUnitName.MatchString(u) && strings.Contains(strings.ToLower(u), "beszel")
}

// BeszelUpdateTimer is the timer Beszel's install script makes for a
// service, which updates its agent and restarts it.
func BeszelUpdateTimer(unit string) string {
	return strings.TrimSuffix(unit, ".service") + "-update.timer"
}

// BeszelFingerprintText: what an agent saved as its fingerprint.
func BeszelFingerprintText(s string) bool { return beszelToken.MatchString(s) }

// BeszelUnitText is packrat-beszel-agent.service. The agent runs as a user
// of its own with no privileges and sees the system read-only. Of the
// devices it gets only /dev/zfs, which any user may ask for the pools'
// sizes: without the disks it can't wake them (SMART stays in Packrat).
// Its SSH server is off, so it opens no port, and it doesn't look for the
// system's updates (Packrat does). containers: with Docker's socket,
// through its group.
func BeszelUnitText(containers bool) string {
	docker := "# Docker is off for the agent (Show containers in Beszel).\nEnvironment=DOCKER_HOST=\n"
	if containers {
		docker = "# Show containers in Beszel: Docker's socket, which is as good as root.\nSupplementaryGroups=docker\n"
	}
	return `# System > Monitoring > Beszel agent. Written by packratd.
[Unit]
Description=Packrat: the Beszel agent
After=network-online.target local-fs.target zfs-mount.service docker.service
Wants=network-online.target

[Service]
EnvironmentFile=` + BeszelEnvFile + `
Environment=DATA_DIR=` + BeszelStateLink + ` DISABLE_SSH=true PACKAGE_UPDATES_INTERVAL=0
` + docker + `ExecStart=` + BeszelBin + `
DynamicUser=yes
StateDirectory=packrat-beszel-agent
ProtectSystem=strict
ProtectHome=read-only
PrivateTmp=yes
PrivateDevices=yes
BindPaths=-/dev/zfs
DeviceAllow=/dev/zfs rw
NoNewPrivileges=yes
CapabilityBoundingSet=
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
`
}

// beszelJobCommand: the steps of installing or updating the agent that run
// in a job's unit; the quick ones are beszelWrite's.
func beszelJobCommand(c []string) bool {
	for arch := range beszelSHA256 {
		if slices.Equal(c, BeszelFetch(arch)) {
			return true
		}
	}
	return slices.Equal(c, TarInstallCmd)
}

// beszelWrite: putting the checked download in place, the service, and
// taking it all away again.
func beszelWrite(name string, args []string) bool {
	c := append([]string{name}, args...)
	// an agent set up outside Packrat: stopped for good when Packrat takes it
	// over (its update timer: allow.go takes any timer)
	if name == "systemctl" && len(args) == 3 && args[0] == "disable" && args[1] == "--now" && OtherBeszelUnit(args[2]) {
		return true
	}
	if u, ok := clearsFailed(name, args); ok {
		return OtherBeszelUnit(u)
	}
	for _, ok := range append([][]string{BeszelDirCmd, BeszelPrivateCmd, BeszelStateCmd,
		{"sha256sum", "-c", "--strict", BeszelSumFile},
		BeszelUnpackCmd,
		{"chmod", "0755", BeszelNew},
		{"mv", "-f", BeszelNew, BeszelBin},
		{"rm", "-f", BeszelSumFile, BeszelDownload},
		{"rm", "-f", BeszelUnitFile},
		{"systemctl", "daemon-reload"},
		{"systemctl", "enable", BeszelUnit},
		{"systemctl", "restart", BeszelUnit},
		{"systemctl", "try-restart", BeszelUnit},
		{"systemctl", "disable", "--now", BeszelUnit}}, BeszelRemoveCmds...) {
		if slices.Equal(c, ok) {
			return true
		}
	}
	return false
}

func beszelRead(name string, args []string) bool {
	return name == BeszelBin && slices.Equal(args, []string{"--version"}) ||
		name == "systemctl" && slices.Equal(args, []string{"is-active", BeszelUnit}) ||
		name == "journalctl" && slices.Equal(args, BeszelLogArgs) ||
		name == "journalctl" && len(args) == 7 && OtherBeszelUnit(args[1]) && slices.Equal(args, BeszelLogFor(args[1]))
}

// beszelFile: the checksum file, the service's unit and the fingerprint.
func beszelFile(p string) bool {
	return p == BeszelSumFile || p == BeszelUnitFile || p == BeszelFingerprint
}

// BeszelSettings is what the env file says.
type BeszelSettings struct {
	Hub, Key, Token string
	// Filesystems is EXTRA_FILESYSTEMS: the pools to report, each
	// path__name (BeszelFilesystem), with commas between.
	Filesystems string
}

// BeszelEnv is the env file systemd hands the agent. The caller checks the
// values (BeszelHub, BeszelKey, BeszelToken, BeszelFilesystem), so none can
// break out of its quotes.
func BeszelEnv(s BeszelSettings) string {
	return "# System > Monitoring > Beszel agent. Written by packratd; root only.\nHUB_URL=\"" + s.Hub + "\"\nKEY=\"" + s.Key + "\"\nTOKEN=\"" + s.Token +
		"\"\nEXTRA_FILESYSTEMS=\"" + s.Filesystems + "\"\n"
}

// ParseBeszelEnv reads BeszelEnv's text back.
func ParseBeszelEnv(text string) BeszelSettings {
	var s BeszelSettings
	for _, l := range strings.Split(text, "\n") {
		k, v, _ := strings.Cut(l, "=")
		v = strings.TrimSuffix(strings.TrimPrefix(v, `"`), `"`)
		switch k {
		case "HUB_URL":
			s.Hub = v
		case "KEY":
			s.Key = v
		case "TOKEN":
			s.Token = v
		case "EXTRA_FILESYSTEMS":
			s.Filesystems = v
		}
	}
	return s
}

var (
	beszelKey   = regexp.MustCompile(`^ssh-ed25519 [A-Za-z0-9+/]{43,100}={0,2}$`)
	beszelToken = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)
	beszelPath  = regexp.MustCompile(`^/[A-Za-z0-9._~%&+/-]*$`)
)

// BeszelKey: the hub's public key, as Add system shows it.
func BeszelKey(s string) bool { return beszelKey.MatchString(s) }

// BeszelToken: a system's token, or a universal one.
func BeszelToken(s string) bool { return beszelToken.MatchString(s) }

// BeszelHub: the hub's address: http or https, a host, maybe a port and a
// path (behind a reverse proxy).
func BeszelHub(s string) bool {
	u, err := url.Parse(s)
	if err != nil || len(s) > 200 || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.HasSuffix(s, "#") {
		return false
	}
	if u.Path != "" && !beszelPath.MatchString(u.Path) || strings.HasSuffix(u.Host, ":") {
		return false
	}
	h := u.Hostname()
	return net.ParseIP(h) != nil || Hostname(strings.ToLower(h))
}

// BeszelFilesystem is one of EXTRA_FILESYSTEMS: a mounted folder, and the
// name Beszel shows it by. Not ok: the agent's list can't say this path (a
// comma or two underscores in it), so it can't report the pool.
func BeszelFilesystem(path, name string) (string, bool) {
	plain := func(s string) bool {
		return s != "" && s == strings.TrimSpace(s) && !strings.ContainsAny(s, ",\"\\$`") && !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f })
	}
	if !strings.HasPrefix(path, "/") || !plain(path) || strings.Contains(path, "__") {
		return "", false
	}
	if !plain(name) {
		return path, true
	}
	return path + "__" + name, true
}
