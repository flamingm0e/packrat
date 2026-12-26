// Package apps is Overview › Apps (owner, 2026-12-13): tiles for the
// Docker containers the admin picks and for shortcuts to any URL, each
// with its app's icon.
//
// Nothing is added on its own: a published port isn't always a web page,
// so Candidates lists the running containers with their ports (marking
// the ones that answer HTTP) and the admin picks. Icons come from the
// dashboard-icons set and are downloaded when an app is picked, matched
// by its image name (or a homepage.icon label, or a shortcut's name);
// with no match, or no internet, the UI shows the app's initials.
//
// The tiles are Packrat's own settings (apps.toml) and change nothing on
// the system, so they work in read-only mode too, like Appearance.
package apps

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/docker"
	"packrat/internal/tz"
)

// IconBase is the dashboard-icons set (CC BY 4.0, credited in the UI and
// the guide): IconBase + "/png/SLUG.png".
const IconBase = "https://cdn.jsdelivr.net/gh/homarr-labs/dashboard-icons"

// DefaultIconDir keeps downloaded and uploaded icons.
const DefaultIconDir = "/var/lib/packrat/icons"

var (
	// ErrInput: the request can't be done as asked (400).
	ErrInput = errors.New("invalid")
	// ErrNotFound: no such app (404).
	ErrNotFound = errors.New("not found")
)

func bad(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(format, a...))
}

// Manager reads and changes apps.toml and keeps the icons.
type Manager struct {
	Store *config.Store
	// Docker reads the containers (nil: no Docker on this NAS).
	Docker func(context.Context) (*docker.Overview, error)
	// Proxy lists the reverse proxy's names (nil: none).
	Proxy func() (*config.Proxy, error)
	// IconDir is where icons are kept (default DefaultIconDir).
	IconDir string
	// IconBase is where icons are downloaded from (default IconBase).
	IconBase string
	HTTP     *http.Client
	// Probe says what answers on a published port: "http", "https" or ""
	// (nil: it connects to 127.0.0.1).
	Probe func(ctx context.Context, port int) string
	// Addrs is this NAS's names and addresses, for a reverse-proxy route
	// (nil: the host name and the interfaces' addresses; loopback always).
	Addrs func() []string
	mu    sync.Mutex
}

func (m *Manager) iconDir() string {
	if m.IconDir != "" {
		return m.IconDir
	}
	return DefaultIconDir
}

func (m *Manager) client() *http.Client {
	if m.HTTP != nil {
		return m.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second}
}

// App is one tile as the UI and pkr show it.
type App struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Group       string `json:"group"`
	// Kind: docker or shortcut.
	Kind      string `json:"kind"`
	Container string `json:"container,omitempty"`
	Stack     string `json:"stack,omitempty"`
	Port      int    `json:"port,omitempty"`
	Scheme    string `json:"scheme,omitempty"`
	URL       string `json:"url,omitempty"`
	// State (Docker apps): running, stopped, or missing (no such
	// container any more); empty when Docker couldn't be read.
	State string `json:"state,omitempty"`
	// Ports (Docker apps): the container's published TCP ports, to pick
	// another one.
	Ports []int `json:"ports,omitempty"`
	// ProxyNames: reverse-proxy names that point at its port.
	ProxyNames []string `json:"proxy_names,omitempty"`
	Icon       string   `json:"icon,omitempty"`
	// IconURL: where the UI loads the icon (empty: show the initials).
	IconURL string `json:"icon_url,omitempty"`
}

// List is GET /api/v1/apps.
type List struct {
	Apps []App `json:"apps"`
	// Docker: Docker is installed and could be read (Add from Docker).
	Docker bool `json:"docker"`
	// ProxyNames: every name the reverse proxy serves (while it's on), for
	// a shortcut to point at (owner, 2026-12-14).
	ProxyNames []string `json:"proxy_names,omitempty"`
}

// Port is one port a container publishes.
type Port struct {
	Port  int    `json:"port"`
	Proto string `json:"proto"`
	// Published as docker shows it: "8096→8096/tcp".
	Published string `json:"published"`
	// Web: http or https when the port answered as one; empty otherwise
	// (or UDP, or only on the NAS itself).
	Web string `json:"web,omitempty"`
}

