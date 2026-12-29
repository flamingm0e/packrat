package restic

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/mounts"
	"packrat/internal/remotes"
	"packrat/internal/snapshots"
	"packrat/internal/sys"
)

// The settings backup (Phase 18 part 1; design canvas/nas-recovery): what
// is only on the system disk, sent to restic repositories every day. To
// the jobs, the backup to each repository is a restic plan called
// settings@<repository>, a name no real plan can have; it has the plans'
// steps, schedule and turns.

const settingsPrefix = "settings@"

// SettingsRun is the name of the settings backup to a repository, as jobs
// (task restic) take it.
func SettingsRun(repo string) string { return settingsPrefix + repo }

// SettingsRepo is the repository in such a name.
func SettingsRepo(name string) (string, bool) { return strings.CutPrefix(name, settingsPrefix) }

func isSettings(p config.ResticPlan) bool { _, ok := SettingsRepo(p.Name); return ok }

// allPlans are the restic plans, with the settings backup's.
func allPlans(cfg config.Backups) []config.ResticPlan {
	out := slices.Clone(cfg.Restic)
	if cfg.Settings == nil {
		return out
	}
	for _, n := range cfg.Settings.Places() {
		r, ok := cfg.Repo(n)
		if !ok {
			continue
		}
		out = append(out, config.ResticPlan{Name: SettingsRun(n), Repository: n, Repo: r.Repo, Sources: sys.SettingsSources,
			Every: "daily", Time: cfg.Settings.Time, Enabled: true, Keep: cfg.Settings.Keep})
	}
	return out
}

// settingsCmd is restic backup for the settings: under the NAS's own name,
// and naming each file that changed. A folder that was never made (no
// wallpapers) isn't named, or restic would call the backup incomplete.
func (m *Manager) settingsCmd(p config.ResticPlan) []string {
	a := append(common(p), "backup", "--json", "--verbose=2", "--tag", sys.SettingsTag, "--host", m.host())
	a = append(a, sys.SettingsExcludes...)
	for _, s := range p.Sources {
		if s != sys.SettingsStage && s != "/etc/packrat" {
			if _, err := m.Host.ModTime(s); err != nil {
				continue
			}
		}
		a = append(a, s)
	}
	return a
}

func (m *Manager) backupOf(p config.ResticPlan) []string {
	if isSettings(p) {
		return m.settingsCmd(p)
	}
	return of(p.Repo).backup(p, m.host())
}

func (m *Manager) forgetOf(p config.ResticPlan) []string {
	if isSettings(p) {
		// another NAS may keep its settings in the same repository: only
		// this one's are counted. Together, whatever folders each had.
		return append(append(common(p), "forget", "--tag", sys.SettingsTag, "--host", m.host(), "--group-by", "host"), keepFlags(p.Keep)...)
	}
	return of(p.Repo).forget(p, m.host())
}

// host is the NAS's name, for the snapshots it makes and removes.
func (m *Manager) host() string {
	f := m.Hostname
	if f == nil {
		f = func() string { h, _ := os.Hostname(); return h }
	}
	if h := f(); sys.HostTag(h) {
		return h
	}
	return "packrat"
}

// ---- What goes in it --------------------------------------------------------

// Machine describes the NAS, in machine.json in a settings backup: what a
// restore needs to know and /etc/packrat doesn't say. Nothing in it changes
// from day to day by itself, so an unchanged NAS makes an unchanged file.
type Machine struct {
	Format       int            `json:"format"`
	Hostname     string         `json:"hostname"`
	Distribution string         `json:"distribution"`
	Packrat      string         `json:"packrat"`
	Pools        []MachinePool  `json:"pools"`
	Network      []MachinePort  `json:"network"`
	Stacks       []MachineStack `json:"stacks"`
	SMBUsers     []string       `json:"smb_users"`
	// SnapRAIDConf is /etc/snapraid.conf: its exclude rules are nowhere else.
	SnapRAIDConf string `json:"snapraid_conf,omitempty"`
	// Unknown is what couldn't be read when it was written.
	Unknown []string `json:"unknown,omitempty"`
}

// MachinePool is a pool and its disks.
type MachinePool struct {
	Name       string `json:"name"`
	Engine     string `json:"engine"`
	UUID       string `json:"uuid,omitempty"`
	Filesystem string `json:"filesystem,omitempty"`
	FSUUID     string `json:"filesystem_uuid,omitempty"`
	Mountpoint string `json:"mountpoint,omitempty"`
	// Mounts are its datasets' mount points outside Mountpoint.
	Mounts []string      `json:"mounts,omitempty"`
	Layout string        `json:"layout,omitempty"`
	Disks  []MachineDisk `json:"disks"`
}

