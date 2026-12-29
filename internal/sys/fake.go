package sys

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Fake serves recorded command outputs and files for tests. Commands are
// keyed by "name arg1 arg2 …"; files by absolute path. Every command still
// passes through Allowed, so tests also prove the code asks only for
// allowed commands.
type Fake struct {
	Dir      string            // base dir for fixture file names
	Commands map[string]string // command line → fixture file ("" = empty output)
	Missing  map[string]bool   // command name → not installed
	Exit     map[string]int    // command line → exit code to report
	Stderr   map[string]string // command line → stderr of a failing command
	Files    map[string]string // host path → fixture file
	ModTimes map[string]time.Time
	Globs    map[string][]string
	// restores (Phase 13): staging folders made and removed, and where
	// each restored item was moved (Taken: paths already there)
	// MoveErr fails the move of a staged path, UnstageErr the removal of
	// a staging folder.
	Staged, Unstaged []string
	// StagedFiles is what the settings backup gathered (StageSettings).
	StagedFiles map[string]string
	// StackFiles are the stacks' files a restore put back, by path.
	StackFiles map[string]string
	MoveErr    map[string]error
	UnstageErr error
	// StageErr fails making a staging folder (#382: one already there).
	StageErr error
	Moved    map[string]string
	Taken    map[string]bool

	// ReadOnly makes Run behave like Host in read-only mode (writes refused).
	// The default (false) lets tests exercise AllowedWrite commands.
	ReadOnly bool
	// Written holds files written with WriteFile (path → content); they are
	// also served by ReadFile afterwards.
	Written map[string]string
	// FailReplace makes ReplacePair fail on that program (packratd, pkr).
	FailReplace string
	// FailPrevious makes ReplacePair install the pair but keep no
	// previous one (ErrNoPrevious).
	FailPrevious bool
	// WriteErr makes writing a path fail.
	WriteErr map[string]error
	// ReadErr makes reading a path fail (ReadFile and ReadHead).
	ReadErr map[string]error

	// Calls records every command line run and every ModTime path, so
	// tests can prove what was (not) touched.
	Calls []string
	Stdin map[string]string
	// OK: commands starting with one of these succeed with no output
	// when they have no fixture (computed commands such as batch destroys).
	OK []string
	// EnvFiles: the env file each RunEnv command used.
	EnvFiles map[string]string
	// OnRun, when set, is called with each command line before it runs
	// (a test acting while a change waits on a command).
	OnRun func(line string)
	mu    sync.Mutex
}

func (f *Fake) record(s string) {
	f.mu.Lock()
	f.Calls = append(f.Calls, s)
	f.mu.Unlock()
}

func (f *Fake) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return f.RunInput(ctx, nil, name, args...)
}

// RunInput records stdin in Stdin (keyed like Commands) so tests can check
// a passphrase went to the command and nowhere else.
// RunEnv records the env file in EnvFiles (keyed like Commands); the
// fake doesn't read it.
func (f *Fake) RunEnv(ctx context.Context, envFile, name string, args ...string) ([]byte, error) {
	if envFile != "" && !ResticEnvFile(envFile) {
		return nil, &ErrNotAllowed{Cmd: "read credentials from " + envFile}
	}
	f.mu.Lock()
	if f.EnvFiles == nil {
		f.EnvFiles = map[string]string{}
	}
	f.EnvFiles[strings.TrimSpace(name+" "+strings.Join(args, " "))] = envFile
	f.mu.Unlock()
	return f.RunInput(ctx, nil, name, args...)
}

