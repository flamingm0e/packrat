package main

import "testing"

func TestWebURL(t *testing.T) {
	for listen, want := range map[string]string{
		":8484":           "https://nas:8484",
		"[fd00::5]:8484":  "https://[fd00::5]:8484",
		"192.0.2.10:8484": "https://192.0.2.10:8484",
		"[::]:8484":       "https://nas:8484",
	} {
		if got := webURL(listen, "nas", true); got != want {
			t.Errorf("%s: %s, want %s", listen, got, want)
		}
	}
}
