package firewall

// Turning the firewall on and off, and LAN only (owner, 2026-12-11;
// design NetworkFirewall.dc.html). Turning on is an opt-in: a reviewed
// plan that installs firewalld if it's missing (Debian too), arms a
// rollback timer that turns it off again unless the change is kept,
// starts it, and allows SSH, the web UI's port and what the shares and
// users need. Changing LAN only goes through the same plan as a share
// change; it leaves SSH and the web UI as they are, so it can't lock
// anyone out and needs no rollback.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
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

// Tailscale's address ranges: its devices reach the NAS from these.
const (
	TailscaleNet4 = "100.64.0.0/10"
	TailscaleNet6 = "fd7a:115c:a1e0::/48"
)

// RollbackSeconds is how long a turned-on firewall waits to be kept.
const RollbackSeconds = 60

// LocalNets lists the NAS's own networks (IPv4, and IPv6 other than
// link-local), not the container and VPN bridges.
func LocalNets(ctx context.Context, h sys.Runner) []LocalNet {
	out, err := h.Run(ctx, "ip", "-j", "addr", "show")
	if err != nil {
		return []LocalNet{}
	}
	var ifs []struct {
		Name  string `json:"ifname"`
		Addrs []struct {
			Family string `json:"family"`
			Local  string `json:"local"`
			Prefix int    `json:"prefixlen"`
			Scope  string `json:"scope"`
		} `json:"addr_info"`
	}
	if json.Unmarshal(out, &ifs) != nil {
		return []LocalNet{}
	}
	nets := []LocalNet{}
	for _, i := range ifs {
		// Tailscale (Network › Remote access): its address is a /32 of its
		// own; the network its devices come from is Tailscale's range
		if strings.HasPrefix(i.Name, "tailscale") {
			nets = append(nets, LocalNet{Network: TailscaleNet4, Interface: "Tailscale"}, LocalNet{Network: TailscaleNet6, Interface: "Tailscale"})
			continue
		}
		if i.Name == "lo" || slices.ContainsFunc([]string{"docker", "br-", "veth", "virbr", "tailscale", "wg", "cni", "podman", "lxc"}, func(p string) bool { return strings.HasPrefix(i.Name, p) }) {
			continue
		}
		for _, a := range i.Addrs {
			if a.Scope != "global" {
				continue
			}
			ip, err := netip.ParseAddr(a.Local)
			if err != nil {
				continue
			}
			p, err := ip.Prefix(a.Prefix)
			if err != nil || p.Bits() == 0 {
				continue
			}
			if !slices.ContainsFunc(nets, func(n LocalNet) bool { return n.Network == p.String() }) {
				name := i.Name
				if sys.ZeroTierIface(name) {
					name = "ZeroTier (" + name + ")" // Network › Remote access
				}
				if name == sys.NetBirdIface {
					name = "NetBird (" + name + ")" // Network › Remote access
				}
				nets = append(nets, LocalNet{Network: p.String(), Interface: name})
			}
		}
	}
	return nets
}

// Request is a firewall change: on, off, keep (the turned-on firewall),
// or set (LAN only: on with its networks, or off).
type Request struct {
	Action   string   `json:"action"`
	LANOnly  *bool    `json:"lan_only,omitempty"`
	Networks []string `json:"networks,omitempty"`
	Revision string   `json:"revision,omitempty"`
}

// Change is a planned firewall change.
type Change struct {
	Action   string   `json:"action"`
	Commands []string `json:"commands"`
	Notes    []string `json:"notes"`
	Warnings []string `json:"warnings"`
	Revision string   `json:"revision"`
	Pkr      string   `json:"pkr"`
	steps    []steps.Step
	fw       *Plan
	start    int // first step after the rollback timer
	masked   bool
	arms     bool // turning on: record the rollback's deadline
}

// Env is what a change needs to know about the NAS: the web UI's port.
type Env struct {
	WebPort int
}

