package remotes

// Mount a remote and share it (#115): Packrat writes a systemd unit
// packrat-rclone-NAME.service that runs `rclone mount` with a local cache
// on a pool, and enables it, so the mount comes back after a restart. The
// unit files are the record of what is mounted. Plan first, then apply.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"

	"packrat/internal/sys"
)

// Mount is a remote mounted by Packrat.
type Mount struct {
	Remote    string `json:"remote"`
	Path      string `json:"path"` // the folder on the remote
	At        string `json:"at"`   // the mount point
	Cache     string `json:"cache"`
	CacheSize string `json:"cache_size,omitempty"`
	CacheDir  string `json:"cache_dir,omitempty"`
	Active    bool   `json:"active"`
}

// MountRequest is POST /api/v1/remotes/mount/plan and /apply.
type MountRequest struct {
	Remote    string `json:"remote"`
	Path      string `json:"path,omitempty"`
	At        string `json:"at"`
	Cache     string `json:"cache"`                // full, writes, off
	CacheSize string `json:"cache_size,omitempty"` // 50G
	CacheOn   string `json:"cache_on,omitempty"`   // a pool's mount point for the cache
	Revision  string `json:"revision,omitempty"`
}

// MountPlan is the review.
type MountPlan struct {
	Unit     string   `json:"unit"`      // the unit file's path
	UnitText string   `json:"unit_text"` // its content
	Commands []string `json:"commands"`
	Notes    []string `json:"notes"`
	Warnings []string `json:"warnings,omitempty"`
	Pkr      string   `json:"pkr"`
	Revision string   `json:"revision"`
}

var reSize = regexp.MustCompile(`^[1-9][0-9]{0,5}[KMGT]$`)

// MountExec is a mount unit's ExecStart (parsed back by Mounts).
func mountExec(q MountRequest, target, cacheDir string) []string {
	c := []string{"/usr/bin/rclone", "mount", target, q.At, "--config", sys.RcloneConfig, "--allow-other", "--umask", "000", "--dir-cache-time", "5m"}
	switch q.Cache {
	case "full", "writes":
		c = append(c, "--vfs-cache-mode", q.Cache, "--vfs-cache-max-size", q.CacheSize, "--cache-dir", cacheDir)
	default:
		c = append(c, "--vfs-cache-mode", "off")
	}
	return c
}

// execLine joins a command for a unit's ExecStart=, each argument quoted
// as systemd reads it (#266: a folder name with a space became two
// arguments): double quotes with \\ and \" escaped, and % and $ doubled so
// systemd takes them as themselves.
func execLine(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		a = strings.NewReplacer("%", "%%", "$", "$$").Replace(a)
		if a != "" && !strings.ContainsAny(a, " \t\"'\\;") {
			out[i] = a
			continue
		}
		out[i] = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(a) + `"`
	}
	return strings.Join(out, " ")
}

// shq quotes a value for a shell command shown to people.
func shq(v string) string {
	if v != "" && strings.Trim(v, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._:@+=-") == "" {
		return v
	}
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

// splitExec reads back an ExecStart= line execLine wrote (and one written
// before it, with no quotes).
func splitExec(s string) []string {
	var out []string
	var cur strings.Builder
	in, esc, have := false, false, false
	for _, r := range s {
		switch {
		case esc:
			cur.WriteRune(r)
			esc = false
		case r == '\\' && in:
			esc = true
		case r == '"':
			in, have = !in, true
		case (r == ' ' || r == '\t') && !in:
			if have || cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
				have = false
			}
		default:
			cur.WriteRune(r)
		}
	}
	if have || cur.Len() > 0 {
		out = append(out, cur.String())
	}
	for i := range out {
		out[i] = strings.NewReplacer("%%", "%", "$$", "$").Replace(out[i])
	}
	return out
}

