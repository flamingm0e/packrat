package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"packrat/internal/auth"
)

func TestSetupFlow(t *testing.T) {
	s, st := authServer(t)
	s.Setup = &Setup{Store: st}
	state := func(cookie string) AuthState {
		var a AuthState
		json.NewDecoder(do(t, s, req{method: "GET", path: "/api/v1/auth/state", cookie: cookie}).Body).Decode(&a)
		return a
	}
	if a := state(""); a.AdminExists || a.Setup != "code" {
		t.Fatalf("fresh install: %+v", a)
	}

	// The code is only for the box: the network can't read it.
	if rec := do(t, s, req{method: "GET", path: "/api/v1/setup/code"}); rec.Code != 401 {
		t.Errorf("code over the network without session: %d", rec.Code)
	}
	rec := do(t, s, req{method: "GET", path: "/api/v1/setup/code", local: true})
	var c struct{ Code string }
	json.NewDecoder(rec.Body).Decode(&c)
	if rec.Code != 200 || len(c.Code) != 9 || c.Code[4] != '-' {
		t.Fatalf("code: %d %q", rec.Code, c.Code)
	}

	// Wrong codes are refused and throttled like logins.
	if rec := do(t, s, req{method: "POST", path: "/api/v1/setup/begin", csrf: true, body: SetupRequest{Code: "AAAA-AAAA"}}); rec.Code != 401 {
		t.Errorf("wrong code: %d", rec.Code)
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/setup/begin", body: SetupRequest{Code: c.Code}}); rec.Code != 403 {
		t.Errorf("without X-Packrat: %d", rec.Code)
	}
	// Case, spaces and the hyphen don't matter.
	typed := strings.ToLower(strings.ReplaceAll(c.Code, "-", " "))
	if rec := do(t, s, req{method: "POST", path: "/api/v1/setup/begin", csrf: true, body: SetupRequest{Code: typed}}); rec.Code != 200 {
		t.Errorf("begin: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/setup/admin", csrf: true, body: SetupRequest{Code: c.Code, Username: "admin", Password: "short"}}); rec.Code != 400 {
		t.Errorf("weak password: %d", rec.Code)
	}
	rec = do(t, s, req{method: "POST", path: "/api/v1/setup/admin", csrf: true, body: SetupRequest{Code: c.Code, Username: "admin", Password: "correct horse battery"}})
	cookie := cookieOf(rec)
	if rec.Code != 200 || cookie == "" {
		t.Fatalf("admin: %d %s", rec.Code, rec.Body)
	}
	if a := state(cookie); !a.AdminExists || a.User != "admin" || a.Setup != "wizard" {
		t.Errorf("after admin: %+v", a)
	}
	// The code is spent: no second admin, no code to show.
	if rec := do(t, s, req{method: "POST", path: "/api/v1/setup/admin", csrf: true, body: SetupRequest{Code: c.Code, Username: "eve", Password: "correct horse battery"}}); rec.Code != 409 {
		t.Errorf("second admin: %d", rec.Code)
	}
	if rec := do(t, s, req{method: "GET", path: "/api/v1/setup/code", local: true}); rec.Code != 409 {
		t.Errorf("code after admin: %d", rec.Code)
	}

	// Two-factor login for the logged-in account itself.
	var b struct{ Secret, URL string }
	rec = do(t, s, req{method: "POST", path: "/api/v1/me/totp/begin", csrf: true, cookie: cookie})
	json.NewDecoder(rec.Body).Decode(&b)
	if rec.Code != 200 || b.Secret == "" || !strings.Contains(b.URL, "admin") {
		t.Fatalf("totp begin: %d %+v", rec.Code, b)
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/me/totp/enable", csrf: true, cookie: cookie, body: AccountRequest{Secret: b.Secret, Code: "000000"}}); rec.Code != 400 {
		t.Errorf("wrong totp: %d", rec.Code)
	}
	code, _ := auth.TOTPCode(b.Secret, time.Now())
	if rec := do(t, s, req{method: "POST", path: "/api/v1/me/totp/enable", csrf: true, cookie: cookie, body: AccountRequest{Secret: b.Secret, Code: code}}); rec.Code != 200 {
		t.Errorf("totp enable: %d %s", rec.Code, rec.Body)
	}
	if u, _ := s.findUser("admin"); u == nil || u.TOTPSecret != b.Secret {
		t.Errorf("secret not saved")
	}
	if a := state(cookie); a.User != "admin" {
		t.Errorf("the session survives turning TOTP on: %+v", a)
	}

	if rec := do(t, s, req{method: "POST", path: "/api/v1/setup/finish", csrf: true}); rec.Code != 401 {
		t.Errorf("finish without session: %d", rec.Code)
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/setup/finish", csrf: true, cookie: cookie}); rec.Code != 200 {
		t.Errorf("finish: %d", rec.Code)
	}
	if a := state(cookie); a.Setup != "" {
		t.Errorf("after finish: %+v", a)
	}
}

// An admin made with pkr admin init never sees the wizard.
func TestSetupAfterAdminInit(t *testing.T) {
	s, st := authServer(t)
	s.Setup = &Setup{Store: st}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/admin/init", local: true, body: AccountRequest{Username: "admin", Password: "correct horse battery"}}); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	var a AuthState
	json.NewDecoder(do(t, s, req{method: "GET", path: "/api/v1/auth/state"}).Body).Decode(&a)
	if a.Setup != "" {
		t.Errorf("setup = %q", a.Setup)
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/setup/begin", csrf: true, body: SetupRequest{Code: "AAAA-AAAA"}}); rec.Code != 409 {
		t.Errorf("begin with an admin: %d", rec.Code)
	}
}
