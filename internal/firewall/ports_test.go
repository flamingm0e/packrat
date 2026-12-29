package firewall

import (
	"context"
	"slices"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

var serverOn = config.Computers{On: true, Port: 8210}

// The restic server's port is never open to everyone: a rule for each of
// the NAS's own networks, with firewalld and with ufw, and taken back.
func TestPortFirewalld(t *testing.T) {
	ctx := context.Background()
	store := &config.Store{Dir: t.TempDir()}
	f := fake()
	f.Commands["ip -j addr show"] = "ip-addr.json"
	f.Commands["firewall-cmd --zone=public --list-rich-rules"] = "empty.txt"
	f.Commands["firewall-cmd --permanent --zone=public --list-rich-rules"] = "empty.txt"
	pl, err := MakePlan(ctx, f, el, store, Want(config.Shares{}, nil, serverOn))
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.Steps) == 0 || len(pl.Steps) != 2*len(pl.Rules) {
		t.Fatalf("steps %v, rules %v", pl.Steps, pl.Rules)
	}
	for _, s := range pl.Steps {
		c := strings.Join(s.Cmd, " ")
		if !strings.Contains(c, "--add-rich-rule=rule family=") || !strings.Contains(c, `source address=`) || !strings.Contains(c, `port port="8210" protocol="tcp" accept`) {
			t.Errorf("opens it wider than the networks: %s", c)
		}
		if err := sys.AllowedWrite(s.Cmd[0], s.Cmd[1:]); err != nil {
			t.Error(err)
		}
	}
}

func TestPortUfw(t *testing.T) {
	ctx := context.Background()
	deb := platform.Info{Family: platform.FamilyDebian}
	store := &config.Store{Dir: t.TempDir()}
	f := ufwFake()
	f.Commands["ip -j addr show"] = "ip-addr.json"
	pl, err := MakePlan(ctx, f, deb, store, Want(config.Shares{}, nil, serverOn))
	if err != nil {
		t.Fatal(err)
	}
	var cmds []string
	for _, s := range pl.Steps {
		cmds = append(cmds, strings.Join(s.Cmd, " "))
		if err := sys.AllowedWrite(s.Cmd[0], s.Cmd[1:]); err != nil {
			t.Error(err)
		}
	}
	want := []string{}
	for _, n := range []string{"192.168.1.0/24", "192.168.50.0/24", "100.64.0.0/10", "fd7a:115c:a1e0::/48"} {
		want = append(want, "ufw allow from "+n+" to any port 8210 proto tcp comment packrat: tcp-8210")
	}
	if !slices.Equal(cmds, want) {
		t.Fatalf("%q", cmds)
	}
	// the rule is there: nothing more to do, and off takes it back
	if err := store.SaveFirewall(config.Firewall{Rules: pl.Rules}); err != nil {
		t.Fatal(err)
	}
	f.Commands["ufw status"] = "ufw-status-port.txt"
	if pl, err = MakePlan(ctx, f, deb, store, Want(config.Shares{}, nil, serverOn)); err != nil || len(pl.Steps) != 0 {
		t.Errorf("again: %v %v", pl.Steps, err)
	}
	pl, err = MakePlan(ctx, f, deb, store, Want(config.Shares{}, nil, config.Computers{Port: 8210}))
	if err != nil || len(pl.Steps) != len(want) {
		t.Fatalf("off: %v %v", pl.Steps, err)
	}
	for _, s := range pl.Steps {
		if c := strings.Join(s.Cmd, " "); !strings.HasPrefix(c, "ufw delete allow from ") || sys.AllowedWrite(s.Cmd[0], s.Cmd[1:]) != nil {
			t.Errorf("off: %s", c)
		}
	}
}
