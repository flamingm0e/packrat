package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"packrat/internal/coverage"
)

// cmdCoverage is pkr backup coverage: the 3-2-1 check (Phase 18 part 4).
func cmdCoverage(c *client, out *printer, args []string) error {
	const usage = "usage: pkr backup coverage [show NAME | needed NAME yes|no | offsite DESTINATION yes|no]"
	var v coverage.View
	sub := at(args, 0)
	path := "/api/v1/backup/coverage"
	if sub == "" {
		path += "?sizes=1"
	}
	body, err := c.get(path, &v)
	if err != nil {
		return err
	}
	switch sub {
	case "":
		if out.raw(body) {
			return nil
		}
		coverageList(out, v)
		return nil
	case "show":
		i, err := coverageItem(v, at(args, 1))
		if err != nil {
			return err
		}
		if out.json {
			b, err := json.MarshalIndent(i, "", "  ")
			fmt.Println(string(b))
			return err
		}
		coverageShow(i)
		return nil
	case "needed", "offsite":
		on, ok := map[string]bool{"yes": true, "on": true, "no": false, "off": false}[at(args, 2)]
		if !ok || len(args) != 3 {
			return fmt.Errorf("%s", usage)
		}
		q, said := coverage.Mark{}, ""
		if sub == "needed" {
			i, err := coverageItem(v, args[1])
			if err != nil {
				return err
			}
			q.Item, q.Needed = i.ID, &on
			said = i.Name + map[bool]string{true: " counts again.", false: " is marked as not needed: it doesn't count."}[on]
		} else {
			d, err := coverageDest(v, args[1])
			if err != nil {
				return err
			}
			q.Destination, q.Offsite = d.ID, &on
			said = d.Name + map[bool]string{true: " is offsite.", false: " isn't offsite."}[on]
		}
		if err := c.post("/api/v1/backup/coverage", q, &v); err != nil {
			return err
		}
		out.say(fmt.Sprintf("%s Now: %s.", said, strings.ToLower(v.Title[:1])+v.Title[1:]), false)
		return nil
	}
	return fmt.Errorf("%s", usage)
}

// coverageItem finds an item by its name, or by kind:name when two share one.
func coverageItem(v coverage.View, name string) (coverage.Item, error) {
	var hit []coverage.Item
	var ids []string
	for _, i := range v.Items {
		if i.ID == name {
			return i, nil
		}
		if i.Name == name {
			hit, ids = append(hit, i), append(ids, i.ID)
		}
	}
	switch len(hit) {
	case 1:
		return hit[0], nil
	case 0:
		return coverage.Item{}, fmt.Errorf("there is no share, stack or dataset %q in the list (pkr backup coverage)", name)
	}
	return coverage.Item{}, fmt.Errorf("%s is more than one: say which, %s", name, strings.Join(ids, " or "))
}

func coverageDest(v coverage.View, name string) (coverage.Dest, error) {
	var hit []coverage.Dest
	var ids []string
	for _, d := range v.Destinations {
		if d.ID == name {
			return d, nil
		}
		if d.Name == name {
			hit, ids = append(hit, d), append(ids, d.ID)
		}
	}
	switch len(hit) {
	case 1:
		return hit[0], nil
	case 0:
		return coverage.Dest{}, fmt.Errorf("no plan or job copies to %q (pkr backup coverage lists the destinations)", name)
	}
	return coverage.Dest{}, fmt.Errorf("%s is more than one: say which, %s", name, strings.Join(ids, " or "))
}

func coverageList(out *printer, v coverage.View) {
	fmt.Println(v.Title + "\n" + v.Detail + "\n")
	rows := [][]string{{"NAME", "KIND", "SIZE", "COPIES", "HOW"}}
	for _, i := range v.Items {
		sz := "-"
		if i.Bytes != nil {
			sz = size0(*i.Bytes)
			if i.Partial {
				sz = "over " + sz
			}
		}
		rows = append(rows, []string{i.Name, i.Kind, sz, i.Verdict, i.Summary})
	}
	if len(v.Items) > 0 {
		out.table(rows)
	}
	if len(v.Destinations) > 0 {
		fmt.Println()
		rows = [][]string{{"DESTINATION", "WHERE", "OFFSITE", "LAST CHECK"}}
		for _, d := range v.Destinations {
			off, check := map[bool]string{true: "yes", false: "no"}[d.Offsite], "-"
			if d.Here {
				off = "on this NAS"
			}
			if d.Check != nil {
				check = d.Check.At.Format("2 Jan 15:04") + " · " + d.Check.State
			}
			rows = append(rows, []string{d.Name, d.What, off, check})
		}
		out.table(rows)
	}
	for _, p := range v.Problems {
		fmt.Println("\nWarning: " + p)
	}
	fmt.Println("\nSnapshots and a pool's redundancy aren't counted: they are on the same disks. Packrat sees that\na copy was made; only a test restore shows that it can be restored. Backups made by other programs aren't known here.")
}

func coverageShow(i coverage.Item) {
	fmt.Printf("%s  (%s)\n%s\n\n", i.Name, i.Kind, i.Verdict)
	for _, c := range i.Copies {
		var more []string
		if c.Last != nil {
			more = append(more, c.Last.Format("2 Jan 2006 15:04"))
		}
		if c.Tested != nil {
			more = append(more, "restores tested "+c.Tested.Local().Format("2 Jan 2006"))
		}
		if c.Note != "" {
			more = append(more, c.Note)
		}
		t := c.Text
		if len(more) > 0 {
			t += "  (" + strings.Join(more, "; ") + ")"
		}
		fmt.Printf("%-12s %s\n", c.Label, t)
	}
	for _, n := range i.Notes {
		fmt.Println("\n" + n)
	}
}