// lanOf checks a LAN-only request.
func lanOf(q Request, st *Status) (*LAN, error) {
	if q.LANOnly == nil {
		return nil, nil
	}
	l := &LAN{On: *q.LANOnly}
	if !l.On {
		return l, nil
	}
	for _, n := range q.Networks {
		n = strings.TrimSpace(n)
		if p, err := netip.ParsePrefix(n); err == nil && p.Masked().String() != n {
			return nil, inputErr("%s is an address inside a network: write the network, %s", n, p.Masked())
		}
		if !sys.FirewallNetwork(n) {
			return nil, inputErr("%q isn't a network (like 192.168.1.0/24)", n)
		}
		if !slices.Contains(l.Networks, n) {
			l.Networks = append(l.Networks, n)
		}
	}
	if len(l.Networks) == 0 {
		return nil, inputErr("pick at least one network that may reach SMB and NFS")
	}
	return l, nil
}

// Plan plans a firewall change.
func PlanChange(ctx context.Context, h sys.Runner, p platform.Info, store *config.Store, want map[string]string, env Env, q Request) (*Change, error) {
	st, _, err := read(ctx, h, p, store, want)
	if err != nil {
		return nil, err
	}
	lan, err := lanOf(q, st)
	if err != nil {
		return nil, err
	}
	c := &Change{Action: q.Action, Commands: []string{}, Notes: []string{}, Warnings: []string{}}
	switch q.Action {
	case "on":
		if !st.CanTurnOn {
			if st.Running {
				return nil, inputErr("the firewall (%s) is on already", st.Backend)
			}
			return nil, inputErr("ufw is the firewall here: Packrat works with it as it is")
		}
		if lan == nil {
			lan = &LAN{On: st.LANOnly, Networks: st.Networks}
		}
		if err := turnOn(ctx, h, p, store, want, env, st, lan, c); err != nil {
			return nil, err
		}
		c.Pkr = "pkr firewall on"
		if lan.On {
			c.Pkr += " --lan-only " + strings.Join(lan.Networks, ",")
		}
	case "off":
		if !st.Running || st.Backend != "firewalld" {
			return nil, inputErr("firewalld isn't running")
		}
		if st.Rollback != nil {
			c.steps = append(c.steps, steps.Step{Cmd: []string{"systemctl", "stop", sys.FirewallRollbackUnit + ".timer"}})
		}
		c.steps = append(c.steps, steps.Step{Cmd: []string{"systemctl", "disable", "--now", "firewalld"}})
		c.Notes = append(c.Notes, "Turns firewalld off, now and at boot: nothing filters what reaches the NAS. Its rules stay, for when it's turned on again.")
		c.Pkr = "pkr firewall off"
	case "keep":
		if st.Rollback == nil {
			return nil, inputErr("nothing waits to be kept")
		}
		c.steps = append(c.steps, steps.Step{Cmd: []string{"systemctl", "stop", sys.FirewallRollbackUnit + ".timer"}})
		c.Notes = append(c.Notes, "Keeps the firewall on.")
		c.Pkr = "pkr firewall keep"
	case "set":
		if lan == nil {
			return nil, inputErr("say who may reach SMB and NFS: lan_only, and its networks")
		}
		if st.Backend == "ufw" {
			return nil, inputErr("limiting SMB and NFS to local networks needs firewalld; with ufw, add rules like ufw allow from 192.168.1.0/24 to any app Samba yourself")
		}
		pl, err := makePlan(ctx, h, p, store, want, lan)
		if err != nil {
			return nil, err
		}
		c.fw, c.steps = pl, pl.Steps
		c.Notes, c.Warnings = append(c.Notes, pl.Notes...), append(c.Warnings, pl.Warnings...)
		if !st.Running {
			c.Notes = append(c.Notes, "The firewall is off: the setting is kept for when it's turned on.")
		}
		if lan.On {
			c.Notes = append(c.Notes, "SSH and the web UI stay reachable as they are: this can't lock you out. Machines on other networks lose SMB and NFS.")
			c.Pkr = "pkr firewall set --lan-only " + strings.Join(lan.Networks, ",")
		} else {
			c.Pkr = "pkr firewall set --anyone"
		}
	default:
		return nil, inputErr("action: on, off, keep or set")
	}
	for _, s := range c.steps {
		c.Commands = append(c.Commands, s.Show())
	}
	sum := sha256.Sum256([]byte(q.Action + "\n" + strings.Join(c.Commands, "\n") + fmt.Sprint(lan)))
	c.Revision = hex.EncodeToString(sum[:8])
	return c, nil
}

// defaultZone is firewalld's configured default zone (firewalld.conf),
// read while it's off; public when there's none.
func defaultZone(h sys.Runner) string {
	if b, err := h.ReadFile("/etc/firewalld/firewalld.conf"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), "DefaultZone="); ok && sys.FirewallZoneArg("--zone="+strings.TrimSpace(v)) {
				return strings.TrimSpace(v)
			}
		}
	}
	return "public"
}

