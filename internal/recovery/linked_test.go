package recovery

import (
	"context"
	"errors"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/copies"
	"packrat/internal/restic"
	"packrat/internal/systems"
)

// fakeLinks is backup-02, once linked.
type fakeLinks struct {
	in     copies.Info
	err    error
	asked  systems.LinkRequest
	linked bool
}

func (f *fakeLinks) Check(context.Context, string, string) (systems.Preview, error) {
	return systems.Preview{Name: "backup-02", Fingerprint: "AA:BB"}, f.err
}
func (f *fakeLinks) Link(_ context.Context, q systems.LinkRequest) (systems.Link, error) {
	f.asked, f.linked = q, true
	return systems.Link{Name: "backup-02", As: q.As}, f.err
}
func (f *fakeLinks) Links() ([]systems.Link, error) {
	if !f.linked {
		return nil, nil
	}
	return []systems.Link{{Name: "backup-02", As: "vault-01"}}, nil
}
func (f *fakeLinks) CopyInfo(context.Context, string) (copies.Info, string, error) {
	return f.in, "backup-02.lan", f.err
}
func (f *fakeLinks) CopiesHeld(context.Context, string) (copies.Held, error) {
	return copies.Held{Datasets: []copies.HeldDataset{{Name: "photos", Source: "tank/photos", Copies: []copies.HeldCopy{{Size: 7}, {Size: 5}}}}}, nil
}

func TestLinkedSource(t *testing.T) {
	ctx := context.Background()
	l := &fakeLinks{in: copies.Info{Waits: true, Settings: &copies.InfoSettings{}}}
	m := &Manager{Links: l}
	if s, err := m.LinkedSources(ctx); err != nil || len(s) != 0 {
		t.Fatalf("%+v %v", s, err)
	}
	if _, err := m.LinkOld(ctx, LinkedRequest{Address: "https://backup-02:8484", Name: "not a name!"}); !errors.Is(err, ErrInput) || l.linked {
		t.Errorf("linked without a name: %v", err)
	}
	// linking opens nothing: watch only, as the old NAS, and it waits
	s, err := m.LinkOld(ctx, LinkedRequest{Address: "https://backup-02:8484", Code: "K7QM", Fingerprint: "AA:BB", Name: " vault-01 "})
	if err != nil || s.State != "waiting" || s.As != "vault-01" || len(s.Datasets) != 0 {
		t.Fatalf("%+v %v", s, err)
	}
	if l.asked.Access != systems.Watch || l.asked.As != "vault-01" || l.asked.Fingerprint != "AA:BB" {
		t.Errorf("%+v", l.asked)
	}
	a := restic.Access{Repo: config.Repo{Kind: "linked", System: "backup-02"}}
	if _, err := m.reachLinked(ctx, a); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "hasn't handed the copies over") {
		t.Errorf("read before the yes: %v", err)
	}
	a.Repo.System = "backup-03"
	if _, err := m.reachLinked(ctx, a); err == nil || !strings.Contains(err.Error(), "isn't linked") {
		t.Errorf("%v", err)
	}

	for name, c := range map[string]struct {
		in    copies.Info
		err   error
		state string
		why   string
	}{
		"handed over":      {copies.Info{Allowed: true, Settings: &copies.InfoSettings{Allowed: true}}, nil, "ready", ""},
		"an older Packrat": {copies.Info{Allowed: true}, nil, "no", copies.SettingsVersion},
		"saved before":     {copies.Info{Allowed: true, Settings: &copies.InfoSettings{Reason: "Save it again."}}, nil, "no", "Save it again."},
		"refused":          {copies.Info{Reason: "It isn't the same."}, nil, "no", "It isn't the same."},
		"off":              {copies.Info{}, errors.New("no answer"), "no", "no answer"},
	} {
		l.in, l.err = c.in, c.err
		ss, err := m.LinkedSources(ctx)
		if err != nil || len(ss) != 1 || ss[0].State != c.state || !strings.Contains(ss[0].Reason, c.why) {
			t.Errorf("%s: %+v %v", name, ss, err)
		}
		if c.state == "ready" && (len(ss[0].Datasets) != 1 || ss[0].Datasets[0].SizeBytes != 7 || ss[0].Datasets[0].Copies != 2) {
			t.Errorf("%s: %+v", name, ss[0].Datasets)
		}
	}
}
