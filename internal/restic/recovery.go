package restic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/sys"
)

// Reading a settings backup on a NAS that has no settings yet (Phase 18
// part 2): the repository's address, keys and password come from the
// recovery sheet, and nothing is saved in backups.toml.

// Access is how to reach a repository that isn't set up here.
type Access struct {
	Repo     config.Repo `json:"repo"`
	Password string      `json:"password"`
	// KeyID and Key: as RepoRequest (S3, B2, or a REST server's login).
	KeyID     string `json:"key_id,omitempty"`
	Key       string `json:"key,omitempty"`
	Region    string `json:"region,omitempty"`
	CACertPEM string `json:"cacert_pem,omitempty"`
	// RcloneConf is the remote's section of an rclone.conf.
	RcloneConf string `json:"rclone_conf,omitempty"`
}

func (a Access) repo() config.ResticRepo {
	return config.ResticRepo{Name: sys.RecoveryName, Repo: a.Repo}
}

// Secrets checks the access and returns the files restic reads it from.
func (m *Manager) Secrets(a *Access) (map[string]string, error) {
	a.Repo.CACert = a.CACertPEM != ""
	check := &Manager{Host: m.Host, Store: m.Store, Platform: m.Platform} // no RemoteNames: the remote comes with the request
	if a.Repo.Kind == "local" {                                           // on a pool here: the folder is found once it's mounted
		a.Repo = config.Repo{Kind: "local", Path: a.Repo.Path}
		a.KeyID, a.Key, a.Region, a.CACertPEM, a.RcloneConf = "", "", "", "", ""
	} else if a.Repo.Kind == "linked" {
		a.Repo = config.LinkedRepo(config.SettingsSystem{Name: a.Repo.System})
		a.KeyID, a.Key, a.Region, a.CACertPEM, a.RcloneConf = "", "", "", "", ""
		if _, ok := sys.LinkedRepoSystem(sys.LinkedRepo(a.Repo.System)); !ok {
			return nil, inputErr("say which linked system the backup is on")
		}
	} else if err := check.validRepo(&a.Repo); err != nil {
		return nil, err
	}
	if a.Repo.Kind != "local" && a.Repo.Kind != "linked" && !sys.ResticRepo(RepoArg(a.Repo)) {
		return nil, inputErr("%s isn't a repository Packrat can read", RepoArg(a.Repo))
	}
	if a.Password == "" || strings.ContainsAny(a.Password, "\n\x00") {
		return nil, inputErr("give the repository password, on one line")
	}
	if strings.ContainsAny(a.KeyID+a.Key+a.Region, "\n\x00 ") {
		return nil, inputErr("the keys are each on one line, without spaces")
	}
	if (a.KeyID == "") != (a.Key == "") {
		return nil, inputErr("give both parts of the login (or keys)")
	}
	env := sys.ResticEnvPath(sys.RecoveryName)
	out := map[string]string{sys.ResticPasswordFile(sys.RecoveryName): a.Password + "\n"}
	switch a.Repo.Kind {
	case "s3", "b2":
		if a.KeyID == "" {
			return nil, inputErr("give the repository's key ID and key: they are on the recovery sheet")
		}
		id, key := "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"
		if a.Repo.Kind == "b2" {
			id, key = "B2_ACCOUNT_ID", "B2_ACCOUNT_KEY"
		}
		out[env] = id + "=" + a.KeyID + "\n" + key + "=" + a.Key + "\n"
		if a.Repo.Kind == "s3" && a.Region != "" {
			out[env] += "AWS_DEFAULT_REGION=" + a.Region + "\n"
		}
	case "rest":
		if a.CACertPEM != "" {
			if err := checkCert(a.CACertPEM); err != nil {
				return nil, err
			}
			out[sys.ResticCACertPath(sys.RecoveryName)] = a.CACertPEM
		}
		out[env] = restEnv(sys.RecoveryName, a.KeyID, a.Key, a.CACertPEM != "")
	case "rclone":
		if !strings.Contains(a.RcloneConf, "["+a.Repo.Remote+"]") {
			return nil, inputErr("give the remote's settings from the recovery sheet: the lines from [%s] on", a.Repo.Remote)
		}
		out[sys.RecoveryRclone] = strings.TrimSpace(a.RcloneConf) + "\n"
		out[env] = "RCLONE_CONFIG=" + sys.RecoveryRclone + "\n"
	}
	return out, nil
}