// Candidate is a running container Add from Docker offers.
type Candidate struct {
	Container string `json:"container"`
	Stack     string `json:"stack"`
	Service   string `json:"service"`
	Image     string `json:"image"`
	Ports     []Port `json:"ports"`
	// Name: the name its tile would get.
	Name string `json:"name"`
	// Added: the app it already is (empty: not on Apps).
	Added string `json:"added,omitempty"`
	// IconURL: its icon when it's already downloaded (nothing is
	// downloaded just to list it).
	IconURL string `json:"icon_url,omitempty"`
}

// Candidates is GET /api/v1/apps/candidates.
type Candidates struct {
	Containers []Candidate `json:"containers"`
}

// iconURL is where the UI loads a tile's icon. An upload's carries its
// file's change time, so a replaced picture gets a new URL at once and an
// unchanged one keeps its URL (and the browser's copy) (#284).
func (m *Manager) iconURL(a config.App) string {
	switch {
	case strings.HasPrefix(a.Icon, "di:"):
		return "/api/v1/app-icons/" + strings.TrimPrefix(a.Icon, "di:") + ".png"
	case strings.HasPrefix(a.Icon, "upload:"):
		v := "0"
		if fi, err := os.Stat(m.uploadPath(a.ID, strings.TrimPrefix(a.Icon, "upload:"))); err == nil {
			v = strconv.FormatInt(fi.ModTime().UnixNano(), 36)
		}
		return "/api/v1/apps/" + a.ID + "/icon?v=" + v
	}
	return ""
}

// readDocker reads Docker, or nil when there's none (or it can't be read).
func (m *Manager) readDocker(ctx context.Context) *docker.Overview {
	if m.Docker == nil {
		return nil
	}
	ov, err := m.Docker(ctx)
	if err != nil || ov == nil || !ov.Installed || !ov.Running {
		return nil
	}
	return ov
}

type found struct {
	stack string
	c     docker.Container
}

func containersOf(ov *docker.Overview) map[string]found {
	out := map[string]found{}
	if ov == nil {
		return out
	}
	for _, s := range ov.Stacks {
		for _, c := range s.Containers {
			out[c.Name] = found{s.Name, c}
		}
	}
	return out
}

// tcpPorts lists the host TCP ports in docker's short form ("8096→8096/tcp, …").
func publishedPorts(s string) []Port {
	var out []Port
	for _, p := range strings.Split(s, ", ") {
		host, ctr, ok := strings.Cut(p, "→")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(host)
		if err != nil || n <= 0 {
			continue
		}
		_, proto, _ := strings.Cut(ctr, "/")
		if proto == "" {
			proto = "tcp"
		}
		out = append(out, Port{Port: n, Proto: proto, Published: p})
	}
	return out
}

func (m *Manager) proxyNames() map[int][]string {
	out := map[int][]string{}
	if m.Proxy == nil {
		return out
	}
	px, err := m.Proxy()
	if err != nil || px == nil || !px.On {
		return out
	}
	for _, r := range px.Routes {
		to := strings.TrimPrefix(strings.TrimPrefix(r.To, "https://"), "http://")
		host, port, err := net.SplitHostPort(to)
		if err != nil {
			continue
		}
		if !m.isNAS(host) {
			// another machine's app, or a container's own address and port
			// (not the published one): not this tile's port (#276)
			continue
		}
		if n, err := strconv.Atoi(port); err == nil {
			out[n] = append(out[n], r.Name)
		}
	}
	return out
}

// allProxyNames lists the reverse proxy's names, sorted (none while it's
// off).
func (m *Manager) allProxyNames() []string {
	if m.Proxy == nil {
		return nil
	}
	px, err := m.Proxy()
	if err != nil || px == nil || !px.On {
		return nil
	}
	var out []string
	for _, r := range px.Routes {
		out = append(out, r.Name)
	}
	slices.Sort(out)
	return out
}

// isNAS: host is this NAS: loopback, its name, or one of its addresses.
func (m *Manager) isNAS(host string) bool {
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	if m.Addrs != nil {
		return slices.Contains(m.Addrs(), host)
	}
	if h, err := os.Hostname(); err == nil && (host == h || strings.HasPrefix(h, host+".") || strings.HasPrefix(host, h+".")) {
		return true
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.String() == host {
			return true
		}
	}
	return false
}

