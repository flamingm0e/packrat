// Package zerotier is Network › Remote access's ZeroTier (Phase 10,
// owner 2026-12-14; design NetworkZeroTier.dc.html): installed from
// ZeroTier's signed package repository as a job (an installed one is
// used as it is), joined to networks by their ID, each network's routes
// and DNS settings, the peers this NAS sees, leave and remove.
package zerotier

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"

	"packrat/internal/jobs"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

// ErrInput is a request that can't be done as asked.
var ErrInput = errors.New("invalid request")

// ErrStale: what's planned changed since the plan was reviewed (409
// plan_changed): plan it again and show the new plan.
var ErrStale = errors.New("review the new plan and apply again")

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// Manager reads and changes ZeroTier.
type Manager struct {
	Host     sys.Runner
	Platform platform.Info
	Jobs     *jobs.Runner
}

// Status is GET /api/v1/zerotier.
type Status struct {
	// Supported: Packrat installs ZeroTier on this platform.
	Supported bool `json:"supported"`
	Installed bool `json:"installed"`
	Running   bool `json:"running"` // zerotier-one
	// Online: zerotier-one reaches ZeroTier's root servers.
	Online   bool      `json:"online"`
	NodeID   string    `json:"node_id,omitempty"`
	Version  string    `json:"version,omitempty"`
	Port     int       `json:"port,omitempty"`
	Networks []Network `json:"networks"`
	// Peers: the other ZeroTier nodes this NAS talks to (root servers left
	// out), by node ID: names live in the network's controller.
	Peers []Peer `json:"peers"`
	// Error: zerotier-cli's answer when it can't be read.
	Error string `json:"error,omitempty"`
	// Job is the setup or removal job that waits or runs.
	Job *jobs.Job `json:"job,omitempty"`
	// listed: zerotier-cli listed the networks this NAS is on (an empty
	// list included); without it Networks is unknown, not empty.
	listed bool
	// listErr: why the networks couldn't be listed.
	listErr string
}

// Network is a joined network, as zerotier-cli -j listnetworks has it.
type Network struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Status: OK, REQUESTING_CONFIGURATION, ACCESS_DENIED (waiting for
	// the controller to approve this node), NOT_FOUND, PORT_ERROR,
	// CLIENT_TOO_OLD.
	Status    string   `json:"status"`
	Type      string   `json:"type,omitempty"` // PRIVATE or PUBLIC
	Interface string   `json:"interface,omitempty"`
	Addresses []string `json:"addresses"`
	Routes    []Route  `json:"routes"`
	// UseRoutes and UseDNS: the controller's routes and DNS are used
	// (allowManaged, allowDNS). Global and default routes never are.
	UseRoutes bool     `json:"use_routes"`
	UseDNS    bool     `json:"use_dns"`
	DNS       []string `json:"dns"`
	// Warnings: a route over one of the NAS's own networks, a global or
	// default route allowed outside Packrat.
	Warnings []string `json:"warnings"`
}

// Route is one the network's controller hands out.
type Route struct {
	Target string `json:"target"`
	Via    string `json:"via,omitempty"`
}

// Peer is another node, as zerotier-cli -j peers has it.
type Peer struct {
	Node string `json:"node"`
	// Path: direct (straight to it, at Endpoint) or relay (through
	// ZeroTier's root servers: no direct path yet).
	Path     string `json:"path"`
	Endpoint string `json:"endpoint,omitempty"`
	// LatencyMS: -1 when ZeroTier hasn't measured it.
	LatencyMS int    `json:"latency_ms"`
	Version   string `json:"version,omitempty"`
}

type infoJSON struct {
	Address string `json:"address"`
	Online  bool   `json:"online"`
	Version string `json:"version"`
	Config  struct {
		Settings struct {
			PrimaryPort int `json:"primaryPort"`
		} `json:"settings"`
	} `json:"config"`
}

