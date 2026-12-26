// Package netbird is Network › Remote access's NetBird (owner,
// 2026-12-16; design canvas/network-services/Main.dc.html): installed
// from NetBird's package repository as a job, signed in from the link
// NetBird gives (or with a setup key) to NetBird's cloud or your own
// management server, shown while it's connected, disconnected or removed
// again on request.
package netbird

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"packrat/internal/jobs"
	"packrat/internal/platform"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// ErrInput is a request that can't be done as asked.
var ErrInput = errors.New("invalid request")

// ErrStale: what's planned changed since the plan was reviewed (409
// plan_changed): plan it again and show the new plan.
var ErrStale = errors.New("review the new plan and apply again")

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// Host runs commands: a setup key goes on standard input, and the
// sign-in that waits for its link streams its output.
type Host interface {
	sys.Runner
	RunInput(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error)
	Stream(ctx context.Context, stdin io.Reader, stdout io.Writer, name string, args ...string) error
}

// ProfileFile is NetBird's saved settings (its default profile), read for
// the DNS and routes settings the NAS was connected with.
const ProfileFile = "/var/lib/netbird/default.json"

// LoginWait is how long a sign-in from the link waits before it gives up
// (a new link is a new sign-in).
const LoginWait = 15 * time.Minute

// Manager reads and changes NetBird.
type Manager struct {
	Host     Host
	Platform platform.Info
	Jobs     *jobs.Runner
	// Hostname is this NAS's name (its short host name).
	Hostname func() string

	mu    sync.Mutex
	login *login
}

// login is a `netbird up --no-browser` that waits for the sign-in.
type login struct {
	url     string
	started time.Time
	cancel  context.CancelFunc
	done    chan struct{}
	out     strings.Builder
	err     error
}

// Status is GET /api/v1/netbird.
type Status struct {
	// Supported: Packrat installs NetBird on this platform.
	Supported bool `json:"supported"`
	Installed bool `json:"installed"`
	Running   bool `json:"running"` // the netbird service
	// State: NetBird's daemon state: Connected, Connecting, Idle (not
	// connected: down, or not up yet), NeedsLogin, LoginFailed,
	// SessionExpired; "" when it can't be read.
	State string `json:"state"`
	// LoginURL: open it to sign in, while a sign-in started from Packrat
	// waits (State NeedsLogin).
	LoginURL string `json:"login_url,omitempty"`
	// LoginStarted: when that sign-in started (it waits LoginWait).
	LoginStarted *time.Time `json:"login_started,omitempty"`
	// Management is the management server: NetBird's cloud
	// (https://api.netbird.io:443) or your own.
	Management      string `json:"management"`
	ManagementOK    bool   `json:"management_connected"`
	ManagementError string `json:"management_error,omitempty"`
	SignalOK        bool   `json:"signal_connected"`
	RelaysAvailable int    `json:"relays_available"`
	Relays          int    `json:"relays"`
	Address         string `json:"address,omitempty"` // 100.x.y.z/16
	Address6        string `json:"address6,omitempty"`
	FQDN            string `json:"fqdn,omitempty"`
	Interface       string `json:"interface"`
	WireGuardPort   int    `json:"wireguard_port,omitempty"`
	Version         string `json:"version,omitempty"`
	// Routes: the networks other peers route that the NAS uses.
	Routes []string `json:"routes"`
	// DNS and UseRoutes: the settings it was connected with (from its
	// profile); DNS off and routes on when it can't be read.
	DNS       bool `json:"dns"`
	UseRoutes bool `json:"use_routes"`
	Connected int  `json:"connected"` // peers connected now
	// Peers: the other peers the NAS may reach (the dashboard's access
	// policies decide which), connected first, then by name.
	Peers []Peer `json:"peers"`
	// Job is the setup or removal job that waits or runs.
	Job *jobs.Job `json:"job,omitempty"`
	// Hostname is the name Packrat gives it on the NetBird network.
	Hostname string `json:"hostname"`
}

