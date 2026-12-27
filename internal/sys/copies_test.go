package sys

import (
	"strings"
	"testing"
)

func TestCopiesAllowed(t *testing.T) {
	ds := "backup/replicas/vault-01"
	for _, c := range [][]string{
		CopiesUseradd("packrat-copies-1"), CopiesCreate("backup/replicas", ""), CopiesCreate(ds, "12T"), CopiesCreate(ds, ""),
		CopiesAllow("packrat-copies-1", ds), CopiesKeygen("backup-02"),
		CopiesSSH("Backup-02", "packrat-copies-1", "192.168.1.9", 22, ReplReceiveArgs(ds+"/photos")...),
	} {
		if err := AllowedWrite(c[0], c[1:]); err != nil {
			t.Errorf("refused: %v", err)
		}
		if Allowed(c[0], c[1:]) == nil {
			t.Errorf("read-only mode would run %v", c)
		}
	}
	read := CopiesSSH("backup-02", "packrat-copies-1", "backup-02.lan", 2222, ReplListArgs(ds+"/photos")...)
	if err := Allowed(read[0], read[1:]); err != nil {
		t.Error(err)
	}
	for _, c := range []string{
		"useradd --system --no-create-home --home-dir / --shell /bin/sh alex",
		"useradd --system --no-create-home --home-dir / --shell /bin/bash packrat-copies-1",
		"zfs create -o canmount=off -o mountpoint=none backup/photos",
		"zfs allow -u packrat-copies-1 receive,destroy backup/replicas/vault-01",
		"zfs allow -u alex " + strings.Join(CopiesRights, ",") + " backup/replicas/vault-01",
		"zfs allow -u packrat-copies-1 " + strings.Join(CopiesRights, ",") + " backup",
		// the sender never destroys over there
		strings.Join(CopiesSSH("backup-02", "packrat-copies-1", "backup-02.lan", 22, "destroy", ds+"/photos@packrat-repl-a-20260101-020000"), " "),
		strings.Join(CopiesSSH("backup-02", "root", "backup-02.lan", 22, ReplReceiveArgs(ds+"/photos")...), " "),
		strings.Join(CopiesSSH("backup-02", "packrat-copies-1", "-oProxyCommand=x", 22, ReplReceiveArgs(ds+"/photos")...), " "),
		strings.Join(CopiesSSH("../sync", "packrat-copies-1", "backup-02.lan", 22, ReplReceiveArgs(ds+"/photos")...), " "),
	} {
		f := strings.Fields(c)
		if AllowedWrite(f[0], f[1:]) == nil || Allowed(f[0], f[1:]) == nil {
			t.Errorf("allowed: %s", c)
		}
	}
	for p, want := range map[string]bool{CopiesDropIn: true, CopiesKeysDir + "packrat-copies-3": true, CopiesKeysDir + "alex": false, CopiesKeysDir + "../x": false,
		CopiesKnownHosts("backup-02"): true, CopiesKnownDir + "a/b": false} {
		if (AllowedFile(p) == nil) != want {
			t.Errorf("AllowedFile(%s) = %v", p, !want)
		}
	}
}

// backToken is a resume token of vault-01's photos, as zfs makes them.
const backToken = "1-10f4ea2a6e-128-789c636064000310a500c4ec50360710e72765a52697303030419460caa7a515a7968064dae0f26c48f2499525a9c540fa454c0756fd25f9e9a599290c0c4b6ffd9238b566d2c10424794eb07c5e626e2ad09cc4e4ecd202fda2d4829ccce4c462fdb2c4d29c125d0343fd828cfc92fc628702a07c5162892e48812ec8519925a9ba46064666864646e6ba0646060606c620fb25a0f6c2fc9b9a9b949a929f0d7617379278727e6e41516a7131500a0e00a1483365"

