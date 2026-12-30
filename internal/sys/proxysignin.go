package sys

import (
	"slices"
	"strconv"
	"strings"
)

// Sign-in in front of apps (Network › Reverse proxy, Phase 25, owner
// 2026-12-29): one release of oauth2-proxy, pinned here with its checksums,
// is downloaded from GitHub and run as packrat-signin.service. Caddy asks it
// whether a visitor is signed in. A newer one comes with a newer Packrat.
const (
	SigninVersion = "7.15.6"
	// SigninAddr is where it listens: on the NAS itself only.
	SigninPort     = 41800
	SigninDir      = NewtDir
	SigninBin      = SigninDir + "/oauth2-proxy"
	SigninDownload = SigninBin + ".tar.gz"
	// SigninNew is the unpacked program, before it takes SigninBin's place.
	SigninNew      = SigninBin + ".new"
	SigninSumFile  = SigninBin + ".sha256"
	SigninUnit     = "packrat-signin.service"
	SigninUnitFile = "/etc/systemd/system/" + SigninUnit
	// Root only: the settings (nothing secret in them), the client's secret,
	// the key that encrypts the session cookies, and Pocket ID's API key,
	// which only packratd reads. systemd hands the service the first three.
	SigninConfig = SecretsDir + "/proxy-signin.cfg"
	SigninSecret = SecretsDir + "/proxy-signin.secret"
	SigninCookie = SecretsDir + "/proxy-signin.cookie"
	SigninKey    = SecretsDir + "/proxy-signin.key"
	// SigninPage is what someone sees when signing in fails (nothing secret).
	SigninPage = SecretsDir + "/proxy-signin.html"
	// SigninCreds is where systemd puts them for the service.
	SigninCreds = "/run/credentials/" + SigninUnit
)

// SigninAddr is the address Caddy asks.
var SigninAddr = "127.0.0.1:" + strconv.Itoa(SigninPort)

// signinSHA256 is each release file's sha256, as GitHub lists it for the
// release (asset digests).
var signinSHA256 = map[string]string{
	"amd64": "91b3e86d9c2de679a516e6696704e3fd1acf67e8b8f7be77b618f086f72fb1f0",
	"arm64": "3593e50daa517eaa8f8d0966b95786a61a4cdf491694dc9091b8cd32daa85d56",
}

// SigninArch reports whether there's an oauth2-proxy for this architecture.
func SigninArch(arch string) bool { return signinSHA256[arch] != "" }

func signinRelease(arch string) string { return "oauth2-proxy-v" + SigninVersion + ".linux-" + arch }

// SigninURL is the release file for an architecture.
func SigninURL(arch string) string {
	return "https://github.com/oauth2-proxy/oauth2-proxy/releases/download/v" + SigninVersion + "/" + signinRelease(arch) + ".tar.gz"
}

// SigninSum is the checksum file's text.
func SigninSum(arch string) string { return signinSHA256[arch] + "  " + SigninDownload + "\n" }

// SigninFetch is the download.
func SigninFetch(arch string) []string {
	return []string{"curl", "-fsSL", "--proto", "=https", "--create-dirs", "-o", SigninDownload, SigninURL(arch)}
}

// SigninUnpack takes only the program out of the release file.
func SigninUnpack(arch string) []string {
	return []string{"tar", "-xzf", SigninDownload, "-C", SigninDir, "--no-same-owner", "--transform", "s,.*/,,;s/$/.new/", signinRelease(arch) + "/oauth2-proxy"}
}

// SigninRemoveCmds take the service, the program and its secrets away.
var SigninRemoveCmds = [][]string{
	{"systemctl", "disable", "--now", SigninUnit},
	{"rm", "-f", SigninUnitFile},
	{"systemctl", "daemon-reload"},
	{"rm", "-f", SigninConfig, SigninSecret, SigninCookie, SigninKey, SigninPage},
	{"rm", "-f", SigninBin},
}