type networkJSON struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Status       string   `json:"status"`
	Type         string   `json:"type"`
	Device       string   `json:"portDeviceName"`
	Addresses    []string `json:"assignedAddresses"`
	AllowManaged bool     `json:"allowManaged"`
	AllowDNS     bool     `json:"allowDNS"`
	AllowGlobal  bool     `json:"allowGlobal"`
	AllowDefault bool     `json:"allowDefault"`
	DNS          struct {
		Domain  string   `json:"domain"`
		Servers []string `json:"servers"`
	} `json:"dns"`
	Routes []struct {
		Target string  `json:"target"`
		Via    *string `json:"via"`
	} `json:"routes"`
}

type peerJSON struct {
	Address string `json:"address"`
	Latency int    `json:"latency"`
	Role    string `json:"role"`
	Version string `json:"version"`
	Paths   []struct {
		Active    bool   `json:"active"`
		Expired   bool   `json:"expired"`
		Preferred bool   `json:"preferred"`
		Address   string `json:"address"`
	} `json:"paths"`
}

func (p peerJSON) peer() Peer {
	o := Peer{Node: p.Address, Path: "relay", LatencyMS: p.Latency}
	if p.Latency < 0 {
		o.LatencyMS = -1
	}
	if !strings.HasPrefix(p.Version, "-") {
		o.Version = p.Version
	}
	for _, x := range p.Paths {
		if x.Active && !x.Expired && (o.Endpoint == "" || x.Preferred) {
			o.Path, o.Endpoint = "direct", x.Address
		}
	}
	return o
}

// Supported: EL (and Fedora) and Debian, with their package managers.
func supported(p platform.Info) bool {
	return p.Supported && (p.Family == platform.FamilyEL || p.Family == platform.FamilyDebian)
}

// Read reads ZeroTier's state. Allowed in read-only mode.
func (m *Manager) Read(ctx context.Context) (*Status, error) {
	st := &Status{Supported: supported(m.Platform), Networks: []Network{}, Peers: []Peer{}}
	if _, err := m.Host.ModTime("/usr/sbin/zerotier-one"); err == nil {
		st.Installed = true
		out, _ := m.Host.Run(ctx, "systemctl", "is-active", "zerotier-one")
		st.Running = strings.TrimSpace(string(out)) == "active"
	}
	if st.Running {
		out, err := m.Host.Run(ctx, "zerotier-cli", "-j", "info")
		var in infoJSON
		if err != nil || json.Unmarshal(out, &in) != nil || in.Address == "" {
			st.Error = cliError(out, err)
		} else {
			st.NodeID, st.Online, st.Version, st.Port = in.Address, in.Online, in.Version, in.Config.Settings.PrimaryPort
			lan := lanNets(ctx, m.Host)
			out, err := m.Host.Run(ctx, "zerotier-cli", "-j", "listnetworks")
			var ns []networkJSON
			switch {
			case err != nil:
				st.listErr = cliError(out, err)
			case !strings.HasPrefix(strings.TrimSpace(string(out)), "[") || json.Unmarshal(out, &ns) != nil:
				// only a JSON list (an empty one included) says which
				// networks this NAS is on
				st.listErr = "zerotier-cli listnetworks gave an answer Packrat can't read"
			default:
				st.listed = true
				for _, n := range ns {
					st.Networks = append(st.Networks, n.network(lan))
				}
			}
			if out, err := m.Host.Run(ctx, "zerotier-cli", "-j", "peers"); err == nil {
				var ps []peerJSON
				if json.Unmarshal(out, &ps) == nil {
					for _, p := range ps {
						if p.Role == "LEAF" {
							st.Peers = append(st.Peers, p.peer())
						}
					}
				}
			}
			sort.Slice(st.Peers, func(i, j int) bool {
				a, b := st.Peers[i], st.Peers[j]
				if (a.Path == "direct") != (b.Path == "direct") {
					return a.Path == "direct"
				}
				return a.Node < b.Node
			})
		}
	}
	if m.Jobs != nil {
		if act, err := m.Jobs.Store.Active(); err == nil {
			for _, j := range act {
				if j.Task == "install-zerotier" || j.Task == "remove-zerotier" {
					st.Job = j
				}
			}
		}
	}
	return st, nil
}

