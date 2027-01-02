package shares

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/firewall"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

// The dev VM: EL10 with SELinux enforcing, the distro's smb.conf, a
// hand-written export, Samba running and NFS installed but stopped.
func setup(t *testing.T) (*Manager, *sys.Fake) {
	now := time.Date(2026, 12, 4, 17, 15, 0, 0, time.UTC)
	f := &sys.Fake{Dir: "testdata", Exit: map[string]int{},
		Files: map[string]string{"/etc/samba/smb.conf": "smb.conf", "/etc/exports": "exports"},
		ModTimes: map[string]time.Time{"/usr/sbin/smbd": now, "/usr/sbin/exportfs": now, "/NASPool": now, "/NASPool/photos": now,
			"/mnt/media": now},
		Commands: map[string]string{
			"systemctl is-active smb":                        "active.txt",
			"systemctl is-active nfs-server":                 "inactive.txt",
			"getenforce":                                     "enforcing.txt",
			"getsebool samba_export_all_rw":                  "sebool-samba-off.txt",
			"getsebool nfs_export_all_rw":                    "sebool-nfs-on.txt",
			"getsebool samba_share_fusefs":                   "sebool-fuse-off.txt",
			"zfs list -H -o name NASPool/family":             "",
			"zfs get -H -o value mountpoint NASPool":         "mp.txt",
			"zfs get -H -o value acltype NASPool/photos":     "acl-off.txt",
			"findmnt -n -o SOURCE,FSTYPE -T /NASPool":        "findmnt-zfs.txt",
			"findmnt -n -o SOURCE,FSTYPE -T /NASPool/photos": "findmnt-photos.txt",
			"findmnt -n -o SOURCE,FSTYPE -T /mnt/media":      "findmnt-media.txt",
		}}
	f.Exit["zfs list -H -o name NASPool/family"] = 1
	st := &config.Store{Dir: t.TempDir()}
	_ = st.UpdateAccounts(func([]config.Account, []config.Group) ([]config.Account, []config.Group, error) {
		return []config.Account{{Name: "robin", UID: 1001}, {Name: "kids", UID: 1003}}, []config.Group{{Name: "family", GID: 3000}}, nil
	})
	m := &Manager{Host: f, Store: st, Platform: platform.Info{Family: platform.FamilyEL}, Hostname: func() string { return "vault" },
		LAN: func() string { return "192.168.122.0/24" }, Now: func() time.Time { return now }}
	return m, f
}

// ok lets every write command "succeed" with no output.
func ok(f *sys.Fake, cmds []string) {
	for _, c := range cmds {
		if _, have := f.Commands[c]; !have {
			f.Commands[c] = ""
		}
	}
}

