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

var debian = platform.Info{Family: platform.FamilyDebian}

// ufw active (testdata: the Debian dev VM's ufw status): 22/tcp allowed
// by someone, 445/tcp and 20048 tagged as Packrat's.
func ufwFake() *sys.Fake {
	return &sys.Fake{Dir: "testdata", ModTimes: map[string]time.Time{"/usr/sbin/ufw": {}},
		Commands: map[string]string{"ufw status": "ufw-status.txt"}}
}

func TestUfwRead(t *testing.T) {
	u, ok := parseUfw("Status: inactive\n")
	if ok || u != nil {
		t.Error("inactive ufw taken as active")
	}
	f := ufwFake()
	st, err := Read(context.Background(), f, debian, &config.Store{Dir: t.TempDir()}, map[string]string{"samba": "SMB shares", "ssh": "SFTP"})
	if err != nil {
		t.Fatal(err)
	}
	if st.Backend != "ufw" || !st.Running || !slices.Equal(st.Ports, []string{"20048", "22/tcp", "445/tcp"}) || !slices.Equal(st.Services, []string{"mountd", "ssh"}) {
		t.Errorf("status = %+v", st)
	}
	// samba needs 139/tcp too
	if st.Needs[0].Service != "samba" || st.Needs[0].Open || !st.Needs[1].Open {
		t.Errorf("needs = %+v", st.Needs)
	}
	if st.Warning != "" {
		t.Error("a Docker warning without Docker")
	}
	f.ModTimes["/usr/bin/docker"] = time.Time{}
	if st, _ = Read(context.Background(), f, debian, &config.Store{Dir: t.TempDir()}, nil); !strings.Contains(st.Warning, "Docker") {
		t.Errorf("warning = %q", st.Warning)
	}
}

func TestUfwPlan(t *testing.T) {
	ctx := context.Background()
	store := &config.Store{Dir: t.TempDir()}
	f := ufwFake()
	want := map[string]string{"samba": "SMB shares", "nfs": "NFS shares", "mountd": "NFS shares (NFSv3 clients)", "rpc-bind": "NFS shares (NFSv3 clients)"}
	pl, err := MakePlan(ctx, f, debian, store, want)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, s := range pl.Steps {
		if s.Path != "" {
			got = append(got, "~ "+s.Path)
		} else {
			got = append(got, s.Show())
		}
	}
	wantSteps := []string{"~ " + sys.MountdDropIn, "systemctl try-restart nfs-mountd",
		"ufw allow 2049/tcp comment packrat: nfs", "ufw allow 111 comment packrat: rpc-bind", "ufw allow 139/tcp comment packrat: samba"}
	if !slices.Equal(got, wantSteps) {
		t.Errorf("steps = %q", got)
	}
	for _, s := range pl.Steps {
		if s.Path != "" {
			if err := sys.AllowedFile(s.Path); err != nil {
				t.Error(err)
			}
		} else if err := sys.AllowedWrite(s.Cmd[0], s.Cmd[1:]); err != nil {
			t.Error(err)
		}
	}
	if err := pl.Save(store); err != nil {
		t.Fatal(err)
	}
	// nothing needs samba or NFS now: only Packrat's own tagged rules go
	f.Files = map[string]string{sys.MountdDropIn: "empty.txt"}
	pl, _ = MakePlan(ctx, f, debian, store, map[string]string{"ssh": "SFTP"})
	got = nil
	for _, s := range pl.Steps {
		got = append(got, s.Show())
	}
	// (mountd was already allowed before: not recorded as Packrat's, so it stays)
	if !slices.Equal(got, []string{"ufw delete allow 445/tcp"}) {
		t.Errorf("removal = %q", got)
	}
	for _, c := range [][]string{{"ufw", "disable"}, {"ufw", "default", "allow"}, {"ufw", "allow", "8080/tcp", "comment", "packrat: samba"}, {"ufw", "delete", "allow", "22"}, {"ufw", "allow", "445/tcp"}} {
		if sys.AllowedWrite(c[0], c[1:]) == nil {
			t.Errorf("%v allowed", c)
		}
	}
	if sys.Allowed("ufw", []string{"status"}) != nil {
		t.Error("ufw status refused")
	}
}

// A rule that lets only some sources in (or only on one interface)
// doesn't make the service open, and Packrat keeps it rather than add a
// rule for everyone (#154). An outgoing rule is no way in.
func TestUfwLimitedRules(t *testing.T) {
	ctx := context.Background()
	f := ufwFake()
	f.Commands["ufw status"] = "ufw-status-limited.txt"
	want := map[string]string{"samba": "SMB shares", "nfs": "NFS shares", "ssh": "SFTP"}
	st, err := Read(ctx, f, debian, &config.Store{Dir: t.TempDir()}, want)
	if err != nil {
		t.Fatal(err)
	}
	needs := map[string]Need{}
	for _, n := range st.Needs {
		needs[n.Service] = n
	}
	if n := needs["samba"]; n.Open || n.Limited != "only from 192.0.2.10" {
		t.Errorf("samba = %+v", n)
	}
	if n := needs["nfs"]; n.Open || n.Limited != "only on enp7s0" {
		t.Errorf("nfs = %+v", n)
	}
	if n := needs["ssh"]; n.Open || n.Limited != "" {
		t.Errorf("ssh (an outgoing rule) = %+v", n)
	}
	if len(st.Services) != 0 || !slices.Equal(st.Ports, []string{"2049/tcp (on enp7s0)", "Samba (from 192.0.2.10)"}) {
		t.Errorf("services %v, ports %q", st.Services, st.Ports)
	}
	pl, err := MakePlan(ctx, f, debian, &config.Store{Dir: t.TempDir()}, want)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range pl.Steps {
		got = append(got, s.Show())
	}
	if !slices.Equal(got, []string{"ufw allow 22/tcp comment packrat: ssh"}) {
		t.Errorf("steps = %q", got)
	}
	if notes := strings.Join(pl.Notes, " "); !strings.Contains(notes, "samba (only from 192.0.2.10)") || !strings.Contains(notes, "leaves those rules") {
		t.Errorf("notes = %v", pl.Notes)
	}
}
