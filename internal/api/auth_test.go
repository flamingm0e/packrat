package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"packrat/internal/auth"
	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/netstat"
	"packrat/internal/status"
)

func authServer(t *testing.T) (*Server, *config.Store) {
	t.Helper()
	st := &config.Store{Dir: t.TempDir()}
	m := &Modes{Store: st}
	if err := m.Load(); err != nil {
		t.Fatal(err)
	}
	s := &Server{
		Status:    func() status.Status { return status.Status{Hostname: "vault-dev"} },
		Inventory: func(context.Context) (*inventory.Inventory, error) { return &inventory.Inventory{}, nil },
		Network:   func() netstat.Throughput { return netstat.Throughput{} },
		Auth:      &Auth{Store: st, Sessions: &auth.Sessions{}, Throttle: &auth.Throttle{}, Hostname: "vault-dev"},
		Modes:     m,
	}
	return s, st
}

type req struct {
	method, path string
	body         any
	local, csrf  bool
	cookie       string
}

func do(t *testing.T, s *Server, q req) *httptest.ResponseRecorder {
	t.Helper()
	var b bytes.Buffer
	if q.body != nil {
		json.NewEncoder(&b).Encode(q.body)
	}
	r := httptest.NewRequest(q.method, q.path, &b)
	r.RemoteAddr = "192.168.1.50:5000"
	if q.local {
		r = r.WithContext(WithLocal(r.Context()))
	}
	if q.csrf {
		r.Header.Set("X-Packrat", "1")
	}
	if q.cookie != "" {
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: q.cookie})
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, r)
	return rec
}

func cookieOf(rec *httptest.ResponseRecorder) string {
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			return c.Value
		}
	}
	return ""
}

func TestLoginFlow(t *testing.T) {
	s, _ := authServer(t)
	if rec := do(t, s, req{method: "GET", path: "/api/v1/pools"}); rec.Code != 401 {
		t.Fatalf("network request without session: %d", rec.Code)
	}
	if rec := do(t, s, req{method: "GET", path: "/api/v1/pools", local: true}); rec.Code != 200 {
		t.Fatalf("local socket should be trusted: %d", rec.Code)
	}
	var st AuthState
	json.Unmarshal(do(t, s, req{method: "GET", path: "/api/v1/auth/state"}).Body.Bytes(), &st)
	if st.AdminExists || st.Mode != "read-only" {
		t.Errorf("fresh state: %+v", st)
	}
	// admin init: only locally, only once.
	init := AccountRequest{Username: "admin", Password: "correct horse battery"}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/admin/init", body: init, csrf: true}); rec.Code != 401 && rec.Code != 403 {
		t.Errorf("admin init over the network must be refused: %d", rec.Code)
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/admin/init", body: init, local: true}); rec.Code != 200 {
		t.Fatalf("admin init: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/admin/init", body: init, local: true}); rec.Code != 409 {
		t.Errorf("second admin init: %d", rec.Code)
	}
	// Login needs the CSRF header.
	login := LoginRequest{Username: "admin", Password: "correct horse battery"}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", body: login}); rec.Code != 403 {
		t.Errorf("login without X-Packrat: %d", rec.Code)
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", body: LoginRequest{Username: "admin", Password: "wrong password!!"}, csrf: true}); rec.Code != 401 {
		t.Errorf("wrong password: %d", rec.Code)
	}
	rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", body: login, csrf: true})
	tok := cookieOf(rec)
	if rec.Code != 200 || tok == "" {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	c := rec.Result().Cookies()[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode {
		t.Errorf("cookie flags: %+v", c)
	}
	if rec := do(t, s, req{method: "GET", path: "/api/v1/pools", cookie: tok}); rec.Code != 200 {
		t.Errorf("with session: %d", rec.Code)
	}
	do(t, s, req{method: "POST", path: "/api/v1/auth/logout", cookie: tok, csrf: true})
	if rec := do(t, s, req{method: "GET", path: "/api/v1/pools", cookie: tok}); rec.Code != 401 {
		t.Errorf("after logout: %d", rec.Code)
	}
}

func TestTOTPLogin(t *testing.T) {
	s, st := authServer(t)
	now := time.Unix(1_800_000_000, 0)
	s.Auth.Now = func() time.Time { return now }
	hash, _ := auth.HashPassword("correct horse battery")
	secret, _ := auth.NewTOTPSecret()
	st.SaveUser(config.User{Name: "admin", Role: "admin", PasswordHash: hash, TOTPSecret: secret})
	login := LoginRequest{Username: "admin", Password: "correct horse battery"}
	rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", body: login, csrf: true})
	if rec.Code != 401 || !strings.Contains(rec.Body.String(), "totp_required") {
		t.Fatalf("password only: %d %s", rec.Code, rec.Body)
	}
	login.Code, _ = auth.TOTPCode(secret, now)
	if rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", body: login, csrf: true}); rec.Code != 200 {
		t.Errorf("with code: %d %s", rec.Code, rec.Body)
	}
}