// MachineDisk is a pool's disk, by its own identity.
type MachineDisk struct {
	ByID      string `json:"by_id,omitempty"`
	Model     string `json:"model,omitempty"`
	Serial    string `json:"serial,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	Role      string `json:"role,omitempty"`
}

// MachinePort is a network interface's settings.
type MachinePort struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	MAC     string   `json:"mac,omitempty"`
	Mode    string   `json:"mode,omitempty"` // dhcp, static
	Address string   `json:"address,omitempty"`
	Gateway string   `json:"gateway,omitempty"`
	DNS     []string `json:"dns,omitempty"`
	Search  []string `json:"search,omitempty"`
	MTU     int      `json:"mtu,omitempty"`
	Bond    string   `json:"bond,omitempty"`
	Members []string `json:"members,omitempty"`
	Parent  string   `json:"parent,omitempty"`
	VLAN    int      `json:"vlan,omitempty"`
}

// MachineStack is a stack whose compose files are in the backup: Files is
// each file's name in stacks/<name>/, and where it belongs.
type MachineStack struct {
	Name  string            `json:"name"`
	Dir   string            `json:"dir"`
	Files map[string]string `json:"files"`
	// LeftOut: files in its folder that are too large to be settings.
	LeftOut []string `json:"left_out,omitempty"`
}

// Stage writes what a settings backup adds to /etc/packrat, before restic
// reads it, and says what for the job's log. Nothing for a real plan.
func (m *Manager) Stage(ctx context.Context, name string) ([]string, error) {
	if _, ok := SettingsRepo(name); !ok {
		return nil, nil
	}
	st, ok := m.Host.(sys.SettingsStager)
	if !ok {
		return nil, fmt.Errorf("this host can't gather the settings")
	}
	mc := Machine{}
	if m.Describe != nil {
		mc = m.Describe(ctx)
	}
	mc.Format, mc.Hostname = 1, m.host()
	users, samba, err := m.smbUsers(ctx)
	if err != nil {
		// the passwords are nowhere else: a backup without them must not
		// pass for a good one
		return nil, fmt.Errorf("reading Samba's users: %w", err)
	}
	mc.SMBUsers = users
	files := map[string][]byte{}
	stacks, err := m.systemStacks(ctx)
	if err != nil {
		return nil, err
	}
	mc.Stacks = []MachineStack{}
	for _, s := range stacks {
		ms, data, err := stackFiles(s)
		if err != nil {
			return nil, fmt.Errorf("reading the stack %s: %w", s.Name, err)
		}
		mc.Stacks = append(mc.Stacks, ms)
		for n, b := range data {
			files["stacks/"+s.Name+"/"+n] = b
		}
	}
	b, err := json.MarshalIndent(mc, "", "  ")
	if err != nil {
		return nil, err
	}
	files["machine.json"] = append(b, '\n')
	if err := st.StageSettings(ctx, files, samba); err != nil {
		return nil, err
	}
	log := []string{"~ " + sys.SettingsStage + "/machine.json   (" + count(len(mc.Pools), "pool", "pools") + ", " + count(len(mc.Network), "network port", "network ports") + ")"}
	if samba {
		log = append(log, "$ "+strings.Join(sys.SambaExport("<user>"), " ")+"   ("+count(len(users), "SMB password", "SMB passwords")+")")
	}
	for _, s := range mc.Stacks {
		log = append(log, "~ "+sys.SettingsStage+"/stacks/"+s.Name+"   ("+count(len(s.Files), "file", "files")+" from "+s.Dir+")")
		if len(s.LeftOut) > 0 {
			log = append(log, "Left out of the stack "+s.Name+", over 1 MiB: "+strings.Join(s.LeftOut, ", "))
		}
	}
	for _, u := range mc.Unknown {
		log = append(log, "machine.json doesn't say everything: "+u)
	}
	return log, nil
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// smbUsers are the users with a Samba password; installed is false without
// Samba.
func (m *Manager) smbUsers(ctx context.Context) (users []string, installed bool, err error) {
	users = []string{}
	out, err := m.Host.Run(ctx, "pdbedit", "-L")
	switch {
	case errors.Is(err, sys.ErrNotInstalled):
		return users, false, nil
	case err != nil:
		return users, false, err
	}
	for _, l := range strings.Split(string(out), "\n") {
		if n, _, ok := strings.Cut(l, ":"); ok && n != "" {
			users = append(users, n)
		}
	}
	slices.Sort(users)
	return users, true, nil
}

// systemStacks are the managed stacks whose folder is on the system disk.
func (m *Manager) systemStacks(ctx context.Context) ([]config.Stack, error) {
	all, err := m.Store.Stacks()
	if err != nil {
		return nil, err
	}
	out := []config.Stack{}
	for _, s := range all.Stacks {
		if _, err := os.Stat(s.Dir); errors.Is(err, os.ErrNotExist) {
			continue // the stack's page says its folder is gone
		}
		on, err := m.onSystemDisk(ctx, s.Dir)
		if err != nil {
			return nil, err
		}
		if on {
			out = append(out, s)
		}
	}
	return out, nil
}

// onSystemDisk: dir is on the installation's own filesystems (/, or a
// partition like /home or /var), so it goes when the system disk does.
func (m *Manager) onSystemDisk(ctx context.Context, dir string) (bool, error) {
	mt, err := mounts.Of(ctx, m.Host, dir)
	if err != nil {
		return false, err
	}
	if mt.System() {
		return true, nil
	}
	top, _, _ := strings.Cut(strings.TrimPrefix(mt.Target, "/"), "/")
	return mt.FSType != "zfs" && slices.Contains([]string{"home", "opt", "root", "usr", "var"}, top), nil
}

// The most a stack's folder adds: its compose files, .env and small
// configuration files. Bigger ones, and everything in folders inside it,
// are the apps' data.
const (
	stackFileMax = 1 << 20
	stackMax     = 200
)

// stackFiles reads a stack's own files: its compose files, and the plain
// files directly in its folder.
func stackFiles(s config.Stack) (MachineStack, map[string][]byte, error) {
	ms := MachineStack{Name: s.Name, Dir: s.Dir, Files: map[string]string{}}
	data := map[string][]byte{}
	add := func(name, p string) error {
		fi, err := os.Stat(p)
		if errors.Is(err, os.ErrNotExist) {
			return nil // a link to nothing
		}
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		if fi.Size() > stackFileMax || !sys.StageFile("stacks/"+s.Name+"/"+name) {
			ms.LeftOut = append(ms.LeftOut, path.Base(p))
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		ms.Files[name], data[name] = p, b
		return nil
	}
	es, err := os.ReadDir(s.Dir)
	if err != nil {
		return ms, nil, err
	}
	for _, e := range es {
		if e.IsDir() || strings.HasSuffix(e.Name(), "~") {
			continue
		}
		if len(data) >= stackMax {
			ms.LeftOut = append(ms.LeftOut, e.Name())
			continue
		}
		if err := add(e.Name(), path.Join(s.Dir, e.Name())); err != nil {
			return ms, nil, err
		}
	}
	for i, f := range s.Files {
		if path.Dir(f) == path.Clean(s.Dir) {
			continue
		}
		if err := add(fmt.Sprintf("elsewhere-%d-%s", i+1, path.Base(f)), f); err != nil {
			return ms, nil, err
		}
	}
	return ms, data, nil
}

// ---- What the page shows ----------------------------------------------------

// SettingsView is GET /api/v1/settings-backup.
type SettingsView struct {
	On bool `json:"on"`
	config.SettingsBackup
	Schedule string     `json:"schedule,omitempty"`
	KeepText string     `json:"keep_text,omitempty"`
	Next     *time.Time `json:"next,omitempty"`
	// Repos is every restic repository, picked or not.
	Repos []SettingsPlace `json:"repos"`
	// Systems is every linked system, picked or not.
	Systems []SettingsSystemPlace `json:"systems"`
	// Copies are this NAS's settings backups, newest first.
	Copies []SettingsCopy `json:"copies"`
	InIt   SettingsInIt   `json:"in_it"`
	Sheet  SheetState     `json:"sheet"`
}

// SettingsPlace is a repository the settings may go to.
type SettingsPlace struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Where string `json:"where"`
	// Survives is what a copy there survives: nas (it is away from this one),
	// system (it is on a pool or disk here), nothing (it is on the system
	// disk itself) or unknown (a server running on this NAS).
	Survives string `json:"survives"`
	Picked   bool   `json:"picked"`
	// Run and Revision are what a manual run sends (task restic).
	Run      string         `json:"run,omitempty"`
	Revision string         `json:"revision,omitempty"`
	Last     *snapshots.Run `json:"last,omitempty"`
	// Plans and Hosts are who else is known to use it: Packrat's restic
	// plans, and the other computers with a snapshot in it.
	Plans []string `json:"plans"`
	Hosts []string `json:"hosts"`
	// Error: it couldn't be read. Reading: it hasn't answered yet.
	Error   string `json:"error,omitempty"`
	Reading bool   `json:"reading,omitempty"`
}

// SettingsCopy is one backup of the settings.
type SettingsCopy struct {
	ID         string    `json:"id"`
	Time       time.Time `json:"time"`
	Repository string    `json:"repository"`
	// System: it's on this linked system, not in a repository.
	System    string `json:"system,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
}

