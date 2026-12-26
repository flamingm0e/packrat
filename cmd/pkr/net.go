package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"packrat/internal/clients"
	"packrat/internal/network"
)

type netFlags struct {
	dhcp                         *bool
	static, gateway, dns, search *string
	mtu, ports, mode             *string
	vlanID                       *int
}

func getNetwork(c *client) (*network.Overview, []byte, error) {
	var ov network.Overview
	body, err := c.get("/api/v1/network", &ov)
	return &ov, body, err
}

func cmdNet(c *client, out *printer) error {
	ov, body, err := getNetwork(c)
	if err != nil || out.raw(body) {
		return err
	}
	if !ov.Handled {
		fmt.Println(ov.Why)
		return nil
	}
	rows := [][]string{{"PORT", "KIND", "LINK", "IPV4", "ADDRESS", "MTU", "NOTE"}}
	for _, it := range ov.Interfaces {
		kind := it.Kind
		if it.Bond != nil {
			kind = "bond " + network.BondModeText(it.Bond.Mode) + " (" + strings.Join(it.Bond.Members, ", ") + ")"
		}
		link := "down"
		if it.Link {
			link = "up"
			if it.SpeedMbps > 0 {
				link += " " + speedText(it.SpeedMbps)
			}
		}
		mode := it.Mode
		if it.MemberOf != "" {
			mode = "port of " + it.MemberOf
		}
		note := ""
		if it.Default {
			note = "default route"
		}
		rows = append(rows, []string{it.Name, kind, link, dash(mode), dash(strings.Join(it.Addresses, ", ")), strconv.Itoa(it.MTUNow), note})
	}
	out.table(rows)
	fmt.Printf("\nGateway %s · DNS %s\n", dash(ov.Gateway), dash(strings.Join(ov.DNS, ", ")))
	if p := ov.Pending; p != nil {
		fmt.Printf("\nChange: %s · %s", p.Summary, p.State)
		if p.State == "waiting" {
			fmt.Printf(" · rolls back in %d s unless confirmed (pkr net confirm <token>, or pkr net undo)", p.Left)
		}
		fmt.Println()
	}
	return nil
}

func speedText(mbps int) string {
	if mbps >= 1000 {
		return strconv.FormatFloat(float64(mbps)/1000, 'f', -1, 64) + " Gb/s"
	}
	return strconv.Itoa(mbps) + " Mb/s"
}

// netRequest reads the IPv4, DNS and MTU flags into a request, starting
// from the interface as it is (so set changes only what's given).
func netRequest(q *network.Request, it *network.Interface, nf netFlags) error {
	if it != nil {
		q.Mode, q.Address, q.DNS, q.Search = it.Mode, it.Address, it.DNS, it.Search
		if it.Mode == "static" {
			q.Gateway = it.Gateway
		}
	}
	switch {
	case *nf.dhcp && *nf.static != "":
		return fmt.Errorf("use --dhcp or --static, not both")
	case *nf.dhcp:
		q.Mode, q.Address, q.Gateway = "dhcp", "", ""
	case *nf.static != "":
		q.Mode, q.Address = "static", *nf.static
	}
	if *nf.gateway != "" {
		q.Gateway = *nf.gateway
		if q.Gateway == "none" {
			q.Gateway = ""
		}
	}
	if *nf.dns != "" {
		q.DNS = listOf(*nf.dns)
		if *nf.dns == "dhcp" || *nf.dns == "none" {
			q.DNS = nil
		}
	}
	if *nf.search != "" {
		q.Search = listOf(*nf.search)
		if *nf.search == "none" {
			q.Search = nil
		}
	}
	if *nf.mtu != "" {
		n := 0
		if *nf.mtu != "auto" {
			var err error
			if n, err = strconv.Atoi(*nf.mtu); err != nil {
				return fmt.Errorf("--mtu: a number (576 to 9216) or auto")
			}
		}
		q.MTU = &n
	}
	if q.Mode == "" {
		return fmt.Errorf("give --dhcp or --static ADDRESS/PREFIX")
	}
	return nil
}

