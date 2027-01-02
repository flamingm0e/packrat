// Command packratd is the Packrat daemon: it serves the API and web UI
// that the browser and the pkr CLI use.
package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"os/signal"
	"os/user"
	"packrat/internal/appdata"
	"packrat/internal/copies"
	"packrat/internal/coverage"
	"packrat/internal/files"
	"packrat/internal/remotes"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"packrat/internal/accounts"
	"packrat/internal/api"
	"packrat/internal/apps"
	"packrat/internal/auth"
	"packrat/internal/beszel"
	"packrat/internal/clients"
	"packrat/internal/computers"
	"packrat/internal/config"
	"packrat/internal/datasets"
	"packrat/internal/dav"
	"packrat/internal/ddns"
	"packrat/internal/docker"
	"packrat/internal/firewall"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
	"packrat/internal/kernelguard"
	"packrat/internal/logalerts"
	"packrat/internal/manage"
	"packrat/internal/monitor"
	"packrat/internal/netbird"
	"packrat/internal/netstat"
	"packrat/internal/network"
	"packrat/internal/notify"
	"packrat/internal/pangolin"
	"packrat/internal/platform"
	"packrat/internal/proxy"
	"packrat/internal/quotas"
	"packrat/internal/recovery"
	"packrat/internal/replication"
	"packrat/internal/restic"
	"packrat/internal/shares"
	"packrat/internal/snapshots"
	"packrat/internal/spindown"
	"packrat/internal/status"
	"packrat/internal/subvols"
	"packrat/internal/syncs"
	"packrat/internal/sys"
	"packrat/internal/syslogs"
	"packrat/internal/system"
	"packrat/internal/systems"
	"packrat/internal/tailscale"
	"packrat/internal/tlscert"
	"packrat/internal/tools"
	"packrat/internal/tz"
	"packrat/internal/updates"
	"packrat/internal/version"
	"packrat/internal/webui"
	"packrat/internal/wireguard"
	"packrat/internal/zerotier"
)