// SettingsInIt counts what a backup made now would hold.
type SettingsInIt struct {
	DatasetKeys  int      `json:"dataset_keys"`
	SMBPasswords int      `json:"smb_passwords"`
	Stacks       []string `json:"stacks"`
	WireGuard    bool     `json:"wireguard"` // /etc/wireguard has files
	Caddy        bool     `json:"caddy"`     // so has /etc/caddy
	// Unread is what couldn't be counted.
	Unread []string `json:"unread,omitempty"`
}

// survives: see SettingsPlace.
func (m *Manager) survives(ctx context.Context, r config.Repo) string {
	if m.isHere(urlHost(cmp.Or(r.URL, r.Endpoint))) {
		return "unknown"
	}
	switch r.Kind {
	case "local":
		return m.folderSurvives(ctx, r.Path)
	case "rclone":
		return m.remoteSurvives(ctx, r)
	}
	return "nas"
}

func (m *Manager) folderSurvives(ctx context.Context, dir string) string {
	if on, err := m.onSystemDisk(ctx, dir); err == nil && on {
		return "nothing"
	}
	return "system"
}

// remoteSurvives follows an rclone remote to where it keeps the files: an
// alias or a crypt remote may be a folder on this NAS (#413). Of several,
// the worst counts.
func (m *Manager) remoteSurvives(ctx context.Context, r config.Repo) string {
	b, err := m.Host.ReadFile(sys.RcloneConfig)
	if err != nil {
		return "unknown"
	}
	rs, err := remotes.Read(string(b))
	if err != nil {
		return "unknown"
	}
	order := []string{"nothing", "unknown", "system", "nas"}
	worst := len(order) - 1
	for _, l := range remotes.Leaves(rs, r.Remote, r.Path) {
		s := "nas"
		switch {
		case l.Type == "":
			s = "unknown"
		case l.Type == "local":
			s = m.folderSurvives(ctx, path.Join("/", l.Path))
		case m.isHere(l.Fields["host"]) || m.isHere(urlHost(l.Fields["url"])) || m.isHere(urlHost(l.Fields["endpoint"])):
			s = "unknown"
		}
		worst = min(worst, slices.Index(order, s))
	}
	return order[worst]
}

