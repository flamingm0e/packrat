package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"packrat/internal/copies"
)

// Copies between linked systems (Phase 20): pkr systems copies |
// allow-copies | stop-copies | remove-copies, and
// hand-over | refuse-copies, on the NAS that stores them.

type copyFlags struct{ pool, limit, always, from *string }

func getCopies(c *client) (*copies.View, []byte, error) {
	var v copies.View
	body, err := c.get("/api/v1/copies", &v)
	return &v, body, err
}

func cmdCopies(c *client, out *printer, name string) error {
	v, body, err := getCopies(c)
	if err != nil {
		return err
	}
	if name == "" {
		if out.raw(body) {
			return nil
		}
		if len(v.Senders) == 0 {
			fmt.Println("No linked system stores copies here. Allow one with: sudo pkr systems allow-copies NAME --pool POOL --limit 12T")
			return nil
		}
		rows := [][]string{{"FROM", "DATASET", "STATE", "NEWEST", "USED", "LIMIT", "ALWAYS KEPT"}}
		for _, s := range v.Senders {
			lim := s.Limit
			if lim == "" {
				lim = "none"
			}
			rows = append(rows, []string{s.Name, s.Dataset, copyState(s), sysAgo(s.Newest), bytes(s.Used), lim, s.AlwaysKeepText})
		}
		out.table(rows)
		return nil
	}
	for _, s := range v.Senders {
		if s.Name != name {
			continue
		}
		if out.json {
			b, _ := json.MarshalIndent(s, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		lim := "no limit"
		if s.Limit != "" {
			lim = s.Limit
		}
		out.table([][]string{{"From", s.Name}, {"Dataset", s.Dataset}, {"State", copyState(s)}, {"Newest", sysAgo(s.Newest)}, {"Space", bytes(s.Used) + " of " + lim},
			{"Always kept", s.AlwaysKeepText}, {"Account", s.Account}})
		if s.Why != "" {
			fmt.Println("\n" + s.Why)
		}
		if s.Asks != nil {
			fmt.Println()
			out.table(asksRows(s))
			fmt.Printf("\nThe same NAS, reinstalled: pkr systems hand-over %s --from %s\nNot yours: pkr systems refuse-copies %s\n", name, s.Asks.From, name)
		}
		if len(s.Plans) > 0 {
			fmt.Println("\nIts plans:")
			rows := [][]string{{"  PLAN", "DATASETS", "SCHEDULE", "NEWEST HERE", "KEEP"}}
			for _, p := range s.Plans {
				rows = append(rows, []string{"  " + p.Name, strings.Join(p.Datasets, ", "), p.Schedule, sysAgo(p.Newest), p.KeepText})
			}
			out.table(rows)
			for _, p := range s.Plans {
				if p.Overdue {
					fmt.Println("\nOverdue: " + p.Detail)
				}
			}
		}
		if x := s.Settings; x != nil {
			if x.Copies == 0 {
				fmt.Printf("\nIts settings backup: daily at %s, nothing has arrived yet.\n", x.Time)
			} else {
				fmt.Printf("\nIts settings backup: %s, newest %s, %s. Encrypted by %s; all are kept until you remove them.\n", count(x.Copies, "copy"), sysAgo(x.Newest), bytes(x.Used), name)
			}
			if x.Overdue {
				fmt.Println("Overdue: " + x.Detail)
			}
		}
		if len(s.Datasets) > 0 {
			fmt.Println("\nDatasets here:")
			rows := [][]string{{"  DATASET", "NEWEST", "COPIES", "USED"}}
			for _, d := range s.Datasets {
				rows = append(rows, []string{"  " + d.Name, sysAgo(d.Newest), fmt.Sprint(d.Copies), bytes(d.Used)})
			}
			out.table(rows)
		}
		return nil
	}
	return fmt.Errorf("%s doesn't store copies here (pkr systems copies lists the ones that do)", name)
}

func copyState(s copies.Sender) string {
	if w := map[string]string{"ok": "ok", "waiting": "nothing arrived yet", "overdue": "overdue", "off": "not allowed now", "asks": "asks for its old copies", "unread": "can't be read"}[s.State]; w != "" {
		return w
	}
	return s.State
}

func cmdCopiesChange(c *client, out *printer, action, name string, f copyFlags, po poolFlags, set map[string]bool) error {
	if name == "" {
		return fmt.Errorf("usage: pkr systems allow-copies NAME --pool POOL [--limit 12T] [--always-keep daily=7] | stop-copies NAME | remove-copies NAME")
	}
	q := copies.Request{Action: action, Name: name}
	if action == "hand_over" {
		q.From = *f.from
	}
	if action == "allow" {
		// what isn't given stays as it is
		v, _, err := getCopies(c)
		if err != nil {
			return err
		}
		for _, s := range v.Senders {
			if s.Name == name {
				q.Pool, q.Limit, q.AlwaysKeep = s.Pool, s.Limit, &s.AlwaysKeep
			}
		}
		if set["pool"] {
			q.Pool = *f.pool
		}
		if set["limit"] {
			if q.Limit = strings.ToUpper(*f.limit); q.Limit == "NONE" {
				q.Limit = ""
			}
		}
		if set["always-keep"] {
			k, err := parseKeep(*f.always)
			if err != nil {
				return err
			}
			q.AlwaysKeep = &k
		}
		if q.Pool == "" {
			return fmt.Errorf("choose the pool the copies go to: --pool POOL")
		}
	}
	var pl copies.Plan
	if err := c.post("/api/v1/copies/plan", q, &pl); err != nil {
		return err
	}
	if out.json && *po.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if err := jsonNeeds(out, (action == "remove" || action == "remove_settings") && *po.confirm == "", "add --confirm "+name+" to remove its copies"); err != nil {
		return err
	}
	unmute, err := jsonChange(out, *po.yes)
	if err != nil {
		return err
	}
	defer unmute()
	fmt.Println(map[string]string{"allow": "Allow copies from ", "stop": "Stop taking copies from ", "remove": "Remove the copies of ", "remove_settings": "Remove the copies of the settings of ",
		"hand_over": "Hand over the copies here to ", "refuse": "Refuse the copies here to "}[action] + name)
	if action == "hand_over" {
		if err := showAsks(c, name); err != nil {
			return err
		}
	}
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
	if action == "hand_over" && q.From == "" {
		return fmt.Errorf("a name proves nothing: check that you reinstalled %s yourself, then say whose copies these were: --from %s", name, pl.From)
	}
	switch {
	case action == "remove" || action == "remove_settings":
		if q.Confirm = *po.confirm; q.Confirm == "" {
			fmt.Printf("\nType %s to delete %s here for good: ", name, map[bool]string{false: "its copies", true: "the copies of its settings"}[action == "remove_settings"])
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
	var res copies.Result
	if err := c.post("/api/v1/copies/apply", q, &res); err != nil {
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
		if action == "allow" {
			fmt.Printf("On %s, make a replication plan with --to-system %s, or back its settings up here: pkr settings backup --to-system %s.\n", name, c.selfName(), c.selfName())
		}
	}
	return nil
}

// showAsks prints what an admin compares before handing copies over.
func showAsks(c *client, name string) error {
	v, _, err := getCopies(c)
	if err != nil {
		return err
	}
	for _, s := range v.Senders {
		if s.Name == name && s.Asks != nil {
			fmt.Println()
			(&printer{}).table(asksRows(s))
		}
	}
	return nil
}

func asksRows(s copies.Sender) [][]string {
	day := func(t *time.Time) string {
		if t == nil {
			return "not noted"
		}
		return t.Local().Format("2 Jan 2006 15:04")
	}
	cert := func(f string) string {
		if f == "" {
			return "not known"
		}
		return f
	}
	a := s.Asks
	return [][]string{{"", "THE OLD " + strings.ToUpper(s.Name), "THE ONE THAT ASKS"}, {"Linked", day(a.Old.LinkedAt), day(a.Now.LinkedAt)}, {"Last seen", day(a.Old.LastSeen), day(a.Now.LastSeen)},
		{"From", orDash(a.Old.Addr), orDash(a.Now.Addr)}, {"Certificate", cert(a.Old.Certificate), cert(a.Now.Certificate)},
		{"Here", fmt.Sprintf("%s, %s", heldHere(s), bytes(s.Used)), "no copies yet"}}
}

// heldHere: "settings and 3 datasets".
func heldHere(s copies.Sender) string {
	n := count(len(s.Datasets), "dataset")
	if s.Settings != nil && s.Settings.Copies > 0 {
		return "settings and " + n
	}
	return n
}
