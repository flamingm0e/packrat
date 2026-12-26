package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"packrat/internal/auth"
	"packrat/internal/config"
	"packrat/internal/sys"
)

func login(t *testing.T, s *Server, user, pw string) string {
	t.Helper()
	rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", csrf: true, body: LoginRequest{Username: user, Password: pw}})
	if rec.Code != 200 {
		t.Fatalf("login %s: %d %s", user, rec.Code, rec.Body)
	}
	return cookieOf(rec)
}

func changePw(t *testing.T, s *Server, cookie string, q PasswordRequest) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, s, req{method: "POST", path: "/api/v1/me/password", csrf: true, cookie: cookie, body: q})
}

// An admin changes their own password: the current one is checked, the
// other sessions end and this one stays (owner, 2026-12-11).
func TestMePasswordAdmin(t *testing.T) {
	s, st := shareUserServer(t)
	here := login(t, s, "admin", "admin-pass-123")
	other := login(t, s, "admin", "admin-pass-123")
	robin := login(t, s, "robin", "smb-secret")

	if rec := changePw(t, s, here, PasswordRequest{Current: "wrong-pass-123", New: "new-admin-pass"}); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "bad_reauth") {
		t.Errorf("wrong current: %d %s", rec.Code, rec.Body)
	}
	if rec := changePw(t, s, here, PasswordRequest{Current: "admin-pass-123", New: "short"}); rec.Code != http.StatusBadRequest {
		t.Errorf("short new: %d %s", rec.Code, rec.Body)
	}
	rec := changePw(t, s, here, PasswordRequest{Current: "admin-pass-123", New: "new-admin-pass"})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ended":1`) {
		t.Fatalf("change: %d %s", rec.Code, rec.Body)
	}
	if u, _ := st.Users(); !auth.CheckPassword(u[0].PasswordHash, "new-admin-pass") {
		t.Error("the password wasn't changed")
	}
	if rec := do(t, s, req{method: "GET", path: "/api/v1/pools", cookie: here}); rec.Code != 200 {
		t.Errorf("this session ended: %d", rec.Code)
	}
	if rec := do(t, s, req{method: "GET", path: "/api/v1/pools", cookie: other}); rec.Code != 401 {
		t.Errorf("the other session stays: %d", rec.Code)
	}
	if rec := do(t, s, req{method: "GET", path: "/api/v1/files/shares", cookie: robin}); rec.Code == 401 {
		t.Error("another account's session ended")
	}
	// on the box there's no account: pkr admin passwd does it
	if rec := do(t, s, req{method: "POST", path: "/api/v1/me/password", local: true, body: PasswordRequest{Current: "x", New: "new-admin-pass2"}}); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "pkr admin passwd") {
		t.Errorf("local: %d %s", rec.Code, rec.Body)
	}
}

// A share user changes their SMB password, which is their web login too:
// smbpasswd gets it on stdin; read-only mode refuses it.
func TestMePasswordShareUser(t *testing.T) {
	s, st := shareUserServer(t)
	f := s.Accounts.Host.(*sys.Fake)
	f.OK = append(f.OK, "smbpasswd -a -s robin")
	here := login(t, s, "robin", "smb-secret")
	other := login(t, s, "robin", "smb-secret")
	if rec := changePw(t, s, here, PasswordRequest{Current: "smb-secret", New: "new-smb-secret"}); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "read_only") {
		t.Errorf("read-only mode: %d %s", rec.Code, rec.Body)
	}
	if err := s.Modes.Set(config.Managing); err != nil {
		t.Fatal(err)
	}
	if rec := changePw(t, s, here, PasswordRequest{Current: "not-it-at-all", New: "new-smb-secret"}); rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong current: %d %s", rec.Code, rec.Body)
	}
	if got := f.Stdin["smbpasswd -a -s robin"]; got != "" {
		t.Fatalf("smbpasswd ran after a wrong current password: %q", got)
	}
	rec := changePw(t, s, here, PasswordRequest{Current: "smb-secret", New: "new-smb-secret"})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ended":1`) {
		t.Fatalf("change: %d %s", rec.Code, rec.Body)
	}
	if got := f.Stdin["smbpasswd -a -s robin"]; got != "new-smb-secret\nnew-smb-secret\n" {
		t.Errorf("smbpasswd stdin = %q", got)
	}
	if rec := do(t, s, req{method: "GET", path: "/api/v1/files/shares", cookie: other}); rec.Code != 401 {
		t.Errorf("robin's other session stays: %d", rec.Code)
	}
	_ = st
}
