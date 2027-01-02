package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"packrat/internal/config"
	"packrat/internal/snapshots"
)

type snapFlags struct {
	datasets, every, keep *string
	subvolumes            *string
}

func getSnapshots(c *client) (*snapshots.Overview, []byte, error) {
	var ov snapshots.Overview
	body, err := c.get("/api/v1/snapshots", &ov)
	return &ov, body, err
}

func lastText(r *snapshots.Run) string {
	if r == nil {
		return "-"
	}
	state := r.State
	if state == "canceled" && strings.HasPrefix(r.Result, "Skipped") {
		state = "skipped" // a restic plan's run after a failed rclone job (#215)
	}
	return r.Finished.Local().Format("2 Jan 15:04") + " · " + state
}

func cmdSnapshotList(c *client, out *printer) error {
	ov, body, err := getSnapshots(c)
	if err != nil || out.raw(body) {
		return err
	}
	if len(ov.Plans) == 0 {
		fmt.Println("No snapshot plans yet. Create one with: pkr snapshot create <name> --datasets POOL/DS --every hourly --keep hourly=24,daily=14")
	} else {
		rows := [][]string{{"PLAN", "DATASETS", "SCHEDULE", "KEEP", "SNAPSHOTS", "LAST RUN"}}
		for _, p := range ov.Plans {
			sched := p.Schedule
			switch {
			case !p.Enabled:
				sched += " (off)"
			case len(p.Waiting) > 0:
				sched += " (waiting)"
			}
			ds := strings.Join(append(append([]string{}, p.Datasets...), p.Subvolumes...), ", ")
			if p.Recursive {
				ds += " (+ inside)"
			}
			rows = append(rows, []string{p.Name, ds, sched, p.KeepText, strconv.Itoa(p.Count), lastText(p.Last)})
		}
		out.table(rows)
	}
	if len(ov.Schedules) > 0 {
		fmt.Println("\nSnapshot schedules of other tools:")
		rows := [][]string{}
		for _, s := range ov.Schedules {
			st := "active"
			switch {
			case s.By != "":
				st = "turned off by plan " + s.By
			case !s.Active:
				st = "off"
			}
			rows = append(rows, []string{"  " + s.What, s.Source, st})
		}
		out.table(rows)
	}
	if len(ov.Others) > 0 {
		fmt.Println("\nOther snapshots (not Packrat's), by name:")
		rows := [][]string{}
		for _, g := range ov.Others {
			rows = append(rows, []string{"  " + g.Prefix + "…", fmt.Sprintf("%d %s of %d %s", g.Count, plural(g.Count, "snapshot"), g.Datasets, plural(g.Datasets, "dataset")), "newest " + g.Newest.Local().Format("2 Jan 15:04")})
		}
		out.table(rows)
	}
	for _, p := range ov.Plans {
		if len(p.Waiting) > 0 {
			fmt.Fprintf(os.Stderr, "\nPlan %s waits until another tool's snapshots are turned off (pkr snapshot set %s --disable-old-schedule).\n", p.Name, p.Name)
		}
	}
	return nil
}

