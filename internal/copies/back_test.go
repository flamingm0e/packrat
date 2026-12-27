package copies

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/sys"
)

// relinked is a NAS with copies of vault-01, which was reinstalled (or
// isn't vault-01 at all) and linked again.
func relinked(t *testing.T) *rig {
	t.Helper()
	r := setup(t)
	n := 0 // a reinstalled NAS keeps its address, not its certificate
	r.Cert = func(context.Context, string) string { n++; return fmt.Sprintf("CERT-%d", n) }
	r.linkAt(t, "token1", "192.0.2.10", time.Date(2026, 12, 3, 18, 0, 0, 0, time.UTC))
	r.allow(t)
	if err := r.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := r.SetKey("vault-01", pub); err != nil {
		t.Fatal(err)
	}
	if err := r.SetPlans("vault-01", plan(config.Keep{Daily: 14})); err != nil {
		t.Fatal(err)
	}
	r.n.ds[senderD+"/photos"] = []string{"manual 1", snapOf(r.clock.Add(-48 * time.Hour)), snapOf(r.clock)}
	r.n.ds[senderD+"/documents"] = []string{snapOf(r.clock)}
	r.n.enc = senderD + "/documents"
	r.Tick(context.Background())
	r.linkAt(t, "token2", "192.0.2.10", r.clock)
	return r
}

func (r *rig) linkAt(t *testing.T, hash, addr string, at time.Time) {
	t.Helper()
	r.link(t, hash)
	if err := r.Store.UpdateSystems(func(c *config.Systems) error {
		p := &c.Peers[0]
		p.LinkedAt, p.LastUsed, p.LastAddr = at, at.Add(time.Hour), addr
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A name isn't enough: a system that links as vault-01 gets nothing of the
// old one's until an admin here hands it over, naming whose it was.
func TestHandOver(t *testing.T) {
	r := relinked(t)
	ctx := context.Background()
	r.Sync() //nolint:errcheck
	shut := func(what string) {
		t.Helper()
		if _, err := r.Held(ctx, "vault-01"); err == nil {
			t.Errorf("%s: it lists the copies", what)
		}
		if r.gate() != "" || r.SetKey("vault-01", pub) == nil || r.SetPlans("vault-01", nil) == nil {
			t.Errorf("%s: something is open", what)
		}
	}
	shut("linked again")
	if in, _ := r.Info(ctx, "vault-01"); in.Allowed || !in.Waits || !strings.Contains(in.Reason, "waits for its admin") {
		t.Errorf("%+v", in)
	}
	v, _ := r.Read(ctx)
	s := v.Senders[0]
	a := s.Asks
	if s.State != "asks" || a == nil || a.From != "vault-01@2026-12-03" || a.Old.Certificate != "CERT-1" || a.Now.Certificate != "CERT-2" ||
		a.Old.LastSeen == nil || !slices.Equal(a.Readable, []string{"photos"}) || !slices.Equal(a.Encrypted, []string{"documents"}) {
		t.Fatalf("%+v %+v", s, a)
	}
	// allowing it isn't the way around the question
	if _, err := r.Plan(ctx, Request{Action: "allow", Name: "vault-01", Pool: "backup"}); err == nil || !strings.Contains(err.Error(), "hand-over vault-01 --from vault-01@2026-12-03") {
		t.Errorf("allow: %v", err)
	}
	// refused: it stays shut, and can be changed later
	r.do(t, Request{Action: "refuse", Name: "vault-01"})
	r.Sync() //nolint:errcheck
	shut("refused")
	v, _ = r.Read(ctx)
	if s := v.Senders[0]; s.State != "off" || s.Asks == nil || !s.Asks.Refused {
		t.Errorf("%+v", s)
	}
	if in, _ := r.Info(ctx, "vault-01"); in.Waits {
		t.Errorf("refused, and told it waits: %s", in.Reason)
	}

	q := Request{Action: "hand_over", Name: "vault-01"}
	pl, err := r.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Join(pl.Notes, " "); !strings.Contains(n, "can then read photos. documents is encrypted") || pl.Pkr != "pkr systems hand-over vault-01 --from vault-01@2026-12-03" {
		t.Errorf("%s | %s", n, pl.Pkr)
	}
	q.Revision = pl.Revision
	if _, err := r.Apply(ctx, q); err == nil {
		t.Fatal("handed over without saying whose")
	}
	if _, err := r.Plan(ctx, Request{Action: "hand_over", Name: "vault-01", From: "vault-01@2026-11-01"}); err == nil {
		t.Error("another date taken")
	}
	r.do(t, Request{Action: "hand_over", Name: "vault-01", From: "vault-01@2026-12-03"})
	if c, err := r.Store.Copies(); err != nil || len(c.Senders) != 1 || c.Senders[0].Link.Certificate != "CERT-2" || c.Senders[0].Link.Addr != "192.0.2.10" {
		t.Errorf("the new link isn't noted: %+v %v", c.Senders, err)
	}
	in, _ := r.Info(ctx, "vault-01")
	if !in.Allowed || in.Key != "" || in.Limit != "12T" || in.Dataset != senderD {
		t.Errorf("%+v", in)
	}
	if strings.Contains(r.n.files[sys.CopiesKeysDir+acc], pub) {
		t.Error("the old system's key still works")
	}
	if len(r.n.ds[senderD+"/photos"]) != 3 {
		t.Error("copies went")
	}
	h, err := r.Held(ctx, "vault-01")
	if err != nil || len(h.Datasets) != 2 || h.Datasets[0].Name != "documents" || !h.Datasets[0].Encrypted {
		t.Fatalf("%+v %v", h, err)
	}
	if d := h.Datasets[1]; d.Source != "tank/photos" || len(d.Copies) != 2 || !d.Copies[0].Created.After(d.Copies[1].Created) || d.Copies[0].Size != 2048 {
		t.Errorf("%+v", d)
	}
	if _, err := r.Plan(ctx, Request{Action: "hand_over", Name: "vault-01"}); err == nil {
		t.Error("handed over twice")
	}
}

// A sender allowed by Packrat 1.12 can't read back until an admin saves
// its permission again: it isn't widened by an update.
func TestReadBackIsAsked(t *testing.T) {
	r := setup(t)
	r.allow(t)
	ctx := context.Background()
	r.Store.UpdateCopies(func(c *config.Copies) error { c.Senders[0].ReadBack = false; return nil }) //nolint:errcheck
	r.n.ran = nil
	r.Sync()    //nolint:errcheck
	r.Tick(ctx) // nothing here gives it the right
	if _, err := r.Held(ctx, "vault-01"); err == nil || !strings.Contains(err.Error(), "On backup-02, open System › Systems") {
		t.Errorf("%v", err)
	}
	if len(r.n.ran) != 0 {
		t.Errorf("ran %q", r.n.ran)
	}
	r.allow(t)
	if n := len(r.n.ran); n == 0 || !strings.HasPrefix(r.n.ran[n-1], "zfs allow -u "+acc+" send,") {
		t.Errorf("ran %q", r.n.ran)
	}
	if _, err := r.Held(ctx, "vault-01"); err != nil {
		t.Error(err)
	}
	r.manage = false
	if _, err := r.Held(ctx, "vault-01"); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("%v", err)
	}
}
