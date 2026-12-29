// Package firewall reads the firewall and opens the services shares and
// SSH need (owner decision 2026-12-04, "Firewall"): only when a firewall
// is already running, and Packrat closes only what it opened. firewalld:
// in its default zone, never changing it. ufw (Q18 as amended 2026-12-07,
// Debian): with its own tagged rules. Since Phase 10 (owner, 2026-12-11)
// Packrat also turns firewalld on when asked (onoff.go), with a rollback,
// and can allow the file services from local networks only: rich rules
// in the default zone, one per service and network.
package firewall

import (
	"context"
	"slices"
	"sort"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/platform"
	"packrat/internal/steps"
	"packrat/internal/sys"
)

// Status is the firewall as Packrat sees it.
type Status struct {
	// Backend: firewalld; ufw (active, and firewalld isn't running); or
	// none (Debian with neither: nothing filters, nothing to open).
	Backend   string `json:"backend"`
	Handled   bool   `json:"handled"`
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	// The default zone and what it allows (firewalld running only).
	Zone     string   `json:"zone,omitempty"`
	Services []string `json:"services"`
	Ports    []string `json:"ports"`
	// Opened: the services Packrat opened.
	Opened []string `json:"opened"`
	// Needs: what Packrat's shares and SSH sign-in need.
	Needs []Need `json:"needs"`
	// Warning: something about this firewall people should know (ufw:
	// Docker's published ports get past it).
	Warning string `json:"warning,omitempty"`
	// LANOnly: SMB and NFS are allowed from Networks only (firewalld).
	LANOnly  bool     `json:"lan_only"`
	Networks []string `json:"networks"`
	// Local: the NAS's own networks, to offer for LAN only.
	Local []LocalNet `json:"local"`
	// CanTurnOn: Packrat can turn firewalld on (it isn't running, and ufw
	// isn't the firewall). Rollback: it was turned on and turns off again
	// at this time unless the change is kept.
	CanTurnOn bool       `json:"can_turn_on"`
	Rollback  *time.Time `json:"rollback,omitempty"`
	// RolledBack: the last turn-on wasn't kept in time and was undone.
	RolledBack bool `json:"rolled_back,omitempty"`
}

// LocalNet is one of the NAS's own networks.
type LocalNet struct {
	Network   string `json:"network"`
	Interface string `json:"interface"`
}

// fileService: what LAN only limits. SSH stays for everyone: it's how
// people sign in (and SFTP and rsync run over it).
func fileService(s string) bool {
	return s == "samba" || s == "nfs" || s == "mountd" || s == "rpc-bind" || s == "mdns"
}

// Need is a service something Packrat manages needs.
type Need struct {
	Service string `json:"service"`
	For     string `json:"for"`
	// Open: allowed in the default zone (or there's no firewall running).
	Open bool `json:"open"`
	// Limited (ufw): not open to everyone, but rules allow it for some
	// sources or an interface, "only from 192.0.2.10". Packrat keeps
	// such a restriction rather than open the service to all (#154).
	Limited string `json:"limited,omitempty"`
}

// Want lists the firewalld services the shares, the accounts and the restic
// server for other computers need, and why.
func Want(sh config.Shares, accs []config.Account, pcs config.Computers) map[string]string {
	w := map[string]string{}
	if pcs.On && pcs.Port > 0 {
		w[sys.PortService(pcs.Port)] = "other computers' backups (restic server)"
	}
	smb := len(sh.KeptSMB) > 0 && sh.SMBManaged
	nfs := len(sh.KeptNFS) > 0 && sh.NFSManaged
	tm := false
	for _, s := range sh.Shares {
		smb, nfs = smb || s.SMB.On, nfs || s.NFS.On
		tm = tm || (s.SMB.On && s.SMB.TimeMachine)
	}
	if tm {
		w["mdns"] = "Time Machine (Macs find the share with Bonjour)"
	}
	if smb {
		w["samba"] = "SMB shares"
	}
	if nfs {
		w["nfs"], w["mountd"], w["rpc-bind"] = "NFS shares", "NFS shares (NFSv3 clients)", "NFS shares (NFSv3 clients)"
	}
	for _, a := range accs {
		if a.SFTP || a.Rsync {
			w["ssh"] = "SFTP and rsync over SSH"
		}
	}
	return w
}

// Read reads the firewall's state. Allowed in read-only mode.
func Read(ctx context.Context, h sys.Runner, p platform.Info, store *config.Store, want map[string]string) (*Status, error) {
	st, _, err := read(ctx, h, p, store, want)
	if err == nil {
		st.Local = LocalNets(ctx, h) // the view only: plans don't need it
	}
	return st, err
}

