package docker

// Editing a managed stack's compose file (Phase 10, owner 2026-12-12;
// design DockerComposeEdit.dc.html): checked with docker compose config
// (the stack's .env included), the change and its storage reviewed, the
// version before kept (the last 10), then saved, with or without a
// redeploy. A file that changed on disk since it was opened is never
// saved over.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/steps"
	"packrat/internal/sys"
)

// BackupDir is where the versions before an edit are kept.
const BackupDir = "/etc/packrat/backup"

// keepVersions: how many earlier versions of each stack's file are kept.
const keepVersions = 10

// ComposeHash is the hash an edit starts from (Stack.ComposeHash): the
// first compose file's content.
func ComposeHash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

func backupPrefix(stack, file string) string {
	return BackupDir + "/stack-" + stack + "-" + path.Base(file) + "."
}

func (m *Manager) planEdit(ctx context.Context, q Request, pl *Plan, rec config.Stacks) error {
	i := slices.IndexFunc(rec.Stacks, func(s config.Stack) bool { return s.Name == q.Name })
	if i < 0 {
		return inputErr("Packrat doesn't manage %s yet: adopt it first (pkr stack adopt %s)", q.Name, q.Name)
	}
	r := rec.Stacks[i]
	if len(r.Files) == 0 {
		return inputErr("%s has no compose file on record", q.Name)
	}
	file := r.Files[0]
	if !sys.StackFile(file) {
		return inputErr("%s isn't a compose file Packrat can write (%s): it edits compose.yaml, compose.yml, docker-compose.yaml or docker-compose.yml in a folder on a pool", file, q.Name)
	}
	cur, err := m.Host.ReadFile(file)
	if err != nil {
		return fmt.Errorf("reading %s: %w", file, err)
	}
	if q.Base != "" && q.Base != ComposeHash(cur) {
		return inputErr("%s changed on disk since you opened it (another tool, or someone over SSH): Packrat won't save over it. Copy your changes, then open the new version", path.Base(file))
	}
	compose := strings.ReplaceAll(q.Compose, "\r\n", "\n")
	if strings.TrimSpace(compose) == "" || len(compose) > 256<<10 {
		return inputErr("give the compose file (up to 256 KB)")
	}
	if !strings.HasSuffix(compose, "\n") {
		compose += "\n"
	}
	if compose == string(cur) {
		return inputErr("nothing to change: the file is the same")
	}
	dir := path.Dir(file)
	// the check: the new text on stdin, in the stack's folder, so compose
	// reads the stack's own .env (and other files it names) as it will
	args := []string{"compose", "-p", q.Name, "--project-directory", dir, "-f", "-"}
	for _, override := range r.Files[1:] {
		args = append(args, "-f", override)
	}
	args = append(args, "config", "--format", "json")
	out, err := m.Host.RunInput(ctx, []byte(compose), "docker", args...)
	if err != nil {
		msg := strings.TrimSpace(err.Error())
		if ee, ok := err.(*sys.ExitError); ok && strings.TrimSpace(ee.Stderr) != "" {
			msg = strings.TrimSpace(ee.Stderr)
		}
		return inputErr("the compose file doesn't check out (docker compose config): %s", msg)
	}
	var cfg composeConfig
	if err := json.Unmarshal(out, &cfg); err != nil {
		return inputErr("reading docker compose config: %v", err)
	}
	pl.Check = m.placed(ctx, q.Name, &cfg, pl)
	pl.Diff = steps.Diff(string(cur), compose)
	// the version before, then the new file (then, maybe, up -d)
	if err := m.keepVersion(pl, q.Name, file, cur); err != nil {
		return err
	}
	pl.sops = append(pl.sops, stackOp{file: file, before: cur, data: compose, shown: "~ " + file + "   (as reviewed)"})
	m.upAfter(pl, r, q.Redeploy, m.leftovers(ctx, pl, r, "Redeploying", func() ([]string, error) {
		return serviceNames(m.Host.RunInput(ctx, []byte(compose), "docker", allProfiles(args)...))
	}))
	pl.Pkr = "pkr stack edit " + q.Name + " --file " + path.Base(file)
	if q.Redeploy {
		pl.Pkr += " --redeploy"
	}
	// the revision covers the new text and the file it replaces and the effective
	// configuration (including overrides and .env), excluding the
	// backup's time stamp
	h := sha256.Sum256([]byte(compose + "\x00" + string(cur) + "\x00" + string(out) + fmt.Sprint(q.Redeploy)))
	pl.content = hex.EncodeToString(h[:])
	return nil
}