func cliError(out []byte, err error) string {
	s := strings.TrimSpace(string(out))
	var exit *sys.ExitError
	if errors.As(err, &exit) && strings.TrimSpace(exit.Stderr) != "" {
		s = strings.TrimSpace(exit.Stderr)
	}
	if s == "" && err != nil {
		s = err.Error()
	}
	if s == "" {
		s = "zerotier-cli gave no answer"
	}
	return s
}

func (n networkJSON) network(lan []lanNet) Network {
	o := Network{ID: n.ID, Name: n.Name, Status: n.Status, Type: n.Type, Interface: n.Device, Addresses: append([]string{}, n.Addresses...),
		Routes: []Route{}, UseRoutes: n.AllowManaged, UseDNS: n.AllowDNS, DNS: append([]string{}, n.DNS.Servers...), Warnings: []string{}}
	for _, r := range n.Routes {
		x := Route{Target: r.Target}
		if r.Via != nil {
			x.Via = *r.Via
		}
		o.Routes = append(o.Routes, x)
	}
	// With the network's routes used (allowManaged, which also puts its
	// addresses on the interface), both the subnets of the addresses it
	// assigns and its routes' destinations are checked against the NAS's
	// own networks, each subnet once.
	if n.AllowManaged {
		seen := []netip.Prefix{}
		overlap := func(p netip.Prefix) *lanNet {
			p = p.Masked()
			if slices.Contains(seen, p) {
				return nil
			}
			seen = append(seen, p)
			for i := range lan {
				if lan[i].p.Overlaps(p) {
					return &lan[i]
				}
			}
			return nil
		}
		for _, a := range n.Addresses {
			if p, err := netip.ParsePrefix(a); err == nil {
				if l := overlap(p); l != nil {
					o.Warnings = append(o.Warnings, fmt.Sprintf("Its network %s (this NAS's address %s) overlaps %s's network %s: traffic for your own network may go over ZeroTier. Give the network a different subnet in its controller, or turn off Use the network's routes.", p.Masked(), a, l.iface, l.p))
				}
			}
		}
		for _, r := range n.Routes {
			if p, err := netip.ParsePrefix(r.Target); err == nil {
				if l := overlap(p); l != nil {
					o.Warnings = append(o.Warnings, fmt.Sprintf("Its route to %s overlaps %s's network %s: traffic for your own network may go over ZeroTier. Change the route in the network's controller, or turn off Use the network's routes.", r.Target, l.iface, l.p))
				}
			}
		}
	}
	if n.AllowGlobal || n.AllowDefault {
		o.Warnings = append(o.Warnings, "Global or default routes are allowed on it (set outside Packrat): saving its settings here turns them off.")
	}
	return o
}

type lanNet struct {
	p     netip.Prefix
	iface string
}

// lanNets: the NAS's own networks, not ZeroTier's, the VPNs' or the
// container bridges'.
func lanNets(ctx context.Context, h sys.Runner) []lanNet {
	out, err := h.Run(ctx, "ip", "-j", "addr", "show")
	if err != nil {
		return nil
	}
	var ifs []struct {
		Name  string `json:"ifname"`
		Addrs []struct {
			Local  string `json:"local"`
			Prefix int    `json:"prefixlen"`
			Scope  string `json:"scope"`
		} `json:"addr_info"`
	}
	if json.Unmarshal(out, &ifs) != nil {
		return nil
	}
	var nets []lanNet
	for _, i := range ifs {
		if i.Name == "lo" || sys.ZeroTierIface(i.Name) || slices.ContainsFunc([]string{"docker", "br-", "veth", "virbr", "tailscale", "wg", "cni", "podman", "lxc"}, func(p string) bool { return strings.HasPrefix(i.Name, p) }) {
			continue
		}
		for _, a := range i.Addrs {
			ip, err := netip.ParseAddr(a.Local)
			if a.Scope != "global" || err != nil {
				continue
			}
			if p, err := ip.Prefix(a.Prefix); err == nil && p.Bits() > 0 {
				nets = append(nets, lanNet{p, i.Name})
			}
		}
	}
	return nets
}

