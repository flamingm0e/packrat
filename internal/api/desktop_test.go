package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"packrat/internal/auth"
	"packrat/internal/config"
)

func testDesktop() config.Desktop {
	return config.Desktop{
		Home: "icons", ShowApps: true, ShowShortcuts: true, IconSize: "m", Arrange: "grid",
		IconPos:   map[string]config.IconPos{"share:media": {X: 20, Y: 40}},
		Wallpaper: "dots", WallpaperFit: "fill", WallpaperDim: 20, Dock: "bottom", DockMagnify: true,
		Pinned:    []string{"files"},
		Shortcuts: []config.DesktopShortcut{{ID: "c1", Name: "Router", URL: "https://192.168.1.1"}},
		Widgets:   []config.DesktopWidget{{ID: "w1", Type: "health", X: 0, Y: 0, W: 12, H: 2}, {ID: "w2", Type: "note", X: 0, Y: 2, W: 4, H: 3, Text: "Order a disk"}},
	}
}

func desktopOf(t *testing.T, s *Server, cookie, path string) DesktopView {
	t.Helper()
	rec := do(t, s, req{method: "GET", path: path, cookie: cookie})
	if rec.Code != 200 {
		t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
	}
	var v DesktopView
	json.Unmarshal(rec.Body.Bytes(), &v)
	return v
}

func upload(t *testing.T, s *Server, cookie string, b []byte) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", "/api/v1/me/desktop/wallpaper", bytes.NewReader(b))
	r.RemoteAddr = "192.168.1.50:5000"
	r.Header.Set("X-Packrat", "1")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, r)
	return rec
}

