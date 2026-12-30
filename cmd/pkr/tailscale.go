package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"packrat/internal/tailscale"
)

// cmdTailscale shows Tailscale (Network › Remote access).
func cmdTailscale(c *client, out *printer) error {
	var st tailscale.Status
	body, err := c.get("/api/v1/tailscale", &st)
	if err != nil || out.raw(body) {
		return err
	}
	state := "not installed"
	switch {
	case st.Job != nil:
		state = fmt.Sprintf("%s (job %d)", st.Job.Title, st.Job.ID)
	case st.Installed && !st.Running:
		state = "installed, tailscaled stopped"
	case st.State == "Running":
		state = "connected"
	case st.State == "NeedsLogin":
		state = "waiting for sign-in"
	case st.State == "Stopped":
		state = "disconnected (signed in): pkr tailscale up"
	case st.Installed:
		state = strings.ToLower(st.State)
	}
	rows := [][]string{{"Tailscale", state}}
	if st.State == "Running" {
		rows = append(rows, []string{"Address", strings.Join(st.Addresses, " ")}, []string{"Name", st.DNSName},
			[]string{"Tailnet", dash(st.Tailnet)}, []string{"Devices online", fmt.Sprintf("%d of %d", st.Online, st.Devices)})
	}
	if st.State == "Running" && st.Share != nil {
		var sh []string
		state := func(ok bool) string { return map[bool]string{true: "active", false: "waiting for approval"}[ok] }
		for _, r := range st.Share.Routes {
			s := state(r.Approved)
			if r.Unsure {
				s = "not confirmed"
			}
			sh = append(sh, r.Network+" ("+s+")")
		}
		if st.Share.ExitNode {
			sh = append(sh, "exit node ("+state(st.Share.ExitNodeApproved)+")")
		}
		rows = append(rows, []string{"Shares", dash(strings.Join(sh, ", "))})
	}
	if st.Version != "" {
		rows = append(rows, []string{"Version", st.Version})
	}
	out.table(rows)
	if st.State == "Running" && len(st.Peers) > 0 {
		fmt.Println()
		pr := [][]string{{"DEVICE", "OS", "ADDRESS", "STATUS", "CONNECTION", "OFFERS"}}
		for _, p := range st.Peers {
			status, conn := "offline", "-"
			if p.Online {
				status = "online"
				switch p.Connection {
				case "direct":
					conn = "direct " + p.Endpoint
				case "relay":
					conn = "relay " + p.Relay
				default:
					conn = "idle"
				}
			} else if p.LastSeen != nil {
				status = "seen " + ago(*p.LastSeen)
			}
			var offers []string
			if p.ExitNode {
				offers = append(offers, "exit node")
			}
			offers = append(offers, p.Routes...)
			addr := "-"
			if len(p.Addresses) > 0 {
				addr = p.Addresses[0]
			}
			pr = append(pr, []string{p.Name, dash(p.OS), addr, status, conn, dash(strings.Join(offers, ", "))})
		}
		out.table(pr)
	}
	if st.State == "Running" {
		if st.Share != nil && st.Share.Problem != "" {
			fmt.Println("\nSharing doesn't work: " + st.Share.Problem)
		}
		printApproval(&st)
	}
	if st.AuthURL != "" {
		fmt.Println("\nSign in to add this NAS to your tailnet: " + st.AuthURL)
	}
	if st.State != "Running" {
		for _, h := range st.Health {
			fmt.Println("\nTailscale says: " + h)
		}
	}
	if !st.Installed && st.Supported && st.Job == nil {
		fmt.Println("\nSet it up (Tailscale's package repository, the package, tailscaled), after a review: pkr tailscale setup")
	}
	return nil
}

// printApproval says where to approve what's shared but not used yet.
func printApproval(st *tailscale.Status) {
	if st.Share == nil {
		return
	}
	var wait, unsure []string
	for _, r := range st.Share.Routes {
		if !r.Approved {
			wait = append(wait, r.Network)
		}
		if r.Unsure {
			unsure = append(unsure, r.Network)
		}
	}
	exit := st.Share.ExitNode && !st.Share.ExitNodeApproved
	if len(wait) == 0 && !exit {
		return
	}
	if strings.HasSuffix(st.DNSName, ".ts.net") {
		fmt.Printf("\nApprove it in Tailscale's admin console (%s, Edit route settings): https://login.tailscale.com/admin/machines\n", st.Hostname)
		return
	}
	lead := "Approve it in your login server."
	if len(unsure) > 0 {
		fmt.Printf("\nPackrat can't tell whether your login server has approved %s: Headscale before 0.30 may not tell the NAS.\nIf \"headscale nodes list-routes\" shows it as approved, it works and there's nothing to do.\n", strings.Join(unsure, ", "))
		lead = "Approve what isn't approved yet in your login server."
	}
	all := strings.Join(allRoutes(st.Share), ",")
	fmt.Println("\n" + lead + " For Headscale, with every route to allow (the list shows the ID):")
	fmt.Println("  0.30 or newer:\n    headscale nodes routes list\n    headscale nodes routes set ID " + all)
	fmt.Println("  before 0.30:\n    headscale nodes list-routes\n    headscale nodes approve-routes --identifier ID --routes " + all)
}

