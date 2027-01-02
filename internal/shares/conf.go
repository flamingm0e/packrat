package shares

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"packrat/internal/config"
	"packrat/internal/steps"
)

// ---- smb.conf -----------------------------------------------------------------

// section is one [name] block of smb.conf with its lines as written
// (comments and continuation lines included).
type section struct {
	Name  string
	Lines []string
	// From: "registry" for a share in Samba's registry (net conf), ""
	// for smb.conf.
	From string
}

// parseSMB splits smb.conf into sections. Lines before the first header
// (comments) are dropped; a file Packrat rewrites gets its own header.
func parseSMB(text string) []section {
	var out []section
	cur := -1
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[") && strings.Contains(t, "]") {
			name := strings.TrimSpace(t[1:strings.Index(t, "]")])
			out = append(out, section{Name: name})
			cur = len(out) - 1
			continue
		}
		if cur >= 0 {
			out[cur].Lines = append(out[cur].Lines, strings.TrimRight(l, " \t"))
		}
	}
	for i := range out {
		out[i].Lines = trimBlank(out[i].Lines)
	}
	return out
}

func trimBlank(l []string) []string {
	for len(l) > 0 && strings.TrimSpace(l[len(l)-1]) == "" {
		l = l[:len(l)-1]
	}
	for len(l) > 0 && strings.TrimSpace(l[0]) == "" {
		l = l[1:]
	}
	return l
}

// option is one "key = value" of a section, continuation lines joined.
type option struct{ Key, Value, Line string }

