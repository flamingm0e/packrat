// Package network reads and changes the NAS's network ports through
// NetworkManager: DHCP or a static IPv4 address, DNS, MTU, and bonds.
//
// Every change runs inside a NetworkManager checkpoint with a rollback
// timeout (design: apply with automatic 60-second rollback).
// NetworkManager itself puts the old settings back when the change isn't
// confirmed in time, so a change that cuts the NAS off undoes itself even
// if packratd stops. The confirmation has to come from wherever the person
// reaches the NAS now: the web UI at the new address, or a terminal that
// still answers.
package network

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/sys"
	"packrat/internal/tz"
)

// ErrInput is a problem with a request (HTTP 400).
var ErrInput = errors.New("invalid request")

// ErrStale: the plan changed since it was shown (HTTP 409).
var ErrStale = errors.New("the network changed since the plan was made; review it again")

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// RollbackAfter is how long a change waits for its confirmation.
const RollbackAfter = 60 * time.Second

// Manager reads and changes the network.
type Manager struct {
	Host sys.Runner
	Now  func() time.Time
	// Rollback overrides RollbackAfter (tests).
	Rollback time.Duration
	// MoveRestore overrides MoveRestoreAfter (tests).
	MoveRestore time.Duration
	// Start runs a change's steps; nil runs them in a goroutine a moment
	// after the answer to Apply has gone out (the change may cut the very
	// connection that asked for it). Tests run them at once.
	Start func(f func())

	mu      sync.Mutex
	pending *pending
	// op runs one confirm or undo at a time: two confirmations at once
	// (two tabs) mustn't let the second report a rollback after the first
	// kept the change (#112).
	op sync.Mutex
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

func (m *Manager) rollback() time.Duration {
	if m.Rollback > 0 {
		return m.Rollback
	}
	return RollbackAfter
}

// Overview is GET /api/v1/network.
type Overview struct {
	// Handled: NetworkManager runs here, so Packrat can change the network.
	Handled    bool        `json:"handled"`
	Why        string      `json:"why,omitempty"`
	Gateway    string      `json:"gateway,omitempty"`
	DNS        []string    `json:"dns"`
	Interfaces []Interface `json:"interfaces"`
	Pending    *Pending    `json:"pending,omitempty"`
	// RollbackSeconds is how long a change waits for its confirmation.
	RollbackSeconds int `json:"rollback_seconds"`
	// Move: NetworkManager doesn't run, but Packrat can move this
	// system's network to it (Debian: ifupdown or netplan).
	Move *Move `json:"move,omitempty"`
}

// Interface is a network port or a bond.
type Interface struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"` // ethernet, bond, vlan
	State      string   `json:"state"`
	Link       bool     `json:"link"`
	SpeedMbps  int      `json:"speed_mbps,omitempty"`
	Driver     string   `json:"driver,omitempty"`
	MAC        string   `json:"mac,omitempty"`
	Connection string   `json:"connection,omitempty"` // NetworkManager profile
	UUID       string   `json:"uuid,omitempty"`
	Mode       string   `json:"mode,omitempty"` // dhcp, static ("" for a bond port or no profile)
	Addresses  []string `json:"addresses"`      // as it is now
	Address    string   `json:"address,omitempty"`
	Gateway    string   `json:"gateway,omitempty"`
	DNS        []string `json:"dns"`     // set in the profile ([] with DHCP: DHCP's)
	DNSNow     []string `json:"dns_now"` // in use
	Search     []string `json:"search"`
	MTU        int      `json:"mtu"`     // set in the profile; 0 = automatic
	MTUNow     int      `json:"mtu_now"` // in use
	Default    bool     `json:"default"` // carries the default route
	Bond       *Bond    `json:"bond,omitempty"`
	MemberOf   string   `json:"member_of,omitempty"`
	// VLAN: a VLAN's port and ID (Phase 10, owner 2026-12-12).
	VLAN *VLAN `json:"vlan,omitempty"`
	// Why the interface can't be changed here ("" if it can).
	Why string `json:"why,omitempty"`
}

// VLAN is the port a VLAN rides on, and its ID.
type VLAN struct {
	Parent string `json:"parent"`
	ID     int    `json:"id"`
}

// vlanOf reads a VLAN's port and ID from its name (port.ID: Packrat names
// them so).
func vlanOf(name string) *VLAN {
	i := strings.LastIndex(name, ".")
	if i <= 0 {
		return nil
	}
	id, err := strconv.Atoi(name[i+1:])
	if err != nil || id < 1 || id > 4094 {
		return nil
	}
	return &VLAN{Parent: name[:i], ID: id}
}

// Bond is a bond's mode and its ports.
type Bond struct {
	Mode    string   `json:"mode"` // 802.3ad, active-backup, balance-alb, …
	Members []string `json:"members"`
}

// profile is a NetworkManager connection profile.
type profile struct {
	ID, UUID, Type, Iface, Controller, MAC string
	Autoconnect                            bool
	Method, Address, Gateway               string
	DNS, Search                            []string
	IgnoreAutoDNS                          bool
	MTU                                    int
	BondMode                               string
}

const profileFields = "connection.id,connection.uuid,connection.type,connection.interface-name,connection.autoconnect,connection.controller," +
	"802-3-ethernet.mac-address,802-3-ethernet.mtu,ipv4.method,ipv4.addresses,ipv4.gateway,ipv4.dns,ipv4.dns-search,ipv4.ignore-auto-dns,bond.options"

const deviceFields = "GENERAL.HWADDR,GENERAL.MTU,GENERAL.DRIVER,IP4.ADDRESS,IP4.GATEWAY,IP4.DNS,WIRED-PROPERTIES.CARRIER"

// splitTerse splits a line of nmcli -t's table output: fields are
// separated by ":", and a ":" or "\" inside a value is escaped with "\".
func splitTerse(l string) []string {
	var out []string
	var b strings.Builder
	for i := 0; i < len(l); i++ {
		switch {
		case l[i] == '\\' && i+1 < len(l):
			i++
			b.WriteByte(l[i])
		case l[i] == ':':
			out = append(out, b.String())
			b.Reset()
		default:
			b.WriteByte(l[i])
		}
	}
	return append(out, b.String())
}

// keyValues reads nmcli -t's "field:value" lines (show commands). A
// repeated field (IP4.ADDRESS[1], [2]) collects every value.
func keyValues(b []byte) map[string][]string {
	kv := map[string][]string{}
	for _, l := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		if i := strings.Index(k, "["); i > 0 {
			k = k[:i]
		}
		kv[k] = append(kv[k], v)
	}
	return kv
}

func first(kv map[string][]string, k string) string {
	if v := kv[k]; len(v) > 0 {
		return v[0]
	}
	return ""
}

