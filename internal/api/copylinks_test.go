package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"packrat/internal/auth"
	"packrat/internal/config"
	"packrat/internal/files"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
	"packrat/internal/remotes"
	"packrat/internal/sys"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemoteCopyFollowsNoLinks(t *testing.T) {
	st, err := jobs.OpenStore(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "ls"), []byte(`[{"Name":"stuff","IsDir":false,"Size":1}]`), 0o600)
	root, outside := t.TempDir(), t.TempDir()
	os.Mkdir(filepath.Join(outside, "sub"), 0o755)
	os.Symlink(outside, filepath.Join(root, "incoming"))
	t.Setenv(files.HelperEnv, "1")
	exe, _ := os.Executable()
	h := &sys.Fake{Dir: d, Commands: map[string]string{"rclone lsjson cloud: --max-depth 1 --config " + sys.RcloneConfig: "ls"}, Written: map[string]string{sys.RcloneConfig: "[cloud]\ntype = local\n"}}
	s := &Server{Auth: &Auth{}, Remotes: &remotes.Manager{Host: h}, Jobs: &jobs.Runner{Store: st, Config: &config.Store{Dir: t.TempDir()}},
		Inventory: func(context.Context) (*inventory.Inventory, error) { return &inventory.Inventory{}, nil },
		Files:     &files.Manager{Exe: exe, Places: func(context.Context) ([]files.Place, error) { return []files.Place{{Name: "docs", Root: root}}, nil }}}
	ctx := context.WithValue(context.WithValue(context.Background(), userKey, "admin"), roleKey, auth.RoleAdmin)
	for _, b := range []string{
		`{"place":"remote:cloud","paths":["stuff"],"to_place":"docs","to":"incoming"}`,
		`{"place":"docs","paths":["incoming"],"to_place":"remote:cloud","to":""}`,
		`{"place":"docs","paths":["incoming/sub"],"to_place":"remote:cloud","to":""}`,
	} {
		w := httptest.NewRecorder()
		s.filesCopy(w, httptest.NewRequest("POST", "/api/v1/files/copy", strings.NewReader(b)).WithContext(ctx))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", b, w.Code, w.Body.String())
		}
	}
	if a, _ := st.Active(); len(a) != 0 {
		t.Error("a job was made")
	}
}
