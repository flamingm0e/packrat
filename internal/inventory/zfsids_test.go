package inventory

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"packrat/internal/sys"
)

// A running pool's ID is in the settings backup: the restore finds it by it.
func TestZFSIDs(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "guid"), []byte("tank\t1234567890\nvault\t99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &sys.Fake{Dir: dir, Commands: map[string]string{"zpool get -H -o name,value guid": "guid"}}
	ids, err := ZFSIDs(context.Background(), h, []Pool{{Engine: "zfs", Name: "tank", Imported: true}})
	if err != nil || ids["tank"] != "1234567890" {
		t.Fatalf("%v, %v", ids, err)
	}
	// without a running ZFS pool nothing is asked: zpool may be missing
	if ids, err := ZFSIDs(context.Background(), &sys.Fake{}, []Pool{{Engine: "zfs", Name: "old"}}); err != nil || len(ids) != 0 {
		t.Fatalf("%v, %v", ids, err)
	}
}