func commaList(s string) []string {
	out := []string{}
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

func (m *Manager) profile(ctx context.Context, uuid string) (profile, error) {
	out, err := m.Host.Run(ctx, "nmcli", "-t", "-f", profileFields, "connection", "show", "uuid", uuid)
	if err != nil {
		return profile{}, err
	}
	kv := keyValues(out)
	p := profile{ID: first(kv, "connection.id"), UUID: first(kv, "connection.uuid"), Type: first(kv, "connection.type"),
		Iface: first(kv, "connection.interface-name"), Controller: first(kv, "connection.controller"),
		MAC: strings.ToUpper(first(kv, "802-3-ethernet.mac-address")), Autoconnect: first(kv, "connection.autoconnect") == "yes",
		Method: first(kv, "ipv4.method"), Gateway: first(kv, "ipv4.gateway"),
		DNS: commaList(first(kv, "ipv4.dns")), Search: commaList(first(kv, "ipv4.dns-search")),
		IgnoreAutoDNS: first(kv, "ipv4.ignore-auto-dns") == "yes"}
	if a := commaList(first(kv, "ipv4.addresses")); len(a) > 0 {
		p.Address = a[0]
	}
	p.MTU, _ = strconv.Atoi(first(kv, "802-3-ethernet.mtu"))
	for _, o := range strings.Split(first(kv, "bond.options"), ",") {
		if v, ok := strings.CutPrefix(o, "mode="); ok {
			p.BondMode = v
		}
	}
	return p, nil
}

// state is what Overview reads, with the profiles a plan needs.
type state struct {
	ov       *Overview
	profiles map[string]profile // by UUID
	ethernet []profile          // every ethernet profile (old ones of bond ports too)
}

// Overview reads the network.
func (m *Manager) Overview(ctx context.Context) (*Overview, error) {
	st, err := m.read(ctx)
	if err != nil {
		return nil, err
	}
	st.ov.Pending = m.status()
	if st.ov.Pending != nil {
		st.ov.Pending = m.settle(ctx, st)
	}
	return st.ov, nil
}

// settings is what a rollback must bring back: every profile, and how each
// port is set up and runs. An address from DHCP isn't compared, as it may
// be a new one, only that there is one.
type settings struct {
	profiles map[string]profile
	ports    map[string]port
}

type port struct {
	kind, uuid, memberOf, static string
	connected, hasAddress        bool
	mtu                          int
}

func (st *state) settings() *settings {
	s := &settings{profiles: st.profiles, ports: map[string]port{}}
	for _, i := range st.ov.Interfaces {
		v := port{kind: i.Kind, uuid: i.UUID, memberOf: i.MemberOf, connected: strings.HasPrefix(i.State, "connected"), hasAddress: len(i.Addresses) > 0, mtu: i.MTUNow}
		if i.Mode == "static" && slices.Contains(i.Addresses, i.Address) {
			v.static = i.Address
		}
		s.ports[i.Name] = v
	}
	return s
}

// settleFor is how long after the deadline a change still shows as
// waiting, with no time left: NetworkManager may be putting it back.
const settleFor = 20 * time.Second

// settle looks whether a change that wasn't confirmed in time was put back:
// it says so only when NetworkManager has let go of the checkpoint and the
// settings are what they were before (#469, and #307).
func (m *Manager) settle(ctx context.Context, st *state) *Pending {
	m.mu.Lock()
	p := m.pending
	if p == nil || !p.expired {
		defer m.mu.Unlock()
		if p == nil {
			return nil
		}
		return m.view(p)
	}
	before, ck := p.before, p.checkpoint
	m.mu.Unlock()
	back := before != nil && st.ov.Handled && reflect.DeepEqual(before, st.settings()) && m.released(ctx, ck)
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.expired && back {
		p.State, p.Error, p.expired = "rolled-back", "", false
		p.Log = append(p.Log, "Checked: the old settings are back.")
	}
	v := m.view(p)
	if p.expired && m.now().Sub(p.Deadline) < settleFor {
		v.State, v.Error, v.Left = "waiting", "", 0
	}
	return v
}

// released: NetworkManager no longer holds the checkpoint. False when it
// can't be told.
func (m *Manager) released(ctx context.Context, ck string) bool {
	out, err := m.Host.Run(ctx, "busctl", "get-property", nm, nmPath, nm, "Checkpoints")
	f := strings.Fields(string(out))
	return err == nil && len(f) >= 2 && f[0] == "ao" && !slices.Contains(f[2:], `"`+ck+`"`)
}

func (m *Manager) read(ctx context.Context) (*state, error) {
	ov := &Overview{DNS: []string{}, Interfaces: []Interface{}, RollbackSeconds: int(m.rollback() / time.Second)}
	st := &state{ov: ov, profiles: map[string]profile{}}
	out, err := m.Host.Run(ctx, "nmcli", "-t", "-f", "DEVICE,TYPE,STATE,CONNECTION,CON-UUID", "device")
	if err != nil {
		ov.Why = "NetworkManager isn't running on this system, so Packrat can't change the network here yet (" + strings.TrimSpace(err.Error()) + ")"
		if mv := m.readMove(ctx); mv != nil {
			ov.Move = mv
			if mv.Why == "" {
				ov.Why = "NetworkManager doesn't run here: " + mv.From + " sets up the network. Packrat can move it to NetworkManager, reviewed and with a restore if you don't keep it (pkr net move)."
			} else {
				ov.Why = "NetworkManager doesn't run here (" + mv.From + " sets up the network), and Packrat can't move it: " + mv.Why
			}
		}
		return st, nil
	}
	ov.Handled = true
	if pr, err := m.Host.Run(ctx, "nmcli", "-t", "-f", "UUID,TYPE", "connection", "show"); err == nil {
		for _, l := range strings.Split(strings.TrimSpace(string(pr)), "\n") {
			f := splitTerse(l)
			if len(f) == 2 && f[1] == "802-3-ethernet" && sys.NMUUID(f[0]) {
				if p, err := m.profile(ctx, f[0]); err == nil {
					st.ethernet = append(st.ethernet, p)
					st.profiles[p.UUID] = p
				}
			}
		}
	}
	// The default route NetworkManager prefers: the lowest metric.
	defDev, defGW := "", ""
	if out, err := m.Host.Run(ctx, "ip", "-j", "route", "show", "default"); err == nil {
		var rs []struct {
			Dev     string `json:"dev"`
			Gateway string `json:"gateway"`
			Metric  int    `json:"metric"`
		}
		if json.Unmarshal(out, &rs) == nil {
			best := -1
			for _, r := range rs {
				if best < 0 || r.Metric < best {
					best, defDev, defGW = r.Metric, r.Dev, r.Gateway
				}
			}
		}
	}
	if defDev != "" {
		ov.Gateway = defGW
	}
	members := map[string][]string{} // bond → ports
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := splitTerse(l)
		if len(f) < 5 {
			continue
		}
		dev, kind, devState, conName, uuid := f[0], f[1], f[2], f[3], f[4]
		if (kind != "ethernet" && kind != "bond" && kind != "vlan") || devState == "unmanaged" || strings.HasPrefix(dev, "veth") || !sys.IfaceName(dev) {
			continue
		}
		it := Interface{Name: dev, Kind: kind, State: devState, Connection: conName, Addresses: []string{}, DNS: []string{}, DNSNow: []string{}, Search: []string{}}
		if sys.NMUUID(uuid) {
			it.UUID = uuid
			p, ok := st.profiles[uuid]
			if !ok {
				if p, err = m.profile(ctx, uuid); err == nil {
					st.profiles[uuid], ok = p, true
				}
			}
			if ok {
				it.MTU, it.DNS, it.Search = p.MTU, p.DNS, p.Search
				switch {
				case p.Controller != "":
					it.MemberOf = p.Controller
				case p.Method == "manual":
					it.Mode, it.Address, it.Gateway = "static", p.Address, p.Gateway
				case p.Method == "auto":
					it.Mode = "dhcp"
				}
				if kind == "bond" {
					it.Bond = &Bond{Mode: p.BondMode, Members: []string{}}
				}
				if kind == "vlan" {
					it.VLAN = vlanOf(dev)
				}
			}
		}
		if d, err := m.Host.Run(ctx, "nmcli", "-t", "-f", deviceFields, "device", "show", dev); err == nil {
			kv := keyValues(d)
			it.MAC = strings.ToUpper(first(kv, "GENERAL.HWADDR"))
			it.MTUNow, _ = strconv.Atoi(first(kv, "GENERAL.MTU"))
			it.Driver = first(kv, "GENERAL.DRIVER")
			it.Link = first(kv, "WIRED-PROPERTIES.CARRIER") == "on" || strings.HasPrefix(devState, "connected")
			it.Addresses = append(it.Addresses, kv["IP4.ADDRESS"]...)
			if gw := first(kv, "IP4.GATEWAY"); gw != "" && gw != "--" {
				if defDev != "" {
					it.Default = dev == defDev
				} else {
					it.Default = ov.Gateway == ""
					if it.Default {
						ov.Gateway = gw
					}
				}
				if it.Gateway == "" {
					it.Gateway = gw
				}
			}
			for _, d := range kv["IP4.DNS"] {
				if !slices.Contains(ov.DNS, d) {
					ov.DNS = append(ov.DNS, d)
				}
			}
			it.DNSNow = append(it.DNSNow, kv["IP4.DNS"]...)
		}
		if b, err := m.Host.ReadFile("/sys/class/net/" + dev + "/speed"); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && n > 0 {
				it.SpeedMbps = n
			}
		}
		if it.MemberOf != "" {
			members[it.MemberOf] = append(members[it.MemberOf], dev)
		}
		switch {
		case it.UUID == "" && it.Kind != "ethernet":
			it.Why = "no NetworkManager profile on this port"
		case it.MemberOf != "":
			it.Why = "a port of " + it.MemberOf + ": change the bond instead"
		}
		ov.Interfaces = append(ov.Interfaces, it)
	}
	for i := range ov.Interfaces {
		it := &ov.Interfaces[i]
		if it.Bond != nil {
			it.Bond.Members = append(it.Bond.Members, members[it.Name]...)
			it.Bond.Members = append(it.Bond.Members, members[it.UUID]...)
			slices.Sort(it.Bond.Members)
		}
	}
	return st, nil
}

