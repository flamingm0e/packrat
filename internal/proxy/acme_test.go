package proxy

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/acme"

	"packrat/internal/config"
	"packrat/internal/sys"
)

type kv map[string]string

func (k kv) Value(key string) (string, error) { return k[key], nil }
func (k kv) SetValue(key, v string) error     { k[key] = v; return nil }

// fakeACME is just enough of an ACME server (RFC 8555) for one order: it
// signs the CSR with its own CA once the DNS challenge is accepted.
type fakeACME struct {
	*httptest.Server
	mu       sync.Mutex
	accepted bool
	ready    bool
	cert     []byte
	names    []string
	fail     string // the challenge fails with this detail
}

func newFakeACME(t *testing.T) *fakeACME {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Fake CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour * 365),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, _ := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	ca, _ := x509.ParseCertificate(caDER)
	f := &fakeACME{}
	mux := http.NewServeMux()
	f.Server = httptest.NewServer(mux)
	u := func(p string) string { return f.URL + p }
	reply := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Replay-Nonce", fmt.Sprint(time.Now().UnixNano()))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v) //nolint:errcheck
	}
	payload := func(r *http.Request) []byte {
		var jws struct{ Payload string }
		json.NewDecoder(r.Body).Decode(&jws) //nolint:errcheck
		b, _ := base64.RawURLEncoding.DecodeString(jws.Payload)
		return b
	}
	mux.HandleFunc("GET /dir", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]string{"newNonce": u("/nonce"), "newAccount": u("/account"), "newOrder": u("/order"), "revokeCert": u("/revoke"), "keyChange": u("/key")})
	})
	mux.HandleFunc("/nonce", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Replay-Nonce", fmt.Sprint(time.Now().UnixNano()))
		w.WriteHeader(200)
	})
	mux.HandleFunc("POST /account", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", u("/acct/1"))
		reply(w, 201, map[string]string{"status": "valid"})
	})
	order := func() map[string]any {
		f.mu.Lock()
		defer f.mu.Unlock()
		o := map[string]any{"status": "pending", "identifiers": []map[string]string{{"type": "dns", "value": f.names[0]}}, "authorizations": []string{u("/authz/1")}, "finalize": u("/finalize/1")}
		if f.accepted {
			o["status"] = "ready"
		}
		if f.cert != nil {
			o["status"], o["certificate"] = "valid", u("/cert/1")
		}
		return o
	}
	mux.HandleFunc("POST /order", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Identifiers []struct{ Value string }
		}
		json.Unmarshal(payload(r), &q) //nolint:errcheck
		f.mu.Lock()
		f.names = nil
		for _, id := range q.Identifiers {
			f.names = append(f.names, id.Value)
		}
		f.mu.Unlock()
		w.Header().Set("Location", u("/order/1"))
		reply(w, 201, order())
	})
	mux.HandleFunc("POST /order/1", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, order()) })
	authz := func() map[string]any {
		f.mu.Lock()
		defer f.mu.Unlock()
		st := "pending"
		ch := map[string]any{"type": "dns-01", "url": u("/chal/1"), "token": "tok-123", "status": "pending"}
		switch {
		case f.accepted && f.fail != "":
			st, ch["status"], ch["error"] = "invalid", "invalid", map[string]any{"type": "urn:ietf:params:acme:error:unauthorized", "detail": f.fail}
		case f.accepted:
			st, ch["status"] = "valid", "valid"
		}
		return map[string]any{"status": st, "identifier": map[string]string{"type": "dns", "value": f.names[0]},
			"challenges": []any{map[string]any{"type": "http-01", "url": u("/chal/2"), "token": "tok-http", "status": "pending"}, ch}}
	}
	mux.HandleFunc("POST /authz/1", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, authz()) })
	mux.HandleFunc("POST /chal/1", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.accepted = true
		f.mu.Unlock()
		reply(w, 200, map[string]any{"type": "dns-01", "url": u("/chal/1"), "token": "tok-123", "status": "processing"})
	})
	mux.HandleFunc("POST /finalize/1", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ CSR string }
		json.Unmarshal(payload(r), &q) //nolint:errcheck
		der, _ := base64.RawURLEncoding.DecodeString(q.CSR)
		csr, err := x509.ParseCertificateRequest(der)
		if err != nil {
			t.Error(err)
			return
		}
		leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: csr.DNSNames[0]}, DNSNames: csr.DNSNames,
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(90 * 24 * time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		cder, _ := x509.CreateCertificate(rand.Reader, leaf, ca, csr.PublicKey, caKey)
		f.mu.Lock()
		f.cert = append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cder}), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})...)
		f.mu.Unlock()
		reply(w, 200, order())
	})
	mux.HandleFunc("POST /cert/1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Replay-Nonce", fmt.Sprint(time.Now().UnixNano()))
		w.Header().Set("Content-Type", "application/pem-certificate-chain")
		f.mu.Lock()
		w.Write(f.cert) //nolint:errcheck
		f.mu.Unlock()
	})
	t.Cleanup(f.Close)
	return f
}

