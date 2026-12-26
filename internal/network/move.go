package network

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/sys"
)

// Moving Debian to NetworkManager (Phase 8, Q19 as extended 2026-12-07):
// on a system whose network is set up by ifupdown (Debian's server
// installer) or netplan with systemd-networkd (Debian's cloud images),
// Packrat offers one reviewed move to NetworkManager, after which every
// network change works as on EL (checkpoints, Keep, Undo). NetworkManager's
// rollback doesn't exist until it's in charge, so the move has its own: a
// timer that puts the old setup back unless the move is kept.

// MoveRestoreAfter is how long the move waits for Keep before the old
// setup comes back by itself.
const MoveRestoreAfter = 2 * time.Minute

// Move is what the move would take over (Overview.Move).
type Move struct {
	From  string     `json:"from"` // ifupdown, netplan
	Ports []MovePort `json:"ports"`
	// Why the move can't be offered ("" if it can).
	Why string `json:"why,omitempty"`
}

// MovePort is one port's settings as the old setup has them.
type MovePort struct {
	Name    string   `json:"name"`
	Mode    string   `json:"mode"`              // dhcp, static
	Address string   `json:"address,omitempty"` // as it is now: 192.168.1.20/24
	Gateway string   `json:"gateway,omitempty"`
	DNS     []string `json:"dns"`
	MTU     int      `json:"mtu,omitempty"`
	// AddressMayChange: DHCP from ifupdown (another client ID).
	AddressMayChange bool `json:"address_may_change,omitempty"`
}

// moveOp is a step of the move: a command, or a file written.
type moveOp struct {
	cmd  []string
	path string
	data []byte
}

func (o moveOp) show() string {
	if o.path != "" {
		return "~ " + o.path
	}
	return strings.Join(o.cmd, " ")
}

type ipLink struct {
	Ifname   string `json:"ifname"`
	LinkType string `json:"link_type"`
	MTU      int    `json:"mtu"`
	Linkinfo *struct {
		InfoKind string `json:"info_kind"`
	} `json:"linkinfo"`
}

type ipAddr struct {
	Ifname   string `json:"ifname"`
	AddrInfo []struct {
		Family    string `json:"family"`
		Local     string `json:"local"`
		Prefixlen int    `json:"prefixlen"`
		Dynamic   bool   `json:"dynamic"`
	} `json:"addr_info"`
}

type ipRoute struct {
	Gateway string `json:"gateway"`
	Dev     string `json:"dev"`
}

// docker's own links never move: they aren't the NAS's ports.
func dockerLink(n string) bool {
	return n == "docker0" || strings.HasPrefix(n, "br-") || strings.HasPrefix(n, "veth")
}

