package api

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
)

// POST /api/v1/jobs has no dry run (POST /api/v1/jobs/plan is one): a
// request asking for one is refused, never queued as a real job (#164).
func TestSubmitJobRefusesDryRun(t *testing.T) {
	s, _ := authServer(t)
	if err := s.Modes.Set(config.Managing); err != nil {
		t.Fatal(err)
	}
	st, err := jobs.OpenStore(filepath.Join(t.TempDir(), "packrat.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s.Jobs = &jobs.Runner{Store: st, Config: s.Modes.Store,
		Inventory: func(context.Context) (*inventory.Inventory, error) { return &inventory.Inventory{}, nil }}
	rec := do(t, s, req{method: "POST", path: "/api/v1/jobs", local: true, csrf: true,
		body: map[string]any{"pool": "media", "task": "sync", "dry_run": true}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "dry_run") {
		t.Errorf("dry_run: %d %s, want 400 naming dry_run", rec.Code, rec.Body)
	}
	if active, _ := st.Active(); len(active) != 0 {
		t.Errorf("a dry run queued %d jobs", len(active))
	}
}
