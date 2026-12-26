package accounts

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

// host swaps in the "after" files once useradd has run, like the real
// system would.
type host struct {
	*sys.Fake
	after map[string]string
}

func (h *host) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return h.RunInput(ctx, nil, name, args...)
}

func (h *host) RunInput(ctx context.Context, in []byte, name string, args ...string) ([]byte, error) {
	key := strings.TrimSpace(name + " " + strings.Join(args, " "))
	if _, ok := h.Commands[key]; !ok && sys.AllowedWrite(name, args) == nil {
		h.Commands[key] = "" // a change: prints nothing
	}
	out, err := h.Fake.RunInput(ctx, in, name, args...)
	if name == "usermod" && len(args) == 3 && args[0] == "--shell" && err == nil {
		// the passwd file follows, like on the real system
		pw, _ := h.ReadFile("/etc/passwd")
		lines := strings.Split(string(pw), "\n")
		for i, l := range lines {
			if f := strings.Split(l, ":"); len(f) == 7 && f[0] == args[2] {
				f[6] = args[1]
				lines[i] = strings.Join(f, ":")
			}
		}
		if h.Written == nil {
			h.Written = map[string]string{}
		}
		h.Written["/etc/passwd"] = strings.Join(lines, "\n")
	}
	if name == "useradd" && err == nil {
		for k, v := range h.after {
			if strings.HasPrefix(k, "/") {
				h.Files[k] = v
			} else {
				h.Commands[k] = v
			}
		}
	}
	return out, err
}

func setup(t *testing.T) (*Manager, *host) {
	f := &sys.Fake{Dir: "testdata", Exit: map[string]int{},
		Files:    map[string]string{"/etc/passwd": "passwd", "/etc/group": "group", "/etc/login.defs": "login.defs"},
		Commands: map[string]string{"pdbedit -L": "pdbedit.txt"}}
	h := &host{Fake: f, after: map[string]string{"/etc/passwd": "passwd-after", "/etc/group": "group-after", "pdbedit -L": "pdbedit-after.txt"}}
	st := &config.Store{Dir: t.TempDir()}
	return &Manager{Host: h, Store: st}, h
}

func ptr[T any](v T) *T { return &v }

func TestListFindsAccountsToAdopt(t *testing.T) {
	m, _ := setup(t)
	ov, err := m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, u := range ov.Users {
		got = append(got, u.Name)
	}
	// nobody (65534) and system accounts are not listed
	if !slices.Equal(got, []string{"packrat", "sam"}) || ov.Users[1].Managed || !ov.Users[1].SMB || ov.Users[1].FullName != "Sam Smith" {
		t.Fatalf("users = %+v", ov.Users)
	}
	// private groups (sam, packrat) show as users, not groups
	if len(ov.Groups) != 1 || ov.Groups[0].Name != "family" || ov.Groups[0].Members[0] != "sam" {
		t.Errorf("groups = %+v", ov.Groups)
	}
	if !ov.Samba || ov.NextUID != 1002 || ov.NextServiceUID != 2000 || ov.NextGID != 3001 {
		t.Errorf("overview = %+v", ov)
	}
}