// cloudflare answers the calls Packrat makes for a TXT record and
// records them.
type cloudflare struct {
	mu       sync.Mutex
	calls    []string
	txt      string
	noDelete bool // deleting a record fails
}

func (c *cloudflare) Do(r *http.Request) (*http.Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	line := r.Method + " " + strings.TrimPrefix(r.URL.String(), "https://api.cloudflare.com/client/v4")
	c.calls = append(c.calls, line)
	if r.Header.Get("Authorization") != "Bearer cf-token" {
		return answer(`{"success":false,"errors":[{"message":"Invalid API Token"}]}`), nil
	}
	switch {
	case line == "GET /zones?per_page=5": // the token check: it sees zones
		return answer(`{"success":true,"result":[{"id":"z1"}]}`), nil
	case line == "GET /zones?name=example.org":
		return answer(`{"success":true,"result":[{"id":"z1"}]}`), nil
	case strings.HasPrefix(line, "GET /zones?name="):
		return answer(`{"success":true,"result":[]}`), nil
	case line == "POST /zones/z1/dns_records":
		var rec map[string]any
		json.NewDecoder(r.Body).Decode(&rec) //nolint:errcheck
		if rec["type"] != "TXT" || rec["name"] != "_acme-challenge.photos.example.org" {
			return answer(`{"success":false,"errors":[{"message":"unexpected record"}]}`), nil
		}
		c.txt = rec["content"].(string)
		return answer(`{"success":true,"result":{"id":"r9"}}`), nil
	case line == "DELETE /zones/z1/dns_records/r9" && c.noDelete:
		return answer(`{"success":false,"errors":[{"message":"try later"}]}`), nil
	case line == "DELETE /zones/z1/dns_records/r9":
		c.txt = ""
		return answer(`{"success":true,"result":{"id":"r9"}}`), nil
	}
	return answer(`{"success":false,"errors":[{"message":"not found"}]}`), nil
}

func answer(b string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(b))}
}

func dnsRig(t *testing.T) (*Manager, *sys.Fake, *fakeACME, *cloudflare) {
	t.Helper()
	m, f := rig(t, "ss-caddy.txt")
	f.Written = map[string]string{sys.CaddyFile: Caddyfile(&config.Proxy{}, nil)} // this release's, before any name
	f.Commands["caddy reload --config "+sys.CaddyFile+" --force"] = ""
	le := newFakeACME(t)
	cf := &cloudflare{}
	m.HTTP, m.ACME, m.ACMEHTTP, m.KV = cf, le.URL+"/dir", le.Client(), kv{}
	m.Now = time.Now
	if err := m.Store.SaveProxy(&config.Proxy{On: true}); err != nil {
		t.Fatal(err)
	}
	return m, f, le, cf
}

func addName(t *testing.T, m *Manager, q Request) {
	t.Helper()
	ctx := context.Background()
	ch, err := m.plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	allowed(t, ch)
	q.Revision = ch.plan.Revision
	if _, err := m.Apply(ctx, q, "admin"); err != nil {
		t.Fatal(err)
	}
}