// List reads the tiles with each Docker app's state.
func (m *Manager) List(ctx context.Context) (*List, error) {
	cfg, err := m.Store.Apps()
	if err != nil {
		return nil, err
	}
	ov := m.readDocker(ctx)
	ctrs := containersOf(ov)
	names := m.proxyNames()
	res := &List{Apps: []App{}, Docker: ov != nil, ProxyNames: m.allProxyNames()}
	for _, a := range cfg.Apps {
		v := App{ID: a.ID, Name: a.Name, Description: a.Description, Group: a.Group, Kind: "shortcut", URL: a.URL, Icon: a.Icon, IconURL: m.iconURL(a)}
		if a.Container != "" {
			v.Kind, v.Container, v.Port, v.Scheme = "docker", a.Container, a.Port, a.Scheme
			v.ProxyNames = names[a.Port]
			if ov != nil {
				f, ok := ctrs[a.Container]
				switch {
				case !ok:
					v.State = "missing"
				case f.c.State == "running":
					v.State, v.Stack = "running", f.stack
				default:
					v.State, v.Stack = "stopped", f.stack
				}
				if ok {
					for _, p := range publishedPorts(f.c.Ports) {
						if p.Proto == "tcp" && !slices.Contains(v.Ports, p.Port) {
							v.Ports = append(v.Ports, p.Port)
						}
					}
				}
			}
		}
		res.Apps = append(res.Apps, v)
	}
	return res, nil
}

// Candidates lists the running containers, their ports and which answer
// HTTP, for Add from Docker.
func (m *Manager) Candidates(ctx context.Context) (*Candidates, error) {
	if m.Docker == nil {
		return nil, bad("Docker isn't installed on this NAS")
	}
	ov, err := m.Docker(ctx)
	if err != nil {
		return nil, err
	}
	if !ov.Installed || !ov.Running {
		return nil, bad("Docker isn't running")
	}
	cfg, err := m.Store.Apps()
	if err != nil {
		return nil, err
	}
	res := &Candidates{Containers: []Candidate{}}
	type job struct{ ci, pi, port int }
	var jobs []job
	for _, s := range ov.Stacks {
		for _, c := range s.Containers {
			if c.State != "running" {
				continue
			}
			cd := Candidate{Container: c.Name, Stack: s.Name, Service: c.Service, Image: c.Image, Ports: publishedPorts(c.Ports), Name: defaultName(c)}
			if cd.Ports == nil {
				cd.Ports = []Port{} // [] in JSON, not null
			}
			for _, a := range cfg.Apps {
				if a.Container == c.Name {
					cd.Added = a.ID
					break
				}
			}
			for _, slug := range iconSlugs(c.Image, c.Service, c.Homepage["icon"]) {
				if _, err := os.Stat(filepath.Join(m.iconDir(), slug+".png")); err == nil {
					cd.IconURL = "/api/v1/app-icons/" + slug + ".png"
					break
				}
			}
			for pi, p := range cd.Ports {
				// only ports the LAN can reach (not 127.0.0.1-only) are probed
				if p.Proto == "tcp" && slices.ContainsFunc(c.Web, func(w docker.Web) bool { return w.Port == p.Port }) {
					jobs = append(jobs, job{len(res.Containers), pi, p.Port})
				}
			}
			res.Containers = append(res.Containers, cd)
		}
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 16)
	for _, j := range jobs {
		wg.Add(1)
		go func(j job) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			res.Containers[j.ci].Ports[j.pi].Web = m.probe(pctx, j.port)
		}(j)
	}
	wg.Wait()
	slices.SortStableFunc(res.Containers, func(a, b Candidate) int {
		// not yet added and with a web port first, then by name
		rank := func(c Candidate) int {
			switch {
			case c.Added != "":
				return 2
			case slices.ContainsFunc(c.Ports, func(p Port) bool { return p.Web != "" }):
				return 0
			}
			return 1
		}
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return strings.Compare(a.Container, b.Container)
	})
	return res, nil
}

func (m *Manager) probe(ctx context.Context, port int) string {
	if m.Probe != nil {
		return m.Probe(ctx, port)
	}
	return probePort(ctx, "127.0.0.1:"+strconv.Itoa(port))
}

