// Package proxy is Network › Reverse proxy (Phase 10, owner 2026-12-12;
// design NetworkVLANProxy.dc.html): Caddy, from the distribution's
// repositories, serving friendly names for apps on ports 80 and 443 with
// certificates it keeps up to date: public ones from Let's Encrypt, or
// home-only ones from its own authority. Names proved with DNS get their
// certificates from packratd itself (acme.go).
//
// It's off until turned on, and it's never turned on while another
// program holds port 80 or 443 (Nginx Proxy Manager in a container, say):
// Packrat names that program instead.
package proxy

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/dnsapi"
	"packrat/internal/jobs"
	"packrat/internal/platform"
	"packrat/internal/steps"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// ErrInput is a request that can't be done as asked.
var ErrInput = errors.New("invalid request")

// ErrStale: what's planned changed since the plan was reviewed (409
// plan_changed): plan it again and show the new plan.
var ErrStale = errors.New("review the new plan and apply again")

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// Host runs commands and reads and writes files.
type Host interface {
	steps.Host
	sys.Runner
}

// App is somewhere a name can go: a stack's published port, or Packrat.
type App struct {
	Label string `json:"label"` // jellyfin (media) · 8096
	To    string `json:"to"`    // 127.0.0.1:8096, https://127.0.0.1:8484
	Stack string `json:"stack,omitempty"`
	// docker: a container publishes it, beyond the NAS itself
	docker bool
}

// Holder is a program holding port 80 or 443.
type Holder struct {
	Port    int    `json:"port"`
	Program string `json:"program,omitempty"` // from ss: nginx, docker-proxy, …
	Service string `json:"service,omitempty"` // a container's service
	Stack   string `json:"stack,omitempty"`   // and its stack
}

// Manager reads and changes the reverse proxy.
type Manager struct {
	mu       sync.Mutex
	Host     Host
	Platform platform.Info
	Store    *config.Store
	Jobs     *jobs.Runner
	Now      func() time.Time
	// FirewallZone is firewalld's default zone while it runs ("": not
	// running): http and https are allowed there.
	FirewallZone func(ctx context.Context) string
	// Containers lists the stacks' published web ports, and which
	// container publishes ports 80 and 443 (Docker may publish them
	// without a program listening: no userland proxy). One call, since
	// each asks Docker for every container.
	Containers func(ctx context.Context) ([]App, []Holder)
	// Probe says whether an address answers "http" or "https" ("":
	// neither), so the apps offered start with what they really serve.
	// nil: Containers' guess from the port number stays.
	Probe func(ctx context.Context, addr string) string
	// SelfPort is Packrat's own port (its web UI), offered as an app.
	SelfPort int
	// Arch is this system's architecture (GOARCH), for oauth2-proxy.
	Arch string
	// IDHTTP reaches the sign-in provider. It follows no redirects, so
	// Pocket ID's API key goes nowhere else.
	IDHTTP dnsapi.Doer

	// Names proved with DNS (acme.go): HTTP reaches the DNS providers,
	// ACME is Let's Encrypt's directory ("": the real one) and ACMEHTTP
	// reaches it; KV keeps each name's last attempt; Managing says
	// whether Packrat may change the system; Propagated waits for a TXT
	// record to show (nil: asks the name's own servers).
	HTTP       dnsapi.Doer
	ACME       string
	ACMEHTTP   *http.Client
	KV         KV
	Managing   func() bool
	Propagated func(ctx context.Context, fqdn, value string) error

	certMu   sync.Mutex // one certificate at a time
	stateMu  sync.Mutex
	issuing  map[string]bool
	wanted   map[string]bool // names asked for (Kick), until the renewer looks
	wake     chan struct{}
	wakeOnce sync.Once

	// signin.go, under stateMu: whether the provider answers, and the
	// installed oauth2-proxy (read again when its file changes)
	idAnswer    *answered
	signinVer   string
	signinVerAt time.Time
	signinTried bool // refreshSignin's, under mu
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// Status is GET /api/v1/proxy.
type Status struct {
	listenerErr error
	openPorts   []int // listened on beyond the NAS itself
	allPorts    []int
	Supported   bool     `json:"supported"`
	Installed   bool     `json:"installed"`
	On          bool     `json:"on"`
	Running     bool     `json:"running"`
	Holders     []Holder `json:"holders"` // other programs on 80 or 443
	Routes      []Route  `json:"routes"`
	RootCA      bool     `json:"root_ca"` // Caddy's own authority exists (home-only names)
	// DNS: the provider that proves names (nil: not set up); DDNSProvider:
	// Dynamic DNS's, whose token it can use.
	DNS          *config.ProxyDNS `json:"dns,omitempty"`
	DDNSProvider string           `json:"ddns_provider,omitempty"`
	// DNSLeftovers: TXT records Packrat couldn't remove after proving a
	// name (it tries again hourly, CleanupTries times).
	DNSLeftovers []string `json:"dns_leftovers,omitempty"`
	// Signin: how signing in is set up (nil: it isn't). Callbacks: the
	// addresses to add at Pocket ID, one for each domain; CallbacksEach:
	// one for each name, for providers that take no wildcards.
	Signin        *SigninStatus `json:"signin,omitempty"`
	Callbacks     []string      `json:"callbacks"`
	CallbacksEach []string      `json:"callbacks_each"`
	Apps          []App         `json:"apps"`
	Job           *jobs.Job     `json:"job,omitempty"`
}

// Route is a name with its certificate's state.
type Route struct {
	config.ProxyRoute
	// ValidUntil: the certificate Caddy has for the name (nil: none yet).
	ValidUntil *time.Time `json:"valid_until,omitempty"`
	// Names proved with DNS: Packrat is getting the certificate now, or
	// its last attempt failed (when, and why).
	Issuing   bool       `json:"issuing,omitempty"`
	Tried     *time.Time `json:"tried,omitempty"`
	CertError string     `json:"cert_error,omitempty"`
	// Self: it goes to Packrat, whose own login stays.
	Self bool `json:"self,omitempty"`
	// OpenPort: a port that reaches the app without the sign-in.
	OpenPort *OpenPort `json:"open_port,omitempty"`
}

// The folders Caddy keeps certificates in, by issuer.
var issuers = []string{"acme-v02.api.letsencrypt.org-directory", "acme.zerossl.com-v2-dvsansorg", "local"}

func (m *Manager) certUntil(name string) *time.Time {
	for _, iss := range issuers {
		b, err := m.Host.ReadFile(sys.CaddyData + "/certificates/" + iss + "/" + name + "/" + name + ".crt")
		if err != nil {
			continue
		}
		if blk, _ := pem.Decode(b); blk != nil {
			if c, err := x509.ParseCertificate(blk.Bytes); err == nil {
				t := c.NotAfter
				return &t
			}
		}
	}
	return nil
}

var ssProgram = regexp.MustCompile(`users:\(\("([^"]+)"`)

// listeners reads `ss -Hltnp`: who listens on port 80 or 443.
func listeners(out string) []Holder {
	var hs []Holder
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(l)
		if len(f) < 4 {
			continue
		}
		local := f[3]
		i := strings.LastIndex(local, ":")
		if i < 0 {
			continue
		}
		port, err := strconv.Atoi(local[i+1:])
		if err != nil || (port != 80 && port != 443) {
			continue
		}
		h := Holder{Port: port}
		if mm := ssProgram.FindStringSubmatch(l); mm != nil {
			h.Program = mm[1]
		}
		if !slices.Contains(hs, h) {
			hs = append(hs, h)
		}
	}
	return hs
}

