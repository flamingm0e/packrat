package config

import (
	"os"
	"path/filepath"
	"testing"
)

// A dashboard saved before the grid (widths in order) gets places that look
// as it did: left to right, a new row when one is full.
func TestPlaceWidgetsFromSpans(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "desktops", "admins"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := `home = "dash"
icon_size = "m"
arrange = "grid"
wallpaper = "theme"
wallpaper_fit = "fill"
dock = "bottom"
[[widget]]
id = "w1"
type = "health"
span = 12
[[widget]]
id = "w2"
type = "cpu"
span = 3
[[widget]]
id = "w3"
type = "pools"
span = 6
[[widget]]
id = "w4"
type = "alerts"
span = 6
`
	if err := os.WriteFile(filepath.Join(dir, "desktops", "admins", "admin.toml"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Store{Dir: dir}
	d, ok, err := s.Desktop("admin", "admin")
	if err != nil || !ok {
		t.Fatalf("Desktop: %v %v", ok, err)
	}
	want := []DesktopWidget{
		{ID: "w1", Type: "health", X: 0, Y: 0, W: 12, H: 3},
		{ID: "w2", Type: "cpu", X: 0, Y: 3, W: 3, H: 2},
		{ID: "w3", Type: "pools", X: 3, Y: 3, W: 6, H: 3},
		{ID: "w4", Type: "alerts", X: 0, Y: 6, W: 6, H: 3},
	}
	for i, w := range want {
		if d.Widgets[i] != w {
			t.Errorf("widget %d: %+v, want %+v", i, d.Widgets[i], w)
		}
	}
	if err := d.Check(); err != nil {
		t.Errorf("the placed desktop doesn't check: %v", err)
	}
	// saving writes the places, not the spans
	if err := s.SaveDesktop("admin", "admin", d); err != nil {
		t.Fatal(err)
	}
	again, _, _ := s.Desktop("admin", "admin")
	if again.Widgets[3] != want[3] {
		t.Errorf("after saving: %+v", again.Widgets[3])
	}
}
