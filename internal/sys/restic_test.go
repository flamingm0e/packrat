package sys

import (
	"strings"
	"testing"
)

func TestResticShapes(t *testing.T) {
	pre := func(repo string) []string {
		return []string{"-r", repo, "--password-file", ResticPasswordFile("offsite"), "--cache-dir", ResticCache}
	}
	with := func(repo string, rest ...string) []string { return append(pre(repo), rest...) }
	for _, repo := range []string{"/NASPool/backups/restic", "s3:https://s3.eu-central-1.amazonaws.com/packrat-vault/nas", "s3:http://192.168.122.55:9000/backups", "b2:packrat-vault01:nas",
		"rest:https://backup.lan:8000/", "rest:https://backup.lan:8000/nas/", "rest:http://192.168.122.1:8000/home/nas/"} {
		if Allowed("restic", with(repo, "cat", "config")) != nil || Allowed("restic", with(repo, "snapshots", "--json", "--tag", "packrat-offsite")) != nil || Allowed("restic", with(repo, "snapshots", "--json")) != nil {
			t.Errorf("%s: reads", repo)
		}
		if AllowedWrite("restic", with(repo, "init")) != nil || Allowed("restic", with(repo, "init")) == nil {
			t.Errorf("%s: init is a write", repo)
		}
	}
	unit := func(cmd ...string) []string {
		return JobUnitArgsEnv(JobUnit(3, "backup"), "Packrat job 3: backup · offsite", ResticEnvPath("offsite"), append([]string{"restic"}, cmd...))
	}
	r := "b2:packrat-vault01:nas"
	ok := [][]string{
		unit(with(r, "backup", "--json", "--tag", "packrat-offsite", "--host", "vault-01", "--exclude-caches", "--exclude=*.tmp", "/NASPool/photos", "/mnt/media/music")...),
		unit(with(r, "forget", "--tag", "packrat-offsite", "--host", "vault-01", "--keep-daily", "7", "--keep-weekly", "4")...),
		// Phase 13: the repository's secret, another plan's tag (they share it)
		unit(with(r, "backup", "--json", "--tag", "packrat-other", "--host", "vault-01", "/NASPool/photos")...),
		unit(with(r, "prune")...),
		unit(with(r, "check", "--read-data-subset=5%")...),
		// Phase 14: a full check, and unlock (stale locks only)
		unit(with(r, "check", "--read-data")...),
		unit(with(r, "unlock")...),
	}
	for _, a := range ok {
		if AllowedWrite("systemd-run", a) != nil {
			t.Errorf("%v should be allowed", a[len(a)-4:])
		}
	}
	bad := [][]string{
		with(r, "backup", "--json", "--tag", "nobody", "--host", "vault-01", "/NASPool/photos"),             // not a plan's tag
		with(r, "backup", "--json", "--tag", "packrat-offsite", "--host", "vault-01", "/etc"),               // system folder
		with(r, "forget", "--tag", "packrat-offsite", "--host", "vault-01", "--keep-daily", "7", "--prune"), // forget never prunes (Phase 13)
		with(r, "forget", "--tag", "packrat-offsite", "--keep-daily", "7"),                                  // another NAS's too (#406)
		with(r, "forget", "--tag", "packrat-offsite", "--host", "--keep-daily", "7", "--keep-weekly"),
		with(r, "backup", "--json", "--tag", "packrat-offsite", "/NASPool/photos"),                 // without its host
		with(r, "forget", "--keep-daily", "7"),                                                     // every snapshot, not the plan's
		with(r, "prune", "--max-unused", "0"),                                                      // other flags
		with(r, "forget", "--tag", "packrat-offsite", "--host", "vault-01", "--keep-within", "1d"), // other flags
		with(r, "restore", "latest", "--target", "/"),                                              // restore isn't a job yet
		with(r, "key", "add"),
		with(r, "unlock", "--remove-all"), // live locks too (Phase 14, Q32)
		with(r, "check", "--read-data", "--read-data-subset=5%"),
		with("/etc/restic", "init"),
		with("rest:https://nas:secret@backup.lan:8000/nas/", "init"), // a login in the address
		with("rest:https://backup.lan:8000/nas", "init"),             // no closing /
		with("rest:https://backup.lan:8000/../nas/", "init"),
		with("rest:ftp://backup.lan/nas/", "init"),
	}
	for _, a := range bad {
		if AllowedWrite("systemd-run", JobUnitArgs(JobUnit(3, "backup"), "Packrat job 3: backup · offsite", append([]string{"restic"}, a...))) == nil || AllowedWrite("restic", a) == nil && a[len(a)-1] == "init" {
			t.Errorf("%v should be refused", a[6:])
		}
	}
	if ResticEnvFile("/etc/packrat/secrets/restic-offsite.env") != true || ResticEnvFile("/etc/shadow") {
		t.Error("env files")
	}
}

// Phase 14: a repository's locks are read without taking one.
func TestResticLocksRead(t *testing.T) {
	with := func(cmd ...string) []string {
		return append([]string{"-r", "/NASPool/backups/restic", "--password-file", ResticPasswordFile("local"), "--cache-dir", ResticCache}, cmd...)
	}
	id := strings.Repeat("b0d11f01", 8)
	for _, a := range [][]string{with("list", "locks", "--no-lock"), with("cat", "lock", id, "--no-lock")} {
		if Allowed("restic", a) != nil {
			t.Errorf("%v should be allowed", a[6:])
		}
	}
	for _, a := range [][]string{with("list", "locks"), with("cat", "lock", id), with("cat", "lock", "b0d11f01", "--no-lock"), with("unlock")} {
		if Allowed("restic", a) == nil {
			t.Errorf("%v should be refused as a read", a[6:])
		}
	}
}
