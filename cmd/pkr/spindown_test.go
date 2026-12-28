package main

import "testing"

func TestSpindownAfter(t *testing.T) {
	for in, want := range map[string]int{"never": 0, "10m": 10, "60m": 60, "1h": 60, "2h": 120, "15m": 15} { // 15: packratd refuses it
		if got, err := spindownAfter(in); err != nil || got != want {
			t.Errorf("%s: %d %v", in, got, err)
		}
	}
	for _, in := range []string{"", "20", "0", "0m", "-10m", "90s", "soon"} {
		if got, err := spindownAfter(in); err == nil {
			t.Errorf("%q: %d", in, got)
		}
	}
	for in, want := range map[int]string{0: "never", 20: "after 20 min idle", 60: "after 1 hour idle", 120: "after 2 hours idle"} {
		if got := afterWords(in); got != want {
			t.Errorf("%d: %s", in, got)
		}
	}
}
