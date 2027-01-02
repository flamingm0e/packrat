// Package api implements packratd's HTTP API. The UI and pkr are both
// clients of it; the contract is api/openapi.yaml.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"packrat/internal/computers"
	"packrat/internal/copies"
	"packrat/internal/coverage"
	"packrat/internal/files"
	"packrat/internal/remotes"
	"strings"
	"time"

	"packrat/internal/accounts"
	"packrat/internal/apps"
	"packrat/internal/beszel"
	"packrat/internal/clients"
	"packrat/internal/datasets"
	"packrat/internal/dav"
	"packrat/internal/ddns"
	"packrat/internal/disks"
	"packrat/internal/docker"
	"packrat/internal/firewall"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
	"packrat/internal/kernelguard"
	"packrat/internal/manage"
	"packrat/internal/monitor"
	"packrat/internal/netbird"
	"packrat/internal/netstat"
	"packrat/internal/network"
	"packrat/internal/notify"
	"packrat/internal/pangolin"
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
	"packrat/internal/syslogs"
	"packrat/internal/system"
	"packrat/internal/systems"
	"packrat/internal/tailscale"
	"packrat/internal/tools"
	"packrat/internal/tz"
	"packrat/internal/updates"
	"packrat/internal/wireguard"
	"packrat/internal/zerotier"
)

// Server holds the API's dependencies.
type Server struct {
	// Status returns the current system summary.
	Status func() status.Status
	// Inventory returns the (cached) disk and pool inventory.
	Inventory func(ctx context.Context) (*inventory.Inventory, error)
	// Network returns recent throughput of the default-route interface.
	Network func() netstat.Throughput
	// Auth and Modes enable login and read-only mode. A nil Auth (tests,
	// local-only use) disables the login check.
	Auth  *Auth
	Modes *Modes
	// Manage adopts, imports and lets go of pools (nil: not offered).
	Manage *manage.Manager
	// Monitor is the system monitor (nil: not offered).
	Monitor *monitor.Monitor
	// Jobs runs maintenance (nil: not offered).
	Jobs *jobs.Runner
	// copies are the reviews of copies in Files (Phase 16).
	copies copyPlans
	// Notify sends alerts (nil: not offered). Its settings are Packrat's
	// own and change nothing on the system, so they work in read-only
	// mode too (owner decision 2026-12-04).
	Notify *notify.Notifier
	// Apps are the tiles on Overview (nil: not offered). Packrat's own
	// settings, so they work in read-only mode too.
	Apps *apps.Manager
	// Systems links other Packrat systems (nil: not offered).
	Systems *systems.Manager
	// Copies stores linked systems' ZFS copies (nil: not offered; needs
	// Systems).
	Copies *copies.Manager
	// Computers is the restic server other computers back up to (Phase 24).
	Computers *computers.Manager
	// WallpaperDir keeps the desktop's pictures (default
	// /var/lib/packrat/wallpapers).
	WallpaperDir string
	// Remotes are rclone remotes (#115; nil: not offered).
	Remotes *remotes.Manager
	// Files is the file browser (#114; nil: not offered).
	Files *files.Manager
	// Accounts manages NAS users and groups (nil: not offered).
	Accounts *accounts.Manager
	// Shares manages SMB and NFS shares (nil: not offered).
	Shares *shares.Manager
	// Firewall reads the firewall and what shares and SSH need (nil: not offered).
	Firewall func(ctx context.Context) (*firewall.Status, error)
	// Tailscale is Network › Remote access's Tailscale (nil: not offered).
	Tailscale *tailscale.Manager
	// ZeroTier is Network › Remote access's ZeroTier (nil: not offered).
	ZeroTier *zerotier.Manager
	// NetBird is Network › Remote access's NetBird (nil: not offered).
	NetBird *netbird.Manager
	// Beszel is System › Monitoring › Beszel agent (nil: not offered).
	Beszel *beszel.Manager
	// Pangolin is Network › Services › Pangolin (nil: not offered).
	Pangolin *pangolin.Manager
	// WireGuard and DDNS are Remote access's WireGuard server and dynamic
	// DNS (nil: not offered).
	WireGuard *wireguard.Manager
	Proxy     *proxy.Manager
	// Quotas sets per-user limits on ZFS shares (nil: not offered).
	Quotas *quotas.Manager
	// DAV keeps users' WebDAV passwords (nil: not offered).
	DAV  *dav.Manager
	DDNS *ddns.Manager
	// FirewallPlan and FirewallApply turn the firewall on or off, keep it
	// on, or set LAN only (Phase 10; nil: not offered).
	FirewallPlan  func(ctx context.Context, q firewall.Request) (*firewall.Change, error)
	FirewallApply func(ctx context.Context, q firewall.Request) (*firewall.Applied, error)
	// Datasets manages ZFS datasets (nil: not offered).
	Datasets *datasets.Manager
	// Subvols manages Btrfs subvolumes and snapshots (nil: not offered).
	Subvols *subvols.Manager
	// Kernel is the kernel/ZFS guard (nil: not offered).
	Kernel *kernelguard.Guard
	// System reads and changes the host name, time zone and services (nil: not offered).
	System *system.Manager
	// Setup is first-run setup (nil: not offered; needs Auth).
	Setup *Setup
	// Docker shows and manages Compose stacks (nil: not offered).
	Docker *docker.Manager
	// Snapshots manages ZFS snapshot plans (nil: not offered). Runs go
	// through Jobs (task "snapshot", pool = the plan's name).
	Snapshots *snapshots.Manager
	// Syncs manages rsync sync jobs (nil: not offered). Runs go through
	// Jobs (task "rsync", pool = the job's name).
	Syncs *syncs.Manager
	// Restic manages restic backup plans (nil: not offered). Runs go
	// through Jobs (task restic, pool = the plan's name; restic-check and
	// restic-unlock, pool = the repository; restic-copy, pool = the copy's
	// name; restic-test, pool = the plan's name).
	Restic *restic.Manager
	// Coverage is the 3-2-1 check (nil: not offered).
	Coverage *coverage.Manager
	// Replication manages ZFS replication plans (nil: not offered). Runs
	// go through Jobs (task replication, pool = the plan's name).
	Replication *replication.Manager
	// NetConfig changes addresses and bonds (nil: not offered).
	NetConfig *network.Manager
	// Updates shows and installs system updates and restarts (nil: not offered).
	Updates *updates.Manager
	// Clients lists who is connected now: SMB, NFS, SSH (nil: not offered).
	Clients func(ctx context.Context) ([]clients.Client, error)
	// Recovery restores a settings backup (nil: not offered).
	Recovery *recovery.Manager
	pass     recoveryPass
	// Logs reads the system's log (nil: not offered).
	Logs *syslogs.Manager
	// Spindown spins idle disks down (nil: not offered).
	Spindown *spindown.Manager
	// Tools shows and installs storage tools (nil: not offered).
	Tools *tools.Manager
}

