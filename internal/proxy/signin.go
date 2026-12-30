package proxy

// Sign-in in front of apps (Phase 25, owner 2026-12-29; design
// canvas/proxy-signin): a name can ask for a sign-in with Pocket ID, or
// another OpenID Connect provider, before Caddy passes anything on. One
// oauth2-proxy, run by Packrat, does the signing in for every name; Caddy
// asks it who a visitor is and decides whether that one may come in.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/steps"
	"packrat/internal/sys"
)

const (
	// PocketID is the provider whose groups and people Packrat can list.
	PocketID = "pocket-id"
	// OIDC is any other OpenID Connect provider.
	OIDC = "oidc"
	// How long a sign-in lasts, in hours (Q87): 24 hours to 30 days.
	MinHours, MaxHours = 24, 30 * 24
	// UserHeader is the header that names the user, unless changed.
	UserHeader = "Remote-User"

	signinTask  = "install-signin"
	signinKeep  = time.Minute     // how long the provider's answer is kept
	signinFirst = 2 * time.Second // how long a read waits for the first one
)

// Setup is the provider, for the action signin.
type Setup struct {
	Provider string `json:"provider"` // pocket-id (the default) or oidc
	Issuer   string `json:"issuer"`
	ClientID string `json:"client_id"`
	// AppClient is a phone app's client; empty: none.
	AppClient string `json:"app_client,omitempty"`
	// ClientSecret and APIKey are kept root only and never shown again;
	// left out, the saved ones stay. NoAPIKey removes the saved key.
	ClientSecret string `json:"client_secret,omitempty"`
	APIKey       string `json:"api_key,omitempty"`
	NoAPIKey     bool   `json:"no_api_key,omitempty"`
	Hours        int    `json:"hours,omitempty"` // 24 (the default) to 720
}

// Rule is a name's sign-in, for add and set.
type Rule struct {
	// Require: false takes the sign-in away.
	Require bool `json:"require"`
	config.RouteSignin
}

// SigninStatus is how signing in is set up.
type SigninStatus struct {
	config.ProxySignin
	Key       bool   `json:"key"` // an API key is saved
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	Version   string `json:"version,omitempty"`
	// Answers: the provider does (nil: not known yet); Error says why not.
	Answers *bool  `json:"answers,omitempty"`
	Error   string `json:"error,omitempty"`
	Names   int    `json:"names"` // how many names require it
}

// OpenPort is a port that reaches a name's app without its sign-in.
type OpenPort struct {
	Port  int    `json:"port"`
	Stack string `json:"stack,omitempty"` // the stack that publishes it
}

// Person and Group are Pocket ID's, to choose from.
type Person struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Verified bool   `json:"verified"` // the address; oauth2-proxy refuses one that isn't
}

type Group struct {
	Name   string `json:"name"`  // what a rule holds
	Label  string `json:"label"` // what people call it
	People int    `json:"people"`
}

// Directory is GET /api/v1/proxy/people.
type Directory struct {
	Groups []Group  `json:"groups"`
	People []Person `json:"people"`
}

var (
	issuerURL = regexp.MustCompile(`^https://[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?(/[A-Za-z0-9._~/-]*)?$`)
	clientID  = regexp.MustCompile(`^[A-Za-z0-9._~:/@+=-]{1,200}$`)
	secretish = regexp.MustCompile(`^[\x21-\x7e]{1,512}$`)
	emailAddr = regexp.MustCompile(`^[a-z0-9.!#$%&'*+/=?^_|~-]+@[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
	headerKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*(-[A-Za-z0-9]+){1,4}$`)
	skipPath  = regexp.MustCompile(`^(/[A-Za-z0-9._~@:+-]+)+(/|/\*)?$`)
)

// ---- a name's rule -------------------------------------------------------------

// ruleFor checks a rule for a name that goes to `to`. nil: no sign-in.
func (m *Manager) ruleFor(c *config.Proxy, name, to string, q *Rule) (*config.RouteSignin, error) {
	if q == nil || !q.Require {
		return nil, nil
	}
	if c.Signin == nil {
		return nil, inputErr("set up sign-in first (pkr proxy signin set)")
	}
	if u, err := url.Parse(c.Signin.Issuer); err == nil && u.Hostname() == name {
		return nil, inputErr("%s is where people sign in: it can't ask for a sign-in itself", name)
	}
	if m.selfUpstream(to) {
		return nil, inputErr("%s goes to Packrat, which has a login of its own: that one stays, so a problem with the provider can't lock you out of the NAS", name)
	}
	r := &config.RouteSignin{Anyone: q.Anyone, Tell: q.Tell}
	if !q.Anyone {
		for _, g := range q.Groups {
			g = strings.TrimSpace(g)
			if g == "" || len(g) > 255 || strings.ContainsFunc(g, func(x rune) bool { return x == ',' || unicode.IsControl(x) }) {
				return nil, inputErr("%q can't be used as a group: a name without commas", g)
			}
			if !slices.Contains(r.Groups, g) {
				r.Groups = append(r.Groups, g)
			}
		}
		for _, p := range q.People {
			p = strings.ToLower(strings.TrimSpace(p))
			if len(p) > 254 || !emailAddr.MatchString(p) {
				return nil, inputErr("%q isn't an email address: people are chosen by theirs", p)
			}
			if !slices.Contains(r.People, p) {
				r.People = append(r.People, p)
			}
		}
		if len(r.Groups)+len(r.People) == 0 {
			return nil, inputErr("say who may open %s: groups, people, or anyone the provider lets sign in", name)
		}
	}
	if q.Tell {
		r.Header = strings.TrimSpace(q.Header)
		if r.Header == "" {
			r.Header = UserHeader
		}
		if !headerKey.MatchString(r.Header) || len(r.Header) > 60 {
			return nil, inputErr("the header is a name like Remote-User or X-WebAuth-User")
		}
		r.Header = http.CanonicalHeaderKey(r.Header)
		if slices.Contains([]string{"Remote-Email", "Remote-Groups"}, r.Header) || strings.HasPrefix(r.Header, "X-Auth-Request-") || strings.HasPrefix(r.Header, "X-Forwarded-") || slices.Contains([]string{"X-Real-Ip", "Content-Type", "Content-Length", "Transfer-Encoding", "Accept-Encoding", "Accept-Language", "User-Agent", "If-None-Match", "If-Modified-Since"}, r.Header) {
			return nil, inputErr("%s is used for something else: choose another header for the username", r.Header)
		}
	}
	for _, p := range q.Skip {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if len(p) > 200 || !skipPath.MatchString(p) || slices.ContainsFunc(strings.Split(p, "/"), func(s string) bool { return s == "." || s == ".." }) {
			return nil, inputErr("%q isn't a path that can skip the sign-in: like /api/health, or /api/webhook/* for all below it", p)
		}
		if l := strings.ToLower(p); l == "/oauth2" || strings.HasPrefix(l, "/oauth2/") {
			return nil, inputErr("/oauth2 is where the sign-in itself lives")
		}
		if !slices.Contains(r.Skip, p) {
			r.Skip = append(r.Skip, p)
		}
	}
	return r, nil
}