func TestAdoptThenCreateWithSMB(t *testing.T) {
	m, h := setup(t)
	ctx := context.Background()
	apply := func(q Request) *Result {
		t.Helper()
		pl, err := m.Plan(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		q.Revision = pl.Revision
		res, err := m.Apply(ctx, q)
		if err != nil || !res.OK {
			t.Fatalf("apply %+v: %+v %v", q, res, err)
		}
		return res
	}
	// adopting runs nothing
	before := len(h.Calls)
	apply(Request{Kind: "group", Action: "adopt", Name: "family"})
	apply(Request{Kind: "user", Action: "adopt", Names: []string{"sam"}})
	for _, c := range h.Calls[before:] {
		if c != "pdbedit -L" && !strings.HasPrefix(c, "modtime ") {
			t.Errorf("adopt ran %s", c)
		}
	}
	accs, grps, _ := m.Store.Accounts()
	if len(accs) != 1 || !accs[0].Adopted || accs[0].UID != 1001 || !accs[0].SMB || !slices.Equal(accs[0].Groups, []string{"family"}) || len(grps) != 1 {
		t.Fatalf("after adopt: %+v %+v", accs, grps)
	}

	q := Request{Kind: "user", Action: "create", Name: "kids", FullName: ptr("The Kids"), Groups: &[]string{"family"}, SMB: ptr(true)}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"groupadd --gid 1002 kids",
		"useradd --uid 1002 --gid 1002 --comment 'The Kids' --shell /usr/sbin/nologin --create-home --home-dir /home/kids kids",
		"gpasswd --add kids family",
		"smbpasswd -a -s kids    (password on stdin)",
	}
	if !slices.Equal(pl.Commands, want) || !pl.NeedsPassword || pl.Pkr != "pkr user add kids --full-name 'The Kids' --groups family --smb" {
		t.Fatalf("plan = %q\n%s", pl.Commands, pl.Pkr)
	}
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q); !errors.Is(err, ErrInput) {
		t.Errorf("apply without a password: %v", err)
	}
	q.Password = "s3cret-pass"
	res, err := m.Apply(ctx, q)
	if err != nil || !res.OK {
		t.Fatalf("apply = %+v %v", res, err)
	}
	if h.Stdin["smbpasswd -a -s kids"] != "s3cret-pass\ns3cret-pass\n" || strings.Contains(strings.Join(res.Log, " "), "s3cret") {
		t.Errorf("password handling: stdin %q log %q", h.Stdin, res.Log)
	}
	accs, _, _ = m.Store.Accounts()
	if len(accs) != 2 || accs[1].Name != "kids" || accs[1].UID != 1002 || !accs[1].SMB || accs[1].Adopted || !slices.Equal(accs[1].Groups, []string{"family"}) {
		t.Errorf("recorded = %+v", accs)
	}
}

func TestRefusals(t *testing.T) {
	m, _ := setup(t)
	ctx := context.Background()
	for _, q := range []Request{
		{Kind: "user", Action: "create", Name: "root"},
		{Kind: "user", Action: "create", Name: "Sam"},
		{Kind: "user", Action: "create", Name: "sam"},                       // exists: adopt instead
		{Kind: "user", Action: "create", Name: "new", ID: 1001},             // UID taken
		{Kind: "user", Action: "create", Name: "new", ID: 500},              // system range
		{Kind: "user", Action: "create", Name: "new", FullName: ptr("a:b")}, // breaks /etc/passwd
		{Kind: "user", Action: "create", Name: "new", Groups: &[]string{"wheel"}},
		{Kind: "user", Action: "set", Name: "sam", FullName: ptr("x")}, // not managed yet
		{Kind: "user", Action: "delete", Name: "packrat"},
		{Kind: "user", Action: "adopt", Name: "nobody"},
		{Kind: "group", Action: "adopt", Name: "wheel"},
		{Kind: "group", Action: "create", Name: "new", ID: 3000}, // GID taken
	} {
		if _, err := m.Plan(ctx, q); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", q, err)
		}
	}
}

func TestSetAndDelete(t *testing.T) {
	m, h := setup(t)
	ctx := context.Background()
	_ = m.Store.UpdateAccounts(func([]config.Account, []config.Group) ([]config.Account, []config.Group, error) {
		return []config.Account{{Name: "sam", UID: 1001, GID: 1001, SMB: true, Groups: []string{"family"}, Adopted: true}},
			[]config.Group{{Name: "family", GID: 3000}}, nil
	})
	pl, err := m.Plan(ctx, Request{Kind: "user", Action: "set", Name: "sam", Groups: &[]string{}, SMB: ptr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pl.Commands, []string{"gpasswd --delete sam family", "smbpasswd -x sam"}) || pl.Pkr != "pkr user set sam --groups '' --no-smb" {
		t.Errorf("set = %q %s", pl.Commands, pl.Pkr)
	}
	if pl, _ := m.Plan(ctx, Request{Kind: "user", Action: "set", Name: "sam", NewPassword: true}); pl == nil || pl.Pkr != "pkr user passwd sam" || !pl.NeedsPassword {
		t.Errorf("passwd = %+v", pl)
	}
	q := Request{Kind: "user", Action: "delete", Name: "sam"}
	pl, err = m.Plan(ctx, q)
	if err != nil || !slices.Equal(pl.Commands, []string{"smbpasswd -x sam", "userdel sam"}) {
		t.Fatalf("delete = %+v %v", pl, err)
	}
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q); err == nil || !strings.Contains(err.Error(), "type sam") {
		t.Errorf("delete without typing the name: %v", err)
	}
	if pl, err := m.Plan(ctx, Request{Kind: "group", Action: "delete", Name: "family"}); err != nil || pl.Commands[0] != "groupdel family" {
		t.Errorf("group delete = %+v %v", pl, err)
	}
	for _, c := range h.Calls {
		if c != "pdbedit -L" && !strings.HasPrefix(c, "modtime ") {
			t.Errorf("a plan ran %s", c)
		}
	}
}

const testKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIENpGcoFIVHsx7s5Li7jMpH1zDo/k8LSvRfrBTj/0i44 robin@laptop"

func TestSSHKeys(t *testing.T) {
	m, h := setup(t)
	ctx := context.Background()
	h.Commands["systemctl is-active sshd"] = "active.txt"
	h.Commands["sshd -t"] = ""
	h.Commands["firewall-cmd --state"] = "fw-state.txt"
	h.Commands["systemctl is-active firewalld"] = "active.txt"
	h.Commands["firewall-cmd --get-default-zone"] = "fw-zone.txt"
	h.Commands["firewall-cmd --list-services"] = "fw-services.txt"
	h.Commands["firewall-cmd --zone=public --list-services"] = "fw-services.txt"
	h.Commands["firewall-cmd --permanent --zone=public --list-services"] = "fw-services.txt"
	h.Commands["firewall-cmd --list-ports"] = "empty.txt"
	h.ModTimes = map[string]time.Time{"/usr/bin/firewall-cmd": {}, "/usr/bin/rsync": {}}
	if err := m.Store.SaveShares(config.Shares{Shares: []config.Share{
		{Name: "family", Path: "/tank/family", Rsync: true, Access: map[string]string{"@family": "r"}},
		{Name: "media", Path: "/mnt/media", Access: map[string]string{"everyone": "rw"}},
	}}); err != nil {
		t.Fatal(err)
	}
	apply := func(q Request) *Result {
		t.Helper()
		pl, err := m.Plan(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		q.Revision = pl.Revision
		res, err := m.Apply(ctx, q)
		if err != nil || !res.OK {
			t.Fatalf("%+v %v", res, err)
		}
		return res
	}
	apply(Request{Kind: "group", Action: "adopt", Name: "family"})
	apply(Request{Kind: "user", Action: "adopt", Name: "sam"})

	// A bad key is refused before anything runs.
	for _, k := range []string{"ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAAAgQDB", "-----BEGIN OPENSSH PRIVATE KEY-----", "ssh-ed25519 AAAAB3NzaC1yc2EAAAADAQABAAAAgQDB"} {
		if _, err := m.Plan(ctx, Request{Kind: "user", Action: "set", Name: "sam", AddKey: &KeyRequest{Name: "x", Key: k, Use: "sftp"}}); !errors.Is(err, ErrInput) {
			t.Errorf("key %q: %v", k, err)
		}
	}

	// An SFTP key turns SFTP on, writes the keys file and the Match block,
	// checks sshd, reloads it, and opens ssh in the firewall.
	q := Request{Kind: "user", Action: "set", Name: "sam", AddKey: &KeyRequest{Name: "laptop", Key: testKey, Use: "sftp"}}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"sshd -t", "systemctl reload sshd", "firewall-cmd --zone=public --add-service=ssh", "firewall-cmd --permanent --zone=public --add-service=ssh"}
	if !slices.Equal(pl.Commands, want) || pl.Pkr != "pkr user key add sam laptop --sftp --key-file <file.pub>" {
		t.Errorf("commands = %q, pkr = %s", pl.Commands, pl.Pkr)
	}
	// sam has a real shell: their own keys stop working, and the plan says so
	if len(pl.Warnings) == 0 || !strings.Contains(pl.Warnings[0], "/home/sam/.ssh/authorized_keys") {
		t.Errorf("warnings = %q", pl.Warnings)
	}
	apply(q)
	keys := h.Written["/etc/ssh/packrat/sam"]
	if !strings.Contains(keys, `restrict,command="internal-sftp -m 664" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIENpGcoFIVHsx7s5Li7jMpH1zDo/k8LSvRfrBTj/0i44 laptop`) {
		t.Errorf("keys file:\n%s", keys)
	}
	conf := h.Written[sys.SSHDropIn]
	if !strings.Contains(conf, "Match User sam\n\tAuthorizedKeysFile /etc/ssh/packrat/%u\n") || !strings.Contains(conf, "PasswordAuthentication no") {
		t.Errorf("drop-in:\n%s", conf)
	}
	if fw, _ := m.Store.Firewall(); !slices.Equal(fw.Rules, []config.FirewallRule{{Service: "ssh", Zone: "public", Runtime: true, Permanent: true}}) {
		t.Errorf("firewall record = %+v", fw)
	}
	accs, _, _ := m.Store.Accounts()
	if a := accs[findAcc(accs, "sam")]; !a.SFTP || a.Rsync || len(a.Keys) != 1 || a.Keys[0].Added == "" || a.Keys[0].Key != strings.TrimSuffix(testKey, " robin@laptop") {
		t.Errorf("record = %+v", a)
	}

	for _, c := range []string{"firewall-cmd --list-services", "firewall-cmd --zone=public --list-services", "firewall-cmd --permanent --zone=public --list-services"} {
		h.Commands[c] = "fw-services-ssh.txt"
	}

	// The same key twice is refused.
	if _, err := m.Plan(ctx, Request{Kind: "user", Action: "set", Name: "sam", AddKey: &KeyRequest{Name: "again", Key: testKey, Use: "sftp"}}); !errors.Is(err, ErrInput) {
		t.Errorf("duplicate key: %v", err)
	}
	// rsync in a share sam has no access to is refused; in family (the
	// group may only read) the key is read-only even when asked for rw.
	if _, err := m.Plan(ctx, Request{Kind: "user", Action: "set", Name: "sam", AddKey: &KeyRequest{Name: "b", Key: testKey, Use: "rsync", Share: "nope"}}); !errors.Is(err, ErrInput) {
		t.Errorf("no share: %v", err)
	}
	key2 := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHKfAiFT9xoozDPIDg3xKw3sYD4eo7mFNybwhdCcFUyF backup"
	q = Request{Kind: "user", Action: "set", Name: "sam", AddKey: &KeyRequest{Name: "backup-02", Key: key2, Use: "rsync", Share: "family"}}
	pl, err = m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	// sam has bash, which reads ~/.bashrc when sshd starts it: the shell
	// becomes /bin/sh while rsync is on (#92); rrsync gets installed; the
	// Match block is the same, so sshd needs no reload
	if !slices.Equal(pl.Commands, []string{"usermod --shell /bin/sh sam", "dnf install -y rsync-rrsync"}) {
		t.Errorf("rsync commands = %q", pl.Commands)
	}
	if !slices.ContainsFunc(pl.Notes, func(n string) bool { return strings.Contains(n, "from /bin/bash to /bin/sh") }) {
		t.Errorf("no note about the shell: %q", pl.Notes)
	}
	apply(q)
	if accs, _, _ := m.Store.Accounts(); accs[0].Shell != "/bin/bash" {
		t.Errorf("old shell recorded = %q, want /bin/bash", accs[0].Shell)
	}
	// turning rsync off puts bash back and forgets it
	off := Request{Kind: "user", Action: "set", Name: "sam", Rsync: ptr(false)}
	if pl, err = m.Plan(ctx, off); err != nil || !slices.Contains(pl.Commands, "usermod --shell /bin/bash sam") {
		t.Fatalf("rsync off: %v %+v", err, pl)
	}
	apply(off)
	if accs, _, _ := m.Store.Accounts(); accs[0].Shell != "" {
		t.Errorf("shell still recorded: %q", accs[0].Shell)
	}
	apply(Request{Kind: "user", Action: "set", Name: "sam", Rsync: ptr(true)})
	if keys := h.Written["/etc/ssh/packrat/sam"]; !strings.Contains(keys, `restrict,command="/usr/bin/python3 -I /usr/bin/rrsync -ro /tank/family" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHKfAiFT9xoozDPIDg3xKw3sYD4eo7mFNybwhdCcFUyF backup-02`) {
		t.Errorf("keys file:\n%s", keys)
	}

	// A failed sshd -t puts the old drop-in back and doesn't reload.
	h.Exit["sshd -t"] = 255
	before := h.Written[sys.SSHDropIn]
	q = Request{Kind: "user", Action: "set", Name: "sam", SFTP: ptr(false), Rsync: ptr(false)}
	if pl, err = m.Plan(ctx, q); err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	res, err := m.Apply(ctx, q)
	if err != nil || res.OK || !strings.Contains(res.Error, "sshd -t") || h.Written[sys.SSHDropIn] != before || slices.Contains(h.Calls, "firewall-cmd --zone=public --remove-service=ssh") {
		t.Errorf("failed check: %+v %v", res, err)
	}
	delete(h.Exit, "sshd -t")

	// Turning both off empties the Match block and closes ssh again.
	pl, _ = m.Plan(ctx, Request{Kind: "user", Action: "set", Name: "sam", SFTP: ptr(false), Rsync: ptr(false)})
	if !slices.Contains(pl.Commands, "firewall-cmd --permanent --zone=public --remove-service=ssh") {
		t.Errorf("off: %q", pl.Commands)
	}
}

