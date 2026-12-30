package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"packrat/internal/proxy"
)

// pkr proxy: Network › Reverse proxy (Phase 10).

func cmdProxy(c *client, out *printer) error {
	var st proxy.Status
	body, err := c.get("/api/v1/proxy", &st)
	if err != nil || out.raw(body) {
		return err
	}
	state := "off"
	switch {
	case st.On && st.Running:
		state = "on"
	case st.On:
		state = "on, but Caddy isn't running"
	}
	out.kv([][2]string{{"Reverse proxy", state}})
	if len(st.Holders) > 0 {
		fmt.Println("\nAnother program uses port 80 or 443: " + proxy.HolderText(st.Holders) + ".")
		if !st.On {
			fmt.Println("Packrat won't start its proxy beside it.")
		}
	}
	if st.Job != nil {
		fmt.Printf("\n%s: job %d\n", st.Job.Title, st.Job.ID)
	}
	if !st.On {
		if len(st.Holders) == 0 && st.Supported && st.Job == nil {
			fmt.Println("\nTurn it on, after a review: pkr proxy on")
		}
		return nil
	}
	rows := [][]string{{"NAME", "GOES TO", "CERTIFICATE"}}
	if st.Signin != nil {
		rows[0] = append(rows[0], "SIGN-IN")
	}
	var failed []proxy.Route
	for _, r := range st.Routes {
		cert := map[string]string{"home": "home only", "dns": "public, by DNS"}[r.Cert]
		if cert == "" {
			cert = "public"
		}
		switch {
		case r.Issuing:
			cert += " · getting it now"
		case r.ValidUntil != nil:
			cert += " · valid to " + r.ValidUntil.Local().Format("2 Jan 2006")
		case r.CertError != "":
			cert += " · failed"
		default:
			cert += " · not issued yet"
		}
		if r.CertError != "" && !r.Issuing {
			failed = append(failed, r)
		}
		row := []string{r.Name, r.To, cert}
		if st.Signin != nil {
			row = append(row, signinWho(r))
		}
		rows = append(rows, row)
	}
	fmt.Println()
	out.table(rows)
	for _, r := range failed {
		fmt.Printf("\n%s: the last attempt (%s) failed: %s\nPackrat tries again within the hour, or now: pkr proxy renew %s\n", r.Name, r.Tried.Local().Format("2 Jan 15:04"), r.CertError, r.Name)
	}
	if st.DNS != nil {
		how := "its own token"
		if st.DNS.SameAsDDNS {
			how = "Dynamic DNS's token"
		}
		fmt.Printf("\nNames proved with DNS: %s, with %s.\n", map[string]string{"cloudflare": "Cloudflare", "duckdns": "DuckDNS"}[st.DNS.Provider], how)
	}
	if s := st.Signin; s != nil {
		fmt.Printf("\nSign-in: %s, %s. More: pkr proxy signin\n", s.Issuer, signinState(s))
	}
	if len(st.DNSLeftovers) > 0 {
		fmt.Println("\nTXT records Packrat couldn't remove (it tries again hourly for a day; or delete them at the provider): " + strings.Join(st.DNSLeftovers, ", "))
	}
	if st.RootCA {
		fmt.Println("\nHome-only names: devices trust them with Caddy's root certificate (pkr proxy root --out FILE).")
	}
	return nil
}

// cmdProxyChange: on, off, add, remove.
func cmdProxyChange(c *client, out *printer, q proxy.Request, f poolFlags, wait bool) error {
	var pl proxy.Plan
	if err := c.post("/api/v1/proxy/plan", q, &pl); err != nil {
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
	var res proxy.Result
	if err := c.post("/api/v1/proxy/apply", q, &res); err != nil {
		return err
	}
	// with --json: one JSON value, the result (or, with --wait, the
	// finished job), and no text around it (#303)
	if out.json {
		if res.Job != nil && wait {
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
	fmt.Println("\nDone.")
	return nil
}

// cmdProxyRoot writes Caddy's root certificate (to a file, or stdout).
func cmdProxyRoot(c *client, outFile string) error {
	b, err := c.get("/api/v1/proxy/root.crt", nil)
	if err != nil {
		return err
	}
	if outFile == "" {
		_, err = os.Stdout.Write(b)
		return err
	}
	if err := os.WriteFile(outFile, b, 0o644); err != nil {
		return err
	}
	fmt.Printf("Caddy's root certificate is in %s. Install it on your devices as a trusted root to trust the home-only names.\n", outFile)
	return nil
}

// cmdProxyDNS sets up the DNS provider that proves names (asking for its
// token unless --same-as-ddns), or turns it off.
func cmdProxyDNS(c *client, out *printer, provider string, same bool) error {
	q := proxy.DNSRequest{Provider: provider, SameAsDDNS: same}
	switch provider {
	case "off":
		q = proxy.DNSRequest{}
	case "cloudflare", "duckdns":
		if !same {
			k, err := readSecret(map[string]string{"duckdns": "DuckDNS token", "cloudflare": "Cloudflare API token (Zone · DNS · Edit)"}[provider] + " (empty: keep the saved one): ")
			if err != nil {
				return err
			}
			q.Token = strings.TrimSpace(k)
		}
	default:
		return fmt.Errorf("usage: pkr proxy dns cloudflare|duckdns [--same-as-ddns] | pkr proxy dns off")
	}
	var st proxy.Status
	body, err := c.postRaw("/api/v1/proxy/dns", q, &st)
	if err != nil || out.raw(body) {
		return err
	}
	if q.Provider == "" {
		out.say("Names are no longer proved with DNS; the provider's token is removed.", false)
		return nil
	}
	out.say("Saved. Add a name with --by-dns: pkr proxy add NAME --to HOST:PORT --by-dns", false)
	return nil
}

// cmdProxyRenew asks for a name's certificate now.
func cmdProxyRenew(c *client, out *printer, name string) error {
	if name == "" {
		return fmt.Errorf("usage: pkr proxy renew NAME")
	}
	var st proxy.Status
	body, err := c.postRaw("/api/v1/proxy/renew", map[string]string{"name": name}, &st)
	if err != nil || out.raw(body) {
		return err
	}
	out.say("Packrat is getting the certificate for "+name+" now; see how it went with: pkr proxy", false)
	return nil
}
