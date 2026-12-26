// Package wireguard is Network › Remote access's WireGuard server (Phase
// 10, owner 2026-12-12; design NetworkWireGuard.dc.html): wg0 from
// wg-quick, its devices (peers), and their config, shown once.
//
// Keys are X25519, made here with the standard library (crypto/ecdh):
// no key passes through a command line. The NAS's private key is only in
// /etc/wireguard/wg0.conf (root only); a device's private key is in the
// config Packrat hands back once, and never kept.
package wireguard

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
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
	WriteNewFile(string, []byte) error
}

// Manager reads and changes the WireGuard server.
type Manager struct {
	mu       sync.Mutex
	Host     Host
	Platform platform.Info
	Store    *config.Store
	Jobs     *jobs.Runner
	Now      func() time.Time
	// FirewallZone is firewalld's default zone while it runs ("": not
	// running): the server's port is allowed there.
	FirewallZone func(ctx context.Context) string
	// Suggest is the endpoint to offer: the dynamic DNS name, else "".
	Suggest func() string
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// NewKey makes a WireGuard key pair, base64 as wg writes them.
func NewKey() (private, public string, err error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(k.Bytes()), base64.StdEncoding.EncodeToString(k.PublicKey().Bytes()), nil
}

// Kept is what a setup takes over from an earlier NAS.
type Kept struct {
	Peers   []config.WGPeer
	Private string
}

func (q Request) key() (private, public string, err error) {
	if q.Keep == nil {
		return NewKey()
	}
	public, err = PublicOf(q.Keep.Private)
	return q.Keep.Private, public, err
}

// PublicOf is a private key's public key.
func PublicOf(private string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(private)
	if err != nil {
		return "", err
	}
	k, err := ecdh.X25519().NewPrivateKey(b)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(k.PublicKey().Bytes()), nil
}

// Status is GET /api/v1/wireguard.
type Status struct {
	Supported bool              `json:"supported"`
	On        bool              `json:"on"`      // set up (wireguard.toml)
	Running   bool              `json:"running"` // wg-quick@wg0 active
	Config    *config.WireGuard `json:"config,omitempty"`
	Peers     []Peer            `json:"peers"`
	// Address is the NAS's address on the VPN (the network's first).
	Address string `json:"address,omitempty"`
	// Suggest: the endpoint to offer when setting up (dynamic DNS).
	Suggest string    `json:"suggest,omitempty"`
	Job     *jobs.Job `json:"job,omitempty"`
}

// Peer is a device with its last handshake.
type Peer struct {
	Name     string     `json:"name"`
	Address  string     `json:"address"`
	Added    time.Time  `json:"added"`
	LastSeen *time.Time `json:"last_seen,omitempty"`
}

// first is a network's first host address (the NAS's).
func first(network string) netip.Addr {
	p, err := netip.ParsePrefix(network)
	if err != nil {
		return netip.Addr{}
	}
	return p.Masked().Addr().Next()
}

// Read reads the server's state. Read-only mode too.
func (m *Manager) Read(ctx context.Context) (*Status, error) {
	c, err := m.Store.WireGuard()
	if err != nil {
		return nil, err
	}
	st := &Status{Supported: m.Platform.Supported && (m.Platform.Family == platform.FamilyEL || m.Platform.Family == platform.FamilyDebian), Config: c, On: c != nil, Peers: []Peer{}}
	if m.Suggest != nil {
		st.Suggest = m.Suggest()
	}
	out, _ := m.Host.Run(ctx, "systemctl", "is-active", sys.WireGuardUnit)
	st.Running = strings.TrimSpace(string(out)) == "active"
	seen := map[string]time.Time{}
	if st.Running {
		if out, err := m.Host.Run(ctx, "wg", "show", "wg0", "dump"); err == nil {
			seen = parseDump(string(out))
		}
	}
	if c != nil {
		st.Address = first(c.Network).String()
		for _, p := range c.Peers {
			pe := Peer{Name: p.Name, Address: p.Address, Added: p.Added}
			if t, ok := seen[p.PublicKey]; ok {
				pe.LastSeen = &t
			}
			st.Peers = append(st.Peers, pe)
		}
	}
	if m.Jobs != nil {
		if act, err := m.Jobs.Store.Active(); err == nil {
			for _, j := range act {
				if j.Task == "install-wireguard" {
					st.Job = j
				}
			}
		}
	}
	return st, nil
}

// parseDump reads `wg show wg0 dump`: the interface line, then one line
// per peer: public key, preshared key, endpoint, allowed IPs, latest
// handshake (unix seconds, 0: never), rx, tx, keepalive.
func parseDump(out string) map[string]time.Time {
	seen := map[string]time.Time{}
	for i, l := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(l, "\t")
		if i == 0 || len(f) < 5 {
			continue
		}
		if s, err := strconv.ParseInt(f[4], 10, 64); err == nil && s > 0 {
			seen[f[0]] = time.Unix(s, 0).UTC()
		}
	}
	return seen
}

