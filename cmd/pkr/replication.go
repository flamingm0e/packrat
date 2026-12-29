package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/replication"
)

func getReplication(c *client, fresh bool) (*replication.Overview, []byte, error) {
	var ov replication.Overview
	p := "/api/v1/replication"
	if fresh {
		p += "?fresh=1"
	}
	body, err := c.get(p, &ov)
	return &ov, body, err
}

func cmdReplList(c *client, out *printer) error {
	ov, body, err := getReplication(c, false)
	if err != nil || out.raw(body) {
		return err
	}
	if len(ov.Plans) == 0 {
		fmt.Println("No replication plans yet. Create one with: pkr replication create <name> --datasets tank/photos --to backup/vault01 --keep daily=30,monthly=12 (or --to-system NAME for a linked system; for Btrfs, --subvolumes shelf/photos --to /mnt/cold/vault01)")
		return nil
	}
	rows := [][]string{{"PLAN", "SENDS", "TARGET", "SCHEDULE", "COPIES THERE", "LAST RUN"}}
	for _, p := range ov.Plans {
		n := fmt.Sprint(len(p.Points))
		if len(p.Points) == 10 {
			n += "+"
		}
		if p.TargetError != "" {
			n = "? (" + p.TargetError + ")"
		} else if p.Reading {
			n += "? (the target hasn't answered yet: ask again in a moment)"
		}
		ds := strings.Join(p.Sources(), ", ")
		if p.Recursive {
			ds += " (and inside)"
		}
		rows = append(rows, []string{p.Name, ds, p.Where, p.Schedule + map[bool]string{false: " (off)"}[p.Enabled], n, lastText(p.Last)})
	}
	out.table(rows)
	return nil
}

func cmdReplShow(c *client, out *printer, name string) error {
	ov, _, err := getReplication(c, true)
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
		var arrive []string
		for _, d := range p.Sources() {
			arrive = append(arrive, d+" → "+replication.TargetOf(p.ReplicationPlan, d))
		}
		inside := "no"
		if p.Recursive {
			inside = "yes (zfs send -R)"
		}
		what := [][]string{{"Plan", p.Name}, {"Datasets", strings.Join(arrive, ", ")}, {"With datasets inside", inside}}
		if p.Btrfs() {
			what = [][]string{{"Plan", p.Name}, {"Subvolumes", strings.Join(arrive, ", ")}}
		}
		out.table(append(what, [][]string{{"Target", p.Where},
			{"Schedule", p.Schedule + map[bool]string{false: " (off)"}[p.Enabled]}, {"Keep there", p.KeepText}, {"Next run", next}, {"Last run", lastText(p.Last)}}...))
		if p.Last != nil && p.Last.Result != "" {
			fmt.Println("\n" + p.Last.Result)
		}
		if p.TargetError != "" {
			fmt.Fprintln(os.Stderr, "\nThe target can't be read: "+p.TargetError)
		} else if p.Reading {
			fmt.Fprintln(os.Stderr, "\nThe target hasn't answered yet: its restore points below are the ones read before, if any. Ask again in a moment.")
		}
		if len(p.Points) > 0 {
			fmt.Println("\nNewest copies on the target:")
			for _, s := range p.Points {
				fmt.Printf("  %s  %s\n", s.Created.Local().Format("2 Jan 15:04"), s.Name)
			}
		}
		return nil
	}
	return fmt.Errorf("no replication plan %s (pkr replication list shows them)", name)
}