// isHere reports whether a server's name or address is this NAS's own.
func (m *Manager) isHere(host string) bool {
	ip := net.ParseIP(host)
	return host != "" && (host == "localhost" || strings.EqualFold(host, m.host()) || ip != nil && ip.IsLoopback())
}

func urlHost(s string) string {
	if s != "" && !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// SettingsRead is the settings backup as it is now. Repositories are asked
// at once and none is waited for long, as Read. Allowed in read-only mode.
func (m *Manager) SettingsRead(ctx context.Context, fresh bool) (*SettingsView, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	v := &SettingsView{On: cfg.Settings != nil, Copies: []SettingsCopy{}}
	v.SettingsBackup = config.SettingsBackup{Repositories: []string{}, Systems: []config.SettingsSystem{}, Time: "03:10", Keep: config.Keep{Daily: 14, Monthly: 12}}
	if v.On {
		v.SettingsBackup = *cfg.Settings
		v.Schedule, v.KeepText = "Daily "+v.Time, snapshots.KeepText(v.Keep)
	}
	wait := overviewWait
	if fresh {
		wait = refreshWait
	}
	late, stop := lateAfter(wait)
	defer stop()
	// the ones not picked don't hold the answer up: a server that is down
	// matters only to what uses it
	soon, stopSoon := lateAfter(overviewWait)
	defer stopSoon()
	// a new NAS reads the settings with restic: only its repositories
	cfg.Repos = slices.DeleteFunc(slices.Clone(cfg.Repos), func(r config.ResticRepo) bool { return r.Repo.Program != "" })
	v.Repos = make([]SettingsPlace, len(cfg.Repos))
	var links []SettingsLink
	if m.Linked != nil {
		links = m.Linked.SettingsLinks(ctx, true)
	}
	v.Systems = make([]SettingsSystemPlace, len(links))
	copies := make([][]SettingsCopy, len(cfg.Repos)+len(links))
	var wg sync.WaitGroup
	for i, l := range links {
		repo := sys.LinkedRepo(l.Name)
		p := SettingsSystemPlace{SettingsLink: l, Survives: "nas", Picked: v.On && slices.Contains(cfg.Settings.SystemNames(), l.Name)}
		if !p.Picked {
			v.Systems[i] = p
			continue
		}
		p.Run = SettingsRun(repo)
		p.Revision = m.Revision(p.Run)
		if m.LastRun != nil {
			p.Last = m.LastRun(p.Run)
		}
		v.Systems[i] = p
		if r, _ := cfg.Repo(repo); r.Repo.Reached.Host == "" {
			v.Systems[i].Reading = true // since a restore: the first run finds out
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := &v.Systems[i]
			snaps, ready, err := m.RepoSnapshotsWithin(ctx, repo, fresh, late)
			if p.Reading = !ready; err != nil {
				p.Error = err.Error()
				if !l.OK && l.Reason != "" { // it said why itself
					p.Error = l.Reason
				}
			}
			for _, s := range snaps {
				if s.Settings && s.Host == m.host() {
					copies[len(cfg.Repos)+i] = append(copies[len(cfg.Repos)+i], SettingsCopy{ID: s.ID, Time: s.Time, System: l.Name, SizeBytes: s.Size})
				}
			}
		}()
	}
	for i, r := range cfg.Repos {
		p := SettingsPlace{Name: r.Name, Kind: r.Repo.Kind, Where: Where(r.Repo), Survives: m.survives(ctx, r.Repo), Picked: cfg.SettingsUses(r.Name), Plans: usedBy(cfg, r.Name)}
		if p.Picked {
			p.Run = SettingsRun(r.Name)
			p.Revision = m.Revision(p.Run)
			if m.LastRun != nil {
				p.Last = m.LastRun(p.Run)
			}
		}
		v.Repos[i] = p
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, until := &v.Repos[i], soon
			if p.Picked {
				until = late
			}
			snaps, ready, err := m.RepoSnapshotsWithin(ctx, r.Name, fresh && p.Picked, until)
			p.Reading, p.Hosts = !ready, m.otherHosts(snaps)
			if err != nil {
				p.Error = err.Error()
			}
			for _, s := range snaps {
				if s.Settings && s.Host == m.host() {
					copies[i] = append(copies[i], SettingsCopy{ID: s.ID, Time: s.Time, Repository: r.Name, SizeBytes: s.Size})
				}
			}
		}()
	}
	wg.Wait()
	for _, c := range copies {
		v.Copies = append(v.Copies, c...)
	}
	slices.SortStableFunc(v.Copies, func(a, b SettingsCopy) int { return b.Time.Compare(a.Time) })
	if v.On {
		for _, p := range allPlans(cfg) {
			if isSettings(p) {
				if t, ok := Next(p, m.now()); ok {
					v.Next = &t
				}
			}
		}
	}
	v.InIt = m.inIt(ctx)
	if v.Sheet, err = m.sheetState(ctx, cfg); err != nil {
		return nil, err
	}
	return v, nil
}

func (m *Manager) otherHosts(snaps []RepoSnapshot) []string {
	out := []string{}
	for _, s := range snaps {
		if s.Host != "" && s.Host != m.host() && !slices.Contains(out, s.Host) {
			out = append(out, s.Host)
		}
	}
	slices.Sort(out)
	return out
}

