package main

import "testing"

func TestAboutTime(t *testing.T) {
	for sec, want := range map[int64]string{1: "under a minute", 31: "about 1 min", 600: "about 10 min", 7500: "about 2 h 5 min"} {
		if got := aboutTime(sec); got != want {
			t.Errorf("%d s: %q", sec, got)
		}
	}
}
