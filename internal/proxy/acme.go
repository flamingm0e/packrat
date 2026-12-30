package proxy

// Names proved with DNS (owner, 2026-12-13): packratd gets their
// certificates from Let's Encrypt itself, with golang.org/x/crypto/acme,
// proving each name with a TXT record at the DNS provider (Cloudflare or
// DuckDNS), so no port needs to be open to the internet. Caddy, from the
// distribution and without DNS plugins, serves the certificate from a
// file (CaddyCertFile). Packrat renews it 30 days before it runs out.

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/acme"

	"packrat/internal/config"
	"packrat/internal/dnsapi"
	"packrat/internal/notify"
	"packrat/internal/steps"
	"packrat/internal/sys"
)

// LetsEncrypt is Let's Encrypt's ACME directory.
const LetsEncrypt = "https://acme-v02.api.letsencrypt.org/directory"

// The schedule: a certificate is renewed when RenewBefore is left; a
// failed attempt is tried again after RetryAfter; Check is how often
// packratd looks.
const (
	RenewBefore = 30 * 24 * time.Hour
	RetryAfter  = time.Hour
	CheckEvery  = time.Hour
)

const agent = "packrat-proxy"

// KV keeps each name's last attempt (the job database's key-value table).
type KV interface {
	Value(k string) (string, error)
	SetValue(k, v string) error
}

// CertState is a name's last attempt at a certificate.
type CertState struct {
	Tried time.Time `json:"tried,omitempty"`
	Error string    `json:"error,omitempty"`
	// Unserved: the certificate is in its file but Caddy hasn't loaded it
	// yet (the Caddyfile or the reload failed): Packrat tries again,
	// without ordering another certificate (#297).
	Unserved bool `json:"unserved,omitempty"`
}

// cleanupKey keeps the TXT records Packrat couldn't remove (#300).
const cleanupKey = "proxy_dns_cleanup"

// CleanupTries is how many times (hourly) Packrat tries to remove a TXT
// record before leaving it to you.
const CleanupTries = 24

func (m *Manager) cleanups() []dnsapi.Cleanup {
	var out []dnsapi.Cleanup
	if m.KV != nil {
		if v, err := m.KV.Value(cleanupKey); err == nil && v != "" {
			json.Unmarshal([]byte(v), &out) //nolint:errcheck
		}
	}
	return out
}

func (m *Manager) setCleanups(cs []dnsapi.Cleanup) {
	if m.KV != nil {
		b, _ := json.Marshal(cs)
		if len(cs) == 0 {
			b = nil
		}
		m.KV.SetValue(cleanupKey, string(b)) //nolint:errcheck
	}
}

// retryCleanups tries again to remove the TXT records left behind, with
// the provider's token as it is now.
func (m *Manager) retryCleanups(ctx context.Context, c *config.Proxy, token string) {
	var keep []dnsapi.Cleanup
	for _, cl := range m.cleanups() {
		if cl.Tries >= CleanupTries {
			keep = append(keep, cl)
			continue
		}
		if c.DNS == nil || c.DNS.Provider != cl.Provider || token == "" || cl.Remove(ctx, m.HTTP, agent, token) != nil {
			cl.Tries++
			keep = append(keep, cl)
		}
	}
	m.setCleanups(keep)
}

func stateKey(name string) string { return "proxy_cert:" + name }

func (m *Manager) certState(name string) CertState {
	var s CertState
	if m.KV != nil {
		if v, err := m.KV.Value(stateKey(name)); err == nil && v != "" {
			json.Unmarshal([]byte(v), &s) //nolint:errcheck
		}
	}
	return s
}

func (m *Manager) setCertState(name string, s CertState) {
	if m.KV != nil {
		b, _ := json.Marshal(s)
		m.KV.SetValue(stateKey(name), string(b)) //nolint:errcheck
	}
}

// fileCert reads the certificate Packrat got for a name (nil: none).
func (m *Manager) fileCert(name string) *x509.Certificate {
	b, err := m.Host.ReadFile(sys.CaddyCertFile(name))
	if err != nil {
		return nil
	}
	for {
		var blk *pem.Block
		blk, b = pem.Decode(b)
		if blk == nil {
			return nil
		}
		if blk.Type == "CERTIFICATE" {
			c, err := x509.ParseCertificate(blk.Bytes)
			if err != nil {
				return nil
			}
			return c
		}
	}
}