func (m *Manager) inIt(ctx context.Context) SettingsInIt {
	in := SettingsInIt{Stacks: []string{}}
	keys, err := m.Host.Glob(sys.KeysDir + "/*")
	if err != nil {
		in.Unread = append(in.Unread, "dataset keys: "+err.Error())
	}
	in.DatasetKeys = len(slices.DeleteFunc(keys, sys.IsCopiesKey))
	users, _, err := m.smbUsers(ctx)
	if err != nil {
		in.Unread = append(in.Unread, "Samba's users: "+err.Error())
	}
	in.SMBPasswords = len(users)
	for dir, has := range map[string]*bool{sys.WireGuardDir: &in.WireGuard, sys.CaddyDir: &in.Caddy} {
		fs, err := m.Host.Glob(dir + "/*")
		if err != nil {
			in.Unread = append(in.Unread, dir+": "+err.Error())
		}
		*has = len(fs) > 0
	}
	stacks, err := m.systemStacks(ctx)
	if err != nil {
		in.Unread = append(in.Unread, "stacks: "+err.Error())
	}
	for _, s := range stacks {
		in.Stacks = append(in.Stacks, s.Name)
	}
	return in
}

// SettingsOverdue lists the places without a good settings backup
// for two days, each with how old its last one is.
func (m *Manager) SettingsOverdue() map[string]time.Duration {
	cfg, err := m.Store.Backups()
	if err != nil || cfg.Settings == nil || m.LastGood == nil {
		return nil
	}
	out := map[string]time.Duration{}
	for _, n := range cfg.Settings.Places() {
		last, _ := time.Parse(time.RFC3339, cfg.Settings.Started(n))
		if t, ok := m.LastGood(SettingsRun(n)); ok && t.After(last) {
			last = t
		}
		if !last.IsZero() && m.now().Sub(last) > 48*time.Hour {
			name := PlaceName(n)
			if _, ok := out[name]; ok { // a repository has the linked system's name
				name = n
			}
			out[name] = m.now().Sub(last)
		}
	}
	return out
}

// ---- Turning it on and off --------------------------------------------------

// SettingsRequest changes the settings backup: action set (on, or other
// repositories, time or retention) or off.
type SettingsRequest struct {
	Action       string      `json:"action"`
	Repositories []string    `json:"repositories,omitempty"`
	Systems      []string    `json:"systems,omitempty"` // linked systems
	Time         string      `json:"time,omitempty"`
	Keep         config.Keep `json:"keep,omitzero"`
	Revision     string      `json:"revision,omitempty"`
}

// SettingsPlan is what a change does.
type SettingsPlan struct {
	Action   string   `json:"action"`
	Pkr      string   `json:"pkr"`
	Commands []string `json:"commands"`
	Notes    []string `json:"notes"`
	Warnings []string `json:"warnings"`
	Revision string   `json:"revision"`
	want     *config.SettingsBackup
	before   *config.SettingsBackup
	install  [][]string // restic, for a linked system
	ready    []string   // the linked systems that can be set up now
	risks    []string   // warnings that change the revision
}

// SettingsResult is what an apply did.
type SettingsResult struct {
	OK    bool     `json:"ok"`
	Error string   `json:"error,omitempty"`
	Log   []string `json:"log"`
}

func sameSettings(a, b *config.SettingsBackup) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return string(ja) == string(jb)
}

