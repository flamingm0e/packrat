// Package system reads and changes machine-wide settings that first-run
// setup asks about: the host name, the time zone and which file services
// run. It also shows the network ports, read-only (network changes come
// in a later phase; owner decision 2026-12-04, "First-run setup").
package system

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"packrat/internal/platform"
	"packrat/internal/steps"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Host is what the manager needs from the system.
type Host interface {
	sys.Runner
	sys.Writer
}

// Manager plans and applies system settings.
type Manager struct {
	Host     Host
	Platform platform.Info
	// Disks counts the disks for the hardware summary (nil: not shown).
	Disks func(ctx context.Context) int
}

// ErrInput is a problem with the request (HTTP 400); ErrStale means the
// plan changed since it was reviewed (HTTP 409).
var (
	ErrInput = errors.New("invalid request")
	ErrStale = errors.New("the plan changed since you reviewed it; review the new plan and apply again")
)

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// View is GET /api/v1/system.
type View struct {
	Hostname  string    `json:"hostname"`
	TimeZone  string    `json:"time_zone"`
	TimeZones []string  `json:"time_zones"`
	Hardware  Hardware  `json:"hardware"`
	Network   Network   `json:"network"`
	Services  []Service `json:"services"`
}

// Hardware is the summary on the first setup screen.
type Hardware struct {
	CPU      string `json:"cpu,omitempty"`
	CPUs     int    `json:"cpus"`
	MemBytes int64  `json:"mem_bytes"`
	Disks    int    `json:"disks"`
	OS       string `json:"os,omitempty"`
}

// Network is the ports and how the machine is reached now.
type Network struct {
	Ports   []Port   `json:"ports"`
	Gateway string   `json:"gateway,omitempty"`
	DNS     []string `json:"dns,omitempty"`
}

// Port is one network interface with hardware behind it (or a bond).
type Port struct {
	Name   string `json:"name"`
	MAC    string `json:"mac,omitempty"`
	Driver string `json:"driver,omitempty"`
	Bond   bool   `json:"bond,omitempty"`
	// Link: up or down (no cable or switched off).
	Link      string `json:"link"`
	SpeedMbps int    `json:"speed_mbps,omitempty"`
	// Addresses in CIDR form (global scope only).
	Addresses []string `json:"addresses,omitempty"`
	// DHCP: the IPv4 address was handed out by DHCP.
	DHCP bool `json:"dhcp,omitempty"`
	// Default: the default route goes out through this port.
	Default bool `json:"default,omitempty"`
}

// Service is a file service setup can turn on.
type Service struct {
	Name      string `json:"name"` // smb, nfs, ssh
	Label     string `json:"label"`
	Package   string `json:"package,omitempty"`
	Unit      string `json:"unit"`
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	// CanStart: Packrat can install and start it (ssh is left as it is).
	CanStart bool `json:"can_start"`
}

// Request is POST /api/v1/system/plan and /apply. Empty fields stay as
// they are; Start lists services to install and turn on (smb, nfs).
type Request struct {
	Hostname string   `json:"hostname,omitempty"`
	TimeZone string   `json:"time_zone,omitempty"`
	Start    []string `json:"start,omitempty"`
	Revision string   `json:"revision,omitempty"`
}

