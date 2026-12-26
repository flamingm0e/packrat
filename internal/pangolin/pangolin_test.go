package pangolin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/sys"
)

// The fixtures are Newt 1.22.2 and Pangolin 1.28.3's integration API on
// the dev VM (dev/vm/scenarios/pangolin.sh): the site vault-01 (ID 2) in
// organization home, the resource photos.example.test to localhost:8099.

// fakeAPI answers like Pangolin's API from testdata, and records what was
// sent.
type fakeAPI struct {
	mu   sync.Mutex
	sent []string
	// answer: path → fixture file, or a JSON body for a change
	answer map[string]string
	status map[string]int
}

func (f *fakeAPI) Do(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer k1.secretsecret" {
		return resp(401, `{"data":null,"success":false,"error":true,"message":"Invalid API key","status":401}`), nil
	}
	key := r.Method + " " + strings.TrimPrefix(r.URL.RequestURI(), "/v1")
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		if len(b) > 0 {
			key += " " + string(b)
		}
	}
	f.sent = append(f.sent, key)
	path := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/v1")
	if code := f.status[path]; code != 0 {
		return resp(code, `{"data":null,"success":false,"error":true,"message":"Key does not have permission perform this action","status":403}`), nil
	}
	a, ok := f.answer[path]
	if !ok {
		return resp(404, `{"data":null,"success":false,"message":"no fixture for `+path+`"}`), nil
	}
	if strings.HasSuffix(a, ".json") {
		b, err := os.ReadFile(filepath.Join("testdata", a))
		if err != nil {
			return nil, err
		}
		a = string(b)
	}
	return resp(200, a), nil
}

func resp(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}
}

func api() *fakeAPI {
	return &fakeAPI{answer: map[string]string{
		"GET /org/home/sites":                    "sites.json",
		"GET /site/2":                            "site.json",
		"GET /org/home/resources":                "resources.json",
		"GET /org/home/domains":                  "domains.json",
		"GET /resource/1/policies":               "policies.json",
		"GET /resource/1/targets":                "targets.json",
		"PUT /org/home/resource":                 `{"data":{"resourceId":7,"defaultResourcePolicyId":9},"success":true}`,
		"PUT /resource/7/target":                 `{"data":{"targetId":3},"success":true}`,
		"POST /resource/7":                       `{"data":{},"success":true}`,
		"POST /resource/1":                       `{"data":{},"success":true}`,
		"POST /target/1":                         `{"data":{},"success":true}`,
		"GET /resource/7/policies":               `{"data":{"defaultPolicy":{"resourcePolicyId":9,"sso":true,"idpId":null,"roles":[{"roleId":1}],"users":[{"userId":"u1"}]},"sharedPolicy":null},"success":true}`,
		"POST /resource-policy/9/access-control": `{"data":{},"success":true}`,
		"POST /resource-policy/1/access-control": `{"data":{},"success":true}`,
		"DELETE /resource/1":                     `{"data":null,"success":true}`,
	}, status: map[string]int{}}
}

const newtID = "o9aalxylcq1wtd6"

func rig(t *testing.T, connected, key bool) (*Manager, *sys.Fake, *fakeAPI) {
	f := &sys.Fake{Dir: "testdata", ModTimes: map[string]time.Time{sys.NewtBin: {}, sys.NewtHealthFile: time.Date(2026, 12, 16, 19, 59, 27, 0, time.UTC)},
		Commands: map[string]string{sys.NewtBin + " --version": "version.txt", "systemctl is-active " + sys.NewtUnit: "active.txt",
			"journalctl " + strings.Join(sys.NewtLogArgs, " "): "journal-up.txt"},
		Files: map[string]string{}, OK: []string{"systemctl ", "rm "}}
	st := &config.Store{Dir: t.TempDir()}
	if connected {
		c := &config.Pangolin{Endpoint: "https://pangolin.example.test:9443", NewtID: newtID}
		if key {
			c.API = &config.PangolinAPI{URL: "https://api.example.test:9443/v1", Org: "home", SiteID: 2, SiteName: "vault-01"}
			f.Written = map[string]string{sys.PangolinKeyFile: "k1.secretsecret\n"}
		}
		if err := st.SavePangolin(c); err != nil {
			t.Fatal(err)
		}
	}
	a := api()
	now := time.Date(2026, 12, 16, 20, 30, 0, 0, time.UTC)
	return &Manager{Host: f, Store: st, HTTP: a, Arch: "amd64", SelfPort: 8484, Now: func() time.Time { return now }}, f, a
}