// options reads a section's settings. Keys are lowercased with single
// spaces, as Samba compares them.
func options(lines []string) []option {
	var out []option
	for i := 0; i < len(lines); i++ {
		l := strings.TrimSpace(lines[i])
		raw := lines[i]
		for strings.HasSuffix(l, `\`) && i+1 < len(lines) {
			i++
			l = strings.TrimSuffix(l, `\`) + " " + strings.TrimSpace(lines[i])
			raw += "\n" + lines[i]
		}
		if l == "" || l[0] == '#' || l[0] == ';' {
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		out = append(out, option{Key: strings.ToLower(strings.Join(strings.Fields(k), " ")), Value: strings.TrimSpace(v), Line: strings.TrimSpace(raw)})
	}
	return out
}

func get(opts []option, keys ...string) (string, bool) {
	v, found := "", false
	for _, o := range opts {
		for _, k := range keys {
			if o.Key == k {
				v, found = o.Value, true // the last one wins, as in Samba
			}
		}
	}
	return v, found
}

func yes(v string) bool {
	switch strings.ToLower(v) {
	case "yes", "true", "1", "on":
		return true
	}
	return false
}

// special sections are never shares Packrat manages.
var special = map[string]bool{"global": true, "homes": true, "printers": true, "print$": true}

// DefaultGlobal is the [global] Packrat writes when there is no
// hand-written one to keep (owner decision 2026-12-04: SMB 2.1 or newer;
// encryption is set per share, "desired" by default).
var DefaultGlobal = []string{
	goneAfter,
	"workgroup = WORKGROUP",
	"server string = %h (Packrat)",
	"security = user",
	"passdb backend = tdbsam",
	"map to guest = never",
	"server min protocol = SMB2_10",
	"load printers = no",
	"printing = bsd",
	"printcap name = /dev/null",
	"disable spoolss = yes",
}

// smbLines renders a share's section body.
func smbLines(s config.Share) []string {
	if len(s.SMB.Raw) > 0 {
		return s.SMB.Raw
	}
	l := []string{"path = " + s.Path}
	if s.Comment != "" {
		l = append(l, "comment = "+s.Comment)
	}
	everyone := s.Access["everyone"]
	guest := s.Access["guest"] == "r" || s.Access["guest"] == "rw"
	if guest {
		// Guests (no password, owner decision 2026-12-05): never a valid
		// users list, which would shut them out; users get at least what
		// guests get.
		everyone = Effective(s.Access)
		l = append(l, "guest ok = yes")
	}
	var all, rw []string
	for _, p := range principals(s.Access) {
		n := p
		if strings.HasPrefix(p, "@") {
			n = "@" + p[1:]
		}
		all = append(all, n)
		if s.Access[p] == "rw" {
			rw = append(rw, n)
		}
	}
	if everyone == "" || everyone == "none" {
		if len(all) == 0 {
			all = []string{"root"} // nobody else: an unreachable share, not an open one
		}
		l = append(l, "valid users = "+strings.Join(all, " "))
	}
	if everyone == "rw" {
		l = append(l, "read only = no")
	} else {
		l = append(l, "read only = yes")
		if len(rw) > 0 {
			l = append(l, "write list = "+strings.Join(rw, " "))
		}
	}
	enc := s.SMB.Encryption
	if enc == "" {
		enc = "desired"
	}
	if enc != "default" {
		l = append(l, "smb encrypt = "+enc)
	}
	// Masks that keep the ACL mask at rw for files and rwx for folders, so
	// group and user entries stay effective on files made over SMB; the
	// last digit follows "everyone".
	if s.Permissions {
		o := map[string][2]string{"rw": {"6", "7"}, "r": {"4", "5"}}[Effective(s.Access)]
		if o[0] == "" {
			o = [2]string{"0", "0"}
		}
		l = append(l, "inherit acls = yes", "create mask = 066"+o[0], "directory mask = 277"+o[1])
	}
	if s.SMB.MacOS {
		l = append(l, "vfs objects = catia fruit streams_xattr", "fruit:metadata = stream")
		if s.SMB.TimeMachine {
			// Samba announces it to Macs through Avahi (_adisk._tcp)
			l = append(l, "fruit:time machine = yes")
			if s.SMB.TMLimit != "" {
				l = append(l, "fruit:time machine max size = "+s.SMB.TMLimit)
			}
		}
	}
	return append(l, s.SMB.Extra...)
}

// Effective is the access of anyone who isn't listed: everyone, or the
// guests' level when that is higher (guests come in as nobody).
func Effective(a map[string]string) string {
	e, g := a["everyone"], a["guest"]
	if g == "rw" || (g == "r" && e != "rw") {
		return g
	}
	return e
}

// AnyGuests reports whether a share Packrat writes lets guests in.
func AnyGuests(c config.Shares) bool {
	for _, s := range c.Shares {
		if s.SMB.On && len(s.SMB.Raw) == 0 && (s.Access["guest"] == "r" || s.Access["guest"] == "rw") {
			return true
		}
	}
	return false
}

// principals lists the users and @groups of an access map, sorted, without "everyone" and "guest".
func principals(a map[string]string) []string {
	var out []string
	for p, lv := range a {
		if p != "everyone" && p != "guest" && (lv == "r" || lv == "rw") {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// goneAfter ends a connection that has been gone for two minutes: Linux
// otherwise waits two hours, and the files it had open stay locked (#503).
const goneAfter = "socket options = TCP_NODELAY SO_KEEPALIVE TCP_KEEPIDLE=60 TCP_KEEPINTVL=15 TCP_KEEPCNT=4"

// withGoneAfter puts goneAfter before a kept [global], which distributions'
// own smb.conf is too, unless it has socket options. First, so that a file
// the section includes still has the last word.
func withGoneAfter(global []string) []string {
	for _, l := range global {
		if k, _, ok := strings.Cut(l, "="); ok && strings.EqualFold(strings.Join(strings.Fields(k), ""), "socketoptions") {
			return global
		}
	}
	return append([]string{"\t" + goneAfter}, global...)
}

const smbHeader = "# Written by Packrat. Change shares in the web UI or with pkr share:\n# Packrat rewrites this file, so edits made here are lost.\n"

// renderSMB writes smb.conf from Packrat's settings.
func renderSMB(c config.Shares) string {
	var b strings.Builder
	b.WriteString(smbHeader)
	if c.SMBBackup != "" {
		b.WriteString("# The hand-written file it replaced: " + c.SMBBackup + "\n")
	}
	global := c.SMBGlobal
	if len(global) == 0 {
		global = slices.Clone(DefaultGlobal)
		if AnyGuests(c) {
			// guest connections only work when unknown users map to the guest account
			for i, l := range global {
				if l == "map to guest = never" {
					global[i] = "map to guest = bad user"
				}
			}
		}
	}
	writeSection(&b, "global", withGoneAfter(global))
	for _, s := range c.Shares {
		if s.SMB.On {
			writeSection(&b, s.Name, smbLines(s))
		}
	}
	if len(c.KeptSMB) > 0 {
		b.WriteString("\n# ---- Kept from before: Packrat doesn't manage these, it only keeps them working ----\n")
		for _, k := range c.KeptSMB {
			writeSection(&b, k.Name, k.Lines)
		}
	}
	return b.String()
}

func writeSection(b *strings.Builder, name string, lines []string) {
	fmt.Fprintf(b, "\n[%s]\n", name)
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			b.WriteString("\n")
		} else if strings.HasPrefix(l, "\t") || strings.HasPrefix(l, " ") {
			b.WriteString(l + "\n")
		} else {
			b.WriteString("\t" + l + "\n")
		}
	}
}

// ---- /etc/exports ----------------------------------------------------------------

// exportLine is one export: a path and its clients, with the line as written.
type exportLine struct {
	Path    string
	Clients []config.NFSClient
	Raw     string
	// File: the /etc/exports.d file it's in; "" for /etc/exports.
	File string
}

// parseExports reads /etc/exports, joining continuation lines.
func parseExports(text string) []exportLine {
	var out []exportLine
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		raw := l
		for strings.HasSuffix(strings.TrimSpace(l), `\`) && i+1 < len(lines) {
			i++
			l = strings.TrimSuffix(strings.TrimSpace(l), `\`) + " " + strings.TrimSpace(lines[i])
			raw += "\n" + lines[i]
		}
		t := strings.TrimSpace(l)
		if t == "" || t[0] == '#' {
			continue
		}
		var path, rest string
		if t[0] == '"' {
			end := strings.Index(t[1:], `"`)
			if end < 0 {
				continue
			}
			path, rest = t[1:end+1], t[end+2:]
		} else {
			f := strings.Fields(t)
			path, rest = f[0], strings.TrimPrefix(t, f[0])
		}
		path = strings.ReplaceAll(path, `\040`, " ")
		e := exportLine{Path: path, Raw: strings.TrimSpace(raw)}
		for _, f := range strings.Fields(rest) {
			host, opts, _ := strings.Cut(f, "(")
			e.Clients = append(e.Clients, config.NFSClient{Host: host, Options: strings.TrimSuffix(opts, ")")})
		}
		out = append(out, e)
	}
	return out
}

