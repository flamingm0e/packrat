package sys

import (
	"regexp"
	"strings"
)

// ZFS snapshot plans (owner decision 2026-12-05): Packrat takes snapshots
// named <dataset>@packrat-<plan>-<YYYYMMDD-HHMM>, and a plan's run destroys
// only those. Any other snapshot goes only when someone names it and
// confirms (owner, 2026-12-18): see SnapshotRemove.

var (
	snapPlan = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)
	ownSnap  = regexp.MustCompile(`^packrat-[a-z0-9][a-z0-9-]{0,30}-[0-9]{8}-[0-9]{4}b?$`) // b: the hour the clocks repeat (tz.Stamp)
)

// SnapshotPlanName is a plan name Packrat accepts.
func SnapshotPlanName(s string) bool { return snapPlan.MatchString(s) }

// OwnSnapshot is the part after @ of a snapshot Packrat made.
func OwnSnapshot(s string) bool { return ownSnap.MatchString(s) }

// ownSnapshotArg is <dataset>@packrat-…, optionally followed by more
// ,packrat-… names of the same dataset (zfs destroy's list form).
func ownSnapshotArg(a string, list bool) bool {
	ds, snaps, ok := strings.Cut(a, "@")
	if !ok || !DatasetName(ds) {
		return false
	}
	names := []string{snaps}
	if list {
		names = strings.Split(snaps, ",")
	}
	for _, n := range names {
		if !OwnSnapshot(n) {
			return false
		}
	}
	return true
}

// anySnap is a snapshot's name after @, whoever made it: what zfs itself
// allows there, except a space. Never a flag, a range (%) or a list.
var anySnap = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,254}$`)

// SnapshotName reports whether s (after @) is a snapshot name Packrat
// passes to zfs destroy.
func SnapshotName(s string) bool { return anySnap.MatchString(s) }

// snapshotRemove allows zfs destroy <ds>@<snap>[,<snap>…] with no flag at
// all: the snapshots named, of one dataset, and nothing that depends on
// them (no -r, -R or -d, so a snapshot with a clone or a hold is refused
// by zfs). Deleting snapshots someone picked (package snapshots, Remove).
func snapshotRemove(args []string) bool {
	if len(args) != 2 || args[0] != "destroy" {
		return false
	}
	ds, snaps, ok := strings.Cut(args[1], "@")
	if !ok || !DatasetName(ds) {
		return false
	}
	for _, c := range strings.Split(ds, "/") {
		if c == "." || c == ".." {
			return false
		}
	}
	for _, n := range strings.Split(snaps, ",") {
		if !SnapshotName(n) {
			return false
		}
	}
	return true
}

// snapshotWrite allows zfs snapshot [-r] <ds>@packrat-… … and
// zfs destroy [-r] <ds>@packrat-…[,packrat-…].
func snapshotWrite(args []string) bool {
	if len(args) < 2 {
		return false
	}
	rest := args[1:]
	if rest[0] == "-r" {
		rest = rest[1:]
	}
	switch args[0] {
	case "snapshot":
		if len(rest) == 0 {
			return false
		}
		for _, a := range rest {
			if !ownSnapshotArg(a, false) {
				return false
			}
		}
		return true
	case "destroy":
		return len(rest) == 1 && ownSnapshotArg(rest[0], true)
	}
	return false
}
