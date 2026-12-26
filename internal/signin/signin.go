// Package signin writes SSH sign-in for the NAS accounts Packrat manages
// (owner decision 2026-12-04, "SSH and SFTP"): an sshd drop-in with a
// Match block for the accounts that have SFTP or rsync on, and one keys
// file per account. Sign-in is by key only, and every key is limited to
// SFTP or to rsync in one share (rrsync). Other accounts, root and the
// rest of sshd_config are never changed.
package signin

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"path"
	"regexp"
	"slices"
	"strings"

	"packrat/internal/config"
	"packrat/internal/platform"
	"packrat/internal/steps"
	"packrat/internal/sys"
)

// Rrsync limits an rsync key to one folder.
const Rrsync = "/usr/bin/rrsync"

// RrsyncCommand is how a key runs it: isolated from the user's files.
const RrsyncCommand = "/usr/bin/python3 -I " + Rrsync

// ---- keys -----------------------------------------------------------------------

// Key is a parsed OpenSSH public key.
type Key struct {
	Type        string `json:"type"`
	Key         string `json:"-"` // "type base64"
	Comment     string `json:"comment"`
	Fingerprint string `json:"fingerprint"`
	Bits        int    `json:"bits,omitempty"`
}

var keyTypes = map[string]bool{
	"ssh-ed25519": true, "ssh-rsa": true, "ecdsa-sha2-nistp256": true, "ecdsa-sha2-nistp384": true, "ecdsa-sha2-nistp521": true,
	"sk-ssh-ed25519@openssh.com": true, "sk-ecdsa-sha2-nistp256@openssh.com": true,
}