// Peer is another peer, as netbird status --json has it.
type Peer struct {
	Name     string `json:"name"`
	FQDN     string `json:"fqdn"`
	Address  string `json:"address"`
	Address6 string `json:"address6,omitempty"`
	// Status: Connected, Connecting or Idle (not connected now: NetBird
	// connects to a peer when there's traffic for it).
	Status string `json:"status"`
	// Connection: direct (peer to peer, Endpoint is where it is) or
	// relayed (through Relay); "" while not connected.
	Connection string `json:"connection"`
	Endpoint   string `json:"endpoint,omitempty"`
	Relay      string `json:"relay,omitempty"`
	// LatencyMS: the round trip, while connected.
	LatencyMS float64 `json:"latency_ms"`
	// LastHandshake: the last WireGuard handshake with it, if any.
	LastHandshake *time.Time `json:"last_handshake,omitempty"`
	// Routes: the networks it routes to the NetBird network.
	Routes []string `json:"routes"`
}

type peerJSON struct {
	FQDN                 string `json:"fqdn"`
	IP                   string `json:"netbirdIp"`
	IP6                  string `json:"netbirdIpv6"`
	Status               string `json:"status"`
	ConnectionType       string `json:"connectionType"`
	IceCandidateEndpoint struct {
		Remote string `json:"remote"`
	} `json:"iceCandidateEndpoint"`
	RelayAddress  string    `json:"relayAddress"`
	LastHandshake time.Time `json:"lastWireguardHandshake"`
	Latency       int64     `json:"latency"` // nanoseconds
	Networks      []string  `json:"networks"`
}

func (p peerJSON) peer() Peer {
	name, _, _ := strings.Cut(p.FQDN, ".")
	o := Peer{Name: name, FQDN: p.FQDN, Address: p.IP, Address6: p.IP6, Status: p.Status, Routes: append([]string{}, p.Networks...)}
	if o.Name == "" {
		o.Name = p.IP
	}
	if p.Status == "Connected" {
		switch p.ConnectionType {
		case "P2P":
			o.Connection, o.Endpoint = "direct", p.IceCandidateEndpoint.Remote
		case "Relayed":
			o.Connection, o.Relay = "relayed", p.RelayAddress
		}
		o.LatencyMS = float64(p.Latency) / 1e6
	}
	if p.LastHandshake.Year() > 1 {
		t := p.LastHandshake
		o.LastHandshake = &t
	}
	return o
}

type statusJSON struct {
	Peers struct {
		Details []peerJSON `json:"details"`
	} `json:"peers"`
	DaemonVersion string `json:"daemonVersion"`
	DaemonStatus  string `json:"daemonStatus"`
	Management    struct {
		URL       string `json:"url"`
		Connected bool   `json:"connected"`
		Error     string `json:"error"`
	} `json:"management"`
	Signal struct {
		Connected bool `json:"connected"`
	} `json:"signal"`
	Relays struct {
		Total     int `json:"total"`
		Available int `json:"available"`
	} `json:"relays"`
	IP            string   `json:"netbirdIp"`
	IP6           string   `json:"netbirdIpv6"`
	WireGuardPort int      `json:"wireguardPort"`
	FQDN          string   `json:"fqdn"`
	Networks      []string `json:"networks"`
}

// Supported: EL (and Fedora) and Debian, with their package managers.
func supported(p platform.Info) bool {
	return p.Supported && (p.Family == platform.FamilyEL || p.Family == platform.FamilyDebian)
}

// hostname: this NAS's name as a DNS label (lowercase letters, digits
// and hyphens).
func (m *Manager) hostname() string {
	h := "packrat"
	if m.Hostname != nil {
		h = m.Hostname()
	}
	h, _, _ = strings.Cut(strings.ToLower(h), ".")
	var b strings.Builder
	for _, r := range h {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			b.WriteRune(r)
		}
	}
	h = strings.Trim(b.String(), "-")
	if !sys.TailscaleHostname(h) {
		return "packrat"
	}
	return h
}

