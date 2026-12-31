package restic

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/syncs"
	"packrat/internal/sys"
)

func borgRepo(kind string) config.ResticRepo {
	r := config.ResticRepo{Name: "attic", Repo: config.Repo{Program: "borg", Kind: "local", Path: "/mnt/disk/borg"}}
	if kind == "ssh" {
		r.Repo = config.Repo{Program: "borg", Kind: "ssh", User: "backup", Host: "borg.example.com", Port: 22, Path: "./nas"}
	}
	return r
}

const (
	borgList = "borg --log-json --bypass-lock list --json --format " + sys.BorgListFormat + " /mnt/disk/borg"
	borgMsg  = `{"type": "log_message", "time": 1.5, "message": "%M", "levelname": "ERROR", "name": "borg.archiver", "msgid": "%I"}`
)

func borgErr(id, msg string) string { return strings.NewReplacer("%I", id, "%M", msg).Replace(borgMsg) }

func borgSetup(t *testing.T) (*Manager, *sys.Fake) {
	m, f := setup(t)
	f.Commands["borg --version"] = "borg-version.txt"
	f.Commands[borgList] = "borg-list.json"
	f.Commands[findmnt("/mnt/disk")] = "mount-disk.json"
	f.Commands[findmnt("/mnt/disk/borg")] = "mount-disk.json"
	return m, f
}

