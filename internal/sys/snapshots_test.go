package sys

import (
	"strings"
	"testing"
)

func TestSnapshotShapes(t *testing.T) {
	ok := []string{
		"snapshot NASPool/photos@packrat-hourly-20261205-1400",
		"snapshot -r NASPool@packrat-hourly-20261205-1400 NASPool/apps@packrat-hourly-20261205-1400",
		"destroy NASPool/photos@packrat-hourly-20261204-1300",
		"destroy -r NASPool/photos@packrat-hourly-20261204-1300,packrat-hourly-20261204-1200",
	}
	for _, c := range ok {
		a := strings.Fields(c)
		if AllowedWrite("zfs", a) != nil || Allowed("zfs", a) == nil {
			t.Errorf("%s: a write, allowed only in managing mode", c)
		}
	}
	bad := []string{
		"destroy -r NASPool/photos@autosnap_2026-12-05_14:00:00_hourly",
		"destroy -r NASPool/photos@packrat-hourly-20261204-1300,autosnap_x",
		"destroy -R NASPool/photos@packrat-hourly-20261204-1300",
		"destroy NASPool/photos@packrat-hourly-20261204-1300%packrat-hourly-20261205-1300",
		"snapshot NASPool/photos@before-upgrade",
		"snapshot NASPool/photos@packrat-Hourly-20261205-1400",
		"destroy -r NASPool/photos@packrat-hourly-20261204-1300 NASPool/apps@packrat-hourly-20261204-1300",
	}
	for _, c := range bad {
		if AllowedWrite("zfs", strings.Fields(c)) == nil {
			t.Errorf("%s should be refused", c)
		}
	}
}

// Snapshots someone picked to delete: any tool's, named one by one, of one
// dataset, and never with a flag (so nothing that depends on them goes).
func TestSnapshotRemoveShapes(t *testing.T) {
	ok := []string{
		"destroy NASPool/photos@autosnap_2026-12-05_14:00:00_hourly",
		"destroy NASPool@before-upgrade",
		"destroy NASPool/photos@autosnap_2026-12-05_14:00:00_hourly,zfs-auto-snap_daily-2026-12-05-0000,migrate.1",
	}
	for _, c := range ok {
		a := strings.Fields(c)
		if AllowedWrite("zfs", a) != nil || Allowed("zfs", a) == nil {
			t.Errorf("%s: a write, allowed only in managing mode", c)
		}
	}
	bad := []string{
		"destroy -r NASPool/photos@autosnap_x",
		"destroy -R NASPool/photos@autosnap_x",
		"destroy -d NASPool/photos@autosnap_x",
		"destroy -f NASPool/photos@autosnap_x",
		"destroy NASPool/photos@a%b",
		"destroy NASPool/photos@%",
		"destroy NASPool/photos@",
		"destroy NASPool/photos@a,",
		"destroy NASPool/photos@-r",
		"destroy NASPool/photos@a NASPool/apps@a",
		"destroy NASPool/photos@a NASPool/apps",
		"destroy NASPool/photos@a@b",
		"destroy @a",
		"destroy NASPool/../x@a",
	}
	for _, c := range bad {
		if AllowedWrite("zfs", strings.Fields(c)) == nil {
			t.Errorf("%s should be refused", c)
		}
	}
}
