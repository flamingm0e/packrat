package sys

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Docker commands (owner decision 2026-12-05: the docker CLI, stacks
// adopted in place). Reads list the engine, stacks, containers, stats,
// a stack's effective config and its logs; writes only start, stop,
// restart or pull one Compose project, named by -p and its own files.

var composeProject = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
var composeService = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)

// ComposeProject is a Compose project name as Docker allows it.
func ComposeProject(s string) bool { return composeProject.MatchString(s) }

// ComposeFile is an absolute, clean path to a .yml or .yaml file outside
// the system folders.
func ComposeFile(p string) bool {
	if !strings.HasPrefix(p, "/") || p != path.Clean(p) || strings.ContainsAny(p, "\n\x00") {
		return false
	}
	for _, sys := range []string{"/etc/", "/proc/", "/sys/", "/dev/", "/boot/", "/root/.ssh/"} {
		if strings.HasPrefix(p, sys) {
			return false
		}
	}
	return strings.HasSuffix(p, ".yml") || strings.HasSuffix(p, ".yaml")
}

// composeArgs checks "compose -p NAME -f FILE [-f FILE]…" and returns
// what follows.
func composeArgs(args []string) ([]string, bool) {
	if len(args) < 5 || args[0] != "compose" || args[1] != "-p" || !ComposeProject(args[2]) {
		return nil, false
	}
	i := 3
	for i+1 < len(args) && args[i] == "-f" {
		if !ComposeFile(args[i+1]) {
			return nil, false
		}
		i += 2
	}
	if i == 3 {
		return nil, false
	}
	return args[i:], true
}

// StackPort is a TCP port a stack may open: 1024–65535, as N/tcp.
func StackPort(v string) bool {
	n, ok := strings.CutSuffix(v, "/tcp")
	p, err := strconv.Atoi(n)
	return ok && err == nil && p >= 1024 && p <= 65535 && strconv.Itoa(p) == n
}

// StackFile is a new stack's compose.yaml or .env, in a folder outside
// the system folders (New stack, #128; the plan keeps it on a pool).
func StackFile(p string) bool {
	b := path.Base(p)
	// (the other compose names: editing an adopted stack's file, Phase 10)
	return slices.Contains([]string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml",
		"compose.override.yaml", "compose.override.yml", "docker-compose.override.yaml", "docker-compose.override.yml", ".env"}, b) && ShareDir(path.Dir(p)) && p == path.Clean(p)
}

var stackBackup = regexp.MustCompile(`^/etc/packrat/backup/stack-[a-z0-9][a-z0-9_-]*-((compose|docker-compose)\.ya?ml|\.env)\.[0-9]{8}-[0-9]{6}$`)

// stackEnvBackup: a kept version of a stack's .env, which has passwords.
func stackEnvBackup(p string) bool {
	return stackBackup.MatchString(p) && strings.Contains(p, "-.env.")
}

// StackBackupRemove: rm -f of an edited stack's oldest kept version.
func StackBackupRemove(args []string) bool {
	return len(args) == 2 && args[0] == "-f" && stackBackup.MatchString(args[1])
}

// StackCheckEnv holds a new stack's .env while its compose file is
// checked (#134), so the check resolves the same variables the started
// stack will. Root only; emptied after each check.
const StackCheckEnv = "/run/packrat/stack-check.env"

// composeCheck: compose -p NAME --project-directory DIR [--env-file
// StackCheckEnv] -f - [--profile *] config --format json: New stack's check, the file
// on stdin; writes nothing.
func composeCheck(args []string) bool {
	if len(args) == 12 && args[5] == "--env-file" && args[6] == StackCheckEnv {
		args = append(slices.Clone(args[:5]), args[7:]...)
	}
	if len(args) < 10 {
		return false
	}
	rest := args[7:]
	for len(rest) >= 2 && rest[0] == "-f" {
		if !ComposeFile(rest[1]) {
			return false
		}
		rest = rest[2:]
	}
	return args[0] == "compose" && args[1] == "-p" && ComposeProject(args[2]) &&
		args[3] == "--project-directory" && ShareDir(args[4]) && args[5] == "-f" && args[6] == "-" &&
		(slices.Equal(rest, []string{"config", "--format", "json"}) || slices.Equal(rest, []string{"--profile", "*", "config", "--format", "json"}))
}