func cmdSnapshotShow(c *client, out *printer, name string) error {
	ov, _, err := getSnapshots(c)
	if err != nil {
		return err
	}
	for _, p := range ov.Plans {
		if p.Name != name {
			continue
		}
		if out.json {
			b, _ := json.MarshalIndent(p, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		next := "-"
		if p.Next != nil {
			next = p.Next.Local().Format("Mon 2 Jan 15:04")
		}
		out.table([][]string{{"Plan", p.Name}, {"Datasets", strings.Join(p.Datasets, ", ") + map[bool]string{true: " (and everything inside)"}[p.Recursive]}, {"Subvolumes", strings.Join(p.Subvolumes, ", ")},
			{"Schedule", p.Schedule + map[bool]string{false: " (off)"}[p.Enabled]}, {"Keep", p.KeepText}, {"Next run", next},
			{"Snapshots", p.Snapshots}, {"Last run", lastText(p.Last)}})
		if p.Last != nil && p.Last.Result != "" {
			fmt.Println("\n" + p.Last.Result)
		}
		if len(p.Recent) > 0 && len(p.Datasets)+len(p.Subvolumes) > 0 {
			fmt.Println("\nNewest snapshots of " + append(slices.Clone(p.Datasets), p.Subvolumes...)[0] + ":")
			for _, s := range p.Recent {
				fmt.Printf("  %s  %s\n", s.Created.Local().Format("2 Jan 15:04"), s.Name)
			}
		}
		for _, w := range p.Waiting {
			fmt.Fprintln(os.Stderr, "\nWaiting for: "+w.What+" ("+w.Source+") to be turned off")
		}
		return nil
	}
	return fmt.Errorf("no snapshot plan %s (pkr snapshot list shows them)", name)
}

func parseKeep(s string) (config.Keep, error) {
	var k config.Keep
	for _, part := range listOf(s) {
		key, val, _ := strings.Cut(part, "=")
		n, err := strconv.Atoi(val)
		if err != nil {
			return k, fmt.Errorf("--keep: %q is not KIND=NUMBER", part)
		}
		switch key {
		case "frequent", "last": // last: restic's own word
			k.Frequent = n
		case "hourly":
			k.Hourly = n
		case "daily":
			k.Daily = n
		case "weekly":
			k.Weekly = n
		case "monthly":
			k.Monthly = n
		case "yearly":
			k.Yearly = n
		default:
			return k, fmt.Errorf("--keep: %s isn't frequent, hourly, daily, weekly, monthly or yearly", key)
		}
	}
	return k, nil
}

func cmdSnapshotChange(c *client, out *printer, action, name string, f poolFlags, uf userFlags, mf maintFlags, df dsFlags, sf snapFlags) error {
	if name == "" {
		return fmt.Errorf("usage: pkr snapshot %s <name> …", action)
	}
	q := snapshots.Request{Action: action, DisableOld: *f.disableOld}
	q.Name = name
	if action == "set" {
		ov, _, err := getSnapshots(c)
		if err != nil {
			return err
		}
		found := false
		for _, p := range ov.Plans {
			if p.Name == name {
				q.SnapshotPlan, found = p.SnapshotPlan, true
			}
		}
		if !found {
			return fmt.Errorf("no snapshot plan %s", name)
		}
	}
	if action == "create" {
		q.Enabled, q.Every = true, "hourly"
	}
	if action != "delete" {
		if uf.set["datasets"] {
			q.Datasets = listOf(*sf.datasets)
		}
		if uf.set["subvolumes"] {
			q.Subvolumes = listOf(*sf.subvolumes)
		}
		if uf.set["every"] {
			q.Every = *sf.every
		}
		if uf.set["at"] {
			q.Time = *mf.at
		}
		if uf.set["recursive"] {
			q.Recursive = *df.recursive
		}
		if uf.set["keep"] {
			k, err := parseKeep(*sf.keep)
			if err != nil {
				return err
			}
			q.Keep = k
		}
		if *mf.off {
			q.Enabled = false
		}
		if *mf.on {
			q.Enabled = true
		}
	}
	var pl snapshots.Plan
	if err := c.post("/api/v1/snapshots/plan", q, &pl); err != nil {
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
	fmt.Printf("%s snapshot plan %s\n", map[string]string{"create": "Create", "set": "Change", "delete": "Delete"}[action], name)
	if len(pl.Commands) > 0 {
		fmt.Println("\nWhat Packrat will run:")
		for _, cmd := range pl.Commands {
			fmt.Println("  " + cmd)
		}
	}
	for _, fc := range pl.Files {
		fmt.Printf("\n~ %s", fc.Path)
		if fc.Backup != "" {
			fmt.Printf("   (backup: %s)", fc.Backup)
		}
		fmt.Println()
		for _, l := range fc.Diff {
			fmt.Println("  " + l)
		}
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
		fmt.Print("\nApply this plan? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	q.Revision = pl.Revision
	var res snapshots.Result
	if err := c.post("/api/v1/snapshots/apply", q, &res); err != nil {
		return err
	}
	unmute()
	if out.json {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
	} else {
		fmt.Println()
		for _, l := range res.Log {
			fmt.Println("  " + l)
		}
	}
	if !res.OK {
		return fmt.Errorf("failed: %s", res.Error)
	}
	if !out.json {
		fmt.Println("\nDone.")
	}
	return nil
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// cmdSnapshotRemove deletes ZFS snapshots someone picked: named ones, or a
// group of another tool's. Always a review, then the typed confirmation
// (the name of one snapshot; for several, how many), --yes or not.
func cmdSnapshotRemove(c *client, out *printer, names []string, group, dataset string, f poolFlags) error {
	if group == "" && len(names) == 0 {
		return fmt.Errorf("usage: pkr snapshot remove <dataset>@<snapshot>… | --group PREFIX [--dataset DS] (pkr snapshot list shows the groups)")
	}
	q := snapshots.RemoveRequest{Snapshots: names, Group: group, Dataset: dataset}
	var pl snapshots.RemovePlan
	if err := c.post("/api/v1/snapshots/remove/plan", q, &pl); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if err := jsonNeeds(out, *f.confirm == "", "add --confirm "+pl.Confirm+" (removing snapshots always wants it)"); err != nil {
		return err
	}
	unmute, err := jsonChange(out, *f.yes)
	if err != nil {
		return err
	}
	defer unmute()
	if pl.Count > 0 {
		fmt.Printf("Remove %s, at least %s freed\n\n", count(pl.Count, "snapshot"), size0(pl.Used))
	}
	if len(pl.Datasets) > 0 {
		rows := [][]string{{"DATASET", "SNAPSHOTS", "OLDEST", "NEWEST", "UNIQUE"}}
		for _, d := range pl.Datasets {
			rows = append(rows, []string{d.Name, strconv.Itoa(d.Count), d.Oldest.Local().Format("2 Jan 2006 15:04"), d.Newest.Local().Format("2 Jan 2006 15:04"), size0(d.Used)})
		}
		out.table(rows)
	}
	if len(pl.Kept) > 0 {
		fmt.Println("\nThese stay:")
		for _, k := range pl.Kept {
			fmt.Printf("  %s: %s\n", k.Name, k.Why)
		}
	}
	if len(pl.Commands) > 0 {
		fmt.Println("\nWhat Packrat will run:")
		for _, cmd := range pl.Commands {
			fmt.Println("  " + cmd)
		}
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
	if pl.Blocked != "" {
		return fmt.Errorf("%s", pl.Blocked)
	}
	what := "remove it"
	if pl.Count > 1 {
		what = "remove all " + pl.Confirm + " (the number of snapshots)"
	}
	if !typedName(pl.Confirm, *f.confirm, what) {
		return fmt.Errorf("nothing removed: what was given didn't match %s", pl.Confirm)
	}
	q.Confirm, q.Revision = pl.Confirm, pl.Revision
	var res snapshots.RemoveResult
	if err := c.post("/api/v1/snapshots/remove/apply", q, &res); err != nil {
		return err
	}
	unmute()
	if out.json {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
	} else {
		fmt.Println()
		for _, l := range res.Log {
			fmt.Println("  " + l)
		}
	}
	if !res.OK {
		return fmt.Errorf("%s", res.Error)
	}
	if !out.json {
		fmt.Printf("\nRemoved %s.\n", count(res.Removed, "snapshot"))
	}
	return nil
}

// size0 is a size that may be nothing: "0 B", not the "-" of an unknown one.
func size0(n int64) string {
	if n == 0 {
		return "0 B"
	}
	return bytes(n)
}
