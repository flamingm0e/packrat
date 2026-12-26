package sys

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Restoring a NAS's settings (Phase 18 part 2). Reading the backup needs the
// repository's password and keys before anything is restored, and works in
// read-only mode: they are Packrat's own temporary files, under a name no
// repository gets, and go when the restore is over.

// RecoveryName is the repository name the restore reads the backup under.
const RecoveryName = "settings-restore"

// RecoveryDir holds the backup while it's reviewed and restored, root only.
const RecoveryDir = "/var/lib/packrat/recovery"

// RecoveryRclone is the rclone config that reaches the backup, if it is on
// an rclone remote.
const RecoveryRclone = SecretsDir + "/restic-" + RecoveryName + ".rclone"

func recoverySecrets() []string {
	return []string{ResticPasswordFile(RecoveryName), ResticEnvPath(RecoveryName), ResticCACertPath(RecoveryName), RecoveryRclone}
}

// WriteRecoverySecrets makes these the only secrets the restore reads the
// backup with (by path); none removes them all.
func WriteRecoverySecrets(files map[string]string) error {
	for p := range files {
		if !slices.Contains(recoverySecrets(), p) {
			return &ErrNotAllowed{Cmd: "write " + p}
		}
	}
	if len(files) > 0 {
		if err := os.MkdirAll(SecretsDir, 0o700); err != nil {
			return err
		}
	}
	return writeSecrets(recoverySecrets(), files)
}

// HeldDir keeps the files of remote access a restore brought back turned
// off (WireGuard's keys, tokens, Caddy's authority), root only, until it's
// turned on.
const HeldDir = "/etc/packrat/held"

// StackRestorer puts a stack's own files back (Host; Fake records them).
type StackRestorer interface {
	// RestoreStackFile writes one plain file of a stack's folder, if nothing
	// is there. Only names a settings backup holds, in a folder that could be
	// a stack's.
	RestoreStackFile(p string, data []byte) error
}

// RestoreStackFile: see StackRestorer. Refused in read-only mode.
func (h Host) RestoreStackFile(p string, data []byte) error {
	if h.ReadOnly == nil || h.ReadOnly() {
		return &ErrNotAllowed{Cmd: "write " + p + " (read-only mode)"}
	}
	dir, name := filepath.Split(p)
	if p != filepath.Clean(p) || !ShareDir(filepath.Clean(dir)) || !StageFile("stacks/x/"+name) {
		return &ErrNotAllowed{Cmd: "write " + p}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	perm := os.FileMode(0o644)
	if name == ".env" {
		perm = 0o600
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm) // never over one that's there
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync() // a full disk may say so only now
	}
	if err = errors.Join(err, f.Close()); err != nil {
		// half a file would count as one that's there the next time (#400)
		return errors.Join(err, os.Remove(p))
	}
	return nil
}

func writeSecrets(all []string, files map[string]string) error {
	var errs []error
	for _, p := range all {
		data, ok := files[p]
		if !ok {
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		tmp, err := os.CreateTemp(filepath.Dir(p), "."+filepath.Base(p)+".*") // made 0600
		if err != nil {
			errs = append(errs, err)
			continue
		}
		_, err = tmp.WriteString(data)
		if err = errors.Join(err, tmp.Close()); err == nil {
			err = os.Rename(tmp.Name(), p)
		}
		if err != nil {
			os.Remove(tmp.Name()) //nolint:errcheck
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ---- Reading a backup from a pool here ---------------------------------------
//
// A pool that isn't in use is mounted read-only for as long as it takes to
// read the backup, like the disk probe: no log or journal is replayed, and
// not one block is written. Each name is Packrat's own, so what takes it away
// again can't name another pool or array.

const (
	RecoveryPool  = "packrat-recovery" // a ZFS pool's name for that time
	RecoveryArray = "/dev/md/packrat-recovery"
	RecoveryMount = "/run/packrat/recovery"
)

// RecoveryZFSImport imports a pool read-only by its numeric ID.
func RecoveryZFSImport(guid string, force bool) []string {
	c := []string{"zpool", "import", "-d", "/dev/disk/by-id", "-o", "readonly=on", "-o", "cachefile=none", "-R", RecoveryMount, "-t"}
	if force {
		c = append(c, "-f")
	}
	return append(c, guid, RecoveryPool)
}

// RecoveryAssemble starts an array read-only; its members (by-id) follow.
func RecoveryAssemble(uuid string) []string {
	return []string{"mdadm", "--assemble", "--readonly", RecoveryArray, "--uuid=" + uuid}
}

// RecoveryMountCmd mounts a filesystem read-only, by its UUID.
func RecoveryMountCmd(fs, uuid string) ([]string, bool) {
	o, ok := map[string]string{"ext4": "ro,noload", "xfs": "ro,norecovery", "btrfs": "ro,rescue=nologreplay"}[fs]
	if !ok || !FSUUID(uuid) {
		return nil, false
	}
	return []string{"mount", "-o", o, "-t", fs, "/dev/disk/by-uuid/" + uuid, RecoveryMount}, true
}

// recoverySource: exactly those commands, also in read-only mode.
func recoverySource(name string, args []string) bool {
	is := func(c []string) bool { return name == c[0] && slices.Equal(args, c[1:]) }
	n := len(args)
	switch name {
	case "zpool":
		if n < 2 {
			return false
		}
		return slices.Equal(args, []string{"export", RecoveryPool}) || slices.Equal(args, []string{"list", "-H", "-o", "name", RecoveryPool}) ||
			zpoolGUID.MatchString(args[n-2]) && (is(RecoveryZFSImport(args[n-2], false)) || is(RecoveryZFSImport(args[n-2], true)))
	case "mdadm":
		if slices.Equal(args, []string{"--stop", RecoveryArray}) {
			return true
		}
		if n < 5 || !mdUUID.MatchString(strings.TrimPrefix(args[3], "--uuid=")) || !slices.Equal(args[:4], RecoveryAssemble(strings.TrimPrefix(args[3], "--uuid="))[1:]) {
			return false
		}
		return !slices.ContainsFunc(args[4:], func(a string) bool { return !ByIDPath(a) })
	case "mount":
		if n != 6 {
			return false
		}
		c, ok := RecoveryMountCmd(args[3], strings.TrimPrefix(args[4], "/dev/disk/by-uuid/"))
		return ok && is(c)
	case "umount":
		return slices.Equal(args, []string{RecoveryMount})
	case "mkdir":
		return slices.Equal(args, []string{"-p", RecoveryMount})
	}
	return false
}
