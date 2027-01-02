package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"packrat/internal/files"
	"packrat/internal/sys"
)

const giB = int64(1) << 30

func copyRig(t *testing.T) (*rig, CopyFiles) {
	g := setup(t)
	g.r.CopyCheck = func(files.CopyJob) error { return nil }
	g.f.OK = []string{"systemd-run ", "systemctl stop ", "systemctl reset-failed ", "journalctl "}
	return g, CopyFiles{Title: "Copy 1 item from pool/tank to pool/media", Key: "k1", Cmd: "rsync …", Uses: []string{"zfs-tank", "snapraid-media"}, SnapRAID: []string{"snapraid-media"},
		Job: files.CopyJob{Mode: sys.CopyKeep, Srcs: []string{"/tank/old $x"}, Dst: "/mnt/media/in", Root: "/mnt/media", Bytes: 214 * giB}}
}

func (g *rig) unit(id int64, state string) {
	g.f.Commands["systemctl show "+sys.JobUnit(id, "copy")+" -p ActiveState,SubState,ExecMainStatus"] = state + ".txt"
}

func (g *rig) out(id int64, text string) {
	if g.f.Written == nil {
		g.f.Written = map[string]string{}
	}
	g.f.Written[sys.JobOut(sys.JobUnit(id, "copy"))] = text
}

