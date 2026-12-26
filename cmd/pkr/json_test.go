package main

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"packrat/internal/datasets"
	"packrat/internal/jobs"
	"packrat/internal/proxy"
	"packrat/internal/remotes"
	"packrat/internal/wireguard"
)

// --json needs --yes for a change, and mutes the plan's text until the
// result is printed (#58).
func TestJSONChange(t *testing.T) {
	if _, err := jsonChange(&printer{json: true}, false); err == nil {
		t.Error("--json without --yes must be refused")
	}
	saved := os.Stdout
	unmute, err := jsonChange(&printer{json: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	if os.Stdout == saved {
		t.Error("stdout not muted")
	}
	unmute()
	unmute()
	if os.Stdout != saved {
		t.Error("stdout not restored")
	}
	if u, err := jsonChange(&printer{}, false); err != nil || u == nil {
		t.Error("without --json nothing changes")
	}
}

// destroyServer answers the dataset plan and counts applies; it records
// the confirmation the apply carried.
func destroyServer(t *testing.T, applies *int, confirm *string) *client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/datasets/plan":
			json.NewEncoder(w).Encode(datasets.Plan{Name: "tank/old", Revision: "r1", Commands: []string{"zfs destroy tank/old"}})
		case "/api/v1/datasets/apply":
			var q datasets.Request
			json.NewDecoder(r.Body).Decode(&q)
			*applies, *confirm = *applies+1, q.Confirm
			json.NewEncoder(w).Encode(datasets.Result{OK: true})
		}
	}))
	t.Cleanup(srv.Close)
	return &client{http: srv.Client(), base: srv.URL}
}

// A --json destroy never waits at the typed-name prompt: it is refused
// without --confirm, and --confirm gives the name instead (#99).
func TestDestroyConfirmFlag(t *testing.T) {
	no, yes, empty := false, true, ""
	flags := func(confirm string) (poolFlags, dsFlags) {
		return poolFlags{dryRun: &no, yes: &yes, confirm: &confirm}, dsFlags{preset: &empty, volume: &empty, quota: &empty, encrypt: &empty, recursive: &no}
	}
	// stdin stays open and silent: a prompt would block the test
	r, w, _ := os.Pipe()
	defer w.Close()
	saved := stdin
	stdin = bufio.NewReader(r)
	defer func() { stdin = saved }()

	applies, got := 0, ""
	c := destroyServer(t, &applies, &got)
	run := func(json bool, confirm string) error {
		f, df := flags(confirm)
		done := make(chan error, 1)
		go func() { done <- cmdDatasetChange(c, &printer{json: json}, "destroy", []string{"tank/old"}, f, df) }()
		select {
		case err := <-done:
			return err
		case <-time.After(2 * time.Second):
			t.Fatalf("json=%v confirm=%q: waited for an answer", json, confirm)
			return nil
		}
	}
	if err := run(true, ""); err == nil || !strings.Contains(err.Error(), "--confirm tank/old") {
		t.Errorf("--yes --json without --confirm: %v, want a refusal naming --confirm", err)
	}
	if err := run(true, "tank/other"); err == nil || applies != 0 {
		t.Errorf("a wrong --confirm must destroy nothing: err=%v applies=%d", err, applies)
	}
	if err := run(true, "tank/old"); err != nil || applies != 1 || got != "tank/old" {
		t.Errorf("--confirm tank/old: err=%v applies=%d confirm=%q", err, applies, got)
	}
	if err := run(false, "tank/old"); err != nil || applies != 2 {
		t.Errorf("--confirm without --json: err=%v applies=%d", err, applies)
	}
}

// captureStdout runs f and returns what it printed.
func captureStdout(t *testing.T, f func() error) (string, error) {
	t.Helper()
	r, w, _ := os.Pipe()
	saved := os.Stdout
	os.Stdout = w
	err := f()
	w.Close()
	os.Stdout = saved
	b, _ := io.ReadAll(r)
	return string(b), err
}

