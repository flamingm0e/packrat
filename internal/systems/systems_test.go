package systems

import (
	"errors"
	"testing"
	"time"

	"packrat/internal/config"
)

// #329: a status check that was still running when its link was removed
// mustn't bring the link back as an alert that nothing ever clears.
func TestLateCheckAfterRemove(t *testing.T) {
	st := &config.Store{Dir: t.TempDir()}
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	m := &Manager{Store: st, Name: func() string { return "vault-a" }, Now: func() time.Time { return now }}
	l := config.SystemLink{Name: "vault-b", URL: "https://vault-b:8484", Fingerprint: "AA", Token: "t1", Access: Full, Color: 2}
	st.UpdateSystems(func(c *config.Systems) error { c.Links = append(c.Links, l); return nil })

	// a failure while linked shows, and alerts after 10 minutes
	m.record(l, nil, errors.New("connection refused"))
	now = now.Add(11 * time.Minute)
	if c := m.Conditions(); len(c) != 1 || c[0].Key != "system_unreachable:vault-b" {
		t.Fatalf("while linked: %+v", c)
	}

	// removed (the other side not answering: a warning), then the old
	// check finishes
	if _, err := m.Remove(t.Context(), "vault-b"); err != nil {
		t.Fatal(err)
	}
	m.record(l, nil, errors.New("connection refused"))
	now = now.Add(11 * time.Minute)
	if c := m.Conditions(); len(c) != 0 {
		t.Errorf("after removing: %+v", c)
	}
	if ls, _ := m.Links(); len(ls) != 0 {
		t.Errorf("links: %+v", ls)
	}

	// linked again with a new token: the old link's late answer is dropped
	l2 := l
	l2.Token = "t2"
	st.UpdateSystems(func(c *config.Systems) error { c.Links = append(c.Links, l2); return nil })
	m.record(l, nil, errors.New("connection refused"))
	if ls, _ := m.Links(); ls[0].State != "unknown" {
		t.Errorf("the old link's answer counted for the new one: %+v", ls[0].Status)
	}
}
