package notify

import (
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/inventory"
)

// Btrfs on an mdadm array (Phase 15): its errors are the array's alert,
// following the array's setting, and an unmounted one is reported once.
func TestBtrfsOnArrayAlerts(t *testing.T) {
	g := setup(t)
	arr := inventory.Pool{ID: "mdadm-md126", Name: "archive", Device: "md126", Engine: "mdadm", Imported: true, Health: "warning", State: "active", UUID: "a:b", Mountpoint: "/mnt/archive",
		Filesystem: &inventory.Filesystem{Type: "btrfs", UUID: "f-1"}, Status: "Btrfs: 1 device error (btrfs device stats)"}
	g.inv.Pools = append(g.inv.Pools, arr)
	rec := config.ManagedPool{ID: "mdadm-md126", Name: "archive", Engine: "mdadm", How: "adopted", UUID: "a:b", Alerts: false}
	old := config.ManagedPool{ID: "btrfs-old", Name: "old", Engine: "btrfs", How: "adopted", UUID: "f-1", Alerts: true}
	save := func(r config.ManagedPool) {
		t.Helper()
		if err := g.n.Config.SavePool(r); err != nil {
			t.Fatal(err)
		}
	}
	save(rec)
	save(old)
	g.check(t)
	if len(g.sent) != 0 {
		t.Fatalf("sent with the array's alerts off, or for the old record: %v", g.sent)
	}
	rec.Alerts = true
	save(rec)
	g.check(t)
	if len(g.sent) != 1 || g.sent[0] != "ntfy|warning|Pool archive needs attention" {
		t.Fatalf("sent = %v", g.sent)
	}

	// after a restart it isn't mounted: the old record still reports it
	p := &g.inv.Pools[len(g.inv.Pools)-1]
	p.Mountpoint, p.Status, p.Health = "", "", "healthy"
	unmounted := func(want string) {
		t.Helper()
		g.sent = nil
		g.check(t)
		g.now = g.now.Add(OfflineGrace + time.Minute)
		g.check(t)
		var got []string
		for _, s := range g.sent {
			if strings.Contains(s, "isn't mounted") && !strings.Contains(s, "Resolved") {
				got = append(got, s)
			}
		}
		if len(got) != 1 || !strings.Contains(got[0], want) {
			t.Errorf("sent = %v, want one about %s", g.sent, want)
		}
	}
	unmounted("Pool old isn't mounted")
	// merged: the array's record has the mount, and speaks for it
	if err := g.n.Config.RemovePool("btrfs-old"); err != nil {
		t.Fatal(err)
	}
	rec.Mount = "/mnt/archive"
	save(rec)
	unmounted("Pool archive isn't mounted")
}
