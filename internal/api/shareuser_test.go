package api

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"packrat/internal/accounts"
	"packrat/internal/auth"
	"packrat/internal/config"
	"packrat/internal/sys"
)

// Share users sign in with their SMB password and reach Files only.
func TestShareUserLogin(t *testing.T) {
	s, st := authServer(t)
	hash, _ := auth.HashPassword("admin-pass-123")
	st.SaveUser(config.User{Name: "admin", Role: "admin", PasswordHash: hash})
	st.UpdateAccounts(func(a []config.Account, g []config.Group) ([]config.Account, []config.Group, error) {
		return append(a, config.Account{Name: "robin", UID: 1001, SMB: true}, config.Account{Name: "alex", UID: 1002}), g, nil
	})
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "pdbedit-robin.txt"), []byte("robin:1001:XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX:"+auth.NTHash("smb-secret")+":[U          ]:LCT-0:\n"), 0o600)
	f := &sys.Fake{Dir: dir, Commands: map[string]string{"pdbedit -L -w robin": "pdbedit-robin.txt"}}
	s.Accounts = &accounts.Manager{Host: f, Store: st}

	if rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", csrf: true, body: LoginRequest{Username: "robin", Password: "wrong"}}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", rec.Code)
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", csrf: true, body: LoginRequest{Username: "alex", Password: ""}}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no SMB access: %d", rec.Code)
	}
	rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", csrf: true, body: LoginRequest{Username: "robin", Password: "smb-secret"}})
	if rec.Code != 200 {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	c := cookieOf(rec)
	if rec := do(t, s, req{method: "GET", path: "/api/v1/auth/state", cookie: c}); rec.Code != 200 || !contains(rec.Body.String(), `"role":"user"`) {
		t.Errorf("state: %s", rec.Body)
	}
	for _, p := range []string{"/api/v1/pools", "/api/v1/shares", "/api/v1/files/folders?path=/tank", "/api/v1/updates"} {
		if rec := do(t, s, req{method: "GET", path: p, cookie: c}); rec.Code != http.StatusForbidden {
			t.Errorf("%s: %d (a share user reaches Files only)", p, rec.Code)
		}
	}
	// the admin still logs in as before and isn't limited
	rec = do(t, s, req{method: "POST", path: "/api/v1/auth/login", csrf: true, body: LoginRequest{Username: "admin", Password: "admin-pass-123"}})
	if rec.Code != 200 {
		t.Fatalf("admin login: %d", rec.Code)
	}
	if rec := do(t, s, req{method: "GET", path: "/api/v1/pools", cookie: cookieOf(rec)}); rec.Code != 200 {
		t.Errorf("admin pools: %d", rec.Code)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// shareUserServer is a server with an admin (admin / admin-pass-123) and
// one share user, robin, who logs in with the SMB password smb-secret.
func shareUserServer(t *testing.T) (*Server, *config.Store) {
	t.Helper()
	s, st := authServer(t)
	hash, _ := auth.HashPassword("admin-pass-123")
	st.SaveUser(config.User{Name: "admin", Role: "admin", PasswordHash: hash})
	st.UpdateAccounts(func(a []config.Account, g []config.Group) ([]config.Account, []config.Group, error) {
		return append(a, config.Account{Name: "robin", UID: 1001, SMB: true}), g, nil
	})
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "pdbedit-robin.txt"), []byte("robin:1001:XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX:"+auth.NTHash("smb-secret")+":[U          ]:LCT-0:\n"), 0o600)
	f := &sys.Fake{Dir: dir, Commands: map[string]string{"pdbedit -L -w robin": "pdbedit-robin.txt"}}
	s.Accounts = &accounts.Manager{Host: f, Store: st}
	return s, st
}

func robinLogin(t *testing.T, s *Server) string {
	t.Helper()
	rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", csrf: true, body: LoginRequest{Username: "robin", Password: "smb-secret"}})
	if rec.Code != 200 {
		t.Fatalf("robin login: %d %s", rec.Code, rec.Body)
	}
	return cookieOf(rec)
}