// Read reads NetBird's state. Allowed in read-only mode.
func (m *Manager) Read(ctx context.Context) (*Status, error) {
	st := &Status{Supported: supported(m.Platform), Peers: []Peer{}, Routes: []string{}, Interface: sys.NetBirdIface, Hostname: m.hostname(), UseRoutes: true}
	if _, err := m.Host.ModTime("/usr/bin/netbird"); err == nil {
		st.Installed = true
		out, _ := m.Host.Run(ctx, "systemctl", "is-active", "netbird")
		st.Running = strings.TrimSpace(string(out)) == "active"
	}
	if st.Running {
		if out, err := m.Host.Run(ctx, "netbird", "status", "--json"); err == nil || len(out) > 0 {
			var s statusJSON
			if json.Unmarshal(out, &s) == nil {
				st.State, st.Version = s.DaemonStatus, s.DaemonVersion
				st.Management, st.ManagementOK, st.ManagementError = s.Management.URL, s.Management.Connected, s.Management.Error
				st.SignalOK, st.Relays, st.RelaysAvailable = s.Signal.Connected, s.Relays.Total, s.Relays.Available
				st.WireGuardPort = s.WireGuardPort
				if s.DaemonStatus == "Connected" {
					st.Address, st.Address6, st.FQDN = s.IP, s.IP6, s.FQDN
					st.Routes = append(st.Routes, s.Networks...)
					for _, p := range s.Peers.Details {
						pp := p.peer()
						if pp.Status == "Connected" {
							st.Connected++
						}
						st.Peers = append(st.Peers, pp)
					}
				}
				sort.Slice(st.Peers, func(i, j int) bool {
					a, b := st.Peers[i], st.Peers[j]
					if (a.Status == "Connected") != (b.Status == "Connected") {
						return a.Status == "Connected"
					}
					return a.Name < b.Name
				})
			}
		}
		if b, err := m.Host.ReadFile(ProfileFile); err == nil {
			var pr struct{ DisableDNS, DisableClientRoutes bool }
			if json.Unmarshal(b, &pr) == nil {
				st.DNS, st.UseRoutes = !pr.DisableDNS, !pr.DisableClientRoutes
			}
		}
	}
	m.mu.Lock()
	if l := m.login; l != nil {
		select {
		case <-l.done:
			m.login = nil
		default:
			if st.State == "NeedsLogin" && l.url != "" {
				st.LoginURL = l.url
				t := l.started
				st.LoginStarted = &t
			}
		}
	}
	m.mu.Unlock()
	if m.Jobs != nil {
		if act, err := m.Jobs.Store.Active(); err == nil {
			for _, j := range act {
				if j.Task == "install-netbird" || j.Task == "remove-netbird" {
					st.Job = j
				}
			}
		}
	}
	return st, nil
}

// Request is a change: setup (install, as a job), up (connect: sign in
// from a link or with a setup key, to a management server), down,
// remove (as a job).
type Request struct {
	Action string `json:"action"`
	// Management (up): your own management server; empty: the one NetBird
	// has (NetBird's cloud the first time).
	Management string `json:"management_url,omitempty"`
	// SetupKey (up): signs in without the link. Sent to netbird on
	// standard input; never stored, logged or shown.
	SetupKey string `json:"setup_key,omitempty"`
	// DNS (up): use NetBird's DNS (off: the NAS keeps its own).
	DNS bool `json:"dns,omitempty"`
	// UseRoutes (up): use the networks other peers route (on when left
	// out). An exit node's default route is never used.
	UseRoutes *bool  `json:"use_routes,omitempty"`
	Revision  string `json:"revision,omitempty"`
}

func (q Request) routes() bool { return q.UseRoutes == nil || *q.UseRoutes }

// Plan is a planned change.
type Plan struct {
	Action   string   `json:"action"`
	Commands []string `json:"commands"`
	Notes    []string `json:"notes"`
	Revision string   `json:"revision"`
	Pkr      string   `json:"pkr"`
	steps    []jobs.Step
	run      []string
	link     bool
}

