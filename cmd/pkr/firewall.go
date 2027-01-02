package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"packrat/internal/firewall"
)

func cmdFirewall(c *client, out *printer) error {
	var st firewall.Status
	body, err := c.get("/api/v1/firewall", &st)
	if err != nil || out.raw(body) {
		return err
	}
	state := "not installed"
	switch {
	case !st.Handled:
		state = st.Backend + " (Packrat doesn't handle it on this system yet)"
	case st.Backend == "ufw":
		state = "ufw, active"
	case st.Backend == "none":
		state = "none (nothing filters: every service is reachable)"
	case st.Running:
		state = "firewalld, running"
	case st.Installed:
		state = "firewalld, installed but off"
	}
	rows := [][]string{{"Firewall", state}}
	if st.Running {
		if st.Zone != "" {
			rows = append(rows, []string{"Default zone", st.Zone})
		}
		rows = append(rows, []string{"Allowed services", dash(strings.Join(st.Services, " "))},
			[]string{"Allowed ports", dash(strings.Join(st.Ports, " "))},
			[]string{"Opened by Packrat", dash(strings.Join(st.Opened, ", "))})
	}
	out.table(rows)
	if len(st.Needs) > 0 {
		fmt.Println("\nWhat shares and SSH need:")
		need := [][]string{{"SERVICE", "FOR", "STATUS"}}
		for _, n := range st.Needs {
			s := "allowed"
			switch {
			case !st.Running:
				s = "no firewall running"
			case n.Limited != "":
				s = "allowed " + n.Limited + " (kept as it is)"
			case !n.Open:
				s = "not allowed: the next share or user change opens it"
			}
			need = append(need, []string{n.Service, n.For, s})
		}
		out.table(need)
	}
	if st.Warning != "" {
		fmt.Println("\nNote: " + st.Warning)
	}
	if st.LANOnly {
		fmt.Println("\nSMB and NFS: only from " + strings.Join(st.Networks, ", ") + " (pkr firewall set --anyone to allow everyone)")
	}
	if st.Rollback != nil {
		fmt.Printf("\nThe firewall was turned on and turns off again at %s unless you keep it: pkr firewall keep\n", st.Rollback.Local().Format("15:04:05"))
	}
	if st.RolledBack && !st.Running {
		fmt.Println("\nThe firewall was turned on but not kept in time, so it turned off again.")
	}
	if st.CanTurnOn {
		fmt.Println("\nNothing filters what reaches the NAS. Turn the firewall on (after a review, with a 60-second rollback): pkr firewall on [--lan-only 192.168.1.0/24]")
	} else if !st.Running {
		fmt.Println("\nWhen firewalld runs, Packrat allows what shares and SSH need in its default zone;")
		fmt.Println("when ufw is active (Debian), it adds ufw rules tagged \"packrat: …\".")
	}
	return nil
}

// cmdFirewallChange plans, reviews and applies a firewall change:
// on [--lan-only NETS], off, keep, set --lan-only NETS | --anyone.
func cmdFirewallChange(c *client, out *printer, action, lanOnly string, anyone bool, f poolFlags) error {
	q := firewall.Request{Action: action}
	switch {
	case lanOnly != "" && anyone:
		return fmt.Errorf("--lan-only or --anyone, not both")
	case lanOnly != "":
		on := true
		q.LANOnly, q.Networks = &on, strings.Split(lanOnly, ",")
	case anyone:
		off := false
		q.LANOnly = &off
	}
	if action == "set" && q.LANOnly == nil {
		return fmt.Errorf("usage: pkr firewall set --lan-only 192.168.1.0/24[,…] | --anyone")
	}
	var pl firewall.Change
	if err := c.post("/api/v1/firewall/plan", q, &pl); err != nil {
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
		if len(pl.Commands) == 0 {
			fmt.Println("Nothing to change.")
			return nil
		}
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
	var res firewall.Applied
	if err := c.post("/api/v1/firewall/apply", q, &res); err != nil {
		return err
	}
	if out.json {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		if !res.OK {
			return fmt.Errorf("%s", res.Error)
		}
		return nil
	}
	for _, l := range res.Log {
		fmt.Println("  " + l)
	}
	if !res.OK {
		return fmt.Errorf("%s", res.Error)
	}
	switch action {
	case "on":
		fmt.Printf("\nThe firewall is on. Keep it within %d seconds (pkr firewall keep, or in the web UI), or it turns off again by itself.\n", firewall.RollbackSeconds)
	case "keep":
		fmt.Println("\nKept: the firewall stays on.")
	default:
		fmt.Println("\nDone.")
	}
	return nil
}