func TestCopyJob(t *testing.T) {
	g, c := copyRig(t)
	ctx := context.Background()
	j, err := g.r.SubmitCopy(ctx, c, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.r.SubmitCopy(ctx, c, "admin"); err == nil {
		t.Error("the same copy is queued twice")
	}
	g.unit(j.ID, "unit-running")
	g.tick(t, "")
	run := ""
	for _, call := range g.f.Calls {
		if strings.HasPrefix(call, "systemd-run ") {
			run = call
		}
	}
	for _, want := range []string{"ProtectSystem=strict", `ReadWritePaths="/mnt/media"`, "--ignore-existing", "/tank/old $$x /mnt/media/in/"} {
		if !strings.Contains(run, want) {
			t.Errorf("no %q in %q", want, run)
		}
	}
	// both pools are in use, by name in what refuses to change them
	for _, p := range []string{"zfs-tank", "snapraid-media"} {
		if b, err := g.r.Busy(p); err != nil || !strings.Contains(b, "Copy 1 item") {
			t.Errorf("%s: %q %v", p, b, err)
		}
	}
	if b, err := g.r.Busy("zfs-other"); err != nil || b != "" {
		t.Error("another pool is busy")
	}
	// progress is of the review's size, not of rsync's percentage so far
	g.out(j.ID, "\r  1,073,741,824  90%  100.00MB/s    0:00:01  \r 86,973,087,744  91%  182.00MB/s    0:12:00  ")
	g.tick(t, "")
	j, _ = g.r.Get(j.ID)
	if j.ProgressText != "81 GiB of 214 GiB · 182 MiB/s" || int(j.Progress) != 37 || j.ETA != "about 12 min left" {
		t.Errorf("%q %v %q", j.ProgressText, j.Progress, j.ETA)
	}
	// canceled: says what is there
	j, err = g.r.Cancel(ctx, j.ID, "admin")
	if err != nil || j.State != Canceled || !strings.Contains(j.Result, "81 GiB is in /mnt/media/in, every file complete") {
		t.Errorf("%v %+v", err, j)
	}
	if b, err := g.r.Busy("zfs-tank"); err != nil || b != "" {
		t.Error("still busy after the cancel")
	}
}

// A copy onto a SnapRAID array waits for its sync, and a sync for a copy;
// a scrub of the ZFS pool it reads doesn't matter.
func TestCopyWaitsForSync(t *testing.T) {
	sync := &Job{Kind: "sync", Engine: "snapraid", Pool: "snapraid-media", Disks: []string{"sda"}}
	fix := &Job{Kind: "disk", Engine: "snapraid", Pool: "snapraid-media", Disks: []string{"sda"}}
	scrub := &Job{Kind: "scrub", Engine: "snapraid", Pool: "snapraid-media", Disks: []string{"sda"}}
	cp := &Job{Kind: "copy", Params: map[string]string{"snapraid": "snapraid-media"}}
	busy := func(j *Job) map[string]string {
		m := map[string]string{}
		for _, d := range j.reservations() {
			m[d] = j.Kind
		}
		return m
	}
	for _, x := range []*Job{sync, fix} {
		if cp.overlaps(busy(x)) == "" || x.overlaps(busy(cp)) == "" {
			t.Errorf("a %s and a copy run side by side", x.Kind)
		}
	}
	if cp.overlaps(busy(scrub)) != "" || scrub.overlaps(busy(cp)) != "" {
		t.Error("a copy waits for a scrub")
	}
	if (&Job{Kind: "copy", Params: map[string]string{}}).overlaps(busy(sync)) != "" {
		t.Error("a copy elsewhere waits for the sync")
	}
}

func TestCopyEnds(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(src+"/d", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dst+"/d", 0o755); err != nil {
		t.Fatal(err)
	}
	write(src+"/d/same", "x")
	write(dst+"/d/same", "x")
	write(src+"/d/taken", "mine")
	write(dst+"/d/taken", "theirs")
	for _, x := range []struct {
		exit, extra    string
		state, outcome string
		want           string
	}{
		{"unit-exited-0", "", Done, "ok", "1 file copied, 1 B; 1 file not copied: a different file has the name"},
		{"unit-exited-0", "lost", Done, "warn", "1 file couldn't be copied"},
		{"unit-exited-11", "", Failed, "error", "copy again to carry on"},
	} {
		t.Run(x.exit+x.extra, func(t *testing.T) {
			g, c := copyRig(t)
			if x.extra != "" {
				write(src+"/d/"+x.extra, "l")
			}
			g.now = time.Now().Add(time.Hour)
			c.Job.Srcs, c.Job.Dst = []string{src + "/d"}, dst
			b, _ := json.Marshal(c.Job)
			now := g.now
			j := &Job{Kind: "copy", Task: "copy-files", Pool: "copy-k", State: Running, Started: &now, Step: "copy", Disks: []string{}, Params: map[string]string{"copy": string(b)}}
			if err := g.r.Store.Save(j); err != nil {
				t.Fatal(err)
			}
			j.Unit = sys.JobUnit(j.ID, "copy")
			if err := g.r.Store.Save(j); err != nil {
				t.Fatal(err)
			}
			g.unit(j.ID, x.exit)
			g.out(j.ID, fmt.Sprintf("  %d 100%%  10.00MB/s 0:00:00 (xfr#1, to-chk=0/3)", 2*giB))
			for range 20 {
				g.tick(t, "")
				if j, _ = g.r.Get(j.ID); !j.Active() {
					break
				}
			}
			if j.State != x.state || j.Outcome != x.outcome || !strings.Contains(j.Result, x.want) {
				t.Errorf("%s %s %q", j.State, j.Outcome, j.Result)
			}
			if x.state == Done && !strings.Contains(strings.Join(j.Log, "\n"), filepath.Join("d", "taken")) {
				t.Errorf("the log doesn't name the file: %q", j.Log)
			}
		})
	}
}

// Quick follow-ups are for hurried jobs only: a scrub counts its checks.
func TestQuickFollow(t *testing.T) {
	g, _ := copyRig(t)
	now := g.now
	j := &Job{Kind: "scrub", Task: "scrub", Engine: "zfs", Pool: "zfs-tank", PoolName: "tank", State: Running, Started: &now, Disks: []string{}, Params: map[string]string{}}
	if err := g.r.Store.Save(j); err != nil {
		t.Fatal(err)
	}
	if err := g.r.follow(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if j, _ = g.r.Get(j.ID); j.Polls != 0 {
		t.Errorf("checked %d times", j.Polls)
	}
}

// A sync job shows rsync's progress while it runs, from its own file (the
// journal holds it back), and keeps what else rsync said there.
func TestRsyncProgressFile(t *testing.T) {
	g, _ := copyRig(t)
	now := g.now
	j := &Job{Kind: "rsync", Task: "rsync", Pool: "rsync-x", State: Running, Started: &now, Step: "rsync", Disks: []string{}, Params: map[string]string{}}
	if err := g.r.Store.Save(j); err != nil {
		t.Fatal(err)
	}
	j.Unit = sys.JobUnit(j.ID, "rsync")
	g.f.Commands["systemctl show "+j.Unit+" -p ActiveState,SubState,ExecMainStatus"] = "unit-running.txt"
	g.f.Written = map[string]string{sys.JobOut(j.Unit): "skipping non-regular file \"sock\"\n\r  1,000  10%  1.00MB/s  0:00:09  \r  4,200  42%  12.34MB/s  0:00:05  "}
	if err := g.r.rsyncPoll(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if j.Progress != 42 || j.ProgressText != "Copying · 42% · 12.34MB/s" {
		t.Errorf("%v %q", j.Progress, j.ProgressText)
	}
	if m := g.r.rsyncMessages(j.Unit); len(m) != 1 || m[0] != `skipping non-regular file "sock"` {
		t.Errorf("%q", m)
	}
	cmd := []string{"env", "rsync", "-a", "--info=progress2", "--mkpath", "/tank/a/", "rsync://nas/b/"}
	a := sys.JobUnitArgsOut(j.Unit, "Packrat job 1: rsync · x", cmd)
	if err := sys.AllowedWrite("systemd-run", a); err != nil {
		t.Error(err)
	}
	a[3] = "StandardOutput=truncate:/etc/passwd"
	if sys.AllowedWrite("systemd-run", a) == nil {
		t.Error("a sync's output may go anywhere")
	}
}

// A copy that replaces: after the copy, a second unit replaces the files
// reviewed, and the result counts both.
func TestCopyReplaces(t *testing.T) {
	// not in /tmp: copies never go there
	box, err := os.MkdirTemp(".", "copybox-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(box) })
	box, _ = filepath.Abs(box)
	if !sys.CopyRoot(box) {
		t.Skip("the source isn't in a folder copies may use")
	}
	src, dst := box+"/src", box+"/dst"
	for _, d := range []string{src, dst} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, s string, age time.Duration) {
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	for _, end := range []string{"done", "canceled", "failed", "restarted"} {
		t.Run(end, func(t *testing.T) {
			g, c := copyRig(t)
			g.r.CopyLists = t.TempDir()
			top := filepath.Join(dst, end)
			if err := os.Mkdir(top, 0o755); err != nil {
				t.Fatal(err)
			}
			write(src+"/a", "mine", time.Hour)
			write(top+"/a", "theirs", 2*time.Hour)
			step := files.CopyReplace{Top: top, Base: top, Count: 1, Names: []string{strings.TrimPrefix(src, "/") + "/./a"}}
			c.Cmd = "rsync copy\n# then\nrsync replace"
			c.Job = files.CopyJob{Mode: sys.CopyKeep, Srcs: []string{src + "/a"}, Dst: top, Root: top, Bytes: 4, Replace: files.ReplaceDiffer, BinUser: "admin-alex", Steps: []files.CopyReplace{step}}
			ctx := context.Background()
			j, err := g.r.SubmitCopy(ctx, c, "admin")
			if err != nil {
				t.Fatal(err)
			}
			list := g.r.copyList(j.ID, 0)
			if b, _ := os.ReadFile(list); string(b) != step.Names[0]+"\x00" {
				t.Fatalf("list %q", b)
			}
			unit := "systemctl show " + sys.JobUnit(j.ID, "replace") + " -p ActiveState,SubState,ExecMainStatus"
			g.f.Commands[unit] = "unit-running.txt"
			g.unit(j.ID, "unit-exited-0")
			for range 5 {
				g.tick(t, "")
			}
			j, _ = g.r.Get(j.ID)
			bin := j.Params["bin0"]
			run := strings.Join(g.f.Calls, "\n")
			if j.Step != "replace" || !strings.HasPrefix(bin, top+"/.recycle/admin-alex/") || !strings.Contains(run, "--backup-dir="+bin+" --from0 --files-from="+sys.CopyList(j.ID, 0)+" -- / "+top+"/") {
				t.Fatalf("%s %q %q\n%s", j.Step, bin, j.Log, run)
			}
			if end == "restarted" { // before the unit was started: the same bin again
				j.Launching = j.Unit
				g.f.Calls = nil
				if err := g.r.copyStart(ctx, j); err != nil || j.Params["bin0"] != bin || j.Step != "replace" {
					t.Errorf("%v %s %q", err, j.Step, j.Params["bin0"])
				}
				return
			}
			// what rsync does
			if err := os.Rename(top+"/a", bin+"/a"); err != nil {
				t.Fatal(err)
			}
			write(top+"/a", "mine", time.Hour)
			state, want := Done, "0 files copied and 1 replaced"
			switch end {
			case "canceled":
				state, want = Canceled, "1 file was replaced: the old ones are in the recycle bin"
				if _, err := g.r.Cancel(ctx, j.ID, "admin"); err != nil {
					t.Fatal(err)
				}
			case "failed":
				state, want = Failed, "1 file was replaced"
				g.f.Commands[unit] = "unit-exited-11.txt"
			default:
				g.f.Commands[unit] = "unit-exited-0.txt"
			}
			for range 20 {
				g.tick(t, "")
				if j, _ = g.r.Get(j.ID); !j.Active() {
					break
				}
			}
			if j.State != state || !strings.Contains(j.Result, want) {
				t.Errorf("%s %q", j.State, j.Result)
			}
			if !strings.Contains(strings.Join(j.Log, "\n"), bin) {
				t.Errorf("the log doesn't say where the old files are: %q", j.Log)
			}
			if _, err := os.Stat(list); !os.IsNotExist(err) {
				t.Error("the list is left behind")
			}
		})
	}
}

// #478: a restart or shutdown would stop a running copy: refused now, and
// in the window it waits until the copy ends.
func TestPowerWaitsForACopy(t *testing.T) {
	g, c := copyRig(t)
	ctx := context.Background()
	up := &fakeUpdater{boot: "b1", windowStart: time.Date(2026, 12, 6, 4, 0, 0, 0, time.Local), asked: true}
	g.r.Updates = up
	g.f.Commands["systemctl reboot"], g.f.Commands["systemctl poweroff"] = "", ""
	j, err := g.r.SubmitCopy(ctx, c, "admin")
	if err != nil {
		t.Fatal(err)
	}
	g.unit(j.ID, "unit-running")
	g.tick(t, "2026-12-06 03:58")
	for _, what := range []string{"restart", "shutdown"} {
		if _, err := g.r.SubmitUpdate(ctx, UpdateRequest{What: what}, "admin"); err == nil || !strings.Contains(err.Error(), "Copy 1 item") {
			t.Errorf("%s with a copy running: %v", what, err)
		}
	}
	power := func() bool {
		for _, call := range g.f.Calls {
			if call == "systemctl reboot" || call == "systemctl poweroff" {
				return true
			}
		}
		return false
	}
	g.tick(t, "2026-12-06 04:00")
	g.tick(t, "2026-12-06 04:01")
	if power() {
		t.Fatal("restarted while the copy ran")
	}
	if _, err := g.r.Cancel(ctx, j.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	g.tick(t, "2026-12-06 04:02")
	g.tick(t, "2026-12-06 04:03")
	if !power() {
		t.Error("the restart didn't go on after the copy")
	}
}

// #479: jobs that can't be read aren't no jobs.
func TestBusyUnreadable(t *testing.T) {
	g := setup(t)
	if b, err := g.r.Busy("zfs-tank"); err != nil || b != "" {
		t.Errorf("no jobs: %q %v", b, err)
	}
	g.r.Store.Close()
	if _, err := g.r.Busy("zfs-tank"); err == nil || !strings.Contains(err.Error(), "can't be read") {
		t.Errorf("closed: %v", err)
	}
}

// A move runs as its user and ends with its originals in the bin, or says
// what stayed.
func TestMoveEnds(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for _, d := range []string{src, dst} {
		if err := os.WriteFile(d+"/a", []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-time.Hour)
		os.Chtimes(d+"/a", old, old) //nolint:errcheck
	}
	for _, x := range []struct {
		name    string
		moved   *files.Moved
		err     error
		outcome string
		want    []string
	}{
		{"all", &files.Moved{Moved: 1, Bins: []string{"/tank"}}, nil, "ok", []string{"1 item moved", "the originals are in the recycle bin"}},
		{"stayed", &files.Moved{Stays: []string{"a: it changed while it was copied"}}, nil, "warn", []string{"0 items moved", "stayed where it was: a: it changed"}},
		{"stopped", &files.Moved{}, errors.New("Packrat was switched to read-only mode"), "warn", []string{"still there: Packrat was switched"}},
	} {
		t.Run(x.name, func(t *testing.T) {
			g, c := copyRig(t)
			g.r.MoveFinish = func(files.CopyJob) (*files.Moved, error) { return x.moved, x.err }
			c.Job.Srcs, c.Job.Dst, c.Job.Move = []string{src + "/a"}, dst, true
			b, _ := json.Marshal(c.Job)
			now := g.now
			j := &Job{Kind: "copy", Task: "copy-files", Pool: "copy-k", State: Running, Started: &now, Step: "copy", Disks: []string{}, Params: map[string]string{"copy": string(b)}}
			if err := g.r.Store.Save(j); err != nil {
				t.Fatal(err)
			}
			j.Unit = sys.JobUnit(j.ID, "copy")
			if err := g.r.Store.Save(j); err != nil {
				t.Fatal(err)
			}
			g.unit(j.ID, "unit-exited-0")
			g.out(j.ID, "")
			for range 20 {
				g.tick(t, "")
				if j, _ = g.r.Get(j.ID); !j.Active() {
					break
				}
			}
			if j.State != Done || j.Outcome != x.outcome {
				t.Errorf("%s %s %q", j.State, j.Outcome, j.Result)
			}
			for _, w := range x.want {
				if !strings.Contains(j.Result, w) {
					t.Errorf("no %q in %q", w, j.Result)
				}
			}
			var res files.CopyResult
			if json.Unmarshal([]byte(j.Params["result"]), &res); res.Moved != x.moved.Moved || len(res.Stays) != len(x.moved.Stays) {
				t.Errorf("%+v", res)
			}
		})
	}
}
