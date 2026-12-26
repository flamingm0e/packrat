package restic

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io/fs"
	"math/big"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

const pw = "/etc/packrat/secrets/restic-offsite.password"

func setup(t *testing.T) (*Manager, *sys.Fake) {
	f := &sys.Fake{Dir: "testdata", Exit: map[string]int{}, Commands: map[string]string{"restic version": "version.txt"},
		ModTimes: map[string]time.Time{"/NASPool/photos": {}, "/mnt/media/music": {}}, Files: map[string]string{}}
	for _, dir := range []string{"/NASPool/photos", "/mnt/media/music", "/NASPool/gdrive-copy"} {
		f.Commands[findmnt(dir)] = "mount-naspool.json"
	}
	m := &Manager{Host: f, Store: &config.Store{Dir: t.TempDir()}, Platform: platform.Info{Family: platform.FamilyEL},
		Now: func() time.Time { return time.Date(2026, 12, 5, 4, 0, 0, 0, time.UTC) }}
	m.Hostname = func() string { return "vault-01" }
	return m, f
}

func findmnt(dir string) string {
	return "findmnt -J -T " + dir + " -o TARGET,FSTYPE,UUID,SOURCE,FSROOT"
}

func b2() config.ResticPlan {
	return config.ResticPlan{Name: "offsite", Sources: []string{"/NASPool/photos", "/mnt/media/music"}, Every: "daily", Time: "03:30", Enabled: true,
		Repository: "offsite", Repo: config.Repo{Kind: "b2", Bucket: "packrat-vault01", Prefix: "nas"}, Keep: config.Keep{Daily: 7, Weekly: 4, Monthly: 24}}
}

// b2Repo is the repository b2() backs up to (Phase 13: set up on its own;
// named like the plan, as a plan moved from before Phase 13 is).
func b2Repo() config.ResticRepo {
	return config.ResticRepo{Name: "offsite", Repo: b2().Repo}
}

// withRepos saves repositories and plans as Packrat would have.
func withRepos(t *testing.T, m *Manager, repos []config.ResticRepo, plans ...config.ResticPlan) {
	t.Helper()
	if err := m.Store.SaveBackups(config.Backups{Repos: repos, Restic: plans}); err != nil {
		t.Fatal(err)
	}
}

func cmd(args ...string) string { return "restic " + strings.Join(args, " ") }

// A new B2 repository: the keys and a generated password are written
// root-only, the repository doesn't exist yet, so restic init creates it;
// then a plan picks it.
func TestCreateB2(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	q := RepoRequest{Action: "create", ResticRepo: b2Repo(), KeyID: "0012ab", Key: "K001secret"}
	pl, err := m.PlanRepo(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if pl.Pkr != "pkr restic repo add offsite --repo b2:packrat-vault01:nas --keys" {
		t.Errorf("pkr = %s", pl.Pkr)
	}
	pre := []string{"-r", "b2:packrat-vault01:nas", "--password-file", pw, "--cache-dir", sys.ResticCache}
	f.Commands[cmd(append(pre, "cat", "config")...)] = ""
	f.Exit[cmd(append(pre, "cat", "config")...)] = 10
	f.Commands[cmd(append(pre, "init")...)] = ""
	q.Revision = pl.Revision
	res, err := m.ApplyRepo(ctx, q)
	if err != nil || !res.OK || res.Repository != "created" || len(res.Password) < 30 {
		t.Fatalf("apply = %+v %v", res, err)
	}
	if f.Written[pw] != res.Password+"\n" || f.Written["/etc/packrat/secrets/restic-offsite.env"] != "B2_ACCOUNT_ID=0012ab\nB2_ACCOUNT_KEY=K001secret\n" {
		t.Errorf("secrets = %q", f.Written)
	}
	if f.EnvFiles[cmd(append(pre, "init")...)] != "/etc/packrat/secrets/restic-offsite.env" {
		t.Error("restic init must get the keys from the env file")
	}
	for _, l := range res.Log {
		if strings.Contains(l, "K001secret") || strings.Contains(l, res.Password) {
			t.Errorf("a secret reached the log: %s", l)
		}
	}
	// a plan picks it: no secrets, nothing to connect
	pq := Request{Action: "create", ResticPlan: b2()}
	ppl, err := m.Plan(ctx, pq)
	if err != nil {
		t.Fatal(err)
	}
	if ppl.Pkr != "pkr restic create offsite --sources /NASPool/photos,/mnt/media/music --repository offsite --every daily --at 03:30 --keep daily=7,weekly=4,monthly=24" {
		t.Errorf("plan pkr = %s", ppl.Pkr)
	}
	pq.Revision = ppl.Revision
	if pres, err := m.Apply(ctx, pq); err != nil || !pres.OK {
		t.Fatalf("plan apply = %+v %v", pres, err)
	}
	// the job's steps are commands the allowlist takes
	for _, step := range []string{"backup", "forget", "prune", "check"} {
		c, env, err := m.Step("offsite", step)
		if err != nil || env != "/etc/packrat/secrets/restic-offsite.env" {
			t.Fatal(err)
		}
		if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgsEnv(sys.JobUnit(1, step), "Packrat job 1: "+step+" · offsite", env, c)); err != nil {
			t.Errorf("%s: %v (%q)", step, err, c)
		}
	}
	c, _, _ := m.Step("offsite", "forget")
	if !slices.Equal(c[len(c)-6:], []string{"--keep-daily", "7", "--keep-weekly", "4", "--keep-monthly", "24"}) {
		t.Errorf("forget (never --prune) = %q", c)
	}
	// only this NAS's snapshots, and the backup says it's this NAS (#406)
	b, _, _ := m.Step("offsite", "backup")
	for _, c := range [][]string{b, c} {
		if !strings.Contains(strings.Join(c, " "), " --tag packrat-offsite --host vault-01 --") {
			t.Errorf("without this NAS's name: %q", c)
		}
	}
}

// An existing repository with the given password is used as it is; a
// wrong password saves nothing.
func TestExistingRepository(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	r := config.ResticRepo{Name: "offsite", Repo: config.Repo{Kind: "local", Path: "/NASPool/backups/restic"}}
	c := cmd("-r", "/NASPool/backups/restic", "--password-file", pw, "--cache-dir", sys.ResticCache, "cat", "config")
	f.Commands[c] = ""
	f.Exit[c] = 12
	q := RepoRequest{Action: "create", ResticRepo: r, Password: "an old password"}
	pl, _ := m.PlanRepo(ctx, q)
	if len(pl.Warnings) == 0 {
		t.Error("a repository on the NAS itself warns")
	}
	q.Revision = pl.Revision
	res, _ := m.ApplyRepo(ctx, q)
	if res.OK || !strings.Contains(res.Error, "wrong repository password") {
		t.Errorf("wrong password = %+v", res)
	}
	if cfg, _ := m.Store.Backups(); len(cfg.Repos) != 0 {
		t.Error("nothing is saved")
	}
	f.Exit[c] = 0
	res, _ = m.ApplyRepo(ctx, q)
	if !res.OK || res.Repository != "existing" || res.Password != "" {
		t.Errorf("existing = %+v", res)
	}
}

func TestValidationAndOverview(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	inside := config.ResticRepo{Name: "inside", Repo: config.Repo{Kind: "local", Path: "/NASPool/photos/restic"}}
	withRepos(t, m, []config.ResticRepo{b2Repo(), inside})
	for _, mod := range []func(*config.ResticPlan){
		func(p *config.ResticPlan) { p.Name = "Off site" },
		func(p *config.ResticPlan) { p.Sources = []string{"/etc"} },
		func(p *config.ResticPlan) { p.Sources = []string{"/NASPool/nope"} },
		func(p *config.ResticPlan) { p.Repository = "inside" }, // a repository inside a source
		func(p *config.ResticPlan) { p.Repository = "nope" },   // no such repository
		func(p *config.ResticPlan) { p.Repository = "" },
		func(p *config.ResticPlan) { p.Keep = config.Keep{} },
		func(p *config.ResticPlan) { p.Every = "weekly" },
	} {
		p := b2()
		mod(&p)
		if _, err := m.Plan(ctx, Request{Action: "create", ResticPlan: p}); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", p, err)
		}
	}
	for _, mod := range []func(*config.ResticRepo){
		func(r *config.ResticRepo) { r.Name = "Off site" },
		func(r *config.ResticRepo) { r.Repo = config.Repo{Kind: "s3", Endpoint: "ftp://x", Bucket: "b"} },
		func(r *config.ResticRepo) { r.Repo.Bucket = "a b" },
	} {
		r := b2Repo()
		r.Name = "new"
		mod(&r)
		if _, err := m.PlanRepo(ctx, RepoRequest{Action: "create", ResticRepo: r, KeyID: "a", Key: "b"}); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", r, err)
		}
	}
	if _, err := m.PlanRepo(ctx, RepoRequest{Action: "create", ResticRepo: config.ResticRepo{Name: "new", Repo: b2().Repo}}); !errors.Is(err, ErrInput) {
		t.Error("a B2 repository needs keys")
	}
	withRepos(t, m, []config.ResticRepo{b2Repo()}, b2())
	f.Commands[cmd("-r", "b2:packrat-vault01:nas", "--password-file", pw, "--cache-dir", sys.ResticCache, "snapshots", "--json", "--tag", "packrat-offsite")] = "snapshots.json"
	ov, err := m.Read(ctx, false)
	if err != nil || !ov.Installed || ov.Version != "0.19.1" {
		t.Fatalf("overview = %+v %v", ov, err)
	}
	p := ov.Plans[0]
	if len(p.Snapshots) != 2 || p.Snapshots[0].ID != "9f8e7d6c" || p.Where != "Backblaze B2 · b2:packrat-vault01:nas" || p.KeepText != "7 daily · 4 weekly · 24 monthly" || p.Next == nil {
		t.Errorf("plan = %+v", p)
	}
	if len(ov.Repos) != 1 || !slices.Equal(ov.Repos[0].Plans, []string{"offsite"}) || ov.Repos[0].NextCheck == nil || ov.Repos[0].NextCheck.Weekday() != time.Sunday {
		t.Errorf("repos = %+v", ov.Repos)
	}
	// a used repository can't be removed
	if _, err := m.PlanRepo(ctx, RepoRequest{Action: "delete", ResticRepo: b2Repo()}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "used by the plans offsite") {
		t.Errorf("remove used: %v", err)
	}
	if r, err := ParseRepo("s3:https://s3.example.net:9000/bucket/nas/vault"); err != nil || r.Endpoint != "https://s3.example.net:9000" || r.Bucket != "bucket" || r.Prefix != "nas/vault" {
		t.Errorf("parse = %+v %v", r, err)
	}
}

