package restic

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"sort"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/snapshots"
	"packrat/internal/syncs"
	"packrat/internal/sys"
)

// Repositories (owner, 2026-12-16, Phase 13): a restic repository is set
// up once, with its password, keys and certificate, and restic plans pick
// it by name; several plans can share one. Its secrets are restic-<name>.*
// in /etc/packrat/secrets.

// RepoRequest is a change to the repositories.
type RepoRequest struct {
	Action string `json:"action"` // create, set, delete, dismiss (the note)
	config.ResticRepo
	// Password: the repository password; empty on create makes one
	// (shown once), empty on set keeps the saved one.
	Password string `json:"password,omitempty"`
	// KeyID and Key: S3 access key ID and secret, B2 account ID and key,
	// or a REST server's user name and password; empty keeps the saved ones.
	KeyID  string `json:"key_id,omitempty"`
	Key    string `json:"key,omitempty"`
	Region string `json:"region,omitempty"` // S3 (optional; empty: the saved one stays, "none": without one)
	// CACertPEM: a REST server's own certificate (PEM), for Repo.CACert;
	// empty keeps the saved one.
	CACertPEM string `json:"cacert_pem,omitempty"`
	// NoLogin: rest, connect without a login, dropping a saved one (owner,
	// 2026-12-11, #170). Not with KeyID and Key.
	NoLogin bool `json:"no_login,omitempty"`
	// Match: when the repository is created, make it to match this one, so
	// what snapshots copied from there share is stored once (Phase 24).
	Match string `json:"match,omitempty"`
	// Existing: only open a repository that's there, never make one, so a
	// mistyped address isn't taken for a new repository (Borg).
	Existing bool `json:"existing,omitempty"`
	// TrustKey: ssh, the fingerprint of the machine's host key the user
	// checked.
	TrustKey string `json:"trust_key,omitempty"`
	Revision string `json:"revision,omitempty"`
}