// ---- Plans --------------------------------------------------------------------

// Request is a change: set (an interface's addresses, DNS and MTU), bond
// (make a bond of ports) or unbond (take a bond apart).
type Request struct {
	Action    string `json:"action"`
	Interface string `json:"interface,omitempty"` // set, unbond
	// IPv4: dhcp or static; with static, Address (192.168.1.20/24) and an
	// optional Gateway. DNS and Search go with either (with DHCP they
	// replace what DHCP hands out).
	Mode    string   `json:"mode,omitempty"`
	Address string   `json:"address,omitempty"`
	Gateway string   `json:"gateway,omitempty"`
	DNS     []string `json:"dns,omitempty"`
	Search  []string `json:"search,omitempty"`
	// MTU: nil leaves it, 0 is automatic.
	MTU *int `json:"mtu,omitempty"`
	// vlan: the port it rides on is Interface; VLANID is its ID
	VLANID int `json:"vlan_id,omitempty"`
	// bond
	Name     string   `json:"name,omitempty"`
	BondMode string   `json:"bond_mode,omitempty"` // lacp (802.3ad), active-backup, balance-alb
	Members  []string `json:"members,omitempty"`
	// StaticPorts (move): DHCP ports whose current address becomes
	// static in their new NetworkManager profile.
	StaticPorts []string `json:"static_ports,omitempty"`
	// Via is the address the person reaches the NAS at (the API fills it
	// in from the request), to warn when it moves.
	Via      string `json:"-"`
	Revision string `json:"revision,omitempty"`
}