// allRoutes are the routes to approve: Headscale takes the whole list.
func allRoutes(s *tailscale.Share) []string {
	var l []string
	for _, r := range s.Routes {
		l = append(l, r.Network)
	}
	if s.ExitNode {
		l = append(l, "0.0.0.0/0", "::/0")
	}
	return l
}

// tailscaleShare is pkr tailscale share's flags; what isn't given stays.
type tailscaleShare struct {
	routes            string
	exitNode, off     bool
	setRoutes, setExt bool
}

func (s tailscaleShare) request(c *client) (tailscale.Request, error) {
	q := tailscale.Request{Action: "share"}
	if s.off {
		if s.setRoutes || s.setExt {
			return q, fmt.Errorf("--off stops sharing everything: leave out --routes and --exit-node")
		}
		return q, nil
	}
	if !s.setRoutes && !s.setExt {
		return q, fmt.Errorf("say what to share: --routes 192.168.1.0/24,… (none: no networks), --exit-node (or --exit-node=false), or --off")
	}
	var st tailscale.Status
	if _, err := c.get("/api/v1/tailscale", &st); err != nil {
		return q, err
	}
	if st.Share != nil {
		q.ExitNode = st.Share.ExitNode
		for _, r := range st.Share.Routes {
			q.Routes = append(q.Routes, r.Network)
		}
	}
	if s.setRoutes {
		if q.Routes = nil; s.routes != "none" {
			q.Routes = strings.Split(s.routes, ",")
		}
	}
	if s.setExt {
		q.ExitNode = s.exitNode
	}
	return q, nil
}

func cmdTailscaleShare(c *client, out *printer, s tailscaleShare, f poolFlags) error {
	q, err := s.request(c)
	if err != nil {
		return err
	}
	return tailscaleChange(c, out, q, f, false)
}

// cmdTailscaleChange plans, reviews and applies setup, up, down, remove.
func cmdTailscaleChange(c *client, out *printer, action, loginServer string, authKey bool, f poolFlags, wait bool) error {
	q := tailscale.Request{Action: action, LoginServer: loginServer}
	if authKey {
		if action != "up" {
			return fmt.Errorf("--auth-key is for pkr tailscale up")
		}
		k, _ := readSecret("Auth key (tskey-…, from the Tailscale admin console): ")
		if q.AuthKey = strings.TrimSpace(k); q.AuthKey == "" {
			return fmt.Errorf("no auth key given")
		}
	}
	return tailscaleChange(c, out, q, f, wait)
}

// tailscaleChange plans, reviews and applies a change.
func tailscaleChange(c *client, out *printer, q tailscale.Request, f poolFlags, wait bool) error {
	action := q.Action
	var pl tailscale.Plan
	if err := c.post("/api/v1/tailscale/plan", q, &pl); err != nil {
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
	var res tailscale.Result
	if err := c.post("/api/v1/tailscale/apply", q, &res); err != nil {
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
				fmt.Println("\nNext, sign in: pkr tailscale up")
			}
		}
		return nil
	}
	st := res.Status
	switch {
	case st == nil:
	case action == "share":
		if len(q.Routes) == 0 && !q.ExitNode {
			fmt.Println("\nThe NAS shares nothing with the tailnet now.")
			return nil
		}
		fmt.Println("\nShared.")
		if st.Share != nil && st.Share.Problem != "" {
			fmt.Println("It doesn't work yet: " + st.Share.Problem)
		}
		printApproval(st)
	case st.State == "Running":
		fmt.Printf("\nConnected: %s (%s)\n", st.DNSName, strings.Join(st.Addresses, " "))
	case st.AuthURL != "":
		fmt.Println("\nSign in to add this NAS to your tailnet: " + st.AuthURL)
		fmt.Println("Waiting for the sign-in (Ctrl-C stops waiting; the link stays valid: pkr tailscale shows it)…")
		for range 180 {
			time.Sleep(5 * time.Second)
			var now tailscale.Status
			if _, err := c.get("/api/v1/tailscale", &now); err == nil && now.State == "Running" {
				fmt.Printf("Connected: %s (%s)\n", now.DNSName, strings.Join(now.Addresses, " "))
				return nil
			}
		}
		fmt.Fprintln(os.Stderr, "Still not signed in.")
	case action == "down":
		fmt.Println("\nDisconnected. Connect again with: pkr tailscale up")
	default:
		fmt.Printf("\nNot connected: Tailscale's state is %s.\n", dash(st.State))
		for _, h := range st.Health {
			fmt.Println("Tailscale says: " + h)
		}
		if strings.TrimSpace(res.Output) != "" {
			fmt.Println(strings.TrimSpace(res.Output))
		}
	}
	return nil
}
