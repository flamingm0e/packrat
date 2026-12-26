package sys

import "testing"

// Certificates Packrat gets for names proved with DNS: one file per
// name, in Packrat's folder only; removing one, or the proxy's DNS
// token, is allowed, and nothing else there.
func TestCaddyCertPath(t *testing.T) {
	for p, want := range map[string]bool{
		"/etc/caddy/packrat/photos.example.org.pem":     true,
		"/etc/caddy/packrat/a.home.duckdns.org.pem":     true,
		"/etc/caddy/packrat/photos.example.org.key":     false,
		"/etc/caddy/packrat/../Caddyfile.pem":           false,
		"/etc/caddy/packrat/sub/photos.example.org.pem": false,
		"/etc/caddy/packrat/localhost.pem":              false,
		"/etc/caddy/photos.example.org.pem":             false,
	} {
		if CaddyCertPath(p) != want {
			t.Errorf("CaddyCertPath(%q) = %v", p, !want)
		}
		if (AllowedFile(p) == nil) != want {
			t.Errorf("AllowedFile(%q)", p)
		}
	}
	if AllowedWrite("rm", []string{"-f", CaddyCertFile("photos.example.org")}) != nil || AllowedWrite("rm", []string{"-f", ProxyDNSToken}) != nil {
		t.Error("removing a certificate or the DNS token refused")
	}
	if AllowedWrite("rm", []string{"-f", CaddyFile}) == nil || AllowedWrite("rm", []string{"-rf", CaddyCertDir}) == nil {
		t.Error("rm beyond them allowed")
	}
}
