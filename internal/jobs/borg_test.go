package jobs

import (
	"strings"
	"testing"

	"packrat/internal/sys"
)

// A Borg plan's run: no unlock step, its own words, and prune only after a
// complete backup.
func TestBorgJob(t *testing.T) {
	for _, c := range []struct {
		name, unit, log, result string
		forget                  bool
	}{
		{"whole", "unit-exited-0.txt", "borg-create.txt", "Backed up: 2 files, 5.0 MiB added (archive b7673c15)", true},
		{"changed", "borg-exited-100.txt", "borg-create-changed.txt", "Backed up: 2 files, 5.0 MiB added (archive b7673c15); 1 file changed while being read", true},
		{"unread", "borg-exited-105.txt", "borg-create-missing.txt", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, j := resticRig(t, fakeRestic{program: "borg"})
			if j, _ = g.r.Get(j.ID); j.Params["program"] != "borg" {
				t.Fatalf("%+v", j.Params)
			}
			u := sys.JobUnit(1, "backup")
			g.f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = c.unit
			g.f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = c.log
			g.tick(t, "")
			if got := g.launched(sys.JobUnit(1, "forget")); got != c.forget && got {
				t.Fatalf("forget launched = %v", got)
			}
			g.f.Commands["systemctl show "+sys.JobUnit(1, "forget")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
			g.f.Commands["journalctl -u "+sys.JobUnit(1, "forget")+" -o cat --no-pager -n 2000"] = ""
			g.tick(t, "")
			g.tick(t, "")
			j, _ = g.r.Get(j.ID)
			if g.launched(sys.JobUnit(1, "forget")) != c.forget || j.State != Done || (c.result != "" && j.Result != c.result) || (c.result == "") != (j.Outcome == "warn") {
				t.Errorf("%+v", j)
			}
			if strings.Contains(strings.Join(j.Log, "\n"), `"command_line"`) {
				t.Error("Borg's JSON is in the log")
			}
		})
	}
}

func TestBorgFails(t *testing.T) {
	j := &Job{Params: map[string]string{"program": "borg"}}
	for code, made := range map[int]bool{0: true, 1: true, 100: true, 107: true, 2: false, 13: false, 52: false, 128: false, 143: false} {
		if got, _ := backupEnd(j, code, backupOutput{}); got != made {
			t.Errorf("exit %d: made = %v", code, got)
		}
	}
}

// Why a run failed is in its result: Borg's last error, or the end of a
// traceback.
func TestBorgWhy(t *testing.T) {
	line := func(msg string) string {
		return `{"type": "log_message", "message": "` + msg + `", "levelname": "ERROR", "name": "borg.archiver", "msgid": "Error"}`
	}
	j := &Job{Params: map[string]string{"program": "borg"}}
	for msg, want := range map[string]string{
		"Error: Got Ctrl-C / SIGINT.": ": Error: Got Ctrl-C / SIGINT",
		`Local Exception\nTraceback`:  ": Local Exception",
		`Traceback (most recent call last):\n  File \"x\", line 1\nOSError: [Errno 28] No space left on device\n\nPlatform: Linux x`: ": OSError: [Errno 28] No space left on device",
	} {
		j.Params["why"] = readBorg([]string{line(msg)}).why
		if got := resticExit(j, 2); got != want {
			t.Errorf("%q: %q", msg, got)
		}
	}
	if got := resticExit(j, 52); got != ": wrong repository password" {
		t.Error(got)
	}
}
