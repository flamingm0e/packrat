package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/recovery"
	"packrat/internal/sys"
)

// On a fresh install the setup code opens the restore, and only that.
func TestRecoveryAccess(t *testing.T) {
	s, st := authServer(t)
	s.Setup = &Setup{Store: st}
	s.Recovery = &recovery.Manager{Host: &sys.Fake{}, Store: st, Dir: t.TempDir() + "/none",
		Inventory: func(context.Context) (*inventory.Inventory, error) { return &inventory.Inventory{}, nil },
		Managing:  func() bool { return false }, Secrets: func(map[string]string) error { return nil }}
	h := s.Handler()
	call := func(method, path, cookie string, body any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		r := httptest.NewRequest(method, path, strings.NewReader(string(b)))
		r.RemoteAddr = "192.168.1.50:4000"
		r.Header.Set("X-Packrat", "1")
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: recoveryCookie, Value: cookie})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := call("GET", "/api/v1/recovery", "", nil); w.Code != 401 {
		t.Fatalf("open to anyone: %d", w.Code)
	}
	if w := call("POST", "/api/v1/recovery/begin", "", SetupRequest{Code: "AAAA-AAAA"}); w.Code != 401 {
		t.Fatalf("wrong code: %d", w.Code)
	}
	code, _ := s.Setup.Code()
	w := call("POST", "/api/v1/recovery/begin", "", SetupRequest{Code: code})
	if w.Code != 200 || len(w.Result().Cookies()) != 1 {
		t.Fatalf("begin: %d %s", w.Code, w.Body)
	}
	c := w.Result().Cookies()[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode {
		t.Errorf("cookie %+v", c)
	}
	if w := call("GET", "/api/v1/recovery", c.Value, nil); w.Code != 200 {
		t.Errorf("the restore: %d %s", w.Code, w.Body)
	}
	for _, p := range []string{"/api/v1/disks", "/api/v1/files/folders", "/api/v1/recoveryx", "/api/v1/jobs", "/api/v1/jobs/1/log"} {
		if w := call("GET", p, c.Value, nil); w.Code != 401 {
			t.Errorf("%s with the restore's cookie: %d", p, w.Code)
		}
	}
	if w := call("POST", "/api/v1/jobs/1", c.Value, nil); w.Code != 401 {
		t.Errorf("changing a job: %d", w.Code)
	}
	// read-only: nothing is resumed, and nothing switches without being told
	if w := call("POST", "/api/v1/recovery/resume", c.Value, map[string]any{}); w.Code != 409 {
		t.Errorf("resume in read-only mode: %d", w.Code)
	}
	if w := call("POST", "/api/v1/recovery/tools", c.Value, map[string]any{"revision": "x"}); w.Code != 400 || s.Modes.Get() != config.ReadOnly {
		t.Errorf("installing in read-only mode: %d %s", w.Code, w.Body)
	}
	if w := call("POST", "/api/v1/recovery/finish", c.Value, map[string]any{}); w.Code != 200 {
		t.Errorf("finish: %d", w.Code)
	}
	if w := call("GET", "/api/v1/recovery", c.Value, nil); w.Code != 401 {
		t.Errorf("the cookie outlived the restore: %d", w.Code)
	}
}
