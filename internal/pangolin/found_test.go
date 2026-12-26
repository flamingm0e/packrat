package pangolin

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/sys"
)

// The services are the reference NAS's (newt.service with its settings
// in /etc/newt/newt.env, made by hand before Packrat ran the site), with
// a Newt container's unit (not Newt's program: left out) and a second,
// stopped Newt with flags.

const outsideLog = "journalctl -u newt.service -o short-iso --no-pager -n 200"

func outside(t *testing.T, connected, key bool) (*Manager, *sys.Fake, *fakeAPI) {
	m, f, a := rig(t, connected, key)
	f.Commands["systemctl "+strings.Join(sys.ServicesArgs, " ")] = "services.txt"
	f.Commands[outsideLog] = "journal-outside.txt"
	f.Commands["journalctl -u site-b.service -o short-iso --no-pager -n 200"] = "empty.txt"
	f.Files["/etc/newt/newt.env"] = "newt.env"
	return m, f, a
}

func TestOutsideFound(t *testing.T) {
	m, _, _ := outside(t, false, false)
	st, err := m.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	e := st.External
	if e == nil || e.Unit != "newt.service" || e.Program != "/usr/local/bin/newt" || !e.Running || !e.Enabled || e.Missing {
		t.Fatalf("external: %+v", e)
	}
	if !st.Connected || st.Unit != "newt.service" || st.Endpoint != "https://pangolin.example.test:9443" || st.NewtID != newtID || !st.Running {
		t.Errorf("the site through it: %+v", st)
	}
	if st.Tunnel != "up" || st.UpSince == nil || st.UpSince.UTC().Format("2006-01-02 15:04") != "2026-12-15 04:33" || e.Version != "1.22.2" {
		t.Errorf("tunnel from its log: %q %v %q", st.Tunnel, st.UpSince, e.Version)
	}
	if !e.TakeOver || !slices.Equal(e.From, []string{"/etc/newt/newt.env"}) || len(e.Extra) != 0 {
		t.Errorf("take over: %+v", e)
	}
	// the stopped Newt with flags is another; the container's unit isn't one
	if len(st.Others) != 1 || st.Others[0].Unit != "site-b.service" || st.Others[0].Running || st.Others[0].NewtID != "other12345678" ||
		!slices.Equal(st.Others[0].Extra, []string{"--log-level", "DNS", "MTU"}) || st.Others[0].Endpoint != "https://other.example.test" {
		t.Errorf("others: %+v", st.Others)
	}
	b, _ := json.Marshal(st)
	if strings.Contains(string(b), "outsidesecret") || strings.Contains(string(b), "othersecret") {
		t.Error("a secret in the status")
	}
	// its log, Show the log
	unit, lines, err := m.SiteLog(context.Background())
	if err != nil || unit != "newt.service" || len(lines) != 6 {
		t.Errorf("log: %s %d %v", unit, len(lines), err)
	}
}

func TestOutsideDownAndConfig(t *testing.T) {
	m, f, _ := outside(t, false, false)
	f.Commands[outsideLog] = "journal-outside-down.txt"
	st, _ := m.Read(context.Background())
	if st.Tunnel != "down" || st.LastError != "dial tcp 192.0.2.10:9443: connect: connection refused" {
		t.Errorf("down: %q %q", st.Tunnel, st.LastError)
	}
	// settings only in Newt's config.json (no env file): read from there
	m2, f2, _ := outside(t, false, false)
	delete(f2.Files, "/etc/newt/newt.env")
	f2.Written = map[string]string{"/root/.config/newt-client/config.json": `{"id":"` + newtID + `","secret":"configsecret1234","endpoint":"https://pangolin.example.test:9443","tlsClientCert":""}`}
	st, _ = m2.Read(context.Background())
	if e := st.External; e == nil || e.NewtID != newtID || !e.TakeOver || !slices.Equal(e.From, []string{"/root/.config/newt-client/config.json"}) || e.secret != "configsecret1234" {
		t.Errorf("from config.json: %+v", e)
	}
	// a client certificate isn't something Packrat's Newt is given
	m2.forget()
	f2.Written["/root/.config/newt-client/config.json"] = strings.Replace(f2.Written["/root/.config/newt-client/config.json"], `"tlsClientCert":""`, `"tlsClientCert":"/etc/newt/client.pem"`, 1)
	st, _ = m2.Read(context.Background())
	if e := st.External; e.TakeOver || !strings.Contains(e.WhyNot, "client certificate") {
		t.Errorf("client certificate: %+v", e)
	}
}

