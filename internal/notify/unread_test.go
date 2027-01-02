package notify

import (
	"testing"
	"time"

	"packrat/internal/config"
)

// An engine that can't be read for a moment says nothing about its pools:
// open alerts aren't closed, and not sent again.
func TestUnreadEngineKeepsAlerts(t *testing.T) {
	g := setup(t)
	if err := g.n.Config.SavePool(config.ManagedPool{ID: "zfs-tank", Name: "tank", Engine: "zfs", How: "adopted", Alerts: true, Maintenance: "packrat"}); err != nil {
		t.Fatal(err)
	}
	g.inv.Pools[0].UsedBytes = 92
	g.inv.Pools[0].Locked = []string{"tank/secret"}
	pools := g.inv.Pools
	step := func() { g.now = g.now.Add(time.Minute); g.check(t) }
	step()
	n := len(g.sent)
	if n == 0 {
		t.Fatal("no alert to start with")
	}
	g.inv.Pools, g.inv.Unread = nil, []string{"zfs"}
	step()
	g.inv.Pools, g.inv.Unread = pools, nil
	step()
	if len(g.sent) != n {
		t.Errorf("sent again or closed: %v", g.sent[n:])
	}
}