// A share user's session ends as soon as the account can no longer log
// in: SMB access off, a service account, unmanaged or deleted (#156).
func TestShareUserSessionEndsWithAccess(t *testing.T) {
	for name, change := range map[string]func(*config.Account) bool{
		"SMB off":         func(a *config.Account) bool { a.SMB = false; return true },
		"service account": func(a *config.Account) bool { a.Service = true; return true },
		"removed":         func(a *config.Account) bool { return false },
	} {
		t.Run(name, func(t *testing.T) {
			s, st := shareUserServer(t)
			c := robinLogin(t, s)
			if rec := do(t, s, req{method: "GET", path: "/api/v1/files/places", cookie: c}); rec.Code == http.StatusUnauthorized {
				t.Fatalf("before the change: %d", rec.Code)
			}
			st.UpdateAccounts(func(a []config.Account, g []config.Group) ([]config.Account, []config.Group, error) {
				var out []config.Account
				for _, x := range a {
					if x.Name != "robin" || change(&x) {
						out = append(out, x)
					}
				}
				return out, g, nil
			})
			if rec := do(t, s, req{method: "GET", path: "/api/v1/files/places", cookie: c}); rec.Code != http.StatusUnauthorized {
				t.Fatalf("after the change: %d, want 401", rec.Code)
			}
			if rec := do(t, s, req{method: "GET", path: "/api/v1/auth/state", cookie: c}); contains(rec.Body.String(), `"user":"robin"`) {
				t.Errorf("auth state still shows robin: %s", rec.Body)
			}
			// the session is gone for good, not just refused once
			st.UpdateAccounts(func(a []config.Account, g []config.Group) ([]config.Account, []config.Group, error) {
				var out []config.Account
				for _, x := range a {
					if x.Name != "robin" {
						out = append(out, x)
					}
				}
				return append(out, config.Account{Name: "robin", UID: 1001, SMB: true}), g, nil
			})
			if rec := do(t, s, req{method: "GET", path: "/api/v1/files/places", cookie: c}); rec.Code != http.StatusUnauthorized {
				t.Errorf("an ended session came back with access: %d", rec.Code)
			}
		})
	}
}

// A share user's session keeps its role: an admin account created later
// with the same name doesn't turn it into an admin session (#156).
func TestShareUserSessionDoesNotBecomeAdmin(t *testing.T) {
	s, st := shareUserServer(t)
	c := robinLogin(t, s)
	hash, _ := auth.HashPassword("robin-admin-pass")
	st.SaveUser(config.User{Name: "robin", Role: "admin", PasswordHash: hash})
	if rec := do(t, s, req{method: "GET", path: "/api/v1/pools", cookie: c}); rec.Code != http.StatusForbidden {
		t.Errorf("pools: %d, want 403", rec.Code)
	}
	if rec := do(t, s, req{method: "GET", path: "/api/v1/auth/state", cookie: c}); !contains(rec.Body.String(), `"role":"user"`) {
		t.Errorf("state: %s", rec.Body)
	}
	// nor can it set up two-factor login for the admin called robin
	for _, p := range []string{"/api/v1/me/totp/begin", "/api/v1/me/totp/enable"} {
		if rec := do(t, s, req{method: "POST", path: p, csrf: true, cookie: c, body: AccountRequest{Secret: "JBSWY3DPEHPK3PXP", Code: "000000"}}); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", p, rec.Code)
		}
	}
}