// Change is a setting before and after.
type Change struct {
	Label  string `json:"label"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// Plan is what a change does.
type Plan struct {
	Action    string   `json:"action"`
	Interface string   `json:"interface"`
	Changes   []Change `json:"changes"`
	Commands  []string `json:"commands"`
	Notes     []string `json:"notes"`
	Warnings  []string `json:"warnings"`
	// Moves: the address the NAS is reached at changes or may change;
	// NewAddress is the new one when it's known.
	Moves      bool   `json:"moves"`
	NewAddress string `json:"new_address,omitempty"`
	Pkr        string `json:"pkr"`
	Revision   string `json:"revision"`
	ops        [][]string
	mops       []moveOp // the move's steps
	moveFrom   string   // the move's old setup: ifupdown, netplan
}

var bondModes = map[string]string{"lacp": "802.3ad", "802.3ad": "802.3ad", "active-backup": "active-backup", "balance-alb": "balance-alb"}

// BondModeText says what a bond mode is, for people.
func BondModeText(m string) string {
	switch m {
	case "802.3ad":
		return "802.3ad (LACP)"
	case "active-backup":
		return "active-backup"
	case "balance-alb":
		return "balance-alb"
	}
	return m
}

func ipOf(cidr string) string {
	ip, _, err := net.ParseCIDR(cidr)
	if err != nil {
		return ""
	}
	return ip.String()
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func mtuText(n int) string {
	if n == 0 {
		return "automatic"
	}
	return strconv.Itoa(n)
}

// broadcast is the last address of an IPv4 network.
func broadcast(n *net.IPNet) net.IP {
	ip := n.IP.To4()
	b := make(net.IP, len(ip))
	for i := range ip {
		b[i] = ip[i] | ^n.Mask[len(n.Mask)-len(ip)+i]
	}
	return b
}

// ipv4 checks a request's IPv4 settings and returns the profile
// properties they set, with the changes from the old profile (zero for a
// new one).
func ipv4(q Request, old profile) ([]string, []Change, error) {
	var props []string
	var ch []Change
	set := func(k, v string) { props = append(props, k, v) }
	for _, d := range q.DNS {
		if !sys.IPv4(d) {
			return nil, nil, inputErr("DNS server %q isn't an IPv4 address (IPv6 isn't set up by Packrat yet)", d)
		}
	}
	for _, d := range q.Search {
		if !sys.DNSName(d) {
			return nil, nil, inputErr("search domain %q isn't a domain name", d)
		}
	}
	oldMode := map[string]string{"manual": "static", "auto": "DHCP"}[old.Method]
	switch q.Mode {
	case "static":
		if !sys.IPv4CIDR(q.Address) {
			return nil, nil, inputErr("static: give the address with its prefix, like 192.168.1.20/24")
		}
		ip, subnet, _ := net.ParseCIDR(q.Address)
		if ip.Equal(subnet.IP) || ip.IsLoopback() || ip.IsMulticast() || ip.IsUnspecified() {
			return nil, nil, inputErr("%s can't be the NAS's address", q.Address)
		}
		ones, bits := subnet.Mask.Size()
		if ones < bits-1 && ip.Equal(broadcast(subnet)) {
			return nil, nil, inputErr("%s is the broadcast address of its network: it can't be the NAS's address", q.Address)
		}
		if q.Gateway != "" {
			gw := net.ParseIP(q.Gateway)
			switch {
			case !sys.IPv4(q.Gateway):
				return nil, nil, inputErr("gateway %q isn't an IPv4 address", q.Gateway)
			case gw.Equal(ip):
				return nil, nil, inputErr("the gateway %s is the NAS's own address: give the router's", q.Gateway)
			case !subnet.Contains(gw):
				return nil, nil, inputErr("the gateway %s isn't in %s, so the NAS couldn't reach it", q.Gateway, subnet)
			case ones < bits-1 && (gw.Equal(subnet.IP) || gw.Equal(broadcast(subnet))):
				return nil, nil, inputErr("%s is the network or broadcast address of %s, not a gateway", q.Gateway, subnet)
			}
		}
		if old.Method != "manual" {
			ch = append(ch, Change{"IPv4", orDash(oldMode), "static"})
		}
		if old.Address != q.Address || old.Method != "manual" {
			ch = append(ch, Change{"Address", orDash(old.Address), q.Address})
		}
		if old.Gateway != q.Gateway {
			ch = append(ch, Change{"Gateway", orDash(old.Gateway), orDash(q.Gateway)})
		}
		set("ipv4.method", "manual")
		set("ipv4.addresses", q.Address)
		set("ipv4.gateway", q.Gateway)
		set("ipv4.ignore-auto-dns", "no")
	case "dhcp":
		if old.Method != "auto" {
			ch = append(ch, Change{"IPv4", orDash(oldMode), "DHCP"})
		}
		set("ipv4.method", "auto")
		set("ipv4.addresses", "")
		set("ipv4.gateway", "")
		set("ipv4.ignore-auto-dns", map[bool]string{true: "yes", false: "no"}[len(q.DNS) > 0])
	default:
		return nil, nil, inputErr("mode: dhcp or static")
	}
	if !slices.Equal(old.DNS, q.DNS) {
		after := strings.Join(q.DNS, ", ")
		if after == "" && q.Mode == "dhcp" {
			after = "from DHCP"
		}
		ch = append(ch, Change{"DNS servers", orDash(strings.Join(old.DNS, ", ")), orDash(after)})
	}
	if !slices.Equal(old.Search, q.Search) {
		ch = append(ch, Change{"Search domain", orDash(strings.Join(old.Search, ", ")), orDash(strings.Join(q.Search, ", "))})
	}
	set("ipv4.dns", strings.Join(q.DNS, ","))
	set("ipv4.dns-search", strings.Join(q.Search, ","))
	return props, ch, nil
}

func mtuProps(q Request, old profile) ([]string, []Change, error) {
	if q.MTU == nil {
		return nil, nil, nil
	}
	n := *q.MTU
	if n != 0 && (n < 576 || n > 9216) {
		return nil, nil, inputErr("MTU: 576 to 9216, or 0 for automatic")
	}
	if n == old.MTU {
		return nil, nil, nil
	}
	v := "auto"
	if n > 0 {
		v = strconv.Itoa(n)
	}
	return []string{"802-3-ethernet.mtu", v}, []Change{{"MTU", mtuText(old.MTU), mtuText(n)}}, nil
}

// moves fills in whether the address the person uses goes away.
func moves(pl *Plan, q Request, it Interface) {
	host := q.Via
	if h, _, err := net.SplitHostPort(q.Via); err == nil {
		host = h
	}
	on := false
	for _, a := range it.Addresses {
		if ipOf(a) == host {
			on = true
		}
	}
	if !on {
		return
	}
	switch {
	case q.Mode == "static" && ipOf(q.Address) != host:
		pl.Moves, pl.NewAddress = true, ipOf(q.Address)
	case q.Mode == "dhcp" && it.Mode != "dhcp":
		pl.Moves = true
	}
}

func joinOps(pl *Plan) {
	pl.Commands = []string{}
	for _, o := range pl.ops {
		var b strings.Builder
		for i, a := range o {
			if i > 0 {
				b.WriteByte(' ')
			}
			if a == "" || strings.ContainsAny(a, " ,") && !strings.HasPrefix(a, "mode=") {
				b.WriteString(strconv.Quote(a))
			} else {
				b.WriteString(a)
			}
		}
		pl.Commands = append(pl.Commands, b.String())
	}
}

func ipFlags(q Request) string {
	s := ""
	if q.Mode == "static" {
		s += " --static " + q.Address
		if q.Gateway != "" {
			s += " --gateway " + q.Gateway
		}
	} else {
		s += " --dhcp"
	}
	if len(q.DNS) > 0 {
		s += " --dns " + strings.Join(q.DNS, ",")
	}
	if len(q.Search) > 0 {
		s += " --search " + strings.Join(q.Search, ",")
	}
	if q.MTU != nil {
		s += " --mtu " + map[bool]string{true: "auto", false: strconv.Itoa(*q.MTU)}[*q.MTU == 0]
	}
	return s
}

// Plan works out a change without making it.
func (m *Manager) Plan(ctx context.Context, q Request) (*Plan, error) {
	if q.Action == "move" {
		return m.movePlan(ctx, q)
	}
	st, err := m.read(ctx)
	if err != nil {
		return nil, err
	}
	if !st.ov.Handled {
		return nil, inputErr("%s", st.ov.Why)
	}
	find := func(name string) (Interface, bool) {
		i := slices.IndexFunc(st.ov.Interfaces, func(it Interface) bool { return it.Name == name })
		if i < 0 {
			return Interface{}, false
		}
		return st.ov.Interfaces[i], true
	}
	pl := &Plan{Action: q.Action, Interface: q.Interface, Changes: []Change{}, Notes: []string{}, Warnings: []string{}}
	switch q.Action {
	case "set":
		it, ok := find(q.Interface)
		if !ok {
			return nil, inputErr("there is no network port %q", q.Interface)
		}
		if it.Why != "" {
			return nil, inputErr("%s: %s", it.Name, it.Why)
		}
		if it.UUID == "" {
			// a port nothing set up (a spare port after the move to
			// NetworkManager on Debian): the change makes its profile,
			// which the checkpoint removes again if it's not kept
			if q.Mode == "" {
				return nil, inputErr("%s has no settings yet: give --dhcp or --static ADDRESS/PREFIX", it.Name)
			}
			props, ch, err := ipv4(q, profile{})
			if err != nil {
				return nil, err
			}
			mp, mch, err := mtuProps(q, profile{})
			if err != nil {
				return nil, err
			}
			uuid := MoveUUID(it.Name)
			add := []string{"nmcli", "connection", "add", "type", "ethernet", "con-name", it.Name, "ifname", it.Name, "connection.autoconnect", "yes", "connection.uuid", uuid}
			pl.Changes = append(append([]Change{{"Profile", "—", "new (" + it.Name + ")"}}, ch...), mch...)
			pl.ops = [][]string{append(append(add, props...), mp...), {"nmcli", "connection", "up", "uuid", uuid}}
			pl.Notes = append(pl.Notes, it.Name+" has no NetworkManager profile yet: Packrat makes one with these settings, connected at boot.")
			moves(pl, q, it)
			pl.Pkr = "pkr net set " + it.Name + ipFlags(q)
			break
		}
		old := st.profiles[it.UUID]
		if (it.Kind == "bond" || it.Kind == "vlan") && old.UUID == "" {
			if old, err = m.profile(ctx, it.UUID); err != nil {
				return nil, err
			}
		}
		props, ch, err := ipv4(q, old)
		if err != nil {
			return nil, err
		}
		mp, mch, err := mtuProps(q, old)
		if err != nil {
			return nil, err
		}
		pl.Changes = append(ch, mch...)
		if len(pl.Changes) == 0 {
			return nil, inputErr("nothing to change")
		}
		pl.ops = [][]string{append([]string{"nmcli", "connection", "modify", "uuid", it.UUID}, append(props, mp...)...),
			{"nmcli", "connection", "up", "uuid", it.UUID}}
		moves(pl, q, it)
		if it.Default && q.Mode == "static" && q.Gateway == "" {
			pl.Warnings = append(pl.Warnings, it.Name+" carries the default route now. Without a gateway the NAS can't reach other networks (updates, cloud backups, alerts).")
		}
		pl.Pkr = "pkr net set " + it.Name + ipFlags(q)
	case "bond":
		mode := bondModes[q.BondMode]
		if q.BondMode == "" {
			mode = "802.3ad"
		}
		if mode == "" {
			return nil, inputErr("bond mode: lacp, active-backup or balance-alb")
		}
		if !sys.BondName(q.Name) {
			return nil, inputErr("a bond is called bond0 to bond999")
		}
		if _, taken := find(q.Name); taken {
			return nil, inputErr("there is already a %s", q.Name)
		}
		if len(q.Members) < 2 {
			return nil, inputErr("a bond needs at least two ports")
		}
		var ports []Interface
		for _, n := range q.Members {
			it, ok := find(n)
			switch {
			case !ok:
				return nil, inputErr("there is no network port %q", n)
			case it.Kind != "ethernet":
				return nil, inputErr("%s isn't an Ethernet port", n)
			case it.MemberOf != "":
				return nil, inputErr("%s is already a port of %s", n, it.MemberOf)
			case slices.ContainsFunc(ports, func(p Interface) bool { return p.Name == n }):
				return nil, inputErr("%s is listed twice", n)
			}
			ports = append(ports, it)
		}
		props, _, err := ipv4(q, profile{})
		if err != nil {
			return nil, err
		}
		mp, _, err := mtuProps(q, profile{})
		if err != nil {
			return nil, err
		}
		add := append([]string{"nmcli", "connection", "add", "type", "bond", "con-name", q.Name, "ifname", q.Name, "bond.options", "mode=" + mode + ",miimon=100"}, props...)
		add = append(add, mp...)
		add = append(add, "connection.autoconnect-ports", "1")
		pl.ops = append(pl.ops, add)
		for _, p := range ports {
			pl.ops = append(pl.ops, []string{"nmcli", "connection", "add", "type", "ethernet", "con-name", q.Name + "-" + p.Name, "ifname", p.Name, "controller", q.Name, "port-type", "bond"})
		}
		for _, p := range ports {
			if p.UUID != "" {
				pl.ops = append(pl.ops, []string{"nmcli", "connection", "modify", "uuid", p.UUID, "connection.autoconnect", "no"})
			}
		}
		pl.ops = append(pl.ops, []string{"nmcli", "connection", "up", "id", q.Name})
		for _, p := range ports {
			pl.ops = append(pl.ops, []string{"nmcli", "connection", "up", "id", q.Name + "-" + p.Name})
		}
		names := make([]string, len(ports))
		var carried []string
		for i, p := range ports {
			names[i] = p.Name
			if len(p.Addresses) > 0 {
				carried = append(carried, p.Name+" ("+strings.Join(p.Addresses, ", ")+")")
			}
			// the person's address is on a port: the bond takes over
			if slices.ContainsFunc(p.Addresses, func(a string) bool { return ipOf(a) == hostOf(q.Via) }) {
				if q.Mode == "dhcp" {
					pl.Moves = true
				} else if ipOf(q.Address) != hostOf(q.Via) {
					pl.Moves, pl.NewAddress = true, ipOf(q.Address)
				}
			}
		}
		pl.Interface = q.Name
		after := "DHCP"
		if q.Mode == "static" {
			after = q.Address
		}
		pl.Changes = append(pl.Changes, Change{"Bond", "—", q.Name + " · " + BondModeText(mode) + " · " + strings.Join(names, " + ")}, Change{"Address", "—", after})
		if len(carried) > 0 {
			pl.Notes = append(pl.Notes, "The ports' own settings stop being used ("+strings.Join(carried, "; ")+"); the bond's settings replace them. They're kept, switched off, and come back if you take the bond apart.")
		}
		if mode == "802.3ad" {
			pl.Notes = append(pl.Notes, "LACP (802.3ad) needs the switch ports set up as a LACP group (link aggregation). Without that, use active-backup.")
		}
		if q.Mode == "static" && q.Gateway == "" {
			for _, p := range ports {
				if p.Default {
					pl.Warnings = append(pl.Warnings, p.Name+" carries the default route now. Without a gateway on "+q.Name+" the NAS can't reach other networks (updates, cloud backups, alerts).")
				}
			}
		}
		if q.Mode == "dhcp" {
			pl.Notes = append(pl.Notes, "With DHCP the bond uses the first port's MAC address ("+ports[0].MAC+"), so a DHCP reservation for "+ports[0].Name+" still applies.")
		}
		flag := mode
		if mode == "802.3ad" {
			flag = "lacp"
		}
		pl.Pkr = "pkr net bond " + q.Name + " --ports " + strings.Join(names, ",") + " --mode " + flag + ipFlags(q)
	case "vlan":
		parent, ok := find(q.Interface)
		switch {
		case !ok:
			return nil, inputErr("there is no network port %q", q.Interface)
		case parent.Kind != "ethernet" && parent.Kind != "bond":
			return nil, inputErr("a VLAN rides on an Ethernet port or a bond, not on %s", parent.Name)
		case parent.MemberOf != "":
			return nil, inputErr("%s is a port of %s: put the VLAN on the bond", parent.Name, parent.MemberOf)
		case q.VLANID < 1 || q.VLANID > 4094:
			return nil, inputErr("a VLAN ID is from 1 to 4094, as set on your switch")
		}
		name := parent.Name + "." + strconv.Itoa(q.VLANID)
		if _, taken := find(name); taken {
			return nil, inputErr("there is already a %s", name)
		}
		if !sys.VLANName(name) {
			return nil, inputErr("%s is too long for an interface name (15 characters at most)", name)
		}
		props, _, err := ipv4(q, profile{})
		if err != nil {
			return nil, err
		}
		mp, _, err := mtuProps(q, profile{})
		if err != nil {
			return nil, err
		}
		add := append([]string{"nmcli", "connection", "add", "type", "vlan", "con-name", name, "ifname", name, "dev", parent.Name, "id", strconv.Itoa(q.VLANID)}, props...)
		pl.ops = [][]string{append(add, mp...), {"nmcli", "connection", "up", "id", name}}
		pl.Interface = name
		after := "DHCP"
		if q.Mode == "static" {
			after = q.Address
		}
		pl.Changes = append(pl.Changes, Change{"VLAN", "—", name + " · VLAN " + strconv.Itoa(q.VLANID) + " on " + parent.Name}, Change{"Address", "—", after})
		pl.Notes = append(pl.Notes, "Your switch (or router) must send VLAN "+strconv.Itoa(q.VLANID)+" to this port tagged. "+parent.Name+" keeps its own settings.")
		if q.Mode == "static" && q.Gateway != "" && parent.Default {
			pl.Warnings = append(pl.Warnings, "A gateway on "+name+" can take the default route from "+parent.Name+": leave it empty unless this VLAN is how the NAS reaches the internet.")
		}
		pl.Pkr = "pkr net vlan " + parent.Name + " --id " + strconv.Itoa(q.VLANID) + ipFlags(q)
	case "unvlan":
		it, ok := find(q.Interface)
		if !ok || it.Kind != "vlan" || it.UUID == "" {
			return nil, inputErr("%q isn't a VLAN", q.Interface)
		}
		pl.ops = [][]string{{"nmcli", "connection", "delete", "uuid", it.UUID}}
		pl.Changes = append(pl.Changes, Change{"VLAN", it.Name, "—"})
		for _, a := range it.Addresses {
			if ipOf(a) == hostOf(q.Via) {
				pl.Moves = true
			}
		}
		pl.Pkr = "pkr net unvlan " + it.Name
	case "unbond":
		it, ok := find(q.Interface)
		if !ok || it.Kind != "bond" || it.Bond == nil {
			return nil, inputErr("%q isn't a bond", q.Interface)
		}
		for _, p := range st.ov.Interfaces {
			if p.MemberOf != it.Name && p.MemberOf != it.UUID {
				continue
			}
			pl.ops = append(pl.ops, []string{"nmcli", "connection", "delete", "uuid", p.UUID})
		}
		pl.ops = append(pl.ops, []string{"nmcli", "connection", "delete", "uuid", it.UUID})
		var back, bare []string
		for _, n := range it.Bond.Members {
			port, _ := find(n)
			i := slices.IndexFunc(st.ethernet, func(p profile) bool {
				return p.Controller == "" && (p.Iface == n || (p.Iface == "" && p.MAC != "" && p.MAC == port.MAC))
			})
			if i < 0 {
				bare = append(bare, n)
				continue
			}
			old := st.ethernet[i]
			pl.ops = append(pl.ops, []string{"nmcli", "connection", "modify", "uuid", old.UUID, "connection.autoconnect", "yes"},
				[]string{"nmcli", "connection", "up", "uuid", old.UUID})
			how := "DHCP"
			if old.Method == "manual" {
				how = old.Address
			}
			back = append(back, n+": "+old.ID+" ("+how+")")
		}
		pl.Changes = append(pl.Changes, Change{"Bond", it.Name + " · " + strings.Join(it.Bond.Members, " + "), "—"})
		if len(back) > 0 {
			pl.Notes = append(pl.Notes, "The ports go back to their own settings: "+strings.Join(back, "; ")+".")
		}
		if len(bare) > 0 {
			pl.Warnings = append(pl.Warnings, strings.Join(bare, ", ")+" had no settings of its own before the bond: NetworkManager gives it its default (DHCP) settings, if it's set up to.")
		}
		for _, a := range it.Addresses {
			if ipOf(a) == hostOf(q.Via) {
				pl.Moves = true
			}
		}
		pl.Pkr = "pkr net unbond " + it.Name
	default:
		return nil, inputErr("unknown action %q (set, bond, unbond, vlan, unvlan)", q.Action)
	}
	if pl.Moves {
		if pl.NewAddress != "" {
			pl.Warnings = append(pl.Warnings, "You reach the NAS at an address this change takes away. Open https://"+pl.NewAddress+portOf(q.Via)+" right after applying and confirm there, or the old settings come back after "+strconv.Itoa(int(m.rollback()/time.Second))+" seconds.")
		} else {
			pl.Warnings = append(pl.Warnings, "You reach the NAS at an address that may change (DHCP decides). If you can't reach it at the old one, look up the new one in your router; the old settings come back by themselves after "+strconv.Itoa(int(m.rollback()/time.Second))+" seconds unless you confirm.")
		}
	}
	pl.Notes = append(pl.Notes, fmt.Sprintf("Applied with a %d-second rollback: if the change isn't confirmed in time, NetworkManager puts the old settings back by itself.", int(m.rollback()/time.Second)))
	joinOps(pl)
	h := sha256.New()
	b, _ := json.Marshal([]any{pl.Action, pl.Interface, pl.Commands, pl.Changes})
	h.Write(b)
	pl.Revision = hex.EncodeToString(h.Sum(nil))[:16]
	return pl, nil
}

func hostOf(via string) string {
	if h, _, err := net.SplitHostPort(via); err == nil {
		return h
	}
	return via
}

func portOf(via string) string {
	if _, p, err := net.SplitHostPort(via); err == nil && p != "" && p != "443" {
		return ":" + p
	}
	return ""
}

// ---- Apply, confirm, undo ---------------------------------------------------

// Pending is a change that was applied and waits for its confirmation.
type Pending struct {
	// State: applying, waiting (for the confirmation), kept, rolled-back,
	// failed (including a rollback that could not be confirmed).
	State    string    `json:"state"`
	Summary  string    `json:"summary"`
	Deadline time.Time `json:"deadline,omitempty"`
	Left     int       `json:"seconds_left"`
	Log      []string  `json:"log"`
	Error    string    `json:"error,omitempty"`
	// NewAddress: where the NAS is reached now, when it moved.
	NewAddress string `json:"new_address,omitempty"`
	// Token confirms the change. Only Apply's answer carries it.
	Token string `json:"token,omitempty"`
}

type pending struct {
	Pending
	token      string
	checkpoint string
	ended      time.Time
	// before: the settings the change started from. expired: not confirmed
	// in time, and not seen to be put back yet (settle).
	before  *settings
	expired bool
	// move: the restore timer stands in for the checkpoint; moveFrom is
	// the old setup (ifupdown, netplan).
	move     bool
	moveFrom string
}

// Result is what Apply answers: the change goes on in the background.
type Result struct {
	OK      bool     `json:"ok"`
	Plan    Plan     `json:"plan"`
	Pending *Pending `json:"pending,omitempty"`
	Error   string   `json:"error,omitempty"`
}

func (m *Manager) view(p *pending) *Pending {
	v := p.Pending
	v.Log = slices.Clone(p.Log)
	if v.State == "applying" || v.State == "waiting" {
		v.Left = max(0, int(p.Deadline.Sub(m.now()).Round(time.Second)/time.Second))
	}
	return &v
}

// status is the change waiting or the last one, for a while after it ended.
func (m *Manager) status() *Pending {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.pending
	if p == nil {
		return nil
	}
	if p.State == "waiting" && !m.now().Before(p.Deadline) {
		// Expiry alone cannot verify the resulting NetworkManager state.
		p.State, p.ended = "rolled-back", m.now()
		if p.move {
			p.Log = append(p.Log, "Not kept in time: the restore timer put the old network setup back.")
		} else {
			p.State, p.expired = "failed", true
			p.Error = "The confirmation expired. NetworkManager should roll back automatically. Check connectivity and the current settings."
			p.Log = append(p.Log, p.Error)
		}
	}
	if !p.ended.IsZero() && m.now().Sub(p.ended) > 10*time.Minute {
		m.pending = nil
		return nil
	}
	return m.view(p)
}

// Apply makes the reviewed change inside a checkpoint, in the background.
func (m *Manager) Apply(ctx context.Context, q Request) (*Result, error) {
	m.status() // expire any previous confirmation
	tok := make([]byte, 24)
	if _, err := rand.Read(tok); err != nil {
		return nil, err
	}
	// The place is taken in the same breath as the check, so two applies
	// at once can't both pass it (#75); it's given back if this one
	// doesn't start.
	p := &pending{Pending: Pending{State: "applying", Deadline: m.now().Add(m.rollback()), Log: []string{}}, token: base64.RawURLEncoding.EncodeToString(tok)}
	m.mu.Lock()
	if m.pending != nil && (m.pending.State == "applying" || m.pending.State == "waiting") {
		m.mu.Unlock()
		return nil, inputErr("a network change is waiting for its confirmation: keep it or undo it first")
	}
	prev := m.pending
	m.pending = p
	m.mu.Unlock()
	started := false
	defer func() {
		if !started {
			m.mu.Lock()
			if m.pending == p {
				m.pending = prev
			}
			m.mu.Unlock()
		}
	}()
	// A checkpoint Packrat doesn't know (its own from before a restart,
	// or another tool's, such as Cockpit's) is a change still waiting for
	// its answer: a new one must not take its rollback away.
	if n := m.checkpoints(ctx); n > 0 {
		return nil, inputErr("%s", otherChange)
	}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" {
		return nil, inputErr("apply needs the revision of the plan you reviewed")
	}
	if q.Revision != pl.Revision {
		return nil, ErrStale
	}
	// what to compare with if it isn't confirmed; without it, Packrat just
	// can't say the old settings are back
	var before *settings
	if pl.Action != "move" {
		if st, err := m.read(ctx); err == nil && st.ov.Handled {
			before = st.settings()
		}
	}
	summary := pl.Interface
	for _, c := range pl.Changes {
		summary += " · " + c.Label + " " + c.After
	}
	m.mu.Lock()
	p.before = before
	p.Summary, p.NewAddress, p.Deadline = summary, pl.NewAddress, m.now().Add(m.rollback())
	if pl.Action == "move" {
		p.Summary = "Move to NetworkManager · " + pl.Interface
		p.move, p.moveFrom, p.Deadline = true, pl.moveFrom, m.now().Add(m.moveRestore()+5*time.Minute) // until the timer is set
	}
	m.mu.Unlock()
	started = true
	run := func() { m.run(context.WithoutCancel(ctx), pl, p) }
	if pl.Action == "move" {
		run = func() { m.runMove(context.WithoutCancel(ctx), pl, p) }
	}
	if m.Start != nil {
		m.Start(run)
	} else {
		go func() { time.Sleep(time.Second); run() }()
	}
	v := m.view(p)
	v.Token = p.token
	return &Result{OK: true, Plan: *pl, Pending: v}, nil
}

func (m *Manager) logf(p *pending, s string) {
	m.mu.Lock()
	p.Log = append(p.Log, s)
	m.mu.Unlock()
}

const nm, nmPath = "org.freedesktop.NetworkManager", "/org/freedesktop/NetworkManager"

const otherChange = "another network change is waiting for its confirmation in NetworkManager (one Packrat made before it restarted, or another tool's, such as Cockpit's): it is kept or put back within a few minutes; try again then"

// checkpoints counts NetworkManager's open checkpoints: each is a change
// that still rolls back unless it's confirmed. 0 when it can't be read.
func (m *Manager) checkpoints(ctx context.Context) int {
	out, err := m.Host.Run(ctx, "busctl", "get-property", nm, nmPath, nm, "Checkpoints")
	f := strings.Fields(string(out)) // ao 1 "/org/freedesktop/NetworkManager/Checkpoint/3"
	if err != nil || len(f) < 2 || f[0] != "ao" {
		return 0
	}
	n, _ := strconv.Atoi(f[1])
	return n
}

func (m *Manager) run(ctx context.Context, pl *Plan, p *pending) {
	// Include the checkpoint request in the budget, leaving time to
	// cancel an in-flight command and explicitly request rollback.
	budget := m.rollback().Truncate(time.Second)
	deadline := m.now().Add(budget)
	stop := deadline.Add(-min(5*time.Second, budget/5))
	applyCtx, cancel := context.WithTimeout(ctx, stop.Sub(m.now()))
	defer cancel()
	secs := strconv.Itoa(int(budget / time.Second))
	cmd := []string{"call", nm, nmPath, nm, "CheckpointCreate", "aouu", "0", secs, "6"}
	m.logf(p, "$ busctl "+strings.Join(cmd, " "))
	out, err := m.Host.Run(applyCtx, "busctl", cmd...)
	ck := ""
	if f := strings.Fields(string(out)); err == nil && len(f) == 2 && f[0] == "o" {
		ck = strings.Trim(f[1], `"`)
	}
	if !sys.NMCheckpoint(ck) {
		m.fail(p, fmt.Sprintf("couldn't make a NetworkManager checkpoint (%v %s): nothing was changed. If another network change is waiting for its confirmation, try again when it's done", err, strings.TrimSpace(string(out))))
		return
	}
	m.mu.Lock()
	p.checkpoint, p.Deadline = ck, deadline
	m.mu.Unlock()
	expired := func() bool {
		if applyCtx.Err() == nil && m.now().Before(stop) {
			return false
		}
		m.undo(ctx, p, "failed", "The network change ran out of time. Remaining commands were stopped")
		return true
	}
	for i, o := range pl.ops {
		if expired() {
			return
		}
		m.logf(p, "$ "+pl.Commands[i])
		if out, err := m.Host.Run(applyCtx, o[0], o[1:]...); err != nil {
			m.logf(p, strings.TrimSpace(string(out)))
			m.undo(ctx, p, "failed", fmt.Sprintf("%s failed (%v)", pl.Commands[i], err))
			return
		}
	}
	if expired() {
		return
	}
	m.mu.Lock()
	if p.State == "applying" {
		p.State = "waiting"
		p.Log = append(p.Log, fmt.Sprintf("Applied. Waiting for the confirmation (until %s).", p.Deadline.Format("15:04:05")))
	}
	m.mu.Unlock()
}