// placed says where the storage of a checked configuration lives, with its
// warnings on the plan.
func (m *Manager) placed(ctx context.Context, name string, cfg *composeConfig, pl *Plan) *Check {
	where := m.locator(ctx, "")
	st := &Stack{Name: name}
	placeConfig(cfg, st, func(p string) (string, bool) {
		if p == "/var/run/docker.sock" || p == "/run/docker.sock" {
			return "Docker socket: root on this NAS", false
		}
		if where == nil {
			return "", false
		}
		return where(p)
	})
	pl.Warnings = append(pl.Warnings, st.Warnings...)
	return &Check{Mounts: st.Mounts, Devices: st.Devices, Services: []CheckService{}}
}

// keepVersion copies the file an edit replaces to BackupDir and lets the
// oldest copy go once there are keepVersions.
// A version is never written over: one named after this second, or a later
// one (the clock went back), puts this one a second after it (#437).
func (m *Manager) keepVersion(pl *Plan, stack, file string, cur []byte) error {
	const stamp = "20060102-150405"
	prefix := backupPrefix(stack, file)
	old, err := m.Host.Glob(prefix + "*")
	if err != nil {
		return fmt.Errorf("listing the kept versions of %s: %w", file, err)
	}
	slices.Sort(old)
	at := m.now().UTC().Truncate(time.Second)
	for _, o := range old {
		if t, err := time.Parse(stamp, strings.TrimPrefix(o, prefix)); err == nil && !t.Before(at) {
			at = t.Add(time.Second)
		}
	}
	bk := prefix + at.Format(stamp)
	// (shown without its time stamp: the revision must match at apply)
	pl.sops = append(pl.sops, stackOp{file: bk, data: string(cur), shown: "~ " + prefix + "<time>   (the version before)"})
	if len(old) >= keepVersions {
		for _, o := range old[:len(old)-keepVersions+1] {
			pl.sops = append(pl.sops, stackOp{cmd: []string{"rm", "-f", o}, shown: "rm -f " + o + "   (keeps the last 10)"})
		}
	}
	pl.Notes = append(pl.Notes, "The version before is kept as "+bk+" (the last 10 are kept).")
	return nil
}

// allProfiles is a compose check (… config --format json) with every
// profile on.
func allProfiles(check []string) []string {
	n := len(check) - 3
	return slices.Concat(check[:n], []string{"--profile", "*"}, check[n:])
}

// upAfter ends an edit: docker compose up -d when asked, and the plan's
// commands as shown.
func (m *Manager) upAfter(pl *Plan, r config.Stack, redeploy, orphans bool) {
	if redeploy {
		s := Stack{Name: r.Name, Files: r.Files}
		up := append([]string{"docker"}, s.args("up", "-d")...)
		if orphans {
			up = append(up, removeOrphans)
		}
		pl.sops = append(pl.sops, stackOp{cmd: up})
		pl.Notes = append(pl.Notes, "docker compose up -d recreates only the containers whose settings changed. Data in volumes and bind mounts stays.")
	} else {
		pl.Notes = append(pl.Notes, "Saved only: the containers keep running as they are until docker compose up -d runs (Save and redeploy, or Redeploy later). A restart isn't enough.")
	}
	for _, o := range pl.sops {
		if o.shown != "" {
			pl.Commands = append(pl.Commands, o.shown)
		} else {
			pl.Commands = append(pl.Commands, strings.Join(o.cmd, " "))
		}
	}
}