func main() {
	// Files runs each operation in "packratd files-helper", started with
	// the signed-in user's IDs (internal/files).
	if len(os.Args) > 1 && os.Args[1] == "files-helper" {
		os.Exit(files.RunHelper(os.Stdin, os.Stdout))
	}
	configDir := flag.String("config-dir", config.DefaultDir, "directory with packrat.toml, users.toml and tls/")
	readOnly := flag.Bool("read-only", false, "force read-only mode: never change the system, whatever packrat.toml says")
	socket := flag.String("socket", "/run/packrat/packratd.sock", "Unix socket for pkr on this machine (empty to disable)")
	socketGroup := flag.String("socket-group", "", "group allowed to use the Unix socket (e.g. packrat)")
	listen := flag.String("listen", "", "address for the web UI and API (default from packrat.toml, normally :8484)")
	insecureHTTP := flag.Bool("insecure-http", false, "serve plain HTTP instead of HTTPS (development only)")
	stateDir := flag.String("state-dir", "/var/lib/packrat", "directory for packrat.db (job history)")
	restoreNet := flag.String("restore-network", "", "put back the network setup a move to NetworkManager replaced, from this copy (the move's restore timer runs it)")
	restoreFrom := flag.String("from", "", "with -restore-network: the old setup, ifupdown or netplan")
	restorePorts := flag.String("ports", "", "with -restore-network: the moved ports, comma-separated")
	replicate := flag.String("replicate", "", "run a replication plan once (its job's unit runs this)")
	receive := flag.Bool("receive-copies", false, "store a linked system's copy: what sshd runs for its account")
	replRev := flag.String("rev", "", "with -replicate: the plan's revision the run was queued with")
	bringBack := flag.String("bring-back", "", "bring a copy back from this linked system once (its job's unit runs this)")
	backCopy := flag.String("copy", "", "with -bring-back: the copy there, dataset@snapshot")
	backAs := flag.String("as", "", "with -bring-back: the new dataset here")
	reachSettings := flag.String("reach-settings", "", "get the way to this linked system ready for the settings backup (its job's unit runs this)")
	copyRestic := flag.String("copy-restic", "", "copy a restic repository to its second one once (its job's unit runs this)")
	copyPrune := flag.Bool("prune", false, "with -copy-restic: prune the second repository afterward")
	testRestore := flag.String("test-restore", "", "restore a part of a plan's newest snapshot to a scratch folder and check it (its job's unit runs this)")
	testStage := flag.String("stage", "", "with -test-restore: the scratch folder")
	shareAccess := flag.String("share-access", "", "give everything inside this share its access once (its job's unit runs this)")
	accessUndo := flag.Bool("undo", false, "with -share-access: put back the permissions from before the last time")
	accessOf := flag.Int("of", 0, "with -share-access: how many files and folders there are, for the progress")
	flag.Parse()
	if *receive {
		// Run by sshd as the sender's account, not root (Phase 20)
		os.Exit(copies.Serve(os.Stdin, os.Stdout, os.Stderr))
	}
	if *shareAccess != "" {
		// Run by a job's unit, as root. Cancel stops it between two files.
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		plat, _ := platform.Detect(platform.DefaultOSRelease)
		m := &shares.Manager{Host: sys.Host{ReadOnly: func() bool { return false }, Timeout: time.Minute}, Store: &config.Store{Dir: *configDir}, Platform: plat}
		if err := m.RunInside(ctx, shares.InsideRequest{Name: *shareAccess, Undo: *accessUndo, Revision: *replRev, Of: *accessOf}, func(l string) { fmt.Println(l) }); err != nil {
			fmt.Println("failed: " + strings.TrimPrefix(err.Error(), shares.ErrInput.Error()+": "))
			os.Exit(1)
		}
		return
	}
	if *copyRestic != "" || *testRestore != "" {
		// Run by a job's unit, as root, through the allowlist. A copy or a
		// prune of a large repository takes hours; Cancel stops it.
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		m := &restic.Manager{Host: sys.Host{ReadOnly: func() bool { return false }, Timeout: 7 * 24 * time.Hour}, Store: &config.Store{Dir: *configDir}}
		say := func(l string) { fmt.Println(l) }
		var err error
		if *copyRestic != "" {
			err = m.RunCopy(ctx, *copyRestic, *replRev, *copyPrune, say)
		} else {
			err = m.RunTest(ctx, *testRestore, *replRev, *testStage, say)
		}
		if err != nil {
			fmt.Println("failed: " + restic.Message(err))
			os.Exit(1)
		}
		return
	}
	if *replicate != "" || *bringBack != "" || *reachSettings != "" {
		// Run by a replication job's unit, as root, through the allowlist.
		// SIGINT (Cancel) stops zfs send and receive; receive -s keeps
		// what arrived, and the next run resumes it.
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		h := sys.Host{ReadOnly: func() bool { return false }, Timeout: 10 * time.Minute}
		st := &config.Store{Dir: *configDir}
		say := func(l string) { fmt.Println(l) }
		var err error
		if *reachSettings != "" {
			links := &replication.Manager{Host: h, Store: st, Linked: &systems.Manager{Store: st}}
			m := &restic.Manager{Host: h, Store: st, Linked: replication.SettingsLinks{Manager: links}}
			if err = m.ReachLinked(ctx, *reachSettings, say); err != nil {
				fmt.Println(restic.Message(err))
				os.Exit(1)
			}
			return
		}
		if *bringBack != "" {
			err = replication.RunBack(ctx, h, &systems.Manager{Store: st}, *bringBack, *backCopy, *backAs, say)
		} else {
			sys.DetectMountAliases()
			inv := &inventory.Service{Runner: h}
			err = replication.Run(ctx, h, st, &systems.Manager{Store: st}, &subvols.Manager{Host: h, Store: st, Inventory: inv.Get}, *replicate, *replRev, tz.Now(), say)
		}
		if err != nil {
			fmt.Println("replication failed: " + err.Error())
			os.Exit(1)
		}
		return
	}
	if *restoreNet != "" {
		// Run by the move's restore timer (or Undo), as root, through the
		// same allowlist: the backed-up files, then the old service.
		h := sys.Host{ReadOnly: func() bool { return false }, Timeout: 5 * time.Minute}
		lines, err := network.RestoreMove(context.Background(), h, *restoreNet, *restoreFrom, strings.Split(*restorePorts, ","))
		for _, l := range lines {
			fmt.Println(l)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "restore failed:", err)
			os.Exit(1) // the unit fails, and Undo says so (#149)
		}
		return
	}
	// /mnt, /srv or /media may be symlinks (sys.RealMount)
	sys.DetectMountAliases()

	store := &config.Store{Dir: *configDir}
	settings, err := store.Settings()
	if err != nil {
		fatal("reading settings", err)
	}
	modes := &api.Modes{Store: store, ForcedReadOnly: *readOnly}
	if err := modes.Load(); err != nil {
		fatal("reading mode", err)
	}
	if *listen == "" {
		*listen = settings.Web.Listen
	}
	slog.Info("starting packratd", "version", version.Version, "commit", version.Commit, "mode", modes.Get(), "forced_read_only", *readOnly, "config", *configDir)

	tz.Sync() // the zone Go loaded; later changes are followed
	go tz.Watch(time.Minute, nil)

	host, _ := os.Hostname()
	var cert tls.Certificate
	var fingerprint string
	if !*insecureHTTP {
		cert, fingerprint, err = tlscert.Ensure(settings.Web.TLSCert, settings.Web.TLSKey, tlscert.LocalHosts())
		if err != nil {
			fatal("TLS certificate", err)
		}
		slog.Info("HTTPS certificate", "file", settings.Web.TLSCert, "sha256", fingerprint)
	}
	url := webURL(*listen, host, !*insecureHTTP)

	readOnlyNow := func() bool { return modes.Get() == config.ReadOnly }
	invSvc := &inventory.Service{Runner: sys.Host{ReadOnly: readOnlyNow}}
	plat, _ := platform.Detect(platform.DefaultOSRelease)
	// Imports run longer commands (zpool import, dracut): a longer timeout.
	mgr := &manage.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 15 * time.Minute}, Store: store,
		Inventory: invSvc.Get, Refresh: invSvc.Invalidate, Platform: plat}
	jobStore, err := jobs.OpenStore(filepath.Join(*stateDir, "packrat.db"))
	if err != nil {
		fatal("job database", err)
	}
	defer jobStore.Close()
	runner := &jobs.Runner{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 2 * time.Minute}, Store: jobStore, Config: store,
		Inventory: invSvc.Get, Managing: func() bool { return !readOnlyNow() }}
	if filepath.Clean(*stateDir) == filepath.Dir(sys.SnapDiffLog) {
		runner.DiffLog = sys.SnapDiffLog
	}
	notifier := &notify.Notifier{DB: jobStore.DB(), Config: store, Inventory: invSvc.Get, Host: host, BaseURL: url,
		LastSync: jobStore.LastSynced, KV: jobStore}
	var dockerMgr *docker.Manager // set below, before any job runs
	runner.OnFinish = func(j *jobs.Job) {
		if j.Kind == "disk" || j.Task == jobs.BringBack {
			invSvc.Invalidate() // the pool's disks, or its datasets, changed: show it as it is now
		}
		notifier.JobFinished(j)
		dockerMgr.JobDone(j)
	}
	mgr.Creating = jobStore.Creating
	invSvc.KV = jobStore // before the first Get
	invSvc.Setup, invSvc.Names = mgr.SettingUp, mgr.ArrayNames
	mgr.Queue = func(ctx context.Context, d jobs.DiskJob, user string) (int64, error) {
		j, err := runner.SubmitDiskJob(ctx, d, user)
		if err != nil {
			return 0, err
		}
		return j.ID, nil
	}
	dsMgr := &datasets.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 10 * time.Minute}, Refresh: invSvc.Invalidate, Shares: store.Shares, Store: store}
	svMgr := &subvols.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 10 * time.Minute}, Store: store, Inventory: invSvc.Get, Refresh: invSvc.Invalidate, Holders: dsMgr}
	snaps := &snapshots.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 10 * time.Minute}, Store: store, Subvols: svMgr,
		LastRun: func(plan string) *snapshots.Run {
			j, err := jobStore.LastFinished("snapshot-"+plan, "snapshot")
			if err != nil || j == nil || j.Finished == nil {
				return nil
			}
			return &snapshots.Run{ID: j.ID, State: j.State, Outcome: j.Outcome, Result: j.Result, Finished: *j.Finished}
		}}
	runner.Snapshots = snapJobs{snaps}
	// rclone remotes (#115): sync jobs check their remotes; a remote shows
	// the sync jobs that use it
	remoteMgr := &remotes.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 2 * time.Minute}, SharesOn: func(dir string) ([]string, error) {
		sh, err := store.Shares()
		if err != nil {
			return nil, err
		}
		var names []string
		for _, s := range sh.Shares {
			if p := path.Clean(s.Path); p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/") {
				names = append(names, s.Name)
			}
		}
		return names, nil
	}, UsedBy: func(name string) ([]string, error) {
		cfg, err := store.Syncs()
		if err != nil {
			return nil, fmt.Errorf("syncs.toml: %w", err)
		}
		var out []string
		for _, j := range cfg.Rclone {
			if strings.HasPrefix(j.From, name+":") || strings.HasPrefix(j.To, name+":") {
				out = append(out, "sync job "+j.Name)
			}
		}
		b, err := store.Backups()
		if err != nil {
			return out, fmt.Errorf("backups.toml: %w", err)
		}
		for _, p := range b.Restic {
			if p.Repo.Kind == "rclone" && p.Repo.Remote == name {
				out = append(out, "backup "+p.Name)
			}
		}
		for _, r := range b.Repos {
			if r.Repo.Kind == "rclone" && r.Repo.Remote == name {
				out = append(out, "restic repository "+r.Name)
			}
		}
		return out, nil
	}}
	remoteNames := func(ctx context.Context) []string {
		rs, err := remoteMgr.List(ctx)
		if err != nil {
			return nil
		}
		var out []string
		for _, r := range rs {
			out = append(out, r.Name)
		}
		return out
	}
	syncMgr := &syncs.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 2 * time.Minute}, Store: store, RemoteNames: remoteNames,
		LastRun: func(name string) *snapshots.Run {
			j, err := jobStore.LastFinished("rsync-"+name, "rsync")
			if err != nil || j == nil || j.Finished == nil {
				return nil
			}
			return &snapshots.Run{ID: j.ID, State: j.State, Outcome: j.Outcome, Result: j.Result, Finished: *j.Finished}
		}}
	runner.Syncs = syncJobs{syncMgr}
	sys.SetSyncVersionFolders(syncMgr.VersionFolders) // where old versions may be removed
	resticMgr := &restic.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 10 * time.Minute}, Store: store, Platform: plat, RemoteNames: remoteNames,
		LastRun: func(name string) *snapshots.Run {
			j, err := jobStore.LastFinished("restic-"+name, "restic")
			if err != nil || j == nil || j.Finished == nil {
				return nil
			}
			return &snapshots.Run{ID: j.ID, State: j.State, Outcome: j.Outcome, Result: j.Result, Finished: *j.Finished}
		},
		LastCheck: func(repo string) *snapshots.Run {
			j, err := jobStore.LastFinished("restic-repo-"+repo, "restic-check")
			if err != nil || j == nil || j.Finished == nil {
				return nil
			}
			return &snapshots.Run{ID: j.ID, State: j.State, Outcome: j.Outcome, Result: j.Result, Finished: *j.Finished}
		},
		LastPruned: jobStore.LastPruned,
		LastJob: func(pool, task string) *snapshots.Run {
			j, err := jobStore.LastFinished(pool, task)
			if err != nil || j == nil || j.Finished == nil {
				return nil
			}
			return &snapshots.Run{ID: j.ID, State: j.State, Outcome: j.Outcome, Result: j.Result, Finished: *j.Finished}
		},
		Tests: func(plan string) []restic.TestRun { return testRuns(jobStore, plan) },
		Describe: func(ctx context.Context) restic.Machine {
			return describe(ctx, sys.Host{ReadOnly: func() bool { return true }, Timeout: time.Minute}, plat, invSvc.Get, &network.Manager{Host: sys.Host{ReadOnly: func() bool { return true }, Timeout: time.Minute}})
		},
		LastGood: func(name string) (time.Time, bool) { return jobStore.LastOK("restic-"+name, "restic") },
		PoolAt: func(ctx context.Context, dir string) (restic.PoolPlace, bool) {
			inv, err := invSvc.Get(ctx)
			if err != nil {
				return restic.PoolPlace{}, false
			}
			p, mount, ok := inv.PoolAt(dir)
			return restic.PoolPlace{Name: p.Name, Engine: engineLabel(p.Engine), Mount: mount}, ok
		}}
	// Phase 13: plans saved with their own repository move to repositories, once
	if moved, err := store.MigrateRestic(); err != nil {
		slog.Warn("restic: moving plans to repositories", "err", err)
	} else if moved {
		slog.Info("restic: plans moved to repositories (backups.toml)")
	}
	runner.Restic = resticJobs{resticMgr}
	replMgr := &replication.Manager{Subvols: svMgr, Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 2 * time.Minute}, Store: store, SSH: syncMgr,
		LastRun: func(name string) *snapshots.Run {
			j, err := jobStore.LastFinished("repl-"+name, "replication")
			if err != nil || j == nil || j.Finished == nil {
				return nil
			}
			return &snapshots.Run{ID: j.ID, State: j.State, Outcome: j.Outcome, Result: j.Result, Finished: *j.Finished}
		}}
	replMgr.Speed = func(name string) int64 {
		j, err := jobStore.LastFinished("repl-"+name, "replication")
		if err != nil || j == nil || j.Finished == nil || j.Started == nil {
			return 0
		}
		return replication.RunSpeed(j.Result, j.Finished.Sub(*j.Started))
	}
	runner.Replication = replJobs{replMgr}
	mgr.Busy = runner.Busy
	guard := &kernelguard.Guard{Host: sys.Host{ReadOnly: readOnlyNow}, Platform: plat, KV: jobStore, Managing: func() bool { return !readOnlyNow() },
		ZFSInUse: func(ctx context.Context) bool {
			inv, err := invSvc.Get(ctx)
			if err != nil {
				return true // can't tell: check anyway
			}
			for _, p := range inv.Pools {
				if p.Engine == "zfs" {
					return true
				}
			}
			return false
		}}
	// Packrat releases replace packratd and pkr where they are installed,
	// or, when an .rpm or .deb installed Packrat, install the release's
	// package with dnf or apt.
	sys.SetSelfPackage(sys.ReadInstallConf(sys.InstallConf))
	if exe, err := os.Executable(); err == nil {
		if exe, err = filepath.EvalSymlinks(exe); err == nil {
			sys.SetSelfDir(filepath.Dir(exe))
		}
	}
	upd := &updates.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 5 * time.Minute}, Config: store, KV: jobStore,
		Guard: guard, Platform: plat, Jobs: runner}
	runner.Updates = upd
	ddnsMgr := &ddns.Manager{Store: store, Files: sys.Host{ReadOnly: readOnlyNow, Timeout: time.Minute}, HTTP: &http.Client{Timeout: 30 * time.Second}, KV: jobStore,
		Managing: func() bool { return !readOnlyNow() }}
	wgMgr := &wireguard.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 2 * time.Minute}, Platform: plat, Store: store, Jobs: runner, Suggest: ddnsMgr.Name,
		FirewallZone: func(ctx context.Context) string {
			h := sys.Host{ReadOnly: readOnlyNow}
			if out, _ := h.Run(ctx, "systemctl", "is-active", "firewalld"); strings.TrimSpace(string(out)) != "active" {
				return ""
			}
			out, _ := h.Run(ctx, "firewall-cmd", "--get-default-zone")
			return strings.TrimSpace(string(out))
		}}
	// linked systems (owner, 2026-12-14): named by the host name's first label
	sysMgr := &systems.Manager{Store: store, Fingerprint: fingerprint,
		Name: func() string {
			h, err := os.Hostname()
			if err != nil || h == "" {
				h = host
			}
			return strings.SplitN(h, ".", 2)[0]
		},
		About: func() string { return strings.TrimSpace(plat.PrettyName + " · Packrat " + version.Version) }, URL: url}
	replMgr.Linked = sysMgr
	resticMgr.SSH = syncMgr
	resticMgr.Linked = replication.SettingsLinks{Manager: replMgr, Self: sysMgr.Name}
	copiesMgr := &copies.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 10 * time.Minute}, Store: store, Platform: plat, KV: jobStore,
		Managing: func() bool { return !readOnlyNow() }, Self: sysMgr.Name, Cert: systems.CertificateAt}
	pcMgr := &computers.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 10 * time.Minute}, Store: store, Platform: plat, KV: jobStore,
		Managing: func() bool { return !readOnlyNow() }, Self: sysMgr.Name}
	bzMgr := &beszel.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: time.Minute}, Store: store, Jobs: runner, Inventory: invSvc.Get,
		Managing: func() bool { return !readOnlyNow() }, Arch: runtime.GOARCH}
	pgMgr := &pangolin.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: time.Minute}, Store: store, Jobs: runner,
		HTTP: &http.Client{Timeout: 30 * time.Second}, Arch: runtime.GOARCH, SelfPort: portOf(*listen)}
	var proxyMgr *proxy.Manager // made below, with Docker's ports
	var covMgr *coverage.Manager
	notifier.Extra = func(ctx context.Context) map[string]notify.Condition {
		c := kernelguard.Conditions(guard.Last())
		if c == nil {
			c = map[string]notify.Condition{}
		}
		if v, err := ddnsMgr.Read(); err == nil && v.On && v.Error != "" {
			c["ddns_failed:"+v.Name] = notify.Condition{Event: "ddns_failed", Title: "Dynamic DNS can't update " + v.Name, Detail: v.Error, Link: "/network"}
		}
		if proxyMgr != nil {
			for k, v := range proxyMgr.Conditions() {
				c[k] = v
			}
		}
		for k, v := range wgMgr.Conditions(ctx) {
			c[k] = v
		}
		for k, v := range pgMgr.Conditions(ctx) {
			c[k] = v
		}
		for k, v := range upd.Conditions() {
			c[k] = v
		}
		for repo, age := range resticMgr.SettingsOverdue() {
			c["settings_overdue:"+repo] = notify.Condition{Event: "settings_overdue", Title: "This NAS's settings weren't backed up to " + repo,
				Detail: fmt.Sprintf("No good backup there for %d days. If the system disk fails now, what changed since is lost.", int(age.Hours()/24)), Link: "/backups?settings=1"}
		}
		if covMgr != nil {
			for k, a := range covMgr.Alerts(ctx) {
				c["coverage_lost:"+k] = notify.Condition{Event: "coverage_lost", Title: a.Title, Detail: a.Detail, Link: "/backups?coverage=1"}
			}
		}
		for _, v := range sysMgr.Conditions() {
			c[v.Key] = notify.Condition{Event: "system_unreachable", Title: v.Title, Detail: v.Detail, Link: "/system?show=systems"}
		}
		for _, v := range copiesMgr.Conditions(ctx) {
			c[v.Key] = notify.Condition{Event: "copies_overdue", Title: v.Title, Detail: v.Detail, Link: v.Link}
		}
		for _, v := range pcMgr.Conditions(ctx) {
			c[v.Key] = notify.Condition{Event: v.Event, Title: v.Title, Detail: v.Detail, Link: v.Link}
		}
		if p := runner.ScheduleProblem(); p != "" {
			if c == nil {
				c = map[string]notify.Condition{}
			}
			c["maintenance_problem:schedule"] = notify.Condition{Event: "maintenance_problem", Title: "Some jobs could not be scheduled",
				Detail: p + " · fix the file (or the setting) and the missed runs are caught up", Link: "/storage/maintenance"}
		}
		return c
	}
	// dnf can take a while to refresh metadata or read the history.
	netSampler := &netstat.Sampler{Src: netstat.DefaultSources}
	tsMgr := &tailscale.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 2 * time.Minute}, Platform: plat, Store: store, Jobs: runner, LAN: shares.DefaultLAN,
		Hostname: func() string { h, _ := os.Hostname(); return h }}
	ztMgr := &zerotier.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: time.Minute}, Platform: plat, Jobs: runner}
	nbMgr := &netbird.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 2 * time.Minute}, Platform: plat, Jobs: runner,
		Hostname: func() string { h, _ := os.Hostname(); return h }}
	accMgr := &accounts.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 10 * time.Minute}, Store: store, Platform: plat}
	// Files (#114): every share, with its pool, for the file browser
	filesMgr := &files.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: time.Minute}, Managing: func() bool { return !readOnlyNow() }, Places: func(ctx context.Context) ([]files.Place, error) {
		sh, err := store.Shares()
		if err != nil {
			return nil, err
		}
		inv, _ := invSvc.Get(ctx)
		out := []files.Place{}
		for _, s := range sh.Shares {
			p := files.Place{Name: s.Name, Kind: "share", Root: s.Path, Access: s.Access}
			best, btr := "", false
			if inv != nil {
				for _, pl := range inv.Pools {
					mp := strings.TrimSuffix(pl.Mountpoint, "/")
					if pl.Imported && mp != "" && (s.Path == mp || strings.HasPrefix(s.Path, mp+"/")) && len(mp) > len(best) {
						best, p.Pool, p.Engine, btr = mp, pl.Name, pl.Engine, pl.Btrfs()
					}
				}
			}
			// ZFS datasets; on Btrfs a share inside the pool (a subvolume's
			// folder: its snapshots are found when asked), not the pool's
			// top folder, which no snapshot holds (#294)
			p.Snapshots = p.Engine == "zfs" || (btr && path.Clean(s.Path) != best)
			out = append(out, p)
		}
		return out, nil
	}, MountList: func(ctx context.Context) ([]files.Place, error) {
		// pools and disks mounted outside a pool, for admins (2026-12-20)
		inv, err := invSvc.Get(ctx)
		if err != nil {
			return nil, err
		}
		return files.MountPlaces(inv), nil
	}}
	mon := &monitor.Monitor{Root: "/", Inventory: invSvc.Get, DB: jobStore.DB()}
	// Btrfs snapshots in Files (Phase 6): the subvolume holding the share
	filesMgr.BtrfsSnapshots = func(ctx context.Context, dir string) []files.Snapshot {
		var out []files.Snapshot
		for _, s := range svMgr.SnapshotsOf(ctx, dir) {
			out = append(out, files.NewSnapshot(s.ID, s.Taken, s.Root))
		}
		return out
	}
	shareMgr := &shares.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 10 * time.Minute}, Store: store, Platform: plat, Accounts: accMgr, WebPort: portOf(*listen)}
	svMgr.Shares = shareMgr
	prober := &apps.Prober{} // which ports answer HTTPS: the Docker page and the reverse proxy share it
	dockerMgr = &docker.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 30 * time.Minute}, Platform: plat, Store: store, Inventory: invSvc.Get, LAN: shares.DefaultLAN, Jobs: runner, KV: jobStore, Probe: prober.Probe, Datasets: dsMgr}
	runner.StackReview, runner.StackStep = dockerMgr.Recheck, dockerMgr.StackStep
	resticMgr.AppData = dockerMgr.AppData
	covMgr = &coverage.Manager{Subvolumes: svMgr.All, Store: store, Inventory: invSvc.Get, Stacks: dockerMgr.AppData, Remotes: remoteMgr.List, KV: jobStore, LastCheck: resticMgr.LastCheck, Failing: jobStore.Failing,
		LastTest: func(plan string) (*time.Time, bool) {
			var good *time.Time
			if t, ok := jobStore.LastOK("restic-"+plan, "restic-test"); ok {
				good = &t
			}
			j, err := jobStore.LastFinished("restic-"+plan, "restic-test")
			return good, err == nil && j != nil && j.State == jobs.Failed
		},
		Mounts: func() []appdata.Mount {
			b, _ := os.ReadFile("/proc/self/mountinfo")
			return appdata.ParseMounts(string(b))
		},
		Disks: func(inv *inventory.Inventory) map[string]string {
			out := map[string]string{}
			for _, p := range files.MountPlaces(inv) {
				if p.Kind == files.KindDisk {
					out[p.Root] = p.Name
				}
			}
			return out
		},
		LastCopy: func(pool, task string) (coverage.Copied, bool) {
			c, ok := jobStore.LastCopy(pool, task)
			return coverage.Copied(c), ok
		},
		Measure: func(ctx context.Context, dir string) (int64, bool, error) {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			s, err := dockerMgr.Measure(ctx, dir)
			return s.Bytes, s.Partial, err
		}}
	runner.Ends = func(pool string) ([]string, string) {
		b, err := store.Backups()
		s, err2 := store.Syncs()
		if err != nil || err2 != nil {
			return nil, ""
		}
		return coverage.Ends(b, s, pool)
	}
	dockerMgr.Subvolume = func(ctx context.Context, dir string) string {
		inv, err := invSvc.Get(ctx)
		if err != nil {
			return ""
		}
		for _, p := range inv.Pools {
			rel, ok := strings.CutPrefix(dir, p.Mountpoint+"/")
			if p.Engine != "btrfs" || p.Mountpoint == "" || !ok {
				continue
			}
			if ov, err := svMgr.List(ctx, p.Name); err == nil && slices.ContainsFunc(ov.Subvolumes, func(s subvols.Subvol) bool { return s.Path == rel }) {
				return p.Mountpoint
			}
		}
		return ""
	}
	dockerMgr.Notify = func(ctx context.Context, title, detail string) error {
		return notifier.Event(ctx, "stack_updates", title, detail, "/docker")
	}
	dockerMgr.Report = func(ctx context.Context, problem bool, title, detail, stack string) error {
		event, link := "stacks_updated", "/docker"
		if problem {
			event = "stack_update_failed"
		}
		if stack != "" {
			link += "?" + neturl.Values{"stack": {stack}}.Encode()
		}
		return notifier.Event(ctx, event, title, detail, link)
	}
	dockerMgr.Window, dockerMgr.WindowText, dockerMgr.ReadOnly = upd.WindowEnd, upd.WindowText, readOnlyNow
	dockerMgr.SystemUpdate = func() bool { return runner.ActiveUpdate() != nil }
	runner.StackWindows = func(from, to time.Time) ([]time.Time, []string) {
		names := dockerMgr.AutoStacks()
		if len(names) == 0 {
			return nil, nil
		}
		return upd.Windows(from, to), names
	}
	dockerMgr.Shared = func(ctx context.Context, dir string) []string {
		var out []string
		for _, h := range dsMgr.HoldersAt(ctx, dir) {
			if h.Kind == "share" || h.Kind == "export" {
				out = append(out, h.Name)
			}
		}
		return out
	}
	sys.SetStackFolders(func() []string {
		rec, _ := store.Stacks()
		var out []string
		for _, s := range rec.Stacks {
			for _, f := range s.Files[:min(1, len(s.Files))] {
				out = append(out, filepath.Dir(f))
			}
			if s.MovedFrom != "" {
				out = append(out, s.MovedFrom)
			}
		}
		return out
	})
	proxyMgr = &proxy.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 2 * time.Minute}, Platform: plat, Store: store, Jobs: runner,
		HTTP: &http.Client{Timeout: 30 * time.Second}, KV: jobStore, Managing: func() bool { return !readOnlyNow() },
		FirewallZone: wgMgr.FirewallZone, SelfPort: portOf(*listen), Probe: prober.Probe, Arch: runtime.GOARCH,
		IDHTTP: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		Containers: func(ctx context.Context) ([]proxy.App, []proxy.Holder) {
			var apps []proxy.App
			web, held := dockerMgr.ProxyView(ctx)
			for _, p := range web {
				if p.Port == 80 || p.Port == 443 {
					continue
				}
				label := p.Service
				if p.Stack != "" && p.Stack != p.Service {
					label += " (" + p.Stack + ")"
				}
				to := "127.0.0.1:" + strconv.Itoa(p.Port)
				if p.Scheme == "https" {
					to = "https://" + to
				}
				apps = append(apps, proxy.App{Label: label + " · " + strconv.Itoa(p.Port), To: to, Stack: p.Stack})
			}
			var hs []proxy.Holder
			for _, p := range held {
				hs = append(hs, proxy.Holder{Port: p.Port, Service: p.Service, Stack: p.Stack})
			}
			return apps, hs
		}}
	// the Docker page's CPU and memory come from the system monitor (owner, 2026-12-13)
	dockerMgr.Usage = func() map[string]docker.Usage {
		cs := mon.Containers()
		if cs == nil {
			return nil
		}
		out := make(map[string]docker.Usage, len(cs))
		for id, u := range cs {
			out[id] = docker.Usage{CPU: u.CPU, Mem: u.Mem}
		}
		return out
	}
	// Destroying a pool removes its shares and stacks, and checks for open files.
	mgr.Shares, mgr.Docker, mgr.Holders = shareMgr, dockerMgr, dsMgr
	appsMgr := &apps.Manager{Store: store, Docker: dockerMgr.Containers, Proxy: store.Proxy, IconDir: filepath.Join(*stateDir, "icons")}
	toolsMgr := &tools.Manager{Host: sys.Host{ReadOnly: readOnlyNow}, Platform: plat, Jobs: runner, UpstreamAPI: tools.GitHubAPI}
	// restoring a settings backup (Phase 18 part 2)
	recoverer := &recovery.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 10 * time.Minute}, Store: store, Platform: plat, Version: version.Version,
		Dir: sys.RecoveryDir, Restic: resticMgr, Pools: mgr, Accounts: accMgr, Shares: shareMgr, Remotes: remoteMgr, Tools: toolsMgr,
		Links:     sysMgr,
		Access:    recovery.Access{DDNS: ddnsMgr, WireGuard: wgMgr, Pangolin: pgMgr, Proxy: proxyMgr},
		Inventory: invSvc.Get, Refresh: invSvc.Invalidate, Managing: func() bool { return !readOnlyNow() }, Submit: runner.SubmitRecovery,
		Active: func(id int64) bool { j, err := runner.Get(id); return err == nil && j.Active() }}
	runner.Recovery = recoverer
	resticMgr.Waiting, resticMgr.DropWaiting = recoverer.SettingsWaiting, recoverer.DropSettings
	srv := &api.Server{
		Recovery:  recoverer,
		Monitor:   mon,
		NetConfig: &network.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 2 * time.Minute}},
		Status: func() status.Status {
			s := status.Collect(status.DefaultSources)
			s.Mode, s.TLSFingerprint, s.URL = string(modes.Get()), fingerprint, url
			return s
		},
		Inventory: invSvc.Get,
		Network:   netSampler.Snapshot,
		Auth:      &api.Auth{Store: store, Sessions: &auth.Sessions{DB: jobStore.DB()}, Throttle: &auth.Throttle{}, Hostname: host, TLSFingerprint: fingerprint},
		Modes:     modes,
		Manage:    mgr,
		Jobs:      runner,
		Notify:    notifier,
		Kernel:    guard,
		Accounts:  accMgr,
		Tailscale: tsMgr,
		ZeroTier:  ztMgr,
		NetBird:   nbMgr,
		Beszel:    bzMgr,
		Pangolin:  pgMgr,
		WireGuard: wgMgr,
		Quotas:    &quotas.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: time.Minute}, Store: store, Level: filesMgr.Level},
		DAV:       &dav.Manager{Store: store, Files: filesMgr, KV: jobStore, ReadOnly: readOnlyNow},
		Proxy:     proxyMgr,
		DDNS:      ddnsMgr,
		Shares:    shareMgr,
		Files:     filesMgr,
		Remotes:   remoteMgr,
		Firewall: func(ctx context.Context) (*firewall.Status, error) {
			want, err := firewallWant(store)
			if err != nil {
				return nil, err
			}
			return firewall.Read(ctx, sys.Host{ReadOnly: readOnlyNow}, plat, store, want)
		},
		FirewallPlan: func(ctx context.Context, q firewall.Request) (*firewall.Change, error) {
			want, err := firewallWant(store)
			if err != nil {
				return nil, err
			}
			return firewall.PlanChange(ctx, sys.Host{ReadOnly: readOnlyNow}, plat, store, want, firewall.Env{WebPort: portOf(*listen)}, q)
		},
		FirewallApply: func(ctx context.Context, q firewall.Request) (*firewall.Applied, error) {
			want, err := firewallWant(store)
			if err != nil {
				return nil, err
			}
			h := sys.Host{ReadOnly: readOnlyNow, Timeout: 10 * time.Minute}
			return firewall.Apply(ctx, h, h, plat, store, want, firewall.Env{WebPort: portOf(*listen)}, q, tz.Now())
		},
		Datasets: dsMgr,
		Subvols:  svMgr,
		// pulling images can take a while
		Snapshots:   snaps,
		Syncs:       syncMgr,
		Restic:      resticMgr,
		Coverage:    covMgr,
		Replication: replMgr,
		Docker:      dockerMgr,
		Apps:        appsMgr,
		Systems:     sysMgr,
		Copies:      copiesMgr,
		Computers:   pcMgr,
		// the desktop's pictures (its settings are in /etc/packrat/desktops)
		WallpaperDir: filepath.Join(*stateDir, "wallpapers"),
		// Installing Samba or NFS can take a while.
		System: &system.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 10 * time.Minute}, Platform: plat,
			Disks: func(ctx context.Context) int {
				inv, err := invSvc.Get(ctx)
				if err != nil {
					return 0
				}
				return len(inv.Disks)
			}},
		Setup:   &api.Setup{Store: store},
		Updates: upd,
		Clients: func(ctx context.Context) ([]clients.Client, error) {
			return clients.Read(ctx, sys.Host{ReadOnly: readOnlyNow})
		},
		Tools: toolsMgr,
	}
	srv.Spindown = &spindown.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: time.Minute}, Store: store, Inventory: invSvc.Get, Readings: invSvc,
		KV: jobStore, Using: runner.Using, Managing: func() bool { return !readOnlyNow() }, Window: upd.Window}
	mgr.SpinsDown = srv.Spindown.Other
	srv.Logs = &syslogs.Manager{Host: sys.Host{ReadOnly: readOnlyNow, Timeout: time.Minute}}
	notifier.Log = &logalerts.Watcher{Logs: srv.Logs, Host: sys.Host{ReadOnly: readOnlyNow, Timeout: 20 * time.Second}, KV: jobStore,
		Bays: store.Bays, Container: dockerMgr.NameOf,
		PoolMuted: func(p inventory.Pool) bool {
			recs, _ := store.Pools()
			return slices.ContainsFunc(recs, func(r config.ManagedPool) bool { return r.Is(p.ID, p.Engine, p.UUID) && !r.Alerts })
		}}
	// First-run setup: with no admin yet, the web wizard needs this code.
	// It is shown here (the journal) and by `sudo pkr setup code`.
	if code, err := srv.Setup.Code(); err != nil {
		slog.Warn("first-run setup code", "err", err)
	} else if code != "" {
		slog.Warn("no admin account yet: open the web UI and enter this setup code, or run sudo pkr admin init", "setup_code", code, "url", url)
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", srv.Handler())
	// WebDAV (Phase 10): Basic sign-in with WebDAV passwords, not sessions
	mux.Handle("/dav/", srv.DAV)
	mux.Handle("/dav", srv.DAV)
	// the home-screen app's manifest, named after this NAS (Phase 10)
	mux.Handle("GET /manifest.webmanifest", securityHeaders(webui.Manifest(func() string { h, _ := os.Hostname(); return h })))
	mux.Handle("/", securityHeaders(webui.Handler()))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go netSampler.Run(ctx)
	go mon.Run(ctx)
	go runner.Run(ctx)
	go srv.Spindown.Run(ctx)
	go filesMgr.RunPurge(ctx)
	go guard.Run(ctx)
	go upd.Run(ctx)
	go ddnsMgr.Run(ctx)
	go bzMgr.Watch(ctx) // the agent's pools follow Packrat's
	go dockerMgr.RunUpdateChecks(ctx)
	go dockerMgr.RunAutoUpdates(ctx)
	go proxyMgr.Run(ctx)
	// Accounts with rsync on get today's shell and keys files (#92), once
	// Packrat may change the system.
	go func() {
		for {
			if !readOnlyNow() {
				changed, err := accMgr.Reconcile(ctx)
				for _, c := range changed {
					slog.Info("rsync sign-in brought up to date", "change", c)
				}
				if err != nil {
					slog.Warn("rsync sign-in not fully up to date", "err", err)
				}
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			}
		}
	}()
	go sysMgr.Run(ctx)
	go replMgr.RunLinked(ctx)
	go resticMgr.RunLinked(ctx)
	go copiesMgr.Run(ctx)
	go pcMgr.Run(ctx, func(err error) { slog.Warn("the restic server for other computers", "err", err) })
	go notifier.Run(ctx)

	errc := make(chan error, 3)
	var servers []*http.Server
	serve := func(s *http.Server, ln net.Listener) {
		servers = append(servers, s)
		go func() { errc <- s.Serve(ln) }()
	}
	if *socket != "" {
		ln, err := listenUnix(*socket, *socketGroup)
		if err != nil {
			fatal("unix socket "+*socket, err)
		}
		slog.Info("listening", "socket", *socket)
		serve(&http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second,
			ConnContext: func(ctx context.Context, _ net.Conn) context.Context { return api.WithLocal(ctx) }}, ln)
	}
	if *listen != "" {
		ln, err := net.Listen("tcp", *listen)
		if err != nil {
			fatal("listen "+*listen, err)
		}
		if *insecureHTTP {
			slog.Warn("serving plain HTTP: development only", "addr", *listen)
			serve(&http.Server{Handler: api.Compress(mux), ReadHeaderTimeout: 10 * time.Second}, ln)
		} else {
			tlsLn, plainLn := tlscert.Split(ln)
			slog.Info("listening", "url", url)
			serve(&http.Server{Handler: forgetHSTS(api.Compress(mux)), ReadHeaderTimeout: 10 * time.Second}, tls.NewListener(tlsLn, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}))
			serve(&http.Server{Handler: tlscert.RedirectHandler(), ReadHeaderTimeout: 10 * time.Second}, plainLn)
		}
	}
	if len(servers) == 0 {
		fatal("nothing to listen on", errors.New("set -socket or -listen"))
	}

	failed := false
	select {
	case <-ctx.Done():
	case err := <-errc:
		// A server stopped without a stop signal: exit nonzero so systemd
		// restarts packratd (Restart=on-failure).
		failed = true
		slog.Error("server stopped", "err", err)
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(shutdownCtx)
	}
	if failed {
		os.Exit(1)
	}
	slog.Info("stopped")
}