// Handler returns the HTTP handler for all API routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/status", s.getStatus)
	mux.HandleFunc("GET /api/v1/disks", s.listDisks)
	mux.HandleFunc("GET /api/v1/disks/{disk}", s.getDisk)
	mux.HandleFunc("GET /api/v1/pools", s.listPools)
	mux.HandleFunc("GET /api/v1/files/folders", s.listFolders)
	if s.Remotes != nil {
		mux.HandleFunc("GET /api/v1/remotes", s.listRemotes)
		mux.HandleFunc("GET /api/v1/remotes/providers", s.remoteProviders)
		mux.HandleFunc("POST /api/v1/remotes/add", s.changes(s.addRemote))
		mux.HandleFunc("POST /api/v1/remotes/import/preview", s.previewImport)
		mux.HandleFunc("POST /api/v1/remotes/import", s.changes(s.importRemotes))
		mux.HandleFunc("POST /api/v1/remotes/test", s.testRemote)
		mux.HandleFunc("POST /api/v1/remotes/remove", s.changes(s.removeRemote))
		mux.HandleFunc("POST /api/v1/remotes/mount/plan", s.mountRemote(false))
		mux.HandleFunc("POST /api/v1/remotes/mount/apply", s.changes(s.mountRemote(true)))
		mux.HandleFunc("POST /api/v1/remotes/unmount", s.changes(s.unmountRemote))
	}
	if s.Files != nil {
		mux.HandleFunc("GET /api/v1/files/places", s.filesPlaces)
		mux.HandleFunc("GET /api/v1/files/list", s.filesList)
		mux.HandleFunc("GET /api/v1/files/snapshots", s.filesSnapshots)
		mux.HandleFunc("GET /api/v1/files/versions", s.filesVersions)
		mux.HandleFunc("GET /api/v1/files/download", s.filesDownload)
		mux.HandleFunc("GET /api/v1/files/view", s.filesView)
		mux.HandleFunc("POST /api/v1/files/mkdir", s.changes(s.filesChange("mkdir")))
		mux.HandleFunc("POST /api/v1/files/rename", s.changes(s.filesChange("rename")))
		mux.HandleFunc("POST /api/v1/files/trash", s.changes(s.filesChange("trash")))
		mux.HandleFunc("POST /api/v1/files/restore", s.changes(s.filesChange("restore")))
		mux.HandleFunc("POST /api/v1/files/upload", s.changes(s.filesUpload))
		mux.HandleFunc("POST /api/v1/files/copy", s.changes(s.filesCopy))
		mux.HandleFunc("POST /api/v1/files/copy/plan", s.filesCopyPlan)
		if s.Jobs != nil {
			mux.HandleFunc("GET /api/v1/files/jobs/{id}", s.getFilesJob)
			mux.HandleFunc("POST /api/v1/files/jobs/{id}/cancel", s.changes(s.cancelFilesJob))
		}
		mux.HandleFunc("GET /api/v1/files/bin", s.filesBin)
		mux.HandleFunc("POST /api/v1/files/bin/restore", s.changes(s.filesBinChange("restore")))
		mux.HandleFunc("POST /api/v1/files/bin/delete", s.changes(s.filesBinChange("delete")))
		mux.HandleFunc("POST /api/v1/files/bin/empty", s.changes(s.filesBinChange("empty")))
	}
	mux.HandleFunc("GET /api/v1/pools/{pool}", s.getPool)
	if s.Recovery != nil {
		mux.HandleFunc("GET /api/v1/recovery", s.recoveryStatus)
		mux.HandleFunc("GET /api/v1/recovery/pools", s.recoveryPools)
		mux.HandleFunc("GET /api/v1/recovery/linked", s.recoveryLinked)
		mux.HandleFunc("POST /api/v1/recovery/linked/check", recoveryCall(s.recoveryLinkedCheck))
		mux.HandleFunc("POST /api/v1/recovery/linked", recoveryCall(s.recoveryLink))
		mux.HandleFunc("GET /api/v1/recovery/tools", s.recoveryNeeds)
		mux.HandleFunc("POST /api/v1/recovery/tools", recoveryCall(s.recoveryInstall))
		mux.HandleFunc("POST /api/v1/recovery/find", recoveryCall(s.recoveryFind))
		mux.HandleFunc("POST /api/v1/recovery/load", recoveryCall(s.recoveryLoad))
		mux.HandleFunc("POST /api/v1/recovery/review", recoveryCall(s.recoveryReview))
		mux.HandleFunc("POST /api/v1/recovery/start", recoveryCall(s.recoveryStart))
		mux.HandleFunc("POST /api/v1/recovery/again", s.changes(recoveryCall(s.recoveryAgain)))
		mux.HandleFunc("POST /api/v1/recovery/resume", s.changes(recoveryCall(s.recoveryResume)))
		mux.HandleFunc("POST /api/v1/recovery/turn-on", s.changes(recoveryCall(s.recoveryTurnOn)))
		mux.HandleFunc("POST /api/v1/recovery/forget", recoveryCall(s.recoveryForget))
		if s.Auth != nil && s.Setup != nil {
			mux.HandleFunc("POST /api/v1/recovery/begin", s.recoveryBegin)
			mux.HandleFunc("POST /api/v1/recovery/finish", s.recoveryFinish)
		}
	}
	mux.HandleFunc("GET /api/v1/network/throughput", s.getThroughput)
	if s.Clients != nil {
		// who is connected now (read-only; works in read-only mode)
		mux.HandleFunc("GET /api/v1/network/clients", func(w http.ResponseWriter, r *http.Request) {
			cs, err := s.Clients(r.Context())
			if err != nil {
				writeError(w, http.StatusInternalServerError, "failed", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"at": tz.Now().UTC(), "clients": nonNil(cs)})
		})
	}
	if s.Logs != nil {
		mux.HandleFunc("GET /api/v1/logs", s.getLogs)
		mux.HandleFunc("GET /api/v1/logs/about", s.aboutLogs)
		mux.HandleFunc("GET /api/v1/logs/download", s.downloadLogs)
		mux.HandleFunc("POST /api/v1/logs/keep", s.keepLogs)
	}
	if s.Spindown != nil {
		mux.HandleFunc("GET /api/v1/spindown", s.getSpindown)
		mux.HandleFunc("POST /api/v1/pools/{pool}/spindown", s.spindownChange(s.spindownPool))
		mux.HandleFunc("POST /api/v1/disks/{disk}/spindown", s.spindownChange(s.spindownDisk))
	}
	if s.Monitor != nil {
		mux.HandleFunc("GET /api/v1/monitor", s.getMonitor)
	}
	if s.Manage != nil {
		mux.HandleFunc("GET /api/v1/imports", s.listImports)
		mux.HandleFunc("POST /api/v1/imports/probe", s.probeDisks)
		mux.HandleFunc("POST /api/v1/imports/plan", s.planImport)
		mux.HandleFunc("POST /api/v1/imports/apply", s.changes(s.applyImport))
		mux.HandleFunc("GET /api/v1/builder", s.builderDisks)
		mux.HandleFunc("POST /api/v1/builder/plan", s.planCreate)
		mux.HandleFunc("POST /api/v1/builder/apply", s.changes(s.applyCreate))
		mux.HandleFunc("GET /api/v1/pools/{pool}/disks", s.poolDisks)
		mux.HandleFunc("GET /api/v1/pools/{pool}/replace/{disk}", s.replaceInfo)
		mux.HandleFunc("GET /api/v1/pools/{pool}/remove/{disk}", s.removeInfo)
		mux.HandleFunc("POST /api/v1/pooldisks/plan", s.planPoolDisks)
		mux.HandleFunc("POST /api/v1/pooldisks/apply", s.changes(s.applyPoolDisks))
		mux.HandleFunc("POST /api/v1/pools/{pool}/destroy/plan", s.planDestroy)
		mux.HandleFunc("POST /api/v1/pools/{pool}/destroy/apply", s.changes(s.applyDestroy))
		mux.HandleFunc("POST /api/v1/disks/{disk}/locate", s.changes(s.locateDisk))
		mux.HandleFunc("POST /api/v1/singledisk/plan", s.planSingleDisk)
		mux.HandleFunc("POST /api/v1/singledisk/apply", s.changes(s.applySingleDisk))
	}
	if s.Jobs != nil {
		mux.HandleFunc("GET /api/v1/maintenance", s.maintenance)
		mux.HandleFunc("POST /api/v1/maintenance/schedule", s.changes(s.setSchedule))
		mux.HandleFunc("POST /api/v1/jobs/plan", s.planJob)
		mux.HandleFunc("POST /api/v1/jobs", s.changes(s.submitJob))
		mux.HandleFunc("GET /api/v1/jobs/{id}", s.getJob)
		mux.HandleFunc("GET /api/v1/jobs", s.listJobs)
		mux.HandleFunc("POST /api/v1/jobs/{id}/cancel", s.changes(s.cancelJob))
		mux.HandleFunc("POST /api/v1/jobs/{id}/dismiss", s.dismissJob)
		mux.HandleFunc("POST /api/v1/jobs/dismiss", s.dismissJobs)
	}
	if s.Notify != nil {
		mux.HandleFunc("GET /api/v1/notifications", s.notifications)
		mux.HandleFunc("POST /api/v1/notifications/channel", s.saveChannel)
		mux.HandleFunc("POST /api/v1/notifications/channel/{kind}/enable", s.enableChannel)
		mux.HandleFunc("POST /api/v1/notifications/channel/{kind}/remove", s.removeChannel)
		mux.HandleFunc("POST /api/v1/notifications/test", s.testChannel)
		mux.HandleFunc("POST /api/v1/notifications/heartbeat", s.setHeartbeat)
		mux.HandleFunc("POST /api/v1/notifications/heartbeat/off", s.heartbeatOff)
		mux.HandleFunc("POST /api/v1/notifications/heartbeat/test", s.testHeartbeat)
		mux.HandleFunc("POST /api/v1/notifications/rule", s.setRule)
		mux.HandleFunc("POST /api/v1/notifications/quiet", s.setQuiet)
		mux.HandleFunc("POST /api/v1/notifications/pause", s.pause)
		mux.HandleFunc("GET /api/v1/alerts", s.alerts)
		mux.HandleFunc("POST /api/v1/alerts/{id}/dismiss", s.dismissAlert)
	}
	if s.Accounts != nil {
		mux.HandleFunc("GET /api/v1/accounts", s.listAccounts)
		mux.HandleFunc("POST /api/v1/accounts/plan", s.planAccount)
		mux.HandleFunc("POST /api/v1/accounts/apply", s.changes(s.applyAccount))
		if s.Quotas != nil {
			mux.HandleFunc("GET /api/v1/accounts/{name}/quotas", s.userQuotas)
			mux.HandleFunc("GET /api/v1/quotas", s.quotaTotals)
			mux.HandleFunc("GET /api/v1/shares/{name}/space", s.shareSpace)
			mux.HandleFunc("POST /api/v1/quotas/plan", s.planQuota)
			mux.HandleFunc("POST /api/v1/quotas/apply", s.changes(s.applyQuota))
		}
		if s.DAV != nil {
			mux.HandleFunc("GET /api/v1/accounts/{name}/webdav", s.listDAVPasswords)
			mux.HandleFunc("POST /api/v1/accounts/{name}/webdav", s.changes(s.addDAVPassword))
			mux.HandleFunc("POST /api/v1/accounts/{name}/webdav/remove", s.changes(s.removeDAVPassword))
		}
	}
	if s.Coverage != nil {
		mux.HandleFunc("GET /api/v1/backup/coverage", s.backupCoverage)
		mux.HandleFunc("POST /api/v1/backup/coverage", s.changes(s.markCoverage))
	}
	if s.Restic != nil {
		mux.HandleFunc("GET /api/v1/restic", s.resticOverview)
		mux.HandleFunc("GET /api/v1/restic/stacks", s.resticStacks)
		mux.HandleFunc("POST /api/v1/restic/plan", s.planRestic)
		mux.HandleFunc("POST /api/v1/restic/apply", s.changes(s.applyRestic))
		mux.HandleFunc("POST /api/v1/restic/repos/plan", s.planResticRepo)
		mux.HandleFunc("POST /api/v1/restic/repos/apply", s.changes(s.applyResticRepo))
		mux.HandleFunc("POST /api/v1/restic/copies/plan", s.planResticCopy)
		mux.HandleFunc("POST /api/v1/restic/copies/apply", s.changes(s.applyResticCopy))
		mux.HandleFunc("GET /api/v1/restic/repos/{name}/snapshots", s.resticRepoSnapshots)
		mux.HandleFunc("GET /api/v1/restic/repos/{name}/locks", s.resticRepoLocks)
		mux.HandleFunc("GET /api/v1/restic/repos/{name}/ls", s.resticLs)
		mux.HandleFunc("GET /api/v1/restic/repos/{name}/dump", s.resticDump)
		mux.HandleFunc("POST /api/v1/restic/restore/plan", s.planResticRestore)
		mux.HandleFunc("POST /api/v1/restic/restore/apply", s.changes(s.applyResticRestore))
		mux.HandleFunc("GET /api/v1/settings-backup", s.settingsBackup)
		mux.HandleFunc("POST /api/v1/settings-backup/plan", s.planSettingsBackup)
		mux.HandleFunc("POST /api/v1/settings-backup/apply", s.changes(s.applySettingsBackup))
		mux.HandleFunc("POST /api/v1/settings-backup/sheet", s.settingsSheet)
		mux.HandleFunc("POST /api/v1/settings-backup/sheet/saved", s.changes(s.settingsSheetSaved))
	}
	if s.Replication != nil {
		mux.HandleFunc("GET /api/v1/replication", s.replicationOverview)
		mux.HandleFunc("GET /api/v1/replication/sizes", s.replicationSizes)
		mux.HandleFunc("GET /api/v1/replication/systems", s.replicationSystems)
		mux.HandleFunc("GET /api/v1/replication/held", s.replicationHeld)
		mux.HandleFunc("POST /api/v1/replication/bring-back/plan", s.planBringBack)
		mux.HandleFunc("POST /api/v1/replication/bring-back/apply", s.changes(s.applyBringBack))
		mux.HandleFunc("POST /api/v1/replication/plan", s.planReplication)
		mux.HandleFunc("POST /api/v1/replication/apply", s.changes(s.applyReplication))
	}
	if s.Syncs != nil {
		mux.HandleFunc("GET /api/v1/syncs", s.syncOverview)
		mux.HandleFunc("POST /api/v1/syncs/plan", s.planSync)
		mux.HandleFunc("POST /api/v1/syncs/apply", s.changes(s.applySync))
		mux.HandleFunc("POST /api/v1/syncs/test", s.testSync)
	}
	if s.Snapshots != nil {
		mux.HandleFunc("GET /api/v1/snapshots", s.snapshotOverview)
		mux.HandleFunc("POST /api/v1/snapshots/plan", s.planSnapshot)
		mux.HandleFunc("POST /api/v1/snapshots/apply", s.changes(s.applySnapshot))
		mux.HandleFunc("POST /api/v1/snapshots/remove/plan", s.planSnapshotRemove)
		mux.HandleFunc("POST /api/v1/snapshots/remove/apply", s.changes(s.applySnapshotRemove))
	}
	if s.Apps != nil {
		mux.HandleFunc("GET /api/v1/apps", s.listApps)
		mux.HandleFunc("GET /api/v1/apps/candidates", s.appCandidates)
		mux.HandleFunc("POST /api/v1/apps/add", s.addApp)
		mux.HandleFunc("POST /api/v1/apps/set", s.setApp)
		mux.HandleFunc("POST /api/v1/apps/remove", s.removeApp)
		mux.HandleFunc("POST /api/v1/apps/order", s.orderApps)
		mux.HandleFunc("POST /api/v1/apps/group", s.renameAppGroup)
		mux.HandleFunc("GET /api/v1/apps/{id}/icon", s.appIcon)
		mux.HandleFunc("POST /api/v1/apps/{id}/icon", s.uploadAppIcon)
		mux.HandleFunc("GET /api/v1/app-icons/{name}", s.downloadedIcon)
	}
	if s.Docker != nil {
		mux.HandleFunc("GET /api/v1/docker", s.dockerOverview)
		mux.HandleFunc("GET /api/v1/docker/logs", s.stackLogs)
		mux.HandleFunc("GET /api/v1/docker/lines", s.containerLines)
		mux.HandleFunc("GET /api/v1/docker/lines/download", s.downloadContainerLines)
		mux.HandleFunc("GET /api/v1/docker/env", s.stackEnv)
		mux.HandleFunc("POST /api/v1/docker/updates/check", s.checkStackUpdates)
		mux.HandleFunc("POST /api/v1/docker/updates/daily", s.dailyStackUpdates)
		mux.HandleFunc("POST /api/v1/docker/updates/auto", s.changes(s.autoStackUpdates))
		mux.HandleFunc("GET /api/v1/docker/resources", s.dockerResources)
		mux.HandleFunc("GET /api/v1/docker/shell", s.dockerShell)
		mux.HandleFunc("POST /api/v1/docker/resources/plan", s.planDockerResource)
		mux.HandleFunc("POST /api/v1/docker/resources/apply", s.changes(s.applyDockerResource))
		mux.HandleFunc("POST /api/v1/docker/start", s.changes(s.startDocker))
		mux.HandleFunc("GET /api/v1/docker/templates", s.dockerTemplates)
		mux.HandleFunc("GET /api/v1/docker/template", s.dockerTemplate)
		mux.HandleFunc("POST /api/v1/docker/plan", s.planStack)
		mux.HandleFunc("POST /api/v1/docker/apply", s.changes(s.applyStack))
	}
	if s.Shares != nil {
		mux.HandleFunc("GET /api/v1/shares", s.listShares)
		mux.HandleFunc("POST /api/v1/shares/plan", s.planShare)
		mux.HandleFunc("POST /api/v1/shares/apply", s.changes(s.applyShare))
		mux.HandleFunc("POST /api/v1/shares/inside/plan", s.planInside)
		mux.HandleFunc("POST /api/v1/shares/inside/apply", s.changes(s.applyInside))
	}
	if s.NetConfig != nil {
		mux.HandleFunc("GET /api/v1/network", s.getNetwork)
		mux.HandleFunc("POST /api/v1/network/plan", s.planNetwork)
		mux.HandleFunc("POST /api/v1/network/apply", s.changes(s.applyNetwork))
		mux.HandleFunc("POST /api/v1/network/confirm", s.confirmNetwork)
		mux.HandleFunc("POST /api/v1/network/keep", s.changes(s.keepNetwork))
		mux.HandleFunc("POST /api/v1/network/undo", s.changes(s.undoNetwork))
	}
	if s.Firewall != nil {
		mux.HandleFunc("GET /api/v1/firewall", func(w http.ResponseWriter, r *http.Request) {
			st, err := s.Firewall(r.Context())
			if err != nil {
				writeError(w, http.StatusInternalServerError, "failed", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, st)
		})
	}
	if s.WireGuard != nil {
		mux.HandleFunc("GET /api/v1/wireguard", s.getWireGuard)
		mux.HandleFunc("POST /api/v1/wireguard/plan", s.planWireGuard)
		mux.HandleFunc("POST /api/v1/wireguard/apply", s.changes(s.applyWireGuard))
		mux.HandleFunc("GET /api/v1/wireguard/connections", s.getWGConnections)
		mux.HandleFunc("POST /api/v1/wireguard/connections/plan", s.planWGConnection)
		mux.HandleFunc("POST /api/v1/wireguard/connections/apply", s.changes(s.applyWGConnection))
		mux.HandleFunc("GET /api/v1/proxy", s.getProxy)
		mux.HandleFunc("POST /api/v1/proxy/plan", s.planProxy)
		mux.HandleFunc("POST /api/v1/proxy/apply", s.changes(s.applyProxy))
		mux.HandleFunc("GET /api/v1/proxy/people", s.getProxyPeople)
		mux.HandleFunc("GET /api/v1/proxy/root.crt", s.proxyRoot)
		mux.HandleFunc("POST /api/v1/proxy/dns", s.changes(s.setProxyDNS))
		mux.HandleFunc("POST /api/v1/proxy/renew", s.changes(s.renewProxy))
	}
	if s.DDNS != nil {
		mux.HandleFunc("GET /api/v1/ddns", s.getDDNS)
		mux.HandleFunc("POST /api/v1/ddns", s.changes(s.setDDNS))
		mux.HandleFunc("POST /api/v1/ddns/update", s.changes(s.updateDDNS))
		mux.HandleFunc("POST /api/v1/ddns/off", s.changes(s.offDDNS))
	}
	if s.Tailscale != nil {
		mux.HandleFunc("GET /api/v1/tailscale", s.getTailscale)
		mux.HandleFunc("POST /api/v1/tailscale/plan", s.planTailscale)
		mux.HandleFunc("POST /api/v1/tailscale/apply", s.changes(s.applyTailscale))
	}
	if s.ZeroTier != nil {
		mux.HandleFunc("GET /api/v1/zerotier", s.getZeroTier)
		mux.HandleFunc("POST /api/v1/zerotier/plan", s.planZeroTier)
		mux.HandleFunc("POST /api/v1/zerotier/apply", s.changes(s.applyZeroTier))
	}
	if s.NetBird != nil {
		mux.HandleFunc("GET /api/v1/netbird", s.getNetBird)
		mux.HandleFunc("POST /api/v1/netbird/plan", s.planNetBird)
		mux.HandleFunc("POST /api/v1/netbird/apply", s.changes(s.applyNetBird))
	}
	if s.Beszel != nil {
		mux.HandleFunc("GET /api/v1/beszel", s.getBeszel)
		mux.HandleFunc("GET /api/v1/beszel/log", s.getBeszelLog)
		mux.HandleFunc("POST /api/v1/beszel/plan", s.planBeszel)
		mux.HandleFunc("POST /api/v1/beszel/apply", s.changes(s.applyBeszel))
	}
	if s.Pangolin != nil {
		mux.HandleFunc("GET /api/v1/pangolin", s.getPangolin)
		mux.HandleFunc("GET /api/v1/pangolin/log", s.getPangolinLog)
		mux.HandleFunc("POST /api/v1/pangolin/plan", s.planPangolin)
		mux.HandleFunc("POST /api/v1/pangolin/apply", s.changes(s.applyPangolin))
	}
	if s.FirewallPlan != nil && s.FirewallApply != nil {
		mux.HandleFunc("POST /api/v1/firewall/plan", s.planFirewall)
		mux.HandleFunc("POST /api/v1/firewall/apply", s.changes(s.applyFirewall))
	}
	if s.Datasets != nil {
		mux.HandleFunc("GET /api/v1/datasets", s.listDatasets)
		mux.HandleFunc("GET /api/v1/datasets/snapshots", s.listSnapshots)
		mux.HandleFunc("POST /api/v1/datasets/plan", s.planDataset)
		mux.HandleFunc("POST /api/v1/datasets/apply", s.changes(s.applyDataset))
	}
	if s.Subvols != nil {
		mux.HandleFunc("GET /api/v1/subvolumes", s.listSubvols)
		mux.HandleFunc("POST /api/v1/subvolumes/plan", s.planSubvol)
		mux.HandleFunc("POST /api/v1/subvolumes/apply", s.changes(s.applySubvol))
	}
	if s.Kernel != nil {
		mux.HandleFunc("GET /api/v1/system/kernel", s.kernel)
		mux.HandleFunc("POST /api/v1/system/kernel/check", s.kernelCheck)
	}
	if s.Tools != nil {
		mux.HandleFunc("GET /api/v1/system/tools", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, s.Tools.List(r.Context())) })
		mux.HandleFunc("POST /api/v1/system/tools/plan", s.toolsPlan)
		mux.HandleFunc("POST /api/v1/system/tools/apply", s.changes(s.toolsApply))
		mux.HandleFunc("POST /api/v1/system/tools/zfs-key/plan", s.toolsKeyPlan)
		mux.HandleFunc("POST /api/v1/system/tools/zfs-key/apply", s.changes(s.toolsKeyApply))
	}
	if s.Updates != nil {
		mux.HandleFunc("GET /api/v1/updates", s.updatesView)
		mux.HandleFunc("POST /api/v1/updates/check", s.updatesCheck)
		mux.HandleFunc("POST /api/v1/updates/releases/check", s.updatesCheckReleases)
		mux.HandleFunc("POST /api/v1/updates/plan", s.updatesPlan)
		mux.HandleFunc("POST /api/v1/updates/apply", s.changes(s.updatesApply))
		mux.HandleFunc("POST /api/v1/updates/restart", s.changes(s.updatesRestart))
		mux.HandleFunc("POST /api/v1/system/shutdown", s.changes(s.systemShutdown))
		mux.HandleFunc("POST /api/v1/updates/settings", s.changes(s.updatesSettings))
	}
	if s.System != nil {
		mux.HandleFunc("GET /api/v1/system", s.getSystem)
		mux.HandleFunc("POST /api/v1/system/plan", s.planSystem)
		mux.HandleFunc("POST /api/v1/system/apply", s.changes(s.applySystem))
	}
	if s.Auth != nil && s.Setup != nil {
		mux.HandleFunc("POST /api/v1/setup/begin", s.setupBegin)
		mux.HandleFunc("POST /api/v1/setup/admin", s.setupAdmin)
		mux.HandleFunc("POST /api/v1/setup/finish", s.setupFinish)
		mux.HandleFunc("GET /api/v1/setup/code", localOnly(s.setupShowCode))
		mux.HandleFunc("POST /api/v1/me/totp/begin", s.meTOTPBegin)
		mux.HandleFunc("POST /api/v1/me/totp/enable", s.meTOTPEnable)
	}
	if s.Auth != nil && s.Modes != nil {
		mux.HandleFunc("GET /api/v1/auth/state", s.authState)
		mux.HandleFunc("POST /api/v1/auth/login", s.login)
		mux.HandleFunc("POST /api/v1/auth/logout", s.logout)
		mux.HandleFunc("POST /api/v1/me/password", s.mePassword)
		mux.HandleFunc("POST /api/v1/appearance", s.setAppearance)
		// the desktop (owner, 2026-12-14): yours under /me, admins' below
		mux.HandleFunc("GET /api/v1/me/desktop", s.getMyDesktop)
		mux.HandleFunc("POST /api/v1/me/desktop", s.saveMyDesktop)
		mux.HandleFunc("POST /api/v1/me/desktop/reset", s.resetMyDesktop)
		mux.HandleFunc("GET /api/v1/me/desktop/wallpaper", s.getMyWallpaper)
		mux.HandleFunc("POST /api/v1/me/desktop/wallpaper", s.uploadMyWallpaper)
		mux.HandleFunc("POST /api/v1/me/desktop/wallpaper/remove", s.removeMyWallpaper)
		mux.HandleFunc("GET /api/v1/desktop", s.listDesktops)
		mux.HandleFunc("GET /api/v1/desktop/{role}/{name}", s.getDesktop)
		mux.HandleFunc("POST /api/v1/desktop/default", s.setDefaultDesktop)
		mux.HandleFunc("POST /api/v1/desktop/default/clear", s.clearDefaultDesktop)
		mux.HandleFunc("POST /api/v1/desktop/reset", s.resetSomeonesDesktop)
		// the enclosure (owner, 2026-12-17): where each disk sits
		mux.HandleFunc("GET /api/v1/enclosure", s.getEnclosure)
		mux.HandleFunc("POST /api/v1/enclosure", s.saveEnclosure)
		mux.HandleFunc("POST /api/v1/enclosure/clear", s.clearEnclosure)
		mux.HandleFunc("GET /api/v1/enclosure/models", s.enclosureModels)
		mux.HandleFunc("POST /api/v1/enclosure/rack", s.rackLayout)
		mux.HandleFunc("POST /api/v1/admin/init", localOnly(s.adminInit))
		mux.HandleFunc("POST /api/v1/admin/password", localOnly(s.adminPassword))
		mux.HandleFunc("POST /api/v1/admin/totp/begin", localOnly(s.totpBegin))
		mux.HandleFunc("POST /api/v1/admin/totp/enable", localOnly(s.totpEnable))
		mux.HandleFunc("POST /api/v1/admin/totp/disable", localOnly(s.totpDisable))
		mux.HandleFunc("GET /api/v1/mode", s.getMode)
		mux.HandleFunc("POST /api/v1/mode", s.setMode)
	}
	if s.Computers != nil {
		mux.HandleFunc("GET /api/v1/computers", s.getComputers)
		mux.HandleFunc("GET /api/v1/computers/certificate", s.computersCertificate)
		mux.HandleFunc("POST /api/v1/computers/plan", s.planComputers)
		mux.HandleFunc("POST /api/v1/computers/apply", s.changes(s.applyComputers))
	}
	if s.Systems != nil {
		// linked systems (owner, 2026-12-14)
		mux.HandleFunc("GET /api/v1/systems", s.listSystems)
		if s.Copies != nil {
			mux.HandleFunc("GET /api/v1/copies", s.listCopies)
			mux.HandleFunc("POST /api/v1/copies/plan", s.planCopies)
			mux.HandleFunc("POST /api/v1/copies/apply", s.changes(s.applyCopies))
			mux.HandleFunc("GET /api/v1/systems/peer/copies", s.peerCopies)
			mux.HandleFunc("GET /api/v1/systems/peer/copies/held", s.peerCopiesHeld)
			mux.HandleFunc("POST /api/v1/systems/peer/copies/key", s.changes(s.peerCopiesCall(s.peerCopiesKey)))
			mux.HandleFunc("POST /api/v1/systems/peer/copies/plans", s.peerCopiesCall(s.peerCopiesPlans))
			mux.HandleFunc("POST /api/v1/systems/peer/copies/settings", s.peerCopiesCall(s.peerCopiesSettings))
			mux.HandleFunc("POST /api/v1/systems/peer/copies/ran", s.changes(s.peerCopiesCall(s.peerCopiesRan)))
			mux.HandleFunc("POST /api/v1/systems/peer/copies/drop", s.changes(s.peerCopiesCall(s.peerCopiesDrop)))
		}
		mux.HandleFunc("POST /api/v1/systems/code", s.makeSystemCode)
		mux.HandleFunc("POST /api/v1/systems/code/cancel", s.cancelSystemCode)
		mux.HandleFunc("POST /api/v1/systems/check", s.checkSystem)
		mux.HandleFunc("POST /api/v1/systems/link", s.linkSystem)
		mux.HandleFunc("POST /api/v1/systems/set", s.setSystem)
		mux.HandleFunc("POST /api/v1/systems/remove", s.removeSystem)
		mux.HandleFunc("POST /api/v1/systems/peers/set", s.setSystemPeer)
		mux.HandleFunc("POST /api/v1/systems/peers/revoke", s.revokeSystemPeer)
		mux.HandleFunc("POST /api/v1/systems/hello", s.systemHello)
		mux.HandleFunc("POST /api/v1/systems/join", s.systemJoin)
		mux.HandleFunc("POST /api/v1/systems/peer/access", s.peerAccess)
		mux.HandleFunc("POST /api/v1/systems/peer/unlink", s.peerUnlink)
		mux.HandleFunc("/api/v1/systems/{name}/api/{rest...}", s.forwardSystem)
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such API route")
	})
	return s.guard(mux)
}

