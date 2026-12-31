package api

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/docker"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
	"packrat/internal/sys"
	"packrat/internal/systems"
)

func TestContainerLinesRoutes(t *testing.T) {
	s, _ := shareUserServer(t)
	f := &sys.Fake{Dir: "../docker/testdata", Commands: map[string]string{"docker ps -a --no-trunc --format json": "ps-exited.json",
		"docker container inspect " + strings.Repeat("e", 64): "inspect-exited.json"}}
	s.Docker = &docker.Manager{Host: f, Now: time.Now, OpenLog: func(_ context.Context, _ string, _ int, piece func(bool, []byte)) error {
		piece(false, []byte("2026-12-28T13:58:40Z ERROR a secret name\n"))
		return nil
	}}
	admin, robin := login(t, s, "admin", "admin-pass-123"), robinLogin(t, s)
	for _, p := range []string{"/api/v1/docker/lines", "/api/v1/docker/lines/download"} {
		rec := do(t, s, req{method: "GET", path: p + "?of=tools&since=start&level=error", cookie: admin})
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "a secret name") {
			t.Errorf("%s = %d %s", p, rec.Code, rec.Body)
		}
		for _, q := range []string{"", "?of=tools&level=loud", "?of=tools&since=" + url.QueryEscape("next week"), "?of=tools&tail=x", "?of=tools&before=x"} {
			if rec := do(t, s, req{method: "GET", path: p + q, cookie: admin}); rec.Code != http.StatusBadRequest {
				t.Errorf("%s%s = %d", p, q, rec.Code)
			}
		}
		// a share user has nothing to do with containers
		if rec := do(t, s, req{method: "GET", path: p + "?of=tools", cookie: robin}); rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "secret") {
			t.Errorf("share user: %s = %d", p, rec.Code)
		}
	}
}

type mapKV map[string]string

func (m mapKV) Value(k string) (string, error) { return m[k], nil }
func (m mapKV) SetValue(k, v string) error     { m[k] = v; return nil }

// What containers write goes over a link with full control, never over a
// watch-only one: not as their logs, nor quoted by an update that failed
// (owner, 2026-12-30).
func TestContainerLinesOverALink(t *testing.T) {
	const stacks = "/NASPool/apps/dockge/stacks"
	for _, access := range []string{systems.Full, systems.Watch} {
		var id int64
		a, cookie, b, url, _ := linkedPair(t, func(b *Server) {
			st, err := jobs.OpenStore(filepath.Join(t.TempDir(), "packrat.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { st.Close() })
			b.Jobs = &jobs.Runner{Store: st, Config: b.Modes.Store}
			for _, task := range []string{jobs.UpdateStack, "move-stack"} {
				j := &jobs.Job{Task: task, State: jobs.Done, Outcome: "error", Due: time.Now(), Log: []string{"10:00:00  $ docker compose up", "10:02:00    a secret name", "10:02:01  dozzle doesn't stay up"}}
				if err := st.Save(j); err != nil {
					t.Fatal(err)
				}
				if task == jobs.UpdateStack {
					id = j.ID
				}
			}
			cfg := &config.Store{Dir: t.TempDir()}
			if err := cfg.SaveStacks(config.Stacks{Stacks: []config.Stack{{Name: "dozzle", Dir: stacks + "/dozzle", Files: []string{stacks + "/dozzle/compose.yaml"}}}}); err != nil {
				t.Fatal(err)
			}
			none := filepath.Join(t.TempDir(), "none.json")
			if err := os.WriteFile(none, []byte("[]"), 0o600); err != nil {
				t.Fatal(err)
			}
			wd, _ := os.Getwd()
			none, err = filepath.Rel(filepath.Join(wd, "../docker/testdata"), none)
			if err != nil {
				t.Fatal(err)
			}
			b.Docker = &docker.Manager{Now: time.Now, Store: cfg,
				Host: &sys.Fake{Dir: "../docker/testdata", Commands: map[string]string{"docker version --format json": "version.json", "docker info --format {{json .}}": "info.json",
					"docker compose version --short": "compose-version.txt", "docker compose ls --all --format json": "compose-ls.json", "docker ps -a --no-trunc --format json": "ps.json",
					"docker compose -p dozzle -f " + stacks + "/dozzle/compose.yaml config --format json":       "config-dozzle.json",
					"docker container inspect 4d6e6c851d304e7268c5a7b82cc20ca5c181d767dd56b5dfb36e8764987d5b0e": none}},
				Inventory: func(context.Context) (*inventory.Inventory, error) { return &inventory.Inventory{}, nil },
				KV:        mapKV{"docker.stacks": `{"dozzle":{"at":"2026-12-30T10:02:00Z","job":1,"state":"failed","trouble":"dozzle doesn't stay up","log":["a secret name"]}}`},
				OpenLog: func(_ context.Context, _ string, _ int, piece func(bool, []byte)) error {
					piece(false, []byte("2026-12-28T13:58:40Z a secret name\n"))
					return nil
				}}
		})
		linkUp(t, a, cookie, b, url, access)
		get := func(p string) (int, string) {
			rec := do(t, a, req{method: "GET", path: "/api/v1/systems/vault-b" + p, cookie: cookie})
			return rec.Code, rec.Body.String()
		}
		if access == systems.Full {
			if code, body := get("/api/v1/docker/lines?of=dozzle&newer=2026-12-28T13:58:41Z"); code != http.StatusOK || strings.Contains(body, "a secret name") {
				t.Errorf("newer: %d %s", code, body)
			}
			if code, _ := get("/api/v1/docker/lines?of=dozzle&newer=soon"); code != http.StatusBadRequest {
				t.Errorf("newer=soon: %d", code)
			}
		}
		for _, p := range []string{"/api/v1/docker/lines?of=dozzle", "/api/v1/docker/lines/download?of=dozzle", "/api/v1/docker/logs?stack=dozzle"} {
			code, body := get(p)
			if access == systems.Watch && (code != http.StatusForbidden || !strings.Contains(body, "watch_only")) || access == systems.Full && code == http.StatusForbidden {
				t.Errorf("%s %s: %d %s", access, p, code, body)
			}
			if strings.Contains(p, "lines") && strings.Contains(body, "secret name") != (access == systems.Full) {
				t.Errorf("%s %s: %s", access, p, body)
			}
		}
		for _, p := range []string{"/api/v1/docker", "/api/v1/jobs/" + strconv.FormatInt(id, 10)} {
			if code, body := get(p); code != 200 || !strings.Contains(body, "stay up") || strings.Contains(body, "secret name") != (access == systems.Full) {
				t.Errorf("%s %s: %d %s", access, p, code, body)
			}
		}
		// other jobs' logs are as they were
		if _, body := get("/api/v1/jobs/" + strconv.FormatInt(id+1, 10)); !strings.Contains(body, "secret name") {
			t.Errorf("%s: another job's log: %s", access, body)
		}
	}
}