// readMove works out the move when NetworkManager isn't running. nil: no
// old setup Packrat knows (the Why from read() stands).
func (m *Manager) readMove(ctx context.Context) *Move {
	mv := &Move{Ports: []MovePort{}}
	ifupdownPorts := map[string]string{} // port → dhcp, static
	if files, _ := m.Host.Glob("/etc/netplan/*.yaml"); len(files) > 0 {
		if out, _ := m.Host.Run(ctx, "systemctl", "is-active", "systemd-networkd"); strings.TrimSpace(string(out)) == "active" {
			mv.From = "netplan"
		}
	}
	if mv.From == "" {
		if b, err := m.Host.ReadFile("/etc/network/interfaces"); err == nil {
			for _, l := range strings.Split(string(b), "\n") {
				f := strings.Fields(l)
				if len(f) >= 4 && f[0] == "iface" && f[1] != "lo" && f[2] == "inet" && (f[3] == "dhcp" || f[3] == "static") {
					ifupdownPorts[f[1]] = f[3]
				}
				if len(f) >= 2 && (f[0] == "source" || f[0] == "source-directory") {
					if more, _ := m.Host.Glob("/etc/network/interfaces.d/*"); len(more) > 0 {
						mv.Why = "/etc/network/interfaces.d has files of its own: Packrat moves only what /etc/network/interfaces sets up. Move those settings into it, or set up NetworkManager by hand"
					}
				}
			}
			if len(ifupdownPorts) > 0 {
				mv.From = "ifupdown"
			}
		}
	}
	if mv.From == "" {
		return nil
	}
	var links []ipLink
	if out, err := m.Host.Run(ctx, "ip", "-j", "-d", "link", "show"); err == nil {
		json.Unmarshal(out, &links) //nolint:errcheck
	}
	var addrs []ipAddr
	if out, err := m.Host.Run(ctx, "ip", "-j", "-4", "addr", "show"); err == nil {
		json.Unmarshal(out, &addrs) //nolint:errcheck
	}
	var routes []ipRoute
	if out, err := m.Host.Run(ctx, "ip", "-j", "-4", "route", "show", "default"); err == nil {
		json.Unmarshal(out, &routes) //nolint:errcheck
	}
	addrOf := func(n string) (string, bool) {
		for _, a := range addrs {
			if a.Ifname != n {
				continue
			}
			for _, ai := range a.AddrInfo {
				if ai.Family == "inet" {
					return ai.Local + "/" + strconv.Itoa(ai.Prefixlen), ai.Dynamic
				}
			}
		}
		return "", false
	}
	for _, l := range links {
		if l.LinkType != "ether" || dockerLink(l.Ifname) {
			continue
		}
		addr, dynamic := addrOf(l.Ifname)
		if l.Linkinfo != nil && l.Linkinfo.InfoKind != "" {
			if addr != "" && mv.Why == "" {
				mv.Why = l.Ifname + " is a " + l.Linkinfo.InfoKind + " with an address: Packrat moves plain network ports only. Move the network to NetworkManager by hand (" + l.Ifname + " too), then manage it in Packrat"
			}
			continue
		}
		mode, configured := ifupdownPorts[l.Ifname]
		if mv.From == "netplan" {
			configured = addr != ""
			mode = map[bool]string{true: "dhcp", false: "static"}[dynamic]
		}
		if !configured {
			continue // no settings: NetworkManager leaves it down too
		}
		p := MovePort{Name: l.Ifname, Mode: mode, Address: addr, DNS: []string{}, MTU: l.MTU}
		for _, r := range routes {
			if r.Dev == l.Ifname {
				p.Gateway = r.Gateway
			}
		}
		if mode == "static" && addr == "" && mv.Why == "" {
			mv.Why = l.Ifname + " is set to a static address in " + mv.From + " but has none now: Packrat moves only settings it can see in use"
		}
		p.DNS = m.dnsOf(ctx, l.Ifname)
		p.AddressMayChange = mode == "dhcp" && mv.From == "ifupdown"
		mv.Ports = append(mv.Ports, p)
	}
	if len(mv.Ports) == 0 && mv.Why == "" {
		mv.Why = "no network port with settings to move"
	}
	return mv
}

// dnsOf: the DNS servers a port uses (systemd-resolved), or the system's.
func (m *Manager) dnsOf(ctx context.Context, dev string) []string {
	out := []string{}
	if b, err := m.Host.Run(ctx, "resolvectl", "dns", dev); err == nil {
		if _, v, ok := strings.Cut(string(b), ":"); ok {
			for _, s := range strings.Fields(v) {
				if sys.IPv4(s) {
					out = append(out, s)
				}
			}
			return out
		}
	}
	if b, err := m.Host.ReadFile("/etc/resolv.conf"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) == 2 && f[0] == "nameserver" && sys.IPv4(f[1]) && !strings.HasPrefix(f[1], "127.") {
				out = append(out, f[1])
			}
		}
	}
	return out
}

// moveBackup names the copy of the old setup.
func moveBackup(stamp string) string { return "/etc/packrat/backup/network-" + stamp + ".tar.gz" }

// nmConf keeps NetworkManager from bringing up ports nobody set up
// (it would start DHCP on every unused port by itself).
const nmConf = "/etc/NetworkManager/conf.d/10-packrat.conf"
const nmConfData = "# Written by Packrat: NetworkManager brings up only the ports with a profile.\n[main]\nno-auto-default=*\n"

