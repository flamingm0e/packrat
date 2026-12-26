package recovery

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/inventory"
)

const oldMachine = `{"format":1,"hostname":"vault","distribution":"AlmaLinux 10","packrat":"1.9.0",
"pools":[{"name":"tank","engine":"zfs","uuid":"111","mountpoint":"/tank","mounts":["/srv/media"],"disks":[{},{}]},
 {"name":"vault","engine":"zfs","uuid":"222","mountpoint":"/vault","disks":[{},{}]}],
"network":[{"name":"eno1","kind":"ethernet"},{"name":"tailscale0","kind":"tun"}],
"stacks":[{"name":"web","dir":"/opt/web","files":{"compose.yaml":"/opt/web/compose.yaml"}}],"smb_users":["robin"]}`

var oldFiles = map[string]string{
	machine:                  oldMachine,
	"etc/packrat/users.toml": "[[user]]\nname = \"admin\"\nrole = \"admin\"\npassword_hash = \"h\"\ntotp_secret = \"s\"\n[[account]]\nname = \"robin\"\nuid = 1000\ngid = 1000\nsmb = true\n[[account]]\nname = \"ash\"\nuid = 1001\ngid = 1001\n[[group]]\nname = \"family\"\ngid = 3000\n",
	"etc/packrat/pools.toml": "[[pool]]\nid = \"zfs-tank\"\nname = \"tank\"\nengine = \"zfs\"\n[[pool]]\nid = \"zfs-vault\"\nname = \"vault\"\nengine = \"zfs\"\n",
	"etc/packrat/shares.toml": "smb_managed = true\n[[share]]\nname = \"photos\"\npath = \"/tank/photos\"\n[share.access]\nrobin = \"rw\"\n[share.smb]\non = true\n" +
		"[[share]]\nname = \"media\"\npath = \"/srv/media/films\"\n[[share]]\nname = \"archive\"\npath = \"/vault/archive\"\n",
	"etc/packrat/backups.toml":       "[[snapshot]]\nname = \"daily\"\ndatasets = [\"tank/photos\"]\nenabled = true\n[[snapshot]]\nname = \"old\"\ndatasets = [\"vault/archive\"]\nenabled = true\n",
	"etc/packrat/stacks.toml":        "[[stack]]\nname = \"web\"\ndir = \"/opt/web\"\nfiles = [\"/opt/web/compose.yaml\"]\n",
	"etc/packrat/notifications.toml": "",
	"etc/packrat/ddns.toml":          "provider = \"duckdns\"\nname = \"home.duckdns.org\"\n",
}

func setup(t *testing.T) (*Backup, Here) {
	t.Helper()
	b, err := unpack(t, filepath.Join(t.TempDir(), "recovery"), oldFiles, "1.9.0")
	if err != nil {
		t.Fatal(err)
	}
	return b, Here{Distribution: "Debian 13", Store: &config.Store{Dir: t.TempDir()},
		Users:  []SysUser{{"root", 0}, {"debian", 1000}},
		Groups: []SysUser{{"root", 0}, {"debian", 1000}},
		Pools:  []inventory.Pool{{ID: "zfs-tank", Name: "tank", Engine: "zfs", UUID: "111"}}}
}

