package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// #423: the command the Logs page shows for Follow must be one pkr takes.
func TestLogsFollow(t *testing.T) {
	asked := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.RawQuery
		w.WriteHeader(http.StatusTeapot) // ends it
	}))
	defer srv.Close()
	c := &client{base: srv.URL, http: srv.Client()}
	for _, x := range []struct {
		boot, until string
		ok          bool
	}{{"", "", true}, {"0", "", true}, {"all", "", true}, {"-1", "", false}, {"all", "1h", false}} {
		asked = ""
		none, level, yes, no, n := "", "warning", true, false, 0
		err := cmdLogs(c, &printer{}, "", logFlags{boot: &x.boot, since: &none, until: &x.until, level: &level, search: &none, follow: &yes, kernel: &no, tail: &n})
		if err == nil || (asked != "") != x.ok || !x.ok && !strings.Contains(err.Error(), "--follow") {
			t.Errorf("%+v: asked %q, %v", x, asked, err)
		}
		if x.boot == "all" && x.ok && !strings.Contains(asked, "boot=all") {
			t.Errorf("asked %q", asked)
		}
	}
}

func TestStackLogsOf(t *testing.T) {
	for in, want := range map[string]string{
		"photos": "photos", "photos server redis": "photos/server photos/redis", "photos/server media/jellyfin": "photos/server media/jellyfin",
		"photos/ media/jellyfin": "photos/ media/jellyfin", "photos media/jellyfin": "photos media/jellyfin", "photos/server media": "", "": "",
	} {
		got, err := logsOf(strings.Fields(in))
		if strings.Join(got, " ") != want || (err != nil) != (want == "") {
			t.Errorf("%q = %q %v, not %q", in, got, err, want)
		}
	}
}

func TestFollowSince(t *testing.T) {
	cutoff := time.Date(2026, 12, 28, 15, 0, 0, 0, time.UTC)
	for since, want := range map[string]string{"start": "start", "2026-12-28 15:01": "2026-12-28 15:01", "2026-12-28T15:00:03Z": "2026-12-28T15:00:03Z", "2026-12-28T14:00:00Z": "2026-12-28T15:00:00Z", "": "2026-12-28T15:00:00Z"} {
		if got := followSince(since, cutoff); got != want {
			t.Errorf("%q: got %q, want %q", since, got, want)
		}
	}
}
