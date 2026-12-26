package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"packrat/internal/netbird"
)

// cmdNetBird shows NetBird (Network › Remote access); peers: the peer
// table only.
func cmdNetBird(c *client, out *printer, peersOnly bool) error {
	var st netbird.Status
	body, err := c.get("/api/v1/netbird", &st)
	if err != nil || out.raw(body) {
		return err
	}
	if !peersOnly {
		state := "not installed"
		switch {
		case st.Job != nil:
			state = fmt.Sprintf("%s (job %d)", st.Job.Title, st.Job.ID)
		case st.Installed && !st.Running:
			state = "installed, the netbird service stopped"
		case st.State == "Connected":
			state = "connected"
		case st.State == "NeedsLogin":
			state = "waiting for sign-in"
		case st.State == "Idle":
			state = "disconnected (signed in): pkr netbird up"
		case st.Installed:
			state = strings.ToLower(dash(st.State))
		}
		rows := [][]string{{"NetBird", state}}
		if st.Management != "" {
			m := st.Management
			if st.State == "Connected" && !st.ManagementOK {
				m += " (not reachable" + map[bool]string{true: ": " + st.ManagementError, false: ""}[st.ManagementError != ""] + ")"
			}
			rows = append(rows, []string{"Management", m})
		}
		if st.State == "Connected" {
			rows = append(rows, []string{"Address", strings.TrimSpace(st.Address + " " + st.Address6)}, []string{"Name", st.FQDN},
				[]string{"Interface", fmt.Sprintf("%s, port %d", st.Interface, st.WireGuardPort)},
				[]string{"Signal and relays", fmt.Sprintf("%s · %d of %d relays", map[bool]string{true: "connected", false: "not connected"}[st.SignalOK], st.RelaysAvailable, st.Relays)},
				[]string{"Peers connected", fmt.Sprintf("%d of %d", st.Connected, len(st.Peers))},
				[]string{"DNS", map[bool]string{true: "NetBird's", false: "the NAS's own"}[st.DNS]},
				[]string{"Routes in use", dash(strings.Join(st.Routes, ", "))})
		}
		if st.Version != "" {
			rows = append(rows, []string{"Version", st.Version})
		}
		out.table(rows)
	}
	if st.State == "Connected" && (peersOnly || len(st.Peers) > 0) {
		if !peersOnly {
			fmt.Println()
		}
		pr := [][]string{{"PEER", "ADDRESS", "STATUS", "CONNECTION", "LATENCY", "ROUTES"}}
		for _, p := range st.Peers {
			conn, lat := "-", "-"
			switch p.Connection {
			case "direct":
				conn = "direct " + p.Endpoint
			case "relayed":
				conn = "relayed " + p.Relay
			}
			if p.Status == "Connected" {
				lat = fmt.Sprintf("%.1f ms", p.LatencyMS)
			}
			status := strings.ToLower(p.Status)
			if p.Status != "Connected" && p.LastHandshake != nil {
				status += ", seen " + ago(*p.LastHandshake)
			}
			pr = append(pr, []string{p.Name, p.Address, status, conn, lat, dash(strings.Join(p.Routes, ", "))})
		}
		out.table(pr)
	}
	if st.LoginURL != "" {
		fmt.Println("\nSign in to add this NAS to your NetBird network: " + st.LoginURL)
	}
	if !st.Installed && st.Supported && st.Job == nil && !peersOnly {
		fmt.Println("\nSet it up (NetBird's package repository, the package and its service), after a review: pkr netbird setup")
	}
	return nil
}

// cmdNetBirdChange plans, reviews and applies setup, up, down, remove.
func cmdNetBirdChange(c *client, out *printer, action, management string, setupKey bool, useRoutes, useDNS string, f poolFlags, wait bool) error {
	q := netbird.Request{Action: action, Management: management}
	if action != "up" && (management != "" || setupKey || useRoutes != "" || useDNS != "") {
		return fmt.Errorf("--management-url, --setup-key, --use-routes and --use-dns are for pkr netbird up")
	}
	r, err := ztOnOff("use-routes", useRoutes)
	if err != nil {
		return err
	}
	q.UseRoutes = r
	d, err := ztOnOff("use-dns", useDNS)
	if err != nil {
		return err
	}
	q.DNS = d != nil && *d
	if setupKey {
		k, _ := readSecret("Setup key (from Setup Keys in the NetBird dashboard): ")
		if q.SetupKey = strings.TrimSpace(k); q.SetupKey == "" {
			return fmt.Errorf("no setup key given")
		}
	}
	var pl netbird.Plan
	if err := c.post("/api/v1/netbird/plan", q, &pl); err != nil {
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
	var res netbird.Result
	if err := c.post("/api/v1/netbird/apply", q, &res); err != nil {
		return err
	}
	if out.json {
		if wait && res.Job != nil {
			return waitJob(c, out, res.Job.ID)
		}
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if res.Job != nil {
		fmt.Printf("\nStarted job %d (%s). Follow it with: pkr job show %d\n", res.Job.ID, res.Job.Title, res.Job.ID)
		if wait {
			if err := waitJob(c, out, res.Job.ID); err != nil {
				return err
			}
			if action == "setup" {
				fmt.Println("\nNext, connect: pkr netbird up (or pkr netbird up --setup-key)")
			}
		}
		return nil
	}
	st := res.Status
	switch {
	case st == nil:
	case st.State == "Connected":
		fmt.Printf("\nConnected: %s (%s)\n", st.FQDN, st.Address)
	case st.LoginURL != "":
		fmt.Println("\nSign in to add this NAS to your NetBird network: " + st.LoginURL)
		fmt.Println("Waiting for the sign-in (Ctrl-C stops waiting; the link stays valid for 15 minutes: pkr netbird shows it)…")
		for range 180 {
			time.Sleep(5 * time.Second)
			var now netbird.Status
			if _, err := c.get("/api/v1/netbird", &now); err == nil && now.State == "Connected" {
				fmt.Printf("Connected: %s (%s)\n", now.FQDN, now.Address)
				return nil
			}
		}
		fmt.Fprintln(os.Stderr, "Still not signed in.")
	case action == "down":
		fmt.Println("\nDisconnected. Connect again with: pkr netbird up")
	default:
		fmt.Printf("\nNot connected: NetBird's state is %s.\n", dash(st.State))
		if strings.TrimSpace(res.Output) != "" {
			fmt.Println(strings.TrimSpace(res.Output))
		}
	}
	return nil
}
