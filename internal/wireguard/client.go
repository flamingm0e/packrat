package wireguard

// Connections to other sites (Phase 10, owner 2026-12-12, #182; design
// NetworkWireGuardClient.dc.html): the NAS as a WireGuard client of a
// server elsewhere, such as a backup box at another house or a VPS. Split
// tunnel only: the networks listed reach it, never all traffic. Each
// connection is its own interface (wg1 … wg9) from wg-quick, in
// firewalld's drop zone (nothing comes in), brought up with a 60-second
// rollback that a person keeps.
//
// The private key (and a preshared key) come from the config the other
// side made; they go only into /etc/wireguard/wgN.conf (root only) and
// are never shown again or kept anywhere else.

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/notify"
	"packrat/internal/platform"
	"packrat/internal/steps"
	"packrat/internal/sys"
)

// RollbackSeconds is how long a connection waits to be kept.
const RollbackSeconds = 60

// StaleAfter: a kept connection with no handshake for this long alerts.
// The keepalive makes a handshake every two minutes while it works.
const StaleAfter = 10 * time.Minute

// Connections is GET /api/v1/wireguard/connections.
type Connections struct {
	Supported bool `json:"supported"`
	// Tools: wireguard-tools is installed (else action install first).
	Tools bool `json:"tools"`
	// Firewall: firewalld runs, so each interface goes in its drop zone.
	Firewall    bool         `json:"firewall"`
	Connections []Connection `json:"connections"`
	Job         *jobs.Job    `json:"job,omitempty"`
}

// Connection is one connection with its state.
type Connection struct {
	config.WGConnection
	Running bool `json:"running"`
	// Waiting: the rollback timer runs; Keep before RollbackUntil.
	Waiting bool `json:"waiting"`
	// RolledBack: it came down by itself, not kept in time.
	RolledBack    bool       `json:"rolled_back"`
	LastHandshake *time.Time `json:"last_handshake,omitempty"`
	// InDrop: while firewalld runs, whether its drop zone lists the
	// interface now (nil: firewalld isn't running), so the page says what
	// is, not what should be (#238).
	InDrop   *bool `json:"in_drop,omitempty"`
	Received int64 `json:"received"`
	Sent     int64 `json:"sent"`
}

// ConnRequest is a change: install, connect (name, conf), keep, undo, down,
// up, remove (name).
type ConnRequest struct {
	Action   string `json:"action"`
	Name     string `json:"name,omitempty"`
	Conf     string `json:"conf,omitempty"` // connect: the config from the other side
	Revision string `json:"revision,omitempty"`
}

// ConnPlan is a planned change. Read is what Packrat read from the config
// (connect): never its keys.
type ConnPlan struct {
	Plan
	Read *config.WGConnection `json:"read,omitempty"`
}

// ConnResult is a change made.
type ConnResult struct {
	Job        *jobs.Job   `json:"job,omitempty"`
	Log        []string    `json:"log,omitempty"`
	Connection *Connection `json:"connection,omitempty"`
}

// parsed is an imported config: the record, its keys and what was left out.
type parsed struct {
	rec       config.WGConnection
	private   string
	preshared string
	dropped   []string
}

func keyOK(k string) bool {
	b, err := base64.StdEncoding.DecodeString(k)
	return err == nil && len(b) == 32
}

// endpointHostPort: host:port, [v6]:port; a name or an address.
func endpointHostPort(s string) bool {
	h, p, err := net.SplitHostPort(s)
	if err != nil {
		return false
	}
	n, err := strconv.Atoi(p)
	return err == nil && n > 0 && n < 65536 && strconv.Itoa(n) == p && endpointOK(h)
}