func fatal(what string, err error) {
	slog.Error(what, "err", err)
	os.Exit(1)
}

func webURL(listen, host string, https bool) string {
	h, port, err := net.SplitHostPort(listen)
	if err != nil {
		return ""
	}
	if h == "" || h == "0.0.0.0" || h == "::" {
		h = host
	}
	scheme := "http"
	if https {
		scheme = "https"
	}
	return scheme + "://" + net.JoinHostPort(h, port)
}

// securityHeaders hardens the UI pages.
func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// Only Packrat's own pages may frame it: the desktop (preview)
		// shows each screen in a window, a frame of the same origin.
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'self'")
		w.Header().Set("Referrer-Policy", "same-origin")
		h.ServeHTTP(w, r)
	})
}

// forgetHSTS tells browsers to drop an HTTPS-only rule for this name.
// Packrat used to set one for a year, but the rule covers the name on
// every port: opened by a name with a trusted certificate, it turned the
// shortcuts to apps' own http ports into https, which they don't speak.
// max-age=0 rather than no header, so browsers that kept the rule forget
// it. Packrat's port redirects http to https itself.
func forgetHSTS(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Strict-Transport-Security", "max-age=0")
		h.ServeHTTP(w, r)
	})
}

// listenUnix creates the socket directory, removes a stale socket and
// listens with permissions limited to the owner and group.
func listenUnix(path, group string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o660); err != nil {
		ln.Close()
		return nil, err
	}
	if group != "" {
		g, err := user.LookupGroup(group)
		if err != nil {
			ln.Close()
			return nil, err
		}
		gid, err := strconv.Atoi(g.Gid)
		if err != nil {
			ln.Close()
			return nil, err
		}
		if err := os.Chown(path, -1, gid); err != nil {
			ln.Close()
			return nil, err
		}
	}
	return ln, nil
}