// A mistyped password for an existing plan doesn't replace the working
// one, and a new plan with a deleted plan's name uses its kept password
// (#40). Keep counts above 10000 are refused (#68).
func TestPasswordIsNeverLost(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	pre := []string{"-r", "b2:packrat-vault01:nas", "--password-file", pw, "--cache-dir", sys.ResticCache}
	f.Commands[cmd(append(pre, "cat", "config")...)] = ""
	f.Written = map[string]string{}
	f.Written[pw] = "ORIGINAL\n"
	f.Written["/etc/packrat/secrets/restic-offsite.env"] = "B2_ACCOUNT_ID=1\nB2_ACCOUNT_KEY=2\n"
	q := RepoRequest{Action: "create", ResticRepo: b2Repo()}
	pl, err := m.PlanRepo(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	if res, err := m.ApplyRepo(ctx, q); err != nil || !res.OK || res.Password != "" || f.Written[pw] != "ORIGINAL\n" {
		t.Fatalf("create with a kept password = %+v %v %q", res, err, f.Written[pw])
	}
	f.Exit[cmd(append(pre, "cat", "config")...)] = 12
	q = RepoRequest{Action: "set", ResticRepo: b2Repo(), Password: "typo-password"}
	pl, err = m.PlanRepo(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	res, err := m.ApplyRepo(ctx, q)
	if err != nil || res.OK || f.Written[pw] != "ORIGINAL\n" || !strings.Contains(res.Error, "put back") {
		t.Errorf("wrong password = %+v %v %q", res, err, f.Written[pw])
	}
	p := b2()
	p.Keep.Daily = 20000
	if _, err := m.Plan(ctx, Request{Action: "create", ResticPlan: p}); !errors.Is(err, ErrInput) {
		t.Errorf("keep 20000: %v", err)
	}
}

// A new plan under a deleted plan's name that brings its own password
// keeps the old one aside (#98); new S3/B2 keys are tried before they
// replace the working ones (#101).
func TestKeptPasswordAndKeyCheck(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	pre := []string{"-r", "b2:packrat-vault01:nas", "--password-file", pw, "--cache-dir", sys.ResticCache}
	f.Commands[cmd(append(pre, "cat", "config")...)] = ""
	env := "/etc/packrat/secrets/restic-offsite.env"
	f.Written = map[string]string{pw: "ORIGINAL\n", env: "B2_ACCOUNT_ID=1\nB2_ACCOUNT_KEY=2\n"}
	f.ModTimes[pw] = time.Date(2026, 11, 2, 9, 15, 0, 0, time.UTC)
	q := RepoRequest{Action: "create", ResticRepo: b2Repo(), Password: "newpassword1"}
	pl, err := m.PlanRepo(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(pl.Notes, "\n"), "It is kept as "+pw+".kept-20261102-091500:") {
		t.Errorf("no note about the kept password: %q", pl.Notes)
	}
	q.Revision = pl.Revision
	if res, err := m.ApplyRepo(ctx, q); err != nil || !res.OK || f.Written[pw] != "newpassword1\n" {
		t.Fatalf("create = %+v %v", res, err)
	}
	kept := ""
	for k, v := range f.Written {
		if strings.HasPrefix(k, pw+".kept-") {
			kept = v
		}
	}
	if kept != "ORIGINAL\n" {
		t.Errorf("the earlier password wasn't kept: %q", f.Written)
	}

	// wrong keys: the repository can't be opened, the old keys go back
	f.Exit[cmd(append(pre, "cat", "config")...)] = 1
	q = RepoRequest{Action: "set", ResticRepo: b2Repo(), KeyID: "1", Key: "TYPO"}
	if pl, err = m.PlanRepo(ctx, q); err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	res, err := m.ApplyRepo(ctx, q)
	if err != nil || res.OK || strings.Contains(f.Written[env], "TYPO") {
		t.Errorf("mistyped keys = %+v %v env=%q", res, err, f.Written[env])
	}
	if !slices.Contains(f.Calls, cmd(append(pre, "cat", "config")...)) {
		t.Error("new keys were saved without opening the repository")
	}
}

// A plan's revision follows what its commands are made of (#145): a new
// repository changes it, a new schedule doesn't.
func TestRevision(t *testing.T) {
	m, _ := setup(t)
	save := func(p config.ResticPlan) string {
		withRepos(t, m, []config.ResticRepo{{Name: "offsite", Repo: p.Repo}}, p)
		return m.Revision("offsite")
	}
	p := b2()
	r1 := save(p)
	p.Time = "05:00"
	if r1 == "" || save(p) != r1 {
		t.Error("the schedule changed the revision")
	}
	p.Repo.Bucket = "other"
	if save(p) == r1 {
		t.Error("the repository didn't change the revision")
	}
	if m.Revision("nope") != "" {
		t.Error("a missing plan has a revision")
	}
}

// testCert is a self-signed certificate in PEM, like rest-server's.
func testCert(t *testing.T) string {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "backup.lan"}, DNSNames: []string{"backup.lan"},
		NotBefore: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func rest() config.ResticPlan {
	return config.ResticPlan{Name: "offsite", Sources: []string{"/NASPool/photos"}, Every: "daily", Time: "03:30", Enabled: true,
		Repository: "offsite", Repo: config.Repo{Kind: "rest", URL: "https://backup.lan:8000/nas", CACert: true, AppendOnly: true}, Keep: config.Keep{Daily: 7}}
}

func restRepo() config.ResticRepo { return config.ResticRepo{Name: "offsite", Repo: rest().Repo} }

// A REST server plan (owner, 2026-12-10): the login and the certificate's
// place go in the env file, the certificate beside it; an append-only
// server's runs back up and never forget.
func TestCreateRest(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	cert := testCert(t)
	q := RepoRequest{Action: "create", ResticRepo: restRepo(), KeyID: "nas", Key: "s3cret-pass", CACertPEM: cert}
	pl, err := m.PlanRepo(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if pl.Pkr != "pkr restic repo add offsite --repo rest:https://backup.lan:8000/nas/ --append-only --cacert server.crt" {
		t.Errorf("pkr = %s", pl.Pkr)
	}
	if len(pl.Warnings) != 0 || !strings.Contains(strings.Join(pl.Notes, " "), "append-only") {
		t.Errorf("notes = %q, warnings = %q", pl.Notes, pl.Warnings)
	}
	pre := []string{"-r", "rest:https://backup.lan:8000/nas/", "--password-file", pw, "--cache-dir", sys.ResticCache}
	f.Commands[cmd(append(pre, "cat", "config")...)] = ""
	f.Exit[cmd(append(pre, "cat", "config")...)] = 10
	f.Commands[cmd(append(pre, "init")...)] = ""
	q.Revision = pl.Revision
	res, err := m.ApplyRepo(ctx, q)
	if err != nil || !res.OK || res.Repository != "created" {
		t.Fatalf("apply = %+v %v", res, err)
	}
	env := "/etc/packrat/secrets/restic-offsite.env"
	if f.Written[env] != "# restic REST server settings, written by packratd\nRESTIC_REST_USERNAME=nas\nRESTIC_REST_PASSWORD=s3cret-pass\nRESTIC_CACERT=/etc/packrat/secrets/restic-offsite.cacert\n" ||
		f.Written["/etc/packrat/secrets/restic-offsite.cacert"] != cert {
		t.Errorf("secrets = %q", f.Written)
	}
	if f.EnvFiles[cmd(append(pre, "init")...)] != env {
		t.Error("restic init must get the login from the env file")
	}
	for _, l := range append(res.Log, pl.Commands...) {
		if strings.Contains(l, "s3cret-pass") {
			t.Errorf("the password reached the log: %s", l)
		}
	}
	// a plan on it keeps everything
	pq := Request{Action: "create", ResticPlan: rest()}
	ppl, err := m.Plan(ctx, pq)
	if err != nil {
		t.Fatal(err)
	}
	pq.Revision = ppl.Revision
	if pres, err := m.Apply(ctx, pq); err != nil || !pres.OK {
		t.Fatalf("plan = %+v %v", pres, err)
	}
	cfg, _ := m.Store.Backups()
	if r := cfg.Restic[0]; r.Repo.URL != "https://backup.lan:8000/nas/" || r.Keep != (config.Keep{}) || cfg.Repos[0].Repo.URL != "https://backup.lan:8000/nas/" {
		t.Errorf("saved = %+v", r)
	}
	if m.PruneDue("offsite") {
		t.Error("an append-only repository is never pruned")
	}
	if _, cmds, _ := m.Prepare("offsite", false); len(cmds) != 1 || !m.AppendOnly("offsite") {
		t.Errorf("an append-only plan's run = %q", cmds)
	}
	c, e, err := m.Step("offsite", "backup")
	if err != nil || sys.AllowedWrite("systemd-run", sys.JobUnitArgsEnv(sys.JobUnit(1, "backup"), "Packrat job 1: backup · offsite", e, c)) != nil {
		t.Errorf("backup step %q: %v", c, err)
	}
	// later: no new login or certificate keeps the saved ones; turning
	// the certificate off rewrites only the env file
	f.Files[env], f.Files["/etc/packrat/secrets/restic-offsite.cacert"] = f.Written[env], cert
	r := restRepo()
	r.Repo.CACert, r.Repo.AppendOnly = false, false
	pl, err = m.PlanRepo(ctx, RepoRequest{Action: "set", ResticRepo: r})
	if err != nil {
		t.Fatal(err)
	}
	if pl.secrets[env] != "# restic REST server settings, written by packratd\nRESTIC_REST_USERNAME=nas\nRESTIC_REST_PASSWORD=s3cret-pass\n" || len(pl.secrets) != 1 || !pl.connect {
		t.Errorf("set = %q (connect %v)", pl.secrets, pl.connect)
	}
}

func TestRestValidation(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	cert := testCert(t)
	for _, c := range []struct {
		mod func(*RepoRequest)
		why string
	}{
		{func(q *RepoRequest) { q.Repo.URL = "https://nas:pw@backup.lan:8000/nas/" }, "a login in the address"},
		{func(q *RepoRequest) { q.Repo.URL = "ftp://backup.lan/nas/" }, "not http(s)"},
		{func(q *RepoRequest) { q.Repo.URL = "backup.lan:8000" }, "no scheme"},
		{func(q *RepoRequest) { q.Repo.URL = "http://backup.lan:8000/" }, "a certificate for http://"},
		{func(q *RepoRequest) { q.CACertPEM = "" }, "no certificate saved or given"},
		{func(q *RepoRequest) { q.CACertPEM = "not a certificate" }, "not PEM"},
		{func(q *RepoRequest) { q.CACertPEM = "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n" }, "a private key"},
		{func(q *RepoRequest) { q.Key = "two words" }, "a space in the password"},
		{func(q *RepoRequest) { q.Key = "" }, "a user name without a password"},
	} {
		q := RepoRequest{Action: "create", ResticRepo: restRepo(), KeyID: "nas", Key: "pw-1234", CACertPEM: cert}
		c.mod(&q)
		if _, err := m.PlanRepo(ctx, q); !errors.Is(err, ErrInput) {
			t.Errorf("%s: %v", c.why, err)
		}
	}
	// a plan with nothing to keep, on a repository that allows deletes
	nodel := restRepo()
	nodel.Repo.AppendOnly = false
	withRepos(t, m, []config.ResticRepo{nodel})
	np := rest()
	np.Keep = config.Keep{}
	if _, err := m.Plan(ctx, Request{Action: "create", ResticPlan: np}); !errors.Is(err, ErrInput) {
		t.Errorf("nothing to keep: %v", err)
	}
	withRepos(t, m, nil)
	// no login and the system's certificates over plain http on the LAN: allowed, with a warning
	r := restRepo()
	r.Repo = config.Repo{Kind: "rest", URL: "http://192.168.122.1:8000/"}
	pl, err := m.PlanRepo(ctx, RepoRequest{Action: "create", ResticRepo: r})
	if err != nil || len(pl.Warnings) != 1 || pl.secrets["/etc/packrat/secrets/restic-offsite.env"] != "# restic REST server settings, written by packratd\n" {
		t.Errorf("plain = %+v %v", pl, err)
	}
	// moving a REST repository to S3 needs S3 keys, not the server's login
	withRepos(t, m, []config.ResticRepo{restRepo()})
	f.Files["/etc/packrat/secrets/restic-offsite.env"] = "RESTIC_REST_USERNAME=nas\nRESTIC_REST_PASSWORD=pw\n"
	r = restRepo()
	r.Repo = config.Repo{Kind: "s3", Endpoint: "https://s3.example.net", Bucket: "vault"}
	if _, err := m.PlanRepo(ctx, RepoRequest{Action: "set", ResticRepo: r}); !errors.Is(err, ErrInput) {
		t.Errorf("rest → s3 without keys: %v", err)
	}
	if r, err := ParseRepo("rest:https://backup.lan:8000/nas/"); err != nil || r.Kind != "rest" || r.URL != "https://backup.lan:8000/nas/" {
		t.Errorf("parse = %+v %v", r, err)
	}
}

// A REST server's refusals say what to fix, not "restic failed" (owner,
// 2026-12-10): a wrong login, and a self-signed certificate checked
// against the system's.
func TestRestErrors(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	p := rest()
	p.Repo.CACert = false
	c := cmd("-r", "rest:https://backup.lan:8000/nas/", "--password-file", pw, "--cache-dir", sys.ResticCache, "cat", "config")
	f.Commands[c] = ""
	f.Exit[c] = 1
	f.Stderr = map[string]string{c: "Stat(<config/>) failed: unexpected HTTP response (401): 401 Unauthorized\nFatal: unable to open config file: unexpected HTTP response (401): 401 Unauthorized\n"}
	q := RepoRequest{Action: "create", ResticRepo: config.ResticRepo{Name: p.Name, Repo: p.Repo}, KeyID: "nas", Key: "wrong"}
	pl, err := m.PlanRepo(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	if res, _ := m.ApplyRepo(ctx, q); res.OK || !strings.Contains(res.Error, "the server refused the login (401 Unauthorized)") {
		t.Errorf("wrong login = %+v", res)
	}
	f.Stderr[c] = `Stat(<config/>) returned error, retrying after 630ms: Head "https://:***@backup.lan:8000/nas/config": tls: failed to verify certificate: x509: certificate signed by unknown authority` + "\n"
	pl, _ = m.PlanRepo(ctx, q) // the failed try left its password: a new revision
	q.Revision = pl.Revision
	if res, err := m.ApplyRepo(ctx, q); err != nil || res.OK || !strings.Contains(res.Error, "self-signed?") {
		t.Errorf("self-signed = %+v", res)
	}
}

// A snapshot plan saved while a restic change waits on the repository
// stays: the restic change saves only the restic plans (#169). A restic
// plan changed meanwhile stops the change instead.
func TestApplyKeepsOtherPlans(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	p := config.ResticPlan{Name: "offsite", Sources: []string{"/NASPool/photos"}, Every: "manual", Enabled: true,
		Repo: config.Repo{Kind: "local", Path: "/NASPool/backups/restic"}, Keep: config.Keep{Daily: 7}}
	c := cmd("-r", "/NASPool/backups/restic", "--password-file", pw, "--cache-dir", sys.ResticCache, "cat", "config")
	f.Commands[c] = ""
	snap := config.SnapshotPlan{Name: "hourly", Datasets: []string{"NASPool/photos"}, Every: "hourly", Enabled: true, Keep: config.Keep{Hourly: 24}}
	f.OnRun = func(line string) {
		if line == c {
			m.Store.UpdateBackups(func(b *config.Backups) (bool, error) { //nolint:errcheck
				b.Snapshots = append(b.Snapshots, snap)
				return true, nil
			})
		}
	}
	q := RepoRequest{Action: "create", ResticRepo: config.ResticRepo{Name: p.Name, Repo: p.Repo}, Password: "an old password"}
	pl, _ := m.PlanRepo(ctx, q)
	q.Revision = pl.Revision
	if res, err := m.ApplyRepo(ctx, q); err != nil || !res.OK {
		t.Fatalf("apply = %+v %v", res, err)
	}
	cfg, _ := m.Store.Backups()
	if len(cfg.Repos) != 1 || len(cfg.Snapshots) != 1 || cfg.Snapshots[0].Name != "hourly" {
		t.Errorf("saved = %+v", cfg)
	}
	// a restic plan saved meanwhile (it may start using the repository):
	// nothing saved over it, and the password goes back
	q = RepoRequest{Action: "set", ResticRepo: config.ResticRepo{Name: p.Name, Repo: p.Repo}, Password: "a new password"}
	pl, _ = m.PlanRepo(ctx, q)
	q.Revision = pl.Revision
	f.OnRun = func(line string) {
		if line == c {
			m.Store.UpdateBackups(func(b *config.Backups) (bool, error) { //nolint:errcheck
				b.Restic = append(b.Restic, config.ResticPlan{Name: "other", Sources: []string{"/mnt/media/music"}, Every: "manual", Repository: "offsite", Keep: p.Keep})
				return true, nil
			})
		}
	}
	res, _ := m.ApplyRepo(ctx, q)
	cfg, _ = m.Store.Backups()
	if res.OK || !strings.Contains(res.Error, "review it again") || len(cfg.Restic) != 1 || f.Written[pw] != "an old password\n" {
		t.Errorf("changed meanwhile = %+v, saved %+v, password %q", res, cfg.Restic, f.Written[pw])
	}
}

// An edit that fails after writing some secrets puts the saved ones back,
// so the saved plan keeps its working credentials: a write that fails
// after another succeeded, and a failure saving backups.toml (#171).
func TestFailedEditRestoresSecrets(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	env := "/etc/packrat/secrets/restic-offsite.env"
	pre := []string{"-r", "b2:packrat-vault01:nas", "--password-file", pw, "--cache-dir", sys.ResticCache}
	c := cmd(append(pre, "cat", "config")...)
	f.Commands[c] = ""
	f.Written = map[string]string{pw: "ORIGINAL\n", env: "B2_ACCOUNT_ID=1\nB2_ACCOUNT_KEY=2\n"}
	q := RepoRequest{Action: "create", ResticRepo: b2Repo()}
	pl, _ := m.PlanRepo(ctx, q)
	q.Revision = pl.Revision
	if res, err := m.ApplyRepo(ctx, q); err != nil || !res.OK {
		t.Fatalf("create = %+v %v", res, err)
	}
	saved := map[string]string{pw: f.Written[pw], env: f.Written[env]}
	check := func(what string, res *RepoResult) {
		t.Helper()
		if res.OK || !strings.Contains(res.Error, "nothing was saved; the saved") {
			t.Errorf("%s: %+v", what, res)
		}
		for p, want := range saved {
			if f.Written[p] != want {
				t.Errorf("%s: %s = %q, want %q", what, p, f.Written[p], want)
			}
		}
		if cfg, _ := m.Store.Backups(); len(cfg.Repos) == 0 || cfg.Repos[0].Repo.Prefix != "nas" {
			t.Errorf("%s: saved repository = %+v", what, cfg.Repos)
		}
	}
	// new keys and password: the env file is written, then the password fails
	q = RepoRequest{Action: "set", ResticRepo: b2Repo(), Password: "a new password", KeyID: "9", Key: "new-key"}
	q.Repo.Prefix = "nas2"
	pl, _ = m.PlanRepo(ctx, q)
	q.Revision = pl.Revision
	f.WriteErr = map[string]error{pw: errors.New("disk full")}
	res, _ := m.ApplyRepo(ctx, q)
	check("second write fails", res)
	// both written, the repository opens, then saving backups.toml fails
	f.WriteErr = nil
	f.OnRun = func(line string) {
		if line == c {
			m.Store.UpdateBackups(func(b *config.Backups) (bool, error) { //nolint:errcheck
				b.Repos = append(b.Repos, config.ResticRepo{Name: "meanwhile", Repo: config.Repo{Kind: "local", Path: "/NASPool/other"}})
				return true, nil
			})
		}
	}
	res, _ = m.ApplyRepo(ctx, q)
	check("save fails", res)
}

// A saved REST login is sent only to the server it was given for: an
// edit on the same server keeps it, a move to another server (host,
// port or scheme) is refused before anything connects until the edit
// gives that server's login or No login (#170).
func TestRestLoginStaysWithItsServer(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	env := "/etc/packrat/secrets/restic-offsite.env"
	p := rest()
	p.Repo.CACert, p.Repo.URL = false, "https://backup.lan:8000/nas/" // as saved
	withRepos(t, m, []config.ResticRepo{{Name: p.Name, Repo: p.Repo}})
	saved := "# restic REST server settings, written by packratd\nRESTIC_REST_USERNAME=nas\nRESTIC_REST_PASSWORD=s3cret-pass\n"
	f.Written = map[string]string{env: saved, pw: "pw\n"}
	plan := func(url string, q RepoRequest) (*RepoPlan, error) {
		q.Action, q.ResticRepo = "set", config.ResticRepo{Name: p.Name, Repo: p.Repo}
		q.Repo.URL = url
		return m.PlanRepo(ctx, q)
	}
	// the same server: another repository path, the port written out
	for _, url := range []string{"https://backup.lan:8000/other/", "https://BACKUP.lan:8000/nas/"} {
		pl, err := plan(url, RepoRequest{})
		if err != nil {
			t.Errorf("%s: %v", url, err)
		} else if s, ok := pl.secrets[env]; ok && s != saved {
			t.Errorf("%s: env = %q", url, s)
		}
	}
	if _, err := plan("https://backup.lan/nas/", RepoRequest{}); err == nil {
		t.Error("https://backup.lan (port 443) is another server")
	}
	if pl, err := plan("https://backup.lan:443/nas/", RepoRequest{NoLogin: true}); err != nil || !strings.Contains(pl.secrets[env], "settings") || strings.Contains(pl.secrets[env], "USERNAME") {
		t.Errorf("default port written out: %+v %v", pl, err)
	}
	f.Calls = nil
	for _, url := range []string{"https://elsewhere.example:8000/nas/", "https://backup.lan:9000/nas/", "http://backup.lan:8000/nas/"} {
		_, err := plan(url, RepoRequest{})
		if !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "the saved login isn't sent to it") || !strings.Contains(err.Error(), "No login") {
			t.Errorf("%s: %v", url, err)
		}
		q := RepoRequest{Action: "set", ResticRepo: config.ResticRepo{Name: p.Name, Repo: p.Repo}}
		q.Repo.URL = url
		if res, err := m.ApplyRepo(ctx, q); err == nil || res != nil {
			t.Errorf("%s: applied %+v", url, res)
		}
	}
	if slices.ContainsFunc(f.Calls, func(c string) bool { return strings.HasPrefix(c, "restic -r") }) {
		t.Errorf("connected with the saved login: %q", f.Calls)
	}
	// that server's login, or no login
	if pl, err := plan("https://elsewhere.example:8000/nas/", RepoRequest{KeyID: "other", Key: "other-pass"}); err != nil || !strings.Contains(pl.secrets[env], "RESTIC_REST_USERNAME=other\n") {
		t.Errorf("new login: %+v %v", pl, err)
	}
	pl, err := plan("https://elsewhere.example:8000/nas/", RepoRequest{NoLogin: true})
	if err != nil || pl.secrets[env] != "# restic REST server settings, written by packratd\n" {
		t.Errorf("no login: %+v %v", pl, err)
	}
	if _, err := plan("https://elsewhere.example:8000/nas/", RepoRequest{NoLogin: true, KeyID: "a", Key: "b"}); !errors.Is(err, ErrInput) {
		t.Errorf("both: %v", err)
	}
	// an edit on the same server keeps the login and doesn't connect; No
	// login drops it and tries the server without one
	if pl, err := plan(p.Repo.URL, RepoRequest{}); err != nil || pl.connect || len(pl.secrets) != 0 {
		t.Errorf("same server: %+v %v", pl, err)
	}
	if pl, err := plan(p.Repo.URL, RepoRequest{NoLogin: true}); err != nil || strings.Contains(pl.secrets[env], "USERNAME") || !pl.connect {
		t.Errorf("no login, same server: %+v %v", pl, err)
	}
}

// A new plan doesn't take the REST login a deleted plan of its name left
// in its env file (#170).
func TestNewRestPlanIgnoresLeftLogin(t *testing.T) {
	m, f := setup(t)
	env := "/etc/packrat/secrets/restic-offsite.env"
	f.Written = map[string]string{env: "# restic REST server settings, written by packratd\nRESTIC_REST_USERNAME=old\nRESTIC_REST_PASSWORD=old-pass\n"}
	p := rest()
	p.Repo.CACert = false
	pl, err := m.PlanRepo(context.Background(), RepoRequest{Action: "create", ResticRepo: config.ResticRepo{Name: p.Name, Repo: p.Repo}})
	if err != nil || strings.Contains(pl.secrets[env], "USERNAME") {
		t.Errorf("create = %+v %v", pl, err)
	}
}

// A plan that runs after an rclone job (#215): only a copy or sync from a
// remote into a pool folder; the folder it copies into may not exist yet;
// a plan that doesn't back that folder up is warned; no timer of its own.
func TestRunsAfterRcloneJob(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	if err := m.Store.SaveSyncs(config.Syncs{Rclone: []config.RcloneJob{
		{Name: "gdrive-copy", Mode: "copy", From: "gdrive:", To: "/NASPool/gdrive-copy", Every: "daily", Time: "02:30", Enabled: true},
		{Name: "two-way", Mode: "bisync", From: "gdrive:", To: "/NASPool/two-way", Every: "daily", Time: "02:30", Enabled: true},
		{Name: "push", Mode: "copy", From: "/NASPool/photos", To: "gdrive:photos", Every: "daily", Time: "02:30", Enabled: true},
	}}); err != nil {
		t.Fatal(err)
	}
	withRepos(t, m, []config.ResticRepo{b2Repo()})
	p := b2()
	p.Name, p.Sources, p.Every, p.Time, p.After = "gdrive", []string{"/NASPool/gdrive-copy"}, "after", "", "gdrive-copy"
	q := Request{Action: "create", ResticPlan: p}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if pl.Pkr != "pkr restic create gdrive --sources /NASPool/gdrive-copy --repository offsite --after gdrive-copy --keep daily=7,weekly=4,monthly=24" {
		t.Errorf("pkr = %s", pl.Pkr)
	}
	notes := strings.Join(pl.Notes, "\n")
	if !strings.Contains(notes, "After gdrive-copy: backs up /NASPool/gdrive-copy") || !strings.Contains(notes, "Runs each time gdrive-copy finishes") ||
		!strings.Contains(notes, "/NASPool/gdrive-copy doesn't exist yet: gdrive-copy's first run makes it.") || len(pl.Warnings) != 0 {
		t.Errorf("notes = %q, warnings = %q", pl.Notes, pl.Warnings)
	}

	q.Revision = pl.Revision
	if res, err := m.Apply(ctx, q); err != nil || !res.OK {
		t.Fatalf("apply = %+v %v", res, err)
	}
	if got := m.Following("gdrive-copy"); !slices.Equal(got, []string{"gdrive"}) {
		t.Errorf("following = %v", got)
	}
	if d, err := m.Due(m.now().Add(-48*time.Hour), m.now()); err != nil || len(d) != 0 {
		t.Errorf("an after plan has no slots: %v", d)
	}
	ov, err := m.Read(ctx, false)
	if err != nil || ov.Plans[0].Schedule != "After gdrive-copy" || ov.Plans[0].Next != nil || ov.Plans[0].After != "gdrive-copy" {
		t.Errorf("overview = %+v %v", ov.Plans[0], err)
	}

	// another folder only: warned
	f.ModTimes["/NASPool/gdrive-copy"] = time.Time{}
	p.Sources = []string{"/NASPool/photos"}
	if pl, err := m.Plan(ctx, Request{Action: "set", ResticPlan: p}); err != nil || len(pl.Warnings) != 1 || !strings.Contains(pl.Warnings[0], "gdrive-copy copies into /NASPool/gdrive-copy, which this plan doesn't back up") {
		t.Errorf("warnings = %v %v", pl, err)
	}
	// a missing folder that isn't the job's is still refused
	p.Sources = []string{"/NASPool/nowhere"}
	if _, err := m.Plan(ctx, Request{Action: "set", ResticPlan: p}); err == nil || !strings.Contains(err.Error(), "/NASPool/nowhere doesn't exist") {
		t.Errorf("missing folder: %v", err)
	}
	p.Sources = []string{"/NASPool/gdrive-copy"}
	for after, want := range map[string]string{
		"":        "choose the rclone job the plan runs after",
		"nope":    "there is no rclone job nope",
		"two-way": "the plan can't run after two-way: it's a bisync",
		"push":    "the plan can't run after push: it doesn't copy from a remote into a folder on a pool",
	} {
		p.After = after
		if _, err := m.Plan(ctx, Request{Action: "set", ResticPlan: p}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), want) {
			t.Errorf("after %q: %v", after, err)
		}
	}
	// another schedule drops the job
	p.Every, p.Time, p.After = "daily", "03:30", "gdrive-copy"
	if pl, err := m.Plan(ctx, Request{Action: "set", ResticPlan: p}); err != nil || strings.Contains(pl.Pkr, "--after") || pl.plan.After != "" {
		t.Errorf("daily = %+v %v", pl, err)
	}
	// a disabled plan doesn't follow
	if err := m.Store.UpdateBackups(func(b *config.Backups) (bool, error) { b.Restic[0].Enabled = false; return true, nil }); err != nil {
		t.Fatal(err)
	}
	if got := m.Following("gdrive-copy"); len(got) != 0 {
		t.Errorf("disabled plan follows: %v", got)
	}
}

// A saved secret that can't be read is never replaced: with no copy to
// put back, a failed change would leave the plan with the wrong
// password. Apply stops before writing anything, and a new plan never
// takes an unreadable password for a missing one (#322).
func TestUnreadableSecretIsNeverReplaced(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	env := "/etc/packrat/secrets/restic-offsite.env"
	pre := []string{"-r", "b2:packrat-vault01:nas", "--password-file", pw, "--cache-dir", sys.ResticCache}
	c := cmd(append(pre, "cat", "config")...)
	f.Commands[c] = ""
	f.Written = map[string]string{pw: "ORIGINAL\n", env: "B2_ACCOUNT_ID=1\nB2_ACCOUNT_KEY=2\n"}
	q := RepoRequest{Action: "create", ResticRepo: b2Repo()}
	pl, _ := m.PlanRepo(ctx, q)
	q.Revision = pl.Revision
	if res, err := m.ApplyRepo(ctx, q); err != nil || !res.OK {
		t.Fatalf("create = %+v %v", res, err)
	}
	writes := func() int {
		n := 0
		for _, l := range f.Calls {
			if strings.HasPrefix(l, "write ") {
				n++
			}
		}
		return n
	}
	opens := func() int {
		return len(slices.DeleteFunc(slices.Clone(f.Calls), func(l string) bool { return l != c }))
	}
	before, opened := writes(), opens()
	// the password can't be read but could be replaced; the repository
	// refuses the new one
	f.ReadErr = map[string]error{pw: fs.ErrPermission}
	f.Exit[c] = 12
	q = RepoRequest{Action: "set", ResticRepo: b2Repo(), Password: "a new password", KeyID: "9", Key: "new-key"}
	pl, err := m.PlanRepo(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	res, err := m.ApplyRepo(ctx, q)
	if err != nil || res.OK || !strings.Contains(res.Error, "reading "+pw) || !strings.Contains(res.Error, "nothing was changed") {
		t.Errorf("unreadable password = %+v %v", res, err)
	}
	if f.Written[pw] != "ORIGINAL\n" || f.Written[env] != "B2_ACCOUNT_ID=1\nB2_ACCOUNT_KEY=2\n" || writes() != before {
		t.Errorf("secrets changed: %q, %d writes", f.Written, writes()-before)
	}
	if opens() != opened {
		t.Error("the repository was opened")
	}

	// a deleted repository's password that can't be read: a new one with
	// or without its own password is refused at review
	if err := m.Store.SaveBackups(config.Backups{}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []RepoRequest{{Action: "create", ResticRepo: b2Repo(), Password: "newpassword1"}, {Action: "create", ResticRepo: b2Repo()}} {
		if _, err := m.PlanRepo(ctx, q); err == nil || errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "reading the repository password in "+pw) {
			t.Errorf("create (password %q) with an unreadable kept password: %v", q.Password, err)
		}
	}
	if f.Written[pw] != "ORIGINAL\n" || writes() != before {
		t.Errorf("secrets changed: %q", f.Written)
	}
}

// Where a deleted plan's password is kept comes from when it was written,
// not from the clock: a review that takes a while still applies, a real
// change in between still makes it stale, and an earlier kept copy is
// never written over (#323).
func TestKeptPasswordNameIsStable(t *testing.T) {
	ctx := context.Background()
	start := func(t *testing.T) (*Manager, *sys.Fake, *time.Time) {
		m, f := setup(t)
		pre := []string{"-r", "b2:packrat-vault01:nas", "--password-file", pw, "--cache-dir", sys.ResticCache}
		f.Commands[cmd(append(pre, "cat", "config")...)] = ""
		f.Written = map[string]string{pw: "ORIGINAL\n", "/etc/packrat/secrets/restic-offsite.env": "B2_ACCOUNT_ID=1\nB2_ACCOUNT_KEY=2\n"}
		f.ModTimes[pw] = time.Date(2026, 11, 2, 9, 15, 0, 0, time.UTC)
		now := m.now()
		m.Now = func() time.Time { return now }
		return m, f, &now
	}
	kept := pw + ".kept-20261102-091500"
	q := RepoRequest{Action: "create", ResticRepo: b2Repo(), Password: "newpassword1"}

	t.Run("slow review", func(t *testing.T) {
		m, f, now := start(t)
		pl, err := m.PlanRepo(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		*now = now.Add(7 * time.Second)
		q := q
		q.Revision = pl.Revision
		res, err := m.ApplyRepo(ctx, q)
		if err != nil || !res.OK || f.Written[kept] != "ORIGINAL\n" || f.Written[pw] != "newpassword1\n" {
			t.Fatalf("apply after 7s = %+v %v %q", res, err, f.Written)
		}
	})

	t.Run("password changed", func(t *testing.T) {
		m, f, now := start(t)
		pl, err := m.PlanRepo(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		*now = now.Add(3 * time.Second)
		f.Written[pw] = "REPLACED\n"
		f.ModTimes[pw] = *now
		q := q
		q.Revision = pl.Revision
		if _, err := m.ApplyRepo(ctx, q); !errors.Is(err, ErrStale) {
			t.Fatalf("apply after the password changed: %v", err)
		}
		if f.Written[pw] != "REPLACED\n" {
			t.Errorf("password = %q", f.Written[pw])
		}
	})

	t.Run("name taken", func(t *testing.T) {
		m, f, _ := start(t)
		f.Written[kept] = "OLDER\n"
		pl, err := m.PlanRepo(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(pl.Notes, "\n"), "It is kept as "+kept+"-2:") {
			t.Errorf("notes = %q", pl.Notes)
		}
		// another copy appears where it would go: the plan is stale, and
		// nothing is written over
		f.Written[kept+"-2"] = "OTHER\n"
		q := q
		q.Revision = pl.Revision
		if _, err := m.ApplyRepo(ctx, q); !errors.Is(err, ErrStale) {
			t.Fatalf("apply after the name was taken: %v", err)
		}
		if pl, err = m.PlanRepo(ctx, q); err != nil {
			t.Fatal(err)
		}
		q.Revision = pl.Revision
		res, err := m.ApplyRepo(ctx, q)
		if err != nil || !res.OK || f.Written[kept] != "OLDER\n" || f.Written[kept+"-2"] != "OTHER\n" || f.Written[kept+"-3"] != "ORIGINAL\n" {
			t.Fatalf("apply = %+v %v %q", res, err, f.Written)
		}
	})

	t.Run("already kept", func(t *testing.T) {
		m, f, _ := start(t)
		f.Written[kept] = "ORIGINAL\n"
		pl, err := m.PlanRepo(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		if pl.aside != nil || !strings.Contains(strings.Join(pl.Notes, "\n"), "It is kept as "+kept+":") {
			t.Errorf("aside = %v, notes = %q", pl.aside, pl.Notes)
		}
		q := q
		q.Revision = pl.Revision
		if res, err := m.ApplyRepo(ctx, q); err != nil || !res.OK || f.Written[kept] != "ORIGINAL\n" || f.Written[pw] != "newpassword1\n" {
			t.Fatalf("apply = %+v %v", res, err)
		}
	})
}

// Phase 13: plans share a repository. It's pruned once a day, after the
// last plan that uses it (and at least every 26 hours), checked weekly on
// Sunday at 05:00 when an enabled plan uses it, and a check named after a
// plan checks the plan's repository. A repository no plan uses can be
// removed, and the note about the move can be dismissed.
func TestSharedRepository(t *testing.T) {
	m, _ := setup(t)
	ctx := context.Background()
	docs := b2()
	docs.Name, docs.Sources, docs.Time = "docs", []string{"/NASPool/photos"}, "04:30"
	withRepos(t, m, []config.ResticRepo{b2Repo(), {Name: "spare", Repo: config.Repo{Kind: "local", Path: "/mnt/media/restic"}}}, b2(), docs)
	pruned := m.now().Add(-21 * time.Hour) // yesterday, after the last plan
	m.LastPruned = func(string) (time.Time, bool) { return pruned, !pruned.IsZero() }
	// 04:00 on 5 Dec: docs runs at 04:30, later today
	if m.PruneDue("offsite") {
		t.Error("pruned before the day's last plan")
	}
	m.Now = func() time.Time { return time.Date(2026, 12, 5, 4, 30, 0, 0, time.UTC) }
	if !m.PruneDue("docs") {
		t.Error("the day's last plan doesn't prune")
	}
	if _, cmds, _ := m.Prepare("docs", false); len(cmds) != 3 || !strings.HasSuffix(cmds[1], " unlock") {
		t.Errorf("docs' run = %q (the prune is decided after forget)", cmds)
	}
	pruned = m.now().Add(-2 * time.Hour)
	if m.PruneDue("docs") {
		t.Error("pruned twice in a day")
	}
	pruned = m.now().Add(-27 * time.Hour)
	m.Now = func() time.Time { return time.Date(2026, 12, 5, 3, 30, 0, 0, time.UTC) }
	if !m.PruneDue("offsite") {
		t.Error("not pruned in 27 hours")
	}
	// checks: weekly, only repositories an enabled plan uses
	from := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC) // a Saturday
	d, err := m.DueChecks(from, from.Add(7*24*time.Hour))
	if err != nil || len(d) != 1 || d[0].Name != "offsite" || d[0].At != time.Date(2026, 12, 6, 5, 0, 0, 0, time.UTC) {
		t.Errorf("checks = %+v %v", d, err)
	}
	if title, cmds, err := m.Prepare("docs", true); err != nil || title != "Check repository · offsite" || len(cmds) != 2 || !strings.Contains(cmds[1], "restic-offsite.password") {
		t.Errorf("check by plan = %q %q %v", title, cmds, err)
	}
	if m.RepoName("docs") != "offsite" || m.RepoName("spare") != "spare" || m.Repository("spare") != "/mnt/media/restic" {
		t.Error("repository names")
	}
	// #373: a plan named like another repository: a job on the repository
	// spare reserves spare, not the plan spare's repository
	twin := b2()
	twin.Name = "spare"
	withRepos(t, m, []config.ResticRepo{b2Repo(), {Name: "spare", Repo: config.Repo{Kind: "local", Path: "/mnt/media/restic"}}}, b2(), docs, twin)
	if _, cmds, err := m.PrepareRepo("spare", "check"); err != nil || !strings.Contains(cmds[len(cmds)-1], "-r /mnt/media/restic ") {
		t.Errorf("check of spare = %q %v", cmds, err)
	}
	if m.RepoWhere("spare") != "/mnt/media/restic" || m.Repository("spare") != "b2:packrat-vault01:nas" || m.RepoWhere("docs") != "" {
		t.Errorf("spare is at %q (the plan's: %q)", m.RepoWhere("spare"), m.Repository("spare"))
	}
	withRepos(t, m, []config.ResticRepo{b2Repo(), {Name: "spare", Repo: config.Repo{Kind: "local", Path: "/mnt/media/restic"}}}, b2(), docs)
	// remove the unused one
	q := RepoRequest{Action: "delete", ResticRepo: config.ResticRepo{Name: "spare"}}
	pl, err := m.PlanRepo(ctx, q)
	if err != nil || pl.Pkr != "pkr restic repo remove spare" {
		t.Fatalf("remove = %+v %v", pl, err)
	}
	q.Revision = pl.Revision
	if res, err := m.ApplyRepo(ctx, q); err != nil || !res.OK {
		t.Fatalf("remove = %+v %v", res, err)
	}
	// the note
	if err := m.Store.UpdateBackups(func(b *config.Backups) (bool, error) { b.ResticNote = "moved"; return true, nil }); err != nil {
		t.Fatal(err)
	}
	if ov, _ := m.Read(ctx, false); ov.Note != "moved" || len(ov.Repos) != 1 {
		t.Errorf("overview = %+v", ov)
	}
	q = RepoRequest{Action: "dismiss"}
	pl, _ = m.PlanRepo(ctx, q)
	q.Revision = pl.Revision
	if res, err := m.ApplyRepo(ctx, q); err != nil || !res.OK {
		t.Fatalf("dismiss = %+v %v", res, err)
	}
	if cfg, _ := m.Store.Backups(); cfg.ResticNote != "" || len(cfg.Restic) != 2 {
		t.Errorf("after dismiss = %+v", cfg)
	}
}

// Phase 13: a repository's restore points (a plan's by its tag, another
// client's as Other), a folder in one compared with the NAS, a file's
// versions in one restic find, and a restore's review: its size, where it
// goes, the room there and the staging folder.
func TestRestorePoints(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	r := config.ResticRepo{Name: "b2-main", Repo: config.Repo{Kind: "b2", Bucket: "nas-restic", Prefix: "packrat"}}
	cloud := b2()
	cloud.Name, cloud.Repository, cloud.Repo, cloud.Sources = "cloud", "b2-main", r.Repo, []string{"/NASPool/photos", "/NASPool/family"}
	withRepos(t, m, []config.ResticRepo{r}, cloud)
	pre := []string{"-r", "b2:nas-restic:packrat", "--password-file", "/etc/packrat/secrets/restic-b2-main.password", "--cache-dir", sys.ResticCache}
	f.Commands[cmd(append(pre, "snapshots", "--json", "--no-lock")...)] = "repo-snapshots.json"
	f.Commands[cmd(append(pre, "ls", "--json", "--no-lock", "a41f9c02", "/NASPool/family/2024")...)] = "ls-docs.json"
	f.Commands[cmd(append(pre, "ls", "--json", "--no-lock", "--recursive", "a41f9c02", "/NASPool/family/2024/Christmas")...)] = "ls-docs-recursive.json"
	f.Commands[cmd(append(pre, "find", "--json", "--no-lock", "--snapshot", "a41f9c02", "--snapshot", "7be0d311", "/NASPool/family/2024/holiday-card.psd")...)] = "find-report.json"
	f.ModTimes["/NASPool/family/2024"] = time.Time{}
	f.ModTimes["/NASPool/restored"] = time.Time{}
	f.ModTimes["/NASPool/family/2024/holiday-card.psd"] = time.Date(2025, 1, 5, 0, 0, 0, 0, time.UTC)
	f.ModTimes["/NASPool/family/2024/scan-0412.pdf"] = time.Date(2024, 4, 12, 8, 0, 0, 0, time.UTC)

	snaps, err := m.RepoSnapshots(ctx, "b2-main", false)
	if err != nil || len(snaps) != 3 || snaps[0].Plan != "cloud" || snaps[0].Added != 39845888 || snaps[2].Plan != "" || snaps[2].Host != "laptop" {
		t.Fatalf("snapshots = %+v %v", snaps, err)
	}
	nodes, err := m.Ls(ctx, "b2-main", "a41f9c02", "/NASPool/family/2024/")
	if err != nil || len(nodes) != 3 {
		t.Fatalf("ls = %+v %v", nodes, err)
	}
	if !nodes[0].Dir || nodes[0].Name != "Christmas" || nodes[0].Now != "gone" || nodes[1].Name != "holiday-card.psd" || nodes[1].Now != "different" || nodes[2].Now != "same" || nodes[2].User != "sam" {
		t.Errorf("nodes = %+v", nodes)
	}
	if _, err := m.Ls(ctx, "b2-main", "not-an-id", "/NASPool"); !errors.Is(err, ErrInput) {
		t.Errorf("a bad ID: %v", err)
	}
	if _, err := m.Ls(ctx, "b2-main", "a41f9c02", "NASPool"); !errors.Is(err, ErrInput) {
		t.Errorf("a relative path: %v", err)
	}
	found, err := m.Find(ctx, "b2-main", "cloud", "/NASPool/family/2024/holiday-card.psd")
	if err != nil || len(found) != 2 || found[0].Snapshot != "a41f9c02" || found[1].Size != 80000000 || !found[0].Time.Equal(snaps[0].Time) {
		t.Errorf("find = %+v %v", found, err)
	}
	if ps := m.SharePlans("/NASPool/family/2024"); len(ps) != 1 || ps[0].Name != "cloud" {
		t.Errorf("share plans = %+v", ps)
	}
	if ps := m.SharePlans("/NASPool/other"); len(ps) != 0 {
		t.Errorf("not backed up: %+v", ps)
	}

	free := func(_ context.Context, dir string) (string, int64, error) { return "/NASPool", 10_000_000_000, nil }
	q := RestoreRequest{Repository: "b2-main", Snapshot: "a41f9c02", Paths: []string{"/NASPool/family/2024/Christmas", "/NASPool/family/2024/scan-0412.pdf"}}
	pl, err := m.PlanRestore(ctx, q, free)
	if err != nil {
		t.Fatal(err)
	}
	if pl.Bytes != 3_000_000+2_202_009 || pl.Mount != "/NASPool" || pl.Into["/NASPool/family/2024/Christmas"] != "/NASPool/family/2024" || pl.Cloud == "" || pl.Revision == "" {
		t.Errorf("plan = %+v", pl)
	}
	if !strings.Contains(strings.Join(pl.Notes, " "), "Downloads 5.2 MB from Backblaze B2") || pl.Pkr != "pkr restic restore b2-main a41f9c02 /NASPool/family/2024/Christmas /NASPool/family/2024/scan-0412.pdf" {
		t.Errorf("notes = %q, pkr = %s", pl.Notes, pl.Pkr)
	}
	// into a folder that isn't there: refused before anything downloads
	gone := q
	gone.To = "/NASPool/nowhere"
	if _, err := m.PlanRestore(ctx, gone, free); err == nil || !strings.Contains(err.Error(), "isn't there") {
		t.Errorf("missing folder = %v", err)
	}
	// an item inside a picked folder comes back with it, not on its own
	nested := q
	nested.Paths = []string{"/NASPool/family/2024/Christmas", "/NASPool/family/2024/Christmas/IMG_1.jpg", "/NASPool/family/2024/scan-0412.pdf"}
	if pl, err := m.PlanRestore(ctx, nested, free); err != nil || len(pl.Paths) != 2 || !strings.Contains(strings.Join(pl.Commands, "\n"), "or scan-0412 (restored).pdf if that's taken") {
		t.Errorf("nested = %+v %v", pl, err)
	}
	// a ZFS dataset is a filesystem of its own: the staging folder goes on it
	// (on the pool's top, the move into place failed: cross-device, dev VM)
	f.Files["/proc/mounts"] = "proc-mounts.txt"
	m.Free = func(mount string) (int64, error) { return 9_000_000_000, nil }
	if pl, err := m.PlanRestore(ctx, q, free); err != nil || pl.Mount != "/NASPool/family" || pl.Free != 9_000_000_000 {
		t.Errorf("dataset mount = %+v %v", pl, err)
	}
	// #371: the dataset's quota leaves less room than its pool has: the
	// review counts the dataset's, and refuses before anything downloads
	m.Free = func(mount string) (int64, error) {
		if mount != "/NASPool/family" {
			t.Errorf("free space read on %s", mount)
		}
		return 1_000_000, nil
	}
	if _, err := m.PlanRestore(ctx, q, free); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "/NASPool/family has 1.0 MB free") {
		t.Errorf("a dataset with less room than its pool: %v", err)
	}
	m.Free = nil
	if m.fsMount("/NASPool/my photos/x") != "/NASPool/my photos" {
		t.Error("an escaped mount point")
	}
	delete(f.Files, "/proc/mounts")
	// into another folder; too big; a path that isn't in the snapshot
	q.To = "/NASPool/restored"
	if pl, err := m.PlanRestore(ctx, q, free); err != nil || pl.Into["/NASPool/family/2024/scan-0412.pdf"] != "/NASPool/restored" {
		t.Errorf("to = %+v %v", pl, err)
	}
	small := func(context.Context, string) (string, int64, error) { return "/NASPool", 1_000_000, nil }
	if _, err := m.PlanRestore(ctx, q, small); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "free") {
		t.Errorf("too big: %v", err)
	}
	q.To, q.Paths = "", []string{"/NASPool/family/2024/nope"}
	if _, err := m.PlanRestore(ctx, q, free); !errors.Is(err, ErrInput) {
		t.Errorf("missing: %v", err)
	}
	q.To = "/etc"
	if _, err := m.PlanRestore(ctx, q, free); !errors.Is(err, ErrInput) {
		t.Errorf("into /etc: %v", err)
	}
	// the restore's unit runs a command the allowlist takes
	c, env, err := m.RestoreStep("b2-main", "a41f9c02", "/NASPool/.packrat-restore/job-7", []string{"/NASPool/family/2024/Christmas"})
	if err != nil || env != "/etc/packrat/secrets/restic-b2-main.env" {
		t.Fatal(err)
	}
	if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgsEnv(sys.JobUnit(7, "restore"), "Packrat job 7: restore · b2-main", env, c)); err != nil {
		t.Errorf("restore: %v (%q)", err, c)
	}
	if _, _, err := m.RestoreStep("b2-main", "a41f9c02", "/NASPool/photos", []string{"/x"}); err == nil {
		t.Error("restored outside a staging folder")
	}
	// downloads stream
	f.Commands[cmd(append(pre, "dump", "--no-lock", "a41f9c02", "/NASPool/family/2024/scan-0412.pdf")...)] = "version.txt"
	f.Commands[cmd(append(pre, "dump", "--no-lock", "--archive", "zip", "a41f9c02:/NASPool/family/2024/Christmas", "/")...)] = "version.txt"
	var b strings.Builder
	if err := m.Dump(ctx, "b2-main", "a41f9c02", "/NASPool/family/2024/scan-0412.pdf", false, &b); err != nil || b.Len() == 0 {
		t.Errorf("dump = %v", err)
	}
	if err := m.Dump(ctx, "b2-main", "a41f9c02", "/NASPool/family/2024/Christmas", true, &b); err != nil {
		t.Errorf("dump zip = %v", err)
	}
}

// Phase 14: a repository's locks, read without taking one: a laptop's not
// refreshed for 51 minutes and one this NAS left whose process is gone are
// stale; a running restic's here isn't; one removed meanwhile is skipped.
// An append-only repository can't be unlocked; a full check reads all the
// data.
func TestRepoLocks(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	withRepos(t, m, []config.ResticRepo{b2Repo()}, b2())
	m.Hostname = func() string { return "vault01" }
	m.Alive = func(pid int) bool { return pid == 2201 }
	pre := []string{"-r", "b2:packrat-vault01:nas", "--password-file", "/etc/packrat/secrets/restic-offsite.password", "--cache-dir", sys.ResticCache}
	id := func(c string) string { return strings.Repeat(c, 64) }
	f.Commands[cmd(append(pre, "list", "locks", "--no-lock")...)] = "locks-list.txt"
	f.Commands[cmd(append(pre, "cat", "lock", id("a"), "--no-lock")...)] = "lock-laptop.json"
	f.Commands[cmd(append(pre, "cat", "lock", id("b"), "--no-lock")...)] = "lock-here-dead.json"
	f.Commands[cmd(append(pre, "cat", "lock", id("c"), "--no-lock")...)] = "lock-here-live.json"
	f.Exit[cmd(append(pre, "cat", "lock", id("d"), "--no-lock")...)] = 1

	// d can't be read and is still listed: a lock nothing is known about
	ls, err := m.RepoLocks(ctx, "offsite")
	if err != nil || len(ls.Locks) != 3 || !ls.Unlockable || ls.Unread != 1 || ls.UnreadWhy == "" {
		t.Fatalf("locks = %+v %v", ls, err)
	}
	if h := m.LockHolders(ctx, "offsite"); len(h) != 4 || h[3] != "a lock that couldn't be read" {
		t.Errorf("holders = %q", h)
	}
	// d's restic finished between the listing and the read: the second
	// listing no longer has it, so it's not a lock any more
	listed := 0
	f.OnRun = func(c string) {
		if strings.HasSuffix(c, " list locks --no-lock") {
			if listed++; listed == 2 {
				f.Commands[c] = "locks-list-3.txt"
			}
		}
	}
	if ls, err := m.RepoLocks(ctx, "offsite"); err != nil || len(ls.Locks) != 3 || ls.Unread != 0 {
		t.Fatalf("removed meanwhile = %+v %v", ls, err)
	}
	f.OnRun = nil
	f.Commands[cmd(append(pre, "list", "locks", "--no-lock")...)] = "locks-list.txt"
	// #374: every read fails (a timeout, say): not "no locks"
	for _, c := range []string{"a", "b", "c"} {
		k := cmd(append(pre, "cat", "lock", id(c), "--no-lock")...)
		was := f.Commands[k]
		delete(f.Commands, k)
		f.Exit[k] = 1
		defer func() { f.Commands[k] = was; delete(f.Exit, k) }()
	}
	if ls, err := m.RepoLocks(ctx, "offsite"); err != nil || len(ls.Locks) != 0 || ls.Unread != 4 {
		t.Fatalf("unreadable = %+v %v", ls, err)
	}
	if h := m.LockHolders(ctx, "offsite"); len(h) != 1 || h[0] != "4 locks that couldn't be read" {
		t.Errorf("holders = %q", h)
	}
	for _, c := range []string{"a", "b", "c"} {
		k := cmd(append(pre, "cat", "lock", id(c), "--no-lock")...)
		delete(f.Exit, k)
	}
	f.Commands[cmd(append(pre, "cat", "lock", id("a"), "--no-lock")...)] = "lock-laptop.json"
	f.Commands[cmd(append(pre, "cat", "lock", id("b"), "--no-lock")...)] = "lock-here-dead.json"
	f.Commands[cmd(append(pre, "cat", "lock", id("c"), "--no-lock")...)] = "lock-here-live.json"
	ls, err = m.RepoLocks(ctx, "offsite")
	if err != nil || len(ls.Locks) != 3 {
		t.Fatalf("locks = %+v %v", ls, err)
	}
	want := []struct{ here, stale bool }{{false, true}, {true, true}, {true, false}}
	for i, w := range want {
		if l := ls.Locks[i]; l.Here != w.here || l.Stale != w.stale {
			t.Errorf("lock %d = %+v, want here %v stale %v", i, l, w.here, w.stale)
		}
	}
	if d := ls.Locks[0].Describe(); !strings.HasPrefix(d, "restic on laptop (robin, PID 4182, exclusive, refreshed ") || !strings.HasSuffix(d, ", stale") {
		t.Errorf("describe = %q", d)
	}
	if h := m.LockHolders(ctx, "offsite"); len(h) != 4 || !strings.HasPrefix(h[2], "restic on this NAS (root, PID 2201, shared") {
		t.Errorf("holders = %q", h)
	}

	if _, cmds, err := m.PrepareRepo("offsite", "fullcheck"); err != nil || len(cmds) != 2 || !strings.HasSuffix(cmds[1], " check --read-data") {
		t.Errorf("full check = %q %v", cmds, err)
	}
	if c, _, err := m.Step("offsite", "unlock"); err != nil || c[len(c)-1] != "unlock" {
		t.Errorf("unlock step = %q %v", c, err)
	}
	ao := b2Repo()
	ao.Repo = config.Repo{Kind: "rest", URL: "https://backup.lan:8000/nas/", AppendOnly: true}
	withRepos(t, m, []config.ResticRepo{ao})
	if _, _, err := m.PrepareRepo("offsite", "unlock"); err == nil || !m.RepoAppendOnly("offsite") {
		t.Errorf("unlock on append-only = %v", err)
	}
}

// slowRepo is a host whose `restic snapshots` waits until it is let
// through (a repository in the cloud), and counts the calls.
type slowRepo struct {
	*sys.Fake
	gate  chan struct{} // nil: don't wait
	began chan struct{}
	calls atomic.Int32
	done  atomic.Int32
}

func (h *slowRepo) RunEnv(ctx context.Context, env, name string, args ...string) ([]byte, error) {
	if slices.Contains(args, "snapshots") {
		h.calls.Add(1)
		if h.gate != nil {
			h.began <- struct{}{}
			<-h.gate
		}
	}
	defer func() {
		if slices.Contains(args, "snapshots") {
			h.done.Add(1)
		}
	}()
	return h.Fake.RunEnv(ctx, env, name, args...)
}

// The Backups page asks every 20 seconds, and a plan's snapshots were read
// again from the repository whenever they were two minutes old, while the
// page waited. A list past that age is now returned at once and read
// again behind the request; only the first read, Refresh and the read
// after a run wait for restic.
func TestOverviewDoesNotWaitForTheRepository(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	h := &slowRepo{Fake: f, began: make(chan struct{}, 4)}
	m.Host = h
	now := m.Now()
	m.Now = func() time.Time { return now }
	withRepos(t, m, []config.ResticRepo{b2Repo()}, b2())
	f.Commands[cmd("-r", "b2:packrat-vault01:nas", "--password-file", pw, "--cache-dir", sys.ResticCache, "snapshots", "--json", "--tag", "packrat-offsite")] = "snapshots.json"
	read := func(fresh bool) int {
		t.Helper()
		ov, err := m.Read(ctx, fresh)
		if err != nil {
			t.Fatal(err)
		}
		return len(ov.Plans[0].Snapshots)
	}
	if n := read(false); n != 2 || h.calls.Load() != 1 {
		t.Fatalf("first read: %d snapshots after %d calls", n, h.calls.Load())
	}
	now = now.Add(snapshotsFor + time.Minute)
	h.gate = make(chan struct{})
	for i := 0; i < 3; i++ {
		if n := read(false); n != 2 { // would hang here if it waited for restic
			t.Fatalf("past its age: %d snapshots", n)
		}
	}
	<-h.began
	close(h.gate)
	for end := time.Now().Add(5 * time.Second); h.done.Load() != 2; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d reads of the repository finished, want 2: the first, and one behind the three late reads", h.done.Load())
		}
	}
	time.Sleep(20 * time.Millisecond) // the list it read is kept
	if h.calls.Load() != 2 {
		t.Fatalf("%d calls to restic for three late reads, want one", h.calls.Load()-1)
	}
	// Refresh and the read after a run wait for a new list
	h.gate = nil
	if read(true); h.calls.Load() != 3 {
		t.Errorf("Refresh: %d calls, want 3", h.calls.Load())
	}
	m.Forget("offsite")
	if read(false); h.calls.Load() != 4 {
		t.Errorf("after a run: %d calls, want 4", h.calls.Load())
	}
}