func addRepo(t *testing.T, m *Manager, q RepoRequest) *RepoResult {
	t.Helper()
	pl, err := m.PlanRepo(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	res, err := m.ApplyRepo(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// A Borg repository that isn't there is made, with a password shown once;
// the settings Borg reads are written with it.
func TestBorgCreate(t *testing.T) {
	m, f := borgSetup(t)
	f.Exit[borgList] = 13
	f.Stderr = map[string]string{borgList: borgErr("Repository.DoesNotExist", "Repository /mnt/disk/borg does not exist.")}
	initc := "borg --log-json --lock-wait 600 init -e repokey-blake2 --make-parent-dirs /mnt/disk/borg"
	f.Commands[initc] = ""
	res := addRepo(t, m, RepoRequest{Action: "create", ResticRepo: borgRepo("")})
	if !res.OK || res.Repository != "created" || res.Password == "" {
		t.Fatalf("%+v", res)
	}
	if res.Plan.Pkr != "pkr borg repo add attic --repo /mnt/disk/borg" {
		t.Error(res.Plan.Pkr)
	}
	if f.Written["/etc/packrat/secrets/borg-attic.password"] != res.Password+"\n" || f.Written["/etc/packrat/secrets/borg-attic.env"] != sys.BorgEnv("attic") {
		t.Error("secrets not written")
	}
	if f.EnvFiles[initc] != "/etc/packrat/secrets/borg-attic.env" {
		t.Error("init ran without its settings")
	}
}

// An empty folder gets a repository; one that holds something else is left
// alone, and so is either when only an existing repository will do. Over
// SSH, Borg names the same errors without "Repository." (#462).
func TestBorgFolder(t *testing.T) {
	for _, c := range []struct{ kind, prefix, arg string }{{"", "Repository.", "/mnt/disk/borg"}, {"ssh", "", "ssh://backup@borg.example.com:22/./nas"}} {
		list := strings.Replace(borgList, "/mnt/disk/borg", c.arg, 1)
		initc := "borg --log-json --lock-wait 600 init -e repokey-blake2 --make-parent-dirs " + c.arg
		add := func(existing bool, initErr string) (*RepoResult, *sys.Fake) {
			t.Helper()
			m, f := borgSetup(t)
			m.SSH = fakeSSH{}
			q := RepoRequest{Action: "create", ResticRepo: borgRepo(c.kind), Existing: existing}
			if c.kind == "ssh" {
				q.TrustKey = "SHA256:x"
			}
			if existing {
				q.Password = "short"
			}
			f.Commands[list], f.Commands[initc] = "", ""
			f.Exit[list], f.Stderr = 15, map[string]string{list: borgErr(c.prefix+"InvalidRepository", "x is not a valid repository. Check repo config.")}
			if initErr != "" {
				f.Exit[initc], f.Stderr[initc] = 12, borgErr(c.prefix+initErr, "x")
			}
			return addRepo(t, m, q), f
		}
		if res, _ := add(false, ""); !res.OK || res.Repository != "created" || res.Password == "" {
			t.Errorf("%s: empty: %+v", c.arg, res)
		}
		if res, _ := add(false, "PathAlreadyExists"); res.OK || !strings.Contains(res.Error, "give an empty one") {
			t.Errorf("%s: holds something: %+v", c.arg, res)
		}
		if res, _ := add(false, "AlreadyExists"); res.OK || !strings.Contains(res.Error, "damaged") {
			t.Errorf("%s: no config: %+v", c.arg, res)
		}
		res, f := add(true, "")
		if res.OK || !strings.Contains(res.Error, "no Borg repository in that folder") {
			t.Errorf("%s: existing: %+v", c.arg, res)
		}
		for _, call := range f.Calls {
			if strings.Contains(call, " init ") {
				t.Error("made a repository:", call)
			}
		}
	}
}

// existing: a mistyped address or password never makes a repository.
func TestBorgExisting(t *testing.T) {
	m, f := borgSetup(t)
	q := RepoRequest{Action: "create", ResticRepo: borgRepo(""), Existing: true}
	if _, err := m.PlanRepo(context.Background(), q); err == nil || !strings.Contains(err.Error(), "give the password") {
		t.Error(err)
	}
	q.Password = "short" // it has the password it has
	for _, c := range []struct {
		exit     int
		id, want string
	}{{13, "Repository.DoesNotExist", "doesn't exist"}, {52, "PassphraseWrong", "wrong repository password"}} {
		f.Exit[borgList], f.Stderr = c.exit, map[string]string{borgList: borgErr(c.id, "x")}
		if res := addRepo(t, m, q); res.OK || !strings.Contains(res.Error, c.want) {
			t.Errorf("%d: %+v", c.exit, res)
		}
	}
	for _, c := range f.Calls {
		if strings.Contains(c, " init ") {
			t.Error("made a repository:", c)
		}
	}
	delete(f.Exit, borgList)
	if res := addRepo(t, m, q); !res.OK || res.Repository != "existing" || res.Password != "" {
		t.Errorf("%+v", res)
	}
}

type fakeSSH struct{ a syncs.Access }

func (s fakeSSH) SSHAccess(_ context.Context, _ string, _ int, _, trust string) (*syncs.Access, error) {
	a := s.a
	a.Trusted = trust != ""
	return &a, nil
}
func (fakeSSH) PublicKey() string { return "ssh-ed25519 AAAA packrat-sync" }

// A password made for a first try that couldn't log in is shown when a later
// one makes the repository.
func TestBorgSSH(t *testing.T) {
	m, f := borgSetup(t)
	m.SSH = fakeSSH{}
	q := RepoRequest{Action: "create", ResticRepo: borgRepo("ssh")}
	if res := addRepo(t, m, q); res.OK || !strings.Contains(res.Error, "doesn't know borg.example.com") || len(f.Written) != 0 {
		t.Errorf("untrusted: %+v", res)
	}
	q.TrustKey = "SHA256:x"
	list := strings.Replace(borgList, "/mnt/disk/borg", "ssh://backup@borg.example.com:22/./nas", 1)
	f.Commands[list], f.Exit[list] = "", 80
	f.Stderr = map[string]string{list: borgErr("", "Remote: backup@borg.example.com: Permission denied (publickey).") + "\n" + borgErr("ConnectionClosedWithHint", "Connection closed by remote host.")}
	res := addRepo(t, m, q)
	if res.OK || !strings.Contains(res.Error, "refused Packrat's SSH key") || !strings.Contains(res.Error, "ssh-ed25519 AAAA") {
		t.Fatalf("%+v", res)
	}
	made := strings.TrimSpace(f.Written["/etc/packrat/secrets/borg-attic.password"])
	f.Exit[list], f.Stderr = 13, map[string]string{list: borgErr("Repository.DoesNotExist", "x")}
	f.Commands["borg --log-json --lock-wait 600 init -e repokey-blake2 --make-parent-dirs ssh://backup@borg.example.com:22/./nas"] = ""
	if res = addRepo(t, m, q); !res.OK || made == "" || res.Password != made {
		t.Errorf("%+v, made %q", res, made)
	}
}

func TestBorgRules(t *testing.T) {
	m, _ := borgSetup(t)
	m.SSH = fakeSSH{}
	b2repo := b2Repo()
	withRepos(t, m, []config.ResticRepo{borgRepo(""), b2repo}, b2())
	bad := func(what string, q RepoRequest) {
		t.Helper()
		if _, err := m.PlanRepo(context.Background(), q); err == nil {
			t.Error("allowed:", what)
		}
	}
	r := b2repo
	r.Name, r.Repo.Program = "x", "borg"
	bad("Borg on B2", RepoRequest{Action: "create", ResticRepo: r})
	r = borgRepo("ssh")
	r.Name, r.Repo.Program = "x", ""
	bad("restic over SSH", RepoRequest{Action: "create", ResticRepo: r})
	r = borgRepo("")
	r.Repo.Program = ""
	bad("another program", RepoRequest{Action: "set", ResticRepo: r})
	r = borgRepo("ssh")
	r.Name, r.Repo.Host = "x", "-oProxyCommand=x"
	bad("an option as a host", RepoRequest{Action: "create", ResticRepo: r})
	p := b2()
	p.Repository = "attic"
	if _, err := m.Plan(context.Background(), Request{Action: "set", ResticPlan: p}); err == nil || !strings.Contains(err.Error(), "make a new plan") {
		t.Error(err)
	}
	if _, err := m.PlanCopy(context.Background(), CopyRequest{Action: "create", ResticCopy: config.ResticCopy{Name: "c", From: "offsite", To: "attic", Every: "after"}}); err == nil {
		t.Error("a copy to a Borg repository")
	}
}

// Commands of a plan, and what an append-only one leaves out.
func TestBorgSteps(t *testing.T) {
	m, _ := borgSetup(t)
	p := b2()
	p.Name, p.Repository, p.Repo, p.Excludes = "docs", "attic", borgRepo("").Repo, []string{"*.tmp", "/tank/docs/cache/"}
	withRepos(t, m, []config.ResticRepo{borgRepo("")}, p)
	want := map[string]string{
		"backup": "borg --log-json --lock-wait 600 create --json --exclude-caches --keep-exclude-tags --compression=auto,zstd --exclude=sh:**/*.tmp --exclude=sh:tank/docs/cache /mnt/disk/borg::packrat-docs.vault-01.{now:%Y%m%d-%H%M%S} /NASPool/photos /mnt/media/music",
		"prune":  "borg --log-json --lock-wait 600 compact /mnt/disk/borg",
	}
	for step, w := range want {
		of := map[bool]string{true: "docs", false: "attic"}[step == "backup"]
		c, env, err := m.Step(of, step)
		if err != nil || strings.Join(c, " ") != w || env != "/etc/packrat/secrets/borg-attic.env" {
			t.Errorf("%s: %q %q %v", step, c, env, err)
		}
	}
	c, _, _ := m.Step("docs", "forget")
	if l := strings.Join(c, " "); !strings.Contains(l, "prune --list --glob-archives packrat-docs.vault-01.[0-9]") || !strings.HasSuffix(l, "/mnt/disk/borg") {
		t.Error(l)
	}
	for _, x := range [][2]string{{"docs", "backup"}, {"docs", "forget"}, {"attic", "prune"}, {"attic", "check"}, {"attic", "fullcheck"}} {
		step := x[1]
		c, _, err := m.Step(x[0], step)
		if err != nil || !sys.BorgJob(c[1:]) {
			t.Errorf("%s isn't an allowed job: %q %v", step, c, err)
		}
	}
	if c, _, err := m.Step("attic", "unlock"); c != nil || err != nil {
		t.Error("unlock:", c, err)
	}
	if m.RepoProgram("attic") != "borg" {
		t.Error("program")
	}
}

func TestBorgPoints(t *testing.T) {
	m, f := borgSetup(t)
	ctx := context.Background()
	withRepos(t, m, []config.ResticRepo{borgRepo("")})
	l, err := m.RepoSnapshots(ctx, "attic", true)
	if err != nil || len(l) != 3 { // not the checkpoint
		t.Fatal(l, err)
	}
	if s := l[0]; s.ID != "b7673c15" || s.Plan != "docs" || s.Host != "vault-01" || !slices.Equal(s.Paths, []string{"/tank/docs", "/tank/photos"}) {
		t.Errorf("%+v", s)
	}
	if s := l[2]; s.Plan != "" || s.Host != "old-nas" || !slices.Equal(s.Paths, []string{"/home/alex"}) {
		t.Errorf("another Borg client's: %+v", s)
	}
	if len(l[1].Paths) != 0 {
		t.Errorf("%+v", l[1])
	}
	const at = "/mnt/disk/borg::packrat-docs.vault-01.20261229-182657"
	f.Commands["borg --log-json --bypass-lock list --json-lines "+at+" re:^tank/docs/[^/]+$"] = "borg-items.json"
	nodes, err := m.Ls(ctx, "attic", "b7673c15", "/tank/docs")
	if err != nil || len(nodes) != 3 || nodes[0].Path != "/tank/docs/sub" || nodes[1].Type != "file" || nodes[1].Size != 6 || nodes[2].Type != "symlink" {
		t.Errorf("%+v %v", nodes, err)
	}
	// a container's files: their user has a number, and no name
	f.Commands["borg --log-json --bypass-lock list --json-lines "+at+" re:^tank/docs/db/[^/]+$"] = "borg-items-numbers.json"
	if nodes, err = m.Ls(ctx, "attic", "b7673c15", "/tank/docs/db"); err != nil || len(nodes) != 2 || nodes[0].Name != "base" || nodes[0].User != "" || nodes[0].UID != 70 || nodes[1].Group != "root" {
		t.Errorf("%+v %v", nodes, err)
	}
	// nothing in the list is left out without a word
	f.Commands["borg --log-json --bypass-lock list --json-lines "+at+" re:^tank/docs/odd/[^/]+$"] = "borg-items-odd.json"
	if nodes, err = m.Ls(ctx, "attic", "b7673c15", "/tank/docs/odd"); err == nil {
		t.Errorf("%+v", nodes)
	}
	// above the folders it was given
	f.Commands["borg --log-json --bypass-lock list --json-lines "+at+" re:^tank/[^/]+$"] = ""
	if nodes, err = m.Ls(ctx, "attic", "b7673c15", "/tank"); err != nil || len(nodes) != 2 || nodes[0].Path != "/tank/docs" || !nodes[0].Dir {
		t.Errorf("%+v %v", nodes, err)
	}
	c, env, err := m.RestoreStep("attic", "b7673c15", "/tank/.packrat-restore/job-1", []string{"/tank/docs/sub/b [1].txt"})
	if err != nil || env != "/etc/packrat/secrets/borg-attic.env" || strings.Join(c, " ") != "borg --log-json --lock-wait 600 extract "+at+" pp:tank/docs/sub/b [1].txt" {
		t.Errorf("%q %q %v", c, env, err)
	}
	if _, _, err := m.RestoreStep("attic", "deadbeef", "/tank/.packrat-restore/job-1", []string{"/tank/docs"}); err == nil {
		t.Error("an archive that isn't there")
	}
}

func TestBorgPaths(t *testing.T) {
	for _, c := range []struct{ cmd, want string }{
		{"borg create --stats /r::a /home /etc", "/home /etc"},
		{"borg create /r::a /home --exclude /home/x /etc/", "/home /etc"},
		{"borg create /r::a home/alex", ""},
		{"borg delete /r::a /x", ""},
	} {
		if got := strings.Join(borgPaths(strings.Fields(c.cmd)), " "); got != c.want {
			t.Errorf("%s: %q", c.cmd, got)
		}
	}
}

func TestTarToZip(t *testing.T) {
	var in, out bytes.Buffer
	tw := tar.NewWriter(&in)
	for _, h := range []tar.Header{{Name: "sub", Typeflag: tar.TypeDir, Mode: 0o755}, {Name: "sub/a.txt", Typeflag: tar.TypeReg, Size: 5, Mode: 0o640},
		{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "sub/a.txt"}, {Name: "../../etc/x", Typeflag: tar.TypeReg}, {Name: "dev", Typeflag: tar.TypeChar}, {Name: "sub/b.txt", Typeflag: tar.TypeLink, Linkname: "sub/a.txt"}} {
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			tw.Write([]byte("hello")) //nolint:errcheck
		}
	}
	tw.Close()
	if err := tarToZip(&in, &out, func(name string, w io.Writer) error {
		_, err := io.WriteString(w, "again "+name)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if !slices.Equal(names, []string{"sub/", "sub/a.txt", "l", "etc/x", "sub/b.txt"}) {
		t.Error(names)
	}
	r, _ := zr.File[4].Open()
	if b, _ := io.ReadAll(r); string(b) != "again sub/a.txt" {
		t.Errorf("a hard link: %q", b)
	}
	r, _ = zr.File[1].Open()
	if b, _ := io.ReadAll(r); string(b) != "hello" {
		t.Errorf("%q", b)
	}
}

func TestParseSSHRepo(t *testing.T) {
	for in, want := range map[string]string{
		"ssh://backup@borg.example.com:2222/./nas": "ssh://backup@borg.example.com:2222/./nas",
		"ssh://backup@borg.example.com/~/nas":      "ssh://backup@borg.example.com:22/~/nas",
		"ssh://backup@borg.example.com/srv/borg":   "ssh://backup@borg.example.com:22/srv/borg",
		"ssh://borg.example.com/x":                 "",
		"ssh://backup@borg.example.com:x/x":        "",
		"ssh://backup@borg.example.com":            "",
	} {
		r, err := ParseRepo(in)
		if got := ""; err == nil {
			if got = RepoArg(r); got != want {
				t.Errorf("%s: %q", in, got)
			}
		} else if want != "" {
			t.Errorf("%s: %v", in, err)
		}
	}
}

// A further name of a file (a hard link) is empty in Borg's list, and when
// it's extracted to stdout: its size and what's in it come from the first.
func TestBorgHardLink(t *testing.T) {
	m, f := borgSetup(t)
	withRepos(t, m, []config.ResticRepo{borgRepo("")})
	const at = "/mnt/disk/borg::packrat-docs.vault-01.20261229-182657"
	const list = "borg --log-json --bypass-lock list --json-lines " + at
	f.Commands[list+" re:^tank/docs/[^/]+$"] = "borg-hard.json"
	f.Commands[list+" pf:tank/docs/hard"] = "borg-hard.json"
	f.Commands[list+" pf:tank/docs/sub/b [1].txt"] = "borg-first.json"
	f.Commands["borg --log-json --bypass-lock extract --stdout "+at+" pf:tank/docs/sub/b [1].txt"] = "borg-version.txt"
	nodes, err := m.Ls(context.Background(), "attic", "b7673c15", "/tank/docs")
	if err != nil || nodes[0].Size != 4 || nodes[0].Perms != "-rw-r--r--" {
		t.Errorf("%+v %v", nodes, err)
	}
	var out bytes.Buffer
	if err := m.Dump(context.Background(), "attic", "b7673c15", "/tank/docs/hard", false, &out); err != nil || out.String() != "borg 1.4.5\n" {
		t.Errorf("%q %v", out.String(), err)
	}
}

// stageFake is a borg extract that stops at a damaged file.
type stageFake struct {
	*sys.Fake
	bad  string
	runs int
}

func (s *stageFake) StreamIn(_ context.Context, _, _ string, _ io.Writer, _ string, args ...string) error {
	s.runs++
	if slices.Contains(args, "pf:"+s.bad) {
		return &sys.ExitError{Cmd: "borg", Code: 2, Stderr: borgErr("IntegrityError", "Data integrity error: Segment entry checksum mismatch [segment 2, offset 8]")}
	}
	return nil
}

func TestBorgTryRestore(t *testing.T) {
	var files []string
	for i := range 250 {
		files = append(files, fmt.Sprintf("/tank/f%d", i))
	}
	s := &stageFake{Fake: &sys.Fake{}, bad: "tank/f77"}
	bad, other, err := borgProgram{}.tryRestore(context.Background(), s, borgRepo(""), RepoSnapshot{Archive: "a"}, "/tank/.packrat-restore/job-1", files, func(string) {})
	if err == nil || !slices.Equal(bad, []string{"/tank/f77"}) || len(other) != 1 || s.runs > borgTries {
		t.Errorf("%q %q %v, %d runs", bad, other, err, s.runs)
	}
	s.bad = "nothing"
	if bad, _, err = (borgProgram{}).tryRestore(context.Background(), s, borgRepo(""), RepoSnapshot{Archive: "a"}, "/tank/.packrat-restore/job-1", files, func(string) {}); err != nil || len(bad) != 0 {
		t.Error(bad, err)
	}
}