// state is what planning needs beyond Status: Packrat's rules and each
// zone's services, now and permanent.
type state struct {
	h     sys.Runner
	ctx   context.Context
	rules []config.FirewallRule
	// legacy: the record still had names only
	legacy bool
	// ufw's rules, when ufw is the firewall
	ufw   *ufwState
	lists map[string][]string // "now:<zone>" or "permanent:<zone>" → services
	rich  map[string][]string // the same for rich rules
	lan   LAN
	local []string // the NAS's own networks, read when a port needs them
}

// LAN is the LAN-only setting: on, and the networks allowed.
type LAN struct {
	On       bool
	Networks []string
}

// lanRule: the services LAN only limits get rich rules, per network.
// A port (sys.PortService) gets them always.
func (s *state) lanRule(svc string) bool {
	_, port := sys.FirewallPort(svc)
	return port || s.lan.On && fileService(svc)
}

// nets are the networks a limited service is allowed from: LAN only's, or
// for a port without that setting, the NAS's own networks.
func (s *state) nets() []string {
	if s.lan.On {
		return s.lan.Networks
	}
	if s.local == nil {
		s.local = []string{}
		for _, n := range LocalNets(s.ctx, s.h) {
			s.local = append(s.local, n.Network)
		}
	}
	return s.local
}

// show is a service as notes name it.
func show(svc string) string {
	if p, ok := sys.FirewallPort(svc); ok {
		return "port " + p
	}
	return svc
}

// richRules lists a zone's rich rules, now or permanent, read once.
func (s *state) richRules(zone string, permanent bool) []string {
	key := map[bool]string{false: "now:", true: "permanent:"}[permanent] + zone
	if l, ok := s.rich[key]; ok {
		return l
	}
	args := []string{"--zone=" + zone, "--list-rich-rules"}
	if permanent {
		args = append([]string{"--permanent"}, args...)
	}
	l := []string{}
	if out, err := s.h.Run(s.ctx, "firewall-cmd", args...); err == nil {
		for _, r := range strings.Split(string(out), "\n") {
			if r = strings.TrimSpace(r); r != "" {
				l = append(l, r)
			}
		}
	}
	s.rich[key] = l
	return l
}

// hasRich: Packrat's rich rule for svc from network is there.
func (s *state) hasRich(zone string, permanent bool, network, svc string) bool {
	return slices.ContainsFunc(s.richRules(zone, permanent), func(r string) bool {
		n, v, ok := sys.ParseRichRule(r)
		return ok && n == network && v == svc
	})
}

// services lists a zone's services, now or permanent, reading each list
// once. A zone that can't be read (gone) has none.
func (s *state) services(zone string, permanent bool) []string {
	key := map[bool]string{false: "now:", true: "permanent:"}[permanent] + zone
	if l, ok := s.lists[key]; ok {
		return l
	}
	args := []string{"--zone=" + zone, "--list-services"}
	if permanent {
		args = append([]string{"--permanent"}, args...)
	}
	l := []string{}
	if out, err := s.h.Run(s.ctx, "firewall-cmd", args...); err == nil {
		l = strings.Fields(string(out))
	}
	s.lists[key] = l
	return l
}

func read(ctx context.Context, h sys.Runner, p platform.Info, store *config.Store, want map[string]string) (*Status, *state, error) {
	return readLAN(ctx, h, p, store, want, nil)
}