func (f *Fake) RunInput(_ context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
	if f.OnRun != nil {
		f.OnRun(strings.TrimSpace(name + " " + strings.Join(args, " ")))
	}
	if err := Allowed(name, args); err != nil {
		if f.ReadOnly || AllowedWrite(name, args) != nil {
			return nil, err
		}
	}
	if f.Missing[name] {
		return nil, fmt.Errorf("%s: %w", name, ErrNotInstalled)
	}
	key := strings.TrimSpace(name + " " + strings.Join(args, " "))
	f.record(key)
	if stdin != nil {
		f.mu.Lock()
		if f.Stdin == nil {
			f.Stdin = map[string]string{}
		}
		f.Stdin[key] = string(stdin)
		f.mu.Unlock()
	}
	file, ok := f.Commands[key]
	if !ok {
		for _, p := range f.OK {
			if strings.HasPrefix(key, p) {
				return nil, nil
			}
		}
		return nil, fmt.Errorf("fake: no fixture for %q", key)
	}
	var out []byte
	if file != "" {
		var err error
		if out, err = os.ReadFile(filepath.Join(f.Dir, file)); err != nil {
			return nil, err
		}
	}
	if code := f.Exit[key]; code != 0 {
		return out, &ExitError{Cmd: name, Code: code, Stderr: f.Stderr[key]}
	}
	return out, nil
}

// Pipe records "from | to" in Calls. The from command's fixture (in
// Commands) is what it writes to stderr, line by line, to progress; Exit
// for either command fails the pipe.
func (f *Fake) Pipe(ctx context.Context, from, to []string, progress func(string)) error {
	for _, c := range [][]string{from, to} {
		if err := Allowed(c[0], c[1:]); err != nil {
			if f.ReadOnly || AllowedWrite(c[0], c[1:]) != nil {
				return err
			}
		}
	}
	fk, tk := strings.Join(from, " "), strings.Join(to, " ")
	f.record(fk + " | " + tk)
	if file := f.Commands[fk]; file != "" && progress != nil {
		if b, err := os.ReadFile(filepath.Join(f.Dir, file)); err == nil {
			for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
				progress(l)
			}
		}
	}
	for _, k := range []string{tk, fk} {
		if code := f.Exit[k]; code != 0 {
			return &ExitError{Cmd: k, Code: code, Stderr: f.Stderr[k]}
		}
	}
	return nil
}

func (f *Fake) ReadFile(path string) ([]byte, error) {
	f.mu.Lock()
	if err := f.ReadErr[path]; err != nil {
		f.mu.Unlock()
		return nil, err
	}
	w, written := f.Written[path]
	f.mu.Unlock()
	if written {
		return []byte(w), nil
	}
	file, ok := f.Files[path]
	if !ok {
		return nil, fmt.Errorf("fake: %s: %w", path, os.ErrNotExist)
	}
	return os.ReadFile(filepath.Join(f.Dir, file))
}

func (f *Fake) ReadTail(path string, n int) ([]byte, error) {
	b, err := f.ReadFile(path)
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return b, err
}

func (f *Fake) ReadHead(path string, n int) ([]byte, error) {
	b, err := f.ReadFile(path)
	if len(b) > n {
		b = b[:n]
	}
	return b, err
}

func (f *Fake) WriteSys(p, v string) error {
	if f.ReadOnly {
		return &ErrNotAllowed{Cmd: "write " + p + " (read-only mode)"}
	}
	if err := AllowedSys(p, v); err != nil {
		return err
	}
	f.record("sys " + p + "=" + v)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Written == nil {
		f.Written = map[string]string{}
	}
	f.Written[p] = v
	return nil
}

