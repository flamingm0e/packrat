package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"packrat/internal/auth"
	"packrat/internal/config"
	"packrat/internal/docker"
	"packrat/internal/sys"
	"packrat/internal/systems"
	"packrat/internal/tlscert"
)

// linkedPair is two Packrat servers: a, signed in to with a cookie, and
// b, served over HTTPS for a to link to.
func linkedPair(t *testing.T, prep ...func(b *Server)) (a *Server, aCookie string, b *Server, bURL string, bStore *config.Store) {
	t.Helper()
	a, ast := authServer(t)
	hash, _ := auth.HashPassword("admin-pass-123")
	ast.SaveUser(config.User{Name: "admin", Role: "admin", PasswordHash: hash})
	a.Systems = &systems.Manager{Store: ast, Name: func() string { return "vault-a" }, Fingerprint: "AA:AA"}
	aCookie = login(t, a, "admin", "admin-pass-123")

	b, bStore = authServer(t)
	b.Systems = &systems.Manager{Store: bStore, Name: func() string { return "vault-b" }, About: func() string { return "Debian 13 · Packrat test" }}
	for _, p := range prep {
		p(b)
	}
	srv := httptest.NewTLSServer(b.Handler())
	t.Cleanup(srv.Close)
	b.Systems.Fingerprint = tlscert.Fingerprint(srv.Certificate().Raw)
	return a, aCookie, b, srv.URL, bStore
}

func jsonOf(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("%s: %v", rec.Body, err)
	}
}

func linkUp(t *testing.T, a *Server, cookie string, b *Server, url, access string) systems.Link {
	t.Helper()
	code, err := b.Systems.MakeCode(access)
	if err != nil {
		t.Fatal(err)
	}
	rec := do(t, a, req{method: "POST", path: "/api/v1/systems/check", csrf: true, cookie: cookie, body: SystemCheck{URL: url, Code: code.Code}})
	if rec.Code != 200 {
		t.Fatalf("check: %d %s", rec.Code, rec.Body)
	}
	var p systems.Preview
	jsonOf(t, rec, &p)
	if p.Name != "vault-b" || p.Fingerprint != b.Systems.Fingerprint || p.Cap != access || p.How != "this machine" {
		t.Fatalf("preview: %+v", p)
	}
	rec = do(t, a, req{method: "POST", path: "/api/v1/systems/link", csrf: true, cookie: cookie, body: systems.LinkRequest{URL: url, Code: strings.ToLower(code.Code), Fingerprint: p.Fingerprint}})
	if rec.Code != 200 {
		t.Fatalf("link: %d %s", rec.Code, rec.Body)
	}
	var l systems.Link
	jsonOf(t, rec, &l)
	return l
}