// selfUpstream: to is Packrat's own web UI.
func (m *Manager) selfUpstream(to string) bool {
	host, port, ok := hostPort(to)
	if !ok || m.SelfPort == 0 || port != m.SelfPort {
		return false
	}
	return loopback(host)
}

func hostPort(to string) (string, int, bool) {
	to = strings.TrimPrefix(to, "https://")
	i := strings.LastIndexByte(to, ':')
	if i < 0 {
		return "", 0, false
	}
	p, err := strconv.Atoi(to[i+1:])
	return strings.Trim(to[:i], "[]"), p, err == nil
}

func loopback(host string) bool {
	a, err := netip.ParseAddr(host)
	return host == "localhost" || err == nil && a.IsLoopback()
}

func sameRule(a, b *config.RouteSignin) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// ruleText is a rule for people.
func ruleText(r *config.RouteSignin) string {
	if r == nil {
		return "no sign-in"
	}
	if r.Anyone {
		return "anyone the provider lets sign in"
	}
	var s []string
	if len(r.Groups) > 0 {
		w := "the group "
		if len(r.Groups) > 1 {
			w = "the groups "
		}
		s = append(s, w+strings.Join(r.Groups, ", "))
	}
	if len(r.People) > 0 {
		s = append(s, strings.Join(r.People, ", "))
	}
	return strings.Join(s, " and ")
}

// ruleFlags is a rule as pkr takes it.
func ruleFlags(r *config.RouteSignin) string {
	if r == nil {
		return " --no-signin"
	}
	who := []string{}
	for _, g := range r.Groups {
		who = append(who, "group:"+g)
	}
	who = append(who, r.People...)
	w := strings.Join(who, ",")
	if r.Anyone {
		w = "anyone"
	}
	if strings.ContainsFunc(w, func(x rune) bool {
		return !strings.ContainsRune("@.,:_+-", x) && !unicode.IsLetter(x) && !unicode.IsDigit(x)
	}) {
		w = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
	}
	s := " --signin " + w
	if r.Tell {
		s += " --tell-user"
		if r.Header != UserHeader {
			s += " --user-header " + r.Header
		}
	}
	if len(r.Skip) > 0 {
		s += " --skip-paths '" + strings.Join(r.Skip, ",") + "'"
	}
	return s
}

// unverifiedWarning names the people a rule may let in whom oauth2-proxy
// refuses, because Pocket ID doesn't have their address as verified. r nil:
// everyone. "": nobody.
func unverifiedWarning(d *Directory, r *config.RouteSignin) string {
	var who []string
	chosen := r != nil && !r.Anyone && len(r.Groups) == 0
	for _, p := range d.People {
		if !p.Verified && (!chosen || slices.Contains(r.People, p.Email)) {
			who = append(who, p.Name)
		}
	}
	if len(who) == 0 {
		return ""
	}
	n := len(who)
	if n > 5 {
		who = append(who[:5], fmt.Sprintf("%d more", n-5))
	}
	return "Pocket ID doesn't have the email address of " + strings.Join(who, ", ") + " as verified, so signing in is refused. To fix it, " + VerifyHow
}

// ruleNotes says what a new rule means.
func (m *Manager) ruleNotes(ctx context.Context, st *Status, c *config.Proxy, name, to string, r *config.RouteSignin) (notes, warnings []string) {
	if r == nil {
		return []string{name + " no longer asks for a sign-in: anyone who reaches it can open the app."}, nil
	}
	notes = append(notes, name+" asks for a sign-in, and then opens for "+ruleText(r)+".",
		providerTitle(c.Signin.Provider)+" must allow the callback address "+m.callback(c.Signin.Provider, name)+", or signing in fails there.")
	if r.Tell {
		notes = append(notes, "The app gets the username in "+r.Header+", with Remote-Email and Remote-Groups. Turn on proxy authentication in the app too.")
	}
	if len(r.Skip) > 0 {
		warnings = append(warnings, "Anyone who reaches "+name+" can open "+strings.Join(r.Skip, ", ")+" without signing in.")
	}
	if key := m.savedKey(); key != "" && c.Signin.Provider == PocketID {
		// a help, not a condition: without an answer the change goes on
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if d, err := m.directory(ctx, c.Signin.Issuer, key); err == nil {
			if w := unverifiedWarning(d, r); w != "" {
				warnings = append(warnings, w)
			}
		}
	}
	if o := st.openPort(to); o != nil {
		w := "Port " + strconv.Itoa(o.Port) + " is open on your network: whoever uses it instead of the name skips the sign-in"
		if r.Tell {
			w += ", and can claim to be any user"
		}
		w += "."
		if o.Stack != "" {
			w += fmt.Sprintf(" To close it, publish it as 127.0.0.1:%d:… in the compose file of the stack %s.", o.Port, o.Stack)
		}
		warnings = append(warnings, w)
	}
	return notes, warnings
}

