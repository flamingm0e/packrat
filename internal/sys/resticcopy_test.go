package sys

import (
	"strings"
	"testing"
)

const hexID = "9f8e7d6c5b4a39281706f5e4d3c2b1a09f8e7d6c5b4a39281706f5e4d3c2b1a0"

func common(repo, name string) []string {
	return []string{"-r", repo, "--password-file", ResticPasswordFile(name), "--cache-dir", ResticCache}
}

func TestResticCopyCommands(t *testing.T) {
	SetSelfDir("/usr/bin")
	c := common("b2:nas-offsite:restic", "offsite")
	stage := "/tank/.packrat-restore/job-7"
	yes := [][]string{
		append(c, "unlock"), append(c, "prune"),
		append(c, "init", "--copy-chunker-params", "--from-password-file", ResticPasswordFile("main")),
		append(c, "copy", "--from-password-file", ResticPasswordFile("main"), hexID),
		append(c, "forget", hexID),
		append(c, "restore", hexID, "--json", "--target", stage, "--exclude-xattr", "security.selinux", "--include-file", stage+"/.packrat-include", "--verify"),
	}
	no := [][]string{
		append(c, "unlock", "--remove-all"), append(c, "copy", "--from-password-file", ResticPasswordFile("main")), // everything
		append(c, "copy", "--from-password-file", "/etc/shadow", hexID), append(c, "forget", "latest"), append(c, "forget", "--keep-last", "1"),
		append(c, "forget", hexID, "--prune"), append(c, "forget"), append(c, "forget", hexID[:8]),
		append(c, "restore", hexID, "--json", "--target", "/tank", "--exclude-xattr", "security.selinux", "--include-file", "/tank/.packrat-include", "--verify"),
		append(c, "restore", hexID, "--json", "--target", stage, "--exclude-xattr", "security.selinux", "--include-file", "/etc/passwd", "--verify"),
	}
	for _, a := range yes {
		if err := AllowedWrite("restic", a); err != nil {
			t.Errorf("refused %v", a)
		}
	}
	for _, a := range no {
		if err := AllowedWrite("restic", a); err == nil {
			t.Errorf("allowed %v", a)
		}
	}
	rev := "0123456789abcdef"
	unit := func(cmd []string) error {
		return AllowedWrite("systemd-run", JobUnitArgsEnv("packrat-job-7-secondcopy.service", "Packrat job 7: x", "", cmd))
	}
	for _, cmd := range [][]string{CopyRunCmd("main-offsite", rev, false), CopyRunCmd("main-offsite", rev, true), TestRunCmd("docs", rev, stage), TestRunCmd("docs", rev, TestScratch+"/.packrat-restore/job-7")} {
		if err := unit(cmd); err != nil {
			t.Errorf("unit refused %v", cmd)
		}
	}
	for _, cmd := range [][]string{CopyRunCmd("a b", rev, false), CopyRunCmd("x", "zz", false), TestRunCmd("docs", rev, "/tank/photos"), TestRunCmd("docs", rev, "/var/lib/packrat/.packrat-restore/job-7")} {
		if err := unit(cmd); err == nil {
			t.Errorf("unit allowed %v", cmd)
		}
	}
}

// Each pair of repositories gets its own keys, and only the environment
// holds them.
func TestCopyEnv(t *testing.T) {
	s3 := map[string]string{"AWS_ACCESS_KEY_ID": "AKfrom", "AWS_SECRET_ACCESS_KEY": "SKfrom"}
	s3to := map[string]string{"AWS_ACCESS_KEY_ID": "AKto", "AWS_SECRET_ACCESS_KEY": "SKto"}
	rest := map[string]string{"RESTIC_REST_USERNAME": "alex", "RESTIC_REST_PASSWORD": "p@ss/word", "RESTIC_CACERT": "/etc/packrat/secrets/restic-main.cacert"}
	for _, c := range []struct {
		name, from, to string
		fv, tv, want   map[string]string
	}{
		{"folder to B2", "/tank/restic", "b2:nas-offsite:restic", nil, map[string]string{"B2_ACCOUNT_ID": "id", "B2_ACCOUNT_KEY": "k"},
			map[string]string{"RESTIC_FROM_REPOSITORY": "/tank/restic", "B2_ACCOUNT_ID": "id"}},
		{"S3 to a folder", "s3:https://s3.example.com/one/nas", "/tank/restic", s3, nil,
			map[string]string{"RESTIC_FROM_REPOSITORY": "s3:https://s3.example.com/one/nas", "AWS_ACCESS_KEY_ID": "AKfrom"}},
		{"S3 to another S3", "s3:https://s3.example.com/one/nas", "s3:https://s3.eu-central-1.amazonaws.com/two", s3, s3to,
			map[string]string{"RESTIC_FROM_REPOSITORY": "rclone:packratfrom:one/nas", "AWS_ACCESS_KEY_ID": "AKto", "RCLONE_CONFIG_PACKRATFROM_ACCESS_KEY_ID": "AKfrom",
				"RCLONE_CONFIG_PACKRATFROM_SECRET_ACCESS_KEY": "SKfrom", "RCLONE_CONFIG_PACKRATFROM_ENDPOINT": "https://s3.example.com", "RCLONE_CONFIG_PACKRATFROM_PROVIDER": "Other", "RCLONE_CONFIG": RcloneConfig}},
		{"Amazon to S3", "s3:https://s3.eu-central-1.amazonaws.com/two", "s3:https://s3.example.com/one", s3, s3to,
			map[string]string{"RCLONE_CONFIG_PACKRATFROM_PROVIDER": "AWS", "RCLONE_CONFIG_PACKRATFROM_REGION": "eu-central-1"}},
		{"B2 to another B2", "b2:nas-main:a/b", "b2:nas-offsite", map[string]string{"B2_ACCOUNT_ID": "f", "B2_ACCOUNT_KEY": "fk"}, map[string]string{"B2_ACCOUNT_ID": "t", "B2_ACCOUNT_KEY": "tk"},
			map[string]string{"RESTIC_FROM_REPOSITORY": "rclone:packratfrom:nas-main/a/b", "RCLONE_CONFIG_PACKRATFROM_ACCOUNT": "f", "B2_ACCOUNT_ID": "t"}},
		{"two REST servers", "rest:https://one.example.com:8000/nas/", "rest:https://two.example.com/nas/", rest,
			map[string]string{"RESTIC_REST_USERNAME": "robin", "RESTIC_REST_PASSWORD": "q", "RESTIC_CACERT": "/etc/packrat/secrets/restic-offsite.cacert"},
			map[string]string{"RESTIC_FROM_REPOSITORY": "rest:https://alex:p%40ss%2Fword@one.example.com:8000/nas/", "RESTIC_REST_USERNAME": "robin",
				"RESTIC_CACERT": "/etc/packrat/secrets/restic-offsite.cacert,/etc/packrat/secrets/restic-main.cacert"}},
	} {
		env, err := copyEnv(ResticFrom{Name: "main", Repo: c.from}, c.to, c.fv, c.tv)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		for k, v := range c.want {
			if env[k] != v {
				t.Errorf("%s: %s = %q, want %q", c.name, k, env[k], v)
			}
		}
	}
	if _, err := copyEnv(ResticFrom{Name: "main", Repo: "s3:https://a.example.com/one"}, "s3:https://b.example.com/two", nil, s3to); err == nil || !strings.Contains(err.Error(), "main has no AWS_ACCESS_KEY_ID") {
		t.Errorf("without the source's keys: %v", err)
	}
}
