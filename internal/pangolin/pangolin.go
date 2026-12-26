// Package pangolin is Network › Services › Pangolin (owner, 2026-12-16;
// design canvas/network-services/Pangolin.dc.html): the NAS as a site of
// your Pangolin server. Packrat downloads Newt (Pangolin's site
// connector) from its GitHub releases, checks it against the checksum
// pinned in Packrat, and runs it as packrat-newt.service. With an
// organization API key it lists what this site publishes, publishes an
// app, changes or stops publishing one.
package pangolin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/notify"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// ErrInput is a request that can't be done as asked.
var ErrInput = errors.New("invalid request")

// ErrStale: what's planned changed since the plan was reviewed (409
// plan_changed).
var ErrStale = errors.New("review the new plan and apply again")

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// Host runs commands and writes files.
type Host interface {
	sys.Runner
	sys.Writer
}

// DownAlert is how long the tunnel is down before it alerts.
const DownAlert = 10 * time.Minute

// cacheFor is how long what the API said is kept (the panel reads often).
const cacheFor = 20 * time.Second

// Manager reads and changes the Pangolin site.
type Manager struct {
	Host  Host
	Store *config.Store
	Jobs  *jobs.Runner
	HTTP  Doer
	// Arch is this system's architecture (GOARCH).
	Arch string
	// SelfPort is packratd's own port: a resource that sends there
	// publishes Packrat's web UI.
	SelfPort int
	Now      func() time.Time

	mu        sync.Mutex
	downSince time.Time
	ver       string
	verAt     time.Time // the binary's time when ver was read
	cache     *APIStatus
	cacheAt   time.Time
	cacheFor  string  // the Newt ID it's for
	foundList []Found // Newts outside Packrat (found.go)
	foundAt   time.Time
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// Status is GET /api/v1/pangolin.
type Status struct {
	// Supported: there's a Newt for this architecture.
	Supported bool   `json:"supported"`
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"` // the installed Newt
	// Available is the Newt this Packrat installs; UpdateAvailable: the
	// installed one is another.
	Available       string `json:"available"`
	UpdateAvailable bool   `json:"update_available"`
	// Connected: a site is set up (pangolin.toml), or a Newt set up
	// outside Packrat runs one (External).
	Connected bool   `json:"connected"`
	Endpoint  string `json:"endpoint,omitempty"`
	NewtID    string `json:"newt_id,omitempty"`
	Running   bool   `json:"running"` // Unit
	// Tunnel: up (Newt's pings get through), down, or "" (not connected).
	Tunnel    string     `json:"tunnel"`
	UpSince   *time.Time `json:"up_since,omitempty"`
	DownSince *time.Time `json:"down_since,omitempty"`
	// LastError: Newt's last warning or error while the tunnel is down.
	LastError string `json:"last_error,omitempty"`
	Unit      string `json:"unit"`
	// External: the site runs through a Newt set up outside Packrat
	// (Unit is its service). Packrat shows it, restarts it and publishes
	// through it, and can take it over; it doesn't change or update it.
	External *Found `json:"external,omitempty"`
	// Others: Newts outside Packrat besides the site's (while Packrat's
	// own runs, two for one site fight over its tunnel).
	Others []Found    `json:"others,omitempty"`
	Job    *jobs.Job  `json:"job,omitempty"`
	API    *APIStatus `json:"api,omitempty"`
}

// APIStatus is what Pangolin's API says, when a key is saved.
type APIStatus struct {
	URL        string `json:"url"`
	Org        string `json:"org"`
	SiteID     int    `json:"site_id,omitempty"`
	SiteName   string `json:"site_name,omitempty"`
	SiteOnline bool   `json:"site_online"`
	// Error: the API couldn't be read (the rest is empty).
	Error     string     `json:"error,omitempty"`
	Resources []Resource `json:"resources"`
	Domains   []Domain   `json:"domains"`
}

// Resource is something Pangolin publishes through this site.
type Resource struct {
	// Keep incomplete and cross-site results displayable, but never mutate them.
	siteOnly    bool
	targetState string
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Host        string `json:"host"` // the public name (photos.example.com)
	Mode        string `json:"mode"` // http, tcp, udp, ssh, …
	Enabled     bool   `json:"enabled"`
	// ProxyPort: a raw (tcp, udp) resource's port on the Pangolin server.
	ProxyPort int `json:"proxy_port,omitempty"`
	// Targets: where it goes, on this site.
	Targets []Target `json:"targets"`
	// SignIn: what Pangolin asks for first: Pangolin (its sign-in),
	// password, PIN, header, email list, certificate; empty: nothing.
	SignIn []string `json:"sign_in"`
	SSO    bool     `json:"sso"`
	// Self: it sends to Packrat's own web UI; Open: with nothing asked
	// first. Both: anyone can reach Packrat's sign-in page.
	Self bool `json:"self"`
	Open bool `json:"open"`
}

// Target is where a resource goes.
type Target struct {
	ID     int    `json:"id"`
	Host   string `json:"host"`
	Port   int    `json:"port"`
	Scheme string `json:"scheme"` // http or https
}

// Domain is a domain of the organization's that names can be under.
type Domain struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	OK   bool   `json:"ok"` // verified, not failed
}

// local reads what's on the NAS: Newt, its service and its tunnel.
func (m *Manager) local(ctx context.Context) (*Status, *config.Pangolin, error) {
	st := &Status{Supported: sys.NewtArch(m.Arch), Available: sys.NewtVersion, Unit: sys.NewtUnit}
	cfg, err := m.Store.Pangolin()
	if err != nil {
		return nil, nil, err
	}
	if t, err := m.Host.ModTime(sys.NewtBin); err == nil {
		st.Installed = true
		m.mu.Lock()
		if m.ver == "" || !t.Equal(m.verAt) {
			out, _ := m.Host.Run(ctx, sys.NewtBin, "--version")
			m.ver, m.verAt = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(out)), "Newt version")), t
		}
		st.Version = m.ver
		m.mu.Unlock()
		st.UpdateAvailable = st.Version != "" && st.Version != sys.NewtVersion
	}
	own := false // packrat-newt.service runs
	if cfg != nil && cfg.Unit == "" {
		out, _ := m.Host.Run(ctx, "systemctl", "is-active", sys.NewtUnit)
		own = strings.TrimSpace(string(out)) == "active"
	}
	cfg = m.outside(ctx, st, cfg, own)
	if cfg != nil && st.External != nil {
		st.Connected, st.Endpoint, st.NewtID, st.Unit = true, cfg.Endpoint, cfg.NewtID, st.External.Unit
		st.Running, st.Tunnel = st.External.Running, "down"
		lines, _ := m.Log(ctx, st.Unit)
		up, since, v := logState(lines)
		st.External.Version = v
		if st.Running && up {
			st.Tunnel, st.UpSince = "up", since
		}
	} else if cfg != nil {
		st.Connected, st.Endpoint, st.NewtID, st.Running = true, cfg.Endpoint, cfg.NewtID, own
		if t, err := m.Host.ModTime(sys.NewtHealthFile); err == nil && st.Running {
			st.Tunnel, st.UpSince = "up", &t
		} else {
			st.Tunnel = "down"
		}
	}
	m.mu.Lock()
	switch {
	case st.Tunnel != "down":
		m.downSince = time.Time{}
	case m.downSince.IsZero():
		m.downSince = m.now()
	}
	if st.Tunnel == "down" {
		t := m.downSince
		st.DownSince = &t
	}
	m.mu.Unlock()
	if st.Tunnel == "down" {
		st.LastError = m.lastError(ctx, st.Unit, st.Running)
		if st.External != nil && st.External.Missing {
			st.LastError = st.Unit + " isn't on this system any more"
		}
	}
	if m.Jobs != nil {
		if act, err := m.Jobs.Store.Active(); err == nil {
			for _, j := range act {
				if j.Task == "install-newt" {
					st.Job = j
				}
			}
		}
	}
	return st, cfg, nil
}