// PlanSettings works out a change to the settings backup. Allowed in
// read-only mode.
func (m *Manager) PlanSettings(ctx context.Context, q SettingsRequest) (*SettingsPlan, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	pl := &SettingsPlan{Action: q.Action, Commands: []string{}, Notes: []string{}, Warnings: []string{}, before: cfg.Settings}
	switch q.Action {
	case "off":
		if cfg.Settings == nil {
			return nil, inputErr("the backup of this NAS's settings is off already")
		}
		pl.Pkr = "pkr settings backup --off"
		pl.Notes = append(pl.Notes, "Packrat stops backing up this NAS's settings. The copies already in "+strings.Join(append(slices.Clone(cfg.Settings.Repositories), cfg.Settings.SystemNames()...), ", ")+" stay, and still hold every secret; the recovery sheet still opens them.")
	case "set":
		w := config.SettingsBackup{Repositories: []string{}, Time: q.Time, Keep: q.Keep}
		var all []config.ResticRepo
		for _, n := range q.Repositories {
			r, ok := cfg.Repo(n)
			if !ok || r.Repo.Kind == "linked" { // that is for Systems (#407)
				return nil, inputErr("there is no restic repository %s (Backups › New plan › restic repository sets one up)", n)
			}
			if r.Repo.Program != "" {
				return nil, inputErr("%s is a %s repository: the settings go to restic repositories, which a new NAS reads to restore them", n, Title(r.Repo))
			}
			if !slices.Contains(w.Repositories, n) {
				w.Repositories = append(w.Repositories, n)
				all = append(all, r)
			}
		}
		if len(all)+len(q.Systems) == 0 {
			return nil, inputErr("pick at least one restic repository or linked system for the settings to go to")
		}
		if t, err := time.Parse("15:04", w.Time); err != nil || t.Format("15:04") != w.Time {
			return nil, inputErr("give a time for the daily backup, like 03:10")
		}
		if err := validKeep(w.Keep); err != nil {
			return nil, err
		}
		pl.want = &w
		if err := m.planSystems(ctx, q.Systems, &w, cfg.Settings, pl); err != nil {
			return nil, err
		}
		pl.Pkr = "pkr settings backup"
		had := cfg.Settings
		if len(w.Repositories) > 0 || had != nil && len(had.Repositories) > 0 {
			pl.Pkr += " --repository " + cmp.Or(strings.Join(w.Repositories, ","), "none")
		}
		if len(w.Systems) > 0 || had != nil && len(had.Systems) > 0 {
			pl.Pkr += " --to-system " + cmp.Or(strings.Join(w.SystemNames(), ","), "none")
		}
		pl.Pkr += " --at " + w.Time
		if len(w.Repositories) > 0 { // a linked system keeps every copy
			pl.Pkr += " --keep " + keepArg(w.Keep)
		}
		only := len(w.Systems) == 0 // nowhere but on the system disk
		var here []string
		for _, r := range all {
			switch m.survives(ctx, r.Repo) {
			case "nothing":
				here = append(here, r.Name)
			default:
				only = false
			}
		}
		if only {
			return nil, inputErr("%s is on the system disk, so its copy would be lost with the settings: pick a repository on a pool, or away from this NAS", strings.Join(here, ", "))
		}
		pl.Notes = append(pl.Notes, "In it: Packrat's settings, secrets and dataset keys, SMB passwords, WireGuard's and the reverse proxy's files, and the compose files kept on the system disk. Not in it: the operating system, home folders, job history, and apps' data.")
		if len(all) > 0 {
			pl.Warnings = append(pl.Warnings, m.shared(ctx, cfg, all))
		}
		for _, r := range all {
			p := config.ResticPlan{Name: SettingsRun(r.Name), Repository: r.Name, Repo: r.Repo, Sources: sys.SettingsSources, Keep: w.Keep}
			pl.Commands = append(pl.Commands, "restic "+strings.Join(m.settingsCmd(p), " ")+"   (daily at "+w.Time+")")
			if r.Repo.AppendOnly {
				pl.Notes = append(pl.Notes, r.Name+"'s server is append-only, so every copy there is kept.")
			}
			if m.survives(ctx, r.Repo) == "unknown" {
				w := r.Name + "'s server runs on this NAS: the copy helps only if the disk it keeps it on survives."
				if r.Repo.Kind == "rclone" {
					w = r.Name + "'s rclone remote is a server on this NAS, or Packrat can't tell where it keeps its files: don't count on that copy if this NAS is lost."
				}
				pl.Warnings = append(pl.Warnings, w)
				pl.risks = append(pl.risks, w)
			}
			if slices.Contains(here, r.Name) {
				pl.Warnings = append(pl.Warnings, r.Name+" is on the system disk: that copy is lost with the settings.")
			}
		}
	default:
		return nil, inputErr("unknown action %q (set, off)", q.Action)
	}
	if m.Waiting != nil {
		var names []string
		for _, n := range m.Waiting() {
			if pl.want == nil || !slices.Contains(pl.want.Places(), n) {
				names = append(names, PlaceName(n))
			}
		}
		if len(names) > 0 {
			w := "The settings backup that was restored here isn't resumed to " + strings.Join(names, ", ") + " yet. After this change it won't be: to have it there again, pick it here."
			pl.Warnings, pl.risks = append(pl.Warnings, w), append(pl.risks, w)
		}
	}
	// what it runs and warns of too: a linked system may answer only now, or
	// have given this NAS more access since (#408). Not every warning: who
	// else uses a repository depends on how fast it answers.
	b, _ := json.Marshal([]any{pl.Action, pl.Pkr, pl.want, pl.before, cfg.Repos, pl.Commands, pl.ready, pl.risks})
	h := sha256.Sum256(b)
	pl.Revision = hex.EncodeToString(h[:8])
	return pl, nil
}

// shared warns that the backup holds every secret, and says who else is
// known to use the repositories.
func (m *Manager) shared(ctx context.Context, cfg config.Backups, repos []config.ResticRepo) string {
	s := "This copy holds every secret of this NAS: whoever can open the repository can read them."
	late, stop := lateAfter(overviewWait)
	defer stop()
	for _, r := range repos {
		var who []string
		if ps := usedBy(cfg, r.Name); len(ps) > 0 {
			who = append(who, map[bool]string{true: "the plan ", false: "the plans "}[len(ps) == 1]+strings.Join(ps, ", "))
		}
		snaps, ready, err := m.RepoSnapshotsWithin(ctx, r.Name, false, late)
		if hs := m.otherHosts(snaps); len(hs) > 0 {
			who = append(who, "backups from "+map[bool]string{true: "another computer, ", false: "other computers: "}[len(hs) == 1]+strings.Join(hs, ", "))
		}
		if len(who) > 0 {
			s += " " + r.Name + " is also used by " + strings.Join(who, ", and by ") + "."
		}
		if err != nil || !ready {
			s += " " + r.Name + " didn't answer, so who else uses it isn't known."
		}
	}
	return s
}

