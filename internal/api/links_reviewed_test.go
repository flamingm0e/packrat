package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"packrat/internal/accounts"
	"packrat/internal/auth"
	"packrat/internal/config"
	"packrat/internal/docker"
	"packrat/internal/files"
	"packrat/internal/sys"
	"packrat/internal/systems"
	"packrat/internal/tlscert"
	"path/filepath"
	"strings"
	"testing"
)

func TestThrottlePerAccount(t *testing.T) {
	s, st := authServer(t)
	hash, _ := auth.HashPassword("admin-pass-123")
	st.SaveUser(config.User{Name: "admin", Role: "admin", PasswordHash: hash})
	st.UpdateAccounts(func([]config.Account, []config.Group) ([]config.Account, []config.Group, error) {
		return []config.Account{{Name: "robin", UID: 1001, SMB: true}}, nil, nil
	})
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "pw"), []byte("robin:1001:XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX:8846F7EAEE8FB117AD06BDD830B7586C:[U          ]:LCT-65000000:\n"), 0o600)
	s.Accounts = &accounts.Manager{Store: st, Host: &sys.Fake{Dir: d, Commands: map[string]string{"pdbedit -L -w robin": "pw"}}}
	try := func(u, p string) int {
		return do(t, s, req{method: "POST", path: "/api/v1/auth/login", csrf: true, body: LoginRequest{Username: u, Password: p}}).Code
	}
	codes := map[int]int{}
	for i := 0; i < 24; i++ {
		if i%4 == 0 {
			if c := try("robin", "password"); c != 200 && c != 429 {
				codes[c]++
			}
		}
		codes[try("admin", "guess")]++
	}
	if codes[http.StatusTooManyRequests] == 0 {
		t.Errorf("another account's logins reset the count of wrong ones: %v", codes)
	}
}

func TestWatchOnlySeesNoContent(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("PRIVATE-FILE"), 0o600)
	exe, _ := os.Executable()
	t.Setenv(files.HelperEnv, "1")
	a, cookie, b, url, _ := linkedPair(t, func(b *Server) {
		bst := b.Auth.Store
		bst.SaveStacks(config.Stacks{Stacks: []config.Stack{{Name: "notes", Dir: "/mnt/apps/notes", Files: []string{"/mnt/apps/notes/compose.yaml"}}}})
		b.Docker = &docker.Manager{Store: bst, Host: &sys.Fake{Written: map[string]string{"/mnt/apps/notes/.env": "DB_PASSWORD=hunter2\n"}}}
		b.Files = &files.Manager{Exe: exe, Places: func(context.Context) ([]files.Place, error) { return []files.Place{{Name: "docs", Root: dir}}, nil }}
	})
	linkUp(t, a, cookie, b, url, systems.Watch)
	for _, p := range []string{"/api/v1/docker/env?stack=notes&values=1", "/api/v1/files/download?place=docs&path=secret.txt", "/api/v1/files/view?place=docs&path=secret.txt", "/api/v1/restic/repos/r/snapshots/s/dump?path=x"} {
		rec := do(t, a, req{method: "GET", path: "/api/v1/systems/vault-b" + p, csrf: true, cookie: cookie})
		if s := rec.Body.String(); rec.Code != http.StatusForbidden || strings.Contains(s, "hunter2") || strings.Contains(s, "PRIVATE") {
			t.Errorf("%s: %d %s", p, rec.Code, s)
		}
	}
}
func TestNoChainThroughALink(t *testing.T) {
	a, cookie, b, url, bst := linkedPair(t)
	linkUp(t, a, cookie, b, url, systems.Watch) // a may only watch b
	// c, called "peer", which b has full control of
	c, cst := authServer(t)
	c.Systems = &systems.Manager{Store: cst, Name: func() string { return "peer" }, About: func() string { return "x" }}
	srv := httptest.NewTLSServer(c.Handler())
	defer srv.Close()
	c.Systems.Fingerprint = tlscert.Fingerprint(srv.Certificate().Raw)
	hash, _ := auth.HashPassword("admin-pass-123")
	bst.SaveUser(config.User{Name: "admin", Role: "admin", PasswordHash: hash})
	bc := login(t, b, "admin", "admin-pass-123")
	code, _ := c.Systems.MakeCode(systems.Full)
	rec := do(t, b, req{method: "POST", path: "/api/v1/systems/link", csrf: true, cookie: bc, body: systems.LinkRequest{URL: srv.URL, Code: code.Code, Fingerprint: c.Systems.Fingerprint}})
	if rec.Code != http.StatusOK {
		t.Fatal("b links c:", rec.Code, rec.Body.String())
	}
	cfg, _ := a.Systems.Store.Systems()
	tok := cfg.Links[0].Token
	for _, p := range []string{"/api/v1/appearance", "/api/v1/systems/peer/api/v1/appearance"} {
		r := httptest.NewRequest("POST", p, bytes.NewBufferString("{}"))
		r.RemoteAddr = "192.168.1.9:1"
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("X-Packrat", "1")
		r.Header.Set("X-Packrat-As", "admin")
		w := httptest.NewRecorder()
		b.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("POST %s: %d %s", p, w.Code, w.Body.String())
		}
	}
}