// PlanMount works out a mount. It changes nothing.
func (m *Manager) PlanMount(ctx context.Context, q MountRequest, poolRoots []string) (*MountPlan, error) {
	def, err := m.definition(q.Remote)
	if err != nil {
		return nil, err
	}
	target, err := Target(q.Remote, q.Path)
	if err != nil {
		return nil, err
	}
	if q.At == "" {
		q.At = "/mnt/rclone/" + q.Remote
	}
	if !sys.MountDir(q.At) {
		return nil, inputErr("mount point %q must be a clean path under /mnt, /srv or /media", q.At)
	}
	for _, mt := range m.Mounts(ctx) {
		if mt.Remote == q.Remote && !mt.Active {
			return nil, inputErr("%s has a mount at %s that isn't running: Unmount it (pkr remote unmount %s), then mount it again", q.Remote, mt.At, q.Remote)
		}
		if mt.Remote == q.Remote {
			return nil, inputErr("%s is mounted already, at %s", q.Remote, mt.At)
		}
		if mt.At == q.At {
			return nil, inputErr("%s is where %s is mounted", q.At, mt.Remote)
		}
	}
	if entries, _ := m.Host.Glob(q.At + "/*"); len(entries) > 0 {
		return nil, inputErr("%s already has files in it: pick an empty folder", q.At)
	}
	cacheDir := ""
	switch q.Cache {
	case "full", "writes":
		if !reSize.MatchString(q.CacheSize) {
			return nil, inputErr("cache size like 50G (a number and K, M, G or T)")
		}
		if !slices.Contains(poolRoots, q.CacheOn) {
			return nil, inputErr("keep the cache on a pool (one of %s)", strings.Join(poolRoots, ", "))
		}
		cacheDir = path.Join(q.CacheOn, ".rclone-cache", q.Remote)
	case "off":
	default:
		return nil, inputErr("cache: full, writes or off")
	}
	// a name goes into a unit file: one line, never a directive (#266)
	if strings.ContainsAny(target+q.At+cacheDir, "\x00\n\r") {
		return nil, inputErr("folder names can't hold line breaks")
	}
	unit := sys.RcloneUnitPath(q.Remote)
	// a unit Mounts can't read back isn't listed above: it isn't written
	// over (or removed by a failed start's undo)
	if _, err := m.Host.ReadFile(unit); err == nil {
		return nil, inputErr("%s exists already but Packrat can't read its mount: fix or remove it by hand, then mount %s again", unit, q.Remote)
	} else if !sys.IsNotExist(err) {
		return nil, err
	}
	text := strings.Join([]string{
		"# Written by Packrat (Storage › Remotes): rclone mount of " + target + ".",
		"[Unit]",
		"Description=Packrat: rclone mount of " + target,
		"After=network-online.target",
		"Wants=network-online.target",
		"",
		"[Service]",
		"Type=notify",
		"ExecStart=" + execLine(mountExec(q, target, cacheDir)),
		"Restart=on-failure",
		"RestartSec=15",
		"",
		"[Install]",
		"WantedBy=multi-user.target",
		""}, "\n")
	pl := &MountPlan{Unit: unit, UnitText: text, Commands: []string{"mkdir -p " + q.At, "~ " + unit + " (new)", "systemctl daemon-reload", "systemctl enable --now " + path.Base(unit)}}
	pl.Notes = append(pl.Notes, "rclone mounts "+target+" at "+q.At+", run by systemd, so it comes back after a restart (and after a network drop, a few seconds later).")
	switch q.Cache {
	case "full":
		pl.Notes = append(pl.Notes, "Files are cached on "+q.CacheOn+" (up to "+q.CacheSize+") in "+cacheDir+": reading them again is fast, and writes upload in the background after the file is closed.")
	case "writes":
		pl.Notes = append(pl.Notes, "Writes go through a cache on "+q.CacheOn+" (up to "+q.CacheSize+"); reads come from the remote each time.")
	default:
		pl.Warnings = append(pl.Warnings, "Without a cache, programs that write to the middle of files or open them twice don't work on this mount. Full is recommended for sharing.")
	}
	pl.Warnings = append(pl.Warnings, "A cloud folder is slow and costs API calls: fine for documents and photos, not for apps, databases or Time Machine.")
	pl.Pkr = "pkr remote mount " + q.Remote + " --mount " + shq(q.At) + " --cache " + q.Cache
	if cacheDir != "" {
		pl.Pkr += " --cache-size " + q.CacheSize + " --cache-on " + shq(q.CacheOn)
	}
	if q.Path != "" {
		pl.Pkr += " --path " + shq(q.Path)
	}
	// the remote's definition is part of what was reviewed: one removed and
	// imported again under the same name, pointing somewhere else, makes
	// the plan stale (#324). Keyed, so the revision says nothing about the
	// secrets in it.
	pl.Revision = fmt.Sprintf("%x", len(text)) + "-" + hash(text+"\x00"+def)
	return pl, nil
}

// revKey keys the hash of a remote's definition in a mount's revision: a
// revision can't be used to guess a password (it is new each start, so a
// plan reviewed before a restart is reviewed again).
var revKey = sync.OnceValue(func() []byte {
	k := make([]byte, 32)
	rand.Read(k) //nolint:errcheck // crypto/rand.Read doesn't fail
	return k
})

