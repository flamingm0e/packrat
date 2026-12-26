package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"packrat/internal/jobs"
	"packrat/internal/restic"
)

func resticServer(t *testing.T) *client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/restic/repos/repo/snapshots":
			json.NewEncoder(w).Encode(map[string]any{"snapshots": []restic.RepoSnapshot{
				{ID: "aaaa1111", Plan: "docs", Paths: []string{"/a", "/b"}},
				{ID: "bbbb2222", Plan: "photos", Paths: []string{"/p"}},
				{ID: "cccc3333", Host: "laptop", Paths: []string{"/home"}},
			}})
		case "/api/v1/restic/repos/repo/ls":
			json.NewEncoder(w).Encode(map[string]any{"nodes": []restic.Node{{Name: "x.txt", Path: r.URL.Query().Get("path") + "/x.txt"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return &client{http: srv.Client(), base: srv.URL}
}

// #379: --plan filters what --json prints too, and a snapshot of several
// folders listed without a path is an error, never prose on standard output.
func TestResticSnapshotsPlanJSON(t *testing.T) {
	c := resticServer(t)
	ids := func(plan string) string {
		t.Helper()
		out, err := captureStdout(t, func() error { return cmdResticSnapshots(c, &printer{json: true}, "repo", plan) })
		if err != nil {
			t.Fatal(err)
		}
		var v struct {
			Snapshots []restic.RepoSnapshot `json:"snapshots"`
		}
		if err := json.Unmarshal([]byte(out), &v); err != nil || v.Snapshots == nil {
			t.Fatalf("--plan %q --json printed %q: %v", plan, out, err)
		}
		var got []string
		for _, s := range v.Snapshots {
			got = append(got, s.ID)
		}
		return strings.Join(got, " ")
	}
	for plan, want := range map[string]string{"": "aaaa1111 bbbb2222 cccc3333", "docs": "aaaa1111", "other": "cccc3333", "nope": ""} {
		if got := ids(plan); got != want {
			t.Errorf("--plan %q --json lists %q, want %q", plan, got, want)
		}
	}
	out, err := captureStdout(t, func() error { return cmdResticSnapshots(c, &printer{}, "repo", "photos") })
	if err != nil || !strings.Contains(out, "bbbb2222") || strings.Contains(out, "aaaa1111") {
		t.Errorf("--plan photos printed %q %v", out, err)
	}
}

func TestResticLsNeedsAPath(t *testing.T) {
	c := resticServer(t)
	for _, js := range []bool{true, false} {
		out, err := captureStdout(t, func() error { return cmdResticLs(c, &printer{json: js}, "repo", "aaaa1111", "") })
		if err == nil || out != "" || !strings.Contains(err.Error(), "holds /a, /b: give one of them") {
			t.Errorf("json %v: printed %q, error %v", js, out, err)
		}
	}
	// one folder: listed, and --json prints JSON
	out, err := captureStdout(t, func() error { return cmdResticLs(c, &printer{json: true}, "repo", "bbbb2222", "") })
	var v struct {
		Nodes []restic.Node `json:"nodes"`
	}
	if err != nil || json.Unmarshal([]byte(out), &v) != nil || len(v.Nodes) != 1 || v.Nodes[0].Path != "/p/x.txt" {
		t.Errorf("ls = %q %v", out, err)
	}
}

// #372: a restore that placed nothing ended as a failed job, so --wait
// exits 1; one that placed some of its items (a warning) exits 0.
func TestWaitExitStatus(t *testing.T) {
	for _, c := range []struct {
		state, outcome string
		ok             bool
	}{
		{jobs.Failed, "error", false},
		{jobs.Done, "warn", true},
		{jobs.Done, "ok", true},
		{jobs.Canceled, "warn", false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(jobs.Job{ID: 7, State: c.state, Outcome: c.outcome, Result: "Nothing was restored"})
		}))
		_, err := captureStdout(t, func() error { return waitJob(&client{http: srv.Client(), base: srv.URL}, &printer{json: true}, 7) })
		srv.Close()
		if (err == nil) != c.ok {
			t.Errorf("%s/%s: --wait returned %v", c.state, c.outcome, err)
		}
	}
}