// The desktop (owner, 2026-12-14): the NAS holds each person's desktop,
// share users' included; admins set a default for people without their
// own; all of it works in read-only mode.
func TestDesktop(t *testing.T) {
	s, st := shareUserServer(t)
	s.WallpaperDir = t.TempDir()
	admin := login(t, s, "admin", "admin-pass-123")
	robin := robinLogin(t, s)
	if s.Modes.Get() != config.ReadOnly {
		t.Fatal("the test means read-only mode")
	}

	// nothing saved: the UI's built-in desktop
	if v := desktopOf(t, s, robin, "/api/v1/me/desktop"); v.Source != "none" || v.Desktop != nil || v.Wallpaper {
		t.Errorf("fresh: %+v", v)
	}
	// robin saves theirs
	d := testDesktop()
	if rec := do(t, s, req{method: "POST", path: "/api/v1/me/desktop", csrf: true, cookie: robin, body: d}); rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if v := desktopOf(t, s, robin, "/api/v1/me/desktop"); v.Source != "own" || v.Desktop.Wallpaper != "dots" || v.Desktop.IconPos["share:media"].Y != 40 || len(v.Desktop.Shortcuts) != 1 {
		t.Errorf("saved: %+v", v)
	}
	// it's in users/, apart from an admin who might have the same name
	if _, ok, _ := st.Desktop("user", "robin"); !ok {
		t.Error("not in desktops/users/robin.toml")
	}
	if _, ok, _ := st.Desktop("admin", "robin"); ok {
		t.Error("saved as an admin's")
	}

	// bad values are refused
	for _, bad := range []func(*config.Desktop){
		func(d *config.Desktop) { d.Dock = "top" },
		func(d *config.Desktop) { d.WallpaperDim = 99 },
		func(d *config.Desktop) { d.Shortcuts[0].URL = "javascript:alert(1)" },
		func(d *config.Desktop) { d.Widgets[0].W = 13 },
		func(d *config.Desktop) { d.Widgets[0].X, d.Widgets[0].W = 6, 8 },
		func(d *config.Desktop) { d.Widgets[0].H = 0 },
		func(d *config.Desktop) { d.Widgets[1].Text = strings.Repeat("x", 4001) },
		func(d *config.Desktop) { d.Pinned = []string{"../../etc"} },
	} {
		b := testDesktop()
		b.Shortcuts = append([]config.DesktopShortcut(nil), b.Shortcuts...)
		b.Widgets = append([]config.DesktopWidget(nil), b.Widgets...)
		bad(&b)
		if rec := do(t, s, req{method: "POST", path: "/api/v1/me/desktop", csrf: true, cookie: robin, body: b}); rec.Code != http.StatusBadRequest {
			t.Errorf("bad desktop %+v: %d", b, rec.Code)
		}
	}

	// pictures: JPEG, PNG or WebP only
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
	if rec := upload(t, s, robin, []byte("<svg onload=alert(1)>")); rec.Code != http.StatusBadRequest {
		t.Errorf("svg: %d", rec.Code)
	}
	if rec := upload(t, s, robin, png); rec.Code != 200 {
		t.Fatalf("png: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, s, req{method: "GET", path: "/api/v1/me/desktop/wallpaper", cookie: robin}); rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" || !bytes.Equal(rec.Body.Bytes(), png) {
		t.Errorf("get picture: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}

	// a share user can't reach the admins' routes
	if rec := do(t, s, req{method: "POST", path: "/api/v1/desktop/default", csrf: true, cookie: robin, body: DesktopFrom{From: "robin", Role: "user"}}); rec.Code != http.StatusForbidden {
		t.Errorf("robin set the default: %d", rec.Code)
	}

	// the admin: nothing saved to copy yet
	if rec := do(t, s, req{method: "POST", path: "/api/v1/desktop/default", csrf: true, cookie: admin, body: DesktopFrom{From: "admin"}}); rec.Code != http.StatusNotFound {
		t.Errorf("default from nothing: %d", rec.Code)
	}
	ad := testDesktop()
	ad.Wallpaper, ad.Home, ad.Shortcuts = "grid", "both", nil
	do(t, s, req{method: "POST", path: "/api/v1/me/desktop", csrf: true, cookie: admin, body: ad})
	if rec := do(t, s, req{method: "POST", path: "/api/v1/desktop/default", csrf: true, cookie: admin, body: DesktopFrom{From: "admin"}}); rec.Code != 200 {
		t.Fatalf("set default: %d %s", rec.Code, rec.Body)
	}
	// robin keeps theirs; after a reset they get the default
	if v := desktopOf(t, s, robin, "/api/v1/me/desktop"); v.Source != "own" || v.Desktop.Wallpaper != "dots" {
		t.Errorf("the default overwrote robin's: %+v", v)
	}
	do(t, s, req{method: "POST", path: "/api/v1/me/desktop/reset", csrf: true, cookie: robin})
	if v := desktopOf(t, s, robin, "/api/v1/me/desktop"); v.Source != "default" || v.Desktop.Wallpaper != "grid" || v.Wallpaper {
		t.Errorf("after reset: %+v", v)
	}

	// a default from a share user leaves their own shortcuts out
	do(t, s, req{method: "POST", path: "/api/v1/me/desktop", csrf: true, cookie: robin, body: testDesktop()})
	do(t, s, req{method: "POST", path: "/api/v1/desktop/default", csrf: true, cookie: admin, body: DesktopFrom{From: "robin", Role: "user"}})
	if def, ok, _ := st.Desktop("", ""); !ok || len(def.Shortcuts) != 0 || def.Wallpaper != "dots" {
		t.Errorf("default from robin: %+v", def)
	}

	// the admins' list and one desktop
	var list DesktopList
	json.Unmarshal(do(t, s, req{method: "GET", path: "/api/v1/desktop", cookie: admin}).Body.Bytes(), &list)
	if list.Default == nil || len(list.Desktops) != 2 || list.Desktops[0].Role != "admin" || list.Desktops[1].User != "robin" {
		t.Errorf("list: %+v", list)
	}
	if v := desktopOf(t, s, admin, "/api/v1/desktop/user/robin"); v.Source != "own" {
		t.Errorf("robin's, as an admin sees it: %+v", v)
	}
	if rec := do(t, s, req{method: "GET", path: "/api/v1/desktop/user/..%2f..%2fpasswd", cookie: admin}); rec.Code == 200 {
		t.Errorf("a path for a name: %d", rec.Code)
	}

	// an admin resets robin's; clearing the default leaves the built-in one
	do(t, s, req{method: "POST", path: "/api/v1/desktop/reset", csrf: true, cookie: admin, body: DesktopWho{User: "robin", Role: "user"}})
	do(t, s, req{method: "POST", path: "/api/v1/desktop/default/clear", csrf: true, cookie: admin})
	if v := desktopOf(t, s, robin, "/api/v1/me/desktop"); v.Source != "none" {
		t.Errorf("after both: %+v", v)
	}

	// pkr over the socket has no desktop of its own
	if rec := do(t, s, req{method: "GET", path: "/api/v1/me/desktop", local: true}); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "pkr desktop") {
		t.Errorf("local: %d %s", rec.Code, rec.Body)
	}
}

// #330: a deleted account's desktop and picture are set aside, so a new
// account with the same name gets the default, not the old one's.
func TestDeletedAccountDesktopSetAside(t *testing.T) {
	s, st := shareUserServer(t)
	s.WallpaperDir = t.TempDir()
	robin := robinLogin(t, s)
	do(t, s, req{method: "POST", path: "/api/v1/me/desktop", csrf: true, cookie: robin, body: testDesktop()})
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
	if rec := upload(t, s, robin, png); rec.Code != 200 {
		t.Fatalf("picture: %d", rec.Code)
	}
	if err := s.archiveDesktop("user", "robin"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := st.Desktop("user", "robin"); ok {
		t.Error("the old desktop is still robin's")
	}
	if v := desktopOf(t, s, robin, "/api/v1/me/desktop"); v.Source != "none" || v.Wallpaper {
		t.Errorf("a new robin gets %+v", v)
	}
	if l, _ := st.Desktops(); len(l) != 0 {
		t.Errorf("listed: %+v", l)
	}
	// kept, under another name
	files, _ := filepath.Glob(filepath.Join(st.Dir, "desktops", "users", "robin.toml.deleted-*"))
	pics, _ := filepath.Glob(filepath.Join(s.WallpaperDir, "users", "robin.deleted-*"))
	if len(files) != 1 || len(pics) != 1 {
		t.Errorf("set aside: %v %v", files, pics)
	}
	// nothing to set aside is fine
	if err := s.archiveDesktop("user", "sam"); err != nil {
		t.Error(err)
	}
}

// #337: an admin whose name starts with a dot or a hyphen has a desktop
// like anyone else; its files are named so they're never hidden, never an
// option, and never a folder.
func TestDesktopOddNames(t *testing.T) {
	s, st := shareUserServer(t)
	s.WallpaperDir = t.TempDir()
	hash, _ := auth.HashPassword("admin-pass-123")
	for _, n := range []string{"-operator", ".operator"} {
		st.SaveUser(config.User{Name: n, Role: "admin", PasswordHash: hash})
		c := login(t, s, n, "admin-pass-123")
		if rec := do(t, s, req{method: "POST", path: "/api/v1/me/desktop", csrf: true, cookie: c, body: testDesktop()}); rec.Code != 200 {
			t.Fatalf("%s save: %d %s", n, rec.Code, rec.Body)
		}
		if v := desktopOf(t, s, c, "/api/v1/me/desktop"); v.Source != "own" {
			t.Errorf("%s: %+v", n, v)
		}
		if rec := upload(t, s, c, append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)); rec.Code != 200 {
			t.Errorf("%s picture: %d %s", n, rec.Code, rec.Body)
		}
		do(t, s, req{method: "POST", path: "/api/v1/me/desktop/reset", csrf: true, cookie: c})
		if v := desktopOf(t, s, c, "/api/v1/me/desktop"); v.Source != "none" || v.Wallpaper {
			t.Errorf("%s after reset: %+v", n, v)
		}
		do(t, s, req{method: "POST", path: "/api/v1/me/desktop", csrf: true, cookie: c, body: testDesktop()})
	}
	files, _ := filepath.Glob(filepath.Join(st.Dir, "desktops", "admins", "*"))
	for _, f := range files {
		if b := filepath.Base(f); b[0] == '.' || b[0] == '-' {
			t.Errorf("a file named %s", b)
		}
	}
	if l, _ := st.Desktops(); len(l) != 2 || l[0].User != "-operator" || l[1].User != ".operator" {
		t.Errorf("listed: %+v", l)
	}
	for _, bad := range []string{".", "..", "a/b", "ROOT"} {
		if _, err := config.DesktopStem(bad); bad != "." && bad != ".." && err == nil {
			t.Errorf("%q made a stem", bad)
		}
		if stem, err := config.DesktopStem(bad); err == nil && (stem == "." || stem == "..") {
			t.Errorf("%q names a folder", bad)
		}
	}
}

// #336: copying a desktop that shows the default's picture (it inherited
// it) keeps that picture as the default's.
func TestDefaultKeepsInheritedPicture(t *testing.T) {
	s, st := shareUserServer(t)
	s.WallpaperDir = t.TempDir()
	admin := login(t, s, "admin", "admin-pass-123")
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
	d := testDesktop()
	d.Wallpaper, d.Shortcuts = "photo", nil
	do(t, s, req{method: "POST", path: "/api/v1/me/desktop", csrf: true, cookie: admin, body: d})
	upload(t, s, admin, png)
	if rec := do(t, s, req{method: "POST", path: "/api/v1/desktop/default", csrf: true, cookie: admin, body: DesktopFrom{From: "admin"}}); rec.Code != 200 {
		t.Fatalf("default: %d %s", rec.Code, rec.Body)
	}
	// the admin's own picture goes; their desktop now shows the default's
	do(t, s, req{method: "POST", path: "/api/v1/me/desktop/wallpaper/remove", csrf: true, cookie: admin})
	if v := desktopOf(t, s, admin, "/api/v1/me/desktop"); !v.Wallpaper {
		t.Fatal("the inherited picture isn't shown")
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/desktop/default", csrf: true, cookie: admin, body: DesktopFrom{From: "admin"}}); rec.Code != 200 {
		t.Fatalf("default again: %d %s", rec.Code, rec.Body)
	}
	def, _, _ := st.Desktop("", "")
	var l DesktopList
	json.Unmarshal(do(t, s, req{method: "GET", path: "/api/v1/desktop", cookie: admin}).Body.Bytes(), &l)
	if def.Wallpaper != "photo" || !l.DefaultWallpaper {
		t.Errorf("the default lost its picture: %s, picture %v", def.Wallpaper, l.DefaultWallpaper)
	}
	// with no picture anywhere it becomes the theme glow
	do(t, s, req{method: "POST", path: "/api/v1/desktop/default/clear", csrf: true, cookie: admin})
	do(t, s, req{method: "POST", path: "/api/v1/desktop/default", csrf: true, cookie: admin, body: DesktopFrom{From: "admin"}})
	if def, _, _ := st.Desktop("", ""); def.Wallpaper != "theme" {
		t.Errorf("no picture anywhere: %s", def.Wallpaper)
	}
}

// Start on the desktop (owner, 2026-12-21): a desktop's start says where
// signing in opens; the login answer and the auth state carry it, from the
// person's own desktop, else the default's.
func TestDesktopStart(t *testing.T) {
	s, st := shareUserServer(t)
	s.WallpaperDir = t.TempDir()
	start := func(rec *httptest.ResponseRecorder) string {
		t.Helper()
		var v struct{ Start string }
		json.Unmarshal(rec.Body.Bytes(), &v)
		return v.Start
	}
	logIn := func(user, pw string) *httptest.ResponseRecorder {
		return do(t, s, req{method: "POST", path: "/api/v1/auth/login", csrf: true, body: LoginRequest{Username: user, Password: pw}})
	}
	// nothing saved: the classic view, and Files
	if got := start(logIn("admin", "admin-pass-123")); got != "" {
		t.Errorf("fresh admin: %q", got)
	}
	if got := start(logIn("robin", "smb-secret")); got != "" {
		t.Errorf("fresh robin: %q", got)
	}

	// the admin picks the desktop
	admin := login(t, s, "admin", "admin-pass-123")
	d := testDesktop()
	d.Start = "desktop"
	if rec := do(t, s, req{method: "POST", path: "/api/v1/me/desktop", csrf: true, cookie: admin, body: d}); rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if got := start(logIn("admin", "admin-pass-123")); got != "desktop" {
		t.Errorf("admin's login: %q", got)
	}
	if got := start(do(t, s, req{method: "GET", path: "/api/v1/auth/state", cookie: admin})); got != "desktop" {
		t.Errorf("admin's state: %q", got)
	}
	if got := start(do(t, s, req{method: "GET", path: "/api/v1/auth/state"})); got != "" {
		t.Errorf("signed out: %q", got)
	}
	// robin has none of their own: the default brings it
	if got := start(logIn("robin", "smb-secret")); got != "" {
		t.Errorf("robin before a default: %q", got)
	}
	do(t, s, req{method: "POST", path: "/api/v1/desktop/default", csrf: true, cookie: admin, body: DesktopFrom{From: "admin"}})
	if got := start(logIn("robin", "smb-secret")); got != "desktop" {
		t.Errorf("robin with the default: %q", got)
	}
	// robin's own choice wins
	robin := robinLogin(t, s)
	do(t, s, req{method: "POST", path: "/api/v1/me/desktop", csrf: true, cookie: robin, body: testDesktop()})
	if got := start(logIn("robin", "smb-secret")); got != "" {
		t.Errorf("robin's own classic: %q", got)
	}
	if def, _, _ := st.Desktop("", ""); def.Start != "desktop" {
		t.Errorf("the default lost start: %+v", def)
	}
	// only desktop or nothing
	d.Start = "classic"
	if rec := do(t, s, req{method: "POST", path: "/api/v1/me/desktop", csrf: true, cookie: admin, body: d}); rec.Code != http.StatusBadRequest {
		t.Errorf("start classic: %d", rec.Code)
	}
}

func TestDesktopEnclosure(t *testing.T) {
	s, st := shareUserServer(t)
	s.WallpaperDir = t.TempDir()
	admin := login(t, s, "admin", "admin-pass-123")
	robin := robinLogin(t, s)
	const path = "/api/v1/me/desktop"
	d := testDesktop()
	save := func(cookie string, want int) {
		t.Helper()
		if rec := do(t, s, req{method: "POST", path: path, csrf: true, cookie: cookie, body: d}); rec.Code != want {
			t.Fatalf("save: %d %s", rec.Code, rec.Body)
		}
	}
	d.Enclosure = &config.DesktopEnclosure{Size: 96, Opacity: 88}
	save(admin, 200)
	v := desktopOf(t, s, admin, path)
	if v.Desktop.Enclosure == nil || *v.Desktop.Enclosure != *d.Enclosure || v.Desktop.Wallpaper != "dots" {
		t.Fatalf("saved: %+v", v.Desktop)
	}
	if err := st.SaveDesktop("", "", d); err != nil {
		t.Fatal(err)
	}
	if got := desktopOf(t, s, robin, path); got.Source != "default" || got.Desktop.Enclosure != nil {
		t.Fatal("share user inherited enclosure")
	}
	save(robin, 200)
	if got, _, err := st.Desktop("user", "robin"); err != nil || got.Enclosure != nil {
		t.Fatal("share user saved enclosure", err)
	}
	for _, e := range []config.DesktopEnclosure{{Size: 44, Opacity: 88}, {Size: 101, Opacity: 88}, {Size: 96, Opacity: 24}, {Size: 96, Opacity: 101}} {
		d.Enclosure = &e
		save(admin, 400)
	}
	d.Enclosure = nil
	save(admin, 200)
	if desktopOf(t, s, admin, path).Desktop.Enclosure != nil {
		t.Fatal("enclosure still enabled")
	}
}
