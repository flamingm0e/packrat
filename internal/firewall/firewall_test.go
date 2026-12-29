package firewall

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

var el = platform.Info{Family: platform.FamilyEL}

// public is the default zone: ssh and nfs allowed now and permanently.
func fake() *sys.Fake {
	return &sys.Fake{Dir: "testdata", ModTimes: map[string]time.Time{"/usr/bin/firewall-cmd": {}},
		Commands: map[string]string{"systemctl is-active firewalld": "active.txt", "firewall-cmd --state": "state.txt", "firewall-cmd --get-default-zone": "zone.txt",
			"firewall-cmd --list-services": "services.txt", "firewall-cmd --list-ports": "empty.txt",
			"firewall-cmd --zone=public --list-services":             "services.txt",
			"firewall-cmd --permanent --zone=public --list-services": "services.txt",
			"firewall-cmd --zone=home --list-services":               "empty.txt",
			"firewall-cmd --permanent --zone=home --list-services":   "empty.txt",
		}}
}

func cmds(pl *Plan) []string {
	var c []string
	for _, s := range pl.Steps {
		c = append(c, s.Show())
	}
	return c
}

func TestPlan(t *testing.T) {
	ctx := context.Background()
	store := &config.Store{Dir: t.TempDir()}
	f := fake()
	sh := config.Shares{Shares: []config.Share{{Name: "a", SMB: config.SMBShare{On: true}}}}
	want := Want(sh, []config.Account{{Name: "robin", SFTP: true}}, config.Computers{})
	pl, err := MakePlan(ctx, f, el, store, want)
	if err != nil {
		t.Fatal(err)
	}
	// samba is missing; ssh is already open; nfs was opened by someone
	// else and nothing needs it, but Packrat didn't open it: left alone
	if !slices.Equal(cmds(pl), []string{"firewall-cmd --zone=public --add-service=samba", "firewall-cmd --permanent --zone=public --add-service=samba"}) ||
		!slices.Equal(pl.Rules, []config.FirewallRule{{Service: "samba", Zone: "public", Runtime: true, Permanent: true}}) {
		t.Errorf("open: %q %+v", cmds(pl), pl.Rules)
	}
	if err := pl.Save(store); err != nil {
		t.Fatal(err)
	}
	// Packrat opened nfs earlier and nothing needs it now: removed.
	_ = store.SaveFirewall(config.Firewall{Rules: []config.FirewallRule{{Service: "nfs", Zone: "public", Runtime: true, Permanent: true}}})
	f.Commands["firewall-cmd --list-services"] = "services-samba.txt"
	f.Commands["firewall-cmd --permanent --zone=public --list-services"] = "services-samba.txt"
	pl, _ = MakePlan(ctx, f, el, store, want)
	if !slices.Equal(cmds(pl), []string{"firewall-cmd --zone=public --remove-service=nfs", "firewall-cmd --permanent --zone=public --remove-service=nfs"}) || len(pl.Rules) != 0 || !pl.Changed {
		t.Errorf("close: %q %+v", cmds(pl), pl.Rules)
	}
	// firewalld off: nothing to do, ever
	f.Commands["firewall-cmd --state"] = "empty.txt"
	f.Exit = map[string]int{"firewall-cmd --state": 252}
	if pl, _ := MakePlan(ctx, f, el, store, want); len(pl.Steps) != 0 || pl.Changed {
		t.Errorf("off: %+v", pl)
	}
	// stopped per systemd: firewall-cmd isn't asked at all (it waits ~10 s
	// for D-Bus when firewalld is stopped)
	f.Commands["systemctl is-active firewalld"] = "inactive.txt"
	f.Calls = nil
	if pl, _ := MakePlan(ctx, f, el, store, want); len(pl.Steps) != 0 || pl.Changed {
		t.Errorf("stopped: %+v", pl)
	}
	for _, c := range f.Calls {
		if strings.HasPrefix(c, "firewall-cmd") {
			t.Errorf("asked %q with firewalld stopped", c)
		}
	}
	// Debian with firewalld installed but stopped: the same; without it
	// (Debian's default) nothing filters
	deb := platform.Info{Family: platform.FamilyDebian}
	if st, _ := Read(ctx, f, deb, store, want); !st.Handled || st.Backend != "firewalld" || st.Running {
		t.Errorf("debian, firewalld stopped: %+v", st)
	}
	delete(f.ModTimes, "/usr/bin/firewall-cmd")
	if st, _ := Read(ctx, f, deb, store, want); st.Backend != "none" || st.Running || !st.Needs[0].Open {
		t.Errorf("debian, no firewall: %+v", st)
	}
}

