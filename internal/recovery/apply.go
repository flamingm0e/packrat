package recovery

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"packrat/internal/accounts"
	"packrat/internal/config"
	"packrat/internal/manage"
	"packrat/internal/shares"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// job is one run's view of the restore. Each step reads this system anew:
// what an earlier run did is here already, and is skipped.
type job struct {
	m *Manager
	c *run
	b *Backup
	h Here
	r *Review
}

type step struct {
	key, title string
	do         func(j *job, ctx context.Context) (string, error)
}

func steps() []step {
	return []step{
		{groupPackages, "Packages", (*job).packages},
		{GroupPools, "Pools", (*job).pools},
		{GroupUsers, "Users", (*job).users},
		{GroupShares, "Shares", (*job).shares},
		{GroupJobs, "Plans and jobs", (*job).plans},
		{GroupStacks, "Stacks", (*job).stacks},
		{GroupNotify, "Notifications", (*job).notify},
		{GroupRemote, "Remote access", (*job).remote},
		// last: with an admin here, first-run setup's code is over
		{GroupAdmin, "Admin login", (*job).admin},
	}
}

func stepRows() []Step {
	var out []Step
	for _, s := range steps() {
		out = append(out, Step{Key: s.key, Title: s.title, State: "waiting"})
	}
	return out
}

func (m *Manager) run(ctx context.Context, c *run) {
	outcome, result := m.restore(ctx, c)
	m.runMu.Lock()
	defer m.runMu.Unlock()
	c.p.Over, c.p.Outcome, c.p.Result = true, outcome, result
	m.save(c)
	c.over = true
}

func (m *Manager) restore(ctx context.Context, c *run) (outcome, result string) {
	defer func() {
		if p := recover(); p != nil {
			outcome, result = "error", fmt.Sprintf("The restore stopped: %v. What is done stays; run it again to go on", p)
		}
	}()
	b, err := m.backup()
	if err != nil {
		return "error", err.Error()
	}
	var ch Choices
	if err := readJSON(filepath.Join(m.Dir, "choices.json"), &ch); err != nil {
		return "error", "reading what was chosen in the review: " + err.Error()
	}
	bad := 0
	for i, s := range steps() {
		m.runMu.Lock()
		stop := c.stop
		m.runMu.Unlock()
		if stop {
			return "warn", "Stopped before " + s.title + ". What is done stays; run it again to go on"
		}
		h, err := m.look(ctx, b)
		if err != nil {
			return "error", "reading this system: " + err.Error()
		}
		h.Ran = !slices.Contains([]string{groupPackages, GroupPools}, s.key)
		r, err := MakeReview(b, h, ch)
		if err != nil {
			return "error", err.Error()
		}
		g := r.Group(s.key)
		if s.key != groupPackages && (g == nil || g.State == Left) {
			m.set(c, i, "done", map[bool]string{true: "None", false: "Left out"}[g == nil])
			continue
		}
		m.set(c, i, "running", "")
		m.logf(c, "── %s", s.title)
		text, err := s.do(&job{m: m, c: c, b: b, h: h, r: r}, ctx)
		if err != nil {
			bad++
			for _, l := range strings.Split(err.Error(), "\n") {
				m.logf(c, "! %s", l)
				m.runMu.Lock()
				c.p.Problems = append(c.p.Problems, s.title+": "+l)
				m.runMu.Unlock()
			}
			m.set(c, i, "failed", text)
			continue
		}
		m.set(c, i, "done", text)
	}
	if bad > 0 {
		return "warn", fmt.Sprintf("Restored, but %s didn't work completely: see what's left. Running it again skips what is done", count(bad, "part", "parts"))
	}
	return "ok", "Restored the settings of " + b.Info.Host + ". Its jobs are paused"
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func (j *job) log(f string, a ...any) { j.m.logf(j.c, f, a...) }

// want lists the names to make in a group, of one kind.
func (j *job) want(group, kind string) []string {
	var out []string
	if g := j.r.Group(group); g != nil {
		for _, i := range g.Items {
			if i.Kind == kind && i.State == Restored {
				out = append(out, i.Name)
			}
		}
	}
	return out
}

func done(n, wanted int, one, many string) string {
	if wanted == 0 {
		return "Already here"
	}
	return count(n, one, many)
}

func trim(err error) error {
	return errors.New(strings.TrimPrefix(err.Error(), "invalid request: "))
}

// ---- Files ---------------------------------------------------------------

// copyIn writes files of the backup that aren't here yet, at their own path.
func (j *job) copyIn(paths ...string) error {
	var errs []error
	for _, p := range paths {
		b, err := os.ReadFile(j.b.Path(p))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil {
			if _, e := j.m.Host.ModTime(p); e == nil {
				continue // this system's own stays
			}
			err = j.m.Host.WriteFile(p, b)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p, err))
			continue
		}
		j.log("~ %s", p)
	}
	return errors.Join(errs...)
}

