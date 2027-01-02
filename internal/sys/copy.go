package sys

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Copies between shares, pools and disks in Files (Phase 16): rsync on
// this machine, in exact forms, with no delete option. The copy itself
// overwrites nothing at the destination (--ignore-existing). Files the
// review said it would replace (Q55) are replaced by a second rsync that
// is given exactly those, and moves the old ones to a recycle bin.

// CopyModes are the options a copy's destination decides.
const (
	CopyKeep    = "keep"     // a pool or disk: owners, permissions, ACLs, attributes, dates, links
	CopyNoACL   = "keep-acl" // the same, on a filesystem without ACLs
	CopyNoXattr = "keep-x"   // the same, without extended attributes either
	CopyShare   = "share"    // into a share: its own ownership and permissions, as an upload
	CopyFAT     = "fat"      // exFAT, FAT, NTFS: files and dates only
	CopyUser    = "user"     // a share user's move: as CopyShare, leaving the dates of folders (they may be someone else's)
)

// copyXattr leaves out SELinux labels: a copy gets the ones of where it is.
const copyXattr = "--filter=-x security.selinux"

var copyModes = map[string][]string{
	CopyKeep:    {"-aHAX", copyXattr},
	CopyNoACL:   {"-aHX", copyXattr},
	CopyNoXattr: {"-aH"},
	CopyShare:   {"-rltH", "--chmod=ugo=rwX"},
	CopyFAT:     {"-rt", "--modify-window=2"},
	CopyUser:    {"-rltHO", "--chmod=ugo=rwX"},
}

// CopySkipped are the folders a copy leaves out wherever they are: ZFS's
// and Btrfs's snapshots, and the recycle bins.
var CopySkipped = []string{".zfs", ".snapshots", ".recycle"}

// CopyArgs is the rsync command (without "rsync") that copies srcs
// (absolute, clean) into the folder dst.
func CopyArgs(mode string, srcs []string, dst string) []string {
	a := append([]string{}, copyModes[mode]...)
	a = append(a, "--info=progress2", "--ignore-existing")
	for _, s := range CopySkipped {
		a = append(a, "--exclude="+s)
	}
	return append(append(append(a, "--"), srcs...), strings.TrimSuffix(dst, "/")+"/")
}

// copyArgs checks CopyArgs' form and returns the destination folder.
func copyArgs(a []string) (string, bool) {
	for m := range copyModes {
		head := CopyArgs(m, nil, "/x")
		n := len(head) - 1
		if len(a) < n+2 || !slices.Equal(a[:n], head[:n]) {
			continue
		}
		for _, s := range a[n : len(a)-1] {
			if !CopyPath(s) {
				return "", false
			}
		}
		dst, ok := strings.CutSuffix(a[len(a)-1], "/")
		return dst, ok && CopyPath(dst)
	}
	return "", false
}

// CopyList is the file naming what a copy's replace step i replaces, each
// ending with a NUL. The unit only reads it.
func CopyList(job int64, i int) string {
	return copyListOf(JobUnit(job, "replace"), strconv.Itoa(i))
}

func copyListOf(unit, i string) string {
	return "/var/lib/packrat/" + strings.TrimSuffix(unit, ".service") + "-" + i + ".list"
}

// ReplaceArgs is the rsync command (without "rsync") that replaces the
// files named in list, below dst, and nothing else: no new file, no folder
// (--existing, --no-r, --no-implied-dirs). The old ones go below bin.
// Names in list are the originals', with /./ before the part below dst.
func ReplaceArgs(mode string, newer bool, list, bin, dst string) []string {
	a := append([]string{}, copyModes[mode]...)
	a = append(a, "--no-r", "--info=progress2", "--existing")
	if newer {
		a = append(a, "--update")
	}
	return append(a, "--no-implied-dirs", "--backup", "--backup-dir="+bin, "--from0", "--files-from="+list, "--", "/", strings.TrimSuffix(dst, "/")+"/")
}

var copyListNo = regexp.MustCompile(`^[0-9]{1,4}$`)

