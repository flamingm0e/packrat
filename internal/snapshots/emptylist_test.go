package snapshots

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"packrat/internal/config"
)

// A plan for Btrfs subvolumes only has an empty list of datasets, not null:
// the Backups page goes over it.
func TestSubvolumePlanHasDatasetList(t *testing.T) {
	m, _ := setup(t)
	if err := m.Store.SaveBackups(config.Backups{Snapshots: []config.SnapshotPlan{{Name: "bt", Subvolumes: []string{"fast/photos"}, Every: "hourly", Enabled: true}}}); err != nil {
		t.Fatal(err)
	}
	ov, err := m.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(ov.Plans); len(ov.Plans) != 1 || strings.Contains(string(b), "\"datasets\":null") {
		t.Errorf("%s", b)
	}
}
