package api

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"packrat/internal/auth"
	"packrat/internal/files"
)

// The files helper is this test binary.
func TestMain(m *testing.M) {
	if os.Getenv(files.HelperEnv) != "" {
		os.Exit(files.RunHelper(os.Stdin, os.Stdout))
	}
	os.Exit(m.Run())
}

func TestFilesView(t *testing.T) {
	root := t.TempDir()
	for n, b := range map[string]string{"a.png": "0123456789", "page.html": "<script>x</script>", "x.svg": "<svg/>", "d.pdf": "%PDF",
		"bin.dat": "a\x00b", "big.txt": strings.Repeat("a", files.ViewTextMax+1), "empty.txt": ""} {
		if err := os.WriteFile(filepath.Join(root, n), []byte(b), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Auth: &Auth{}, Files: &files.Manager{Exe: exe, GroupsOf: func(string) []string { return nil },
		Places: func(context.Context) ([]files.Place, error) {
			return []files.Place{{Name: "family", Kind: "share", Root: root}}, nil
		}}}
	ctx := context.WithValue(context.WithValue(context.Background(), userKey, "admin"), roleKey, auth.RoleAdmin)
	view := func(q string, head ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/v1/files/view?place=family&path="+q, nil).WithContext(ctx)
		for i := 0; i+1 < len(head); i += 2 {
			r.Header.Set(head[i], head[i+1])
		}
		rec := httptest.NewRecorder()
		s.filesView(rec, r)
		return rec
	}
	for _, c := range []struct {
		q, typ string
		code   int
	}{
		{"a.png", "image/png", 200}, {"page.html", files.TextType, 200}, {"x.svg", "image/svg+xml", 200}, {"x.svg&text=1", files.TextType, 200},
		{"d.pdf", "application/pdf", 200}, {"empty.txt", files.TextType, 200},
		{"bin.dat", "", 415}, {"a.png&text=1", files.TextType, 200}, {"big.txt", "", 413}, {"none", "", 404}, {".", "", 400}, {"../x", "", 400},
	} {
		rec := view(c.q)
		if rec.Code != c.code || c.typ != "" && rec.Header().Get("Content-Type") != c.typ {
			t.Errorf("%s: %d %s %s", c.q, rec.Code, rec.Header().Get("Content-Type"), rec.Body)
		}
		if c.code != 200 {
			continue
		}
		p := rec.Header().Get("Content-Security-Policy")
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(p, "frame-ancestors 'self'") ||
			c.typ != "application/pdf" && !strings.Contains(p, "sandbox") {
			t.Errorf("%s: headers %v", c.q, rec.Header())
		}
	}
	rec := view("a.png", "Range", "bytes=2-4")
	if rec.Code != 206 || rec.Body.String() != "234" || rec.Header().Get("Content-Range") != "bytes 2-4/10" {
		t.Errorf("range: %d %q %v", rec.Code, rec.Body, rec.Header())
	}
	if rec := view("a.png", "Range", "bytes=10-"); rec.Code != 416 {
		t.Errorf("past the end: %d", rec.Code)
	}
	if again := view("a.png", "If-None-Match", rec.Header().Get("ETag")); again.Code != 304 {
		t.Errorf("unchanged: %d", again.Code)
	}
	if other := view("a.png", "Range", "bytes=2-4", "If-Range", `"old"`); other.Code != 200 || other.Body.Len() != 10 {
		t.Errorf("If-Range of another version: %d %q", other.Code, other.Body)
	}
}