// Accounts that had rsync on before #92 (bash kept, or set by an older
// Packrat, and keys files in the old form) are fixed without anyone
// changing them.
func TestReconcileRsyncShell(t *testing.T) {
	m, h := setup(t)
	ctx := context.Background()
	h.ModTimes = map[string]time.Time{"/usr/bin/rsync": {}, "/usr/bin/rrsync": {}}
	if err := m.Store.SaveShares(config.Shares{Shares: []config.Share{{Name: "media", Path: "/mnt/media", Rsync: true, Access: map[string]string{"everyone": "rw"}}}}); err != nil {
		t.Fatal(err)
	}
	key := config.SSHKey{Name: "nas2", Key: strings.Join(strings.Fields(testKey)[:2], " "), Use: "rsync", Share: "media"}
	err := m.Store.UpdateAccounts(func([]config.Account, []config.Group) ([]config.Account, []config.Group, error) {
		return []config.Account{{Name: "sam", UID: 1001, GID: 1001, Adopted: true, Rsync: true, Keys: []config.SSHKey{key}}}, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	h.Written = map[string]string{"/etc/ssh/packrat/sam": `restrict,command="/usr/bin/rrsync /mnt/media" ` + key.Key + " nas2\n"}

	done, err := m.Reconcile(ctx)
	if err != nil || len(done) != 2 {
		t.Fatalf("reconcile: %q %v", done, err)
	}
	if !slices.Contains(h.Calls, "usermod --shell /bin/sh sam") {
		t.Errorf("no usermod: %q", h.Calls)
	}
	if accs, _, _ := m.Store.Accounts(); accs[0].Shell != "/bin/bash" {
		t.Errorf("old shell recorded = %q", accs[0].Shell)
	}
	if k := h.Written["/etc/ssh/packrat/sam"]; !strings.Contains(k, `command="/usr/bin/python3 -I /usr/bin/rrsync /mnt/media"`) {
		t.Errorf("keys file not rewritten:\n%s", k)
	}
	// nothing installed, sshd left alone
	for _, c := range h.Calls {
		if strings.HasPrefix(c, "dnf ") || strings.HasPrefix(c, "systemctl reload") || strings.HasPrefix(c, "sshd ") {
			t.Errorf("reconcile ran %q", c)
		}
	}
	// a second pass finds nothing to do
	if done, err := m.Reconcile(ctx); err != nil || len(done) != 0 {
		t.Errorf("second pass: %q %v", done, err)
	}
}

// On a fresh system Samba isn't installed yet: a user with an SMB
// password installs it first (the password lives in Samba's database)
// instead of refusing; with no known platform it still refuses.
func TestSMBPasswordInstallsSamba(t *testing.T) {
	m, h := setup(t)
	h.Missing = map[string]bool{"pdbedit": true}
	q := Request{Kind: "user", Action: "create", Name: "kids", SMB: ptr(true)}
	if _, err := m.Plan(context.Background(), q); err == nil || !strings.Contains(err.Error(), "Samba isn't installed") {
		t.Errorf("unknown platform: %v", err)
	}
	m.Platform = platform.Info{Family: platform.FamilyDebian}
	pl, err := m.Plan(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(pl.Commands, "\n")
	install := strings.Join(m.Platform.InstallCmd("samba"), " ")
	if !strings.HasPrefix(all, install+"\n") || !strings.Contains(all, "smbpasswd -a -s kids") || !strings.Contains(strings.Join(pl.Notes, " "), "Installs Samba first") {
		t.Errorf("commands:\n%s\nnotes: %q", all, pl.Notes)
	}
	if c := m.Platform.InstallCmd("samba"); sys.AllowedWrite(c[0], c[1:]) != nil {
		t.Errorf("%v isn't allowed", c)
	}
}