// ApplySettings makes the reviewed change. The first backup is a job of its
// own (task restic, as the view's repos say).
func (m *Manager) ApplySettings(ctx context.Context, q SettingsRequest) (*SettingsResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	pl, err := m.PlanSettings(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" {
		return nil, inputErr("apply needs the revision of the plan you reviewed")
	}
	if q.Revision != pl.Revision {
		return nil, ErrStale
	}
	res := &SettingsResult{Log: []string{}}
	if pl.want != nil {
		if err := m.setUpSystems(ctx, pl, func(l string) { res.Log = append(res.Log, l) }); err != nil {
			res.Error = Message(err) + " (the settings backup wasn't changed)"
			return res, nil
		}
	}
	err = m.Store.UpdateBackups(func(b *config.Backups) (bool, error) {
		if !sameSettings(b.Settings, pl.before) {
			return false, ErrStale
		}
		if pl.want != nil {
			for _, n := range pl.want.Repositories {
				if _, ok := b.Repo(n); !ok {
					return false, ErrStale
				}
			}
			// a new place starts its two days now
			pl.want.Start(b.Settings, m.now().Format(time.RFC3339))
		}
		b.Settings = pl.want
		return true, nil
	})
	if errors.Is(err, ErrStale) {
		return nil, ErrStale
	}
	if err != nil {
		res.Error = err.Error()
		return res, nil
	}
	if pl.want != nil {
		for _, x := range pl.want.Systems {
			m.repos.Forget(sys.LinkedRepo(x.Name))
		}
	}
	res.OK, res.Log = true, append(res.Log, "~ /etc/packrat/backups.toml")
	if m.DropWaiting != nil {
		if err := m.DropWaiting(); err != nil {
			res.Log = append(res.Log, "The restored settings backup is still listed as paused: "+Message(err))
		}
	}
	return res, nil
}

// ---- The recovery sheet (Q51) -----------------------------------------------

// PoolPlace is the pool a folder is on.
type PoolPlace struct{ Name, Engine, Mount string }

// Sheet is what opens the settings backup when this NAS is gone: secret.
type Sheet struct {
	Hostname     string      `json:"hostname"`
	Date         string      `json:"date"`
	Packrat      string      `json:"packrat"`
	Distribution string      `json:"distribution"`
	Repos        []SheetRepo `json:"repos"`
	Steps        []string    `json:"steps"`
	// Hash says which sheet this is, for SheetSaved.
	Hash string `json:"hash"`
}

// SheetRepo is a repository on the sheet: labeled lines, in order.
type SheetRepo struct {
	Name  string      `json:"name"`
	Lines []SheetLine `json:"lines"`
}

// SheetLine is one of them; a long one (a certificate) has several lines.
type SheetLine struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// SheetState says whether the sheet someone saved still opens the backup.
type SheetState struct {
	Saved   string `json:"saved,omitempty"` // YYYY-MM-DD
	Current bool   `json:"current"`
}

// sheetFile remembers the last saved sheet: root only, because its hash is
// made from the passwords.
const sheetFile = sys.SecretsDir + "/settings-sheet.json"

type savedSheet struct {
	Saved string `json:"saved"`
	Hash  string `json:"hash"`
}

func (m *Manager) sheetState(ctx context.Context, cfg config.Backups) (SheetState, error) {
	b, err := m.Host.ReadFile(sheetFile)
	if errors.Is(err, os.ErrNotExist) {
		return SheetState{}, nil
	}
	var s savedSheet
	if err == nil {
		err = json.Unmarshal(b, &s)
	}
	if err != nil {
		return SheetState{}, fmt.Errorf("%s: %w", sheetFile, err)
	}
	st := SheetState{Saved: s.Saved}
	if repos, err := m.sheetRepos(ctx, cfg); err == nil {
		st.Current = sheetHash(repos) == s.Hash
	}
	return st, nil
}