// An admin's session ends when the admin account is gone, and an admin's
// password change leaves a share user with the same name logged in.
func TestAdminSessionEndsWithAccount(t *testing.T) {
	s, st := shareUserServer(t)
	rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", csrf: true, body: LoginRequest{Username: "admin", Password: "admin-pass-123"}})
	c := cookieOf(rec)
	robin := robinLogin(t, s)
	s.Auth.Sessions.DeleteRole("robin", auth.RoleAdmin) // an admin robin's password changed
	if rec := do(t, s, req{method: "GET", path: "/api/v1/files/places", cookie: robin}); rec.Code == http.StatusUnauthorized {
		t.Errorf("share user robin logged out by an admin password change: %d", rec.Code)
	}
	// Packrat has no route to delete an admin; one renamed or removed by
	// hand in users.toml is gone all the same.
	if err := st.UpdateUser("admin", func(u *config.User) error { u.Name = "admin2"; return nil }); err != nil {
		t.Fatal(err)
	}
	if rec := do(t, s, req{method: "GET", path: "/api/v1/pools", cookie: c}); rec.Code != http.StatusUnauthorized {
		t.Errorf("pools after the admin account is gone: %d, want 401", rec.Code)
	}
}

// Changes that end a share user's sessions (#156).
func TestEndsSessions(t *testing.T) {
	no, yes := false, true
	for _, c := range []struct {
		q    accounts.Request
		want int
	}{
		{accounts.Request{Kind: "user", Action: "delete", Name: "robin"}, 1},
		{accounts.Request{Kind: "user", Action: "unmanage", Names: []string{"robin", "sam"}}, 2},
		{accounts.Request{Kind: "user", Action: "set", Name: "robin", NewPassword: true}, 1},
		{accounts.Request{Kind: "user", Action: "set", Name: "robin", SMB: &no}, 1},
		{accounts.Request{Kind: "user", Action: "set", Name: "robin", Service: &yes}, 1},
		{accounts.Request{Kind: "user", Action: "set", Name: "robin", SMB: &yes}, 0},
		{accounts.Request{Kind: "user", Action: "set", Name: "robin", Service: &no}, 0},
		{accounts.Request{Kind: "user", Action: "create", Name: "robin"}, 0},
		{accounts.Request{Kind: "group", Action: "delete", Name: "robin"}, 0},
	} {
		if got := c.q.EndsSessions(); len(got) != c.want {
			t.Errorf("%+v: %v, want %d names", c.q, got, c.want)
		}
	}
}

// Every login runs the share-user check, whether the name is a share
// user, an admin, someone unmanaged or nobody, so its time doesn't tell
// them apart (#165).
func TestLoginRunsTheSameChecksForEveryName(t *testing.T) {
	s, st := shareUserServer(t)
	st.UpdateAccounts(func(a []config.Account, g []config.Group) ([]config.Account, []config.Group, error) {
		return append(a, config.Account{Name: "alex", UID: 1002}), g, nil // managed, no SMB
	})
	f := s.Accounts.Host.(*sys.Fake)
	for _, name := range []string{"robin", "admin", "alex", "nobody-here"} {
		f.Calls = nil
		do(t, s, req{method: "POST", path: "/api/v1/auth/login", csrf: true, body: LoginRequest{Username: name, Password: "wrong-password"}})
		ran := false
		for _, c := range f.Calls {
			ran = ran || c == "pdbedit -L -w "+name
		}
		if !ran {
			t.Errorf("%s: no pdbedit check (calls %v)", name, f.Calls)
		}
	}
	// and the right SMB password still logs in only a managed share user
	// with SMB on: alex has a Samba password but no SMB access
	s.Auth.Throttle = &auth.Throttle{} // the wrong passwords above count
	dir := f.Dir
	os.WriteFile(filepath.Join(dir, "pdbedit-alex.txt"), []byte("alex:1002:XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX:"+auth.NTHash("alex-secret")+":[U          ]:LCT-0:\n"), 0o600)
	f.Commands["pdbedit -L -w alex"] = "pdbedit-alex.txt"
	if rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", csrf: true, body: LoginRequest{Username: "alex", Password: "alex-secret"}}); rec.Code != http.StatusUnauthorized {
		t.Errorf("alex, without SMB access: %d", rec.Code)
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", csrf: true, body: LoginRequest{Username: "robin", Password: "smb-secret"}}); rec.Code != 200 {
		t.Errorf("robin: %d", rec.Code)
	}
}