// replaceArgs checks ReplaceArgs' form for a unit, and returns the
// destination folder and the recycle bin's.
func replaceArgs(unit string, a []string) (dst, bin string, ok bool) {
	list := ""
	for _, s := range a {
		if v, found := strings.CutPrefix(s, "--backup-dir="); found {
			bin = v
		} else if v, found := strings.CutPrefix(s, "--files-from="); found {
			list = v
		}
	}
	i := strings.TrimSuffix(list[strings.LastIndex(list, "-")+1:], ".list")
	if !copyListNo.MatchString(i) || list != copyListOf(unit, i) || !CopyPath(bin) || !strings.Contains(bin, "/.recycle/admin-") {
		return "", "", false
	}
	dst, ok = strings.CutSuffix(a[len(a)-1], "/")
	if !ok || !CopyPath(dst) {
		return "", "", false
	}
	for m := range copyModes {
		for _, newer := range []bool{false, true} {
			if slices.Equal(a, ReplaceArgs(m, newer, list, bin, dst)) {
				return dst, bin, true
			}
		}
	}
	return "", "", false
}

// CopyPath reports whether a copy may read from or write to p: absolute,
// clean, printable and outside the system's folders. Spaces and any other
// characters are fine: nothing goes through a shell.
func CopyPath(p string) bool {
	if !strings.HasPrefix(p, "/") || p == "/" || p != path.Clean(p) || !utf8.ValidString(p) || strings.ContainsFunc(p, unicode.IsControl) {
		return false
	}
	return !systemDirs[strings.Split(p[1:], "/")[0]]
}

// CopyRoot reports whether p can be the folder a copy is confined to: a
// place's top, written as a systemd setting, so without quotes.
func CopyRoot(p string) bool { return CopyPath(p) && !strings.ContainsAny(p, `"'\%$`) }

// copyProps confine a copy: the unit sees every filesystem read-only but
// the destination's place, so a folder swapped for a link while the copy
// runs (as root) can't send it anywhere else.
//
// user is the share user a move runs as ("" = root): the system then
// decides what it may read and write.
func copyProps(unit, root, user string) []string {
	p := []string{"-p", "ProtectSystem=strict", "-p", `ReadWritePaths="` + root + `"`, "-p", outProp(unit)}
	if user != "" {
		p = append(p, "-p", "User="+user)
	}
	return p
}

var copyUserName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$`)

// CopyUnitArgs builds the systemd-run arguments for a copy. root is the
// place written to, user who it runs as ("" = root); rsync is CopyArgs' or
// ReplaceArgs' result.
func CopyUnitArgs(unit, desc, root, user string, rsync []string) []string {
	cmd := []string{"env", "rsync"}
	for _, a := range rsync {
		cmd = append(cmd, strings.ReplaceAll(a, "$", "$$")) // systemd expands $NAME in a command
	}
	a := JobUnitArgs(unit, desc, cmd)
	return append(append(append([]string{}, a[:2]...), copyProps(unit, root, user)...), a[2:]...)
}

// copyUnit allows exactly what CopyUnitArgs builds.
func copyUnit(args []string) bool {
	n := 6 // copyProps
	if len(args) < 2+n+2 || !strings.HasPrefix(args[0], "--unit=") {
		return false
	}
	unit := strings.TrimPrefix(args[0], "--unit=")
	root, ok := strings.CutPrefix(args[5], `ReadWritePaths="`)
	root, ok2 := strings.CutSuffix(root, `"`)
	user, as := strings.CutPrefix(args[2+n+1], "User=")
	if as {
		if !copyUserName.MatchString(user) || user == "root" {
			return false
		}
		n += 2
	} else {
		user = ""
	}
	if !ok || !ok2 || !CopyRoot(root) || !slices.Equal(args[2:2+n], copyProps(unit, root, user)) {
		return false
	}
	inner, ok := jobUnit(append(append([]string{}, args[:2]...), args[2+n:]...))
	if !ok || len(inner) < 3 || inner[0] != "env" || inner[1] != "rsync" {
		return false
	}
	var cmd []string
	for _, a := range inner[2:] {
		if strings.Contains(strings.ReplaceAll(a, "$$", ""), "$") {
			return false
		}
		cmd = append(cmd, strings.ReplaceAll(a, "$$", "$"))
	}
	if dst, bin, ok := replaceArgs(unit, cmd); ok {
		return !as && (dst == root || strings.HasPrefix(dst, root+"/")) && strings.HasPrefix(bin, strings.TrimSuffix(root, "/")+"/")
	}
	dst, ok := copyArgs(cmd)
	return ok && (dst == root || strings.HasPrefix(dst, root+"/"))
}
