package tlscert

import "net/http"

// RedirectHandler sends plain-HTTP requests to the same host and port over HTTPS.
func RedirectHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := *r.URL
		u.Scheme, u.Host = "https", r.Host
		http.Redirect(w, r, u.String(), http.StatusPermanentRedirect)
	})
}