func (m *Manager) fail(p *pending, msg string) {
	m.mu.Lock()
	p.State, p.Error, p.ended = "failed", msg, m.now()
	p.Log = append(p.Log, msg)
	m.mu.Unlock()
}

// CheckpointRollback returns a dictionary of device paths and result
// codes. A successful D-Bus call can still report a failed device.
func rollbackOK(out []byte) bool {
	fields := strings.Fields(string(out))
	if len(fields) < 4 || (fields[0] != "a{su}" && fields[0] != "a{ou}") {
		return false
	}
	n, err := strconv.Atoi(fields[1])
	if err != nil || n != (len(fields)-2)/2 || len(fields)%2 != 0 {
		return false
	}
	for i := 3; i < len(fields); i += 2 {
		if fields[i] != "0" {
			return false
		}
	}
	return true
}

func (m *Manager) undo(ctx context.Context, p *pending, state, msg string) {
	m.mu.Lock()
	ck := p.checkpoint
	m.mu.Unlock()
	cmd := []string{"call", nm, nmPath, nm, "CheckpointRollback", "o", ck}
	m.logf(p, "$ busctl "+strings.Join(cmd, " "))
	out, err := m.Host.Run(ctx, "busctl", cmd...)
	if err == nil && !rollbackOK(out) {
		err = errors.New("could not confirm restoration of every device")
	}
	if err != nil {
		// the rollback didn't happen: say so, never "the old settings are
		// back" (#264)
		said := strings.TrimSpace(fmt.Sprintf("%v %s", err, strings.TrimSpace(string(out))))
		why := "Rolling back failed: " + said + ". Check the current settings. Automatic rollback could not be verified."
		if state == "failed" {
			msg += ". " + why // after a failed step: both, and no claim the old settings are back (#307)
		} else {
			msg, state = why, "failed"
		}
	} else if state == "failed" {
		msg += ": the old settings were put back" // said only once the rollback worked
	}
	m.mu.Lock()
	p.State, p.ended = state, m.now()
	if state == "failed" {
		p.Error = msg
	}
	p.Log = append(p.Log, msg)
	m.mu.Unlock()
}

