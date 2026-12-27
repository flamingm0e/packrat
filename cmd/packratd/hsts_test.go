package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// An HTTPS-only rule covers the name on every port, so it breaks the
// shortcuts to apps' http ports: browsers are told to forget it.
func TestForgetHSTS(t *testing.T) {
	rec := httptest.NewRecorder()
	forgetHSTS(http.NotFoundHandler()).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if got := rec.Header().Get("Strict-Transport-Security"); got != "max-age=0" {
		t.Errorf("Strict-Transport-Security = %q", got)
	}
}
