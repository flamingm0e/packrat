package firewall

import (
	"context"
	"slices"
	"strings"

	"packrat/internal/config"
	"packrat/internal/platform"
	"packrat/internal/steps"
	"packrat/internal/sys"
)

// ufwZone is the zone a ufw rule is recorded in (ufw has no zones).
const ufwZone = "ufw"

// ufwState is what `ufw status` allows: each rule's port (or app
// profile) and its comment. allow holds the rules that let anyone in on
// any interface; limited the ones restricted to some sources or an
// interface (#154), which don't count as the service being open.
type ufwState struct {
	allow   map[string]string   // "445/tcp" → "packrat: samba"
	limited map[string][]string // "445/tcp" → ["from 192.0.2.10", "on eth1"]
}

// readUfw reads ufw when it's installed and active. It never enables it.
func readUfw(ctx context.Context, h sys.Runner) (*ufwState, bool) {
	if _, err := h.ModTime("/usr/sbin/ufw"); err != nil {
		return nil, false
	}
	out, err := h.Run(ctx, "ufw", "status")
	if err != nil {
		return nil, false
	}
	return parseUfw(string(out))
}

// parseUfw reads `ufw status`: "Status: active", then rules as
// "To  Action  From  # comment" (IPv6 copies marked "(v6)").
func parseUfw(out string) (*ufwState, bool) {
	lines := strings.Split(out, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "Status: active" {
		return nil, false
	}
	u := &ufwState{allow: map[string]string{}, limited: map[string][]string{}}
	for _, l := range lines[1:] {
		rule, comment, _ := strings.Cut(l, "#")
		f := strings.Fields(rule)
		if len(f) < 3 || strings.Contains(rule, "(v6)") {
			continue
		}
		// To may be "OpenSSH", "445/tcp", "Samba", "445/tcp on eth1";
		// Action "ALLOW", "ALLOW IN" (or "ALLOW OUT": outgoing, not a way
		// in); From "Anywhere" or the sources it's limited to.
		i := slices.IndexFunc(f, func(s string) bool { return s == "ALLOW" })
		if i < 1 {
			continue
		}
		to, from := f[:i], f[i+1:]
		if len(from) > 0 && (from[0] == "IN" || from[0] == "OUT" || from[0] == "FWD") {
			if from[0] != "IN" {
				continue
			}
			from = from[1:]
		}
		var limits []string
		if j := slices.Index(to, "on"); j > 0 && j+1 < len(to) {
			limits = append(limits, "on "+to[j+1])
			to = to[:j]
		}
		if src := strings.Join(from, " "); src != "Anywhere" && src != "" {
			limits = append(limits, "from "+src)
		}
		target := strings.Join(to, " ")
		if len(limits) > 0 {
			u.limited[target] = append(u.limited[target], strings.Join(limits, " "))
			continue
		}
		u.allow[target] = strings.TrimSpace(comment)
	}
	return u, true
}

// limits says how the rules for a service's ports (or its app profile)
// that are limited to some sources or an interface restrict it, "" when
// none are: "only from 192.0.2.10".
func (u *ufwState) limits(svc string) string {
	var out []string
	add := func(target string) {
		for _, l := range u.limited[target] {
			if !slices.Contains(out, l) {
				out = append(out, l)
			}
		}
	}
	if p, ok := ufwProfiles[svc]; ok {
		add(p)
	}
	for _, p := range sys.UfwPorts[svc] {
		add(p)
		n, _, _ := strings.Cut(p, "/")
		add(n)
	}
	if len(out) == 0 {
		return ""
	}
	return "only " + strings.Join(out, ", ")
}

// ufw's app profiles that cover a service (Samba and OpenSSH ship them).
var ufwProfiles = map[string]string{"samba": "Samba", "ssh": "OpenSSH"}

// has: a rule allows the port ("445/tcp" is also allowed by "445").
func (u *ufwState) has(port string) bool {
	if _, ok := u.allow[port]; ok {
		return true
	}
	n, _, _ := strings.Cut(port, "/")
	_, ok := u.allow[n]
	return ok
}

// from: a rule allows a TCP port from a network.
func (u *ufwState) from(port, network string) bool {
	return slices.Contains(u.limited[port+"/tcp"], "from "+network) || slices.Contains(u.limited[port], "from "+network)
}

func (u *ufwState) covers(svc string) bool {
	if p, ok := ufwProfiles[svc]; ok {
		if _, ok := u.allow[p]; ok {
			return true
		}
	}
	for _, p := range sys.UfwPorts[svc] {
		if !u.has(p) {
			return false
		}
	}
	return true
}

func (u *ufwState) ports() []string {
	out := []string{}
	for p := range u.allow {
		out = append(out, p)
	}
	for p, ls := range u.limited {
		for _, l := range ls {
			out = append(out, p+" ("+l+")")
		}
	}
	slices.Sort(out)
	return out
}

// ufwPlan adds the ports a needed service lacks, tagged as Packrat's, and
// deletes the tagged rules of services Packrat added that nothing needs.
func ufwPlan(st *Status, fs *state, want map[string]string, pl *Plan) *Plan {
	u := fs.ufw
	var opens, fors, closes []string
	var limited []string
	for _, n := range st.Needs {
		if n.Open {
			continue
		}
		if p, ok := sys.FirewallPort(n.Service); ok {
			for _, nw := range fs.nets() {
				if u.from(p, nw) {
					continue
				}
				pl.Steps = append(pl.Steps, steps.Step{Cmd: append(append([]string{"ufw"}, sys.UfwFrom(nw, n.Service)...), "comment", sys.UfwComment(n.Service))})
				if r := (config.FirewallRule{Service: n.Service, Zone: ufwZone, Source: nw, Runtime: true, Permanent: true}); !slices.Contains(pl.Rules, r) {
					pl.Rules = append(pl.Rules, r)
				}
			}
			if len(fs.nets()) == 0 {
				pl.Warnings = append(pl.Warnings, "The firewall stays closed for "+show(n.Service)+": this NAS's own networks couldn't be read.")
			} else {
				pl.Notes = append(pl.Notes, "Firewall: ufw allows "+show(n.Service)+" from "+list(fs.nets())+" only, for "+n.For+" (rules tagged \"packrat: …\").")
			}
			continue
		}
		if n.Limited != "" {
			// someone allowed it for some clients on purpose: a rule for
			// everyone would undo that, so Packrat leaves it (#154)
			limited = append(limited, n.Service+" ("+n.Limited+")")
			continue
		}
		for _, p := range sys.UfwPorts[n.Service] {
			if !u.has(p) {
				pl.Steps = append(pl.Steps, steps.Step{Cmd: []string{"ufw", "allow", p, "comment", sys.UfwComment(n.Service)}})
			}
		}
		if !slices.ContainsFunc(pl.Rules, func(r config.FirewallRule) bool { return r.Service == n.Service && r.Zone == ufwZone }) {
			pl.Rules = append(pl.Rules, config.FirewallRule{Service: n.Service, Zone: ufwZone, Runtime: true, Permanent: true})
		}
		opens = append(opens, n.Service)
		if f, _, _ := strings.Cut(n.For, " ("); !slices.Contains(fors, f) {
			fors = append(fors, f)
		}
	}
	if len(opens) > 0 {
		pl.Notes = append(pl.Notes, "Firewall: ufw allows "+list(opens)+", for "+list(fors)+" (rules tagged \"packrat: …\").")
	}
	if len(limited) > 0 {
		pl.Notes = append(pl.Notes, "Firewall: ufw already allows "+list(limited)+". Packrat leaves those rules as they are and adds none for everyone; allow other clients with ufw yourself if they need it.")
	}
	var keep []config.FirewallRule
	for _, r := range pl.Rules {
		p, port := sys.FirewallPort(r.Service)
		if _, ok := want[r.Service]; ok && (!port || slices.Contains(fs.nets(), r.Source)) || r.Zone != ufwZone {
			keep = append(keep, r)
			continue
		}
		removed := false
		if port && u.from(p, r.Source) {
			pl.Steps = append(pl.Steps, steps.Step{Cmd: append([]string{"ufw", "delete"}, sys.UfwFrom(r.Source, r.Service)...)})
			closes = append(closes, show(r.Service)+" from "+r.Source)
		}
		for _, p := range sys.UfwPorts[r.Service] {
			if c, ok := u.allow[p]; ok && c == sys.UfwComment(r.Service) { // only Packrat's own rule
				pl.Steps = append(pl.Steps, steps.Step{Cmd: []string{"ufw", "delete", "allow", p}})
				removed = true
			}
		}
		if removed {
			closes = append(closes, r.Service)
		}
	}
	pl.Rules = keep
	if len(closes) > 0 {
		pl.Notes = append(pl.Notes, "Firewall: removes ufw's rules for "+list(closes)+" again: Packrat added them and nothing needs them now.")
	}
	sortRules(pl.Rules)
	old := slices.Clone(fs.rules)
	sortRules(old)
	pl.Changed = !slices.Equal(pl.Rules, old)
	return pl
}

// pinMountd: on Debian, mountd listens on a random port unless told, so
// no firewall can let NFSv3 clients in. With a firewall running and NFS
// shares, Packrat pins it to 20048 (EL's port, firewalld's mountd service)
// with a drop-in of its own.
func pinMountd(h sys.Runner, p platform.Info, want map[string]string, pl *Plan) {
	if p.Family != platform.FamilyDebian {
		return
	}
	if _, ok := want["mountd"]; !ok {
		return
	}
	if _, err := h.ReadFile(sys.MountdDropIn); err == nil {
		return
	}
	pl.Steps = append(pl.Steps,
		steps.Step{Path: sys.MountdDropIn, Data: []byte("# NFS's mountd on a fixed port, so the firewall can let NFSv3 clients in. Written by Packrat.\n[mountd]\nport=20048\n")},
		steps.Step{Cmd: sys.MountdRestartCmd})
	pl.Notes = append(pl.Notes, "NFS: mountd gets a fixed port, 20048 as on AlmaLinux (Packrat writes \"[mountd] port=20048\" to "+sys.MountdDropIn+" and restarts mountd), so the firewall can let NFSv3 clients in; Debian picks a random one otherwise.")
}