// snapJobs lets the job runner run snapshot plans.
type snapJobs struct{ *snapshots.Manager }

func (s snapJobs) Due(from, to time.Time) ([]jobs.SnapshotSlot, error) {
	var out []jobs.SnapshotSlot
	slots, err := s.Manager.Due(from, to)
	if err != nil {
		return nil, err
	}
	for _, d := range slots {
		out = append(out, jobs.SnapshotSlot{Plan: d.Plan, At: d.At})
	}
	return out, nil
}

// syncJobs lets the job runner run sync jobs.
type syncJobs struct{ *syncs.Manager }

func (s syncJobs) Due(from, to time.Time) ([]jobs.SnapshotSlot, error) {
	var out []jobs.SnapshotSlot
	slots, err := s.Manager.Due(from, to)
	if err != nil {
		return nil, err
	}
	for _, d := range slots {
		out = append(out, jobs.SnapshotSlot{Plan: d.Name, At: d.At})
	}
	return out, nil
}

// replJobs lets the job runner run replication plans.
type replJobs struct{ *replication.Manager }

func (s replJobs) Due(from, to time.Time) ([]jobs.SnapshotSlot, error) {
	var out []jobs.SnapshotSlot
	slots, err := s.Manager.Due(from, to)
	if err != nil {
		return nil, err
	}
	for _, d := range slots {
		out = append(out, jobs.SnapshotSlot{Plan: d.Name, At: d.At})
	}
	return out, nil
}