// Plan is what a request would do.
type Plan struct {
	Commands []string `json:"commands"`
	Notes    []string `json:"notes,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Pkr      string   `json:"pkr"`
	Revision string   `json:"revision"`
	steps    []steps.Step
}

// Result is POST /api/v1/system/apply.
type Result struct {
	OK    bool     `json:"ok"`
	Log   []string `json:"log"`
	Error string   `json:"error,omitempty"`
}

// Read gathers the view.
func (m *Manager) Read(ctx context.Context) (*View, error) {
	h := m.Host
	v := &View{TimeZones: []string{}, Network: Network{Ports: []Port{}}}
	if out, err := h.Run(ctx, "hostnamectl", "hostname"); err == nil {
		v.Hostname = strings.TrimSpace(string(out))
	}
	if out, err := h.Run(ctx, "timedatectl", "show", "-p", "Timezone", "--value"); err == nil {
		v.TimeZone = strings.TrimSpace(string(out))
	}
	if out, err := h.Run(ctx, "timedatectl", "list-timezones"); err == nil {
		for _, z := range strings.Fields(string(out)) {
			if sys.TimeZone(z) {
				v.TimeZones = append(v.TimeZones, z)
			}
		}
	}
	v.Hardware = m.hardware(ctx)
	v.Network = m.network(ctx)
	v.Services = m.services(ctx)
	return v, nil
}

func (m *Manager) hardware(ctx context.Context) Hardware {
	var hw Hardware
	if b, err := m.Host.ReadFile("/proc/cpuinfo"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			k, val, ok := strings.Cut(l, ":")
			if !ok {
				continue
			}
			switch strings.TrimSpace(k) {
			case "model name":
				if hw.CPU == "" {
					hw.CPU = strings.Join(strings.Fields(val), " ")
				}
			case "processor":
				hw.CPUs++
			}
		}
	}
	if b, err := m.Host.ReadFile("/proc/meminfo"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) >= 2 && f[0] == "MemTotal:" {
				kb, _ := strconv.ParseInt(f[1], 10, 64)
				hw.MemBytes = kb * 1024
			}
		}
	}
	hw.OS = m.Platform.PrettyName
	if m.Disks != nil {
		hw.Disks = m.Disks(ctx)
	}
	return hw
}

// ipAddr is the part of `ip -j addr show` that matters here.
type ipAddr struct {
	Name  string `json:"ifname"`
	Addrs []struct {
		Family  string `json:"family"`
		Local   string `json:"local"`
		Prefix  int    `json:"prefixlen"`
		Scope   string `json:"scope"`
		Dynamic bool   `json:"dynamic"`
	} `json:"addr_info"`
}

func (m *Manager) network(ctx context.Context) Network {
	h := m.Host
	n := Network{Ports: []Port{}}
	names := map[string]bool{}
	bonds := map[string]bool{}
	devs, _ := h.Glob("/sys/class/net/*/device")
	for _, d := range devs {
		names[path.Base(path.Dir(d))] = true
	}
	bs, _ := h.Glob("/sys/class/net/*/bonding")
	for _, d := range bs {
		name := path.Base(path.Dir(d))
		names[name], bonds[name] = true, true
	}
	var addrs []ipAddr
	if out, err := h.Run(ctx, "ip", "-j", "addr", "show"); err == nil {
		_ = json.Unmarshal(out, &addrs)
	}
	var routes []struct {
		Gateway string `json:"gateway"`
		Dev     string `json:"dev"`
	}
	if out, err := h.Run(ctx, "ip", "-j", "route", "show", "default"); err == nil {
		_ = json.Unmarshal(out, &routes)
	}
	defDev := ""
	if len(routes) > 0 {
		n.Gateway, defDev = routes[0].Gateway, routes[0].Dev
	}
	sorted := make([]string, 0, len(names))
	for name := range names {
		sorted = append(sorted, name)
	}
	slices.Sort(sorted)
	for _, name := range sorted {
		dir := "/sys/class/net/" + name + "/"
		p := Port{Name: name, Bond: bonds[name], Link: "down", Default: name == defDev}
		if b, err := h.ReadFile(dir + "operstate"); err == nil && strings.TrimSpace(string(b)) == "up" {
			p.Link = "up"
		}
		if b, err := h.ReadFile(dir + "address"); err == nil {
			p.MAC = strings.TrimSpace(string(b))
		}
		if b, err := h.ReadFile(dir + "speed"); err == nil {
			if s, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && s > 0 && p.Link == "up" {
				p.SpeedMbps = s
			}
		}
		if b, err := h.ReadFile(dir + "device/uevent"); err == nil {
			for _, l := range strings.Split(string(b), "\n") {
				if v, ok := strings.CutPrefix(l, "DRIVER="); ok {
					p.Driver = v
				}
			}
		}
		for _, a := range addrs {
			if a.Name != name {
				continue
			}
			for _, ai := range a.Addrs {
				if ai.Scope != "global" {
					continue
				}
				p.Addresses = append(p.Addresses, fmt.Sprintf("%s/%d", ai.Local, ai.Prefix))
				if ai.Family == "inet" && ai.Dynamic {
					p.DHCP = true
				}
			}
		}
		n.Ports = append(n.Ports, p)
	}
	if b, err := h.ReadFile("/etc/resolv.conf"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) >= 2 && f[0] == "nameserver" {
				n.DNS = append(n.DNS, f[1])
			}
		}
	}
	return n
}

func (m *Manager) services(ctx context.Context) []Service {
	p := m.Platform
	list := []Service{
		{Name: "smb", Label: "SMB", Package: p.SharePackage("smb"), Unit: p.ShareService("smb"), CanStart: true},
		{Name: "nfs", Label: "NFS", Package: p.SharePackage("nfs"), Unit: p.ShareService("nfs"), CanStart: true},
		{Name: "ssh", Label: "SSH / SFTP", Unit: p.SSHService()},
	}
	bins := map[string]string{"smb": "/usr/sbin/smbd", "nfs": "/usr/sbin/exportfs", "ssh": "/usr/sbin/sshd"}
	for i := range list {
		s := &list[i]
		if _, err := m.Host.ModTime(bins[s.Name]); err == nil {
			s.Installed = true
			out, _ := m.Host.Run(ctx, "systemctl", "is-active", s.Unit)
			s.Running = strings.TrimSpace(string(out)) == "active"
		}
	}
	return list
}

// Plan works out what a request does. It changes nothing.
func (m *Manager) Plan(ctx context.Context, q Request) (*Plan, error) {
	v, err := m.Read(ctx)
	if err != nil {
		return nil, err
	}
	pl := &Plan{Commands: []string{}}
	pkr := []string{"pkr system set"}
	q.Hostname = strings.TrimSpace(q.Hostname)
	if q.Hostname != "" && q.Hostname != v.Hostname {
		if !sys.Hostname(q.Hostname) {
			return nil, inputErr("hostname: lowercase letters, digits and hyphens (not at the start or end), up to 63 per part, such as vault or vault.lan")
		}
		pl.steps = append(pl.steps, steps.Step{Cmd: []string{"hostnamectl", "set-hostname", q.Hostname}})
		short, _, _ := strings.Cut(q.Hostname, ".")
		pl.Notes = append(pl.Notes, fmt.Sprintf("Other devices find the NAS as %s.local once they look it up again. The web UI's certificate keeps the old name until it is renewed.", short))
		pkr = append(pkr, "--hostname "+q.Hostname)
	}
	q.TimeZone = strings.TrimSpace(q.TimeZone)
	if q.TimeZone != "" && q.TimeZone != v.TimeZone {
		if !sys.TimeZone(q.TimeZone) || (len(v.TimeZones) > 0 && !slices.Contains(v.TimeZones, q.TimeZone)) {
			return nil, inputErr("time zone %q is not known; use a name such as Europe/Berlin or America/New_York (timedatectl list-timezones)", q.TimeZone)
		}
		pl.steps = append(pl.steps, steps.Step{Cmd: []string{"timedatectl", "set-timezone", q.TimeZone}})
		pkr = append(pkr, "--timezone "+q.TimeZone)
	}
	var start []string
	for _, name := range q.Start {
		i := slices.IndexFunc(v.Services, func(s Service) bool { return s.Name == name })
		if i < 0 || !v.Services[i].CanStart {
			return nil, inputErr("Packrat can start smb or nfs, not %q", name)
		}
		s := v.Services[i]
		if slices.Contains(start, name) {
			continue
		}
		start = append(start, name)
		if s.Running {
			continue
		}
		if !s.Installed {
			pl.steps = append(pl.steps, steps.Step{Cmd: m.Platform.InstallCmd(s.Package)})
		}
		pl.steps = append(pl.steps, steps.Step{Cmd: []string{"systemctl", "enable", "--now", s.Unit}})
		pl.Notes = append(pl.Notes, fmt.Sprintf("%s starts now and at every boot. When firewalld runs, a share's plan opens the firewall for it.", s.Label))
	}
	if len(start) > 0 {
		pkr = append(pkr, "--start "+strings.Join(start, ","))
	}
	pl.Commands = steps.Commands(pl.steps)
	pl.Pkr = strings.Join(pkr, " ")
	sum := sha256.Sum256([]byte(strings.Join(pl.Commands, "\n")))
	pl.Revision = hex.EncodeToString(sum[:8])
	return pl, nil
}

// Apply runs the plan the operator reviewed.
func (m *Manager) Apply(ctx context.Context, q Request) (*Result, error) {
	pl, err := m.Plan(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision != pl.Revision {
		return nil, ErrStale
	}
	log, err := steps.Run(ctx, m.Host, pl.steps)
	res := &Result{OK: err == nil, Log: append([]string{}, log...)}
	if err != nil {
		res.Error = err.Error()
	}
	tz.Sync() // quiet hours and schedules follow a new time zone at once
	return res, nil
}
