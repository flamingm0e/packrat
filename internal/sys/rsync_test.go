package sys

import (
	"strings"
	"testing"
)

func TestRsyncShapes(t *testing.T) {
	SetSyncVersionFolders(func() []string { return []string{"/NASPool/backups/laptop"} })
	t.Cleanup(func() { SetSyncVersionFolders(nil) })
	e := SSHCommand(22)
	unit := func(cmd ...string) []string {
		return JobUnitArgs(JobUnit(7, "rsync"), "Packrat job 7: rsync · photos", cmd)
	}
	ok := [][]string{
		unit("env", "rsync", "-a", "--info=progress2", "--mkpath", "--delete-after", "--exclude=*.tmp", "-e", e, "/NASPool/photos/", "backup@backup-02:/data/photos/"),
		unit("env", "rsync", "-a", "--info=progress2", "--mkpath", "--link-dest=/NASPool/backups/laptop/20261204-0200", "-e", e, "alex@laptop.lan:/home/alex/", "/NASPool/backups/laptop/20261205-0200.incomplete/"),
		unit("env", "rsync", "-a", "--info=progress2", "--mkpath", "--password-file=/etc/packrat/secrets/rsync-music", "/mnt/media/music/", "rsync://nas2/music/"),
		unit("rm", "-rf", "--one-file-system", "--", "/NASPool/backups/laptop/20261101-0200", "/NASPool/backups/laptop/20261102-0200"),
		// a pull of several folders from one machine (owner, 2026-12-08)
		unit("env", "rsync", "-a", "--info=progress2", "--mkpath", "-e", e, "alex@laptop.lan:/home/alex/docs", "alex@laptop.lan:/etc/nginx", "/NASPool/backups/laptop/20261205-0200.incomplete/"),
		unit("env", "rsync", "-a", "--info=progress2", "--mkpath", "rsync://laptop/home/docs", "rsync://laptop/home/music", "/NASPool/backups/laptop/"),
	}
	for _, a := range ok {
		if AllowedWrite("systemd-run", a) != nil {
			t.Errorf("%v should be allowed", a[len(a)-3:])
		}
	}
	bad := [][]string{
		unit("env", "rsync", "-a", "--info=progress2", "--mkpath", "/NASPool/photos/", "/NASPool/other/"),                             // both local
		unit("env", "rsync", "-a", "--info=progress2", "--mkpath", "-e", "ssh -o ProxyCommand=evil", "/NASPool/photos/", "b@h:/x/"),   // own ssh options
		unit("env", "rsync", "-a", "--info=progress2", "--mkpath", "-e", e, "/etc/", "b@h:/x/"),                                       // system folder
		unit("env", "rsync", "-a", "--info=progress2", "--mkpath", "-e", e, "/NASPool/photos/", "b@h:/x/../../etc"),                   // .. on the remote
		unit("env", "rsync", "-a", "--info=progress2", "--mkpath", "-e", e, "/NASPool/photos/", "b@h:/x;rm -rf /"),                    // shell
		unit("env", "rsync", "-a", "--info=progress2", "--mkpath", "--rsync-path=sudo rsync", "-e", e, "/NASPool/photos/", "b@h:/x/"), // extra flags
		unit("env", "rsync", "-a", "--info=progress2", "--mkpath", "--password-file=/etc/shadow", "/NASPool/photos/", "rsync://h/m/"), // other files
		unit("rm", "-rf", "--one-file-system", "--", "/NASPool/backups/laptop"),                                                       // not a version
		unit("rm", "-rf", "--", "/NASPool/backups/laptop/20261101-0200"),
		// version-like folders outside every sync job's folder (#165)
		unit("rm", "-rf", "--one-file-system", "--", "/NASPool/photos/20261101-0200"),
		unit("rm", "-rf", "--one-file-system", "--", "/NASPool/backups/laptop/20261101-0200", "/NASPool/photos/20261101-0200"),
		unit("rm", "-rf", "--one-file-system", "--", "/NASPool/backups/laptop/sub/20261101-0200"),
		unit("env", "rsync", "-a", "--info=progress2", "--mkpath", "-e", e, "alex@laptop:/docs", "alex@other:/docs", "/NASPool/b/"),     // two machines
		unit("env", "rsync", "-a", "--info=progress2", "--mkpath", "-e", e, "alex@laptop:/docs", "/NASPool/b/", "/NASPool/c/"),          // local source
		unit("env", "rsync", "-a", "--info=progress2", "--mkpath", "-e", e, "/NASPool/a/", "/NASPool/b/", "alex@laptop:/x/"),            // multi push
		unit("env", "rsync", "-a", "--info=progress2", "--mkpath", "rsync://laptop/home/docs", "rsync://laptop/other/x", "/NASPool/b/"), // two modules
	}
	for _, a := range bad {
		if AllowedWrite("systemd-run", a) == nil {
			t.Errorf("%v should be refused", a[len(a)-3:])
		}
	}
	if Allowed("rsync", []string{"--list-only", "-e", e, "backup@backup-02:/data/"}) != nil || Allowed("ssh-keyscan", strings.Fields("-p 22 -t ed25519,ecdsa,rsa backup-02")) != nil {
		t.Error("the connection test and host key scan are reads")
	}
	if AllowedWrite("ssh-keygen", []string{"-q", "-t", "ed25519", "-N", "", "-C", "packrat-sync", "-f", SyncKey}) != nil ||
		AllowedWrite("ssh-keygen", []string{"-q", "-t", "ed25519", "-N", "", "-C", "packrat-sync", "-f", "/root/.ssh/id_ed25519"}) == nil {
		t.Error("ssh-keygen makes only the sync key")
	}
	if AllowedWrite("mv", []string{"-T", "--", "/NASPool/b/x/20261205-0200.incomplete", "/NASPool/b/x/20261205-0200"}) != nil ||
		AllowedWrite("mv", []string{"-T", "--", "/NASPool/b/x/20261205-0200.incomplete", "/NASPool/b/x/20261204-0200"}) == nil {
		t.Error("mv only finishes a version")
	}
	if AllowedFile(SyncKnownHosts) != nil || AllowedFile("/etc/packrat/secrets/rsync-music") != nil || AllowedFile("/etc/packrat/secrets/a/b") == nil {
		t.Error("known_hosts and secrets")
	}
}

// With no sync job keeping versions, no version folder may be removed.
func TestRmVersionsNeedsAJob(t *testing.T) {
	SetSyncVersionFolders(nil)
	a := JobUnitArgs(JobUnit(7, "prune"), "x", []string{"rm", "-rf", "--one-file-system", "--", "/NASPool/backups/laptop/20261101-0200"})
	if AllowedWrite("systemd-run", a) == nil {
		t.Error("allowed with no sync job's folder known")
	}
}