// readLAN reads as read does; lan (non-nil) is a LAN-only setting being
// planned, in place of the one recorded.
func readLAN(ctx context.Context, h sys.Runner, p platform.Info, store *config.Store, want map[string]string, lan *LAN) (*Status, *state, error) {
	st := &Status{Backend: "firewalld", Handled: true, Services: []string{}, Ports: []string{}, Opened: []string{}, Needs: []Need{}, Networks: []string{}, Local: []LocalNet{}}
	rec, err := store.Firewall()
	if err != nil {
		return nil, nil, err
	}
	fs := &state{h: h, ctx: ctx, rules: slices.Clone(rec.Rules), lists: map[string][]string{}, rich: map[string][]string{}, lan: LAN{On: rec.LANOnly, Networks: slices.Clone(rec.Networks)}}
	if lan != nil {
		fs.lan = *lan
	}
	st.LANOnly, st.Networks = fs.lan.On, append(st.Networks, fs.lan.Networks...)
	{
		if _, err := h.ModTime("/usr/bin/firewall-cmd"); err == nil {
			st.Installed = true
			// Ask systemd first: with firewalld stopped, firewall-cmd waits
			// about 10 s for D-Bus before it says so (every share plan did).
			if out, _ := h.Run(ctx, "systemctl", "is-active", "firewalld"); strings.TrimSpace(string(out)) == "active" {
				out, err := h.Run(ctx, "firewall-cmd", "--state")
				st.Running = err == nil && strings.TrimSpace(string(out)) == "running"
			}
		}
		if st.Running {
			out, _ := h.Run(ctx, "firewall-cmd", "--get-default-zone")
			st.Zone = strings.TrimSpace(string(out))
			out, _ = h.Run(ctx, "firewall-cmd", "--list-services")
			st.Services = append(st.Services, strings.Fields(string(out))...)
			out, _ = h.Run(ctx, "firewall-cmd", "--list-ports")
			st.Ports = append(st.Ports, strings.Fields(string(out))...)
		}
	}
	// A record from before zones were kept: those services were opened,
	// now and permanently, in the default zone of the time, taken to be
	// today's. Written as rules by the next change.
	if len(rec.Opened) > 0 && st.Zone != "" {
		fs.legacy = true
		for _, s := range rec.Opened {
			if !slices.ContainsFunc(fs.rules, func(r config.FirewallRule) bool { return r.Service == s && r.Zone == st.Zone }) {
				fs.rules = append(fs.rules, config.FirewallRule{Service: s, Zone: st.Zone, Runtime: true, Permanent: true})
			}
		}
	}
	if !st.Running {
		// firewalld isn't filtering: ufw, when it's active (Q18 amended)
		if u, ok := readUfw(ctx, h); ok {
			st.Backend, st.Installed, st.Running, st.Zone = "ufw", true, true, ""
			fs.ufw = u
			st.Ports = u.ports()
			for svc := range sys.UfwPorts {
				if u.covers(svc) {
					st.Services = append(st.Services, svc)
				}
			}
			sort.Strings(st.Services)
			if _, err := h.ModTime("/usr/bin/docker"); err == nil {
				st.Warning = "Docker publishes container ports past ufw: a port a container publishes can be reached whatever ufw's rules say. Publish only what should be reachable, or bind it to 127.0.0.1."
			}
		} else if !st.Installed && p.Family == platform.FamilyDebian {
			st.Backend = "none" // Debian's default: no firewall, nothing filters
		}
	}
	if st.Running && st.Backend == "firewalld" {
		fs.lists["now:"+st.Zone] = st.Services
	}
	for _, r := range fs.rules {
		n := show(r.Service)
		if r.Source != "" {
			n += " from " + r.Source
		}
		if r.Zone != st.Zone && !(r.Zone == ufwZone && st.Backend == "ufw") {
			n += " (" + r.Zone + ")"
		}
		st.Opened = append(st.Opened, n)
	}
	st.CanTurnOn = !st.Running && st.Backend != "ufw"
	if !rec.RollbackUntil.IsZero() {
		if out, _ := h.Run(ctx, "systemctl", "is-active", sys.FirewallRollbackUnit+".timer"); strings.TrimSpace(string(out)) == "active" {
			until := rec.RollbackUntil
			st.Rollback = &until
		} else if !st.Running {
			st.RolledBack = true
		}
	}
	if len(fs.rules) == 0 {
		st.Opened = append(st.Opened, rec.Opened...) // firewalld off: shown as recorded
	}
	names := make([]string, 0, len(want))
	for s := range want {
		names = append(names, s)
	}
	sort.Strings(names)
	for _, s := range names {
		open := !st.Running || slices.Contains(st.Services, s) && (st.Backend == "ufw" || slices.Contains(fs.services(st.Zone, true), s))
		if st.Running && st.Backend == "firewalld" && fs.lanRule(s) {
			// LAN only: open when every network has its rule, now and permanent
			open = len(fs.nets()) > 0
			for _, nw := range fs.nets() {
				open = open && fs.hasRich(st.Zone, false, nw, s) && fs.hasRich(st.Zone, true, nw, s)
			}
		}
		if p, ok := sys.FirewallPort(s); ok && fs.ufw != nil {
			open = fs.ufw.has(p + "/tcp")
			if !open && len(fs.nets()) > 0 {
				open = !slices.ContainsFunc(fs.nets(), func(nw string) bool { return !fs.ufw.from(p, nw) })
			}
		}
		n := Need{Service: s, For: want[s], Open: open}
		if _, port := sys.FirewallPort(s); !open && fs.ufw != nil && !port {
			n.Limited = fs.ufw.limits(s)
		}
		st.Needs = append(st.Needs, n)
	}
	return st, fs, nil
}