// The API key works on it as it is: saved with the service named, and
// read through it afterwards.
func TestOutsideKey(t *testing.T) {
	m, _, _ := outside(t, false, false)
	q := Request{Action: "key", APIURL: "https://api.example.test:9443/v1", Org: "home", APIKey: "k1.secretsecret"}
	pl, err := m.PlanChange(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	if _, err := m.Apply(context.Background(), q, "admin"); err != nil {
		t.Fatal(err)
	}
	c, _ := m.Store.Pangolin()
	if c == nil || c.Unit != "newt.service" || c.NewtID != newtID || c.API == nil || c.API.SiteID != 2 {
		t.Fatalf("config: %+v", c)
	}
	st, _ := m.Read(context.Background())
	if st.External == nil || st.API == nil || st.API.Error != "" || len(st.API.Resources) != 1 {
		t.Errorf("read through it: %+v %+v", st.External, st.API)
	}
	// Packrat doesn't stop, remove or update it
	for _, a := range []string{"disconnect", "update"} {
		if _, err := m.PlanChange(context.Background(), Request{Action: a}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "outside Packrat") {
			t.Errorf("%s: %v", a, err)
		}
	}
	// restarting it is fine
	pl, err = m.PlanChange(context.Background(), Request{Action: "restart"})
	if err != nil || pl.Commands[0] != "systemctl restart newt.service" {
		t.Errorf("restart: %+v %v", pl, err)
	}
	// connecting here as well would be a second Newt for the site
	if _, err := m.PlanChange(context.Background(), Request{Action: "connect", Endpoint: "https://pangolin.example.test:9443", NewtID: newtID, Secret: "abcdefgh12345678"}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "take-over") {
		t.Errorf("connect the same site: %v", err)
	}
}

// Taking it over: the same values in Packrat's files, the other service
// stopped and off at boot (its files stay), packrat-newt.service started.
func TestTakeOver(t *testing.T) {
	m, f, _ := outside(t, false, false)
	pl, err := m.PlanChange(context.Background(), Request{Action: "take-over"})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(append(pl.Commands, pl.Notes...), "\n")
	if pl.job || strings.Contains(all, "outsidesecret") || !strings.Contains(all, "systemctl disable --now newt.service") || pl.Pkr != "pkr pangolin take-over" {
		t.Errorf("plan: %+v", pl)
	}
	if _, err := m.Apply(context.Background(), Request{Action: "take-over", Revision: pl.Revision}, "admin"); err != nil {
		t.Fatal(err)
	}
	if f.Written[sys.NewtEnvFile] != sys.PangolinEnv("https://pangolin.example.test:9443", newtID, "outsidesecret1234") {
		t.Errorf("env: %q", f.Written[sys.NewtEnvFile])
	}
	if clear := slices.Index(f.Calls, "systemctl reset-failed newt.servic[e]"); clear < slices.Index(f.Calls, "systemctl disable --now newt.service") {
		t.Errorf("a failed state isn't cleared after the stop: %q", f.Calls)
	}
	stop, start := slices.Index(f.Calls, "systemctl disable --now newt.service"), slices.Index(f.Calls, "systemctl restart "+sys.NewtUnit)
	if stop < 0 || start < stop || f.Written[sys.NewtUnitFile] != sys.NewtUnitText() {
		t.Errorf("calls: %v", f.Calls)
	}
	if c, _ := m.Store.Pangolin(); c == nil || c.Unit != "" || c.NewtID != newtID {
		t.Errorf("config: %+v", c)
	}
	// without Packrat's Newt yet: a job, the download first, then the switch
	m2, f2, _ := outside(t, false, false)
	delete(f2.ModTimes, sys.NewtBin)
	pl, err = m2.PlanChange(context.Background(), Request{Action: "take-over"})
	if err != nil || !pl.job {
		t.Fatalf("%+v %v", pl, err)
	}
	// the tunnel is down from the stop to the start: the service is there
	// before, and no step between is a unit of its own (20 seconds each)
	step := func(want string) int {
		return slices.IndexFunc(pl.steps, func(s jobs.Step) bool { return strings.Contains(s.Dir+strings.Join(s.Cmd, " "), want) })
	}
	stops, starts := step("disable --now newt.service"), step("restart "+sys.NewtUnit)
	if w := step(sys.NewtUnitFile); w < 0 || w > stops || stops > starts {
		t.Errorf("service written at %d, stop %d, start %d", w, stops, starts)
	}
	for _, s := range pl.steps[stops : starts+1] {
		if s.Kind != "run" {
			t.Errorf("%v is a %s", s.Cmd, s.Kind)
		}
	}
	var cmds []string
	for _, s := range pl.steps {
		if s.Kind == "file" {
			continue
		}
		cmds = append(cmds, strings.Join(s.Cmd, " "))
		if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgs(sys.JobUnit(9, "step"), "test", s.Cmd)); err != nil {
			t.Errorf("%v: %v", s.Cmd, err)
		}
	}
	if !strings.HasPrefix(cmds[1], "curl ") || slices.Index(cmds, "systemctl disable --now newt.service") < slices.Index(cmds, "mv -f "+sys.NewtDownload+" "+sys.NewtBin) {
		t.Errorf("steps: %v", cmds)
	}
}