func TestRead(t *testing.T) {
	m, f, _ := rig(t, true, true)
	st, err := m.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Supported || !st.Installed || st.Version != "1.22.2" || st.UpdateAvailable || !st.Connected || !st.Running || st.Tunnel != "up" || st.UpSince == nil || st.DownSince != nil {
		t.Errorf("up: %+v", st)
	}
	a := st.API
	if a == nil || a.Error != "" || a.SiteID != 2 || a.SiteName != "vault-01" || !a.SiteOnline || len(a.Resources) != 1 || len(a.Domains) != 1 {
		t.Fatalf("api: %+v", a)
	}
	r := a.Resources[0]
	if r.Host != "photos.example.test" || r.Mode != "http" || len(r.Targets) != 1 || r.Targets[0].Host != "localhost" || r.Targets[0].Port != 8099 || r.Targets[0].Scheme != "http" || r.Self {
		t.Errorf("resource: %+v", r)
	}
	// sign-in off (sso 0 in the list), nothing else: open
	if r.SSO || !r.Open || len(r.SignIn) != 0 {
		t.Errorf("sign-in: %+v", r)
	}
	if a.Domains[0] != (Domain{ID: "domain1", Name: "example.test", OK: true}) {
		t.Errorf("domains: %+v", a.Domains)
	}
	// the tunnel goes down: since when it was first seen so, with why
	delete(f.ModTimes, sys.NewtHealthFile)
	f.Commands["journalctl "+strings.Join(sys.NewtLogArgs, " ")] = "journal-down.txt"
	st, _ = m.Read(context.Background())
	if st.Tunnel != "down" || st.DownSince == nil || st.LastError != "dial tcp 192.168.122.213:9443: connect: connection refused" {
		t.Errorf("down: %q %v %q", st.Tunnel, st.DownSince, st.LastError)
	}
	// not connected; a Newt that doesn't say its version isn't offered an update
	m2, f2, _ := rig(t, false, false)
	f2.Commands[sys.NewtBin+" --version"] = "empty.txt"
	st, _ = m2.Read(context.Background())
	if st.Connected || st.Tunnel != "" || st.API != nil || st.Version != "" || st.UpdateAvailable {
		t.Errorf("not connected: %+v", st)
	}
}

// Packrat's web UI published with nothing asked first is flagged; WebDAV
// on the same port signs in itself and isn't.
func TestSelfOpen(t *testing.T) {
	m, _, a := rig(t, true, true)
	b, _ := os.ReadFile("testdata/resources.json")
	a.answer["GET /org/home/resources"] = strings.ReplaceAll(string(b), `"port":8099`, `"port":8484`)
	tg, _ := os.ReadFile("testdata/targets.json")
	a.answer["GET /resource/1/targets"] = strings.ReplaceAll(string(tg), `"port":8099`, `"port":8484`)
	a.answer["GET /resource/1/targets"] = strings.ReplaceAll(a.answer["GET /resource/1/targets"], `"method":"http"`, `"method":"https"`)
	st, _ := m.Read(context.Background())
	if r := st.API.Resources[0]; !r.Self || !r.Open || r.Targets[0].Scheme != "https" {
		t.Errorf("Packrat's UI (https, from its targets): %+v", r)
	}
	m.cache = nil
	a.answer["GET /resource/1/targets"] = strings.ReplaceAll(strings.ReplaceAll(string(tg), `"port":8099`, `"port":8484`), `"path":null`, `"path":"/dav/"`)
	st, _ = m.Read(context.Background())
	if r := st.API.Resources[0]; r.Self {
		t.Errorf("WebDAV: %+v", r)
	}
}

