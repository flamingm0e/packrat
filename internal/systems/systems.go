// Package systems links Packrat systems (owner, 2026-12-14): this NAS
// opens others through their own API, each with a token it was given when
// linking, and other systems open this one with tokens it gave out. The
// NAS you sign in to forwards a window's requests to the linked one, so
// the browser signs in once and the others only have to be reachable from
// this NAS. A link is full control or watch only, and the linked NAS
// enforces it itself.
package systems

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/tlscert"
	"packrat/internal/tz"
)

// Access levels.
const (
	Full  = "full"
	Watch = "watch"
)

// CodeTTL is how long a link code works.
const CodeTTL = 15 * time.Minute

// ErrInput is a request that doesn't check out (shown to the person).
var ErrInput = errors.New("systems")

func inputErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(format, a...))
}

// Message is the error's text without the "systems: " prefix.
func Message(err error) string { return strings.TrimPrefix(err.Error(), "systems: ") }

// ErrBadCode is a link code that's wrong, used or out of time.
var ErrBadCode = inputErr("that link code isn't right, was used already or ran out (they work once, for 15 minutes): make a new one on the other system")

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,62}$`)

// ValidName: a system's name (its host name's first label).
func ValidName(n string) bool { return nameRe.MatchString(n) }

// Manager keeps the links (both ways) and talks to linked systems.
type Manager struct {
	Store *config.Store
	// Name is this NAS's name, Fingerprint its HTTPS certificate's.
	Name        func() string
	Fingerprint string
	// About describes this NAS for the other side: its system and Packrat.
	About func() string
	// URL is packratd's own address (https://HOST:PORT): the one whose
	// certificate Fingerprint is, which another system links to (#338).
	URL string
	Now func() time.Time

	mu      sync.Mutex
	linkMu  sync.Mutex // one Link, Set or Remove at a time
	code    *pending
	state   map[string]*Status
	written map[string]time.Time    // when a peer's last use was written
	conns   map[string]*http.Client // per link and fingerprint, reused
}

// linked is the client for a linked system, reused so its connections are.
func (m *Manager) linked(l config.SystemLink) *http.Client {
	k := l.Name + "|" + l.Fingerprint
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conns == nil {
		m.conns = map[string]*http.Client{}
	}
	c := m.conns[k]
	if c == nil {
		c = client(l.Fingerprint, nil, 0)
		m.conns[k] = c
	}
	return c
}

type pending struct {
	hash    [32]byte
	expires time.Time
	cap     string
	tries   int
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// ---- link codes (on the system being linked to) ------------------------

// Code is a link code made on this NAS, shown once.
type Code struct {
	Code        string    `json:"code"`
	Expires     time.Time `json:"expires"`
	Cap         string    `json:"cap"`
	Fingerprint string    `json:"fingerprint"`
}

// CodeState is the code waiting to be used, without its text.
type CodeState struct {
	Expires time.Time `json:"expires"`
	Cap     string    `json:"cap"`
}

// MakeCode makes a one-time link code (replacing any earlier one). cap:
// the most a system linking with it gets.
func (m *Manager) MakeCode(cap string) (Code, error) {
	if cap == "" {
		cap = Full
	}
	if cap != Full && cap != Watch {
		return Code{}, inputErr("access must be full or watch")
	}
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return Code{}, err
	}
	raw := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)[:12] // 60 bits
	code := raw[:4] + "-" + raw[4:8] + "-" + raw[8:12]
	m.mu.Lock()
	defer m.mu.Unlock()
	m.code = &pending{hash: sha256.Sum256([]byte(raw)), expires: m.now().Add(CodeTTL), cap: cap}
	return Code{Code: code, Expires: m.code.expires, Cap: cap, Fingerprint: m.Fingerprint}, nil
}

// CancelCode drops the code waiting to be used.
func (m *Manager) CancelCode() {
	m.mu.Lock()
	m.code = nil
	m.mu.Unlock()
}

// PendingCode is the code waiting, if any.
func (m *Manager) PendingCode() *CodeState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.code == nil || m.now().After(m.code.expires) {
		return nil
	}
	return &CodeState{Expires: m.code.expires, Cap: m.code.cap}
}

func normCode(c string) string {
	c = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(c))
	return strings.NewReplacer("0", "O", "1", "I", "8", "B").Replace(c) // base32 has none of these
}

// checkCode (m.mu held) is true for the code waiting; five wrong tries
// end it.
func (m *Manager) checkCode(code string) (string, bool) {
	p := m.code
	if p == nil || m.now().After(p.expires) {
		m.code = nil
		return "", false
	}
	h := sha256.Sum256([]byte(normCode(code)))
	if subtle.ConstantTimeCompare(h[:], p.hash[:]) != 1 {
		if p.tries++; p.tries >= 5 {
			m.code = nil
		}
		return "", false
	}
	return p.cap, true
}

// Hello is what this NAS tells a system that has its link code, before
// the person there decides to link.
type Hello struct {
	Name    string `json:"name"`
	About   string `json:"about"`
	Cap     string `json:"cap"`
	Version int    `json:"protocol"`
}

// SayHello answers a system checking a link code (the code isn't used).
func (m *Manager) SayHello(code string) (Hello, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cap, ok := m.checkCode(code)
	if !ok {
		return Hello{}, ErrBadCode
	}
	return Hello{Name: m.Name(), About: m.about(), Cap: cap, Version: 1}, nil
}

func (m *Manager) about() string {
	if m.About != nil {
		return m.About()
	}
	return ""
}

// Joined is this NAS's answer to a system that linked to it.
type Joined struct {
	Name   string `json:"name"`
	Token  string `json:"token"`
	Access string `json:"access"`
}

func least(a, b string) string {
	if a == Watch || b == Watch {
		return Watch
	}
	return Full
}

// Join uses the link code: from (the other system's name) can open this
// NAS with the token returned, with access at most the code's.
func (m *Manager) Join(code, from, access, addr string) (Joined, error) {
	if !ValidName(from) {
		return Joined{}, inputErr("%q isn't a system name", from)
	}
	if access != Full && access != Watch {
		return Joined{}, inputErr("access must be full or watch")
	}
	m.mu.Lock()
	cap, ok := m.checkCode(code)
	if ok {
		m.code = nil // once
	}
	m.mu.Unlock()
	if !ok {
		return Joined{}, ErrBadCode
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return Joined{}, err
	}
	tok := base64.RawURLEncoding.EncodeToString(b)
	h := sha256.Sum256([]byte(tok))
	p := config.SystemPeer{Name: from, TokenHash: hex.EncodeToString(h[:]), Access: least(access, cap), Cap: cap, LinkedAt: m.now().UTC(), LastUsed: m.now().UTC(), LastAddr: addr}
	err := m.Store.UpdateSystems(func(c *config.Systems) error {
		// linking again (a new token) replaces the old link
		c.Peers = slices.DeleteFunc(c.Peers, func(x config.SystemPeer) bool { return strings.EqualFold(x.Name, from) })
		c.Peers = append(c.Peers, p)
		return nil
	})
	if err != nil {
		return Joined{}, err
	}
	return Joined{Name: m.Name(), Token: tok, Access: p.Access}, nil
}

// ---- the systems that can open this NAS ---------------------------------

// Peer is a system that can open this NAS.
type Peer struct {
	Name     string     `json:"name"`
	Access   string     `json:"access"`
	Cap      string     `json:"cap"`
	LinkedAt time.Time  `json:"linked_at"`
	LastUsed *time.Time `json:"last_used,omitempty"`
	LastAddr string     `json:"last_addr,omitempty"`
}

// Authenticate finds the peer a token belongs to, and notes its use.
func (m *Manager) Authenticate(token, addr string) (config.SystemPeer, bool) {
	if token == "" {
		return config.SystemPeer{}, false
	}
	c, err := m.Store.Systems()
	if err != nil {
		return config.SystemPeer{}, false
	}
	h := sha256.Sum256([]byte(token))
	want := hex.EncodeToString(h[:])
	for _, p := range c.Peers {
		if subtle.ConstantTimeCompare([]byte(p.TokenHash), []byte(want)) == 1 {
			m.noteUse(p.Name, addr)
			return p, true
		}
	}
	return config.SystemPeer{}, false
}

// noteUse writes a peer's last use at most every 5 minutes.
func (m *Manager) noteUse(name, addr string) {
	now := m.now().UTC()
	m.mu.Lock()
	if m.written == nil {
		m.written = map[string]time.Time{}
	}
	due := now.Sub(m.written[name]) > 5*time.Minute
	if due {
		m.written[name] = now
	}
	m.mu.Unlock()
	if !due {
		return
	}
	_ = m.Store.UpdateSystems(func(c *config.Systems) error {
		for i := range c.Peers {
			if c.Peers[i].Name == name {
				c.Peers[i].LastUsed, c.Peers[i].LastAddr = now, addr
			}
		}
		return nil
	})
}

// Peers lists the systems that can open this NAS.
func (m *Manager) Peers() ([]Peer, error) {
	c, err := m.Store.Systems()
	if err != nil {
		return nil, err
	}
	out := []Peer{}
	for _, p := range c.Peers {
		v := Peer{Name: p.Name, Access: p.Access, Cap: p.Cap, LinkedAt: p.LinkedAt, LastAddr: p.LastAddr}
		if !p.LastUsed.IsZero() {
			t := p.LastUsed
			v.LastUsed = &t
		}
		out = append(out, v)
	}
	return out, nil
}

func (m *Manager) changePeer(name string, change func(*config.SystemPeer)) error {
	found := false
	err := m.Store.UpdateSystems(func(c *config.Systems) error {
		for i := range c.Peers {
			if c.Peers[i].Name == name {
				change(&c.Peers[i])
				found = true
			}
		}
		if !found {
			return inputErr("no system named %s can open this NAS", name)
		}
		return nil
	})
	return err
}

// SetPeerCap sets the most a peer may do: watch makes it watch only now;
// full lets it ask for full control again.
func (m *Manager) SetPeerCap(name, cap string) error {
	if cap != Full && cap != Watch {
		return inputErr("access must be full or watch")
	}
	return m.changePeer(name, func(p *config.SystemPeer) {
		p.Cap = cap
		p.Access = least(p.Access, cap)
	})
}

// PeerAsks is a peer asking for other access (it changed its link): it
// gets at most its cap.
func (m *Manager) PeerAsks(name, access string) (string, error) {
	if access != Full && access != Watch {
		return "", inputErr("access must be full or watch")
	}
	got := ""
	err := m.changePeer(name, func(p *config.SystemPeer) {
		p.Access = least(access, p.Cap)
		got = p.Access
	})
	return got, err
}

// RemovePeer ends a peer's link (revoke, or it unlinked).
func (m *Manager) RemovePeer(name string) error {
	found := false
	err := m.Store.UpdateSystems(func(c *config.Systems) error {
		n := len(c.Peers)
		c.Peers = slices.DeleteFunc(c.Peers, func(p config.SystemPeer) bool { return p.Name == name })
		found = len(c.Peers) < n
		return nil
	})
	if err == nil && !found {
		return inputErr("no system named %s can open this NAS", name)
	}
	return err
}

// ---- the systems this NAS opens -------------------------------------------

// Preview is a system checked with its link code, for the person to
// confirm (its certificate's fingerprint above all).
type Preview struct {
	URL         string `json:"url"`
	Name        string `json:"name"`
	About       string `json:"about"`
	Fingerprint string `json:"fingerprint"`
	Cap         string `json:"cap"`
	How         string `json:"how"`
}

// NormURL makes host, host:port or https://host[:port] into
// https://host:port (8484 unless given).
func NormURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", inputErr("give the other system's address")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", inputErr("%q isn't an address", raw)
	}
	if u.Scheme != "https" {
		return "", inputErr("Packrat answers over https://")
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil {
		return "", inputErr("give only the address, such as https://offsite-03:8484")
	}
	host, port := u.Hostname(), u.Port()
	if port == "" {
		port = "8484"
	}
	return "https://" + net.JoinHostPort(host, port), nil
}

// CertChanged: the system answered with another certificate than the one
// pinned when it was linked.
type CertChanged struct{ Got string }

func (e *CertChanged) Error() string {
	return "its HTTPS certificate isn't the one it had when it was linked (now " + e.Got + "): if it was replaced on purpose, remove the link and link it again"
}

// client talks to another system, checking its certificate's fingerprint
// (pin; "" takes any, telling seen what it was).
func client(pin string, seen *string, timeout time.Duration) *http.Client {
	tr := &http.Transport{
		Proxy:               nil,
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		TLSClientConfig: &tls.Config{
			// No certificate authority: the fingerprint the person
			// checked when linking is what's trusted.
			InsecureSkipVerify: true, //nolint:gosec
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 {
					return errors.New("it sent no certificate")
				}
				got := tlscert.Fingerprint(cs.PeerCertificates[0].Raw)
				if seen != nil {
					*seen = got
				}
				if pin != "" && !strings.EqualFold(got, pin) {
					return &CertChanged{Got: got}
				}
				return nil
			},
		},
	}
	return &http.Client{Transport: tr, Timeout: timeout}
}

// remoteError is an error the other system answered with.
type remoteError struct {
	Status  int
	Code    string
	Message string
}

func (e *remoteError) Error() string { return e.Message }

func call(ctx context.Context, c *http.Client, method, u, token string, body, out any) error {
	return callAccess(ctx, c, method, u, token, body, out, nil)
}

// callAccess is call that also tells access what the other system says
// this link may do (its X-Packrat-Access, on answers to a link's token).
func callAccess(ctx context.Context, c *http.Client, method, u, token string, body, out any, access *string) error {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, r)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Packrat", "1")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.Do(req)
	if err != nil {
		var cc *CertChanged
		if errors.As(err, &cc) {
			return cc
		}
		return err
	}
	defer resp.Body.Close()
	if a := resp.Header.Get("X-Packrat-Access"); access != nil && (a == Full || a == Watch) {
		*access = a
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		var e struct{ Code, Message string }
		if json.Unmarshal(data, &e) == nil && e.Message != "" {
			return &remoteError{resp.StatusCode, e.Code, e.Message}
		}
		return &remoteError{Status: resp.StatusCode, Message: resp.Status}
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

// how a system is reached, from its address.
func how(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	host := p.Hostname()
	if strings.HasSuffix(host, ".ts.net") {
		return "Tailscale"
	}
	ips := []netip.Addr{}
	if a, err := netip.ParseAddr(host); err == nil {
		ips = append(ips, a)
	} else if addrs, err := net.LookupHost(host); err == nil {
		for _, s := range addrs {
			if a, err := netip.ParseAddr(s); err == nil {
				ips = append(ips, a)
			}
		}
	}
	tail := netip.MustParsePrefix("100.64.0.0/10")
	for _, a := range ips {
		a = a.Unmap()
		switch {
		case tail.Contains(a), netip.MustParsePrefix("fd7a:115c:a1e0::/48").Contains(a):
			return "Tailscale"
		case a.IsLoopback():
			return "this machine"
		case a.IsPrivate(), a.IsLinkLocalUnicast():
			return "LAN"
		}
	}
	if len(ips) > 0 {
		return "the internet"
	}
	return ""
}

// Check reaches a system with its link code, so the person can compare
// fingerprints before linking. Nothing is saved, and the code stays.
func (m *Manager) Check(ctx context.Context, rawURL, code string) (Preview, error) {
	u, err := NormURL(rawURL)
	if err != nil {
		return Preview{}, err
	}
	seen := ""
	var h Hello
	err = call(ctx, client("", &seen, 15*time.Second), "POST", u+"/api/v1/systems/hello", "", map[string]string{"code": code}, &h)
	if err != nil {
		return Preview{}, reachErr(u, err)
	}
	if seen == m.Fingerprint {
		return Preview{}, inputErr("that's this NAS: make the code on the other system")
	}
	return Preview{URL: u, Name: h.Name, About: h.About, Fingerprint: seen, Cap: h.Cap, How: how(u)}, nil
}

func reachErr(u string, err error) error {
	var re *remoteError
	if errors.As(err, &re) {
		if re.Status == http.StatusNotFound && re.Code == "not_found" {
			return inputErr("%s answered, but not as a Packrat that can link (it may need a newer Packrat)", u)
		}
		return inputErr("%s", re.Message)
	}
	var cc *CertChanged
	if errors.As(err, &cc) {
		return inputErr("%s's certificate isn't the one you checked (now %s): check again", u, cc.Got)
	}
	return inputErr("can't reach %s: %v", u, err)
}

// LinkRequest links a system checked with Check.
type LinkRequest struct {
	URL         string `json:"url"`
	Code        string `json:"code"`
	Fingerprint string `json:"fingerprint"` // the one the person checked
	Access      string `json:"access"`      // full (default) or watch
	Color       int    `json:"color,omitempty"`
	// As: link under this name, not this NAS's own (a restore, as the old NAS).
	As string `json:"-"`
}

// Link uses the link code and keeps the token the other system gives.
func (m *Manager) Link(ctx context.Context, q LinkRequest) (Link, error) {
	u, err := NormURL(q.URL)
	if err != nil {
		return Link{}, err
	}
	if q.Fingerprint == "" {
		return Link{}, inputErr("check the system first, and compare its fingerprint")
	}
	if q.Access == "" {
		q.Access = Full
	}
	if q.Access != Full && q.Access != Watch {
		return Link{}, inputErr("access must be full or watch")
	}
	if q.Color < 0 || q.Color > 6 {
		return Link{}, inputErr("color must be 1 to 6")
	}
	// one link change at a time, and nothing the other system can't undo
	// before this NAS knows it will keep the link (#319): its name, from a
	// hello that doesn't use the code, is checked against the links here
	// first.
	m.linkMu.Lock()
	defer m.linkMu.Unlock()
	cl := client(q.Fingerprint, nil, 20*time.Second)
	var h Hello
	if err := call(ctx, cl, "POST", u+"/api/v1/systems/hello", "", map[string]string{"code": q.Code}, &h); err != nil {
		return Link{}, reachErr(u, err)
	}
	c, err := m.Store.Systems()
	if err != nil {
		return Link{}, err
	}
	for _, l := range c.Links {
		switch {
		case strings.EqualFold(l.Name, h.Name) && l.URL != u:
			return Link{}, inputErr("%s is already linked at %s: remove that link first, or link it at that address", l.Name, l.URL)
		case !strings.EqualFold(l.Name, h.Name) && strings.EqualFold(l.Fingerprint, q.Fingerprint):
			return Link{}, inputErr("that system is already linked, as %s (%s)", l.Name, l.URL)
		}
	}
	as := q.As
	if as == "" {
		as = m.Name()
	}
	var j Joined
	err = call(ctx, cl, "POST", u+"/api/v1/systems/join", "", map[string]string{"code": q.Code, "name": as, "access": q.Access}, &j)
	if err != nil {
		return Link{}, reachErr(u, err)
	}
	if !ValidName(j.Name) || j.Token == "" {
		return Link{}, inputErr("%s gave an answer Packrat doesn't understand", u)
	}
	if !strings.EqualFold(j.Name, h.Name) {
		return Link{}, inputErr("%s changed its name while linking (%s, then %s): link it again", u, h.Name, j.Name)
	}
	color := q.Color
	if color == 0 {
		color = freeColor(c.Links, j.Name)
	}
	l := config.SystemLink{Name: j.Name, URL: u, Fingerprint: q.Fingerprint, Token: j.Token, Access: j.Access, Color: color, LinkedAt: m.now().UTC(), As: as}
	err = m.Store.UpdateSystems(func(c *config.Systems) error {
		c.Links = slices.DeleteFunc(c.Links, func(x config.SystemLink) bool { return strings.EqualFold(x.Name, l.Name) })
		c.Links = append(c.Links, l)
		return nil
	})
	if err != nil {
		return Link{}, err
	}
	m.poll(ctx, l)
	return m.view(l), nil
}

func freeColor(links []config.SystemLink, except string) int {
	used := map[int]bool{}
	for _, l := range links {
		if !strings.EqualFold(l.Name, except) {
			used[l.Color] = true
		}
	}
	for i := 2; i <= 6; i++ { // 1 is this NAS's
		if !used[i] {
			return i
		}
	}
	return 2 + len(links)%5
}

// Status is what this NAS last heard from a linked system.
type Status struct {
	State       string     `json:"state"` // ok, unreachable, revoked, cert_changed, unknown
	Error       string     `json:"error,omitempty"`
	LastContact *time.Time `json:"last_contact,omitempty"`
	Since       *time.Time `json:"since,omitempty"` // failing since
	Hostname    string     `json:"hostname,omitempty"`
	Version     string     `json:"version,omitempty"`
	OS          string     `json:"os,omitempty"`
	Mode        string     `json:"mode,omitempty"`
	Alerts      int        `json:"alerts"`
	How         string     `json:"how"` // LAN, Tailscale, … (from its address)
}

// Link is a linked system, as the API shows it (no token).
type Link struct {
	Name        string    `json:"name"`
	URL         string    `json:"url"`
	Fingerprint string    `json:"fingerprint"`
	Access      string    `json:"access"`
	Color       int       `json:"color"`
	LinkedAt    time.Time `json:"linked_at"`
	As          string    `json:"as,omitempty"` // this NAS's name there
	Status
}

func (m *Manager) view(l config.SystemLink) Link {
	v := Link{Name: l.Name, URL: l.URL, Fingerprint: l.Fingerprint, Access: l.Access, Color: l.Color, LinkedAt: l.LinkedAt, As: l.As, Status: Status{State: "unknown"}}
	m.mu.Lock()
	if s := m.state[l.Name]; s != nil {
		v.Status = *s
	}
	m.mu.Unlock()
	return v
}

// Links lists the systems this NAS can open, with what it last heard.
func (m *Manager) Links() ([]Link, error) {
	c, err := m.Store.Systems()
	if err != nil {
		return nil, err
	}
	out := []Link{}
	for _, l := range c.Links {
		out = append(out, m.view(l))
	}
	return out, nil
}

func (m *Manager) link(name string) (config.SystemLink, error) {
	c, err := m.Store.Systems()
	if err != nil {
		return config.SystemLink{}, err
	}
	for _, l := range c.Links {
		if l.Name == name {
			return l, nil
		}
	}
	return config.SystemLink{}, inputErr("no linked system is named %s", name)
}

// SetRequest changes a link: access (asked of the other system) or color.
type SetRequest struct {
	Name   string `json:"name"`
	Access string `json:"access,omitempty"`
	Color  int    `json:"color,omitempty"`
}

// Set changes a link. Other access is asked of the linked system, which
// grants at most what it allows.
func (m *Manager) Set(ctx context.Context, q SetRequest) (Link, error) {
	m.linkMu.Lock()
	defer m.linkMu.Unlock()
	l, err := m.link(q.Name)
	if err != nil {
		return Link{}, err
	}
	if q.Color < 0 || q.Color > 6 {
		return Link{}, inputErr("color must be 1 to 6")
	}
	if q.Access != "" && q.Access != Full && q.Access != Watch {
		return Link{}, inputErr("access must be full or watch")
	}
	// asked even when this NAS thinks it has it already: the other system
	// may have changed what it allows since (#328)
	if q.Access != "" {
		var got struct{ Access string }
		if err := call(ctx, client(l.Fingerprint, nil, 15*time.Second), "POST", l.URL+"/api/v1/systems/peer/access", l.Token, map[string]string{"access": q.Access}, &got); err != nil {
			return Link{}, reachErr(l.URL, err)
		}
		l.Access = got.Access
	}
	if q.Color != 0 {
		l.Color = q.Color
	}
	err = m.Store.UpdateSystems(func(c *config.Systems) error {
		for i := range c.Links {
			if c.Links[i].Name == l.Name {
				c.Links[i].Access, c.Links[i].Color = l.Access, l.Color
			}
		}
		return nil
	})
	return m.view(l), err
}

// Remove ends a link here and, when it answers, on the other system.
// warning says when the other system couldn't be told.
func (m *Manager) Remove(ctx context.Context, name string) (warning string, err error) {
	m.linkMu.Lock()
	defer m.linkMu.Unlock()
	l, err := m.link(name)
	if err != nil {
		return "", err
	}
	if err := call(ctx, client(l.Fingerprint, nil, 10*time.Second), "POST", l.URL+"/api/v1/systems/peer/unlink", l.Token, struct{}{}, nil); err != nil {
		var re *remoteError
		if !errors.As(err, &re) || re.Status != http.StatusUnauthorized {
			warning = fmt.Sprintf("%s couldn't be told (%v): its token stays there until you revoke it in its System › Systems", name, err)
		}
	}
	err = m.Store.UpdateSystems(func(c *config.Systems) error {
		c.Links = slices.DeleteFunc(c.Links, func(x config.SystemLink) bool { return x.Name == name })
		return nil
	})
	m.mu.Lock()
	delete(m.state, name)
	for k, c := range m.conns {
		if strings.HasPrefix(k, name+"|") {
			c.CloseIdleConnections()
			delete(m.conns, k)
		}
	}
	m.mu.Unlock()
	return warning, err
}

// ---- forwarding and watching ------------------------------------------------

// Forward sends a request on to a linked system: path is what follows
// /api/v1/systems/NAME (an /api/… path), as the user who asked.
func (m *Manager) Forward(name, user string) (http.Handler, config.SystemLink, error) {
	l, err := m.link(name)
	if err != nil {
		return nil, l, err
	}
	target, _ := url.Parse(l.URL)
	cl := m.linked(l)
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = strings.TrimPrefix(pr.In.URL.Path, "/api/v1/systems/"+name)
			pr.Out.URL.RawPath = ""
			pr.Out.Host = target.Host
			// this NAS's session is not the other's business; the browser's
			// origin was checked here (WebSockets, #327)
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Del("Origin")
			pr.Out.Header.Set("Authorization", "Bearer "+l.Token)
			pr.Out.Header.Set("X-Packrat-As", user)
		},
		Transport: cl.Transport,
		ModifyResponse: func(r *http.Response) error {
			r.Header.Del("Set-Cookie")
			// served from this NAS's origin: whatever the other system
			// answers can't run here as a page (fetch, images, downloads
			// and WebSockets are unaffected)
			r.Header.Set("Content-Security-Policy", "sandbox; default-src 'none'")
			r.Header.Set("X-Content-Type-Options", "nosniff")
			if a := r.Header.Get("X-Packrat-Access"); (a == Full || a == Watch) && a != l.Access {
				m.setAccess(l.Name, a)
			}
			if r.StatusCode == http.StatusUnauthorized {
				m.record(l, nil, &remoteError{Status: 401, Code: "link_revoked", Message: l.Name + " no longer accepts this NAS's link"})
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			m.record(l, nil, err)
			msg := fmt.Sprintf("%s isn't answering: %v", l.Name, err)
			var cc *CertChanged
			if errors.As(err, &cc) {
				msg = l.Name + ": " + cc.Error()
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": "system_unreachable", "message": msg})
		},
	}
	return rp, l, nil
}

// StillLinked: l is still linked with the same token, with at least
// access (full: full control).
func (m *Manager) StillLinked(l config.SystemLink, access string) bool {
	c, err := m.Store.Systems()
	if err != nil {
		return false
	}
	for _, x := range c.Links {
		if x.Name == l.Name && x.Token == l.Token {
			return access != Full || x.Access == Full
		}
	}
	return false
}

func (m *Manager) setAccess(name, access string) {
	_ = m.Store.UpdateSystems(func(c *config.Systems) error {
		for i := range c.Links {
			if c.Links[i].Name == name {
				c.Links[i].Access = access
			}
		}
		return nil
	})
}

// record notes a contact (s) or a failure (err) for the link l, unless l
// was removed or replaced meanwhile: a late answer to an old link must not
// bring it back (#329).
func (m *Manager) record(l config.SystemLink, s *Status, err error) {
	if !m.StillLinked(l, "") {
		return
	}
	name := l.Name
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state == nil {
		m.state = map[string]*Status{}
	}
	old := m.state[name]
	now := m.now().UTC()
	if err == nil && s != nil {
		s.State, s.LastContact = "ok", &now
		m.state[name] = s
		return
	}
	n := Status{State: "unreachable", Error: err.Error()}
	if old != nil {
		n.LastContact, n.Hostname, n.Version, n.OS, n.Mode, n.Since, n.How = old.LastContact, old.Hostname, old.Version, old.OS, old.Mode, old.Since, old.How
	}
	if n.Since == nil {
		n.Since = &now
	}
	var re *remoteError
	var cc *CertChanged
	switch {
	case errors.As(err, &cc):
		n.State = "cert_changed"
	case errors.As(err, &re) && re.Status == http.StatusUnauthorized:
		n.State, n.Error = "revoked", name+" no longer accepts this NAS's link (it was revoked there)"
	}
	m.state[name] = &n
}

// poll asks one linked system how it is.
func (m *Manager) poll(ctx context.Context, l config.SystemLink) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cl := m.linked(l)
	var st struct {
		Hostname string `json:"hostname"`
		Version  string `json:"version"`
		Mode     string `json:"mode"`
		Platform struct {
			PrettyName string `json:"pretty_name"`
		} `json:"platform"`
	}
	access := ""
	if err := callAccess(ctx, cl, "GET", l.URL+"/api/v1/status", l.Token, nil, &st, &access); err != nil {
		m.record(l, nil, err)
		return
	}
	// what the other system allows now, even with no window open (#328)
	if access != "" && access != l.Access && m.StillLinked(l, "") {
		m.setAccess(l.Name, access)
	}
	var al struct {
		Open []struct {
			Dismissed *time.Time `json:"dismissed"`
		} `json:"open"`
	}
	n := 0
	if call(ctx, cl, "GET", l.URL+"/api/v1/notifications", l.Token, nil, &al) == nil {
		for _, a := range al.Open {
			if a.Dismissed == nil {
				n++
			}
		}
	}
	m.record(l, &Status{Hostname: st.Hostname, Version: st.Version, OS: st.Platform.PrettyName, Mode: st.Mode, Alerts: n, How: how(l.URL)}, nil)
}

// CheckNow asks every linked system how it is, at once.
func (m *Manager) CheckNow(ctx context.Context) {
	c, err := m.Store.Systems()
	if err != nil {
		return
	}
	var wg sync.WaitGroup
	for _, l := range c.Links {
		wg.Add(1)
		go func() { defer wg.Done(); m.poll(ctx, l) }()
	}
	wg.Wait()
}

// Run asks every linked system how it is, every 30 seconds.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		if c, err := m.Store.Systems(); err == nil {
			var wg sync.WaitGroup
			for _, l := range c.Links {
				wg.Add(1)
				go func() { defer wg.Done(); m.poll(ctx, l) }()
			}
			wg.Wait()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Condition is an alert to raise: a linked system failing for 10 minutes.
type Condition struct{ Key, Title, Detail string }

// Conditions are the linked systems that have failed for 10 minutes.
func (m *Manager) Conditions() []Condition {
	linked := map[string]bool{}
	if c, err := m.Store.Systems(); err == nil {
		for _, l := range c.Links {
			linked[l.Name] = true
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Condition
	for name, s := range m.state {
		if !linked[name] || s.State == "ok" || s.Since == nil || m.now().Sub(*s.Since) < 10*time.Minute {
			continue
		}
		title := name + " isn't answering"
		switch s.State {
		case "revoked":
			title = name + " no longer accepts this NAS's link"
		case "cert_changed":
			title = name + "'s certificate changed"
		}
		out = append(out, Condition{Key: "system_unreachable:" + name, Title: title, Detail: s.Error})
	}
	return out
}