// haveCert reports whether a name proved with DNS has its certificate
// file, so the Caddyfile may serve it.
func (m *Manager) haveCert(name string) bool { return m.fileCert(name) != nil }

// DNSRequest sets up (or turns off: Provider "") the DNS provider that
// proves names.
type DNSRequest struct {
	Provider string `json:"provider"`
	// Token: a Cloudflare API token (Zone · DNS · Edit) or the DuckDNS
	// token. Kept root only, never shown again; left out, the saved one
	// stays.
	Token string `json:"token,omitempty"`
	// SameAsDDNS: use Dynamic DNS's token (it must use the same provider).
	SameAsDDNS bool `json:"same_as_ddns,omitempty"`
}

// ddnsToken is Dynamic DNS's token when it uses provider.
func (m *Manager) ddnsToken(provider string) (string, error) {
	d, err := m.Store.DDNS()
	if err != nil {
		return "", err
	}
	if d == nil || d.Provider != provider {
		return "", inputErr("Dynamic DNS doesn't use %s: give the reverse proxy a token of its own", providerName(provider))
	}
	b, err := m.Host.ReadFile(sys.SecretsDir + "/ddns.token")
	if err != nil {
		return "", fmt.Errorf("Dynamic DNS's token: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

func providerName(p string) string {
	return map[string]string{"cloudflare": "Cloudflare", "duckdns": "DuckDNS"}[p]
}

// dnsToken is the token that proves names.
func (m *Manager) dnsToken(c *config.Proxy) (string, error) {
	if c.DNS == nil {
		return "", inputErr("set up the DNS provider first")
	}
	if c.DNS.SameAsDDNS {
		return m.ddnsToken(c.DNS.Provider)
	}
	b, err := m.Host.ReadFile(sys.ProxyDNSToken)
	if err != nil {
		return "", fmt.Errorf("the DNS provider's token: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

// SetDNS saves the DNS provider (and its token), after checking a
// Cloudflare token works. The settings and the token change together:
// a failed save puts the pair back as it was, and the renewer reads them
// under the same lock (#301).
func (m *Manager) SetDNS(ctx context.Context, q DNSRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.Store.Proxy()
	if err != nil {
		return err
	}
	if q.Provider == "" {
		if slices.ContainsFunc(c.Routes, func(r config.ProxyRoute) bool { return r.Cert == "dns" }) {
			return inputErr("names are proved with DNS: remove them (or give them another certificate) first")
		}
		// the settings first: a token left behind proves nothing
		c.DNS = nil
		if err := m.Store.SaveProxy(c); err != nil {
			return err
		}
		if _, err := m.Host.Run(ctx, "rm", "-f", sys.ProxyDNSToken); err != nil {
			return fmt.Errorf("turned off, but removing the token failed: %w", err)
		}
		return nil
	}
	if q.Provider != "cloudflare" && q.Provider != "duckdns" {
		return inputErr("provider: cloudflare or duckdns")
	}
	token := strings.TrimSpace(q.Token)
	switch {
	case q.SameAsDDNS:
		if token, err = m.ddnsToken(q.Provider); err != nil {
			return err
		}
	case token == "":
		if c.DNS == nil || c.DNS.Provider != q.Provider || c.DNS.SameAsDDNS {
			return inputErr("give the %s token", providerName(q.Provider))
		}
		if token, err = m.dnsToken(c); err != nil {
			return err
		}
	}
	if strings.ContainsAny(token, " \t\r\n") {
		return inputErr("the token is one word")
	}
	if names := m.wrongProvider(c.Routes, q.Provider); names != "" {
		return inputErr("DuckDNS only holds names under duckdns.org: %s", names)
	}
	if q.Provider == "cloudflare" {
		if err := (dnsapi.Cloudflare{HTTP: m.HTTP, Token: token, Agent: agent}).Verify(ctx); err != nil {
			return inputErr("checking the token: %s", err)
		}
	}
	wrote, hadPrev := false, false
	var previous []byte
	if !q.SameAsDDNS && strings.TrimSpace(q.Token) != "" {
		previous, err = m.Host.ReadFile(sys.ProxyDNSToken)
		if err != nil && !sys.IsNotExist(err) {
			return err
		}
		hadPrev = err == nil
		if err := m.Host.WriteFile(sys.ProxyDNSToken, []byte(token+"\n")); err != nil {
			return err
		}
		wrote = true
	}
	c.DNS = &config.ProxyDNS{Provider: q.Provider, SameAsDDNS: q.SameAsDDNS}
	if err := m.Store.SaveProxy(c); err != nil {
		if wrote {
			var restore error
			if hadPrev {
				restore = m.Host.WriteFile(sys.ProxyDNSToken, previous)
			} else {
				_, restore = m.Host.Run(context.WithoutCancel(ctx), "rm", "-f", sys.ProxyDNSToken)
			}
			return errors.Join(err, restore)
		}
		return err
	}
	if q.SameAsDDNS { // its own token isn't used any more
		m.Host.Run(ctx, "rm", "-f", sys.ProxyDNSToken) //nolint:errcheck
	}
	m.Kick("")
	return nil
}

// wrongProvider lists the names proved with DNS that provider can't hold.
func (m *Manager) wrongProvider(rs []config.ProxyRoute, provider string) string {
	var bad []string
	for _, r := range rs {
		if r.Cert == "dns" && provider == "duckdns" && dnsapi.DuckDNSSub(r.Name) == "" {
			bad = append(bad, r.Name)
		}
	}
	return strings.Join(bad, ", ")
}

// Kick asks the renewer to look now: at one name, even if it failed
// lately ("": every name that is due). Requests gather until the renewer
// takes them: none is dropped (#302).
func (m *Manager) Kick(name string) {
	m.stateMu.Lock()
	if m.wanted == nil {
		m.wanted = map[string]bool{}
	}
	m.wanted[name] = true
	m.stateMu.Unlock()
	m.wakeOnce.Do(func() { m.wake = make(chan struct{}, 1) })
	select {
	case m.wake <- struct{}{}:
	default: // a wake-up is pending already: it takes this one too
	}
}

// takeWanted is the names asked for since the last look.
func (m *Manager) takeWanted() []string {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	out := make([]string, 0, len(m.wanted))
	for n := range m.wanted {
		out = append(out, n)
	}
	m.wanted = nil
	slices.Sort(out)
	return out
}

// Conditions are the alerts: a name proved with DNS whose last attempt
// failed while it has no certificate, or less than 14 days left.
func (m *Manager) Conditions() map[string]notify.Condition {
	c, err := m.Store.Proxy()
	if err != nil {
		return nil
	}
	out := map[string]notify.Condition{}
	for _, r := range c.Routes {
		if r.Cert != "dns" {
			continue
		}
		s := m.certState(r.Name)
		if s.Error == "" {
			continue
		}
		if fc := m.fileCert(r.Name); fc != nil && fc.NotAfter.Sub(m.now()) > 14*24*time.Hour && !s.Unserved {
			continue
		}
		out["proxy_cert_failed:"+r.Name] = notify.Condition{Event: "proxy_cert_failed", Title: "No certificate for " + r.Name, Detail: s.Error, Link: "/network?show=px"}
	}
	return out
}

// Retry asks for a name's certificate now (a name proved with DNS).
func (m *Manager) Retry(name string) error {
	c, err := m.Store.Proxy()
	if err != nil {
		return err
	}
	name = strings.ToLower(name)
	if !slices.ContainsFunc(c.Routes, func(r config.ProxyRoute) bool { return r.Name == name && r.Cert == "dns" }) {
		return inputErr("there is no name %q proved with DNS", name)
	}
	m.setIssuing(name, true) // shows at once; the renewer takes it from here
	m.Kick(name)
	return nil
}

// Run renews certificates every CheckEvery (and when kicked) until ctx
// ends. Only in managing mode.
func (m *Manager) Run(ctx context.Context) {
	m.wakeOnce.Do(func() { m.wake = make(chan struct{}, 1) })
	t := time.NewTicker(CheckEvery)
	defer t.Stop()
	for {
		m.Renew(ctx, m.takeWanted()...)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-m.wake:
		}
	}
}

// due says whether a name proved with DNS needs a certificate now.
func (m *Manager) due(name string, force bool) bool {
	if c := m.fileCert(name); c != nil && c.NotAfter.Sub(m.now()) > RenewBefore {
		return false
	}
	s := m.certState(name)
	return force || s.Error == "" || m.now().Sub(s.Tried) >= RetryAfter
}

// snapshot reads the settings and the provider's token together, under
// the lock SetDNS changes them under (#301).
func (m *Manager) snapshot() (*config.Proxy, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.Store.Proxy()
	if err != nil || c.DNS == nil {
		return c, "", err
	}
	tok, err := m.dnsToken(c)
	return c, tok, err
}

// Renew gets the certificates that are due (and the named ones, even if
// they failed lately), one at a time, then has Caddy load the new ones.
func (m *Manager) Renew(ctx context.Context, force ...string) {
	if m.Managing != nil && !m.Managing() {
		for _, f := range force {
			m.setIssuing(f, false)
		}
		return
	}
	m.certMu.Lock()
	defer m.certMu.Unlock()
	for _, f := range force {
		defer m.setIssuing(f, false) // Retry marked it, due or not
	}
	c, token, tokErr := m.snapshot()
	if c == nil {
		return
	}
	m.retryCleanups(ctx, c, token)
	for _, r := range c.Routes {
		if r.Cert != "dns" || !m.due(r.Name, slices.Contains(force, r.Name)) {
			continue
		}
		m.setIssuing(r.Name, true)
		var cert []byte
		err := tokErr
		if err == nil {
			cert, err = m.issue(ctx, c, token, r.Name)
		}
		m.setIssuing(r.Name, false)
		m.publish(r, cert, err)
	}
	m.serve(ctx)
	m.refreshSignin(ctx)
}

// publish writes a new certificate and the attempt, if the name is still
// the one it was got for: removed (or removed and added again) during
// the attempt, the result is thrown away (#299).
func (m *Manager) publish(r config.ProxyRoute, cert []byte, ierr error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.Store.Proxy()
	if err != nil || !slices.ContainsFunc(c.Routes, func(x config.ProxyRoute) bool {
		return x.Name == r.Name && x.Cert == "dns" && x.Added.Equal(r.Added)
	}) {
		return
	}
	prev := m.certState(r.Name)
	s := CertState{Tried: m.now().UTC(), Unserved: prev.Unserved}
	switch {
	case ierr != nil:
		s.Error = ierr.Error()
	default:
		if err := m.Host.WriteFile(sys.CaddyCertFile(r.Name), cert); err != nil {
			s.Error = "writing the certificate: " + err.Error()
		} else {
			s.Unserved = true // until Caddy has loaded it
		}
	}
	m.setCertState(r.Name, s)
}

func (m *Manager) setIssuing(name string, on bool) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if m.issuing == nil {
		m.issuing = map[string]bool{}
	}
	if on {
		m.issuing[name] = true
	} else {
		delete(m.issuing, name)
	}
}

func (m *Manager) isIssuing(name string) bool {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.issuing[name]
}

// serve has Caddy load the certificates it hasn't yet (Unserved): the
// Caddyfile brought up to date (a name that got its first certificate
// joins it), validated, and a forced reload. A failure stays on the names
// and is tried again on the next look, without a new certificate (#297).
// A Caddyfile a release writes differently (HTTP/3 off, 2026-12-21) is
// brought up to date the same way, with or without new certificates.
func (m *Manager) serve(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.Store.Proxy()
	if err != nil || !c.On {
		return // off: turning it on writes the Caddyfile with them
	}
	var names []string
	for _, r := range c.Routes {
		if r.Cert == "dns" && m.certState(r.Name).Unserved {
			names = append(names, r.Name)
		}
	}
	old, err := m.Host.ReadFile(sys.CaddyFile)
	next := []byte(Caddyfile(c, m.haveCert))
	if len(names) == 0 && (err != nil || bytes.Equal(old, next)) {
		return
	}
	if err == nil {
		undo := map[string][]byte{sys.CaddyFile: old}
		var ss []steps.Step
		if !bytes.Equal(old, next) {
			ss = append(ss, steps.Step{Path: sys.CaddyFile, Data: next},
				steps.Step{Cmd: []string{"caddy", "validate", "--config", sys.CaddyFile}, Check: true, Undo: undo, Fail: "Caddy validation failed"})
		}
		restart := caddyGlobal(old) != caddyGlobal(next)
		if restart {
			// new global options: only a restart lets go of the listeners
			// they no longer want (HTTP/3's UDP socket)
			ss = append(ss, steps.Step{Cmd: []string{"systemctl", "restart", sys.CaddyUnit}, Check: true, Undo: undo, Fail: "Caddy restart failed"})
		} else {
			// --force: Caddy reads the certificate files again even when
			// the Caddyfile is the same (a renewal)
			ss = append(ss, steps.Step{Cmd: append([]string{"caddy"}, sys.CaddyForceReload...), Check: true, Undo: undo, Fail: "Caddy reload failed"})
		}
		_, err = steps.Run(context.WithoutCancel(ctx), m.Host, ss)
		if err != nil && restart {
			// the old Caddyfile is back: start Caddy with it again
			if _, rerr := steps.Run(context.WithoutCancel(ctx), m.Host, []steps.Step{{Cmd: []string{"systemctl", "restart", sys.CaddyUnit}}}); rerr != nil {
				slog.Error("Caddy didn't start again with its old Caddyfile", "err", rerr)
			}
		}
		if len(names) == 0 && err != nil {
			slog.Warn("Caddy didn't take the Caddyfile this release writes; the old one is back (Packrat tries again)", "err", err)
		} else if len(names) == 0 {
			slog.Info("Caddyfile brought up to date for this release")
		}
	}
	for _, n := range names {
		s := m.certState(n)
		if err != nil {
			s.Error = "the certificate is ready, but Caddy couldn't load it: " + err.Error() + " (Packrat tries again)"
		} else {
			s.Unserved, s.Error = false, ""
		}
		m.setCertState(n, s)
	}
}

func (m *Manager) accountKey() (*ecdsa.PrivateKey, error) {
	b, err := m.Host.ReadFile(sys.ACMEAccountKey)
	if err == nil {
		blk, _ := pem.Decode(b)
		if blk == nil {
			return nil, errors.New("the Let's Encrypt account key can't be read")
		}
		return x509.ParseECPrivateKey(blk.Bytes)
	}
	if !sys.IsNotExist(err) {
		return nil, err
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return nil, err
	}
	if err := m.Host.WriteFile(sys.ACMEAccountKey, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})); err != nil {
		return nil, err
	}
	return k, nil
}

// leErr makes Let's Encrypt's problem documents readable.
func leErr(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("Let's Encrypt can't be reached: %v", ue.Err)
	}
	var ae *acme.Error
	if errors.As(err, &ae) && ae.Detail != "" {
		return fmt.Errorf("Let's Encrypt: %s", ae.Detail)
	}
	var oe *acme.OrderError
	if errors.As(err, &oe) {
		return fmt.Errorf("Let's Encrypt: the order is %s", oe.Status)
	}
	var ze *acme.AuthorizationError
	if errors.As(err, &ze) {
		for _, e := range ze.Errors {
			var d *acme.Error
			if errors.As(e, &d) && d.Detail != "" {
				return fmt.Errorf("Let's Encrypt: %s", d.Detail)
			}
		}
	}
	return fmt.Errorf("Let's Encrypt: %w", err)
}

// issue gets a certificate for name: the key and chain, in one PEM.
func (m *Manager) issue(ctx context.Context, c *config.Proxy, token, name string) ([]byte, error) {
	if c.DNS == nil {
		return nil, errors.New("no DNS provider is set up")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	key, err := m.accountKey()
	if err != nil {
		return nil, err
	}
	dir := m.ACME
	if dir == "" {
		dir = LetsEncrypt
	}
	hc := m.ACMEHTTP
	if hc == nil {
		hc = &http.Client{Timeout: time.Minute}
	}
	cl := &acme.Client{Key: key, DirectoryURL: dir, HTTPClient: hc, UserAgent: agent}
	if _, err := cl.Register(ctx, &acme.Account{}, acme.AcceptTOS); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return nil, leErr(err)
	}
	order, err := cl.AuthorizeOrder(ctx, acme.DomainIDs(name))
	if err != nil {
		return nil, leErr(err)
	}
	for _, u := range order.AuthzURLs {
		z, err := cl.GetAuthorization(ctx, u)
		if err != nil {
			return nil, leErr(err)
		}
		if z.Status == acme.StatusValid {
			continue
		}
		var ch *acme.Challenge
		for _, x := range z.Challenges {
			if x.Type == "dns-01" {
				ch = x
			}
		}
		if ch == nil {
			return nil, errors.New("Let's Encrypt offered no DNS challenge")
		}
		val, err := cl.DNS01ChallengeRecord(ch.Token)
		if err != nil {
			return nil, err
		}
		fqdn := "_acme-challenge." + z.Identifier.Value
		if c.DNS.Provider == "duckdns" {
			// DuckDNS holds one value: this one replaces one left behind,
			// and its own cleanup clears it, so the old cleanup goes (it
			// mustn't clear this challenge later)
			sub := dnsapi.DuckDNSSub(fqdn)
			m.setCleanups(slices.DeleteFunc(m.cleanups(), func(x dnsapi.Cleanup) bool { return x.Provider == "duckdns" && x.Sub == sub }))
		}
		rec, err := dnsapi.SetTXT(ctx, m.HTTP, agent, c.DNS.Provider, token, fqdn, val)
		if err != nil {
			return nil, err
		}
		err = m.proven(ctx, cl, ch, z.URI, fqdn, val)
		if cerr := rec.Remove(context.WithoutCancel(ctx), m.HTTP, agent, token); cerr != nil {
			// kept and tried again hourly; the attempt's own error first (#300)
			m.setCleanups(append(m.cleanups(), rec))
			if err != nil {
				err = fmt.Errorf("%w; the TXT record %s couldn't be removed either (Packrat tries again): %v", err, fqdn, cerr)
			}
		}
		if err != nil {
			return nil, err
		}
	}
	if order, err = cl.WaitOrder(ctx, order.URI); err != nil {
		return nil, leErr(err)
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: name}, DNSNames: []string{name}}, k)
	if err != nil {
		return nil, err
	}
	chain, _, err := cl.CreateOrderCert(ctx, order.FinalizeURL, csr, true)
	if err != nil {
		return nil, leErr(err)
	}
	if len(chain) == 0 {
		return nil, errors.New("Let's Encrypt sent no certificate")
	}
	leaf, err := x509.ParseCertificate(chain[0])
	if err != nil {
		return nil, err
	}
	if err := leaf.VerifyHostname(name); err != nil {
		return nil, err
	}
	der, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	pem.Encode(&out, &pem.Block{Type: "EC PRIVATE KEY", Bytes: der}) //nolint:errcheck
	for _, b := range chain {
		pem.Encode(&out, &pem.Block{Type: "CERTIFICATE", Bytes: b}) //nolint:errcheck
	}
	// one file, written whole: the key and its certificate never disagree
	return out.Bytes(), nil
}

