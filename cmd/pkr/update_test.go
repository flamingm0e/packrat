package main

import (
	"testing"

	"packrat/internal/updates"
)

// Phase 12, on Rocky: a security rebuild changes only the distro tag
// (dbus 1:1.14.10-6.el10 to 1:1.14.10-6.el10_3.1), so the short form
// showed the same version twice. Then both keep their tag.
func TestUpdateVersions(t *testing.T) {
	for _, c := range []struct {
		from, to, wantFrom, wantTo string
		remove                     bool
	}{
		{"1:1.14.10-6.el10", "1:1.14.10-6.el10_3.1", "1.14.10-6.el10", "1.14.10-6.el10_3.1", false},
		{"8.12.1-6.el10", "8.12.1-9.el10_3", "8.12.1-6", "8.12.1-9", false},
		{"", "6.12.0-264.25.1.el10_3", "-", "6.12.0-264.25.1", false},
		{"2.0-1.el10", "", "2.0-1", "removed", true},
	} {
		p := updates.Package{From: c.from, To: c.to, Remove: c.remove}
		if f, to := fromVer(p), toVer(p); f != c.wantFrom || to != c.wantTo {
			t.Errorf("%s → %s: got %q → %q, want %q → %q", c.from, c.to, f, to, c.wantFrom, c.wantTo)
		}
	}
}