func (s *Server) getStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Status())
}

// DiskList is the response of GET /api/v1/disks.
type DiskList struct {
	CollectedAt time.Time    `json:"collected_at"`
	Disks       []disks.Disk `json:"disks"`
	Warnings    []string     `json:"warnings,omitempty"`
}

// PoolList is the response of GET /api/v1/pools.
type PoolList struct {
	CollectedAt time.Time        `json:"collected_at"`
	Pools       []inventory.Pool `json:"pools"`
	Warnings    []string         `json:"warnings,omitempty"`
	Creating    *inventory.Setup `json:"creating,omitempty"` // a pool being made
}

func (s *Server) inv(w http.ResponseWriter, r *http.Request) *inventory.Inventory {
	inv, err := s.Inventory(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "inventory_failed", err.Error())
		return nil
	}
	return inv
}

func (s *Server) listDisks(w http.ResponseWriter, r *http.Request) {
	if inv := s.inv(w, r); inv != nil {
		writeJSON(w, http.StatusOK, DiskList{CollectedAt: inv.CollectedAt, Disks: nonNil(inv.Disks), Warnings: inv.Warnings})
	}
}

func (s *Server) getDisk(w http.ResponseWriter, r *http.Request) {
	inv := s.inv(w, r)
	if inv == nil {
		return
	}
	d, ok := disks.Find(inv.Disks, r.PathValue("disk"))
	if !ok {
		writeError(w, http.StatusNotFound, "disk_not_found", "no disk "+r.PathValue("disk"))
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) listPools(w http.ResponseWriter, r *http.Request) {
	if inv := s.inv(w, r); inv != nil {
		writeJSON(w, http.StatusOK, PoolList{CollectedAt: inv.CollectedAt, Pools: nonNil(inv.Pools), Warnings: inv.Warnings, Creating: s.settingUp()})
	}
}

// settingUp is the pool being made right now (nil: none).
func (s *Server) settingUp() *inventory.Setup {
	if s.Manage == nil {
		return nil
	}
	return s.Manage.SettingUp()
}

func (s *Server) getPool(w http.ResponseWriter, r *http.Request) {
	inv := s.inv(w, r)
	if inv == nil {
		return
	}
	p, ok := inv.Pool(r.PathValue("pool"))
	if !ok && s.Manage != nil {
		// the name Packrat gave a managed pool (mdadm: fast, listed as md127)
		p, ok = s.Manage.FindPool(inv, r.PathValue("pool"))
	}
	if !ok {
		writeError(w, http.StatusNotFound, "pool_not_found", "no pool "+r.PathValue("pool"))
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) getThroughput(w http.ResponseWriter, r *http.Request) {
	t := s.Network()
	t.Samples = nonNil(t.Samples)
	writeJSON(w, http.StatusOK, t)
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// Error is the body of every non-2xx API response.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, code int, id, msg string) {
	writeJSON(w, code, Error{Code: id, Message: msg})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Warn("writing response", "err", err)
	}
}

// ---- imports (adopt, import, stop managing) ---------------------------------

func (s *Server) listImports(w http.ResponseWriter, r *http.Request) {
	sc, err := s.Manage.Scan(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "scan_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sc)
}

// probeDisks looks for SnapRAID arrays on unmounted disks. It mounts
// each one read-only for a moment (nothing is written), so it is allowed
// in read-only mode (owner decision 2026-12-04); it wakes the disks, so it
// runs only on request. Returns the new scan.
func (s *Server) probeDisks(w http.ResponseWriter, r *http.Request) {
	if _, err := s.Manage.ProbeDisks(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "probe_failed", err.Error())
		return
	}
	s.listImports(w, r)
}

// planImport works in read-only mode too: plans never change anything.
func (s *Server) planImport(w http.ResponseWriter, r *http.Request) {
	var o manage.Options
	if err := decode(r, &o); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Manage.Plan(r.Context(), o)
	if err != nil {
		writeManageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyImport(w http.ResponseWriter, r *http.Request) {
	var o manage.Options
	if err := decode(r, &o); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Manage.Apply(r.Context(), o, User(r.Context()))
	if err != nil {
		writeManageError(w, err)
		return
	}
	slog.Info("pool change", "action", o.Action, "pool", o.Pool, "user", User(r.Context()), "ok", res.OK)
	writeJSON(w, http.StatusOK, res)
}

// getMonitor is the System monitor: ?range=live|1h|24h|7d, ?group=0 for
// single processes, ?tree=1 for every process under its parent,
// ?sort=cpu|mem. Read-only.
func (s *Server) getMonitor(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if rng := q.Get("range"); rng != "" && rng != "live" && rng != "1h" && rng != "24h" && rng != "7d" {
		writeError(w, http.StatusBadRequest, "bad_request", "range is live, 1h, 24h or 7d")
		return
	}
	if by := q.Get("sort"); by != "" && by != "cpu" && by != "mem" {
		writeError(w, http.StatusBadRequest, "bad_request", "sort is cpu or mem")
		return
	}
	view := monitor.Groups
	switch {
	case q.Get("tree") == "1":
		view = monitor.Tree
	case q.Get("group") == "0":
		view = monitor.Processes
	}
	writeJSON(w, http.StatusOK, s.Monitor.Snapshot(q.Get("range"), view, q.Get("sort")))
}

// ---- the pool builder ------------------------------------------------------

func (s *Server) builderDisks(w http.ResponseWriter, r *http.Request) {
	b, err := s.Manage.BuilderDisks(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, b)
}

// planCreate works in read-only mode too: a plan changes nothing.
func (s *Server) planCreate(w http.ResponseWriter, r *http.Request) {
	var o manage.Options
	if err := decode(r, &o); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	o.Action = "create"
	pl, err := s.Manage.Plan(r.Context(), o)
	if err != nil {
		writeManageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyCreate(w http.ResponseWriter, r *http.Request) {
	var o manage.Options
	if err := decode(r, &o); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	o.Action = "create"
	res, err := s.Manage.Apply(r.Context(), o, User(r.Context()))
	if err != nil {
		writeManageError(w, err)
		return
	}
	slog.Info("pool create", "pool", o.Pool, "engine", o.Engine, "disks", strings.Join(o.Disks, ","), "user", User(r.Context()), "ok", res.OK)
	writeJSON(w, http.StatusOK, res)
}

// ---- adding and replacing disks ---------------------------------------------

func (s *Server) poolDisks(w http.ResponseWriter, r *http.Request) {
	pd, err := s.Manage.PoolDisks(r.Context(), r.PathValue("pool"))
	if err != nil {
		writeManageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pd)
}

func (s *Server) replaceInfo(w http.ResponseWriter, r *http.Request) {
	ri, err := s.Manage.ReplaceInfo(r.Context(), r.PathValue("pool"), r.PathValue("disk"))
	if err != nil {
		writeManageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ri)
}

// removeInfo: what removing a Btrfs disk takes (works in read-only mode).
func (s *Server) removeInfo(w http.ResponseWriter, r *http.Request) {
	ri, err := s.Manage.RemoveInfo(r.Context(), r.PathValue("pool"), r.PathValue("disk"))
	if err != nil {
		writeManageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ri)
}

func poolDiskOptions(r *http.Request) (manage.Options, error) {
	var o manage.Options
	if err := decode(r, &o); err != nil {
		return o, err
	}
	if o.Action != "add-disk" && o.Action != "replace-disk" && o.Action != "remove-disk" {
		return o, fmt.Errorf("action is add-disk, replace-disk or remove-disk")
	}
	return o, nil
}

// planPoolDisks works in read-only mode too: a plan changes nothing.
func (s *Server) planPoolDisks(w http.ResponseWriter, r *http.Request) {
	o, err := poolDiskOptions(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Manage.Plan(r.Context(), o)
	if err != nil {
		writeManageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyPoolDisks(w http.ResponseWriter, r *http.Request) {
	o, err := poolDiskOptions(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Manage.Apply(r.Context(), o, User(r.Context()))
	if err != nil {
		writeManageError(w, err)
		return
	}
	slog.Info("pool disk change", "action", o.Action, "pool", o.Pool, "old", o.Old, "disks", strings.Join(o.Disks, ","), "user", User(r.Context()), "ok", res.OK)
	writeJSON(w, http.StatusOK, res)
}

// destroyOptions: the pool from the path; wipe_disks, confirm and
// revision from the body.
func destroyOptions(r *http.Request) (manage.Options, error) {
	var b struct {
		WipeDisks bool   `json:"wipe_disks"`
		Confirm   string `json:"confirm"`
		Revision  string `json:"revision"`
	}
	if err := decode(r, &b); err != nil {
		return manage.Options{}, err
	}
	return manage.Options{Action: "destroy", Pool: r.PathValue("pool"), WipeDisks: b.WipeDisks, Confirm: b.Confirm, Revision: b.Revision}, nil
}

// planDestroy works in read-only mode too: a plan changes nothing.
func (s *Server) planDestroy(w http.ResponseWriter, r *http.Request) {
	o, err := destroyOptions(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Manage.Plan(r.Context(), o)
	if err != nil {
		writeManageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyDestroy(w http.ResponseWriter, r *http.Request) {
	o, err := destroyOptions(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Manage.Apply(r.Context(), o, User(r.Context()))
	if err != nil {
		writeManageError(w, err)
		return
	}
	slog.Info("pool destroyed", "pool", o.Pool, "wipe", o.WipeDisks, "user", User(r.Context()), "ok", res.OK)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) locateDisk(w http.ResponseWriter, r *http.Request) {
	var b struct {
		On bool `json:"on"`
	}
	if err := decode(r, &b); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	msg, err := s.Manage.Locate(r.Context(), r.PathValue("disk"), b.On)
	if err != nil {
		writeManageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": msg})
}

func writeManageError(w http.ResponseWriter, err error) {
	if errors.Is(err, manage.ErrStale) {
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
		return
	}
	if errors.Is(err, manage.ErrInput) {
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), manage.ErrInput.Error()+": "))
		return
	}
	writeError(w, http.StatusInternalServerError, "failed", err.Error())
}