// setSchemes makes each app's To start with https:// when the app answers
// HTTPS, and not when it answers HTTP. One that answers neither keeps the
// guess from its port number.
func (m *Manager) setSchemes(ctx context.Context, apps []App) {
	var wg sync.WaitGroup
	for i := range apps {
		wg.Add(1)
		go func(a *App) {
			defer wg.Done()
			addr := strings.TrimPrefix(a.To, "https://")
			switch m.Probe(ctx, addr) {
			case "https":
				a.To = "https://" + addr
			case "http":
				a.To = addr
			}
		}(&apps[i])
	}
	wg.Wait()
}

// Read reads the proxy's state. Read-only mode too.
func (m *Manager) Read(ctx context.Context) (*Status, error) {
	st, err := m.read(ctx)
	// the apps are only offered while it's on
	if err == nil && st.On && m.Probe != nil {
		own := 0
		if m.SelfPort > 0 {
			own = 1 // Packrat itself, first: known to serve HTTPS
		}
		m.setSchemes(ctx, st.Apps[own:])
	}
	if err == nil && st.Signin != nil {
		st.Signin.Answers, st.Signin.Error = m.answers(st.Signin.Issuer)
	}
	return st, err
}

// read is Read without asking the apps what they serve, which a plan
// doesn't need.
func (m *Manager) read(ctx context.Context) (*Status, error) {
	c, err := m.Store.Proxy()
	if err != nil {
		return nil, err
	}
	st := &Status{Supported: m.Platform.Supported && (m.Platform.Family == platform.FamilyEL || m.Platform.Family == platform.FamilyDebian),
		On: c.On, Holders: []Holder{}, Routes: []Route{}, Apps: []App{}}
	_, err = m.Host.ModTime("/usr/bin/caddy")
	st.Installed = err == nil
	out, _ := m.Host.Run(ctx, "systemctl", "is-active", sys.CaddyUnit)
	st.Running = strings.TrimSpace(string(out)) == "active"
	out, st.listenerErr = m.Host.Run(ctx, "ss", "-Hltnp")
	st.openPorts, st.allPorts = openListeners(string(out))
	var apps []App
	if m.Containers != nil {
		var held []Holder
		apps, held = m.Containers(ctx)
		for i := range apps {
			apps[i].docker = true
		}
		for _, h := range held {
			if h.Port == 80 || h.Port == 443 {
				st.Holders = append(st.Holders, h)
			}
		}
	}
	for _, h := range listeners(string(out)) {
		if c.On && h.Program == "caddy" {
			continue
		}
		if h.Program == "docker-proxy" && slices.ContainsFunc(st.Holders, func(other Holder) bool { return other.Port == h.Port && other.Service != "" }) {
			continue
		}
		st.Holders = append(st.Holders, h)
	}
	for _, r := range c.Routes {
		rt := Route{ProxyRoute: r}
		if r.Cert == "dns" {
			fresh := false
			if fc := m.fileCert(r.Name); fc != nil {
				t := fc.NotAfter
				rt.ValidUntil = &t
				fresh = t.Sub(m.now()) > RenewBefore
			}
			rt.Issuing = m.isIssuing(r.Name)
			if cs := m.certState(r.Name); !cs.Tried.IsZero() {
				t := cs.Tried
				rt.Tried = &t
				// a failure only matters while the certificate is due, or
				// while Caddy hasn't loaded the new one
				if !fresh || cs.Unserved {
					rt.CertError = cs.Error
				}
			}
		} else {
			rt.ValidUntil = m.certUntil(r.Name)
		}
		st.Routes = append(st.Routes, rt)
	}
	st.DNS = c.DNS
	for _, cl := range m.cleanups() {
		st.DNSLeftovers = append(st.DNSLeftovers, cl.FQDN+" at "+providerName(cl.Provider))
	}
	if d, err := m.Store.DDNS(); err == nil && d != nil && (d.Provider == "cloudflare" || d.Provider == "duckdns") {
		st.DDNSProvider = d.Provider
	}
	_, err = m.Host.ReadFile(sys.CaddyRoot)
	st.RootCA = err == nil
	if m.SelfPort > 0 {
		st.Apps = append(st.Apps, App{Label: "Packrat (this web UI) · " + strconv.Itoa(m.SelfPort), To: "https://127.0.0.1:" + strconv.Itoa(m.SelfPort)})
	}
	st.Apps = append(st.Apps, apps...)
	for i, r := range st.Routes {
		st.Routes[i].Self = m.selfUpstream(r.To)
		if !st.Routes[i].Self {
			st.Routes[i].OpenPort = st.openPort(r.To)
		}
	}
	st.Signin = m.signinStatus(ctx, c)
	st.Callbacks, st.CallbacksEach = m.callbacks(c, PocketID), m.callbacks(c, OIDC)
	if m.Jobs != nil {
		if act, err := m.Jobs.Store.Active(); err == nil {
			for _, j := range act {
				if j.Task == "install-caddy" || j.Task == signinTask {
					st.Job = j
				}
			}
		}
	}
	return st, nil
}