// resticJobs lets the job runner run restic plans.
type resticJobs struct{ *restic.Manager }

func (s resticJobs) Due(from, to time.Time) ([]jobs.SnapshotSlot, error) {
	var out []jobs.SnapshotSlot
	slots, err := s.Manager.Due(from, to)
	if err != nil {
		return nil, err
	}
	for _, d := range slots {
		out = append(out, jobs.SnapshotSlot{Plan: d.Name, At: d.At})
	}
	return out, nil
}

// DueChecks lists the repository checks due (Phase 13).
func (s resticJobs) DueChecks(from, to time.Time) ([]jobs.SnapshotSlot, error) {
	var out []jobs.SnapshotSlot
	slots, err := s.Manager.DueChecks(from, to)
	if err != nil {
		return nil, err
	}
	for _, d := range slots {
		out = append(out, jobs.SnapshotSlot{Plan: d.Name, At: d.At})
	}
	return out, nil
}

// DueCopies and DueTests list the second copies and test restores due
// (Phase 24).
func (s resticJobs) DueCopies(from, to time.Time) ([]jobs.SnapshotSlot, error) {
	return jobSlots(s.Manager.DueCopies(from, to))
}

func (s resticJobs) DueTests(from, to time.Time) ([]jobs.SnapshotSlot, error) {
	return jobSlots(s.Manager.DueTests(from, to))
}