// A share's new dataset can go inside any dataset, and follows where that
// one is mounted.
func TestCreateInsideADataset(t *testing.T) {
	m, f := setup(t)
	f.Commands["zfs list -H -o name NASPool/photos/2026"] = ""
	f.Exit["zfs list -H -o name NASPool/photos/2026"] = 1
	f.Commands["zfs get -H -o value mountpoint NASPool/photos"] = "mp.txt" // mounted at /NASPool
	pl, err := m.Plan(context.Background(), Request{Action: "create", Name: "trips", Dataset: "NASPool/photos/2026", SMB: ptr(true), Access: map[string]string{"@family": "rw"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"zfs create -o compression=lz4 -o xattr=sa -o acltype=posixacl NASPool/photos/2026", "chmod 2770 /NASPool/2026"} {
		if !slices.Contains(pl.Commands, w) {
			t.Errorf("no %q in:\n%s", w, strings.Join(pl.Commands, "\n"))
		}
	}
	if pl.Pkr != "pkr share create trips --dataset NASPool/photos/2026 --smb --rw @family" {
		t.Errorf("pkr = %s", pl.Pkr)
	}
}

func TestListFindsHandWrittenShares(t *testing.T) {
	m, _ := setup(t)
	ov, err := m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range ov.Found {
		names = append(names, f.Name)
		if f.Name == "homes" && !f.Special {
			t.Error("[homes] is special")
		}
	}
	if !slices.Equal(names, []string{"homes", "printers", "print$", "backups"}) {
		t.Errorf("found = %v", names)
	}
	if b := ov.Found[3]; !b.NFS || b.SMB || !strings.Contains(b.Who, "192.168.122.20 rw") {
		t.Errorf("backups = %+v", b)
	}
	if s := ov.Services["smb"]; !s.Installed || !s.Active || s.Managed {
		t.Errorf("smb = %+v", s)
	}
}

func TestCreateOnNewDataset(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	q := Request{Action: "create", Name: "family", Dataset: "NASPool/family", SMB: ptr(true), NFS: ptr(true),
		Access: map[string]string{"@family": "rw", "kids": "r", "everyone": "none"}}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"setsebool -P samba_export_all_rw on",
		"zfs create -o compression=lz4 -o xattr=sa -o acltype=posixacl NASPool/family",
		"chmod 2770 /NASPool/family",
		"dnf install -y acl",
		"setfacl -m g:family:rwx,d:g:family:rwx,u:kids:r-x,d:u:kids:r-x,m::rwx,d:m::rwx,d:u::rwx,d:g::rwx,d:o::--- /NASPool/family",
		"testparm -s /etc/packrat/staging/smb.conf",
		"smbcontrol all reload-config",
		"systemctl enable --now nfs-server",
		"exportfs -ra",
	}
	if !slices.Equal(pl.Commands, want) {
		t.Fatalf("commands:\n%s", strings.Join(pl.Commands, "\n"))
	}
	if pl.Pkr != "pkr share create family --dataset NASPool/family --smb --nfs --rw @family --ro kids" {
		t.Errorf("pkr = %s", pl.Pkr)
	}
	smb := strings.Join(pl.Files[0].Diff, "\n")
	for _, w := range []string{"+ [family]", "+ \tvalid users = @family kids", "+ \twrite list = @family", "+ \tsmb encrypt = desired", "+ # ---- Kept from before"} {
		if !strings.Contains(smb, w) {
			t.Errorf("smb.conf diff lacks %q:\n%s", w, smb)
		}
	}
	if strings.Contains(smb, "- [homes]") || pl.Files[0].Backup != "/etc/packrat/backup/etc_samba_smb.conf.20261204-171500" {
		t.Errorf("the hand-written sections must be kept: %+v", pl.Files[0])
	}
	nfs := strings.Join(pl.Files[1].Diff, "\n")
	if !strings.Contains(nfs, "+ /NASPool/family 192.168.122.0/24(rw,sync,no_subtree_check,root_squash)") || strings.Contains(nfs, "- /srv/backups") {
		t.Errorf("exports diff:\n%s", nfs)
	}
	ok(f, pl.Commands)
	q.Revision = pl.Revision
	res, err := m.Apply(ctx, q)
	if err != nil || !res.OK {
		t.Fatalf("apply = %+v %v", res, err)
	}
	conf := f.Written["/etc/samba/smb.conf"]
	if !strings.Contains(conf, "[homes]") || !strings.Contains(conf, "[family]") || f.Written["/etc/packrat/staging/smb.conf"] != conf {
		t.Errorf("smb.conf:\n%s", conf)
	}
	if f.Written["/etc/packrat/backup/etc_samba_smb.conf.20261204-171500"] == "" {
		t.Error("no backup of the hand-written smb.conf")
	}
	// testparm ran before smb.conf was replaced
	ti, wi := slices.Index(f.Calls, "testparm -s /etc/packrat/staging/smb.conf"), slices.Index(f.Calls, "write /etc/samba/smb.conf")
	if ti < 0 || wi < ti {
		t.Errorf("testparm must come first: %v", f.Calls)
	}
	cfg, _ := m.Store.Shares()
	if !cfg.SMBManaged || !cfg.NFSManaged || len(cfg.Shares) != 1 || len(cfg.KeptSMB) != 3 || len(cfg.KeptNFS) != 1 {
		t.Errorf("shares.toml = %+v", cfg)
	}

	// A second plan builds on the managed files: no new backup.
	pl, err = m.Plan(ctx, Request{Action: "set", Name: "family", Access: map[string]string{"@family": "rw"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(pl.Commands, "setfacl -x u:kids,d:u:kids /NASPool/family") || slices.ContainsFunc(pl.Commands, func(c string) bool { return strings.HasPrefix(c, "chmod") }) {
		t.Errorf("set = %v", pl.Commands)
	}
	if len(pl.Files) != 1 || pl.Files[0].Backup != "" {
		t.Errorf("files = %+v", pl.Files)
	}
}

func TestFailedTestparmChangesNothing(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	q := Request{Action: "create", Name: "photos", Path: "/NASPool/photos", SMB: ptr(true), Access: map[string]string{"robin": "rw"}}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(pl.Commands, "zfs set acltype=posixacl xattr=sa NASPool/photos") || slices.Contains(pl.Commands, "mkdir -p /NASPool/photos") {
		t.Errorf("an existing dataset without ACLs gets them; no mkdir: %v", pl.Commands)
	}
	ok(f, pl.Commands)
	f.Exit["testparm -s /etc/packrat/staging/smb.conf"] = 1
	q.Revision = pl.Revision
	res, err := m.Apply(ctx, q)
	if err != nil || res.OK || !strings.Contains(res.Error, "testparm") {
		t.Fatalf("apply = %+v %v", res, err)
	}
	if _, wrote := f.Written["/etc/samba/smb.conf"]; wrote {
		t.Error("smb.conf was replaced although testparm failed")
	}
	if cfg, _ := m.Store.Shares(); len(cfg.Shares) != 0 {
		t.Error("nothing should be recorded")
	}
}

func TestMergerfsNeedsFsidAndFuseBoolean(t *testing.T) {
	m, _ := setup(t)
	pl, err := m.Plan(context.Background(), Request{Action: "create", Name: "media", Path: "/mnt/media", SMB: ptr(true), NFS: ptr(true), Access: map[string]string{"everyone": "r"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(pl.Commands, "setsebool -P samba_share_fusefs on") || !strings.Contains(strings.Join(pl.Files[1].Diff, "\n"), "fsid=100") {
		t.Errorf("plan = %v %v", pl.Commands, pl.Files)
	}
	if !slices.Contains(pl.Commands, "chmod 2775 /mnt/media") || slices.ContainsFunc(pl.Commands, func(c string) bool { return strings.HasPrefix(c, "setfacl") }) {
		t.Errorf("everyone read: chmod only: %v", pl.Commands)
	}
}

func TestRefusals(t *testing.T) {
	m, _ := setup(t)
	for _, q := range []Request{
		{Action: "create", Name: "homes", Path: "/NASPool/x", SMB: ptr(true), Access: map[string]string{"robin": "rw"}},
		{Action: "create", Name: "x", Path: "/etc", SMB: ptr(true), Access: map[string]string{"robin": "rw"}},
		{Action: "create", Name: "x", Path: "/home", SMB: ptr(true), Access: map[string]string{"robin": "rw"}},
		{Action: "create", Name: "x", Path: "/NASPool/x", SMB: ptr(true), Access: map[string]string{"root": "rw"}},
		{Action: "create", Name: "x", Path: "/NASPool/x", SMB: ptr(true)}, // nobody has access
		{Action: "create", Name: "x", Path: "/NASPool/x"},                 // no protocol
		{Action: "create", Name: "x", Dataset: "NASPool", SMB: ptr(true), Access: map[string]string{"robin": "rw"}},
		{Action: "set", Name: "nope"},
	} {
		if _, err := m.Plan(context.Background(), q); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", q, err)
		}
	}
}

func TestFromRaw(t *testing.T) {
	s, extra, ok := fromRaw([]string{"path = /mnt/media", "valid users = robin @family", "write list = robin", "read only = yes", "vfs objects = catia fruit", "# a comment"})
	if !ok || s.Access["robin"] != "rw" || s.Access["@family"] != "r" || s.Path != "/mnt/media" || !slices.Equal(extra, []string{"vfs objects = catia fruit"}) || s.SMB.Encryption != "default" {
		t.Errorf("fromRaw = %+v %v %v", s, extra, ok)
	}
	if _, _, ok := fromRaw([]string{"path = /x", "valid users = %S"}); ok {
		t.Error("%S can't be expressed")
	}
	// guests (owner decision 2026-12-05): without valid users they get
	// the share's base access
	if g, extra, ok := fromRaw([]string{"path = /x", "guest ok = yes", "read only = no"}); !ok || g.Access["guest"] != "rw" || g.Access["everyone"] != "rw" || len(extra) != 0 {
		t.Errorf("guest share = %+v %v %v", g.Access, extra, ok)
	}
	if _, _, ok := fromRaw([]string{"path = /x", "public = yes", "valid users = bob"}); ok {
		t.Error("guests with a valid users list can't be expressed")
	}
	if _, _, ok := fromRaw([]string{"path = /x", "guest ok = yes", "guest only = yes"}); ok {
		t.Error("guest only can't be expressed")
	}
	// read-only for a user who gets in through everyone or a group (#55)
	if _, _, ok := fromRaw([]string{"path = /srv/data", "read only = no", "read list = guest1"}); ok {
		t.Error("read list for someone not in the access list must stay as written")
	}
	if _, _, ok := fromRaw([]string{"path = /srv/data", "valid users = @staff", "read only = no", "read list = bob"}); ok {
		t.Error("read list for a group member must stay as written")
	}
	s, _, ok = fromRaw([]string{"path = /x", "valid users = bob sam", "read only = no", "write list = sam", "read list = bob, sam"})
	if !ok || s.Access["bob"] != "r" || s.Access["sam"] != "rw" {
		t.Errorf("read list for listed users = %+v %v", s.Access, ok)
	}
}

func ptr[T any](v T) *T { return &v }

func TestAdoptKeepsEverythingThenUnmanage(t *testing.T) {
	m, f := setup(t)
	f.Files["/etc/samba/smb.conf"], f.Files["/etc/exports"] = "smb-handwritten.conf", "exports-handwritten"
	ctx := context.Background()
	ov, _ := m.List(ctx)
	if len(ov.Found) != 4 || ov.Found[0].Name != "media" || !ov.Found[0].NFS {
		t.Fatalf("found = %+v", ov.Found)
	}
	q := Request{Action: "adopt", Names: []string{"media"}}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pl.Unknown, []string{"[media] vfs objects = catia fruit"}) || pl.Global[0] != "workgroup = WORKGROUP" {
		t.Errorf("plan = %+v", pl)
	}
	ok(f, pl.Commands)
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q); err != nil || !res.OK {
		t.Fatalf("apply = %+v %v", res, err)
	}
	conf := f.Written["/etc/samba/smb.conf"]
	for _, w := range []string{"[media]\n\tpath = /mnt/media\n\tvalid users = robin @family\n\twrite list = robin\n\tread only = yes\n\tvfs objects = catia fruit\n",
		"map to guest = bad user", "[photos]\n\tpath = /NASPool/photos\n\tvalid users = %S", "Kept from before"} {
		if !strings.Contains(conf, w) {
			t.Errorf("smb.conf lacks %q:\n%s", w, conf)
		}
	}
	exp := f.Written["/etc/exports"]
	if !strings.Contains(exp, "/mnt/media 192.168.122.0/24(rw,sync,no_subtree_check,fsid=7)\n") || !strings.Contains(exp, "/srv/backups 192.168.122.20(rw,no_root_squash)") {
		t.Errorf("exports:\n%s", exp)
	}
	cfg, _ := m.Store.Shares()
	if s := cfg.Shares[0]; !s.Adopted || s.Access["robin"] != "rw" || s.Access["@family"] != "r" || len(s.SMB.Raw) == 0 || s.NFS.Raw == "" || len(cfg.KeptSMB) != 2 {
		t.Errorf("recorded = %+v kept %d", cfg.Shares, len(cfg.KeptSMB))
	}

	// Changing a setting converts the section, keeping what Packrat doesn't know.
	pl, err = m.Plan(ctx, Request{Action: "set", Name: "media", Encryption: "required"})
	if err != nil {
		t.Fatal(err)
	}
	d := strings.Join(pl.Files[0].Diff, "\n")
	if !strings.Contains(d, "+ \tsmb encrypt = required") || strings.Contains(d, "- \tvfs objects = catia fruit") || strings.Contains(d, "create mask") {
		t.Errorf("set diff:\n%s", d)
	}

	// Stop managing: the hand-written files come back.
	f.ModTimes["/etc/packrat/backup/etc_samba_smb.conf.20261204-171500"] = time.Now()
	q = Request{Action: "unmanage"}
	pl, err = m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	ok(f, pl.Commands)
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q); err != nil || !res.OK {
		t.Fatalf("unmanage = %+v %v", res, err)
	}
	orig, _ := os.ReadFile("testdata/smb-handwritten.conf")
	if f.Written["/etc/samba/smb.conf"] != string(orig) {
		t.Errorf("smb.conf not restored:\n%s", f.Written["/etc/samba/smb.conf"])
	}
	if cfg, _ := m.Store.Shares(); cfg.SMBManaged || len(cfg.Shares) != 0 {
		t.Errorf("shares.toml = %+v", cfg)
	}
}

func TestAdoptRefusesSpecialSections(t *testing.T) {
	m, f := setup(t)
	f.Files["/etc/samba/smb.conf"] = "smb-handwritten.conf"
	if _, err := m.Plan(context.Background(), Request{Action: "adopt", Names: []string{"homes"}}); !errors.Is(err, ErrInput) {
		t.Errorf("homes: %v", err)
	}
}

func TestRevisionIgnoresTheBackupTime(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	q := Request{Action: "create", Name: "photos", Path: "/NASPool/photos", SMB: ptr(true), Access: map[string]string{"robin": "rw"}}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	later := m.now().Add(90 * time.Second)
	m.Now = func() time.Time { return later }
	ok(f, pl.Commands)
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q); err != nil || !res.OK {
		t.Fatalf("a plan reviewed 90 s ago must still apply: %+v %v", res, err)
	}
}

func TestCustomAdoptedShareStaysAsWritten(t *testing.T) {
	m, f := setup(t)
	f.Files["/etc/samba/smb.conf"] = "smb-handwritten.conf"
	ctx := context.Background()
	q := Request{Action: "adopt", Names: []string{"photos"}} // valid users = %S
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	ok(f, pl.Commands)
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q); err != nil || !res.OK {
		t.Fatalf("adopt = %+v %v", res, err)
	}
	ov, _ := m.List(ctx)
	if s := ov.Shares[0]; !s.SMB.Custom || s.SMB.Encryption != "default" || !strings.Contains(s.SMB.Who, "%S") {
		t.Errorf("view = %+v", s.SMB)
	}
	if _, err := m.Plan(ctx, Request{Action: "set", Name: "photos", Encryption: "required"}); !errors.Is(err, ErrInput) {
		t.Errorf("changing a custom section must be refused: %v", err)
	}
}

// An export written on several lines for one path keeps every client when
// adopted, in the file and in the share's client list (issue #32).
func TestAdoptKeepsEveryLineOfAnExport(t *testing.T) {
	m, f := setup(t)
	f.Files["/etc/exports"] = "exports-multiline"
	ctx := context.Background()
	ov, _ := m.List(ctx)
	i := slices.IndexFunc(ov.Found, func(x Found) bool { return x.Name == "photos" })
	if i < 0 || ov.Found[i].Who != "NFS 192.0.2.1 ro, 192.0.2.2 rw" {
		t.Fatalf("found = %+v", ov.Found)
	}
	q := Request{Action: "adopt", Names: []string{"photos"}}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	ok(f, pl.Commands)
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q); err != nil || !res.OK {
		t.Fatalf("apply = %+v %v", res, err)
	}
	exp := f.Written["/etc/exports"]
	if strings.Count(exp, "/srv/photos 192.0.2.1(ro)\n") != 1 || strings.Count(exp, "/srv/photos 192.0.2.2(rw)\n") != 1 || !strings.Contains(exp, "/srv/other 192.0.2.9(ro)") {
		t.Errorf("exports:\n%s", exp)
	}
	ov, _ = m.List(ctx)
	var c []string
	for _, x := range ov.Shares[0].NFS.Clients {
		c = append(c, x.Host+"="+map[bool]string{true: "rw", false: "ro"}[x.RW])
	}
	if !slices.Equal(c, []string{"192.0.2.1=ro", "192.0.2.2=rw"}) {
		t.Errorf("clients = %v", c)
	}
}

