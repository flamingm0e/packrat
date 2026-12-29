package sys

import (
	"strings"
	"testing"
)

func TestComputersAllowed(t *testing.T) {
	own := ComputerOwn("robin-laptop")
	for _, c := range [][]string{
		ComputersUseradd, ComputersOwn[0], ComputersOwn[1], own[0], own[1],
		ComputersCreate("tank/computers"), ComputerCreate("tank/computers/robin-laptop", "500G"),
		{"zfs", "mount", "tank/computers/robin-laptop"},
		{"systemctl", "disable", "--now", ComputersUnit},
		append(append([]string{"ufw"}, UfwFrom("192.168.1.0/24", "tcp-8210")...), "comment", "packrat: tcp-8210"),
		append([]string{"ufw", "delete"}, UfwFrom("192.168.1.0/24", "tcp-8210")...),
	} {
		if err := AllowedWrite(c[0], c[1:]); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	for _, c := range [][]string{
		ComputersCreate("tank"), ComputersCreate("tank/a/b"), ComputersCreate("tank/" + CopiesParent),
		{"chown", "-R", ComputersUser + ":" + ComputersUser, ComputersDir + "/../x"},
		{"chown", "-R", ComputersUser + ":" + ComputersUser, ComputersDir},
		// without its tag; from everywhere; a system port; more than a rule
		append([]string{"ufw"}, UfwFrom("192.168.1.0/24", "tcp-8210")...),
		append(append([]string{"ufw"}, UfwFrom("any", "tcp-8210")...), "comment", "packrat: tcp-8210"),
		append([]string{"ufw", "delete"}, UfwFrom("192.168.1.0/24", "tcp-22")...),
		append(append([]string{"ufw", "delete"}, UfwFrom("192.168.1.0/24", "tcp-8210")...), "--force"),
	} {
		if AllowedWrite(c[0], c[1:]) == nil {
			t.Errorf("%v must be refused", c)
		}
	}
	for p, want := range map[string]bool{ComputersUnitFile: true, ComputersPasswords: true, ComputersCert: true, "/etc/systemd/system/sshd.service": false} {
		if (AllowedFile(p) == nil) != want {
			t.Errorf("file %s: allowed %v", p, !want)
		}
	}
}

func TestComputersUnit(t *testing.T) {
	u := ComputersUnitText(8210, ComputersCert, ComputersKey)
	for _, w := range []string{"--append-only", "--private-repos", "--cache-objects=false", "--addr :8210", "User=" + ComputersUser, "ProtectSystem=strict", "ConditionPathIsMountPoint=" + ComputersDir, "SuccessExitStatus=143"} {
		if !strings.Contains(u, w) {
			t.Errorf("missing %s", w)
		}
	}
}

func TestPortRules(t *testing.T) {
	r := RichRule("192.168.1.0/24", PortService(8210))
	if r != `rule family="ipv4" source address="192.168.1.0/24" port port="8210" protocol="tcp" accept` {
		t.Error(r)
	}
	if n, s, ok := ParseRichRule(r); !ok || n != "192.168.1.0/24" || s != "tcp-8210" {
		t.Error(n, s, ok)
	}
	if _, _, ok := ParseRichRule(strings.Replace(r, "8210", "22", 1)); ok {
		t.Error("a system port taken as Packrat's")
	}
	for _, s := range []string{"tcp-22", "tcp-08210", "tcp-", "tcp-99999", "samba"} {
		if _, ok := FirewallPort(s); ok {
			t.Errorf("%s is no port", s)
		}
	}
}
