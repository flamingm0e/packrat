package sys

import (
	"slices"
	"strings"
	"testing"
)

func TestCopyUnit(t *testing.T) {
	src := []string{"/tank/a b", "/tank/pick $HOME ${USER} %n $$", `/tank/it's "q"`}
	ok := CopyUnitArgs(JobUnit(7, "copy"), "Packrat job 7: copy", "/mnt/archive", "", CopyArgs(CopyKeep, src, "/mnt/archive/imports"))
	for _, m := range []string{CopyKeep, CopyNoACL, CopyNoXattr, CopyShare, CopyFAT} {
		a := CopyUnitArgs(JobUnit(7, "copy"), "Packrat job 7: copy", "/mnt/archive", "", CopyArgs(m, src, "/mnt/archive"))
		if err := AllowedWrite("systemd-run", a); err != nil {
			t.Errorf("%s refused: %v", m, err)
		}
	}
	if !slices.Contains(ok, "/tank/pick $$HOME $${USER} %n $$$$") {
		t.Errorf("$ isn't escaped: %q", ok)
	}
	change := func(f func(a []string) []string) []string { return f(slices.Clone(ok)) }
	swap := func(old, with string) []string {
		return change(func(a []string) []string {
			i := slices.Index(a, old)
			if i < 0 {
				t.Fatalf("no %q in %q", old, a)
			}
			a[i] = with
			return a
		})
	}
	for name, a := range map[string][]string{
		"delete":            swap("--ignore-existing", "--delete"),
		"overwrites":        change(func(a []string) []string { i := slices.Index(a, "--ignore-existing"); return slices.Delete(a, i, i+1) }),
		"more options":      swap("--ignore-existing", "--remove-source-files"),
		"system source":     swap("/tank/a b", "/etc/shadow"),
		"unclean source":    swap("/tank/a b", "/tank/../etc"),
		"variable":          swap("/tank/a b", "/tank/$HOME"),
		"remote":            swap("/tank/a b", "host:/tank"),
		"option as source":  swap("/tank/a b", "-e sh"),
		"outside the place": swap("/mnt/archive/imports/", "/mnt/other/"),
		"sibling":           swap("/mnt/archive/imports/", "/mnt/archive2/"),
		"unconfined":        swap("ProtectSystem=strict", "ProtectSystem=no"),
		"system place":      swap(`ReadWritePaths="/mnt/archive"`, `ReadWritePaths="/etc"`),
		"two places":        swap(`ReadWritePaths="/mnt/archive"`, `ReadWritePaths="/mnt/archive" "/etc"`),
		"output elsewhere":  swap("StandardOutput=truncate:/var/lib/packrat/packrat-job-7-copy.out", "StandardOutput=truncate:/etc/passwd"),
		"no -- ":            swap("env", "bash"),
	} {
		if err := AllowedWrite("systemd-run", a); err == nil {
			t.Errorf("%s allowed: %s", name, strings.Join(a, " "))
		}
	}
}

func TestReplaceUnit(t *testing.T) {
	unit, bin := JobUnit(7, "replace"), "/mnt/archive/.recycle/admin-alex/20261225-010203/imports"
	mk := func(root string, a []string) []string {
		return CopyUnitArgs(unit, "Packrat job 7: replace", root, "", a)
	}
	for _, m := range []string{CopyKeep, CopyNoACL, CopyNoXattr, CopyShare, CopyFAT} {
		for _, newer := range []bool{false, true} {
			if err := AllowedWrite("systemd-run", mk("/mnt/archive", ReplaceArgs(m, newer, CopyList(7, 0), bin, "/mnt/archive/im $x"))); err != nil {
				t.Errorf("%s refused: %v", m, err)
			}
		}
	}
	ok := ReplaceArgs(CopyKeep, false, CopyList(7, 0), bin, "/mnt/archive/imports")
	swap := func(old, with string) []string {
		a := slices.Clone(ok)
		i := slices.Index(a, old)
		if i < 0 {
			t.Fatalf("no %q in %q", old, a)
		}
		a[i] = with
		return a
	}
	drop := func(s string) []string {
		return slices.DeleteFunc(slices.Clone(ok), func(x string) bool { return x == s })
	}
	for name, a := range map[string][]string{
		"delete":            swap("--existing", "--delete"),
		"new files":         drop("--existing"),
		"folders":           drop("--no-r"),
		"no bin":            drop("--backup"),
		"bin elsewhere":     swap("--backup-dir="+bin, "--backup-dir=/mnt/other/.recycle/admin-alex/x"),
		"not a bin":         swap("--backup-dir="+bin, "--backup-dir=/mnt/archive/x"),
		"unclean bin":       swap("--backup-dir="+bin, "--backup-dir=/mnt/archive/.recycle/admin-alex/../../x"),
		"another list":      swap("--files-from="+CopyList(7, 0), "--files-from=/etc/shadow"),
		"another job's":     swap("--files-from="+CopyList(7, 0), "--files-from="+CopyList(8, 0)),
		"no list":           drop("--files-from=" + CopyList(7, 0)),
		"another source":    swap("/", "/etc"),
		"outside the place": swap("/mnt/archive/imports/", "/mnt/other/"),
	} {
		if err := AllowedWrite("systemd-run", mk("/mnt/archive", a)); err == nil {
			t.Errorf("%s allowed: %s", name, strings.Join(a, " "))
		}
	}
}

// A share user's move runs as that user, and replaces nothing.
func TestCopyUnitUser(t *testing.T) {
	mk := func(user string, a []string) error {
		return AllowedWrite("systemd-run", CopyUnitArgs(JobUnit(7, "copy"), "Packrat job 7: copy", "/mnt/archive", user, a))
	}
	args := CopyArgs(CopyUser, []string{"/tank/a b"}, "/mnt/archive/in")
	if err := mk("alex", args); err != nil {
		t.Error(err)
	}
	for _, u := range []string{"root", "0", "alex root", "-p", "a=b", "a\nUser=root"} {
		if mk(u, args) == nil {
			t.Errorf("%q allowed", u)
		}
	}
	if CopyUnitArgs(JobUnit(7, "copy"), "d", "/mnt/archive", "alex", args)[8] != "-p" {
		t.Error("the user isn't a setting of the unit")
	}
	bin := "/mnt/archive/.recycle/admin-alex/20261225-010203"
	a := CopyUnitArgs(JobUnit(7, "replace"), "Packrat job 7: replace", "/mnt/archive", "alex", ReplaceArgs(CopyShare, false, CopyList(7, 0), bin, "/mnt/archive"))
	if AllowedWrite("systemd-run", a) == nil {
		t.Error("a user's move replaces files")
	}
}
