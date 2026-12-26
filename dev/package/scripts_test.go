// Package pkgscripts tests the package's install and removal scripts
// with fake systemctl, firewall-cmd and ufw: nothing on the host changes.
package pkgscripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeFirewalld keeps firewalld's 8484/tcp rules as files in dir:
// <zone>.permanent and <zone>.runtime hold "8484/tcp" when open.
const fakeFirewalld = `#!/bin/sh
d=$FAKE_FW
zone=$(cat "$d/default")
copy=runtime
op=""
for a in "$@"; do
  case "$a" in
    --get-default-zone) echo "$zone"; exit 0 ;;
    --permanent) copy=permanent ;;
    --zone=*) zone=${a#--zone=} ;;
    --query-port=*|--add-port=*|--remove-port=*) op=${a%%=*} ;;
    -q) ;;
    *) exit 2 ;;
  esac
done
[ -n "$op" ] || exit 2
f="$d/$zone.$copy"
echo "firewall-cmd $*" >>"$d/calls"
case "$op" in
  --query-port) grep -qx 8484/tcp "$f" 2>/dev/null ;;
  --add-port) echo 8484/tcp >"$f" ;;
  --remove-port) rm -f "$f" ;;
esac
`

const fakeSystemctl = `#!/bin/sh
case "$*" in
  "is-active -q firewalld") [ -e "$FAKE_FW/running" ] ;;
  *) exit 0 ;;
esac
`

type rig struct {
	t           *testing.T
	fw, state   string
	env         []string
	scriptsHere string
}

func setup(t *testing.T) *rig {
	t.Helper()
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		t.Skip("the scripts act only where systemd runs")
	}
	bin, fw, state := t.TempDir(), t.TempDir(), t.TempDir()
	for name, body := range map[string]string{"firewall-cmd": fakeFirewalld, "systemctl": fakeSystemctl,
		"systemd-sysusers": "#!/bin/sh\n", "getent": "#!/bin/sh\n", "groupadd": "#!/bin/sh\n", "hostname": "#!/bin/sh\necho nas\n"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// no ufw on PATH: firewalld is the firewall
	os.WriteFile(filepath.Join(fw, "default"), []byte("public\n"), 0o644) //nolint:errcheck
	os.WriteFile(filepath.Join(fw, "running"), nil, 0o644)                //nolint:errcheck
	return &rig{t: t, fw: fw, state: state, scriptsHere: "scripts",
		env: []string{"PATH=" + bin + ":/usr/bin:/bin", "FAKE_FW=" + fw, "PACKRAT_STATE_DIR=" + state}}
}

func (r *rig) run(script string, args ...string) {
	r.t.Helper()
	cmd := exec.Command("/bin/sh", append([]string{filepath.Join(r.scriptsHere, script)}, args...)...)
	cmd.Env = r.env
	if out, err := cmd.CombinedOutput(); err != nil {
		r.t.Fatalf("%s %v: %v\n%s", script, args, err, out)
	}
}

func (r *rig) open(zone, copy string) bool {
	_, err := os.Stat(filepath.Join(r.fw, zone+"."+copy))
	return err == nil
}

func (r *rig) set(zone, copy string) {
	os.WriteFile(filepath.Join(r.fw, zone+"."+copy), []byte("8484/tcp\n"), 0o644) //nolint:errcheck
}

// The install opens 8484/tcp where it's missing, and removal closes just
// that, in the zone the install used.
func TestFirewalldPortOwnedByPackage(t *testing.T) {
	r := setup(t)
	r.run("postinstall.sh", "1")
	if !r.open("public", "permanent") || !r.open("public", "runtime") {
		t.Fatal("install didn't open 8484/tcp")
	}
	// the default zone changes before removal: public is still closed
	os.WriteFile(filepath.Join(r.fw, "default"), []byte("home\n"), 0o644) //nolint:errcheck
	r.set("home", "permanent")
	r.run("preremove.sh", "0")
	if r.open("public", "permanent") || r.open("public", "runtime") {
		t.Error("removal left the port the install opened")
	}
	if !r.open("home", "permanent") {
		t.Error("removal closed the port in another zone")
	}
	if _, err := os.Stat(filepath.Join(r.state, "package-firewall")); err == nil {
		t.Error("the record outlived the removal")
	}
}

// Rules the operator had before the install stay after removal (#155).
func TestFirewalldPortOwnedByOperator(t *testing.T) {
	r := setup(t)
	r.set("public", "permanent")
	r.set("public", "runtime")
	r.run("postinstall.sh", "configure", "")
	r.run("preremove.sh", "remove")
	if !r.open("public", "permanent") || !r.open("public", "runtime") {
		t.Error("removal closed the operator's rules")
	}
	calls, _ := os.ReadFile(filepath.Join(r.fw, "calls"))
	if strings.Contains(string(calls), "--add-port") || strings.Contains(string(calls), "--remove-port") {
		t.Errorf("calls:\n%s", calls)
	}
	// only the runtime copy was missing: only it is Packrat's
	r = setup(t)
	r.set("public", "permanent")
	r.run("postinstall.sh", "1")
	r.run("preremove.sh", "0")
	if !r.open("public", "permanent") || r.open("public", "runtime") {
		t.Error("runtime only: wrong copies removed")
	}
}

// With firewalld stopped at removal, the permanent copy stays recorded
// for later; an upgrade touches nothing.
func TestFirewalldStoppedAtRemoval(t *testing.T) {
	r := setup(t)
	r.run("postinstall.sh", "1")
	r.run("preremove.sh", "1") // rpm upgrade: nothing to do
	if !r.open("public", "permanent") {
		t.Fatal("an upgrade closed the port")
	}
	os.Remove(filepath.Join(r.fw, "running"))
	r.run("preremove.sh", "0")
	b, _ := os.ReadFile(filepath.Join(r.state, "package-firewall"))
	if string(b) != "firewalld public permanent\n" {
		t.Errorf("record = %q", b)
	}
}