// sheetHash identifies a sheet by what opens the repositories. rclone
// renews a cloud login's token every hour or so, which doesn't make the
// sheet wrong: that line isn't counted.
func sheetHash(repos []SheetRepo) string {
	count := []SheetRepo{}
	for _, r := range repos {
		c := SheetRepo{Name: r.Name}
		for _, l := range r.Lines {
			var keep []string
			for _, x := range strings.Split(l.Value, "\n") {
				if k, _, _ := strings.Cut(x, "="); l.Label != "rclone settings" || strings.TrimSpace(k) != "token" {
					keep = append(keep, x)
				}
			}
			c.Lines = append(c.Lines, SheetLine{l.Label, strings.Join(keep, "\n")})
		}
		count = append(count, c)
	}
	b, _ := json.Marshal(count)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// SettingsSheet is the recovery sheet. Whoever asks was checked by the
// caller.
func (m *Manager) SettingsSheet(ctx context.Context) (*Sheet, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	if cfg.Settings == nil {
		return nil, inputErr("the backup of this NAS's settings is off: there is nothing to open yet")
	}
	repos, err := m.sheetRepos(ctx, cfg)
	if err != nil {
		return nil, err
	}
	s := &Sheet{Hostname: m.host(), Date: m.now().Format("2006-01-02"), Repos: repos, Hash: sheetHash(repos), Steps: []string{
		"Install AlmaLinux 10 or Debian 13 on a new system disk, with the data disks unplugged or left out in the installer.",
		"Install Packrat (packrat.jmf.tech) and open its page.",
		"In first-run setup pick Restore from a backup, and type in one of the places on this sheet.",
	}}
	if m.Describe != nil {
		mc := m.Describe(ctx)
		s.Packrat, s.Distribution = mc.Packrat, mc.Distribution
	}
	return s, nil
}

// sheetRepos reads the repositories' addresses, logins and passwords.
func (m *Manager) sheetRepos(ctx context.Context, cfg config.Backups) ([]SheetRepo, error) {
	out := []SheetRepo{}
	if cfg.Settings == nil {
		return out, nil
	}
	for _, n := range cfg.Settings.Places() {
		r, ok := cfg.Repo(n)
		if !ok {
			continue
		}
		s := SheetRepo{Name: PlaceName(n)}
		add := func(label, value string) {
			if value != "" {
				s.Lines = append(s.Lines, SheetLine{label, value})
			}
		}
		env := ""
		if f := repoEnv(r); f != "" {
			b, err := m.Host.ReadFile(f)
			if err != nil {
				return nil, fmt.Errorf("reading the login of %s: %w", n, err)
			}
			env = string(b)
		}
		switch r.Repo.Kind {
		case "local":
			where := "folder " + r.Repo.Path
			if m.PoolAt != nil {
				if p, ok := m.PoolAt(ctx, r.Repo.Path); ok {
					where = "pool " + p.Name + " (" + p.Engine + "), folder " + strings.TrimPrefix(strings.TrimPrefix(r.Repo.Path, p.Mount), "/")
				}
			}
			add("Where", where)
			add("Folder", r.Repo.Path)
		case "rest":
			add("Where", "REST server")
			add("Address", RepoArg(r.Repo))
			add("User name", envValue(env, "RESTIC_REST_USERNAME"))
			add("Login", envValue(env, "RESTIC_REST_PASSWORD"))
			if r.Repo.CACert {
				b, err := m.Host.ReadFile(sys.ResticCACertPath(n))
				if err != nil {
					return nil, fmt.Errorf("reading the certificate of %s: %w", n, err)
				}
				add("Certificate", strings.TrimSpace(string(b)))
			}
		case "s3":
			add("Where", "S3")
			add("Address", RepoArg(r.Repo))
			add("Region", envValue(env, "AWS_DEFAULT_REGION"))
			add("Key ID", envValue(env, "AWS_ACCESS_KEY_ID"))
			add("Key", envValue(env, "AWS_SECRET_ACCESS_KEY"))
		case "b2":
			add("Where", "Backblaze B2")
			add("Address", RepoArg(r.Repo))
			add("Key ID", envValue(env, "B2_ACCOUNT_ID"))
			add("Key", envValue(env, "B2_ACCOUNT_KEY"))
		case "rclone":
			add("Where", "rclone remote")
			add("Address", RepoArg(r.Repo))
			b, err := m.Host.ReadFile(sys.RcloneConfig)
			if err != nil {
				return nil, fmt.Errorf("reading the rclone remote of %s: %w", n, err)
			}
			conf, err := rcloneSections(string(b), r.Repo.Remote)
			if err != nil {
				return nil, fmt.Errorf("reading the rclone remote of %s: %w", n, err)
			}
			add("rclone settings", conf)
		case "linked":
			for _, l := range m.linkedSheet(ctx, r.Repo.System) {
				add(l.Label, l.Value)
			}
		}
		b, err := m.Host.ReadFile(sys.ResticPasswordFile(n))
		if err != nil {
			return nil, fmt.Errorf("reading the password of %s: %w", n, err)
		}
		add("Password", strings.TrimSpace(string(b)))
		out = append(out, s)
	}
	return out, nil
}

// rcloneSections is a remote's part of rclone.conf, and the parts of the
// remotes it is made of (an encrypted remote on another).
func rcloneSections(conf, remote string) (string, error) {
	rs, err := remotes.Read(conf)
	if err != nil {
		return "", err
	}
	sections, name := map[string][]string{}, ""
	for _, l := range strings.Split(conf, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") && strings.HasSuffix(l, "]") {
			name = strings.TrimSpace(l[1 : len(l)-1])
			sections[name] = []string{l}
		} else if l != "" && name != "" {
			sections[name] = append(sections[name], l)
		}
	}
	var out []string
	for _, n := range remotes.Needs(rs, remote) {
		out = append(out, strings.Join(sections[n], "\n"))
	}
	return strings.Join(out, "\n\n"), nil
}

// SheetSaved records that someone saved or printed the sheet with this
// hash.
func (m *Manager) SheetSaved(ctx context.Context, hash string) error {
	s, err := m.SettingsSheet(ctx)
	if err != nil {
		return err
	}
	if s.Hash != hash {
		return ErrStale
	}
	b, _ := json.Marshal(savedSheet{Saved: s.Date, Hash: hash})
	return m.Host.WriteFile(sheetFile, append(b, '\n'))
}

// notSettings refuses to open the files of a settings backup (id): a
// session left signed in must not be a way around the recovery sheet's
// password.
func (m *Manager) notSettings(ctx context.Context, repo, id string) error {
	for _, fresh := range []bool{false, true} {
		snaps, err := m.RepoSnapshots(ctx, repo, fresh)
		if err != nil {
			return err
		}
		found := false
		for _, s := range snaps {
			if strings.HasPrefix(s.Full, id) {
				if found = true; s.Settings {
					return inputErr("this is a backup of a NAS's settings: its files are secrets, so they can be listed here but not opened one by one. The recovery sheet has the password for restic")
				}
			}
		}
		if found {
			return nil
		}
	}
	return nil
}
