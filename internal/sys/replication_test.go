package sys

import (
	"strings"
	"testing"
)

func TestReplicationAllowlist(t *testing.T) {
	SetSelfDir("/usr/bin")
	t.Cleanup(func() { SetSelfDir("") })
	snap := ReplSnapshotName("offsite", "20261207-150405")
	ssh := func(zfs ...string) []string { return ReplSSH("root", "backup-02", 22, zfs...) }
	writes := [][]string{
		{"zfs", "snapshot", "tank/photos@" + snap},
		{"zfs", "snapshot", "-r", "tank/photos@" + snap, "tank/docs@" + snap},
		{"zfs", "destroy", "-r", "tank/photos@" + snap + "," + ReplSnapshotName("offsite", "20261206-150405")},
		{"zfs", "send", "-w", "-P", "-v", "tank/photos@" + snap},
		{"zfs", "send", "-w", "-P", "-v", "-R", "-i", "@" + ReplSnapshotName("offsite", "20261206-150405"), "tank/photos@" + snap},
		{"zfs", "send", "-P", "-v", "-t", "1-e604ea4bf-e0-789c63a2"},
		append([]string{"zfs"}, ReplReceiveArgs("backup/vault01/photos")...),
		{"zfs", "receive", "-A", "backup/vault01/photos"},
		ssh(ReplReceiveArgs("rpool/vault01/photos")...),
		ssh("destroy", "-r", "rpool/vault01/photos@"+snap),
		append([]string{"systemd-run"}, JobUnitArgs(JobUnit(7, "replicate"), "Packrat job 7: replicate · offsite", ReplRunCmd("offsite", "0123456789abcdef"))...),
	}
	for _, c := range writes {
		if err := AllowedWrite(c[0], c[1:]); err != nil {
			t.Errorf("refused: %s", strings.Join(c, " "))
		}
	}
	reads := [][]string{
		ssh("list", "-Hp", "-t", "snapshot", "-o", "name,creation,used", "-s", "createtxg", "-d", "1", "rpool/vault01/photos"),
		ssh("get", "-H", "-o", "value", "receive_resume_token", "rpool/vault01/photos"),
	}
	for _, c := range reads {
		if err := Allowed(c[0], c[1:]); err != nil {
			t.Errorf("read refused: %s", strings.Join(c, " "))
		}
	}
	denied := [][]string{
		{"zfs", "destroy", "-r", "tank/photos@autosnap_2026"}, // another tool's
		{"zfs", "send", "tank/photos@" + snap},                // not raw
		{"zfs", "send", "-w", "-P", "-v", "-I", "@" + snap, "tank/photos@" + snap},
		{"zfs", "send", "-w", "-P", "-v", "-i", "@autosnap", "tank/photos@" + snap},
		{"zfs", "receive", "-F", "backup/vault01/photos"},                     // rolls back
		{"zfs", "receive", "-s", "-u", "-o", "readonly=on", "backup/vault01"}, // other options
		append([]string{"zfs"}, ReplReceiveArgs("backup")...),                 // a pool's root
		ssh("destroy", "-r", "rpool/vault01"),
		ssh("receive", "-F", "rpool/vault01/photos"),
		ssh("list;", "rm", "-rf", "/"),
		append(ReplSSH("root", "backup-02", 22, "list")[:2], "/root/.ssh/id_rsa", "-p", "22"),
		{"ssh", "-i", SyncKey, "-p", "22", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=" + SyncKnownHosts, "root@b", "zfs", "list"},
		append([]string{"systemd-run"}, JobUnitArgs(JobUnit(7, "replicate"), "Packrat job 7: replicate · offsite", []string{"/tmp/packratd", "-replicate", "offsite", "-rev", "0123456789abcdef"})...),
	}
	// (snapshot plans and datasets have their own rules for zfs destroy)
	for _, c := range denied {
		if AllowedWrite(c[0], c[1:]) == nil || Allowed(c[0], c[1:]) == nil {
			t.Errorf("allowed: %s", strings.Join(c, " "))
		}
	}
	if !ReplSnapshotOf("offsite", snap) || ReplSnapshotOf("off", snap) || ReplSnapshotOf("offsite", "packrat-repl-offsite-x-20261207-150405") {
		t.Error("ReplSnapshotOf")
	}
}

// The hour the clocks repeat: "b" at the end (#443), and nothing else.
func TestReplSnapshotRepeatedHour(t *testing.T) {
	n := ReplSnapshotName("offsite", "20261101-010002b")
	if !ReplSnapshotOf("offsite", n) || !ReplSnapshot(n) {
		t.Error(n)
	}
	for _, a := range [][]string{{"zfs", "snapshot", "tank/photos@" + n}, {"zfs", "destroy", "tank/photos@" + n}} {
		if err := AllowedWrite(a[0], a[1:]); err != nil {
			t.Error(err)
		}
	}
	for _, bad := range []string{n + "b", "packrat-repl-offsite-20261101-010002c", "packrat-repl-offsite-20261101-010002b x"} {
		if ReplSnapshot(bad) || ReplSnapshotOf("offsite", bad) {
			t.Error(bad)
		}
	}
}