// HolderText says who holds the ports, for people.
func HolderText(hs []Holder) string {
	var parts []string
	for _, h := range hs {
		var s string
		switch {
		case h.Service != "" && h.Stack != "":
			s = h.Service + " (a container in the stack " + h.Stack + ")"
		case h.Service != "":
			s = "the container " + h.Service
		case h.Program != "":
			s = h.Program
		default:
			s = "a program"
		}
		s += " on port " + strconv.Itoa(h.Port)
		if !slices.Contains(parts, s) {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, ", ")
}

// Request is a change: on, off, add (a name), set (where one goes, or
// its certificate, or its sign-in) or remove (one); signin (set up who
// signs people in, or change it) or signin-off.
type Request struct {
	Action   string `json:"action"`
	Name     string `json:"name,omitempty"`
	To       string `json:"to,omitempty"`
	Cert     string `json:"cert,omitempty"` // public (the default), dns or home; set: empty keeps it
	Revision string `json:"revision,omitempty"`
	// Signin: add and set: the name's sign-in (left out: set keeps it).
	Signin *Rule `json:"signin,omitempty"`
	// Setup: signin's provider.
	Setup *Setup `json:"setup,omitempty"`
	// KeepPKI: on, from a restore only (never a request): the old NAS's own
	// authority is in /etc/packrat/held, and goes to Caddy before it starts.
	KeepPKI bool `json:"-"`
}

// Plan is a planned change.
type Plan struct {
	Action   string   `json:"action"`
	Commands []string `json:"commands"`
	Notes    []string `json:"notes"`
	Warnings []string `json:"warnings"`
	Revision string   `json:"revision"`
	Pkr      string   `json:"pkr"`
}

var hostName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

// homeOnly: names Let's Encrypt never signs (not public).
func homeOnly(name string) bool {
	for _, s := range []string{".lan", ".local", ".home.arpa", ".internal", ".home", ".localdomain", ".test"} {
		if strings.HasSuffix(name, s) {
			return true
		}
	}
	return false
}

// upstream checks where a name goes: host:port, or https://host:port.
func upstream(to string) (string, bool) {
	to = strings.TrimSpace(to)
	rest, tls := strings.CutPrefix(to, "https://")
	rest = strings.TrimPrefix(rest, "http://")
	i := strings.LastIndex(rest, ":")
	if i <= 0 {
		return "", false
	}
	host, port := rest[:i], rest[i+1:]
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 || strconv.Itoa(p) != port {
		return "", false
	}
	if h, ok := strings.CutPrefix(host, "["); ok {
		a, err := netip.ParseAddr(strings.TrimSuffix(h, "]"))
		if err != nil || !a.Is6() || !strings.HasSuffix(h, "]") {
			return "", false
		}
	} else if _, err := netip.ParseAddr(host); err != nil && !hostName.MatchString(host) && host != "localhost" {
		return "", false
	}
	if tls {
		return "https://" + rest, true
	}
	return rest, true
}

// caddyGlobal is a Caddyfile's global options (its block with no name),
// "" for none. A change to them needs Caddy restarted, not reloaded: a
// reload keeps the listeners it has, so HTTP/3's UDP socket stayed open
// after HTTP/3 was turned off (2026-12-21).
func caddyGlobal(b []byte) string {
	s := string(b)
	i := strings.Index(s, "\n{\n")
	if i < 0 {
		return ""
	}
	j := strings.Index(s[i:], "\n}\n")
	if j < 0 {
		return ""
	}
	return s[i : i+j+3]
}

// Caddyfile is the file Packrat writes: one site block per name. A name
// proved with DNS joins once have says its certificate file is there
// (Caddy won't start with a missing one).
func Caddyfile(c *config.Proxy, have func(name string) bool) string {
	var b strings.Builder
	b.WriteString("# Network > Reverse proxy. Written by Packrat from /etc/packrat/proxy.toml:\n# changes here are replaced. Use the Network page or pkr proxy.\n")
	// HTTP/1.1 and HTTP/2 only (owner, 2026-12-21): browsers' HTTP/3
	// (QUIC) connections to Caddy went stale, and pages stopped loading
	// until Caddy reloaded. Every site shares the one listener.
	// skip_install_trust: for a home-only name Caddy would run sudo to add
	// its root certificate to the system's trusted ones, which its account
	// may not, so sudo mailed root about it at every start. Devices get the
	// certificate from RootCA; the system itself doesn't need it.
	b.WriteString("\n{\n\tskip_install_trust\n\tservers {\n\t\tprotocols h1 h2\n\t}\n}\n")
	if c.Signin != nil && slices.ContainsFunc(c.Routes, func(r config.ProxyRoute) bool { return r.Signin != nil }) {
		b.WriteString(signinSnippets(c.Signin))
	}
	rs := slices.Clone(c.Routes)
	slices.SortFunc(rs, func(a, b config.ProxyRoute) int { return strings.Compare(a.Name, b.Name) })
	for _, r := range rs {
		if r.Cert == "dns" && (have == nil || !have(r.Name)) {
			fmt.Fprintf(&b, "\n# %s: waiting for its certificate\n", r.Name)
			continue
		}
		fmt.Fprintf(&b, "\n%s {\n", r.Name)
		switch r.Cert {
		case "home":
			b.WriteString("\ttls internal\n")
		case "dns":
			fmt.Fprintf(&b, "\ttls %s %s\n", sys.CaddyCertFile(r.Name), sys.CaddyCertFile(r.Name))
		}
		app := "reverse_proxy " + r.To + "\n"
		if strings.HasPrefix(r.To, "https://") {
			// an app's own certificate is self-signed: don't check it
			app = fmt.Sprintf("reverse_proxy %s {\n\ttransport http {\n\t\ttls_insecure_skip_verify\n\t}\n}\n", r.To)
		}
		if r.Signin != nil {
			b.WriteString(protectedSite(c.Signin, r, app))
		} else {
			b.WriteString("\t" + strings.ReplaceAll(strings.TrimRight(app, "\n"), "\n", "\n\t") + "\n")
		}
		b.WriteString("}\n")
	}
	return b.String()
}

type change struct {
	plan        *Plan
	job         []jobs.Step
	task, title string // the job's
	// secrets writes what the job can't show, before it; it gives back
	// what undoes that.
	secrets func(ctx context.Context) (func(), error)
	steps   []steps.Step
	after   []steps.Step // once the change is saved: a removed name's certificate
	// back: what puts Caddy back as it was when saving the change fails
	// after the steps ran, so Caddy and proxy.toml agree (#318)
	back []steps.Step
	save *config.Proxy
}

func (m *Manager) plan(ctx context.Context, q Request) (*change, error) {
	st, err := m.read(ctx)
	if err != nil {
		return nil, err
	}
	if !st.Supported {
		return nil, inputErr("Packrat sets the reverse proxy up on EL10, Fedora and Debian 13 only, for now")
	}
	if st.Job != nil {
		return nil, inputErr("job %d is turning the reverse proxy on: wait for it", st.Job.ID)
	}
	c, err := m.Store.Proxy()
	if err != nil {
		return nil, err
	}
	zone := ""
	if m.FirewallZone != nil {
		zone = m.FirewallZone(ctx)
	}
	ch := &change{plan: &Plan{Action: q.Action, Commands: []string{}, Notes: []string{}, Warnings: []string{}}}
	// ident: what the change is about, beyond the commands it shows: the
	// request as checked, the provider and the name it removes (#298)
	ident := ""
	pl := ch.plan
	next := &config.Proxy{On: c.On, Routes: slices.Clone(c.Routes), DNS: c.DNS, Signin: c.Signin}
	write := func() {
		ch.steps = append(ch.steps, steps.Step{Path: sys.CaddyFile, Data: []byte(Caddyfile(next, m.haveCert))})
	}
	switch q.Action {
	case "on":
		if c.On {
			return nil, inputErr("the reverse proxy is on already")
		}
		if st.listenerErr != nil {
			return nil, fmt.Errorf("checking ports 80 and 443: %w", st.listenerErr)
		}
		if len(st.Holders) > 0 {
			return nil, inputErr("another program uses port 80 or 443: %s. Packrat won't start its proxy beside it: keep using that one, or stop it first", HolderText(st.Holders))
		}
		next.On = true
		if !st.Installed {
			epel := m.Platform.Family == platform.FamilyEL && !m.Platform.Fedora()
			for _, cmd := range sys.CaddyInstallCmds(m.Platform.Family == platform.FamilyDebian, epel) {
				label := "install caddy"
				if slices.Contains(cmd, "epel-release") {
					label = "enable EPEL (Caddy comes from it)"
				}
				ch.job = append(ch.job, jobs.Step{Kind: "unit", Label: label, Cmd: cmd})
			}
		}
		if q.KeepPKI {
			for _, cmd := range sys.CaddyKeepPKI {
				ch.job = append(ch.job, jobs.Step{Kind: "unit", Label: "give Caddy its own authority back", Cmd: cmd})
			}
		}
		// after the install: Debian's package ships its own Caddyfile
		ch.job = append(ch.job, jobs.Step{Kind: "file", Label: "write the Caddyfile", Dir: sys.CaddyFile, New: Caddyfile(next, m.haveCert)},
			jobs.Step{Kind: "run", Label: "start Caddy at boot", Cmd: []string{"systemctl", "enable", sys.CaddyUnit}},
			jobs.Step{Kind: "run", Label: "start Caddy", Cmd: []string{"systemctl", "restart", sys.CaddyUnit}})
		if zone != "" {
			for _, svc := range []string{"http", "https"} {
				ch.job = append(ch.job, jobs.Step{Kind: "run", Label: "allow " + svc, Cmd: []string{"firewall-cmd", "--zone=" + zone, "--add-service=" + svc}},
					jobs.Step{Kind: "run", Label: "allow " + svc + " at boot", Cmd: []string{"firewall-cmd", "--permanent", "--zone=" + zone, "--add-service=" + svc}})
			}
		}
		if c.Signin != nil && sys.SigninArch(m.Arch) {
			ch.job = append(ch.job, m.signinSteps(ctx, c.Signin)...) // it was set up, or restored
		}
		pl.Notes = append(pl.Notes, "Runs as a job. Caddy serves ports 80 and 443; add names for your apps once it's on.")
		if !st.Installed && m.Platform.Family == platform.FamilyEL && !m.Platform.Fedora() {
			pl.Notes = append(pl.Notes, "Caddy comes from EPEL, which Packrat enables if it isn't already.")
		}
		if zone == "" {
			pl.Warnings = append(pl.Warnings, "No firewalld runs: nothing to open on the NAS. If another firewall filters, allow TCP ports 80 and 443 yourself.")
		}
		pl.Pkr = "pkr proxy on"
	case "off":
		if !c.On {
			return nil, inputErr("the reverse proxy is off already")
		}
		next.On = false
		if st.Installed || st.Running {
			ch.steps = append(ch.steps, steps.Step{Cmd: []string{"systemctl", "disable", "--now", sys.CaddyUnit}})
		}
		if st.Installed || st.Running {
			ch.back = append(ch.back, steps.Step{Cmd: []string{"systemctl", "enable", sys.CaddyUnit}}, steps.Step{Cmd: []string{"systemctl", "restart", sys.CaddyUnit}})
		}
		if (st.Installed || st.Running) && zone != "" {
			for _, svc := range []string{"http", "https"} {
				ch.steps = append(ch.steps, steps.Step{Cmd: []string{"firewall-cmd", "--zone=" + zone, "--remove-service=" + svc}},
					steps.Step{Cmd: []string{"firewall-cmd", "--permanent", "--zone=" + zone, "--remove-service=" + svc}})
				ch.back = append(ch.back, steps.Step{Cmd: []string{"firewall-cmd", "--zone=" + zone, "--add-service=" + svc}},
					steps.Step{Cmd: []string{"firewall-cmd", "--permanent", "--zone=" + zone, "--add-service=" + svc}})
			}
		}
		pl.Notes = append(pl.Notes, "Caddy stops and ports 80 and 443 are free again. The names are kept for when you turn it back on; Caddy stays installed.")
		pl.Pkr = "pkr proxy off"
	case "add":
		if !c.On {
			return nil, inputErr("turn the reverse proxy on first")
		}
		name := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(q.Name), "."))
		if len(name) > 253 || !hostName.MatchString(name) {
			return nil, inputErr("a name is a full host name, like photos.home.example.org")
		}
		if slices.ContainsFunc(c.Routes, func(r config.ProxyRoute) bool { return r.Name == name }) {
			return nil, inputErr("there is a name %s already", name)
		}
		to, ok := upstream(q.To)
		if !ok {
			return nil, inputErr("where it goes is an address and port, like 127.0.0.1:2283 (https://… for an app that serves HTTPS itself)")
		}
		cert := q.Cert
		if cert == "" {
			cert = "public"
		}
		if err := m.checkCert(c, name, cert); err != nil {
			return nil, err
		}
		rule, err := m.ruleFor(c, name, to, q.Signin)
		if err != nil {
			return nil, err
		}
		next.Routes = append(next.Routes, config.ProxyRoute{Name: name, To: to, Cert: cert, Added: m.now().UTC(), Signin: rule})
		ident = "add " + name + " " + to + " " + cert
		if c.DNS != nil {
			ident += " " + c.DNS.Provider + " " + strconv.FormatBool(c.DNS.SameAsDDNS)
		}
		write()
		ch.steps = append(ch.steps, steps.Step{Cmd: []string{"systemctl", "reload", sys.CaddyUnit}})
		pl.Notes = append(pl.Notes, m.certNotes(c, name, cert)...)
		if rule != nil {
			n, w := m.ruleNotes(ctx, st, c, name, to, rule)
			pl.Notes, pl.Warnings = append(pl.Notes, n...), append(pl.Warnings, w...)
		}
		pl.Pkr = "pkr proxy add " + name + " --to " + to
		switch cert {
		case "home":
			pl.Pkr += " --home"
		case "dns":
			pl.Pkr += " --by-dns"
		}
		if rule != nil {
			pl.Pkr += ruleFlags(rule)
		}
	case "set":
		// change where a name goes, or its certificate (owner, 2026-12-14:
		// a wrong address meant removing the name and adding it again)
		i := slices.IndexFunc(c.Routes, func(r config.ProxyRoute) bool { return r.Name == strings.ToLower(strings.TrimSpace(q.Name)) })
		if i < 0 {
			return nil, inputErr("there is no name %q", q.Name)
		}
		r := c.Routes[i]
		to, cert := r.To, r.Cert
		if strings.TrimSpace(q.To) != "" {
			var ok bool
			if to, ok = upstream(q.To); !ok {
				return nil, inputErr("where it goes is an address and port, like 127.0.0.1:2283 (https://… for an app that serves HTTPS itself)")
			}
		}
		if q.Cert != "" {
			cert = q.Cert
		}
		rule := r.Signin
		if q.Signin != nil {
			if rule, err = m.ruleFor(c, r.Name, to, q.Signin); err != nil {
				return nil, err
			}
		} else if rule != nil && m.selfUpstream(to) {
			return nil, inputErr("%s requires a sign-in, and Packrat has a login of its own: turn the sign-in off for the name too", r.Name)
		}
		ruled := !sameRule(rule, r.Signin)
		if to == r.To && cert == r.Cert && !ruled {
			return nil, inputErr("%s already goes to %s with that certificate and sign-in: nothing to change", r.Name, r.To)
		}
		if cert != r.Cert {
			if err := m.checkCert(c, r.Name, cert); err != nil {
				return nil, err
			}
		}
		nr := r
		nr.To, nr.Cert, nr.Signin = to, cert, rule
		if cert != r.Cert {
			// a new certificate: one being got for the old setting is
			// thrown away when it arrives (publish checks Added)
			nr.Added = m.now().UTC()
		}
		next.Routes[i] = nr
		ident = "set " + r.Name + " " + r.To + " " + r.Cert + " " + r.Added.UTC().Format(time.RFC3339Nano) + " > " + to + " " + cert
		if c.DNS != nil {
			ident += " " + c.DNS.Provider + " " + strconv.FormatBool(c.DNS.SameAsDDNS)
		}
		write()
		if c.On {
			ch.steps = append(ch.steps, steps.Step{Cmd: []string{"systemctl", "reload", sys.CaddyUnit}})
		}
		if to != r.To {
			pl.Notes = append(pl.Notes, r.Name+" goes to "+to+" instead of "+r.To+".")
		}
		if cert != r.Cert {
			pl.Notes = append(pl.Notes, m.certNotes(c, r.Name, cert)...)
			if r.Cert == "dns" {
				ch.after = append(ch.after, steps.Step{Cmd: []string{"rm", "-f", sys.CaddyCertFile(r.Name)}})
			}
		}
		if ruled || rule != nil && to != r.To {
			n, w := m.ruleNotes(ctx, st, c, r.Name, to, rule)
			pl.Notes, pl.Warnings = append(pl.Notes, n...), append(pl.Warnings, w...)
		}
		pl.Pkr = "pkr proxy set " + r.Name + " --to " + to + " --" + map[string]string{"public": "public", "home": "home", "dns": "by-dns"}[cert]
		if ruled {
			pl.Pkr += ruleFlags(rule)
		}
	case "remove":
		i := slices.IndexFunc(c.Routes, func(r config.ProxyRoute) bool { return r.Name == strings.ToLower(q.Name) })
		if i < 0 {
			return nil, inputErr("there is no name %q", q.Name)
		}
		r := c.Routes[i]
		ident = "remove " + r.Name + " " + r.To + " " + r.Cert + " " + r.Added.UTC().Format(time.RFC3339Nano)
		next.Routes = slices.Delete(next.Routes, i, i+1)
		write()
		if c.On {
			ch.steps = append(ch.steps, steps.Step{Cmd: []string{"systemctl", "reload", sys.CaddyUnit}})
		}
		pl.Notes = append(pl.Notes, c.Routes[i].Name+" stops working: Caddy no longer serves it.")
		if c.Routes[i].Cert == "dns" {
			ch.after = append(ch.after, steps.Step{Cmd: []string{"rm", "-f", sys.CaddyCertFile(c.Routes[i].Name)}})
		}
		pl.Pkr = "pkr proxy remove " + c.Routes[i].Name
	case "signin":
		if ident, err = m.planSignin(ctx, ch, st, c, next, q.Setup); err != nil {
			return nil, err
		}
	case "signin-off":
		if err := m.planSigninOff(ch, c, next); err != nil {
			return nil, err
		}
	default:
		return nil, inputErr("action: on, off, add, set, remove, signin or signin-off")
	}
	if q.Action == "add" || q.Action == "remove" || q.Action == "set" {
		old, err := m.Host.ReadFile(sys.CaddyFile)
		if sys.IsNotExist(err) {
			old = []byte(Caddyfile(c, m.haveCert))
		} else if err != nil {
			return nil, err
		}
		ch.back = append(ch.back, steps.Step{Path: sys.CaddyFile, Data: old})
		if c.On {
			undo := map[string][]byte{sys.CaddyFile: old}
			ch.steps = slices.Insert(ch.steps, 1, steps.Step{Cmd: []string{"caddy", "validate", "--config", sys.CaddyFile}, Check: true, Undo: undo, Fail: "Caddy validation failed"})
			reload := &ch.steps[len(ch.steps)-1]
			reload.Check, reload.Undo, reload.Fail = true, undo, "Caddy reload failed"
			if caddyGlobal(old) != caddyGlobal([]byte(Caddyfile(next, m.haveCert))) {
				// new global options (a Caddyfile from before HTTP/3 was
				// turned off): a reload would keep the old listeners
				reload.Cmd, reload.Fail = []string{"systemctl", "restart", sys.CaddyUnit}, "Caddy restart failed"
				ch.back = append(ch.back, steps.Step{Cmd: []string{"systemctl", "restart", sys.CaddyUnit}})
			}
			ch.back = append(ch.back, steps.Step{Cmd: []string{"systemctl", "reload", sys.CaddyUnit}})
		}
	}
	ch.save = next
	for _, s := range append(slices.Clone(ch.steps), ch.after...) {
		if s.Path == "" {
			pl.Commands = append(pl.Commands, strings.Join(s.Cmd, " "))
		} else {
			pl.Commands = append(pl.Commands, "~ "+s.Path+"\n  "+strings.ReplaceAll(strings.TrimRight(string(s.Data), "\n"), "\n", "\n  "))
		}
	}
	for _, s := range ch.job {
		if s.Kind == "file" {
			pl.Commands = append(pl.Commands, "~ "+s.Dir+"\n  "+strings.ReplaceAll(strings.TrimRight(s.New, "\n"), "\n", "\n  "))
			continue
		}
		pl.Commands = append(pl.Commands, s.Text())
	}
	sum := sha256.Sum256([]byte(q.Action + "\n" + ident + "\n" + strings.Join(pl.Commands, "\n")))
	pl.Revision = hex.EncodeToString(sum[:8])
	return ch, nil
}