// rawClients are the clients of every line in an adopted export.
func rawClients(raw string) []config.NFSClient {
	var c []config.NFSClient
	for _, e := range parseExports(raw) {
		c = append(c, e.Clients...)
	}
	return c
}

func exportText(s config.Share) string {
	if s.NFS.Raw != "" {
		return s.NFS.Raw
	}
	// exportfs reads a path with spaces when they're written as \040
	// (exports(5)), like the line it was adopted from.
	parts := []string{strings.ReplaceAll(s.Path, " ", `\040`)}
	for _, c := range s.NFS.Clients {
		o := c.Options
		if s.NFS.FSID != 0 && !strings.Contains(o, "fsid=") {
			o += fmt.Sprintf(",fsid=%d", s.NFS.FSID)
		}
		parts = append(parts, c.Host+"("+o+")")
	}
	return strings.Join(parts, " ")
}

const nfsHeader = "# Written by Packrat. Change shares in the web UI or with pkr share:\n# Packrat rewrites this file, so edits made here are lost.\n"

func renderExports(c config.Shares) string {
	var b strings.Builder
	b.WriteString(nfsHeader)
	if c.NFSBackup != "" {
		b.WriteString("# The hand-written file it replaced: " + c.NFSBackup + "\n")
	}
	for _, s := range c.Shares {
		if s.NFS.On {
			b.WriteString(exportText(s) + "\n")
		}
	}
	if len(c.KeptNFS) > 0 {
		b.WriteString("\n# ---- Kept from before: Packrat doesn't manage these, it only keeps them working ----\n")
		for _, l := range c.KeptNFS {
			b.WriteString(l + "\n")
		}
	}
	return b.String()
}

// nfsOptions builds the options for a new client: read-write or
// read-only, root squashed, sync (safe after a crash).
func nfsOptions(rw bool) string {
	m := "ro"
	if rw {
		m = "rw"
	}
	return m + ",sync,no_subtree_check,root_squash"
}

// setMode changes rw/ro in an options string, keeping the rest.
func setMode(opts string, rw bool) string {
	f := strings.Split(opts, ",")
	done := false
	for i, o := range f {
		if o == "rw" || o == "ro" {
			f[i], done = map[bool]string{true: "rw", false: "ro"}[rw], true
		}
	}
	if !done {
		f = append([]string{map[bool]string{true: "rw", false: "ro"}[rw]}, f...)
	}
	return strings.Join(f, ",")
}

// isRW: exports are read-only unless rw is given.
func isRW(opts string) bool {
	rw := false
	for _, o := range strings.Split(opts, ",") {
		if o == "rw" {
			rw = true
		}
		if o == "ro" {
			rw = false
		}
	}
	return rw
}

// ---- diff ------------------------------------------------------------------------

// diff shows the changed lines between two texts ("+ " added, "- "
// removed), by longest common subsequence; the files are small.
func diff(a, b string) []string { return steps.Diff(a, b) }
