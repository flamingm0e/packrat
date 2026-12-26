package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"packrat/internal/apps"
)

// Overview › Apps (owner, 2026-12-13): works in read-only mode (Packrat's
// own apps.toml), admins only, and icons are served as pictures that
// can't run anything.
func TestAppsRoutes(t *testing.T) {
	s, st := shareUserServer(t)
	icons := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusForbidden) }))
	defer icons.Close()
	s.Apps = &apps.Manager{Store: st, IconDir: t.TempDir(), IconBase: icons.URL}
	admin := login(t, s, "admin", "admin-pass-123")

	rec := do(t, s, req{method: "POST", path: "/api/v1/apps/add", csrf: true, cookie: admin, body: apps.AddRequest{Name: "Router", URL: "https://192.168.1.1"}})
	if rec.Code != 200 {
		t.Fatalf("add in read-only mode: %d %s", rec.Code, rec.Body)
	}
	var res apps.Result
	json.Unmarshal(rec.Body.Bytes(), &res)
	if res.App.ID != "router" || res.App.Icon != "" || res.IconNote == "" {
		t.Fatalf("added %+v", res)
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/apps/add", csrf: true, cookie: admin, body: apps.AddRequest{Name: "X", URL: "ftp://x"}}); rec.Code != 400 {
		t.Fatalf("bad url: %d", rec.Code)
	}
	if rec := do(t, s, req{method: "GET", path: "/api/v1/apps/candidates", cookie: admin}); rec.Code != 400 {
		t.Fatalf("candidates without Docker: %d", rec.Code)
	}

	// upload: the body is the picture
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)
	r := httptest.NewRequest("POST", "/api/v1/apps/router/icon", bytes.NewReader(png))
	r.RemoteAddr = "192.168.1.50:5000"
	r.Header.Set("X-Packrat", "1")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: admin})
	up := httptest.NewRecorder()
	s.Handler().ServeHTTP(up, r)
	if up.Code != 200 {
		t.Fatalf("upload: %d %s", up.Code, up.Body)
	}
	got := do(t, s, req{method: "GET", path: "/api/v1/apps/router/icon", cookie: admin})
	if got.Code != 200 || got.Header().Get("Content-Type") != "image/png" || got.Header().Get("X-Content-Type-Options") != "nosniff" || got.Header().Get("Content-Security-Policy") == "" || !bytes.Equal(got.Body.Bytes(), png) {
		t.Fatalf("icon: %d %v", got.Code, got.Header())
	}
	if rec := do(t, s, req{method: "GET", path: "/api/v1/app-icons/jellyfin.png", cookie: admin}); rec.Code != 404 {
		t.Fatalf("an icon not downloaded: %d", rec.Code)
	}

	var l apps.List
	json.Unmarshal(do(t, s, req{method: "GET", path: "/api/v1/apps", cookie: admin}).Body.Bytes(), &l)
	if len(l.Apps) != 1 || l.Docker || l.Apps[0].IconURL == "" {
		t.Fatalf("list %+v", l)
	}

	// a share user sees only Files
	robin := robinLogin(t, s)
	if rec := do(t, s, req{method: "GET", path: "/api/v1/apps", cookie: robin}); rec.Code == 200 {
		t.Fatal("a share user listed the apps")
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/apps/remove", csrf: true, cookie: robin, body: AppRef{ID: "router"}}); rec.Code == 200 {
		t.Fatal("a share user removed an app")
	}

	if rec := do(t, s, req{method: "POST", path: "/api/v1/apps/remove", csrf: true, cookie: admin, body: AppRef{ID: "router"}}); rec.Code != 200 {
		t.Fatalf("remove: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, s, req{method: "GET", path: "/api/v1/apps/router/icon", cookie: admin}); rec.Code != 404 {
		t.Fatalf("icon after remove: %d", rec.Code)
	}
}
