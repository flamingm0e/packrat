package api

import (
	"compress/gzip"
	"mime"
	"net/http"
	"strings"
	"sync"
)

var gzips = sync.Pool{New: func() any { w, _ := gzip.NewWriterLevel(nil, 5); return w }}

// compressible: text worth compressing. Not files people download, log
// streams or pictures: their types aren't here.
var compressible = map[string]bool{"text/html": true, "text/css": true, "text/javascript": true, "application/javascript": true,
	"application/json": true, "image/svg+xml": true, "text/plain": true, "application/manifest+json": true}

// Compress gzips the web UI and the API's answers for browsers that take it
// (#497). Left as they are: short answers, parts of files, downloads, and
// what's marked no-store, which can hold secrets.
func Compress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodPost || r.Header.Get("Range") != "" || r.Header.Get("Upgrade") != "" || !takesGzip(r.Header.Get("Accept-Encoding")) {
			next.ServeHTTP(w, r)
			return
		}
		c := &compressWriter{ResponseWriter: w}
		defer c.close()
		next.ServeHTTP(c, r)
	})
}

// takesGzip: gzip is in an Accept-Encoding header, and not refused (q=0).
func takesGzip(h string) bool {
	for _, e := range strings.Split(h, ",") {
		name, q, _ := strings.Cut(strings.TrimSpace(e), ";")
		if strings.EqualFold(strings.TrimSpace(name), "gzip") {
			q = strings.TrimLeft(strings.ReplaceAll(q, " ", ""), "q=")
			return q == "" || strings.Trim(q, "0.") != ""
		}
	}
	return false
}

type compressWriter struct {
	http.ResponseWriter
	code    int // the status to send (0: none asked for yet)
	decided bool
	gz      *gzip.Writer
}

// WriteHeader waits for the first bytes: how many there are decides.
func (c *compressWriter) WriteHeader(code int) {
	if c.decided || code < 200 {
		c.ResponseWriter.WriteHeader(code)
		return
	}
	if c.code == 0 {
		c.code = code
	}
	if code == http.StatusNoContent || code == http.StatusNotModified {
		c.decide(0)
	}
}

func (c *compressWriter) decide(n int) {
	c.decided = true
	h := c.Header()
	t, _, _ := mime.ParseMediaType(h.Get("Content-Type"))
	if compressible[t] && h.Get("Content-Encoding") == "" && h.Get("Content-Disposition") == "" && h.Get("Content-Range") == "" && !strings.Contains(h.Get("Cache-Control"), "no-store") {
		h.Add("Vary", "Accept-Encoding")
		if n >= 1024 {
			h.Set("Content-Encoding", "gzip")
			h.Del("Content-Length")
			h.Del("Accept-Ranges")
			c.gz = gzips.Get().(*gzip.Writer)
			c.gz.Reset(c.ResponseWriter)
		}
	}
	if c.code != 0 {
		c.ResponseWriter.WriteHeader(c.code)
	}
}

func (c *compressWriter) Write(b []byte) (int, error) {
	if !c.decided {
		c.decide(len(b))
	}
	if c.gz != nil {
		return c.gz.Write(b)
	}
	return c.ResponseWriter.Write(b)
}

// FlushError sends what there is so far. Before the first bytes the answer
// is a stream: it stays as it is.
func (c *compressWriter) FlushError() error {
	if !c.decided {
		c.decide(0)
	}
	if c.gz != nil {
		if err := c.gz.Flush(); err != nil {
			return err
		}
	}
	return http.NewResponseController(c.ResponseWriter).Flush()
}

// Flush is for handlers that ask for an http.Flusher.
func (c *compressWriter) Flush() { _ = c.FlushError() }

// Unwrap lets http.ResponseController reach the connection (terminals).
func (c *compressWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

func (c *compressWriter) close() {
	if !c.decided {
		if c.code != 0 {
			c.decide(0)
		}
		return
	}
	if c.gz != nil {
		_ = c.gz.Close()
		c.gz.Reset(nil)
		gzips.Put(c.gz)
	}
}