// PlanChange plans a change. It changes nothing.
func (m *Manager) PlanChange(ctx context.Context, q Request) (*Plan, error) {
	ch, err := m.plan(ctx, q)
	if err != nil {
		return nil, err
	}
	return ch.plan, nil
}

// Result is a change made: turning on's job, or what ran.
type Result struct {
	Job *jobs.Job `json:"job,omitempty"`
	Log []string  `json:"log,omitempty"`
}

// Apply makes a planned change after checking it's the one reviewed.
func (m *Manager) Apply(ctx context.Context, q Request, user string) (*Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ch, err := m.plan(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" || q.Revision != ch.plan.Revision {
		return nil, fmt.Errorf("the reverse proxy changed since you reviewed this plan: %w", ErrStale)
	}
	if len(ch.job) > 0 {
		if m.Jobs == nil {
			return nil, inputErr("jobs aren't available")
		}
		was, err := m.Store.Proxy()
		if err != nil {
			return nil, err
		}
		undo := func() {}
		if ch.secrets != nil {
			if undo, err = ch.secrets(ctx); err != nil {
				return nil, err
			}
		}
		if err := m.Store.SaveProxy(ch.save); err != nil {
			undo()
			return nil, err
		}
		d := jobs.DiskJob{Task: "install-caddy", Title: "Turn on the reverse proxy", Disks: []string{"system packages"}, Steps: ch.job}
		if ch.task != "" {
			d.Task, d.Title, d.Disks = ch.task, ch.title, []string{"reverse proxy sign-in"}
		}
		j, err := m.Jobs.SubmitDiskJob(ctx, d, user)
		if err != nil {
			m.Store.SaveProxy(was) //nolint:errcheck
			undo()
			return nil, err
		}
		if ch.task != "" {
			m.Kick("") // the Caddyfile, when names use the sign-in
		}
		return &Result{Job: j}, nil
	}
	log, err := steps.Run(context.WithoutCancel(ctx), m.Host, ch.steps)
	res := &Result{Log: log}
	if err != nil {
		return res, err
	}
	if err := m.Store.SaveProxy(ch.save); err != nil {
		// Caddy runs the change but proxy.toml doesn't have it: put Caddy
		// back as it was, so the two agree and a later edit doesn't undo
		// this one unseen (#318)
		err = fmt.Errorf("saving the reverse proxy settings: %w", err)
		back, rerr := steps.Run(context.WithoutCancel(ctx), m.Host, ch.back)
		for _, l := range back {
			res.Log = append(res.Log, l+" (put back)")
		}
		if rerr != nil {
			return res, errors.Join(err, fmt.Errorf("putting Caddy back as it was failed too, so it may serve the change: %w", rerr))
		}
		return res, fmt.Errorf("%w; Caddy was put back as it was", err)
	}
	if len(ch.after) > 0 {
		more, err := steps.Run(context.WithoutCancel(ctx), m.Host, ch.after)
		res.Log = append(res.Log, more...)
		if err != nil {
			return res, err
		}
		if q.Name != "" {
			m.setCertState(strings.ToLower(q.Name), CertState{})
		}
	}
	if (q.Action == "add" || q.Action == "set") && q.Cert == "dns" {
		m.Kick(strings.ToLower(strings.TrimSuffix(strings.TrimSpace(q.Name), ".")))
	}
	return res, nil
}