func (m *Manager) setupSteps() []jobs.Step {
	unit := func(label string, cmd ...string) jobs.Step { return jobs.Step{Kind: "unit", Label: label, Cmd: cmd} }
	var s []jobs.Step
	if m.Platform.Family == platform.FamilyDebian {
		s = append(s,
			unit("download NetBird's signing key", "curl", "-fsSL", "--proto", "=https", "--create-dirs", "-o", sys.NetBirdKeyFile, sys.NetBirdKeyURL),
			jobs.Step{Kind: "file", Label: "add NetBird's repository", Dir: sys.NetBirdSourcesFile, New: sys.NetBirdSources()},
			unit("read the package lists", "env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "update"),
			unit("install netbird", "env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y", "netbird"))
	} else {
		s = append(s, jobs.Step{Kind: "file", Label: "add NetBird's repository", Dir: sys.NetBirdRepoFile, New: sys.NetBirdRepo()},
			unit("install netbird", "dnf", "install", "-y", "netbird"))
	}
	return append(s, unit("start the netbird service", "systemctl", "enable", "--now", "netbird"))
}

func (m *Manager) removeSteps(st *Status) []jobs.Step {
	unit := func(label string, cmd ...string) jobs.Step { return jobs.Step{Kind: "unit", Label: label, Cmd: cmd} }
	var s []jobs.Step
	if st.Running && st.State != "" && st.State != "NeedsLogin" {
		s = append(s, unit("remove this peer from the NetBird network", "netbird", "deregister"))
	}
	s = append(s, unit("stop the netbird service", "systemctl", "disable", "--now", "netbird"))
	if m.Platform.Family == platform.FamilyDebian {
		return append(s, unit("remove netbird", "env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "remove", "-y", "netbird"),
			unit("remove NetBird's repository", "rm", "-f", sys.NetBirdSourcesFile), unit("remove its signing key", "rm", "-f", sys.NetBirdKeyFile))
	}
	return append(s, unit("remove netbird", "dnf", "remove", "-y", "netbird"), unit("remove NetBird's repository", "rm", "-f", sys.NetBirdRepoFile))
}

// PkrFlags: the pkr flags for an up request's settings, as the plan
// reviewed them.
func (q Request) PkrFlags() string {
	s := ""
	if q.Management != "" {
		s += " --management-url " + q.Management
	}
	if q.SetupKey != "" {
		s += " --setup-key"
	}
	if !q.routes() {
		s += " --use-routes off"
	}
	if q.DNS {
		s += " --use-dns on"
	}
	return s
}

// PlanChange plans a change. It changes nothing.
func (m *Manager) PlanChange(ctx context.Context, q Request) (*Plan, error) {
	st, err := m.Read(ctx)
	if err != nil {
		return nil, err
	}
	if !st.Supported {
		return nil, inputErr("Packrat sets NetBird up on EL10, Fedora and Debian 13 only, for now")
	}
	if st.Job != nil {
		return nil, inputErr("job %d (%s) is setting NetBird up or removing it: wait for it", st.Job.ID, st.Job.Title)
	}
	pl := &Plan{Action: q.Action, Commands: []string{}, Notes: []string{}}
	switch q.Action {
	case "setup":
		if st.Installed {
			return nil, inputErr("NetBird is installed already: connect it (up)")
		}
		pl.steps = m.setupSteps()
		pl.Notes = append(pl.Notes, "Runs as a job: adds NetBird's package repository (pkgs.netbird.io; "+map[bool]string{true: "apt checks it against NetBird's signing key", false: "dnf checks the repository's signed metadata"}[m.Platform.Family == platform.FamilyDebian]+"), installs netbird and starts its service. Then sign the NAS in, from the link NetBird gives or with a setup key.",
			"Nothing opens on your router: NetBird connects out to its management, signal and relay servers.")
		pl.Pkr = "pkr netbird setup"
	case "up":
		if !st.Installed || !st.Running {
			return nil, inputErr("NetBird isn't installed and running: set it up first")
		}
		if st.State == "Connected" {
			return nil, inputErr("NetBird is connected: disconnect it first to connect with other settings")
		}
		if q.Management != "" && !sys.NetBirdManagementURL(q.Management) {
			return nil, inputErr("the management server is an https address, like https://netbird.example.com")
		}
		if q.SetupKey != "" && (strings.ContainsAny(q.SetupKey, " \t\r\n") || len(q.SetupKey) > 200) {
			return nil, inputErr("that isn't a setup key (from Setup Keys in the NetBird dashboard)")
		}
		u := sys.NetBirdUp{Hostname: m.hostname(), Management: q.Management, SetupKey: q.SetupKey != "", DNS: q.DNS, NoRoutes: !q.routes()}
		u.Link = !u.SetupKey
		pl.run, pl.link = sys.NetBirdUpArgs(u), u.Link
		pl.Commands = append(pl.Commands, "netbird "+strings.Join(pl.run, " ")+map[bool]string{true: "   (the setup key on standard input)", false: ""}[u.SetupKey])
		server := "NetBird's cloud"
		if q.Management != "" {
			server = q.Management
		} else if st.Management != "" && !strings.Contains(st.Management, "api.netbird.io") {
			server = st.Management
		}
		pl.Notes = append(pl.Notes, "Joins the NetBird network on "+server+" as "+m.hostname()+".")
		if strings.HasPrefix(q.Management, "http://") {
			pl.Notes = append(pl.Notes, "The management server is plain http: the setup key and the sign-in cross the network unencrypted. Use https unless it's on your own network.")
		}
		if q.DNS {
			pl.Notes = append(pl.Notes, "NetBird's DNS: NetBird manages the NAS's DNS settings, so names on the NetBird network resolve.")
		} else {
			pl.Notes = append(pl.Notes, "--disable-dns: the NAS keeps its own DNS servers; reach other peers by their NetBird address.")
		}
		if q.routes() {
			pl.Notes = append(pl.Notes, "The networks other peers route are used, as the dashboard grants them. An exit node isn't used: the NAS's traffic to the internet stays on its own network.")
		} else {
			pl.Notes = append(pl.Notes, "--disable-client-routes: networks other peers route aren't used.")
		}
		switch {
		case u.SetupKey:
		case st.State == "Idle":
			pl.Notes = append(pl.Notes, "The NAS is signed in already, so it connects again without a sign-in (unless the management server asks for a new one: then NetBird gives a link).")
		default:
			pl.Notes = append(pl.Notes, "NetBird gives a link to sign in; open it, sign in and approve the NAS. The link works for 15 minutes.")
		}
		pl.Pkr = "pkr netbird up" + q.PkrFlags()
	case "down":
		if st.State != "Connected" && st.State != "Connecting" {
			return nil, inputErr("NetBird isn't connected")
		}
		pl.run = []string{"down"}
		pl.Commands = append(pl.Commands, "netbird down")
		pl.Notes = append(pl.Notes, "Disconnects from the NetBird network; the NAS stays signed in, so connecting again needs no new sign-in. Peers that reach it over NetBird lose it until then.")
		pl.Pkr = "pkr netbird down"
	case "remove":
		if !st.Installed {
			return nil, inputErr("NetBird isn't installed")
		}
		pl.steps = m.removeSteps(st)
		pl.Notes = append(pl.Notes, "Runs as a job: removes this peer from the NetBird network (it leaves your dashboard's peers), stops and removes netbird, and its package repository.")
		pl.Pkr = "pkr netbird remove"
	default:
		return nil, inputErr("action: setup, up, down or remove")
	}
	for _, s := range pl.steps {
		pl.Commands = append(pl.Commands, s.Text())
	}
	sum := sha256.Sum256([]byte(q.Action + "\n" + strings.Join(pl.Commands, "\n")))
	pl.Revision = hex.EncodeToString(sum[:8])
	return pl, nil
}

// Result is a change made: a job (setup, remove), or NetBird's state
// after up or down.
type Result struct {
	Job    *jobs.Job `json:"job,omitempty"`
	Status *Status   `json:"status,omitempty"`
	Output string    `json:"output,omitempty"`
}

// Apply makes a planned change after checking it's the one reviewed.
func (m *Manager) Apply(ctx context.Context, q Request, user string) (*Result, error) {
	pl, err := m.PlanChange(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" || q.Revision != pl.Revision {
		return nil, fmt.Errorf("NetBird changed since you reviewed this plan: %w", ErrStale)
	}
	if len(pl.steps) > 0 {
		if m.Jobs == nil {
			return nil, inputErr("jobs aren't available")
		}
		title := map[string]string{"setup": "Set up NetBird", "remove": "Remove NetBird"}[q.Action]
		task := map[string]string{"setup": "install-netbird", "remove": "remove-netbird"}[q.Action]
		m.stopLogin()
		j, err := m.Jobs.SubmitDiskJob(ctx, jobs.DiskJob{Task: task, Title: title, Disks: []string{"system packages"}, Steps: pl.steps}, user)
		if err != nil {
			return nil, err
		}
		return &Result{Job: j}, nil
	}
	ctx = context.WithoutCancel(ctx)
	res := &Result{}
	switch {
	case pl.link:
		out, err := m.startLogin(pl.run, 30*time.Second)
		res.Output = out
		if err != nil {
			return nil, err
		}
	default:
		m.stopLogin()
		var out []byte
		if q.SetupKey != "" {
			out, err = m.Host.RunInput(ctx, []byte(q.SetupKey), "netbird", pl.run...)
		} else {
			out, err = m.Host.Run(ctx, "netbird", pl.run...)
		}
		res.Output = redact(string(out), q.SetupKey)
		if err != nil {
			return nil, fmt.Errorf("netbird %s: %s", q.Action, strings.TrimSpace(redact(err.Error(), q.SetupKey)))
		}
	}
	st, err := m.Read(ctx)
	if err != nil {
		return nil, err
	}
	res.Status = st
	return res, nil
}

var linkRe = regexp.MustCompile(`https?://\S+`)

// watcher is the sign-in's standard output: it notes the link.
type watcher struct {
	m *Manager
	l *login
	f chan struct{}
}

func (w watcher) Write(p []byte) (int, error) {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	w.l.out.Write(p)
	if w.l.url == "" {
		s := w.l.out.String()
		if _, after, ok := strings.Cut(s, "log in"); ok {
			if u := linkRe.FindString(after); u != "" {
				w.l.url = u
				close(w.f)
			}
		}
	}
	return len(p), nil
}

// startLogin starts `netbird up --no-browser`, which prints the sign-in
// link and waits (up to LoginWait) until the sign-in is done, and returns
// once the link is printed. A sign-in that waits already is ended: asking
// again gives a new link.
func (m *Manager) startLogin(args []string, linkTimeout time.Duration) (string, error) {
	m.stopLogin() // asked again: a new link
	m.mu.Lock()
	ctx, cancel := context.WithTimeout(context.Background(), LoginWait)
	l := &login{started: tz.Now(), cancel: cancel, done: make(chan struct{})}
	m.login = l
	m.mu.Unlock()
	found := make(chan struct{})
	go func() {
		err := m.Host.Stream(ctx, nil, watcher{m, l, found}, "netbird", args...)
		m.mu.Lock()
		l.err = err
		m.mu.Unlock()
		cancel()
		close(l.done)
	}()
	select {
	case <-found:
		return "", nil
	case <-l.done:
		m.mu.Lock()
		out, err := strings.TrimSpace(l.out.String()), l.err
		m.mu.Unlock()
		if err != nil {
			return out, fmt.Errorf("netbird up: %s", strings.TrimSpace(strings.Join([]string{err.Error(), out}, " ")))
		}
		return out, nil // connected without a sign-in
	case <-time.After(linkTimeout):
		cancel()
		m.mu.Lock()
		if m.login == l {
			m.login = nil
		}
		m.mu.Unlock()
		return "", fmt.Errorf("netbird up gave no sign-in link in 30 seconds: is the management server reachable?")
	}
}

// stopLogin ends a sign-in that waits.
func (m *Manager) stopLogin() {
	m.mu.Lock()
	l := m.login
	m.login = nil
	m.mu.Unlock()
	if l != nil {
		l.cancel()
	}
}

func redact(s, key string) string {
	if key == "" {
		return s
	}
	return strings.ReplaceAll(s, key, "…")
}