// KeyName is a key's label: what it's for (a laptop, a backup box).
var KeyName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]{0,39}$`)

// ParseKey reads one public key line ("type base64 [comment]"), the way
// ssh-keygen writes .pub files. Options are refused: Packrat adds its own.
func ParseKey(s string) (Key, error) {
	f := strings.Fields(strings.TrimSpace(s))
	if len(f) < 2 {
		return Key{}, errors.New("paste one public key: the line from your .pub file (ssh-ed25519 AAAA… comment)")
	}
	if !keyTypes[f[0]] {
		if strings.Contains(f[0], "PRIVATE") || strings.HasPrefix(f[0], "-----") {
			return Key{}, errors.New("that is a private key: paste the public key (the .pub file) instead, and keep the private key secret")
		}
		return Key{}, fmt.Errorf("%q isn't a public key type Packrat accepts (ssh-ed25519, ecdsa, ssh-rsa of 2048 bits or more)", f[0])
	}
	blob, err := base64.StdEncoding.DecodeString(f[1])
	if err != nil {
		return Key{}, errors.New("the key isn't valid: its second part must be base64")
	}
	fields, err := sshStrings(blob)
	if err != nil || len(fields) == 0 || string(fields[0]) != f[0] {
		return Key{}, errors.New("the key isn't valid: its data doesn't match its type")
	}
	k := Key{Type: f[0], Key: f[0] + " " + f[1], Comment: strings.Join(f[2:], " ")}
	sum := sha256.Sum256(blob)
	k.Fingerprint = "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
	if f[0] == "ssh-rsa" {
		if len(fields) < 3 {
			return Key{}, errors.New("the key isn't valid")
		}
		k.Bits = new(big.Int).SetBytes(fields[2]).BitLen()
		if k.Bits < 2048 {
			return Key{}, fmt.Errorf("this RSA key has %d bits; use at least 2048, or better an ed25519 key (ssh-keygen -t ed25519)", k.Bits)
		}
	}
	return k, nil
}

// sshStrings splits SSH wire data into its length-prefixed strings.
func sshStrings(b []byte) ([][]byte, error) {
	var out [][]byte
	for len(b) > 0 {
		if len(b) < 4 {
			return nil, errors.New("short")
		}
		n := binary.BigEndian.Uint32(b)
		if uint64(n) > uint64(len(b)-4) {
			return nil, errors.New("short")
		}
		out = append(out, b[4:4+n])
		b = b[4+n:]
	}
	return out, nil
}

// ---- who may do what --------------------------------------------------------------

// Access is what an account may do in a share: "rw", "r" or "" (none),
// from the share's access list. A share without one (adopted as written)
// gives "rw": its folder's permissions decide.
func Access(a config.Account, s config.Share) string {
	if len(s.Access) == 0 {
		return "rw"
	}
	best := ""
	see := func(lv string) {
		switch {
		case lv == "rw":
			best = "rw"
		case lv == "r" && best == "":
			best = "r"
		}
	}
	see(s.Access["everyone"])
	see(s.Access[a.Name])
	for _, g := range a.Groups {
		see(s.Access["@"+g])
	}
	return best
}

// On: the account signs in over SSH (Packrat's Match block covers it).
func On(a config.Account) bool { return a.SFTP || a.Rsync }

// Line is how one key works, as shown to people.
type Line struct {
	Key   config.SSHKey
	Text  string // the authorized_keys line; "" when the key is off
	Why   string // why it's off
	RO    bool
	Share string
}

// shellQuote quotes a folder for the shell sshd runs the key command
// with, when it needs it (an adopted share with spaces, #57).
func shellQuote(p string) string {
	if strings.Trim(p, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-+@") == "" {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

// Lines works out each of an account's keys.
func Lines(a config.Account, shares []config.Share) []Line {
	var out []Line
	for _, k := range a.Keys {
		l := Line{Key: k}
		switch k.Use {
		case "sftp":
			if !a.SFTP {
				l.Why = "SFTP is off for " + a.Name
				break
			}
			l.Text = `restrict,command="internal-sftp -m 664" ` + k.Key + " " + k.Name
		case "rsync":
			i := slices.IndexFunc(shares, func(s config.Share) bool { return s.Name == k.Share })
			switch {
			case !a.Rsync:
				l.Why = "rsync is off for " + a.Name
			case i < 0:
				l.Why = "there is no share " + k.Share
			case !shares[i].Rsync:
				l.Why = "rsync is off for the share " + k.Share
			case Access(a, shares[i]) == "":
				l.Why = a.Name + " has no access to " + k.Share
			case strings.ContainsAny(shares[i].Path, "\"\\\n\x00"):
				l.Why = "the folder of " + k.Share + " has a character an rsync key can't carry (\" or \\)"
			default:
				s := shares[i]
				l.Share, l.RO = s.Path, k.ReadOnly || Access(a, s) == "r"
				ro := ""
				if l.RO {
					ro = "-ro "
				}
				// python3 -I: rrsync ignores the user's own site-packages
				// (.pth files in ~/.local run code at startup) and PYTHON*.
				l.Text = `restrict,command="` + RrsyncCommand + " " + ro + shellQuote(s.Path) + `" ` + k.Key + " " + k.Name
			}
		}
		out = append(out, l)
	}
	return out
}

// ---- the files ----------------------------------------------------------------------

// KeysFile is an account's keys file.
func KeysFile(name string) string { return sys.SSHKeysDir + name }

// KeysText is what an account's keys file holds.
func KeysText(a config.Account, shares []config.Share) string {
	var b strings.Builder
	b.WriteString("# Written by Packrat: the SSH keys " + a.Name + " signs in with. Use the UI or pkr user key.\n")
	if !On(a) {
		b.WriteString("# SFTP and rsync are off for " + a.Name + ".\n")
		return b.String()
	}
	for _, l := range Lines(a, shares) {
		if l.Text != "" {
			b.WriteString(l.Text + "\n")
		}
	}
	return b.String()
}

// ConfText is Packrat's sshd drop-in.
func ConfText(accs []config.Account) string {
	var users []string
	for _, a := range accs {
		if On(a) {
			users = append(users, a.Name)
		}
	}
	var b strings.Builder
	b.WriteString(`# Written by Packrat: SSH sign-in for the NAS accounts it manages that have
