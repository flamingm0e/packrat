package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/spindown"
	"packrat/internal/sys"
)

// Read-only mode answers a dry run, and refuses everything else before a
// command or a setting.
func TestSpindownReadOnly(t *testing.T) {
	id := "/dev/disk/by-id/ata-EXAMPLE_1"
	inv := &inventory.Inventory{Disks: []disks.Disk{{Name: "sdb", ByID: id, Rotational: true, SMART: &disks.SMART{Available: true, Protocol: "ATA"}}}}
	fake := &sys.Fake{ReadOnly: true, Exit: map[string]int{"systemctl is-active hd-idle": 4}, Commands: map[string]string{"systemctl is-active hd-idle": ""}}
	st := &config.Store{Dir: t.TempDir()}
	s := testServer()
	s.Modes = &Modes{Store: st, ForcedReadOnly: true}
	s.Spindown = &spindown.Manager{Host: fake, Store: st, Inventory: func(context.Context) (*inventory.Inventory, error) { return inv, nil },
		Using: func(string, []string) string { return "" }, Managing: func() bool { return false }, Window: func(time.Time) (bool, time.Time) { return false, time.Time{} }}
	post := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/disks/sdb/spindown", strings.NewReader(body)))
		return w
	}
	for body, want := range map[string]int{
		`{}`:                                  http.StatusConflict,
		`{"after_minutes":20}`:                http.StatusConflict,
		`{"dry_run":true}`:                    http.StatusOK,
		`{"after_minutes":20,"dry_run":true}`: http.StatusOK,
		`{"after_minutes":15,"dry_run":true}`: http.StatusBadRequest,
	} {
		if w := post(body); w.Code != want {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	for _, c := range fake.Calls {
		if strings.HasPrefix(c, "smartctl") {
			t.Errorf("ran %s", c)
		}
	}
	if set, _ := st.Spindown(); len(set.Disks) != 0 {
		t.Errorf("saved %+v", set)
	}
	if w := get(t, s, "/api/v1/spindown"); w.Code != 200 || !strings.Contains(w.Body.String(), `"can":true`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}