var logLevel = regexp.MustCompile(`\b(ERROR|WARN|FATAL):\s+\d{4}/\d\d/\d\d \d\d:\d\d:\d\d\s+(.*)$`)

// lastError is Newt's last warning or error in its log.
func (m *Manager) lastError(ctx context.Context, unit string, running bool) string {
	lines, err := m.Log(ctx, unit)
	if err != nil {
		if !running {
			return unit + " isn't running"
		}
		return ""
	}
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-60; i-- {
		if mm := logLevel.FindStringSubmatch(lines[i]); mm != nil {
			if strings.Contains(mm[2], "health file") || strings.Contains(mm[2], "not connected") || strings.Contains(mm[2], "hole punch") {
				continue // what follows from being down, not why
			}
			return why(mm[2])
		}
	}
	if !running {
		return unit + " isn't running"
	}
	return ""
}

// why shortens Newt's message to its cause: `Failed to connect: …:
// Post "https://…": dial tcp 192.0.2.1:443: connect: connection
// refused. Retrying in 3s...` is "dial tcp 192.0.2.1:443: connect:
// connection refused".
func why(s string) string {
	if i := strings.Index(s, ". Retrying in"); i > 0 {
		s = s[:i]
	}
	if i := strings.LastIndex(s, "\": "); i > 0 {
		s = s[i+3:]
	}
	return s
}

// Log is a Newt service's last lines (Show the log): Unit of Read.
func (m *Manager) Log(ctx context.Context, unit string) ([]string, error) {
	out, err := m.Host.Run(ctx, "journalctl", sys.NewtLogFor(unit)...)
	if err != nil && len(out) == 0 {
		return nil, err
	}
	s := strings.TrimSpace(string(out))
	if s == "" || strings.HasPrefix(s, "-- No entries --") {
		return []string{}, nil
	}
	return strings.Split(s, "\n"), nil
}

// Read is the site's state, and what the API says when a key is saved.
// Allowed in read-only mode.
func (m *Manager) Read(ctx context.Context) (*Status, error) {
	st, cfg, err := m.local(ctx)
	if err != nil {
		return nil, err
	}
	if cfg != nil && cfg.API != nil {
		st.API = m.readAPI(ctx, cfg, false)
	}
	return st, nil
}

// outside finds the Newts set up outside Packrat (found.go). The site
// runs through one (External) when pangolin.toml names its service, when
// nothing is set up in Packrat, or when Packrat's own Newt isn't running
// and that one runs the same site (a take-over that didn't finish). It
// gives the site's settings, read from that Newt.
func (m *Manager) outside(ctx context.Context, st *Status, cfg *config.Pangolin, own bool) *config.Pangolin {
	list := m.found(ctx)
	var ext *Found
	switch {
	case cfg != nil && cfg.Unit != "":
		for i := range list {
			if list[i].Unit == cfg.Unit {
				ext = &list[i]
			}
		}
		if ext == nil {
			ext = &Found{Unit: cfg.Unit, Missing: true, Endpoint: cfg.Endpoint, NewtID: cfg.NewtID, From: []string{}, Extra: []string{}, WhyNot: cfg.Unit + " isn't on this system any more"}
		}
	case cfg == nil:
		for i := range list {
			if list[i].NewtID != "" {
				ext = &list[i]
				break
			}
		}
	case !own:
		for i := range list {
			if list[i].Running && list[i].NewtID == cfg.NewtID {
				ext = &list[i]
				break
			}
		}
	}
	for _, f := range list {
		if ext == nil || f.Unit != ext.Unit {
			st.Others = append(st.Others, f)
		}
	}
	if ext == nil {
		return cfg
	}
	e := *ext
	st.External = &e
	n := &config.Pangolin{Endpoint: e.Endpoint, NewtID: e.NewtID, Unit: e.Unit}
	if cfg != nil && cfg.API != nil {
		a := *cfg.API
		if cfg.NewtID != n.NewtID {
			a.SiteID, a.SiteName = 0, "" // another site: found again
		}
		n.API = &a
	}
	return n
}

// SiteLog is the log of the service the site runs as.
func (m *Manager) SiteLog(ctx context.Context) (string, []string, error) {
	st, _, err := m.local(ctx)
	if err != nil {
		return "", nil, err
	}
	lines, err := m.Log(ctx, st.Unit)
	return st.Unit, lines, err
}

func (m *Manager) client(cfg *config.Pangolin) (*client, error) {
	b, err := m.Host.ReadFile(sys.PangolinKeyFile)
	if err != nil {
		return nil, fmt.Errorf("the API key (%s) can't be read: save it again", sys.PangolinKeyFile)
	}
	return &client{http: m.HTTP, base: cfg.API.URL, key: strings.TrimSpace(string(b))}, nil
}

// findSite is the organization's site with this NAS's Newt ID.
func findSite(ctx context.Context, c *client, org, newtID string) (*apiSite, error) {
	sites, err := c.sites(ctx, org)
	if err != nil {
		return nil, err
	}
	for _, s := range sites {
		if s.Type != "newt" {
			continue
		}
		d, err := c.site(ctx, s.SiteID)
		if err != nil {
			return nil, err
		}
		if d.NewtID == newtID {
			return d, nil
		}
	}
	return nil, fmt.Errorf("no site in organization %s has this NAS's Newt ID (%s): is it the organization the site is in?", org, newtID)
}

