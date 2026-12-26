package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/jobs"
)

type maintFlags struct {
	on, off, daily, wait  *bool
	weekly, monthly, at   *string
	guard, percent, older *int
}

// cmdRunJob runs a pool task or a SMART test now.
func cmdRunJob(c *client, out *printer, q jobs.Request, f poolFlags, mf maintFlags) error {
	if q.Pool == "" && q.Disk == "" {
		return fmt.Errorf("usage: pkr pool scrub|trim|check|sync <pool>, or pkr disk test <disk> short|long")
	}
	if q.Disk != "" && q.Task != "smart-short" && q.Task != "smart-long" {
		return fmt.Errorf("usage: pkr disk test <disk> short|long")
	}
	var j jobs.Job
	if err := c.post("/api/v1/jobs/plan", q, &j); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(j, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if !out.json {
		fmt.Printf("%s\n\nWhat Packrat will run:\n", j.Title)
		for _, cmd := range j.Commands {
			fmt.Println("  " + cmd)
		}
		if len(j.Disks) > 0 {
			fmt.Println("\nIt waits while any of its disks is busy with another job: " + strings.Join(j.Disks, " "))
		}
	}
	if *f.dryRun {
		if !out.json {
			fmt.Println("\n(dry run: nothing was started)")
		}
		return nil
	}
	q.Revision = j.Revision
	if err := c.post("/api/v1/jobs", q, &j); err != nil {
		return err
	}
	if out.json && !*mf.wait {
		b, _ := json.MarshalIndent(j, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if !out.json {
		fmt.Printf("\nStarted job %d. Follow it with: pkr job show %d\n", j.ID, j.ID)
	}
	if *mf.wait {
		return waitJob(c, out, j.ID)
	}
	return nil
}

// waitJob follows a job until it ends, printing its progress; a failed
// job exits 1.
func waitJob(c *client, out *printer, id int64) error {
	j, err := followJob(c, out, id)
	if err != nil {
		return err
	}
	if out.json {
		b, _ := json.MarshalIndent(j, "", "  ")
		fmt.Println(string(b))
	}
	if !jobSucceeded(j) {
		return fmt.Errorf("job %d ended without success (%s, %s)", j.ID, j.State, j.Outcome)
	}
	return nil
}

// followJob follows a job until it ends, printing its progress (not with
// --json: the caller prints the result), and returns it as it ended.
func followJob(c *client, out *printer, id int64) (*jobs.Job, error) {
	last := ""
	for {
		var j jobs.Job
		if _, err := c.get(fmt.Sprintf("/api/v1/jobs/%d", id), &j); err != nil {
			return nil, err
		}
		line := jobLine(&j)
		if line != last && !out.json {
			fmt.Println("  " + time.Now().Format("15:04:05") + "  " + line)
			last = line
		}
		if !j.Active() {
			return &j, nil
		}
		time.Sleep(5 * time.Second)
	}
}

// jobSucceeded: the job ran to the end (done) without an error; a
// canceled, failed or skipped one didn't.
func jobSucceeded(j *jobs.Job) bool { return j.State == jobs.Done && j.Outcome != "error" }

func jobLine(j *jobs.Job) string {
	switch j.State {
	case jobs.Waiting:
		if j.WaitingFor != "" {
			return "waiting for " + j.WaitingFor
		}
		return "waiting"
	case jobs.Running:
		s := "running"
		if j.ProgressText != "" {
			s += " · " + j.ProgressText
		}
		if j.ETA != "" {
			s += " · " + j.ETA
		}
		return s
	}
	return j.State + " · " + j.Result
}

func cmdMaintenance(c *client, out *printer) error {
	var ov jobs.Overview
	body, err := c.get("/api/v1/maintenance", &ov)
	if err != nil || out.raw(body) {
		return err
	}
	if !ov.Managing {
		fmt.Print("Read-only mode: nothing is scheduled or started. Switch with: pkr mode manage\n\n")
	}
	fmt.Println("Now")
	if len(ov.Now) == 0 {
		fmt.Println("  nothing running")
	}
	for _, j := range ov.Now {
		fmt.Printf("  %-4d %-34s %s\n", j.ID, j.Title, jobLine(j))
	}
	fmt.Println("\nNext 7 days")
	if len(ov.Next) == 0 {
		fmt.Println("  nothing scheduled")
	}
	for i, n := range ov.Next {
		if i == 12 {
			fmt.Printf("  … and %d more\n", len(ov.Next)-12)
			break
		}
		fmt.Printf("  %s  %s\n", n.At.Local().Format("Mon 2 Jan 15:04"), n.Title)
	}
	for _, p := range ov.Pools {
		state := map[string]string{"packrat": "Packrat maintains it", "waiting": "waiting for the old schedule to be disabled", "read-only": "waiting until the pool is read-write", "off": "maintenance off"}[p.Maintenance]
		fmt.Printf("\n%s (%s) · %s\n", p.Name, p.Engine, state)
		rows := [][]string{{"  TASK", "ON", "WHEN", "LAST", "NEXT"}}
		for _, t := range p.Tasks {
			last, next := "never", "-"
			if t.Last != nil {
				last = t.Last.State + " · " + t.Last.Result
				if t.Last.Finished != nil {
					last = t.Last.Finished.Local().Format("2 Jan") + " · " + last
				}
			}
			if t.Next != nil {
				next = t.Next.Local().Format("Mon 2 Jan 15:04")
			}
			rows = append(rows, []string{"  " + t.Task, onOff(t.Enabled), t.Describe, last, next})
		}
		out.table(rows)
		if p.Engine == "snapraid" {
			fmt.Printf("  sync guard: skip the sync if a data disk is missing or more than %d files were removed\n", p.GuardRemoved)
		}
	}
	fmt.Printf("\nSMART self-tests (%d disks)\n", ov.SMART.Disks)
	fmt.Printf("  short  %-3s %s\n  long   %-3s %s\n", onOff(ov.SMART.Short.Enabled), ov.SMART.Short.Describe, onOff(ov.SMART.Long.Enabled), ov.SMART.Long.Describe)
	return nil
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func cmdMaintenanceSet(c *client, out *printer, pool, task string, mf maintFlags) error {
	if pool == "" || task == "" {
		return fmt.Errorf("usage: pkr maintenance set <pool|smart> <task> [--on|--off] [--daily|--weekly DAY|--monthly DAY] [--at HH:MM] [--guard N]")
	}
	var ov jobs.Overview
	if _, err := c.get("/api/v1/maintenance", &ov); err != nil {
		return err
	}
	var cur *config.Schedule
	ch := jobs.ScheduleChange{Pool: pool, Task: task}
	if pool == "smart" {
		ch.Pool, ch.Task = "", "smart-"+task
		switch task {
		case "short":
			cur = &ov.SMART.Short.Schedule
		case "long":
			cur = &ov.SMART.Long.Schedule
		default:
			return fmt.Errorf("smart tasks are short and long")
		}
	} else {
		for _, p := range ov.Pools {
			if p.Name == pool || p.ID == pool {
				for i := range p.Tasks {
					if p.Tasks[i].Task == task {
						cur = &p.Tasks[i].Schedule
					}
				}
				if cur == nil {
					var ts []string
					for _, t := range p.Tasks {
						ts = append(ts, t.Task)
					}
					return fmt.Errorf("%s has these tasks: %s", p.Name, strings.Join(ts, ", "))
				}
			}
		}
		if cur == nil {
			return fmt.Errorf("%s is not a pool Packrat manages", pool)
		}
	}
	sc := *cur
	touched := false
	set := func() { touched = true }
	if *mf.on {
		sc.Enabled = true
		set()
	}
	if *mf.off {
		sc.Enabled = false
		set()
	}
	if *mf.daily {
		sc.Freq, sc.Day = "daily", ""
		set()
	}
	if *mf.weekly != "" {
		sc.Freq, sc.Day = "weekly", strings.ToLower(*mf.weekly)
		set()
	}
	if *mf.monthly != "" {
		sc.Freq, sc.Day = "monthly", strings.ToLower(*mf.monthly)
		set()
	}
	if *mf.at != "" {
		sc.Time = *mf.at
		set()
	}
	if *mf.percent > 0 {
		sc.Percent = *mf.percent
		set()
	}
	if *mf.older >= 0 {
		sc.OlderDays = *mf.older
		set()
	}
	if touched {
		ch.Schedule = &sc
	}
	if *mf.guard >= 0 {
		g := *mf.guard
		ch.GuardRemoved = &g
		touched = true
	}
	if !touched {
		return fmt.Errorf("nothing to change: add --on, --off, --daily, --weekly DAY, --monthly DAY, --at HH:MM, --guard N, --percent N or --older DAYS")
	}
	if err := c.post("/api/v1/maintenance/schedule", ch, &ov); err != nil {
		return err
	}
	if out.json {
		b, _ := json.MarshalIndent(ov, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	msg := pool + " " + task + ": " + onOff(sc.Enabled) + " · " + sc.Describe()
	if ch.GuardRemoved != nil {
		msg += " · sync guard " + strconv.Itoa(*ch.GuardRemoved) + " removed files"
	}
	fmt.Println("Saved. " + msg)
	return nil
}

func cmdJobList(c *client, out *printer) error {
	var ov jobs.Overview
	body, err := c.get("/api/v1/maintenance", &ov)
	if err != nil || out.raw(body) {
		return err
	}
	rows := [][]string{{"ID", "JOB", "STARTED", "BY", "STATE"}}
	add := func(j *jobs.Job) {
		started := "-"
		if j.Started != nil {
			started = j.Started.Local().Format("2 Jan 15:04")
		}
		rows = append(rows, []string{strconv.FormatInt(j.ID, 10), j.Title, started, j.By, jobLine(j)})
	}
	for _, j := range ov.Now {
		add(j)
	}
	for i, j := range ov.History {
		if i == 20 {
			break
		}
		add(j)
	}
	out.table(rows)
	return nil
}

func cmdJobShow(c *client, out *printer, id string) error {
	if id == "" {
		return fmt.Errorf("usage: pkr job show <id>")
	}
	var j jobs.Job
	body, err := c.get("/api/v1/jobs/"+id, &j)
	if err != nil || out.raw(body) {
		return err
	}
	rows := [][2]string{{"Job", fmt.Sprintf("%d · %s", j.ID, j.Title)}, {"State", jobLine(&j)}, {"By", j.By}}
	if j.Started != nil {
		rows = append(rows, [2]string{"Started", j.Started.Local().Format("Mon 2 Jan 15:04:05")})
	}
	if j.Finished != nil {
		rows = append(rows, [2]string{"Finished", j.Finished.Local().Format("Mon 2 Jan 15:04:05")})
	}
	if len(j.Disks) > 0 {
		rows = append(rows, [2]string{"Disks", strings.Join(j.Disks, " ")})
	}
	if j.Dismissed != nil {
		rows = append(rows, [2]string{"Dismissed", j.Dismissed.At.Local().Format("Mon 2 Jan 15:04") + " by " + j.Dismissed.By})
	}
	out.kv(rows)
	fmt.Println("\nLog")
	for _, l := range j.Log {
		fmt.Println("  " + l)
	}
	return nil
}

func cmdJobCancel(c *client, out *printer, id string) error {
	if id == "" {
		return fmt.Errorf("usage: pkr job cancel <id>")
	}
	var j jobs.Job
	if err := c.post("/api/v1/jobs/"+id+"/cancel", struct{}{}, &j); err != nil {
		return err
	}
	if out.json {
		b, _ := json.MarshalIndent(j, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	fmt.Printf("Job %d: %s\n", j.ID, j.Result)
	return nil
}

// cmdJobDismiss takes one job, or with all every job, off Needs attention.
func cmdJobDismiss(c *client, out *printer, id string, all bool) error {
	if all == (id != "") {
		return fmt.Errorf("usage: pkr job dismiss <id>, or pkr job dismiss --all")
	}
	if all {
		var res struct {
			Dismissed int `json:"dismissed"`
		}
		if err := c.post("/api/v1/jobs/dismiss", struct{}{}, &res); err != nil {
			return err
		}
		if out.json {
			b, _ := json.MarshalIndent(res, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		if res.Dismissed == 0 {
			fmt.Println("Nothing needs attention.")
			return nil
		}
		fmt.Printf("Dismissed %d jobs. They stay in the history (pkr job list).\n", res.Dismissed)
		return nil
	}
	var j jobs.Job
	if err := c.post("/api/v1/jobs/"+id+"/dismiss", struct{}{}, &j); err != nil {
		return err
	}
	if out.json {
		b, _ := json.MarshalIndent(j, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	fmt.Printf("Job %d (%s) dismissed. It stays in the history with its log.\n", j.ID, j.Title)
	return nil
}
