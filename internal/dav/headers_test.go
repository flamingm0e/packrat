package dav

import (
	"strings"
	"testing"
)

// Nothing in a share's file runs when a browser opens its WebDAV address.
func TestNothingRuns(t *testing.T) {
	m, pw, _ := rig(t)
	do(m, pw, "PUT", "/dav/family/page.html", "<script>1</script>")
	h := do(m, pw, "GET", "/dav/family/page.html", "").Header()
	if csp := h.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || !strings.HasSuffix(csp, "sandbox") || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers %v", h)
	}
}