// readAPI asks Pangolin's API (kept for cacheFor unless fresh).
func (m *Manager) readAPI(ctx context.Context, cfg *config.Pangolin, fresh bool) *APIStatus {
	m.mu.Lock()
	if c := m.cache; c != nil && !fresh && m.now().Sub(m.cacheAt) < cacheFor && c.URL == cfg.API.URL && c.Org == cfg.API.Org && m.cacheFor == cfg.NewtID {
		m.mu.Unlock()
		return c
	}
	m.mu.Unlock()
	a := &APIStatus{URL: cfg.API.URL, Org: cfg.API.Org, SiteID: cfg.API.SiteID, SiteName: cfg.API.SiteName, Resources: []Resource{}, Domains: []Domain{}}
	fail := func(err error) *APIStatus {
		a.Error = err.Error()
		return a
	}
	c, err := m.client(cfg)
	if err != nil {
		return fail(err)
	}
	var site *apiSite
	if a.SiteID == 0 { // the site changed since the key was saved: find it again
		if site, err = findSite(ctx, c, cfg.API.Org, cfg.NewtID); err != nil {
			return fail(err)
		}
		a.SiteID = site.SiteID
	} else if site, err = c.site(ctx, a.SiteID); err != nil {
		return fail(err)
	}
	a.SiteName, a.SiteOnline = site.Name, site.Online
	rs, err := c.resources(ctx, cfg.API.Org, a.SiteID)
	if err != nil {
		return fail(err)
	}
	for _, r := range rs {
		a.Resources = append(a.Resources, m.resource(ctx, c, r, a.SiteID))
	}
	sort.Slice(a.Resources, func(i, j int) bool {
		return a.Resources[i].Host+a.Resources[i].Name < a.Resources[j].Host+a.Resources[j].Name
	})
	ds, err := c.domains(ctx, cfg.API.Org)
	if err != nil {
		return fail(err)
	}
	for _, d := range ds {
		a.Domains = append(a.Domains, Domain{ID: d.DomainID, Name: d.BaseDomain, OK: d.Verified && !d.Failed})
	}
	m.mu.Lock()
	m.cache, m.cacheAt, m.cacheFor = a, m.now(), cfg.NewtID
	m.mu.Unlock()
	return a
}

