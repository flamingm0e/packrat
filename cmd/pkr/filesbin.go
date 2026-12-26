package main

// pkr files bin: a share's recycle bin (owner, 2026-12-19): list what each
// delete put there, restore it, delete it for good, or empty the bin.

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"packrat/internal/api"
	"packrat/internal/files"
)

const binUsage = "usage: pkr files bin SHARE · pkr files bin restore|rm SHARE ID… · pkr files bin empty SHARE [--user NAME] [--older DAYS] [--dry-run] [--yes]"

func cmdFilesBin(c *client, out *printer, args []string, user string, older int, dryRun, yes bool) error {
	sub, rest := "", args
	switch at(args, 0) {
	case "list", "ls", "restore", "rm", "delete", "empty":
		sub, rest = args[0], args[1:]
	}
	place := strings.TrimSuffix(at(rest, 0), ":")
	if place == "" || strings.Contains(place, ":") && !strings.HasPrefix(place, "remote:") {
		return fmt.Errorf("%s", binUsage)
	}
	if older < 0 {
		older = 0
	}
	switch sub {
	case "", "list", "ls":
		return binShow(c, out, place, user, older)
	case "restore", "rm", "delete":
		ids := rest[1:]
		if len(ids) == 0 {
			return fmt.Errorf("which deletes? give their IDs (pkr files bin %s)", place)
		}
		var res api.FilesBinResult
		ep := map[string]string{"restore": "restore", "rm": "delete", "delete": "delete"}[sub]
		if err := c.post("/api/v1/files/bin/"+ep, api.FilesBinChange{Place: place, IDs: ids}, &res); err != nil {
			return err
		}
		if out.json {
			return printJSON(res)
		}
		if ep == "delete" {
			fmt.Printf("Deleted %s from %s's recycle bin for good\n", count(res.Done, "delete"), place)
			return nil
		}
		switch res.Done {
		case 0:
			fmt.Println("Restored nothing")
		default:
			fmt.Printf("Restored %s to where %s\n", count(res.Done, "item"), map[bool]string{true: "it was", false: "they were"}[res.Done == 1])
		}
		if len(res.Left) > 0 {
			fmt.Printf("Left in the bin, as something has their place now (%d):\n", len(res.Left))
			for _, l := range res.Left {
				fmt.Println("  " + l)
			}
		}
		return nil
	case "empty":
		var v api.FilesBin
		if _, err := c.get("/api/v1/files/bin?"+q("place", place, "user", user, "older_days", olderArg(older)), &v); err != nil {
			return err
		}
		if len(v.Deletes) == 0 {
			if out.json {
				return printJSON(api.FilesBinResult{})
			}
			fmt.Println("Nothing to empty: " + binWhat(place, user, older) + " is empty.")
			return nil
		}
		if !out.json || dryRun {
			fmt.Printf("To delete for good from %s (%s):\n", binWhat(place, user, older), count(len(v.Deletes), "delete"))
			binTable(out, v.Deletes)
		}
		if dryRun {
			fmt.Println("\n(dry run: nothing was changed)")
			return nil
		}
		if !yes {
			fmt.Print("\nThis can't be undone. Empty it? [y/N] ")
			if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
				return errNotConfirmed
			}
		}
		var res api.FilesBinResult
		if err := c.post("/api/v1/files/bin/empty", api.FilesBinChange{Place: place, User: user, OlderDays: older}, &res); err != nil {
			return err
		}
		if out.json {
			return printJSON(res)
		}
		fmt.Printf("Deleted %s for good\n", count(res.Done, "delete"))
		return nil
	}
	return fmt.Errorf("%s", binUsage)
}

func olderArg(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// binWhat says which bin: the share's, someone's in it, the older part.
func binWhat(place, user string, older int) string {
	s := place + "'s recycle bin"
	if user != "" {
		s = user + "'s part of " + s
	}
	if older > 0 {
		s += fmt.Sprintf(" (deletes older than %s)", count(older, "day"))
	}
	return s
}

func binShow(c *client, out *printer, place, user string, older int) error {
	var v api.FilesBin
	body, err := c.get("/api/v1/files/bin?"+q("place", place, "user", user, "older_days", olderArg(older)), &v)
	if err != nil || out.raw(body) {
		return err
	}
	if len(v.Deletes) == 0 {
		fmt.Println(binWhat(place, user, older) + " is empty.")
		return nil
	}
	binTable(out, v.Deletes)
	fmt.Printf("\nKept %d days after the delete. Restore: pkr files bin restore %s ID · delete for good: pkr files bin rm %s ID\n", v.Days, place, place)
	return nil
}

func binTable(out *printer, ds []files.BinDelete) {
	rows := [][]string{{"DELETED", "BY", "WHAT", "EMPTIED", "ID"}}
	for _, d := range ds {
		what := strings.Join(d.Items, ", ")
		if len(d.Items) > 2 {
			what = strings.Join(d.Items[:2], ", ") + fmt.Sprintf(" +%d more", len(d.Items)-2+d.More)
		} else if d.More > 0 {
			what += fmt.Sprintf(" +%d more", d.More)
		}
		left := time.Until(d.Expires)
		in := "in " + count(int(left.Hours()/24)+1, "day")
		if left < 24*time.Hour {
			in = "within a day"
		}
		rows = append(rows, []string{d.Deleted.Local().Format("2 Jan 2006 15:04"), d.User, what, in, d.ID})
	}
	out.table(rows)
}