// A repository that doesn't answer (a REST server that is down keeps
// restic trying for minutes) doesn't hold the overview, on the first read
// or on Refresh: the plan says it is still being read, and has its
// snapshots once the repository answers.
func TestOverviewGoesOnWithoutARepositoryThatDoesNotAnswer(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	h := &slowRepo{Fake: f, began: make(chan struct{}, 4), gate: make(chan struct{})}
	m.Host = h
	oldWait, oldRefresh := overviewWait, refreshWait
	overviewWait, refreshWait = 30*time.Millisecond, 60*time.Millisecond
	defer func() { overviewWait, refreshWait = oldWait, oldRefresh }()
	withRepos(t, m, []config.ResticRepo{b2Repo()}, b2())
	f.Commands[cmd("-r", "b2:packrat-vault01:nas", "--password-file", pw, "--cache-dir", sys.ResticCache, "snapshots", "--json", "--tag", "packrat-offsite")] = "snapshots.json"
	for _, fresh := range []bool{false, true} {
		start := time.Now()
		ov, err := m.Read(ctx, fresh) // would hang here if it waited for restic
		if err != nil {
			t.Fatal(err)
		}
		p := ov.Plans[0]
		if !p.Reading || p.RepoError != "" || p.Snapshots == nil || len(p.Snapshots) != 0 {
			t.Fatalf("fresh %v: reading %v, error %q, snapshots %v", fresh, p.Reading, p.RepoError, p.Snapshots)
		}
		if d := time.Since(start); d > 3*time.Second {
			t.Fatalf("fresh %v: the overview took %s", fresh, d)
		}
	}
	close(h.gate)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		ov, err := m.Read(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if p := ov.Plans[0]; !p.Reading && len(p.Snapshots) == 2 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the snapshots never arrived")
		}
	}
}