func cmdNetChange(c *client, out *printer, action string, args []string, f poolFlags, nf netFlags) error {
	q := network.Request{Action: action}
	switch action {
	case "set":
		q.Interface = at(args, 2)
		if q.Interface == "" {
			return fmt.Errorf("usage: pkr net set <port> [--dhcp | --static ADDRESS/PREFIX [--gateway GW]] [--dns A,B] [--search DOMAIN] [--mtu N|auto]")
		}
		ov, _, err := getNetwork(c)
		if err != nil {
			return err
		}
		var cur *network.Interface
		for i := range ov.Interfaces {
			if ov.Interfaces[i].Name == q.Interface {
				cur = &ov.Interfaces[i]
			}
		}
		if cur == nil {
			return fmt.Errorf("no network port %s (see pkr net)", q.Interface)
		}
		if err := netRequest(&q, cur, nf); err != nil {
			return err
		}
	case "bond":
		q.Name, q.Members, q.BondMode = at(args, 2), listOf(*nf.ports), *nf.mode
		if q.Name == "" || len(q.Members) == 0 {
			return fmt.Errorf("usage: pkr net bond <bondN> --ports eth1,eth2 [--mode lacp|active-backup|balance-alb] (--dhcp | --static ADDRESS/PREFIX [--gateway GW]) [--dns A,B] [--mtu N]")
		}
		if err := netRequest(&q, nil, nf); err != nil {
			return err
		}
	case "unbond":
		q.Interface = at(args, 2)
		if q.Interface == "" {
			return fmt.Errorf("usage: pkr net unbond <bondN>")
		}
	case "vlan":
		q.Interface, q.VLANID = at(args, 2), *nf.vlanID
		if q.Interface == "" || q.VLANID == 0 {
			return fmt.Errorf("usage: pkr net vlan <port or bond> --id 1-4094 (--dhcp | --static ADDRESS/PREFIX [--gateway GW]) [--dns A,B] [--mtu N]")
		}
		if err := netRequest(&q, nil, nf); err != nil {
			return err
		}
	case "unvlan":
		q.Interface = at(args, 2)
		if q.Interface == "" {
			return fmt.Errorf("usage: pkr net unvlan <port.ID>")
		}
	case "move":
		q.StaticPorts = listOf(*nf.static) // --static PORT,…: DHCP ports that keep their address as static
	}
	var pl network.Plan
	if err := c.post("/api/v1/network/plan", q, &pl); err != nil {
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
	fmt.Printf("%s %s\n", map[string]string{"set": "Change", "bond": "Make the bond", "unbond": "Take apart", "vlan": "Make the VLAN", "unvlan": "Remove the VLAN", "move": "Move to NetworkManager:"}[action], pl.Interface)
	if len(pl.Changes) > 0 {
		fmt.Println()
		for _, ch := range pl.Changes {
			fmt.Printf("  %-14s %s → %s\n", ch.Label, ch.Before, ch.After)
		}
	}
	if action == "move" {
		fmt.Println("\nWhat Packrat will run (with a timer that puts the old setup back unless you keep it):")
	} else {
		fmt.Println("\nWhat Packrat will run (in a NetworkManager checkpoint):")
	}
	for _, cmd := range pl.Commands {
		fmt.Println("  " + cmd)
	}
	for _, n := range pl.Notes {
		fmt.Println("\nNote: " + n)
	}
	for _, w := range pl.Warnings {
		fmt.Fprintln(os.Stderr, "\nWarning: "+w)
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
	var res network.Result
	if err := c.post("/api/v1/network/apply", q, &res); err != nil {
		return err
	}
	unmute()
	if out.json {
		// a script confirms on its own: pkr net confirm <token>
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	tok := res.Pending.Token
	// The steps run in the background (bringing a port up can take a
	// while with DHCP): only once they're done can the change be kept or
	// undone, so the question waits for that (#76).
	fmt.Print("\nApplying…")
	wait := 2 * time.Minute
	if action == "move" {
		wait = 8 * time.Minute // it installs NetworkManager first
	}
	for start := time.Now(); res.Pending.State == "applying" && time.Since(start) < wait; {
		time.Sleep(500 * time.Millisecond)
		var ov network.Overview
		if _, err := c.get("/api/v1/network", &ov); err != nil {
			continue // the address may be moving: keep asking
		}
		if ov.Pending == nil {
			break
		}
		res.Pending = ov.Pending
	}
	fmt.Println()
	switch res.Pending.State {
	case "waiting":
	case "applying":
		return fmt.Errorf("the change is still being applied: when it's done, keep it with pkr net confirm %s (otherwise the old settings come back)", tok)
	default:
		return fmt.Errorf("the change wasn't made: %s", orDefault(res.Pending.Error, "the old settings are back ("+res.Pending.State+")"))
	}
	deadline := time.Now().Add(time.Duration(res.Pending.Left) * time.Second)
	fmt.Printf("Applied. Check that you can still reach the NAS (a new SSH session, or the web UI%s).\n", map[bool]string{true: " at https://" + pl.NewAddress, false: ""}[pl.NewAddress != ""])
	fmt.Printf("Type keep within %d seconds to keep the new settings; anything else, or nothing, puts the old ones back.\n", res.Pending.Left)
	fmt.Printf("(From elsewhere: pkr net confirm %s)\n\nKeep? ", tok)
	answer := strings.ToLower(strings.TrimSpace(readLine()))
	if answer != "keep" {
		if time.Now().Before(deadline) {
			var p network.Pending
			if err := c.post("/api/v1/network/undo", struct{}{}, &p); err == nil {
				fmt.Println("Undone: the old settings are back.")
			} else {
				fmt.Fprintf(os.Stderr, "Couldn't undo it now (%v): NetworkManager puts the old settings back by itself when the %d seconds are up.\n", err, res.Pending.Left)
			}
		}
		return errNotConfirmed
	}
	var p network.Pending
	if err := c.post("/api/v1/network/confirm", map[string]string{"token": tok}, &p); err != nil {
		return err
	}
	fmt.Println("Kept: the new settings stay.")
	return nil
}

func cmdNetConfirm(c *client, out *printer, token string) error {
	var p network.Pending
	if token == "" {
		// no token: keep it as the logged-in user (as root on the NAS)
		if err := c.post("/api/v1/network/keep", struct{}{}, &p); err != nil {
			return err
		}
	} else if err := c.post("/api/v1/network/confirm", map[string]string{"token": token}, &p); err != nil {
		return err
	}
	if out.json {
		b, _ := json.MarshalIndent(p, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	fmt.Println("Kept: the new settings stay.")
	return nil
}

func cmdNetUndo(c *client, out *printer) error {
	var p network.Pending
	if err := c.post("/api/v1/network/undo", struct{}{}, &p); err != nil {
		return err
	}
	if out.json {
		b, _ := json.MarshalIndent(p, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	// what packratd says happened (a failure is an error above, #264)
	msg := "Undone."
	if n := len(p.Log); n > 0 {
		msg = p.Log[n-1]
	}
	fmt.Println(msg)
	return nil
}

// cmdNetClients lists who is connected now: SMB, NFS and SSH clients.
func cmdNetClients(c *client, out *printer) error {
	var r struct {
		Clients []clients.Client `json:"clients"`
	}
	body, err := c.get("/api/v1/network/clients", &r)
	if err != nil || out.raw(body) {
		return err
	}
	if len(r.Clients) == 0 {
		fmt.Println("No SMB, NFS or SSH clients are connected.")
		return nil
	}
	rows := [][]string{{"PROTOCOL", "CLIENT", "NAME", "USERS", "SHARES"}}
	for _, cl := range r.Clients {
		rows = append(rows, []string{strings.ToUpper(cl.Proto), cl.Address, dash(cl.Name), dash(strings.Join(cl.Users, ", ")), dash(strings.Join(cl.Shares, ", "))})
	}
	out.table(rows)
	return nil
}
