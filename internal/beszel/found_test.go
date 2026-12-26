package beszel

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/sys"
)

// services.txt is an agent installed with Beszel's own script: its settings
// are in the unit, its updater is a service of its own with a timer.

const theirs = "0123456789abcdef0123456789abcdef0123456789abcdef" // testdata/fingerprint

var scan = "systemctl " + strings.Join(sys.ServicesArgs, " ")

func outside(t *testing.T) (*Manager, *sys.Fake) {
	m, f, _ := rig(t, false)
	f.Commands[scan] = "services.txt"
	f.Commands["journalctl "+strings.Join(sys.BeszelLogFor("beszel-agent.service"), " ")] = "up.txt"
	f.Files["/etc/passwd"], f.Files["/etc/group"], f.Files["/var/lib/beszel-agent/fingerprint"] = "passwd", "group-beszel", "fingerprint"
	f.ModTimes["/etc/systemd/system/beszel-agent-update.timer"] = time.Unix(1, 0)
	return m, f
}

func TestFound(t *testing.T) {
	m, _ := outside(t)
	st, err := m.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	e := st.External
	if e == nil || st.Configured {
		t.Fatalf("%+v", st)
	}
	if e.Unit != "beszel-agent.service" || !e.Running || !e.Enabled || e.Hub != hub || e.State != "connected" || !e.Docker || !e.TakeOver || !slices.Equal(e.Extra, []string{"EXTRA_FILESYSTEMS"}) {
		t.Errorf("%+v", e)
	}
	if e.key != pubKey || e.token != token || e.fingerprint != theirs {
		t.Errorf("key %q, token %q, fingerprint %q", e.key, e.token, e.fingerprint)
	}
	if b, _ := json.Marshal(st); strings.Contains(string(b), token) || strings.Contains(string(b), theirs) {
		t.Error("a secret in the status")
	}
}

// show is one service as systemctl shows it.
func show(unit, args, env, files string) string {
	return "ExecStart={ path=/usr/local/bin/beszel-agent ; argv[]=/usr/local/bin/beszel-agent" + args + " ; ignore_errors=no ; pid=1 }\nEnvironment=" + env +
		"\nEnvironmentFiles=" + files + "\nUser=beszel\nId=" + unit + "\nActiveState=active\nUnitFileState=enabled\n"
}

