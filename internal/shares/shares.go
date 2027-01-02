// Package shares manages SMB and NFS shares. Packrat keeps its shares in
// /etc/packrat/shares.toml and writes smb.conf and /etc/exports from it;
// sections and exports it doesn't manage are kept word for word ("kept
// from before"), so taking a file over never drops a share (owner
// decision 2026-12-04; designs: Shares, ShareNew, SharesAdopt).
package shares

import (
	"bufio"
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
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/accounts"
	"packrat/internal/config"
	"packrat/internal/datasets"
	"packrat/internal/firewall"
	"packrat/internal/platform"
	"packrat/internal/signin"
	"packrat/internal/steps"
	"packrat/internal/sys"
	"packrat/internal/treeacl"
	"packrat/internal/tz"
)

// Host is what shares need from the system.
type Host interface {
	sys.Runner
	sys.Writer
}

// Manager lists, plans and applies share changes.
type Manager struct {
	Host     Host
	Store    *config.Store
	Platform platform.Info
	// Accounts records the Linux accounts adopted shares use (nil: skip).
	Accounts *accounts.Manager
	// Hostname for connect strings; LAN is the local subnet (CIDR) new
	// NFS exports are offered to.
	Hostname func() string
	LAN      func() string
	Now      func() time.Time
	// Lookup finds a user or @group on the system (nil: the accounts there)
	Lookup func(name string) (treeacl.Who, error)
	// SavedDir keeps the permissions from before (inside.go; "": treeacl.Dir)
	SavedDir string
	// WebPort is packratd's HTTPS port, where WebDAV is served (0: 8484).
	WebPort int
	mu      sync.Mutex
}

const (
	smbConf     = "/etc/samba/smb.conf"
	exportsFile = "/etc/exports"
	stagingSMB  = "/etc/packrat/staging/smb.conf"
)

// ---- what is on the system --------------------------------------------------

type state struct {
	cfg        config.Shares
	smbText    string
	nfsText    string
	smbExists  bool
	nfsExists  bool
	installed  map[string]bool // smb, nfs, acl
	active     map[string]bool // smb, nfs
	selinux    bool            // enforcing or permissive: booleans matter
	accounts   []config.Account
	groups     []config.Group
	foreignSMB []section    // shares in smb.conf Packrat doesn't manage
	foreignNFS []exportLine // exports Packrat doesn't manage
	global     []string     // the hand-written [global], if any
	// regText: Samba's registry config (net conf list), when smb.conf
	// includes it; dropins: /etc/exports.d files (Cockpit File Sharing
	// keeps shares in both, owner 2026-12-05).
	regText string
	dropins map[string]string
}

func (m *Manager) read(ctx context.Context) (*state, error) {
	st := &state{installed: map[string]bool{}, active: map[string]bool{}}
	var err error
	if st.cfg, err = m.Store.Shares(); err != nil {
		return nil, err
	}
	if st.accounts, st.groups, err = m.Store.Accounts(); err != nil {
		return nil, err
	}
	if b, err := m.Host.ReadFile(smbConf); err == nil {
		st.smbText, st.smbExists = string(b), true
	}
	if b, err := m.Host.ReadFile(exportsFile); err == nil {
		st.nfsText, st.nfsExists = string(b), true
	}
	for tool, bin := range map[string]string{"smb": "/usr/sbin/smbd", "nfs": "/usr/sbin/exportfs", "acl": "/usr/bin/setfacl", "avahi": "/usr/sbin/avahi-daemon"} {
		_, err := m.Host.ModTime(bin)
		st.installed[tool] = err == nil
	}
	for _, tool := range []string{"smb", "nfs", "avahi"} {
		if st.installed[tool] {
			out, _ := m.Host.Run(ctx, "systemctl", "is-active", m.Platform.ShareService(tool))
			st.active[tool] = strings.TrimSpace(string(out)) == "active"
		}
	}
	if m.Platform.SELinux() {
		out, err := m.Host.Run(ctx, "getenforce")
		st.selinux = err == nil && strings.TrimSpace(string(out)) != "Disabled"
	}
	// Shares Packrat doesn't manage: from the kept sections once it writes
	// the files, from the files themselves before that.
	if st.cfg.SMBManaged {
		for _, k := range st.cfg.KeptSMB {
			st.foreignSMB = append(st.foreignSMB, section{Name: k.Name, Lines: k.Lines})
		}
		st.global = st.cfg.SMBGlobal
	} else {
		for _, sec := range parseSMB(st.smbText) {
			if sec.Name == "global" {
				st.global = sec.Lines
			} else {
				st.foreignSMB = append(st.foreignSMB, sec)
			}
		}
	}
	if st.cfg.NFSManaged {
		st.foreignNFS = parseExports(strings.Join(st.cfg.KeptNFS, "\n"))
	} else {
		st.foreignNFS = parseExports(st.nfsText)
	}
	m.readElsewhere(ctx, st)
	return st, nil
}

// readElsewhere adds the shares kept outside smb.conf and /etc/exports:
// Samba's registry (when smb.conf includes it) and /etc/exports.d files,
// which is where Cockpit File Sharing keeps them. One Packrat already
// manages (its removal failed after adopting) isn't listed twice.
func (m *Manager) readElsewhere(ctx context.Context, st *state) {
	managed, paths := map[string]bool{}, map[string]bool{}
	for _, s := range st.cfg.Shares {
		managed[strings.ToLower(s.Name)] = true
		if s.NFS.On {
			paths[s.Path] = true
		}
	}
	if usesRegistry(st.global) && st.installed["smb"] {
		if out, err := m.Host.Run(ctx, "net", "conf", "list"); err == nil {
			st.regText = string(out)
			for _, sec := range parseSMB(st.regText) {
				if sec.Name != "global" && !managed[strings.ToLower(sec.Name)] {
					sec.From = "registry"
					st.foreignSMB = append(st.foreignSMB, sec)
				}
			}
		}
	}
	files, _ := m.Host.Glob("/etc/exports.d/*.exports")
	sort.Strings(files)
	st.dropins = map[string]string{}
	for _, f := range files {
		if !sys.ExportsDropIn(f) {
			continue // zfs.exports belongs to ZFS (sharenfs)
		}
		b, err := m.Host.ReadFile(f)
		if err != nil {
			continue
		}
		st.dropins[f] = string(b)
		for _, e := range parseExports(string(b)) {
			if !paths[e.Path] {
				e.File = f
				st.foreignNFS = append(st.foreignNFS, e)
			}
		}
	}
}

// usesRegistry reports whether a [global] reads shares from Samba's
// registry (include = registry, or config backend = registry).
func usesRegistry(global []string) bool {
	for _, l := range global {
		k, v, ok := strings.Cut(strings.TrimSpace(l), "=")
		k, v = strings.ToLower(strings.Join(strings.Fields(k), " ")), strings.ToLower(strings.TrimSpace(v))
		if ok && v == "registry" && (k == "include" || k == "config backend") {
			return true
		}
	}
	return false
}

// mountOf finds the filesystem holding p (or its nearest existing parent).
func (m *Manager) mountOf(ctx context.Context, p string) (source, fstype string) {
	for d := p; d != "/" && d != "."; d = parentDir(d) {
		if _, err := m.Host.ModTime(d); err != nil {
			continue
		}
		out, err := m.Host.Run(ctx, "findmnt", "-n", "-o", "SOURCE,FSTYPE", "-T", d)
		if err != nil {
			return "", ""
		}
		f := strings.Fields(string(out))
		if len(f) >= 2 {
			return f[0], f[1]
		}
		return "", ""
	}
	return "", ""
}

// mergerfsACLWarning: a share's user and group access is POSIX ACLs,
// which a mergerfs mount without posix_acl=true ignores (it checks only
// the mode bits), so a user given access is refused. Packrat mounts its
// own pools with it; an adopted mount keeps its fstab line as written, so
// the plan says what to add. "" when the mount honors ACLs or its fstab
// line can't be found.
func (m *Manager) mergerfsACLWarning(ctx context.Context, p, fstype string) string {
	if fstype != "fuse.mergerfs" {
		return ""
	}
	d := p
	for ; d != "/" && d != "."; d = parentDir(d) {
		if _, err := m.Host.ModTime(d); err == nil {
			break
		}
	}
	out, err := m.Host.Run(ctx, "findmnt", "-n", "-o", "TARGET", "-T", d)
	if err != nil {
		return ""
	}
	target := strings.TrimSpace(string(out))
	fstab, err := m.Host.ReadFile("/etc/fstab")
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(fstab), "\n") {
		f := strings.Fields(l)
		if len(f) < 4 || strings.HasPrefix(f[0], "#") || f[1] != target || !strings.Contains(f[2], "mergerfs") {
			continue
		}
		if slices.Contains(strings.Split(f[3], ","), "posix_acl=true") {
			return ""
		}
		return "The mergerfs folder " + target + " is mounted without posix_acl=true, so it ignores the per-user and per-group access Packrat sets (POSIX ACLs): only the folder's owner, its group and everyone's access work. Add posix_acl=true to its line in /etc/fstab and remount it (Packrat doesn't change a mergerfs line it didn't write)."
	}
	return ""
}

// diskCheck looks at a folder on an ordinary disk filesystem (a single
// disk: owner, 2026-12-22). exFAT and FAT keep no owners or permissions,
// and a read-only mount takes none, so neither can be shared; sharing the
// mount point itself gets a warning, since without the disk it's a folder
// on the system disk.
func (m *Manager) diskCheck(ctx context.Context, p, source, fstype string) (warning string, err error) {
	switch fstype {
	case "exfat", "vfat":
		return "", inputErr("%s is on %s, which keeps no owners or permissions, so Packrat can't set who may use a share there", p, map[string]string{"exfat": "an exFAT disk", "vfat": "a FAT disk"}[fstype])
	case "xfs", "ext4", "ext3", "ext2":
	default:
		return "", nil
	}
	d := p
	for ; d != "/" && d != "."; d = parentDir(d) {
		if _, err := m.Host.ModTime(d); err == nil {
			break
		}
	}
	out, err := m.Host.Run(ctx, "findmnt", "-n", "-o", "TARGET,OPTIONS", "-T", d)
	f := strings.Fields(string(out))
	if err != nil || len(f) < 2 {
		return "", nil
	}
	if slices.Contains(strings.Split(f[len(f)-1], ","), "ro") {
		return "", inputErr("%s is mounted read-only, so Packrat can't set a share's permissions there: mount the disk read-write first", f[0])
	}
	if f[0] == p && !strings.HasPrefix(source, "/dev/md") {
		return "This shares the whole disk at " + p + ". If the disk isn't there when the NAS starts, that folder is an empty one on the system disk, and files saved to the share would go there. Sharing a folder inside it avoids that.", nil
	}
	return "", nil
}

func parentDir(p string) string {
	i := strings.LastIndex(p, "/")
	if i <= 0 {
		return "/"
	}
	return p[:i]
}

// ---- overview ----------------------------------------------------------------

// Share is one share as the UI and pkr see it.
type Share struct {
	Name    string            `json:"name"`
	Path    string            `json:"path"`
	Comment string            `json:"comment"`
	Dataset string            `json:"dataset,omitempty"`
	Access  map[string]string `json:"access"`
	SMB     SMBView           `json:"smb"`
	NFS     NFSView           `json:"nfs"`
	Rsync   RsyncView         `json:"rsync"`
	// WebDAV: packratd serves the share at /dav/<name>/ (Phase 10).
	WebDAV  bool `json:"webdav"`
	Adopted bool `json:"adopted"`
	// Where the files are: the dataset or device, and its filesystem type.
	Source  string            `json:"source"`
	FSType  string            `json:"fstype"`
	Connect map[string]string `json:"connect"`
}