// probePort says whether addr answers HTTP or HTTPS: a port is a web page
// only if it answers an HTTP request, in TLS or not (#278: a TLS handshake
// alone is also IMAPS, LDAPS, MQTT over TLS). TLS is tried first: HTTPS
// servers (Go's, nginx) answer a plain request with an HTTP error.
func probePort(ctx context.Context, addr string) string {
	d := net.Dialer{Timeout: 1500 * time.Millisecond}
	tctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	tc, err := (&tls.Dialer{NetDialer: &d, Config: &tls.Config{InsecureSkipVerify: true}}).DialContext(tctx, "tcp", addr) // #nosec G402: apps' own certificates are self-signed; this only asks whether HTTPS answers
	cancel()
	if err == nil {
		ok := answersHTTP(tc)
		tc.Close()
		if ok {
			return "https"
		}
		return ""
	}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return ""
	}
	defer conn.Close()
	if answersHTTP(conn) {
		return "http"
	}
	return ""
}

// answersHTTP sends a HEAD request and reads whether the reply is HTTP.
func answersHTTP(c net.Conn) bool {
	_ = c.SetDeadline(tz.Now().Add(2 * time.Second))
	if _, err := c.Write([]byte("HEAD / HTTP/1.0\r\nHost: localhost\r\n\r\n")); err != nil {
		return false
	}
	buf := make([]byte, 5)
	n, _ := io.ReadFull(c, buf)
	return n == 5 && string(buf) == "HTTP/"
}

