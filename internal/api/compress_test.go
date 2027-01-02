package api

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompress(t *testing.T) {
	long := strings.Repeat("packrat ", 1000)
	h := Compress(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		w.Header().Set("Content-Type", q.Get("type"))
		if q.Get("h") != "" {
			w.Header().Set(q.Get("h"), q.Get("v"))
		}
		if q.Get("flush") != "" {
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Error(err)
			}
		}
		if q.Get("code") == "304" {
			w.WriteHeader(304)
			return
		}
		if q.Get("flush") == "" {
			w.WriteHeader(http.StatusAccepted)
		}
		body := long
		if q.Get("short") != "" {
			body = "{}"
		}
		io.WriteString(w, body[:len(body)/2])
		io.WriteString(w, body[len(body)/2:])
	}))
	srv := httptest.NewServer(h)
	defer srv.Close()
	for _, c := range []struct {
		name, query, accept, rng string
		gz                       bool
	}{
		{"json", "type=application/json", "gzip, br", "", true},
		{"script", "type=text/javascript%3B+charset=utf-8", "br;q=1, gzip;q=0.5", "", true},
		{"with its length", "type=text/css&h=Content-Length&v=8000", "gzip", "", true},
		{"short", "type=application/json&short=1", "gzip", "", false},
		{"not accepted", "type=application/json", "br", "", false},
		{"refused", "type=application/json", "gzip;q=0", "", false},
		{"picture", "type=image/png", "gzip", "", false},
		{"stream", "type=text/event-stream", "gzip", "", false},
		{"flushed first", "type=text/plain&flush=1", "gzip", "", false},
		{"download", "type=text/plain&h=Content-Disposition&v=attachment", "gzip", "", false},
		{"secret", "type=application/json&h=Cache-Control&v=no-store", "gzip", "", false},
		{"compressed already", "type=text/css&h=Content-Encoding&v=br", "gzip", "", false},
		{"part", "type=text/plain", "gzip", "bytes=0-5", false},
	} {
		r, _ := http.NewRequest("GET", srv.URL+"/?"+c.query, nil)
		r.Header.Set("Accept-Encoding", c.accept)
		if c.rng != "" {
			r.Header.Set("Range", c.rng)
		}
		res, err := http.DefaultTransport.RoundTrip(r)
		if err != nil {
			t.Fatal(c.name, err)
		}
		var body io.Reader = res.Body
		if gz := res.Header.Get("Content-Encoding") == "gzip"; gz != c.gz {
			t.Errorf("%s: gzip = %v", c.name, gz)
		} else if gz {
			if body, err = gzip.NewReader(res.Body); err != nil {
				t.Fatal(c.name, err)
			}
		}
		b, err := io.ReadAll(body)
		res.Body.Close()
		want, code := long, http.StatusAccepted
		if c.name == "short" {
			want = "{}"
		}
		if c.name == "flushed first" {
			code = http.StatusOK
		}
		if err != nil || string(b) != want || res.StatusCode != code {
			t.Errorf("%s: %d, %d bytes, %v", c.name, res.StatusCode, len(b), err)
		}
	}
	r, _ := http.NewRequest("GET", srv.URL+"/?type=text/css&code=304", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	if res, err := http.DefaultTransport.RoundTrip(r); err != nil || res.StatusCode != 304 || res.Header.Get("Content-Encoding") != "" {
		t.Errorf("304 = %+v %v", res, err)
	}
}
