package clients

import (
	"context"
	"testing"

	"packrat/internal/sys"
)

func TestRead(t *testing.T) {
	f := &sys.Fake{Dir: "testdata", Commands: map[string]string{
		"ss -Htn state established":                      "ss.txt",
		"smbstatus --json":                               "smbstatus.json",
		"loginctl list-sessions --json=short":            "sessions.json",
		"loginctl show-session 41 -p Name -p RemoteHost": "empty",
		"loginctl show-session 46 -p Name -p RemoteHost": "session-46.txt",
	}, Files: map[string]string{"/proc/fs/nfsd/clients/3/info": "nfs-info.txt"},
		Globs: map[string][]string{"/proc/fs/nfsd/clients/*/info": {"/proc/fs/nfsd/clients/3/info"}}}
	cs, err := Read(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Client{}
	var order []string
	for _, c := range cs {
		got[c.Proto+" "+c.Address] = c
		order = append(order, c.Proto+" "+c.Address)
	}
	want := []string{"smb 192.168.1.30", "smb 192.168.1.42", "smb 192.168.1.77", "nfs 192.168.1.10", "ssh 192.168.1.20", "ssh 192.168.1.21"}
	if len(order) != len(want) {
		t.Fatalf("clients = %q", order)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("clients = %q", order)
		}
	}
	a := got["smb 192.168.1.42"]
	if a.Name != "LAPTOP-ANNA" || a.Conns != 2 || len(a.Users) != 1 || a.Users[0] != "anna" || len(a.Shares) != 2 || a.Shares[0] != "home" || a.Shares[1] != "photos" {
		t.Errorf("anna = %+v", a)
	}
	if s := got["smb 192.168.1.77"]; len(s.Users) != 1 || s.Users[0] != "sam" {
		t.Errorf("IPv4-mapped session = %+v", s)
	}
	if n := got["nfs 192.168.1.10"]; n.Name != "proxmox" {
		t.Errorf("nfs = %+v", n)
	}
	if s := got["ssh 192.168.1.20"]; len(s.Users) != 1 || s.Users[0] != "alex" {
		t.Errorf("ssh = %+v", s)
	}
	if s := got["ssh 192.168.1.21"]; len(s.Users) != 0 {
		t.Errorf("a connection without a logind session = %+v", s)
	}
}