// cloudConf keeps cloud-init from writing netplan again at the next boot.
const cloudConf = "/etc/cloud/cloud.cfg.d/99-packrat-network.cfg"
const cloudConfData = "# Written by Packrat: NetworkManager sets up the network now.\nnetwork: {config: disabled}\n"

// interfacesLo is /etc/network/interfaces after the move: loopback only.
const interfacesLo = "# Packrat moved this system's network to NetworkManager: the old\n# settings are in /etc/packrat/backup/network-*.tar.gz.\nsource /etc/network/interfaces.d/*\n\nauto lo\niface lo inet loopback\n"

// MoveUUID is a moved port's profile UUID: fixed per port, so the move
// brings up exactly that profile (NetworkManager makes an in-memory one of
// the same name for a port someone else configured) and the plan reads
// the same each time.
func MoveUUID(port string) string {
	h := sha256.Sum256([]byte("packrat network move " + port))
	h[6] = h[6]&0x0f | 0x50 // version 5 style
	h[8] = h[8]&0x3f | 0x80
	x := hex.EncodeToString(h[:16])
	return x[0:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:32]
}

// profileAdd is the NetworkManager profile for a moved port.
func profileAdd(p MovePort, static, fromNetplan bool) []string {
	c := []string{"nmcli", "connection", "add", "type", "ethernet", "con-name", p.Name, "ifname", p.Name, "connection.autoconnect", "yes", "connection.uuid", MoveUUID(p.Name)}
	if p.Mode == "static" || static {
		c = append(c, "ipv4.method", "manual", "ipv4.addresses", p.Address)
		if p.Gateway != "" {
			c = append(c, "ipv4.gateway", p.Gateway)
		}
		if len(p.DNS) > 0 {
			c = append(c, "ipv4.dns", strings.Join(p.DNS, ","))
		}
	} else {
		c = append(c, "ipv4.method", "auto")
		if fromNetplan {
			c = append(c, "ipv4.dhcp-client-id", "duid") // as systemd-networkd: the same lease
		}
	}
	if p.MTU > 0 && p.MTU != 1500 {
		c = append(c, "802-3-ethernet.mtu", strconv.Itoa(p.MTU))
	}
	return c
}

// RestoreUnit is the timer (and service) that puts the old setup back.
const RestoreUnit = "packrat-netmove-restore"

