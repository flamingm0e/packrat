package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"packrat/internal/zerotier"
)

// ztStatus: a network's status in words.
func ztStatus(s string) string {
	switch s {
	case "OK":
		return "connected"
	case "ACCESS_DENIED":
		return "waiting for approval"
	case "REQUESTING_CONFIGURATION":
		return "asking its controller"
	case "NOT_FOUND":
		return "no such network"
	}
	return strings.ToLower(strings.ReplaceAll(s, "_", " "))
}

// cmdZeroTier shows ZeroTier (Network › Remote access); peers adds the
// table of peers.
func cmdZeroTier(c *client, out *printer, peers bool) error {
	var st zerotier.Status
	body, err := c.get("/api/v1/zerotier", &st)
	if err != nil || out.raw(body) {
		return err
	}
	state := "not installed"
	switch {
	case st.Job != nil:
		state = fmt.Sprintf("%s (job %d)", st.Job.Title, st.Job.ID)
	case st.Installed && !st.Running:
		state = "installed, zerotier-one stopped"
	case st.Error != "":
		state = "not answering: " + st.Error
	case st.Online:
		state = "online"
	case st.Installed:
		state = "offline (can't reach ZeroTier's root servers)"
	}
	rows := [][]string{{"ZeroTier", state}}
	if st.NodeID != "" {
		rows = append(rows, []string{"Node ID", st.NodeID}, []string{"Port", strconv.Itoa(st.Port) + "/udp"}, []string{"Version", st.Version})
	}
	out.table(rows)
	if peers {
		fmt.Println()
		pr := [][]string{{"NODE", "PATH", "LATENCY", "VERSION"}}
		for _, p := range st.Peers {
			lat := "-"
			if p.LatencyMS >= 0 {
				lat = fmt.Sprintf("%d ms", p.LatencyMS)
			}
			path := "relay"
			if p.Path == "direct" {
				path = "direct " + p.Endpoint
			}
			pr = append(pr, []string{p.Node, path, lat, dash(p.Version)})
		}
		if len(st.Peers) == 0 {
			fmt.Println("No peers yet (ZeroTier's root servers are left out).")
			return nil
		}
		out.table(pr)
		return nil
	}
	if len(st.Networks) > 0 {
		fmt.Println()
		nr := [][]string{{"NETWORK", "NAME", "STATUS", "ADDRESSES", "INTERFACE", "ROUTES", "DNS"}}
		for _, n := range st.Networks {
			routes := "not used"
			if n.UseRoutes {
				var r []string
				for _, x := range n.Routes {
					if x.Via != "" {
						r = append(r, x.Target+" via "+x.Via)
					} else {
						r = append(r, x.Target)
					}
				}
				routes = dash(strings.Join(r, ", "))
			}
			dns := "not used"
			if n.UseDNS {
				dns = dash(strings.Join(n.DNS, " "))
			}
			nr = append(nr, []string{n.ID, dash(n.Name), ztStatus(n.Status), dash(strings.Join(n.Addresses, " ")), dash(n.Interface), routes, dns})
		}
		out.table(nr)
		for _, n := range st.Networks {
			if n.Status == "ACCESS_DENIED" {
				fmt.Printf("\nApprove node %s on %s in the network's controller (ZeroTier Central, or your own).\n", st.NodeID, n.ID)
			}
			for _, w := range n.Warnings {
				fmt.Printf("\n%s: %s\n", n.ID, w)
			}
		}
	} else if st.NodeID != "" {
		fmt.Println("\nOn no network yet: pkr zerotier join NETWORK-ID")
	}
	if !st.Installed && st.Supported && st.Job == nil {
		fmt.Println("\nSet it up (ZeroTier's package repository, zerotier-one), after a review: pkr zerotier setup [--join NETWORK-ID]")
	}
	return nil
}

// ztOnOff reads --use-routes / --use-dns: on, off, or "" (the default).
func ztOnOff(flag, v string) (*bool, error) {
	switch v {
	case "":
		return nil, nil
	case "on", "yes", "true":
		t := true
		return &t, nil
	case "off", "no", "false":
		f := false
		return &f, nil
	}
	return nil, fmt.Errorf("--%s: on or off", flag)
}

