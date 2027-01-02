// Package sys is the only way Packrat runs host commands and reads host
// files. Every command goes through an allowlist; in Phase 1 the allowlist
// holds read-only commands only (see ARCHITECTURE.md, "Data safety").
package sys

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Runner runs allowed commands and reads files. Tests use Fake.
type Runner interface {
	// Run executes an allowed command and returns its stdout. A non-zero
	// exit returns the output too, with an *ExitError.
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
	ReadFile(path string) ([]byte, error)
	// ReadHead reads at most n bytes from the start of a file.
	ReadHead(path string, n int) ([]byte, error)
	// ReadTail reads at most n bytes from the end of a file.
	ReadTail(path string, n int) ([]byte, error)
	ModTime(path string) (time.Time, error)
	Glob(pattern string) ([]string, error)
}

// Writer rewrites files. Only Host and Fake implement it; detection code
// takes a Runner and so cannot write.
type Writer interface {
	// WriteFile replaces a file atomically, keeping its permissions.
	// Refused in read-only mode and for paths outside AllowedFile. A key
	// file (IsKeyFile) is only ever created: if it exists the write fails
	// with an error wrapping os.ErrExist.
	WriteFile(path string, data []byte) error
}

// InputRunner runs an allowed command with data on its stdin (a ZFS
// passphrase). The data is never logged.
type InputRunner interface {
	RunInput(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error)
}

// EnvRunner runs a command with credentials from an env file (Host.RunEnv),
// or streams its output (Host.StreamEnv: a restic dump, Phase 13).
type EnvRunner interface {
	RunEnv(ctx context.Context, envFile, name string, args ...string) ([]byte, error)
	StreamEnv(ctx context.Context, envFile string, stdout io.Writer, name string, args ...string) error
}

// SysWriter writes a value to a kernel control file in /sys (an mdadm
// check). Refused in read-only mode and outside AllowedSys.
type SysWriter interface {
	WriteSys(path, value string) error
}

var mdSyncAction = regexp.MustCompile(`^/sys/block/md[0-9]{1,4}/md/sync_action$`)

var mdMemberState = regexp.MustCompile(`^/sys/block/md[0-9]{1,4}/md/dev-[a-z0-9]{1,32}/state$`)

// AllowedSys: only an md array's sync_action, and only "check" (read and
// compare, no repair) or "idle" (stop a check); and a member's state, only
// to take back the mark that it's to be replaced.
func AllowedSys(p, v string) error {
	if mdSyncAction.MatchString(p) && (v == "check" || v == "idle") {
		return nil
	}
	if mdMemberState.MatchString(p) && v == "-want_replacement" {
		return nil
	}
	return &ErrNotAllowed{Cmd: "write " + v + " to " + p}
}

// ErrNotInstalled means the command does not exist on this host.
var ErrNotInstalled = errors.New("command not installed")

// ExitError is a command that ran but exited non-zero.
type ExitError struct {
	Cmd    string
	Code   int
	Stderr string
}

func (e *ExitError) Error() string {
	msg := fmt.Sprintf("%s: exit status %d", e.Cmd, e.Code)
	if s := strings.TrimSpace(e.Stderr); s != "" {
		msg += ": " + s
	}
	return msg
}

// Host runs commands on the real system.
type Host struct {
	Timeout time.Duration // per command; default 30s
	// ReadOnly reports whether Packrat is in read-only mode. Then only the
	// read-only allowlist applies, whatever a caller asks for. nil = read-only.
	ReadOnly func() bool
}

func (h Host) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return h.RunInput(ctx, nil, name, args...)
}

func (h Host) RunInput(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
	return h.run(ctx, stdin, nil, name, args)
}

// RunEnv runs an allowed command with credentials from an env file in
// SecretsDir added to its environment (restic's S3 and B2 keys), so they
// never appear on a command line. Only known variable names are passed.
func (h Host) RunEnv(ctx context.Context, envFile, name string, args ...string) ([]byte, error) {
	env, err := readEnvFile(envFile)
	if err != nil {
		return nil, err
	}
	return h.run(ctx, nil, env, name, args)
}

// EnvKeys are the variables an env file may set.
var EnvKeys = map[string]bool{"AWS_ACCESS_KEY_ID": true, "AWS_SECRET_ACCESS_KEY": true, "AWS_DEFAULT_REGION": true, "B2_ACCOUNT_ID": true, "B2_ACCOUNT_KEY": true, "RCLONE_CONFIG": true,
	"RESTIC_REST_USERNAME": true, "RESTIC_REST_PASSWORD": true, "RESTIC_CACERT": true}

func readEnvFile(p string) ([]string, error) {
	if p == "" {
		return nil, nil
	}
	if name, ok := borgEnvName(p); ok {
		// what it has to say is known: a file with anything else isn't used
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		if string(b) != BorgEnv(name) {
			return nil, fmt.Errorf("%s was changed by hand: edit the repository and save it to write it again", p)
		}
		return borgVars(name), nil
	}
	if !ResticEnvFile(p) {
		return nil, &ErrNotAllowed{Cmd: "read credentials from " + p}
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var env []string
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && EnvKeys[k] {
			if k == "RCLONE_CONFIG" && v != RcloneConfig {
				continue // restic's rclone reads Packrat's config, nothing else
			}
			if k == "RESTIC_CACERT" && v != strings.TrimSuffix(p, ".env")+".cacert" {
				continue // the plan's own certificate, nothing else
			}
			env = append(env, strings.TrimSpace(l))
		}
	}
	return env, nil
}

