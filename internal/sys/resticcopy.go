package sys

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Second copies and test restores (Phase 24 part 1). restic copy opens two
// repositories at once, and reads one set of keys from its environment. So
// the source's part is put together here, from the two repositories' own
// files in SecretsDir, and only ever in the environment: never on a command
// line, and never in a third file.

// CopyRunCmd is what a copy job's unit runs.
func CopyRunCmd(name, rev string, prune bool) []string {
	c := []string{path.Join(SelfDir(), "packratd"), "-copy-restic", name, "-rev", rev}
	if prune {
		c = append(c, "-prune")
	}
	return c
}

// TestRunCmd is what a test restore's unit runs. stage is its scratch
// folder, which the job makes and removes.
func TestRunCmd(plan, rev, stage string) []string {
	return []string{path.Join(SelfDir(), "packratd"), "-test-restore", plan, "-rev", rev, "-stage", stage}
}

func resticRunCommand(inner []string) bool {
	if len(inner) < 5 || SelfDir() == "" || inner[0] != path.Join(SelfDir(), "packratd") || !SyncName(inner[2]) || inner[3] != "-rev" || !replRev.MatchString(inner[4]) {
		return false
	}
	switch inner[1] {
	case "-copy-restic":
		return len(inner) == 5 || (len(inner) == 6 && inner[5] == "-prune")
	case "-test-restore":
		return len(inner) == 7 && inner[5] == "-stage" && IsRestoreStage(inner[6])
	}
	return false
}

// resticCopyWrite checks what those two run, after the common start:
//
//	init --copy-chunker-params --from-password-file <secret>
//	copy --from-password-file <secret> <snapshot>…
//	forget <snapshot>…   (whole IDs, of snapshots that are copies)
//
// The source repository is in the environment (ResticFrom).
func resticCopyWrite(rest []string) bool {
	ids := func(l []string) bool {
		return len(l) > 0 && len(l) <= MaxResticIDs && !slices.ContainsFunc(l, func(s string) bool { return !lockID.MatchString(s) })
	}
	switch {
	case len(rest) == 4 && rest[0] == "init" && rest[1] == "--copy-chunker-params" && rest[2] == "--from-password-file":
		return resticPassword(rest[3])
	case len(rest) > 3 && rest[0] == "copy" && rest[1] == "--from-password-file":
		return resticPassword(rest[2]) && ids(rest[3:])
	case len(rest) > 1 && rest[0] == "forget":
		return ids(rest[1:])
	}
	return false
}

// MaxResticIDs is how many snapshots one copy or forget names.
const MaxResticIDs = 200

func resticPassword(p string) bool {
	n, ok := strings.CutPrefix(p, SecretsDir+"/restic-")
	n, ok2 := strings.CutSuffix(n, ".password")
	return ok && ok2 && SyncName(n)
}

// ResticFrom is the repository a copy reads: its name (its secrets') and
// where it is, as restic -r takes it.
type ResticFrom struct{ Name, Repo string }

// fromRemote is the rclone remote a source is reached through when both
// repositories need keys of the same kind. It's only in the environment.
const fromRemote = "packratfrom"

// NeedsRclone reports whether copying between these takes rclone although
// neither is on an rclone remote: restic reads one set of S3 (or B2) keys.
func NeedsRclone(from, to string) bool {
	for _, k := range []string{"s3:", "b2:"} {
		if strings.HasPrefix(from, k) && strings.HasPrefix(to, k) {
			return true
		}
	}
	return false
}

var awsHost = regexp.MustCompile(`^s3[.-]([a-z0-9-]+)\.amazonaws\.com$`)

