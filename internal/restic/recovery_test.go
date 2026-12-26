package restic

import (
	"errors"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/sys"
)

func TestRecoverySecrets(t *testing.T) {
	m := &Manager{}
	env, pw := sys.ResticEnvPath(sys.RecoveryName), sys.ResticPasswordFile(sys.RecoveryName)
	good := map[string]struct {
		a    Access
		want string
	}{
		"rest":   {Access{Repo: config.Repo{Kind: "rest", URL: "https://backup.lan:8000/nas/"}, Password: "secret", KeyID: "nas", Key: "pw"}, "RESTIC_REST_USERNAME=nas"},
		"s3":     {Access{Repo: config.Repo{Kind: "s3", Endpoint: "https://s3.example.com", Bucket: "nas"}, Password: "secret", KeyID: "id", Key: "k", Region: "eu"}, "AWS_DEFAULT_REGION=eu"},
		"b2":     {Access{Repo: config.Repo{Kind: "b2", Bucket: "nas-backup"}, Password: "secret", KeyID: "id", Key: "k"}, "B2_ACCOUNT_KEY=k"},
		"rclone": {Access{Repo: config.Repo{Kind: "rclone", Remote: "box", Path: "nas"}, Password: "secret", RcloneConf: "[box]\ntype = sftp"}, "RCLONE_CONFIG=" + sys.RecoveryRclone},
		"local":  {Access{Repo: config.Repo{Kind: "local", Path: "/tank/restic"}, Password: "secret"}, ""},
	}
	for name, c := range good {
		got, err := m.Secrets(&c.a)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got[pw] != "secret\n" || !strings.Contains(got[env], c.want) {
			t.Errorf("%s: %v", name, got)
		}
	}
	for name, a := range map[string]Access{
		"no password": {Repo: good["rest"].a.Repo},
		"no keys":     {Repo: good["s3"].a.Repo, Password: "secret"},
		"half login":  {Repo: good["rest"].a.Repo, Password: "secret", KeyID: "nas"},
		"two lines":   {Repo: good["b2"].a.Repo, Password: "secret", KeyID: "id", Key: "k\nX=1"},
		"no remote":   {Repo: good["rclone"].a.Repo, Password: "secret", RcloneConf: "[other]"},
	} {
		if _, err := m.Secrets(&a); !errors.Is(err, ErrInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
