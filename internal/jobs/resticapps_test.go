package jobs

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/appdata"
)

// appsRig runs a plan with two stacks it stops: web is all in a snapshot,
// db has a volume that isn't.
type appsRig struct {
	*moveRig
	last *Job
}

const appSnap = "packrat-restic-job1-20261204-1200"

func appsJob(t *testing.T) *appsRig {
	m := moveJob(t)
	m.r.Cancel(context.Background(), m.id, "admin") //nolint:errcheck // moveJob's own
	m.f.OK = append(m.f.OK, "zfs ", "systemctl stop")
	if m.f.ModTimes == nil {
		m.f.ModTimes = map[string]time.Time{}
	}
	m.f.ModTimes["/tank/.zfs/snapshot/"+appSnap+"/web"] = time.Time{}
	m.r.Restic = fakeRestic{stops: []string{"web", "db"}, apps: func() (*appdata.Run, error) {
		return &appdata.Run{Paths: []string{"/tank/web", "/var/lib/docker/volumes/db/_data"},
			Snaps:  []appdata.Snap{{Kind: "zfs", Of: "tank", Name: appSnap}},
			Binds:  []string{"/tank/.zfs/snapshot/" + appSnap + "/web:/tank/web"},
			Stacks: []appdata.Stop{{Name: "web", Files: []string{"/tank/web/compose.yaml"}, Services: []string{"web"}, Early: true}, {Name: "db", Files: []string{"/tank/db/compose.yaml"}, Services: []string{"db", "app"}}}}, nil
	}}
	j, err := m.submitReviewed(Request{Task: "restic", Pool: "apps"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(j.Disks, StackLock("db")) {
		t.Errorf("reserves %q", j.Disks)
	}
	m.id = j.ID
	return &appsRig{moveRig: m}
}

// to goes on until a step runs.
func (a *appsRig) to(step string) *Job {
	a.t.Helper()
	for range 12 {
		a.last = a.next("0")
		if a.last.Step == step && a.last.Unit != "" {
			return a.last
		}
		if !a.last.Active() {
			break
		}
	}
	a.t.Fatalf("never got to %s: %s %s %q", step, a.last.State, a.last.Step, a.last.Log)
	return nil
}

func ran(j *Job, cmds ...string) bool {
	log, at := strings.Join(j.Log, "\n"), 0
	for _, c := range cmds {
		i := strings.Index(log[at:], c)
		if i < 0 {
			return false
		}
		at += i + len(c)
	}
	return true
}

const (
	stopWeb  = "docker compose -p web -f /tank/web/compose.yaml stop"
	stopDB   = "docker compose -p db -f /tank/db/compose.yaml stop"
	startWeb = "docker compose -p web -f /tank/web/compose.yaml start web"
	startDB  = "docker compose -p db -f /tank/db/compose.yaml start db app"
	takeSnap = "zfs snapshot tank@" + appSnap
	dropSnap = "zfs destroy tank@" + appSnap
)

func TestStacksBackup(t *testing.T) {
	a := appsJob(t)
	j := a.to("backup")
	// one is up again, the other waits for restic
	held, _ := a.r.StackJobs()
	if held["web"] != nil || held["db"] == nil || !hurried(j) {
		t.Errorf("held = %v", held)
	}
	if !ran(j, stopWeb, stopDB, takeSnap, startWeb, "web runs again", "/tank/web is read from /tank/.zfs/snapshot/", "--tag packrat-apps --host vault-01 /tank/web /var/lib") || ran(j, startDB) {
		t.Errorf("log = %q", j.Log)
	}
	if j = a.to("unlock"); !ran(j, "$ restic", startDB, "db runs again", dropSnap) || appsHurry(j) {
		t.Errorf("log = %q", j.Log)
	}
	a.next("0")
	if j = a.next("0"); j.State != Done || j.Outcome != "ok" {
		t.Errorf("done = %s %s %q", j.State, j.Outcome, j.Result)
	}
}

// However it ends, the stacks run again and the snapshot goes before the job
// is over; then it's what it was going to be.
func TestStacksComeBack(t *testing.T) {
	end := func(a *appsRig) *Job {
		for range 8 {
			if j := a.next("0"); !j.Active() {
				return j
			}
		}
		t.Fatalf("never ended")
		return nil
	}
	t.Run("restic fails", func(t *testing.T) {
		a := appsJob(t)
		a.to("backup")
		if j := a.next("1"); j.State != Running || !strings.HasPrefix(j.Step, "start") {
			t.Fatalf("after = %s %s", j.State, j.Step)
		}
		if j := end(a); j.State != Failed || !strings.Contains(j.Result, "restic backup failed (exit 1)") || !ran(j, startDB, "db runs again", dropSnap) {
			t.Errorf("end = %s %q %q", j.State, j.Result, j.Log)
		}
	})
	t.Run("a stop fails", func(t *testing.T) {
		a := appsJob(t)
		a.to("stopab")
		a.next("1")
		if j := end(a); j.State != Failed || !strings.Contains(j.Result, "db couldn’t be stopped") || !ran(j, startWeb, startDB) || ran(j, "zfs snapshot") {
			t.Errorf("end = %s %q %q", j.State, j.Result, j.Log)
		}
	})
	t.Run("the snapshot fails", func(t *testing.T) {
		a := appsJob(t)
		a.f.OK = slices.DeleteFunc(a.f.OK, func(s string) bool { return s == "zfs " })
		a.to("startaaa")
		if j := end(a); j.State != Failed || !strings.Contains(j.Result, "snapshot couldn't be taken") || !ran(j, startWeb, startDB) || ran(j, "$ restic") {
			t.Errorf("end = %s %q %q", j.State, j.Result, j.Log)
		}
	})
	t.Run("canceled", func(t *testing.T) {
		a := appsJob(t)
		a.to("backup")
		j, err := a.r.Cancel(context.Background(), a.id, "admin")
		if err != nil || j.State != Running {
			t.Fatalf("cancel = %v %v", j, err)
		}
		if _, err := a.r.Cancel(context.Background(), a.id, "admin"); !errors.Is(err, ErrInput) {
			t.Errorf("a second cancel = %v", err)
		}
		if j := end(a); j.State != Canceled || !strings.HasPrefix(j.Result, "Canceled by admin") || !ran(j, startDB, dropSnap) {
			t.Errorf("end = %s %q %q", j.State, j.Result, j.Log)
		}
	})
	t.Run("the NAS restarted", func(t *testing.T) {
		a := appsJob(t)
		a.to("backup")
		a.write("unit-exited-0.txt", "ActiveState=inactive\nSubState=dead\nExecMainStatus=0\n") // no such unit
		a.next("0")
		a.write("unit-exited-0.txt", "ActiveState=active\nSubState=exited\nExecMainStatus=0\n")
		if j := end(a); j.State != Failed || !ran(j, startDB, "db runs again") {
			t.Errorf("end = %s %q %q", j.State, j.Result, j.Log)
		}
	})
	t.Run("packratd restarted while stopping", func(t *testing.T) {
		a := appsJob(t)
		j := a.to("stopaa")
		// it had saved that it stops web, and not started the unit
		j.Launching = j.Unit
		a.r.Store.Save(j) //nolint:errcheck
		a.write("show.txt", "LoadState=not-found\nActiveState=inactive\n")
		a.f.Commands["systemctl show "+j.Unit+" -p LoadState,ActiveState"] = "show.txt"
		if j = a.to("backup"); strings.Count(strings.Join(j.Log, "\n"), stopWeb) != 2 {
			t.Errorf("log = %q", j.Log)
		}
	})
	t.Run("it can't start", func(t *testing.T) {
		a := appsJob(t)
		a.to("backup")
		var j *Job
		for range 40 {
			if j = a.next("1"); !j.Active() {
				break
			}
		}
		if j.State != Failed || j.Outcome != "error" || !strings.Contains(j.Result, "db was stopped for the backup and couldn’t be started again") || !ran(j, dropSnap) {
			t.Errorf("end = %s %q", j.State, j.Result)
		}
		if n := strings.Count(strings.Join(j.Log, "\n"), startDB); n != startTries {
			t.Errorf("%d tries", n)
		}
	})
}

// Nothing stops when the run can't be worked out, or the plan changed.
func TestStacksBackupRefused(t *testing.T) {
	a := appsJob(t)
	a.r.Restic = fakeRestic{apps: func() (*appdata.Run, error) { return nil, errors.New("the stack web isn't managed here any more") }}
	if j := a.next("0"); j.State != Failed || !strings.Contains(j.Result, "isn't managed") || ran(j, "docker") {
		t.Errorf("end = %s %q", j.State, j.Result)
	}
}
