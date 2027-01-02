package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"packrat/internal/ddns"
	"packrat/internal/wireguard"
)

// cmdWireGuard shows the WireGuard server and its devices.
func cmdWireGuard(c *client, out *printer) error {
	var st wireguard.Status
	body, err := c.get("/api/v1/wireguard", &st)
	if err != nil || out.raw(body) {
		return err
	}
	if !st.On {
		fmt.Println("WireGuard  not set up")
		if st.Job != nil {
			fmt.Printf("\n%s: job %d\n", st.Job.Title, st.Job.ID)
		} else if st.Supported {
			fmt.Println("\nSet it up, after a review: pkr wireguard setup --endpoint <name or public address> [--reach-lan 192.168.1.0/24]")
		}
		return nil
	}
	cf := st.Config
	state := "running"
	if !st.Running {
		state = "stopped"
	}
	out.kv([][2]string{{"WireGuard", state}, {"Endpoint", fmt.Sprintf("%s:%d (UDP)", cf.Endpoint, cf.Port)},
		{"VPN network", cf.Network + " (the NAS: " + st.Address + ")"}, {"Devices reach", "the NAS" + map[bool]string{true: " and " + strings.Join(cf.ReachLAN, ", "), false: " only"}[len(cf.ReachLAN) > 0]}})
	rows := [][]string{{"DEVICE", "ADDRESS", "LAST SEEN"}}
	for _, p := range st.Peers {
		seen := "never"
		if p.LastSeen != nil {
			seen = ago(*p.LastSeen)
		}
		rows = append(rows, []string{p.Name, p.Address, seen})
	}
	fmt.Println()
	out.table(rows)
	return nil
}

