package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"packrat/internal/jobs"
	"packrat/internal/zerotier"
)

// ztServer answers ZeroTier's plan and apply (setup and remove start job
// 7, join answers a state on the network) and job 7, ending as end; it
// records each plan and apply posted.
func ztServer(t *testing.T, end jobs.Job, posted *[]zerotier.Request, paths *[]string) *client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/zerotier/plan", "/api/v1/zerotier/apply":
			var q zerotier.Request
			json.NewDecoder(r.Body).Decode(&q)
			*posted = append(*posted, q)
			*paths = append(*paths, r.URL.Path+" "+q.Action)
			switch {
			case strings.HasSuffix(r.URL.Path, "/plan"):
				json.NewEncoder(w).Encode(zerotier.Plan{Action: q.Action, Revision: "r1", Commands: []string{}, Then: []string{}, Notes: []string{}})
			case q.Action == "setup" || q.Action == "remove":
				json.NewEncoder(w).Encode(zerotier.Result{Job: &jobs.Job{ID: 7, Title: "Set up ZeroTier", State: jobs.Waiting}})
			default:
				json.NewEncoder(w).Encode(zerotier.Result{Status: &zerotier.Status{NodeID: "6e515186fb", Networks: []zerotier.Network{{ID: q.Network, Status: "ACCESS_DENIED"}}}})
			}
		case "/api/v1/jobs/7":
			json.NewEncoder(w).Encode(end)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return &client{http: srv.Client(), base: srv.URL}
}

var ztDone = jobs.Job{ID: 7, Title: "Set up ZeroTier", State: jobs.Done, Outcome: "ok", Result: "All steps done"}

// #321: zerotier setup --join ID --wait --yes joins only once its setup
// job is done: a canceled or failed one posts no join plan or apply.
func TestZeroTierSetupJoinWaits(t *testing.T) {
	for _, c := range []struct {
		state, outcome string
		join           bool
	}{
		{jobs.Canceled, "warn", false},
		{jobs.Failed, "error", false},
		{jobs.Skipped, "idle", false},
		{jobs.Done, "ok", true},
	} {
		var posted []zerotier.Request
		var paths []string
		cl := ztServer(t, jobs.Job{ID: 7, Title: "Set up ZeroTier", State: c.state, Outcome: c.outcome, Result: "Canceled"}, &posted, &paths)
		no, yes := false, true
		_, err := captureStdout(t, func() error {
			return cmdZeroTierChange(cl, &printer{}, "setup", "", "8056c2e21c000001", "", "", poolFlags{dryRun: &no, yes: &yes}, true)
		})
		want := []string{"/api/v1/zerotier/plan setup", "/api/v1/zerotier/apply setup"}
		if c.join {
			want = append(want, "/api/v1/zerotier/plan join", "/api/v1/zerotier/apply join")
			if err != nil {
				t.Errorf("%s: %v", c.state, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "wasn't joined") {
			t.Errorf("%s: %v", c.state, err)
		}
		if strings.Join(paths, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s: posted\n%s\nwant\n%s", c.state, strings.Join(paths, "\n"), strings.Join(want, "\n"))
		}
	}
}

// #333: with --wait --json, setup (with a join or without) and remove
// wait for the job and print exactly one JSON object: the job as it ended
// and, after a join, ZeroTier's state; never the job as it started.
func TestZeroTierWaitJSON(t *testing.T) {
	for _, c := range []struct {
		action, join string
		applies      int
	}{
		{"setup", "8056c2e21c000001", 2},
		{"setup", "", 1},
		{"remove", "", 1},
	} {
		var posted []zerotier.Request
		var paths []string
		cl := ztServer(t, ztDone, &posted, &paths)
		no, yes := false, true
		got, err := captureStdout(t, func() error {
			return cmdZeroTierChange(cl, &printer{json: true}, c.action, "", c.join, "", "", poolFlags{dryRun: &no, yes: &yes}, true)
		})
		if err != nil {
			t.Fatalf("%s %q: %v", c.action, c.join, err)
		}
		dec := json.NewDecoder(strings.NewReader(got))
		var res zerotier.Result
		if err := dec.Decode(&res); err != nil {
			t.Fatalf("%s %q: %v\n%s", c.action, c.join, err, got)
		}
		if dec.More() {
			t.Errorf("%s %q: more than one JSON value:\n%s", c.action, c.join, got)
		}
		if res.Job == nil || res.Job.State != jobs.Done {
			t.Errorf("%s %q: job %+v", c.action, c.join, res.Job)
		}
		if (c.join != "") != (res.Status != nil) {
			t.Errorf("%s %q: status %+v", c.action, c.join, res.Status)
		}
		if c.join != "" && (len(res.Status.Networks) != 1 || res.Status.Networks[0].ID != c.join) {
			t.Errorf("%s %q: status %+v", c.action, c.join, res.Status)
		}
		if n := strings.Count(strings.Join(paths, "\n"), "/apply"); n != c.applies {
			t.Errorf("%s %q: %d applies: %q", c.action, c.join, n, paths)
		}
	}
}

// #334: setup --join without --wait leaves once installing has started
// and prints the join to run; following it joins with the settings the
// plan reviewed.
func TestZeroTierJoinHandoff(t *testing.T) {
	var posted []zerotier.Request
	var paths []string
	cl := ztServer(t, ztDone, &posted, &paths)
	no, yes := false, true
	f := poolFlags{dryRun: &no, yes: &yes}
	got, err := captureStdout(t, func() error {
		return cmdZeroTierChange(cl, &printer{}, "setup", "", "8056c2e21c000001", "off", "on", f, false)
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(paths, "\n") != "/api/v1/zerotier/plan setup\n/api/v1/zerotier/apply setup" {
		t.Fatalf("posted %q", paths)
	}
	_, line, ok := strings.Cut(got, "Once it's done, join: ")
	if !ok {
		t.Fatalf("no join to run:\n%s", got)
	}
	// run the command shown, as pkr's flags read it
	args := strings.Fields(strings.SplitN(line, "\n", 2)[0])
	if len(args) < 4 || strings.Join(args[:3], " ") != "pkr zerotier join" {
		t.Fatalf("join shown: %q", args)
	}
	flags := map[string]string{}
	for i := 4; i+1 < len(args); i += 2 {
		flags[args[i]] = args[i+1]
	}
	posted, paths = nil, nil
	if _, err := captureStdout(t, func() error {
		return cmdZeroTierChange(cl, &printer{}, "join", args[3], "", flags["--use-routes"], flags["--use-dns"], f, false)
	}); err != nil {
		t.Fatal(err)
	}
	if len(posted) != 2 {
		t.Fatalf("posted %q", paths)
	}
	q := posted[1]
	if q.Action != "join" || q.Network != "8056c2e21c000001" || q.Routes == nil || *q.Routes || !q.DNS {
		t.Errorf("join with %q: %+v (routes %v)", args, q, q.Routes)
	}
}
