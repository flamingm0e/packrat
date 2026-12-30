// Package tailscale is Network › Remote access's Tailscale (Phase 10,
// owner 2026-12-12; design NetworkTailscale.dc.html): installed from
// Tailscale's signed package repository as a job, signed in from the
// link Tailscale gives (or an auth key), shown while it's connected,
// disconnected or removed again on request. Connected, the NAS can share
// networks with the tailnet or be an exit node (owner, 2026-12-26).
package tailscale

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/platform"
	"packrat/internal/steps"
	"packrat/internal/sys"
)

// ErrInput is a request that can't be done as asked.
var ErrInput = errors.New("invalid request")

// ErrStale: what's planned changed since the plan was reviewed (409
// plan_changed): plan it again and show the new plan.
var ErrStale = errors.New("review the new plan and apply again")

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// Host runs commands; RunInput gives an auth key on standard input.
type Host interface {
	sys.Runner
	sys.Writer
	RunInput(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error)
}

// Manager reads and changes Tailscale.
type Manager struct {
	Host     Host
	Platform platform.Info
	Store    *config.Store
	Jobs     *jobs.Runner
	// Hostname is this NAS's name (its short host name).
	Hostname func() string
	// LAN is the NAS's own network (CIDR), suggested as one to share.
	LAN func() string
}

// Status is GET /api/v1/tailscale.
type Status struct {
	// Supported: Packrat installs Tailscale on this platform.
	Supported bool `json:"supported"`
	Installed bool `json:"installed"`
	Running   bool `json:"running"` // tailscaled
	// State: Tailscale's backend state: NeedsLogin, Running, Stopped,
	// Starting, NoState; "" when it can't be read.
	State string `json:"state"`
	// AuthURL: open it to sign in (while State is NeedsLogin).
	AuthURL   string   `json:"auth_url,omitempty"`
	Addresses []string `json:"addresses"`
	DNSName   string   `json:"dns_name,omitempty"`
	Tailnet   string   `json:"tailnet,omitempty"`
	Online    int      `json:"online"` // other devices online
	Devices   int      `json:"devices"`
	// Peers: the other devices on the tailnet, online first, then by name.
	Peers   []Peer `json:"peers"`
	Version string `json:"version,omitempty"`
	// Health: what Tailscale says is wrong (a sign-in error, no route to
	// the login server …), shown while it isn't connected.
	Health []string `json:"health"`
	// Job is the setup or removal job that waits or runs.
	Job *jobs.Job `json:"job,omitempty"`
	// Hostname is the name Packrat gives it on the tailnet.
	Hostname string `json:"hostname"`
	// LAN is the NAS's own network, suggested as one to share.
	LAN string `json:"lan,omitempty"`
	// Share is what the NAS offers the tailnet; null when Tailscale isn't
	// running, or is too old to say (tailscale get).
	Share *Share `json:"share"`

	acceptDNS bool   // as Tailscale has it now
	nameNow   string // its --hostname now
}

// Share is what the NAS offers the tailnet: networks it routes, and
// itself as an exit node. Tailscale uses neither until it's approved in
// the admin console (or Headscale).
type Share struct {
	Routes   []Route `json:"routes"`
	ExitNode bool    `json:"exit_node"`
	// ExitNodeApproved: the tailnet's devices can pick it.
	ExitNodeApproved bool `json:"exit_node_approved"`
	// Problem: why forwarding doesn't work although it's shared.
	Problem string `json:"problem,omitempty"`
}

// Route is a network the NAS shares.
type Route struct {
	Network  string `json:"network"`
	Approved bool   `json:"approved"`
	// Unsure: the NAS isn't told it's approved, but it may be. Headscale
	// before 0.30 leaves a router's own networks out of what it tells it
	// unless a policy rule lets the router itself reach them
	// (juanfont/headscale#3626).
	Unsure bool `json:"unsure,omitempty"`
}

func (s *Share) networks() []string {
	out := []string{}
	if s != nil {
		for _, r := range s.Routes {
			out = append(out, r.Network)
		}
	}
	return out
}

