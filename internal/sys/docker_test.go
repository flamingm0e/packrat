package sys

import (
	"strings"
	"testing"
)

func TestDockerShapes(t *testing.T) {
	f := "-p dozzle -f /NASPool/apps/dockge/stacks/dozzle/compose.yaml"
	read := []string{"version --format json", "compose ls --all --format json", "ps -a --no-trunc --format json",
		"image inspect sha256:" + strings.Repeat("a", 64) + " sha256:" + strings.Repeat("b", 64),
		"compose " + f + " config --format json", "compose " + f + " --profile * config --format json", "compose " + f + " logs --no-color --no-log-prefix --timestamps --tail 200 dozzle",
		"compose " + f + " --profile * logs --no-color --timestamps --tail 100"}
	for _, c := range read {
		if err := Allowed("docker", strings.Fields(c)); err != nil {
			t.Errorf("%s: %v", c, err)
		}
	}
	for _, c := range []string{"up -d", "up -d --force-recreate", "stop", "restart", "pull"} {
		a := strings.Fields("compose " + f + " " + c)
		if AllowedWrite("docker", a) != nil || Allowed("docker", a) == nil {
			t.Errorf("%s: a write, allowed only in managing mode", c)
		}
	}
	bad := []string{
		"image inspect", "image inspect -f nginx", "image inspect nginx redis", "tag nginx evil", "tag sha256:" + strings.Repeat("a", 64) + " -x", "image inspect --format x sha256:" + strings.Repeat("a", 64),
		"run --privileged -v /:/host busybox", "exec -it x sh", "rm -f x", "system prune -af", "compose " + f + " down -v",
		"compose -p Bad -f /x/compose.yaml up -d", "compose -p ok -f compose.yaml up -d", "compose -p ok -f /x/../etc/compose.yaml up -d",
		"compose -p ok -f /etc/compose.yaml up -d", "compose -p ok -f /x/compose.yaml.sh up -d", "compose -p ok up -d",
		"compose " + f + " up -d --build", "compose " + f + " logs --tail 99999 dozzle", "compose " + f + " logs --no-color --no-log-prefix --timestamps --tail 10 a;b",
		"compose " + f + " --profile * logs --no-color --timestamps --tail 9999", "compose " + f + " --profile * logs --no-color --timestamps --follow 10",
	}
	for _, c := range bad {
		a := strings.Fields(c)
		if Allowed("docker", a) == nil || AllowedWrite("docker", a) == nil {
			t.Errorf("%s should be refused", c)
		}
	}
}