// movePlan reviews the move.
func (m *Manager) movePlan(ctx context.Context, q Request) (*Plan, error) {
	if out, _ := m.Host.Run(ctx, "systemctl", "is-active", "NetworkManager"); strings.TrimSpace(string(out)) == "active" {
		return nil, inputErr("NetworkManager already runs here: there's nothing to move")
	}
	mv := m.readMove(ctx)
	if mv == nil {
		return nil, inputErr("Packrat moves a network set up by ifupdown or netplan (systemd-networkd); this system has neither")
	}
	if mv.Why != "" {
		return nil, inputErr("%s", mv.Why)
	}
	self := sys.SelfDir()
	if self == "" {
		return nil, inputErr("Packrat doesn't know where packratd is installed, so it can't set up the restore")
	}
	for _, s := range q.StaticPorts {
		i := slices.IndexFunc(mv.Ports, func(p MovePort) bool { return p.Name == s })
		if i < 0 || mv.Ports[i].Mode != "dhcp" {
			return nil, inputErr("%s isn't a DHCP port of this system", s)
		}
	}
	stamp := m.now().Format("20060102-150405")
	backup := moveBackup(stamp)
	pl := &Plan{Action: "move", Interface: strings.Join(portNames(mv.Ports), ", "), Changes: []Change{}, Notes: []string{}, Warnings: []string{}}
	var ops []moveOp
	src := map[string]string{"netplan": "etc/netplan", "ifupdown": "etc/network"}[mv.From]
	ops = append(ops, moveOp{cmd: []string{"mkdir", "-p", sys.EtcBackupDir}}, // a fresh install has none yet (#137)
		moveOp{cmd: []string{"tar", "-czf", backup, "-C", "/", src}})
	ops = append(ops, moveOp{path: nmConf, data: []byte(nmConfData)})
	if _, err := m.Host.ModTime("/usr/sbin/NetworkManager"); err != nil {
		ops = append(ops, moveOp{cmd: []string{"apt-get", "update"}}, moveOp{cmd: []string{"env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y", "network-manager"}})
	}
	ops = append(ops, moveOp{cmd: []string{"systemctl", "enable", "--now", "NetworkManager"}})
	secs := strconv.Itoa(int(m.moveRestore() / time.Second))
	ops = append(ops, moveOp{cmd: sys.MoveRestoreTimer(secs, self, backup, mv.From, portNames(mv.Ports))})
	for _, p := range mv.Ports {
		static := slices.Contains(q.StaticPorts, p.Name)
		ops = append(ops, moveOp{cmd: profileAdd(p, static, mv.From == "netplan")})
		after := map[string]string{"dhcp": "DHCP", "static": p.Address}[p.Mode]
		if static {
			after = p.Address + " (static, from DHCP)"
		}
		pl.Changes = append(pl.Changes, Change{Label: p.Name, Before: mv.From + ": " + map[string]string{"dhcp": "DHCP", "static": p.Address}[p.Mode], After: "NetworkManager: " + after})
	}
	switch mv.From {
	case "netplan":
		files, _ := m.Host.Glob("/etc/netplan/*.yaml")
		for _, f := range files {
			ops = append(ops, moveOp{cmd: []string{"rm", "-f", f}})
		}
		if _, err := m.Host.ModTime("/etc/cloud"); err == nil {
			ops = append(ops, moveOp{path: cloudConf, data: []byte(cloudConfData)})
		}
		ops = append(ops, moveOp{cmd: []string{"netplan", "apply"}}, moveOp{cmd: sys.NetworkdStopCmd})
	case "ifupdown":
		// ifdown while the file still says how each port is set up: it
		// stops that port's DHCP client (dhcpcd), which would otherwise
		// keep working the port beside NetworkManager
		for _, p := range mv.Ports {
			ops = append(ops, moveOp{cmd: []string{"ifdown", "--force", p.Name}})
		}
		ops = append(ops, moveOp{path: "/etc/network/interfaces", data: []byte(interfacesLo)})
		// NetworkManager's ifupdown plugin leaves alone the ports
		// /etc/network/interfaces names, as it read it at start: read again
		ops = append(ops, moveOp{cmd: []string{"systemctl", "restart", "NetworkManager"}})
	}
	for _, p := range mv.Ports {
		ops = append(ops, moveOp{cmd: []string{"nmcli", "device", "set", p.Name, "managed", "yes"}}, moveOp{cmd: []string{"nmcli", "connection", "up", "uuid", MoveUUID(p.Name)}})
	}
	pl.mops, pl.moveFrom = ops, mv.From
	for _, o := range ops {
		pl.Commands = append(pl.Commands, o.show())
	}
	pl.Notes = append(pl.Notes,
		"From now on NetworkManager sets up the network, and every network change in Packrat comes with a 60-second rollback, as on AlmaLinux.",
		"Packrat copies the old setup to "+backup+" first.",
		fmt.Sprintf("The move has its own safety net: unless you press Keep within %d minutes (from the address the NAS has afterwards), a timer puts the old setup back by itself (packratd -restore-network). Undo puts it back at once.", int(m.moveRestore()/time.Minute)))
	if mv.From == "netplan" {
		pl.Notes = append(pl.Notes, "DHCP ports keep their address: NetworkManager asks with the same client ID as systemd-networkd (ipv4.dhcp-client-id duid).")
	}
	var may []string
	for _, p := range mv.Ports {
		if p.AddressMayChange && !slices.Contains(q.StaticPorts, p.Name) {
			may = append(may, p.Name+" ("+p.Address+")")
		}
	}
	if len(may) > 0 {
		pl.Moves = true
		pl.Warnings = append(pl.Warnings, "With DHCP, "+strings.Join(may, ", ")+" may get a different address: ifupdown's DHCP client identifies itself differently from NetworkManager's. To keep the address, make it static in the new profile ("+strings.Join(portNames(mv.Ports), ",")+" → pkr net move --static PORT). Otherwise find the NAS at its new address (the console shows it), log in there and press Keep these settings within 2 minutes.")
	}
	pl.Warnings = append(pl.Warnings, "Have a way in other than the network (a console, or a keyboard and screen) in case something goes wrong: the restore puts the old setup back, but only the network can bring you to Keep.")
	pl.Pkr = "pkr net move"
	if len(q.StaticPorts) > 0 {
		pl.Pkr += " --static " + strings.Join(q.StaticPorts, ",")
	}
	h := sha256.New()
	for _, c := range pl.Commands {
		if strings.HasPrefix(c, "tar ") || strings.Contains(c, RestoreUnit) {
			continue // name the time: not part of what was reviewed
		}
		fmt.Fprintln(h, c)
	}
	pl.Revision = hex.EncodeToString(h.Sum(nil)[:8])
	return pl, nil
}