// getJSON is what Packrat reads of tailscale get --json.
type getJSON struct {
	Hostname  string `json:"hostname"`
	AcceptDNS bool   `json:"accept-dns"`
	Routes    string `json:"advertise-routes"`
	ExitNode  bool   `json:"advertise-exit-node"`
}

// share puts what's offered (tailscale get) beside what's approved: the
// status lists approved networks among the NAS's own allowed addresses. With
// a login server of one's own (not official), a network that isn't there may
// be approved all the same.
func share(g getJSON, allowed []string, exitOption, official bool, health []string) *Share {
	sh := &Share{Routes: []Route{}, ExitNode: g.ExitNode, ExitNodeApproved: g.ExitNode && exitOption}
	for _, r := range strings.Split(g.Routes, ",") {
		if r != "" {
			ok := slices.Contains(allowed, r)
			sh.Routes = append(sh.Routes, Route{Network: r, Approved: ok, Unsure: !ok && !official})
		}
	}
	if len(sh.Routes) == 0 && !sh.ExitNode {
		return sh
	}
	for _, h := range health {
		switch {
		case strings.Contains(h, "missing kernel module"):
			sh.Problem = "The running kernel lacks a module Tailscale needs to forward traffic. Restart the NAS to start its newest kernel; if that doesn't help, install kernel-modules-extra."
		case strings.Contains(strings.ToLower(h), "forwarding is disabled") && sh.Problem == "":
			sh.Problem = "IP forwarding is off, so nothing gets through. Review and apply what's shared again to turn it on."
		}
	}
	return sh
}

// Peer is another device on the tailnet, as tailscale status --json has it.
type Peer struct {
	Name      string   `json:"name"`
	DNSName   string   `json:"dns_name,omitempty"`
	OS        string   `json:"os,omitempty"`
	Addresses []string `json:"addresses"`
	Online    bool     `json:"online"`
	// LastSeen: when it was last online (offline devices; omitted when
	// Tailscale doesn't know).
	LastSeen *time.Time `json:"last_seen,omitempty"`
	// Connection: direct (straight to it, at Endpoint), relay (through
	// Tailscale's relay in Relay), or idle (no traffic lately, so no path
	// is chosen; the relay it would start on is in Relay).
	Connection string `json:"connection"`
	Endpoint   string `json:"endpoint,omitempty"`
	Relay      string `json:"relay,omitempty"`
	// ExitNode: it offers itself as an exit node; Routes: the subnets it
	// routes to the tailnet.
	ExitNode bool     `json:"exit_node"`
	Routes   []string `json:"routes"`
}

type peerJSON struct {
	HostName       string
	DNSName        string
	OS             string
	TailscaleIPs   []string
	Online         bool
	Active         bool
	LastSeen       time.Time
	CurAddr        string
	Relay          string
	PeerRelay      string
	ExitNodeOption bool
	PrimaryRoutes  []string
}

func (p peerJSON) peer() Peer {
	dns := strings.TrimSuffix(p.DNSName, ".")
	name, _, _ := strings.Cut(dns, ".")
	if name == "" {
		name = p.HostName
	}
	o := Peer{Name: name, DNSName: dns, OS: p.OS, Addresses: append([]string{}, p.TailscaleIPs...), Online: p.Online,
		Relay: p.Relay, ExitNode: p.ExitNodeOption, Routes: []string{}, Connection: "idle"}
	if !p.Online && p.LastSeen.Year() > 1 {
		t := p.LastSeen
		o.LastSeen = &t
	}
	switch {
	case p.CurAddr != "":
		o.Connection, o.Endpoint, o.Relay = "direct", p.CurAddr, ""
	case p.PeerRelay != "" && p.Active:
		o.Connection, o.Relay = "relay", p.PeerRelay
	case p.Active && p.Relay != "":
		o.Connection = "relay"
	}
	for _, r := range p.PrimaryRoutes {
		// an exit node's default routes are ExitNode, not a subnet
		if r != "0.0.0.0/0" && r != "::/0" {
			o.Routes = append(o.Routes, r)
		}
	}
	return o
}