// ErrToken: the confirmation doesn't match the change waiting.
var ErrToken = errors.New("this confirmation link doesn't match a network change that is waiting")

// Confirm keeps a waiting change. It's proof the NAS can be reached as it
// is now, so it needs the token Apply handed out, not a session.
func (m *Manager) Confirm(ctx context.Context, token string) (*Pending, error) {
	return m.keep(ctx, func(p *pending) error {
		if p == nil || token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(p.token)) != 1 {
			return ErrToken
		}
		return nil
	})
}

// Keep keeps a waiting change for a caller with a session: logging in
// where the NAS answers now is the same proof as the token, and the only
// one a browser has at an address it didn't apply the change from (a
// move from ifupdown whose DHCP port got a new address).
func (m *Manager) Keep(ctx context.Context) (*Pending, error) {
	return m.keep(ctx, func(p *pending) error {
		if p == nil {
			return inputErr("no network change is waiting")
		}
		return nil
	})
}

func (m *Manager) keep(ctx context.Context, allowed func(*pending) error) (*Pending, error) {
	m.op.Lock()
	defer m.op.Unlock()
	m.status()
	m.mu.Lock()
	p := m.pending
	if err := allowed(p); err != nil { // the public confirm says no more than ErrToken
		m.mu.Unlock()
		return nil, err
	}
	switch p.State {
	case "kept":
		v := m.view(p)
		m.mu.Unlock()
		return v, nil
	case "applying":
		m.mu.Unlock()
		return nil, inputErr("the change is still being applied: try again in a moment")
	case "waiting":
	default:
		v, expired := m.view(p), p.expired
		m.mu.Unlock()
		if expired {
			return v, inputErr("too late: the change wasn't confirmed in time")
		}
		return v, inputErr("too late: the old settings are back (%s)", p.State)
	}
	ck := p.checkpoint
	move := p.move
	m.mu.Unlock()
	if move {
		if err := m.keepMove(ctx, p); err != nil {
			m.mu.Lock()
			p.Log = append(p.Log, "Couldn't stop the restore timer ("+err.Error()+"): the old setup may come back. Try Keep again.")
			v := m.view(p)
			m.mu.Unlock()
			return v, inputErr("couldn't stop the restore timer: %s", err.Error())
		}
		m.mu.Lock()
		p.State, p.ended = "kept", m.now()
		p.Log = append(p.Log, "Kept: NetworkManager runs the network from now on.")
		v := m.view(p)
		m.mu.Unlock()
		return v, nil
	}
	cmd := []string{"call", nm, nmPath, nm, "CheckpointDestroy", "o", ck}
	m.logf(p, "$ busctl "+strings.Join(cmd, " "))
	if out, err := m.Host.Run(ctx, "busctl", cmd...); err != nil {
		// gone already: NetworkManager rolled it back a moment ago. (Only
		// one confirm or undo runs at a time, so nothing else kept it.)
		m.mu.Lock()
		if p.State == "kept" {
			v := m.view(p)
			m.mu.Unlock()
			return v, nil
		}
		p.State, p.ended = "rolled-back", m.now()
		p.Log = append(p.Log, fmt.Sprintf("Couldn't keep it (%v %s): the old settings are back.", err, strings.TrimSpace(string(out))))
		v := m.view(p)
		m.mu.Unlock()
		return v, inputErr("too late: the old settings are back")
	}
	m.mu.Lock()
	p.State, p.ended = "kept", m.now()
	p.Log = append(p.Log, "Confirmed: the new settings stay.")
	v := m.view(p)
	m.mu.Unlock()
	return v, nil
}

// Undo puts the old settings back now.
func (m *Manager) Undo(ctx context.Context) (*Pending, error) {
	m.op.Lock()
	defer m.op.Unlock()
	m.status()
	m.mu.Lock()
	p := m.pending
	if p == nil || p.State != "waiting" {
		m.mu.Unlock()
		return nil, inputErr("no network change is waiting")
	}
	move := p.move
	m.mu.Unlock()
	if move {
		m.restoreNow(ctx, p, "rolled-back", "Undone: the old network setup is being put back.")
	} else {
		m.undo(ctx, p, "rolled-back", "Undone: the old settings are back.")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.State == "failed" {
		return m.view(p), fmt.Errorf("%w: %s", ErrUndo, p.Error)
	}
	return m.view(p), nil
}

// ErrUndo: undoing a change failed; the message says what happens next.
var ErrUndo = errors.New("undoing the change failed")
