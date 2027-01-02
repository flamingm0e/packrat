package main

import (
	"encoding/json"
	"errors"
	"fmt"

	"packrat/internal/jobs"
	"packrat/internal/shares"
)

// cmdShareInside: pkr share check | apply-access | undo-access <name>.
func cmdShareInside(c *client, out *printer, action, name string, po poolFlags, mf maintFlags) error {
	if name == "" {
		return errors.New("usage: pkr share " + action + " <name>")
	}
	q := shares.InsideRequest{Name: name, Undo: action == "undo-access"}
	var pl shares.InsidePlan
	body, err := c.postRaw("/api/v1/shares/inside/plan", q, &pl)
	if err != nil {
		return err
	}
	only := action == "check" || *po.dryRun || pl.Nothing()
	if out.json {
		if only {
			fmt.Println(string(body))
			if pl.Problem != "" {
				return errors.New(pl.Problem)
			}
			return nil
		}
		if !*po.yes {
			return errors.New("--json needs --dry-run or --yes")
		}
	} else {
		fmt.Printf("%s (%s)\n\n", pl.Name, pl.Path)
		for _, l := range pl.Summary {
			fmt.Println("  " + l)
		}
		if !pl.Undo && !pl.Nothing() {
			fmt.Printf("\nAccess each gets:\n  folders  %s (and new files in them)\n  files    %s\n", pl.Folders, pl.Files)
		}
	}
	if pl.Problem != "" {
		return errors.New(pl.Problem)
	}
	if pl.Nothing() {
		return nil
	}
	if !out.json {
		if action == "check" {
			fmt.Println("\nTo give them the share's access: " + pl.Pkr)
			return nil
		}
		if err := review(pl.Commands, pl.Notes, pl.Warnings, po); err != nil {
			if errors.Is(err, errDryRun) {
				return nil
			}
			return err
		}
	}
	q.Revision = pl.Revision
	if pl.Found != nil {
		q.Of = pl.Found.Folders + pl.Found.Files
	}
	var j jobs.Job
	if err := c.post("/api/v1/shares/inside/apply", q, &j); err != nil {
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