// SMBView is a share's SMB settings.
type SMBView struct {
	On         bool   `json:"on"`
	Encryption string `json:"encryption"`
	MacOS      bool   `json:"macos"`
	// Time Machine (Phase 10): Macs can back up here; TMLimit is the size
	// they see ("": the pool's free space).
	TimeMachine bool     `json:"time_machine"`
	TMLimit     string   `json:"tm_limit,omitempty"`
	Extra       []string `json:"extra"`
	// AsWritten: an adopted section still written exactly as it was.
	AsWritten bool     `json:"as_written"`
	Lines     []string `json:"lines"` // what smb.conf gets
	// Custom: access Packrat can't show as users and groups (guests,
	// %-variables, +groups); the section stays as written and can't be
	// changed here. Who summarizes it.
	Custom bool   `json:"custom"`
	Who    string `json:"who,omitempty"`
}

// NFSView is a share's NFS export.
type NFSView struct {
	On        bool        `json:"on"`
	Clients   []NFSClient `json:"clients"`
	AsWritten bool        `json:"as_written"`
	Line      string      `json:"line"`
}

// RsyncView is rsync over SSH for a share: the keys that may use it.
type RsyncView struct {
	On   bool       `json:"on"`
	Keys []RsyncKey `json:"keys"`
}

// RsyncKey is one account's rsync key for a share.
type RsyncKey struct {
	User  string `json:"user"`
	Key   string `json:"key"`
	RO    bool   `json:"ro"`
	Works bool   `json:"works"`
	Why   string `json:"why,omitempty"`
}

func rsyncView(s config.Share, accs []config.Account, shares []config.Share) RsyncView {
	v := RsyncView{On: s.Rsync, Keys: []RsyncKey{}}
	for _, a := range accs {
		for _, l := range signin.Lines(a, shares) {
			if l.Key.Use == "rsync" && l.Key.Share == s.Name {
				v.Keys = append(v.Keys, RsyncKey{User: a.Name, Key: l.Key.Name, RO: l.RO || l.Key.ReadOnly, Works: l.Text != "", Why: l.Why})
			}
		}
	}
	return v
}

// NFSClient is one export client.
type NFSClient struct {
	Host    string `json:"host"`
	Options string `json:"options"`
	RW      bool   `json:"rw"`
}

// Found is a share in the hand-written files that Packrat doesn't manage.
type Found struct {
	Name string `json:"name"`
	Path string `json:"path"`
	SMB  bool   `json:"smb"`
	NFS  bool   `json:"nfs"`
	// Who: a summary of who can reach it.
	Who string `json:"who"`
	// Special: [homes], [printers] and [print$] are kept but not adopted.
	Special bool `json:"special"`
	// Where it's defined: smb.conf, "Samba registry", /etc/exports or an
	// /etc/exports.d file (Cockpit File Sharing uses the registry and
	// /etc/exports.d/cockpit-file-sharing.exports).
	Where string `json:"where"`
}

// Service is the state of Samba or NFS.
type Service struct {
	Installed bool `json:"installed"`
	Active    bool `json:"active"`
	// Managed: Packrat writes its config file. Existing: the file is there
	// with settings in it (not only comments: /etc/exports comes empty
	// with every EL install), which Packrat takes over at the first share.
	Managed  bool   `json:"managed"`
	Existing bool   `json:"existing"`
	Config   string `json:"config"`
	Backup   string `json:"backup,omitempty"`
}

// Overview is the Shares page.
type Overview struct {
	Shares   []Share            `json:"shares"`
	Found    []Found            `json:"found"`
	Services map[string]Service `json:"services"`
	Host     string             `json:"host"`
	LAN      string             `json:"lan"`
}

// List shows the shares. Allowed in read-only mode.
func (m *Manager) List(ctx context.Context) (*Overview, error) {
	st, err := m.read(ctx)
	if err != nil {
		return nil, err
	}
	host := m.host()
	ov := &Overview{Shares: []Share{}, Found: found(st), Host: host, LAN: m.lan(),
		Services: map[string]Service{
			"smb": {Installed: st.installed["smb"], Active: st.active["smb"], Managed: st.cfg.SMBManaged, Existing: hasSettings(st.smbText, "#;"), Config: smbConf, Backup: st.cfg.SMBBackup},
			"nfs": {Installed: st.installed["nfs"], Active: st.active["nfs"], Managed: st.cfg.NFSManaged, Existing: hasSettings(st.nfsText, "#"), Config: exportsFile, Backup: st.cfg.NFSBackup},
			// Avahi announces Time Machine shares to Macs (Bonjour)
			"avahi": {Installed: st.installed["avahi"], Active: st.active["avahi"]},
		}}
	for _, s := range st.cfg.Shares {
		v := view(s, host)
		v.Connect["webdav"] = m.davURL(host, s.Name)
		v.Rsync = rsyncView(s, st.accounts, st.cfg.Shares)
		v.Source, v.FSType = m.mountOf(ctx, s.Path)
		ov.Shares = append(ov.Shares, v)
	}
	return ov, nil
}

// accessOf is a share's access: for a section still kept as written, what
// its lines say (shares adopted as custom before Packrat could express
// them recorded none).
func accessOf(s config.Share) map[string]string {
	if len(s.SMB.Raw) > 0 {
		if conv, _, ok := fromRaw(s.SMB.Raw); ok {
			return conv.Access
		}
	}
	return s.Access
}

func view(s config.Share, host string) Share {
	v := Share{Name: s.Name, Path: s.Path, Comment: s.Comment, Dataset: s.Dataset, Access: accessOf(s), Adopted: s.Adopted,
		SMB:     SMBView{On: s.SMB.On, Encryption: s.SMB.Encryption, MacOS: s.SMB.MacOS, TimeMachine: s.SMB.TimeMachine, TMLimit: s.SMB.TMLimit, Extra: s.SMB.Extra, AsWritten: len(s.SMB.Raw) > 0, Lines: smbLines(s)},
		NFS:     NFSView{On: s.NFS.On, Clients: []NFSClient{}, AsWritten: s.NFS.Raw != "", Line: exportText(s)},
		Connect: connect(s, host), WebDAV: s.WebDAV}
	if v.Access == nil {
		v.Access = map[string]string{}
	}
	if v.SMB.Encryption == "" {
		v.SMB.Encryption = map[bool]string{true: "default", false: "desired"}[v.SMB.AsWritten]
	}
	if v.SMB.AsWritten {
		if _, _, ok := fromRaw(s.SMB.Raw); !ok {
			v.SMB.Custom, v.SMB.Who = true, smbWho(options(s.SMB.Raw))
		}
	}
	if v.SMB.Extra == nil {
		v.SMB.Extra = []string{}
	}
	clients := s.NFS.Clients
	if s.NFS.Raw != "" {
		clients = rawClients(s.NFS.Raw)
	}
	for _, c := range clients {
		v.NFS.Clients = append(v.NFS.Clients, NFSClient{Host: c.Host, Options: c.Options, RW: isRW(c.Options)})
	}
	return v
}

