package api

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/notify"
	"packrat/internal/sys"
	"packrat/internal/syslogs"
	"packrat/internal/systems"
)

func logsFake(t *testing.T) *sys.Fake {
	t.Helper()
	dir := t.TempDir()
	q := func(q sys.JournalQuery) string { return "journalctl " + strings.Join(sys.JournalArgs(q), " ") }
	l := `{"__REALTIME_TIMESTAMP":"1798489502721443","__CURSOR":"s=a;i=9","MESSAGE":"a secret name","PRIORITY":"3","_SYSTEMD_UNIT":"smb.service"}` + "\n"
	f := &sys.Fake{Commands: map[string]string{}, OK: []string{"journalctl"}}
	for k, v := range map[string]string{
		q(sys.JournalQuery{Lines: 201, Priority: 3, Unit: "smb.service"}): l,
		q(sys.JournalQuery{Lines: sys.JournalMost, Priority: -1}):         l,
		"journalctl " + strings.Join(sys.JournalBootsArgs, " "):           `[{"index":0,"first_entry":1798489498724882,"last_entry":1798489503598700}]`,
	} {
		p := filepath.Join(dir, strconv.Itoa(len(f.Commands)))
		if err := os.WriteFile(p, []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
		f.Commands[k] = p
	}
	return f
}

func TestLogsRoutes(t *testing.T) {
	s, _ := shareUserServer(t)
	f := logsFake(t)
	s.Logs = &syslogs.Manager{Host: f}
	admin, robin := login(t, s, "admin", "admin-pass-123"), robinLogin(t, s)

	rec := do(t, s, req{method: "GET", path: "/api/v1/logs?service=smb&level=error", cookie: admin})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "a secret name") {
		t.Errorf("admin: %d %s", rec.Code, rec.Body)
	}
	rec = do(t, s, req{method: "GET", path: "/api/v1/logs/download", cookie: admin})
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Disposition"), "logs-") || !strings.Contains(rec.Body.String(), "ERROR smb: a secret name") {
		t.Errorf("download: %d %s", rec.Code, rec.Body)
	}
	for _, p := range []string{"?level=x", "?limit=0", "?since=yesterday", "?boot=2", "/download?service=a%20b"} {
		if rec := do(t, s, req{method: "GET", path: "/api/v1/logs" + p, cookie: admin}); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", p, rec.Code, rec.Body)
		}
	}
	for _, p := range []string{"/api/v1/logs", "/api/v1/logs/about", "/api/v1/logs/download"} {
		if rec := do(t, s, req{method: "GET", path: p, cookie: robin}); rec.Code != http.StatusForbidden {
			t.Errorf("robin %s: %d %s", p, rec.Code, rec.Body)
		}
		if rec := do(t, s, req{method: "GET", path: p}); rec.Code != http.StatusUnauthorized {
			t.Errorf("nobody %s: %d", p, rec.Code)
		}
	}
	// a dry run shows the plan and changes nothing, also in read-only mode
	keep := func(dry bool) int {
		return do(t, s, req{method: "POST", path: "/api/v1/logs/keep", cookie: admin, csrf: true, body: map[string]bool{"dry_run": dry}}).Code
	}
	s.Modes.ForcedReadOnly = true
	if c := keep(true); c != 200 {
		t.Errorf("dry run, read only: %d", c)
	}
	if c := keep(false); c != http.StatusConflict {
		t.Errorf("keep, read only: %d", c)
	}
	for _, c := range f.Calls {
		if strings.HasPrefix(c, "mkdir") || strings.HasPrefix(c, "systemd-tmpfiles") {
			t.Error("ran", c)
		}
	}
}

// Logs go over a link with full control, never over a watch-only one, and
// it's the linked system that refuses (Q70).
func TestLogsOverALink(t *testing.T) {
	for access, want := range map[string]int{systems.Full: 200, systems.Watch: http.StatusForbidden} {
		a, cookie, b, url, _ := linkedPair(t, func(b *Server) { b.Logs = &syslogs.Manager{Host: logsFake(t)} })
		linkUp(t, a, cookie, b, url, access)
		for _, p := range []string{"/api/v1/logs?service=smb&level=error", "/api/v1/logs/about", "/api/v1/logs/download"} {
			rec := do(t, a, req{method: "GET", path: "/api/v1/systems/vault-b" + p, cookie: cookie})
			if rec.Code != want || (want != 200) == strings.Contains(rec.Body.String(), "secret name") && !strings.Contains(p, "about") {
				t.Errorf("%s %s: %d %s", access, p, rec.Code, rec.Body)
			}
		}
	}
}