// A take-over that didn't finish (Packrat's Newt not running, the other
// one still is) shows the site through the other again, to take over.
func TestTakeOverUnfinished(t *testing.T) {
	m, f, _ := outside(t, true, false)
	f.Commands["systemctl is-active "+sys.NewtUnit] = "empty.txt"
	st, _ := m.Read(context.Background())
	if st.External == nil || st.External.Unit != "newt.service" || st.Tunnel != "up" {
		t.Fatalf("unfinished: %+v", st.External)
	}
	if _, err := m.PlanChange(context.Background(), Request{Action: "take-over"}); err != nil {
		t.Error(err)
	}
	// with Packrat's running, the other is one of Others
	m2, _, _ := outside(t, true, false)
	st, _ = m2.Read(context.Background())
	if st.External != nil || st.Unit != sys.NewtUnit || len(st.Others) != 2 || st.Others[0].Unit != "newt.service" {
		t.Errorf("Packrat's own: %+v %+v", st.External, st.Others)
	}
}

// pangolin.toml names a service that's gone: down, and Disconnect forgets it.
func TestOutsideMissing(t *testing.T) {
	m, f, _ := outside(t, false, false)
	if err := m.Store.SavePangolin(&config.Pangolin{Endpoint: "https://pangolin.example.test:9443", NewtID: newtID, Unit: "gone-newt.service"}); err != nil {
		t.Fatal(err)
	}
	f.Commands["journalctl -u gone-newt.service -o short-iso --no-pager -n 200"] = "empty.txt"
	st, _ := m.Read(context.Background())
	if st.External == nil || !st.External.Missing || st.Tunnel != "down" || st.LastError != "gone-newt.service isn't on this system any more" {
		t.Fatalf("missing: %+v %q", st.External, st.LastError)
	}
	if _, err := m.PlanChange(context.Background(), Request{Action: "take-over"}); !errors.Is(err, ErrInput) {
		t.Errorf("take over a missing one: %v", err)
	}
	pl, err := m.PlanChange(context.Background(), Request{Action: "disconnect"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Apply(context.Background(), Request{Action: "disconnect", Revision: pl.Revision}, "admin"); err != nil {
		t.Fatal(err)
	}
	if c, _ := m.Store.Pangolin(); c != nil {
		t.Errorf("forgotten: %+v", c)
	}
}

func TestOutsideAllowed(t *testing.T) {
	if err := sys.Allowed("systemctl", sys.ServicesArgs); err != nil {
		t.Error(err)
	}
	if err := sys.Allowed("journalctl", sys.NewtLogFor("newt.service")); err != nil {
		t.Error(err)
	}
	for _, u := range []string{"sshd.service", "newt.service; rm", "packratd.service"} {
		if sys.Allowed("journalctl", sys.NewtLogFor(u)) == nil || sys.AllowedWrite("systemctl", []string{"disable", "--now", u}) == nil {
			t.Errorf("%s allowed", u)
		}
	}
	for _, c := range [][]string{{"disable", "--now", "newt.service"}, {"reset-failed", "newt.servic[e]"}, {"restart", "pangolin-site.service"}} {
		if err := sys.AllowedWrite("systemctl", c); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
}

// Only a Newt's failed state is cleared, one service at a time.
func TestClearFailedAllowed(t *testing.T) {
	for _, p := range []string{"sshd.servic[e]", "newt*.servic[e]", "*", "newt.service"} {
		if sys.AllowedWrite("systemctl", []string{"reset-failed", p}) == nil {
			t.Errorf("%s allowed", p)
		}
	}
}