func TestAlert(t *testing.T) {
	m, f, _ := rig(t, true, false)
	delete(f.ModTimes, sys.NewtHealthFile)
	f.Commands["journalctl "+strings.Join(sys.NewtLogArgs, " ")] = "journal-down.txt"
	now := time.Date(2026, 12, 16, 20, 30, 0, 0, time.UTC)
	m.Now = func() time.Time { return now }
	if c := m.Conditions(context.Background()); len(c) != 0 {
		t.Errorf("just down: %v", c)
	}
	now = now.Add(DownAlert)
	c := m.Conditions(context.Background())["pangolin_down:site"]
	if c.Event != "pangolin_down" || !strings.Contains(c.Detail, "pangolin.example.test:9443: dial tcp") {
		t.Errorf("down 10 minutes: %+v", c)
	}
	f.ModTimes[sys.NewtHealthFile] = now
	if c := m.Conditions(context.Background()); len(c) != 0 {
		t.Errorf("up again: %v", c)
	}
}

// Connecting downloads Newt as a job when it isn't there: every step is
// allowed in a job's unit, the checksum is the pinned one, and the secret
// is in the env file only, never in the plan.
func TestConnect(t *testing.T) {
	m, f, _ := rig(t, false, false)
	delete(f.ModTimes, sys.NewtBin)
	paste := "newt --id " + newtID + " --secret abcdefgh12345678 --endpoint https://pangolin.example.test:9443"
	pl, err := m.PlanChange(context.Background(), Request{Action: "connect", Paste: paste})
	if err != nil {
		t.Fatal(err)
	}
	if !pl.job || strings.Contains(strings.Join(pl.Commands, "\n"), "abcdefgh12345678") || !strings.Contains(pl.Pkr, "--newt-id "+newtID) {
		t.Errorf("plan: %+v", pl)
	}
	var cmds []string
	for _, s := range pl.steps {
		if s.Kind == "file" {
			if err := sys.AllowedFile(s.Dir); err != nil {
				t.Error(err)
			}
			continue
		}
		cmds = append(cmds, strings.Join(s.Cmd, " "))
		if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgs(sys.JobUnit(9, "step"), "test", s.Cmd)); err != nil {
			t.Errorf("%v: %v", s.Cmd, err)
		}
	}
	if cmds[0] != "install -d -m 0755 "+sys.NewtDir {
		t.Errorf("Newt's folder first, open to its user: %v", cmds[0])
	}
	if cmds[1] != "curl -fsSL --proto =https --create-dirs -o "+sys.NewtDownload+" https://github.com/fosrl/newt/releases/download/1.22.2/newt_linux_amd64" ||
		!strings.HasPrefix(pl.steps[2].New, "334b44de3c1de86e00317e913c5341c800bb68ff58de91b4cd0f3e732be83b18  ") {
		t.Errorf("download: %v %q", cmds[1], pl.steps[2].New)
	}
	if sys.AllowedWrite("systemd-run", sys.JobUnitArgs(sys.JobUnit(9, "s"), "t", []string{"curl", "-fsSL", "--proto", "=https", "--create-dirs", "-o", sys.NewtDownload, "https://example.com/newt"})) == nil {
		t.Error("only Newt's release may be downloaded")
	}
	// the same pasted as Compose's environment
	q := Request{Action: "connect", Paste: "    environment:\n      - PANGOLIN_ENDPOINT=https://pangolin.example.test:9443\n      - NEWT_ID=" + newtID + "\n      - NEWT_SECRET=abcdefgh12345678\n", Revision: pl.Revision}
	if _, err := m.Apply(context.Background(), q, "admin"); err == nil || !strings.Contains(err.Error(), "jobs aren't available") {
		t.Fatalf("apply without jobs: %v", err)
	}
	if env := f.Written[sys.NewtEnvFile]; env != sys.PangolinEnv("https://pangolin.example.test:9443", newtID, "abcdefgh12345678") {
		t.Errorf("env: %q", env)
	}
	if c, _ := m.Store.Pangolin(); c == nil || c.NewtID != newtID || c.Endpoint != "https://pangolin.example.test:9443" {
		t.Errorf("config: %+v", c)
	}
	for _, bad := range []Request{{Action: "connect", Endpoint: "http://pangolin.example.test", NewtID: newtID, Secret: "abcdefgh12345678"},
		{Action: "connect", Endpoint: "https://pangolin.example.test", NewtID: newtID, Secret: "abc\nNEWT_X=1"},
		{Action: "connect", Endpoint: "https://pangolin.example.test", NewtID: "x y", Secret: "abcdefgh12345678"}} {
		if _, err := m.PlanChange(context.Background(), bad); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

// With Newt installed at this Packrat's version, connecting writes the
// service and starts it right away.
func TestConnectInstalled(t *testing.T) {
	m, f, _ := rig(t, false, false)
	q := Request{Action: "connect", Endpoint: "https://pangolin.example.test:9443/", NewtID: newtID, Secret: "abcdefgh12345678"}
	pl, err := m.PlanChange(context.Background(), q)
	if err != nil || pl.job {
		t.Fatalf("%+v %v", pl, err)
	}
	q.Revision = pl.Revision
	if _, err := m.Apply(context.Background(), q, "admin"); err != nil {
		t.Fatal(err)
	}
	if f.Written[sys.NewtUnitFile] != sys.NewtUnitText() || !slices.Contains(f.Calls, "systemctl restart "+sys.NewtUnit) || !slices.Contains(f.Calls, "systemctl enable "+sys.NewtUnit) {
		t.Errorf("calls: %v", f.Calls)
	}
	// the same site, another endpoint: the saved secret is kept
	pl, err = m.PlanChange(context.Background(), Request{Action: "connect", Endpoint: "https://pangolin2.example.test", NewtID: newtID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.PlanChange(context.Background(), Request{Action: "connect", Endpoint: "https://pangolin.example.test:9443", NewtID: newtID}); err == nil {
		t.Error("the same site again: nothing to do")
	}
}

func TestKey(t *testing.T) {
	m, f, a := rig(t, true, false)
	q := Request{Action: "key", APIURL: "https://api.example.test:9443/v1/", Org: "home", APIKey: "k1.secretsecret"}
	pl, err := m.PlanChange(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(pl.Notes, " "), "site vault-01 (ID 2)") || strings.Contains(strings.Join(pl.Commands, " "), "secretsecret") {
		t.Errorf("plan: %+v", pl)
	}
	q.Revision = pl.Revision
	if _, err := m.Apply(context.Background(), q, "admin"); err != nil {
		t.Fatal(err)
	}
	if f.Written[sys.PangolinKeyFile] != "k1.secretsecret\n" {
		t.Errorf("key: %q", f.Written[sys.PangolinKeyFile])
	}
	if c, _ := m.Store.Pangolin(); c.API == nil || c.API.URL != "https://api.example.test:9443/v1" || c.API.SiteID != 2 {
		t.Errorf("config: %+v", c.API)
	}
	// a key that's refused, or another organization's site
	if _, err := m.PlanChange(context.Background(), Request{Action: "key", APIURL: "https://api.example.test/v1", Org: "home", APIKey: "k2.wrongwrong"}); err == nil || !strings.Contains(err.Error(), "refused the API key") {
		t.Errorf("wrong key: %v", err)
	}
	b, _ := os.ReadFile("testdata/site.json")
	a.answer["GET /site/2"] = strings.ReplaceAll(string(b), newtID, "someoneelse0000")
	if _, err := m.PlanChange(context.Background(), Request{Action: "key", APIURL: "https://api.example.test/v1", Org: "home", APIKey: "k1.secretsecret"}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "no site in organization home") {
		t.Errorf("not our site: %v", err)
	}
}

func TestPublish(t *testing.T) {
	m, _, a := rig(t, true, true)
	off := false
	q := Request{Action: "publish", Name: "jellyfin.example.test", To: "localhost:8096", SignIn: &off}
	pl, err := m.PlanChange(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"PUT /org/home/resource  {name: jellyfin.example.test, subdomain: jellyfin, domainId: domain1, mode: http}",
		"PUT /resource/<new>/target  {siteId: 2, ip: localhost, port: 8096, method: http}",
		"POST /resource-policy/<its policy>/access-control  {sso: false}"}
	if !slices.Equal(pl.Commands, want) || pl.Pkr != "pkr pangolin publish jellyfin.example.test --to localhost:8096 --sign-in off" {
		t.Errorf("plan:\n%s\n%s", strings.Join(pl.Commands, "\n"), pl.Pkr)
	}
	q.Revision = pl.Revision
	a.sent = nil
	if _, err := m.Apply(context.Background(), q, "admin"); err != nil {
		t.Fatal(err)
	}
	var made []string
	for _, s := range a.sent {
		if !strings.HasPrefix(s, "GET") {
			made = append(made, s)
		}
	}
	wantSent := []string{`PUT /org/home/resource {"domainId":"domain1","mode":"http","name":"jellyfin.example.test","subdomain":"jellyfin"}`,
		`PUT /resource/7/target {"enabled":true,"ip":"localhost","method":"http","port":8096,"siteId":2}`,
		`POST /resource-policy/9/access-control {"roleIds":[1],"sso":false,"userIds":["u1"]}`}
	if !slices.Equal(made, wantSent) {
		t.Errorf("sent:\n%s", strings.Join(made, "\n"))
	}
	// a short name goes under the first domain; a name taken, refused
	if pl, err = m.PlanChange(context.Background(), Request{Action: "publish", Name: "media", To: "127.0.0.1:8096"}); err != nil || !strings.Contains(pl.Commands[0], "name: media.example.test, subdomain: media") {
		t.Errorf("short: %v %v", pl, err)
	}
	if _, err := m.PlanChange(context.Background(), Request{Action: "publish", Name: "photos.example.test", To: "localhost:1"}); !errors.Is(err, ErrInput) {
		t.Errorf("taken: %v", err)
	}
	if _, err := m.PlanChange(context.Background(), Request{Action: "publish", Name: "x.example.com", To: "localhost:1"}); !errors.Is(err, ErrInput) {
		t.Errorf("other domain: %v", err)
	}
	// Packrat's own UI without sign-in: warned
	pl, _ = m.PlanChange(context.Background(), Request{Action: "publish", Name: "packrat", To: "localhost:8484", HTTPS: true, SignIn: &off})
	if !strings.Contains(strings.Join(pl.Notes, " "), "Packrat's own web UI") {
		t.Errorf("self: %v", pl.Notes)
	}
	// a reverse proxy name behind Caddy
	hh := "photos.home.arpa"
	pl, _ = m.PlanChange(context.Background(), Request{Action: "publish", Name: "pics", To: "localhost:443", HTTPS: true, HostHeader: &hh})
	if !slices.Contains(pl.Commands, "POST /resource/<new>  {tlsServerName: photos.home.arpa, setHostHeader: photos.home.arpa}") {
		t.Errorf("host header: %v", pl.Commands)
	}
	// a key that may not: Pangolin's message, with the way out
	a.status["PUT /org/home/resource"] = 403
	q = Request{Action: "publish", Name: "media", To: "localhost:8096"}
	pl, _ = m.PlanChange(context.Background(), q)
	q.Revision = pl.Revision
	if _, err := m.Apply(context.Background(), q, "admin"); err == nil || !strings.Contains(err.Error(), "may not do this") {
		t.Errorf("forbidden: %v", err)
	}
}

func TestEditAndUnpublish(t *testing.T) {
	m, _, a := rig(t, true, true)
	on := true
	q := Request{Action: "edit", ResourceID: 1, To: "localhost:2283", SignIn: &on}
	pl, err := m.PlanChange(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"POST /resource-policy/<photos.example.test's policy>/access-control  {sso: true}", "POST /target/1  {ip: localhost, port: 2283, method: http}"}
	if !slices.Equal(pl.Commands, want) {
		t.Errorf("edit: %v", pl.Commands)
	}
	q.Revision = pl.Revision
	a.sent = nil
	if _, err := m.Apply(context.Background(), q, "admin"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(a.sent, `POST /target/1 {"ip":"localhost","method":"http","port":2283}`) || !slices.Contains(a.sent, `POST /resource-policy/1/access-control {"roleIds":[],"sso":true,"userIds":[]}`) {
		t.Errorf("sent: %v", a.sent)
	}
	q = Request{Action: "unpublish", ResourceID: 1}
	pl, _ = m.PlanChange(context.Background(), q)
	q.Revision = pl.Revision
	a.sent = nil
	if _, err := m.Apply(context.Background(), q, "admin"); err != nil || !slices.Contains(a.sent, "DELETE /resource/1") {
		t.Errorf("unpublish: %v %v", a.sent, err)
	}
	if _, err := m.PlanChange(context.Background(), Request{Action: "unpublish", ResourceID: 5}); !errors.Is(err, ErrInput) {
		t.Errorf("not ours: %v", err)
	}
	// a stale plan is refused
	if _, err := m.Apply(context.Background(), Request{Action: "unpublish", ResourceID: 1, Revision: "x"}, "admin"); !errors.Is(err, ErrStale) {
		t.Errorf("stale: %v", err)
	}
}

func TestDisconnect(t *testing.T) {
	m, f, _ := rig(t, true, true)
	f.ModTimes[sys.NewtUnitFile] = time.Time{}
	q := Request{Action: "disconnect"}
	pl, err := m.PlanChange(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	if _, err := m.Apply(context.Background(), q, "admin"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"systemctl disable --now " + sys.NewtUnit, "rm -f " + sys.NewtEnvFile, "rm -f " + sys.PangolinKeyFile, "rm -f " + sys.NewtBin, "rm -rf " + sys.NewtStateDir} {
		if !slices.Contains(f.Calls, c) {
			t.Errorf("no %q in %v", c, f.Calls)
		}
	}
	if c, _ := m.Store.Pangolin(); c != nil {
		t.Errorf("config left: %+v", c)
	}
}

func TestStatusJSON(t *testing.T) {
	m, _, _ := rig(t, true, true)
	st, _ := m.Read(context.Background())
	b, _ := json.Marshal(st)
	for _, k := range []string{`"tunnel":"up"`, `"available":"1.22.2"`, `"resources":[{"id":1`, `"sign_in":[]`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("no %s in %s", k, b)
		}
	}
}

func TestEditProtection(t *testing.T) {
	m, _, a := rig(t, true, true)
	q := Request{Action: "edit", ResourceID: 1, To: "localhost:8484"}
	pl, err := m.PlanChange(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(pl.Notes, " "), "Packrat's own web UI") {
		t.Fatal(pl.Notes)
	}
	on := true
	q.SignIn = &on
	pl, err = m.PlanChange(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	a.status["POST /resource-policy/1/access-control"] = 403
	if _, err = m.Apply(t.Context(), q, "admin"); err == nil || strings.Contains(strings.Join(a.sent, " "), "POST /target/") {
		t.Fatalf("%v: %v", err, a.sent)
	}
}
func TestSiteCredentials(t *testing.T) {
	m, _, a := rig(t, true, true)
	q := Request{Action: "key", APIURL: "https://other.example.test/v1", Org: "home"}
	if _, err := m.PlanChange(t.Context(), q); !errors.Is(err, ErrInput) || len(a.sent) > 0 {
		t.Fatalf("%v: %v", err, a.sent)
	}
	q.APIURL = "https://api.example.test:9443/v1/"
	if _, err := m.PlanChange(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	pl, err := m.PlanChange(t.Context(), Request{Action: "connect", Endpoint: "https://old.example.test", Paste: "newt --id abcdefgh12345678 --secret abcdefgh12345678 --endpoint https://new.example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pl.Pkr, "https://new.example.test") {
		t.Fatal(pl.Pkr)
	}
}
func TestResourceRevision(t *testing.T) {
	for _, tc := range []struct{ path, file, old, new string }{
		{"GET /org/home/resources", "resources.json", "photos.example.test", "new.example.test"},
		{"GET /resource/1/targets", "targets.json", "8099", "8888"},
	} {
		m, _, a := rig(t, true, true)
		q := Request{Action: "unpublish", ResourceID: 1}
		pl, err := m.PlanChange(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		q.Revision = pl.Revision
		b, err := os.ReadFile("testdata/" + tc.file)
		if err != nil {
			t.Fatal(err)
		}
		a.answer[tc.path] = strings.ReplaceAll(string(b), tc.old, tc.new)
		if _, err = m.Apply(t.Context(), q, "admin"); !errors.Is(err, ErrStale) || slices.Contains(a.sent, "DELETE /resource/1") {
			t.Fatalf("%v: %v", err, a.sent)
		}
	}
}
func TestRequireExclusiveTargets(t *testing.T) {
	for _, body := range []string{
		`{"success":true,"data":{"targets":[{"siteId":2},{"siteId":3}],"pagination":{"total":2}}}`,
		`{"success":true,"data":{"targets":[{"siteId":2}],"pagination":{"total":2}}}`,
		`{"success":false}`,
	} {
		m, _, a := rig(t, true, true)
		a.answer["GET /resource/1/targets"] = body
		for _, action := range []string{"edit", "unpublish"} {
			if _, err := m.PlanChange(t.Context(), Request{Action: action, ResourceID: 1, To: "localhost:8099"}); !errors.Is(err, ErrInput) {
				t.Errorf("%s accepted %s: %v", action, body, err)
			}
		}
	}
}
func TestClearProxyName(t *testing.T) {
	m, _, a := rig(t, true, true)
	dash := "-"
	q := Request{Action: "edit", ResourceID: 1, To: "localhost:8099", HostHeader: &dash}
	pl, err := m.PlanChange(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	if _, err = m.Apply(t.Context(), q, "admin"); err != nil || !slices.Contains(a.sent, `POST /resource/1 {"setHostHeader":null,"tlsServerName":null}`) {
		t.Fatalf("%v: %v", err, a.sent)
	}
}
func TestPublishCleanup(t *testing.T) {
	for _, status := range []int{0, 403} {
		m, _, a := rig(t, true, true)
		a.status["PUT /resource/7/target"] = 403
		a.answer["DELETE /resource/7"] = `{"success":true}`
		a.status["DELETE /resource/7"] = status
		q := Request{Action: "publish", Name: "media", To: "localhost:8099"}
		pl, err := m.PlanChange(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		q.Revision = pl.Revision
		_, err = m.Apply(t.Context(), q, "admin")
		if err == nil || !slices.Contains(a.sent, "DELETE /resource/7") || strings.Contains(err.Error(), "Could not remove") != (status != 0) {
			t.Fatalf("%v: %v", err, a.sent)
		}
	}
}