// SigninUnitText is packrat-signin.service: a user of its own with no
// privileges, that sees the system read-only. It stops when the provider
// doesn't answer as it starts, so it's started again until it does.
func SigninUnitText() string {
	return `# Network > Reverse proxy > Sign-in in front of apps. Written by packratd.
[Unit]
Description=Packrat: sign-in in front of the reverse proxy's apps
After=network-online.target
Wants=network-online.target

[Service]
LoadCredential=config:` + SigninConfig + `
LoadCredential=secret:` + SigninSecret + `
LoadCredential=cookie:` + SigninCookie + `
LoadCredential=error.html:` + SigninPage + `
ExecStart=` + SigninBin + ` --config=` + SigninCreds + `/config
DynamicUser=yes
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

// signinJobCommand: the steps that run in a job's unit; the quick ones are
// signinWrite's, and installing tar beszelJobCommand's.
func signinJobCommand(c []string) bool {
	for arch := range signinSHA256 {
		if slices.Equal(c, SigninFetch(arch)) {
			return true
		}
	}
	return false
}

func signinWrite(name string, args []string) bool {
	c := append([]string{name}, args...)
	ok := append([][]string{
		{"sha256sum", "-c", "--strict", SigninSumFile},
		{"chmod", "0755", SigninNew},
		{"mv", "-f", SigninNew, SigninBin},
		{"rm", "-f", SigninSumFile, SigninDownload},
		{"rm", "-f", SigninKey},
		{"systemctl", "enable", SigninUnit},
		{"systemctl", "restart", SigninUnit},
	}, SigninRemoveCmds...)
	for arch := range signinSHA256 {
		ok = append(ok, SigninUnpack(arch))
	}
	return slices.ContainsFunc(ok, func(x []string) bool { return slices.Equal(c, x) })
}

func signinRead(name string, args []string) bool {
	return name == SigninBin && slices.Equal(args, []string{"--version"}) ||
		name == "systemctl" && slices.Equal(args, []string{"is-active", SigninUnit})
}

// signinFile: the checksum file and the service (the rest is in SecretsDir).
func signinFile(p string) bool { return p == SigninSumFile || p == SigninUnitFile }

// SigninSettings is what the service is told.
type SigninSettings struct {
	Issuer, ClientID string
	// AppClient: tokens the provider gives this client count too ("": none).
	AppClient string
	Hours     int
	// LogoutHost is where signing out may lead: the provider's own page.
	LogoutHost string
}

// SigninConfigText is the service's settings. With no redirect address and
// no cookie domain, each name has its own callback and its own cookie, so
// one service does for names on any domain. The caller checks the values.
func SigninConfigText(s SigninSettings) string {
	q := strconv.Quote
	out := []string{
		"# Network > Reverse proxy > Sign-in in front of apps. Written by packratd.",
		"http_address = " + q(SigninAddr),
		"reverse_proxy = true",
		`trusted_proxy_ips = ["127.0.0.1/32"]`,
		`provider = "oidc"`,
		"oidc_issuer_url = " + q(s.Issuer),
		"client_id = " + q(s.ClientID),
		"client_secret_file = " + q(SigninCreds+"/secret"),
		"cookie_secret_file = " + q(SigninCreds+"/cookie"),
		`cookie_name = "__Host-packrat"`,
		"cookie_expire = " + q(strconv.Itoa(s.Hours)+"h"),
		"cookie_secure = true",
		"cookie_httponly = true",
		`cookie_samesite = "lax"`,
		`code_challenge_method = "S256"`,
		`scope = "openid profile email groups"`,
		`email_domains = ["*"]`,
		"set_xauthrequest = true",
		"skip_provider_button = true",
		`upstreams = ["static://202"]`,
		// Packrat's own page when signing in fails (error.html there); it's
		// given the reason, and shows it only when someone was refused
		"custom_templates_dir = " + q(SigninCreds),
		"show_debug_on_error = true",
	}
	if s.AppClient != "" {
		// a token that's run out is as good as none: 401, not 403
		out = append(out, "skip_jwt_bearer_tokens = true", "bearer_token_login_fallback = true",
			"extra_jwt_issuers = ["+q(s.Issuer+"="+s.AppClient)+"]",
			// tells Caddy which token it took, to take it out (X-Auth-Request-Access-Token)
			"pass_access_token = true")
	}
	if s.LogoutHost != "" {
		out = append(out, "whitelist_domains = ["+q(s.LogoutHost)+"]")
	}
	return strings.Join(out, "\n") + "\n"
}