// in lists the backup's plain files directly in a folder.
func (j *job) in(dir string, keep func(name string) bool) []string {
	var out []string
	es, _ := os.ReadDir(j.b.Path(dir))
	for _, e := range es {
		if e.Type().IsRegular() && keep(e.Name()) {
			out = append(out, dir+"/"+e.Name())
		}
	}
	return out
}

// ---- Pools -----------------------------------------------------------------

func (b *Backup) record(name string) (config.ManagedPool, bool) {
	recs, _ := b.Store.Pools()
	i := slices.IndexFunc(recs, func(p config.ManagedPool) bool { return p.Name == name })
	if i < 0 {
		return config.ManagedPool{}, false
	}
	return recs[i], true
}

// poolOptions is today's import (or adoption) that brings a pool back.
func poolOptions(b *Backup, h Here, r *Review, name string) (manage.Options, error) {
	rec, ok := b.record(name)
	if !ok {
		return manage.Options{}, fmt.Errorf("%s isn't in the backup", name)
	}
	was, _ := b.machinePool(rec)
	p, ok := findPool(h.Pools, rec, was)
	if c, gone, some := findSnap(h.Found, rec); !ok && some && gone == 0 {
		p, ok = c.Pool, true
	}
	if !ok {
		return manage.Options{}, fmt.Errorf("%s isn't here", name)
	}
	maint := rec.Maintenance != "off"
	o := manage.Options{Action: "import", Pool: p.ID, Alerts: &rec.Alerts, Maintenance: &maint}
	if p.Imported {
		o.Action = "adopt"
		return o, nil
	}
	switch rec.Engine {
	case "zfs":
		o.LoadKeys = true
		o.ReadOnly = rec.Maintenance == "read-only"
		if p.Name != name {
			o.As = name
		}
		// only as answered
		o.Force = slices.ContainsFunc(r.Questions, func(q Question) bool { return q.ID == "force:"+name && q.Answer == "yes" })
	case "mdadm", "btrfs":
		o.Persist = true
		if rec.Engine == "mdadm" {
			o.As = name
		}
		if o.Mount = rec.Mount; o.Mount == "" {
			o.Mount = was.Mountpoint
		}
	case "snapraid":
		o.As = name
		// an adopted pool's record has no folder: it's where it was mounted
		if o.Mount = rec.Mount; o.Mount == "" {
			o.Mount = was.Mountpoint
		}
		if b.Machine.SnapRAIDConf != "" {
			o.Source, o.Config, o.ConfigName = "upload", b.Machine.SnapRAIDConf, "snapraid.conf"
		}
	}
	return o, nil
}

// groupPackages is a step only: what it installs is for the other groups.
const groupPackages = "packages"

// packages says what is still missing: a job before this one installed it.
func (j *job) packages(ctx context.Context) (string, error) {
	n, err := j.m.packages(ctx, j.b, j.r)
	if err != nil {
		return "", err
	}
	var errs []error
	for _, x := range n.Missing {
		why := "see the install's job"
		if n.Cannot != "" {
			why = n.Cannot
		}
		errs = append(errs, fmt.Errorf("%s isn't installed (%s): %s", x.Name, x.Why, why))
	}
	return map[bool]string{true: "all here"}[len(errs) == 0], errors.Join(errs...)
}