// openPort: the port a protected name goes to, when others on the network
// reach it too.
func (st *Status) openPort(to string) *OpenPort {
	host, port, ok := hostPort(to)
	if !ok {
		return nil
	}
	for _, a := range st.Apps {
		// the apps are what containers publish beyond the NAS itself
		if _, p, ok := hostPort(a.To); ok && p == port && a.docker && loopback(host) {
			return &OpenPort{Port: port, Stack: a.Stack}
		}
	}
	if loopback(host) && !slices.Contains(st.openPorts, port) {
		return nil
	}
	return &OpenPort{Port: port}
}

// openListeners reads `ss -Hltnp`: the ports others reach too, and all.
func openListeners(out string) (open, all []int) {
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 4 {
			continue
		}
		i := strings.LastIndexByte(f[3], ':')
		if i < 0 {
			continue
		}
		addr, _, _ := strings.Cut(strings.Trim(f[3][:i], "[]"), "%")
		p, err := strconv.Atoi(f[3][i+1:])
		if err != nil {
			continue
		}
		all = append(all, p)
		if !loopback(addr) {
			open = append(open, p)
		}
	}
	return open, all
}

// ---- callbacks -----------------------------------------------------------------

func providerTitle(p string) string {
	if p == PocketID {
		return "Pocket ID"
	}
	return "The provider"
}

// callback is the address the provider sends people back to. Pocket ID
// takes one for a whole domain; others are given each name's own.
func (m *Manager) callback(provider, name string) string {
	if _, parent, ok := strings.Cut(name, "."); ok && provider != OIDC && strings.Contains(parent, ".") {
		name = "*." + parent
	}
	return "https://" + name + "/oauth2/callback"
}

func (m *Manager) callbacks(c *config.Proxy, provider string) []string {
	out, idp := []string{}, ""
	if c.Signin != nil {
		if u, err := url.Parse(c.Signin.Issuer); err == nil {
			idp = u.Hostname()
		}
	}
	for _, r := range c.Routes {
		if m.selfUpstream(r.To) || r.Name == idp { // never ask for a sign-in
			continue
		}
		if cb := m.callback(provider, r.Name); !slices.Contains(out, cb) {
			out = append(out, cb)
		}
	}
	slices.Sort(out)
	return out
}

// ---- the Caddyfile -------------------------------------------------------------

