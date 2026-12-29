package sys

import (
	"context"
	"io"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const borgHost = "ssh://backup@borg.example.com:22/./nas"

func TestBorgRepo(t *testing.T) {
	for _, r := range []string{"/tank/backups/borg", borgHost, "ssh://backup@192.0.2.7:2222/srv/borg/nas", "ssh://u1@h:22/~/nas"} {
		if !BorgRepo(r) {
			t.Errorf("%s should be allowed", r)
		}
	}
	for _, r := range []string{"/etc/borg", "/tank/../etc", "tank/borg", "ssh://backup@borg.example.com/./nas", "ssh://-oProxyCommand=x@h:22/a", "ssh://a@-h:22/a", "ssh://a@h:0/a", "ssh://a@h:70000/a",
		"ssh://a@h:22/a/../b", "ssh://a@h:22//a", "ssh://a:pw@h:22/a", "ssh://a@h:22/{now}", "backup@host:nas", "s3:https://s3.example.com/a", ""} {
		if BorgRepo(r) {
			t.Errorf("%s should be refused", r)
		}
	}
}

func TestBorgShapes(t *testing.T) {
	read := func(a ...string) []string { return append([]string{"--log-json", "--bypass-lock"}, a...) }
	job := func(a ...string) []string { return append([]string{"--log-json", "--lock-wait", "600"}, a...) }
	at := borgHost + "::packrat-docs.vault-01.20261229-033000"
	for _, a := range [][]string{
		read("list", "--json", "--format", BorgListFormat, borgHost),
		read("list", "--json-lines", at, `re:^tank/photos/[^/]+$`),
		read("list", "--json-lines", borgHost+"::old nas 2024", "pp:tank/photos"),
		read("extract", "--stdout", at, "pf:tank/photos/a b.jpg"),
		read("export-tar", "--strip-components=2", at, "-", "pp:tank/photos"),
		{"--version"},
	} {
		if Allowed("borg", a) != nil {
			t.Errorf("%v should be a read", a)
		}
	}
	for _, a := range [][]string{
		job("list", "--json", "--format", BorgListFormat, borgHost), // it would take a lock
		read("extract", at, "pf:tank/photos/a.jpg"),                 // writes where packratd runs
		read("extract", "--stdout", at, "pp:tank/photos"),
		read("list", "--json-lines", at, "--exclude-from=/etc/shadow"),
		read("delete", at), read("compact", borgHost), read("break-lock", borgHost), read("mount", at, "/mnt/x"),
		read("list", "--json-lines", borgHost+"::a{now}"),
	} {
		if Allowed("borg", a) == nil || AllowedWrite("borg", a) == nil {
			t.Errorf("%v should be refused", a)
		}
	}
	if AllowedWrite("borg", job("init", "-e", "repokey-blake2", "--make-parent-dirs", borgHost)) != nil || Allowed("borg", job("init", "-e", "repokey-blake2", "--make-parent-dirs", borgHost)) == nil || AllowedWrite("borg", job("init", "-e", "none", "--make-parent-dirs", borgHost)) == nil {
		t.Error("init is a write, and always encrypted")
	}
	if AllowedWrite("borg", job("extract", at, "pp:tank/photos")) == nil {
		t.Error("extract runs in a staging folder only")
	}

	create := func(name string, rest ...string) []string {
		return append(job("create", "--json", "--exclude-caches", "--keep-exclude-tags", "--compression=auto,zstd", "--exclude=sh:**/*.tmp", borgHost+"::"+name), rest...)
	}
	stage := "/tank/.packrat-restore/job-7"
	unit := func(cmd ...string) []string {
		return JobUnitArgsEnv(JobUnit(3, "backup"), "Packrat job 3: backup · docs", BorgEnvPath("host"), append([]string{"borg"}, cmd...))
	}
	in := func(cmd ...string) []string {
		return JobUnitArgsIn(JobUnit(3, "restore"), "Packrat job 3: restore · docs", BorgEnvPath("host"), stage, append([]string{"borg"}, cmd...))
	}
	own := BorgOwn("docs", "vault-01")
	for _, a := range [][]string{
		unit(create(BorgNew("docs", "vault-01"), "/tank/docs", "/mnt/media/music")...),
		unit(job("prune", "--list", "--glob-archives", own, "--keep-daily", "7", borgHost)...),
		unit(job("compact", borgHost)...),
		unit(job("check", "--repository-only", "--max-duration=3600", borgHost)...),
		unit(job("check", "--verify-data", borgHost)...),
		in(job("extract", at, "pp:tank/docs", "pp:tank/a b")...),
	} {
		if err := AllowedWrite("systemd-run", a); err != nil {
			t.Errorf("should be allowed: %v", err)
		}
	}
	for _, a := range [][]string{
		unit(create(BorgNew("docs", "vault-01"), "/etc")...),
		unit(create(BorgNew("docs", "vault-01"))...),
		unit(create("mine-{now}", "/tank/docs")...),
		unit(job("prune", "--list", "--glob-archives", "*", "--keep-daily", "7", borgHost)...),             // everyone's
		unit(job("prune", "--list", "--glob-archives", "packrat-docs*", "--keep-daily", "7", borgHost)...), // docs-2's too
		unit(job("prune", "--list", "--glob-archives", own, borgHost)...),                                  // keeps nothing
		unit(job("prune", "--list", "--glob-archives", own, "--keep-daily", "0", borgHost)...),             // the same
		unit(job("check", "--repair", borgHost)...),                                                        // by hand only
		unit(job("delete", at)...), unit(job("break-lock", borgHost)...), unit(job("compact", "/etc")...),
		unit(job("extract", at, "pp:tank/docs")...), // in /
		in(job("compact", borgHost)...),
		in(job("extract", at, "tank/docs")...), in(job("extract", at)...),
	} {
		if AllowedWrite("systemd-run", a) == nil {
			t.Errorf("%v should be refused", a[len(a)-5:])
		}
	}
	bad := in(job("extract", at, "pp:tank/docs")...)
	bad[slices.Index(bad, "WorkingDirectory="+stage)] = "WorkingDirectory=/"
	if AllowedWrite("systemd-run", bad) == nil {
		t.Error("a restore outside a staging folder")
	}
	h := Host{ReadOnly: func() bool { return false }}
	for dir, a := range map[string][]string{"/": job("extract", at, "pp:tank/docs"), stage: job("compact", borgHost)} {
		if _, ok := h.StreamIn(context.Background(), dir, "", io.Discard, "borg", a...).(*ErrNotAllowed); !ok {
			t.Errorf("StreamIn %s %v", dir, a)
		}
	}
}

// A plan's pattern never matches another plan's archives, or another NAS's.
func TestBorgOwn(t *testing.T) {
	re := strings.NewReplacer(".", `\.`, "*", ".*").Replace(BorgOwn("docs", "vault-01"))
	match := func(s string) bool { ok, _ := regexp.MatchString("^"+re+"$", s); return ok }
	for s, want := range map[string]bool{
		"packrat-docs.vault-01.20261229-033000":             true,
		"packrat-docs.vault-01.20261229-033000.checkpoint":  true,
		"packrat-docs-2.vault-01.20261229-033000":           false,
		"packrat-docs.vault-01.example.com.20261229-033000": false,
		"packrat-docs.vault-010.20261229-033000":            false,
		"docs.vault-01.20261229-033000":                     false,
	} {
		if match(s) != want {
			t.Errorf("%s: %v", s, !want)
		}
	}
	if p, h, part := BorgArchivePlan("packrat-docs.vault-01.example.com.20261229-033000.checkpoint.1"); p != "docs" || h != "vault-01.example.com" || !part {
		t.Error(p, h, part)
	}
	if p, _, _ := BorgArchivePlan("packrat-docs-20261229"); p != "" {
		t.Error("someone's own archive taken for a plan's")
	}
}

func TestBorgEnv(t *testing.T) {
	if !ResticEnvFile(BorgEnvPath("host")) || ResticEnvFile(SecretsDir+"/borg-../x.env") {
		t.Error("env files")
	}
	e := BorgEnv("host")
	if !strings.Contains(e, `BORG_PASSCOMMAND="cat /etc/packrat/secrets/borg-host.password"`) || strings.Contains(e, "UNENCRYPTED") {
		t.Error(e)
	}
}
