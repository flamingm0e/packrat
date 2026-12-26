package jobs

import (
	"testing"
	"time"
)

// Needs attention (owner, 2026-12-11): a job that failed or warned in the
// last 7 days, until someone dismisses it or a later run of the same task
// finishes ok. Dismissed jobs stay in the history.
func TestDismissAndCleared(t *testing.T) {
	st, err := OpenStore(t.TempDir() + "/p.db")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	r := &Runner{Store: st, Now: func() time.Time { return now }}
	at := func(h int) *time.Time { t := now.Add(time.Duration(h) * time.Hour); return &t }
	save := func(j *Job) *Job {
		j.Due = *j.Finished
		if err := st.Save(j); err != nil {
			t.Fatal(err)
		}
		return j
	}
	ha := save(&Job{Kind: "rsync", Task: "rsync", Pool: "ha", Title: "Sync · ha", State: Failed, Outcome: "error", Finished: at(-9)})
	photosFail := save(&Job{Kind: "rsync", Task: "rsync", Pool: "photos", Title: "Sync · photos", State: Failed, Outcome: "error", Finished: at(-18)})
	save(&Job{Kind: "rsync", Task: "rsync", Pool: "photos", Title: "Sync · photos", State: Done, Outcome: "ok", Finished: at(-17)})
	guard := save(&Job{Kind: "sync", Task: "sync", Pool: "media", Title: "SnapRAID sync · media", State: Skipped, Outcome: "warn", Finished: at(-11)})
	old := save(&Job{Kind: "scrub", Task: "scrub", Pool: "tank", Title: "Scrub · tank", State: Failed, Outcome: "error", Finished: at(-24 * 8)})
	ok := save(&Job{Kind: "scrub", Task: "scrub", Pool: "vault", Title: "Scrub · vault", State: Done, Outcome: "ok", Finished: at(-2)})

	view := func() map[int64]Listed {
		hist, err := st.History(100)
		if err != nil {
			t.Fatal(err)
		}
		m := map[int64]Listed{}
		for _, j := range hist {
			l := listed(j) // as List builds each history entry
			r.attention(&l, lastOKs{})
			m[l.ID] = l
		}
		return m
	}
	m := view()
	if !m[ha.ID].Attention || !m[guard.ID].Attention {
		t.Errorf("failed and warned jobs need attention: %+v %+v", m[ha.ID], m[guard.ID])
	}
	if l := m[photosFail.ID]; l.Attention || l.Cleared == nil || !l.Cleared.Equal(*at(-17)) {
		t.Errorf("a later success clears it: %+v", l)
	}
	if m[old.ID].Attention || m[ok.ID].Attention {
		t.Error("older than 7 days, or ok, needs no attention")
	}

	if _, err := r.Dismiss(ok.ID, "alex"); err == nil {
		t.Error("dismissed a job that went fine")
	}
	j, err := r.Dismiss(ha.ID, "alex")
	if err != nil || j.Dismissed == nil || j.Dismissed.By != "alex" || !j.Dismissed.At.Equal(now) {
		t.Fatalf("dismiss: %+v %v", j, err)
	}
	m = view()
	if l, there := m[ha.ID]; !there || l.Attention || l.Dismissed == nil {
		t.Errorf("a dismissed job stays in the history without attention: %+v", l)
	}
	if n, err := r.DismissAll("alex"); err != nil || n != 1 {
		t.Errorf("dismiss all = %d %v (only the SnapRAID warning was left)", n, err)
	}
	if view()[guard.ID].Attention {
		t.Error("dismiss all left one")
	}
	if n, _ := r.DismissAll("alex"); n != 0 {
		t.Errorf("nothing left to dismiss: %d", n)
	}
}
