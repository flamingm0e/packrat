package inventory

import (
	"testing"
	"time"

	"packrat/internal/disks"
)

type memKV map[string]string

func (m memKV) Value(k string) (string, error) { return m[k], nil }
func (m memKV) SetValue(k, v string) error     { m[k] = v; return nil }

func TestReadingsOfASleepingDisk(t *testing.T) {
	kv, t0 := memKV{}, time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	temp := 34
	look := func(standby bool, at time.Time, sync *time.Time) *Inventory {
		s := &disks.SMART{Available: true, Health: "watch", Notes: []string{"Pending"}, TemperatureC: &temp, ReadAt: &at}
		if standby {
			s = &disks.SMART{Standby: true, Health: "unknown", Notes: []string{"spun down"}, ReadAt: &at}
		}
		return &Inventory{CollectedAt: at, Disks: []disks.Disk{{Name: "sdb", ByID: "/dev/disk/by-id/ata-B", SMART: s}},
			Pools: []Pool{{ID: "snapraid-media", Engine: "snapraid", LastSync: sync, Members: []Member{{Disk: "sdb"}}, Facts: []Fact{{"Last sync", "unknown"}}}}}
	}
	var r readings
	r.use(kv, look(false, t0, &t0))
	later := t0.Add(2 * time.Hour)
	for name, r := range map[string]*readings{"running": &r, "after a restart": {}} {
		inv := look(true, later, nil)
		r.use(kv, inv)
		s := inv.Disks[0].SMART
		if s.Last == nil || !s.Last.ReadAt.Equal(t0) || *s.Last.TemperatureC != 34 || s.Health != "watch" || s.Notes[0] != "Pending" || !s.Standby {
			t.Errorf("%s: %+v", name, s)
		}
		if p := inv.Pools[0]; p.LastSync == nil || !p.LastSync.Equal(t0) || p.Facts[0].Value == "unknown" {
			t.Errorf("%s: last sync %+v", name, p)
		}
	}
	// awake with no content file: not an older array's time
	inv := look(false, later, nil)
	r.use(kv, inv)
	if inv.Pools[0].LastSync != nil {
		t.Error("an awake array got an old sync time")
	}
}
