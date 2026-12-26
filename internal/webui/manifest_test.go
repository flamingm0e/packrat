package webui

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// The manifest names the NAS by its short hostname, and every icon it
// lists is in web/static.
func TestManifest(t *testing.T) {
	for host, want := range map[string][2]string{"vault-01.lan": {"Packrat · vault-01", "vault-01"}, "": {"Packrat", "Packrat"}} {
		rec := httptest.NewRecorder()
		Manifest(func() string { return host }).ServeHTTP(rec, httptest.NewRequest("GET", "/manifest.webmanifest", nil))
		if ct := rec.Header().Get("Content-Type"); ct != "application/manifest+json" {
			t.Errorf("content type %q", ct)
		}
		var m webManifest
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		if m.Name != want[0] || m.ShortName != want[1] || m.Display != "standalone" || m.StartURL != "/" {
			t.Errorf("%q: %+v", host, m)
		}
		for _, i := range m.Icons {
			if _, err := os.Stat(filepath.Join("../../web/static", i.Src)); err != nil {
				t.Errorf("icon %s: %v", i.Src, err)
			}
		}
	}
}