// #303: pkr proxy changes with --json --yes print one JSON value and
// nothing else.
func TestProxyJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/proxy/plan":
			json.NewEncoder(w).Encode(proxy.Plan{Action: "remove", Revision: "r1", Commands: []string{"systemctl reload caddy"}, Notes: []string{"a note"}})
		case "/api/v1/proxy/apply":
			json.NewEncoder(w).Encode(proxy.Result{Log: []string{"$ systemctl reload caddy"}})
		}
	}))
	defer srv.Close()
	c := &client{http: srv.Client(), base: srv.URL}
	no, yes := false, true
	out, err := captureStdout(t, func() error {
		return cmdProxyChange(c, &printer{json: true}, proxy.Request{Action: "remove", Name: "photos.example.org"}, poolFlags{dryRun: &no, yes: &yes}, false)
	})
	if err != nil {
		t.Fatal(err)
	}
	var res proxy.Result
	dec := json.NewDecoder(strings.NewReader(out))
	if err := dec.Decode(&res); err != nil || len(res.Log) != 1 || dec.More() {
		t.Errorf("stdout isn't one JSON value: %q (%v)", out, err)
	}
}

// #314: pkr remote prints one JSON value with --json: a mount's plan with
// --dry-run, a removal's result with --yes.
func TestRemoteJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/remotes/mount/plan":
			json.NewEncoder(w).Encode(remotes.MountPlan{Unit: "u", UnitText: "[Unit]", Commands: []string{"mkdir -p /mnt/rclone/demo"}, Revision: "r1"})
		case "/api/v1/remotes/remove":
			json.NewEncoder(w).Encode(map[string]string{"removed": "demo"})
		}
	}))
	defer srv.Close()
	c := &client{http: srv.Client(), base: srv.URL}
	for _, run := range []struct {
		sub      string
		dry, yes bool
	}{{"mount", true, false}, {"remove", false, true}} {
		got, err := captureStdout(t, func() error {
			return cmdRemote(c, &printer{json: true}, run.sub, []string{"demo"}, run.dry, run.yes, remoteFlags{cache: "off"})
		})
		if err != nil {
			t.Fatalf("%s: %v", run.sub, err)
		}
		var v any
		dec := json.NewDecoder(strings.NewReader(got))
		if err := dec.Decode(&v); err != nil || dec.More() {
			t.Errorf("%s: stdout isn't one JSON value: %q", run.sub, got)
		}
	}
}

func TestInstallJSONWait(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/tailscale/apply", "/api/v1/netbird/apply", "/api/v1/pangolin/apply", "/api/v1/beszel/apply", "/api/v1/wireguard/connections/apply":
			io.WriteString(w, `{"job":{"id":7,"state":"waiting"}}`)
		case "/api/v1/system/tools/apply":
			io.WriteString(w, `{"id":7,"state":"waiting"}`)
		case "/api/v1/jobs/7":
			io.WriteString(w, `{"id":7,"state":"canceled","outcome":"warn"}`)
		default:
			io.WriteString(w, `{"revision":"r1"}`)
		}
	}))
	defer srv.Close()
	c := &client{http: srv.Client(), base: srv.URL}
	out := &printer{json: true}
	yes, no := true, false
	f := poolFlags{dryRun: &no, yes: &yes, latest: &no, tested: &no}
	for name, run := range map[string]func() error{
		"tailscale": func() error { return cmdTailscaleChange(c, out, "setup", "", false, f, true) },
		"netbird":   func() error { return cmdNetBirdChange(c, out, "setup", "", false, "", "", f, true) },
		"beszel":    func() error { return cmdBeszelChange(c, out, "update", "", "", false, f, true) },
		"pangolin": func() error {
			e, s := "", ""
			return cmdPangolinChange(c, out, "update", "", "", pangolinFlags{endpoint: &e, newtID: &e, apiURL: &e, org: &e, hostHeader: &e, signIn: &s, domain: &e, https: &no, forget: &no}, f, true)
		},
		"wireguard": func() error { return cmdWGConnChange(c, out, wireguard.ConnRequest{Action: "install"}, f, true) },
		"tools":     func() error { return cmdToolsInstall(c, out, "smart", f, maintFlags{wait: &yes}) },
	} {
		s, err := captureStdout(t, run)
		var j jobs.Job
		if err == nil || json.Unmarshal([]byte(s), &j) != nil || j.State != jobs.Canceled {
			t.Errorf("%s: %s %v", name, s, err)
		}
	}
	s, err := captureStdout(t, func() error { return cmdToolsInstall(c, out, "smart", f, maintFlags{wait: &no}) })
	var j jobs.Job
	if err != nil || json.Unmarshal([]byte(s), &j) != nil || j.ID != 7 || j.State != jobs.Waiting {
		t.Fatal(s, err)
	}
}
