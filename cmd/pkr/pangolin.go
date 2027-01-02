package main

import (
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"

	"packrat/internal/pangolin"
)

// cmdPangolin shows the Pangolin site (Network › Services); resources:
// the resources table only.
func cmdPangolin(c *client, out *printer, resourcesOnly bool) error {
	var st pangolin.Status
	body, err := c.get("/api/v1/pangolin", &st)
	if err != nil || out.raw(body) {
		return err
	}
	if !resourcesOnly {
		state := "not connected"
		switch {
		case st.Job != nil:
			state = fmt.Sprintf("%s (job %d)", st.Job.Title, st.Job.ID)
		case st.Connected && !st.Installed && st.External == nil:
			state = "Newt isn't installed: pkr pangolin connect again"
		case st.Tunnel == "up" && st.UpSince == nil:
			state = "connected, the tunnel is up"
		case st.Tunnel == "up":
			state = "connected, the tunnel is up since " + st.UpSince.Local().Format("Jan 2 15:04")
		case st.Tunnel == "down":
			state = "the tunnel is down"
			if st.DownSince != nil {
				state += " since " + st.DownSince.Local().Format("Jan 2 15:04")
			}
			if !st.Running {
				state += " (" + st.Unit + " isn't running)"
			}
		}
		rows := [][]string{{"Pangolin", state}}
		if st.LastError != "" {
			rows = append(rows, []string{"Newt said", st.LastError})
		}
		if st.Connected {
			unit := st.Unit
			if e := st.External; e != nil {
				unit += " (set up outside Packrat"
				if e.Program != "" {
					unit += ": " + e.Program
				}
				unit += ")"
			}
			rows = append(rows, []string{"Endpoint", st.Endpoint}, []string{"Newt ID", st.NewtID}, []string{"Runs as", unit})
			if e := st.External; e != nil && e.Version != "" {
				rows = append(rows, []string{"Newt", e.Version})
			}
		}
		if st.Version != "" && st.External == nil {
			v := st.Version
			if st.UpdateAvailable {
				v += " (this Packrat installs " + st.Available + ": pkr pangolin update)"
			}
			rows = append(rows, []string{"Newt", v})
		}
		if a := st.API; a != nil {
			api := a.URL + " · organization " + a.Org
			if a.Error != "" {
				api += " (" + a.Error + ")"
			}
			rows = append(rows, []string{"API", api})
			if a.SiteName != "" {
				rows = append(rows, []string{"Site", fmt.Sprintf("%s (ID %d)%s", a.SiteName, a.SiteID, map[bool]string{true: ", online", false: ", offline"}[a.SiteOnline])})
			}
		}
		out.table(rows)
	}
	if a := st.API; a != nil && a.Error == "" {
		if !resourcesOnly {
			fmt.Println()
		}
		rr := [][]string{{"ID", "PUBLIC NAME", "GOES TO", "SIGN-IN"}}
		for _, r := range a.Resources {
			name := r.Host
			if name == "" {
				name = fmt.Sprintf("%s (%s port %d)", r.Name, r.Mode, r.ProxyPort)
			}
			to := []string{}
			for _, t := range r.Targets {
				to = append(to, t.Scheme+"://"+net.JoinHostPort(t.Host, strconv.Itoa(t.Port)))
			}
			sign := strings.Join(r.SignIn, ", ")
			if sign == "" {
				sign = "off"
			}
			if r.Self && r.Open {
				sign += " (Packrat's web UI, open to anyone)"
			}
			rr = append(rr, []string{strconv.Itoa(r.ID), name, dash(strings.Join(to, ", ")), sign})
		}
		if len(a.Resources) == 0 {
			fmt.Println("This site publishes nothing yet: pkr pangolin publish NAME --to HOST:PORT")
		} else {
			out.table(rr)
		}
	} else if resourcesOnly && st.API == nil {
		return fmt.Errorf("save a Pangolin API key first: pkr pangolin key --api-url URL --org ID")
	}
	if resourcesOnly {
		return nil
	}
	if e := st.External; e != nil && st.Job == nil {
		switch {
		case e.Missing:
			fmt.Println("\n" + e.Unit + " isn't on this system any more: pkr pangolin disconnect forgets it")
		case e.TakeOver:
			fmt.Println("\nPackrat shows this site and publishes through it, and leaves " + e.Unit + " as it is. Run it as Packrat's own Newt (no privileges, updated with Packrat): pkr pangolin take-over")
		default:
			fmt.Println("\nPackrat shows this site and publishes through it, and leaves " + e.Unit + " as it is. It can't take it over: " + e.WhyNot + ".")
		}
	}
	for _, o := range st.Others {
		if o.Running {
			fmt.Printf("\nAnother Newt runs outside Packrat, as %s (site %s)%s.\n", o.Unit, dash(o.NewtID), map[bool]string{true: ": the same site, so the two fight over its tunnel. Stop " + o.Unit, false: ""}[o.NewtID == st.NewtID])
		}
	}
	if !st.Connected && st.Supported && st.Job == nil {
		fmt.Println("\nConnect it, from the site's endpoint, Newt ID and secret in Pangolin's dashboard (Sites › Add site, Newt): pkr pangolin connect")
	}
	return nil
}