// A failure after a share file is written puts the files back and records
// nothing, so a retry plans the same change again (issue #33).
func TestFailedApplyPutsTheFilesBack(t *testing.T) {
	for _, fail := range []string{"smbcontrol all reload-config", "exportfs -ra"} {
		t.Run(fail, func(t *testing.T) {
			m, f := setup(t)
			ctx := context.Background()
			q := Request{Action: "create", Name: "family", Dataset: "NASPool/family", SMB: ptr(true), NFS: ptr(true),
				Access: map[string]string{"@family": "rw"}}
			pl, err := m.Plan(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			ok(f, pl.Commands)
			f.Exit[fail] = 1
			q.Revision = pl.Revision
			res, err := m.Apply(ctx, q)
			if err != nil || res.OK {
				t.Fatalf("apply = %+v %v", res, err)
			}
			smb, _ := os.ReadFile("testdata/smb.conf")
			exp, _ := os.ReadFile("testdata/exports")
			if f.Written["/etc/samba/smb.conf"] != string(smb) {
				t.Errorf("smb.conf not put back:\n%s", f.Written["/etc/samba/smb.conf"])
			}
			if w, wrote := f.Written["/etc/exports"]; wrote && w != string(exp) {
				t.Errorf("exports not put back:\n%s", w)
			}
			if n := slices.Index(f.Calls, "smbcontrol all reload-config"); n < 0 || slices.Index(f.Calls[n+1:], "smbcontrol all reload-config") < 0 {
				t.Errorf("Samba must reload the old file: %v", f.Calls)
			}
			if !strings.Contains(res.Error, "--path /NASPool/family") || !slices.Contains(res.Log, "↶ /etc/samba/smb.conf put back") {
				t.Errorf("result = %+v", res)
			}
			if cfg, _ := m.Store.Shares(); cfg.SMBManaged || cfg.NFSManaged || len(cfg.Shares) != 0 {
				t.Errorf("nothing should be recorded: %+v", cfg)
			}
			// the same create plans again (here the dataset is still missing)
			if again, err := m.Plan(ctx, Request{Action: "create", Name: "family", Dataset: "NASPool/family", SMB: ptr(true), NFS: ptr(true),
				Access: map[string]string{"@family": "rw"}}); err != nil || again.Revision != pl.Revision {
				t.Errorf("replan = %v %v", again, err)
			}
		})
	}
}

// The pkr command shown for a create carries every choice, so running it
// plans the same share (issue #35).
func TestCreateCommandKeepsNFSClientsAndComment(t *testing.T) {
	m, _ := setup(t)
	ctx := context.Background()
	comment := "Family photos"
	q := Request{Action: "create", Name: "family", Dataset: "NASPool/family", NFS: ptr(true), Comment: &comment,
		NFSClients: []ClientRequest{{Host: "192.0.2.10", RW: false}, {Host: "192.0.2.0/24", RW: true}}}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	want := `pkr share create family --dataset NASPool/family --nfs --nfs-clients 192.0.2.10=ro,192.0.2.0/24=rw --comment "Family photos"`
	if pl.Pkr != want {
		t.Errorf("pkr =\n%s\nwant\n%s", pl.Pkr, want)
	}
	exp := strings.Join(pl.Files[len(pl.Files)-2].Diff, "\n")
	if !strings.Contains(exp, "+ /NASPool/family 192.0.2.10(ro,") || !strings.Contains(exp, " 192.0.2.0/24(rw,") || strings.Contains(exp, "192.168.122.0/24(rw") {
		t.Errorf("exports diff:\n%s", exp)
	}
}

// The reference NAS keeps its shares with Cockpit File Sharing: SMB in
// Samba's registry, NFS in /etc/exports.d (owner 2026-12-05). Packrat
// finds them, and adopting moves them into its own files; stop managing
// moves them back.
func TestAdoptFromCockpitFileSharing(t *testing.T) {
	m, f := setup(t)
	const drop = "/etc/exports.d/cockpit-file-sharing.exports"
	f.Files["/etc/samba/smb.conf"], f.Files["/etc/exports"] = "smb-registry.conf", "empty-exports"
	f.Files[drop] = "cockpit-file-sharing.exports"
	f.Globs = map[string][]string{"/etc/exports.d/*.exports": {drop, "/etc/exports.d/zfs.exports"}}
	f.Commands["net conf list"] = "net-conf-list.txt"
	f.ModTimes["/NASPool/photos"] = time.Now()
	ctx := context.Background()
	ov, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	where := map[string]string{}
	for _, x := range ov.Found {
		where[x.Name] = x.Where
	}
	if where["media"] != "Samba registry" || where["photos"] != "Samba registry + "+drop || where["tv"] != drop {
		t.Fatalf("found = %+v", ov.Found)
	}
	q := Request{Action: "adopt", Names: []string{"photos"}}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(pl.Commands, "net conf delshare photos") || len(pl.Notes) < 2 {
		t.Errorf("plan = %q %q", pl.Commands, pl.Notes)
	}
	// exportfs must not see the export in two files: Cockpit's file is
	// written before it runs
	ops := []string{}
	for _, o := range pl.ops {
		ops = append(ops, o.path+strings.Join(o.cmd, " "))
	}
	if d, e := slices.Index(ops, drop), slices.Index(ops, "exportfs -ra"); d < 0 || e < d {
		t.Errorf("Cockpit's file must change before exportfs -ra: %q", ops)
	}
	ok(f, pl.Commands)
	q.Revision = pl.Revision
	res, err := m.Apply(ctx, q)
	if err != nil || !res.OK {
		t.Fatalf("apply = %+v %v", res, err)
	}
	conf, exp := f.Written["/etc/samba/smb.conf"], f.Written["/etc/exports"]
	if !strings.Contains(conf, "[photos]\n\tpath = /NASPool/photos") || strings.Contains(conf, "[media]") || !strings.Contains(conf, "include = registry") {
		t.Errorf("smb.conf: media stays in the registry, photos moves, the include stays:\n%s", conf)
	}
	if !strings.Contains(exp, "/NASPool/photos *(rw,sync,no_subtree_check,insecure,root_squash)") || strings.Contains(exp, "/mnt/media/tv") {
		t.Errorf("exports: photos moves, tv stays in Cockpit's file:\n%s", exp)
	}
	if d := f.Written[drop]; d != "/mnt/media/tv 192.0.2.0/24(rw,sync,no_subtree_check,insecure,no_root_squash)\n" {
		t.Errorf("Cockpit's file keeps only tv: %q", d)
	}
	cfg, _ := m.Store.Shares()
	if cfg.RegistryBackup == "" || f.Written[cfg.RegistryBackup] == "" || !cfg.Shares[0].SMB.FromRegistry || cfg.Shares[0].NFS.From != drop {
		t.Errorf("record = %+v", cfg)
	}
	// stop managing: photos goes back to the registry and Cockpit's file
	f.Files[drop] = "" // as written above
	f.Written[drop] = "/mnt/media/tv 192.0.2.0/24(rw,sync,no_subtree_check,insecure,no_root_squash)\n"
	f.ModTimes["/etc/packrat/backup/etc_exports.20261204-171500"] = time.Now()
	q = Request{Action: "unmanage"}
	pl, err = m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(pl.Commands, "net conf import "+cfg.RegistryBackup+" photos") {
		t.Errorf("unmanage = %q", pl.Commands)
	}
	ok(f, pl.Commands)
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q); err != nil || !res.OK {
		t.Fatalf("unmanage = %+v %v", res, err)
	}
	if d := f.Written[drop]; !strings.HasSuffix(d, "/NASPool/photos *(rw,sync,no_subtree_check,insecure,root_squash)\n") || !strings.Contains(d, "/mnt/media/tv") {
		t.Errorf("Cockpit's file after unmanage: %q", d)
	}
	// /etc/exports was empty before: photos leaves it again, so it isn't
	// exported twice (#54)
	if e := f.Written["/etc/exports"]; strings.Contains(e, "/NASPool/photos") || strings.Contains(e, "Packrat rewrites") {
		t.Errorf("/etc/exports after unmanage: %q", e)
	}
}