func portNames(ps []MovePort) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Name
	}
	return out
}

func (m *Manager) moveRestore() time.Duration {
	if m.MoveRestore > 0 {
		return m.MoveRestore
	}
	return MoveRestoreAfter
}

// runMove makes the move, in the background: the steps up to the restore
// timer stop on the first failure with nothing switched; after it, a
// failure puts the old setup back at once.
func (m *Manager) runMove(ctx context.Context, pl *Plan, p *pending) {
	armed, startedNM := false, false
	for _, o := range pl.mops {
		m.logf(p, "$ "+o.show())
		var err error
		var out []byte
		if o.path != "" {
			w, ok := m.Host.(sys.Writer)
			if !ok {
				err = fmt.Errorf("can't write files")
			} else {
				err = w.WriteFile(o.path, o.data)
			}
		} else {
			out, err = m.Host.Run(ctx, o.cmd[0], o.cmd[1:]...)
		}
		if err != nil {
			m.logf(p, strings.TrimSpace(string(out)))
			if armed {
				m.restoreNow(ctx, p, "failed", fmt.Sprintf("%s failed (%v): the old setup is being put back", o.show(), err))
				return
			}
			if startedNM { // nothing switched: NetworkManager goes off again, as it was
				off := []string{"systemctl", "disable", "--now", "NetworkManager"}
				m.logf(p, "$ "+strings.Join(off, " "))
				m.Host.Run(ctx, off[0], off[1:]...) //nolint:errcheck
			}
			m.fail(p, fmt.Sprintf("%s failed (%v): nothing was switched, the old setup still runs", o.show(), err))
			return
		}
		if slices.Equal(o.cmd, []string{"systemctl", "enable", "--now", "NetworkManager"}) {
			startedNM = true
		}
		if len(o.cmd) > 0 && o.cmd[0] == "systemd-run" {
			armed = true
			m.mu.Lock()
			p.Deadline = m.now().Add(m.moveRestore())
			m.mu.Unlock()
		}
	}
	m.mu.Lock()
	if p.State == "applying" {
		p.State = "waiting"
		p.Log = append(p.Log, fmt.Sprintf("Moved. Waiting for Keep (until %s); then the old setup comes back by itself.", p.Deadline.Format("15:04:05")))
	}
	m.mu.Unlock()
}

