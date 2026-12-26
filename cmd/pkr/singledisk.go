package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"packrat/internal/manage"
)

// pkr disk mount|format|unmount: a single disk (Phase 10).

func cmdSingleDisk(c *client, out *printer, action string, args []string, f poolFlags, name string, once bool, partition string) error {
	o := manage.Options{Action: action + "-disk", Mount: *f.mount, ReadOnly: *f.readOnly, Persist: !once, Partition: partition, FS: *f.fsType, Pool: name}
	target := at(args, 2)
	switch action {
	case "mount", "format":
		if target == "" || (action == "format" && name == "") {
			return fmt.Errorf("usage: pkr disk mount <disk> [--mount DIR] [--read-only] [--once] [--partition P]\n       pkr disk format <disk> --name NAME [--fs xfs|ext4|exfat] [--mount DIR] [--wipe SERIAL]")
		}
		o.Disks = []string{target}
		if w := strings.TrimSpace(*f.wipe); w != "" {
			if _, v, ok := strings.Cut(w, "="); ok {
				w = v // DISK=SERIAL, as pool create takes it
			}
			o.Wipe = map[string]string{target: strings.TrimSpace(w)}
		}
	case "unmount":
		if target == "" {
			return fmt.Errorf("usage: pkr disk unmount <mount point>")
		}
		o.Pool = target
	}
	var pl manage.Plan
	if err := c.post("/api/v1/singledisk/plan", o, &pl); err != nil {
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
	o.Revision = pl.Revision
	if !out.json {
		fmt.Printf("%s %s\n\nWhat Packrat will run:\n", map[string]string{"mount": "Mount", "format": "Format and mount", "unmount": "Unmount"}[action], pl.Name)
		for _, l := range strings.Split(pl.Text, "\n") {
			fmt.Println("  " + l)
		}
		for _, n := range pl.Notes {
			fmt.Println("\nNote: " + n)
		}
		for _, w := range pl.Warnings {
			fmt.Fprintln(os.Stderr, "\nWarning: "+w)
		}
		if *f.dryRun {
			fmt.Println("\n(dry run: nothing was changed)")
			return nil
		}
		if !*f.yes {
			if action == "format" {
				fmt.Printf("\nThis erases %s. Type %s to format it: ", target, name)
				if strings.TrimSpace(readLine()) != name {
					return errNotConfirmed
				}
			} else {
				fmt.Print("\nApply this plan? [y/N] ")
				if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
					return errNotConfirmed
				}
			}
		}
	}
	var res manage.Result
	if err := c.post("/api/v1/singledisk/apply", o, &res); err != nil {
		return err
	}
	if out.json {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
	} else {
		fmt.Println()
		for _, l := range res.Log {
			mark := "ok  "
			if l.Error != "" {
				mark = "FAIL"
			}
			fmt.Printf("  %s %s\n", mark, l.Op)
			if l.Error != "" {
				fmt.Printf("       %s\n", l.Error)
			}
		}
		if res.Summary != "" {
			fmt.Println("\n" + res.Summary)
		}
	}
	if !res.OK {
		os.Exit(1)
	}
	return nil
}
