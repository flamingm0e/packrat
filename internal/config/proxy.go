package config

import (
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/BurntSushi/toml"
)

// Proxy is proxy.toml: Network › Reverse proxy (Phase 10, owner
// 2026-12-12). Caddy serves each name on ports 80 and 443 and passes it
// on to an app; Packrat writes /etc/caddy/Caddyfile from this.
type Proxy struct {
	On     bool         `toml:"on" json:"on"`
	Routes []ProxyRoute `toml:"route" json:"routes"`
	// DNS: how Packrat proves names to Let's Encrypt with a DNS record
	// (owner, 2026-12-13): no ports need to be open. nil: not set up.
	DNS *ProxyDNS `toml:"dns,omitempty" json:"dns,omitempty"`
	// Signin: who signs people in, for the names that require it (Phase
	// 25). nil: not set up.
	Signin *ProxySignin `toml:"signin,omitempty" json:"signin,omitempty"`
}

// ProxySignin is the OpenID Connect provider and how it's used. The
// client's secret and Pocket ID's API key are in /etc/packrat/secrets.
type ProxySignin struct {
	// Provider: pocket-id, or oidc for another one.
	Provider string `toml:"provider" json:"provider"`
	Issuer   string `toml:"issuer" json:"issuer"` // https://id.example.com
	ClientID string `toml:"client_id" json:"client_id"`
	// AppClient is a phone app's own client at the provider ("": none). Its
	// ID tokens count as a sign-in on every name.
	AppClient string `toml:"app_client,omitempty" json:"app_client,omitempty"`
	// Hours a sign-in lasts: 24 to 720.
	Hours int `toml:"hours" json:"hours"`
	// Logout is the provider's sign-out page, as it says itself ("": none).
	Logout string `toml:"logout,omitempty" json:"-"`
}

// RouteSignin is who may open a name, after signing in.
type RouteSignin struct {
	// Anyone the provider lets in; otherwise these groups and people.
	Anyone bool     `toml:"anyone,omitempty" json:"anyone"`
	Groups []string `toml:"groups,omitempty" json:"groups"`
	People []string `toml:"people,omitempty" json:"people"` // email addresses
	// Tell the app who signed in: the username in Header (Remote-User),
	// with Remote-Email and Remote-Groups.
	Tell   bool   `toml:"tell,omitempty" json:"tell"`
	Header string `toml:"header,omitempty" json:"header,omitempty"`
	// Skip: paths anyone can open (/api/webhook/*).
	Skip []string `toml:"skip,omitempty" json:"skip"`
}

// ProxyDNS is the DNS provider that holds the names proved with DNS.
type ProxyDNS struct {
	// Provider: cloudflare or duckdns.
	Provider string `toml:"provider" json:"provider"`
	// SameAsDDNS: use Dynamic DNS's token (same provider) instead of a
	// token of its own (/etc/packrat/secrets/proxy-dns.token).
	SameAsDDNS bool `toml:"same_as_ddns,omitempty" json:"same_as_ddns"`
}

// ProxyRoute is one name and where it goes.
type ProxyRoute struct {
	Name string `toml:"name" json:"name"` // jellyfin.home.example.org
	// To: host:port, or https://host:port for an app that serves HTTPS
	// itself (its certificate isn't checked: apps' own are self-signed).
	To string `toml:"to" json:"to"`
	// Cert: public (Caddy gets it from Let's Encrypt, which checks the
	// name over ports 80 and 443), dns (Packrat gets it from Let's
	// Encrypt, proving the name with a DNS record) or home (Caddy's own
	// authority).
	Cert  string    `toml:"cert" json:"cert"`
	Added time.Time `toml:"added" json:"added"`
	// Signin: the name asks for a sign-in first (nil: it doesn't).
	Signin *RouteSignin `toml:"signin,omitempty" json:"signin,omitempty"`
}

// Proxy loads proxy.toml (missing: off, no names).
func (s *Store) Proxy() (*Proxy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := Proxy{Routes: []ProxyRoute{}}
	if _, err := toml.DecodeFile(s.path("proxy.toml"), &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("proxy.toml: %w", err)
	}
	if c.Routes == nil {
		c.Routes = []ProxyRoute{}
	}
	return &c, nil
}

// SaveProxy replaces proxy.toml.
func (s *Store) SaveProxy(c *Proxy) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("proxy.toml", c, 0o644, "# Network > Reverse proxy: names Caddy serves and where they go. Written by packratd.\n")
}