type statusJSON struct {
	BackendState string
	AuthURL      string
	Version      string
	Health       []string
	Self         *struct {
		DNSName        string
		TailscaleIPs   []string
		Online         bool
		AllowedIPs     []string
		PrimaryRoutes  []string
		ExitNodeOption bool
	}
	CurrentTailnet *struct{ Name string }
	Peer           map[string]peerJSON
}

// Supported: EL (and Fedora) and Debian, with their package managers.
func supported(p platform.Info) bool {
	return p.Supported && (p.Family == platform.FamilyEL || p.Family == platform.FamilyDebian)
}

// hostname: this NAS's name as Tailscale takes it (lowercase letters,
// digits and hyphens).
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

// Read reads Tailscale's state. Allowed in read-only mode.
func (m *Manager) Read(ctx context.Context) (*Status, error) {
	st := &Status{Supported: supported(m.Platform), Addresses: []string{}, Peers: []Peer{}, Health: []string{}, Hostname: m.hostname()}
	if m.LAN != nil {
		st.LAN = m.LAN()
	}
	if _, err := m.Host.ModTime("/usr/bin/tailscale"); err == nil {
		st.Installed = true
		out, _ := m.Host.Run(ctx, "systemctl", "is-active", "tailscaled")
		st.Running = strings.TrimSpace(string(out)) == "active"
	}
	if st.Running {
		if out, err := m.Host.Run(ctx, "tailscale", "status", "--json"); err == nil || len(out) > 0 {
			var s statusJSON
			if json.Unmarshal(out, &s) == nil {
				st.State, st.AuthURL, st.Version = s.BackendState, s.AuthURL, strings.Split(s.Version, "-")[0]
				st.Health = append(st.Health, s.Health...)
				if s.Self != nil && s.BackendState == "Running" {
					st.DNSName = strings.TrimSuffix(s.Self.DNSName, ".")
					st.Addresses = append(st.Addresses, s.Self.TailscaleIPs...)
				}
				if s.CurrentTailnet != nil {
					st.Tailnet = s.CurrentTailnet.Name
				}
				st.Devices = len(s.Peer)
				for _, p := range s.Peer {
					if p.Online {
						st.Online++
					}
					st.Peers = append(st.Peers, p.peer())
				}
				sort.Slice(st.Peers, func(i, j int) bool {
					a, b := st.Peers[i], st.Peers[j]
					if a.Online != b.Online {
						return a.Online
					}
					return a.Name < b.Name
				})
				var g getJSON
				if out, err := m.Host.Run(ctx, "tailscale", "get", "--json"); err == nil && json.Unmarshal(out, &g) == nil {
					st.nameNow, st.acceptDNS = g.Hostname, g.AcceptDNS
					var allowed []string
					exit := false
					if s.Self != nil {
						allowed, exit = append(slices.Clone(s.Self.AllowedIPs), s.Self.PrimaryRoutes...), s.Self.ExitNodeOption
					}
					st.Share = share(g, allowed, exit, strings.HasSuffix(st.DNSName, ".ts.net"), s.Health)
				}
			}
		}
	}
	if m.Jobs != nil {
		if act, err := m.Jobs.Store.Active(); err == nil {
			for _, j := range act {
				if j.Task == "install-tailscale" || j.Task == "remove-tailscale" {
					st.Job = j
				}
			}
		}
	}
	return st, nil
}

// Request is a change: setup (install, as a job), up (sign in, with a
// login server or an auth key), share (what the NAS offers the tailnet),
// down, remove (as a job).
type Request struct {
	Action      string `json:"action"`
	LoginServer string `json:"login_server,omitempty"`
	// AuthKey (up): signs in without the link. Sent to tailscale on
	// standard input; never stored, logged or shown.
	AuthKey  string `json:"auth_key,omitempty"`
	Revision string `json:"revision,omitempty"`
	// Routes and ExitNode (share): everything the NAS is to offer; empty
	// and false stop it.
	Routes   []string `json:"routes,omitempty"`
	ExitNode bool     `json:"exit_node,omitempty"`
}