// A name proved with DNS: the provider first (a Cloudflare token is
// checked), then the name, which waits in the Caddyfile until Packrat
// has its certificate: a TXT record at Cloudflare, removed after, the
// key and chain in one file, the Caddyfile serving it, Caddy reloaded.
func TestDNSName(t *testing.T) {
	ctx := context.Background()
	m, f, le, cf := dnsRig(t)
	q := Request{Action: "add", Name: "photos.example.org", To: "127.0.0.1:2283", Cert: "dns"}
	if _, err := m.PlanChange(ctx, q); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "set up the DNS provider first") {
		t.Errorf("no provider: %v", err)
	}
	if err := m.SetDNS(ctx, DNSRequest{Provider: "cloudflare", Token: "wrong"}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "Invalid API Token") {
		t.Errorf("a wrong token: %v", err)
	}
	if err := m.SetDNS(ctx, DNSRequest{Provider: "cloudflare", Token: "cf-token"}); err != nil {
		t.Fatal(err)
	}
	if f.Written[sys.ProxyDNSToken] != "cf-token\n" {
		t.Errorf("token file = %q", f.Written[sys.ProxyDNSToken])
	}
	pl, err := m.PlanChange(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if notes := strings.Join(pl.Notes, "\n"); !strings.Contains(notes, "DNS record at Cloudflare") || !strings.Contains(notes, "subscriber agreement") || pl.Pkr != "pkr proxy add photos.example.org --to 127.0.0.1:2283 --by-dns" {
		t.Errorf("plan: %+v", pl)
	}
	addName(t, m, q)
	if got := f.Written[sys.CaddyFile]; !strings.Contains(got, "# photos.example.org: waiting for its certificate") || strings.Contains(got, "photos.example.org {") {
		t.Errorf("Caddyfile before the certificate:\n%s", got)
	}
	// setting the provider up asked for a look, adding the name for it
	if w := m.takeWanted(); !slices.Equal(w, []string{"", "photos.example.org"}) {
		t.Errorf("wanted %q", w)
	}
	var seen string
	m.Propagated = func(_ context.Context, fqdn, val string) error {
		if fqdn != "_acme-challenge.photos.example.org" || val != cf.txt {
			t.Errorf("waited for %s %q; Cloudflare has %q", fqdn, val, cf.txt)
		}
		seen = val
		return nil
	}
	m.Renew(ctx)
	st, _ := m.Read(ctx)
	r := st.Routes[0]
	if r.CertError != "" || r.ValidUntil == nil || r.ValidUntil.Before(time.Now().Add(80*24*time.Hour)) {
		t.Fatalf("route after renew: %+v", r)
	}
	// the value is the key authorization's digest (RFC 8555 §8.4)
	blk, _ := pem.Decode([]byte(f.Written[sys.ACMEAccountKey]))
	key, err := x509.ParseECPrivateKey(blk.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := (&acme.Client{Key: key}).DNS01ChallengeRecord("tok-123"); seen != want {
		t.Errorf("TXT %q, want %q", seen, want)
	}
	if cf.txt != "" || !strings.Contains(strings.Join(cf.calls, "\n"), "DELETE /zones/z1/dns_records/r9") {
		t.Errorf("TXT record left behind: %v", cf.calls)
	}
	file := f.Written[sys.CaddyCertFile("photos.example.org")]
	if !strings.HasPrefix(file, "-----BEGIN EC PRIVATE KEY-----") || strings.Count(file, "BEGIN CERTIFICATE") != 2 {
		t.Errorf("certificate file:\n%s", file)
	}
	want := "\nphotos.example.org {\n\ttls /etc/caddy/packrat/photos.example.org.pem /etc/caddy/packrat/photos.example.org.pem\n\treverse_proxy 127.0.0.1:2283\n}\n"
	if got := f.Written[sys.CaddyFile]; !strings.HasSuffix(got, want) {
		t.Errorf("Caddyfile after:\n%s", got)
	}
	if calls := strings.Join(f.Calls, "\n"); !strings.Contains(calls, "write /etc/caddy/packrat/photos.example.org.pem\nwrite /etc/caddy/Caddyfile\ncaddy validate --config /etc/caddy/Caddyfile\ncaddy reload --config /etc/caddy/Caddyfile --force") {
		t.Errorf("calls:\n%s", calls)
	}
	// not due again: nothing asked
	le.mu.Lock()
	le.accepted, le.cert = false, nil
	le.mu.Unlock()
	n := len(cf.calls)
	m.Renew(ctx)
	if len(cf.calls) != n {
		t.Error("renewed a certificate that isn't due")
	}
	// asked again while not due: nothing asked, and not left "getting it"
	if err := m.Retry("photos.example.org"); err != nil {
		t.Fatal(err)
	}
	m.Renew(ctx, m.takeWanted()...)
	if st, _ := m.Read(ctx); st.Routes[0].Issuing || len(cf.calls) != n {
		t.Errorf("retry while not due: %+v", st.Routes[0])
	}
	// the provider stays while a name uses it
	if err := m.SetDNS(ctx, DNSRequest{}); !errors.Is(err, ErrInput) {
		t.Errorf("provider off under a name: %v", err)
	}
	// removing the name removes its certificate, after the reload
	rq := Request{Action: "remove", Name: "photos.example.org"}
	ch, err := m.plan(ctx, rq)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ch.after {
		if err := sys.AllowedWrite(s.Cmd[0], s.Cmd[1:]); err != nil {
			t.Error(err)
		}
	}
	f.OK = []string{"rm -f /etc/caddy/packrat/"}
	rq.Revision = ch.plan.Revision
	if _, err := m.Apply(ctx, rq, "admin"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(strings.Join(f.Calls, "\n"), "rm -f /etc/caddy/packrat/photos.example.org.pem") {
		t.Errorf("certificate not removed:\n%s", strings.Join(f.Calls, "\n"))
	}
	f.OK = append(f.OK, "rm -f "+sys.ProxyDNSToken)
	if err := m.SetDNS(ctx, DNSRequest{}); err != nil {
		t.Fatal(err)
	}
	if c, _ := m.Store.Proxy(); c.DNS != nil {
		t.Error("provider kept")
	}
}

// A failed attempt is kept with Let's Encrypt's reason, isn't tried again
// for an hour unless asked, and the TXT record goes either way.
func TestDNSNameFails(t *testing.T) {
	ctx := context.Background()
	m, f, le, cf := dnsRig(t)
	if err := m.SetDNS(ctx, DNSRequest{Provider: "cloudflare", Token: "cf-token"}); err != nil {
		t.Fatal(err)
	}
	addName(t, m, Request{Action: "add", Name: "photos.example.org", To: "127.0.0.1:2283", Cert: "dns"})
	m.Propagated = func(context.Context, string, string) error { return nil }
	le.fail = "No TXT record found at _acme-challenge.photos.example.org"
	m.Renew(ctx)
	st, _ := m.Read(ctx)
	if r := st.Routes[0]; r.CertError != "Let's Encrypt: "+le.fail || r.ValidUntil != nil || r.Tried == nil {
		t.Errorf("route: %+v", r)
	}
	if cf.txt != "" {
		t.Error("TXT record left behind")
	}
	if _, ok := f.Written[sys.CaddyCertFile("photos.example.org")]; ok {
		t.Error("a certificate file without a certificate")
	}
	n := len(cf.calls)
	m.Renew(ctx)
	if len(cf.calls) != n {
		t.Error("tried again within the hour")
	}
	le.mu.Lock()
	le.fail, le.accepted = "", false
	le.mu.Unlock()
	m.Renew(ctx, "photos.example.org")
	if st, _ := m.Read(ctx); st.Routes[0].CertError != "" || st.Routes[0].ValidUntil == nil {
		t.Errorf("asked again: %+v", st.Routes[0])
	}
}

// Dynamic DNS's token can prove names (the same provider only); DuckDNS
// holds names under duckdns.org only.
func TestDNSProvider(t *testing.T) {
	ctx := context.Background()
	m, f, _, _ := dnsRig(t)
	if err := m.SetDNS(ctx, DNSRequest{Provider: "cloudflare", SameAsDDNS: true}); !errors.Is(err, ErrInput) {
		t.Errorf("no Dynamic DNS: %v", err)
	}
	m.Store.SaveDDNS(&config.DDNS{Provider: "cloudflare", Name: "nas.example.org"}) //nolint:errcheck
	f.Written[sys.SecretsDir+"/ddns.token"] = "cf-token\n"
	f.OK = []string{"rm -f " + sys.ProxyDNSToken}
	if err := m.SetDNS(ctx, DNSRequest{Provider: "cloudflare", SameAsDDNS: true}); err != nil {
		t.Fatal(err)
	}
	c, _ := m.Store.Proxy()
	if tok, err := m.dnsToken(c); err != nil || tok != "cf-token" {
		t.Errorf("token %q %v", tok, err)
	}
	if st, _ := m.Read(ctx); st.DDNSProvider != "cloudflare" || st.DNS == nil || !st.DNS.SameAsDDNS {
		t.Errorf("status: %+v %+v", st.DNS, st.DDNSProvider)
	}
	if err := m.SetDNS(ctx, DNSRequest{Provider: "duckdns", SameAsDDNS: true}); !errors.Is(err, ErrInput) {
		t.Errorf("DuckDNS with Cloudflare's token: %v", err)
	}
	if err := m.SetDNS(ctx, DNSRequest{Provider: "duckdns", Token: "dd-token"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.PlanChange(ctx, Request{Action: "add", Name: "photos.example.org", To: "127.0.0.1:2283", Cert: "dns"}); !errors.Is(err, ErrInput) {
		t.Errorf("DuckDNS, not under duckdns.org: %v", err)
	}
	if _, err := m.PlanChange(ctx, Request{Action: "add", Name: "photos.home.duckdns.org", To: "127.0.0.1:2283", Cert: "dns"}); err != nil {
		t.Error(err)
	}
	if _, err := m.PlanChange(ctx, Request{Action: "add", Name: "nas.lan", To: "127.0.0.1:2283", Cert: "dns"}); !errors.Is(err, ErrInput) {
		t.Errorf("a home name proved with DNS: %v", err)
	}
}

// dnsName sets Cloudflare up and adds photos.example.org proved with DNS.
func dnsName(t *testing.T, m *Manager) {
	t.Helper()
	if err := m.SetDNS(context.Background(), DNSRequest{Provider: "cloudflare", Token: "cf-token"}); err != nil {
		t.Fatal(err)
	}
	addName(t, m, Request{Action: "add", Name: "photos.example.org", To: "127.0.0.1:2283", Cert: "dns"})
	m.takeWanted()
	m.Propagated = func(context.Context, string, string) error { return nil }
}

// #297: a certificate Caddy couldn't load stays pending: the error shows
// and alerts, and the next look loads it without ordering another.
func TestDNSUnservedRetried(t *testing.T) {
	ctx := context.Background()
	m, f, le, cf := dnsRig(t)
	dnsName(t, m)
	reload := "caddy reload --config " + sys.CaddyFile + " --force"
	f.Exit = map[string]int{reload: 1}
	m.Renew(ctx)
	st, _ := m.Read(ctx)
	if r := st.Routes[0]; r.ValidUntil == nil || !strings.Contains(r.CertError, "Caddy couldn't load it") {
		t.Fatalf("after a failed reload: %+v", r)
	}
	if len(m.Conditions()) != 1 {
		t.Error("no alert for a certificate Caddy hasn't loaded")
	}
	if strings.Contains(f.Written[sys.CaddyFile], "photos.example.org {") {
		t.Error("the Caddyfile kept the name after a failed reload")
	}
	le.mu.Lock()
	le.accepted, le.cert = false, nil
	le.mu.Unlock()
	n := len(cf.calls)
	delete(f.Exit, reload)
	m.Renew(ctx)
	st, _ = m.Read(ctx)
	if r := st.Routes[0]; r.CertError != "" || !strings.Contains(f.Written[sys.CaddyFile], "photos.example.org {") || len(m.Conditions()) != 0 {
		t.Errorf("after the retry: %+v\n%s", r, f.Written[sys.CaddyFile])
	}
	if len(cf.calls) != n {
		t.Error("ordered another certificate to retry loading one")
	}
}

// #298: a reviewed plan is for its request: another target for a name
// still waiting, or a removal of a name removed and added again since,
// is stale.
func TestDNSRevisionIsTheRequest(t *testing.T) {
	ctx := context.Background()
	m, f, _, _ := dnsRig(t)
	if err := m.SetDNS(ctx, DNSRequest{Provider: "cloudflare", Token: "cf-token"}); err != nil {
		t.Fatal(err)
	}
	a := Request{Action: "add", Name: "photos.example.org", To: "127.0.0.1:2283", Cert: "dns"}
	b := a
	b.To = "127.0.0.1:9090"
	pa, _ := m.PlanChange(ctx, a)
	pb, _ := m.PlanChange(ctx, b)
	if pa.Revision == pb.Revision {
		t.Fatal("two targets, one revision")
	}
	b.Revision = pa.Revision
	if _, err := m.Apply(ctx, b, "admin"); !errors.Is(err, ErrStale) {
		t.Errorf("another target applied with the first one's review: %v", err)
	}
	addName(t, m, a)
	rq := Request{Action: "remove", Name: "photos.example.org"}
	old, _ := m.PlanChange(ctx, rq)
	f.OK = []string{"rm -f /etc/caddy/packrat/"}
	addName(t, m, rq)
	time.Sleep(time.Millisecond) // another Added
	addName(t, m, a)
	rq.Revision = old.Revision
	if _, err := m.Apply(ctx, rq, "admin"); !errors.Is(err, ErrStale) {
		t.Errorf("an old removal removed the new name: %v", err)
	}
}

// #299: a name removed while its certificate is being got: the result is
// thrown away, no file is written back, no attempt recorded.
func TestDNSRemovedDuringIssue(t *testing.T) {
	ctx := context.Background()
	m, f, _, _ := dnsRig(t)
	dnsName(t, m)
	f.OK = []string{"rm -f /etc/caddy/packrat/"}
	m.Propagated = func(context.Context, string, string) error {
		addName(t, m, Request{Action: "remove", Name: "photos.example.org"})
		return nil
	}
	m.Renew(ctx)
	if _, ok := f.Written[sys.CaddyCertFile("photos.example.org")]; ok {
		t.Error("the certificate was written back after the name was removed")
	}
	if s := m.certState("photos.example.org"); !s.Tried.IsZero() {
		t.Errorf("attempt recorded for a removed name: %+v", s)
	}
}

// #300: a TXT record that couldn't be removed is kept, shown, and removed
// on a later look.
func TestDNSLeftoverRetried(t *testing.T) {
	ctx := context.Background()
	m, _, _, cf := dnsRig(t)
	dnsName(t, m)
	cf.noDelete = true
	m.Renew(ctx)
	st, _ := m.Read(ctx)
	if len(st.DNSLeftovers) != 1 || !strings.Contains(st.DNSLeftovers[0], "_acme-challenge.photos.example.org at Cloudflare") || cf.txt == "" {
		t.Fatalf("leftovers: %v (txt %q)", st.DNSLeftovers, cf.txt)
	}
	if st.Routes[0].ValidUntil == nil {
		t.Error("the certificate itself was lost")
	}
	cf.noDelete = false
	m.Renew(ctx)
	if st, _ = m.Read(ctx); len(st.DNSLeftovers) != 0 || cf.txt != "" {
		t.Errorf("not removed later: %v", st.DNSLeftovers)
	}
}

// #301: a settings save that fails puts the old token back.
func TestDNSFailedSaveKeepsThePair(t *testing.T) {
	ctx := context.Background()
	m, f, _, _ := dnsRig(t)
	if err := m.SetDNS(ctx, DNSRequest{Provider: "cloudflare", Token: "cf-token"}); err != nil {
		t.Fatal(err)
	}
	os.Chmod(m.Store.Dir, 0o555)       //nolint:errcheck
	defer os.Chmod(m.Store.Dir, 0o755) //nolint:errcheck
	if err := m.SetDNS(ctx, DNSRequest{Provider: "duckdns", Token: "dd-token"}); err == nil {
		t.Skip("the settings folder is writable anyway (root?)")
	}
	c, _ := m.Store.Proxy()
	if c.DNS == nil || c.DNS.Provider != "cloudflare" || f.Written[sys.ProxyDNSToken] != "cf-token\n" {
		t.Errorf("after a failed save: %+v, token %q", c.DNS, f.Written[sys.ProxyDNSToken])
	}
}

// #302: no retry is dropped, however many wait.
func TestDNSRetryNeverDropped(t *testing.T) {
	m, _, _, _ := dnsRig(t)
	dnsName(t, m)
	for i := 0; i < 50; i++ {
		m.Kick(fmt.Sprint("other", i))
	}
	if err := m.Retry("photos.example.org"); err != nil {
		t.Fatal(err)
	}
	w := m.takeWanted()
	if !slices.Contains(w, "photos.example.org") {
		t.Fatalf("retry dropped: %d wanted", len(w))
	}
	m.Renew(context.Background(), w...)
	if st, _ := m.Read(context.Background()); st.Routes[0].Issuing {
		t.Error("left getting it")
	}
}
