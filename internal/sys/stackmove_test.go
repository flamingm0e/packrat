package sys

import (
	"slices"
	"testing"
)

func TestStackMoveCommands(t *testing.T) {
	SetStackFolders(func() []string { return []string{"/opt/stacks/app", "/etc", "/opt"} })
	t.Cleanup(func() { SetStackFolders(nil) })
	unit := func(c []string) bool {
		return AllowedWrite("systemd-run", JobUnitArgs(JobUnit(7, "diska"), "Move", c)) == nil
	}
	for _, c := range [][]string{
		StackCopyCmd("/opt/stacks/app", "/tank/apps/app", false),
		StackCopyCmd("/opt/stacks", "/mnt/pool/stacks", true),
		StackCopyCmd("/home/jo/app", "/mnt/pool/app", true),
		StackRemoveCmd("/opt/stacks/app"),
		StackEmptyCmd("/opt/stacks/app"),
		{"docker", "compose", "-p", "app", "-f", "/opt/stacks/app/compose.yaml", "--profile", "*", "down", "--remove-orphans"},
		{"docker", "compose", "-p", "app", "-f", "/opt/stacks/app/compose.yaml", "--profile", "*", "down"},
		{"docker", "volume", "rm", "app_cache"},
		{"zfs", "destroy", "tank/apps/app"},
		{"zfs", "destroy", "-r", "tank/apps/app"},
		{"docker", "compose", "-p", "app", "-f", "/opt/stacks/app/compose.yaml", "stop"},
		{"docker", "compose", "-p", "app", "-f", "/tank/apps/app/compose.yaml", "up", "-d", "--force-recreate"},
	} {
		if !unit(c) {
			t.Errorf("refused: %v", c)
		}
	}
	for _, c := range [][]string{
		StackCopyCmd("/etc", "/tank/apps/app", false),
		StackCopyCmd("/var/lib/docker", "/tank/apps/app", false),
		StackCopyCmd("/opt/stacks/app", "/opt/other", true),
		StackCopyCmd("/opt/stacks/app", "/tank", true),
		StackCopyCmd("/opt/stacks/app", "/etc/x", true),
		StackCopyCmd("/tank/a", "/tank/a/b", true),
		StackCopyCmd("/tank/a/b", "/tank/a", true),
		StackCopyCmd("/opt/../etc", "/tank/a", true),
		StackRemoveCmd("/opt/stacks/other"), // not one a stack came from
		StackEmptyCmd("/opt/stacks/other"),
		StackEmptyCmd("/opt"),
		StackRemoveCmd("/etc"),
		StackRemoveCmd("/opt"),
		{"rm", "-rf", "--one-file-system", "--", "/opt/stacks/app", "/tank"},
		{"docker", "compose", "-p", "app", "-f", "/opt/stacks/app/compose.yaml", "--profile", "*", "down", "--rmi", "all"},
		{"docker", "volume", "rm", "-f"},
		{"docker", "volume", "rm", "a", "b"},
		{"docker", "volume", "prune", "-f"},
		{"docker", "run", "x"},
		{"zfs", "destroy", "tank"},
		{"zfs", "destroy", "-R", "tank/apps/app"},
		{"zfs", "destroy", "-r", "tank/apps/app@x"},
		{"zfs", "rollback", "tank/apps/app"},
	} {
		if unit(c) {
			t.Errorf("allowed: %v", c)
		}
	}
	for p, want := range map[string]bool{"/opt/dockge/compose.yaml": true, "/opt/dockge/.env": true, "/opt/compose.yaml": false,
		"/opt/dockge/run.sh": false, "/opt/../etc/compose.yaml": false, "/tank/apps/app/compose.override.yaml": true} {
		if got := AllowedFile(p) == nil; got != want {
			t.Errorf("write %s: %v", p, got)
		}
	}
	if !slices.Contains(StackCopyCmd("/a/b", "/c/d", true), "--delete") || slices.Contains(StackCopyCmd("/a/b", "/c/d", false), "--delete") {
		t.Error("only the last pass deletes")
	}
}