// Plan is a planned change.
type Plan struct {
	Action   string   `json:"action"`
	Commands []string `json:"commands"`
	Notes    []string `json:"notes"`
	Revision string   `json:"revision"`
	Pkr      string   `json:"pkr"`
	steps    []jobs.Step
	run      []steps.Step
}

func (m *Manager) setupSteps() []jobs.Step {
	unit := func(label string, cmd ...string) jobs.Step { return jobs.Step{Kind: "unit", Label: label, Cmd: cmd} }
	var s []jobs.Step
	switch {
	case m.Platform.Family == platform.FamilyDebian:
		s = append(s,
			unit("download Tailscale's signing key", "curl", "-fsSL", "--proto", "=https", "--create-dirs", "-o", sys.TailscaleKeyFile, sys.TailscaleKeyURL(m.Platform.Codename)),
			jobs.Step{Kind: "file", Label: "add Tailscale's repository", Dir: sys.TailscaleSourcesFile, New: sys.TailscaleSources(m.Platform.Codename)},
			unit("read the package lists", "env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "update"),
			unit("install tailscale", "env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y", "tailscale"))
	case m.Platform.Fedora():
		s = append(s, unit("add Tailscale's repository", "dnf", "config-manager", "addrepo", "--overwrite", "--from-repofile="+sys.TailscaleRepoFedora),
			unit("install tailscale", "dnf", "install", "-y", "tailscale"))
	default:
		s = append(s, unit("add Tailscale's repository", "dnf", "config-manager", "--add-repo", sys.TailscaleRepoEL),
			unit("install tailscale", "dnf", "install", "-y", "tailscale"))
	}
	return append(s, unit("start tailscaled", "systemctl", "enable", "--now", "tailscaled"))
}

func (m *Manager) removeSteps() []jobs.Step {
	unit := func(label string, cmd ...string) jobs.Step { return jobs.Step{Kind: "unit", Label: label, Cmd: cmd} }
	s := []jobs.Step{unit("sign out of the tailnet", "tailscale", "logout"), unit("stop tailscaled", "systemctl", "disable", "--now", "tailscaled")}
	if m.forwardFile() {
		s = append(s, unit("remove the forwarding setting", "rm", "-f", sys.TailscaleSysctl))
	}
	if m.Platform.Family == platform.FamilyDebian {
		return append(s, unit("remove tailscale", "env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "remove", "-y", "tailscale"),
			unit("remove Tailscale's repository", "rm", "-f", sys.TailscaleSourcesFile), unit("remove its signing key", "rm", "-f", sys.TailscaleKeyFile))
	}
	return append(s, unit("remove tailscale", "dnf", "remove", "-y", "tailscale"), unit("remove Tailscale's repository", "rm", "-f", sys.TailscaleRepoFile))
}

func (m *Manager) forwardFile() bool {
	_, err := m.Host.ModTime(sys.TailscaleSysctl)
	return err == nil
}

// Tailscale's own networks: never one to share.
var tailscaleNets = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

// cleanRoutes checks the networks to share, sorted and each once.
func cleanRoutes(in []string) ([]string, error) {
	out := []string{}
	for _, s := range in {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return nil, inputErr("%q isn't a network: write it like 192.168.1.0/24", s)
		}
		if p.Bits() == 0 {
			return nil, inputErr("%s is the whole internet: offer the NAS as an exit node instead", s)
		}
		if p.Masked() != p {
			return nil, inputErr("%s is an address in a network: write the network, %s", s, p.Masked())
		}
		if a := p.Addr(); a.IsLoopback() || a.IsMulticast() || a.IsLinkLocalUnicast() || a.IsUnspecified() {
			return nil, inputErr("%s can't be shared: it's not a network devices are on", s)
		}
		for _, t := range tailscaleNets {
			if t.Overlaps(p) {
				return nil, inputErr("%s overlaps Tailscale's own network (%s)", s, t)
			}
		}
		out = append(out, p.String())
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// forwarding is TailscaleSysctl's content: IPv6 only when it's needed.
func forwarding(routes []string, exitNode bool) []byte {
	s := "# The NAS shares networks with the tailnet, or is an exit node. Written by Packrat.\nnet.ipv4.ip_forward = 1\n"
	if exitNode || slices.ContainsFunc(routes, func(r string) bool { return strings.Contains(r, ":") }) {
		s += "net.ipv6.conf.all.forwarding = 1\n"
	}
	return []byte(s)
}

// planShare plans what the NAS offers the tailnet.
func (m *Manager) planShare(st *Status, q Request, pl *Plan) error {
	if st.State != "Running" {
		return inputErr("Tailscale isn't connected: connect it first")
	}
	if st.Share == nil {
		return inputErr("this version of Tailscale can't say what it shares: update the tailscale package")
	}
	routes, err := cleanRoutes(q.Routes)
	if err != nil {
		return err
	}
	now := st.Share.networks()
	slices.Sort(now)
	if slices.Equal(now, routes) && q.ExitNode == st.Share.ExitNode && st.Share.Problem == "" {
		return inputErr("nothing to change: that's what the NAS shares now")
	}
	set := steps.Step{Cmd: append([]string{"tailscale"}, sys.TailscaleShareArgs(routes, q.ExitNode)...)}
	if len(routes) == 0 && !q.ExitNode {
		pl.run = append(pl.run, set)
		if m.forwardFile() {
			pl.run = append(pl.run, steps.Step{Cmd: []string{"rm", "-f", sys.TailscaleSysctl}})
			pl.Notes = append(pl.Notes, "Forwarding stays on until the next restart, and after it if something else needs it (the WireGuard server, Docker).")
		}
		pl.Notes = append(pl.Notes, "Your tailnet's devices reach only the NAS itself again. Any that use it as their exit node lose the internet until they pick another or none.")
		pl.Pkr = "pkr tailscale share --off"
		return nil
	}
	pl.run = append(pl.run, steps.Step{Path: sys.TailscaleSysctl, Data: forwarding(routes, q.ExitNode)},
		steps.Step{Cmd: []string{"sysctl", "-p", sys.TailscaleSysctl}}, set)
	pl.Pkr = "pkr tailscale share --routes " + cmp.Or(strings.Join(routes, ","), "none") + " --exit-node=" + strconv.FormatBool(q.ExitNode)
	if len(routes) > 0 {
		pl.Notes = append(pl.Notes, "Your tailnet's devices reach "+strings.Join(routes, ", ")+" through the NAS: every device there, not only the NAS. They see the traffic as the NAS's own.")
	}
	if q.ExitNode {
		pl.Notes = append(pl.Notes, "Devices that pick this NAS as their exit node send all their internet traffic through it and your internet connection. The NAS's own traffic doesn't change.")
	}
	approved := func(r string) bool {
		return slices.ContainsFunc(st.Share.Routes, func(x Route) bool { return x.Network == r && x.Approved })
	}
	if q.ExitNode && !st.Share.ExitNodeApproved || slices.ContainsFunc(routes, func(r string) bool { return !approved(r) }) {
		pl.Notes = append(pl.Notes, "Nothing new is used until you approve it: in Tailscale's admin console (Machines, this NAS, Edit route settings), or in Headscale.")
	}
	return nil
}

// PlanChange plans a change. It changes nothing.
func (m *Manager) PlanChange(ctx context.Context, q Request) (*Plan, error) {
	st, err := m.Read(ctx)
	if err != nil {
		return nil, err
	}
	if !st.Supported {
		return nil, inputErr("Packrat sets Tailscale up on EL10, Fedora and Debian 13 only, for now")
	}
	if st.Job != nil {
		return nil, inputErr("job %d (%s) is setting Tailscale up or removing it: wait for it", st.Job.ID, st.Job.Title)
	}
	pl := &Plan{Action: q.Action, Commands: []string{}, Notes: []string{}}
	switch q.Action {
	case "setup":
		if st.Installed {
			return nil, inputErr("Tailscale is installed already: sign in (up)")
		}
		pl.steps = m.setupSteps()
		pl.Notes = append(pl.Notes, "Runs as a job: adds Tailscale's package repository (pkgs.tailscale.com; dnf or apt checks its packages against Tailscale's signing key), installs tailscale and starts it. Then sign in from the link Tailscale gives, to add this NAS to your tailnet.",
			"Nothing opens on your router: the NAS is reached only through your tailnet.")
		pl.Pkr = "pkr tailscale setup"
	case "up":
		if !st.Installed || !st.Running {
			return nil, inputErr("Tailscale isn't installed and running: set it up first")
		}
		if q.LoginServer != "" && !sys.TailscaleLoginServer(q.LoginServer) {
			return nil, inputErr("the login server is an https address, like https://headscale.example.com")
		}
		if q.AuthKey != "" && (strings.ContainsAny(q.AuthKey, " \t\r\n") || len(q.AuthKey) > 200) {
			return nil, inputErr("that isn't an auth key (tskey-…)")
		}
		if st.State == "Stopped" && q.LoginServer == "" && q.AuthKey == "" && st.Share != nil {
			// signed in: a plain up keeps every setting (the login server,
			// what's shared); with some of them given, tailscale wants all
			if st.nameNow != m.hostname() || st.acceptDNS {
				pl.run = append(pl.run, steps.Step{Cmd: append([]string{"tailscale"}, sys.TailscaleNameArgs(m.hostname())...)})
			}
			pl.run = append(pl.run, steps.Step{Cmd: []string{"tailscale", "up"}})
			pl.Notes = append(pl.Notes, "Connects to the tailnet again as "+m.hostname()+", with the settings it had.")
			pl.Pkr = "pkr tailscale up"
			break
		}
		up := sys.TailscaleUpArgs(m.hostname(), q.LoginServer, q.AuthKey != "", st.Share.networks(), st.Share != nil && st.Share.ExitNode)
		pl.run = append(pl.run, steps.Step{Cmd: append([]string{"tailscale"}, up...)})
		pl.Notes = append(pl.Notes, "Joins the tailnet as "+m.hostname()+". --accept-dns=false: Tailscale leaves the NAS's own DNS settings alone; reach other devices by their Tailscale address or full name.")
		if q.AuthKey == "" {
			pl.Notes = append(pl.Notes, "Tailscale gives a link to sign in; open it and approve the NAS.")
		}
		pl.Pkr = "pkr tailscale up"
		if q.LoginServer != "" {
			pl.Pkr += " --login-server " + q.LoginServer
		}
	case "share":
		if err := m.planShare(st, q, pl); err != nil {
			return nil, err
		}
	case "down":
		if st.State != "Running" {
			return nil, inputErr("Tailscale isn't connected")
		}
		pl.run = append(pl.run, steps.Step{Cmd: []string{"tailscale", "down"}})
		pl.Notes = append(pl.Notes, "Disconnects from the tailnet; the NAS stays signed in, so connecting again needs no new sign-in. Devices that reach it over Tailscale lose it until then.")
		pl.Pkr = "pkr tailscale down"
	case "remove":
		if !st.Installed {
			return nil, inputErr("Tailscale isn't installed")
		}
		pl.steps = m.removeSteps()
		pl.Notes = append(pl.Notes, "Runs as a job: signs the NAS out of the tailnet (it disappears from your Tailscale admin console's devices once removed there), stops and removes tailscale, and its package repository.")
		pl.Pkr = "pkr tailscale remove"
	default:
		return nil, inputErr("action: setup, up, share, down or remove")
	}
	for _, s := range pl.steps {
		pl.Commands = append(pl.Commands, s.Text())
	}
	for _, s := range pl.run {
		switch {
		case s.Path != "":
			pl.Commands = append(pl.Commands, "~ "+s.Path+"\n  "+strings.ReplaceAll(strings.TrimRight(string(s.Data), "\n"), "\n", "\n  "))
		case q.AuthKey != "":
			pl.Commands = append(pl.Commands, s.Show()+"   (the auth key on standard input)")
		default:
			pl.Commands = append(pl.Commands, s.Show())
		}
	}
	pin := q.Action + "\n" + strings.Join(pl.Commands, "\n")
	if q.Action == "share" { // it replaces the whole list: what's there is part of the review
		pin += fmt.Sprintf("\nnow %v %v", st.Share.networks(), st.Share.ExitNode)
	}
	sum := sha256.Sum256([]byte(pin))
	pl.Revision = hex.EncodeToString(sum[:8])
	return pl, nil
}

// Result is a change made: a job (setup, remove), or Tailscale's state
// after up, share or down.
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
		return nil, fmt.Errorf("Tailscale changed since you reviewed this plan: %w", ErrStale)
	}
	if len(pl.steps) > 0 {
		if m.Jobs == nil {
			return nil, inputErr("jobs aren't available")
		}
		title := map[string]string{"setup": "Set up Tailscale", "remove": "Remove Tailscale"}[q.Action]
		task := map[string]string{"setup": "install-tailscale", "remove": "remove-tailscale"}[q.Action]
		j, err := m.Jobs.SubmitDiskJob(ctx, jobs.DiskJob{Task: task, Title: title, Disks: []string{"system packages"}, Steps: pl.steps}, user)
		if err != nil {
			return nil, err
		}
		return &Result{Job: j}, nil
	}
	ctx = context.WithoutCancel(ctx)
	had := m.forwardFile()
	out, gaveUp, err := m.apply(ctx, pl.run, q.AuthKey)
	if err != nil && q.Action == "share" && !had && (len(q.Routes) > 0 || q.ExitNode) {
		// nothing is shared: don't leave forwarding on at the next start
		if _, rerr := m.Host.Run(ctx, "rm", "-f", sys.TailscaleSysctl); rerr != nil {
			err = errors.Join(err, rerr)
		}
	}
	res := &Result{Output: redact(string(out), q.AuthKey)}
	// up times out while the sign-in waits: the link is in the status
	st, rerr := m.Read(ctx)
	if rerr != nil {
		return nil, rerr
	}
	res.Status = st
	var exit *sys.ExitError
	waiting := q.Action == "up" && st.State == "NeedsLogin" && st.AuthURL != "" && (gaveUp || errors.As(err, &exit) && timedOut(exit.Stderr+" "+string(out)))
	if err != nil && !waiting {
		return nil, fmt.Errorf("tailscale %s: %s", q.Action, strings.TrimSpace(redact(err.Error(), q.AuthKey)))
	}
	return res, nil
}

// upWait is how long a plain tailscale up may take: it has no --timeout
// (that would count as a setting), and waits for a sign-in when its key
// has expired.
var upWait = 15 * time.Second

// apply runs a change's steps. gaveUp: a plain up was still waiting.
func (m *Manager) apply(ctx context.Context, list []steps.Step, authKey string) (out []byte, gaveUp bool, err error) {
	for _, s := range list {
		var b []byte
		switch {
		case s.Path != "":
			err = m.Host.WriteFile(s.Path, s.Data)
		case authKey != "":
			b, err = m.Host.RunInput(ctx, []byte(authKey), s.Cmd[0], s.Cmd[1:]...)
		case slices.Equal(s.Cmd, []string{"tailscale", "up"}):
			c, cancel := context.WithTimeout(ctx, upWait)
			b, err = m.Host.Run(c, "tailscale", "up")
			gaveUp = err != nil && c.Err() != nil
			cancel()
		default:
			b, err = m.Host.Run(ctx, s.Cmd[0], s.Cmd[1:]...)
		}
		out = append(out, b...)
		if err != nil {
			return out, gaveUp, err
		}
	}
	return out, false, nil
}

// timedOut reports whether tailscale up gave up waiting. tailscale prints
// "timeout waiting for Tailscale service to enter a Running state"; older
// releases said "timed out".
func timedOut(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "timeout waiting") || strings.Contains(s, "timed out")
}

func redact(s, key string) string {
	if key == "" {
		return s
	}
	return strings.ReplaceAll(s, key, "tskey-…")
}