func (j *job) pools(ctx context.Context) (string, error) {
	// paused before it's here: without a record a pool has a schedule
	if err := j.pauseMaintenance(j.want(GroupPools, "pool")); err != nil {
		return "", fmt.Errorf("pausing the pools' maintenance: %w", err)
	}
	// the keys of encrypted datasets first: the import unlocks them
	err := j.copyIn(j.in(sys.KeysDir, func(n string) bool {
		return !strings.HasPrefix(n, path.Base(sys.SyncKey)) && !sys.IsCopiesKey(sys.KeysDir+"/"+n)
	})...)
	errs := []error{err}
	names, n := j.want(GroupPools, "pool"), 0
	for _, name := range names {
		o, err := poolOptions(j.b, j.h, j.r, name)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		pl, err := j.m.Pools.Plan(ctx, o)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, trim(err)))
			continue
		}
		o.Revision = pl.Revision
		res, err := j.m.Pools.Apply(ctx, o, "restore")
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, trim(err)))
			continue
		}
		for _, l := range res.Log {
			j.log("%s", l.Op)
			if l.Error != "" {
				errs = append(errs, fmt.Errorf("%s: %s", name, l.Error))
			}
		}
		if res.Summary != "" {
			j.log("%s", res.Summary)
		}
		if res.OK {
			n++
		}
	}
	g, missing := j.r.Group(GroupPools), 0
	for _, i := range g.Items {
		if i.State == Missing {
			missing++
		}
	}
	text := done(n, len(names), "imported", "imported")
	if missing > 0 {
		text += fmt.Sprintf(", %d missing", missing)
	}
	return text, errors.Join(errs...)
}

// ---- Users -----------------------------------------------------------------

func (j *job) account(ctx context.Context, q accounts.Request) error {
	pl, err := j.m.Accounts.Plan(ctx, q)
	if err != nil {
		return trim(err)
	}
	q.Revision = pl.Revision
	res, err := j.m.Accounts.Apply(ctx, q)
	if err != nil {
		return trim(err)
	}
	for _, l := range res.Log {
		j.log("%s", l)
	}
	if !res.OK {
		return errors.New(res.Error)
	}
	return nil
}

func (j *job) run(ctx context.Context, cmd ...string) error {
	j.log("$ %s", strings.Join(cmd, " "))
	_, err := j.m.Host.Run(ctx, cmd[0], cmd[1:]...)
	return err
}