func cmdReplChange(c *client, out *printer, action, name string, f poolFlags, uf userFlags, mf maintFlags, snf snapFlags, yf syncFlags, df dsFlags, to *string, toSystem string) error {
	if name == "" {
		return fmt.Errorf("usage: pkr replication %s <name> …", action)
	}
	q := replication.Request{Action: action, TrustKey: *yf.trust}
	q.Name = name
	if action == "set" {
		ov, _, err := getReplication(c, false)
		if err != nil {
			return err
		}
		found := false
		for _, p := range ov.Plans {
			if p.Name == name {
				q.ReplicationPlan, found = p.ReplicationPlan, true
			}
		}
		if !found {
			return fmt.Errorf("no replication plan %s", name)
		}
	}
	if action == "create" {
		q.Enabled, q.Every, q.Time = true, "daily", "02:00"
	}
	if action != "delete" {
		if uf.set["datasets"] {
			q.Datasets = listOf(*snf.datasets)
		}
		if uf.set["subvolumes"] {
			q.Subvolumes = listOf(*snf.subvolumes)
		}
		if uf.set["recursive"] {
			q.Recursive = *df.recursive
		}
		if uf.set["to"] && uf.set["to-system"] {
			return fmt.Errorf("give --to or --to-system, not both")
		}
		if uf.set["to-system"] {
			q.Target = config.ReplTarget{Kind: "linked", System: toSystem}
		}
		if uf.set["to"] {
			t, err := replication.ParseTarget(*to, *yf.port)
			if err != nil {
				return err
			}
			q.Target = t
		} else if uf.set["port"] && q.Target.Kind == "ssh" {
			q.Target.Port = *yf.port
		}
		if uf.set["every"] {
			q.Every = *snf.every
		}
		if uf.set["at"] {
			q.Time = *mf.at
		}
		if uf.set["keep"] {
			k, err := parseKeep(*snf.keep)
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
	if action != "delete" && q.Btrfs() {
		// the review says how much the first run sends, once it's measured
		for i := 0; i < 10; i++ {
			var s replication.Sizes
			if _, err := c.get("/api/v1/replication/sizes", &s); err != nil || !s.Measuring {
				break
			}
			if !slices.ContainsFunc(q.Subvolumes, func(x string) bool { _, ok := s.Bytes[x]; return !ok }) {
				break
			}
			time.Sleep(time.Second)
		}
	}
	var pl replication.Plan
	if err := c.post("/api/v1/replication/plan", q, &pl); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if err := jsonNeeds(out, len(pl.HostKeys) > 0 && q.TrustKey == "", q.Target.Host+" isn't trusted yet: see its keys with --dry-run, check one, and add --trust SHA256:…"); err != nil {
		return err
	}
	unmute, err := jsonChange(out, *f.yes)
	if err != nil {
		return err
	}
	defer unmute()
	show := func(pl replication.Plan) {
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
	}
	fmt.Printf("%s replication plan %s\n", map[string]string{"create": "Create", "set": "Change", "delete": "Delete"}[action], name)
	show(pl)
	if len(pl.HostKeys) > 0 {
		fmt.Printf("\n%s's host keys:\n", q.Target.Host)
		for _, k := range pl.HostKeys {
			fmt.Printf("  %-8s %s\n", k.Type, k.Fingerprint)
		}
	}
	if *f.dryRun {
		fmt.Println("\n(dry run: nothing was changed)")
		return nil
	}
	if len(pl.HostKeys) > 0 && q.TrustKey == "" {
		fmt.Printf("\nDoes %s's key match what that machine shows? Type its fingerprint's first 8 characters after SHA256: to trust it: ", q.Target.Host)
		a := strings.TrimSpace(readLine())
		for _, k := range pl.HostKeys {
			if len(a) >= 8 && strings.HasPrefix(strings.TrimPrefix(k.Fingerprint, "SHA256:"), a) {
				q.TrustKey = k.Fingerprint
			}
		}
		if q.TrustKey == "" {
			return fmt.Errorf("not trusted: nothing changed")
		}
		// the plan with the key trusted is what's applied
		if err := c.post("/api/v1/replication/plan", q, &pl); err != nil {
			return err
		}
	} else if !*f.yes {
		fmt.Print("\nApply this plan? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	q.Revision = pl.Revision
	var res replication.Result
	if err := c.post("/api/v1/replication/apply", q, &res); err != nil {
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
	if q.Target.Kind == "ssh" && action != "delete" && !out.json {
		if ov, _, err := getReplication(c, false); err == nil && ov.Key != "" {
			fmt.Printf("\nAdd Packrat's key to ~%s/.ssh/authorized_keys on %s if it isn't there yet:\n  %s\n", q.Target.User, q.Target.Host, ov.Key)
		}
	}
	if !out.json {
		fmt.Println("\nDone.")
	}
	return nil
}