// Request is a change: setup, peer-add, peer-remove, remove.
type Request struct {
	Action   string   `json:"action"`
	Port     int      `json:"port,omitempty"`
	Network  string   `json:"network,omitempty"`
	ReachLAN []string `json:"reach_lan,omitempty"`
	Endpoint string   `json:"endpoint,omitempty"`
	Peer     string   `json:"peer,omitempty"` // peer-add, peer-remove: the device's name
	Revision string   `json:"revision,omitempty"`
	// Keep: setup only, from a restore (never a request): the devices and
	// the private key of the old NAS, so their configs keep working.
	Keep *Kept `json:"-"`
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

var peerName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

// endpointOK: a host name or an address devices dial.
func endpointOK(s string) bool {
	if _, err := netip.ParseAddr(s); err == nil {
		return true
	}
	return regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`).MatchString(strings.ToLower(s))
}

// serverConf is wg0.conf: the NAS's key, address and port, the NAT rule
// when devices reach the LAN, and each device's public key and address.
func serverConf(c *config.WireGuard, private string) string {
	p, _ := netip.ParsePrefix(c.Network)
	var b strings.Builder
	b.WriteString("# The WireGuard server of Network > Remote access. Written by Packrat; it holds the\n# NAS's private key (root only). Change it in Packrat: edits here are replaced.\n")
	fmt.Fprintf(&b, "[Interface]\nPrivateKey = %s\nAddress = %s/%d\nListenPort = %d\n", private, first(c.Network), p.Bits(), c.Port)
	if len(c.ReachLAN) > 0 {
		// devices reach the LAN through the NAS: their traffic leaves as the NAS's
		fmt.Fprintf(&b, "PostUp = nft add table ip packrat_wg; nft add chain ip packrat_wg post '{ type nat hook postrouting priority srcnat; }'; nft add rule ip packrat_wg post ip saddr %s oifname != \"wg0\" masquerade\n", p.Masked())
		b.WriteString("PostDown = nft delete table ip packrat_wg\n")
	}
	for _, pe := range c.Peers {
		fmt.Fprintf(&b, "\n# %s\n[Peer]\nPublicKey = %s\nAllowedIPs = %s/32\n", pe.Name, pe.PublicKey, pe.Address)
	}
	return b.String()
}

// ClientConf is a device's config: its key and address, and the NAS.
func ClientConf(c *config.WireGuard, private, address string) string {
	allowed := append([]string{netip.MustParsePrefix(c.Network).Masked().String()}, c.ReachLAN...)
	return fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = %s/32\n\n[Peer]\nPublicKey = %s\nEndpoint = %s:%d\nAllowedIPs = %s\nPersistentKeepalive = 25\n",
		private, address, c.PublicKey, c.Endpoint, c.Port, strings.Join(allowed, ", "))
}

// nextAddress is the network's first free address after the NAS's.
func nextAddress(c *config.WireGuard) (string, error) {
	p, err := netip.ParsePrefix(c.Network)
	if err != nil {
		return "", err
	}
	used := map[string]bool{first(c.Network).String(): true}
	for _, pe := range c.Peers {
		used[pe.Address] = true
	}
	for a := first(c.Network).Next(); p.Contains(a); a = a.Next() {
		if !used[a.String()] && p.Contains(a.Next()) { // not the broadcast address
			return a.String(), nil
		}
	}
	return "", inputErr("the VPN network %s has no free address left", c.Network)
}

func (m *Manager) readPrivate() (string, error) {
	b, err := m.Host.ReadFile(sys.WireGuardConf)
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", sys.WireGuardConf, err)
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "PrivateKey ="); ok {
			return strings.TrimSpace(v), nil
		}
	}
	return "", fmt.Errorf("%s has no private key", sys.WireGuardConf)
}

// change is what a plan does: a job (setup) or quick steps.
type change struct {
	plan   *Plan
	job    []jobs.Step
	steps  []steps.Step
	save   *config.WireGuard // the record after it (nil with remove)
	remove bool
	conf   string // the device's config (peer-add)
}

func (m *Manager) plan(ctx context.Context, q Request, dry bool) (*change, error) {
	st, err := m.Read(ctx)
	if err != nil {
		return nil, err
	}
	if !st.Supported {
		return nil, inputErr("Packrat sets WireGuard up on EL10, Fedora and Debian 13 only, for now")
	}
	if st.Job != nil {
		return nil, inputErr("job %d is setting WireGuard up: wait for it", st.Job.ID)
	}
	zone := ""
	if m.FirewallZone != nil {
		zone = m.FirewallZone(ctx)
	}
	ch := &change{plan: &Plan{Action: q.Action, Commands: []string{}, Notes: []string{}, Warnings: []string{}}}
	pl := ch.plan
	switch q.Action {
	case "setup":
		if st.On {
			return nil, inputErr("WireGuard is set up already")
		}
		if _, err := m.Host.ModTime("/sys/class/net/wg0"); st.Running || !sys.IsNotExist(err) {
			return nil, inputErr("wg0 may already be in use outside Packrat")
		}
		if _, err := m.Host.ModTime(sys.WireGuardConf); !sys.IsNotExist(err) {
			return nil, inputErr("Packrat won't replace an existing wg0.conf")
		}
		if _, err := m.Host.ReadFile(sys.WireGuardConf); !sys.IsNotExist(err) {
			return nil, inputErr("Packrat won't replace an existing wg0.conf")
		}
		if q.Port == 0 {
			q.Port = 51820
		}
		if q.Port < 1024 || q.Port > 65535 {
			return nil, inputErr("the port is a UDP port from 1024 to 65535")
		}
		if q.Network == "" {
			q.Network = "10.8.0.0/24"
		}
		np, err := netip.ParsePrefix(q.Network)
		if err != nil || !np.Addr().Is4() || np.Masked() != np || np.Bits() < 16 || np.Bits() > 29 {
			return nil, inputErr("the VPN network is an IPv4 network from /16 to /29, like 10.8.0.0/24")
		}
		if !np.Addr().IsPrivate() {
			return nil, inputErr("the VPN network should be private (10.x, 172.16–31.x, 192.168.x)")
		}
		for _, n := range q.ReachLAN {
			lp, err := netip.ParsePrefix(n)
			if err != nil || lp.Masked() != lp || !lp.Addr().Is4() {
				return nil, inputErr("%q isn't a LAN network (like 192.168.1.0/24)", n)
			}
			if lp.Overlaps(np) {
				return nil, inputErr("the VPN network %s overlaps the LAN %s: pick another", np, lp)
			}
		}
		if !endpointOK(q.Endpoint) {
			return nil, inputErr("the endpoint is the name or public address devices dial, like home.duckdns.org")
		}
		conns, err := m.Store.WGConnections()
		if err != nil {
			return nil, err
		}
		used := map[string]string{}
		if err := addClientNetworks(used, conns, ""); err != nil {
			return nil, err
		}
		for _, n := range append([]string{q.Network}, q.ReachLAN...) {
			if k, what := overlap(n, used); k != "" {
				return nil, inputErr("%s overlaps %s (%s)", n, k, what)
			}
		}
		c := &config.WireGuard{Port: q.Port, Network: q.Network, ReachLAN: q.ReachLAN, Endpoint: strings.ToLower(q.Endpoint), Peers: []config.WGPeer{}}
		if q.Keep != nil {
			c.Peers = append(c.Peers, q.Keep.Peers...)
		}
		if _, err := m.Host.ModTime("/usr/bin/wg"); err != nil {
			ch.job = append(ch.job, jobs.Step{Kind: "unit", Label: "install wireguard-tools", Cmd: sys.WireGuardInstallCmd(m.Platform.Family == platform.FamilyDebian)})
		}
		priv, pub := "", ""
		if !dry {
			if priv, pub, err = q.key(); err != nil {
				return nil, err
			}
		}
		c.PublicKey = pub
		// written before the job starts, never as a job step: a job keeps
		// its steps in its history, and wg0.conf holds the NAS's private key
		if len(q.ReachLAN) > 0 {
			ch.steps = append(ch.steps, steps.Step{Path: sys.WireGuardSysctl, Data: []byte("# WireGuard devices reach the LAN through the NAS. Written by Packrat.\nnet.ipv4.ip_forward = 1\n")},
				steps.Step{Cmd: []string{"sysctl", "-p", sys.WireGuardSysctl}})
		}
		ch.steps = append([]steps.Step{{Path: sys.WireGuardConf, Data: []byte(serverConf(c, priv))}}, ch.steps...)
		ch.job = append(ch.job, jobs.Step{Kind: "unit", Label: "start WireGuard", Cmd: []string{"systemctl", "enable", "--now", sys.WireGuardUnit}})
		if zone != "" {
			port := strconv.Itoa(q.Port) + "/udp"
			ch.job = append(ch.job, jobs.Step{Kind: "run", Label: "allow its port", Cmd: []string{"firewall-cmd", "--zone=" + zone, "--add-port=" + port}},
				jobs.Step{Kind: "run", Label: "allow its port at boot", Cmd: []string{"firewall-cmd", "--permanent", "--zone=" + zone, "--add-port=" + port}})
		}
		ch.save = c
		pl.Notes = append(pl.Notes, fmt.Sprintf("Runs as a job. The NAS is %s on the VPN %s; devices dial %s:%d (UDP).", first(q.Network), q.Network, c.Endpoint, q.Port),
			fmt.Sprintf("On your router, forward UDP port %d to this NAS.", q.Port))
		if len(q.ReachLAN) > 0 {
			pl.Notes = append(pl.Notes, "Devices reach "+strings.Join(q.ReachLAN, ", ")+" through the NAS: it forwards their traffic and it leaves as the NAS's (a NAT rule wg-quick adds while WireGuard runs).")
		}
		if zone == "" {
			pl.Warnings = append(pl.Warnings, "No firewalld runs: nothing to open on the NAS. If another firewall filters, allow UDP port "+strconv.Itoa(q.Port)+" yourself.")
		}
		pl.Pkr = fmt.Sprintf("pkr wireguard setup --endpoint %s --port %d --network %s", c.Endpoint, q.Port, q.Network)
		if len(q.ReachLAN) > 0 {
			pl.Pkr += " --reach-lan " + strings.Join(q.ReachLAN, ",")
		}
	case "peer-add":
		if !st.On {
			return nil, inputErr("set WireGuard up first")
		}
		if !peerName.MatchString(q.Peer) {
			return nil, inputErr("a device's name: lowercase letters, digits, . _ - (up to 32), like alex-phone")
		}
		c := cloneConf(st.Config)
		if slices.ContainsFunc(c.Peers, func(p config.WGPeer) bool { return p.Name == q.Peer }) {
			return nil, inputErr("there is a device called %s already", q.Peer)
		}
		addr, err := nextAddress(c)
		if err != nil {
			return nil, err
		}
		dpriv, dpub := "", ""
		if !dry {
			if dpriv, dpub, err = NewKey(); err != nil {
				return nil, err
			}
		}
		c.Peers = append(c.Peers, config.WGPeer{Name: q.Peer, Address: addr, PublicKey: dpub, Added: m.now().UTC()})
		if !dry {
			priv, err := m.readPrivate()
			if err != nil {
				return nil, err
			}
			ch.steps = append(ch.steps, steps.Step{Path: sys.WireGuardConf, Data: []byte(serverConf(c, priv))})
			ch.conf = ClientConf(c, dpriv, addr)
		} else {
			ch.steps = append(ch.steps, steps.Step{Path: sys.WireGuardConf})
		}
		ch.steps = append(ch.steps, steps.Step{Cmd: []string{"systemctl", "reload", sys.WireGuardUnit}})
		ch.save = c
		pl.Notes = append(pl.Notes, q.Peer+" gets "+addr+" on the VPN. Its config holds its private key: Packrat shows it this once and doesn't keep it.")
		pl.Pkr = "pkr wireguard peer add " + q.Peer
	case "peer-remove":
		if !st.On {
			return nil, inputErr("WireGuard isn't set up")
		}
		c := cloneConf(st.Config)
		i := slices.IndexFunc(c.Peers, func(p config.WGPeer) bool { return p.Name == q.Peer })
		if i < 0 {
			return nil, inputErr("there is no device called %q", q.Peer)
		}
		c.Peers = slices.Delete(c.Peers, i, i+1)
		data := []byte{}
		if !dry {
			priv, err := m.readPrivate()
			if err != nil {
				return nil, err
			}
			data = []byte(serverConf(c, priv))
		}
		ch.steps = append(ch.steps, steps.Step{Path: sys.WireGuardConf, Data: data}, steps.Step{Cmd: []string{"systemctl", "reload", sys.WireGuardUnit}})
		ch.save = c
		pl.Notes = append(pl.Notes, q.Peer+" can no longer connect: its key is removed from the server.")
		pl.Pkr = "pkr wireguard peer remove " + q.Peer
	case "remove":
		if !st.On {
			return nil, inputErr("WireGuard isn't set up")
		}
		c := st.Config
		_, toolErr := m.Host.ModTime("/usr/bin/wg")
		installed := st.Running || !sys.IsNotExist(toolErr)
		if installed {
			ch.steps = append(ch.steps, steps.Step{Cmd: []string{"systemctl", "disable", "--now", sys.WireGuardUnit}})
		}
		ch.steps = append(ch.steps, steps.Step{Cmd: []string{"rm", "-f", sys.WireGuardConf}})
		if len(c.ReachLAN) > 0 {
			ch.steps = append(ch.steps, steps.Step{Cmd: []string{"rm", "-f", sys.WireGuardSysctl}})
		}
		if installed && zone != "" {
			port := strconv.Itoa(c.Port) + "/udp"
			ch.steps = append(ch.steps, steps.Step{Cmd: []string{"firewall-cmd", "--zone=" + zone, "--remove-port=" + port}}, steps.Step{Cmd: []string{"firewall-cmd", "--permanent", "--zone=" + zone, "--remove-port=" + port}})
		}
		ch.remove = true
		pl.Notes = append(pl.Notes, fmt.Sprintf("Stops the server and removes its config and key; every device loses it. wireguard-tools stays installed. Remove the port forward on your router (UDP %d).", c.Port))
		if len(c.ReachLAN) > 0 {
			pl.Notes = append(pl.Notes, "The forwarding setting takes effect again at the next restart.")
		}
		pl.Pkr = "pkr wireguard remove"
	default:
		return nil, inputErr("action: setup, peer-add, peer-remove or remove")
	}
	for _, s := range ch.steps {
		switch s.Path {
		case "":
			pl.Commands = append(pl.Commands, strings.Join(s.Cmd, " "))
		case sys.WireGuardConf:
			pl.Commands = append(pl.Commands, "~ "+s.Path+"   (the NAS's key, address and port, the devices' public keys; root only)")
		default:
			pl.Commands = append(pl.Commands, "~ "+s.Path+"\n  "+strings.ReplaceAll(strings.TrimRight(string(s.Data), "\n"), "\n", "\n  "))
		}
	}
	for _, s := range ch.job {
		pl.Commands = append(pl.Commands, s.Text())
	}
	// Pin the existing public state and requested change. Newly generated
	// keys, timestamps and private file contents must stay out of the plan.
	q.Revision = ""
	review, err := json.Marshal([]any{q, st.Config, pl.Commands})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(review)
	pl.Revision = hex.EncodeToString(sum[:8])
	return ch, nil
}

func cloneConf(c *config.WireGuard) *config.WireGuard {
	n := *c
	n.Peers = slices.Clone(c.Peers)
	n.ReachLAN = slices.Clone(c.ReachLAN)
	return &n
}

// PlanChange plans a change. It changes nothing.
func (m *Manager) PlanChange(ctx context.Context, q Request) (*Plan, error) {
	ch, err := m.plan(ctx, q, true)
	if err != nil {
		return nil, err
	}
	return ch.plan, nil
}

// Result is a change made: setup's job, or a new device's config (once).
type Result struct {
	Job        *jobs.Job `json:"job,omitempty"`
	PeerConfig string    `json:"peer_config,omitempty"`
	Log        []string  `json:"log,omitempty"`
}

// unclaim undoes a setup that failed before its job was queued: wg0.conf,
// the record, and the forwarding file if this setup wrote it.
func (m *Manager) unclaim(ctx context.Context, ran []steps.Step) error {
	var errs []error
	if _, err := m.Host.Run(ctx, "rm", "-f", sys.WireGuardConf); err != nil {
		errs = append(errs, err)
	}
	for _, s := range ran {
		if s.Path == sys.WireGuardSysctl {
			if _, err := m.Host.Run(ctx, "rm", "-f", sys.WireGuardSysctl); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if err := m.Store.SaveWireGuard(nil); err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return fmt.Errorf("undoing the setup failed, remove it before retrying: %w", errors.Join(errs...))
	}
	return nil
}

// Apply makes a planned change after checking it's the one reviewed.
func (m *Manager) Apply(ctx context.Context, q Request, user string) (*Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ch, err := m.plan(ctx, q, false)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" || q.Revision != ch.plan.Revision {
		return nil, fmt.Errorf("WireGuard changed since you reviewed this plan: %w", ErrStale)
	}
	if len(ch.job) > 0 {
		if m.Jobs == nil {
			return nil, inputErr("jobs aren't available")
		}
		// Claim the path atomically before changing forwarding or starting a job.
		if err := m.Host.WriteNewFile(sys.WireGuardConf, ch.steps[0].Data); err != nil {
			return nil, err
		}
		if err := m.Store.SaveWireGuard(ch.save); err != nil {
			_, cleanup := m.Host.Run(context.WithoutCancel(ctx), "rm", "-f", sys.WireGuardConf)
			return nil, errors.Join(err, cleanup)
		}
		if log, err := steps.Run(context.WithoutCancel(ctx), m.Host, ch.steps[1:]); err != nil {
			// Undo the claim, so setting up again isn't refused.
			return &Result{Log: log}, errors.Join(err, m.unclaim(context.WithoutCancel(ctx), ch.steps[1:]))
		}
		j, err := m.Jobs.SubmitDiskJob(ctx, jobs.DiskJob{Task: "install-wireguard", Title: "Set up WireGuard", Disks: []string{"system packages"}, Steps: ch.job}, user)
		if err != nil {
			return nil, fmt.Errorf("setup was not queued. Remove the setup before retrying: %w", err)
		}
		return &Result{Job: j}, nil
	}
	if !ch.remove {
		old, err := m.Host.ReadFile(sys.WireGuardConf)
		if err != nil {
			return nil, err
		}
		reload := &ch.steps[len(ch.steps)-1]
		reload.Check, reload.Undo, reload.Fail = true, map[string][]byte{sys.WireGuardConf: old}, "WireGuard reload failed"
	}
	log, err := steps.Run(context.WithoutCancel(ctx), m.Host, ch.steps)
	res := &Result{Log: log}
	if err != nil {
		return res, err
	}
	if ch.remove {
		err = m.Store.SaveWireGuard(nil)
	} else {
		err = m.Store.SaveWireGuard(ch.save)
	}
	if err != nil {
		return res, err
	}
	res.PeerConfig = ch.conf
	return res, nil
}