// reLiteral is s as a regular expression that matches only s, with nothing
// in it that a Caddyfile reads as its own (braces, quotes, spaces).
func reLiteral(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 128 && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			fmt.Fprintf(&b, `\x%02x`, r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func reAny(list []string) string {
	var out []string
	for _, s := range list {
		out = append(out, reLiteral(s))
	}
	return strings.Join(out, "|")
}

// spellings of a header: some apps read _ as -, so a visitor's own must go
// in every mix of the two.
func spellings(h string) []string {
	out := []string{""}
	for i, part := range strings.Split(h, "-") {
		var next []string
		for _, s := range out {
			if i == 0 {
				next = append(next, part)
				continue
			}
			next = append(next, s+"-"+part, s+"_"+part)
		}
		out = next
	}
	return out
}

// identityHeaders are what apps commonly read a proxy's login from (in Go's
// spelling of them).
var identityHeaders = []string{UserHeader, "Remote-Name", "Remote-Email", "Remote-Groups", "X-Remote-User", "X-Webauth-User", "X-Webauth-Email", "X-Webauth-Groups", "X-Forwarded-User", "X-Forwarded-Email", "X-Forwarded-Groups"}

const refusedPage = `<!doctype html><html lang=en><meta charset=utf-8><meta name=viewport content="width=device-width,initial-scale=1"><title>You can't open this app</title>` +
	`<body style="margin:0;background:#F5F6F8;color:#14171C;font:14px/1.55 system-ui,sans-serif"><main style="max-width:380px;margin:0 auto;padding:18vh 24px 32px">` +
	`<h1 style="margin:0 0 14px;font-size:22px">You can't open this app</h1><p style="margin:0 0 18px;color:#3A424E">You're signed in%s, but {http.request.host} isn't open to you. Ask whoever runs this NAS to add you.</p>` +
	`<a href="%s" style="display:inline-block;padding:11px 16px;border-radius:8px;background:#2563EB;color:#fff;font-weight:600;text-decoration:none">Sign in as someone else</a></main>`

// signOut signs out here and at the provider: otherwise it signs the same
// person in again at once.
func signOut(s *config.ProxySignin) string {
	if s.Logout != "" {
		return "/oauth2/sign_out?rd=" + url.QueryEscape(s.Logout)
	}
	return "/oauth2/sign_out?rd=" + url.QueryEscape("/oauth2/start?rd=/")
}

// failedPage is oauth2-proxy's error page (a Go template): why signing in
// failed, and what to do. It knows the reasons by how oauth2-proxy words
// them; any other refusal is shown as it is, and an error only in the log.
func failedPage(s *config.ProxySignin) string {
	who, how := "the sign-in provider", ""
	if s.Provider == PocketID {
		who, how = "Pocket ID", `<p class="how"><strong>For the admin:</strong> `+VerifyHow+`</p>`
	}
	return strings.NewReplacer("WHO", who, "HOW", how, "OUT", signOut(s)).Replace(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Signing in didn't work</title>
<style>body{margin:0;background:#F5F6F8;color:#14171C;font:14px/1.55 system-ui,sans-serif}main{max-width:420px;margin:0 auto;padding:18vh 24px 32px}h1{margin:0 0 14px;font-size:22px}p{margin:0 0 18px;color:#3A424E;overflow-wrap:anywhere}a{display:inline-block;margin:0 8px 8px 0;padding:11px 16px;border-radius:8px;background:#2563EB;color:#fff;font-weight:600;text-decoration:none}a.b{background:#E4E7EC;color:#14171C}</style></head>
<body><main><h1>Signing in didn't work</h1>
{{if and (eq .StatusCode 403) (ge (len .Message) 18) (eq (printf "%.18s" .Message) "email not verified")}}<p>WHO says your email address isn't verified, so this NAS can't be sure it's yours. Ask whoever runs WHO to mark it as verified, then try again.</p>HOW
{{else if and (eq .StatusCode 403) (eq (printf "%.4s" .Message) "CSRF")}}<p>It took too long, it was started in another tab, or your browser blocks cookies. Try again.</p>
{{else if eq .StatusCode 403}}<p>You were refused. The reason given: {{.Message}}</p>
{{else}}<p>Something went wrong (error {{.StatusCode}}). Try again. If it keeps happening, whoever runs this NAS can find the reason in the log of packrat-signin.</p>
{{end}}<a href="/">Try again</a><a class="b" href="OUT">Sign in as someone else</a></main></body></html>
`)
}

// VerifyHow is how an address counts as verified in Pocket ID, which leaves
// that off, and shows nothing about it, until its Email verification is on.
const VerifyHow = "in Pocket ID's email settings, set Email verification to Optional (it's off by default). Then, under Users, open the person and tick Email address is verified."

// bearerOnly keeps an app's own password from oauth2-proxy, which also takes
// a token in one: tokenOut wouldn't know it again.
const bearerOnly = `header_up Authorization "()^Basic .*$" "$1"`

// tokenOut takes a phone app's token out of a request, after oauth2-proxy
// was asked: it opens other names too, so the app behind this one never sees
// it. oauth2-proxy says which token it took, so an app's own stays.
var tokenOut = []string{
	`@token header Authorization "Bearer {http.request.header.X-Auth-Request-Access-Token}"`,
	"request_header @token -Authorization",
}

// signinSnippets are the parts every protected name shares.
func signinSnippets(s *config.ProxySignin) string {
	out := signOut(s)
	unset := ""
	for _, h := range []string{"User", "Email", "Groups", "Preferred-Username", "Access-Token"} {
		unset += "\trequest_header X-Auth-Request-" + h + ` "()^.http\.reverse_proxy\.header\..*$" "$1"` + "\n"
	}
	var clear strings.Builder
	for _, h := range identityHeaders {
		for _, sp := range spellings(h) {
			clear.WriteString("\trequest_header -" + sp + "\n")
		}
	}
	return `
# What apps take as a login from a proxy: never from a visitor.
(packrat_clear) {
	request_header -X-Auth-Request-*
` + clear.String() + `}

# Who is it? Asked of oauth2-proxy for every request; a page that nobody is
# signed in for goes to the sign-in, anything else gets 401.
(packrat_signin) {
	forward_auth ` + sys.SigninAddr + ` {
		uri /oauth2/auth
		header_up X-Real-IP {remote_host}
		` + bearerOnly + `
		copy_headers X-Auth-Request-User X-Auth-Request-Email X-Auth-Request-Groups X-Auth-Request-Preferred-Username X-Auth-Request-Access-Token
		@login {
			status 401
		}
		handle_response @login {
			@page {
				method GET
				header Accept *text/html*
			}
			handle @page {
				reverse_proxy ` + sys.SigninAddr + ` {
					method GET
					rewrite /oauth2/start
					header_up X-Real-IP {remote_host}
					header_up X-Auth-Request-Redirect {http.request.orig_uri}
				}
			}
			respond 401
		}
	}
	# Caddy 2.6 copies a header that isn't there as its placeholder's text
` + unset + `}

# Signed in, but not one of those a name is open to.
(packrat_refused) {
	header Content-Type "text/html; charset=utf-8"
	header Cache-Control no-store
	@known header_regexp who X-Auth-Request-Email ^([A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+)$
	respond @known ` + "`" + fmt.Sprintf(refusedPage, " as <strong>{http.regexp.who.1}</strong>", out) + "`" + ` 403
	respond ` + "`" + fmt.Sprintf(refusedPage, "", out) + "`" + ` 403
}
`
}

// protectedSite is a name's block when it requires a sign-in; app passes a
// request on.
func protectedSite(s *config.ProxySignin, r config.ProxyRoute, app string) string {
	if s == nil { // proxy.toml edited by hand: stay closed
		return "\trespond \"Sign-in isn't set up on this NAS\" 503\n"
	}
	var b strings.Builder
	in := func(n int, f string, a ...any) { b.WriteString(strings.Repeat("\t", n) + fmt.Sprintf(f, a...) + "\n") }
	indent := func(n int, s string) {
		for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
			in(n, "%s", l)
		}
	}
	rule := r.Signin
	header := rule.Header
	if header == "" {
		header = UserHeader
	}
	// a visitor's own headers never reach the app as if they were ours
	clear := func(n int) {
		in(n, "import packrat_clear")
		if !slices.Contains(identityHeaders, header) {
			for _, sp := range spellings(header) {
				in(n, "request_header -%s", sp)
			}
		}
	}
	pass := func(n int) { // the app never sees the session
		// "$1" is an empty group: Caddy 2.6 (Debian) takes "" for no
		// replacement at all, and the pattern for the new value
		in(n, `request_header Cookie "()__Host-packrat[^;]*(; *)?" "$1"`)
		indent(n, app)
	}
	in(1, "route {")
	in(2, "handle /oauth2/* {")
	in(3, "reverse_proxy %s {", sys.SigninAddr)
	in(4, "header_up X-Real-IP {remote_host}")
	in(4, "header_up X-Forwarded-Uri {uri}")
	in(4, "header_down -X-Auth-Request-*") // /oauth2/auth's, meant for Caddy only
	in(3, "}")
	in(2, "}")
	if len(rule.Skip) > 0 {
		in(2, "@open path %s", strings.Join(rule.Skip, " "))
		in(2, "handle @open {")
		in(3, "route {")
		clear(4)
		if s.AppClient != "" {
			// the phone app may send its token here too. Whoever sends
			// another one, or none, comes in all the same.
			in(4, "@sent header Authorization \"Bearer *\"")
			in(4, "forward_auth @sent %s {", sys.SigninAddr)
			in(5, "uri /oauth2/auth")
			in(5, "header_up X-Real-IP {remote_host}")
			in(5, "copy_headers X-Auth-Request-Access-Token")
			in(5, "@none status 401 403")
			in(5, "handle_response @none {")
			in(6, "request_header -X-Auth-Request-*")
			in(5, "}")
			in(4, "}")
			for _, l := range tokenOut {
				in(4, "%s", l)
			}
			in(4, "request_header -X-Auth-Request-*")
		}
		pass(4)
		in(3, "}")
		in(2, "}")
	}
	in(2, "handle {")
	in(3, "route {")
	clear(4)
	in(4, "import packrat_signin")
	if !rule.Anyone {
		// refused unless the group or the address is on the list
		in(4, "@refused {")
		n := 0
		if len(rule.Groups) > 0 {
			in(5, "not header_regexp X-Auth-Request-Groups (^|,)(%s)(,|$)", reAny(rule.Groups))
			n++
		}
		if len(rule.People) > 0 {
			in(5, "not header_regexp X-Auth-Request-Email (?i)^(%s)$", reAny(rule.People))
			n++
		}
		if n == 0 { // edited by hand: nobody
			in(5, "path *")
		}
		in(4, "}")
		in(4, "handle @refused {")
		in(5, "import packrat_refused")
		in(4, "}")
	}
	if rule.Tell {
		in(4, "request_header %s {http.request.header.X-Auth-Request-Preferred-Username}", header)
		in(4, "request_header Remote-Email {http.request.header.X-Auth-Request-Email}")
		in(4, "request_header Remote-Groups {http.request.header.X-Auth-Request-Groups}")
	}
	// always there: oauth2-proxy may take tokens a moment before Caddy has the
	// Caddyfile that goes with it
	for _, l := range tokenOut {
		in(4, "%s", l)
	}
	in(4, "request_header -X-Auth-Request-*")
	// without a session it was a token, whatever oauth2-proxy says: it may
	// still run with an earlier release's settings
	in(4, "@bearer not header Cookie *__Host-packrat*")
	in(4, "request_header @bearer -Authorization")
	pass(4)
	in(3, "}")
	in(2, "}")
	in(1, "}")
	return b.String()
}

// ---- the provider --------------------------------------------------------------

type discovery struct {
	Issuer     string `json:"issuer"`
	EndSession string `json:"end_session_endpoint"`
}

func (m *Manager) idGet(ctx context.Context, addr, key string, v any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", addr, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", agent)
	if key != "" {
		req.Header.Set("X-API-Key", key)
	}
	d := m.IDHTTP
	if d == nil {
		return errors.New("no way to reach the provider")
	}
	res, err := d.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the address, which the caller names
		}
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return fmt.Errorf("it refuses the API key (%d)", res.StatusCode)
	case res.StatusCode != http.StatusOK:
		return fmt.Errorf("it answers %d", res.StatusCode)
	}
	if json.Unmarshal(b, v) != nil {
		return errors.New("its answer isn't what an OpenID Connect provider says")
	}
	return nil
}

// discover asks the provider about itself.
func (m *Manager) discover(ctx context.Context, issuer string) (*discovery, error) {
	var d discovery
	if err := m.idGet(ctx, strings.TrimRight(issuer, "/")+"/.well-known/openid-configuration", "", &d); err != nil {
		return nil, err
	}
	if strings.TrimRight(d.Issuer, "/") != strings.TrimRight(issuer, "/") || !issuerURL.MatchString(d.Issuer) {
		return nil, fmt.Errorf("it says its address is %q: use that one", d.Issuer)
	}
	if !issuerURL.MatchString(d.EndSession) {
		d.EndSession = ""
	}
	return &d, nil
}

// directory lists Pocket ID's groups and people.
func (m *Manager) directory(ctx context.Context, issuer, key string) (*Directory, error) {
	out := &Directory{Groups: []Group{}, People: []Person{}}
	pages := func(p string, add func(json.RawMessage) error) error {
		for n := 1; n <= 50; n++ {
			var v struct {
				Data       []json.RawMessage `json:"data"`
				Pagination struct {
					TotalPages int `json:"totalPages"`
				} `json:"pagination"`
			}
			if err := m.idGet(ctx, fmt.Sprintf("%s/api/admin/%s?pagination%%5Bpage%%5D=%d&pagination%%5Blimit%%5D=100", strings.TrimRight(issuer, "/"), p, n), key, &v); err != nil {
				return err
			}
			for _, d := range v.Data {
				if err := add(d); err != nil {
					return err
				}
			}
			if n >= v.Pagination.TotalPages {
				break
			}
		}
		return nil
	}
	err := pages("user-groups", func(b json.RawMessage) error {
		var g struct {
			Name, FriendlyName string
			UserCount          int
		}
		if err := json.Unmarshal(b, &g); err != nil {
			return err
		}
		if g.FriendlyName == "" {
			g.FriendlyName = g.Name
		}
		out.Groups = append(out.Groups, Group{Name: g.Name, Label: g.FriendlyName, People: g.UserCount})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("reading the groups: %w", err)
	}
	err = pages("users", func(b json.RawMessage) error {
		var u struct {
			Username, DisplayName string
			Email                 *string
			EmailVerified         bool
			Disabled              bool
		}
		if err := json.Unmarshal(b, &u); err != nil {
			return err
		}
		if u.Disabled || u.Email == nil || *u.Email == "" {
			return nil // can't sign in, or can't be chosen by address
		}
		if u.DisplayName == "" {
			u.DisplayName = u.Username
		}
		out.People = append(out.People, Person{Name: u.DisplayName, Email: strings.ToLower(*u.Email), Verified: u.EmailVerified})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("reading the people: %w", err)
	}
	slices.SortFunc(out.Groups, func(a, b Group) int { return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)) })
	slices.SortFunc(out.People, func(a, b Person) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out, nil
}

func (m *Manager) savedKey() string {
	b, _ := m.Host.ReadFile(sys.SigninKey)
	return strings.TrimSpace(string(b))
}

// People is Pocket ID's groups and people, read with the saved API key.
func (m *Manager) People(ctx context.Context) (*Directory, error) {
	c, err := m.Store.Proxy()
	if err != nil {
		return nil, err
	}
	key := m.savedKey()
	if c.Signin == nil || c.Signin.Provider != PocketID || key == "" {
		return nil, inputErr("no Pocket ID API key is saved: write the groups and addresses yourself")
	}
	d, err := m.directory(ctx, c.Signin.Issuer, key)
	if err != nil {
		return nil, inputErr("Pocket ID: %s", err)
	}
	return d, nil
}

type answered struct {
	issuer string
	at     time.Time
	err    error
	asked  bool
	asking chan struct{}
}

// answers says whether the provider does, asking at most once a minute and
// without holding a page up. nil: not known yet.
func (m *Manager) answers(issuer string) (*bool, string) {
	m.stateMu.Lock()
	if m.idAnswer == nil || m.idAnswer.issuer != issuer {
		m.idAnswer = &answered{issuer: issuer}
	}
	a := m.idAnswer
	if a.asking == nil && (!a.asked || m.now().Sub(a.at) > signinKeep) {
		done := make(chan struct{})
		a.asking = done
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err := m.discover(ctx, issuer)
			m.stateMu.Lock()
			a.at, a.err, a.asked, a.asking = m.now(), err, true, nil
			m.stateMu.Unlock()
			close(done)
		}()
	}
	wait := a.asking
	m.stateMu.Unlock()
	if wait != nil { // the last answer, if any, is too old: rather a new one
		select {
		case <-wait:
		case <-time.After(signinFirst):
		}
	}
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if !a.asked {
		return nil, ""
	}
	ok := a.err == nil
	if ok {
		return &ok, ""
	}
	return &ok, a.err.Error()
}

// ---- its state -----------------------------------------------------------------

func (m *Manager) signinVersion(ctx context.Context) string {
	t, err := m.Host.ModTime(sys.SigninBin)
	if err != nil {
		return ""
	}
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if m.signinVer == "" || !t.Equal(m.signinVerAt) {
		out, _ := m.Host.Run(ctx, sys.SigninBin, "--version")
		v, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(string(out)), "oauth2-proxy v"), " ")
		m.signinVer, m.signinVerAt = v, t
	}
	return m.signinVer
}

// signinStatus fills in what Read says about signing in.
func (m *Manager) signinStatus(ctx context.Context, c *config.Proxy) *SigninStatus {
	if c.Signin == nil {
		return nil
	}
	s := &SigninStatus{ProxySignin: *c.Signin, Key: m.savedKey() != "", Version: m.signinVersion(ctx)}
	s.Installed = s.Version != ""
	out, _ := m.Host.Run(ctx, "systemctl", "is-active", sys.SigninUnit)
	s.Running = strings.TrimSpace(string(out)) == "active"
	for _, r := range c.Routes {
		if r.Signin != nil {
			s.Names++
		}
	}
	return s
}

// ---- setting it up -------------------------------------------------------------

func signinConfig(s *config.ProxySignin) string {
	q := sys.SigninSettings{Issuer: s.Issuer, ClientID: s.ClientID, AppClient: s.AppClient, Hours: s.Hours}
	if u, err := url.Parse(s.Logout); err == nil {
		q.LogoutHost = u.Host
	}
	return sys.SigninConfigText(q)
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// signinSteps install oauth2-proxy if it isn't the one this Packrat runs,
// write its settings and service, and start it.
func (m *Manager) signinSteps(ctx context.Context, s *config.ProxySignin) []jobs.Step {
	unit := func(label string, cmd ...string) jobs.Step { return jobs.Step{Kind: "unit", Label: label, Cmd: cmd} }
	quick := func(label string, cmd ...string) jobs.Step { return jobs.Step{Kind: "run", Label: label, Cmd: cmd} }
	var out []jobs.Step
	if m.signinVersion(ctx) != sys.SigninVersion {
		if _, err := m.Host.Run(ctx, "tar", "--version"); sys.IsNotInstalled(err) {
			out = append(out, unit("install tar (to unpack oauth2-proxy)", sys.TarInstallCmd...))
		}
		out = append(out,
			quick("make Packrat's folder for programs", sys.NewtDirCmd...),
			unit("download oauth2-proxy "+sys.SigninVersion+" from GitHub", sys.SigninFetch(m.Arch)...),
			jobs.Step{Kind: "file", Label: "write the release's checksum", Dir: sys.SigninSumFile, New: sys.SigninSum(m.Arch)},
			quick("check the download against it", "sha256sum", "-c", "--strict", sys.SigninSumFile),
			quick("unpack it", sys.SigninUnpack(m.Arch)...),
			quick("make it a program", "chmod", "0755", sys.SigninNew),
			quick("put it in place", "mv", "-f", sys.SigninNew, sys.SigninBin),
			quick("remove the download", "rm", "-f", sys.SigninSumFile, sys.SigninDownload))
	}
	return append(out,
		jobs.Step{Kind: "file", Label: "write its settings", Dir: sys.SigninConfig, New: signinConfig(s)},
		jobs.Step{Kind: "file", Label: "write the page for a sign-in that fails", Dir: sys.SigninPage, New: failedPage(s)},
		jobs.Step{Kind: "file", Label: "write the service", Dir: sys.SigninUnitFile, New: sys.SigninUnitText()},
		quick("read the service", "systemctl", "daemon-reload"),
		quick("start it at boot", "systemctl", "enable", sys.SigninUnit),
		quick("start it", "systemctl", "restart", sys.SigninUnit))
}

// planSignin plans setting the provider up, or changing it.
func (m *Manager) planSignin(ctx context.Context, ch *change, st *Status, c, next *config.Proxy, q *Setup) (ident string, err error) {
	pl := ch.plan
	if !c.On {
		return "", inputErr("turn the reverse proxy on first")
	}
	if !sys.SigninArch(m.Arch) {
		return "", inputErr("there's no oauth2-proxy release for this system's architecture (%s)", m.Arch)
	}
	if q == nil {
		return "", inputErr("give the provider's address and the client's details")
	}
	s := &config.ProxySignin{Provider: q.Provider, Issuer: strings.TrimSpace(q.Issuer), ClientID: strings.TrimSpace(q.ClientID), AppClient: strings.TrimSpace(q.AppClient), Hours: q.Hours}
	if s.Provider == "" {
		s.Provider = PocketID
	}
	if s.Hours == 0 {
		s.Hours = MinHours
	}
	secret, key := strings.TrimSpace(q.ClientSecret), strings.TrimSpace(q.APIKey)
	u, uerr := url.Parse(s.Issuer)
	switch {
	case s.Provider != PocketID && s.Provider != OIDC:
		return "", inputErr("provider: pocket-id or oidc")
	case uerr != nil || len(s.Issuer) > 200 || !issuerURL.MatchString(s.Issuer):
		return "", inputErr("the provider's address starts with https://, like https://id.example.com")
	case !clientID.MatchString(s.ClientID):
		return "", inputErr("give the client ID the provider shows for the client you added there")
	case s.AppClient != "" && !clientID.MatchString(s.AppClient):
		return "", inputErr("give the client ID the provider shows for the phone app's client, or leave it empty")
	case s.AppClient != "" && s.AppClient == s.ClientID:
		return "", inputErr("a phone app needs a client of its own: this one has a secret, which an app can't keep")
	case s.Hours < MinHours || s.Hours > MaxHours:
		return "", inputErr("a sign-in lasts 24 hours to 30 days")
	case secret != "" && !secretish.MatchString(secret):
		return "", inputErr("the client secret is one word")
	case key != "" && !secretish.MatchString(key):
		return "", inputErr("the API key is one word")
	case key != "" && s.Provider != PocketID:
		return "", inputErr("an API key is for Pocket ID: with another provider, write the groups and addresses yourself")
	}
	if i := slices.IndexFunc(c.Routes, func(r config.ProxyRoute) bool { return r.Name == u.Hostname() && r.Signin != nil }); i >= 0 {
		return "", inputErr("%s requires a sign-in itself, so nobody could reach it to sign in: take that away first", u.Hostname())
	}
	if secret == "" {
		_, err := m.Host.ReadFile(sys.SigninSecret)
		if err != nil || c.Signin == nil || c.Signin.ClientID != s.ClientID {
			return "", inputErr("give the client secret")
		}
	}
	out, _ := m.Host.Run(ctx, "systemctl", "is-active", sys.SigninUnit)
	if strings.TrimSpace(string(out)) != "active" && slices.Contains(st.allPorts, sys.SigninPort) {
		return "", inputErr("another program uses port %d, where the sign-in would listen", sys.SigninPort)
	}
	host := u.Host
	d, err := m.discover(ctx, s.Issuer)
	if err != nil {
		return "", inputErr("%s: %s", host, err)
	}
	s.Issuer, s.Logout = d.Issuer, d.EndSession
	answer := host + " answers."
	use := key
	if use == "" && !q.NoAPIKey && s.Provider == PocketID && c.Signin != nil && c.Signin.Issuer == s.Issuer {
		use = m.savedKey() // a saved key is only ever sent where it was saved for
	}
	if use != "" {
		dir, err := m.directory(ctx, s.Issuer, use)
		if err != nil {
			return "", inputErr("the API key: %s. It needs the permissions users:read and groups:read", err)
		}
		answer = fmt.Sprintf("%s answers, and the API key can read %s and %s.", host, count(len(dir.Groups), "group", "groups"), count(len(dir.People), "person", "people"))
		if w := unverifiedWarning(dir, nil); w != "" {
			pl.Warnings = append(pl.Warnings, w)
		}
	}
	pl.Notes = append(pl.Notes, answer)
	if use == "" && s.Provider == PocketID {
		pl.Notes = append(pl.Notes, "Only people whose email address Pocket ID has as verified can sign in. To see to that, "+VerifyHow)
	}
	next.Signin = s
	// secrets first, outside the job: its history never holds one
	if secret != "" {
		pl.Commands = append(pl.Commands, "~ "+sys.SigninSecret+"   (root only)")
	}
	cookie := ""
	if b, err := m.Host.ReadFile(sys.SigninCookie); err != nil || len(b) == 0 {
		cookie = "new"
		pl.Commands = append(pl.Commands, "+ "+sys.SigninCookie+"   (root only: encrypts the session cookies)")
	}
	dropKey := use == "" && m.savedKey() != ""
	switch {
	case key != "":
		pl.Commands = append(pl.Commands, "~ "+sys.SigninKey+"   (root only)")
	case dropKey:
		pl.Commands = append(pl.Commands, "rm -f "+sys.SigninKey)
	}
	app := ""
	if s.AppClient != "" {
		app = fmt.Sprintf("\n  app_client = %q", s.AppClient)
	}
	pl.Commands = append(pl.Commands, fmt.Sprintf("~ /etc/packrat/proxy.toml\n  [signin]\n  provider = %q\n  issuer = %q\n  client_id = %q%s\n  hours = %d", s.Provider, s.Issuer, s.ClientID, app, s.Hours))
	ch.secrets = func(ctx context.Context) (func(), error) {
		var undo []func()
		back := func() {
			for _, f := range slices.Backward(undo) {
				f()
			}
		}
		put := func(p, v string) error {
			old, rerr := m.Host.ReadFile(p)
			if rerr != nil && !sys.IsNotExist(rerr) {
				return rerr
			}
			undo = append(undo, func() { m.Host.WriteFile(p, old) }) //nolint:errcheck
			return m.Host.WriteFile(p, []byte(v))
		}
		if secret != "" {
			if err := put(sys.SigninSecret, secret); err != nil {
				back()
				return nil, err
			}
		}
		if cookie != "" {
			b := make([]byte, 32)
			rand.Read(b) //nolint:errcheck
			if err := put(sys.SigninCookie, base64.RawURLEncoding.EncodeToString(b)); err != nil {
				back()
				return nil, err
			}
		}
		if key != "" {
			if err := put(sys.SigninKey, key+"\n"); err != nil {
				back()
				return nil, err
			}
		} else if dropKey {
			if _, err := m.Host.Run(ctx, "rm", "-f", sys.SigninKey); err != nil {
				back()
				return nil, err
			}
		}
		return back, nil
	}
	ch.job, ch.task, ch.title = m.signinSteps(ctx, s), signinTask, "Set up sign-in for the reverse proxy"
	pl.Notes = append(pl.Notes, "Runs as a job. oauth2-proxy listens on the NAS itself only, and Packrat updates it with its own releases.")
	switch was := c.Signin; {
	case s.AppClient != "" && (was == nil || was.AppClient != s.AppClient):
		pl.Notes = append(pl.Notes, "A phone app that signs in as "+s.AppClient+" can open every name that requires a sign-in, for the people each name is open to. The app keeps its own sign-in: how long it lasts is set in the provider.")
	case s.AppClient == "" && was != nil && was.AppClient != "":
		pl.Notes = append(pl.Notes, "Phone apps that signed in as "+was.AppClient+" can't open these names anymore.")
	}
	if c.Signin == nil {
		pl.Notes = append(pl.Notes, "No name asks for a sign-in yet: turn it on under each name's Edit.")
	} else {
		if st.Signin != nil && st.Signin.Names > 0 {
			pl.Notes = append(pl.Notes, "The names that require a sign-in are closed for the seconds it takes to restart.")
		}
		if c.Signin.Hours != s.Hours {
			pl.Notes = append(pl.Notes, "Those signed in already keep the length they have until they sign in again, except that a shorter one counts at once.")
		}
	}
	pl.Pkr = "pkr proxy signin set " + s.Issuer + " --client-id " + s.ClientID
	if s.Provider == OIDC {
		pl.Pkr += " --provider oidc"
	}
	if s.AppClient != "" {
		pl.Pkr += " --app-client " + s.AppClient
	} else if c.Signin != nil && c.Signin.AppClient != "" {
		pl.Pkr += " --app-client none"
	}
	if s.Hours != MinHours {
		pl.Pkr += fmt.Sprintf(" --lasts %dh", s.Hours)
	}
	return fmt.Sprintf("%+v %v %v %v", *s, secret != "", key != "", dropKey), nil
}

// planSigninOff plans taking it all away.
func (m *Manager) planSigninOff(ch *change, c, next *config.Proxy) error {
	if c.Signin == nil {
		return inputErr("sign-in isn't set up")
	}
	var names []string
	for _, r := range c.Routes {
		if r.Signin != nil {
			names = append(names, r.Name)
		}
	}
	if len(names) > 0 {
		return inputErr("these names require a sign-in: %s. Turn it off for them first, so that no app opens to everyone by surprise", strings.Join(names, ", "))
	}
	next.Signin = nil
	for i, cmd := range sys.SigninRemoveCmds {
		if _, err := m.Host.ModTime(sys.SigninUnitFile); err != nil && i < 3 {
			continue // no service to stop
		}
		ch.after = append(ch.after, steps.Step{Cmd: cmd})
	}
	ch.plan.Notes = append(ch.plan.Notes, "Stops oauth2-proxy and removes it, the client's secret and the API key. The client stays in the provider: delete it there if you're done with it.")
	ch.plan.Pkr = "pkr proxy signin off"
	return nil
}

// refreshSignin brings oauth2-proxy, its settings and its service to what
// this Packrat runs: after an update, or a restore. Once for each start.
func (m *Manager) refreshSignin(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.Store.Proxy()
	if err != nil || !c.On || c.Signin == nil || m.Jobs == nil || m.signinTried || !sys.SigninArch(m.Arch) {
		return
	}
	same := func(p, want string) bool { b, err := m.Host.ReadFile(p); return err == nil && string(b) == want }
	if m.signinVersion(ctx) == sys.SigninVersion && same(sys.SigninConfig, signinConfig(c.Signin)) && same(sys.SigninPage, failedPage(c.Signin)) && same(sys.SigninUnitFile, sys.SigninUnitText()) {
		return
	}
	act, err := m.Jobs.Store.Active()
	if err != nil || slices.ContainsFunc(act, func(j *jobs.Job) bool { return j.Task == signinTask || j.Task == "install-caddy" }) {
		return
	}
	m.signinTried = true
	if _, err := m.Jobs.SubmitDiskJob(ctx, jobs.DiskJob{Task: signinTask, Title: "Update the reverse proxy's sign-in", Disks: []string{"reverse proxy sign-in"}, Steps: m.signinSteps(ctx, c.Signin)}, "packrat"); err != nil {
		slog.Warn("the reverse proxy's sign-in wasn't brought up to date", "err", err)
	}
}