func TestThrottledLogin(t *testing.T) {
	s, _ := authServer(t)
	bad := LoginRequest{Username: "admin", Password: "nope nope nope"}
	var last int
	for i := 0; i < 6; i++ {
		last = do(t, s, req{method: "POST", path: "/api/v1/auth/login", body: bad, csrf: true}).Code
	}
	if last != 429 {
		t.Errorf("after repeated failures: %d", last)
	}
}

func TestReadOnlyModeBlocksChanges(t *testing.T) {
	s, _ := authServer(t)
	h := s.changes(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest("POST", "/x", nil))
	if rec.Code != 409 {
		t.Errorf("read-only should refuse changes: %d", rec.Code)
	}
	// Switching to managing needs the confirmation word.
	if rec := do(t, s, req{method: "POST", path: "/api/v1/mode", body: ModeRequest{Mode: "managing"}, local: true}); rec.Code != 400 {
		t.Errorf("without confirm: %d", rec.Code)
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/mode", body: ModeRequest{Mode: "managing", Confirm: "MANAGE"}, local: true}); rec.Code != 200 {
		t.Fatalf("switch: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest("POST", "/x", nil))
	if rec.Code != 204 {
		t.Errorf("managing should allow changes: %d", rec.Code)
	}
	// The mode survives a restart (it's in packrat.toml).
	m2 := &Modes{Store: s.Modes.Store}
	m2.Load()
	if m2.Get() != config.Managing {
		t.Errorf("mode not persisted: %s", m2.Get())
	}
	// --read-only wins and cannot be switched off at runtime.
	m2.ForcedReadOnly = true
	if m2.Get() != config.ReadOnly || m2.Set(config.Managing) == nil {
		t.Error("--read-only must not be overridable")
	}
}

// With two-factor login on, a session alone can't replace the secret: it
// takes the current code (once only) or the password, throttled (#163).
func TestMeTOTPReplaceNeedsReauth(t *testing.T) {
	s, st := authServer(t)
	s.Setup = &Setup{Store: st}
	now := time.Unix(1_800_000_000, 0)
	s.Auth.Now = func() time.Time { return now }
	hash, _ := auth.HashPassword("correct horse battery")
	old, _ := auth.NewTOTPSecret()
	st.SaveUser(config.User{Name: "admin", Role: "admin", PasswordHash: hash, TOTPSecret: old})
	code, _ := auth.TOTPCode(old, now)
	rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", csrf: true, body: LoginRequest{Username: "admin", Password: "correct horse battery", Code: code}})
	if rec.Code != 200 {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	c := cookieOf(rec)
	secretNow := func() string { u, _ := st.Users(); return u[0].TOTPSecret }
	enable := func(q AccountRequest) *httptest.ResponseRecorder {
		return do(t, s, req{method: "POST", path: "/api/v1/me/totp/enable", csrf: true, cookie: c, body: q})
	}
	fresh, _ := auth.NewTOTPSecret()

	now = now.Add(30 * time.Second)
	newCode, _ := auth.TOTPCode(fresh, now)
	if rec := enable(AccountRequest{Secret: fresh, Code: newCode}); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "reauth_required") {
		t.Errorf("no current code or password: %d %s", rec.Code, rec.Body)
	}
	if rec := enable(AccountRequest{Secret: fresh, Code: newCode, Current: "000000"}); rec.Code != http.StatusUnauthorized {
		t.Errorf("a wrong current code: %d %s", rec.Code, rec.Body)
	}
	if rec := enable(AccountRequest{Secret: fresh, Code: newCode, Password: "wrong wrong wrong"}); rec.Code != http.StatusUnauthorized {
		t.Errorf("a wrong password: %d %s", rec.Code, rec.Body)
	}
	if secretNow() != old {
		t.Fatal("the secret was replaced without the current code or password")
	}

	// the current code from the authenticator works
	cur, _ := auth.TOTPCode(old, now)
	if rec := enable(AccountRequest{Secret: fresh, Code: newCode, Current: cur}); rec.Code != 200 {
		t.Fatalf("with the current code: %d %s", rec.Code, rec.Body)
	}
	if secretNow() != fresh {
		t.Fatal("the secret wasn't replaced")
	}
	// the codes used are used: not again for a login in their window
	if rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", csrf: true, body: LoginRequest{Username: "admin", Password: "correct horse battery", Code: newCode}}); rec.Code == 200 {
		t.Error("the code that turned the new secret on logged in again")
	}

	// so does the password
	now = now.Add(time.Minute)
	other, _ := auth.NewTOTPSecret()
	otherCode, _ := auth.TOTPCode(other, now)
	if rec := enable(AccountRequest{Secret: other, Code: otherCode, Password: "correct horse battery"}); rec.Code != 200 {
		t.Fatalf("with the password: %d %s", rec.Code, rec.Body)
	}

	// and guessing is throttled like a login
	throttled := false
	for range 8 {
		if rec := enable(AccountRequest{Secret: other, Code: otherCode, Password: "guess guess guess"}); rec.Code == http.StatusTooManyRequests {
			throttled = true
			break
		}
	}
	if !throttled {
		t.Error("wrong passwords weren't throttled")
	}
}

// Without two-factor login yet (the setup wizard), the code alone turns
// it on, as before; that code can't log in again.
func TestMeTOTPFirstTime(t *testing.T) {
	s, st := authServer(t)
	s.Setup = &Setup{Store: st}
	now := time.Unix(1_800_000_000, 0)
	s.Auth.Now = func() time.Time { return now }
	hash, _ := auth.HashPassword("correct horse battery")
	st.SaveUser(config.User{Name: "admin", Role: "admin", PasswordHash: hash})
	rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", csrf: true, body: LoginRequest{Username: "admin", Password: "correct horse battery"}})
	c := cookieOf(rec)
	secret, _ := auth.NewTOTPSecret()
	code, _ := auth.TOTPCode(secret, now)
	if rec := do(t, s, req{method: "POST", path: "/api/v1/me/totp/enable", csrf: true, cookie: c, body: AccountRequest{Secret: secret, Code: code}}); rec.Code != 200 {
		t.Fatalf("enable: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", csrf: true, body: LoginRequest{Username: "admin", Password: "correct horse battery", Code: code}}); rec.Code == 200 {
		t.Error("the code that turned two-factor login on logged in again")
	}
}

func TestShellAccessEnds(t *testing.T) {
	s := &Server{Modes: &Modes{mode: config.Managing}, Auth: &Auth{Sessions: &auth.Sessions{}}}
	tok, err := s.Auth.Sessions.New("admin", auth.RoleAdmin, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	active := func() bool { return s.shellAllowed(false, &http.Cookie{Value: tok}, "admin", false) }
	if !active() {
		t.Fatal("valid shell denied")
	}
	s.Modes.mode = config.ReadOnly
	if active() {
		t.Fatal("still writable in read-only mode")
	}
	s.Modes.mode = config.Managing
	s.Auth.Sessions.Delete(tok)
	if active() {
		t.Fatal("still writable after logout")
	}
}

// #213: typing in a shell keeps the login alive; a quiet shell doesn't.
func TestShellTypingKeepsLogin(t *testing.T) {
	now := time.Now()
	s := &Server{Modes: &Modes{mode: config.Managing}, Auth: &Auth{Sessions: &auth.Sessions{Idle: time.Hour}, Now: func() time.Time { return now }}}
	tok, err := s.Auth.Sessions.New("admin", auth.RoleAdmin, now)
	if err != nil {
		t.Fatal(err)
	}
	c := &http.Cookie{Value: tok}
	for range 3 { // three hours of typing, every 40 minutes
		now = now.Add(40 * time.Minute)
		if !s.shellAllowed(false, c, "admin", true) {
			t.Fatal("an active shell lost its login")
		}
	}
	now = now.Add(50 * time.Minute)
	if !s.shellAllowed(false, c, "admin", false) {
		t.Fatal("the login expired before its idle limit")
	}
	now = now.Add(20 * time.Minute)
	if s.shellAllowed(false, c, "admin", false) {
		t.Fatal("the timer kept an idle login alive")
	}
}

// Through the reverse proxy on the NAS (2026-12-21): each client's failed
// logins count against its own address, the one Caddy forwards, not
// against 127.0.0.1 for everyone. A forwarded address from anywhere but
// the NAS itself isn't believed.
func TestLoginThrottleBehindProxy(t *testing.T) {
	s, st := authServer(t)
	hash, _ := auth.HashPassword("admin-pass-123")
	st.SaveUser(config.User{Name: "admin", Role: "admin", PasswordHash: hash})
	try := func(remote, xff, pw string) int {
		b, _ := json.Marshal(LoginRequest{Username: "admin", Password: pw})
		r := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewReader(b))
		r.RemoteAddr = remote
		r.Header.Set("X-Packrat", "1")
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, r)
		return rec.Code
	}
	for range 6 {
		try("127.0.0.1:40000", "192.168.1.66", "wrong")
	}
	if code := try("127.0.0.1:40000", "192.168.1.66", "admin-pass-123"); code != http.StatusTooManyRequests {
		t.Errorf("the failing client wasn't throttled: %d", code)
	}
	if code := try("127.0.0.1:40001", "192.168.1.50", "admin-pass-123"); code != 200 {
		t.Errorf("another client through the proxy: %d", code)
	}
	// a client on the LAN can't step around its own limit with the header
	for range 6 {
		try("192.168.1.77:5000", "", "wrong")
	}
	if code := try("192.168.1.77:5000", "10.0.0.9", "admin-pass-123"); code != http.StatusTooManyRequests {
		t.Errorf("a forged X-Forwarded-For was believed: %d", code)
	}
}
