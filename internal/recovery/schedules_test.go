package recovery

import (
	"testing"
)

// Schedules that were all off in the backup stay off after a restore.
func TestPauseMaintenanceKeepsSchedules(t *testing.T) {
	for _, toml := range []string{
		"[[pool]]\nid = \"snapraid-media\"\nname = \"media\"\nengine = \"snapraid\"\nhow = \"imported\"\nmaintenance = \"packrat\"\nalerts = true\n",
	} {
		m, _ := manager(t, map[string]string{
			"etc/packrat/pools.toml":       toml,
			"etc/packrat/maintenance.toml": "[[pool]]\nid = \"snapraid-media\"\n[[pool.task]]\ntask = \"sync\"\nenabled = false\nfreq = \"daily\"\ntime = \"03:00\"\n[[pool.task]]\ntask = \"scrub\"\nenabled = false\nfreq = \"after-sync\"\npercent = 8\nolder_days = 10\n",
		})
		b, err := m.backup()
		if err != nil {
			t.Fatal(err)
		}
		j := &job{m: m, c: &run{}, b: b}
		if err := j.pauseMaintenance([]string{"media"}); err != nil {
			t.Fatal(err)
		}
		mt, _ := m.Store.Maintenance()
		for _, s := range mt.PoolTasks("snapraid-media", "snapraid").Tasks {
			if s.Enabled {
				t.Errorf("%s was off in the backup, and is on", s.Task)
			}
		}
	}
}
