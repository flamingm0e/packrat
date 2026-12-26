package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"packrat/internal/systems"
)

// #332: pkr systems link --json never asks: without --fingerprint or
// --yes it's refused before anything is sent, and with them stdout is one
// JSON value.
func TestSystemLinkJSON(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Path)
		switch r.URL.Path {
		case "/api/v1/systems/check":
			json.NewEncoder(w).Encode(systems.Preview{URL: "https://nas2:8484", Name: "nas2", Fingerprint: "AA:BB", Cap: "full"})
		case "/api/v1/systems/link":
			json.NewEncoder(w).Encode(systems.Link{Name: "nas2", Access: "full"})
		}
	}))
	defer srv.Close()
	c := &client{http: srv.Client(), base: srv.URL}
	flags := func(fp string, yes bool) sysFlags {
		code, access, color, watch := "AAAA-BBBB-CCCC", "", 0, false
		return sysFlags{code: &code, access: &access, fingerprint: &fp, color: &color, watchOnly: &watch, yes: &yes}
	}
	out, err := captureStdout(t, func() error { return cmdSystemLink(c, &printer{json: true}, "nas2", flags("", false)) })
	if err == nil || !strings.Contains(err.Error(), "--fingerprint") || len(got) != 0 || out != "" {
		t.Fatalf("no fingerprint nor --yes: %v, sent %v, printed %q", err, got, out)
	}
	for _, f := range []sysFlags{flags("SHA256 aa:bb", false), flags("", true)} {
		got = nil
		out, err := captureStdout(t, func() error { return cmdSystemLink(c, &printer{json: true}, "nas2", f) })
		var l systems.Link
		dec := json.NewDecoder(strings.NewReader(out))
		if err != nil || dec.Decode(&l) != nil || l.Name != "nas2" || dec.More() || len(got) != 2 {
			t.Errorf("stdout isn't one JSON value: %q (%v, sent %v)", out, err, got)
		}
	}
	// a fingerprint that doesn't match links nothing
	got = nil
	if _, err := captureStdout(t, func() error { return cmdSystemLink(c, &printer{json: true}, "nas2", flags("CC:DD", false)) }); err == nil || len(got) != 1 {
		t.Errorf("another fingerprint: %v, sent %v", err, got)
	}
}