func splitList(v string) []string {
	var out []string
	for _, f := range strings.Split(v, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// parseConf reads a wg-quick config with one [Peer]. It refuses what
// would run commands or route everything, and leaves out DNS and
// ListenPort with a note.
func parseConf(text string) (*parsed, error) {
	p := &parsed{rec: config.WGConnection{Keepalive: 25}}
	section, peers, keepalive := "", 0, false
	sc := bufio.NewScanner(strings.NewReader(text))
	for n := 1; sc.Scan(); n++ {
		l := strings.TrimSpace(sc.Text())
		if i := strings.IndexAny(l, "#;"); i >= 0 {
			l = strings.TrimSpace(l[:i])
		}
		if l == "" {
			continue
		}
		if strings.HasPrefix(l, "[") {
			section = strings.ToLower(strings.Trim(l, "[] "))
			switch section {
			case "interface":
			case "peer":
				if peers++; peers > 1 {
					return nil, inputErr("the config has more than one [Peer]: Packrat connects to one server per connection")
				}
			default:
				return nil, inputErr("line %d: Packrat doesn't know the section %s", n, l)
			}
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok || section == "" {
			return nil, inputErr("line %d isn't a setting of [Interface] or [Peer]", n)
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		switch section + "." + k {
		case "interface.privatekey":
			if !keyOK(v) {
				return nil, inputErr("PrivateKey isn't a WireGuard key")
			}
			p.private = v
		case "interface.address":
			for _, a := range splitList(v) {
				pr, err := netip.ParsePrefix(a)
				if err != nil {
					ad, err2 := netip.ParseAddr(a)
					if err2 != nil {
						return nil, inputErr("Address %q isn't an address like 10.20.0.2/32", a)
					}
					pr = netip.PrefixFrom(ad, ad.BitLen())
				}
				p.rec.Address = append(p.rec.Address, pr.String())
			}
		case "interface.mtu":
			m, err := strconv.Atoi(v)
			if err != nil || m < 1280 || m > 9000 {
				return nil, inputErr("MTU is from 1280 to 9000")
			}
			p.rec.MTU = m
		case "interface.dns":
			p.dropped = append(p.dropped, "DNS = "+v+" is left out, so the NAS keeps its own DNS.")
		case "interface.listenport":
			p.dropped = append(p.dropped, "ListenPort is left out: the NAS only dials out on this connection.")
		case "interface.preup", "interface.postup", "interface.predown", "interface.postdown":
			return nil, inputErr("the config runs commands (%s): Packrat doesn't run commands from an imported config. Remove the line and try again", k)
		case "peer.publickey":
			if !keyOK(v) {
				return nil, inputErr("the [Peer]'s PublicKey isn't a WireGuard key")
			}
			p.rec.PublicKey = v
		case "peer.presharedkey":
			if !keyOK(v) {
				return nil, inputErr("PresharedKey isn't a WireGuard key")
			}
			p.preshared, p.rec.Preshared = v, true
		case "peer.endpoint":
			if !endpointHostPort(v) {
				return nil, inputErr("Endpoint %q isn't a host and port, like backup.example.net:51820", v)
			}
			p.rec.Endpoint = strings.ToLower(v)
		case "peer.allowedips":
			for _, a := range splitList(v) {
				pr, err := netip.ParsePrefix(a)
				if err != nil {
					return nil, inputErr("AllowedIPs %q isn't a network like 10.50.0.0/24", a)
				}
				p.rec.AllowedIPs = append(p.rec.AllowedIPs, pr.Masked().String())
			}
		case "peer.persistentkeepalive":
			s, err := strconv.Atoi(v)
			if v == "off" {
				s, err = 0, nil
			}
			if err != nil || s < 0 || s > 600 {
				return nil, inputErr("PersistentKeepalive is seconds, up to 600")
			}
			keepalive = true
			p.rec.Keepalive = s
		default:
			return nil, inputErr("Packrat doesn't use %s in [%s]: remove the line and try again", strings.TrimSpace(strings.SplitN(sc.Text(), "=", 2)[0]), section)
		}
	}
	if sc.Err() != nil {
		return nil, inputErr("could not read the entire WireGuard config: check for overlong lines")
	}
	switch {
	case p.private == "":
		return nil, inputErr("the config has no PrivateKey: it's the [Interface] the other side made for this NAS")
	case len(p.rec.Address) == 0:
		return nil, inputErr("the config has no Address: this NAS's address in the tunnel, like 10.20.0.2/32")
	case peers == 0 || p.rec.PublicKey == "":
		return nil, inputErr("the config has no [Peer] with the other side's PublicKey")
	case p.rec.Endpoint == "":
		return nil, inputErr("the [Peer] has no Endpoint: the NAS dials the other side, so it needs its address and port")
	case len(p.rec.AllowedIPs) == 0:
		return nil, inputErr("the [Peer] has no AllowedIPs: the networks the NAS reaches through it")
	}
	if !keepalive || p.rec.Keepalive == 0 {
		p.rec.Keepalive = 25
		p.dropped = append(p.dropped, "PersistentKeepalive is 25 seconds, so the connection stays up behind NAT and Packrat notices when it stops.")
	}
	for _, a := range p.rec.AllowedIPs {
		pr := netip.MustParsePrefix(a)
		if pr.Bits() == 0 {
			return nil, inputErr("AllowedIPs = %s would send all of the NAS's traffic through the tunnel. Packrat connects only to the networks you list, so the NAS stays reachable on your LAN: replace it with the other site's networks, such as 10.50.0.0/24", a)
		}
		if (pr.Addr().Is4() && pr.Bits() < 8) || (pr.Addr().Is6() && pr.Bits() < 16) {
			return nil, inputErr("AllowedIPs = %s is most of the internet: Packrat connects only to the other site's networks, such as 10.50.0.0/24", a)
		}
	}
	return p, nil
}

// conf is wgN.conf as Packrat writes it.
func (p *parsed) conf() string {
	r := p.rec
	var b strings.Builder
	fmt.Fprintf(&b, "# Network > Remote access: the connection %s to %s. Written by Packrat; it holds\n# this NAS's private key (root only). Change it in Packrat: edits here are replaced.\n", r.Name, r.Endpoint)
	fmt.Fprintf(&b, "[Interface]\nPrivateKey = %s\nAddress = %s\n", p.private, strings.Join(r.Address, ", "))
	if r.MTU > 0 {
		fmt.Fprintf(&b, "MTU = %d\n", r.MTU)
	}
	fmt.Fprintf(&b, "\n[Peer]\nPublicKey = %s\n", r.PublicKey)
	if p.preshared != "" {
		fmt.Fprintf(&b, "PresharedKey = %s\n", p.preshared)
	}
	fmt.Fprintf(&b, "Endpoint = %s\nAllowedIPs = %s\nPersistentKeepalive = %d\n", r.Endpoint, strings.Join(r.AllowedIPs, ", "), r.Keepalive)
	return b.String()
}

// tailscale's ranges: a tailscale interface carries a /32 of its own.
var tailscaleNets = []string{"100.64.0.0/10", "fd7a:115c:a1e0::/48"}

// usedNets is what a connection mustn't overlap: the NAS's own networks
// (every interface's, except loopback), the WireGuard server's
// and its LAN, and the other connections'.
func (m *Manager) usedNets(ctx context.Context, conns []config.WGConnection, except string) (map[string]string, error) {
	used := map[string]string{} // network → what it is
	out, err := m.Host.Run(ctx, "ip", "-j", "addr", "show")
	if err != nil {
		return nil, fmt.Errorf("checking local networks: %w", err)
	}
	var ifs []struct {
		Name  string `json:"ifname"`
		Addrs []struct {
			Local  string `json:"local"`
			Prefix int    `json:"prefixlen"`
			Scope  string `json:"scope"`
		} `json:"addr_info"`
	}
	if json.Unmarshal(out, &ifs) != nil || len(ifs) == 0 {
		return nil, inputErr("cannot check local networks: invalid interface inventory")
	}
	for _, i := range ifs {
		if i.Name == "" || i.Addrs == nil {
			return nil, inputErr("incomplete interface inventory")
		}
		if i.Name == "lo" {
			continue
		}
		if strings.HasPrefix(i.Name, "tailscale") {
			for _, n := range tailscaleNets {
				used[n] = "Tailscale"
			}
			continue
		}
		for _, a := range i.Addrs {
			if a.Scope != "global" {
				continue
			}
			ip, err := netip.ParseAddr(a.Local)
			if err != nil {
				return nil, err
			}
			p, err := ip.Prefix(a.Prefix)
			if err != nil || p.Bits() == 0 {
				return nil, inputErr("invalid prefix on %s", i.Name)
			}
			used[p.String()] = "this NAS's network on " + i.Name
		}
	}
	s, err := m.Store.WireGuard()
	if err != nil {
		return nil, err
	}
	if s != nil {
		used[s.Network] = "the WireGuard server's VPN network"
		for _, n := range s.ReachLAN {
			used[n] = "the LAN the WireGuard server's devices reach"
		}
	}
	if err := addClientNetworks(used, conns, except); err != nil {
		return nil, err
	}
	return used, nil
}

func addClientNetworks(used map[string]string, conns []config.WGConnection, except string) error {
	for _, c := range conns {
		if c.Name == except {
			continue
		}
		for _, n := range append(slices.Clone(c.AllowedIPs), c.Address...) {
			p, err := netip.ParsePrefix(n)
			if err != nil {
				return err
			}
			used[p.Masked().String()] = "the connection " + c.Name
		}
	}
	return nil
}

func (m *Manager) checkNetworks(ctx context.Context, conns []config.WGConnection, rec config.WGConnection) error {
	used, err := m.usedNets(ctx, conns, rec.Name)
	if err != nil {
		return err
	}
	for _, n := range append(slices.Clone(rec.AllowedIPs), rec.Address...) {
		if k, what := overlap(n, used); k != "" {
			return inputErr("%s overlaps %s (%s): Packrat won't route it through the tunnel. Ask the other side for a network that doesn't clash", n, k, what)
		}
	}
	return nil
}

func overlap(n string, used map[string]string) (string, string) {
	p, err := netip.ParsePrefix(n)
	if err != nil {
		return "", ""
	}
	keys := make([]string, 0, len(used))
	for k := range used {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if q, err := netip.ParsePrefix(k); err == nil && q.Overlaps(p.Masked()) {
			return k, used[k]
		}
	}
	return "", ""
}

// connState reads one connection: its unit, its timer, its handshake.
func (m *Manager) connState(ctx context.Context, c config.WGConnection) Connection {
	st := Connection{WGConnection: c}
	out, _ := m.Host.Run(ctx, "systemctl", "is-active", sys.WGClientUnit(c.Interface))
	st.Running = strings.TrimSpace(string(out)) == "active"
	if !c.RollbackUntil.IsZero() {
		out, _ := m.Host.Run(ctx, "systemctl", "is-active", sys.WGRollbackUnit(c.Interface)+".timer")
		st.Waiting = strings.TrimSpace(string(out)) == "active"
		st.RolledBack = !st.Waiting && !st.Running
	}
	if st.Running {
		if out, err := m.Host.Run(ctx, "wg", "show", c.Interface, "dump"); err == nil {
			for i, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				f := strings.Split(l, "\t")
				if i == 0 || len(f) < 7 {
					continue
				}
				if s, err := strconv.ParseInt(f[4], 10, 64); err == nil && s > 0 {
					t := time.Unix(s, 0).UTC()
					st.LastHandshake = &t
				}
				st.Received, _ = strconv.ParseInt(f[5], 10, 64)
				st.Sent, _ = strconv.ParseInt(f[6], 10, 64)
			}
		}
	}
	return st
}

// ReadConnections reads the connections. Read-only mode too.
func (m *Manager) ReadConnections(ctx context.Context) (*Connections, error) {
	conns, err := m.Store.WGConnections()
	if err != nil {
		return nil, err
	}
	st, err := m.Read(ctx)
	if err != nil {
		return nil, err
	}
	out := &Connections{Supported: st.Supported, Job: st.Job, Connections: []Connection{}}
	_, toolErr := m.Host.ModTime("/usr/bin/wg")
	out.Tools = toolErr == nil
	// only whether it runs: firewall-cmd takes a quarter of a second of
	// processor time, and pages read this often
	active, _ := m.Host.Run(ctx, "systemctl", "is-active", "firewalld")
	out.Firewall = strings.TrimSpace(string(active)) == "active"
	for _, c := range conns {
		st := m.connState(ctx, c)
		if out.Firewall {
			in, _ := m.dropListed(ctx, c.Interface)
			st.InDrop = &in
		}
		out.Connections = append(out.Connections, st)
	}
	return out, nil
}

// Conditions are the alerts the connections raise: one that should be up
// and isn't, or has had no handshake for StaleAfter.
func (m *Manager) Conditions(ctx context.Context) map[string]notify.Condition {
	conns, err := m.Store.WGConnections()
	if err != nil || len(conns) == 0 {
		return nil
	}
	now := m.now()
	c := map[string]notify.Condition{}
	for _, rec := range conns {
		if !rec.Enabled || !rec.RollbackUntil.IsZero() {
			continue // disconnected, or waiting to be kept (or rolled back)
		}
		st := m.connState(ctx, rec)
		key := "wireguard_down:" + rec.Name
		switch {
		case !st.Running:
			c[key] = notify.Condition{Event: "wireguard_down", Title: "WireGuard connection " + rec.Name + " is down", Detail: sys.WGClientUnit(rec.Interface) + " isn't running", Link: "/network"}
		case st.LastHandshake == nil && now.Sub(rec.Up) > StaleAfter:
			c[key] = notify.Condition{Event: "wireguard_down", Title: "WireGuard connection " + rec.Name + " is down", Detail: "no handshake with " + rec.Endpoint + " since it was connected", Link: "/network"}
		case st.LastHandshake != nil && now.Sub(*st.LastHandshake) > StaleAfter && now.Sub(rec.Up) > StaleAfter:
			c[key] = notify.Condition{Event: "wireguard_down", Title: "WireGuard connection " + rec.Name + " is down", Detail: "no handshake with " + rec.Endpoint + " since " + st.LastHandshake.Format(time.RFC3339), Link: "/network"}
		}
	}
	return c
}

// connChange is what a connection plan does.
type connChange struct {
	digest [sha256.Size]byte
	plan   *ConnPlan
	parsed *parsed               // connect
	rec    *config.WGConnection  // the connection (connect: the new one)
	conns  []config.WGConnection // the records before
	job    []jobs.Step           // install
	zone   bool                  // firewalld runs
	timer  bool                  // the rollback timer runs now
	// firewall-cmd commands: the interface into the drop zone (where it
	// isn't listed yet), or out of it (where it is)
	fwAdd, fwRemove [][]string
}

// dropListed reports whether firewalld's drop zone lists the interface,
// now and at boot.
func (m *Manager) dropListed(ctx context.Context, iface string) (runtime, permanent bool) {
	out, _ := m.Host.Run(ctx, "firewall-cmd", "--zone=drop", "--list-interfaces")
	runtime = slices.Contains(strings.Fields(string(out)), iface)
	out, _ = m.Host.Run(ctx, "firewall-cmd", "--permanent", "--zone=drop", "--list-interfaces")
	permanent = slices.Contains(strings.Fields(string(out)), iface)
	return
}

// dropCmds fills fwAdd (add) or fwRemove with what the interface needs.
func (m *Manager) dropCmds(ctx context.Context, ch *connChange, iface string, add bool) {
	if !ch.zone {
		return
	}
	rt, perm := m.dropListed(ctx, iface)
	op := "--remove-interface="
	if add {
		op = "--add-interface="
	}
	var cmds [][]string
	if perm != add {
		cmds = append(cmds, []string{"firewall-cmd", "--permanent", "--zone=drop", op + iface})
	}
	if rt != add {
		cmds = append(cmds, []string{"firewall-cmd", "--zone=drop", op + iface})
	}
	for _, c := range cmds {
		ch.plan.Commands = append(ch.plan.Commands, strings.Join(c, " "))
	}
	if add {
		ch.fwAdd = cmds
	} else {
		ch.fwRemove = cmds
	}
}

func (m *Manager) runAll(ctx context.Context, log *[]string, cmds [][]string) error {
	for _, c := range cmds {
		if err := m.run(ctx, log, c...); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) planConn(ctx context.Context, q ConnRequest) (*connChange, error) {
	st, err := m.ReadConnections(ctx)
	if err != nil {
		return nil, err
	}
	if !st.Supported {
		return nil, inputErr("Packrat sets WireGuard up on EL10, Fedora and Debian 13 only, for now")
	}
	if st.Job != nil {
		return nil, inputErr("job %d is setting WireGuard up: wait for it", st.Job.ID)
	}
	conns, err := m.Store.WGConnections()
	if err != nil {
		return nil, err
	}
	ch := &connChange{plan: &ConnPlan{Plan: Plan{Action: q.Action, Commands: []string{}, Notes: []string{}, Warnings: []string{}}}, conns: conns, zone: st.Firewall}
	pl := &ch.plan.Plan
	var cur *Connection
	if q.Action != "install" && q.Action != "connect" {
		i := slices.IndexFunc(st.Connections, func(c Connection) bool { return c.Name == q.Name })
		if i < 0 {
			return nil, inputErr("there is no connection called %q", q.Name)
		}
		cur = &st.Connections[i]
		rec := cur.WGConnection
		ch.rec, ch.timer = &rec, cur.Waiting
	}
	iface := ""
	if ch.rec != nil {
		iface = ch.rec.Interface
	}
	if q.Action == "up" || q.Action == "keep" {
		b, err := m.Host.ReadFile(sys.WGClientConf(iface))
		if err != nil {
			return nil, err
		}
		p, err := parseConf(string(b))
		if err != nil || p.rec.Preshared != cur.Preshared {
			return nil, inputErr("invalid or changed configuration for %s", iface)
		}
		// Render the saved settings with the file's keys. Never expose keys in a plan or error.
		p.rec = cur.WGConnection
		if p.conf() != string(b) {
			return nil, inputErr("%s.conf changed outside Packrat: restore the original or remove and import the connection again", iface)
		}
		ch.digest = sha256.Sum256(b)
	}
	stopTimer := func() {
		if ch.timer {
			pl.Commands = append(pl.Commands, "systemctl stop "+sys.WGRollbackUnit(iface)+".timer")
		}
	}
	upCmds := func() {
		pl.Commands = append(pl.Commands, "systemctl disable "+sys.WGClientUnit(iface))
		pl.Commands = append(pl.Commands, "systemd-run "+strings.Join(sys.WGRollbackArgs(iface, RollbackSeconds), " "), "systemctl start "+sys.WGClientUnit(iface))
	}
	switch q.Action {
	case "install":
		if st.Tools {
			return nil, inputErr("wireguard-tools is installed already")
		}
		ch.job = []jobs.Step{{Kind: "unit", Label: "install wireguard-tools", Cmd: sys.WireGuardInstallCmd(m.Platform.Family == platform.FamilyDebian)}}
		pl.Commands = append(pl.Commands, ch.job[0].Text())
		pl.Notes = append(pl.Notes, "Runs as a job. Then connect to the site.")
		pl.Pkr = "pkr wireguard install"
	case "connect":
		if !st.Tools {
			return nil, inputErr("install wireguard-tools first (pkr wireguard install)")
		}
		if !peerName.MatchString(q.Name) {
			return nil, inputErr("a connection's name: lowercase letters, digits, . _ - (up to 32), like offsite")
		}
		if slices.ContainsFunc(conns, func(c config.WGConnection) bool { return c.Name == q.Name }) {
			return nil, inputErr("there is a connection called %s already", q.Name)
		}
		p, err := parseConf(q.Conf)
		if err != nil {
			return nil, err
		}
		if err := m.checkNetworks(ctx, conns, p.rec); err != nil {
			return nil, err
		}
		for i := 1; i <= 9 && iface == ""; i++ {
			c := "wg" + strconv.Itoa(i)
			if slices.ContainsFunc(conns, func(r config.WGConnection) bool { return r.Interface == c }) {
				continue
			}
			if _, err := m.Host.ModTime("/sys/class/net/" + c); !sys.IsNotExist(err) {
				continue
			}
			if _, err := m.Host.ModTime(sys.WGClientConf(c)); !sys.IsNotExist(err) {
				continue
			}
			iface = c
		}
		if iface == "" {
			return nil, inputErr("wg1 to wg9 are all in use: remove a connection first")
		}
		p.rec.Name, p.rec.Interface = q.Name, iface
		ch.parsed, ch.rec = p, &p.rec
		read := p.rec
		ch.plan.Read = &read
		pl.Commands = append(pl.Commands, "~ "+sys.WGClientConf(iface)+"   (this NAS's key and the other side's; root only)")
		m.dropCmds(ctx, ch, iface, true)
		upCmds()
		pl.Notes = append(pl.Notes, "Routes "+strings.Join(p.rec.AllowedIPs, ", ")+" through the tunnel. Everything else stays as it is.")
		if ch.zone {
			pl.Notes = append(pl.Notes, "The firewall puts "+iface+" in the drop zone: the other site can't open connections to the NAS, and the NAS's own connections out get their replies.")
		} else {
			pl.Warnings = append(pl.Warnings, "No firewalld runs, so nothing keeps the other site from reaching the NAS's services through "+iface+". Turn the firewall on (above) to block it.")
		}
		pl.Notes = append(pl.Notes, fmt.Sprintf("Applies with a %d-second rollback: unless you keep it, %s comes down again by itself, even if Packrat stops.", RollbackSeconds, iface))
		pl.Notes = append(pl.Notes, p.dropped...)
		pl.Pkr = "pkr wireguard connect " + q.Name + " --conf FILE"
	case "keep":
		if !cur.Waiting || !cur.Running || !m.now().Before(cur.RollbackUntil) {
			return nil, inputErr("%s isn't waiting to be kept", q.Name)
		}
		pl.Commands = append(pl.Commands, "systemctl enable "+sys.WGClientUnit(iface))
		stopTimer()
		pl.Notes = append(pl.Notes, "Keeps "+q.Name+" connected.")
		pl.Pkr = "pkr wireguard keep " + q.Name
	case "up":
		if cur.Running || cur.Waiting {
			return nil, inputErr("%s is connected already", q.Name)
		}
		if !st.Tools {
			return nil, inputErr("install wireguard-tools first (pkr wireguard install)")
		}
		if _, err := m.Host.ModTime("/sys/class/net/" + iface); !sys.IsNotExist(err) {
			return nil, inputErr("%s is in use or unavailable", iface)
		}
		if err := m.checkNetworks(ctx, conns, cur.WGConnection); err != nil {
			return nil, err
		}
		pl.Notes = append(pl.Notes, "Routes "+strings.Join(cur.AllowedIPs, ", ")+" through the tunnel.")
		if !ch.zone {
			pl.Warnings = append(pl.Warnings, "The firewall is off. The other site may reach services on this NAS.")
		}
		m.dropCmds(ctx, ch, iface, true)
		if len(ch.fwAdd) > 0 {
			pl.Notes = append(pl.Notes, iface+" goes in the firewall's drop zone first: the other site can't open connections to the NAS.")
		}
		upCmds()
		pl.Notes = append(pl.Notes, fmt.Sprintf("Applies with a %d-second rollback: unless you keep it, %s comes down again by itself.", RollbackSeconds, iface))
		pl.Pkr = "pkr wireguard reconnect " + q.Name
	case "down", "undo":
		if q.Action == "undo" && !cur.Waiting {
			return nil, inputErr("%s isn't waiting to be kept", q.Name)
		}
		if q.Action == "undo" && !cur.Kept {
			return m.planRemove(ctx, ch, cur, "undo", "pkr wireguard undo "+q.Name)
		}
		pl.Commands = append(pl.Commands, "systemctl disable --now "+sys.WGClientUnit(iface))
		stopTimer()
		pl.Notes = append(pl.Notes, q.Name+" comes down, now and at boot. Its config stays, to connect it again.")
		pl.Pkr = "pkr wireguard disconnect " + q.Name
		if q.Action == "undo" {
			pl.Pkr = "pkr wireguard undo " + q.Name
		}
	case "remove":
		return m.planRemove(ctx, ch, cur, "remove", "pkr wireguard remove-connection "+q.Name)
	default:
		return nil, inputErr("action: install, connect, keep, undo, down, up or remove")
	}
	return ch, m.connRevision(ch, q)
}

func (m *Manager) planRemove(ctx context.Context, ch *connChange, cur *Connection, action, pkr string) (*connChange, error) {
	pl := &ch.plan.Plan
	iface := cur.Interface
	pl.Commands = append(pl.Commands, "systemctl disable --now "+sys.WGClientUnit(iface))
	if ch.timer {
		pl.Commands = append(pl.Commands, "systemctl stop "+sys.WGRollbackUnit(iface)+".timer")
	}
	pl.Commands = append(pl.Commands, "rm -f "+sys.WGClientConf(iface))
	m.dropCmds(ctx, ch, iface, false)
	pl.Notes = append(pl.Notes, cur.Name+" comes down and its config, with this NAS's key for it, is removed.")
	if !ch.zone {
		pl.Notes = append(pl.Notes, "firewalld doesn't run: if it's turned on later, "+iface+" may still be listed in its drop zone, which does no harm.")
	}
	pl.Pkr = pkr
	return ch, m.connRevision(ch, ConnRequest{Action: action, Name: cur.Name})
}

// connRevision pins the records and the requested change; keys stay out:
// only a hash of the request.
func (m *Manager) connRevision(ch *connChange, q ConnRequest) error {
	q.Revision = ""
	review, err := json.Marshal([]any{q, ch.conns, ch.plan.Commands, ch.timer, ch.zone, ch.digest})
	if err != nil {
		return err
	}
	sum := sha256.Sum256(review)
	ch.plan.Revision = hex.EncodeToString(sum[:8])
	return nil
}

// PlanConnection plans a change. It changes nothing.
func (m *Manager) PlanConnection(ctx context.Context, q ConnRequest) (*ConnPlan, error) {
	ch, err := m.planConn(ctx, q)
	if err != nil {
		return nil, err
	}
	return ch.plan, nil
}

func (m *Manager) saveConn(conns []config.WGConnection, rec *config.WGConnection, remove bool) error {
	out := slices.DeleteFunc(slices.Clone(conns), func(c config.WGConnection) bool { return c.Name == rec.Name })
	if !remove {
		out = append(out, *rec)
		slices.SortFunc(out, func(a, b config.WGConnection) int { return strings.Compare(a.Interface, b.Interface) })
	}
	return m.Store.SaveWGConnections(out)
}

func (m *Manager) run(ctx context.Context, log *[]string, cmd ...string) error {
	l, err := steps.Run(ctx, m.Host, []steps.Step{{Cmd: cmd}})
	*log = append(*log, l...)
	return err
}

// bringUp arms the rollback, records its deadline and starts the unit. A
// failure takes it down again at once: never a connection left to keep
// that didn't come up.
func (m *Manager) bringUp(ctx context.Context, conns []config.WGConnection, rec *config.WGConnection, log *[]string) error {
	iface := rec.Interface
	if err := m.run(ctx, log, "systemctl", "disable", sys.WGClientUnit(iface)); err != nil {
		return err
	}
	// A rollback service that failed before stays loaded under its name.
	m.Host.Run(ctx, "systemctl", "reset-failed", sys.WGRollbackUnit(iface)+".service") //nolint:errcheck
	if err := m.run(ctx, log, append([]string{"systemd-run"}, sys.WGRollbackArgs(iface, RollbackSeconds)...)...); err != nil {
		return err
	}
	rec.Enabled, rec.Up, rec.RollbackUntil = true, m.now().UTC(), m.now().Add(RollbackSeconds*time.Second).UTC()
	if err := m.saveConn(conns, rec, false); err != nil {
		rec.RollbackUntil = time.Time{}
		return errors.Join(err, m.run(ctx, log, "systemctl", "stop", sys.WGRollbackUnit(iface)+".timer"))
	}
	if err := m.run(ctx, log, "systemctl", "start", sys.WGClientUnit(iface)); err != nil {
		errs := []error{err}
		if cleanup := m.run(ctx, log, "systemctl", "disable", "--now", sys.WGClientUnit(iface)); cleanup != nil {
			return errors.Join(err, cleanup) // keep the timer, firewall and config for rollback
		}
		errs = append(errs, m.run(ctx, log, "systemctl", "stop", sys.WGRollbackUnit(iface)+".timer"))
		rec.Enabled, rec.RollbackUntil = false, time.Time{}
		errs = append(errs, m.saveConn(conns, rec, false))
		return fmt.Errorf("%w. %s was taken down again", errors.Join(errs...), iface)
	}
	return nil
}

// ApplyConnection makes a planned change after checking it's the one
// reviewed.
func (m *Manager) ApplyConnection(ctx context.Context, q ConnRequest, user string) (*ConnResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ch, err := m.planConn(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" || q.Revision != ch.plan.Revision {
		return nil, fmt.Errorf("the WireGuard connections changed since you reviewed this plan: %w", ErrStale)
	}
	ctx = context.WithoutCancel(ctx)
	res := &ConnResult{}
	rec := ch.rec
	switch {
	case q.Action == "install":
		if m.Jobs == nil {
			return nil, inputErr("jobs aren't available")
		}
		j, err := m.Jobs.SubmitDiskJob(ctx, jobs.DiskJob{Task: "install-wireguard", Title: "Install wireguard-tools", Disks: []string{"system packages"}, Steps: ch.job}, user)
		if err != nil {
			return nil, err
		}
		res.Job = j
		return res, nil
	case q.Action == "connect":
		iface := rec.Interface
		if err := m.Host.WriteNewFile(sys.WGClientConf(iface), []byte(ch.parsed.conf())); err != nil {
			return nil, err
		}
		rec.Added = m.now().UTC()
		undo := func(err error) (*ConnResult, error) {
			errs := []error{err, m.run(ctx, &res.Log, "rm", "-f", sys.WGClientConf(iface))}
			for _, c := range ch.fwAdd {
				errs = append(errs, m.run(ctx, &res.Log, append(c[:len(c)-1:len(c)-1], "--remove-interface="+iface)...))
			}
			errs = append(errs, m.saveConn(ch.conns, rec, true))
			return res, errors.Join(errs...)
		}
		if err := m.runAll(ctx, &res.Log, ch.fwAdd); err != nil {
			return undo(err)
		}
		if err := m.bringUp(ctx, ch.conns, rec, &res.Log); err != nil {
			if !rec.RollbackUntil.IsZero() {
				return res, err
			}
			return undo(err)
		}
	case q.Action == "up":
		if err := m.runAll(ctx, &res.Log, ch.fwAdd); err != nil {
			return res, err
		}
		if err := m.bringUp(ctx, ch.conns, rec, &res.Log); err != nil {
			return res, err
		}
	case q.Action == "keep":
		unit := sys.WGClientUnit(rec.Interface)
		if err := m.run(ctx, &res.Log, "systemctl", "enable", unit); err != nil {
			return res, err
		}
		abort := func(err error) (*ConnResult, error) {
			return res, errors.Join(err, m.run(ctx, &res.Log, "systemctl", "disable", "--now", unit))
		}
		if st := m.connState(ctx, *rec); !st.Waiting || !st.Running || !m.now().Before(rec.RollbackUntil) {
			return abort(inputErr("the rollback expired"))
		}
		if err := m.run(ctx, &res.Log, "systemctl", "stop", sys.WGRollbackUnit(rec.Interface)+".timer"); err != nil {
			return abort(err)
		}
		rec.Kept, rec.RollbackUntil = true, time.Time{}
		if err := m.saveConn(ch.conns, rec, false); err != nil {
			return abort(err)
		}
	case ch.plan.Action == "undo" && !rec.Kept, q.Action == "remove":
		iface := rec.Interface
		if err := m.run(ctx, &res.Log, "systemctl", "disable", "--now", sys.WGClientUnit(iface)); err != nil {
			return res, err
		}
		if ch.timer {
			if err := m.run(ctx, &res.Log, "systemctl", "stop", sys.WGRollbackUnit(iface)+".timer"); err != nil {
				return res, err
			}
		}
		if err := m.run(ctx, &res.Log, "rm", "-f", sys.WGClientConf(iface)); err != nil {
			return res, err
		}
		if err := m.runAll(ctx, &res.Log, ch.fwRemove); err != nil {
			return res, err
		}
		if err := m.saveConn(ch.conns, rec, true); err != nil {
			return res, err
		}
		return res, nil
	default: // down, undo of a kept connection
		if err := m.run(ctx, &res.Log, "systemctl", "disable", "--now", sys.WGClientUnit(rec.Interface)); err != nil {
			return res, err
		}
		if ch.timer {
			if err := m.run(ctx, &res.Log, "systemctl", "stop", sys.WGRollbackUnit(rec.Interface)+".timer"); err != nil {
				return res, err
			}
		}
		rec.Enabled, rec.RollbackUntil = false, time.Time{}
		if err := m.saveConn(ch.conns, rec, false); err != nil {
			return res, err
		}
	}
	c := m.connState(ctx, *rec)
	res.Connection = &c
	return res, nil
}
