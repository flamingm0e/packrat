package main

import (
	"fmt"
	"strconv"
	"strings"

	"packrat/internal/proxy"
)

// pkr proxy signin: Network › Reverse proxy › Sign-in in front of apps
// (Phase 25), and a name's --signin.

type signinFlags struct {
	who, header, skip, client, app, provider, lasts *string
	none, tell, key, noKey                          *bool
}

// rule reads a name's sign-in from the flags; nil: none given.
func (f signinFlags) rule() (*proxy.Rule, error) {
	if *f.none {
		if *f.who != "" || *f.tell || *f.header != "" || *f.skip != "" {
			return nil, fmt.Errorf("--no-signin goes alone")
		}
		return &proxy.Rule{}, nil
	}
	if *f.who == "" {
		if *f.tell || *f.header != "" || *f.skip != "" {
			return nil, fmt.Errorf("--tell-user, --user-header and --skip-paths go with --signin WHO")
		}
		return nil, nil
	}
	if *f.header != "" && !*f.tell {
		return nil, fmt.Errorf("--user-header goes with --tell-user")
	}
	r := &proxy.Rule{Require: true}
	r.Tell, r.Header = *f.tell, *f.header
	if *f.who == "anyone" {
		r.Anyone = true
	} else {
		for _, w := range strings.Split(*f.who, ",") {
			w = strings.TrimSpace(w)
			if g, ok := strings.CutPrefix(w, "group:"); ok {
				r.Groups = append(r.Groups, g)
			} else if w != "" {
				r.People = append(r.People, w)
			}
		}
	}
	if *f.skip != "" {
		r.Skip = strings.Split(*f.skip, ",")
	}
	return r, nil
}

// lastsHours reads 24h, 7d or a number of hours.
func lastsHours(s string) (int, error) {
	mult := 1
	n := strings.TrimSuffix(s, "h")
	if d, ok := strings.CutSuffix(s, "d"); ok {
		n, mult = d, 24
	}
	v, err := strconv.Atoi(n)
	if err != nil || v < 1 || v > 10000 {
		return 0, fmt.Errorf("--lasts is 24h to 30d")
	}
	return v * mult, nil
}

func lastsText(h int) string {
	if h > 24 && h%24 == 0 {
		return strconv.Itoa(h/24) + " days"
	}
	return strconv.Itoa(h) + " hours"
}

func signinWho(r proxy.Route) string {
	switch {
	case r.Self:
		return "Packrat's own"
	case r.Signin == nil:
		return "not asked"
	case r.Signin.Anyone:
		return "anyone who can sign in"
	}
	var s []string
	for _, g := range r.Signin.Groups {
		s = append(s, "group "+g)
	}
	return strings.Join(append(s, r.Signin.People...), ", ")
}

func signinState(s *proxy.SigninStatus) string {
	switch {
	case !s.Running:
		return "not running: the names that require it are closed"
	case s.Answers != nil && !*s.Answers:
		return "running, but the provider doesn't answer (" + s.Error + "): nobody new can sign in"
	}
	return "running"
}

func cmdProxySignin(c *client, out *printer, args []string, f signinFlags, pf poolFlags, wait bool) error {
	switch at(args, 0) {
	case "", "show":
		return showSignin(c, out)
	case "people":
		var d proxy.Directory
		body, err := c.get("/api/v1/proxy/people", &d)
		if err != nil || out.raw(body) {
			return err
		}
		rows := [][]string{{"GROUP", "NAME", "PEOPLE"}}
		for _, g := range d.Groups {
			rows = append(rows, []string{"group:" + g.Name, g.Label, strconv.Itoa(g.People)})
		}
		out.table(rows)
		fmt.Println()
		rows = [][]string{{"PERSON", "NAME"}}
		unverified := false
		for _, p := range d.People {
			n := p.Name
			if !p.Verified {
				unverified = true
				n += "  (address not verified in Pocket ID: can't sign in here)"
			}
			rows = append(rows, []string{p.Email, n})
		}
		out.table(rows)
		if unverified {
			fmt.Println("\nTo verify an address, " + proxy.VerifyHow)
		}
		return nil
	case "off":
		return cmdProxyChange(c, out, proxy.Request{Action: "signin-off"}, pf, false)
	case "set":
	default:
		return fmt.Errorf("usage: pkr proxy signin [set URL --client-id ID | people | off]")
	}
	var st proxy.Status
	if _, err := c.get("/api/v1/proxy", &st); err != nil {
		return err
	}
	// what isn't given stays as it is
	s := proxy.Setup{Issuer: at(args, 1), ClientID: *f.client, Provider: *f.provider, NoAPIKey: *f.noKey}
	if was := st.Signin; was != nil {
		if s.Issuer == "" {
			s.Issuer = was.Issuer
		}
		if s.ClientID == "" {
			s.ClientID = was.ClientID
		}
		if s.Provider == "" {
			s.Provider = was.Provider
		}
		s.Hours, s.AppClient = was.Hours, was.AppClient
	}
	switch *f.app {
	case "":
	case "none":
		s.AppClient = ""
	default:
		s.AppClient = *f.app
	}
	if s.Issuer == "" || s.ClientID == "" {
		return fmt.Errorf("usage: pkr proxy signin set https://id.example.com --client-id ID [--app-client ID|none] [--lasts 24h…30d] [--provider pocket-id|oidc] [--api-key|--no-api-key]")
	}
	if *f.key && *f.noKey {
		return fmt.Errorf("one of --api-key and --no-api-key")
	}
	if *f.lasts != "" {
		h, err := lastsHours(*f.lasts)
		if err != nil {
			return err
		}
		s.Hours = h
	}
	prompt := "Client secret: "
	if st.Signin != nil {
		prompt = "Client secret (empty: keep the saved one): "
	}
	k, err := readSecret(prompt)
	if err != nil {
		return err
	}
	s.ClientSecret = strings.TrimSpace(k)
	if *f.key {
		if k, err = readSecret("Pocket ID API key (users:read and groups:read): "); err != nil {
			return err
		}
		s.APIKey = strings.TrimSpace(k)
	}
	return cmdProxyChange(c, out, proxy.Request{Action: "signin", Setup: &s}, pf, wait)
}

func showSignin(c *client, out *printer) error {
	var st proxy.Status
	body, err := c.get("/api/v1/proxy", &st)
	if err != nil || out.raw(body) {
		return err
	}
	callbacks := st.Callbacks
	if s := st.Signin; s == nil {
		fmt.Println("Sign-in in front of apps isn't set up. Add a client at your provider with these callback addresses, then: pkr proxy signin set https://id.example.com --client-id ID")
	} else {
		if s.Provider == proxy.OIDC {
			callbacks = st.CallbacksEach
		}
		key := "not saved"
		if s.Key {
			key = "saved"
		}
		app := "none"
		if s.AppClient != "" {
			app = s.AppClient
		}
		out.kv([][2]string{{"Sign-in", signinState(s)}, {"Provider", s.Issuer}, {"Client ID", s.ClientID}, {"Phone app's client ID", app}, {"A sign-in lasts", lastsText(s.Hours)},
			{"API key", key}, {"oauth2-proxy", s.Version}, {"Names that require it", strconv.Itoa(s.Names)}})
		fmt.Println("\nCallback addresses the provider must allow:")
	}
	for _, cb := range callbacks {
		fmt.Println("  " + cb)
	}
	return nil
}
