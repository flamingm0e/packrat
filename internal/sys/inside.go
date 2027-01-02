package sys

import (
	"path"
	"regexp"
	"strconv"
)

var (
	insideShare = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,79}$`)
	insideOf    = regexp.MustCompile(`^(0|[1-9][0-9]{0,9})$`)
)

// InsideRunCmd is what the job runs that gives everything inside a share
// its access (package treeacl), or puts back the permissions from before.
// It names the share, never a path: the job reads that, and who has
// access, from Packrat's own settings, which must be as reviewed (rev).
func InsideRunCmd(share, rev string, of int, undo bool) []string {
	c := []string{path.Join(SelfDir(), "packratd"), "-share-access", share, "-rev", rev, "-of", strconv.Itoa(of)}
	if undo {
		c = append(c, "-undo")
	}
	return c
}

func insideCommand(c []string) bool {
	if SelfDir() == "" || (len(c) != 7 && len(c) != 8) || (len(c) == 8 && c[7] != "-undo") {
		return false
	}
	return c[0] == path.Join(SelfDir(), "packratd") && c[1] == "-share-access" && insideShare.MatchString(c[2]) &&
		c[3] == "-rev" && replRev.MatchString(c[4]) && c[5] == "-of" && insideOf.MatchString(c[6])
}