func (h Host) run(ctx context.Context, stdin []byte, extraEnv []string, name string, args []string) ([]byte, error) {
	if err := Allowed(name, args); err != nil {
		readOnly := h.ReadOnly == nil || h.ReadOnly()
		if readOnly || AllowedWrite(name, args) != nil {
			return nil, err
		}
	}
	path, err := exec.LookPath(name)
	if err != nil {
		for _, dir := range []string{"/usr/sbin", "/sbin", "/usr/local/sbin", "/usr/local/bin"} {
			if p := filepath.Join(dir, name); isExec(p) {
				path, err = p, nil
				break
			}
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, ErrNotInstalled)
		}
	}
	t := h.Timeout
	if t == 0 {
		t = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, t)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	cmd.Env = append([]string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}, extraEnv...)
	err = cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return stdout.Bytes(), &ExitError{Cmd: name, Code: ee.ExitCode(), Stderr: stderr.String()}
	}
	return stdout.Bytes(), err
}

// Stream runs an allowed command with stdin and stdout streamed (an
// upload into rclone rcat, a download from rclone cat), so a large file
// is never held in memory. Only ctx limits how long it runs.
func (h Host) Stream(ctx context.Context, stdin io.Reader, stdout io.Writer, name string, args ...string) error {
	return h.stream(ctx, nil, stdin, stdout, name, args)
}

// StreamEnv streams a command's output, with credentials from an env file
// added to its environment as RunEnv does (restic dump, Phase 13).
func (h Host) StreamEnv(ctx context.Context, envFile string, stdout io.Writer, name string, args ...string) error {
	env, err := readEnvFile(envFile)
	if err != nil {
		return err
	}
	return h.stream(ctx, env, nil, stdout, name, args)
}

// StreamIn is StreamEnv in a restore's staging folder: borg extract writes
// where it runs, so nothing else runs it.
func (h Host) StreamIn(ctx context.Context, stage, envFile string, stdout io.Writer, name string, args ...string) error {
	if rest, read, ok := borgCommon(args); !IsRestoreStage(stage) || h.ReadOnly == nil || h.ReadOnly() || name != "borg" || !ok || read || !borgExtract(rest) {
		return &ErrNotAllowed{Cmd: name + " in " + stage}
	}
	env, err := readEnvFile(envFile)
	if err != nil {
		return err
	}
	return streamDir(ctx, stage, env, nil, stdout, name, args)
}

func (h Host) stream(ctx context.Context, extraEnv []string, stdin io.Reader, stdout io.Writer, name string, args []string) error {
	if err := Allowed(name, args); err != nil {
		readOnly := h.ReadOnly == nil || h.ReadOnly()
		if readOnly || AllowedWrite(name, args) != nil {
			return err
		}
	}
	return streamDir(ctx, "", extraEnv, stdin, stdout, name, args)
}

func streamDir(ctx context.Context, dir string, extraEnv []string, stdin io.Reader, stdout io.Writer, name string, args []string) error {
	path, err := exec.LookPath(name)
	if err != nil {
		return fmt.Errorf("%s: %w", name, ErrNotInstalled)
	}
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr, cmd.Dir = stdin, stdout, &stderr, dir
	cmd.Env = append([]string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}, extraEnv...)
	err = cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return &ExitError{Cmd: name, Code: ee.ExitCode(), Stderr: stderr.String()}
	}
	return err
}

func (Host) ReadFile(path string) ([]byte, error) { return os.ReadFile(path) }

func (Host) ReadTail(path string, n int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil {
		return nil, err
	} else if fi.Size() > int64(n) {
		if _, err := f.Seek(-int64(n), io.SeekEnd); err != nil {
			return nil, err
		}
	}
	return io.ReadAll(io.LimitReader(f, int64(n)))
}

func (Host) ReadHead(path string, n int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	k, err := io.ReadFull(f, buf)
	if err == io.ErrUnexpectedEOF || err == io.EOF {
		err = nil
	}
	return buf[:k], err
}

func (h Host) WriteFile(p string, data []byte) error {
	return h.writeFile(p, data, nil, false)
}

// WriteNewFile publishes a file only if the path is still unused.
func (h Host) WriteNewFile(p string, data []byte) error {
	return h.writeFile(p, data, nil, true)
}

// ReplaceFile checks the reviewed bytes after staging the replacement.
func (h Host) ReplaceFile(p string, data, before []byte) error {
	return h.writeFile(p, data, &before, false)
}

