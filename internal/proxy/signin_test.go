package proxy

import (
	"context"
	"errors"
	"html/template"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/sys"
)

// pocketID answers as Pocket ID 3.5.0 does.
type pocketID struct{ down bool }

func (p *pocketID) Do(r *http.Request) (*http.Response, error) {
	if p.down {
		return nil, errors.New("connection refused")
	}
	say := func(code int, body string) (*http.Response, error) {
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	}
	if r.URL.Path == "/.well-known/openid-configuration" {
		if r.Header.Get("X-API-Key") != "" {
			return say(500, "the key isn't for this")
		}
		return say(200, `{"issuer":"https://id.example.com","end_session_endpoint":"https://id.example.com/api/oidc/end-session"}`)
	}
	if r.Header.Get("X-API-Key") != "goodkey" {
		return say(401, `{}`)
	}
	switch r.URL.Path + " " + r.URL.Query().Get("pagination[page]") {
	case "/api/admin/user-groups 1":
		return say(200, `{"data":[{"name":"family","friendlyName":"Family","userCount":4}],"pagination":{"totalPages":1}}`)
	case "/api/admin/users 1":
		return say(200, `{"data":[{"username":"robin","displayName":"Robin","email":"Robin@example.com","emailVerified":true},{"username":"old","email":"old@example.com","disabled":true}],"pagination":{"totalPages":2}}`)
	case "/api/admin/users 2":
		return say(200, `{"data":[{"username":"alex","displayName":"Alex","email":"alex@example.com"},{"username":"nomail","email":null}],"pagination":{"totalPages":2}}`)
	}
	return say(404, "")
}

func signinRig(t *testing.T) (*Manager, *sys.Fake, *pocketID) {
	t.Helper()
	m, f := rig(t, "ss-caddy.txt")
	id := &pocketID{}
	m.IDHTTP, m.Arch = id, "amd64"
	m.Containers = func(context.Context) ([]App, []Holder) {
		return []App{{Label: "frigate (nvr) · 8971", To: "127.0.0.1:8971", Stack: "nvr"}}, nil
	}
	if err := m.Store.SaveProxy(&config.Proxy{On: true, Routes: []config.ProxyRoute{
		{Name: "frigate.example.net", To: "https://127.0.0.1:8971", Cert: "public"},
		{Name: "photos.home.example.org", To: "127.0.0.1:2342", Cert: "public"},
		{Name: "jellyfin.lan", To: "127.0.0.1:8096", Cert: "home"},
		{Name: "nas.home.example.org", To: "https://127.0.0.1:8484", Cert: "public"},
	}}); err != nil {
		t.Fatal(err)
	}
	return m, f, id
}

func with(t *testing.T, m *Manager) {
	t.Helper()
	c, _ := m.Store.Proxy()
	c.Signin = &config.ProxySignin{Provider: PocketID, Issuer: "https://id.example.com", ClientID: "packrat", Hours: 24, Logout: "https://id.example.com/api/oidc/end-session"}
	if err := m.Store.SaveProxy(c); err != nil {
		t.Fatal(err)
	}
}

