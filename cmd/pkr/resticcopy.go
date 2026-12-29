package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"packrat/internal/restic"
)

// Second copies of a restic repository, and test restores (Phase 24).

// usersText says what uses a repository: its plans, and what it is a copy of.
func usersText(ov *restic.Overview, r restic.RepoView) string {
	l := append([]string{}, r.Plans...)
	for _, c := range ov.Copies {
		if c.To == r.Name {
			l = append(l, "copy of "+c.From)
		}
	}
	return strings.Join(l, ", ")
}

func testText(t restic.TestRun) string {
	switch {
	case t.State == "failed":
		return "failed, " + t.Result
	case t.State == "canceled":
		return "canceled"
	}
	return t.Result
}

func cmdResticCopies(c *client, out *printer) error {
	ov, _, err := getRestic(c, false)
	if err != nil {
		return err
	}
	if out.json {
		b, _ := json.MarshalIndent(ov.Copies, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if len(ov.Copies) == 0 {
		fmt.Println("No second copies yet. Add the other repository (pkr restic repo add offsite --repo … --match main), then: pkr restic copy create main-offsite --from main --to offsite --after-backups --keep daily=7,weekly=8,monthly=12")
		return nil
	}
	rows := [][]string{{"COPY", "FROM", "TO", "PLANS", "WHEN", "LAST RUN"}}
	for _, x := range ov.Copies {
		rows = append(rows, []string{x.Name, x.From, x.To, copiedText(x), x.Schedule + map[bool]string{false: " (off)"}[x.Enabled], lastText(x.Last)})
	}
	out.table(rows)
	return nil
}

func copiedText(x restic.CopyView) string {
	if len(x.Copied) == 0 {
		return "none any more"
	}
	t := strings.Join(x.Copied, ", ")
	if len(x.Plans) == 0 {
		t = "all (" + t + ")"
	}
	return t
}

func cmdResticCopyShow(c *client, out *printer, name string) error {
	ov, _, err := getRestic(c, false)
	if err != nil {
		return err
	}
	for _, x := range ov.Copies {
		if x.Name != name {
			continue
		}
		if out.json {
			b, _ := json.MarshalIndent(x, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		where := func(n string) string {
			for _, r := range ov.Repos {
				if r.Name == n {
					return n + " · " + r.Where
				}
			}
			return n
		}
		rows := [][]string{{"Copy", x.Name}, {"From", where(x.From)}, {"To", where(x.To)}, {"Plans", copiedText(x)}, {"When", x.Schedule + map[bool]string{false: " (off)"}[x.Enabled]}, {"Keep", x.KeepText}}
		if x.Next != nil {
			rows = append(rows, []string{"Next run", x.Next.Local().Format("Mon 2 Jan 15:04")})
		}
		out.table(append(rows, []string{"Last run", lastText(x.Last)}))
		if x.Last != nil && x.Last.Result != "" {
			fmt.Println("\n" + x.Last.Result)
		}
		return nil
	}
	return fmt.Errorf("no restic copy %s (pkr restic copy list shows them)", name)
}

func cmdResticCopyChange(c *client, out *printer, action, name, from, to string, f poolFlags, uf userFlags, mf maintFlags, snf snapFlags, rf resticFlags) error {
	if name == "" {
		return fmt.Errorf("usage: pkr restic copy %s <name> …", action)
	}
	q := restic.CopyRequest{Action: action}
	q.Name = name
	if action == "set" {
		ov, _, err := getRestic(c, false)
		if err != nil {
			return err
		}
		found := false
		for _, x := range ov.Copies {
			if x.Name == name {
				q.ResticCopy, found = x.ResticCopy, true
			}
		}
		if !found {
			return fmt.Errorf("no restic copy %s (pkr restic copy list shows them)", name)
		}
	}
	if action == "create" {
		q.Enabled, q.Every = true, "after"
	}
	if action != "delete" {
		if uf.set["from"] {
			q.From = from
		}
		if uf.set["to"] {
			q.To = to
		}
		if uf.set["plans"] {
			if q.Plans = listOf(*rf.plans); *rf.plans == "all" {
				q.Plans = nil
			}
		}
		if uf.set["every"] {
			if *rf.afterBackups {
				return fmt.Errorf("give --after-backups or --every, not both")
			}
			q.Every = *snf.every
		}
		if *rf.afterBackups {
			q.Every = "after"
		}
		if uf.set["at"] {
			if q.Time = *mf.at; !uf.set["every"] && q.Every != "daily" {
				return fmt.Errorf("--at goes with --every daily")
			}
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
	var pl restic.CopyPlan
	if err := c.post("/api/v1/restic/copies/plan", q, &pl); err != nil {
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
	switch action {
	case "delete":
		fmt.Printf("Stop the copy %s\n", name)
	default:
		fmt.Printf("%s the copy %s: %s to %s\n", map[string]string{"create": "Create", "set": "Change"}[action], name, q.From, q.To)
	}
	notes := pl.Notes
	if pl.Matched != nil && !*pl.Matched {
		notes = append(notes, q.To+" wasn’t made to match "+q.From+": the first copy can take up to twice the space of files it has already.")
	}
	if err := review(pl.Commands, notes, pl.Warnings, f); err != nil {
		if errors.Is(err, errDryRun) {
			return nil
		}
		return err
	}
	q.Revision = pl.Revision
	var res restic.CopyResult
	if err := c.post("/api/v1/restic/copies/apply", q, &res); err != nil {
		return err
	}
	unmute()
	return applied(out, res, res.OK, res.Error, res.Log, "")
}
