package sys

import (
	"strings"
	"testing"
)

func TestInsideCommand(t *testing.T) {
	SetSelfDir("/usr/bin")
	defer SetSelfDir("")
	ok := InsideRunCmd("family", "0123456789abcdef", 12, false)
	for _, c := range [][]string{ok, InsideRunCmd("family", "0123456789abcdef", 0, true)} {
		if err := AllowedWrite("systemd-run", JobUnitArgs(JobUnit(7, "diska"), "Packrat job 7: Add", c)); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	for _, s := range []string{
		"/tmp/packratd -share-access family -rev 0123456789abcdef -of 1",
		"/usr/bin/packratd -share-access ../etc -rev 0123456789abcdef -of 1",
		"/usr/bin/packratd -share-access family -rev x -of 1",
		"/usr/bin/packratd -share-access family -rev 0123456789abcdef -of -1",
		"/usr/bin/packratd -share-access family -rev 0123456789abcdef -of 1 -config-dir",
		"/usr/bin/packratd -share-access family -rev 0123456789abcdef -of 1 -undo -undo",
		"/usr/bin/packratd -share-access family",
	} {
		if insideCommand(strings.Fields(s)) {
			t.Errorf("allowed: %s", s)
		}
	}
}
