package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"

	"packrat/internal/quotas"
)

// pkr user quota and pkr share space: per-user limits on ZFS shares
// (Phase 10).

func limitText(used, limit int64) string {
	if limit <= 0 {
		return "no limit"
	}
	return fmt.Sprintf("%s (%d%%)", bytes(limit), used*100/limit)
}

func cmdUserQuota(c *client, out *printer, args []string, f poolFlags) error {
	user, share, size := at(args, 2), at(args, 3), at(args, 4)
	if user == "" || (share != "" && size == "") {
		return fmt.Errorf("usage: pkr user quota <user> [<share> <size like 200G | none>]")
	}
	if share == "" {
		var us []quotas.Use
		body, err := c.get("/api/v1/accounts/"+url.PathEscape(user)+"/quotas", &us)
		if err != nil || out.raw(body) {
			return err
		}
		rows := [][]string{{"SHARE", "ON", "USED", "LIMIT"}}
		var why []string
		for _, u := range us {
			if u.Why != "" {
				rows = append(rows, []string{u.Share, u.FSType, "-", "can't have one"})
				why = append(why, u.Share+": "+u.Why)
				continue
			}
			rows = append(rows, []string{u.Share, u.Dataset, bytes(u.Used), limitText(u.Used, u.Limit)})
		}
		out.table(rows)
		for _, w := range why {
			fmt.Println("\n" + w)
		}
		return nil
	}
	q := quotas.Request{User: user, Limits: map[string]string{share: size}}
	var pl quotas.Plan
	if err := c.post("/api/v1/quotas/plan", q, &pl); err != nil {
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
		fmt.Println("What Packrat will run:")
		for _, cmd := range pl.Commands {
			fmt.Println("  " + cmd)
		}
		for _, n := range pl.Notes {
			fmt.Println("\nNote: " + n)
		}
		for _, w := range pl.Warnings {
			fmt.Fprintln(os.Stderr, "\nWarning: "+w)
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
	if err := c.post("/api/v1/quotas/apply", q, nil); err != nil {
		return err
	}
	if out.json {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	fmt.Println("\nDone.")
	return nil
}

func cmdShareSpace(c *client, out *printer, name string) error {
	if name == "" {
		return fmt.Errorf("usage: pkr share space <share>")
	}
	var sp quotas.Share
	body, err := c.get("/api/v1/shares/"+url.PathEscape(name)+"/space", &sp)
	if err != nil || out.raw(body) {
		return err
	}
	if sp.Why != "" {
		fmt.Println(name + ": " + sp.Why)
		return nil
	}
	rows := [][]string{{"USER", "USED", "LIMIT"}}
	for _, u := range sp.Users {
		rows = append(rows, []string{u.User, bytes(u.Used), limitText(u.Used, u.Limit)})
	}
	out.table(rows)
	fmt.Printf("\nOther accounts (apps, root): %s · dataset %s\n", bytes(sp.Others), sp.Dataset)
	return nil
}
