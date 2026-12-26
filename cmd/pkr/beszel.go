package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"packrat/internal/beszel"
)

// cmdBeszel shows the Beszel agent (System › Monitoring).
func cmdBeszel(c *client, out *printer) error {
	var st beszel.Status
	body, err := c.get("/api/v1/beszel", &st)
	if err != nil || out.raw(body) {
		return err
	}
	state := "not connected to a hub"
	switch {
	case st.Job != nil:
		state = fmt.Sprintf("%s (job %d)", st.Job.Title, st.Job.ID)
	case st.State == "connected" && st.Since != nil:
		state = "connected since " + st.Since.Local().Format("Jan 2 15:04")
	case st.State == "down":
		state = "not connected"
	case st.State != "":
		state = st.State
	}
	rows := [][]string{{"Beszel agent", state}}
	if st.Detail != "" && st.Job == nil {
		rows = append(rows, []string{"Why", st.Detail})
	}
	if st.Configured {
		rows = append(rows, []string{"Hub", st.Hub}, []string{"Containers", map[bool]string{true: "shown in Beszel (the agent has Docker's socket)", false: "not shown"}[st.Containers]}, []string{"Runs as", st.Unit})
	}
	if st.Version != "" {
		v := st.Version
		if st.UpdateAvailable {
			v += " (this Packrat installs " + st.Available + ": pkr beszel update)"
		}
		rows = append(rows, []string{"Agent", v})
	}
	if e := st.External; e != nil && !st.Configured && st.Job == nil {
		rows[0][1] = "runs outside Packrat, as " + e.Unit + map[bool]string{false: " (stopped)"}[e.Running]
		if e.State == "down" {
			rows[0][1] += " (not connected)"
		}
		if e.Hub != "" {
			rows = append(rows, []string{"Hub", e.Hub})
		}
	}
	out.table(rows)
	if st.Configured && len(st.Pools) > 0 {
		fmt.Println()
		ps := [][]string{{"POOL", "PATH"}}
		for _, p := range st.Pools {
			path := p.Path
			if p.Skipped != "" {
				path += "   (not reported: " + p.Skipped + ")"
			}
			ps = append(ps, []string{p.Name, path})
		}
		out.table(ps)
	}
	if e := st.External; e != nil && st.Configured {
		fmt.Println("\nAnother agent runs outside Packrat, as " + e.Unit + ". Stop it: systemctl disable --now " + e.Unit)
	}
	if !st.Configured && st.Job == nil {
		if e := st.External; e != nil && e.TakeOver {
			fmt.Println("\nRun it as Packrat's own agent, as the same system in Beszel: pkr beszel take-over")
		} else if e != nil {
			fmt.Println("\nPackrat can't take it over: " + e.WhyNot + ".")
		} else if st.Supported {
			fmt.Println("\nIn Beszel, choose Add system: it shows a public key and a token. Then: pkr beszel connect --hub http://localhost:8090")
		} else {
			fmt.Println("\nThere's no Beszel agent release for this system's architecture.")
		}
	}
	return nil
}

// cmdBeszelLog prints the agent's log.
func cmdBeszelLog(c *client, out *printer) error {
	var l struct {
		Unit  string   `json:"unit"`
		Lines []string `json:"lines"`
	}
	body, err := c.get("/api/v1/beszel/log", &l)
	if err != nil || out.raw(body) {
		return err
	}
	for _, s := range l.Lines {
		fmt.Println(s)
	}
	if len(l.Lines) == 0 {
		fmt.Println(l.Unit + " has logged nothing.")
	}
	return nil
}

// cmdBeszelChange plans, reviews and applies a change.
func cmdBeszelChange(c *client, out *printer, action, arg, hub string, containers bool, f poolFlags, wait bool) error {
	q := beszel.Request{Action: action}
	switch action {
	case "connect":
		var st beszel.Status
		if _, err := c.get("/api/v1/beszel", &st); err != nil {
			return err
		}
		if q.Hub = hub; hub == "" {
			if q.Hub = st.Hub; q.Hub == "" {
				return fmt.Errorf("give --hub, the Beszel hub's address (http://localhost:8090)")
			}
		}
		if containers {
			q.Containers = &containers
		}
		saved := ""
		if st.Configured {
			saved = " (Enter keeps the saved one, for the same hub)"
		}
		if !out.json {
			fmt.Print("The hub's public key, from Add system in Beszel" + saved + ": ")
		}
		q.Key = strings.TrimSpace(readLine())
		s, _ := readSecret("The system's token" + saved + ": ")
		q.Token = strings.TrimSpace(s)
	case "take-over":
		if containers {
			q.Containers = &containers
		}
	case "containers":
		on, err := ztOnOff("containers", arg)
		if err != nil || on == nil {
			return fmt.Errorf("usage: pkr beszel containers on|off")
		}
		q.Containers = on
	}
	var pl beszel.Plan
	if err := c.post("/api/v1/beszel/plan", q, &pl); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if out.json && !*f.yes {
		return fmt.Errorf("with --json, add --dry-run to see the plan or --yes to apply it")
	}
	if !out.json {
		fmt.Println("What Packrat will do:")
		for _, cmd := range pl.Commands {
			fmt.Println("  " + strings.ReplaceAll(cmd, "\n", "\n  "))
		}
		if pl.Warning != "" {
			fmt.Println("\nWarning: " + pl.Warning)
		}
		for _, n := range pl.Notes {
			fmt.Println("\nNote: " + n)
		}
	}
	if *f.dryRun {
		fmt.Println("\n(dry run: nothing was changed)")
		return nil
	}
	if !*f.yes {
		fmt.Print("\nApply this plan? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	q.Revision = pl.Revision
	var res beszel.Result
	if err := c.post("/api/v1/beszel/apply", q, &res); err != nil {
		return err
	}
	if out.json {
		if wait && res.Job != nil {
			return waitJob(c, out, res.Job.ID)
		}
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if res.Job != nil {
		fmt.Printf("\nStarted job %d (%s). Follow it with: pkr job show %d\n", res.Job.ID, res.Job.Title, res.Job.ID)
		if wait {
			return waitJob(c, out, res.Job.ID)
		}
		return nil
	}
	if action == "remove" {
		fmt.Println("\nRemoved.")
	} else {
		fmt.Println("\nThe agent is starting; pkr beszel shows when it's connected.")
	}
	return nil
}
