package replication

import (
	"context"
	"errors"
	"strings"
	"testing"

	"packrat/internal/copies"
)

// The settings backup uses the replication's key and account, and says why
// a linked system can't be picked.
func TestSettingsLinks(t *testing.T) {
	m, h, l, _ := linkedRig(t)
	ctx := context.Background()
	s := SettingsLinks{Manager: m, Self: func() string { return "vault-01" }}

	if v := s.SettingsLinks(ctx, false); len(v) != 1 || v[0].As != "vault-01" || v[0].OK {
		t.Errorf("not asked: %+v", v)
	}
	for name, c := range map[string]struct {
		set func()
		why string
	}{
		"an older Packrat": {func() { l.in.Settings = nil }, copies.SettingsVersion},
		"saved before":     {func() { l.in.Settings = &copies.InfoSettings{Reason: "Save it again."} }, "Save it again."},
		"not allowed":      {func() { l.in.Allowed = false }, "doesn't store copies"},
		"off":              {func() { l.err = errors.New("no answer") }, "no answer"},
	} {
		c.set()
		m.infos.Forget("backup-02")
		if v := s.SettingsLinks(ctx, true); len(v) != 1 || v[0].OK || !strings.Contains(v[0].Reason, c.why) {
			t.Errorf("%s: %+v", name, v)
		}
		l.err, l.in.Allowed = nil, true
	}

	l.in.Settings = &copies.InfoSettings{Allowed: true}
	m.infos.Forget("backup-02")
	v, err := s.SettingsLink(ctx, "backup-02")
	if err != nil || !v.OK || v.Reached.User != "packrat-copies-1" || v.Reached.Host != "backup-02.lan" || v.Reached.Port != 22 {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err := s.SettingsLink(ctx, "backup-03"); !errors.Is(err, ErrInput) {
		t.Errorf("not linked: %v", err)
	}
	if err := s.SetUp(ctx, "backup-02", func(string) {}); err != nil || l.in.Key == "" {
		t.Errorf("no key there: %v", err)
	}
	if err := s.TellSettings(ctx, "backup-02", true, "03:10"); err != nil || !l.in.Settings.On || l.in.Settings.Time != "03:10" {
		t.Errorf("%+v %v", l.in.Settings, err)
	}
	// another machine answering there isn't used
	h.scan = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	m.infos.Forget("backup-02")
	if v, _ := s.SettingsLink(ctx, "backup-02"); v.OK || v.Reason == "" {
		t.Errorf("a host key that isn't its own: %+v", v)
	}
}