func (j *job) users(ctx context.Context) (string, error) {
	accs, grps, err := j.b.Store.Accounts()
	if err != nil {
		return "", err
	}
	var errs []error
	blocked := map[int]bool{}
	for _, mv := range j.r.Moves(j.h) {
		for _, s := range MoveSteps(mv) {
			if err := j.run(ctx, s...); err != nil {
				errs = append(errs, fmt.Errorf("giving %s number %d: %w", mv.Name, mv.To, err))
				blocked[mv.From] = true
				break
			}
		}
	}
	managedG := map[string]bool{}
	for _, name := range j.want(GroupUsers, "group") {
		g := grps[slices.IndexFunc(grps, func(g config.Group) bool { return g.Name == name })]
		q := accounts.Request{Kind: "group", Action: "create", Name: name, ID: g.GID}
		if _, ok := byName(j.h.Groups, name); ok {
			q = accounts.Request{Kind: "group", Action: "adopt", Name: name}
		}
		if err := j.account(ctx, q); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	_, nowG, err := j.m.Store.Accounts()
	if err != nil {
		return "", errors.Join(append(errs, err)...)
	}
	for _, g := range nowG {
		managedG[g.Name] = true
	}
	names, n, smb := j.want(GroupUsers, "user"), 0, []string{}
	var made []config.Account
	for _, name := range names {
		a := accs[slices.IndexFunc(accs, func(a config.Account) bool { return a.Name == name })]
		if blocked[a.UID] {
			errs = append(errs, fmt.Errorf("%s: number %d is still taken", name, a.UID))
			continue
		}
		groups := []string{}
		for _, g := range a.Groups {
			if managedG[g] {
				groups = append(groups, g)
			}
		}
		var err error
		if _, ok := byName(j.h.Users, name); ok {
			if err = j.account(ctx, accounts.Request{Kind: "user", Action: "adopt", Name: name}); err == nil && len(groups) > 0 {
				err = j.account(ctx, accounts.Request{Kind: "user", Action: "set", Name: name, Groups: &groups})
			}
		} else {
			err = j.account(ctx, accounts.Request{Kind: "user", Action: "create", Name: name, ID: a.UID, FullName: &a.FullName, Service: &a.Service, Groups: &groups})
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			continue
		}
		n++
		made = append(made, a)
		if a.SMB {
			smb = append(smb, name)
		}
	}
	if len(smb) > 0 && exists(j.b.Path(sys.SettingsSamba)) {
		if err := j.samba(ctx, smb); err != nil {
			errs = append(errs, fmt.Errorf("SMB passwords: %w", err))
		}
	}
	// WebDAV passwords are Packrat's own records
	if err := j.m.Store.UpdateAccounts(func(as []config.Account, gs []config.Group) ([]config.Account, []config.Group, error) {
		for _, o := range made {
			if i := slices.IndexFunc(as, func(a config.Account) bool { return a.Name == o.Name }); i >= 0 {
				as[i].WebDAV = o.WebDAV
			}
		}
		return as, gs, nil
	}); err != nil {
		errs = append(errs, err)
	}
	return done(n, len(names), "user", "users"), errors.Join(errs...)
}

// samba gives the restored users their SMB passwords back.
func (j *job) samba(ctx context.Context, names []string) error {
	if !j.h.SMB {
		if err := j.run(ctx, j.m.Platform.InstallCmd(j.m.Platform.SharePackage("smb"))...); err != nil {
			return err
		}
	}
	users, err := os.ReadFile(j.b.Path(sys.SettingsSamba))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var importErr error
	for _, n := range sys.SambaUsers(users) {
		if slices.Contains(names, n) {
			importErr = errors.Join(importErr, j.run(ctx, sys.SambaImport(n)...))
		}
	}
	// what counts is who has a password now
	out, err := j.m.Host.Run(ctx, "pdbedit", "-L")
	if err != nil {
		return errors.Join(importErr, err)
	}
	has := map[string]bool{}
	for _, n := range sys.SambaUsers(out) {
		has[n] = true
	}
	var lost []string
	err = j.m.Store.UpdateAccounts(func(as []config.Account, gs []config.Group) ([]config.Account, []config.Group, error) {
		for i := range as {
			if slices.Contains(names, as[i].Name) {
				if as[i].SMB = has[as[i].Name]; !as[i].SMB {
					lost = append(lost, as[i].Name)
				}
			}
		}
		return as, gs, nil
	})
	if len(lost) > 0 {
		return errors.Join(fmt.Errorf("%s didn't get theirs back: give a new one under Users", strings.Join(lost, ", ")), importErr, err)
	}
	return err
}

// ---- Shares ----------------------------------------------------------------

func (j *job) shares(ctx context.Context) (string, error) {
	old, err := j.b.Store.Shares()
	if err != nil {
		return "", err
	}
	accs, grps, err := j.m.Store.Accounts()
	if err != nil {
		return "", err
	}
	names := j.want(GroupShares, "share")
	rec := old
	rec.Shares = nil
	var errs []error
	for _, s := range old.Shares {
		if !slices.Contains(names, s.Name) {
			continue
		}
		for who := range s.Access {
			g, isG := strings.CutPrefix(who, "@")
			if who == "everyone" || who == "guest" || isG && slices.ContainsFunc(grps, func(x config.Group) bool { return x.Name == g }) ||
				!isG && slices.ContainsFunc(accs, func(x config.Account) bool { return x.Name == who }) {
				continue
			}
			delete(s.Access, who)
			j.log("%s: without %s, who isn't here", s.Name, who)
			if s.SMB.Raw != nil {
				s.SMB.Raw = nil // it names them too: Packrat writes the section
			}
		}
		rec.Shares = append(rec.Shares, s)
	}
	if len(rec.Shares) > 0 {
		q := shares.Request{Action: "restore", Records: &rec}
		pl, err := j.m.Shares.Plan(ctx, q)
		if err != nil {
			return "", trim(err)
		}
		q.Revision = pl.Revision
		res, err := j.m.Shares.Apply(ctx, q)
		if err != nil {
			return "", trim(err)
		}
		for _, l := range res.Log {
			j.log("%s", l)
		}
		if !res.OK {
			return "", errors.New(res.Error)
		}
	}
	// sign-in over SSH: a key for rsync belongs to a share
	olds, _, err := j.b.Store.Accounts()
	if err != nil {
		return "", err
	}
	for _, o := range olds {
		i := slices.IndexFunc(accs, func(a config.Account) bool { return a.Name == o.Name })
		if i < 0 || !o.SFTP && !o.Rsync || accs[i].SFTP || accs[i].Rsync || len(accs[i].Keys) > 0 {
			continue
		}
		if err := j.signin(ctx, o); err != nil {
			errs = append(errs, fmt.Errorf("%s's SSH keys: %w", o.Name, err))
		}
	}
	return done(len(rec.Shares), len(names), "share", "shares"), errors.Join(errs...)
}

func (j *job) signin(ctx context.Context, o config.Account) error {
	now, err := j.m.Store.Shares()
	if err != nil {
		return err
	}
	if err := j.account(ctx, accounts.Request{Kind: "user", Action: "set", Name: o.Name, SFTP: &o.SFTP, Rsync: &o.Rsync}); err != nil {
		return err
	}
	var errs []error
	for _, k := range o.Keys {
		if k.Use == "rsync" && !slices.ContainsFunc(now.Shares, func(s config.Share) bool { return s.Name == k.Share }) {
			errs = append(errs, fmt.Errorf("%s waits for the share %s", k.Name, k.Share))
			continue
		}
		if err := j.account(ctx, accounts.Request{Kind: "user", Action: "set", Name: o.Name,
			AddKey: &accounts.KeyRequest{Name: k.Name, Key: k.Key, Use: k.Use, Share: k.Share, ReadOnly: k.ReadOnly}}); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", k.Name, err))
		}
	}
	return errors.Join(errs...)
}

