// Package webui serves the SvelteKit single-page app built from web/.
//
// `make build` builds web/ and copies it into internal/webui/dist, then
// compiles with -tags webui to embed it. Without the tag (plain `go build`,
// `go test`) a short "UI not built" page is served instead.
package webui

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// Handler serves the UI with a fallback to index.html for client routes.
func Handler() http.Handler {
	dist, ok := files()
	if !ok {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte(`<!doctype html><title>Packrat</title><p>The web UI is not built into this binary. Run <code>make build</code>. The API is at <a href="/api/v1/status">/api/v1/status</a>.</p>`))
		})
	}
	fileServer := http.FileServerFS(dist)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		if _, err := fs.Stat(dist, p); err != nil {
			// A client-side route such as /storage/disks/sda.
			r = r.Clone(r.Context())
			r.URL.Path = "/"
			p = "index.html"
		}
		if strings.HasPrefix(p, "_app/immutable/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		fileServer.ServeHTTP(w, r)
	})
}
