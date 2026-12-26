package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"packrat/internal/auth"
	"packrat/internal/files"
	"packrat/internal/jobs"
)

// Files refuses uploads and changes in a share whose access gives the
// user Read, though the folder itself is writable (#168).
func TestFilesReadShareRefusesChanges(t *testing.T) {
	root := t.TempDir()
	os.Chmod(root, 0o777) //nolint:errcheck
	s := &Server{Auth: &Auth{}, Files: &files.Manager{
		GroupsOf: func(string) []string { return []string{"family"} },
		Places: func(context.Context) ([]files.Place, error) {
			return []files.Place{
				{Name: "ByUser", Root: root, Access: map[string]string{"robin": "r"}},
				{Name: "ByGroup", Root: root, Access: map[string]string{"@family": "r"}},
				{Name: "ByEveryone", Root: root, Access: map[string]string{"everyone": "r"}},
			}, nil
		}}}
	ctx := context.WithValue(context.WithValue(context.Background(), userKey, "robin"), roleKey, auth.RoleUser)
	for _, place := range []string{"ByUser", "ByGroup", "ByEveryone"} {
		for _, op := range []string{"mkdir", "rename", "trash", "restore"} {
			r := httptest.NewRequest("POST", "/api/v1/files/"+op, strings.NewReader(`{"place":"`+place+`","path":"new","to":"x","paths":["a"],"snapshot":"s"}`)).WithContext(ctx)
			rec := httptest.NewRecorder()
			s.filesChange(op)(rec, r)
			if rec.Code != 403 || !strings.Contains(rec.Body.String(), "but not change it") {
				t.Errorf("%s %s: %d %s", place, op, rec.Code, rec.Body)
			}
		}
		r := httptest.NewRequest("POST", "/api/v1/files/upload?place="+place+"&path=new.txt", bytes.NewReader([]byte("x"))).WithContext(ctx)
		rec := httptest.NewRecorder()
		s.filesUpload(rec, r)
		if rec.Code != 403 {
			t.Errorf("%s upload: %d %s", place, rec.Code, rec.Body)
		}
	}
	if es, _ := os.ReadDir(root); len(es) != 0 {
		t.Errorf("the share changed: %v", es)
	}
	// #271: the places say robin can't write, so Files offers no writing
	r := httptest.NewRequest("GET", "/api/v1/files/places", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	s.filesPlaces(rec, r)
	var v FilesPlaces
	json.Unmarshal(rec.Body.Bytes(), &v) //nolint:errcheck
	if len(v.Shares) != 3 {
		t.Fatalf("places: %d %s", rec.Code, rec.Body)
	}
	for _, p := range v.Shares {
		if p.CanWrite {
			t.Errorf("%s: can_write for a read-only user", p.Name)
		}
	}
}

// A copy between places on the NAS starts only as it was reviewed, and
// only for admins (Phase 16).
func TestFilesCopyNeedsItsReview(t *testing.T) {
	s := &Server{Auth: &Auth{}, Jobs: &jobs.Runner{}, Files: &files.Manager{
		Places: func(context.Context) ([]files.Place, error) {
			return []files.Place{{Name: "docs", Root: t.TempDir()}}, nil
		}}}
	call := func(role string, h http.HandlerFunc, body string) *httptest.ResponseRecorder {
		ctx := context.WithValue(context.WithValue(context.Background(), userKey, "robin"), roleKey, role)
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest("POST", "/api/v1/files/copy", strings.NewReader(body)).WithContext(ctx))
		return rec
	}
	body := `{"place":"docs","paths":["a"],"to_place":"docs","to":"b","revision":"r1"}`
	plan := `{"place":"docs","paths":["a"],"to_place":"docs","to":""}`
	for name, h := range map[string]http.HandlerFunc{plan: s.filesCopyPlan, body: s.filesCopy} {
		if rec := call(auth.RoleUser, h, name); rec.Code != 403 {
			t.Errorf("%s as a share user: %d %s", name, rec.Code, rec.Body)
		}
	}
	if rec := call(auth.RoleAdmin, s.filesCopy, body); rec.Code != 409 || !strings.Contains(rec.Body.String(), "review") {
		t.Errorf("without a review: %d %s", rec.Code, rec.Body)
	}
	// a review of something else doesn't do, and is used up
	s.copies.put(&files.CopyPlan{CopyRequest: files.CopyRequest{Place: "docs", Paths: []string{"other"}, ToPlace: "docs", To: "b"}, Revision: "r1"})
	if rec := call(auth.RoleAdmin, s.filesCopy, body); rec.Code != 409 {
		t.Errorf("another copy's review: %d %s", rec.Code, rec.Body)
	}
	if s.copies.take("r1") != nil {
		t.Error("a review can be used twice")
	}
	if rec := call(auth.RoleAdmin, s.filesCopyPlan, plan); rec.Code != 400 || !strings.Contains(rec.Body.String(), "\"invalid\"") {
		t.Errorf("a place copies may not go: %d %s", rec.Code, rec.Body)
	}
}