// definition fingerprints a remote's section (type and every option, in
// file order) for a mount's revision, without revealing it.
func (m *Manager) definition(name string) (string, error) {
	secs, err := m.read()
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(secs, func(s Section) bool { return s.Name == name })
	if i < 0 {
		return "", inputErr("no remote %q", name)
	}
	mac := hmac.New(sha256.New, revKey())
	for _, f := range secs[i].Fields {
		fmt.Fprintf(mac, "%d:%s%d:%s", len(f[0]), f[0], len(f[1]), f[1])
	}
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// ApplyMount writes and starts the mount unit.
func (m *Manager) ApplyMount(ctx context.Context, q MountRequest, poolRoots []string) (*MountPlan, error) {
	// the remote can't be replaced between checking the plan and starting
	// the mount (#324)
	m.cfgMu.Lock()
	defer m.cfgMu.Unlock()
	pl, err := m.PlanMount(ctx, q, poolRoots)
	if err != nil {
		return nil, err
	}
	if q.Revision != pl.Revision {
		return nil, ErrStale
	}
	at := q.At
	if at == "" {
		at = "/mnt/rclone/" + q.Remote
	}
	if _, err := m.Host.Run(ctx, "mkdir", "-p", at); err != nil {
		return nil, err
	}
	if err := m.Host.WriteFile(pl.Unit, []byte(pl.UnitText)); err != nil {
		return nil, err
	}
	// a mount that doesn't come up leaves nothing behind: the unit is new
	// (the plan refuses when one is there), so it goes again and a retry
	// isn't refused as mounted already (#310)
	undo := func(err error) error {
		bg := context.WithoutCancel(ctx)
		m.Host.Run(bg, "systemctl", "disable", "--now", path.Base(pl.Unit)) //nolint:errcheck
		if _, rerr := m.Host.Run(bg, "rm", "-f", pl.Unit); rerr != nil {
			return errors.Join(err, fmt.Errorf("removing %s: %w", pl.Unit, rerr))
		}
		m.Host.Run(bg, "systemctl", "daemon-reload") //nolint:errcheck
		return err
	}
	if _, err := m.Host.Run(ctx, "systemctl", "daemon-reload"); err != nil {
		return nil, undo(err)
	}
	if out, err := m.Host.Run(ctx, "systemctl", "enable", "--now", path.Base(pl.Unit)); err != nil {
		return nil, undo(fmt.Errorf("starting the mount failed: %s (see journalctl -u %s)", lastLine(string(out), err), path.Base(pl.Unit)))
	}
	return pl, nil
}

// Unmount stops a mount and removes its unit.
func (m *Manager) Unmount(ctx context.Context, remote string) error {
	if !sys.RcloneRemoteName(remote) {
		return inputErr("no remote %q", remote)
	}
	unit := sys.RcloneUnitPath(remote)
	b, err := m.Host.ReadFile(unit)
	if sys.IsNotExist(err) {
		return inputErr("%s isn't mounted by Packrat", remote)
	} else if err != nil {
		return fmt.Errorf("reading %s: %w", unit, err)
	}
	// the mount point comes from the unit just read, not from listing the
	// units again: one that can't be read back is refused, never taken as
	// shared by nothing (#325)
	mt, ok := parseUnit(string(b))
	if !ok {
		return inputErr("can't tell where %s is mounted: %s has no rclone mount line Packrat can read. Nothing was stopped; fix or remove the unit by hand", remote, unit)
	}
	// a share of the mount would go on serving the empty folder under it
	// (#311): stop sharing it first, as for a single disk
	if m.SharesOn != nil {
		names, err := m.SharesOn(mt.At)
		if err != nil {
			return fmt.Errorf("checking the shares: %w", err)
		}
		if len(names) > 0 {
			return inputErr("the share %s uses %s's mount at %s: stop sharing it first", strings.Join(names, ", "), remote, mt.At)
		}
	}
	if out, err := m.Host.Run(ctx, "systemctl", "disable", "--now", path.Base(unit)); err != nil {
		return fmt.Errorf("stopping the mount failed: %s", lastLine(string(out), err))
	}
	if _, err := m.Host.Run(ctx, "rm", "-f", unit); err != nil {
		return err
	}
	_, err = m.Host.Run(ctx, "systemctl", "daemon-reload")
	return err
}

// parseUnit reads the mount out of a mount unit's ExecStart (systemd
// allows spaces around the =). ok is false when there is no rclone mount
// line with a clean absolute mount point, or more than one.
func parseUnit(text string) (mt Mount, ok bool) {
	n := 0
	for _, l := range strings.Split(text, "\n") {
		k, ex, found := strings.Cut(strings.TrimSpace(l), "=")
		if !found || strings.TrimSpace(k) != "ExecStart" {
			continue
		}
		f := splitExec(strings.TrimSpace(ex))
		if len(f) < 4 || f[1] != "mount" || !path.IsAbs(f[3]) || path.Clean(f[3]) != f[3] {
			return Mount{}, false
		}
		n++
		name, p, _ := strings.Cut(f[2], ":")
		mt = Mount{Remote: name, Path: p, At: f[3], Cache: "off"}
		for i := 4; i+1 < len(f); i++ {
			switch f[i] {
			case "--vfs-cache-mode":
				mt.Cache = f[i+1]
			case "--vfs-cache-max-size":
				mt.CacheSize = f[i+1]
			case "--cache-dir":
				mt.CacheDir = f[i+1]
			}
		}
	}
	return mt, n == 1
}

// Mounts reads Packrat's mount units.
func (m *Manager) Mounts(ctx context.Context) []Mount {
	units, _ := m.Host.Glob("/etc/systemd/system/packrat-rclone-*.service")
	out := []Mount{}
	for _, u := range units {
		b, err := m.Host.ReadFile(u)
		if err != nil {
			continue
		}
		mt, ok := parseUnit(string(b))
		if !ok {
			continue
		}
		out2, err := m.Host.Run(ctx, "systemctl", "is-active", path.Base(u))
		mt.Active = err == nil && strings.TrimSpace(string(out2)) == "active"
		out = append(out, mt)
	}
	return out
}