// RepoPlan is what a change to a repository will do.
type RepoPlan struct {
	Action   string   `json:"action"`
	Name     string   `json:"name"`
	Commands []string `json:"commands"`
	Pkr      string   `json:"pkr"`
	Notes    []string `json:"notes,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Revision string   `json:"revision"`
	// HostKeys: ssh, the keys a machine Packrat doesn't know shows; one has to
	// be confirmed (trust_key) before saving. PublicKey is Packrat's, for that
	// machine's authorized_keys ("" until it's made).
	HostKeys  []syncs.HostKey `json:"host_keys,omitempty"`
	PublicKey string          `json:"public_key,omitempty"`
	access    *syncs.Access
	cfg       config.Backups
	repo      config.ResticRepo
	install   [][]string
	secrets   map[string]string // path → content
	connect   bool              // open the repository, or create it
	match     *config.ResticRepo
	syncs     *config.Syncs
	read      []config.ResticRepo // the repositories as reviewed: saved only over these
	plans     []config.ResticPlan // the plans as reviewed (one may start using a repository meanwhile)
	// aside: a deleted repository's kept password (path → where it's kept
	// instead) when a new one of that name brings its own (#98).
	aside map[string]string
}

// RepoResult is what ApplyRepo did.
type RepoResult struct {
	OK    bool     `json:"ok"`
	Plan  RepoPlan `json:"plan"`
	Log   []string `json:"log"`
	Error string   `json:"error,omitempty"`
	// Password: a password Packrat made for the repository, shown this
	// once. Without it the backups can't be restored.
	Password string `json:"password,omitempty"`
	// Repository: "created" or "existing".
	Repository string `json:"repository,omitempty"`
}

// RepoView is a repository with the plans that use it.
type RepoView struct {
	config.ResticRepo
	// Revision is what a manual check or unlock sends back as reviewed (#388).
	Revision string   `json:"revision"`
	Where    string   `json:"where"`
	Plans    []string `json:"plans"`
	// Settings: this NAS's settings are backed up to it (Phase 18).
	Settings bool `json:"settings,omitempty"`
	// Region is the saved S3 region.
	Region string `json:"region,omitempty"`
	// LastCheck is the repository's last check (from the job history);
	// LastPrune when it was last pruned.
	LastCheck *snapshots.Run `json:"last_check,omitempty"`
	LastPrune *time.Time     `json:"last_prune,omitempty"`
	NextCheck *time.Time     `json:"next_check,omitempty"`
}

// usedBy lists the plans that pick a repository.
func usedBy(cfg config.Backups, name string) []string {
	out := []string{}
	for _, p := range cfg.Restic {
		if p.Repository == name {
			out = append(out, p.Name)
		}
	}
	return out
}

// repoEnv is a repository's credentials file ("" for a folder).
func repoEnv(r config.ResticRepo) string {
	if r.Repo.Kind == "local" || r.Repo.Kind == "linked" {
		return ""
	}
	return sys.ResticEnvPath(r.Name)
}

// repoCommon is the start of every restic command on a repository.
func repoCommon(r config.ResticRepo) []string {
	c := []string{"-r", RepoArg(r.Repo), "--password-file", sys.ResticPasswordFile(r.Name), "--cache-dir", sys.ResticCache}
	if x := r.Repo.Reached; r.Repo.Kind == "linked" {
		c = append(c, sys.CopiesResticOption(x.Name, x.User, x.Host, x.Port)...)
	}
	return c
}

// PlanRepo works out a change to a repository. Allowed in read-only mode.
func (m *Manager) PlanRepo(ctx context.Context, q RepoRequest) (*RepoPlan, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	before := ""
	i := slices.IndexFunc(cfg.Repos, func(r config.ResticRepo) bool { return r.Name == q.Name })
	if i >= 0 {
		b, _ := json.Marshal(cfg.Repos[i])
		before = string(b)
	}
	read := slices.Clone(cfg.Repos)
	cfg.Repos = slices.Clone(cfg.Repos)
	pl := &RepoPlan{Action: q.Action, Name: q.Name, Commands: []string{}, secrets: map[string]string{}, read: read, plans: slices.Clone(cfg.Restic)}
	switch q.Action {
	case "dismiss":
		if cfg.ResticNote == "" {
			return nil, inputErr("there is no note to dismiss")
		}
		cfg.ResticNote = ""
		pl.Pkr = ""
	case "create", "set":
		r := q.ResticRepo
		if q.Action == "create" {
			if i >= 0 {
				return nil, inputErr("there is already a repository called %s", q.Name)
			}
			r.Created = m.now().UTC().Format(time.RFC3339)
		} else {
			if i < 0 {
				return nil, inputErr("there is no repository %s", q.Name)
			}
			r.Created = cfg.Repos[i].Created
		}
		if !sys.SyncName(r.Name) {
			return nil, inputErr("%q can't be a repository name: lowercase letters, digits and -, up to 31", r.Name)
		}
		if r.Name == sys.RecoveryName {
			return nil, inputErr("Packrat uses the name %s itself, to restore its settings: pick another", r.Name)
		}
		if err := m.validRepo(&r.Repo); err != nil {
			return nil, err
		}
		if i >= 0 && cfg.Repos[i].Repo.Program != r.Repo.Program {
			return nil, inputErr("%s is a %s repository: another program can't read it. Add a new repository instead", r.Name, Title(cfg.Repos[i].Repo))
		}
		prog := of(r.Repo)
		// the plans that use it back up folders it mustn't be inside
		for _, p := range cfg.Restic {
			if p.Repository != r.Name || r.Repo.Kind != "local" {
				continue
			}
			for _, s := range p.Sources {
				if r.Repo.Path == s || strings.HasPrefix(r.Repo.Path, s+"/") {
					return nil, inputErr("the repository can't be inside a folder the plan %s backs up (%s)", p.Name, s)
				}
			}
		}
		if r.Repo.Kind == "local" || r.Repo.Kind == "rclone" {
			syncs, err := m.Store.Syncs()
			if err != nil {
				return nil, err
			}
			pl.syncs = &syncs
			for _, j := range syncs.Rclone {
				if j.OverlapsRepo(r.Repo) {
					return nil, inputErr("the repository overlaps the sync folder for %s", j.Name)
				}
			}
			for _, j := range syncs.Rsync {
				if j.OverlapsRepo(r.Repo) {
					return nil, inputErr("the repository overlaps the folder the sync job %s pulls into", j.Name)
				}
			}
		}
		repoChanged := i < 0 || RepoArg(cfg.Repos[i].Repo) != RepoArg(r.Repo) || cfg.Repos[i].Repo.CACert != r.Repo.CACert
		if _, err := m.Host.Run(ctx, prog.name(), prog.version()...); err != nil {
			pl.install = m.Platform.InstallSteps(prog.pkg())
			for _, c := range pl.install {
				pl.Commands = append(pl.Commands, strings.Join(c, " "))
			}
			pl.Notes = append(pl.Notes, "Installs "+prog.title()+" (from EPEL on EL10).")
		}
		if err := m.planPassword(pl, r, i < 0, q.Password, q.Existing); err != nil {
			return nil, err
		}
		if r.Repo.Program == "borg" {
			f := sys.BorgEnvPath(r.Name)
			if old, err := m.Host.ReadFile(f); err != nil || string(old) != sys.BorgEnv(r.Name) {
				pl.secrets[f] = sys.BorgEnv(r.Name)
				pl.Commands = append(pl.Commands, "write Borg's settings to "+f)
			}
		}
		switch r.Repo.Kind {
		case "ssh":
			if err := m.planSSH(ctx, pl, r.Repo, q.TrustKey); err != nil {
				return nil, err
			}
		case "rclone":
			if old, err := m.Host.ReadFile(sys.ResticEnvPath(r.Name)); err != nil || string(old) != rcloneEnv {
				pl.secrets[sys.ResticEnvPath(r.Name)] = rcloneEnv
				pl.Commands = append(pl.Commands, "point restic's rclone at Packrat's remotes in "+sys.ResticEnvPath(r.Name))
			}
		case "rest":
			var was *config.ResticRepo
			if i >= 0 {
				was = &cfg.Repos[i]
			}
			if err := m.planRest(pl, r, was, q); err != nil {
				return nil, err
			}
		case "s3", "b2":
			b, _ := m.Host.ReadFile(sys.ResticEnvPath(r.Name))
			saved := envValue(string(b), "AWS_DEFAULT_REGION")
			if r.Repo.Kind == "s3" && q.Region == "" {
				q.Region = saved
			}
			if q.Region == "none" {
				q.Region = ""
			}
			if r.Repo.Kind == "s3" && q.KeyID == "" && q.Key == "" && q.Region != saved { // the region alone: the saved keys stay
				q.KeyID, q.Key = envValue(string(b), "AWS_ACCESS_KEY_ID"), envValue(string(b), "AWS_SECRET_ACCESS_KEY")
			}
			if q.KeyID != "" || q.Key != "" {
				if q.KeyID == "" || q.Key == "" || strings.ContainsAny(q.KeyID+q.Key+q.Region, "\n\x00 ") {
					return nil, inputErr("give both the key ID and the key, each on one line without spaces")
				}
				env := map[string]string{"s3": "AWS_ACCESS_KEY_ID=" + q.KeyID + "\nAWS_SECRET_ACCESS_KEY=" + q.Key + "\n", "b2": "B2_ACCOUNT_ID=" + q.KeyID + "\nB2_ACCOUNT_KEY=" + q.Key + "\n"}[r.Repo.Kind]
				if r.Repo.Kind == "s3" && q.Region != "" {
					env += "AWS_DEFAULT_REGION=" + q.Region + "\n"
				}
				pl.secrets[sys.ResticEnvPath(r.Name)] = env
				pl.Commands = append(pl.Commands, "write the access keys to "+sys.ResticEnvPath(r.Name)+" (root only)")
			} else if b, err := m.Host.ReadFile(sys.ResticEnvPath(r.Name)); err != nil || envValue(string(b), map[string]string{"s3": "AWS_ACCESS_KEY_ID", "b2": "B2_ACCOUNT_ID"}[r.Repo.Kind]) == "" {
				// the saved file may be another kind's (a repository moved from a REST server or rclone)
				return nil, inputErr("give the %s for the repository", map[string]string{"s3": "S3 access key ID and secret key", "b2": "B2 account ID (or key ID) and application key"}[r.Repo.Kind])
			}
		}
		// new keys are tried too: a typo must not replace the working ones (#101)
		if q.Match != "" && r.Repo.Program != "" {
			return nil, inputErr("only a restic repository is made to match another one")
		}
		if q.Match != "" {
			o, ok := cfg.Repo(q.Match)
			if !ok || o.Repo.Kind == "linked" || o.Repo.Program != "" || q.Match == r.Name {
				return nil, inputErr("there is no restic repository %s to match", q.Match)
			}
			if q.Action != "create" {
				return nil, inputErr("a repository can only be made to match another one when it's added")
			}
			pl.match = &o
			if sys.NeedsRclone(RepoArg(o.Repo), RepoArg(r.Repo)) {
				if _, err := m.Host.Run(ctx, "rclone", "version"); err != nil {
					steps := m.Platform.InstallSteps("rclone")
					pl.install = append(pl.install, steps...)
					for _, c := range steps {
						pl.Commands = append(pl.Commands, strings.Join(c, " "))
					}
					pl.Notes = append(pl.Notes, "Installs rclone: restic takes the keys of one account at a time, so it reads "+q.Match+" through it.")
				}
			}
			pl.Notes = append(pl.Notes, "A new repository is made to match "+q.Match+", so what two snapshots share is stored once there too. One that exists already stays as it is.")
		}
		if repoChanged || q.Password != "" || q.KeyID != "" || q.CACertPEM != "" || q.NoLogin {
			pl.connect = true
			pl.Commands = append(pl.Commands, connectLine(r, pl.match, q.Existing))
		}
		if i >= 0 {
			cfg.Repos[i] = r
		} else {
			cfg.Repos = append(cfg.Repos, r)
		}
		pl.repo = r
		pl.Pkr = repoPkr(q.Action, r)
		if q.Match != "" {
			pl.Pkr += " --match " + q.Match
		}
		if q.Existing {
			pl.Pkr += " --existing"
			if q.Password != "" {
				pl.Pkr += " --password"
			}
		}
		users := usedBy(cfg, r.Name)
		switch {
		case q.Action == "create":
			pl.Notes = append(pl.Notes, "Sets up "+r.Name+" at "+Where(r.Repo)+". Plans pick it under Where it goes, and share it: "+prog.title()+" stores what they have in common once.")
		case repoChanged && len(users) > 0:
			pl.Notes = append(pl.Notes, "The plans "+strings.Join(users, ", ")+" back up to the new place from their next run.")
		}
		if i >= 0 && cfg.SettingsUses(r.Name) && (repoChanged || q.Password != "" || q.KeyID != "" || q.NoLogin) {
			pl.Notes = append(pl.Notes, "This NAS's settings are backed up here too: a recovery sheet saved before this change no longer opens the backup. Save a new one afterwards.")
		}
		if r.Repo.AppendOnly && r.Repo.Program == "borg" {
			pl.Notes = append(pl.Notes, "The server is append-only: the plans that use it keep every archive, and Packrat never runs prune or compact there. Someone with a stolen key could still mark archives as deleted, which has to be undone on that machine, before anything else writes there without that limit.")
		} else if r.Repo.AppendOnly {
			pl.Notes = append(pl.Notes, "The server is append-only: the plans that use it keep every snapshot, and Packrat never runs forget or prune there.")
		}
		if r.Repo.Kind == "rest" && strings.HasPrefix(r.Repo.URL, "http://") {
			pl.Warnings = append(pl.Warnings, "Plain http:// isn't protected on the network: restic encrypts the backups themselves, but a login can be read on the way. Use https:// unless the server is on a network you trust.")
		}
		if r.Repo.Kind == "local" {
			pl.Warnings = append(pl.Warnings, "A repository on this NAS protects against deleted files and mistakes, not against losing the NAS. Keep a copy elsewhere too ("+map[bool]string{true: "another machine", false: "S3 or B2"}[r.Repo.Program == "borg"]+", or a sync job).")
		}
	case "delete":
		if i < 0 {
			return nil, inputErr("there is no repository %s", q.Name)
		}
		if users := usedBy(cfg, q.Name); len(users) > 0 {
			return nil, inputErr("%s is used by the plans %s: delete them or move them to another repository first", q.Name, strings.Join(users, ", "))
		}
		if l := copiesOf(cfg, q.Name); len(l) > 0 {
			return nil, inputErr("%s is used by the copy %s: stop that first (pkr restic copy delete)", q.Name, strings.Join(l, ", "))
		}
		if cfg.SettingsUses(q.Name) {
			return nil, inputErr("this NAS's settings are backed up to %s: pick another repository for them, or turn that off, first (Backups › Settings)", q.Name)
		}
		pl.Pkr = "pkr " + Command(cfg.Repos[i].Repo) + " repo remove " + q.Name
		cfg.Repos = slices.Delete(cfg.Repos, i, i+1)
		pl.Notes = append(pl.Notes, "Packrat stops using "+q.Name+". The repository and its snapshots stay where they are, and so do its password and keys in "+sys.SecretsDir+": keep the password if you may need to restore.")
	default:
		return nil, inputErr("unknown action %q (create, set, delete)", q.Action)
	}
	pl.cfg = cfg
	// when a repository was made isn't part of the review: a slow review
	// still applies (#323)
	repos := slices.Clone(cfg.Repos)
	for k := range repos {
		repos[k].Created = ""
	}
	h := sha256.New()
	b, _ := json.Marshal([]any{pl.Action, pl.Name, pl.Commands, pl.Pkr, pl.Notes, pl.Warnings, repos, cfg.ResticNote, before})
	h.Write(b)
	pl.Revision = hex.EncodeToString(h.Sum(nil))[:16]
	return pl, nil
}

// connectLine is how a repository is opened, or made.
func connectLine(r config.ResticRepo, match *config.ResticRepo, existing bool) string {
	prog := of(r.Repo)
	open := prog.name() + " -r " + RepoArg(r.Repo) + " cat config"
	if r.Repo.Program != "" {
		open = line(prog, prog.open(r))
	}
	if existing {
		return open + "   (it has to be there: nothing is made)"
	}
	init := prog.name() + " init"
	if match != nil {
		init += " --copy-chunker-params --from-repo " + RepoArg(match.Repo)
	}
	return open + "   (the repository exists: use it; it doesn't: " + init + ")"
}

// planSSH gets the way to another machine ready: Packrat's key, and that
// machine's host key, which the user confirms once.
func (m *Manager) planSSH(ctx context.Context, pl *RepoPlan, r config.Repo, trust string) error {
	if m.SSH == nil {
		return inputErr("SSH to other machines isn't available")
	}
	a, err := m.SSH.SSHAccess(ctx, r.Host, r.Port, r.User, trust)
	if err != nil {
		return inputErr("%s", strings.TrimPrefix(err.Error(), ErrInput.Error()+": "))
	}
	pl.access, pl.HostKeys, pl.PublicKey = a, a.HostKeys, m.SSH.PublicKey()
	for _, c := range a.Cmds {
		pl.Commands = append(pl.Commands, strings.Join(c, " "))
	}
	if a.KnownHost != "" {
		pl.Commands = append(pl.Commands, "add the host key to "+sys.SyncKnownHosts)
	}
	pl.Notes, pl.Warnings = append(pl.Notes, a.Notes...), append(pl.Warnings, a.Warnings...)
	return nil
}

// makeAccess makes the key and saves the host key a review has. Both stay
// when the repository can't be opened yet: that machine may still have to be
// given the key.
func (m *Manager) makeAccess(ctx context.Context, pl *RepoPlan, r config.Repo, log *[]string) error {
	a := pl.access
	if !a.Trusted {
		return fmt.Errorf("Packrat doesn't know %s yet: confirm its host key first (nothing was changed)", r.Host)
	}
	for _, c := range a.Cmds {
		*log = append(*log, "$ "+strings.Join(c, " "))
		if _, err := m.Host.Run(ctx, c[0], c[1:]...); err != nil {
			return fmt.Errorf("making Packrat's SSH key: %w (nothing was saved)", err)
		}
	}
	if a.KnownHost != "" {
		old, err := m.Host.ReadFile(sys.SyncKnownHosts)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("reading %s: %w (nothing was saved)", sys.SyncKnownHosts, err)
		}
		if err := m.Host.WriteFile(sys.SyncKnownHosts, append(old, []byte(a.KnownHost+"\n")...)); err != nil {
			return fmt.Errorf("writing %s: %w (nothing was saved)", sys.SyncKnownHosts, err)
		}
		*log = append(*log, "~ "+sys.SyncKnownHosts)
	}
	return nil
}

// initCmd creates a repository, matching another one's way of cutting files
// if it's a second copy of that (Phase 24).
func initCmd(r config.ResticRepo, match *config.ResticRepo) []string {
	c := append(repoCommon(r), "init")
	if match != nil {
		c = append(c, "--copy-chunker-params", "--from-password-file", sys.ResticPasswordFile(match.Name))
	}
	return c
}

func (m *Manager) initRepo(ctx context.Context, r config.ResticRepo, match *config.ResticRepo) error {
	if match == nil {
		_, err := m.Host.RunEnv(ctx, repoEnv(r), "restic", initCmd(r, nil)...)
		return err
	}
	two, ok := m.Host.(CopyRunner)
	if !ok {
		return errors.New("this host can't open two repositories at once")
	}
	return two.ResticTwo(ctx, sys.ResticFrom{Name: match.Name, Repo: RepoArg(match.Repo)}, io.Discard, initCmd(r, match)...)
}

// planPassword adds the repository password to a plan: a given one, the
// one a deleted repository of this name left (never written over, #40),
// or a new one made at apply (shown once).
func (m *Manager) planPassword(pl *RepoPlan, r config.ResticRepo, isNew bool, password string, existing bool) error {
	f := of(r.Repo).password(r.Name)
	switch {
	case password != "":
		if strings.ContainsAny(password, "\n\x00") || (len(password) < 8 && !existing) { // an existing one has the password it has
			return inputErr("the repository password needs at least 8 characters on one line")
		}
		if isNew {
			kept, err := m.Host.ReadFile(f)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				// it may be a deleted repository's only copy: a file that
				// can't be read is never taken for one that isn't there (#322)
				return fmt.Errorf("reading the repository password in %s, which an earlier repository or plan called %s may have left: %w (nothing was changed)", f, r.Name, err)
			}
			if err == nil && strings.TrimSpace(string(kept)) != "" && string(kept) != password+"\n" {
				// the only copy of an earlier repository's key: never write over it
				to, have, err := m.keptName(f, kept)
				if err != nil {
					return err
				}
				if !have {
					pl.aside = map[string]string{f: to}
					pl.Commands = append(pl.Commands, "keep the earlier repository password as "+to+" (root only)")
				}
				pl.Notes = append(pl.Notes, "An earlier repository or plan called "+r.Name+" left its password in "+f+". It is kept as "+to+": you need it to restore from that repository.")
			}
		}
		pl.secrets[f] = password + "\n"
		pl.Commands = append(pl.Commands, "write the repository password to "+f+" (root only)")
	case isNew:
		_, err := m.Host.ReadHead(f, 1)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			// never make a new password over one that can't be read (#322)
			return fmt.Errorf("reading the repository password in %s, which an earlier repository or plan called %s may have left: %w (nothing was changed)", f, r.Name, err)
		}
		if err != nil && existing {
			return inputErr("give the password of the repository that's there")
		}
		if err == nil {
			// a deleted repository of this name left its password: never
			// replace the only copy (#40)
			pl.Notes = append(pl.Notes, "Uses the repository password kept in "+f+" from the earlier repository or plan called "+r.Name+". Give --password (or type one) to use another.")
		} else {
			pl.secrets[f] = "" // made at apply
			pl.Commands = append(pl.Commands, "make a repository password in "+f+" (root only; shown once)")
		}
	}
	return nil
}

func repoPkr(action string, r config.ResticRepo) string {
	verb := map[string]string{"create": "add", "set": "set"}[action]
	s := "pkr " + Command(r.Repo) + " repo " + verb + " " + r.Name + " --repo " + RepoArg(r.Repo)
	if r.Repo.Kind == "s3" || r.Repo.Kind == "b2" {
		s += " --keys"
	}
	if r.Repo.AppendOnly {
		s += " --append-only"
	}
	if r.Repo.CACert {
		s += " --cacert server.crt"
	}
	return s
}

// ApplyRepo runs the reviewed change. Managing mode is checked by the
// caller and again by the host.
func (m *Manager) ApplyRepo(ctx context.Context, q RepoRequest) (*RepoResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	pl, err := m.PlanRepo(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" {
		return nil, inputErr("apply needs the revision of the plan you reviewed")
	}
	if q.Revision != pl.Revision {
		return nil, ErrStale
	}
	res := &RepoResult{Plan: *pl, OK: true, Log: []string{}}
	fail := func(msg string) (*RepoResult, error) { res.OK, res.Error = false, msg; return res, nil }
	if pl.access != nil {
		if err := m.makeAccess(ctx, pl, pl.repo.Repo, &res.Log); err != nil {
			return fail(err.Error())
		}
	}
	paths := make([]string, 0, len(pl.secrets))
	for p := range pl.secrets {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	// The secrets as they were, put back if the repository can't be opened
	// with the new ones: a mistyped password must not replace the working
	// one (#40). Each is read before anything is written: only a file that
	// isn't there may go without a copy (#322).
	old := map[string][]byte{}
	for _, p := range paths {
		b, err := m.Host.ReadFile(p)
		switch {
		case err == nil:
			old[p] = b
		case !errors.Is(err, fs.ErrNotExist):
			return fail("reading " + p + " to keep a copy: " + err.Error() + " (nothing was changed)")
		}
	}
	for _, c := range pl.install {
		res.Log = append(res.Log, "$ "+strings.Join(c, " "))
		if _, err := m.Host.Run(ctx, c[0], c[1:]...); err != nil {
			return fail("installing " + Title(pl.repo.Repo) + ": " + err.Error())
		}
	}
	// Any later failure puts them back too, so the plans keep working with
	// the saved credentials (#171).
	restore := func() string {
		var back, lost []string
		for _, p := range paths {
			b, ok := old[p]
			if !ok {
				continue
			}
			if m.Host.WriteFile(p, b) == nil {
				back = append(back, p)
			} else {
				lost = append(lost, p)
			}
		}
		s := ""
		if len(back) > 0 {
			s += "; the saved " + strings.Join(back, ", ") + " were put back"
		}
		if len(lost) > 0 {
			s += "; putting back " + strings.Join(lost, ", ") + " failed: the plans may not run until they're fixed"
		}
		return s
	}
	for from, to := range pl.aside {
		if b, ok := old[from]; ok {
			// only ever a new file: an earlier copy is never written over (#323)
			if err := m.Host.WriteNewFile(to, b); err != nil {
				return fail("keeping the earlier password as " + to + ": " + err.Error() + " (nothing was changed)")
			}
			res.Log = append(res.Log, "~ "+to)
		}
	}
	for _, p := range paths {
		data := pl.secrets[p]
		if data == "" {
			if res.Password, err = newPassword(); err != nil {
				return nil, err
			}
			data = res.Password + "\n"
		}
		if err := m.Host.WriteFile(p, []byte(data)); err != nil {
			return fail("writing " + p + ": " + err.Error() + " (nothing was saved" + restore() + ")")
		}
		res.Log = append(res.Log, "~ "+p)
	}
	if pl.connect {
		r := pl.repo
		// restic retries an endpoint that doesn't answer for many minutes:
		// a wrong address must fail here, not hang the change.
		cctx, cancel := context.WithTimeout(ctx, connectTimeout)
		defer cancel()
		prog := of(r.Repo)
		late := func(err error) string {
			var ee *sys.ExitError
			if errors.As(err, &ee) && prog.said(ee.Stderr) != "" {
				return prog.said(ee.Stderr)
			}
			if cctx.Err() != nil {
				return fmt.Sprintf("the repository didn't answer within %s: check the address, bucket and keys", connectTimeout)
			}
			return prog.words(err)
		}
		c := prog.open(r)
		res.Log = append(res.Log, "$ "+line(prog, c))
		_, err := m.Host.RunEnv(cctx, prog.env(r), prog.name(), c...)
		there := err == nil || !prog.absent(err) || cctx.Err() != nil
		switch {
		case err == nil:
			res.Repository = "existing"
			res.Log = append(res.Log, "The repository exists: Packrat uses it.")
		case !there && !q.Existing:
			if r.Repo.Program == "" {
				c = initCmd(r, pl.match)
				res.Log = append(res.Log, "$ restic "+strings.Join(c, " "))
				err = m.initRepo(cctx, r, pl.match)
			} else {
				c = prog.create(r)
				res.Log = append(res.Log, "$ "+line(prog, c))
				_, err = m.Host.RunEnv(cctx, prog.env(r), prog.name(), c...)
			}
			if err != nil {
				return fail("creating the repository: " + late(err) + restore())
			}
			res.Repository = "created"
			if res.Password == "" && q.Password == "" {
				// one kept from an earlier try, which may never have been shown
				// (that try couldn't reach the server): it opens a new repository
				// now, so it's shown
				if b, err := m.Host.ReadFile(prog.password(r.Name)); err == nil {
					res.Password = strings.TrimSpace(string(b))
				}
			}
		default:
			why := late(err)
			if pl.access != nil && m.SSH.PublicKey() != "" && strings.Contains(why, "refused Packrat's SSH key") {
				why += " Packrat's key is: " + m.SSH.PublicKey()
			}
			if r := restore(); r != "" {
				return fail("opening the repository: " + why + " (nothing was saved" + r + ")")
			}
			return fail("opening the repository: " + why + " (nothing was saved; the password and keys were written to " + sys.SecretsDir + ")")
		}
	}
	update := func(b *config.Backups) (bool, error) {
		if !config.SamePlans(b.Repos, pl.read) || !config.SamePlans(b.Restic, pl.plans) {
			return false, config.ErrPlansChanged
		}
		b.Repos, b.ResticNote = pl.cfg.Repos, pl.cfg.ResticNote
		return true, nil
	}
	if pl.syncs == nil {
		err = m.Store.UpdateBackups(update)
	} else {
		err = m.Store.UpdateLinked(func(y config.Syncs, b *config.Backups) (*config.Syncs, bool, error) {
			if !config.SamePlans(y.Rclone, pl.syncs.Rclone) || !config.SamePlans(y.Rsync, pl.syncs.Rsync) {
				return nil, false, config.ErrJobChanged
			}
			save, err := update(b)
			return nil, save, err
		})
	}
	if err != nil {
		msg := "saving backups.toml: " + err.Error() + " (nothing was saved" + restore()
		if res.Repository == "created" {
			msg += "; the repository " + Title(pl.repo.Repo) + " just created at " + Where(pl.repo.Repo) + " isn't used"
		}
		return fail(msg + ")")
	}
	res.Log = append(res.Log, "~ /etc/packrat/backups.toml")
	m.forgetAll()
	return res, nil
}

// forgetAll drops every cached snapshot list (a repository changed).
func (m *Manager) forgetAll() {
	m.plans.Reset()
	m.repos.Reset()
}
