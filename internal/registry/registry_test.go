package registry

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for in, want := range map[string]Ref{
		"postgres":                             {"docker.io", "library/postgres", "latest"},
		"postgres:17":                          {"docker.io", "library/postgres", "17"},
		"traefik/whoami":                       {"docker.io", "traefik/whoami", "latest"},
		"docker.io/valkey/valkey:8":            {"docker.io", "valkey/valkey", "8"},
		"index.docker.io/library/nginx:1":      {"docker.io", "library/nginx", "1"},
		"ghcr.io/immich-app/immich:release":    {"ghcr.io", "immich-app/immich", "release"},
		"registry.lan:5000/a/b_c":              {"registry.lan:5000", "a/b_c", "latest"},
		"localhost/x:1":                        {"localhost", "x", "1"},
		"localhost:5000/team/app:v1.2.3-rc_1.": {"localhost:5000", "team/app", "v1.2.3-rc_1."},
	} {
		if got, err := Parse(in); err != nil || got != want {
			t.Errorf("%s: %+v, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "a b", "../x", "ghcr.io/../../x", "x:y:z/", "ghcr.io/x?y", "user@evil.com/x"} {
		if got, err := Parse(in); err == nil {
			t.Errorf("%q: %+v", in, got)
		}
	}
	if !Pinned("a@sha256:00") || !Pinned("sha256:00") || Pinned("a:1") {
		t.Error("pinned")
	}
}

const dig = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestDigest(t *testing.T) {
	var gets, heads int
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			u, p, _ := r.BasicAuth()
			switch {
			case strings.Contains(r.URL.RawQuery, "private") && (u != "me" || p != "s:cret"):
				w.WriteHeader(http.StatusUnauthorized)
			default:
				w.Write([]byte(`{"token":"T"}`)) //nolint:errcheck
			}
			return
		}
		if r.Method == http.MethodGet {
			gets++
		}
		heads++
		if r.Header.Get("Authorization") != "Bearer T" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+srv.URL+`/token",service="reg",scope="x"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case strings.Contains(r.URL.Path, "busy"):
			w.WriteHeader(http.StatusTooManyRequests)
		case strings.Contains(r.URL.Path, "gone"):
			w.WriteHeader(http.StatusNotFound)
		case strings.Contains(r.URL.Path, "odd"):
		default:
			w.Header().Set("Docker-Content-Digest", dig)
		}
	}))
	defer srv.Close()
	c := &Client{base: func(string) string { return srv.URL }, http: srv.Client()}
	get := func(name string) (string, error) {
		r, err := Parse("reg.example/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return c.Digest(context.Background(), r)
	}
	if d, err := get("a/app:1"); d != dig || err != nil {
		t.Errorf("%q %v", d, err)
	}
	if _, err := get("a/busy"); !errors.Is(err, ErrLimited) {
		t.Errorf("busy: %v", err)
	}
	for _, n := range []string{"a/gone", "a/private"} {
		if _, err := get(n); err == nil || !strings.Contains(err.Error(), "or it needs a login") {
			t.Errorf("%s: %v", n, err)
		}
	}
	if _, err := get("a/odd"); err == nil {
		t.Error("no digest accepted")
	}
	c.Logins = ParseLogins([]byte(`{"auths":{"https://reg.example/v1/":{"auth":"` + base64.StdEncoding.EncodeToString([]byte("me:s:cret")) + `"}}}`))
	if d, err := get("a/private"); d != dig || err != nil {
		t.Errorf("login: %q %v", d, err)
	}
	c.Logins = map[string]Login{"other.example": {user: "me", pass: "s:cret"}}
	if _, err := get("a/private"); err == nil {
		t.Error("another registry's login was sent")
	}
	if gets != 0 {
		t.Errorf("%d manifests downloaded", gets)
	}
}

func TestLoginsAndRealm(t *testing.T) {
	l := ParseLogins([]byte(`{"auths":{"https://index.docker.io/v1/":{"auth":"bWU6cHc="},"ghcr.io":{}},"credHelpers":{"gcr.io":"gcloud"},"credsStore":"x"}`))
	if l["docker.io"].pass != "pw" || !l["ghcr.io"].Helper || !l["gcr.io"].Helper {
		t.Error("logins")
	}
	if len(ParseLogins([]byte("no"))) != 0 {
		t.Error("bad file")
	}
	// a login never goes to an address without TLS
	c := &Client{}
	if _, err := c.authorize(context.Background(), http.DefaultClient, []string{`Bearer realm="http://x.example/token"`}, Ref{Host: "reg.example", Repo: "a"}, Login{user: "me", pass: "pw"}); err == nil {
		t.Error("sent in the clear")
	}
}