func (f *Fake) ModTime(path string) (time.Time, error) {
	f.record("modtime " + path)
	if t, ok := f.ModTimes[path]; ok {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("fake: %s: %w", path, os.ErrNotExist)
}

func (f *Fake) Glob(pattern string) ([]string, error) { return f.Globs[pattern], nil }

func (f *Fake) WriteFile(path string, data []byte) error {
	if f.ReadOnly {
		return &ErrNotAllowed{Cmd: "write " + path + " (read-only mode)"}
	}
	if err := AllowedFile(path); err != nil {
		return err
	}
	f.record("write " + path)
	if err := f.WriteErr[path]; err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if IsKeyFile(path) {
		_, written := f.Written[path]
		if _, served := f.Files[path]; written || served {
			return keyExists(path)
		}
	}
	if f.Written == nil {
		f.Written = map[string]string{}
	}
	f.Written[path] = string(data)
	return nil
}

// Stream answers like Run (the fixture goes to stdout) and records stdin
// in Stdin.
func (f *Fake) Stream(ctx context.Context, stdin io.Reader, stdout io.Writer, name string, args ...string) error {
	var in []byte
	if stdin != nil {
		in, _ = io.ReadAll(stdin)
	}
	out, err := f.RunInput(ctx, in, name, args...)
	stdout.Write(out) //nolint:errcheck
	return err
}

// PrepareStage, MoveRestored and RemoveStage record restores: Staged,
// Moved (from → where it went) and Unstaged. Taken names a folder's
// entries, for RestoredName.
func (f *Fake) PrepareStage(stage string) error {
	if !IsRestoreStage(stage) {
		return &ErrNotAllowed{Cmd: "make " + stage}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.StageErr != nil {
		return f.StageErr
	}
	f.Staged = append(f.Staged, stage)
	return nil
}

func (f *Fake) MoveRestored(from, dir string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Moved == nil {
		f.Moved = map[string]string{}
	}
	if err := f.MoveErr[from]; err != nil {
		return "", err
	}
	name := RestoredName(path.Base(from), func(n string) bool { return f.Taken[path.Join(dir, n)] })
	to := path.Join(dir, name)
	f.Moved[from] = to
	if f.Taken == nil {
		f.Taken = map[string]bool{}
	}
	f.Taken[to] = true
	return to, nil
}

func (f *Fake) RemoveStage(stage string) error {
	if !IsRestoreStage(stage) {
		return &ErrNotAllowed{Cmd: "remove " + stage}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.UnstageErr != nil {
		return f.UnstageErr
	}
	f.Unstaged = append(f.Unstaged, stage)
	return nil
}

// StageSettings records the settings backup's own files in StagedFiles.
func (f *Fake) StageSettings(_ context.Context, files map[string][]byte, samba bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.StageErr != nil {
		return f.StageErr
	}
	f.StagedFiles = map[string]string{}
	for n, b := range files {
		if !StageFile(n) {
			return &ErrNotAllowed{Cmd: "write " + n}
		}
		f.StagedFiles[n] = string(b)
	}
	if samba {
		f.StagedFiles["smbpasswd"] = "samba"
	}
	return nil
}

// ResticTwo is RunEnv for a command on two repositories: the source is in
// EnvFiles, as its secrets' name and where it is.
func (f *Fake) ResticTwo(ctx context.Context, from ResticFrom, out io.Writer, args ...string) error {
	f.mu.Lock()
	if f.EnvFiles == nil {
		f.EnvFiles = map[string]string{}
	}
	f.EnvFiles["restic "+strings.Join(args, " ")] = from.Name + " " + from.Repo
	f.mu.Unlock()
	b, err := f.RunInput(ctx, nil, "restic", args...)
	out.Write(b) //nolint:errcheck
	return err
}

// WriteTestInclude records the list like a written file.
func (f *Fake) WriteTestInclude(stage string, data []byte) error {
	if !IsRestoreStage(stage) {
		return &ErrNotAllowed{Cmd: "write into " + stage}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Written == nil {
		f.Written = map[string]string{}
	}
	f.Written[TestInclude(stage)] = string(data)
	return nil
}

// StreamEnv is RunEnv streamed.
func (f *Fake) StreamEnv(ctx context.Context, envFile string, stdout io.Writer, name string, args ...string) error {
	out, err := f.RunEnv(ctx, envFile, name, args...)
	stdout.Write(out) //nolint:errcheck
	return err
}

func (f *Fake) WriteNewFile(p string, data []byte) error {
	if _, err := f.ReadFile(p); !errors.Is(err, os.ErrNotExist) {
		return os.ErrExist
	}
	return f.WriteFile(p, data)
}
func (f *Fake) ReplaceFile(p string, data, before []byte) error {
	if err := checkOriginal(f, p, before); err != nil {
		return err
	}
	return f.WriteFile(p, data)
}

// RestoreStackFile records the file (StackRestorer).
func (f *Fake) RestoreStackFile(p string, data []byte) error {
	if f.ReadOnly {
		return &ErrNotAllowed{Cmd: "write " + p}
	}
	if err := f.WriteErr[p]; err != nil {
		return err
	}
	if f.StackFiles == nil {
		f.StackFiles = map[string]string{}
	}
	f.StackFiles[p] = string(data)
	return nil
}