func jobSlots(slots []restic.Slot, err error) ([]jobs.SnapshotSlot, error) {
	var out []jobs.SnapshotSlot
	for _, d := range slots {
		out = append(out, jobs.SnapshotSlot{Plan: d.Name, At: d.At})
	}
	return out, err
}

// testRuns are a plan's last test restores, from the job history.
func testRuns(st *jobs.Store, plan string) []restic.TestRun {
	js, err := st.Tests(plan, 12)
	if err != nil {
		slog.Warn("restic: reading the test restores", "plan", plan, "err", err)
		return nil
	}
	var out []restic.TestRun
	for _, j := range js {
		if j.Finished == nil {
			continue
		}
		t := restic.TestRun{ID: j.ID, Finished: *j.Finished, State: j.State, Outcome: j.Outcome, Result: j.Result, Snapshot: j.Params["snapshot"]}
		t.Files, _ = strconv.Atoi(j.Params["files"])
		t.Bytes, _ = strconv.ParseInt(j.Params["bytes"], 10, 64)
		t.FailedCount, _ = strconv.Atoi(j.Params["failed_count"])
		json.Unmarshal([]byte(j.Params["failed"]), &t.Failed) //nolint:errcheck // none
		out = append(out, t)
	}
	return out
}

// firewallWant is what the shares, the users and the restic server need from the firewall.
func firewallWant(store *config.Store) (map[string]string, error) {
	sh, err := store.Shares()
	if err != nil {
		return nil, err
	}
	accs, _, err := store.Accounts()
	if err != nil {
		return nil, err
	}
	pcs, err := store.Computers()
	if err != nil {
		return nil, err
	}
	return firewall.Want(sh, accs, pcs), nil
}

// portOf is the port of a listen address (":8484"); 0 when it has none.
func portOf(listen string) int {
	_, p, err := net.SplitHostPort(listen)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(p)
	return n
}