// Request is a change: setup (install, as a job), join, set (a joined
// network's routes and DNS settings), leave, remove (as a job).
type Request struct {
	Action string `json:"action"`
	// Network: the 16-character network ID (join, set, leave; setup: the
	// one to join once it's installed, optional).
	Network string `json:"network,omitempty"`
	// Routes: use the network's routes (default on); DNS: its DNS
	// servers (default off).
	Routes   *bool  `json:"routes,omitempty"`
	DNS      bool   `json:"dns,omitempty"`
	Revision string `json:"revision,omitempty"`
}

// Plan is a planned change.
type Plan struct {
	Action   string   `json:"action"`
	Commands []string `json:"commands"`
	// Then: what's run once the setup job is done (joining the network).
	Then     []string `json:"then"`
	Notes    []string `json:"notes"`
	Revision string   `json:"revision"`
	Pkr      string   `json:"pkr"`
	steps    []jobs.Step
	run      [][]string
}

func (q Request) routes() bool { return q.Routes == nil || *q.Routes }

func bit(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// joinCmds: join (unless only its settings change), then its settings.
func joinCmds(q Request, join bool) [][]string {
	var c [][]string
	if join {
		c = append(c, []string{"join", q.Network})
	}
	return append(c, []string{"set", q.Network, "allowManaged=" + bit(q.routes())}, []string{"set", q.Network, "allowDNS=" + bit(q.DNS)},
		[]string{"set", q.Network, "allowGlobal=0"}, []string{"set", q.Network, "allowDefault=0"})
}

func (m *Manager) setupSteps() []jobs.Step {
	unit := func(label string, cmd ...string) jobs.Step { return jobs.Step{Kind: "unit", Label: label, Cmd: cmd} }
	var s []jobs.Step
	if m.Platform.Family == platform.FamilyDebian {
		s = append(s,
			unit("download ZeroTier's signing key", "curl", "-fsSL", "--proto", "=https", "--create-dirs", "-o", sys.ZeroTierKeyFile, sys.ZeroTierKeyURL),
			jobs.Step{Kind: "file", Label: "add ZeroTier's repository", Dir: sys.ZeroTierSourcesFile, New: sys.ZeroTierSources(m.Platform.Codename)},
			unit("read the package lists", "env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "update"),
			unit("install zerotier-one", "env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y", "zerotier-one"))
	} else {
		s = append(s, jobs.Step{Kind: "file", Label: "add ZeroTier's repository", Dir: sys.ZeroTierRepoFile, New: sys.ZeroTierRepo(m.Platform.Fedora())},
			unit("install zerotier-one", "dnf", "install", "-y", "zerotier-one"))
	}
	return append(s, unit("start zerotier-one", "systemctl", "enable", "--now", "zerotier-one"))
}

func (m *Manager) removeSteps(st *Status) []jobs.Step {
	unit := func(label string, cmd ...string) jobs.Step { return jobs.Step{Kind: "unit", Label: label, Cmd: cmd} }
	var s []jobs.Step
	for _, n := range st.Networks {
		s = append(s, unit("leave "+n.ID, "zerotier-cli", "leave", n.ID))
	}
	s = append(s, unit("stop zerotier-one", "systemctl", "disable", "--now", "zerotier-one"))
	if m.Platform.Family == platform.FamilyDebian {
		return append(s, unit("remove zerotier-one", "env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "remove", "-y", "zerotier-one"),
			unit("remove ZeroTier's repository", "rm", "-f", sys.ZeroTierSourcesFile), unit("remove its signing key", "rm", "-f", sys.ZeroTierKeyFile))
	}
	return append(s, unit("remove zerotier-one", "dnf", "remove", "-y", "zerotier-one"), unit("remove ZeroTier's repository", "rm", "-f", sys.ZeroTierRepoFile))
}

// PkrFlags: the pkr flags for a request's non-default settings
// (--use-routes off, --use-dns on), as the plan reviewed them.
func (q Request) PkrFlags() string {
	s := ""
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
	if st.Job != nil {
		return nil, inputErr("job %d (%s) is setting ZeroTier up or removing it: wait for it", st.Job.ID, st.Job.Title)
	}
	q.Network = strings.ToLower(strings.TrimSpace(q.Network))
	if q.Network != "" && !sys.ZeroTierNetwork(q.Network) {
		return nil, inputErr("a network ID is 16 characters, 0-9 and a-f (such as 8056c2e21c000001)")
	}
	joined := func() *Network {
		for i := range st.Networks {
			if st.Networks[i].ID == q.Network {
				return &st.Networks[i]
			}
		}
		return nil
	}
	pl := &Plan{Action: q.Action, Commands: []string{}, Then: []string{}, Notes: []string{}}
	ready := func() error {
		if !st.Installed || !st.Running {
			return inputErr("ZeroTier isn't installed and running: set it up first")
		}
		if st.NodeID == "" {
			return inputErr("ZeroTier doesn't answer: %s", st.Error)
		}
		return nil
	}
	switch q.Action {
	case "setup":
		if !st.Supported {
			return nil, inputErr("Packrat sets ZeroTier up on EL10, Fedora and Debian 13 only, for now")
		}
		if st.Installed {
			return nil, inputErr("ZeroTier is installed already: join a network")
		}
		pl.steps = m.setupSteps()
		repo := "download.zerotier.com"
		if m.Platform.Family == platform.FamilyEL && !m.Platform.Fedora() {
			repo += ", its EL9 packages: ZeroTier publishes none for EL10 yet"
		}
		pl.Notes = append(pl.Notes, "Runs as a job: adds ZeroTier's package repository ("+repo+"; "+map[bool]string{true: "apt", false: "dnf"}[m.Platform.Family == platform.FamilyDebian]+" checks its packages against ZeroTier's signing key), installs zerotier-one and starts it.",
			"ZeroTier One is free for non-commercial use; commercial use needs a ZeroTier plan (its license: Source-Available, Non-Commercial).",
			"Nothing opens on your router: ZeroTier finds its way out over UDP 9993.")
		if q.Network != "" {
			for _, c := range joinCmds(q, true) {
				pl.Then = append(pl.Then, "zerotier-cli "+strings.Join(c, " "))
			}
			pl.Notes = append(pl.Notes, "Then it joins "+q.Network+": approve this NAS in the network's controller (ZeroTier Central, or your own).")
		}
		pl.Pkr = "pkr zerotier setup"
		if q.Network != "" {
			// --wait: the join comes after the setup job, so without it
			// pkr would leave once installing has started
			pl.Pkr += " --join " + q.Network + " --wait" + q.PkrFlags()
		}
	case "join", "set":
		if err := ready(); err != nil {
			return nil, err
		}
		if q.Network == "" {
			return nil, inputErr("which network? Give its ID")
		}
		n := joined()
		if q.Action == "join" && n != nil {
			return nil, inputErr("this NAS is on %s already", q.Network)
		}
		if q.Action == "set" && n == nil {
			return nil, inputErr("this NAS isn't on %s", q.Network)
		}
		pl.run = joinCmds(q, q.Action == "join")
		if q.Action == "join" {
			pl.Notes = append(pl.Notes, "Then approve this NAS (node "+st.NodeID+") in the network's controller: ZeroTier Central, or your own. Until then it waits for approval.")
		}
		if q.routes() {
			pl.Notes = append(pl.Notes, "The network's routes are used, to reach networks behind it; global and default routes never are.")
		}
		if q.DNS {
			pl.Notes = append(pl.Notes, "The network's DNS servers are used for its domain. ZeroTier applies them through systemd-resolved; without it they're not used.")
		}
		pl.Pkr = "pkr zerotier " + q.Action + " " + q.Network + q.PkrFlags()
	case "leave":
		if err := ready(); err != nil {
			return nil, err
		}
		n := joined()
		if n == nil {
			return nil, inputErr("this NAS isn't on %s", q.Network)
		}
		pl.run = [][]string{{"leave", q.Network}}
		name := q.Network
		if n.Name != "" {
			name = n.Name + " (" + q.Network + ")"
		}
		pl.Notes = append(pl.Notes, "Leaves "+name+": its devices lose the NAS until it joins again. The controller still lists this NAS as a member; remove it there too if it's for good.")
		pl.Pkr = "pkr zerotier leave " + q.Network
	case "remove":
		if !st.Installed {
			return nil, inputErr("ZeroTier isn't installed")
		}
		if !st.Supported {
			return nil, inputErr("Packrat removes ZeroTier on EL10, Fedora and Debian 13 only")
		}
		// Removing leaves every network first: refused when which ones
		// can't be read, rather than removing ZeroTier still on them.
		if !st.Running {
			return nil, inputErr("zerotier-one isn't running, so Packrat can't read which networks this NAS is on to leave them first: start it (systemctl start zerotier-one) and plan the removal again")
		}
		if !st.listed {
			why := st.listErr
			if st.NodeID == "" {
				why = st.Error
			}
			return nil, inputErr("Packrat can't read which networks this NAS is on to leave them first (%s): get zerotier-one answering and plan the removal again", why)
		}
		pl.steps = m.removeSteps(st)
		pl.Notes = append(pl.Notes, "Runs as a job: leaves every network, stops and removes zerotier-one and its package repository. Its identity stays in /var/lib/zerotier-one, so setting it up again keeps node ID "+dash(st.NodeID)+".")
		pl.Pkr = "pkr zerotier remove"
	default:
		return nil, inputErr("action: setup, join, set, leave or remove")
	}
	for _, s := range pl.steps {
		pl.Commands = append(pl.Commands, s.Text())
	}
	for _, c := range pl.run {
		pl.Commands = append(pl.Commands, "zerotier-cli "+strings.Join(c, " "))
	}
	sum := sha256.Sum256([]byte(q.Action + "\n" + strings.Join(pl.Commands, "\n") + "\n" + strings.Join(pl.Then, "\n")))
	pl.Revision = hex.EncodeToString(sum[:8])
	return pl, nil
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// Result is a change made: a job (setup, remove), or ZeroTier's state
// after join, set or leave.
type Result struct {
	Job    *jobs.Job `json:"job,omitempty"`
	Status *Status   `json:"status,omitempty"`
}

// Apply makes a planned change after checking it's the one reviewed.
func (m *Manager) Apply(ctx context.Context, q Request, user string) (*Result, error) {
	pl, err := m.PlanChange(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" || q.Revision != pl.Revision {
		return nil, fmt.Errorf("ZeroTier changed since you reviewed this plan: %w", ErrStale)
	}
	if len(pl.steps) > 0 {
		if m.Jobs == nil {
			return nil, inputErr("jobs aren't available")
		}
		title := map[string]string{"setup": "Set up ZeroTier", "remove": "Remove ZeroTier"}[q.Action]
		task := map[string]string{"setup": "install-zerotier", "remove": "remove-zerotier"}[q.Action]
		j, err := m.Jobs.SubmitDiskJob(ctx, jobs.DiskJob{Task: task, Title: title, Disks: []string{"system packages"}, Steps: pl.steps}, user)
		if err != nil {
			return nil, err
		}
		return &Result{Job: j}, nil
	}
	ctx = context.WithoutCancel(ctx)
	for _, c := range pl.run {
		if out, err := m.Host.Run(ctx, "zerotier-cli", c...); err != nil {
			return nil, fmt.Errorf("zerotier-cli %s: %s", strings.Join(c, " "), cliError(out, err))
		}
	}
	st, err := m.Read(ctx)
	if err != nil {
		return nil, err
	}
	return &Result{Status: st}, nil
}
