package api

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Which state-changing routes read-only mode refuses (#165): every POST
// is wrapped in s.changes, is a plan (plans change nothing and work in
// read-only mode, docs/read-only-mode.md), or is listed here with why it
// may run in read-only mode. The command runner's own read-only check is
// the backstop either way; this keeps the API's first check from being
// forgotten on a new route. A listed route that no longer exists fails
// too, so the list stays true.
var readOnlyExempt = map[string]string{
	"/api/v1/docker/updates/check": "asks registries, downloads and changes nothing (roadmap, Phase 17 part 1)",
	"/api/v1/docker/updates/daily": "Packrat's own setting, like the notification settings",
	"/api/v1/logs/keep":            "a dry run changes nothing; anything else is refused (TestLogsRoutes)",
	// spinning disks down (Phase 22): s.spindownChange refuses it itself,
	// except a dry run (TestSpindownReadOnly)
	"/api/v1/pools/{pool}/spindown": "a dry run changes nothing; anything else is refused",
	"/api/v1/disks/{disk}/spindown": "a dry run changes nothing; anything else is refused",
	// restoring a settings backup (Phase 18 part 2): reading and reviewing
	// it work in read-only mode; a pool is only ever mounted read-only
	"/api/v1/recovery/begin":        "first-run setup: checks the one-time code",
	"/api/v1/recovery/finish":       "closes the restore's own access",
	"/api/v1/recovery/find":         "lists the backups in a repository; keeps its password in Packrat's own temporary files",
	"/api/v1/recovery/load":         "fetches a backup into Packrat's own folder",
	"/api/v1/recovery/review":       "a plan: changes nothing",
	"/api/v1/recovery/forget":       "drops Packrat's own copy of the backup",
	"/api/v1/recovery/tools":        "switches to managing first, when the request says so (owner, 2026-12-26)",
	"/api/v1/recovery/linked":       "switches to managing first, when the request says so, as recovery/tools; then a link: Packrat's own systems.toml",
	"/api/v1/recovery/linked/check": "reaches another system with its link code; nothing is saved",
	"/api/v1/recovery/start":        "switches to managing first, when the request says so (owner, 2026-12-26)",
	// logins and first-run setup: needed to reach anything at all
	"/api/v1/auth/login":        "logging in",
	"/api/v1/auth/logout":       "logging out",
	"/api/v1/setup/begin":       "first-run setup: checks the one-time code",
	"/api/v1/setup/admin":       "first-run setup: the admin account (Packrat's own users.toml)",
	"/api/v1/setup/finish":      "first-run setup: ends it, choosing read-only or managing",
	"/api/v1/me/totp/begin":     "two-factor login for the admin's own account (Packrat's own file)",
	"/api/v1/me/totp/enable":    "two-factor login for the admin's own account (Packrat's own file)",
	"/api/v1/jobs/{id}/dismiss": "takes a job off Needs attention: Packrat's own job history",
	"/api/v1/jobs/dismiss":      "takes every job off Needs attention: Packrat's own job history",
	"/api/v1/appearance":        "the default theme and fonts: Packrat's own packrat.toml",
	// Overview › Apps (owner, 2026-12-13): Packrat's own apps.toml and icons
	"/api/v1/apps/add":              "Overview's apps: Packrat's own apps.toml (and the icon it downloads)",
	"/api/v1/apps/set":              "Overview's apps: Packrat's own apps.toml",
	"/api/v1/apps/remove":           "Overview's apps: Packrat's own apps.toml",
	"/api/v1/apps/order":            "Overview's apps: Packrat's own apps.toml",
	"/api/v1/apps/group":            "Overview's apps: Packrat's own apps.toml",
	"/api/v1/apps/{id}/icon":        "Overview's apps: an uploaded icon, kept in /var/lib/packrat/icons",
	"/api/v1/me/password":           "the account's own password: an admin's is Packrat's own users.toml; a share user's SMB password is refused in read-only mode by the handler",
	"/api/v1/settings-backup/sheet": "shows the recovery sheet after the admin's password; changes nothing",
	"/api/v1/mode":                  "switching modes, read-only included",
	// linked systems (owner, 2026-12-14): Packrat's own systems.toml
	"/api/v1/systems/code":                 "a link code: held in memory",
	"/api/v1/systems/code/cancel":          "a link code: held in memory",
	"/api/v1/systems/check":                "reaches another system with its link code; nothing is saved",
	"/api/v1/systems/link":                 "a link: Packrat's own systems.toml",
	"/api/v1/systems/set":                  "a link: Packrat's own systems.toml (and the other system's)",
	"/api/v1/systems/remove":               "a link: Packrat's own systems.toml (and the other system's)",
	"/api/v1/systems/peers/set":            "a linked system's access here: Packrat's own systems.toml",
	"/api/v1/systems/peers/revoke":         "a linked system's access here: Packrat's own systems.toml",
	"/api/v1/systems/hello":                "the link handshake: checks the code",
	"/api/v1/systems/join":                 "the link handshake: Packrat's own systems.toml",
	"/api/v1/systems/peer/access":          "a linked system's own link: Packrat's own systems.toml",
	"/api/v1/systems/peer/unlink":          "a linked system's own link: Packrat's own systems.toml",
	"/api/v1/systems/peer/copies/settings": "when a linked system's settings backup runs: Packrat's own copies.toml",
	"/api/v1/systems/peer/copies/plans":    "a linked system's replication plans that send copies here: Packrat's own copies.toml",
	// the desktop (owner, 2026-12-14): Packrat's own desktops/ and wallpapers
	"/api/v1/me/desktop":                  "your desktop: Packrat's own desktops/ files",
	"/api/v1/me/desktop/reset":            "your desktop: Packrat's own desktops/ files",
	"/api/v1/me/desktop/wallpaper":        "your desktop's picture, kept in /var/lib/packrat/wallpapers",
	"/api/v1/me/desktop/wallpaper/remove": "your desktop's picture, kept in /var/lib/packrat/wallpapers",
	"/api/v1/desktop/default":             "the default desktop: Packrat's own desktops/default.toml",
	"/api/v1/desktop/default/clear":       "the default desktop: Packrat's own desktops/default.toml",
	"/api/v1/desktop/reset":               "someone's desktop: Packrat's own desktops/ files",
	// the enclosure (owner, 2026-12-17): Packrat's own enclosure.toml
	"/api/v1/enclosure":       "where each disk sits: Packrat's own enclosure.toml",
	"/api/v1/enclosure/clear": "where each disk sits: Packrat's own enclosure.toml",
	"/api/v1/enclosure/rack":  "lays a rack out for the enclosure: saves nothing",
	// on the box only (pkr over the socket): Packrat's own accounts
	"/api/v1/admin/init":         "the first admin, from the NAS",
	"/api/v1/admin/password":     "an admin password, from the NAS",
	"/api/v1/admin/totp/begin":   "two-factor login, from the NAS",
	"/api/v1/admin/totp/enable":  "two-factor login, from the NAS",
	"/api/v1/admin/totp/disable": "two-factor login, from the NAS",
	// alerts work in read-only mode, and their settings are Packrat's own
	"/api/v1/notifications/channel":               "alert settings (Packrat's own notify.toml)",
	"/api/v1/notifications/channel/{kind}/enable": "alert settings",
	"/api/v1/notifications/channel/{kind}/remove": "alert settings",
	"/api/v1/notifications/test":                  "sends a test alert; changes nothing on the system",
	"/api/v1/notifications/heartbeat":             "alert settings",
	"/api/v1/notifications/heartbeat/off":         "alert settings",
	"/api/v1/notifications/heartbeat/test":        "calls the heartbeat's address; changes nothing on the system",
	"/api/v1/notifications/rule":                  "alert settings",
	"/api/v1/notifications/quiet":                 "alert settings",
	"/api/v1/notifications/pause":                 "alert settings",
	"/api/v1/alerts/{id}/dismiss":                 "Packrat's own alert history (dismissing an open alert)",
	// reads and checks
	"/api/v1/imports/probe":          "reads disks to find old arrays (mounts read-only in a probe folder)",
	"/api/v1/remotes/import/preview": "reads an rclone.conf to show what it holds",
	"/api/v1/remotes/test":           "lists a remote to check it",
	"/api/v1/syncs/test":             "lists the other side to check a sync job",
	"/api/v1/system/kernel/check":    "the kernel guard's check (reads)",
	"/api/v1/updates/check":          "checking for updates (refreshes the package lists: docs/read-only-mode.md)",
	"/api/v1/updates/releases/check": "reads the release feed",
	"/api/v1/network/confirm":        "keeps a network change made in managing mode, from the new address",
}

func TestReadOnlyRoutes(t *testing.T) {
	src, err := os.ReadFile("api.go")
	if err != nil {
		t.Fatal(err)
	}
	route := regexp.MustCompile(`mux\.HandleFunc\("(POST|PUT|PATCH|DELETE) ([^"]+)", (.+)\)\s*$`)
	seen := map[string]bool{}
	var unguarded []string
	for _, l := range strings.Split(string(src), "\n") {
		m := route.FindStringSubmatch(strings.TrimSpace(l))
		if m == nil {
			continue
		}
		p, h := m[2], m[3]
		seen[p] = true
		switch {
		case strings.HasPrefix(h, "s.changes("):
			if readOnlyExempt[p] != "" {
				t.Errorf("%s is refused in read-only mode, but listed as exempt", p)
			}
		case strings.HasSuffix(p, "/plan"):
		case readOnlyExempt[p] != "":
		default:
			unguarded = append(unguarded, m[1]+" "+p)
		}
	}
	sort.Strings(unguarded)
	for _, u := range unguarded {
		t.Errorf("%s runs in read-only mode: wrap it in s.changes, or list it in readOnlyExempt with why", u)
	}
	for p := range readOnlyExempt {
		if !seen[p] {
			t.Errorf("readOnlyExempt lists %s, which isn't a route", p)
		}
	}
	if len(seen) < 50 {
		t.Errorf("found only %d routes in api.go: is the pattern still right?", len(seen))
	}
}
