package sys

import "testing"

func TestBackupSource(t *testing.T) {
	for p, ok := range map[string]bool{"/tank/apps": true, "/opt/stacks/web": true, "/var/lib/docker/volumes/db/_data": true, "/home/sam/apps": true,
		"/etc/packrat": false, "/var/lib/packrat": false, "/var/lib/packrat/x": false, "/var": false, "/opt": false, "/usr/share/x": false, "/run/x": false, "/var/run/docker.sock": false, "/opt/../etc/x": false, "/": false} {
		if BackupSource(p) != ok {
			t.Errorf("%s: %v", p, !ok)
		}
	}
}

func TestBackupUnits(t *testing.T) {
	const snap = "/tank/.zfs/snapshot/packrat-restic-job7-20261226-0400"
	restic := []string{"restic", "-r", "/tank/backups/r", "--password-file", ResticPasswordFile("r"), "--cache-dir", ResticCache, "backup", "--json", "--tag", "packrat-apps", "--host", "vault-01", "--exclude-caches", "/tank/web"}
	unit := func(cmd []string, binds ...string) bool {
		return AllowedWrite("systemd-run", JobUnitArgsBinds(JobUnit(7, "backup"), "Packrat job 7: backup · apps", "", binds, cmd)) == nil
	}
	for b, ok := range map[string]bool{snap + "/web:/tank/web": true, "/tank/nfs:/tank/nfs": true, "/tank/other:/tank/web": false, snap + "/../../../../etc:/tank/web": false,
		snap + ":/etc/packrat": false, "/tank/.zfs/snapshot/daily/web:/tank/web": false, snap + "/web:/usr/bin": false} {
		if unit(restic, b) != ok {
			t.Errorf("%s: %v", b, !ok)
		}
	}
	c := []string{"docker", "compose", "-p", "web", "-f", "/tank/web/compose.yaml"}
	for _, x := range []struct {
		args []string
		ok   bool
	}{{[]string{"stop"}, true}, {[]string{"start", "web", "db"}, true}, {[]string{"start"}, false}, {[]string{"start", "--wait"}, false}, {[]string{"stop", "-t", "0"}, false}} {
		if unit(append(append([]string{}, c...), x.args...)) != x.ok {
			t.Errorf("%q: %v", x.args, !x.ok)
		}
	}
}