// cmdZeroTierChange plans, reviews and applies setup, join, set, leave
// and remove.
func cmdZeroTierChange(c *client, out *printer, action, network, join, useRoutes, useDNS string, f poolFlags, wait bool) error {
	q := zerotier.Request{Action: action, Network: network}
	if action == "setup" {
		if network != "" {
			return fmt.Errorf("pkr zerotier setup [--join NETWORK-ID]")
		}
		q.Network = join
	} else if action != "remove" && network == "" {
		return fmt.Errorf("pkr zerotier %s NETWORK-ID", action)
	}
	r, err := ztOnOff("use-routes", useRoutes)
	if err != nil {
		return err
	}
	d, err := ztOnOff("use-dns", useDNS)
	if err != nil {
		return err
	}
	q.Routes = r
	if d != nil {
		q.DNS = *d
	}
	if action == "set" && r == nil && d == nil {
		return fmt.Errorf("pkr zerotier set NETWORK-ID --use-routes on|off --use-dns on|off")
	}
	if action == "set" {
		// what's left out stays as it is
		var st zerotier.Status
		if _, err := c.get("/api/v1/zerotier", &st); err != nil {
			return err
		}
		for _, n := range st.Networks {
			if n.ID == strings.ToLower(network) {
				if r == nil {
					q.Routes = &n.UseRoutes
				}
				if d == nil {
					q.DNS = n.UseDNS
				}
			}
		}
	}
	var pl zerotier.Plan
	if err := c.post("/api/v1/zerotier/plan", q, &pl); err != nil {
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
		for _, cmd := range append(pl.Commands, pl.Then...) {
			fmt.Println("  " + strings.ReplaceAll(cmd, "\n", "\n  "))
		}
		for _, n := range pl.Notes {
			fmt.Println("\nNote: " + n)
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
	var res zerotier.Result
	if err := c.post("/api/v1/zerotier/apply", q, &res); err != nil {
		return err
	}
	if res.Job != nil {
		if !out.json {
			fmt.Printf("\nStarted job %d (%s). Follow it with: pkr job show %d\n", res.Job.ID, res.Job.Title, res.Job.ID)
		}
		join := action == "setup" && q.Network != ""
		// the join command as reviewed: its settings included
		joinCmd := "pkr zerotier join " + q.Network + q.PkrFlags()
		if !wait {
			if out.json {
				return printJSON(res)
			}
			if join {
				fmt.Println("Once it's done, join: " + joinCmd)
			}
			return nil
		}
		j, err := followJob(c, out, res.Job.ID)
		if err != nil {
			return err
		}
		// one JSON object in the end: the job as it ended (and, after a
		// join, ZeroTier's state)
		final := zerotier.Result{Job: j}
		if !jobSucceeded(j) {
			if out.json {
				if err := printJSON(final); err != nil {
					return err
				}
			}
			if join {
				// the join reviewed in the plan's "then" comes only once
				// this setup job is done: canceled or failed, nothing is joined
				return fmt.Errorf("job %d (%s) ended %s (%s), so %s wasn't joined; once ZeroTier is set up, join it with: %s", j.ID, j.Title, j.State, j.Result, q.Network, joinCmd)
			}
			return fmt.Errorf("job %d (%s) ended %s (%s)", j.ID, j.Title, j.State, j.Result)
		}
		if !join {
			if out.json {
				return printJSON(final)
			}
			if action == "setup" {
				fmt.Println("\nNext, join a network: pkr zerotier join NETWORK-ID")
			}
			return nil
		}
		jq := zerotier.Request{Action: "join", Network: q.Network, Routes: q.Routes, DNS: q.DNS}
		var jp zerotier.Plan
		if err := c.post("/api/v1/zerotier/plan", jq, &jp); err != nil {
			return err
		}
		jq.Revision = jp.Revision
		var jr zerotier.Result
		if err := c.post("/api/v1/zerotier/apply", jq, &jr); err != nil {
			return err
		}
		final.Status = jr.Status
		res = final
	}
	if out.json {
		return printJSON(res)
	}
	if st := res.Status; st != nil {
		for _, n := range st.Networks {
			if n.ID == q.Network {
				fmt.Printf("\n%s: %s", n.ID, ztStatus(n.Status))
				if n.Status == "ACCESS_DENIED" || n.Status == "REQUESTING_CONFIGURATION" {
					fmt.Printf(". Approve node %s in the network's controller (ZeroTier Central, or your own); pkr zerotier shows when it's connected.", st.NodeID)
				}
				fmt.Println()
			}
		}
		if action == "leave" {
			fmt.Printf("\nLeft %s.\n", q.Network)
		}
	}
	return nil
}

func printJSON(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}