// A backup starts only while each folder is on the filesystem it was
// saved with: an unmounted disk's empty folder is never backed up, and so
// never pushes good snapshots out (#393). Mount roots and folders inside.
func TestBackupNeedsItsMounts(t *testing.T) {
	for _, src := range []string{"/mnt/disk/photos", "/mnt/disk/photos/2024"} {
		m, f := setup(t)
		ctx := context.Background()
		f.ModTimes[src] = time.Time{}
		withRepos(t, m, []config.ResticRepo{b2Repo()})
		p := b2()
		p.Sources = []string{"/NASPool/photos", src}
		set := func(action string) *Plan {
			t.Helper()
			q := Request{Action: action, ResticPlan: p}
			pl, err := m.Plan(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			q.Revision = pl.Revision
			if res, err := m.Apply(ctx, q); err != nil || !res.OK {
				t.Fatalf("apply = %+v %v", res, err)
			}
			return pl
		}
		recorded := func() string {
			b, err := m.Store.Backups()
			if err != nil {
				t.Fatal(err)
			}
			return b.Restic[0].SourceFS[src]
		}
		const disk = "/mnt/disk/photos|xfs|3f9a1c2e-0000-4000-8000-000000000060|/"
		f.Commands[findmnt(src)] = "mount-disk.json"
		set("create")
		if got := recorded(); got != disk {
			t.Fatalf("recorded %q", got)
		}
		if _, _, err := m.Step("offsite", "backup"); err != nil {
			t.Errorf("mounted: %v", err)
		}
		for _, bad := range []string{"mount-root.json", "mount-disk-other.json", ""} {
			f.Commands[findmnt(src)] = bad
			if c, _, err := m.Step("offsite", "backup"); err == nil || !strings.Contains(err.Error(), "Nothing was backed up") {
				t.Errorf("%s with %q: %v %v", src, bad, c, err)
			}
		}
		// paused while the disk is away: what's recorded stays
		f.Commands[findmnt(src)] = "mount-root.json"
		p.Enabled = false
		if pl := set("set"); recorded() != disk || !strings.Contains(strings.Join(pl.Warnings, " "), "isn't mounted") {
			t.Errorf("saved while unmounted: %q %q", recorded(), pl.Warnings)
		}
		// a plan from before this check: recorded by its next run, never
		// from the system disk
		b, _ := m.Store.Backups()
		b.Restic[0].SourceFS = nil
		if err := m.Store.SaveBackups(b); err != nil {
			t.Fatal(err)
		}
		if _, _, err := m.Step("offsite", "backup"); err == nil || recorded() != "" {
			t.Errorf("an old plan ran on the system disk: %v, recorded %q", err, recorded())
		}
		rev := m.Revision("offsite")
		f.Commands[findmnt(src)] = "mount-disk.json"
		if _, _, err := m.Step("offsite", "backup"); err != nil || recorded() != disk {
			t.Errorf("an old plan: %v, recorded %q", err, recorded())
		}
		if m.Revision("offsite") != rev {
			t.Error("recording the filesystem changed the revision: forget would be skipped")
		}
	}
}

// What the page shows as a plan's and a repository's revision is what a run
// compares (#388), also for a plan without excludes, which the page gets as
// an empty list; it changes with the settings.
func TestOverviewRevisions(t *testing.T) {
	m, _ := setup(t)
	repo := config.Repo{Kind: "local", Path: "/mnt/usb/restic"}
	b := config.Backups{Repos: []config.ResticRepo{{Name: "usb", Repo: repo}}, Restic: []config.ResticPlan{
		{Name: "plain", Repository: "usb", Sources: []string{"/tank/a"}, Every: "manual", Enabled: true},
		{Name: "some", Repository: "usb", Sources: []string{"/tank/a"}, Every: "manual", Enabled: true, Excludes: []string{"*.tmp"}}}}
	seen := map[string]bool{}
	for _, keep := range []int{3, 9} {
		for i := range b.Restic {
			b.Restic[i].Keep.Daily = keep
		}
		if err := m.Store.SaveBackups(b); err != nil {
			t.Fatal(err)
		}
		ov, err := m.Read(context.Background(), false)
		if err != nil || len(ov.Plans) != 2 || len(ov.Repos) != 1 {
			t.Fatalf("%+v %v", ov, err)
		}
		for _, p := range ov.Plans {
			if p.Revision == "" || p.Revision != m.Revision(p.Name) || seen[p.Revision] {
				t.Errorf("%s: shown %q, compared %q", p.Name, p.Revision, m.Revision(p.Name))
			}
			seen[p.Revision] = true
		}
		if r := ov.Repos[0]; r.Revision == "" || r.Revision != m.RepoRevision("usb") {
			t.Errorf("repository: shown %q, compared %q", r.Revision, m.RepoRevision("usb"))
		}
	}
}
