package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"packrat/internal/jobs"
	"packrat/internal/replication"
)

// Bringing copies back from a linked system (Phase 20): pkr replication
// copies | bring-back, on the NAS that sent them.

func cmdHeld(c *client, out *printer, system string) error {
	var v replication.HeldView
	body, err := c.get("/api/v1/replication/held", &v)
	if err != nil {
		return err
	}
	if system == "" && out.raw(body) {
		return nil
	}
	found := false
	for i, s := range v.Systems {
		if system != "" && s.System != system {
			continue
		}
		found = true
		if out.json {
			b, _ := json.MarshalIndent(s, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		if i > 0 && system == "" {
			fmt.Println()
		}
		switch {
		case !s.OK:
			fmt.Println(s.System + ": " + strings.TrimPrefix(s.Reason, s.System+": "))
			continue
		case len(s.Datasets) == 0:
			fmt.Printf("%s has no copies from this NAS yet.\n", s.System)
			continue
		}
		fmt.Printf("On %s:\n", s.System)
		if system == "" {
			rows := [][]string{{"  DATASET", "SENT AS", "PLAN HERE", "COPIES", "NEWEST", "SIZE"}}
			for _, d := range s.Datasets {
				rows = append(rows, []string{"  " + d.Name, orDash(d.Source), orDash(d.Plan), fmt.Sprint(len(d.Copies)), d.Copies[0].Created.Local().Format("2 Jan 15:04"), bytes(d.Copies[0].Size)})
			}
			out.table(rows)
			continue
		}
		for _, d := range s.Datasets {
			enc := ""
			if d.Encrypted {
				enc = " (encrypted)"
			}
			fmt.Printf("\n  %s%s\n", d.Name, enc)
			rows := [][]string{}
			for _, x := range d.Copies {
				rows = append(rows, []string{"    " + x.Created.Local().Format("2 Jan 2006 15:04"), bytes(x.Size), x.Name})
			}
			out.table(rows)
		}
	}
	if system != "" && !found {
		return fmt.Errorf("%s isn't a linked system that stores this NAS's copies", system)
	}
	if !found && !out.json {
		fmt.Println("No linked system stores this NAS's copies.")
	}
	return nil
}

func cmdBringBack(c *client, out *printer, q replication.BackRequest, f poolFlags, mf maintFlags) error {
	if (q.Plan == "") == (q.System == "") {
		return fmt.Errorf("usage: pkr replication bring-back PLAN [--dataset POOL/DS] [--snapshot SNAPSHOT] [--as POOL/NEW], or --from SYSTEM --dataset NAME (pkr replication copies lists them)")
	}
	var pl replication.BackPlan
	if err := c.post("/api/v1/replication/bring-back/plan", q, &pl); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	unmute, err := jsonChange(out, *f.yes)
	if err != nil {
		return err
	}
	defer unmute()
	fmt.Printf("Bring back %s from %s\n\n", pl.Dataset, pl.System)
	newest := ""
	if pl.Newest {
		newest = " (newest)"
	}
	send := bytes(pl.Size)
	if pl.Seconds > 0 {
		send += "; " + aboutTime(pl.Seconds) + " at the last run's speed"
	}
	out.table([][]string{{"Copy", pl.Created.Local().Format("2 Jan 2006 15:04") + newest}, {"New dataset", pl.As}, {"To send", send}, {"Free there", bytes(pl.Free)},
		{"Not brought back", "Older copies: they stay on " + pl.System}})
	fmt.Println("\nWhat Packrat will run:")
	for _, x := range pl.Commands {
		fmt.Println("  " + x)
	}
	for _, n := range pl.Notes {
		fmt.Println("\nNote: " + n)
	}
	for _, w := range pl.Warnings {
		fmt.Fprintln(os.Stderr, "\nWarning: "+w)
	}
	if *f.dryRun {
		fmt.Println("\n(dry run: nothing was started)")
		return nil
	}
	if !*f.yes {
		fmt.Print("\nBring it back? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	// what was shown is what's applied
	q.Copy, q.As, q.Revision = pl.Copy, pl.As, pl.Revision
	var res struct {
		Job jobs.Job `json:"job"`
	}
	if err := c.post("/api/v1/replication/bring-back/apply", q, &res); err != nil {
		return err
	}
	unmute()
	if out.json && !*mf.wait {
		b, _ := json.MarshalIndent(res.Job, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if !out.json {
		fmt.Printf("\nStarted job %d. Follow it with: pkr job show %d\n", res.Job.ID, res.Job.ID)
	}
	if *mf.wait {
		return waitJob(c, out, res.Job.ID)
	}
	return nil
}

// aboutTime words an estimate, no finer than minutes.
func aboutTime(sec int64) string {
	m := (sec + 30) / 60
	switch {
	case m < 1:
		return "under a minute"
	case m < 60:
		return fmt.Sprintf("about %d min", m)
	}
	return fmt.Sprintf("about %d h %d min", m/60, m%60)
}
