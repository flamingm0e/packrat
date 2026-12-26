package jobs

import (
	"context"
	"strings"
	"testing"
	"time"

	"packrat/internal/sys"
)

func TestBtrfsRemoveProgress(t *testing.T) {
	key := "btrfs filesystem show --raw /mnt/vault"
	f := &sys.Fake{Dir: "testdata", Commands: map[string]string{key: "btrfs-show-remove-1.txt"}}
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	r := &Runner{Host: f, Now: func() time.Time { return now }}
	j := &Job{Params: map[string]string{}}
	s := Step{Kind: "unit", Label: "Moving the data off sdq", Cmd: []string{"btrfs", "device", "remove", "4", "/mnt/vault"}}
	r.btrfsRemoveProgress(context.Background(), j, s, 0, 100)
	if j.Progress != 0 || j.Params["btr-start"] != "2000000000" {
		t.Fatalf("first look: %v %v", j.Progress, j.Params)
	}
	f.Commands[key] = "btrfs-show-remove-2.txt"
	now = now.Add(30 * time.Minute)
	r.btrfsRemoveProgress(context.Background(), j, s, 0, 100)
	if j.Progress != 75 || !strings.Contains(j.ProgressText, "75%") || j.ETA != "10 min to go" {
		t.Errorf("later: %v %q %q", j.Progress, j.ProgressText, j.ETA)
	}
}