// cmdWireGuardChange: setup, peer add, peer remove, remove.
func cmdWireGuardChange(c *client, out *printer, q wireguard.Request, outFile string, f poolFlags, wait bool) error {
	var pl wireguard.Plan
	if err := c.post("/api/v1/wireguard/plan", q, &pl); err != nil {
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
	var res wireguard.Result
	if err := c.post("/api/v1/wireguard/apply", q, &res); err != nil {
		return err
	}
	if out.json {
		if wait && res.Job != nil {
			return waitJob(c, out, res.Job.ID)
		}
		if outFile != "" && res.PeerConfig != "" { // its private key goes to the file only
			if err := os.WriteFile(outFile, []byte(res.PeerConfig), 0o600); err != nil {
				return err
			}
			res.PeerConfig = ""
		}
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if res.Job != nil {
		fmt.Printf("\nStarted job %d (%s). Follow it with: pkr job show %d\n", res.Job.ID, res.Job.Title, res.Job.ID)
		if wait {
			return waitJob(c, out, res.Job.ID)
		}
		return nil
	}
	if res.PeerConfig != "" {
		if outFile != "" {
			if err := os.WriteFile(outFile, []byte(res.PeerConfig), 0o600); err != nil {
				return err
			}
			fmt.Printf("\n%s's config is in %s (only you can read it). Import it into the device's WireGuard app, then delete it: it holds the device's private key, which Packrat doesn't keep.\n", q.Peer, outFile)
			return nil
		}
		fmt.Printf("\n%s's config, shown this once (it holds the device's private key; Packrat doesn't keep it):\n\n%s", q.Peer, res.PeerConfig)
		return nil
	}
	fmt.Println("\nDone.")
	return nil
}

// cmdDDNS shows dynamic DNS.
func cmdDDNS(c *client, out *printer) error {
	var v ddns.View
	body, err := c.get("/api/v1/ddns", &v)
	if err != nil || out.raw(body) {
		return err
	}
	if !v.On {
		fmt.Println("Dynamic DNS  off\n\nSet it up: pkr ddns set --provider duckdns|cloudflare|url --name home.duckdns.org")
		return nil
	}
	rows := [][2]string{{"Dynamic DNS", v.Name + " (" + v.Provider + ")"}, {"Points at", dash(v.IP)}}
	if !v.Checked.IsZero() {
		rows = append(rows, [2]string{"Last checked", ago(v.Checked)})
	}
	if !v.Changed.IsZero() {
		rows = append(rows, [2]string{"Address changed", v.Changed.Local().Format("Mon 2 Jan 15:04")})
	}
	out.kv(rows)
	if v.Error != "" {
		fmt.Println("\nProblem: " + v.Error)
	}
	if !v.Managing {
		fmt.Println("\nRead-only mode: Packrat doesn't update the name until it manages this NAS.")
	}
	return nil
}

// cmdDDNSChange: set (asks for the token or URL), update, off.
func cmdDDNSChange(c *client, out *printer, action, provider, name string) error {
	var v ddns.View
	switch action {
	case "set":
		q := ddns.Request{Provider: provider, Name: name}
		switch provider {
		case "duckdns", "cloudflare":
			k, _ := readSecret(map[string]string{"duckdns": "DuckDNS token", "cloudflare": "Cloudflare API token (Zone · DNS · Edit)"}[provider] + " (empty: keep the saved one): ")
			q.Token = strings.TrimSpace(k)
		case "url":
			u, _ := readSecret("Update URL, with {ip} where the address goes (empty: keep the saved one): ")
			q.URL = strings.TrimSpace(u)
		default:
			return fmt.Errorf("usage: pkr ddns set --provider duckdns|cloudflare|url --name NAME")
		}
		if err := c.post("/api/v1/ddns", q, &v); err != nil {
			return err
		}
	case "update":
		if err := c.post("/api/v1/ddns/update", struct{}{}, &v); err != nil {
			return err
		}
	case "off":
		if err := c.post("/api/v1/ddns/off", struct{}{}, &v); err != nil {
			return err
		}
		fmt.Println("Dynamic DNS is off; its token is removed.")
		return nil
	}
	if out.json {
		b, _ := json.MarshalIndent(v, "", "  ")
		fmt.Println(string(b))
	}
	if v.Error != "" {
		return fmt.Errorf("%s", v.Error)
	}
	if out.json {
		return nil
	}
	fmt.Printf("%s points at %s (checked %s).\n", v.Name, v.IP, v.Checked.Local().Format(time.Kitchen))
	return nil
}

// cmdWGConnections shows the connections to other sites.
func cmdWGConnections(c *client, out *printer) error {
	var st wireguard.Connections
	body, err := c.get("/api/v1/wireguard/connections", &st)
	if err != nil || out.raw(body) {
		return err
	}
	if st.Job != nil {
		fmt.Printf("%s: job %d\n\n", st.Job.Title, st.Job.ID)
	}
	if len(st.Connections) == 0 {
		fmt.Println("No connections to other sites.")
		if !st.Tools && st.Supported {
			fmt.Println("\nInstall wireguard-tools first: pkr wireguard install")
		}
		fmt.Println("\nConnect, after a review: pkr wireguard connect NAME --conf FILE")
		return nil
	}
	rows := [][]string{{"CONNECTION", "INTERFACE", "OTHER SIDE", "REACHES", "STATE", "LAST HANDSHAKE"}}
	for _, cn := range st.Connections {
		state := "down"
		switch {
		case cn.Waiting:
			state = "waiting to be kept (pkr wireguard keep " + cn.Name + ")"
		case cn.RolledBack:
			state = "not kept in time: down"
		case cn.Running:
			state = "connected"
		case cn.Enabled:
			state = "should be up, isn't"
		}
		hs := "never"
		if cn.LastHandshake != nil {
			hs = ago(*cn.LastHandshake)
		}
		rows = append(rows, []string{cn.Name, cn.Interface, cn.Endpoint, strings.Join(cn.AllowedIPs, ", "), state, hs})
	}
	out.table(rows)
	return nil
}

// cmdWGConnChange: install, connect, keep, undo, down, up, remove.
func cmdWGConnChange(c *client, out *printer, q wireguard.ConnRequest, f poolFlags, wait bool) error {
	var pl wireguard.ConnPlan
	if err := c.post("/api/v1/wireguard/connections/plan", q, &pl); err != nil {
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
		if r := pl.Read; r != nil {
			out.kv([][2]string{{"Connection", r.Name + " (" + r.Interface + ")"}, {"Other side", r.Endpoint}, {"This NAS in the tunnel", strings.Join(r.Address, ", ")},
				{"Reaches", strings.Join(r.AllowedIPs, ", ")}, {"Keepalive", fmt.Sprintf("every %d s", r.Keepalive)}})
			fmt.Println()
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
	var res wireguard.ConnResult
	if err := c.post("/api/v1/wireguard/connections/apply", q, &res); err != nil {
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
			return waitJob(c, out, res.Job.ID)
		}
		return nil
	}
	if cn := res.Connection; cn != nil && cn.Waiting {
		fmt.Printf("\n%s is up. Keep it within %d seconds, or it comes down again by itself:\n  pkr wireguard keep %s\n", cn.Interface, wireguard.RollbackSeconds, cn.Name)
		return nil
	}
	fmt.Println("\nDone.")
	return nil
}
