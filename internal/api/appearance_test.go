package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"packrat/internal/config"
)

// System › Appearance (owner, 2026-12-11): the default theme and the fonts
// for everyone, saved in packrat.toml, returned by the public auth state
// (the login page uses them), allowed in read-only mode.
func TestSetAppearance(t *testing.T) {
	s, st := shareUserServer(t)
	admin := login(t, s, "admin", "admin-pass-123")
	state := func() AuthState {
		var a AuthState
		json.Unmarshal(do(t, s, req{method: "GET", path: "/api/v1/auth/state"}).Body.Bytes(), &a)
		return a
	}
	if a := state(); a.Theme != "aurora" || a.Fonts != "inter" {
		t.Errorf("defaults: %+v", a)
	}
	if s.Modes.Get() != config.ReadOnly {
		t.Fatal("the test means read-only mode")
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/appearance", csrf: true, cookie: admin, body: AppearanceRequest{Theme: "sand", Fonts: "atkinson"}}); rec.Code != 200 {
		t.Fatalf("set: %d %s", rec.Code, rec.Body)
	}
	if a := state(); a.Theme != "sand" || a.Fonts != "atkinson" {
		t.Errorf("after: %+v", a)
	}
	// one alone keeps the other
	do(t, s, req{method: "POST", path: "/api/v1/appearance", csrf: true, cookie: admin, body: AppearanceRequest{Theme: "contrast"}})
	if a := state(); a.Theme != "contrast" || a.Fonts != "atkinson" {
		t.Errorf("theme alone: %+v", a)
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/appearance", csrf: true, cookie: admin, body: AppearanceRequest{Fonts: "comic"}}); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "unknown fonts") {
		t.Errorf("unknown fonts: %d %s", rec.Code, rec.Body)
	}
	// a share user can't change it
	robin := login(t, s, "robin", "smb-secret")
	if rec := do(t, s, req{method: "POST", path: "/api/v1/appearance", csrf: true, cookie: robin, body: AppearanceRequest{Theme: "dusk"}}); rec.Code == 200 {
		t.Error("a share user changed the appearance")
	}
	// the mode survives (settings are rewritten as a whole)
	if set, _ := st.Settings(); set.Mode != config.ReadOnly || set.Appearance.Theme != "contrast" {
		t.Errorf("settings: %+v", set)
	}
}