// logFinding is a LogWatcher with one alert.
type logFinding struct{}

func (logFinding) Check(context.Context, *inventory.Inventory, func(string) bool) (notify.LogFindings, error) {
	return notify.LogFindings{Conditions: map[string]notify.Condition{"log_disk:x": {Event: "log_disk", Title: "Disk sde: read errors",
		Log: &notify.LogPart{Count: 3, Lines: []syslogs.Line{{ID: "1", Message: "a secret name"}}}}}}, nil
}
func (logFinding) Forget(string) (bool, error) { return true, nil }

// A watch-only link gets the alert, without the log's lines (Q70).
func TestLogAlertsOverALink(t *testing.T) {
	for _, access := range []string{systems.Full, systems.Watch} {
		a, cookie, b, url, st := linkedPair(t, func(b *Server) {
			db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "p.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			b.Notify = &notify.Notifier{DB: db, Log: logFinding{}, Inventory: func(context.Context) (*inventory.Inventory, error) { return &inventory.Inventory{}, nil }}
		})
		b.Notify.Config = st
		if err := b.Notify.Check(context.Background()); err != nil {
			t.Fatal(err)
		}
		linkUp(t, a, cookie, b, url, access)
		for _, p := range []string{"/api/v1/alerts", "/api/v1/notifications"} {
			rec := do(t, a, req{method: "GET", path: "/api/v1/systems/vault-b" + p, cookie: cookie})
			body := rec.Body.String()
			if rec.Code != 200 || !strings.Contains(body, "Disk sde: read errors") || strings.Contains(body, "secret name") != (access == systems.Full) ||
				strings.Contains(body, `"hidden":true`) != (access == systems.Watch) {
				t.Errorf("%s %s: %d %s", access, p, rec.Code, body)
			}
		}
	}
}

// #425: a disk's name is today's only in lines of this start, whatever
// their time says.
func TestLogDisksOfThisStart(t *testing.T) {
	const this, last = "00000000000040008000000000000002", "00000000000040008000000000000001"
	l := func(i int, boot string) string {
		b := ""
		if boot != "" {
			b = `,"_BOOT_ID":"` + boot + `"`
		}
		return `{"__REALTIME_TIMESTAMP":"1798489502721443","__CURSOR":"` + strconv.Itoa(i) + `","MESSAGE":"critical medium error, dev sde, sector 1 op 0x0:(READ)","PRIORITY":"3","_TRANSPORT":"kernel","SYSLOG_IDENTIFIER":"kernel"` + b + "}\n"
	}
	dir := t.TempDir()
	f := &sys.Fake{Commands: map[string]string{}, Files: map[string]string{}}
	file := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	f.Commands["journalctl "+strings.Join(sys.JournalBootsArgs, " ")] = file("boots", `[{"index":-1,"first_entry":1798489498000000,"last_entry":1798489503000000},{"index":0,"first_entry":1798489500000000,"last_entry":1798489504000000}]`)
	f.Commands["journalctl "+strings.Join(sys.JournalArgs(sys.JournalQuery{Lines: 201, Priority: -1, AnyBoot: true}), " ")] = file("all", l(3, this)+l(2, last)+l(1, ""))
	f.Commands["journalctl "+strings.Join(sys.JournalArgs(sys.JournalQuery{Lines: 201, Priority: -1, Boot: -1}), " ")] = file("last", l(2, last))
	s := &Server{Logs: &syslogs.Manager{Host: f}, Inventory: func(context.Context) (*inventory.Inventory, error) {
		return &inventory.Inventory{Disks: []disks.Disk{{Name: "sde", Usage: &disks.Usage{Pool: "current"}}}}, nil
	}}
	for _, known := range []bool{false, true} {
		if known {
			f.Files["/proc/sys/kernel/random/boot_id"] = file("boot", "00000000-0000-4000-8000-000000000002\n")
		}
		for _, boot := range []string{"all", "-1"} {
			p, err := s.Logs.Read(context.Background(), syslogs.Filter{Boot: boot})
			if err != nil {
				t.Fatal(err)
			}
			s.logDisks(context.Background(), p.Lines)
			for _, l := range p.Lines {
				if want := known && l.ID == "3"; (l.Disk == "sde" && l.Pool == "current") != want || !want && l.Disk+l.Pool != "" {
					t.Errorf("start known %v, boot %s, line %s: disk %q pool %q", known, boot, l.ID, l.Disk, l.Pool)
				}
			}
		}
	}
}