// AddRequest is POST /api/v1/apps/add: a Docker app (Container) or a
// shortcut (URL).
type AddRequest struct {
	Container   string `json:"container,omitempty"`
	Port        int    `json:"port,omitempty"`
	Scheme      string `json:"scheme,omitempty"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Group       string `json:"group,omitempty"`
	URL         string `json:"url,omitempty"`
	// Icon: auto (default: match and download), letters (the initials), or
	// a dashboard-icons name.
	Icon string `json:"icon,omitempty"`
}

// Result is what add and set answer.
type Result struct {
	App App `json:"app"`
	// IconNote says what happened to the icon.
	IconNote string `json:"icon_note,omitempty"`
}

func checkURL(s string) (string, error) {
	s = strings.TrimSpace(s)
	u, err := neturl.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", bad("the address must be a full http:// or https:// URL, like https://ha.home.lan:8123")
	}
	return s, nil
}

func checkText(field, s string, max int) (string, error) {
	s = strings.TrimSpace(s)
	if len(s) > max || strings.ContainsAny(s, "\n\r\t") {
		return "", bad("%s: at most %d characters on one line", field, max)
	}
	return s, nil
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(s string) string {
	s = strings.Trim(slugRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "-")
	}
	return s
}

func newID(cfg config.Apps, name string) string {
	base := slugify(name)
	if base == "" {
		base = "app"
	}
	id := base
	for i := 2; slices.ContainsFunc(cfg.Apps, func(a config.App) bool { return a.ID == id }); i++ {
		id = base + "-" + strconv.Itoa(i)
	}
	return id
}

// defaultName: the homepage.name label, else the service in title case.
func defaultName(c docker.Container) string {
	if n := strings.TrimSpace(c.Homepage["name"]); n != "" {
		return n
	}
	n := c.Service
	if n == "" {
		n = c.Name
	}
	words := strings.FieldsFunc(n, func(r rune) bool { return r == '-' || r == '_' || r == '.' })
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// Add puts a tile on Overview.
func (m *Manager) Add(ctx context.Context, q AddRequest) (*Result, error) {
	var err error
	if q.Name, err = checkText("name", q.Name, 60); err != nil {
		return nil, err
	}
	if q.Description, err = checkText("description", q.Description, 120); err != nil {
		return nil, err
	}
	if q.Group, err = checkText("group", q.Group, 40); err != nil {
		return nil, err
	}
	a := config.App{Name: q.Name, Description: q.Description, Group: q.Group}
	var image, service, hpIcon string
	if q.Container != "" {
		ov := m.readDocker(ctx)
		if ov == nil {
			return nil, bad("Docker isn't installed or isn't running")
		}
		f, ok := containersOf(ov)[q.Container]
		if !ok {
			return nil, bad("no container called %s", q.Container)
		}
		ports := publishedPorts(f.c.Ports)
		if q.Port == 0 {
			for _, p := range ports {
				if p.Proto == "tcp" && slices.ContainsFunc(f.c.Web, func(w docker.Web) bool { return w.Port == p.Port }) {
					q.Port = p.Port
					break
				}
			}
		}
		if q.Port == 0 || !slices.ContainsFunc(ports, func(p Port) bool { return p.Port == q.Port && p.Proto == "tcp" }) {
			return nil, bad("%s doesn't publish TCP port %d; it publishes %s", q.Container, q.Port, orNone(f.c.Ports))
		}
		if q.Scheme == "" {
			if q.Scheme = m.probe(ctx, q.Port); q.Scheme == "" {
				q.Scheme = "http"
			}
		}
		if q.Scheme != "http" && q.Scheme != "https" {
			return nil, bad("scheme: http or https")
		}
		a.Container, a.Port, a.Scheme = q.Container, q.Port, q.Scheme
		if q.URL != "" {
			if a.URL, err = checkURL(q.URL); err != nil {
				return nil, err
			}
		}
		if a.Name == "" {
			a.Name = defaultName(f.c)
		}
		if a.Description == "" {
			a.Description, _ = checkText("description", f.c.Homepage["description"], 120)
		}
		if a.Group == "" {
			if a.Group, _ = checkText("group", f.c.Homepage["group"], 40); a.Group == "" {
				// a container outside Compose has no stack (#275)
				if a.Group = f.stack; a.Group == "" {
					a.Group = "Containers"
				}
			}
		}
		image, service, hpIcon = f.c.Image, f.c.Service, f.c.Homepage["icon"]
	} else {
		if q.URL == "" || a.Name == "" {
			return nil, bad("a shortcut needs a name and an address (or give a container)")
		}
		if a.URL, err = checkURL(q.URL); err != nil {
			return nil, err
		}
		if a.Group == "" {
			a.Group = "Shortcuts"
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.Store.Apps()
	if err != nil {
		return nil, err
	}
	if a.Container != "" {
		for _, o := range cfg.Apps {
			if o.Container == a.Container && o.Port == a.Port {
				return nil, bad("%s on port %d is already on Apps (%s)", a.Container, a.Port, o.ID)
			}
		}
	}
	a.ID = newID(cfg, a.Name)
	note := m.pickIcon(ctx, &a, q.Icon, image, service, hpIcon)
	cfg.Apps = append(cfg.Apps, a)
	if err := m.Store.SaveApps(cfg); err != nil {
		return nil, err
	}
	return &Result{App: m.view(a), IconNote: note}, nil
}

func orNone(s string) string {
	if s == "" {
		return "no ports"
	}
	return s
}

func (m *Manager) view(a config.App) App {
	v := App{ID: a.ID, Name: a.Name, Description: a.Description, Group: a.Group, Kind: "shortcut", URL: a.URL, Icon: a.Icon, IconURL: m.iconURL(a)}
	if a.Container != "" {
		v.Kind, v.Container, v.Port, v.Scheme = "docker", a.Container, a.Port, a.Scheme
	}
	return v
}

// dropUpload removes an uploaded picture the saved settings no longer use:
// only after they're saved, so a failed save keeps the icon it had (#283).
func (m *Manager) dropUpload(id, before, after string) {
	if ext, ok := strings.CutPrefix(before, "upload:"); ok && before != after {
		_ = os.Remove(m.uploadPath(id, ext))
	}
}

// pickIcon sets a.Icon from the request's icon choice and says what
// happened. A picture it replaces is removed by the caller after saving.
func (m *Manager) pickIcon(ctx context.Context, a *config.App, choice, image, service, hpIcon string) string {
	old := a.Icon
	switch choice {
	case "letters":
		a.Icon = ""
		return "Shows its initials."
	case "", "auto":
		var slugs []string
		if image != "" || service != "" || hpIcon != "" {
			slugs = iconSlugs(image, service, hpIcon)
		}
		slugs = append(slugs, nameSlugs(a.Name)...)
		var lastErr error
		for _, s := range dedupe(slugs) {
			err := m.fetchIcon(ctx, s)
			if err == nil {
				a.Icon = "di:" + s
				return "Icon: " + s + " (dashboard-icons)."
			}
			if !errors.Is(err, errNoIcon) {
				lastErr = err
				break
			}
		}
		a.Icon = ""
		if lastErr != nil {
			return "Couldn't download an icon (" + lastErr.Error() + "): shows its initials."
		}
		return "No icon matches: shows its initials."
	default:
		s := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(choice)), ".png")
		if slugify(s) != s || s == "" {
			a.Icon = old
			return "No icon called " + choice + ": kept the icon it had."
		}
		if err := m.fetchIcon(ctx, s); err != nil {
			a.Icon = old
			if errors.Is(err, errNoIcon) {
				return "dashboard-icons has no icon called " + s + ": kept the icon it had."
			}
			return "Couldn't download " + s + " (" + err.Error() + "): kept the icon it had."
		}
		a.Icon = "di:" + s
		return "Icon: " + s + " (dashboard-icons)."
	}
}

func dedupe(in []string) []string {
	var out []string
	for _, s := range in {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

// iconSlugs lists dashboard-icons names to try for a container, best
// first: its homepage.icon label, then names from its image
// ("ghcr.io/immich-app/immich-server:v1" → immich-server, immich, …), then
// its service.
func iconSlugs(image, service, hpIcon string) []string {
	var out []string
	if hp := strings.ToLower(strings.TrimSpace(hpIcon)); hp != "" && !strings.Contains(hp, "/") {
		hp = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(hp, ".png"), ".svg"), ".webp")
		if slugify(hp) == hp {
			out = append(out, hp)
		}
	}
	img := strings.ToLower(image)
	if i := strings.Index(img, "@"); i >= 0 {
		img = img[:i]
	}
	segs := strings.Split(img, "/")
	if last := segs[len(segs)-1]; strings.Contains(last, ":") {
		segs[len(segs)-1] = last[:strings.Index(last, ":")]
	}
	if len(segs) > 1 && (strings.ContainsAny(segs[0], ".:") || segs[0] == "localhost") {
		segs = segs[1:] // the registry
	}
	if n := len(segs); n > 0 && segs[n-1] != "" {
		last := segs[n-1]
		out = append(out, slugify(last))
		for _, suf := range []string{"-server", "-app", "-web", "-docker", "-ce", "-oss"} {
			if t, ok := strings.CutSuffix(last, suf); ok {
				out = append(out, slugify(t))
			}
		}
		// the owner's name only when the image is named after it
		// (immich-app/immich-server: immich), not traefik/whoami
		if org := segs[max(0, n-2)]; n > 1 && strings.HasPrefix(last, strings.TrimSuffix(org, "-app")) {
			out = append(out, slugify(strings.TrimSuffix(org, "-app")), slugify(org))
		}
		if first, _, ok := strings.Cut(last, "-"); ok {
			out = append(out, slugify(first))
		}
	}
	if service != "" {
		out = append(out, slugify(service))
	}
	return dedupe(out)
}

// nameSlugs: icons to try for a name ("Home Assistant" → home-assistant).
func nameSlugs(name string) []string {
	s := slugify(name)
	if s == "" {
		return nil
	}
	out := []string{s}
	if t := strings.ReplaceAll(s, "-", ""); t != s {
		out = append(out, t)
	}
	return out
}

var errNoIcon = errors.New("no such icon")

var pngMagic = []byte("\x89PNG\r\n\x1a\n")

// fetchIcon downloads dashboard-icons' SLUG.png once (kept in IconDir).
func (m *Manager) fetchIcon(ctx context.Context, slug string) error {
	dst := filepath.Join(m.iconDir(), slug+".png")
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	base := m.IconBase
	if base == "" {
		base = IconBase
	}
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/png/"+slug+".png", nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "packrat")
	resp, err := m.client().Do(req)
	if err != nil {
		return fmt.Errorf("no internet connection or the icon site didn't answer")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden {
		// jsDelivr answers 403 for a file that isn't in the repository
		return errNoIcon
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the icon site answered %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil {
		return fmt.Errorf("the download broke off")
	}
	if len(b) > 1<<20 || !bytes.HasPrefix(b, pngMagic) {
		return errNoIcon
	}
	return writeFile(dst, b)
}

func writeFile(dst string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".icon.*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

// SetRequest is POST /api/v1/apps/set: only the fields given change.
type SetRequest struct {
	ID          string  `json:"id"`
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	Group       *string `json:"group,omitempty"`
	// URL: a shortcut's address; for a Docker app its own address in
	// place of the port ("" goes back to the port).
	URL    *string `json:"url,omitempty"`
	Port   *int    `json:"port,omitempty"`
	Scheme *string `json:"scheme,omitempty"`
	// Icon: auto, letters, or a dashboard-icons name.
	Icon *string `json:"icon,omitempty"`
}

// Set changes a tile.
func (m *Manager) Set(ctx context.Context, q SetRequest) (*Result, error) {
	// read Docker before the lock: it can take a moment
	var ctrs map[string]found
	dockerRead := false
	if (q.Icon != nil && (*q.Icon == "auto" || *q.Icon == "")) || q.Port != nil {
		ov := m.readDocker(ctx)
		ctrs, dockerRead = containersOf(ov), ov != nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.Store.Apps()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(cfg.Apps, func(a config.App) bool { return a.ID == q.ID })
	if i < 0 {
		return nil, fmt.Errorf("%w: no app %q", ErrNotFound, q.ID)
	}
	a := cfg.Apps[i]
	if q.Name != nil {
		if a.Name, err = checkText("name", *q.Name, 60); err != nil {
			return nil, err
		}
		if a.Name == "" {
			return nil, bad("the name can't be empty")
		}
	}
	if q.Description != nil {
		if a.Description, err = checkText("description", *q.Description, 120); err != nil {
			return nil, err
		}
	}
	if q.Group != nil {
		if a.Group, err = checkText("group", *q.Group, 40); err != nil {
			return nil, err
		}
		if a.Group == "" {
			return nil, bad("the group can't be empty")
		}
	}
	if q.URL != nil {
		switch {
		case *q.URL == "" && a.Container != "":
			a.URL = ""
		case *q.URL == "":
			return nil, bad("a shortcut needs an address")
		default:
			if a.URL, err = checkURL(*q.URL); err != nil {
				return nil, err
			}
		}
	}
	if q.Port != nil || q.Scheme != nil {
		if a.Container == "" {
			return nil, bad("a shortcut has an address, not a port")
		}
		if q.Port != nil {
			if *q.Port < 1 || *q.Port > 65535 {
				return nil, bad("port: 1 to 65535")
			}
			// as Add checks (#277): a TCP port the container publishes (when
			// Docker can be read), and not another tile's
			if f, ok := ctrs[a.Container]; dockerRead && ok {
				if !slices.ContainsFunc(publishedPorts(f.c.Ports), func(p Port) bool { return p.Port == *q.Port && p.Proto == "tcp" }) {
					return nil, bad("%s doesn't publish TCP port %d; it publishes %s", a.Container, *q.Port, orNone(f.c.Ports))
				}
			}
			for _, o := range cfg.Apps {
				if o.ID != a.ID && o.Container == a.Container && o.Port == *q.Port {
					return nil, bad("%s on port %d is already on Apps (%s)", a.Container, *q.Port, o.ID)
				}
			}
			a.Port = *q.Port
		}
		if q.Scheme != nil {
			if *q.Scheme != "http" && *q.Scheme != "https" {
				return nil, bad("scheme: http or https")
			}
			a.Scheme = *q.Scheme
		}
	}
	note := ""
	if q.Icon != nil {
		var image, service, hp string
		if f, ok := ctrs[a.Container]; ok && a.Container != "" {
			image, service, hp = f.c.Image, f.c.Service, f.c.Homepage["icon"]
		}
		note = m.pickIcon(ctx, &a, *q.Icon, image, service, hp)
	}
	before := cfg.Apps[i].Icon
	cfg.Apps[i] = a
	if err := m.Store.SaveApps(cfg); err != nil {
		return nil, err
	}
	m.dropUpload(a.ID, before, a.Icon)
	return &Result{App: m.view(a), IconNote: note}, nil
}

// Remove takes a tile off Overview (the container keeps running).
func (m *Manager) Remove(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.Store.Apps()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(cfg.Apps, func(a config.App) bool { return a.ID == id })
	if i < 0 {
		return fmt.Errorf("%w: no app %q", ErrNotFound, id)
	}
	before := cfg.Apps[i].Icon
	cfg.Apps = slices.Delete(cfg.Apps, i, i+1)
	if err := m.Store.SaveApps(cfg); err != nil {
		return err
	}
	m.dropUpload(id, before, "")
	return nil
}

// Order puts the tiles in this order: every app's id, once.
func (m *Manager) Order(ids []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.Store.Apps()
	if err != nil {
		return err
	}
	if len(ids) != len(cfg.Apps) {
		return bad("give every app once (%d apps, %d given)", len(cfg.Apps), len(ids))
	}
	out := make([]config.App, 0, len(ids))
	for _, id := range ids {
		i := slices.IndexFunc(cfg.Apps, func(a config.App) bool { return a.ID == id })
		if i < 0 || slices.ContainsFunc(out, func(a config.App) bool { return a.ID == id }) {
			return bad("unknown or repeated app %q", id)
		}
		out = append(out, cfg.Apps[i])
	}
	cfg.Apps = out
	return m.Store.SaveApps(cfg)
}

// RenameGroup renames a group (to an existing name: the two merge).
func (m *Manager) RenameGroup(from, to string) error {
	to, err := checkText("group", to, 40)
	if err != nil {
		return err
	}
	if to == "" {
		return bad("the group can't be empty")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.Store.Apps()
	if err != nil {
		return err
	}
	n := 0
	for i := range cfg.Apps {
		if cfg.Apps[i].Group == from {
			cfg.Apps[i].Group = to
			n++
		}
	}
	if n == 0 {
		return fmt.Errorf("%w: no group %q", ErrNotFound, from)
	}
	return m.Store.SaveApps(cfg)
}

var uploadTypes = map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/webp": "webp", "image/gif": "gif"}

// ContentType is an icon file's type by its extension.
func ContentType(ext string) string {
	for t, e := range uploadTypes {
		if e == ext {
			return t
		}
	}
	return "application/octet-stream"
}

// uploadPath: uploads have their own folder, apart from downloaded icons,
// whose names (dashboard-icons slugs) could be "upload-…" too (#282).
func (m *Manager) uploadPath(id, ext string) string {
	return filepath.Join(m.iconDir(), "uploads", id+"."+ext)
}

// Upload sets an app's icon to a picture (PNG, JPEG, WebP or GIF, up to
// 512 KB). SVG isn't taken: it can carry scripts.
func (m *Manager) Upload(id string, b []byte) (*Result, error) {
	if len(b) == 0 || len(b) > 512<<10 {
		return nil, bad("the picture must be up to 512 KB")
	}
	ext, ok := uploadTypes[http.DetectContentType(b)]
	if !ok {
		return nil, bad("the picture must be a PNG, JPEG, WebP or GIF")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.Store.Apps()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(cfg.Apps, func(a config.App) bool { return a.ID == id })
	if i < 0 {
		return nil, fmt.Errorf("%w: no app %q", ErrNotFound, id)
	}
	a := &cfg.Apps[i]
	before := a.Icon
	// the new picture first, then the settings, then the old picture (#283)
	if err := writeFile(m.uploadPath(id, ext), b); err != nil {
		return nil, err
	}
	a.Icon = "upload:" + ext
	if err := m.Store.SaveApps(cfg); err != nil {
		if before != a.Icon {
			_ = os.Remove(m.uploadPath(id, ext))
		}
		return nil, err
	}
	m.dropUpload(id, before, a.Icon)
	return &Result{App: m.view(*a), IconNote: "Icon: the uploaded picture."}, nil
}

// UploadFile is an app's uploaded icon: its path and type.
func (m *Manager) UploadFile(id string) (string, string, error) {
	cfg, err := m.Store.Apps()
	if err != nil {
		return "", "", err
	}
	for _, a := range cfg.Apps {
		if ext, ok := strings.CutPrefix(a.Icon, "upload:"); ok && a.ID == id {
			p := m.uploadPath(id, ext)
			// uploaded by rc.7–rc.9, beside the downloaded icons: moved over
			if old := filepath.Join(m.iconDir(), "upload-"+id+"."+ext); fileMissing(p) && !fileMissing(old) {
				if os.MkdirAll(filepath.Dir(p), 0o755) == nil {
					_ = os.Rename(old, p)
				}
			}
			return p, ContentType(ext), nil
		}
	}
	return "", "", fmt.Errorf("%w: no uploaded icon for %q", ErrNotFound, id)
}

func fileMissing(p string) bool {
	_, err := os.Stat(p)
	return err != nil
}

// IconFile is a downloaded icon's path (only names already downloaded).
func (m *Manager) IconFile(slug string) (string, error) {
	if slugify(slug) != slug || slug == "" {
		return "", fmt.Errorf("%w: no icon %q", ErrNotFound, slug)
	}
	p := filepath.Join(m.iconDir(), slug+".png")
	if _, err := os.Stat(p); err != nil {
		return "", fmt.Errorf("%w: no icon %q", ErrNotFound, slug)
	}
	return p, nil
}