func turnOn(ctx context.Context, h sys.Runner, p platform.Info, store *config.Store, want map[string]string, env Env, st *Status, lan *LAN, c *Change) error {
	zone := defaultZone(h)
	if !st.Installed {
		if p.Family == platform.FamilyDebian {
			if _, err := h.ModTime("/run/systemd/system/firewalld.service"); !sys.IsNotExist(err) {
				return inputErr("a runtime firewalld unit already exists. Check its mask before installing")
			}
			c.masked = true
			c.steps = append(c.steps, steps.Step{Cmd: []string{"systemctl", "mask", "--runtime", "firewalld.service"}})
			c.Notes = append(c.Notes, "Packrat temporarily masks firewalld during installation so Debian cannot start it before the rollback timer is ready.")
		}
		c.steps = append(c.steps, steps.Step{Cmd: sys.FirewalldInstallCmd(p.Family == platform.FamilyDebian)})
	}
	c.steps = append(c.steps, steps.Step{Cmd: append([]string{"systemd-run"}, sys.FirewallRollbackArgs(RollbackSeconds)...)})
	c.start = len(c.steps)
	if c.masked {
		c.steps = append(c.steps, steps.Step{Cmd: []string{"systemctl", "unmask", "--runtime", "firewalld.service"}})
	}
	c.steps = append(c.steps, steps.Step{Cmd: []string{"systemctl", "enable", "--now", "firewalld"}})
	c.arms = true
	conns, err := store.WGConnections()
	if err != nil {
		return err
	}
	for _, conn := range conns {
		if !sys.WGClientIface(conn.Interface) {
			return inputErr("invalid WireGuard client interface %q", conn.Interface)
		}
		arg := "--add-interface=" + conn.Interface
		c.steps = append(c.steps,
			steps.Step{Cmd: []string{"firewall-cmd", "--zone=drop", arg}},
			steps.Step{Cmd: []string{"firewall-cmd", "--permanent", "--zone=drop", arg}})
	}
	both := func(arg string) {
		c.steps = append(c.steps,
			steps.Step{Cmd: []string{"firewall-cmd", "--zone=" + zone, arg}},
			steps.Step{Cmd: []string{"firewall-cmd", "--permanent", "--zone=" + zone, arg}})
	}
	both("--add-service=ssh")
	port := env.WebPort
	if port <= 0 {
		port = 8484
	}
	if port < 1024 {
		return inputErr("the web UI listens on port %d: Packrat opens ports from 1024 up; allow it yourself (firewall-cmd --permanent --add-port=%d/tcp) before turning the firewall on", port, port)
	}
	both("--add-port=" + strconv.Itoa(port) + "/tcp")
	// what shares and users need: Packrat's own rules, recorded
	rec, err := store.Firewall()
	if err != nil {
		return err
	}
	previous := slices.Clone(rec.Rules)
	for _, svc := range rec.Opened {
		previous = upsert(previous, config.FirewallRule{Service: svc, Zone: zone, Runtime: true, Permanent: true})
	}
	var rules []config.FirewallRule
	// Starting firewalld recreates runtime rules from the permanent set.
	// Retire only the file rules we own, including those in an old zone.
	for _, r := range previous {
		if r.Zone == ufwZone || !fileService(r.Service) {
			rules = append(rules, r)
			continue
		}
		_, wanted := want[r.Service]
		fits := (!lan.On && r.Source == "") || (lan.On && slices.Contains(lan.Networks, r.Source))
		if wanted && fits && r.Zone == zone {
			continue
		}
		if !r.Permanent {
			continue
		}
		arg := "--remove-service=" + r.Service
		if r.Source != "" {
			arg = "--remove-rich-rule=" + sys.RichRule(r.Source, r.Service)
		}
		c.steps = append(c.steps, steps.Step{Cmd: []string{"firewall-cmd", "--zone=" + r.Zone, arg}}, steps.Step{Cmd: []string{"firewall-cmd", "--permanent", "--zone=" + r.Zone, arg}})
	}
	if lan.On && st.Installed {
		c.Warnings = append(c.Warnings, "Other permanent rules can allow wider access. Packrat leaves those in place. Check the active zone before keeping LAN only.")
	}
	var files []string
	for svc := range want {
		if svc == "ssh" {
			continue
		}
		files = append(files, svc)
	}
	slices.Sort(files)
	own := LocalNets(ctx, h)
	for _, svc := range files {
		if _, port := sys.FirewallPort(svc); port {
			nets := lan.Networks
			if !lan.On {
				nets = nil
				for _, n := range own {
					nets = append(nets, n.Network)
				}
			}
			if len(nets) == 0 {
				c.Warnings = append(c.Warnings, "The firewall will be closed for "+show(svc)+" ("+want[svc]+"): this NAS's own networks couldn't be read.")
				continue
			}
			for _, nw := range nets {
				both("--add-rich-rule=" + sys.RichRule(nw, svc))
				rules = upsert(rules, config.FirewallRule{Service: svc, Zone: zone, Source: nw, Runtime: true, Permanent: true})
			}
			c.Notes = append(c.Notes, "Allows "+show(svc)+" from "+list(nets)+" only, for "+want[svc]+".")
			continue
		}
		if lan.On && fileService(svc) {
			for _, nw := range lan.Networks {
				both("--add-rich-rule=" + sys.RichRule(nw, svc))
				rules = upsert(rules, config.FirewallRule{Service: svc, Zone: zone, Source: nw, Runtime: true, Permanent: true})
			}
		} else {
			both("--add-service=" + svc)
			rules = upsert(rules, config.FirewallRule{Service: svc, Zone: zone, Runtime: true, Permanent: true})
		}
	}
	pl := &Plan{Rules: rules, Changed: true, LAN: lan}
	pinMountd(h, p, want, pl)
	c.steps = append(c.steps, pl.Steps...)
	c.fw = &Plan{Rules: rules, Changed: true, LAN: lan}
	allowed := "SSH and the web UI (port " + strconv.Itoa(port) + ") from anywhere"
	if len(files) > 0 {
		who := "from anywhere"
		if lan.On {
			who = "from " + list(lan.Networks) + " only"
		}
		var names []string
		for _, f := range files {
			if _, port := sys.FirewallPort(f); port {
				continue // its own note
			}
			n := map[string]string{"samba": "SMB", "nfs": "NFS", "mountd": "NFS", "rpc-bind": "NFS", "mdns": "Bonjour"}[f]
			if n == "" {
				n = f
			}
			if !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
		if len(names) > 0 {
			allowed += "; " + list(names) + " " + who
		}
	}
	c.Notes = append(c.Notes,
		"Adds rules to allow "+allowed+". Existing rules from other programs stay in effect.",
		fmt.Sprintf("Turns on with a %d-second rollback: unless you keep the change (from the web UI, or pkr firewall keep), firewalld turns off again by itself, even if Packrat stops.", RollbackSeconds))
	if _, err := h.ModTime("/usr/bin/docker"); err == nil {
		c.Warnings = append(c.Warnings, "Docker opens the ports its containers publish itself: the firewall doesn't block them. Publish only what should be reachable, or bind it to 127.0.0.1.")
	}
	return nil
}

func upsert(rules []config.FirewallRule, r config.FirewallRule) []config.FirewallRule {
	i := slices.IndexFunc(rules, func(x config.FirewallRule) bool {
		return x.Service == r.Service && x.Zone == r.Zone && x.Source == r.Source
	})
	if i < 0 {
		return append(rules, r)
	}
	rules[i] = r
	return rules
}

// Applied is a change made.
type Applied struct {
	Change
	OK    bool     `json:"ok"`
	Error string   `json:"error,omitempty"`
	Log   []string `json:"log"`
}

var applyMu sync.Mutex

// Apply makes a planned change after checking it is still the one
// reviewed (revision).
func Apply(ctx context.Context, h steps.Host, r sys.Runner, p platform.Info, store *config.Store, want map[string]string, env Env, q Request, now time.Time) (*Applied, error) {
	applyMu.Lock()
	defer applyMu.Unlock()
	c, err := PlanChange(ctx, r, p, store, want, env, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" || q.Revision != c.Revision {
		return nil, fmt.Errorf("the firewall changed since you reviewed this plan: %w", ErrStale)
	}
	ctx = context.WithoutCancel(ctx)
	res := &Applied{Change: *c, OK: true}
	armed := false // the rollback timer runs and its deadline is recorded
	run := func(list []steps.Step) bool {
		log, err := steps.Run(ctx, h, list)
		res.Log = append(res.Log, log...)
		if err != nil {
			res.OK, res.Error = false, err.Error()
		}
		return err == nil
	}
	if c.arms {
		started := tz.Now()
		if !run(c.steps[:c.start]) {
			if c.masked && len(res.Log) > 1 {
				if _, cleanup := h.Run(ctx, "systemctl", "unmask", "--runtime", "firewalld.service"); cleanup != nil {
					res.Error += ". Removing the temporary mask failed: " + cleanup.Error()
				}
			}
			return res, nil
		}
		if c.start > 1 {
			now = now.Add(time.Since(started))
		}
		first := c.start
		if c.masked {
			if !run(c.steps[first : first+1]) {
				return res, nil
			}
			first++
		}
		rec, err := store.Firewall()
		if err != nil {
			return nil, err
		}
		rec.RollbackUntil = now.Add(RollbackSeconds * time.Second).UTC()
		if err := store.SaveFirewall(rec); err != nil {
			return nil, err
		}
		armed = true
		// Start, then check which permanent rules predate our additions. Never
		// claim an existing rule and later remove it as one of Packrat's.
		if run(c.steps[first : first+1]) {
			if err := excludeExisting(ctx, r, c.fw, rec); err != nil {
				res.OK, res.Error = false, err.Error()
			} else {
				run(c.steps[first+1:])
			}
		}
	} else {
		run(c.steps)
	}
	if c.fw != nil && res.OK {
		if err := c.fw.Save(store); err != nil {
			res.OK, res.Error = false, "saving firewall.toml: "+err.Error()
		}
	}
	if armed && !res.OK {
		// A failed turn-on is never offered to keep: turn it off now, as the
		// rollback would, then end the timer.
		if err := rollBackNow(ctx, h, store); err != nil {
			res.Error += ". Turning the firewall off again failed (" + err.Error() + "): the rollback timer turns it off by itself"
		} else {
			res.Error += ". The firewall was turned off again"
		}
		return res, nil
	}
	if res.OK && (c.Action == "keep" || c.Action == "off") {
		rec, err := store.Firewall()
		if err != nil {
			return nil, err
		}
		rec.RollbackUntil = time.Time{}
		if err := store.SaveFirewall(rec); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// rollBackNow does what the rollback timer would, then stops the timer and
// clears the deadline. If turning firewalld off fails, the timer stays.
func rollBackNow(ctx context.Context, h steps.Host, store *config.Store) error {
	if _, err := steps.Run(ctx, h, []steps.Step{{Cmd: []string{"systemctl", "disable", "--now", "firewalld"}}}); err != nil {
		return err
	}
	if _, err := steps.Run(ctx, h, []steps.Step{{Cmd: []string{"systemctl", "stop", sys.FirewallRollbackUnit + ".timer"}}}); err != nil {
		return err
	}
	rec, err := store.Firewall()
	if err != nil {
		return err
	}
	rec.RollbackUntil = time.Time{}
	return store.SaveFirewall(rec)
}

func excludeExisting(ctx context.Context, h sys.Runner, pl *Plan, rec config.Firewall) error {
	var owned []config.FirewallRule
	for _, rule := range pl.Rules {
		if !fileService(rule.Service) || rule.Zone == ufwZone || slices.Contains(rec.Opened, rule.Service) && rule.Source == "" ||
			slices.ContainsFunc(rec.Rules, func(r config.FirewallRule) bool {
				return r.Permanent && r.Zone == rule.Zone && r.Source == rule.Source && r.Service == rule.Service
			}) {
			owned = append(owned, rule)
			continue
		}
		arg := "--list-services"
		if rule.Source != "" {
			arg = "--list-rich-rules"
		}
		b, err := h.Run(ctx, "firewall-cmd", "--permanent", "--zone="+rule.Zone, arg)
		if err != nil {
			return fmt.Errorf("checking existing firewall rules: %w", err)
		}
		if rule.Source == "" && slices.Contains(strings.Fields(string(b)), rule.Service) {
			continue
		}
		if rule.Source != "" && slices.Contains(strings.Split(string(b), "\n"), sys.RichRule(rule.Source, rule.Service)) {
			continue
		}
		owned = append(owned, rule)
	}
	pl.Rules = owned
	return nil
}