// A name Packrat doesn't manage can stay, be lowered or be removed; only
// adding or raising one is refused (#56).
func TestPrincipalsOKKeepsUnmanagedNames(t *testing.T) {
	b := &builder{st: &state{accounts: []config.Account{{Name: "robin"}}}}
	old := map[string]string{"robin": "rw", "ghost": "rw"}
	for _, q := range []map[string]string{
		{"robin": "rw", "ghost": "rw", "everyone": "none"},
		{"robin": "rw", "ghost": "none"},
		{"robin": "rw", "ghost": "r"},
	} {
		if err := b.principalsOK(q, old); err != nil {
			t.Errorf("%v: %v", q, err)
		}
	}
	if err := b.principalsOK(map[string]string{"stranger": "r"}, old); err == nil {
		t.Error("adding an unmanaged name must be refused")
	}
}

// A share no longer served over SMB disconnects its clients: an open
// folder would keep its dataset busy (a destroy failed with "busy").
func TestStoppingSMBDisconnectsClients(t *testing.T) {
	m, _ := setup(t)
	ctx := context.Background()
	err := m.Store.SaveShares(config.Shares{SMBManaged: true, Shares: []config.Share{
		{Name: "photos", Path: "/NASPool/photos", Dataset: "NASPool/photos", Access: map[string]string{"everyone": "rw"}, SMB: config.SMBShare{On: true}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	pl, err := m.Plan(ctx, Request{Action: "delete", Name: "photos"})
	if err != nil {
		t.Fatal(err)
	}
	cmds := strings.Join(pl.Commands, "\n")
	if !strings.Contains(cmds, "smbcontrol all reload-config\nsmbcontrol smbd close-share photos") {
		t.Errorf("delete: no disconnect after the reload:\n%s", cmds)
	}
	pl, err = m.Plan(ctx, Request{Action: "set", Name: "photos", Comment: ptr("Family photos")})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(pl.Commands, "\n"), "close-share") {
		t.Error("a change that keeps SMB on disconnected the clients")
	}
}

func TestGuestAccess(t *testing.T) {
	s := config.Share{Name: "drop", Path: "/NASPool/drop", Access: map[string]string{"guest": "rw", "robin": "rw"}, SMB: config.SMBShare{On: true}, Permissions: true}
	l := strings.Join(smbLines(s), "\n")
	for _, w := range []string{"guest ok = yes", "read only = no", "directory mask = 2777"} {
		if !strings.Contains(l, w) {
			t.Errorf("missing %q in\n%s", w, l)
		}
	}
	if strings.Contains(l, "valid users") {
		t.Errorf("a guest share must not list valid users:\n%s", l)
	}
	s.Access = map[string]string{"guest": "r", "robin": "rw"}
	l = strings.Join(smbLines(s), "\n")
	if !strings.Contains(l, "read only = yes") || !strings.Contains(l, "write list = robin") || strings.Contains(l, "valid users") {
		t.Errorf("guests read, robin writes:\n%s", l)
	}
	// Packrat's [global] maps unknown users to the guest account only when a share wants guests
	c := config.Shares{Shares: []config.Share{s}}
	if g := renderSMB(c); !strings.Contains(g, "map to guest = bad user") {
		t.Errorf("global:\n%s", g)
	}
	c.Shares[0].Access = map[string]string{"robin": "rw"}
	if g := renderSMB(c); !strings.Contains(g, "map to guest = never") {
		t.Errorf("global without guests:\n%s", g)
	}
	if Effective(map[string]string{"guest": "r", "everyone": "none"}) != "r" || Effective(map[string]string{"guest": "r", "everyone": "rw"}) != "rw" {
		t.Error("effective access")
	}
}

func TestGuestRules(t *testing.T) {
	m, _ := setup(t)
	ctx := context.Background()
	err := m.Store.SaveShares(config.Shares{SMBManaged: true, Shares: []config.Share{
		{Name: "photos", Path: "/NASPool/photos", Dataset: "NASPool/photos", Access: map[string]string{"everyone": "rw"}, SMB: config.SMBShare{On: true}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Plan(ctx, Request{Action: "set", Name: "photos", Access: map[string]string{"everyone": "rw", "guest": "r"}}); err == nil || !strings.Contains(err.Error(), "can't tell guests") {
		t.Errorf("guests read while everyone writes = %v", err)
	}
	pl, err := m.Plan(ctx, Request{Action: "set", Name: "photos", Access: map[string]string{"everyone": "rw", "guest": "rw"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(pl.Warnings, " "), "without a password") || !strings.Contains(pl.Pkr, "--guest rw") {
		t.Errorf("guest plan = %q %q", pl.Warnings, pl.Pkr)
	}
}

// An adopted guest share becomes editable: the first change lets Packrat
// write its section, guests kept.
func TestAdoptedGuestShareIsEditable(t *testing.T) {
	m, _ := setup(t)
	ctx := context.Background()
	err := m.Store.SaveShares(config.Shares{SMBManaged: true, Shares: []config.Share{
		// adopted before guests could be expressed: no access recorded
		{Name: "drop", Path: "/NASPool/photos", Adopted: true, Access: map[string]string{},
			SMB: config.SMBShare{On: true, Raw: []string{"path = /NASPool/photos", "guest ok = yes", "read only = no", "browseable = yes"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	ov, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ov.Shares {
		if s.Name == "drop" && (s.SMB.Custom || s.Access["guest"] != "rw" || s.Access["everyone"] != "rw") {
			t.Fatalf("adopted guest share = custom %v, access %v", s.SMB.Custom, s.Access)
		}
	}
	// a change that doesn't touch access keeps the guests
	pl, err := m.Plan(ctx, Request{Action: "set", Name: "drop", Comment: ptr("Drop box")})
	if err != nil {
		t.Fatal(err)
	}
	d := strings.Join(pl.Files[0].Diff, "\n")
	sec := d[strings.Index(d, "+ [drop]"):]
	if i := strings.Index(sec[1:], "+ ["); i > 0 {
		sec = sec[:i+1]
	}
	if !strings.Contains(sec, "+ \tguest ok = yes") || strings.Contains(sec, "valid users") {
		t.Errorf("comment change:\n%s", d)
	}
	pl, err = m.Plan(ctx, Request{Action: "set", Name: "drop", Access: map[string]string{"guest": "rw", "everyone": "rw", "robin": "rw"}})
	if err != nil {
		t.Fatal(err)
	}
	diff := strings.Join(pl.Files[0].Diff, "\n")
	for _, w := range []string{"guest ok = yes", "browseable = yes"} {
		if !strings.Contains(diff, w) {
			t.Errorf("missing %q in the new section:\n%s", w, diff)
		}
	}
}

// A config file counts as existing only with settings in it: /etc/exports
// comes empty (or with comments) on every EL install, and a missing
// smb.conf isn't "hand-written" either.
func TestHasSettings(t *testing.T) {
	for text, want := range map[string]bool{
		"":                                false,
		"\n\n":                            false,
		"# exports\n   # nothing\n":       false,
		"; samba comment\n# another\n":    false,
		"/srv/media 192.168.1.0/24(ro)\n": true,
		"[global]\n\tworkgroup = SAMBA\n": true,
	} {
		if got := hasSettings(text, "#;"); got != want {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
}

// A share giving users access on a mergerfs folder mounted without
// posix_acl=true (the reference NAS's line) warns that the access won't
// apply; with posix_acl=true, or everyone's access only, it doesn't.
func TestMergerfsWithoutPosixACLWarns(t *testing.T) {
	m, f := setup(t)
	f.Commands["findmnt -n -o TARGET -T /mnt/media"] = "findmnt-media-target.txt"
	f.Files["/etc/fstab"] = "fstab-mergerfs-noacl"
	warned := func(access map[string]string) bool {
		t.Helper()
		pl, err := m.Plan(context.Background(), Request{Action: "create", Name: "media", Path: "/mnt/media", SMB: ptr(true), Access: access})
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(pl.Warnings, func(w string) bool { return strings.Contains(w, "without posix_acl=true") })
	}
	if !warned(map[string]string{"robin": "rw"}) {
		t.Error("no warning for user access on a mergerfs mount without posix_acl")
	}
	if warned(map[string]string{"everyone": "r"}) {
		t.Error("warned with everyone's access only (mode bits, no ACL)")
	}
	f.Files["/etc/fstab"] = "fstab-mergerfs-acl"
	if warned(map[string]string{"robin": "rw"}) {
		t.Error("warned on a mount with posix_acl=true")
	}
}

// A folder on a single disk (owner, 2026-12-22): shared like any other;
// the whole disk with a warning; never on exFAT or a read-only mount.
func TestShareOnASingleDisk(t *testing.T) {
	m, f := setup(t)
	f.ModTimes["/mnt/disk/scratch"] = m.Now()
	at := func(fs, target string) {
		f.Commands["findmnt -n -o SOURCE,FSTYPE -T /mnt/disk/scratch"] = fs
		f.Commands["findmnt -n -o TARGET,OPTIONS -T /mnt/disk/scratch"] = target
	}
	plan := func(p string) (*Plan, error) {
		return m.Plan(context.Background(), Request{Action: "create", Name: "x", Path: p, SMB: ptr(true), Access: map[string]string{"robin": "rw"}})
	}
	at("findmnt-disk-xfs.txt", "findmnt-disk-rw.txt")
	pl, err := plan("/mnt/disk/scratch/photos")
	if err != nil || len(pl.Warnings) != 0 || !slices.Contains(pl.Commands, "mkdir -p /mnt/disk/scratch/photos") {
		t.Fatalf("a folder on the disk: %+v %v", pl, err)
	}
	pl, err = plan("/mnt/disk/scratch")
	if err != nil || !slices.ContainsFunc(pl.Warnings, func(w string) bool { return strings.Contains(w, "whole disk") }) {
		t.Fatalf("the whole disk: %+v %v", pl, err)
	}
	at("findmnt-disk-xfs.txt", "findmnt-disk-ro.txt")
	if _, err := plan("/mnt/disk/scratch/photos"); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("read-only: %v", err)
	}
	at("findmnt-disk-exfat.txt", "findmnt-disk-rw.txt")
	if _, err := plan("/mnt/disk/scratch/photos"); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "exFAT") {
		t.Errorf("exFAT: %v", err)
	}
}

// Time Machine (Phase 10): on a share, it turns the macOS extras on, adds
// fruit:time machine (and the size limit), and installs and starts Avahi
// the first time; the firewall then wants mDNS.
func TestTimeMachine(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	q := Request{Action: "create", Name: "family", Dataset: "NASPool/family", SMB: ptr(true), MacOS: ptr(false), Access: map[string]string{"@family": "rw"}}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	ok(f, pl.Commands)
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q); err != nil || !res.OK {
		t.Fatalf("apply = %+v %v", res, err)
	}
	limit := "1 TB"
	q = Request{Action: "set", Name: "family", TimeMachine: ptr(true), TMLimit: &limit}
	pl, err = m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"dnf install -y avahi", "systemctl enable --now avahi-daemon"} {
		if !slices.Contains(pl.Commands, c) {
			t.Errorf("plan lacks %q:\n%s", c, strings.Join(pl.Commands, "\n"))
		}
	}
	// smbd registers with Avahi only when it starts: restarted after it
	if a, r := slices.Index(pl.Commands, "systemctl enable --now avahi-daemon"), slices.Index(pl.Commands, "systemctl restart smb"); r < 0 || r < a {
		t.Errorf("Samba isn't restarted after Avahi starts:\n%s", strings.Join(pl.Commands, "\n"))
	}
	for _, c := range pl.Commands {
		name, args, _ := strings.Cut(c, " ")
		if err := sys.AllowedWrite(name, strings.Fields(args)); err != nil && !strings.HasPrefix(c, "testparm") {
			t.Errorf("allowlist: %v", err)
		}
	}
	diff := strings.Join(pl.Files[0].Diff, "\n")
	for _, w := range []string{"+ \tvfs objects = catia fruit streams_xattr", "+ \tfruit:time machine = yes", "+ \tfruit:time machine max size = 1T"} {
		if !strings.Contains(diff, w) {
			t.Errorf("smb.conf diff lacks %q:\n%s", w, diff)
		}
	}
	if pl.Pkr != "pkr share set family --time-machine --tm-limit 1T" {
		t.Errorf("pkr = %s", pl.Pkr)
	}
	ok(f, pl.Commands)
	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q); err != nil || !res.OK {
		t.Fatalf("apply = %+v %v", res, err)
	}
	cfg, _ := m.Store.Shares()
	if s := cfg.Shares[0]; !s.SMB.TimeMachine || s.SMB.TMLimit != "1T" || !s.SMB.MacOS {
		t.Errorf("share = %+v", s.SMB)
	}
	// Avahi running: a new limit is only the share's lines
	f.ModTimes["/usr/sbin/avahi-daemon"] = time.Now()
	f.Commands["systemctl is-active avahi-daemon"] = "active.txt"
	none := "none"
	pl, err = m.Plan(ctx, Request{Action: "set", Name: "family", TMLimit: &none})
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(pl.Commands, func(c string) bool { return strings.Contains(c, "avahi") || strings.Contains(c, "restart") }) || !strings.Contains(strings.Join(pl.Files[0].Diff, "\n"), "- \tfruit:time machine max size = 1T") {
		t.Errorf("limit off: %v\n%v", pl.Commands, pl.Files[0].Diff)
	}
	bad, lots := "lots", "2T"
	for _, r := range []Request{
		{Action: "set", Name: "family", MacOS: ptr(false)},
		{Action: "set", Name: "family", TMLimit: &bad},
		{Action: "set", Name: "family", TimeMachine: ptr(true), SMB: ptr(false), NFS: ptr(true)},
	} {
		if _, err := m.Plan(ctx, r); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", r, err)
		}
	}
	// a limit without Time Machine
	pl2, _ := m.Plan(ctx, Request{Action: "set", Name: "family", TimeMachine: ptr(false)})
	if pl2 == nil || !strings.Contains(strings.Join(pl2.Files[0].Diff, "\n"), "- \tfruit:time machine = yes") {
		t.Errorf("off: %+v", pl2)
	}
	// Samba announces Time Machine shares only when it starts: turning
	// one off restarts it, after the reload
	if r := slices.Index(pl2.Commands, "systemctl restart smb"); r < 0 || r < slices.Index(pl2.Commands, "smbcontrol all reload-config") || !strings.Contains(strings.Join(pl2.Notes, " "), "Restarts Samba so Macs see the change") {
		t.Errorf("off without a restart: %v %v", pl2.Commands, pl2.Notes)
	}
	if _, err := m.Plan(ctx, Request{Action: "set", Name: "family", TimeMachine: ptr(false), TMLimit: &lots}); !errors.Is(err, ErrInput) {
		t.Errorf("a limit with Time Machine off: %v", err)
	}
	if w := firewall.Want(cfg, nil, config.Computers{}); w["mdns"] == "" || w["samba"] == "" {
		t.Errorf("firewall wants %v", w)
	}
}

// A computer that vanishes is let go in two minutes (#503), also with a
// kept [global], which has the last word.
func TestGoneAfter(t *testing.T) {
	count := func(global ...string) (string, int) {
		out := renderSMB(config.Shares{SMBGlobal: global})
		return out, strings.Count(out, "socket options")
	}
	if out, n := count(); n != 1 || !strings.Contains(out, goneAfter) {
		t.Errorf("Packrat's own:\n%s", out)
	}
	out, n := count("\tworkgroup = SAMBA", "\tinclude = /etc/samba/usershares.conf")
	if n != 1 || !strings.Contains(out, "[global]\n\t"+goneAfter+"\n\tworkgroup = SAMBA\n\tinclude = ") {
		t.Errorf("kept:\n%s", out)
	}
	for _, own := range []string{"\tsocket options = TCP_NODELAY", "Socket  Options=IPTOS_LOWDELAY"} {
		if out, n := count(own); strings.Contains(out, goneAfter) || n > 1 {
			t.Errorf("kept with its own:\n%s", out)
		}
	}
}