// ReachBackup sets the way to a backup on a linked system up: this NAS's
// key there, that system's host keys here, and how its SSH is reached.
func (m *Manager) ReachBackup(ctx context.Context, a Access) (Access, error) {
	if m.Linked == nil {
		return a, inputErr("linked systems aren't available")
	}
	system := a.Repo.System
	l, err := m.Linked.SettingsLink(ctx, system)
	if err != nil {
		return a, inputErr("%s", Message(err))
	}
	if !l.OK {
		return a, inputErr("%s", strings.TrimSuffix(l.Reason, "."))
	}
	if err := m.Linked.SetUp(ctx, system, func(string) {}); err != nil {
		return a, inputErr("reaching %s: %s", system, Message(err))
	}
	a.Repo = config.LinkedRepo(l.Reached)
	return a, nil
}

// FoundSettings is a settings backup in a repository.
type FoundSettings struct {
	ID        string    `json:"id"`
	Time      time.Time `json:"time"`
	Host      string    `json:"host"`
	SizeBytes int64     `json:"size_bytes,omitempty"`
}

// FindSettings lists the settings backups in the repository, newest first,
// of every NAS that keeps them there. The access's secrets are written.
func (m *Manager) FindSettings(ctx context.Context, a Access) ([]FoundSettings, error) {
	er, ok := m.Host.(sys.EnvRunner)
	if !ok {
		return nil, fmt.Errorf("this host can't run restic")
	}
	r := a.repo()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	out, err := er.RunEnv(ctx, repoEnv(r), "restic", append(repoCommon(r), "snapshots", "--json", "--no-lock")...)
	if err != nil {
		if a.Repo.Kind == "linked" {
			var ee *sys.ExitError
			if errors.As(err, &ee) {
				switch ee.Code {
				case 12:
					return nil, inputErr("that isn't the password of the copies on %s: it's the one on the recovery sheet", a.Repo.System)
				case 10:
					return nil, inputErr("%s has no settings backup of this NAS", a.Repo.System)
				}
			}
			return nil, fmt.Errorf("opening the copies: %w", linkedWords(a.Repo.System, err))
		}
		return nil, fmt.Errorf("opening the repository: %w", err)
	}
	var all []struct {
		ID       string    `json:"id"`
		Time     time.Time `json:"time"`
		Hostname string    `json:"hostname"`
		Tags     []string  `json:"tags"`
		Summary  *struct {
			Size int64 `json:"total_bytes_processed"`
		} `json:"summary"`
	}
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, fmt.Errorf("reading restic's list: %w", err)
	}
	found := []FoundSettings{}
	for _, s := range all {
		if !slices.Contains(s.Tags, sys.SettingsTag) || !sys.ResticSnapshotID(s.ID) {
			continue
		}
		f := FoundSettings{ID: s.ID, Time: s.Time, Host: s.Hostname}
		if s.Summary != nil {
			f.SizeBytes = s.Summary.Size
		}
		found = append(found, f)
	}
	slices.SortStableFunc(found, func(x, y FoundSettings) int { return y.Time.Compare(x.Time) })
	return found, nil
}

// FetchSettings writes one settings backup to w, as a zip archive.
func (m *Manager) FetchSettings(ctx context.Context, a Access, id string, w io.Writer) error {
	er, ok := m.Host.(sys.EnvRunner)
	if !ok {
		return fmt.Errorf("this host can't run restic")
	}
	if !sys.ResticSnapshotID(id) {
		return inputErr("%q isn't a backup's ID", id)
	}
	r := a.repo()
	return er.StreamEnv(ctx, repoEnv(r), w, "restic", append(repoCommon(r), "dump", "--no-lock", "--archive", "zip", id+":/", "/")...)
}