func dockerRead(args []string) bool {
	if dockerResourceRead(args) {
		return true
	}
	if composeCheck(args) {
		return true
	}
	switch strings.Join(args, " ") {
	case "version --format json", "info --format {{json .}}", "compose ls --all --format json",
		"ps -a --no-trunc --format json", "stats --no-stream --no-trunc --format json", "compose version --short":
		return true
	}
	rest, ok := composeArgs(args)
	if !ok {
		return false
	}
	if slices.Equal(rest, []string{"config", "--format", "json"}) || slices.Equal(rest, []string{"--profile", "*", "config", "--format", "json"}) {
		return true
	}
	// logs --no-color --no-log-prefix --timestamps --tail N SERVICE
	if len(rest) == 7 && slices.Equal(rest[:5], []string{"logs", "--no-color", "--no-log-prefix", "--timestamps", "--tail"}) {
		n, err := strconv.Atoi(rest[5])
		return err == nil && n > 0 && n <= 5000 && composeService.MatchString(rest[6])
	}
	// a whole stack's: --profile * logs --no-color --timestamps --tail N
	if len(rest) == 7 && slices.Equal(rest[:6], []string{"--profile", "*", "logs", "--no-color", "--timestamps", "--tail"}) {
		n, err := strconv.Atoi(rest[6])
		return err == nil && n > 0 && n <= 5000
	}
	return false
}

var (
	dockerHexID  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	dockerImgID  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	dockerRef    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,300}$`) // an image by name, never a digest
	dockerVolume = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,254}$`)
)

func allMatch(re *regexp.Regexp, a []string) bool {
	if len(a) == 0 || len(a) > 500 {
		return false
	}
	for _, s := range a {
		if !re.MatchString(s) {
			return false
		}
	}
	return true
}

// dockerResourceRead: images, volumes and networks (Phase 10).
func dockerResourceRead(args []string) bool {
	if len(args) == 3 && args[0] == "volume" && args[1] == "inspect" {
		return dockerVolume.MatchString(args[2])
	}
	if len(args) > 2 && args[0] == "image" && args[1] == "inspect" {
		return allMatch(dockerImgID, args[2:]) || len(args) == 3 && dockerRef.MatchString(args[2])
	}
	switch strings.Join(args, " ") {
	case "system df -v --format json", "network ls --no-trunc --format json":
		return true
	}
	return len(args) > 2 && ((args[0] == "container" || args[0] == "network") && args[1] == "inspect" && allMatch(dockerHexID, args[2:]))
}

// dockerResourceWrite: removing what nothing uses (the plan checks that):
// images and networks by full ID, a volume by name, the build cache.
func dockerResourceWrite(args []string) bool {
	if strings.Join(args, " ") == "builder prune -f" {
		return true
	}
	if len(args) < 3 || args[1] != "rm" {
		return false
	}
	switch args[0] {
	case "image":
		return allMatch(dockerImgID, args[2:])
	case "network":
		return allMatch(dockerHexID, args[2:])
	case "volume":
		return len(args) == 3 && dockerVolume.MatchString(args[2])
	}
	return false
}

// DockerTag: tag sha256:… NAME, pointing a tag at an image that is here
// (going back to the images from before an update, Phase 17).
func DockerTag(args []string) bool {
	return len(args) == 3 && args[0] == "tag" && dockerImgID.MatchString(args[1]) && dockerRef.MatchString(args[2])
}

// stackPause: compose stop, and start with the services that ran.
func stackPause(args []string) bool {
	rest, ok := composeArgs(args)
	if !ok || len(rest) == 0 {
		return false
	}
	if rest[0] == "stop" {
		return len(rest) == 1
	}
	return rest[0] == "start" && allMatch(composeService, rest[1:])
}

func dockerWrite(args []string) bool {
	if dockerResourceWrite(args) {
		return true
	}
	if DockerTag(args) {
		return true
	}
	rest, ok := composeArgs(args)
	if !ok {
		return false
	}
	switch strings.Join(rest, " ") {
	case "up -d", "up -d --force-recreate", "up -d --remove-orphans", "up -d --force-recreate --remove-orphans", "stop", "restart", "pull",
		"--profile * stop", "--profile * down", "--profile * down --remove-orphans":
		return true
	}
	return false
}