// cmdPangolinLog prints Newt's log.
func cmdPangolinLog(c *client, out *printer) error {
	var l struct {
		Unit  string   `json:"unit"`
		Lines []string `json:"lines"`
	}
	body, err := c.get("/api/v1/pangolin/log", &l)
	if err != nil || out.raw(body) {
		return err
	}
	for _, s := range l.Lines {
		fmt.Println(s)
	}
	if len(l.Lines) == 0 {
		fmt.Println(l.Unit + " has logged nothing.")
	}
	return nil
}

type pangolinFlags struct {
	endpoint, newtID, apiURL, org, hostHeader, signIn, domain *string
	https, forget                                             *bool
	httpsSet                                                  bool
}

// with says whether --https was given: edit keeps what it is otherwise.
func (f pangolinFlags) with(httpsSet bool) pangolinFlags {
	f.httpsSet = httpsSet
	return f
}

// cmdPangolinChange plans, reviews and applies a change.
func cmdPangolinChange(c *client, out *printer, action, arg, to string, pf pangolinFlags, f poolFlags, wait bool) error {
	q := pangolin.Request{Action: action}
	switch action {
	case "connect":
		q.Endpoint, q.NewtID = *pf.endpoint, *pf.newtID
		if q.Endpoint == "" || q.NewtID == "" {
			fmt.Print("Paste the newt command Pangolin's dashboard shows for the site (newt --id … --secret … --endpoint …): ")
			q.Paste = readLine()
		} else {
			s, _ := readSecret("The site's secret (Enter keeps the saved one, for the same site): ")
			q.Secret = strings.TrimSpace(s)
		}
	case "key":
		if *pf.forget {
			q.Action = "forget-key"
			break
		}
		if q.APIURL, q.Org = *pf.apiURL, *pf.org; q.APIURL == "" || q.Org == "" {
			return fmt.Errorf("give --api-url (https://api.example.com/v1) and --org (the organization's ID)")
		}
		k, _ := readSecret("API key (Pangolin › API keys, Enter reuses the key only for the same API address): ")
		q.APIKey = strings.TrimSpace(k)
	case "publish", "edit", "unpublish":
		if action == "publish" {
			if q.Name = arg; arg == "" || to == "" {
				return fmt.Errorf("usage: pkr pangolin publish NAME --to HOST:PORT")
			}
			q.Domain = *pf.domain
		} else {
			id, err := strconv.Atoi(arg)
			if err != nil {
				return fmt.Errorf("usage: pkr pangolin %s ID (from pkr pangolin resources)", action)
			}
			q.ResourceID = id
		}
		q.To, q.HTTPS = to, *pf.https
		if action == "edit" && (to == "" || !pf.httpsSet) { // what isn't given stays
			var st pangolin.Status
			if _, err := c.get("/api/v1/pangolin", &st); err != nil {
				return err
			}
			if st.API != nil {
				for _, r := range st.API.Resources {
					if r.ID == q.ResourceID && len(r.Targets) > 0 {
						t := r.Targets[0]
						if to == "" {
							q.To = net.JoinHostPort(t.Host, strconv.Itoa(t.Port))
						}
						if !pf.httpsSet {
							q.HTTPS = t.Scheme == "https"
						}
					}
				}
			}
		}
		if *pf.hostHeader != "" {
			h := *pf.hostHeader
			q.HostHeader = &h
		}
		s, err := ztOnOff("sign-in", *pf.signIn)
		if err != nil {
			return err
		}
		q.SignIn = s
	}
	var pl pangolin.Plan
	if err := c.post("/api/v1/pangolin/plan", q, &pl); err != nil {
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
		fmt.Println("What Packrat will do:")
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
	var res pangolin.Result
	if err := c.post("/api/v1/pangolin/apply", q, &res); err != nil {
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
	switch q.Action {
	case "connect", "restart", "take-over":
		fmt.Println("\nNewt is starting; pkr pangolin shows when the tunnel is up.")
	case "disconnect":
		fmt.Println("\nDisconnected.")
	case "key":
		fmt.Println("\nSaved. pkr pangolin resources lists what this site publishes.")
	case "forget-key":
		fmt.Println("\nThe API key is forgotten.")
	case "publish", "edit":
		fmt.Println("\nDone. Pangolin takes a few seconds to answer for it.")
	case "unpublish":
		fmt.Println("\nIt's no longer published.")
	}
	return nil
}