// local hosts: names that reach the NAS itself from Newt.
func localHost(h string) bool {
	h = strings.ToLower(strings.Trim(h, "[]"))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func (m *Manager) resource(ctx context.Context, c *client, r apiResource, site int) Resource {
	o := Resource{ID: r.ResourceID, Name: r.Name, Host: r.FullDomain, Mode: r.Mode, Enabled: r.Enabled, Targets: []Target{}, SignIn: []string{}, SSO: bool(r.SSO)}
	if r.ProxyPort != nil {
		o.ProxyPort = *r.ProxyPort
	}
	// The list leaves out each target's scheme and path: its targets have them.
	var ts struct {
		Pagination struct {
			Total int `json:"total"`
		} `json:"pagination"`
		Targets []struct {
			apiTarget
			Path *string `json:"path"`
		} `json:"targets"`
	}
	if c.call(ctx, "GET", fmt.Sprintf("/resource/%d/targets", r.ResourceID), nil, &ts) != nil {
		ts.Targets = nil
		for _, t := range r.Targets {
			ts.Targets = append(ts.Targets, struct {
				apiTarget
				Path *string `json:"path"`
			}{apiTarget: t})
		}
	} else {
		o.siteOnly = len(ts.Targets) > 0 && len(ts.Targets) == ts.Pagination.Total
		for _, t := range r.Targets {
			if t.SiteID != site {
				o.siteOnly = false
			}
		}
		state, _ := json.Marshal(ts.Targets)
		o.targetState = string(state)
	}
	for _, t := range ts.Targets {
		if t.SiteID != site {
			o.siteOnly = false
			continue
		}
		s := t.Method
		if s == "" {
			s = "http"
		}
		o.Targets = append(o.Targets, Target{ID: t.TargetID, Host: t.IP, Port: t.Port, Scheme: s})
		// WebDAV at /dav/ signs in itself: only the web UI counts
		if m.SelfPort > 0 && t.Port == m.SelfPort && localHost(t.IP) && (t.Path == nil || !strings.HasPrefix(*t.Path, "/dav")) {
			o.Self = true
		}
	}
	for _, s := range []struct {
		on   bool
		name string
	}{{bool(r.SSO), "Pangolin"}, {r.PasswordID != nil, "password"}, {r.PincodeID != nil, "PIN"}, {r.HeaderAuthID != nil, "header"}, {bool(r.Whitelist), "email list"}, {bool(r.MTLS), "certificate"}} {
		if s.on {
			o.SignIn = append(o.SignIn, s.name)
		}
	}
	o.Open = len(o.SignIn) == 0 && o.Mode == "http"
	return o
}

// Conditions are the tunnel's alert: down for DownAlert.
func (m *Manager) Conditions(ctx context.Context) map[string]notify.Condition {
	st, _, err := m.local(ctx)
	c := map[string]notify.Condition{}
	if err != nil || st.Tunnel != "down" || st.DownSince == nil || m.now().Sub(*st.DownSince) < DownAlert || st.Job != nil {
		return c
	}
	d := "Newt can't reach " + hostOf(st.Endpoint)
	if st.LastError != "" {
		d += ": " + st.LastError
	}
	c["pangolin_down:site"] = notify.Condition{Event: "pangolin_down", Title: "The Pangolin tunnel is down", Detail: d + ". Apps published through it don't answer from the internet.", Link: "/network?show=pg"}
	return c
}

func hostOf(u string) string {
	h := strings.TrimPrefix(u, "https://")
	h, _, _ = strings.Cut(h, "/")
	return h
}

// Request is a change: connect (or change the site), update (Newt),
// restart, disconnect; key, forget-key (the API key); publish, edit,
// unpublish (resources, with the key).
type Request struct {
	Action string `json:"action"`
	// connect: the site's endpoint, Newt ID and secret, or Paste: the
	// newt command or Compose block Pangolin's dashboard shows. The
	// secret is never shown or logged; changing the endpoint of the same
	// site keeps the secret saved.
	Endpoint string `json:"endpoint,omitempty"`
	NewtID   string `json:"newt_id,omitempty"`
	Secret   string `json:"secret,omitempty"`
	Paste    string `json:"paste,omitempty"`
	// key: the integration API's address (https://api.example.com/v1),
	// the organization's ID and its API key ("id.secret").
	APIURL string `json:"api_url,omitempty"`
	Org    string `json:"org,omitempty"`
	APIKey string `json:"api_key,omitempty"`
	// publish: the public name (photos, or photos.example.com) and, for a
	// short one, the domain's ID (else the first one).
	Name   string `json:"name,omitempty"`
	Domain string `json:"domain,omitempty"`
	// publish, edit: where it goes (host:port, on the NAS's side), over
	// https or not, and a reverse proxy name to ask for there (edit: left
	// out, it stays as it is; "" takes it away).
	To         string  `json:"to,omitempty"`
	HTTPS      bool    `json:"https,omitempty"`
	HostHeader *string `json:"host_header,omitempty"`
	// SignIn: Pangolin's sign-in first (on when left out on publish).
	SignIn *bool `json:"sign_in,omitempty"`
	// edit, unpublish: the resource.
	ResourceID int    `json:"resource_id,omitempty"`
	Revision   string `json:"revision,omitempty"`
}

// Plan is a planned change.
type Plan struct {
	Action      string   `json:"action"`
	Commands    []string `json:"commands"`
	Notes       []string `json:"notes"`
	Revision    string   `json:"revision"`
	Pkr         string   `json:"pkr"`
	reviewState string
	steps       []jobs.Step
	job         bool
	do          func(ctx context.Context) error
}

var (
	pasteID       = regexp.MustCompile(`(?:--id[= ]+|(?:NEWT_ID|SITE_ID)\s*[=:]\s*)["']?([A-Za-z0-9]+)`)
	pasteSecret   = regexp.MustCompile(`(?:--secret[= ]+|(?:NEWT_SECRET|SITE_SECRET)\s*[=:]\s*)["']?([A-Za-z0-9]+)`)
	pasteEndpoint = regexp.MustCompile(`(?:--endpoint[= ]+|PANGOLIN_ENDPOINT\s*[=:]\s*)["']?(https?://[^\s"']+)`)
	orgID         = regexp.MustCompile(`^[a-z0-9_]+(?:-[a-z0-9_]+)*$`)
	apiKey        = regexp.MustCompile(`^[A-Za-z0-9]{1,64}\.[A-Za-z0-9]{8,128}$`)
	label         = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$`)
)

// fromPaste fills the site's values from a pasted newt command or
// Compose block.
func (q *Request) fromPaste() {
	if q.Paste == "" {
		return
	}
	if m := pasteID.FindStringSubmatch(q.Paste); m != nil && q.NewtID == "" {
		q.NewtID = m[1]
	}
	if m := pasteSecret.FindStringSubmatch(q.Paste); m != nil && q.Secret == "" {
		q.Secret = m[1]
	}
	// The form may still contain the previous site's endpoint.
	if m := pasteEndpoint.FindStringSubmatch(q.Paste); m != nil {
		q.Endpoint = m[1]
	}
}

func (q Request) signIn() bool { return q.SignIn == nil || *q.SignIn }

func (q Request) hostHeader() string {
	if q.HostHeader == nil || *q.HostHeader == "-" {
		return ""
	}
	return strings.TrimSpace(*q.HostHeader)
}

// target parses host:port.
func target(s string) (string, int, error) {
	h, p, err := net.SplitHostPort(s)
	if err != nil {
		return "", 0, inputErr("where it goes is host:port, like localhost:2283")
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return "", 0, inputErr("the port is 1 to 65535")
	}
	if net.ParseIP(h) == nil && !sys.Hostname(strings.ToLower(h)) {
		return "", 0, inputErr("%q isn't a host name or address", h)
	}
	return strings.ToLower(h), n, nil
}

func scheme(https bool) string {
	if https {
		return "https"
	}
	return "http"
}

func (m *Manager) installSteps(update bool) []jobs.Step {
	unit := func(label string, cmd ...string) jobs.Step { return jobs.Step{Kind: "unit", Label: label, Cmd: cmd} }
	s := m.downloadSteps()
	if !update {
		s = append(s, m.serviceSteps()...)
	} else {
		s = append(s, unit("restart Newt", "systemctl", "restart", sys.NewtUnit))
	}
	return s
}

// downloadSteps download Newt, check it and put it in place.
func (m *Manager) downloadSteps() []jobs.Step {
	unit := func(label string, cmd ...string) jobs.Step { return jobs.Step{Kind: "unit", Label: label, Cmd: cmd} }
	return []jobs.Step{
		unit("make Newt's folder", sys.NewtDirCmd...),
		unit("download Newt "+sys.NewtVersion+" from GitHub", sys.NewtFetch(m.Arch)...),
		{Kind: "file", Label: "write the release's checksum", Dir: sys.NewtSumFile, New: sys.NewtSum(m.Arch)},
		unit("check the download against it", "sha256sum", "-c", "--strict", sys.NewtSumFile),
		unit("make it a program", "chmod", "0755", sys.NewtDownload),
		unit("put it in place", "mv", "-f", sys.NewtDownload, sys.NewtBin),
		unit("remove the checksum", "rm", "-f", sys.NewtSumFile),
	}
}

// quick is a step the job runs itself. One in a unit of its own waits for
// the job's next look at it, 20 seconds or so.
func quick(label string, cmd ...string) jobs.Step {
	return jobs.Step{Kind: "run", Label: label, Cmd: cmd}
}

// serviceSteps write the service and start it. stop, another Newt's end,
// goes just before the start: the tunnel is down between the two.
func (m *Manager) serviceSteps(stop ...jobs.Step) []jobs.Step {
	s := append([]jobs.Step{
		{Kind: "file", Label: "write the service", Dir: sys.NewtUnitFile, New: sys.NewtUnitText()},
		quick("read the service", "systemctl", "daemon-reload"),
	}, stop...)
	return append(s,
		quick("start Newt at boot", "systemctl", "enable", sys.NewtUnit),
		quick("start Newt", "systemctl", "restart", sys.NewtUnit))
}

// runSteps does steps right away (no download: quick).
func (m *Manager) runSteps(ctx context.Context, steps []jobs.Step) error {
	for _, s := range steps {
		switch s.Kind {
		case "file":
			if err := m.Host.WriteFile(s.Dir, []byte(s.New)); err != nil {
				return fmt.Errorf("%s: %w", s.Label, err)
			}
		default:
			if out, err := m.Host.Run(ctx, s.Cmd[0], s.Cmd[1:]...); err != nil {
				return fmt.Errorf("%s: %w %s", s.Label, err, strings.TrimSpace(string(out)))
			}
		}
	}
	return nil
}

// PlanChange plans a change. It changes nothing (key checks the key
// with the API, which reads only).
func (m *Manager) PlanChange(ctx context.Context, q Request) (*Plan, error) {
	m.forget() // a plan reads the services as they are now
	st, cfg, err := m.local(ctx)
	if err != nil {
		return nil, err
	}
	if st.Job != nil {
		return nil, inputErr("job %d (%s) is installing Newt: wait for it", st.Job.ID, st.Job.Title)
	}
	pl := &Plan{Action: q.Action, Commands: []string{}, Notes: []string{}}
	switch q.Action {
	case "connect":
		err = m.planConnect(ctx, pl, q, st, cfg)
	case "take-over":
		err = m.planTakeOver(pl, st, cfg)
	case "update":
		if e := st.External; e != nil {
			return nil, inputErr("Newt runs as %s, set up outside Packrat: Packrat doesn't update it. Take it over (pkr pangolin take-over), and Packrat updates its own", e.Unit)
		}
		if !st.Installed || !st.UpdateAvailable {
			return nil, inputErr("Newt %s is the one this Packrat installs: there's nothing to update", st.Version)
		}
		pl.steps, pl.job = m.installSteps(true), true
		pl.Notes = append(pl.Notes, "Runs as a job: downloads Newt "+sys.NewtVersion+" from GitHub (github.com/fosrl/newt), checks it against the checksum Packrat has for it, puts it in place of "+st.Version+" and restarts Newt. The tunnel is down for a few seconds.")
		pl.Pkr = "pkr pangolin update"
	case "restart":
		e := st.External
		switch {
		case !st.Connected || e == nil && !st.Installed:
			return nil, inputErr("the NAS isn't connected to Pangolin")
		case e != nil && e.Missing:
			return nil, inputErr("%s isn't on this system any more", e.Unit)
		case e != nil && !sys.OtherNewtUnit(e.Unit):
			return nil, inputErr("Packrat restarts only a service named for Newt or Pangolin: systemctl restart %s", e.Unit)
		}
		unit := st.Unit
		pl.Commands = append(pl.Commands, "systemctl restart "+unit)
		pl.do = func(ctx context.Context) error {
			_, err := m.Host.Run(ctx, "systemctl", "restart", unit)
			return err
		}
		pl.Notes = append(pl.Notes, "Newt connects again to "+hostOf(st.Endpoint)+"; the tunnel is down for a few seconds.")
		pl.Pkr = "pkr pangolin restart"
	case "disconnect":
		if !st.Connected && !st.Installed {
			return nil, inputErr("the NAS isn't connected to Pangolin")
		}
		if e := st.External; e != nil && !e.Missing {
			return nil, inputErr("Newt runs as %s, set up outside Packrat: Packrat doesn't stop or remove it. Take it over first (pkr pangolin take-over), or stop it yourself", e.Unit)
		}
		var c [][]string
		if _, err := m.Host.ModTime(sys.NewtUnitFile); err == nil {
			c = append(c, []string{"systemctl", "disable", "--now", sys.NewtUnit}, []string{"rm", "-f", sys.NewtUnitFile}, []string{"systemctl", "daemon-reload"})
		}
		c = append(c, []string{"rm", "-f", sys.NewtEnvFile}, []string{"rm", "-f", sys.PangolinKeyFile}, []string{"rm", "-f", sys.NewtBin}, []string{"rm", "-rf", sys.NewtStateDir})
		for _, x := range c {
			pl.Commands = append(pl.Commands, strings.Join(x, " "))
		}
		pl.Commands = append(pl.Commands, "- /etc/packrat/pangolin.toml")
		pl.do = func(ctx context.Context) error {
			for _, x := range c {
				if out, err := m.Host.Run(ctx, x[0], x[1:]...); err != nil {
					return fmt.Errorf("%s: %w %s", strings.Join(x, " "), err, strings.TrimSpace(string(out)))
				}
			}
			return m.Store.SavePangolin(nil)
		}
		pl.Notes = append(pl.Notes, "Stops Newt and removes it, the site's secret and the API key. Apps published through this site stop answering from the internet. The site and its resources stay in Pangolin's dashboard: delete them there if you're done with them.")
		pl.Pkr = "pkr pangolin disconnect"
	case "key":
		err = m.planKey(ctx, pl, q, st, cfg)
	case "forget-key":
		if cfg == nil || cfg.API == nil {
			return nil, inputErr("no API key is saved")
		}
		pl.Commands = append(pl.Commands, "rm -f "+sys.PangolinKeyFile, "~ /etc/packrat/pangolin.toml: no API")
		pl.do = func(ctx context.Context) error {
			if out, err := m.Host.Run(ctx, "rm", "-f", sys.PangolinKeyFile); err != nil {
				return fmt.Errorf("%w %s", err, out)
			}
			cfg.API = nil
			return m.Store.SavePangolin(cfg)
		}
		pl.Notes = append(pl.Notes, "Packrat stops showing and publishing resources; nothing changes in Pangolin. The key still works there until you delete it (Pangolin › API keys).")
		pl.Pkr = "pkr pangolin key --forget"
	case "publish", "edit", "unpublish":
		err = m.planResource(ctx, pl, q, cfg)
	default:
		return nil, inputErr("action: connect, take-over, update, restart, disconnect, key, forget-key, publish, edit or unpublish")
	}
	if err != nil {
		return nil, err
	}
	for _, s := range pl.steps {
		pl.Commands = append(pl.Commands, s.Text())
	}
	sum := sha256.Sum256([]byte(q.Action + "\n" + strings.Join(pl.Commands, "\n") + "\n" + pl.reviewState))
	pl.Revision = hex.EncodeToString(sum[:8])
	return pl, nil
}

func (m *Manager) planConnect(ctx context.Context, pl *Plan, q Request, st *Status, cfg *config.Pangolin) error {
	if !st.Supported {
		return inputErr("there's no Newt release for this system's architecture (%s)", m.Arch)
	}
	q.fromPaste()
	q.Endpoint = strings.TrimRight(strings.TrimSpace(q.Endpoint), "/")
	q.NewtID, q.Secret = strings.TrimSpace(q.NewtID), strings.TrimSpace(q.Secret)
	if !sys.PangolinEndpoint(q.Endpoint, false) {
		return inputErr("the endpoint is your Pangolin server's https address, like https://pangolin.example.com")
	}
	if !sys.PangolinValue(q.NewtID) {
		return inputErr("that isn't a Newt ID (letters and digits, from the site's page in Pangolin)")
	}
	for _, o := range append(st.Others, deref(st.External)...) {
		if o.Running && o.NewtID == q.NewtID {
			return inputErr("%s runs this site already, set up outside Packrat: a second Newt for it would fight over its tunnel. Take it over instead (pkr pangolin take-over), or stop %s first", o.Unit, o.Unit)
		}
	}
	keep := q.Secret == "" && cfg != nil && cfg.NewtID == q.NewtID
	if keep {
		b, err := m.Host.ReadFile(sys.NewtEnvFile)
		if err != nil {
			return inputErr("the saved secret can't be read: give the secret again")
		}
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "NEWT_SECRET="); ok {
				q.Secret = v
			}
		}
	}
	if !sys.PangolinValue(q.Secret) {
		return inputErr("that isn't a Newt secret (letters and digits, shown once when the site is made)")
	}
	if cfg != nil && cfg.Endpoint == q.Endpoint && cfg.NewtID == q.NewtID && keep && st.Running {
		return inputErr("the NAS is connected to that site already")
	}
	pl.Commands = append(pl.Commands, "+ "+sys.NewtEnvFile+" (root only)\n  PANGOLIN_ENDPOINT="+q.Endpoint+"\n  NEWT_ID="+q.NewtID+"\n  NEWT_SECRET=…",
		"+ /etc/packrat/pangolin.toml\n  endpoint = \""+q.Endpoint+"\"\n  newt_id = \""+q.NewtID+"\"")
	if !st.Installed || st.UpdateAvailable {
		pl.steps, pl.job = m.installSteps(false), true
		pl.Notes = append(pl.Notes, "Runs as a job: downloads Newt "+sys.NewtVersion+" from GitHub (github.com/fosrl/newt), checks it against the checksum Packrat has for it, puts it in "+sys.NewtBin+" and runs it as "+sys.NewtUnit+".")
	} else {
		pl.steps = m.serviceSteps()
	}
	pl.Notes = append(pl.Notes, "Newt connects out to "+hostOf(q.Endpoint)+" (https, then WireGuard over UDP, usually port 51820): nothing opens at home. It runs as a user of its own with no privileges and reaches only what the NAS itself can.")
	if cfg != nil && cfg.NewtID != q.NewtID {
		pl.Notes = append(pl.Notes, "This replaces the site the NAS was ("+cfg.NewtID+"): apps published through that site stop answering from the internet.")
	}
	if e := st.External; e != nil && !e.Missing {
		pl.Notes = append(pl.Notes, e.Unit+" keeps running site "+e.NewtID+" outside Packrat; Packrat shows the new site from now on.")
	}
	pl.Notes = append(pl.Notes, "Running Newt in a container as well (a Docker stack) would be a second connection for the same site: stop that one.")
	pl.Pkr = "pkr pangolin connect --endpoint " + q.Endpoint + " --newt-id " + q.NewtID
	endpoint, id, secret := q.Endpoint, q.NewtID, q.Secret
	pl.do = func(ctx context.Context) error {
		if err := m.Host.WriteFile(sys.NewtEnvFile, []byte(sys.PangolinEnv(endpoint, id, secret))); err != nil {
			return err
		}
		n := &config.Pangolin{Endpoint: endpoint, NewtID: id}
		if cfg != nil && cfg.API != nil {
			n.API = cfg.API
			if cfg.NewtID != id {
				n.API.SiteID, n.API.SiteName = 0, "" // another site: found again
			}
		}
		return m.Store.SavePangolin(n)
	}
	return nil
}

func deref(f *Found) []Found {
	if f == nil {
		return nil
	}
	return []Found{*f}
}

// planTakeOver moves the site from a Newt set up outside Packrat to
// packrat-newt.service, with the same endpoint, Newt ID and secret: the
// same site, so what it publishes stays. The other service is stopped
// and turned off at boot; its files stay, to go back.
func (m *Manager) planTakeOver(pl *Plan, st *Status, cfg *config.Pangolin) error {
	e := st.External
	if e == nil || e.Missing {
		return inputErr("no Newt set up outside Packrat runs this NAS's site")
	}
	if !e.TakeOver {
		return inputErr("Packrat can't take %s over: %s", e.Unit, e.WhyNot)
	}
	pl.Commands = append(pl.Commands, "+ "+sys.NewtEnvFile+" (root only), from "+strings.Join(e.From, ", ")+"\n  PANGOLIN_ENDPOINT="+e.Endpoint+"\n  NEWT_ID="+e.NewtID+"\n  NEWT_SECRET=…",
		"+ /etc/packrat/pangolin.toml\n  endpoint = \""+e.Endpoint+"\"\n  newt_id = \""+e.NewtID+"\"")
	if !st.Installed || st.UpdateAvailable {
		pl.steps, pl.job = m.downloadSteps(), true
		pl.Notes = append(pl.Notes, "Runs as a job: downloads Newt "+sys.NewtVersion+" from GitHub (github.com/fosrl/newt), checks it against the checksum Packrat has for it and puts it in "+sys.NewtBin+"; "+e.Unit+" keeps the tunnel up meanwhile.")
	}
	pl.steps = append(pl.steps, m.serviceSteps(
		quick("stop "+e.Unit+" and turn it off at boot", "systemctl", "disable", "--now", e.Unit),
		quick("clear its failed state, if it's left with one", sys.ClearFailed(e.Unit)...))...)
	pl.Notes = append(pl.Notes, "Packrat runs this site itself from now on, as "+sys.NewtUnit+": a user of its own with no privileges, updated with Packrat. It's the same site ("+e.NewtID+"), so what it publishes stays; the tunnel is down for a few seconds while one Newt stops and the other starts.",
		e.Unit+", "+e.Program+" and its settings stay where they are. To go back: disconnect here, then systemctl enable --now "+e.Unit+".")
	if len(e.Extra) > 0 {
		pl.Notes = append(pl.Notes, "Packrat's Newt doesn't use these settings of "+e.Unit+": "+strings.Join(e.Extra, ", ")+".")
	}
	pl.Pkr = "pkr pangolin take-over"
	endpoint, id, secret := e.Endpoint, e.NewtID, e.secret
	pl.do = func(ctx context.Context) error {
		if err := m.Host.WriteFile(sys.NewtEnvFile, []byte(sys.PangolinEnv(endpoint, id, secret))); err != nil {
			return err
		}
		n := &config.Pangolin{Endpoint: endpoint, NewtID: id}
		if cfg != nil && cfg.API != nil {
			n.API = cfg.API
		}
		return m.Store.SavePangolin(n)
	}
	return nil
}

func (m *Manager) planKey(ctx context.Context, pl *Plan, q Request, st *Status, cfg *config.Pangolin) error {
	if cfg == nil {
		return inputErr("connect the NAS to Pangolin first: the key is for its site")
	}
	q.APIURL, q.Org, q.APIKey = strings.TrimRight(strings.TrimSpace(q.APIURL), "/"), strings.TrimSpace(q.Org), strings.TrimSpace(q.APIKey)
	if !sys.PangolinEndpoint(q.APIURL, true) {
		return inputErr("the API's address is https, like https://api.example.com/v1")
	}
	if len(q.Org) > 32 || !orgID.MatchString(q.Org) {
		return inputErr("that isn't an organization ID (its dashboard address shows it: …/home/settings for home)")
	}
	if q.APIKey == "" && cfg.API != nil {
		if q.APIURL != cfg.API.URL {
			return inputErr("enter the API key again when changing the API address")
		}
		b, err := m.Host.ReadFile(sys.PangolinKeyFile)
		if err == nil {
			q.APIKey = strings.TrimSpace(string(b))
		}
	}
	if !apiKey.MatchString(q.APIKey) {
		return inputErr("that isn't a Pangolin API key (its ID, a dot, and its secret, as Pangolin shows it once)")
	}
	c := &client{http: m.HTTP, base: q.APIURL, key: q.APIKey}
	site, err := findSite(ctx, c, q.Org, cfg.NewtID)
	if err != nil {
		return inputErr("%s", err.Error())
	}
	pl.Commands = append(pl.Commands, "+ "+sys.PangolinKeyFile+" (root only)",
		fmt.Sprintf("~ /etc/packrat/pangolin.toml\n  [api]\n  url = %q\n  org = %q\n  site_id = %d", q.APIURL, q.Org, site.SiteID))
	pl.Notes = append(pl.Notes, fmt.Sprintf("The key works: this NAS is site %s (ID %d) in organization %s. Packrat lists what it publishes and can publish apps through it.", site.Name, site.SiteID, q.Org),
		"The key can do what you gave it in Pangolin; Packrat only uses it on this site's resources. It's kept root only.")
	pl.Pkr = "pkr pangolin key --api-url " + q.APIURL + " --org " + q.Org
	key := q.APIKey
	pl.do = func(ctx context.Context) error {
		if err := m.Host.WriteFile(sys.PangolinKeyFile, []byte(key+"\n")); err != nil {
			return err
		}
		cfg.API = &config.PangolinAPI{URL: q.APIURL, Org: q.Org, SiteID: site.SiteID, SiteName: site.Name}
		return m.Store.SavePangolin(cfg)
	}
	return nil
}

func (m *Manager) planResource(ctx context.Context, pl *Plan, q Request, cfg *config.Pangolin) error {
	if cfg == nil || cfg.API == nil {
		return inputErr("save a Pangolin API key first (pkr pangolin key)")
	}
	a := m.readAPI(ctx, cfg, true)
	if a.Error != "" {
		return fmt.Errorf("%s", a.Error)
	}
	c, err := m.client(cfg)
	if err != nil {
		return err
	}
	org, site := cfg.API.Org, a.SiteID
	pl.reviewState = fmt.Sprintf("%s\n%s\n%d\n%s", a.URL, org, site, cfg.NewtID)
	var r *Resource
	if q.Action != "publish" {
		for i := range a.Resources {
			if a.Resources[i].ID == q.ResourceID {
				r = &a.Resources[i]
			}
		}
		if r == nil {
			return inputErr("this site publishes no resource %d", q.ResourceID)
		}
		if !r.siteOnly {
			return inputErr("cannot confirm all targets of resource %d belong to this site. Check the targets and manage this resource in Pangolin's dashboard", r.ID)
		}
		snapshot, _ := json.Marshal(r)
		pl.reviewState += "\n" + string(snapshot) + "\n" + r.targetState
	}
	var host string
	var port int
	if q.Action != "unpublish" {
		if host, port, err = target(q.To); err != nil {
			return err
		}
		if hh := q.hostHeader(); hh != "" && !sys.Hostname(strings.ToLower(hh)) {
			return inputErr("%q isn't a name", hh)
		}
	}
	self := m.SelfPort > 0 && port == m.SelfPort && localHost(host)
	method := scheme(q.HTTPS)
	switch q.Action {
	case "publish":
		name := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(q.Name), "."))
		if !label.MatchString(name) || len(name) > 253 {
			return inputErr("the public name is a name like photos, or photos.example.com")
		}
		var dom *Domain
		sub := name
		for i, d := range a.Domains {
			if name == d.Name || strings.HasSuffix(name, "."+d.Name) {
				if dom == nil || len(d.Name) > len(dom.Name) {
					dom, sub = &a.Domains[i], strings.TrimSuffix(strings.TrimSuffix(name, d.Name), ".")
				}
			}
		}
		if dom == nil {
			if strings.Contains(name, ".") && q.Domain == "" {
				names := []string{}
				for _, d := range a.Domains {
					names = append(names, d.Name)
				}
				return inputErr("%s isn't under a domain of organization %s (%s)", name, org, strings.Join(names, ", "))
			}
			for i, d := range a.Domains {
				if (q.Domain == "" && d.OK) || d.ID == q.Domain {
					dom = &a.Domains[i]
					break
				}
			}
			if dom == nil {
				return inputErr("organization %s has no domain to put names under: add one in Pangolin › Domains", org)
			}
		}
		full := dom.Name
		if sub != "" {
			full = sub + "." + dom.Name
		}
		for _, x := range a.Resources {
			if x.Host == full {
				return inputErr("%s is published already (resource %d): edit it", full, x.ID)
			}
		}
		pl.Commands = append(pl.Commands,
			fmt.Sprintf("PUT /org/%s/resource  {name: %s, subdomain: %s, domainId: %s, mode: http}", org, full, dash(sub), dom.ID),
			fmt.Sprintf("PUT /resource/<new>/target  {siteId: %d, ip: %s, port: %d, method: %s}", site, host, port, method))
		if hh := q.hostHeader(); hh != "" {
			pl.Commands = append(pl.Commands, fmt.Sprintf("POST /resource/<new>  {tlsServerName: %s, setHostHeader: %s}", hh, hh))
		}
		if !q.signIn() {
			pl.Commands = append(pl.Commands, "POST /resource-policy/<its policy>/access-control  {sso: false}")
		}
		pl.Notes = append(pl.Notes, fmt.Sprintf("https://%s answers on your Pangolin server, with its certificate, and goes through this site's tunnel to %s://%s:%d.", full, method, host, port))
		pl.Pkr = "pkr pangolin publish " + full + " --to " + net.JoinHostPort(host, strconv.Itoa(port))
		pl.Pkr += flagsFor(q)
		pl.do = func(ctx context.Context) error {
			id, err := c.createResource(ctx, org, full, sub, dom.ID)
			if err != nil {
				return err
			}
			if err := c.createTarget(ctx, id, site, host, port, method); err != nil {
				if cleanupErr := c.deleteResource(ctx, id); cleanupErr != nil {
					return fmt.Errorf("target creation failed (%w). Could not remove new resource %d (%s) from Pangolin: %v", err, id, full, cleanupErr)
				}
				return fmt.Errorf("removed new resource %d after target creation failed: %w", id, err)
			}
			if hh := q.hostHeader(); hh != "" {
				if err := c.hostHeader(ctx, id, hh); err != nil {
					return fmt.Errorf("resource %d was made, but not its name at the proxy: %w", id, err)
				}
			}
			if !q.signIn() {
				return m.signIn(ctx, c, id, false)
			}
			return nil
		}
	case "edit":
		var t *Target
		if len(r.Targets) > 0 {
			t = &r.Targets[0]
		}
		if t == nil {
			return inputErr("resource %d has no target on this site: change it in Pangolin's dashboard", r.ID)
		}
		if r.Mode != "http" {
			return inputErr("resource %d is a %s resource: change it in Pangolin's dashboard", r.ID, r.Mode)
		}
		if q.SignIn == nil {
			q.SignIn = &r.SSO
		}
		changeSSO := *q.SignIn != r.SSO
		if t.Host != host || t.Port != port || t.Scheme != method {
			pl.Commands = append(pl.Commands, fmt.Sprintf("POST /target/%d  {ip: %s, port: %d, method: %s}", t.ID, host, port, method))
		}
		if q.HostHeader != nil {
			pl.Commands = append(pl.Commands, fmt.Sprintf("POST /resource/%d  {tlsServerName: %s, setHostHeader: %s}", r.ID, dash(q.hostHeader()), dash(q.hostHeader())))
		}
		if changeSSO {
			_, shared, err := c.policies(ctx, r.ID)
			if err != nil {
				return err
			}
			if shared != nil {
				return inputErr("%s uses the shared policy %q: change its sign-in in Pangolin's dashboard (it applies to other resources too)", r.Host, shared.Name)
			}
			policyCmd := fmt.Sprintf("POST /resource-policy/<%s's policy>/access-control  {sso: %t}", r.Host, *q.SignIn)
			if *q.SignIn {
				pl.Commands = append([]string{policyCmd}, pl.Commands...)
			} else {
				pl.Commands = append(pl.Commands, policyCmd)
			}
		}
		pl.Notes = append(pl.Notes, fmt.Sprintf("https://%s goes to %s://%s:%d.", r.Host, method, host, port))
		pl.Pkr = fmt.Sprintf("pkr pangolin edit %d --to %s", r.ID, net.JoinHostPort(host, strconv.Itoa(port))) + flagsFor(q)
		id, tid, changeT := r.ID, t.ID, t.Host != host || t.Port != port || t.Scheme != method
		pl.do = func(ctx context.Context) error {
			// Protect the new destination before routing traffic to it. Remove protection last.
			if changeSSO && *q.SignIn {
				if err := m.signIn(ctx, c, id, true); err != nil {
					return err
				}
			}
			if changeT {
				if err := c.updateTarget(ctx, tid, host, port, method); err != nil {
					return err
				}
			}
			if q.HostHeader != nil {
				if err := c.hostHeader(ctx, id, q.hostHeader()); err != nil {
					return err
				}
			}
			if changeSSO && !*q.SignIn {
				return m.signIn(ctx, c, id, false)
			}
			return nil
		}
	case "unpublish":
		pl.Commands = append(pl.Commands, fmt.Sprintf("DELETE /resource/%d", r.ID))
		pl.Notes = append(pl.Notes, "https://"+r.Host+" stops answering; the app on the NAS doesn't change.")
		pl.Pkr = fmt.Sprintf("pkr pangolin unpublish %d", r.ID)
		id := r.ID
		pl.do = func(ctx context.Context) error { return c.deleteResource(ctx, id) }
	}
	if q.Action != "unpublish" {
		if q.signIn() {
			pl.Notes = append(pl.Notes, "Pangolin's sign-in comes first: visitors sign in to Pangolin (as users or roles you allow in its dashboard) before they reach the app.")
		} else {
			pl.Notes = append(pl.Notes, "Pangolin's sign-in is off: anyone on the internet reaches the app; it must sign people in itself.")
		}
		if self && !q.signIn() {
			pl.Notes = append(pl.Notes, "This is Packrat's own web UI, with Pangolin's sign-in off: anyone can reach Packrat's sign-in page. Keep Pangolin's sign-in on, or limit it to your own addresses in Pangolin.")
		}
	}
	return nil
}

func (m *Manager) signIn(ctx context.Context, c *client, resource int, on bool) error {
	def, shared, err := c.policies(ctx, resource)
	if err != nil {
		return err
	}
	if shared != nil || def == nil {
		return fmt.Errorf("resource %d's sign-in is a shared policy: change it in Pangolin's dashboard", resource)
	}
	return c.setSignIn(ctx, def, on)
}

func flagsFor(q Request) string {
	s := ""
	if q.HTTPS {
		s += " --https"
	}
	if q.HostHeader != nil {
		s += " --host-header " + dash(q.hostHeader())
	}
	if q.SignIn != nil {
		s += " --sign-in " + map[bool]string{true: "on", false: "off"}[*q.SignIn]
	}
	return s
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// Result is a change made: a job (installing or updating Newt), or the
// state after it.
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
		return nil, fmt.Errorf("the Pangolin site changed since you reviewed this plan: %w", ErrStale)
	}
	ctx = context.WithoutCancel(ctx)
	if pl.do != nil {
		if err := pl.do(ctx); err != nil {
			return nil, err
		}
	}
	m.mu.Lock()
	m.cache = nil
	m.mu.Unlock()
	m.forget()
	if pl.job {
		if m.Jobs == nil {
			return nil, inputErr("jobs aren't available")
		}
		title := map[string]string{"connect": "Set up Newt (Pangolin)", "take-over": "Take over Newt (Pangolin)", "update": "Update Newt to " + sys.NewtVersion}[q.Action]
		j, err := m.Jobs.SubmitDiskJob(ctx, jobs.DiskJob{Task: "install-newt", Title: title, Disks: []string{"pangolin site"}, Steps: pl.steps}, user)
		if err != nil {
			return nil, err
		}
		return &Result{Job: j}, nil
	}
	if len(pl.steps) > 0 {
		if err := m.runSteps(ctx, pl.steps); err != nil {
			return nil, err
		}
	}
	st, err := m.Read(ctx)
	if err != nil {
		return nil, err
	}
	return &Result{Status: st}, nil
}