// Packrat opened nfs in public; the default zone is now home, where
// someone allowed nfs by hand. Removing it touches public only (#34).
func TestDefaultZoneChanged(t *testing.T) {
	ctx := context.Background()
	store := &config.Store{Dir: t.TempDir()}
	_ = store.SaveFirewall(config.Firewall{Rules: []config.FirewallRule{{Service: "nfs", Zone: "public", Runtime: true, Permanent: true}}})
	f := fake()
	f.Commands["firewall-cmd --get-default-zone"] = "zone-home.txt"
	f.Commands["firewall-cmd --list-services"] = "nfs.txt"
	f.Commands["firewall-cmd --zone=home --list-services"] = "nfs.txt"
	f.Commands["firewall-cmd --permanent --zone=home --list-services"] = "nfs.txt"
	st, _ := Read(ctx, f, el, store, nil)
	if !slices.Equal(st.Opened, []string{"nfs (public)"}) {
		t.Errorf("opened = %v", st.Opened)
	}
	pl, err := MakePlan(ctx, f, el, store, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cmds(pl), []string{"firewall-cmd --zone=public --remove-service=nfs", "firewall-cmd --permanent --zone=public --remove-service=nfs"}) || len(pl.Rules) != 0 {
		t.Errorf("plan = %q %+v", cmds(pl), pl.Rules)
	}
}

// Someone allowed samba permanently but not yet now: Packrat adds and
// later removes only the runtime copy. A rule whose runtime copy is gone
// still has its permanent copy removed (#34).
func TestCopiesAreOwnedSeparately(t *testing.T) {
	ctx := context.Background()
	store := &config.Store{Dir: t.TempDir()}
	f := fake()
	f.Commands["firewall-cmd --permanent --zone=public --list-services"] = "services-samba.txt"
	want := map[string]string{"samba": "SMB shares"}
	pl, _ := MakePlan(ctx, f, el, store, want)
	if !slices.Equal(cmds(pl), []string{"firewall-cmd --zone=public --add-service=samba"}) ||
		!slices.Equal(pl.Rules, []config.FirewallRule{{Service: "samba", Zone: "public", Runtime: true}}) {
		t.Fatalf("open = %q %+v", cmds(pl), pl.Rules)
	}
	_ = pl.Save(store)
	f.Commands["firewall-cmd --list-services"] = "services-samba.txt"
	f.Commands["firewall-cmd --zone=public --list-services"] = "services-samba.txt"
	if pl, _ = MakePlan(ctx, f, el, store, nil); !slices.Equal(cmds(pl), []string{"firewall-cmd --zone=public --remove-service=samba"}) {
		t.Errorf("close = %q", cmds(pl))
	}

	// permanent copy only (the runtime one was dropped by a reload)
	_ = store.SaveFirewall(config.Firewall{Rules: []config.FirewallRule{{Service: "samba", Zone: "public", Runtime: true, Permanent: true}}})
	f.Commands["firewall-cmd --list-services"] = "services.txt"
	f.Commands["firewall-cmd --zone=public --list-services"] = "services.txt"
	if pl, _ = MakePlan(ctx, f, el, store, nil); !slices.Equal(cmds(pl), []string{"firewall-cmd --permanent --zone=public --remove-service=samba"}) || len(pl.Rules) != 0 {
		t.Errorf("permanent only = %q %+v", cmds(pl), pl.Rules)
	}
}

// A record from before zones were kept is read as rules in today's
// default zone and written back as rules.
func TestOldRecord(t *testing.T) {
	ctx := context.Background()
	store := &config.Store{Dir: t.TempDir()}
	_ = store.SaveFirewall(config.Firewall{Opened: []string{"nfs"}})
	pl, err := MakePlan(ctx, fake(), el, store, map[string]string{"nfs": "NFS shares"})
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.Steps) != 0 || !pl.Changed || !slices.Equal(pl.Rules, []config.FirewallRule{{Service: "nfs", Zone: "public", Runtime: true, Permanent: true}}) {
		t.Fatalf("plan = %+v", pl)
	}
	_ = pl.Save(store)
	if rec, _ := store.Firewall(); len(rec.Opened) != 0 || len(rec.Rules) != 1 {
		t.Errorf("record = %+v", rec)
	}
}
