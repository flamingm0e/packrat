package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"packrat/internal/computers"
)

// The restic server other computers back up to (Phase 24, part 2):
// pkr computers [NAME] | on | off | add | set | login | remove | certificate.

type computerFlags struct {
	pool, dataset, host, cert, space, overdue, out *string
	port                                           *int
}

func getComputers(c *client) (*computers.View, []byte, error) {
	var v computers.View
	body, err := c.get("/api/v1/computers", &v)
	return &v, body, err
}

func computerState(s string) string {
	if w := map[string]string{"ok": "ok", "waiting": "no backup yet", "overdue": "overdue", "full": "almost full", "off": "server off", "unread": "can't be read"}[s]; w != "" {
		return w
	}
	return s
}

func overdueText(days int) string {
	switch days {
	case 0:
		return "never warns"
	case 1:
		return "warns after 1 day"
	}
	return fmt.Sprintf("warns after %d days", days)
}

func cmdComputers(c *client, out *printer, name string) error {
	v, body, err := getComputers(c)
	if err != nil {
		return err
	}
	if name == "" {
		if out.raw(body) {
			return nil
		}
		if !v.On && len(v.Computers) == 0 {
			fmt.Println("No other computer backs up here. Turn the restic server on with: sudo pkr computers on --pool POOL")
			return nil
		}
		state := "off"
		if v.On {
			state = "on, " + v.Address
		}
		rows := [][]string{{"Server", state}, {"Dataset", v.Dataset + ", " + bytes(v.Used) + " used"}}
		if v.On {
			rows = append(rows, []string{"Reached from", orDash(v.From)})
			if v.Certificate != "" {
				rows = append(rows, []string{"Certificate", "its own (pkr computers certificate > " + v.Certificate + ")"})
			} else {
				rows = append(rows, []string{"Certificate", "the reverse proxy's, for " + v.ProxyCert})
			}
		}
		out.table(rows)
		if v.Problem != "" {
			fmt.Println("\n" + v.Problem)
		}
		fmt.Println()
		if len(v.Computers) == 0 {
			fmt.Println("No computers yet. Add one with: sudo pkr computers add NAME --space 500G")
			return nil
		}
		rows = [][]string{{"COMPUTER", "STATE", "NEWEST BACKUP", "SNAPSHOTS", "USED", "SPACE"}}
		for _, x := range v.Computers {
			rows = append(rows, []string{x.Name, computerState(x.State), sysAgo(x.Newest), fmt.Sprint(x.Snapshots), bytes(x.Used), x.Space})
		}
		out.table(rows)
		return nil
	}
	for _, x := range v.Computers {
		if x.Name != name {
			continue
		}
		if out.json {
			b, _ := json.MarshalIndent(x, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		out.table([][]string{{"Computer", x.Name}, {"State", computerState(x.State)}, {"Newest", sysAgo(x.Newest)}, {"Snapshots", fmt.Sprintf("%d, all kept", x.Snapshots)},
			{"Space", bytes(x.Used) + " of " + bytes(x.Limit)}, {"Last seen", sysAgo(x.Seen)}, {"Overdue", overdueText(x.Overdue)}, {"Address", x.Address}, {"Dataset", x.Dataset},
			{"Can", "add backups and restore its own; not delete, and not see other computers'"}})
		if x.Detail != "" {
			fmt.Println("\n" + x.Detail)
		}
		return nil
	}
	return fmt.Errorf("no computer %q backs up here (pkr computers lists them)", name)
}

// parseOverdue reads --overdue: 3d, 3 or never.
func parseOverdue(s string) (int, error) {
	if s == "never" {
		return 0, nil
	}
	n, err := strconv.Atoi(strings.TrimSuffix(strings.ToLower(s), "d"))
	if err != nil || n < 0 {
		return 0, fmt.Errorf("--overdue: days, like 3d, or never")
	}
	return n, nil
}

func cmdComputersChange(c *client, out *printer, action, name string, f computerFlags, po poolFlags, set map[string]bool) error {
	q := computers.Request{Action: action, Name: name}
	switch action {
	case "on":
		q.Pool, q.Dataset, q.Port, q.Host, q.Cert = *f.pool, *f.dataset, *f.port, *f.host, *f.cert
		if p, n, ok := strings.Cut(q.Dataset, "/"); ok { // POOL/NAME, as elsewhere
			if q.Pool == "" {
				q.Pool = p
			}
			if q.Pool != p {
				return fmt.Errorf("--dataset %s isn't in the pool %s", q.Dataset, q.Pool)
			}
			q.Dataset = n
		}
	case "off":
	default:
		if name == "" {
			return fmt.Errorf("usage: pkr computers %s NAME%s", action, map[string]string{"add": " --space 500G [--overdue 3d|never]", "set": " [--space 1T] [--overdue 7d|never]"}[action])
		}
		if set["space"] {
			q.Space = *f.space
		}
		if set["overdue"] {
			n, err := parseOverdue(*f.overdue)
			if err != nil {
				return err
			}
			q.Overdue = &n
		}
	}
	var pl computers.Plan
	if err := c.post("/api/v1/computers/plan", q, &pl); err != nil {
		return err
	}
	if out.json && *po.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if err := jsonNeeds(out, action == "remove" && *po.confirm == "", "add --confirm "+name+" to remove it and its backups"); err != nil {
		return err
	}
	unmute, err := jsonChange(out, *po.yes)
	if err != nil {
		return err
	}
	defer unmute()
	fmt.Println(map[string]string{"on": "Let other computers back up to " + pl.Dataset + ", at " + pl.Address, "off": "Turn the restic server for other computers off", "add": "Let " + name + " back up here",
		"set": "Change " + name, "login": "Make a new login for " + name, "remove": "Remove " + name + " and its backups"}[action])
	if len(pl.Commands) > 0 {
		fmt.Println("\nWhat Packrat will change here:")
		for _, x := range pl.Commands {
			fmt.Println("  " + x)
		}
	}
	for _, n := range pl.Notes {
		fmt.Println("\nNote: " + n)
	}
	for _, w := range pl.Warnings {
		fmt.Fprintln(os.Stderr, "\nWarning: "+w)
	}
	if *po.dryRun {
		fmt.Println("\n(dry run: nothing was changed)")
		return nil
	}
	switch {
	case action == "remove":
		if q.Confirm = *po.confirm; q.Confirm == "" {
			fmt.Printf("\nType %s to delete its backups here for good: ", name)
			q.Confirm = strings.TrimSpace(readLine())
		}
		if q.Confirm != name {
			return errNotConfirmed
		}
	case !*po.yes:
		fmt.Print("\nApply this? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	q.Revision = pl.Revision
	var res computers.Result
	if err := c.post("/api/v1/computers/apply", q, &res); err != nil {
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
	if out.json {
		return nil
	}
	fmt.Println("\nDone.")
	if l := res.Login; l != nil {
		fmt.Printf("\nThe login is shown only this once. On %s, with restic installed", l.Name)
		if l.Certificate != "" {
			fmt.Printf(", and this NAS's certificate saved as %s (pkr computers certificate > %s)", l.Certificate, l.Certificate)
		}
		fmt.Println(":")
		fmt.Println()
		for _, x := range l.Commands {
			fmt.Println("  " + x)
		}
		fmt.Println("\ninit asks for a second password. That one encrypts the backups: write it down somewhere other than " + l.Name + ".")
	} else if action == "on" && pl.Address != "" {
		fmt.Println("Add a computer with: sudo pkr computers add NAME --space 500G")
	}
	return nil
}

func cmdComputersCertificate(c *client, file string) error {
	b, err := c.get("/api/v1/computers/certificate", nil)
	if err != nil {
		return err
	}
	if file == "" {
		_, err = os.Stdout.Write(b)
		return err
	}
	if err := os.WriteFile(file, b, 0o644); err != nil { //nolint:gosec // a certificate isn't a secret
		return err
	}
	fmt.Println("Saved " + file)
	return nil
}
