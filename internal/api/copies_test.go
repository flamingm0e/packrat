package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/copies"
	"packrat/internal/systems"
)

// noTools is a host with a pool and nothing else.
type noTools struct{ files map[string]string }

func (h noTools) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	if name == "zfs" && strings.Contains(strings.Join(args, " "), "name,available") {
		return []byte("backup\t100\n"), nil
	}
	if name == "getent" {
		return nil, os.ErrNotExist
	}
	return nil, nil
}
func (h noTools) ReadFile(p string) ([]byte, error) {
	if s, ok := h.files[p]; ok {
		return []byte(s), nil
	}
	return nil, os.ErrNotExist
}
func (h noTools) WriteFile(p string, b []byte) error { h.files[p] = string(b); return nil }
func (noTools) ReadHead(string, int) ([]byte, error) { return nil, os.ErrNotExist }
func (noTools) ReadTail(string, int) ([]byte, error) { return nil, os.ErrNotExist }
func (noTools) ModTime(string) (time.Time, error)    { return time.Time{}, os.ErrNotExist }
func (noTools) Glob(string) ([]string, error)        { return nil, nil }

type memKV map[string]string

func (k memKV) Value(n string) (string, error) { return k[n], nil }
func (k memKV) SetValue(n, v string) error     { k[n] = v; return nil }

// A linked system's copies (Phase 20): the permission is this NAS's own,
// works over a watch-only link, and ends with the link.
func TestPeerCopies(t *testing.T) {
	a, cookie, b, url, bst := linkedPair(t, func(b *Server) {
		b.Copies = &copies.Manager{Host: noTools{map[string]string{}}, KV: memKV{}, Managing: func() bool { return b.Modes.Get() == config.Managing },
			Self: func() string { return "vault-b" }, GateDir: t.TempDir()}
	})
	b.Copies.Store = bst
	if err := b.Modes.Set(config.Managing); err != nil {
		t.Fatal(err)
	}
	linkUp(t, a, cookie, b, url, systems.Watch)
	ctx := context.Background()

	in, host, err := a.Systems.CopyInfo(ctx, "vault-b")
	if err != nil || in.Allowed || host != "127.0.0.1" || !strings.Contains(in.Reason, "Allow it on vault-b") {
		t.Fatalf("%+v %s %v", in, host, err)
	}
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f"
	if err := a.Systems.CopyKey(ctx, "vault-b", key); err == nil {
		t.Fatal("a key taken before it's allowed")
	}
	q := copies.Request{Action: "allow", Name: "vault-a", Pool: "backup"}
	pl, err := b.Copies.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	if res, err := b.Copies.Apply(ctx, q); err != nil || !res.OK {
		t.Fatalf("%v %+v", err, res)
	}
	if in, _, err = a.Systems.CopyInfo(ctx, "vault-b"); err != nil || !in.Allowed || in.Dataset != "backup/replicas/vault-a" {
		t.Fatalf("%+v %v", in, err)
	}
	if err := a.Systems.CopyKey(ctx, "vault-b", key); err != nil {
		t.Errorf("over a watch-only link: %v", err)
	}
	if h, err := a.Systems.CopiesHeld(ctx, "vault-b"); err != nil || h.Datasets == nil {
		t.Errorf("its own copies over a watch-only link: %+v %v", h, err)
	}
	ps := []config.CopyPlan{{Name: "p", Datasets: []string{"tank/a"}, Every: "daily", Time: "02:00", Enabled: true, Keep: config.Keep{Daily: 1}}}
	if err := a.Systems.CopyPlans(ctx, "vault-b", ps); err != nil {
		t.Error(err)
	}
	if in, _, _ = a.Systems.CopyInfo(ctx, "vault-b"); in.Plans != copies.PlansDigest(ps) || in.Key != key {
		t.Errorf("%+v", in)
	}
	// read-only there: refused, with the reason
	b.Modes.Set(config.ReadOnly) //nolint:errcheck
	if in, _, _ = a.Systems.CopyInfo(ctx, "vault-b"); in.Allowed || !strings.Contains(in.Reason, "read-only") {
		t.Errorf("%+v", in)
	}
	if _, err := a.Systems.CopiesRan(ctx, "vault-b", "p"); err == nil {
		t.Error("removed copies in read-only mode")
	}
	b.Modes.Set(config.Managing) //nolint:errcheck

	// with full control it still can't let itself in, or remove copies
	bst.UpdateSystems(func(c *config.Systems) error { c.Peers[0].Access, c.Peers[0].Cap = "full", "full"; return nil }) //nolint:errcheck
	tok := func() string { c, _ := a.Systems.Store.Systems(); return c.Links[0].Token }()
	asPeer := func(path string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(q)
		r := httptest.NewRequest("POST", path, bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		b.Handler().ServeHTTP(w, r)
		return w
	}
	for _, p := range []string{"/api/v1/copies/plan", "/api/v1/copies/apply"} {
		if w := asPeer(p); w.Code != http.StatusForbidden {
			t.Errorf("%s from a link: %d %s", p, w.Code, w.Body)
		}
	}
	// an admin's browser can't pose as a linked system
	if rec := do(t, a, req{method: "GET", path: "/api/v1/systems/peer/copies", cookie: cookie}); rec.Code == 200 {
		t.Errorf("peer route without a token: %d", rec.Code)
	}
	b.Systems.RemovePeer("vault-a") //nolint:errcheck
	if _, _, err := a.Systems.CopyInfo(ctx, "vault-b"); err == nil || !strings.Contains(err.Error(), "no longer accepts") {
		t.Errorf("after revoking: %v", err)
	}
}

// An older Packrat has no such route: the message says what it needs.
func TestPeerCopiesOldPackrat(t *testing.T) {
	a, cookie, b, url, _ := linkedPair(t)
	linkUp(t, a, cookie, b, url, systems.Watch)
	if _, _, err := a.Systems.CopyInfo(context.Background(), "vault-b"); err == nil || !strings.Contains(err.Error(), "needs Packrat "+copies.NeedsVersion) {
		t.Errorf("%v", err)
	}
	if _, err := a.Systems.CopiesHeld(context.Background(), "vault-b"); err == nil || !strings.Contains(err.Error(), "needs Packrat "+copies.BackVersion+" or newer to send copies back") {
		t.Errorf("%v", err)
	}
}