func review(t *testing.T, b *Backup, h Here, c Choices) *Review {
	t.Helper()
	r, err := MakeReview(b, h, c)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func item(t *testing.T, r *Review, group, name string) Item {
	t.Helper()
	g := r.Group(group)
	if g == nil {
		t.Fatalf("no group %s", group)
	}
	i := slices.IndexFunc(g.Items, func(i Item) bool { return i.Name == name })
	if i < 0 {
		t.Fatalf("no %s in %s: %+v", name, group, g.Items)
	}
	return g.Items[i]
}

func wantStates(t *testing.T, r *Review, want map[string]string) {
	t.Helper()
	for k, w := range want {
		g, n, _ := strings.Cut(k, "/")
		if got := item(t, r, g, n); got.State != w {
			t.Errorf("%s: %s (%s), want %s", k, got.State, got.Why, w)
		}
	}
}

func TestReviewFreshSystem(t *testing.T) {
	b, h := setup(t)
	r := review(t, b, h, Choices{})
	wantStates(t, r, map[string]string{
		"admin/admin": Restored, "pools/tank": Restored, "pools/vault": Missing,
		"users/family": Restored, "users/robin": Ask, "users/ash": Restored,
		"shares/photos": Restored, "shares/media": Restored, "shares/archive": Waits,
		"jobs/daily": Restored, "jobs/old": Waits, "stacks/web": Restored,
		"notify/Notifications": Restored, "remote/Dynamic DNS": Restored, "network/eno1": Cannot, "tailscale/Tailscale": Cannot,
	})
	if r.Open != 1 || len(r.Questions) != 1 || r.Questions[0].ID != "uid:robin" {
		t.Fatalf("questions: %+v", r.Questions)
	}
	if got := item(t, r, "shares", "archive"); got.Pool != "vault" {
		t.Errorf("archive waits for %q", got.Pool)
	}
	// nothing was written here
	if d, _ := os.ReadDir(h.Store.Dir); len(d) != 0 {
		t.Errorf("the review wrote %v", d)
	}
	if again := review(t, b, h, Choices{}); again.Revision != r.Revision {
		t.Error("the revision changes by itself")
	}
}

func TestReviewNumberClash(t *testing.T) {
	b, h := setup(t)
	r := review(t, b, h, Choices{Answers: map[string]string{"uid:robin": "move:debian:1900"}})
	wantStates(t, r, map[string]string{"users/robin": Restored})
	if m := r.Moves(h); r.Open != 0 || len(m) != 1 || m[0] != (Move{"debian", 1000, 1900, true}) {
		t.Errorf("moves %+v, open %d", m, r.Open)
	}
	cmds := strings.Join(r.Group("users").Commands, "\n")
	for _, c := range []string{"usermod --uid 1900 debian", "groupmod --gid 1900 debian", "groupadd --gid 1000 robin"} {
		if !strings.Contains(cmds, c) {
			t.Errorf("no %q in:\n%s", c, cmds)
		}
	}
	if strings.Index(cmds, "groupmod --gid 1900 debian") > strings.Index(cmds, "groupadd --gid 1000 robin") {
		t.Error("robin takes the number before debian gives it up")
	}

	r = review(t, b, h, Choices{Answers: map[string]string{"uid:robin": "leave"}})
	wantStates(t, r, map[string]string{"users/robin": Left, "shares/photos": Restored})
	if why := item(t, r, "shares", "photos").Why; !strings.Contains(why, "without robin") {
		t.Errorf("photos: %q", why)
	}
	// an answer that isn't offered is none
	if r = review(t, b, h, Choices{Answers: map[string]string{"uid:robin": "move:root:0"}}); r.Open != 1 {
		t.Error("an answer that wasn't offered was taken")
	}

	// a number Packrat's own user has here is never taken from them
	if err := h.Store.UpdateAccounts(func(a []config.Account, g []config.Group) ([]config.Account, []config.Group, error) {
		return append(a, config.Account{Name: "debian", UID: 1000, GID: 1000}), g, nil
	}); err != nil {
		t.Fatal(err)
	}
	r = review(t, b, h, Choices{})
	wantStates(t, r, map[string]string{"users/robin": Cannot})
	if r.Open != 0 {
		t.Errorf("asked: %+v", r.Questions)
	}
}

func TestReviewPools(t *testing.T) {
	b, h := setup(t)
	h.Pools[0].NotExported = true
	ask := review(t, b, h, Choices{})
	wantStates(t, ask, map[string]string{"pools/tank": Ask})
	if ask.Open != 2 {
		t.Errorf("open %d", ask.Open)
	}
	wantStates(t, review(t, b, h, Choices{Answers: map[string]string{"force:tank": "yes"}}), map[string]string{"pools/tank": Restored, "shares/photos": Restored})
	wantStates(t, review(t, b, h, Choices{Answers: map[string]string{"force:tank": "no"}}), map[string]string{"pools/tank": Left, "shares/photos": Waits, "shares/media": Waits, "jobs/daily": Waits})

	// another pool of the same name isn't this one
	h.Pools[0].UUID, h.Pools[0].Status = "999", ""
	wantStates(t, review(t, b, h, Choices{}), map[string]string{"pools/tank": Missing})
	// a group left out: what needs it waits, and nothing is asked about it
	h.Pools[0].UUID = "111"
	r := review(t, b, h, Choices{LeaveOut: []string{GroupPools, GroupUsers}})
	if g := r.Group(GroupPools); g.State != Left || len(g.Commands) != 0 {
		t.Errorf("%+v", g)
	}
	wantStates(t, r, map[string]string{"shares/photos": Waits})
	if r.Open != 0 {
		t.Errorf("asked about a group left out: %+v", r.Questions)
	}
}

// After a restore, running it again finds everything here.
func TestReviewAgain(t *testing.T) {
	b, h := setup(t)
	h.Store = &config.Store{Dir: b.Path("/etc/packrat")}
	h.Pools = []inventory.Pool{{ID: "zfs-tank", Name: "tank", Engine: "zfs", UUID: "111", Imported: true}, {ID: "zfs-vault", Name: "vault", Engine: "zfs", UUID: "222", Imported: true}}
	h.Users = []SysUser{{"robin", 1000}, {"ash", 1001}}
	h.Groups = []SysUser{{"robin", 1000}, {"ash", 1001}, {"family", 3000}}
	r := review(t, b, h, Choices{})
	for _, g := range r.Groups {
		if !g.Fixed && g.Key != GroupRemote && g.Key != GroupNotify && g.State != Same {
			t.Errorf("%s: %s %+v", g.Key, g.State, g.Items)
		}
	}
}

// What uses a repository or runs after a job on a missing pool waits with
// it, and so does what was on a pool Packrat didn't manage there.
func TestReviewWaitsTogether(t *testing.T) {
	b, h := setup(t)
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(b.Store.Dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("pools.toml", "[[pool]]\nid = \"zfs-tank\"\nname = \"tank\"\nengine = \"zfs\"\n") // vault ran there unmanaged
	write("backups.toml", `[[restic_repo]]
name = "near"
[restic_repo.repo]
kind = "local"
path = "/vault/restic"
[[restic]]
name = "photos"
sources = ["/tank/photos"]
repository = "near"
enabled = true
[[replication]]
name = "copy"
datasets = ["tank/photos"]
enabled = true
[replication.target]
kind = "local"
dataset = "vault/copy"
[settings]
repositories = ["near"]
time = "03:10"
`)
	r := review(t, b, h, Choices{})
	if it := item(t, r, GroupPools, "vault"); it.State != Missing || !strings.Contains(it.Why, "didn't manage it") {
		t.Errorf("vault: %+v", it)
	}
	for _, n := range []string{"near", "photos", "copy", settingsItem} {
		if it := item(t, r, GroupJobs, n); it.State != Waits || it.Pool != "vault" {
			t.Errorf("%s: %+v", n, it)
		}
	}
}

// A pool that didn't come up: its shares' folders must not be made on the
// system disk, where they'd be in the pool's way.
func TestReviewPoolNotImported(t *testing.T) {
	b, h := setup(t)
	h.Ran = true
	r := review(t, b, h, Choices{})
	wantStates(t, r, map[string]string{"pools/tank": Missing, "shares/photos": Waits, "shares/media": Waits, "jobs/daily": Waits})
	h.Pools[0].Imported = true
	r = review(t, b, h, Choices{})
	wantStates(t, r, map[string]string{"pools/tank": Restored, "shares/photos": Restored})
}