// Plan is the firewall part of a plan.
type Plan struct {
	Steps    []steps.Step
	Notes    []string
	Warnings []string
	// Rules: the record after the change; Changed: it differs. LAN: a
	// LAN-only setting to record with it (nil: the recorded one stays).
	Rules   []config.FirewallRule
	Changed bool
	LAN     *LAN
}

// MakePlan allows what want needs in the default zone and removes the
// rules Packrat added that nothing needs any more, in the zone it added
// them to, while firewalld runs. Every command names its zone. Each
// change is made both now and permanently, so no reload is needed (a
// reload would drop rules someone added for this boot only); only the
// copies that are missing are added, and only the copies Packrat added
// are removed. With LAN only, SMB and NFS get a rich rule per network
// instead of the service for everyone.
func MakePlan(ctx context.Context, h sys.Runner, p platform.Info, store *config.Store, want map[string]string) (*Plan, error) {
	return makePlan(ctx, h, p, store, want, nil)
}

func makePlan(ctx context.Context, h sys.Runner, p platform.Info, store *config.Store, want map[string]string, lan *LAN) (*Plan, error) {
	st, fs, err := readLAN(ctx, h, p, store, want, lan)
	if err != nil {
		return nil, err
	}
	pl := &Plan{Rules: slices.Clone(fs.rules), LAN: lan}
	if !st.Running {
		return pl, nil
	}
	pinMountd(h, p, want, pl)
	if st.Backend == "ufw" {
		return ufwPlan(st, fs, want, pl), nil
	}
	zone := st.Zone
	var opens, fors, closes []string
	add := func(r config.FirewallRule, now, perm bool, nowCmd, permCmd []string) {
		i := slices.IndexFunc(pl.Rules, func(x config.FirewallRule) bool {
			return x.Service == r.Service && x.Zone == r.Zone && x.Source == r.Source
		})
		if i < 0 {
			pl.Rules = append(pl.Rules, r)
			i = len(pl.Rules) - 1
		}
		if !now {
			pl.Steps = append(pl.Steps, steps.Step{Cmd: nowCmd})
			pl.Rules[i].Runtime = true
		}
		if !perm {
			pl.Steps = append(pl.Steps, steps.Step{Cmd: permCmd})
			pl.Rules[i].Permanent = true
		}
	}
	for _, n := range st.Needs {
		if n.Open {
			continue
		}
		if fs.lanRule(n.Service) {
			if len(fs.nets()) == 0 {
				pl.Warnings = append(pl.Warnings, "The firewall stays closed for "+show(n.Service)+": this NAS's own networks couldn't be read.")
				continue
			}
			for _, nw := range fs.nets() {
				rr := sys.RichRule(nw, n.Service)
				add(config.FirewallRule{Service: n.Service, Zone: zone, Source: nw},
					fs.hasRich(zone, false, nw, n.Service), fs.hasRich(zone, true, nw, n.Service),
					[]string{"firewall-cmd", "--zone=" + zone, "--add-rich-rule=" + rr},
					[]string{"firewall-cmd", "--permanent", "--zone=" + zone, "--add-rich-rule=" + rr})
			}
		} else {
			add(config.FirewallRule{Service: n.Service, Zone: zone},
				slices.Contains(fs.services(zone, false), n.Service), slices.Contains(fs.services(zone, true), n.Service),
				[]string{"firewall-cmd", "--zone=" + zone, "--add-service=" + n.Service},
				[]string{"firewall-cmd", "--permanent", "--zone=" + zone, "--add-service=" + n.Service})
		}
		if _, port := sys.FirewallPort(n.Service); port {
			pl.Notes = append(pl.Notes, "Firewall: allows "+show(n.Service)+" from "+list(fs.nets())+" only, in the "+zone+" zone, for "+n.For+".")
			continue
		}
		opens = append(opens, n.Service)
		if f, _, _ := strings.Cut(n.For, " ("); !slices.Contains(fors, f) {
			fors = append(fors, f)
		}
	}
	if len(opens) > 0 {
		where := "in the " + zone + " zone"
		if fs.lan.On && slices.ContainsFunc(opens, fileService) {
			where += " (SMB and NFS from " + list(fs.lan.Networks) + " only)"
		}
		pl.Notes = append(pl.Notes, "Firewall: allows "+list(opens)+" "+where+", for "+list(fors)+".")
	}
	var keep []config.FirewallRule
	for _, r := range pl.Rules {
		_, wanted := want[r.Service]
		fits := r.Source == "" && !fs.lanRule(r.Service) || r.Source != "" && fs.lanRule(r.Service) && slices.Contains(fs.nets(), r.Source)
		if wanted && (fits || r.Zone != zone) {
			keep = append(keep, r)
			continue
		}
		removed := false
		if r.Source == "" {
			if r.Runtime && slices.Contains(fs.services(r.Zone, false), r.Service) {
				pl.Steps = append(pl.Steps, steps.Step{Cmd: []string{"firewall-cmd", "--zone=" + r.Zone, "--remove-service=" + r.Service}})
				removed = true
			}
			if r.Permanent && slices.Contains(fs.services(r.Zone, true), r.Service) {
				pl.Steps = append(pl.Steps, steps.Step{Cmd: []string{"firewall-cmd", "--permanent", "--zone=" + r.Zone, "--remove-service=" + r.Service}})
				removed = true
			}
		} else {
			rr := sys.RichRule(r.Source, r.Service)
			if r.Runtime && fs.hasRich(r.Zone, false, r.Source, r.Service) {
				pl.Steps = append(pl.Steps, steps.Step{Cmd: []string{"firewall-cmd", "--zone=" + r.Zone, "--remove-rich-rule=" + rr}})
				removed = true
			}
			if r.Permanent && fs.hasRich(r.Zone, true, r.Source, r.Service) {
				pl.Steps = append(pl.Steps, steps.Step{Cmd: []string{"firewall-cmd", "--permanent", "--zone=" + r.Zone, "--remove-rich-rule=" + rr}})
				removed = true
			}
		}
		if removed {
			n := show(r.Service)
			if r.Source != "" {
				n += " from " + r.Source
			}
			closes = append(closes, n+" ("+r.Zone+")")
		}
	}
	pl.Rules = keep
	if len(closes) > 0 {
		pl.Notes = append(pl.Notes, "Firewall: removes "+list(closes)+": Packrat added them and they no longer match what's shared and who may reach it.")
	}
	// LAN only can't hold while someone else allows a file service for
	// everyone in the zone: Packrat leaves that rule alone, and says so.
	if fs.lan.On {
		for _, n := range st.Needs {
			if !fileService(n.Service) {
				continue
			}
			// Packrat's own rule (this plan removes it) isn't someone else's
			mine := slices.ContainsFunc(fs.rules, func(r config.FirewallRule) bool { return r.Service == n.Service && r.Source == "" && r.Zone == zone })
			if !mine && (slices.Contains(fs.services(zone, false), n.Service) || slices.Contains(fs.services(zone, true), n.Service)) {
				pl.Warnings = append(pl.Warnings, n.Service+" is allowed for everyone in the "+zone+" zone, not by Packrat: it stays reachable from every network until you remove it (firewall-cmd --permanent --zone="+zone+" --remove-service="+n.Service+", and the same without --permanent).")
			}
		}
	}
	sortRules(pl.Rules)
	old := slices.Clone(fs.rules)
	sortRules(old)
	pl.Changed = fs.legacy || !slices.Equal(pl.Rules, old) || lan != nil
	return pl, nil
}

func sortRules(r []config.FirewallRule) {
	slices.SortFunc(r, func(a, b config.FirewallRule) int {
		return strings.Compare(a.Zone+"/"+a.Service+"/"+a.Source, b.Zone+"/"+b.Service+"/"+b.Source)
	})
}

// Save records the rules Packrat added after the plan ran (and the LAN
// only setting it was made for), keeping the rest of the record.
func (pl *Plan) Save(store *config.Store) error {
	if !pl.Changed {
		return nil
	}
	rec, err := store.Firewall()
	if err != nil {
		return err
	}
	rec.Rules, rec.Opened = pl.Rules, nil
	if pl.LAN != nil {
		rec.LANOnly, rec.Networks = pl.LAN.On, slices.Clone(pl.LAN.Networks)
	}
	return store.SaveFirewall(rec)
}

// list joins words as "a, b and c".
func list(w []string) string {
	if len(w) < 2 {
		return strings.Join(w, "")
	}
	return strings.Join(w[:len(w)-1], ", ") + " and " + w[len(w)-1]
}