func (h Host) writeFile(p string, data []byte, before *[]byte, createOnly bool) error {
	if h.ReadOnly == nil || h.ReadOnly() {
		return &ErrNotAllowed{Cmd: "write " + p + " (read-only mode)"}
	}
	if err := AllowedFile(p); err != nil {
		return err
	}
	perm := os.FileMode(0o644)
	key := IsKeyFile(p)
	if key {
		perm = 0o400 // encryption key files: root only
		if err := os.MkdirAll(KeysDir, 0o700); err != nil {
			return err
		}
		if _, err := os.Lstat(p); err == nil {
			return keyExists(p)
		}
	}
	if p == StackCheckEnv || p == MOKHashFile || stackEnvBackup(p) {
		perm = 0o600 // a stack's .env while it's checked, or a kept version of it: root only
	}
	if strings.HasPrefix(p, SecretsDir+"/") || (StackFile(p) && filepath.Base(p) == ".env") {
		perm = 0o600 // passwords and credentials (a stack's .env too): root only
		if err := os.MkdirAll(SecretsDir, 0o700); err != nil {
			return err
		}
	}
	if st, err := os.Stat(p); err == nil {
		perm = st.Mode().Perm()
	}
	if p == WireGuardConf || wgClientConfPath(p) {
		perm = 0o600 // the NAS's WireGuard private key: root only, always
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
	}
	gid := -1
	if CaddyCertPath(p) {
		perm = 0o640 // a certificate's key: root and Caddy only
		g, err := user.LookupGroup("caddy")
		if err != nil {
			return fmt.Errorf("Caddy's group: %w", err)
		}
		if gid, err = strconv.Atoi(g.Gid); err != nil {
			return err
		}
	}
	if p == ComputersPasswords {
		perm = 0o640 // the logins of the restic server: root and its own user only
		g, err := user.LookupGroup(ComputersUser)
		if err != nil {
			return fmt.Errorf("the restic server's group: %w", err)
		}
		if gid, err = strconv.Atoi(g.Gid); err != nil {
			return err
		}
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(p)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if StackFile(p) || StackHomeFile(p) {
		// a stack's file keeps its owner, so whoever wrote it can still
		// edit it
		if st, err := os.Stat(p); err == nil {
			if o, ok := st.Sys().(*syscall.Stat_t); ok && (o.Uid != 0 || o.Gid != 0) {
				if err := tmp.Chown(int(o.Uid), int(o.Gid)); err != nil {
					tmp.Close()
					return err
				}
			}
		}
	}
	if gid >= 0 {
		if err := tmp.Chown(0, gid); err != nil {
			tmp.Close()
			return err
		}
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if createOnly {
		return os.Link(tmp.Name(), p)
	}
	if before != nil {
		if err := checkOriginal(h, p, *before); err != nil {
			return err
		}
	}
	if key {
		// link, not rename: it fails instead of replacing a key that
		// appeared since the check above
		if err := os.Link(tmp.Name(), p); err != nil {
			if errors.Is(err, os.ErrExist) {
				return keyExists(p)
			}
			return err
		}
		return nil
	}
	return os.Rename(tmp.Name(), p)
}

// KeysDir holds the generated keys of encrypted datasets.
const KeysDir = "/etc/packrat/keys"

// IsKeyFile reports whether p is a key file in KeysDir. WriteFile never
// replaces one: a lost key means lost data.
func IsKeyFile(p string) bool { return strings.HasPrefix(p, KeysDir+"/") }

func keyExists(p string) error {
	return fmt.Errorf("%s already exists and Packrat never replaces a key file: %w", p, os.ErrExist)
}

func (h Host) WriteSys(p, v string) error {
	if h.ReadOnly == nil || h.ReadOnly() {
		return &ErrNotAllowed{Cmd: "write " + p + " (read-only mode)"}
	}
	if err := AllowedSys(p, v); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(v+"\n"), 0)
}

func (Host) ModTime(path string) (time.Time, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}, err
	}
	return fi.ModTime(), nil
}

// Glob is filepath.Glob, and a pattern ending in "/." matches folders
// only, as the shell's does: filepath.Glob matches "." against a
// folder's entries, where it never is, so it would match nothing (the
// sync jobs' versions went unseen: no --link-dest, nothing pruned). Those
// matches come back with "/." on, and a link is never taken for a folder.
func (Host) Glob(pattern string) ([]string, error) {
	base, dirsOnly := strings.CutSuffix(pattern, "/.")
	if !dirsOnly {
		return filepath.Glob(pattern)
	}
	found, err := filepath.Glob(base)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range found {
		if fi, err := os.Lstat(f); err == nil && fi.IsDir() {
			out = append(out, f+"/.")
		}
	}
	return out, nil
}

func isExec(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0
}

// IsNotInstalled reports whether err means the tool is missing.
func IsNotInstalled(err error) bool { return errors.Is(err, ErrNotInstalled) }

// IsNotExist reports whether err means a file is missing.
func IsNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }

func checkOriginal(h Runner, p string, before []byte) error {
	if current, err := h.ReadFile(p); err != nil || !bytes.Equal(current, before) {
		return fmt.Errorf("%s changed on disk or can no longer be read. Review the new version", p)
	}
	return nil
}