// connect strings: \\name\share for Windows, smb://name.local/share
// (mDNS) for macOS and Linux, and an NFS mount.
func connect(s config.Share, host string) map[string]string {
	short, _, _ := strings.Cut(host, ".")
	return map[string]string{
		"smb":   `\\` + short + `\` + s.Name + "    smb://" + short + ".local/" + s.Name,
		"nfs":   "mount -t nfs4 " + host + ":" + s.Path + " /mnt/" + s.Name,
		"rsync": "rsync -av USER@" + short + ".local: ./" + s.Name + "/",
	}
}

// davURL is where WebDAV serves a share.
func (m *Manager) davURL(host, name string) string {
	short, _, _ := strings.Cut(host, ".")
	port := m.WebPort
	if port == 0 {
		port = 8484
	}
	return "https://" + short + ".local:" + strconv.Itoa(port) + "/dav/" + url.PathEscape(name) + "/"
}

func found(st *state) []Found {
	byPath := map[string]*Found{}
	var out []*Found
	for _, sec := range st.foreignSMB {
		opts := options(sec.Lines)
		p, _ := get(opts, "path")
		where := smbConf
		if sec.From == "registry" {
			where = "Samba registry"
		}
		f := &Found{Name: sec.Name, Path: p, SMB: true, Special: special[strings.ToLower(sec.Name)], Who: smbWho(opts), Where: where}
		out = append(out, f)
		if p != "" && !f.Special {
			byPath[p] = f
		}
	}
	for _, e := range st.foreignNFS {
		var hosts []string
		for _, c := range e.Clients {
			mode := "ro"
			if isRW(c.Options) {
				mode = "rw"
			}
			hosts = append(hosts, c.Host+" "+mode)
		}
		who := "NFS " + strings.Join(hosts, ", ")
		where := exportsFile
		if e.File != "" {
			where = e.File
		}
		if f := byPath[e.Path]; f != nil {
			if !strings.Contains(f.Where, where) {
				f.Where += " + " + where
			}
			if f.NFS { // another line for the same path
				f.Who += ", " + strings.Join(hosts, ", ")
			} else {
				f.NFS = true
				f.Who += " · " + who
			}
			continue
		}
		name := e.Path[strings.LastIndex(e.Path, "/")+1:]
		f := &Found{Name: name, Path: e.Path, NFS: true, Who: who, Where: where}
		byPath[e.Path] = f
		out = append(out, f)
	}
	res := []Found{}
	for _, f := range out {
		res = append(res, *f)
	}
	return res
}

func smbWho(opts []option) string {
	var parts []string
	if v, ok := get(opts, "valid users"); ok {
		parts = append(parts, "users "+v)
	}
	if v, ok := get(opts, "write list"); ok {
		parts = append(parts, "write "+v)
	}
	ro := true
	if v, ok := get(opts, "read only"); ok {
		ro = yes(v)
	}
	if v, ok := get(opts, "writable", "writeable", "write ok"); ok {
		ro = !yes(v)
	}
	if v, ok := get(opts, "guest ok", "public"); ok && yes(v) {
		parts = append(parts, "guests allowed")
	}
	if ro {
		parts = append(parts, "read-only")
	} else {
		parts = append(parts, "read-write")
	}
	return strings.Join(parts, " · ")
}

func (m *Manager) host() string {
	if m.Hostname != nil {
		return m.Hostname()
	}
	h, _ := os.Hostname()
	return h
}

func (m *Manager) lan() string {
	if m.LAN != nil {
		return m.LAN()
	}
	return DefaultLAN()
}

// DefaultLAN is the subnet of the default-route interface, e.g.
// 192.168.1.0/24 ("" if there is none).
func DefaultLAN() string {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		x := strings.Fields(sc.Text())
		if len(x) < 3 || x[1] != "00000000" {
			continue
		}
		ifc, err := net.InterfaceByName(x[0])
		if err != nil {
			return ""
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				return (&net.IPNet{IP: n.IP.Mask(n.Mask), Mask: n.Mask}).String()
			}
		}
	}
	return ""
}

// ---- plans -------------------------------------------------------------------

// Request is a share change.
type Request struct {
	Action string `json:"action"` // create, set, delete
	Name   string `json:"name"`
	// create: a new ZFS dataset (pool/name, with a preset) or a folder
	Dataset string  `json:"dataset,omitempty"`
	Preset  string  `json:"preset,omitempty"`
	Path    string  `json:"path,omitempty"`
	Comment *string `json:"comment,omitempty"`
	SMB     *bool   `json:"smb,omitempty"`
	NFS     *bool   `json:"nfs,omitempty"`
	Rsync   *bool   `json:"rsync,omitempty"`
	WebDAV  *bool   `json:"webdav,omitempty"`
	// Access: "everyone", "@group" or user → "none", "r" or "rw" (set: the whole map)
	Access     map[string]string `json:"access,omitempty"`
	Encryption string            `json:"encryption,omitempty"` // off, desired, required
	MacOS      *bool             `json:"macos,omitempty"`
	// TimeMachine: Macs can back up to the share (it turns MacOS on);
	// TMLimit: the size they see, like 1T or 500G ("" or "none": no limit).
	TimeMachine *bool   `json:"time_machine,omitempty"`
	TMLimit     *string `json:"tm_limit,omitempty"`
	// NFSClients: the whole list (set); new exports get the LAN read-write.
	NFSClients []ClientRequest `json:"nfs_clients,omitempty"`
	// adopt: the found shares to adopt; keep_unknown=false converts their
	// sections to Packrat's settings and drops options it doesn't know;
	// keep_global=false writes Packrat's [global] instead of the old one.
	Names []string `json:"names,omitempty"`
	// move: every share in Path (or under it) moves to NewPath, after the
	// folder itself was renamed (a Btrfs subvolume, owner 2026-12-06).
	NewPath     string `json:"new_path,omitempty"`
	KeepUnknown *bool  `json:"keep_unknown,omitempty"`
	KeepGlobal  *bool  `json:"keep_global,omitempty"`
	Revision    string `json:"revision,omitempty"`
	// Records: restore only (package recovery, never from a request): the
	// shares of a settings backup, as they were.
	Records *config.Shares `json:"-"`
}

// ClientRequest is an NFS client: an address, subnet or host name.
type ClientRequest struct {
	Host string `json:"host"`
	RW   bool   `json:"rw"`
}

// Plan is what a change will do.
type Plan struct {
	Action   string       `json:"action"`
	Name     string       `json:"name"`
	Commands []string     `json:"commands"`
	Files    []FileChange `json:"files"`
	Pkr      string       `json:"pkr"`
	Warnings []string     `json:"warnings,omitempty"`
	Notes    []string     `json:"notes,omitempty"`
	// Accounts: adopt only: the Linux accounts and groups the shares use
	// that Packrat will record too (nothing runs for them).
	Accounts []Need `json:"accounts,omitempty"`
	// Unknown: adopt only: options Packrat doesn't know, kept word for word.
	Unknown  []string `json:"unknown,omitempty"`
	Global   []string `json:"global,omitempty"`
	Revision string   `json:"revision"`
	// Inside says what is in the folder already that the access doesn't
	// reach (LookInside; not part of the revision).
	Inside []string `json:"inside,omitempty"`
	ops    []op
	// after: steps once the shares are live, best effort (taking adopted
	// shares out of Samba's registry and /etc/exports.d)
	after  []op
	extra  []steps.Step // SSH sign-in and firewall, after ops
	fw     *firewall.Plan
	cfg    config.Shares // shares.toml after the change
	adoptU []string
	adoptG []string
}

// Need is an account an adopted share uses.
type Need struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // user, group
	ID   int    `json:"id"`
	SMB  bool   `json:"smb"`
	// Members of a group.
	Members int `json:"members"`
}

// FileChange is a file the plan writes and how it changes.
type FileChange struct {
	Path   string   `json:"path"`
	Diff   []string `json:"diff"`
	Backup string   `json:"backup,omitempty"`
}

type op struct {
	cmd    []string
	path   string // write this file
	data   []byte
	check  bool // testparm: stop here if the new smb.conf doesn't pass
	config bool // a live share config file: put back if a later step fails
	// reload: what makes the service read config again after the file is
	// put back
	reload []string
}

// Result is what Apply did.
type Result struct {
	OK    bool     `json:"ok"`
	Plan  Plan     `json:"plan"`
	Log   []string `json:"log"`
	Error string   `json:"error,omitempty"`
}

// ErrInput is a problem with the request (HTTP 400); ErrStale means the
// plan changed since it was reviewed (409).
var (
	ErrInput = errors.New("invalid request")
	ErrStale = errors.New("the plan changed since you reviewed it; review the new plan and apply again")
)

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

var shareName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,79}$`)

// Plan works out a change. Allowed in read-only mode.
func (m *Manager) Plan(ctx context.Context, q Request) (*Plan, error) {
	st, err := m.read(ctx)
	if err != nil {
		return nil, err
	}
	pl := &Plan{Action: q.Action, Name: q.Name, Commands: []string{}, Files: []FileChange{}}
	b := &builder{m: m, st: st, pl: pl, ctx: ctx, stamp: m.now().UTC().Format("20060102-150405")}
	switch q.Action {
	case "create":
		err = b.create(q)
	case "set":
		err = b.set(q)
	case "delete":
		err = b.delete(q)
	case "move":
		err = b.move(q)
	case "adopt":
		err = b.adopt(q)
	case "unmanage":
		err = b.unmanage()
	case "restore":
		err = b.restore(q)
	default:
		err = inputErr("unknown action %q (create, set, delete, adopt, unmanage)", q.Action)
	}
	if err != nil {
		return nil, err
	}
	// A share no longer served over SMB (deleted, or SMB turned off):
	// clients still using it are disconnected after the reload. Without
	// this an open folder keeps its dataset busy (a destroy fails).
	// (adopt and unmanage keep every share served.)
	if st.active["smb"] && (q.Action == "delete" || q.Action == "set") {
		for _, old := range st.cfg.Shares {
			if !old.SMB.On {
				continue
			}
			if i := slices.IndexFunc(pl.cfg.Shares, func(s config.Share) bool { return s.Name == old.Name }); i >= 0 && pl.cfg.Shares[i].SMB.On {
				continue
			}
			pl.after = append(pl.after, op{cmd: []string{"smbcontrol", "smbd", "close-share", old.Name}})
			pl.Notes = append(pl.Notes, "SMB clients still using "+old.Name+" are disconnected (smbcontrol smbd close-share), so nothing keeps its folder open.")
		}
	}
	// rsync keys and the firewall follow the shares.
	sp, err := signin.MakePlan(ctx, m.Host, m.Platform, st.accounts, pl.cfg.Shares)
	if err != nil {
		return nil, err
	}
	pl.extra = sp.Steps
	for _, f := range sp.Files {
		pl.Files = append(pl.Files, FileChange{Path: f.Path, Diff: f.Diff})
	}
	pl.Notes = append(pl.Notes, sp.Notes...)
	pcs, err := m.Store.Computers()
	if err != nil {
		return nil, err
	}
	if pl.fw, err = firewall.MakePlan(ctx, m.Host, m.Platform, m.Store, firewall.Want(pl.cfg, st.accounts, pcs)); err != nil {
		return nil, err
	}
	pl.extra = append(pl.extra, pl.fw.Steps...)
	pl.Notes = append(pl.Notes, pl.fw.Notes...)
	for _, o := range append(slices.Clone(pl.ops), pl.after...) {
		if o.cmd != nil {
			pl.Commands = append(pl.Commands, strings.Join(o.cmd, " "))
		}
	}
	pl.Commands = append(pl.Commands, steps.Commands(pl.extra)...)
	h := sha256.New()
	j, _ := json.Marshal([]any{pl.Action, pl.Name, pl.Commands, pl.Files, pl.Accounts})
	h.Write([]byte(strings.ReplaceAll(string(j), b.stamp, "")))
	pl.Revision = hex.EncodeToString(h.Sum(nil))[:16]
	return pl, nil
}

type builder struct {
	m   *Manager
	st  *state
	pl  *Plan
	ctx context.Context
	// already asked for
	installs map[string]bool
	bools    map[string]bool
	// announced: Avahi's install and start are planned already
	announced bool
	// stamp names the backups; it is left out of the revision, so a plan
	// reviewed a minute ago still matches.
	stamp string
}

func (b *builder) run(cmd ...string) { b.pl.ops = append(b.pl.ops, op{cmd: cmd}) }

// need installs and starts what a protocol needs.
func (b *builder) need(tool string) {
	if b.installs == nil {
		b.installs = map[string]bool{}
	}
	if b.st.installed[tool] || b.installs[tool] {
		return
	}
	b.installs[tool] = true
	b.run(b.m.Platform.InstallCmd(b.m.Platform.SharePackage(tool))...)
	b.pl.Notes = append(b.pl.Notes, "Installs "+b.m.Platform.SharePackage(tool)+", which "+map[string]string{"smb": "serves SMB shares", "nfs": "serves NFS exports", "acl": "sets per-user and per-group permissions",
		"avahi": "announces Time Machine shares to Macs (Bonjour), so they list them without being told the address"}[tool]+".")
}

// announce has Avahi installed and running when a share takes Time
// Machine backups: Samba announces such shares through it.
func (b *builder) announce() {
	if b.st.active["avahi"] || b.announced {
		return
	}
	b.announced = true
	b.need("avahi")
	b.run("systemctl", "enable", "--now", b.m.Platform.ShareService("avahi"))
}

// tmShares names the SMB shares Macs may back up to, as Samba announces
// them through Avahi.
func tmShares(cfg config.Shares) []string {
	var out []string
	for _, s := range cfg.Shares {
		if s.SMB.On && s.SMB.TimeMachine {
			out = append(out, s.Name)
		}
	}
	sort.Strings(out)
	return out
}

var tmSize = regexp.MustCompile(`^([1-9][0-9]{0,5})\s*([GT])B?$`)

// timeMachine applies a request's Time Machine settings to a share, and
// returns the pkr flags for them.
func (b *builder) timeMachine(s *config.Share, q Request, smbOn bool) (string, error) {
	pk := ""
	if q.TimeMachine != nil && *q.TimeMachine != s.SMB.TimeMachine {
		s.SMB.TimeMachine = *q.TimeMachine
		pk += map[bool]string{true: " --time-machine", false: " --no-time-machine"}[*q.TimeMachine]
		if !*q.TimeMachine {
			s.SMB.TMLimit = ""
		}
	}
	if q.TMLimit != nil {
		v := strings.ToUpper(strings.TrimSpace(*q.TMLimit))
		lim := ""
		if v != "" && v != "NONE" && v != "0" {
			m := tmSize.FindStringSubmatch(v)
			if m == nil {
				return "", inputErr("the Time Machine size limit is a size in GB or TB, like 1T or 500G")
			}
			lim = m[1] + m[2]
		}
		if lim != s.SMB.TMLimit {
			if lim != "" && !s.SMB.TimeMachine {
				return "", inputErr("a size limit is for Time Machine: turn it on too (--time-machine)")
			}
			s.SMB.TMLimit = lim
			if lim == "" {
				pk += " --tm-limit none"
			} else {
				pk += " --tm-limit " + lim
			}
		}
	}
	if s.SMB.TimeMachine {
		if !smbOn {
			return "", inputErr("Time Machine backs up over SMB: turn SMB on for this share")
		}
		if q.MacOS != nil && !*q.MacOS {
			return "", inputErr("Time Machine needs the macOS extras (vfs_fruit): keep them on")
		}
		if !s.SMB.MacOS {
			s.SMB.MacOS = true
			b.pl.Notes = append(b.pl.Notes, "Turns on the macOS extras (vfs_fruit, streams_xattr): Time Machine needs them.")
		}
		b.announce()
	}
	return pk, nil
}

// boolean turns on an SELinux boolean a share needs (owner decision
// 2026-12-04), when SELinux is on and it isn't on yet.
func (b *builder) boolean(name string) {
	if !b.st.selinux {
		return
	}
	if b.bools == nil {
		b.bools = map[string]bool{}
	}
	if b.bools[name] {
		return
	}
	b.bools[name] = true
	out, err := b.m.Host.Run(b.ctx, "getsebool", name)
	if err == nil && strings.HasSuffix(strings.TrimSpace(string(out)), "--> on") {
		return
	}
	b.run("setsebool", "-P", name, "on")
	b.pl.Notes = append(b.pl.Notes, "SELinux: turns on "+name+" so "+map[string]string{
		"samba_export_all_rw": "Samba can read and write share folders",
		"samba_share_fusefs":  "Samba can serve FUSE folders (mergerfs, rclone mounts)",
		"nfs_export_all_rw":   "NFS can export share folders read-write",
	}[name]+". It applies to the whole system.")
}

// principalsOK checks the names given access. Only names added or raised
// must be managed: a name already there (an adopted share's root, a user no
// longer managed) can stay as it is, be lowered, or be removed (#56).
func (b *builder) principalsOK(access, old map[string]string) error {
	for p, lv := range access {
		if lv != "none" && lv != "r" && lv != "rw" {
			return inputErr("access for %s: none, r or rw", p)
		}
		switch {
		case lv == "none", lv == old[p], lv == "r" && old[p] == "rw":
		case p == "everyone", p == "guest":
		case strings.HasPrefix(p, "@"):
			if !slices.ContainsFunc(b.st.groups, func(g config.Group) bool { return g.Name == p[1:] }) {
				return inputErr("%s isn't a group Packrat manages", p[1:])
			}
		default:
			if !slices.ContainsFunc(b.st.accounts, func(a config.Account) bool { return a.Name == p }) {
				return inputErr("%s isn't a user Packrat manages", p)
			}
		}
	}
	return nil
}

func clean(access map[string]string) map[string]string {
	out := map[string]string{}
	for p, lv := range access {
		if lv == "r" || lv == "rw" {
			out[p] = lv
		}
	}
	return out
}

// rcloneNote: an rclone mount keeps no Unix permissions (#115).
const rcloneNote = "This is an rclone mount: it keeps no Unix permissions or ACLs, so Packrat doesn't set any. Samba's access list for the share decides who can use it over SMB."

// permissions sets the folder's mode and ACLs from access: the owner is
// root, each user or group gets an ACL entry (and a default one, so new
// files and folders inherit it), and "everyone" is the other bits.
func (b *builder) permissions(path string, old, access map[string]string, wasEveryone string) {
	mode := map[string]string{"": "2770", "none": "2770", "r": "2775", "rw": "2777"}[Effective(access)]
	if wasEveryone == "-" || mode != map[string]string{"": "2770", "none": "2770", "r": "2775", "rw": "2777"}[wasEveryone] {
		b.run("chmod", mode, path)
	}
	var rm []string
	for _, p := range principals(old) {
		if _, still := access[p]; !still && p != "everyone" {
			rm = append(rm, aclWho(p), "d:"+aclWho(p))
		}
	}
	if len(rm) > 0 {
		b.run("setfacl", "-x", strings.Join(rm, ","), path)
	}
	var add []string
	for _, p := range principals(access) {
		perm := map[string]string{"r": "r-x", "rw": "rwx"}[access[p]]
		add = append(add, aclWho(p)+":"+perm, "d:"+aclWho(p)+":"+perm)
	}
	if len(add) > 0 {
		other := map[string]string{"": "---", "none": "---", "r": "r-x", "rw": "rwx"}[Effective(access)]
		add = append(add, "m::rwx", "d:m::rwx", "d:u::rwx", "d:g::rwx", "d:o::"+other)
		b.need("acl")
		b.run("setfacl", "-m", strings.Join(add, ","), path)
	}
}

func aclWho(p string) string {
	if strings.HasPrefix(p, "@") {
		return "g:" + p[1:]
	}
	return "u:" + p
}

// zfsACLs makes sure a ZFS dataset under path keeps POSIX ACLs.
func (b *builder) zfsACLs(source, fstype string) error {
	if fstype != "zfs" || source == "" {
		return nil
	}
	out, err := b.m.Host.Run(b.ctx, "zfs", "get", "-H", "-o", "value", "acltype", source)
	if err != nil || strings.TrimSpace(string(out)) == "posixacl" || strings.TrimSpace(string(out)) == "posix" {
		return nil
	}
	if !sys.ChildDataset(source) {
		return inputErr("%s doesn't keep per-user permissions (acltype is off) and is a pool's top dataset: share a dataset inside it instead", source)
	}
	b.run("zfs", "set", "acltype=posixacl", "xattr=sa", source)
	return nil
}

// files renders smb.conf and /etc/exports from cfg, taking a hand-written
// file over the first time (backup, everything in it kept from before).
func (b *builder) files(cfg config.Shares, wantSMB, wantNFS bool) config.Shares {
	return b.render(b.takeover(cfg, wantSMB, wantNFS))
}

// takeover makes Packrat the writer of smb.conf and/or /etc/exports:
// the old [global] and every section and export in them are kept.
func (b *builder) takeover(cfg config.Shares, wantSMB, wantNFS bool) config.Shares {
	stamp := b.stamp
	if wantSMB && !cfg.SMBManaged {
		cfg.SMBManaged = true
		cfg.SMBGlobal = b.st.global
		cfg.KeptSMB = nil
		for _, sec := range b.st.foreignSMB {
			if sec.From == "" { // registry shares stay in the registry
				cfg.KeptSMB = append(cfg.KeptSMB, config.KeptSection{Name: sec.Name, Lines: sec.Lines})
			}
		}
		if b.st.smbExists {
			cfg.SMBBackup = "/etc/packrat/backup/etc_samba_smb.conf." + stamp
		}
	}
	if wantNFS && !cfg.NFSManaged {
		cfg.NFSManaged = true
		cfg.KeptNFS = nil
		for _, e := range b.st.foreignNFS {
			if e.File == "" { // exports.d lines stay in their files
				cfg.KeptNFS = append(cfg.KeptNFS, e.Raw)
			}
		}
		if b.st.nfsExists && strings.TrimSpace(b.st.nfsText) != "" {
			cfg.NFSBackup = "/etc/packrat/backup/etc_exports." + stamp
		}
	}
	return cfg
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

func (b *builder) nameTaken(name string) bool {
	for _, s := range b.st.cfg.Shares {
		if strings.EqualFold(s.Name, name) {
			return true
		}
	}
	for _, s := range b.st.foreignSMB {
		if strings.EqualFold(s.Name, name) {
			return true
		}
	}
	return false
}

func (b *builder) clients(q []ClientRequest) ([]config.NFSClient, error) {
	var out []config.NFSClient
	for _, c := range q {
		if !nfsHost.MatchString(c.Host) {
			return nil, inputErr("NFS client %q: give an address, a subnet like 192.168.1.0/24, a host name or *", c.Host)
		}
		out = append(out, config.NFSClient{Host: c.Host, Options: nfsOptions(c.RW)})
	}
	return out, nil
}

var nfsHost = regexp.MustCompile(`^(\*|[A-Za-z0-9.:-]+(/[0-9]{1,3})?|[A-Za-z0-9*?.-]+)$`)

func (b *builder) nfsDefaults(s *config.Share, fstype string) error {
	if len(s.NFS.Clients) == 0 {
		lan := b.m.lan()
		if lan == "" {
			return inputErr("Packrat couldn't find this machine's network: give the NFS clients")
		}
		s.NFS.Clients = []config.NFSClient{{Host: lan, Options: nfsOptions(true)}}
	}
	if strings.HasPrefix(fstype, "fuse") && s.NFS.FSID == 0 {
		// FUSE filesystems (mergerfs) can only be exported with an fsid.
		used := map[int]bool{}
		for _, x := range b.st.cfg.Shares {
			used[x.NFS.FSID] = true
		}
		id := 100
		for used[id] {
			id++
		}
		s.NFS.FSID = id
	}
	return nil
}

func (b *builder) protocols(s config.Share, fstype string) {
	if s.SMB.On {
		b.need("smb")
		b.boolean("samba_export_all_rw")
		if strings.HasPrefix(fstype, "fuse") {
			b.boolean("samba_share_fusefs")
		}
	}
	if s.NFS.On {
		b.need("nfs")
		b.boolean("nfs_export_all_rw")
	}
}

func (b *builder) create(q Request) error {
	if !shareName.MatchString(q.Name) || special[strings.ToLower(q.Name)] {
		return inputErr("%q can't be a share name: use letters, digits, - _ and . (up to 80)", q.Name)
	}
	if b.nameTaken(q.Name) {
		return inputErr("there is already a share called %s", q.Name)
	}
	s := config.Share{Name: q.Name, Access: clean(q.Access), Permissions: true}
	if q.Comment != nil {
		s.Comment = strings.TrimSpace(*q.Comment)
		if strings.ContainsAny(s.Comment, "\n\r") || len(s.Comment) > 100 {
			return inputErr("the description must be one line of up to 100 characters")
		}
	}
	s.SMB.On = q.SMB != nil && *q.SMB
	s.NFS.On = q.NFS != nil && *q.NFS
	s.Rsync = q.Rsync != nil && *q.Rsync
	s.WebDAV = q.WebDAV != nil && *q.WebDAV
	if !s.SMB.On && !s.NFS.On && !s.Rsync && !s.WebDAV {
		return inputErr("turn on SMB, NFS, rsync or WebDAV")
	}
	if err := b.principalsOK(q.Access, nil); err != nil {
		return err
	}
	if (s.SMB.On || s.WebDAV) && len(principals(s.Access)) == 0 && s.Access["everyone"] == "" && s.Access["guest"] == "" {
		return inputErr("give at least one user or group access, or everyone")
	}
	if err := b.guests(&s); err != nil {
		return err
	}
	s.SMB.Encryption = q.Encryption
	if s.SMB.Encryption == "" {
		s.SMB.Encryption = "desired"
	}
	if s.SMB.Encryption != "off" && s.SMB.Encryption != "desired" && s.SMB.Encryption != "required" {
		return inputErr("encryption: off, desired or required")
	}
	s.SMB.MacOS = q.MacOS == nil || *q.MacOS
	tmFlags, err := b.timeMachine(&s, q, s.SMB.On)
	if err != nil {
		return err
	}
	pk := "pkr share create " + q.Name
	var fstype string
	switch {
	case q.Dataset != "" && q.Path != "":
		return inputErr("give a dataset or a folder, not both")
	case q.Dataset != "":
		if !sys.ChildDataset(q.Dataset) {
			return inputErr("%q: give a new dataset inside a pool, like tank/%s", q.Dataset, q.Name)
		}
		if _, err := b.m.Host.Run(b.ctx, "zfs", "list", "-H", "-o", "name", q.Dataset); err == nil {
			return inputErr("%s already exists: share it as a folder instead", q.Dataset)
		}
		parent := q.Dataset[:strings.LastIndex(q.Dataset, "/")]
		out, err := b.m.Host.Run(b.ctx, "zfs", "get", "-H", "-o", "value", "mountpoint", parent)
		mp := strings.TrimSpace(string(out))
		if err != nil {
			return inputErr("%s doesn't exist", parent)
		}
		if !strings.HasPrefix(mp, "/") {
			return inputErr("%s has no mount point (%s), so a dataset inside it can't be shared", parent, mp)
		}
		cmd, err := datasets.CreateArgs(q.Dataset, q.Preset)
		if err != nil {
			return fmt.Errorf("%w: %s", ErrInput, strings.TrimPrefix(err.Error(), datasets.ErrInput.Error()+": "))
		}
		s.Path = strings.TrimSuffix(mp, "/") + "/" + q.Dataset[strings.LastIndex(q.Dataset, "/")+1:]
		s.Dataset = q.Dataset
		fstype = "zfs"
		pk += " --dataset " + q.Dataset
		if q.Preset != "" && q.Preset != "general" {
			pk += " --preset " + q.Preset
		}
		b.protocols(s, fstype)
		b.pl.ops = append(b.pl.ops, op{cmd: cmd})
	case q.Path != "":
		if !sys.ShareDir(q.Path) {
			return inputErr("%q can't be shared: give a folder inside a pool, like /tank/%s or /mnt/media/%s (no spaces, not a system folder)", q.Path, q.Name, q.Name)
		}
		for _, x := range b.st.cfg.Shares {
			if x.Path == q.Path {
				return inputErr("%s is already shared as %s", q.Path, x.Name)
			}
		}
		s.Path = q.Path
		var source string
		source, fstype = b.m.mountOf(b.ctx, q.Path)
		warn, err := b.m.diskCheck(b.ctx, q.Path, source, fstype)
		if err != nil {
			return err
		}
		if warn != "" {
			b.pl.Warnings = append(b.pl.Warnings, warn)
		}
		pk += " --path " + q.Path
		b.protocols(s, fstype)
		if _, err := b.m.Host.ModTime(q.Path); err != nil {
			b.run("mkdir", "-p", q.Path)
		} else if fstype != "fuse.rclone" {
			b.pl.Notes = append(b.pl.Notes, "The folder already exists. Packrat sets the permissions of the folder itself; what is already in it keeps its own.")
		}
		if source == "" || (fstype != "zfs" && !strings.HasPrefix(fstype, "fuse") && strings.Count(q.Path, "/") <= 1) {
			b.pl.Warnings = append(b.pl.Warnings, "This folder doesn't seem to be in a pool. Check that it isn't on the system disk.")
		}
		if len(principals(s.Access)) > 0 {
			if err := b.zfsACLs(source, fstype); err != nil {
				return err
			}
			if w := b.m.mergerfsACLWarning(b.ctx, q.Path, fstype); w != "" {
				b.pl.Warnings = append(b.pl.Warnings, w)
			}
		}
	default:
		return inputErr("give a new dataset (--dataset pool/name) or a folder (--path)")
	}
	if s.NFS.On && fstype == "fuse.rclone" {
		return inputErr("NFS can't keep access on an rclone mount (it has no permissions of its own, so every NFS client could use it): share it over SMB")
	}
	if s.NFS.On {
		if len(q.NFSClients) > 0 {
			c, err := b.clients(q.NFSClients)
			if err != nil {
				return err
			}
			s.NFS.Clients = c
		}
		if err := b.nfsDefaults(&s, fstype); err != nil {
			return err
		}
		b.pl.Notes = append(b.pl.Notes, "NFS has no passwords: it trusts client addresses and user IDs. Packrat users have the same UID everywhere, so their files match on NFS clients.")
	}
	if fstype == "fuse.rclone" {
		b.pl.Notes = append(b.pl.Notes, rcloneNote)
	} else {
		b.permissions(s.Path, nil, s.Access, "-")
	}
	cfg := b.st.cfg
	cfg.Shares = append(slices.Clone(cfg.Shares), s)
	b.pl.cfg = b.files(cfg, s.SMB.On, s.NFS.On)
	if s.SMB.On {
		pk += " --smb"
	}
	if s.NFS.On {
		pk += " --nfs"
	}
	if s.Rsync {
		pk += " --rsync"
		b.pl.Notes = append(b.pl.Notes, "rsync over SSH: give users an rsync key for this share on the Users page (pkr user key add … --rsync "+s.Name+").")
	}
	if s.WebDAV {
		pk += " --webdav"
		b.pl.Notes = append(b.pl.Notes, "WebDAV: users sign in with a WebDAV password from the Users page (pkr user webdav add USER DEVICE).")
	}
	if s.NFS.On && len(q.NFSClients) > 0 {
		pk += clientsFlag(q.NFSClients)
	}
	if s.Comment != "" {
		pk += " --comment " + strconv.Quote(s.Comment)
	}
	b.pl.Pkr = pk + accessFlags(s.Access) + map[bool]string{true: " --encryption " + s.SMB.Encryption}[s.SMB.On && s.SMB.Encryption != "desired"] + map[bool]string{true: " --no-macos"}[!s.SMB.MacOS] + tmFlags
	b.pl.Files = append(b.pl.Files, FileChange{Path: "/etc/packrat/shares.toml", Diff: []string{"+ [[share]] name = \"" + s.Name + "\"  path = \"" + s.Path + "\""}})
	return nil
}

// clientsFlag is --nfs-clients as pkr reads it: HOST=rw or HOST=ro.
func clientsFlag(c []ClientRequest) string {
	var parts []string
	for _, x := range c {
		parts = append(parts, x.Host+"="+map[bool]string{true: "rw", false: "ro"}[x.RW])
	}
	return " --nfs-clients " + strings.Join(parts, ",")
}

func accessFlags(a map[string]string) string {
	var rw, ro []string
	for _, p := range principals(a) {
		if a[p] == "rw" {
			rw = append(rw, p)
		} else {
			ro = append(ro, p)
		}
	}
	out := ""
	if len(rw) > 0 {
		out += " --rw " + strings.Join(rw, ",")
	}
	if len(ro) > 0 {
		out += " --ro " + strings.Join(ro, ",")
	}
	if e := a["everyone"]; e == "r" || e == "rw" {
		out += " --everyone " + e
	}
	if g := a["guest"]; g == "r" || g == "rw" {
		out += " --guest " + g
	}
	return out
}

// fromRaw turns an adopted smb.conf section into Packrat's settings:
// access from valid users / write list / read only, the rest kept as
// extra lines word for word. ok is false if access can't be expressed
// (guests, %-variables, +groups), and then nothing is converted.
func fromRaw(lines []string) (s config.Share, extra []string, ok bool) {
	s.Access = map[string]string{}
	opts := options(lines)
	known := map[string]bool{"path": true, "comment": true, "valid users": true, "write list": true, "read list": true,
		"read only": true, "writable": true, "writeable": true, "write ok": true, "smb encrypt": true, "server smb encrypt": true, "inherit acls": true,
		"guest ok": true, "public": true}
	ro := true
	if v, f := get(opts, "read only"); f {
		ro = yes(v)
	}
	if v, f := get(opts, "writable", "writeable", "write ok"); f {
		ro = !yes(v)
	}
	add := func(list string, lv string) bool {
		for _, n := range strings.FieldsFunc(list, func(r rune) bool { return r == ' ' || r == ',' }) {
			if strings.ContainsAny(n, "%+&\\") {
				return false
			}
			if s.Access[n] != "rw" {
				s.Access[n] = lv
			}
		}
		return true
	}
	valid, hasValid := get(opts, "valid users")
	base := "r"
	if !ro {
		base = "rw"
	}
	if hasValid {
		if !add(valid, base) {
			return s, nil, false
		}
	} else {
		s.Access["everyone"] = base
	}
	w, hasWrite := get(opts, "write list")
	if hasWrite && !add(w, "rw") {
		return s, nil, false
	}
	inWrite := map[string]bool{}
	for _, n := range strings.FieldsFunc(w, func(r rune) bool { return r == ' ' || r == ',' }) {
		inWrite[n] = true
	}
	if r, f := get(opts, "read list"); f {
		for _, n := range strings.Fields(strings.ReplaceAll(r, ",", " ")) {
			switch {
			case inWrite[n]: // Samba: the write list wins
			case s.Access[n] == "rw":
				s.Access[n] = "r"
			case s.Access[n] == "":
				// read-only for someone who gets in another way (everyone,
				// a group): Packrat's access list can't say that (#55)
				return s, nil, false
			}
		}
	}
	if v, f := get(opts, "guest ok", "public"); f && yes(v) {
		// Guests (owner decision 2026-12-05): without a valid users list
		// they get the share's base access. With one, Samba lets in only
		// listed users (and a listed guest account): not expressible.
		if hasValid {
			return s, nil, false
		}
		if _, only := get(opts, "guest only", "only guest"); only {
			return s, nil, false
		}
		s.Access["guest"] = base
	}
	s.Path, _ = get(opts, "path")
	s.Comment, _ = get(opts, "comment")
	if v, f := get(opts, "smb encrypt", "server smb encrypt"); f {
		switch strings.ToLower(v) {
		case "required", "mandatory", "forced":
			s.SMB.Encryption = "required"
		case "off", "no", "disabled", "false":
			s.SMB.Encryption = "off"
		default:
			s.SMB.Encryption = "desired"
		}
	} else {
		s.SMB.Encryption = "default" // not set: no line, Samba's default as before
	}
	for _, o := range opts {
		if !known[o.Key] {
			extra = append(extra, o.Line)
		}
	}
	return s, extra, true
}

func (b *builder) set(q Request) error {
	i := slices.IndexFunc(b.st.cfg.Shares, func(s config.Share) bool { return s.Name == q.Name })
	if i < 0 {
		return inputErr("Packrat doesn't manage a share called %s", q.Name)
	}
	cfg := b.st.cfg
	cfg.Shares = slices.Clone(cfg.Shares)
	old := cfg.Shares[i]
	old.Access = accessOf(old) // a section kept as written: what its lines say
	s := old
	s.Access = clean(old.Access)
	source, fstype := b.m.mountOf(b.ctx, s.Path)
	pk := "pkr share set " + q.Name
	smbChange := false
	if q.Comment != nil && strings.TrimSpace(*q.Comment) != s.Comment {
		s.Comment = strings.TrimSpace(*q.Comment)
		if strings.ContainsAny(s.Comment, "\n\r") || len(s.Comment) > 100 {
			return inputErr("the description must be one line of up to 100 characters")
		}
		smbChange = true
		pk += " --comment " + strconv.Quote(s.Comment)
	}
	if q.Access != nil {
		if err := b.principalsOK(q.Access, s.Access); err != nil {
			return err
		}
		if a := clean(q.Access); !mapsEqual(a, s.Access) {
			s.Access = a
			smbChange = true
			pk += accessFlags(a)
			if len(a) == 0 {
				pk += " --everyone none"
			}
		}
	}
	if q.Encryption != "" && q.Encryption != s.SMB.Encryption {
		if q.Encryption != "off" && q.Encryption != "desired" && q.Encryption != "required" && q.Encryption != "default" {
			return inputErr("encryption: off, desired or required")
		}
		s.SMB.Encryption = q.Encryption
		smbChange = true
		pk += " --encryption " + q.Encryption
	}
	if q.MacOS != nil && *q.MacOS != s.SMB.MacOS {
		s.SMB.MacOS = *q.MacOS
		smbChange = true
		pk += map[bool]string{true: " --macos", false: " --no-macos"}[*q.MacOS]
	}
	if q.TimeMachine != nil || q.TMLimit != nil {
		smbOn := s.SMB.On
		if q.SMB != nil {
			smbOn = *q.SMB
		}
		f, err := b.timeMachine(&s, q, smbOn)
		if err != nil {
			return err
		}
		if f != "" {
			smbChange = true
			pk += f
		}
	} else if q.MacOS != nil && !*q.MacOS && s.SMB.TimeMachine {
		return inputErr("Time Machine needs the macOS extras (vfs_fruit): turn Time Machine off first (--no-time-machine)")
	}
	if smbChange && len(s.SMB.Raw) > 0 {
		if _, _, ok := fromRaw(s.SMB.Raw); !ok {
			return inputErr("%s uses Samba settings Packrat can't express as users and groups (guests, %%-variables or +groups), so Packrat keeps its section exactly as written and can't change its SMB settings", s.Name)
		}
		// The share was adopted as written: from now on Packrat writes it,
		// keeping the options it doesn't know.
		_, extra, _ := fromRaw(s.SMB.Raw)
		s.SMB.Extra, s.SMB.Raw = extra, nil
		for _, l := range extra {
			if strings.HasPrefix(strings.ToLower(l), "vfs objects") && s.SMB.MacOS {
				s.SMB.MacOS = false // keep their own vfs objects
			}
		}
		b.pl.Notes = append(b.pl.Notes, "This share was adopted as it was written. From now on Packrat writes its section, keeping the options it doesn't know word for word.")
	}
	if q.SMB != nil && *q.SMB != s.SMB.On {
		s.SMB.On = *q.SMB
		pk += map[bool]string{true: " --smb", false: " --no-smb"}[*q.SMB]
		if !s.SMB.On {
			b.pl.Warnings = append(b.pl.Warnings, "SMB clients lose access to "+s.Name+". The files stay.")
		}
	}
	if q.NFS != nil && *q.NFS != s.NFS.On {
		s.NFS.On = *q.NFS
		pk += map[bool]string{true: " --nfs", false: " --no-nfs"}[*q.NFS]
		if !s.NFS.On {
			b.pl.Warnings = append(b.pl.Warnings, "NFS clients lose access to "+s.Name+". The files stay.")
		}
	}
	if q.Rsync != nil && *q.Rsync != s.Rsync {
		s.Rsync = *q.Rsync
		pk += map[bool]string{true: " --rsync", false: " --no-rsync"}[*q.Rsync]
		if !s.Rsync {
			b.pl.Warnings = append(b.pl.Warnings, "rsync keys for "+s.Name+" stop working. The files stay.")
		}
	}
	if q.WebDAV != nil && *q.WebDAV != s.WebDAV {
		s.WebDAV = *q.WebDAV
		pk += map[bool]string{true: " --webdav", false: " --no-webdav"}[*q.WebDAV]
		if s.WebDAV {
			b.pl.Notes = append(b.pl.Notes, "WebDAV comes in on Packrat's own port, which the firewall already allows: nothing to install or open. Users sign in with a WebDAV password (Users page).")
		} else {
			b.pl.Warnings = append(b.pl.Warnings, "WebDAV clients lose access to "+s.Name+". The files stay.")
		}
	}
	if q.NFSClients != nil {
		c, err := b.clients(q.NFSClients)
		if err != nil {
			return err
		}
		// keep options Packrat doesn't set on clients that stay
		old := map[string]string{}
		for _, x := range s.NFS.Clients {
			old[x.Host] = x.Options
		}
		for _, x := range rawClients(s.NFS.Raw) {
			old[x.Host] = x.Options
		}
		for i, x := range c {
			if o, ok := old[x.Host]; ok {
				c[i].Options = setMode(o, isRW(x.Options))
			}
		}
		if !slices.Equal(c, s.NFS.Clients) || s.NFS.Raw != "" {
			s.NFS.Clients, s.NFS.Raw = c, ""
			pk += clientsFlag(q.NFSClients)
		}
	}
	if s.NFS.On && s.NFS.Raw == "" {
		if err := b.nfsDefaults(&s, fstype); err != nil {
			return err
		}
	}
	if (s.SMB.On || s.WebDAV) && len(s.SMB.Raw) == 0 && len(principals(s.Access)) == 0 && s.Access["everyone"] == "" && s.Access["guest"] == "" {
		return inputErr("give at least one user or group access, or everyone")
	}
	if len(s.SMB.Raw) == 0 && !mapsEqual(s.Access, clean(old.Access)) {
		if err := b.guests(&s); err != nil {
			return err
		}
		if len(principals(s.Access)) > 0 {
			if w := b.m.mergerfsACLWarning(b.ctx, s.Path, fstype); w != "" {
				b.pl.Warnings = append(b.pl.Warnings, w)
			}
		}
	}
	if !s.SMB.On && !s.NFS.On && !s.Rsync && !s.WebDAV {
		return inputErr("a share needs SMB, NFS, rsync or WebDAV on: delete it instead")
	}
	if s.NFS.On && !old.NFS.On && fstype == "fuse.rclone" {
		return inputErr("NFS can't keep access on an rclone mount (it has no permissions of its own, so every NFS client could use it): share it over SMB")
	}
	if (s.SMB.On && !old.SMB.On) || (s.NFS.On && !old.NFS.On) {
		b.protocols(s, fstype)
	}
	if !mapsEqual(s.Access, clean(old.Access)) {
		if len(principals(s.Access)) > 0 {
			if err := b.zfsACLs(source, fstype); err != nil {
				return err
			}
		}
		was := old.Access["everyone"]
		if old.Adopted && len(old.SMB.Raw) > 0 {
			was = "-" // Packrat hasn't set this folder's permissions yet
			b.pl.Notes = append(b.pl.Notes, "Packrat sets the folder's permissions for the first time: what is already in it keeps its own.")
		}
		if fstype == "fuse.rclone" {
			b.pl.Notes = append(b.pl.Notes, rcloneNote)
		} else {
			b.permissions(s.Path, old.Access, s.Access, was)
			s.Permissions = true
		}
	}
	cfg.Shares[i] = s
	if mapsEqual(s.Access, clean(old.Access)) && slices.Equal(s.SMB.Extra, old.SMB.Extra) && slices.Equal(s.SMB.Raw, old.SMB.Raw) && s.SMB.On == old.SMB.On && s.NFS.On == old.NFS.On &&
		s.Comment == old.Comment && s.SMB.Encryption == old.SMB.Encryption && s.SMB.MacOS == old.SMB.MacOS && s.SMB.TimeMachine == old.SMB.TimeMachine && s.SMB.TMLimit == old.SMB.TMLimit && slices.Equal(s.NFS.Clients, old.NFS.Clients) && s.NFS.Raw == old.NFS.Raw && s.NFS.FSID == old.NFS.FSID && s.Rsync == old.Rsync && s.WebDAV == old.WebDAV {
		return inputErr("nothing to change")
	}
	b.pl.cfg = b.files(cfg, s.SMB.On, s.NFS.On)
	b.pl.Pkr = pk
	return nil
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// move points every share in q.Path (or under it) at q.NewPath: the
// sections in smb.conf and /etc/exports, and the rsync keys that follow.
// Used when the folder is renamed (a Btrfs subvolume): its files are
// already at the new path.
func (b *builder) move(q Request) error {
	from, to := path.Clean(q.Path), path.Clean(q.NewPath)
	if !strings.HasPrefix(from, "/") || !strings.HasPrefix(to, "/") || from == to || strings.HasPrefix(to+"/", from+"/") {
		return inputErr("move: two different folders, the new one not inside the old")
	}
	cfg := b.st.cfg
	cfg.Shares = slices.Clone(cfg.Shares)
	var moved []string
	smb, nfs := false, false
	for i, s := range cfg.Shares {
		p := path.Clean(s.Path)
		if p != from && !strings.HasPrefix(p, from+"/") {
			continue
		}
		np := to + strings.TrimPrefix(p, from)
		s.Path = np
		if len(s.SMB.Raw) > 0 { // kept as written: its own path line
			s.SMB.Raw = slices.Clone(s.SMB.Raw)
			for k, l := range s.SMB.Raw {
				if key, _, ok := strings.Cut(l, "="); ok && strings.EqualFold(strings.TrimSpace(key), "path") {
					s.SMB.Raw[k] = strings.Replace(l, p, np, 1)
				}
			}
		}
		if s.NFS.Raw != "" && strings.HasPrefix(s.NFS.Raw, p) {
			s.NFS.Raw = np + strings.TrimPrefix(s.NFS.Raw, p)
		}
		cfg.Shares[i] = s
		smb, nfs = smb || s.SMB.On, nfs || s.NFS.On
		moved = append(moved, s.Name)
		b.pl.Files = append(b.pl.Files, FileChange{Path: "/etc/packrat/shares.toml", Diff: []string{"~ [[share]] " + s.Name + ": path " + p + " → " + np}})
	}
	if len(moved) == 0 {
		return inputErr("no Packrat share is in %s", from)
	}
	b.pl.Name = strings.Join(moved, ", ")
	b.pl.cfg = b.files(cfg, smb, nfs)
	b.pl.Notes = append(b.pl.Notes, "Packrat points "+strings.Join(moved, ", ")+" at "+to+". Clients connected now may need to reconnect.")
	return nil
}

func (b *builder) delete(q Request) error {
	i := slices.IndexFunc(b.st.cfg.Shares, func(s config.Share) bool { return s.Name == q.Name })
	if i < 0 {
		return inputErr("Packrat doesn't manage a share called %s", q.Name)
	}
	s := b.st.cfg.Shares[i]
	cfg := b.st.cfg
	cfg.Shares = slices.Delete(slices.Clone(cfg.Shares), i, i+1)
	b.pl.cfg = b.files(cfg, false, false)
	b.pl.Pkr = "pkr share delete " + q.Name
	b.pl.Files = append(b.pl.Files, FileChange{Path: "/etc/packrat/shares.toml", Diff: []string{"- [[share]] name = \"" + s.Name + "\""}})
	b.pl.Warnings = append(b.pl.Warnings, "Clients can no longer reach "+s.Name+".")
	what := "The folder " + s.Path
	if s.Dataset != "" {
		what = "The dataset " + s.Dataset
	}
	b.pl.Notes = append(b.pl.Notes, what+" and its files stay. Packrat only stops sharing it.")
	return nil
}

// Apply runs the reviewed plan, then records the result in shares.toml.
// Managing mode is checked by the caller and again by the host.
func (m *Manager) Apply(ctx context.Context, q Request) (*Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	pl, err := m.Plan(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" {
		return nil, inputErr("apply needs the revision of the plan you reviewed")
	}
	if q.Revision != pl.Revision {
		return nil, ErrStale
	}
	res := &Result{Plan: *pl, OK: true, Log: []string{}}
	var wrote []written
	failedAt := -1
	for i, o := range pl.ops {
		if o.path != "" {
			w := written{op: o}
			if o.config {
				w.before, _ = m.Host.ReadFile(o.path) // nil if it wasn't there
			}
			if err := m.Host.WriteFile(o.path, o.data); err != nil {
				res.OK, res.Error, failedAt = false, "writing "+o.path+": "+err.Error(), i
				break
			}
			res.Log = append(res.Log, "~ "+o.path)
			if o.config {
				wrote = append(wrote, w)
			}
			continue
		}
		out, err := m.Host.Run(ctx, o.cmd[0], o.cmd[1:]...)
		res.Log = append(res.Log, "$ "+strings.Join(o.cmd, " "))
		if err != nil {
			res.OK, res.Error, failedAt = false, err.Error(), i
			if o.check {
				res.Error = "the new smb.conf didn't pass testparm, so nothing was changed in Samba: " + err.Error() + "\n" + strings.TrimSpace(string(out))
			}
			break
		}
	}
	if !res.OK {
		// Nothing is recorded: the share files go back to what they were,
		// so shares.toml, the files and what the services serve agree and a
		// retry plans the same change again (#33).
		m.putBack(ctx, wrote, res)
		// a new dataset made before the failure stays
		for _, o := range pl.ops[:failedAt] {
			if q.Action == "create" && q.Dataset != "" && len(o.cmd) > 1 && o.cmd[0] == "zfs" && o.cmd[1] == "create" {
				res.Error += ". The dataset " + q.Dataset + " was created and stays: to try again, share its folder (--path " + pl.cfg.Shares[len(pl.cfg.Shares)-1].Path + ")"
			}
		}
		return res, nil
	}
	// Best effort: a share left in the registry or an exports.d file too
	// is served the same, so a failure here doesn't fail the change.
	for _, o := range pl.after {
		if o.path != "" {
			if err := m.Host.WriteFile(o.path, o.data); err != nil {
				res.Log = append(res.Log, "! writing "+o.path+": "+err.Error()+" (the shares work; the old lines stay there too)")
				continue
			}
			res.Log = append(res.Log, "~ "+o.path)
			continue
		}
		res.Log = append(res.Log, "$ "+strings.Join(o.cmd, " "))
		if _, err := m.Host.Run(ctx, o.cmd[0], o.cmd[1:]...); err != nil {
			res.Log = append(res.Log, "! "+err.Error()+" (the shares work; remove it yourself later)")
		}
	}
	// The shares are live from here on, so they are recorded even if a
	// later step fails: the next plan works out SSH and firewall again
	// from shares.toml and finishes them.
	log, err := steps.Run(ctx, m.Host, pl.extra)
	res.Log = append(res.Log, log...)
	if err != nil {
		res.OK, res.Error = false, err.Error()
	} else if err := pl.fw.Save(m.Store); err != nil {
		res.OK, res.Error = false, "saving firewall.toml: "+err.Error()
	}
	if res.OK && m.Accounts != nil && (len(pl.adoptU) > 0 || len(pl.adoptG) > 0) {
		if err := m.Accounts.AdoptNames(ctx, pl.adoptU, pl.adoptG); err != nil {
			res.OK, res.Error = false, "recording the accounts: "+err.Error()
		} else {
			res.Log = append(res.Log, "~ /etc/packrat/users.toml")
		}
	}
	if err := m.Store.SaveShares(pl.cfg); err != nil {
		res.OK = false
		res.Error = strings.TrimSpace(res.Error + "; saving shares.toml: " + err.Error())
		return res, nil
	}
	res.Log = append(res.Log, "~ /etc/packrat/shares.toml")
	if !res.OK {
		res.Error += " (the shares themselves are changed and recorded; apply any change again to finish the rest)"
	}
	return res, nil
}

// written is a live share config file Apply wrote, with what it held.
type written struct {
	op
	before []byte
}

// putBack restores, newest first, the share config files a failed apply
// wrote, if they still hold what Packrat wrote, and has the services read
// them again. Datasets and folders made before the failure stay.
func (m *Manager) putBack(ctx context.Context, wrote []written, res *Result) {
	if len(wrote) == 0 {
		res.Error += " (nothing was recorded; the share files were not changed)"
		return
	}
	fileFailed, reloadFailed := false, false
	for i := len(wrote) - 1; i >= 0; i-- {
		w := wrote[i]
		if cur, err := m.Host.ReadFile(w.path); err != nil || string(cur) != string(w.data) {
			res.Log = append(res.Log, "! "+w.path+" changed since Packrat wrote it; left as it is")
			fileFailed = true
			continue
		}
		if err := m.Host.WriteFile(w.path, w.before); err != nil {
			res.Log = append(res.Log, "! putting back "+w.path+": "+err.Error())
			fileFailed = true
			continue
		}
		res.Log = append(res.Log, "↶ "+w.path+" put back")
		if w.reload != nil {
			if _, err := m.Host.Run(ctx, w.reload[0], w.reload[1:]...); err != nil {
				res.Log = append(res.Log, "! "+strings.Join(w.reload, " ")+": "+err.Error())
				reloadFailed = true
			} else {
				res.Log = append(res.Log, "↶ $ "+strings.Join(w.reload, " "))
			}
		}
	}
	switch {
	case fileFailed:
		res.Error += " (nothing was recorded, but some share files couldn't be put back: check the lines marked ! in the log)"
	case reloadFailed:
		res.Error += " (nothing was recorded and the share files were put back, but Samba or NFS couldn't read them again: check the lines marked ! in the log)"
	default:
		res.Error += " (nothing was recorded and the share files were put back as they were)"
	}
}

// adopt takes over found shares: their sections and exports are written
// exactly as they were (unless keep_unknown is off), the files become
// Packrat's, and unticked shares stay "kept from before".
func (b *builder) adopt(q Request) error {
	if len(q.Names) == 0 {
		return inputErr("name the shares to adopt (pkr share list shows them)")
	}
	keepUnknown := q.KeepUnknown == nil || *q.KeepUnknown
	keepGlobal := q.KeepGlobal == nil || *q.KeepGlobal
	all := found(b.st)
	cfg := b.st.cfg
	cfg.Shares = slices.Clone(cfg.Shares)
	var users, groups []string
	wantSMB, wantNFS := false, false
	var fromRegistry []string
	fromDropin := map[string][]string{}
	taken := map[string]bool{}
	for _, s := range cfg.Shares {
		taken[strings.ToLower(s.Name)] = true
	}
	for _, n := range q.Names {
		i := slices.IndexFunc(all, func(f Found) bool { return f.Name == n })
		switch {
		case i < 0:
			return inputErr("there is no share %s to adopt", n)
		case all[i].Special:
			return inputErr("[%s] is a special Samba section: it is kept as it is, not adopted", n)
		case all[i].Path == "":
			return inputErr("%s has no path, so Packrat can't adopt it", n)
		}
		f := all[i]
		name := f.Name
		if !f.SMB && taken[strings.ToLower(name)] {
			name += "-nfs"
		}
		if !shareName.MatchString(name) {
			return inputErr("%q isn't a share name Packrat can manage", name)
		}
		taken[strings.ToLower(name)] = true
		s := config.Share{Name: name, Path: f.Path, Adopted: true, Access: map[string]string{}}
		if f.SMB {
			wantSMB = true
			sec := b.st.foreignSMB[slices.IndexFunc(b.st.foreignSMB, func(x section) bool { return x.Name == f.Name })]
			conv, extra, ok := fromRaw(sec.Lines)
			enc := conv.SMB.Encryption
			if enc == "" {
				enc = "default"
			}
			s.Comment, s.SMB = conv.Comment, config.SMBShare{On: true, Encryption: enc, Raw: sec.Lines, FromRegistry: sec.From == "registry"}
			if sec.From == "registry" {
				fromRegistry = append(fromRegistry, sec.Name)
			}
			if ok {
				s.Access = conv.Access
				for _, l := range extra {
					b.pl.Unknown = append(b.pl.Unknown, "["+name+"] "+l)
				}
				if !keepUnknown {
					s.SMB.Raw, s.SMB.Extra = nil, nil
				}
			} else {
				b.pl.Notes = append(b.pl.Notes, "["+name+"] uses settings Packrat can't show as users and groups (guests, %-variables or +groups); it is kept exactly as written.")
			}
			for _, o := range options(sec.Lines) {
				if o.Key == "valid users" || o.Key == "write list" || o.Key == "read list" || o.Key == "admin users" {
					for _, w := range strings.FieldsFunc(o.Value, func(r rune) bool { return r == ' ' || r == ',' }) {
						switch {
						case strings.HasPrefix(w, "@") || strings.HasPrefix(w, "+"):
							groups = append(groups, strings.TrimLeft(w, "@+&"))
						case !strings.ContainsAny(w, "%&\\"):
							users = append(users, w)
						}
					}
				}
			}
		}
		if f.NFS {
			wantNFS = true
			// every line for the path: clients can be spread over several
			var raw []string
			from := ""
			for _, e := range b.st.foreignNFS {
				if e.Path == f.Path {
					raw = append(raw, e.Raw)
					if e.File != "" {
						from = e.File
						fromDropin[e.File] = append(fromDropin[e.File], e.Raw)
					}
				}
			}
			s.NFS = config.NFSShare{On: true, Raw: strings.Join(raw, "\n"), From: from}
		}
		cfg.Shares = append(cfg.Shares, s)
	}
	b.pl.Name = strings.Join(q.Names, " ")
	// Users and groups the shares need: recorded with them.
	if b.m.Accounts != nil {
		us, gs, err := b.m.Accounts.Needed(b.ctx, users, groups)
		if err != nil {
			return err
		}
		for _, u := range us {
			b.pl.Accounts = append(b.pl.Accounts, Need{Name: u.Name, Kind: "user", ID: u.UID, SMB: u.SMB})
			b.pl.adoptU = append(b.pl.adoptU, u.Name)
		}
		for _, g := range gs {
			b.pl.Accounts = append(b.pl.Accounts, Need{Name: g.Name, Kind: "group", ID: g.GID, Members: len(g.Members)})
			b.pl.adoptG = append(b.pl.adoptG, g.Name)
		}
	}
	// Take the files over with the old [global] (or Packrat's), and move
	// the adopted sections out of "kept from before".
	cfg = b.takeover(cfg, wantSMB, wantNFS)
	adopted := map[string]bool{}
	paths := map[string]bool{}
	for _, n := range q.Names {
		adopted[n] = true
		if i := slices.IndexFunc(all, func(f Found) bool { return f.Name == n }); i >= 0 {
			paths[all[i].Path] = true
		}
	}
	cfg.KeptSMB = slices.DeleteFunc(slices.Clone(cfg.KeptSMB), func(k config.KeptSection) bool { return adopted[k.Name] })
	cfg.KeptNFS = slices.DeleteFunc(slices.Clone(cfg.KeptNFS), func(l string) bool {
		e := parseExports(l)
		return len(e) > 0 && paths[e[0].Path]
	})
	if cfg.SMBManaged {
		if !keepGlobal {
			cfg.SMBGlobal = nil // Packrat's [global]
		}
		g := cfg.SMBGlobal
		if len(g) == 0 {
			g = DefaultGlobal
		}
		for _, l := range g {
			if t := strings.TrimSpace(l); t != "" && t[0] != '#' && t[0] != ';' {
				b.pl.Global = append(b.pl.Global, t)
			}
		}
	}
	b.pl.cfg = b.render(cfg)
	b.moveOut(fromRegistry, fromDropin)
	var pk strings.Builder
	pk.WriteString("pkr share adopt " + strings.Join(q.Names, " "))
	if !keepUnknown {
		pk.WriteString(" --drop-unknown")
	}
	if !keepGlobal {
		pk.WriteString(" --reset-global")
	}
	b.pl.Pkr = pk.String()
	var left []string
	for _, f := range all {
		if !adopted[f.Name] && !f.Special {
			left = append(left, f.Name)
		}
	}
	if len(left) > 0 {
		b.pl.Notes = append(b.pl.Notes, "Shares you leave unticked ("+strings.Join(left, ", ")+") stay as they are, marked “kept from before”, so they keep working. You can adopt them later.")
	}
	b.pl.Notes = append(b.pl.Notes, "Clients see no difference: the same names, paths, permissions and passwords. “Stop managing shares” puts the backed-up files back.")
	b.pl.Files = append(b.pl.Files, FileChange{Path: "/etc/packrat/shares.toml", Diff: []string{fmt.Sprintf("+ %d adopted %s", len(q.Names), map[bool]string{true: "share", false: "shares"}[len(q.Names) == 1])}})
	return nil
}

// render writes the plan's file steps for cfg: backups when a hand-written
// file is taken over, testparm, the files and the reloads.
// moveOut takes adopted shares out of where Cockpit File Sharing kept
// them (owner decision 2026-12-05), once Packrat's files serve them: the
// registry is exported to a backup and each section removed with net conf
// delshare, after the change is live and without failing it (Samba
// serves a share defined in both places the same). Each exports.d file is
// backed up and its adopted lines removed as part of the change, before
// exportfs runs: NFS refuses an export listed twice.
func (b *builder) moveOut(fromRegistry []string, fromDropin map[string][]string) {
	if len(fromRegistry) > 0 {
		backup := sys.RegistryBackupPath(b.stamp)
		b.pl.cfg.RegistryBackup = backup
		b.pl.ops = append([]op{{path: backup, data: []byte(b.st.regText)}}, b.pl.ops...)
		for _, n := range fromRegistry {
			b.pl.after = append(b.pl.after, op{cmd: []string{"net", "conf", "delshare", n}})
		}
		if b.st.active["smb"] {
			b.pl.after = append(b.pl.after, op{cmd: []string{"smbcontrol", "all", "reload-config"}})
		}
		b.pl.Notes = append(b.pl.Notes, "Moves "+brackets(fromRegistry)+" out of Samba's registry (where Cockpit File Sharing keeps shares) into smb.conf; the registry is saved to "+backup+" first. Change these shares in Packrat from now on, not in Cockpit.")
	}
	files := make([]string, 0, len(fromDropin))
	for f := range fromDropin {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		before := b.st.dropins[f]
		gone := map[string]bool{}
		for _, l := range fromDropin[f] {
			gone[l] = true
		}
		var keep []string
		for _, e := range parseExports(before) {
			if !gone[e.Raw] {
				keep = append(keep, e.Raw)
			}
		}
		after := strings.Join(keep, "\n")
		if after != "" {
			after += "\n"
		}
		backup := "/etc/packrat/backup/etc_exports.d_" + strings.TrimSuffix(path.Base(f), ".exports") + ".exports." + b.stamp
		b.pl.ops = append([]op{{path: backup, data: []byte(before)}}, b.pl.ops...)
		// Part of the change itself, before exportfs -ra: exportfs refuses
		// an export listed in two files. Put back with the rest on failure.
		fileOp := op{path: f, data: []byte(after), config: true, reload: []string{"exportfs", "-ra"}}
		if i := slices.IndexFunc(b.pl.ops, func(o op) bool { return slices.Equal(o.cmd, []string{"exportfs", "-ra"}) }); i >= 0 {
			b.pl.ops = slices.Insert(b.pl.ops, i, fileOp)
		} else {
			b.pl.ops = append(b.pl.ops, fileOp)
			b.run("exportfs", "-ra")
		}
		b.pl.Files = append(b.pl.Files, FileChange{Path: f, Diff: diff(before, after), Backup: backup})
		b.pl.Notes = append(b.pl.Notes, "Moves the adopted exports out of "+f+" into /etc/exports. Change them in Packrat from now on.")
	}
}

func brackets(names []string) string {
	var out []string
	for _, n := range names {
		out = append(out, "["+n+"]")
	}
	return strings.Join(out, ", ")
}

// moveBack is stop managing's part of moveOut: adopted registry shares
// are imported back from the backup, adopted exports.d lines appended
// back to their file.
// unmanageExports handles /etc/exports when it was empty before Packrat
// (#54): the exports that go back to their exports.d files and Packrat's
// header leave it, so no export is listed twice; the rest stays, yours to
// edit.
func (b *builder) unmanageExports(cfg config.Shares) {
	drop := map[string]bool{}
	for _, l := range strings.Split(nfsHeader, "\n") {
		drop[strings.TrimSpace(l)] = l != ""
	}
	for _, s := range cfg.Shares {
		if s.NFS.From == "" {
			continue
		}
		line := s.NFS.Raw
		if line == "" {
			line = exportText(s)
		}
		for _, l := range strings.Split(line, "\n") {
			drop[strings.TrimSpace(l)] = true
		}
	}
	var keep []string
	for _, l := range strings.Split(strings.TrimRight(b.st.nfsText, "\n"), "\n") {
		if !drop[strings.TrimSpace(l)] && (l != "" || len(keep) > 0) {
			keep = append(keep, l)
		}
	}
	after := strings.Join(keep, "\n")
	if after != "" {
		after += "\n"
	}
	if after == b.st.nfsText {
		return
	}
	var reload []string
	if b.st.active["nfs"] {
		reload = []string{"exportfs", "-ra"}
	}
	b.pl.Files = append(b.pl.Files, FileChange{Path: exportsFile, Diff: diff(b.st.nfsText, after)})
	b.pl.ops = append(b.pl.ops, op{path: exportsFile, data: []byte(after), config: true, reload: reload})
	if after != "" {
		b.pl.Notes = append(b.pl.Notes, exportsFile+" had nothing in it before Packrat: the exports Packrat made stay in it, and it's yours to edit.")
	}
}

func (b *builder) moveBack(cfg config.Shares) {
	var reg []string
	files := map[string][]string{}
	for _, s := range cfg.Shares {
		if s.SMB.FromRegistry {
			reg = append(reg, s.Name)
		}
		if s.NFS.From != "" {
			line := s.NFS.Raw
			if line == "" {
				line = exportText(s)
			}
			files[s.NFS.From] = append(files[s.NFS.From], line)
		}
	}
	if len(reg) > 0 && cfg.RegistryBackup != "" {
		for _, n := range reg {
			b.run("net", "conf", "import", cfg.RegistryBackup, n)
		}
		if b.st.active["smb"] {
			b.run("smbcontrol", "all", "reload-config")
		}
		b.pl.Notes = append(b.pl.Notes, "Puts "+brackets(reg)+" back into Samba's registry (Cockpit File Sharing) from "+cfg.RegistryBackup+".")
	}
	names := make([]string, 0, len(files))
	for f := range files {
		names = append(names, f)
	}
	sort.Strings(names)
	for _, f := range names {
		before := b.st.dropins[f]
		after := before
		if after != "" && !strings.HasSuffix(after, "\n") {
			after += "\n"
		}
		after += strings.Join(files[f], "\n") + "\n"
		b.pl.Files = append(b.pl.Files, FileChange{Path: f, Diff: diff(before, after)})
		b.pl.ops = append(b.pl.ops, op{path: f, data: []byte(after), config: true, reload: []string{"exportfs", "-ra"}})
	}
	if len(names) > 0 {
		b.run("exportfs", "-ra")
	}
}

func (b *builder) render(cfg config.Shares) config.Shares {
	takeSMB := cfg.SMBManaged && !b.st.cfg.SMBManaged
	takeNFS := cfg.NFSManaged && !b.st.cfg.NFSManaged
	if takeSMB && cfg.SMBBackup != "" {
		b.pl.ops = append(b.pl.ops, op{path: cfg.SMBBackup, data: []byte(b.st.smbText)})
		if len(cfg.KeptSMB) > 0 {
			var names []string
			for _, k := range cfg.KeptSMB {
				names = append(names, "["+k.Name+"]")
			}
			b.pl.Notes = append(b.pl.Notes, "Packrat writes smb.conf from now on. Everything else already in it is kept as it was: "+strings.Join(names, ", ")+" stay, marked “kept from before”.")
		}
	}
	if takeNFS && cfg.NFSBackup != "" {
		b.pl.ops = append(b.pl.ops, op{path: cfg.NFSBackup, data: []byte(b.st.nfsText)})
		if len(cfg.KeptNFS) > 0 {
			b.pl.Notes = append(b.pl.Notes, "Packrat writes /etc/exports from now on. The other exports already in it are kept as they were.")
		}
	}
	if cfg.SMBManaged {
		text := renderSMB(cfg)
		if text != b.st.smbText {
			fc := FileChange{Path: smbConf, Diff: diff(b.st.smbText, text)}
			if takeSMB {
				fc.Backup = cfg.SMBBackup
			}
			b.pl.Files = append(b.pl.Files, fc)
			var reload []string
			if b.st.active["smb"] {
				reload = []string{"smbcontrol", "all", "reload-config"}
			}
			b.pl.ops = append(b.pl.ops, op{path: stagingSMB, data: []byte(text)},
				op{cmd: []string{"testparm", "-s", stagingSMB}, check: true},
				op{path: smbConf, data: []byte(text), config: true, reload: reload})
			started := false
			if b.st.active["smb"] {
				b.run("smbcontrol", "all", "reload-config")
			} else if slices.ContainsFunc(cfg.Shares, func(s config.Share) bool { return s.SMB.On }) {
				b.need("smb")
				b.run("systemctl", "enable", "--now", b.m.Platform.ShareService("smb"))
				started = true
			}
			// smbd announces its Time Machine shares through Avahi only
			// when it starts (a reload changes nothing; found on Debian
			// 13): a running Samba is restarted when Avahi starts or the
			// Time Machine shares change, and one just started (Debian's
			// package starts it before this smb.conf) when it has any.
			tmNow, tmWas := tmShares(cfg), tmShares(b.st.cfg)
			if (b.st.active["smb"] && (b.announced || !slices.Equal(tmNow, tmWas))) || (started && len(tmNow) > 0) {
				b.run("systemctl", "restart", b.m.Platform.ShareService("smb"))
				if b.st.active["smb"] {
					b.pl.Notes = append(b.pl.Notes, "Restarts Samba so Macs see the change to the Time Machine shares (Samba announces them only when it starts): open SMB connections drop and reconnect.")
				}
			}
		}
	}
	if cfg.NFSManaged {
		text := renderExports(cfg)
		if text != b.st.nfsText {
			fc := FileChange{Path: exportsFile, Diff: diff(b.st.nfsText, text)}
			if takeNFS {
				fc.Backup = cfg.NFSBackup
			}
			b.pl.Files = append(b.pl.Files, fc)
			b.pl.ops = append(b.pl.ops, op{path: exportsFile, data: []byte(text), config: true, reload: []string{"exportfs", "-ra"}})
			if !b.st.active["nfs"] && slices.ContainsFunc(cfg.Shares, func(s config.Share) bool { return s.NFS.On }) {
				b.need("nfs")
				b.run("systemctl", "enable", "--now", b.m.Platform.ShareService("nfs"))
			}
			b.run("exportfs", "-ra")
		}
	}
	return cfg
}

// unmanage puts the hand-written files back from their backups and
// forgets Packrat's shares. Folders, datasets and permissions stay.
func (b *builder) unmanage() error {
	cfg := b.st.cfg
	if !cfg.SMBManaged && !cfg.NFSManaged {
		return inputErr("Packrat doesn't manage any shares")
	}
	b.pl.Name = "all shares"
	b.pl.Pkr = "pkr share unmanage"
	var made []string
	for _, s := range cfg.Shares {
		if !s.Adopted {
			made = append(made, s.Name)
		}
	}
	restore := func(file, backup, current string, smb bool) {
		if backup == "" {
			b.pl.Notes = append(b.pl.Notes, file+" had no hand-written version before Packrat: it stays as it is now, and is yours to edit.")
			return
		}
		old, err := b.m.Host.ReadFile(backup)
		if err != nil {
			b.pl.Warnings = append(b.pl.Warnings, "The backup "+backup+" can't be read, so "+file+" stays as it is now.")
			return
		}
		b.pl.Files = append(b.pl.Files, FileChange{Path: file, Diff: diff(current, string(old)), Backup: backup})
		if smb {
			var reload []string
			if b.st.active["smb"] {
				reload = []string{"smbcontrol", "all", "reload-config"}
			}
			b.pl.ops = append(b.pl.ops, op{path: stagingSMB, data: old}, op{cmd: []string{"testparm", "-s", stagingSMB}, check: true}, op{path: file, data: old, config: true, reload: reload})
			if reload != nil {
				b.run(reload...)
			}
		} else {
			var reload []string
			if b.st.active["nfs"] {
				reload = []string{"exportfs", "-ra"}
			}
			b.pl.ops = append(b.pl.ops, op{path: file, data: old, config: true, reload: reload})
			if reload != nil {
				b.run(reload...)
			}
		}
	}
	if cfg.SMBManaged {
		restore(smbConf, cfg.SMBBackup, b.st.smbText, true)
	}
	if cfg.NFSManaged && cfg.NFSBackup == "" {
		b.unmanageExports(cfg)
	} else if cfg.NFSManaged {
		restore(exportsFile, cfg.NFSBackup, b.st.nfsText, false)
	}
	b.moveBack(cfg)
	if len(made) > 0 && (cfg.SMBBackup != "" || cfg.NFSBackup != "") {
		b.pl.Warnings = append(b.pl.Warnings, "Shares Packrat created stop being served: "+strings.Join(made, ", ")+". Their folders and files stay.")
	}
	b.pl.Files = append(b.pl.Files, FileChange{Path: "/etc/packrat/shares.toml", Diff: []string{"- every share"}})
	b.pl.cfg = config.Shares{}
	return nil
}

// guests checks guest access (owner decision 2026-12-05: anyone on the
// network, no password) and says what it means in the plan.
func (b *builder) guests(s *config.Share) error {
	g := s.Access["guest"]
	if g != "r" && g != "rw" {
		return nil
	}
	if !s.SMB.On {
		return inputErr("guest access is for SMB: turn SMB on, or set guests to none")
	}
	if g == "r" && s.Access["everyone"] == "rw" {
		return inputErr("guests read while everyone writes: Samba can't tell guests from other users on one share. Give write access to named users or groups instead of everyone")
	}
	what := map[string]string{"r": "read", "rw": "read and change"}[g]
	b.pl.Warnings = append(b.pl.Warnings, "Anyone who can reach the NAS can "+what+" the files in "+s.Name+" without a password (SMB guests). Files they make belong to nobody.")
	if len(b.st.cfg.SMBGlobal) > 0 {
		mapped := false
		for _, l := range b.st.cfg.SMBGlobal {
			k, v, ok := strings.Cut(l, "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "map to guest") && !strings.EqualFold(strings.TrimSpace(v), "never") {
				mapped = true
			}
		}
		if !mapped {
			b.pl.Warnings = append(b.pl.Warnings, "The kept [global] section doesn't map unknown users to the guest account (map to guest = bad user), so guests may be refused until it does.")
		}
	}
	return nil
}

// hasSettings: a config file with something in it beyond comments (lines
// starting with one of the comment characters) and blank lines.
func hasSettings(text, comments string) bool {
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !strings.ContainsRune(comments, rune(l[0])) {
			return true
		}
	}
	return false
}
