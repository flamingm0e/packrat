package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// #268: a download that fails before sending anything answers an error;
// one that fails partway cuts the connection (never a short 200 that
// looks complete).
func TestEndStream(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "application/zip")
	rec.Header().Set("Content-Disposition", "attachment")
	cw := &sentWriter{ResponseWriter: rec}
	endStream(cw, errors.New("no such file"), func(w http.ResponseWriter, err error) {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	})
	if rec.Code != 404 || rec.Header().Get("Content-Disposition") != "" {
		t.Fatalf("nothing sent: %d %v", rec.Code, rec.Header())
	}
	rec = httptest.NewRecorder()
	cw = &sentWriter{ResponseWriter: rec}
	cw.Write([]byte("PK\x03\x04 part of a zip"))
	defer func() {
		if r := recover(); r != http.ErrAbortHandler {
			t.Fatalf("partway: recovered %v, want http.ErrAbortHandler", r)
		}
	}()
	endStream(cw, errors.New("read error"), func(http.ResponseWriter, error) { t.Fatal("answered after sending") })
	t.Fatal("didn't abort")
}
