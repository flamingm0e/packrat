package dav

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/files"
)

// The WebDAV tests run the real Files helper: this test binary, started
// as "<exe> files-helper", as the test's own user.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "files-helper" {
		os.Exit(files.RunHelper(os.Stdin, os.Stdout))
	}
	os.Exit(m.Run())
}

type kv map[string]string

func (k kv) Value(key string) (string, error) { return k[key], nil }
func (k kv) SetValue(key, v string) error     { k[key] = v; return nil }

// rig: robin may write family and read media, both over WebDAV; private
// has no WebDAV. It returns robin's password.
func rig(t *testing.T) (*Manager, string, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	st := &config.Store{Dir: t.TempDir()}
	fam, media := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(media, "song.mp3"), []byte("0123456789"), 0o644)
	if err := st.UpdateAccounts(func([]config.Account, []config.Group) ([]config.Account, []config.Group, error) {
		return []config.Account{{Name: "robin", UID: 1001}}, nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveShares(config.Shares{Shares: []config.Share{
		{Name: "family", Path: fam, WebDAV: true, Access: map[string]string{"robin": "rw"}},
		{Name: "media", Path: media, WebDAV: true, Access: map[string]string{"everyone": "r"}},
		{Name: "private", Path: t.TempDir(), Access: map[string]string{"robin": "rw"}},
	}}); err != nil {
		t.Fatal(err)
	}
	fm := &files.Manager{Exe: exe, GroupsOf: func(string) []string { return nil },
		Credential: func(string) (*syscall.Credential, error) { return nil, nil }}
	m := &Manager{Store: st, Files: fm, KV: kv{}, Now: func() time.Time { return time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC) }}
	pw, err := m.Add("robin", "robin-phone")
	if err != nil {
		t.Fatal(err)
	}
	return m, pw, fam
}