// Linking two systems (owner, 2026-12-14): the code, the fingerprint,
// forwarding as the signed-in admin, watch only enforced by the linked
// system, no reaching its links, revoking and removing.
func TestLinkedSystems(t *testing.T) {
	a, cookie, b, url, bst := linkedPair(t)

	l := linkUp(t, a, cookie, b, url, systems.Full)
	if l.Name != "vault-b" || l.Access != systems.Full || l.Color != 2 || l.State != "ok" {
		t.Fatalf("link: %+v", l)
	}
	if c, _ := bst.Systems(); len(c.Peers) != 1 || c.Peers[0].Name != "vault-a" || c.Peers[0].Access != systems.Full {
		t.Fatalf("b's peers: %+v", c.Peers)
	}
	// the code worked once
	if _, err := b.Systems.Join("whatever", "vault-c", systems.Full, ""); err == nil {
		t.Error("a used code worked again")
	}

	// forwarding: b sees "admin on vault-a", an admin
	fwd := func(method, path string) *httptest.ResponseRecorder {
		return do(t, a, req{method: method, path: "/api/v1/systems/vault-b" + path, csrf: true, cookie: cookie, body: map[string]string{}})
	}
	rec := fwd("GET", "/api/v1/auth/state")
	var st AuthState
	jsonOf(t, rec, &st)
	if rec.Code != 200 || st.User != "admin on vault-a" || st.Role != "admin" {
		t.Fatalf("auth state through the link: %d %+v", rec.Code, st)
	}
	if rec.Header().Get("Set-Cookie") != "" {
		t.Error("a cookie from b came through")
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("b's answer can run as a page here: %q", rec.Header().Get("Content-Security-Policy"))
	}
	// b's own links, its login and its accounts' settings are out of reach
	for _, p := range []string{"/api/v1/systems", "/api/v1/me/desktop", "/api/v1/admin/password"} {
		if rec := fwd("GET", p); rec.Code != http.StatusForbidden {
			t.Errorf("%s through the link: %d", p, rec.Code)
		}
	}
	// a change goes through with full control (b is read-only: it says so)
	if rec := fwd("POST", "/api/v1/appearance"); rec.Code != 200 {
		t.Errorf("a change with full control: %d %s", rec.Code, rec.Body)
	}

	// b makes it watch only: b refuses the next change, and a learns it
	if err := b.Systems.SetPeerCap("vault-a", systems.Watch); err != nil {
		t.Fatal(err)
	}
	if rec := fwd("POST", "/api/v1/appearance"); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "watch_only") {
		t.Errorf("a change on a watch-only link: %d %s", rec.Code, rec.Body)
	}
	if rec := fwd("GET", "/api/v1/auth/state"); rec.Code != 200 {
		t.Errorf("reading on a watch-only link: %d", rec.Code)
	}
	links, _ := a.Systems.Links()
	if links[0].Access != systems.Watch {
		t.Errorf("a still thinks it has %s", links[0].Access)
	}
	// now a refuses changes itself
	if rec := fwd("POST", "/api/v1/appearance"); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "lets this NAS watch only") {
		t.Errorf("a's own check: %d %s", rec.Code, rec.Body)
	}
	// asking for full control again gets at most b's cap
	if rec := do(t, a, req{method: "POST", path: "/api/v1/systems/set", csrf: true, cookie: cookie, body: systems.SetRequest{Name: "vault-b", Access: systems.Full}}); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"access":"watch"`) {
		t.Errorf("asking for more than the cap: %d %s", rec.Code, rec.Body)
	}
	b.Systems.SetPeerCap("vault-a", systems.Full)
	if rec := do(t, a, req{method: "POST", path: "/api/v1/systems/set", csrf: true, cookie: cookie, body: systems.SetRequest{Name: "vault-b", Access: systems.Full, Color: 4}}); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"access":"full"`) || !strings.Contains(rec.Body.String(), `"color":4`) {
		t.Errorf("full again: %d %s", rec.Code, rec.Body)
	}

	// b revokes: the token stops working
	if err := b.Systems.RemovePeer("vault-a"); err != nil {
		t.Fatal(err)
	}
	if rec := fwd("GET", "/api/v1/auth/state"); rec.Code != http.StatusUnauthorized {
		t.Errorf("after revoking: %d", rec.Code)
	}
	if links, _ := a.Systems.Links(); links[0].State != "revoked" {
		t.Errorf("state after revoking: %+v", links[0].Status)
	}

	// link again, then remove it from a: b forgets it too
	linkUp(t, a, cookie, b, url, systems.Full)
	rec = do(t, a, req{method: "POST", path: "/api/v1/systems/remove", csrf: true, cookie: cookie, body: SystemName{Name: "vault-b"}})
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "couldn't be told") {
		t.Errorf("remove: %d %s", rec.Code, rec.Body)
	}
	if c, _ := bst.Systems(); len(c.Peers) != 0 {
		t.Errorf("b still has %+v", c.Peers)
	}
	if rec := fwd("GET", "/api/v1/auth/state"); rec.Code != http.StatusNotFound {
		t.Errorf("a removed link: %d", rec.Code)
	}
}