// proven waits for the TXT record to show, then asks Let's Encrypt to
// check it and waits for its answer.
func (m *Manager) proven(ctx context.Context, cl *acme.Client, ch *acme.Challenge, authz, fqdn, val string) error {
	wait := m.Propagated
	if wait == nil {
		wait = waitTXT
	}
	if err := wait(ctx, fqdn, val); err != nil {
		return err
	}
	if _, err := cl.Accept(ctx, ch); err != nil {
		return leErr(err)
	}
	wctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if _, err := cl.WaitAuthorization(wctx, authz); err != nil {
		return leErr(err)
	}
	return nil
}

// waitTXT waits (3 minutes at most) until every authoritative server of
// the name answers the TXT record, as Let's Encrypt will ask them.
func waitTXT(ctx context.Context, fqdn, val string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	ns := authNS(ctx, fqdn)
	if len(ns) == 0 {
		return fmt.Errorf("no name servers found for %s", strings.TrimPrefix(fqdn, "_acme-challenge."))
	}
	for {
		missing := ""
		for _, n := range ns {
			if !hasTXT(ctx, n, fqdn, val) {
				missing = n
				break
			}
		}
		if missing == "" {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the TXT record for %s didn't show at %s within 3 minutes", fqdn, missing)
		case <-time.After(5 * time.Second):
		}
	}
}

// authNS finds the name servers of the zone holding fqdn.
func authNS(ctx context.Context, fqdn string) []string {
	labels := strings.Split(fqdn, ".")
	for i := 1; i < len(labels)-1; i++ {
		nss, err := net.DefaultResolver.LookupNS(ctx, strings.Join(labels[i:], "."))
		if err == nil && len(nss) > 0 {
			var out []string
			for _, n := range nss {
				out = append(out, strings.TrimSuffix(n.Host, "."))
			}
			return out
		}
	}
	return nil
}

func hasTXT(ctx context.Context, ns, fqdn, val string) bool {
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, net.JoinHostPort(ns, "53"))
	}}
	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	txts, err := r.LookupTXT(qctx, fqdn)
	return err == nil && slices.Contains(txts, val)
}