# SFTP or rsync on. Keys only, each limited to SFTP or to rsync in one share.
# Other accounts and root are not affected. Use the UI or pkr user.
`)
	if len(users) == 0 {
		b.WriteString("# No account has SFTP or rsync on.\n")
		return b.String()
	}
	b.WriteString("Match User " + strings.Join(users, ",") + "\n")
	for _, l := range []string{
		"AuthorizedKeysFile " + sys.SSHKeysDir + "%u",
		"AuthorizedKeysCommand none",
		"PasswordAuthentication no",
		"KbdInteractiveAuthentication no",
		"PermitTTY no",
		"AllowTcpForwarding no",
		"AllowAgentForwarding no",
		"AllowStreamLocalForwarding no",
		"X11Forwarding no",
		"PermitTunnel no",
		"PermitUserRC no",
	} {
		b.WriteString("\t" + l + "\n")
	}
	return b.String()
}

// ---- plans --------------------------------------------------------------------------

// FileChange is a file a plan writes and how it changes.
type FileChange struct {
	Path string   `json:"path"`
	Diff []string `json:"diff"`
}

// Plan is the SSH part of a plan.
type Plan struct {
	Steps []steps.Step
	Files []FileChange
	Notes []string
}

// Host is what signin reads.
type Host interface{ sys.Runner }

// MakePlan works out the steps that bring the drop-in and the keys files
// in line with accs (the accounts after the change) and shares.
func MakePlan(ctx context.Context, h Host, p platform.Info, accs []config.Account, shares []config.Share) (*Plan, error) {
	pl := &Plan{}
	write := func(file, want string) bool {
		have, err := h.ReadFile(file)
		exists := err == nil
		if exists && string(have) == want {
			return false
		}
		if !exists && !sys.IsNotExist(err) {
			return false
		}
		pl.Steps = append(pl.Steps, steps.Step{Path: file, Data: []byte(want)})
		pl.Files = append(pl.Files, FileChange{Path: file, Diff: steps.Diff(string(have), want)})
		return true
	}
	anyOn, rsyncKey := false, false
	wanted := map[string]bool{}
	for _, a := range accs {
		if !On(a) {
			continue
		}
		anyOn = true
		wanted[a.Name] = true
		for _, l := range Lines(a, shares) {
			rsyncKey = rsyncKey || (l.Text != "" && l.Key.Use == "rsync")
		}
	}
	// Tools rsync keys need.
	if rsyncKey {
		for bin, pkg := range map[string]string{"/usr/bin/rsync": "rsync", Rrsync: p.RrsyncPackage()} {
			if _, err := h.ModTime(bin); err != nil && !slices.ContainsFunc(pl.Steps, func(s steps.Step) bool { return slices.Contains(s.Cmd, pkg) }) {
				pl.Steps = append(pl.Steps, steps.Step{Cmd: p.InstallCmd(pkg)})
				pl.Notes = append(pl.Notes, "Installs "+pkg+", which rsync keys need.")
			}
		}
		slices.SortStableFunc(pl.Steps, func(a, b steps.Step) int { return strings.Compare(strings.Join(a.Cmd, " "), strings.Join(b.Cmd, " ")) })
	}
	// Keys files: the accounts that sign in, and any older file of an
	// account that no longer does (emptied, so it holds no keys).
	for _, a := range accs {
		if On(a) {
			write(KeysFile(a.Name), KeysText(a, shares))
		}
	}
	old, _ := h.Glob(sys.SSHKeysDir + "*")
	slices.Sort(old)
	for _, f := range old {
		name := path.Base(f)
		if wanted[name] || !sys.AccountName(name) {
			continue
		}
		write(f, KeysText(config.Account{Name: name}, shares))
	}
	// The drop-in, checked with sshd -t before sshd reloads; if the check
	// fails the old file goes back and sshd keeps running as it was.
	old0, err := h.ReadFile(sys.SSHDropIn)
	exists := err == nil
	want := ConfText(accs)
	if (exists || anyOn) && string(old0) != want {
		undo := string(old0)
		if !exists {
			undo = ConfText(nil)
		}
		write(sys.SSHDropIn, want)
		pl.Steps = append(pl.Steps, steps.Step{Cmd: []string{"sshd", "-t"}, Check: true, Undo: map[string][]byte{sys.SSHDropIn: []byte(undo)},
			Fail: "the new SSH settings didn't pass sshd -t, so the old ones were put back and sshd wasn't reloaded"})
		svc := p.SSHService()
		out, _ := h.Run(ctx, "systemctl", "is-active", svc)
		if strings.TrimSpace(string(out)) == "active" {
			pl.Steps = append(pl.Steps, steps.Step{Cmd: []string{"systemctl", "reload", svc}})
		} else if anyOn {
			pl.Notes = append(pl.Notes, "The SSH server ("+svc+") isn't running, so nobody can sign in over SSH until it is started.")
		}
	}
	return pl, nil
}