func do(m *Manager, pw, method, path, body string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = "nas:8484"
	r.RemoteAddr = "192.168.1.50:51000"
	if pw != "" {
		r.SetBasicAuth("robin", pw)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	m.ServeHTTP(w, r)
	return w
}

func TestPasswords(t *testing.T) {
	m, pw, _ := rig(t)
	if len(pw) != 19 || strings.Count(pw, "-") != 3 {
		t.Errorf("password %q", pw)
	}
	accs, _, _ := m.Store.Accounts()
	if h := accs[0].WebDAV[0].Hash; strings.Contains(h, strings.ReplaceAll(pw, "-", "")) || len(h) != 64 {
		t.Errorf("stored %q", h)
	}
	// typed without dashes, in capitals: the same password
	if m.check("robin", strings.ToUpper(strings.ReplaceAll(pw, "-", ""))) != "robin-phone" || m.check("robin", "nope") != "" || m.check("sam", pw) != "" {
		t.Error("check")
	}
	if _, err := m.Add("robin", "robin-phone"); err == nil {
		t.Error("the same device twice")
	}
	if _, err := m.Add("robin", "Robin Phone!"); err == nil {
		t.Error("a bad device name")
	}
	do(m, pw, "PROPFIND", "/dav/", "", "Depth", "0")
	ps, _ := m.Passwords("robin")
	if len(ps) != 1 || ps[0].LastUsed == nil || ps[0].Added != "2026-12-12" {
		t.Errorf("passwords = %+v", ps)
	}
	if err := m.Remove("robin", "robin-phone"); err != nil {
		t.Fatal(err)
	}
	if w := do(m, pw, "PROPFIND", "/dav/", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("a removed password: %d", w.Code)
	}
	// the same name again starts unused
	if _, err := m.Add("robin", "robin-phone"); err != nil {
		t.Fatal(err)
	}
	if ps, _ := m.Passwords("robin"); len(ps) != 1 || ps[0].LastUsed != nil {
		t.Errorf("a new password with an old name: %+v", ps)
	}
}

func TestSignIn(t *testing.T) {
	m, pw, _ := rig(t)
	if w := do(m, "", "PROPFIND", "/dav/", ""); w.Code != http.StatusUnauthorized || !strings.Contains(w.Header().Get("WWW-Authenticate"), "Basic") {
		t.Errorf("no sign-in: %d %v", w.Code, w.Header())
	}
	for range 5 {
		do(m, "wrong", "PROPFIND", "/dav/", "")
	}
	if w := do(m, pw, "PROPFIND", "/dav/", ""); w.Code != http.StatusTooManyRequests {
		t.Errorf("after 5 failures: %d", w.Code)
	}
}

func TestFiles(t *testing.T) {
	m, pw, fam := rig(t)
	check := func(w *httptest.ResponseRecorder, code int, what string) {
		t.Helper()
		if w.Code != code {
			t.Errorf("%s: %d, want %d: %s", what, w.Code, code, w.Body.String())
		}
	}
	w := do(m, pw, "PROPFIND", "/dav/", "", "Depth", "1")
	check(w, http.StatusMultiStatus, "root")
	if b := w.Body.String(); !strings.Contains(b, "/dav/family/") || !strings.Contains(b, "/dav/media/") || strings.Contains(b, "private") {
		t.Errorf("root lists:\n%s", b)
	}
	check(do(m, pw, "PROPFIND", "/dav/private/", ""), http.StatusNotFound, "a share without WebDAV")
	check(do(m, pw, "MKCOL", "/dav/family/docs", ""), http.StatusCreated, "mkcol")
	check(do(m, pw, "MKCOL", "/dav/family/docs", ""), http.StatusMethodNotAllowed, "mkcol again")
	check(do(m, pw, "MKCOL", "/dav/family/no/such", ""), http.StatusConflict, "mkcol without its parent")
	check(do(m, pw, "PUT", "/dav/family/docs/a%20b.txt", "hello world"), http.StatusCreated, "put")
	check(do(m, pw, "PUT", "/dav/family/docs/a%20b.txt", "hello again"), http.StatusNoContent, "put over")
	check(do(m, pw, "PUT", "/dav/family/nope/x.txt", "x"), http.StatusConflict, "put without its folder")
	w = do(m, pw, "GET", "/dav/family/docs/a%20b.txt", "")
	check(w, http.StatusOK, "get")
	if w.Body.String() != "hello again" || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Header().Get("ETag") == "" {
		t.Errorf("get: %q %v", w.Body.String(), w.Header())
	}
	w = do(m, pw, "GET", "/dav/family/docs/a%20b.txt", "", "Range", "bytes=6-")
	check(w, http.StatusPartialContent, "range")
	if w.Body.String() != "again" || w.Header().Get("Content-Range") != "bytes 6-10/11" {
		t.Errorf("range: %q %v", w.Body.String(), w.Header())
	}
	check(do(m, pw, "GET", "/dav/family/docs/a%20b.txt", "", "Range", "bytes=50-"), http.StatusRequestedRangeNotSatisfiable, "range past the end")
	w = do(m, pw, "PROPFIND", "/dav/family/docs/", "", "Depth", "1")
	check(w, http.StatusMultiStatus, "propfind")
	if b := w.Body.String(); !strings.Contains(b, "<D:href>/dav/family/docs/a%20b.txt</D:href>") || !strings.Contains(b, "<D:getcontentlength>11</D:getcontentlength>") || !strings.Contains(b, "<D:collection/>") {
		t.Errorf("propfind:\n%s", b)
	}
	check(do(m, pw, "COPY", "/dav/family/docs/a%20b.txt", "", "Destination", "https://nas:8484/dav/family/b.txt"), http.StatusCreated, "copy")
	check(do(m, pw, "MOVE", "/dav/family/b.txt", "", "Destination", "/dav/family/docs/c.txt"), http.StatusCreated, "move")
	check(do(m, pw, "MOVE", "/dav/family/docs/c.txt", "", "Destination", "/dav/family/docs/a%20b.txt", "Overwrite", "F"), http.StatusPreconditionFailed, "move over, not allowed")
	check(do(m, pw, "MOVE", "/dav/family/docs/c.txt", "", "Destination", "/dav/family/docs/a%20b.txt"), http.StatusNoContent, "move over")
	check(do(m, pw, "COPY", "/dav/family/docs/", "", "Destination", "/dav/family/docs2/"), http.StatusCreated, "copy a folder")
	if b, _ := os.ReadFile(filepath.Join(fam, "docs2", "a b.txt")); string(b) != "hello again" {
		t.Errorf("copied folder: %q", b)
	}
	check(do(m, pw, "COPY", "/dav/family/docs/", "", "Destination", "/dav/media/docs/"), http.StatusBadGateway, "copy to another share")
	check(do(m, pw, "DELETE", "/dav/family/docs2/", ""), http.StatusNoContent, "delete a folder")
	if _, err := os.Stat(filepath.Join(fam, "docs2")); !os.IsNotExist(err) {
		t.Error("docs2 is still there")
	}
	check(do(m, pw, "DELETE", "/dav/family/", ""), http.StatusForbidden, "delete the share")
	check(do(m, pw, "GET", "/dav/family/../media/song.mp3", ""), http.StatusBadRequest, "..")
	// a read share: reads only
	check(do(m, pw, "GET", "/dav/media/song.mp3", ""), http.StatusOK, "read a read share")
	check(do(m, pw, "PUT", "/dav/media/new.txt", "x"), http.StatusForbidden, "write a read share")
	// Finder and Windows: LOCK makes the file, PROPPATCH says yes
	w = do(m, pw, "LOCK", "/dav/family/locked.docx", `<?xml version="1.0"?><D:lockinfo xmlns:D="DAV:"/>`)
	check(w, http.StatusCreated, "lock a new name")
	if !strings.HasPrefix(w.Header().Get("Lock-Token"), "<opaquelocktoken:") {
		t.Errorf("lock token %q", w.Header().Get("Lock-Token"))
	}
	w = do(m, pw, "PROPPATCH", "/dav/family/locked.docx", `<?xml version="1.0"?><D:propertyupdate xmlns:D="DAV:" xmlns:Z="urn:schemas-microsoft-com:"><D:set><D:prop><Z:Win32LastModifiedTime>x</Z:Win32LastModifiedTime></D:prop></D:set></D:propertyupdate>`)
	check(w, http.StatusMultiStatus, "proppatch")
	if !strings.Contains(w.Body.String(), "Win32LastModifiedTime") {
		t.Errorf("proppatch: %s", w.Body.String())
	}
	check(do(m, pw, "UNLOCK", "/dav/family/locked.docx", ""), http.StatusNoContent, "unlock")
	w = do(m, pw, "OPTIONS", "/dav/family/", "")
	if w.Header().Get("DAV") != "1, 2" {
		t.Errorf("options: %v", w.Header())
	}
	// read-only mode: reads only
	m.ReadOnly = func() bool { return true }
	check(do(m, pw, "PUT", "/dav/family/ro.txt", "x"), http.StatusForbidden, "write in read-only mode")
	check(do(m, pw, "GET", "/dav/family/docs/a%20b.txt", ""), http.StatusOK, "read in read-only mode")
}

func TestByteRange(t *testing.T) {
	for _, c := range []struct {
		h    string
		s, n int64
		ok   bool
	}{{"bytes=0-", 0, 10, true}, {"bytes=2-4", 2, 3, true}, {"bytes=-3", 7, 3, true}, {"bytes=8-20", 8, 2, true}, {"bytes=10-", 0, 0, false}, {"bytes=1-2,4-5", 0, 0, false}, {"items=1-2", 0, 0, false}} {
		s, n, ok := files.ByteRange(c.h, 10)
		if ok != c.ok || (ok && (s != c.s || n != c.n)) {
			t.Errorf("%s: %d %d %v", c.h, s, n, ok)
		}
	}
}

func TestReplacementSafety(t *testing.T) {
	m, p, dir := rig(t)
	target := "/dav/family/dst"
	if err := os.WriteFile(dir+"/dst", []byte("previous"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"COPY", "MOVE"} {
		if w := do(m, p, op, "/dav/family/missing", "", "Destination", target); w.Code != 404 {
			t.Fatalf("%s: %d", op, w.Code)
		}
		if w := do(m, p, op, target+"/child", "", "Destination", target); w.Code != 403 {
			t.Fatalf("overlap: %d", w.Code)
		}
	}
	for _, h := range [][]string{{"If-None-Match", "*"}, {"If-Match", "\"stale\""}} {
		if w := do(m, p, "PUT", target, "replacement", h...); w.Code != 412 {
			t.Fatalf("%v: %d", h, w.Code)
		}
	}
	if b, err := os.ReadFile(dir + "/dst"); err != nil || string(b) != "previous" {
		t.Fatalf("destination lost: %s %v", b, err)
	}
	tag := do(m, p, "GET", target, "").Header().Get("ETag")
	if w := do(m, p, "PUT", target, "new", "If-Match", tag); tag == "" || w.Code != 204 {
		t.Fatalf("matching tag %s: %d", tag, w.Code)
	}
}

func TestDeletePreconditionsAndForeignDestination(t *testing.T) {
	m, p, _ := rig(t)
	a, b := "/dav/family/a.txt", "/dav/family/b.txt"
	do(m, p, "PUT", a, "old")
	tag := do(m, p, "HEAD", a, "").Header().Get("ETag")
	do(m, p, "PUT", a, "new contents")
	do(m, p, "PUT", b, "original")
	for _, h := range [][]string{{"If-Match", tag}, {"If-None-Match", "*"}} {
		if w := do(m, p, "DELETE", a, "", h...); w.Code != 412 {
			t.Fatal(w.Code)
		}
	}
	for _, method := range []string{"MOVE", "COPY"} {
		for _, dest := range []string{"https://other.example", "https://nas:1234", "//other.example"} {
			if w := do(m, p, method, a, "", "Destination", dest+b); w.Code != 502 {
				t.Fatal(method, dest, w.Code)
			}
		}
	}
	if do(m, p, "GET", a, "").Body.String() != "new contents" || do(m, p, "GET", b, "").Body.String() != "original" {
		t.Fatal("unexpected file change")
	}
	tag = do(m, p, "HEAD", a, "").Header().Get("ETag")
	if w := do(m, p, "DELETE", a, "", "If-Match", tag); w.Code != 204 {
		t.Fatal(w.Code)
	}
}

// A sync tool sends each file's date, and misses edits without it (#502).
func TestUploadDate(t *testing.T) {
	m, p, dir := rig(t)
	url, f := "/dav/family/dated.txt", dir+"/dated.txt"
	put := func(body, date string, more ...string) *httptest.ResponseRecorder {
		t.Helper()
		return do(m, p, "PUT", url, body, append([]string{"X-OC-Mtime", date}, more...)...)
	}
	date := func() int64 {
		t.Helper()
		fi, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		return fi.ModTime().Unix()
	}
	for _, d := range []string{"1600000000", "1600000000.25"} {
		if w := put("one", d); w.Code/100 != 2 || w.Header().Get("X-OC-Mtime") != "accepted" || date() != 1600000000 {
			t.Errorf("%s: %d %v, dated %d", d, w.Code, w.Header(), date())
		}
	}
	// the same date and size again is still another version
	tag := do(m, p, "GET", url, "").Header().Get("ETag")
	if w := put("two", "1600000000", "If-Match", tag); w.Code != http.StatusNoContent {
		t.Fatalf("matching tag: %d", w.Code)
	}
	if w := put("six", "1600000000", "If-Match", tag); w.Code != http.StatusPreconditionFailed {
		t.Errorf("an old tag after an edit with the same date and size: %d", w.Code)
	}
	// no date, or one that makes no sense: the upload's time
	for _, d := range []string{"", "yesterday", "-5", "0", "99999999999999"} {
		if w := put("new", d); w.Code != http.StatusNoContent || w.Header().Get("X-OC-Mtime") != "" || time.Since(time.Unix(date(), 0)) > time.Minute {
			t.Errorf("%q: %d %v, dated %d", d, w.Code, w.Header(), date())
		}
	}
}
