package sys

import (
	"strings"
	"testing"
)

func TestBtrfsReplicationAllowlist(t *testing.T) {
	const s = "/mnt/shelf/.snapshots/photos/packrat-repl-cold-20261201-020000"
	const s2 = "/mnt/shelf/.snapshots/photos/packrat-repl-cold-20261202-020000"
	ssh := func(user string, c ...string) []string { return BtrfsSSH(user, "backup-02", 22, c...) }
	write := [][]string{
		BtrfsSend("", s), BtrfsSend(s, s2),
		{"btrfs", "receive", "/mnt/cold/nas/photos"}, ssh("root", "btrfs", "receive", "/mnt/cold/nas/photos"),
		{"mkdir", "-p", "/mnt/cold/nas/photos"}, ssh("root", "mkdir", "-p", "/backup/nas/photos"),
		{"btrfs", "filesystem", "sync", "/mnt/cold/nas/photos"}, ssh("root", "btrfs", "filesystem", "sync", "/backup/nas/photos"),
		{"rmdir", "/mnt/cold/nas/photos/packrat-repl-cold-20261201-020000.unfinished"}, ssh("root", "rmdir", "/backup/nas/photos/packrat-repl-cold-20261201-020000.unfinished"),
		{"btrfs", "subvolume", "delete", "/mnt/cold/nas/photos/packrat-repl-cold-20261201-020000"},
		ssh("root", "btrfs", "subvolume", "delete", "/backup/nas/photos/packrat-repl-cold-20261201-020000"),
	}
	for _, c := range write {
		if err := AllowedWrite(c[0], c[1:]); err != nil {
			t.Errorf("%v: %v", c, err)
		}
		if Allowed(c[0], c[1:]) == nil {
			t.Errorf("a change passes as a read: %v", c)
		}
	}
	for _, c := range [][]string{
		{"btrfs", "subvolume", "show", s}, ssh("root", "btrfs", "subvolume", "show", s), {"ls", "-1", "/mnt/cold/nas"}, ssh("root", "ls", "-1", "/backup/nas"),
		ssh("root", "stat", "-f", "-c", "%T", "/backup"), {"btrfs", "filesystem", "du", "-s", "--raw", "/mnt/shelf/photos"},
	} {
		if err := Allowed(c[0], c[1:]); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	for _, c := range [][]string{
		BtrfsSend("", "/mnt/shelf/photos"),                                      // not a snapshot of ours
		BtrfsSend("", "/mnt/cold/nas/photos/packrat-repl-cold-20261201-020000"), // a copy
		BtrfsSend("/mnt/shelf/.snapshots/apps/packrat-repl-cold-20261201-020000", s2),
		ssh("root", "btrfs", "send", s), // only from here
		{"btrfs", "receive", "/etc"}, {"mkdir", "-p", "/root/x"},
		ssh("alex", "btrfs", "receive", "/mnt/cold/nas"),
		ssh("root", "btrfs", "receive", "/"), ssh("root", "btrfs", "receive", "/mnt/$(id)"), ssh("root", "btrfs", "receive", "/mnt/a b"), ssh("root", "btrfs", "receive", "/mnt/../etc"),
		ssh("root", "btrfs", "subvolume", "delete", "/mnt/cold/nas/photos"),
		ssh("root", "btrfs", "subvolume", "delete", "/mnt/cold/nas/photos/packrat-daily-20261201-0200"),
		ssh("root", "btrfs", "subvolume", "delete", "-c", "/mnt/cold/nas/photos/packrat-repl-cold-20261201-020000"),
		ssh("root", "rmdir", "/mnt/cold/nas"), ssh("root", "rmdir", "/mnt/cold/nas/x.unfinished"),
		ssh("root", "rm", "-rf", "/mnt/cold/nas"), ssh("root", "btrfs", "filesystem", "du", "-s", "--raw", "/mnt/cold"),
	} {
		if AllowedWrite(c[0], c[1:]) == nil || Allowed(c[0], c[1:]) == nil {
			t.Errorf("allowed: %s", strings.Join(c, " "))
		}
	}
}