// restoreNow starts the restore at once (Undo, or a failed move).
func (m *Manager) restoreNow(ctx context.Context, p *pending, state, msg string) {
	cmd := []string{"systemctl", "start", RestoreUnit + ".service"}
	m.logf(p, "$ "+strings.Join(cmd, " "))
	if out, err := m.Host.Run(ctx, cmd[0], cmd[1:]...); err != nil {
		// The restore runs as a oneshot unit, so this is its own failure
		// too: never report the old setup as back (#149).
		why := fmt.Sprintf("Putting the old network setup back failed (%v %s). See journalctl -u %s.service for what it did; until it's fixed, its timer tries again when the time is up.",
			err, strings.TrimSpace(string(out)), RestoreUnit)
		if state == "failed" {
			msg += ". " + why // the move's own failure first
		} else {
			msg = why
		}
		state = "failed"
	} else {
		// it ran: the timer has nothing left to do, and a later move sets its own
		stop := []string{"systemctl", "stop", RestoreUnit + ".timer"}
		m.logf(p, "$ "+strings.Join(stop, " "))
		m.Host.Run(ctx, stop[0], stop[1:]...) //nolint:errcheck
	}
	m.mu.Lock()
	p.State, p.ended = state, m.now()
	if state == "failed" {
		p.Error = msg
	}
	p.Log = append(p.Log, msg)
	m.mu.Unlock()
}

// keepMove stops the restore and retires the old setup's service.
func (m *Manager) keepMove(ctx context.Context, p *pending) error {
	for _, c := range [][]string{{"systemctl", "stop", RestoreUnit + ".timer"}} {
		m.logf(p, "$ "+strings.Join(c, " "))
		if out, err := m.Host.Run(ctx, c[0], c[1:]...); err != nil {
			return fmt.Errorf("%v %s", err, strings.TrimSpace(string(out)))
		}
	}
	old := sys.MoveRetireCmd(p.moveFrom)
	m.logf(p, "$ "+strings.Join(old, " "))
	if out, err := m.Host.Run(ctx, old[0], old[1:]...); err != nil {
		m.logf(p, fmt.Sprintf("(retiring the old service said: %v %s; NetworkManager runs the network either way)", err, strings.TrimSpace(string(out))))
	}
	return nil
}

// RestoreMove puts the old setup back (packratd -restore-network, run by
// the restore timer or Undo): NetworkManager is stopped, the backed-up
// files come back, the profiles the move wrote are removed and the old
// service starts. Its error is the restore's (#149): packratd exits with
// it, so Undo learns the old setup isn't back. If the saved files can't
// be put back, NetworkManager starts again with the move's profiles, so
// the NAS stays reachable as it was.
func RestoreMove(ctx context.Context, h interface {
	sys.Runner
}, backup, from string, ports []string) ([]string, error) {
	var log []string
	var failed []string
	run := func(c ...string) error {
		out, err := h.Run(ctx, c[0], c[1:]...)
		l := "$ " + strings.Join(c, " ")
		if err != nil {
			l += fmt.Sprintf("   (%v %s)", err, strings.TrimSpace(string(out)))
		}
		log = append(log, l)
		return err
	}
	must := func(c ...string) {
		if run(c...) != nil {
			failed = append(failed, strings.Join(c, " "))
		}
	}
	run("systemctl", "disable", "--now", "NetworkManager") //nolint:errcheck // the restore goes on: the old service must come back
	if err := run("tar", "-xzf", backup, "-C", "/"); err != nil {
		run("systemctl", "enable", "--now", "NetworkManager") //nolint:errcheck
		return log, fmt.Errorf("the saved setup in %s couldn't be put back (%v): NetworkManager was started again with the move's profiles", backup, err)
	}
	for _, p := range ports {
		must("rm", "-f", sys.MovedProfile(p)) // only the profiles the move wrote
	}
	switch from {
	case "netplan":
		must("rm", "-f", cloudConf)
		must("netplan", "apply")
		must(sys.NetworkdStartCmd...)
	case "ifupdown":
		// NetworkManager leaves its addresses on the ports when it stops:
		// clear them, so ifupdown's DHCP sets the port up as before
		for _, p := range ports {
			run("ip", "-4", "addr", "flush", "dev", p) //nolint:errcheck // a port may have none
		}
		must("systemctl", "restart", "networking")
	}
	if len(failed) > 0 {
		return log, fmt.Errorf("the saved setup is back in place, but these failed: %s", strings.Join(failed, "; "))
	}
	return log, nil
}
