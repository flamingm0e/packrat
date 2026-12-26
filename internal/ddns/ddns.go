// Package ddns is Network › Remote access's dynamic DNS (Phase 10,
// owner 2026-12-12; design NetworkWireGuard.dc.html): Packrat keeps a
// name pointing at the home's public IPv4 address. It checks every 5
// minutes and updates the name when the address changes (and once a
// day), with DuckDNS, Cloudflare or any provider's update URL. Nothing
// is installed: packratd makes the requests itself.
package ddns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/dnsapi"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// ErrInput is a request that can't be done as asked.
var ErrInput = errors.New("invalid request")

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// TokenFile holds the token (or the whole update URL), root only.
const TokenFile = sys.SecretsDir + "/ddns.token"

// IPURL tells a client its public address ("ip=203.0.113.48").
const IPURL = "https://1.1.1.1/cdn-cgi/trace"

// Interval is how often the address is checked; Refresh how often the
// name is updated even when it didn't change.
const (
	Interval = 5 * time.Minute
	Refresh  = 24 * time.Hour
)

// Doer makes HTTP requests (tests answer them).
type Doer = dnsapi.Doer

// Files writes and reads the token.
type Files interface {
	WriteFile(path string, data []byte) error
	ReadFile(path string) ([]byte, error)
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// KV keeps the last check (the job database's key-value table).
type KV interface {
	Value(k string) (string, error)
	SetValue(k, v string) error
}

// Manager reads and changes dynamic DNS, and keeps the name up to date.
type Manager struct {
	Store    *config.Store
	Files    Files
	HTTP     Doer
	KV       KV
	Managing func() bool
	Now      func() time.Time
	mu       sync.Mutex
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// State is the last check.
type State struct {
	IP      string    `json:"ip,omitempty"`      // the public address the name points at
	Checked time.Time `json:"checked,omitempty"` // last check
	Updated time.Time `json:"updated,omitempty"` // last update sent to the provider
	Changed time.Time `json:"changed,omitempty"` // when the address last changed
	Error   string    `json:"error,omitempty"`   // the last check or update failed: why
}

const stateKey = "ddns_state"

func (m *Manager) state() State {
	var s State
	if m.KV != nil {
		if v, err := m.KV.Value(stateKey); err == nil && v != "" {
			json.Unmarshal([]byte(v), &s) //nolint:errcheck
		}
	}
	return s
}

func (m *Manager) setState(s State) {
	if m.KV != nil {
		b, _ := json.Marshal(s)
		m.KV.SetValue(stateKey, string(b)) //nolint:errcheck
	}
}

// View is GET /api/v1/ddns.
type View struct {
	On       bool   `json:"on"`
	Provider string `json:"provider,omitempty"`
	Name     string `json:"name,omitempty"`
	State
	Managing bool `json:"managing"`
}

// Read is the setting and the last check. Read-only mode too.
func (m *Manager) Read() (*View, error) {
	c, err := m.Store.DDNS()
	if err != nil {
		return nil, err
	}
	v := &View{On: c != nil, State: m.state(), Managing: m.Managing == nil || m.Managing()}
	if c != nil {
		v.Provider, v.Name = c.Provider, c.Name
	}
	return v, nil
}

// Name is the configured name ("" when off): WireGuard's endpoint.
func (m *Manager) Name() string {
	if c, err := m.Store.DDNS(); err == nil && c != nil {
		return c.Name
	}
	return ""
}

// Request sets dynamic DNS up or changes it.
type Request struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
	// Token: DuckDNS's token, or a Cloudflare API token (DNS edit on the
	// zone); URL: an update URL with {ip} where the address goes. Kept
	// root only, never shown again; left out, the saved one stays.
	Token string `json:"token,omitempty"`
	URL   string `json:"url,omitempty"`
}

var hostRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// Set saves the setting (and the token) and updates the name now.
func (m *Manager) Set(ctx context.Context, q Request) (*View, error) {
	q.Name = strings.ToLower(strings.TrimSpace(q.Name))
	if !hostRe.MatchString(q.Name) {
		return nil, inputErr("the name is a host name, like home.duckdns.org")
	}
	secret := ""
	switch q.Provider {
	case "duckdns":
		if !strings.HasSuffix(q.Name, ".duckdns.org") || strings.Count(q.Name, ".") != 2 {
			return nil, inputErr("a DuckDNS name is <name>.duckdns.org")
		}
		secret = strings.TrimSpace(q.Token)
	case "cloudflare":
		secret = strings.TrimSpace(q.Token)
	case "url":
		u, err := url.Parse(strings.TrimSpace(q.URL))
		if q.URL != "" && (err != nil || u.Scheme != "https" || u.Host == "" || !strings.Contains(q.URL, "{ip}")) {
			return nil, inputErr("the update URL is https and has {ip} where the address goes")
		}
		secret = strings.TrimSpace(q.URL)
	default:
		return nil, inputErr("provider: duckdns, cloudflare or url")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	old, err := m.Store.DDNS()
	if err != nil {
		return nil, err
	}
	if secret == "" && (old == nil || old.Provider != q.Provider) {
		return nil, inputErr("give the %s", map[string]string{"duckdns": "DuckDNS token", "cloudflare": "Cloudflare API token", "url": "update URL"}[q.Provider])
	}
	if strings.ContainsAny(secret, " \t\r\n") {
		return nil, inputErr("the token is one word")
	}
	// Clear the old provider first on a switch. Even a process crash
	// between file writes must not pair one provider with another's token.
	var previous []byte
	if secret != "" && old != nil {
		previous, err = m.Files.ReadFile(TokenFile)
		if err != nil && !sys.IsNotExist(err) {
			return nil, err
		}
		if old.Provider != q.Provider {
			if err = m.Store.SaveDDNS(nil); err != nil {
				return nil, err
			}
		}
	}
	if secret != "" {
		if err := m.Files.WriteFile(TokenFile, []byte(secret+"\n")); err != nil {
			if old != nil && old.Provider != q.Provider {
				return nil, errors.Join(err, m.Store.SaveDDNS(old))
			}
			return nil, err
		}
	}
	if err := m.Store.SaveDDNS(&config.DDNS{Provider: q.Provider, Name: q.Name}); err != nil {
		if secret == "" {
			return nil, err
		}
		if previous != nil {
			if restore := m.Files.WriteFile(TokenFile, previous); restore != nil {
				return nil, errors.Join(err, restore)
			}
		} else if _, restore := m.Files.Run(context.WithoutCancel(ctx), "rm", "-f", TokenFile); restore != nil {
			return nil, errors.Join(err, restore)
		}
		return nil, errors.Join(err, m.Store.SaveDDNS(old))
	}
	m.setState(State{})
	m.checkLocked(ctx, true)
	return m.Read()
}

// Off turns dynamic DNS off and removes the token (the name keeps its
// last address at the provider).
func (m *Manager) Off(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.Files.Run(ctx, "rm", "-f", TokenFile); err != nil {
		return err
	}
	m.setState(State{})
	return m.Store.SaveDDNS(nil)
}

// Check looks up the public address and updates the name when it changed
// (or force, or a day passed, or the last attempt failed). Only in
// managing mode.
func (m *Manager) Check(ctx context.Context, force bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.checkLocked(ctx, force)
}

func (m *Manager) checkLocked(ctx context.Context, force bool) {
	c, err := m.Store.DDNS()
	if err != nil || c == nil || (m.Managing != nil && !m.Managing()) {
		return
	}
	s := m.state()
	now := m.now().UTC()
	s.Checked = now
	ip, err := m.publicIP(ctx)
	if err != nil {
		s.Error = "couldn't find the public address: " + err.Error()
		m.setState(s)
		return
	}
	if ip != s.IP || force || s.Error != "" || now.Sub(s.Updated) > Refresh {
		secret, err := m.Files.ReadFile(TokenFile)
		if err == nil {
			err = m.update(ctx, c, strings.TrimSpace(string(secret)), ip)
		}
		if err != nil {
			s.Error = err.Error()
			m.setState(s)
			return
		}
		if ip != s.IP {
			s.Changed = now
		}
		s.IP, s.Updated, s.Error = ip, now, ""
	}
	m.setState(s)
}

// Run checks every Interval until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(Interval)
	defer t.Stop()
	for {
		m.Check(ctx, false)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (m *Manager) get(ctx context.Context, method, u, token string, body any) ([]byte, int, error) {
	return dnsapi.Get(ctx, m.HTTP, "packrat-ddns", method, u, token, body)
}

// publicIP asks IPURL for this network's public IPv4 address.
func (m *Manager) publicIP(ctx context.Context) (string, error) {
	b, code, err := m.get(ctx, http.MethodGet, IPURL, "", nil)
	if err != nil {
		return "", err
	}
	if code != http.StatusOK {
		return "", fmt.Errorf("%s answered %d", IPURL, code)
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "ip="); ok {
			if a, err := netip.ParseAddr(strings.TrimSpace(v)); err == nil && a.Is4() {
				return a.String(), nil
			}
		}
	}
	return "", errors.New("no IPv4 address in the answer")
}

func (m *Manager) update(ctx context.Context, c *config.DDNS, secret, ip string) error {
	switch c.Provider {
	case "duckdns":
		return dnsapi.DuckDNS(ctx, m.HTTP, "packrat-ddns", strings.TrimSuffix(c.Name, ".duckdns.org"), secret, "ip="+ip)
	case "url":
		u := strings.ReplaceAll(secret, "{ip}", ip)
		_, code, err := m.get(ctx, http.MethodGet, u, "", nil)
		if err != nil {
			return fmt.Errorf("the update URL: %s", dnsapi.Redact(dnsapi.Redact(err.Error(), u), secret))
		}
		if code < 200 || code > 299 {
			return fmt.Errorf("the update URL answered %d", code)
		}
		return nil
	case "cloudflare":
		return m.cloudflare(ctx, c.Name, secret, ip)
	}
	return fmt.Errorf("unknown provider %q", c.Provider)
}

// cloudflare finds the name's zone (the longest suffix Cloudflare has),
// then its A record, and sets it to ip (or makes one).
func (m *Manager) cloudflare(ctx context.Context, name, token, ip string) error {
	cf := dnsapi.Cloudflare{HTTP: m.HTTP, Token: token, Agent: "packrat-ddns"}
	zone, err := cf.Zone(ctx, name)
	if err != nil {
		return err
	}
	recs, err := cf.Records(ctx, zone, "A", name)
	if err != nil {
		return err
	}
	if len(recs) == 0 {
		_, err = cf.Create(ctx, zone, map[string]any{"type": "A", "name": name, "content": ip, "ttl": 1, "proxied": false})
		return err
	}
	if recs[0].Content == ip {
		return nil
	}
	return cf.Patch(ctx, zone, recs[0].ID, map[string]any{"content": ip})
}
