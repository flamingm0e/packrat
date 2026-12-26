package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"packrat/internal/auth"
	"packrat/internal/config"
	"packrat/internal/restic"
	"packrat/internal/sys"
)

// The recovery sheet: a session isn't enough. The password is asked, then
// the code (once only), and failed tries are throttled; pkr on the NAS
// isn't asked.
func TestSettingsSheetNeedsPassword(t *testing.T) {
	s, st := authServer(t)
	now := time.Unix(1_800_000_000, 0)
	s.Auth.Now = func() time.Time { return now }
	hash, _ := auth.HashPassword("correct horse battery")
	secret, _ := auth.NewTOTPSecret()
	if err := st.SaveUser(config.User{Name: "admin", Role: "admin", PasswordHash: hash, TOTPSecret: secret}); err != nil {
		t.Fatal(err)
	}
	f := &sys.Fake{Written: map[string]string{sys.ResticPasswordFile("home-nas"): "sheet-secret\n"}}
	s.Restic = &restic.Manager{Host: f, Store: st}
	if err := st.SaveBackups(config.Backups{Repos: []config.ResticRepo{{Name: "home-nas", Repo: config.Repo{Kind: "local", Path: "/tank/restic"}}},
		Settings: &config.SettingsBackup{Repositories: []string{"home-nas"}, Time: "03:10", Keep: config.Keep{Daily: 14}}}); err != nil {
		t.Fatal(err)
	}
	code := func() string { c, _ := auth.TOTPCode(secret, now); return c }
	rec := do(t, s, req{method: "POST", path: "/api/v1/auth/login", csrf: true, body: LoginRequest{Username: "admin", Password: "correct horse battery", Code: code()}})
	if rec.Code != 200 {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	cookie := cookieOf(rec)
	sheet := func(q SheetRequest) (int, string) {
		rec := do(t, s, req{method: "POST", path: "/api/v1/settings-backup/sheet", csrf: true, cookie: cookie, body: q})
		return rec.Code, rec.Body.String()
	}
	now = now.Add(time.Minute)
	for _, x := range []struct {
		q    SheetRequest
		want string
	}{{SheetRequest{}, "bad_reauth"}, {SheetRequest{Password: "wrong"}, "bad_reauth"}, {SheetRequest{Password: "correct horse battery"}, "totp_required"},
		{SheetRequest{Password: "correct horse battery", Code: "000000"}, "bad_totp"}} {
		if c, b := sheet(x.q); c != http.StatusUnauthorized || !strings.Contains(b, x.want) || strings.Contains(b, "sheet-secret") {
			t.Errorf("%+v = %d %s", x.q, c, b)
		}
		now = now.Add(time.Hour) // past the throttle
	}
	used := code()
	if c, b := sheet(SheetRequest{Password: "correct horse battery", Code: used}); c != 200 || !strings.Contains(b, "sheet-secret") {
		t.Errorf("right = %d %s", c, b)
	}
	if c, _ := sheet(SheetRequest{Password: "correct horse battery", Code: used}); c != http.StatusUnauthorized {
		t.Error("a code opens it once")
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/settings-backup/sheet", csrf: true, body: SheetRequest{Password: "correct horse battery"}}); rec.Code != http.StatusUnauthorized {
		t.Errorf("without a session: %d", rec.Code)
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/settings-backup/sheet", local: true, body: SheetRequest{}}); rec.Code != 200 {
		t.Errorf("pkr: %d %s", rec.Code, rec.Body)
	}
}