// A phone app's own client: its tokens count, and the app behind never sees
// one. Without it, tokens don't count.
func TestAppClient(t *testing.T) {
	ctx := context.Background()
	m, _, _ := signinRig(t)
	with(t, m)
	plan := func(app string) (*change, string) {
		t.Helper()
		m.Host.WriteFile(sys.SigninSecret, []byte("x")) //nolint:errcheck
		ch, err := m.plan(ctx, Request{Action: "signin", Setup: &Setup{Issuer: "https://id.example.com", ClientID: "packrat", ClientSecret: "x", AppClient: app}})
		if err != nil {
			t.Fatal(err)
		}
		return ch, strings.Join(append(append(slices.Clone(ch.plan.Commands), ch.plan.Notes...), ch.plan.Pkr), "\n")
	}
	rule := config.ProxyRoute{Name: "a.example.org", To: "127.0.0.1:1", Signin: &config.RouteSignin{Groups: []string{"family"}, Skip: []string{"/open"}}}
	const strip = "request_header @bearer -Authorization"

	if _, all := plan(""); strings.Contains(all, "jwt") || strings.Contains(all, "app_client") || strings.Contains(all, "app-client") {
		t.Errorf("without one:\n%s", all)
	}
	ch, all := plan(" cameras-app ")
	for _, want := range []string{"skip_jwt_bearer_tokens = true", `extra_jwt_issuers = ["https://id.example.com=cameras-app"]`, `app_client = "cameras-app"`, "can open every name", "--app-client cameras-app"} {
		if !strings.Contains(all, want) {
			t.Errorf("the plan lacks %q:\n%s", want, all)
		}
	}
	if err := m.Store.SaveProxy(ch.save); err != nil {
		t.Fatal(err)
	}
	c, _ := m.Store.Proxy()
	if c.Signin.AppClient != "cameras-app" {
		t.Errorf("saved %+v", c.Signin)
	}
	// taken out after the sign-in, and on an open path, before the answer that
	// says which token it was is
	const out, clear = "request_header @token -Authorization", "request_header -X-Auth-Request-*"
	s := protectedSite(c.Signin, rule, "\tapp")
	open, signed, _ := strings.Cut(s, "import packrat_signin")
	for _, part := range []string{open, signed} {
		if i := strings.Index(part, out); i < 0 || strings.LastIndex(part, clear) < i || strings.LastIndex(part, "app") < i {
			t.Errorf("the token isn't taken out:\n%s", s)
		}
	}
	if strings.Count(signed, strip) != 1 || strings.Contains(open, strip) {
		t.Errorf("without a session:\n%s", s)
	}
	// the answer never leaves the NAS: a page could read the token in it
	if !strings.Contains(s, "header_down -X-Auth-Request-*") || !strings.Contains(all, "pass_access_token = true") {
		t.Errorf("the token in the answer:\n%s", s)
	}
	// without a phone app, an open path asks nobody
	if s := protectedSite(&config.ProxySignin{}, rule, "\tapp"); strings.Contains(s, "forward_auth") {
		t.Errorf("an open path asks:\n%s", s)
	}
	ch, all = plan("")
	if ch.save.Signin.AppClient != "" || !strings.Contains(all, "can't open these names anymore") || !strings.Contains(all, "--app-client none") {
		t.Errorf("taking it away:\n%s", all)
	}
	for _, bad := range []string{"packrat", "a b", "a\"\nb"} {
		if _, err := m.PlanChange(ctx, Request{Action: "signin", Setup: &Setup{Issuer: "https://id.example.com", ClientID: "packrat", ClientSecret: "x", AppClient: bad}}); !errors.Is(err, ErrInput) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// Setting it up: the provider and the key are asked, the job installs one
// checked release, and no secret shows in the plan or the job.
func TestSigninSetup(t *testing.T) {
	ctx := context.Background()
	m, f, id := signinRig(t)
	q := Request{Action: "signin", Setup: &Setup{Issuer: "https://id.example.com/", ClientID: "packrat", ClientSecret: "s3cret-client", APIKey: "goodkey"}}
	ch, err := m.plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	allowed(t, ch)
	all := strings.Join(append(append(slices.Clone(ch.plan.Commands), ch.plan.Notes...), ch.plan.Pkr), "\n")
	for _, want := range []string{"the API key can read 1 group and 2 people", "oauth2-proxy-v7.15.6.linux-amd64.tar.gz", "sha256sum -c --strict", `cookie_expire = "24h"`, `whitelist_domains = ["id.example.com"]`, "systemctl restart packrat-signin.service"} {
		if !strings.Contains(all, want) {
			t.Errorf("the plan lacks %q:\n%s", want, all)
		}
	}
	for _, secret := range []string{"s3cret-client", "goodkey"} {
		if strings.Contains(all, secret) {
			t.Errorf("the plan shows %s", secret)
		}
	}
	if ch.save.Signin.Issuer != "https://id.example.com" || ch.save.Signin.Hours != 24 || len(ch.save.Routes) != 4 {
		t.Errorf("saved %+v", ch.save.Signin)
	}
	// the secrets are written apart from the job, and can be undone
	undo, err := ch.secrets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if f.Written[sys.SigninSecret] != "s3cret-client" || len(f.Written[sys.SigninCookie]) != 43 || f.Written[sys.SigninKey] != "goodkey\n" {
		t.Errorf("secrets: %q", f.Written)
	}
	for _, p := range []string{sys.SigninSecret, sys.SigninCookie, sys.SigninKey, sys.SigninConfig, sys.SigninPage} {
		if err := sys.AllowedFile(p); err != nil {
			t.Error(err)
		}
	}
	undo()
	if f.Written[sys.SigninSecret] != "" {
		t.Error("the secret stayed")
	}

	for name, bad := range map[string]Setup{
		"no secret":    {Issuer: "https://id.example.com", ClientID: "packrat"},
		"http":         {Issuer: "http://id.example.com", ClientID: "packrat", ClientSecret: "x"},
		"too short":    {Issuer: "https://id.example.com", ClientID: "packrat", ClientSecret: "x", Hours: 23},
		"too long":     {Issuer: "https://id.example.com", ClientID: "packrat", ClientSecret: "x", Hours: 721},
		"bad key":      {Issuer: "https://id.example.com", ClientID: "packrat", ClientSecret: "x", APIKey: "nope"},
		"quotes":       {Issuer: "https://id.example.com", ClientID: "a\"\nb", ClientSecret: "x"},
		"other issuer": {Issuer: "https://id2.example.com", ClientID: "packrat", ClientSecret: "x"},
		"key for oidc": {Provider: OIDC, Issuer: "https://id.example.com", ClientID: "packrat", ClientSecret: "x", APIKey: "goodkey"},
	} {
		if _, err := m.PlanChange(ctx, Request{Action: "signin", Setup: &bad}); !errors.Is(err, ErrInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	id.down = true
	if _, err := m.PlanChange(ctx, q); err == nil || !strings.Contains(err.Error(), "id.example.com: connection refused") {
		t.Errorf("down: %v", err)
	}
}

// The saved API key only ever goes to the provider it was saved for.
func TestSigninKeyStaysHome(t *testing.T) {
	m, f, _ := signinRig(t)
	with(t, m)
	c, _ := m.Store.Proxy()
	c.Signin.Issuer = "https://old.example.com"
	m.Store.SaveProxy(c) //nolint:errcheck
	f.Written = map[string]string{sys.SigninKey: "goodkey\n", sys.SigninSecret: "x", sys.SigninCookie: "y"}
	ch, err := m.plan(context.Background(), Request{Action: "signin", Setup: &Setup{Issuer: "https://id.example.com", ClientID: "packrat"}})
	if err != nil {
		t.Fatal(err)
	}
	if all := strings.Join(ch.plan.Commands, "\n"); strings.Contains(ch.plan.Notes[0], "API key") || !strings.Contains(all, "rm -f "+sys.SigninKey) {
		t.Errorf("another provider got the saved key: %v\n%s", ch.plan.Notes, all)
	}
}

func TestPeople(t *testing.T) {
	ctx := context.Background()
	m, f, _ := signinRig(t)
	if _, err := m.People(ctx); !errors.Is(err, ErrInput) {
		t.Errorf("without a key: %v", err)
	}
	with(t, m)
	f.Written = map[string]string{sys.SigninKey: "goodkey\n"}
	d, err := m.People(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Groups) != 1 || d.Groups[0] != (Group{"family", "Family", 4}) || !slices.Equal(d.People, []Person{{"Alex", "alex@example.com", false}, {"Robin", "robin@example.com", true}}) {
		t.Errorf("%+v", d)
	}
}

// A name's sign-in: who, what the app is told, what skips it, the warning
// about its port, and what's refused.
func TestRule(t *testing.T) {
	ctx := context.Background()
	m, f, _ := signinRig(t)
	set := func(name string, r Rule) (*change, error) {
		r.Require = true
		return m.plan(ctx, Request{Action: "set", Name: name, Signin: &r})
	}
	if _, err := set("frigate.example.net", Rule{RouteSignin: config.RouteSignin{Anyone: true}}); err == nil || !strings.Contains(err.Error(), "set up sign-in first") {
		t.Errorf("not set up: %v", err)
	}
	with(t, m)
	rule := config.RouteSignin{Groups: []string{"family"}, People: []string{"Robin@example.com"}, Tell: true, Skip: []string{"/api/webhook/*"}}
	ch, err := set("frigate.example.net", Rule{RouteSignin: rule})
	if err != nil {
		t.Fatal(err)
	}
	allowed(t, ch)
	if w := strings.Join(ch.plan.Warnings, "\n"); !strings.Contains(w, "Port 8971 is open") || !strings.Contains(w, "claim to be any user") || !strings.Contains(w, "stack nvr") || !strings.Contains(w, "/api/webhook/*") {
		t.Errorf("warnings: %s", w)
	}
	if !strings.Contains(strings.Join(ch.plan.Notes, "\n"), "https://*.example.net/oauth2/callback") && !strings.Contains(strings.Join(ch.plan.Notes, "\n"), "https://frigate.example.net/oauth2/callback") {
		t.Errorf("no callback: %v", ch.plan.Notes)
	}
	if want := "pkr proxy set frigate.example.net --to https://127.0.0.1:8971 --public --signin group:family,robin@example.com --tell-user --skip-paths '/api/webhook/*'"; ch.plan.Pkr != want {
		t.Errorf("pkr: %s", ch.plan.Pkr)
	}
	q := Request{Action: "set", Name: "frigate.example.net", Signin: &Rule{Require: true, RouteSignin: rule}, Revision: ch.plan.Revision}
	if _, err := m.Apply(ctx, q, "admin"); err != nil {
		t.Fatal(err)
	}
	file := f.Written[sys.CaddyFile]
	for _, want := range []string{"(packrat_signin) {", `not header_regexp X-Auth-Request-Groups (^|,)(family)(,|$)`, `(?i)^(robin\x40example\x2ecom)$`, "request_header -Remote_User", "@open path /api/webhook/*", "https://127.0.0.1:8971"} {
		if !strings.Contains(file, want) {
			t.Errorf("the Caddyfile lacks %q:\n%s", want, file)
		}
	}
	// a change of something else keeps it; so does a reload of the settings
	if ch, err = m.plan(ctx, Request{Action: "set", Name: "frigate.example.net", Cert: "home"}); err != nil || ch.save.Routes[0].Signin == nil || ch.save.Routes[0].Signin.Header != "Remote-User" {
		t.Errorf("keeps: %v %+v", err, ch)
	}
	if ch, err = m.plan(ctx, Request{Action: "remove", Name: "jellyfin.lan"}); err != nil || ch.save.Signin == nil {
		t.Errorf("removing another name dropped the provider: %v", err)
	}
	if _, err := m.PlanChange(ctx, Request{Action: "set", Name: "frigate.example.net", To: "https://127.0.0.1:8484"}); !errors.Is(err, ErrInput) {
		t.Errorf("to Packrat itself: %v", err)
	}
	// not off while a name needs it
	if _, err := m.PlanChange(ctx, Request{Action: "signin-off"}); err == nil || !strings.Contains(err.Error(), "frigate.example.net") {
		t.Errorf("off: %v", err)
	}
	if ch, err = m.plan(ctx, Request{Action: "set", Name: "frigate.example.net", Signin: &Rule{}}); err != nil || ch.save.Routes[0].Signin != nil || !strings.Contains(ch.plan.Pkr, "--no-signin") {
		t.Errorf("taking it away: %v", err)
	}

	for name, bad := range map[string]config.RouteSignin{
		"nobody":     {},
		"comma":      {Groups: []string{"a,b"}},
		"no address": {People: []string{"robin"}},
		"newline":    {Groups: []string{"a\nb"}},
		"header":     {Anyone: true, Tell: true, Header: "Remote User"},
		"taken":      {Anyone: true, Tell: true, Header: "X-Forwarded-For"},
		"everything": {Anyone: true, Skip: []string{"/*"}},
		"relative":   {Anyone: true, Skip: []string{"/a/../b"}},
		"injection":  {Anyone: true, Skip: []string{"/a {"}},
		"oauth2":     {Anyone: true, Skip: []string{"/oauth2/*"}},
	} {
		if _, err := set("photos.home.example.org", Rule{RouteSignin: bad}); !errors.Is(err, ErrInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, name := range []string{"nas.home.example.org"} {
		if _, err := set(name, Rule{RouteSignin: config.RouteSignin{Anyone: true}}); !errors.Is(err, ErrInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// the provider's own name would lock everyone out
	if _, err := m.PlanChange(ctx, Request{Action: "add", Name: "id.example.com", To: "127.0.0.1:1411", Signin: &Rule{Require: true, RouteSignin: config.RouteSignin{Anyone: true}}}); err == nil || !strings.Contains(err.Error(), "where people sign in") {
		t.Errorf("the provider's name: %v", err)
	}
}

// A rule edited by hand stays closed: nobody listed, or no provider.
func TestSigninFailsClosed(t *testing.T) {
	r := config.ProxyRoute{Name: "a.example.org", To: "127.0.0.1:80", Cert: "public", Signin: &config.RouteSignin{}}
	if s := Caddyfile(&config.Proxy{Routes: []config.ProxyRoute{r}}, nil); strings.Contains(s, "reverse_proxy") || !strings.Contains(s, "503") {
		t.Errorf("no provider:\n%s", s)
	}
	if s := Caddyfile(&config.Proxy{Signin: &config.ProxySignin{}, Routes: []config.ProxyRoute{r}}, nil); !strings.Contains(s, "@refused {\n\t\t\t\t\tpath *\n") {
		t.Errorf("nobody:\n%s", s)
	}
}

// People Pocket ID has no verified address of are named before they're
// refused: all of them, or only those a rule can let in.
func TestUnverified(t *testing.T) {
	ctx := context.Background()
	m, f, id := signinRig(t)
	ch, err := m.plan(ctx, Request{Action: "signin", Setup: &Setup{Issuer: "https://id.example.com", ClientID: "packrat", ClientSecret: "x", APIKey: "goodkey"}})
	if err != nil || len(ch.plan.Warnings) != 1 || !strings.Contains(ch.plan.Warnings[0], "address of Alex as verified") {
		t.Errorf("setup: %v %+v", err, ch)
	}
	if ch, err = m.plan(ctx, Request{Action: "signin", Setup: &Setup{Issuer: "https://id.example.com", ClientID: "packrat", ClientSecret: "x"}}); err != nil || !strings.Contains(strings.Join(ch.plan.Notes, "\n"), "has as verified can sign in") {
		t.Errorf("without a key: %v %+v", err, ch)
	}
	with(t, m)
	f.Written = map[string]string{sys.SigninKey: "goodkey\n"}
	for _, x := range []struct {
		rule config.RouteSignin
		warn bool
	}{
		{config.RouteSignin{Anyone: true}, true},
		{config.RouteSignin{Groups: []string{"family"}}, true},
		{config.RouteSignin{People: []string{"alex@example.com"}}, true},
		{config.RouteSignin{People: []string{"robin@example.com"}}, false},
	} {
		q := Request{Action: "set", Name: "photos.home.example.org", Signin: &Rule{Require: true, RouteSignin: x.rule}}
		ch, err := m.plan(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(strings.Join(ch.plan.Warnings, "\n"), "Alex as verified"); got != x.warn {
			t.Errorf("%+v: %v", x.rule, ch.plan.Warnings)
		}
		// Pocket ID down meanwhile: the reviewed plan still applies
		id.down = true
		if again, err := m.plan(ctx, q); err != nil || again.plan.Revision != ch.plan.Revision {
			t.Errorf("down: %v", err)
		}
		id.down = false
	}
}

// The page for a sign-in that fails gives the reason, as oauth2-proxy words
// it, and nothing of an error that isn't a refusal.
func TestFailedPage(t *testing.T) {
	p := failedPage(&config.ProxySignin{Provider: PocketID, Logout: "https://id.example.com/api/oidc/end-session"})
	tm, err := template.New("error.html").Parse(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		code            int
		msg, want, lack string
	}{
		{403, "email not verified: email in id_token (robin@example.com) isn't verified", "Email address is verified", "id_token"},
		{403, "CSRF cookie with name 'x' was not found", "blocks cookies", "CSRF"},
		{403, "Login Failed: The upstream identity provider returned an error: <b>access_denied", "&lt;b&gt;access_denied", "<b>"},
		{403, "", "You were refused", "blocks cookies"},
		{500, "token exchange failed: secret stuff", "error 500", "secret stuff"},
	} {
		var b strings.Builder
		if err := tm.Execute(&b, struct {
			StatusCode int
			Message    string
		}{x.code, x.msg}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(b.String(), x.want) || strings.Contains(b.String(), x.lack) || strings.ContainsAny(b.String(), "{}") && strings.Contains(b.String(), "{{") {
			t.Errorf("%d %s:\n%s", x.code, x.msg, b.String())
		}
	}
	if s := failedPage(&config.ProxySignin{Provider: OIDC}); strings.Contains(s, "Pocket ID") || strings.Contains(s, "WHO") {
		t.Errorf("another provider's:\n%s", s)
	}
}

func TestReLiteral(t *testing.T) {
	for _, s := range []string{"family", "a{b}c", "x`y\"z", "Ünïcode grp", `back\slash.*`, "7up", "a|b"} {
		re, err := regexp.Compile("(^|,)(" + reLiteral(s) + ")(,|$)")
		if err != nil || !re.MatchString("one,"+s+",two") || re.MatchString("one,"+s+"x") || re.MatchString("x"+s) {
			t.Errorf("%q: %v", s, err)
		}
		if strings.ContainsAny(reLiteral(s), "{}\"` ") {
			t.Errorf("%q has a character the Caddyfile reads: %s", s, reLiteral(s))
		}
	}
}

func TestCallbacks(t *testing.T) {
	m, _, _ := signinRig(t)
	st, err := m.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"https://*.example.net/oauth2/callback", "https://*.home.example.org/oauth2/callback", "https://jellyfin.lan/oauth2/callback"}; !slices.Equal(st.Callbacks, want) {
		t.Errorf("%v", st.Callbacks)
	}
	if len(st.CallbacksEach) != 3 || strings.Contains(strings.Join(st.CallbacksEach, ""), "*") {
		t.Errorf("%v", st.CallbacksEach)
	}
	if !st.Routes[3].Self || st.Routes[0].OpenPort == nil || st.Routes[0].OpenPort.Stack != "nvr" || st.Routes[1].OpenPort != nil {
		t.Errorf("routes: %+v", st.Routes)
	}
}

func TestAnswers(t *testing.T) {
	m, _, id := signinRig(t)
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	m.Now = func() time.Time { return now }
	if ok, _ := m.answers("https://id.example.com"); ok == nil || !*ok {
		t.Error("it answers")
	}
	id.down = true
	if ok, _ := m.answers("https://id.example.com"); !*ok {
		t.Error("asked again within the minute")
	}
}

// Set PACKRAT_CADDYFILE to a path to write the test's Caddyfile there, for a
// real Caddy to check.
func TestWriteCaddyfile(t *testing.T) {
	p := os.Getenv("PACKRAT_CADDYFILE")
	if p == "" {
		t.Skip("no PACKRAT_CADDYFILE")
	}
	r := func(name, to string, s *config.RouteSignin) config.ProxyRoute {
		return config.ProxyRoute{Name: name, To: to, Cert: "home", Signin: s}
	}
	c := &config.Proxy{Signin: &config.ProxySignin{Provider: PocketID, Issuer: "https://id.example.com", Logout: "https://id.example.com/api/oidc/end-session"}, Routes: []config.ProxyRoute{
		r("one.example.org", "127.0.0.1:18081", &config.RouteSignin{Anyone: true, Skip: []string{"/open/*", "/ping"}}),
		r("two.other.test", "127.0.0.1:18081", &config.RouteSignin{Groups: []string{"family", "a{b} `c`"}, People: []string{"robin@example.com"}, Tell: true, Header: "X-WebAuth-User"}),
		r("three.lan", "https://127.0.0.1:18443", &config.RouteSignin{People: []string{"robin@example.com"}, Tell: true}),
		r("plain.lan", "127.0.0.1:18081", nil),
	}}
	if err := os.WriteFile(p, []byte(Caddyfile(c, nil)), 0o644); err != nil {
		t.Fatal(err)
	}
}