func TestFoundSettings(t *testing.T) {
	for name, c := range map[string]struct {
		text, why string
	}{
		"flags":           {show("beszel.service", " -key "+pubKey+" --token="+token+" -url "+hub+"/", "", ""), ""},
		"prefix":          {show("beszel.service", "", `"BESZEL_AGENT_KEY=`+pubKey+` hub" BESZEL_AGENT_TOKEN=`+token+" BESZEL_AGENT_HUB_URL="+hub, ""), ""},
		"file":            {show("beszel.service", "", "", "/etc/beszel.env (ignore_errors=no)"), ""},
		"token file":      {show("beszel.service", "", `"KEY=`+pubKey+`" TOKEN_FILE=/etc/beszel.token HUB_URL=`+hub, ""), ""},
		"key flag's file": {show("beszel.service", " -k /etc/beszel.key -t "+token+" -u "+hub, "", ""), ""},
		"the hub calls":   {show("beszel.service", "", `"KEY=`+pubKey+`"`, ""), "the hub calls it"},
		"two keys":        {show("beszel.service", "", "\"KEY=ssh-rsa AAAA\" TOKEN="+token+" HUB_URL="+hub, ""), "can't read"},
		"another name":    {show("monitor.service", "", `"KEY=`+pubKey+`" TOKEN=`+token+" HUB_URL="+hub, ""), "named for Beszel"},
	} {
		m, f := outside(t)
		dir := t.TempDir()
		for n, text := range map[string]string{"s": c.text, "env": "# x\nKEY='" + pubKey + "'\nTOKEN=" + token + "\nHUB_URL=\"" + hub + "\"\n", "token": token + "\n", "key": pubKey + " hub\n", "passwd": "", "group": ""} {
			if err := os.WriteFile(filepath.Join(dir, n), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		f.Dir, f.Commands, f.ModTimes = dir, map[string]string{scan: "s"}, map[string]time.Time{}
		f.Files = map[string]string{"/etc/beszel.env": "env", "/etc/beszel.token": "token", "/etc/beszel.key": "key", "/etc/passwd": "passwd", "/etc/group": "group"}
		e := m.outside(context.Background())
		if e == nil {
			t.Errorf("%s: not found", name)
			continue
		}
		if e.TakeOver != (c.why == "") || !strings.Contains(e.WhyNot, c.why) || c.why == "" && (e.key != pubKey || e.token != token || e.Hub != hub) {
			t.Errorf("%s: %+v", name, e)
		}
		if _, err := m.PlanChange(context.Background(), Request{Action: "take-over"}); c.why != "" && !errors.Is(err, ErrInput) {
			t.Errorf("%s: planned: %v", name, err)
		}
	}
}

func TestTakeOver(t *testing.T) {
	ctx := context.Background()
	m, f := outside(t)
	pl, err := m.PlanChange(ctx, Request{Action: "take-over"})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(pl.Commands, "\n") + strings.Join(pl.Notes, "\n") + pl.Pkr
	if strings.Contains(all, token) || !pl.job || pl.Warning != "" || !strings.Contains(all, "stops showing containers") || !strings.Contains(all, "EXTRA_FILESYSTEMS.") {
		t.Errorf("plan: %+v", pl)
	}
	// the other agent stops only once Packrat's is there and ready to start
	at := func(want string) int {
		i := slices.IndexFunc(pl.steps, func(s jobs.Step) bool { return strings.Contains(s.Text()+s.Dir, want) })
		if i < 0 {
			t.Fatalf("no step %q in %q", want, pl.Commands)
		}
		return i
	}
	order := []int{at("curl"), at("mv -f"), at(sys.BeszelFingerprint), at(sys.BeszelUnitFile), at("disable --now beszel-agent-update.timer"), at("disable --now beszel-agent.service"), at("reset-failed beszel-agent.servic[e]"), at("restart " + sys.BeszelUnit)}
	if !slices.IsSorted(order) {
		t.Errorf("order %v: %q", order, pl.Commands)
	}
	for _, s := range pl.steps {
		switch {
		case s.Kind == "file" && s.Dir == sys.BeszelFingerprint && s.New != theirs:
			t.Errorf("fingerprint %q", s.New)
		case s.Kind == "file" && s.Dir == sys.BeszelUnitFile && strings.Contains(s.New, "SupplementaryGroups=docker"):
			t.Error("Docker's socket, without being asked")
		case s.Kind == "run":
			if err := sys.AllowedWrite(s.Cmd[0], s.Cmd[1:]); err != nil {
				t.Errorf("%v: %v", s.Cmd, err)
			}
		}
	}
	// connecting with the same token would fight with it
	if _, err := m.PlanChange(ctx, Request{Action: "connect", Hub: hub, Key: pubKey, Token: token}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "take-over") {
		t.Errorf("connect with its token: %v", err)
	}
	// Packrat's agent is there already: no job
	f.ModTimes[sys.BeszelBin] = time.Unix(1, 0)
	on := true
	f.Commands["systemctl is-active "+sys.BeszelUnit] = "active.txt"
	pl, r := change(t, m, Request{Action: "take-over", Containers: &on})
	if pl.job || pl.Warning != ContainersWarning || pl.Pkr != "pkr beszel take-over --containers" || !r.Status.Configured || !r.Status.Containers || r.Status.Hub != hub {
		t.Errorf("%+v, %+v", pl, r.Status)
	}
	if s := sys.ParseBeszelEnv(f.Written[sys.BeszelEnvFile]); s.Token != token || s.Key != pubKey || s.Hub != hub || s.Filesystems != fs || f.Written[sys.BeszelFingerprint] != theirs {
		t.Errorf("env %+v, fingerprint %q", s, f.Written[sys.BeszelFingerprint])
	}
	if !slices.Contains(f.Calls, "systemctl disable --now beszel-agent.service") {
		t.Errorf("calls %q", f.Calls)
	}
}

// A take-over that stopped before the other agent did can be tried again.
func TestTakeOverHalfway(t *testing.T) {
	m, f := outside(t)
	if err := m.Store.SaveBeszel(&config.Beszel{Hub: hub}); err != nil {
		t.Fatal(err)
	}
	f.Commands["systemctl is-active "+sys.BeszelUnit] = "" // not there
	st, err := m.Read(context.Background())
	if err != nil || st.Configured || st.External == nil || !st.External.TakeOver {
		t.Errorf("%+v, %v", st, err)
	}
	if _, err := m.PlanChange(context.Background(), Request{Action: "take-over"}); err != nil {
		t.Error(err)
	}
	// both run: Packrat's is shown, with the other beside it
	f.Commands["systemctl is-active "+sys.BeszelUnit] = "active.txt"
	f.ModTimes[sys.BeszelBin] = time.Unix(1, 0)
	if st, _ = m.Read(context.Background()); !st.Configured || st.External == nil {
		t.Errorf("both: %+v", st)
	}
}

// Packrat stops no service but an agent's, and never its own this way.
func TestOtherUnits(t *testing.T) {
	for u, want := range map[string]bool{"beszel-agent.service": true, "beszel-agent-update.timer": true, "sshd.service": false, "beszel-agent.socket": false, "-beszel.service": false, "beszel agent.service": false} {
		if got := sys.AllowedWrite("systemctl", []string{"disable", "--now", u}) == nil; got != want {
			t.Errorf("%s: %v", u, got)
		}
	}
	for u, want := range map[string]bool{"beszel-agent.servic[e]": true, "beszel-agent-update.servic[e]": true, "beszel*.servic[e]": false, "sshd.servic[e]": false, "*": false} {
		if got := sys.AllowedWrite("systemctl", []string{"reset-failed", u}) == nil; got != want {
			t.Errorf("reset-failed %s: %v", u, got)
		}
	}
	if sys.AllowedWrite("systemctl", []string{"stop", "beszel-agent.service"}) == nil {
		t.Error("stop")
	}
}