// copyEnv is the environment of a command on two repositories: to's, and
// from's in the form --from-… takes.
func copyEnv(from ResticFrom, to string, fromVars, toVars map[string]string) (map[string]string, error) {
	if !ResticRepo(from.Repo) || !ResticRepo(to) {
		return nil, &ErrNotAllowed{Cmd: "copy from " + from.Repo + " to " + to}
	}
	env := map[string]string{"RESTIC_FROM_REPOSITORY": from.Repo, "RESTIC_PROGRESS_FPS": "0.2"}
	for k, v := range toVars {
		env[k] = v
	}
	need := func(keys ...string) error {
		for _, k := range keys {
			if fromVars[k] == "" {
				return fmt.Errorf("%s has no %s saved: edit the repository and give its keys", from.Name, k)
			}
		}
		return nil
	}
	kind, _, _ := strings.Cut(from.Repo, ":")
	switch {
	case strings.HasPrefix(from.Repo, "/"):
	case kind == "rclone":
		env["RCLONE_CONFIG"] = RcloneConfig
	case kind == "rest":
		if c := fromVars["RESTIC_CACERT"]; c != "" {
			if have := env["RESTIC_CACERT"]; have != "" {
				c = have + "," + c
			}
			env["RESTIC_CACERT"] = c
		}
		if user := fromVars["RESTIC_REST_USERNAME"]; user != "" {
			u, err := url.Parse(strings.TrimPrefix(from.Repo, "rest:"))
			if err != nil {
				return nil, err
			}
			u.User = url.UserPassword(user, fromVars["RESTIC_REST_PASSWORD"])
			env["RESTIC_FROM_REPOSITORY"] = "rest:" + u.String()
		}
	case !NeedsRclone(from.Repo, to):
		for k, v := range fromVars {
			if strings.HasPrefix(k, "AWS_") || strings.HasPrefix(k, "B2_") {
				env[k] = v
			}
		}
	case kind == "s3":
		if err := need("AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"); err != nil {
			return nil, err
		}
		u, err := url.Parse(strings.TrimPrefix(from.Repo, "s3:"))
		if err != nil {
			return nil, err
		}
		set := func(k, v string) { env["RCLONE_CONFIG_"+strings.ToUpper(fromRemote)+"_"+k] = v }
		set("TYPE", "s3")
		set("PROVIDER", "Other")
		set("ENDPOINT", u.Scheme+"://"+u.Host)
		set("ACCESS_KEY_ID", fromVars["AWS_ACCESS_KEY_ID"])
		set("SECRET_ACCESS_KEY", fromVars["AWS_SECRET_ACCESS_KEY"])
		region := fromVars["AWS_DEFAULT_REGION"]
		if m := awsHost.FindStringSubmatch(u.Hostname()); m != nil {
			set("PROVIDER", "AWS")
			if region == "" {
				region = m[1]
			}
		}
		if region != "" {
			set("REGION", region)
		}
		env["RESTIC_FROM_REPOSITORY"] = "rclone:" + fromRemote + ":" + strings.Trim(u.Path, "/")
		env["RCLONE_CONFIG"] = RcloneConfig
	case kind == "b2":
		if err := need("B2_ACCOUNT_ID", "B2_ACCOUNT_KEY"); err != nil {
			return nil, err
		}
		set := func(k, v string) { env["RCLONE_CONFIG_"+strings.ToUpper(fromRemote)+"_"+k] = v }
		set("TYPE", "b2")
		set("ACCOUNT", fromVars["B2_ACCOUNT_ID"])
		set("KEY", fromVars["B2_ACCOUNT_KEY"])
		bucket, prefix, _ := strings.Cut(strings.TrimPrefix(from.Repo, "b2:"), ":")
		env["RESTIC_FROM_REPOSITORY"] = "rclone:" + fromRemote + ":" + strings.Trim(bucket+"/"+prefix, "/")
		env["RCLONE_CONFIG"] = RcloneConfig
	}
	return env, nil
}

// envOf reads a repository's saved variables (none for a folder).
func envOf(name, repo string) (map[string]string, error) {
	m := map[string]string{}
	if strings.HasPrefix(repo, "/") {
		return m, nil
	}
	l, err := readEnvFile(ResticEnvPath(name))
	if err != nil {
		return nil, err
	}
	for _, x := range l {
		k, v, _ := strings.Cut(x, "=")
		m[k] = v
	}
	return m, nil
}

// ResticTwo runs a restic command on two repositories (init or copy, as
// resticCopyWrite takes them): args, which start with the target's, and the
// source in the environment. Its output goes to out as it comes.
func (h Host) ResticTwo(ctx context.Context, from ResticFrom, out io.Writer, args ...string) error {
	name, rest, ok := resticCommon(args)
	if !ok || !SyncName(from.Name) || !resticCopyWrite(rest) || !slices.Contains(rest, ResticPasswordFile(from.Name)) {
		return &ErrNotAllowed{Cmd: "restic " + strings.Join(args, " ")}
	}
	fv, err := envOf(from.Name, from.Repo)
	if err != nil {
		return err
	}
	tv, err := envOf(name, args[1])
	if err != nil {
		return err
	}
	env, err := copyEnv(from, args[1], fv, tv)
	if err != nil {
		return err
	}
	l := make([]string, 0, len(env))
	for k, v := range env {
		l = append(l, k+"="+v)
	}
	err = h.stream(ctx, l, nil, out, "restic", args)
	var ee *ExitError
	if pw := fv["RESTIC_REST_PASSWORD"]; pw != "" && errors.As(err, &ee) {
		// restic leaves the login out of its messages; make sure
		ee.Stderr = strings.NewReplacer(env["RESTIC_FROM_REPOSITORY"], from.Repo, pw, "***").Replace(ee.Stderr)
	}
	return err
}

// TestInclude is the file in a scratch folder that lists what a test
// restore restores (restic restore --include-file).
func TestInclude(stage string) string { return path.Join(stage, ".packrat-include") }

// WriteTestInclude writes that file. The folder is the job's own, made by
// PrepareStage; the file must be new.
func (h Host) WriteTestInclude(stage string, data []byte) error {
	if h.ReadOnly == nil || h.ReadOnly() {
		return &ErrNotAllowed{Cmd: "write in read-only mode"}
	}
	if !IsRestoreStage(stage) {
		return &ErrNotAllowed{Cmd: "write into " + stage}
	}
	if fi, err := os.Lstat(stage); err != nil {
		return err
	} else if !fi.IsDir() {
		return fmt.Errorf("%s isn't a folder", stage)
	}
	f, err := os.OpenFile(TestInclude(stage), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%s is already there", TestInclude(stage))
		}
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

// resticTestRestore: restore <id> --json --target <scratch folder>
// --exclude-xattr security.selinux --include-file <its list> --verify
func resticTestRestore(rest []string) bool {
	return len(rest) == 10 && rest[0] == "restore" && ResticSnapshotID(rest[1]) && rest[2] == "--json" && rest[3] == "--target" && IsRestoreStage(rest[4]) &&
		rest[5] == "--exclude-xattr" && rest[6] == "security.selinux" && rest[7] == "--include-file" && rest[8] == TestInclude(rest[4]) && rest[9] == "--verify"
}