// checkCert checks a certificate kind for a name.
func (m *Manager) checkCert(c *config.Proxy, name, cert string) error {
	if cert != "public" && cert != "home" && cert != "dns" {
		return inputErr("certificate: public, dns or home")
	}
	if cert != "home" && homeOnly(name) {
		return inputErr("Let's Encrypt only signs public names, and %s isn't one: use a home-only certificate", name)
	}
	if cert == "dns" {
		if c.DNS == nil {
			return inputErr("to prove names with DNS, set up the DNS provider first (pkr proxy dns)")
		}
		if bad := m.wrongProvider([]config.ProxyRoute{{Name: name, Cert: "dns"}}, c.DNS.Provider); bad != "" {
			return inputErr("DuckDNS only holds names under duckdns.org, not %s", name)
		}
	}
	return nil
}

// certNotes says how a name gets its certificate.
func (m *Manager) certNotes(c *config.Proxy, name, cert string) []string {
	switch cert {
	case "dns":
		n := []string{"Packrat gets a certificate from Let's Encrypt, proving the name with a DNS record at " + providerName(c.DNS.Provider) + ": no port needs to be open to the internet. " + name + " works once it has one, usually within a few minutes; Packrat renews it 30 days before it runs out.",
			name + " must lead to this NAS where you use it: your router's DNS, or a record at " + providerName(c.DNS.Provider) + " pointing at the NAS's address."}
		if _, err := m.Host.ReadFile(sys.ACMEAccountKey); err != nil {
			n = append(n, "Packrat makes a Let's Encrypt account for this NAS, accepting its subscriber agreement (letsencrypt.org/repository).")
		}
		return n
	case "public":
		return []string{"Caddy gets a certificate from Let's Encrypt, which checks the name from the internet: " + name + " must point at your public address (Dynamic DNS), and your router must forward TCP ports 80 and 443 to this NAS."}
	}
	return []string{"Caddy signs " + name + " with its own authority. Your devices trust it once they have its root certificate (download it from this card), and " + name + " must resolve to this NAS on your network (your router's DNS)."}
}

// RootCA is Caddy's own root certificate (PEM), for devices to trust
// the home-only names.
func (m *Manager) RootCA() ([]byte, error) {
	b, err := m.Host.ReadFile(sys.CaddyRoot)
	if err != nil {
		return nil, inputErr("Caddy hasn't made its own authority yet: it does when the first home-only name is added")
	}
	return b, nil
}
