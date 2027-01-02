package restic

import (
	"context"
	"strings"
	"testing"

	"packrat/internal/config"
)

// New keys keep the saved S3 region, and a region can change by itself.
func TestRegionStays(t *testing.T) {
	m, f := setup(t)
	r := restRepo()
	r.Repo = config.Repo{Kind: "s3", Endpoint: "https://s3.example.net", Bucket: "vault"}
	withRepos(t, m, []config.ResticRepo{r})
	env := "/etc/packrat/secrets/restic-offsite.env"
	f.Written = map[string]string{env: "AWS_ACCESS_KEY_ID=old\nAWS_SECRET_ACCESS_KEY=oldkey\nAWS_DEFAULT_REGION=garage\n"}
	for _, c := range []struct {
		q    RepoRequest
		want string
	}{
		{RepoRequest{KeyID: "new", Key: "newkey"}, "AWS_ACCESS_KEY_ID=new\nAWS_SECRET_ACCESS_KEY=newkey\nAWS_DEFAULT_REGION=garage\n"},
		{RepoRequest{Region: "eu-central-1"}, "AWS_ACCESS_KEY_ID=old\nAWS_SECRET_ACCESS_KEY=oldkey\nAWS_DEFAULT_REGION=eu-central-1\n"},
		{RepoRequest{Region: "none"}, "AWS_ACCESS_KEY_ID=old\nAWS_SECRET_ACCESS_KEY=oldkey\n"},
		{RepoRequest{}, ""},
	} {
		c.q.Action, c.q.ResticRepo = "set", r
		pl, err := m.PlanRepo(context.Background(), c.q)
		if err != nil {
			t.Fatal(err)
		}
		if pl.secrets[env] != c.want || pl.connect != (c.want != "") || strings.Contains(strings.Join(pl.Commands, "\n"), "oldkey") {
			t.Errorf("%+v: %q, tried %v, %q", c.q.Region, pl.secrets[env], pl.connect, pl.Commands)
		}
	}
}