// ---- Plans and jobs ----------------------------------------------------------

// pause notes what was on, for Resume.
func (j *job) pause(p ...config.PausedJob) error {
	return j.m.Store.UpdateRestored(func(r *config.Restored) error {
		r.Host, r.Backup, r.At = j.b.Info.Host, j.b.Info.Time.UTC().Format(time.RFC3339), tz.Now().UTC().Format(time.RFC3339)
		for _, x := range p {
			if !slices.ContainsFunc(r.Paused, func(y config.PausedJob) bool { return y.Kind == x.Kind && y.Name == x.Name }) {
				r.Paused = append(r.Paused, x)
			}
		}
		return nil
	})
}

func (j *job) plans(ctx context.Context) (string, error) {
	old, err := j.b.Store.Backups()
	if err != nil {
		return "", err
	}
	oldS, err := j.b.Store.Syncs()
	if err != nil {
		return "", err
	}
	want := func(kind, name string) bool { return slices.Contains(j.want(GroupJobs, kind), name) }
	var paused []config.PausedJob
	var off []config.HeldAccess
	n := 0
	take := func(kind, name string, on *bool) bool {
		if !want(kind, name) {
			return false
		}
		n++
		if *on && (kind == "replication" || kind == "bisync") {
			// two systems doing it at once undo each other's work
			off = append(off, config.HeldAccess{Kind: kind, Name: name})
			*on = false
		} else if *on {
			paused = append(paused, config.PausedJob{Kind: kind, Name: name})
			*on = false
		}
		return true
	}
	// secrets first: a plan without its password would make a new one
	repos := j.want(GroupJobs, "repository")
	of := slices.Clone(repos) // and the settings backup's on linked systems
	if old.Settings != nil && want("settings", settingsItem) {
		for _, s := range old.Settings.SystemNames() {
			of = append(of, sys.LinkedRepo(s))
		}
	}
	files := j.in(sys.SecretsDir, func(f string) bool {
		if strings.HasPrefix(f, "rsync-") {
			return true
		}
		return slices.ContainsFunc(of, func(r string) bool {
			return strings.HasPrefix(f, "restic-"+r+".") || strings.HasPrefix(f, "borg-"+r+".")
		})
	})
	files = append(files, sys.SyncKey, sys.SyncKey+".pub", sys.SyncKnownHosts)
	if err := j.copyIn(files...); err != nil {
		return "", err
	}
	if conf, err := os.ReadFile(j.b.Path(sys.RcloneConfig)); err == nil && len(conf) > 0 {
		if added, err := j.m.Remotes.Import(string(conf), nil); err == nil {
			j.log("~ %s   (%s)", sys.RcloneConfig, strings.Join(added, ", "))
		} else if !strings.Contains(err.Error(), "nothing to import") {
			return "", fmt.Errorf("the rclone remotes: %w", err)
		}
	}
	add, addS := config.Backups{}, config.Syncs{}
	settings := false
	for _, p := range old.Snapshots {
		p.Disabled = nil // schedules of the old system
		if take("snapshot", p.Name, &p.Enabled) {
			add.Snapshots = append(add.Snapshots, p)
		}
	}
	for _, r := range old.Repos {
		if slices.Contains(repos, r.Name) {
			n++
			add.Repos = append(add.Repos, r)
		}
	}
	for _, p := range old.Restic {
		if take("restic", p.Name, &p.Enabled) {
			add.Restic = append(add.Restic, p)
		}
	}
	for _, c := range old.Copies {
		if take("restic-copy", c.Name, &c.Enabled) {
			add.Copies = append(add.Copies, c)
		}
	}
	for _, p := range old.Replication {
		if take("replication", p.Name, &p.Enabled) {
			add.Replication = append(add.Replication, p)
		}
	}
	if old.Settings != nil && want("settings", settingsItem) {
		// it has no off switch: Resume turns it on as it was
		settings = true
		n++
		paused = append(paused, config.PausedJob{Kind: "settings", Name: strings.Join(append(slices.Clone(old.Settings.Repositories), old.Settings.SystemNames()...), ",")})
	}
	for _, x := range oldS.Rsync {
		if take("rsync", x.Name, &x.Enabled) {
			addS.Rsync = append(addS.Rsync, x)
		}
	}
	for _, x := range oldS.Rclone {
		kind := "rclone"
		if x.Mode == "bisync" {
			kind = "bisync"
		}
		// a first run again: rclone's own notes of the last one are gone,
		// and a sync shows what it would delete before it does
		x.Checked, x.Resynced = false, false
		if take(kind, x.Name, &x.Enabled) {
			addS.Rclone = append(addS.Rclone, x)
		}
	}
	// noted as paused before they are here: a stop in between loses nothing
	if err := errors.Join(j.pause(paused...), j.off(off...)); err != nil {
		return "", err
	}
	if settings {
		if err := j.hold(heldSettings, old.Settings); err != nil {
			return "", err
		}
	}
	if err := j.m.Store.UpdateSyncs(func(c *config.Syncs) (bool, error) {
		c.Rsync, c.Rclone = append(c.Rsync, addS.Rsync...), append(c.Rclone, addS.Rclone...)
		return true, nil
	}); err != nil {
		return "", err
	}
	if err := j.m.Store.UpdateBackups(func(c *config.Backups) (bool, error) {
		c.Repos, c.Snapshots = append(c.Repos, add.Repos...), append(c.Snapshots, add.Snapshots...)
		c.Copies = append(c.Copies, add.Copies...)
		c.Restic, c.Replication = append(c.Restic, add.Restic...), append(c.Replication, add.Replication...)
		if len(c.Coverage.NotNeeded)+len(c.Coverage.Offsite) == 0 {
			c.Coverage = old.Coverage
		}
		return true, nil
	}); err != nil {
		return "", err
	}
	j.log("~ /etc/packrat/backups.toml, /etc/packrat/syncs.toml   (%d, paused)", n)
	return done(n, n, "restored, paused", "restored, paused"), nil
}