func TestResumeCopy(t *testing.T) {
	const want = "backup/replicas/vault-01/photos@packrat-repl-offsite-20261227-020003"
	if got := ResumeCopy(backToken); got != want {
		t.Errorf("%q", got)
	}
	for _, bad := range []string{"", "-", "1-a-b-0123", backToken[:200], strings.Repeat("a", 9000)} {
		if got := ResumeCopy(bad); got != "" {
			t.Errorf("%.20s: %q", bad, got)
		}
	}
	// over ssh too: a token is longer than any other word there
	ssh := CopiesSSH("backup-02", "packrat-copies-1", "backup-02.lan", 22, CopiesResume(backToken)...)
	if err := AllowedWrite(ssh[0], ssh[1:]); err != nil {
		t.Error(err)
	}
	for _, zfs := range [][]string{{"send", "-w", "-P", "-v", "backup/x@daily"}, {"send", "backup/x"}, {"destroy", "backup/x@packrat-repl-a-20260101-020000"}} {
		ssh := CopiesSSH("backup-02", "packrat-copies-1", "backup-02.lan", 22, zfs...)
		if AllowedWrite(ssh[0], ssh[1:]) == nil {
			t.Errorf("allowed %q", zfs)
		}
	}
}

// What a sender's key can ask for: nothing but its own copies.
func TestCopiesServed(t *testing.T) {
	ds := "backup/replicas/vault-01"
	for c, want := range map[string]bool{
		strings.Join(ReplReceiveArgs(ds+"/photos"), " "):                                true,
		strings.Join(ReplListArgs(ds+"/photos"), " "):                                   true,
		"list -H -o name " + ds:                                                         true,
		"get -H -o value receive_resume_token " + ds + "/photos":                        true,
		strings.Join(ReplReceiveArgs(ds), " "):                                          false,
		strings.Join(ReplReceiveArgs("backup/replicas/vault-012/photos"), " "):          false,
		strings.Join(ReplReceiveArgs("backup/replicas/other/photos"), " "):              false,
		strings.Join(ReplReceiveArgs("backup/photos"), " "):                             false,
		strings.Join(ReplReceiveArgs(ds+"/../other/x"), " "):                            false,
		"receive -F " + ds + "/photos":                                                  false,
		"receive -A " + ds + "/photos":                                                  false,
		"destroy " + ds + "/photos":                                                     false,
		"destroy " + ds + "/photos@packrat-repl-a-20260101-020000":                      false,
		"send " + ds + "/photos@packrat-repl-a-20260101-020000":                         false,
		"send -w -P -v " + ds + "/photos@packrat-repl-a-20260101-020000":                true,
		"send -P -v -t " + backToken:                                                    true,
		"send -w -P -v " + ds + "/photos@private":                                       false,
		"send -w -P -v " + ds + "@packrat-repl-a-20260101-020000":                       false,
		"send -w -P -v -R " + ds + "/photos@packrat-repl-a-20260101-020000":             false,
		"send -w -P -v backup/replicas/other/photos@packrat-repl-a-20260101-020000":     false,
		"send -w -P -v backup/replicas/vault-012/photos@packrat-repl-a-20260101-020000": false,
		"send -w -P -v tank/photos@packrat-repl-a-20260101-020000":                      false,
		"send -P -v -t 1-a-b-0123":                                                      false,
		"list -H -o name backup":                                                        false,
		"set quota=none " + ds:                                                          false,
		"rollback " + ds + "/photos@packrat-repl-a-20260101-020000":                     false,
		"get -H -o value receive_resume_token " + ds + "/photos ; id":                   false,
		"": false,
	} {
		if got := CopiesServed(ds, strings.Fields(c)); got != want {
			t.Errorf("%q: %v, want %v", c, got, want)
		}
	}
}

// A token names what it sends: another sender's isn't served.
func TestCopiesServedToken(t *testing.T) {
	if CopiesServed("backup/replicas/other", CopiesResume(backToken)) {
		t.Error("a token for another sender's copy was served")
	}
}

func TestIsCopiesKey(t *testing.T) {
	for p, want := range map[string]bool{
		CopiesKey("backup-02"): true, CopiesKey("backup-02") + ".pub": true,
		KeysDir + "/copies_family.key": false, KeysDir + "/copies_a-2.key": false, KeysDir + "/tank_docs.key": false, SyncKey: false,
	} {
		if IsCopiesKey(p) != want {
			t.Errorf("%s: %v", p, !want)
		}
	}
}
