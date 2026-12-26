package sys

import "testing"

// #269: Copy to… takes ordinary file names (spaces, accents), never a
// system folder, .. or a control character.
func TestRcloneCopyLocalNames(t *testing.T) {
	for p, want := range map[string]bool{
		"/tank/Family Photos/IMG 0001.jpg": true,
		"/tank/docs/résumé.pdf":            true,
		"/tank/写真/a.jpg":                   true,
		"/etc/passwd":                      false,
		"/tank/../etc/passwd":              false,
		"/tank/a\nb":                       false,
		"/tank":                            false,
		"tank/x":                           false,
	} {
		cmd := append([]string{"rclone", "copy", p, "gdrive:backup"}, RcloneCopySuffix...)
		if got := RcloneCopyCommand(cmd); got != want {
			t.Errorf("%q: %v, want %v", p, got, want)
		}
	}
}