// A link code: a wrong one counts, five end it; another certificate than
// the one checked is refused; a share user can't link or forward.
func TestLinkCodeAndPins(t *testing.T) {
	a, cookie, b, url, _ := linkedPair(t)
	code, _ := b.Systems.MakeCode(systems.Watch)
	for i := 0; i < 5; i++ {
		rec := do(t, a, req{method: "POST", path: "/api/v1/systems/check", csrf: true, cookie: cookie, body: SystemCheck{URL: url, Code: "AAAA-BBBB-CCCC"}})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("wrong code %d: %d", i, rec.Code)
		}
	}
	if rec := do(t, a, req{method: "POST", path: "/api/v1/systems/check", csrf: true, cookie: cookie, body: SystemCheck{URL: url, Code: code.Code}}); rec.Code != http.StatusBadRequest {
		t.Errorf("the right code after five wrong ones: %d", rec.Code)
	}
	// a fingerprint that isn't b's
	code, _ = b.Systems.MakeCode(systems.Full)
	rec := do(t, a, req{method: "POST", path: "/api/v1/systems/link", csrf: true, cookie: cookie, body: systems.LinkRequest{URL: url, Code: code.Code, Fingerprint: "00:11:22"}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "certificate") {
		t.Errorf("another certificate: %d %s", rec.Code, rec.Body)
	}
	// the code wasn't used by that: linking with the right one works, watch
	// only when asked
	rec = do(t, a, req{method: "POST", path: "/api/v1/systems/link", csrf: true, cookie: cookie, body: systems.LinkRequest{URL: url, Code: code.Code, Fingerprint: b.Systems.Fingerprint, Access: systems.Watch}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"access":"watch"`) {
		t.Errorf("watch-only link: %d %s", rec.Code, rec.Body)
	}
	// a token that isn't one
	r := httptest.NewRequest("GET", "/api/v1/status", nil)
	r.Header.Set("Authorization", "Bearer nope")
	w := httptest.NewRecorder()
	b.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("a bad token: %d", w.Code)
	}
}

// wsReq is a browser-style WebSocket request to a, through the link.
func wsReq(t *testing.T, a *Server, cookie, origin string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", "/api/v1/systems/vault-b/api/v1/docker/shell?container=web&shell=/bin/sh&cols=80&rows=24", nil)
	r.RemoteAddr = "192.168.1.50:5000"
	r.Host = "vault-a:8484"
	r.Header.Set("Origin", origin)
	r.Header.Set("Connection", "Upgrade")
	r.Header.Set("Upgrade", "websocket")
	r.Header.Set("Sec-WebSocket-Version", "13")
	r.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	return w
}

// #327: a container's shell on a linked system. The browser's origin is
// checked on the NAS it's on, not against the linked one; watch only and
// a revoked link refuse it.
func TestLinkedShell(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "ps.json"), []byte(`{"Names":"web","State":"running"}`+"\n"), 0o644)
	a, cookie, b, url, _ := linkedPair(t, func(b *Server) {
		b.Docker = &docker.Manager{Host: &sys.Fake{Dir: dir, Commands: map[string]string{"docker ps -a --no-trunc --format json": "ps.json"}}}
	})
	if err := b.Modes.Set(config.Managing); err != nil {
		t.Fatal(err)
	}
	linkUp(t, a, cookie, b, url, systems.Full)

	if rec := wsReq(t, a, cookie, "https://evil.example"); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "origin") {
		t.Errorf("another site's page: %d %s", rec.Code, rec.Body)
	}
	// from this NAS's own page it reaches b's shell: b refuses only because
	// the fake host can't open one, not for the origin
	if rec := wsReq(t, a, cookie, "https://vault-a:8484"); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "can't open a shell") {
		t.Errorf("this NAS's page: %d %s", rec.Code, rec.Body)
	}
	c, _ := b.Auth.Store.Systems()
	tok := ""
	for _, l := range func() []config.SystemLink { x, _ := a.Auth.Store.Systems(); return x.Links }() {
		tok = l.Token
	}
	if !b.peerShellAllowed(tok, "vault-a") {
		t.Error("a full-control link's shell isn't allowed")
	}
	b.Systems.SetPeerCap("vault-a", systems.Watch)
	if b.peerShellAllowed(tok, "vault-a") {
		t.Error("a watch-only link's shell is allowed")
	}
	if rec := wsReq(t, a, cookie, "https://vault-a:8484"); rec.Code != http.StatusForbidden {
		t.Errorf("watch only: %d %s", rec.Code, rec.Body)
	}
	b.Systems.RemovePeer("vault-a")
	if b.peerShellAllowed(tok, "vault-a") || len(c.Peers) != 1 {
		t.Error("a revoked link's shell is allowed")
	}
}

// #319: linking the same system again at another address (an alias) is
// refused before the code is used, and the link that works keeps working.
func TestRelinkByAlias(t *testing.T) {
	a, cookie, b, url, _ := linkedPair(t)
	linkUp(t, a, cookie, b, url, systems.Full)
	alias := strings.Replace(url, "127.0.0.1", "localhost", 1)
	code, _ := b.Systems.MakeCode(systems.Full)
	rec := do(t, a, req{method: "POST", path: "/api/v1/systems/link", csrf: true, cookie: cookie, body: systems.LinkRequest{URL: alias, Code: code.Code, Fingerprint: b.Systems.Fingerprint}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "already linked") {
		t.Errorf("the alias: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, a, req{method: "GET", path: "/api/v1/systems/vault-b/api/v1/auth/state", cookie: cookie}); rec.Code != 200 {
		t.Errorf("the working link after the refused one: %d %s", rec.Code, rec.Body)
	}
	// and the code is still good for something else
	if _, err := b.Systems.SayHello(code.Code); err != nil {
		t.Errorf("the code was used: %v", err)
	}
}

// #328: what the other system allows is picked up by the status check,
// with no window open, and asking for full control again is always asked.
func TestAccessFollowsTheOtherSystem(t *testing.T) {
	a, cookie, b, url, _ := linkedPair(t)
	linkUp(t, a, cookie, b, url, systems.Full)
	b.Systems.SetPeerCap("vault-a", systems.Watch)
	a.Systems.CheckNow(t.Context())
	if ls, _ := a.Systems.Links(); ls[0].Access != systems.Watch {
		t.Fatalf("after b's downgrade and a check: %s", ls[0].Access)
	}
	b.Systems.SetPeerCap("vault-a", systems.Full)
	rec := do(t, a, req{method: "POST", path: "/api/v1/systems/set", csrf: true, cookie: cookie, body: systems.SetRequest{Name: "vault-b", Access: systems.Full}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"access":"full"`) {
		t.Errorf("full again: %d %s", rec.Code, rec.Body)
	}
	if c, _ := b.Auth.Store.Systems(); c.Peers[0].Access != systems.Full {
		t.Errorf("b still has %s", c.Peers[0].Access)
	}
}

// #339: ?check=1 (Try again) asks the linked systems at once, instead of
// showing what the last 30-second check found. #338: the list gives
// packratd's own address and port, the ones the fingerprint is for.
func TestCheckNowAndOwnAddress(t *testing.T) {
	a, cookie, b, url, _ := linkedPair(t)
	a.Systems.URL = "https://vault-a:8484"
	linkUp(t, a, cookie, b, url, systems.Full)
	b.Systems.RemovePeer("vault-a") // what changed there since the last check
	var v SystemsView
	jsonOf(t, do(t, a, req{method: "GET", path: "/api/v1/systems", cookie: cookie}), &v)
	if v.Links[0].State != "ok" || v.URL != "https://vault-a:8484" || v.Port != "8484" {
		t.Fatalf("cached: %+v", v)
	}
	jsonOf(t, do(t, a, req{method: "GET", path: "/api/v1/systems?check=1", cookie: cookie}), &v)
	if v.Links[0].State != "revoked" {
		t.Errorf("after checking now: %+v", v.Links[0].Status)
	}
}
