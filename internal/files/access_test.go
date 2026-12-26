package files

import (
	"context"
	"testing"
)

// A share's access decides what a share user may change in Files, as it
// does over SMB: Read through the user, a group or everyone is read-only,
// even where Linux permissions on the folder would allow writes (#168).
func TestShareAccessLevels(t *testing.T) {
	for _, c := range []struct {
		access map[string]string
		want   string
	}{
		{map[string]string{"robin": "r"}, "r"},
		{map[string]string{"@family": "r"}, "r"},
		{map[string]string{"everyone": "r"}, "r"},
		{map[string]string{"robin": "rw"}, "rw"},
		{map[string]string{"@family": "rw", "everyone": "r"}, "rw"},
		{map[string]string{"everyone": "rw", "robin": "r"}, "rw"}, // Samba: read only = no for every user
		{map[string]string{"robin": "r", "@family": "rw"}, "rw"},
		{map[string]string{"guest": "rw"}, "rw"},
		{map[string]string{"guest": "r", "robin": "r"}, "r"},
		{map[string]string{"everyone": "none"}, ""},
		{map[string]string{"robin": "none"}, ""},
		{map[string]string{"@staff": "rw"}, ""},
		{map[string]string{}, ""},
	} {
		if got := level(c.access, "robin", []string{"family"}); got != c.want {
			t.Errorf("%v: %q, want %q", c.access, got, c.want)
		}
	}
	m := &Manager{GroupsOf: func(string) []string { return []string{"family"} }, Places: func(context.Context) ([]Place, error) {
		return []Place{
			{Name: "Media", Access: map[string]string{"@family": "r"}},
			{Name: "Home", Access: map[string]string{"robin": "rw"}},
			{Name: "Admin", Access: map[string]string{"robin": "none"}},
		}, nil
	}}
	robin := Who{Name: "robin"}
	ps, err := m.Shares(context.Background(), robin)
	if err != nil || len(ps) != 2 {
		t.Fatalf("shares = %+v %v", ps, err)
	}
	if m.CanWrite(robin, ps[0]) || !m.CanWrite(robin, ps[1]) || !m.CanWrite(Who{Name: "admin", Admin: true}, ps[0]) {
		t.Error("CanWrite")
	}
}
