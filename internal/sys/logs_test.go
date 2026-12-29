package sys

import "testing"

func TestJournalAllowed(t *testing.T) {
	ok := []JournalQuery{
		{Lines: 200, Priority: -1},
		{Lines: 500, Boot: -1, Priority: 3, Unit: "wg-quick@wg0.service"},
		{Lines: 9, Priority: -1, Unit: "postfix.service", Programs: []string{"postfix", "postfix/postdrop", "(a b)=c"}, Text: "x"},
		{Lines: 9, Priority: 4, Only: []string{"postfix/postdrop", "--x"}, Unit: "crond.service"},
		{Lines: 1, AnyBoot: true, Priority: 4, Kernel: true, Since: JournalTime(1798489502721443), Until: JournalTime(1798489502000001)},
		{Lines: 50000, AnyBoot: true, Priority: -1, Text: `dev sde, (READ) a.b* [x] C:\d $HOME "q" --x`},
	}
	for _, q := range ok {
		if err := Allowed("journalctl", JournalArgs(q)); err != nil {
			t.Errorf("%+v: %v", q, err)
		}
	}
	for _, q := range []JournalQuery{
		{Lines: 0, Priority: -1}, {Lines: 50001, Priority: -1}, {Lines: 5, Boot: 1, Priority: -1}, {Lines: 5, Priority: 8},
		{Lines: 5, Priority: -1, Unit: "*.service"}, {Lines: 5, Priority: -1, Unit: "smb"}, {Lines: 5, Priority: -1, Unit: "-x.service"},
		{Lines: 5, Priority: -1, Only: []string{"a\nb"}}, {Lines: 5, Priority: -1, Programs: []string{"x"}, Only: []string{""}},
		{Lines: 5, Priority: -1, Since: "yesterday"}, {Lines: 5, Priority: -1, Text: "a\nb"},
	} {
		if Allowed("journalctl", JournalArgs(q)) == nil {
			t.Errorf("allowed %+v", q)
		}
	}
	for _, args := range [][]string{
		append(JournalArgs(ok[0]), "--vacuum-size=1M"), append(JournalArgs(ok[0]), "--file=/etc/shadow"), append(JournalArgs(ok[1]), "+", "_UID=0"), append(JournalArgs(ok[0]), "-D", "/tmp"),
		append(JournalArgs(ok[0]), "--grep=a.*b"), {"--vacuum-time=1s"}, {"--rotate"}, {"--flush"}, {"-n", "5"},
	} {
		if Allowed("journalctl", args) == nil {
			t.Errorf("allowed journalctl %v", args)
		}
	}
	for _, c := range JournalKeepCmds {
		if Allowed(c[0], c[1:]) == nil {
			t.Errorf("%v is allowed in read-only mode", c)
		}
		if err := AllowedWrite(c[0], c[1:]); err != nil {
			t.Error(err)
		}
	}
	if AllowedWrite("systemd-tmpfiles", []string{"--create"}) == nil || AllowedWrite("systemd-tmpfiles", []string{"--remove", "--prefix", JournalDir}) == nil {
		t.Error("allowed another systemd-tmpfiles")
	}
	if JournalTime(1798489502000001) != "@1798489502.000001" {
		t.Error(JournalTime(1798489502000001))
	}
}

// Reading on from a line, and a service's state: only those exact commands.
func TestJournalAfterAllowed(t *testing.T) {
	cur := "s=89d5fd258e9b4f6885946759fe8df80f;i=12345a;b=f3b8461d97c34d24b5722066383aad10;m=15432f3ec;t=663b47b8bbb1c;x=d19d957c2eb82b4"
	for _, a := range [][]string{JournalAfterArgs(cur, "", 5000), JournalAfterArgs("", JournalTime(1798489502721443), 1)} {
		if err := Allowed("journalctl", a); err != nil {
			t.Errorf("%v: %v", a, err)
		}
	}
	for _, a := range [][]string{JournalAfterArgs(cur+";", "", 5), JournalAfterArgs(cur, "", 0), JournalAfterArgs(cur, "", JournalMost+1), JournalAfterArgs("", "today", 5),
		append(JournalAfterArgs(cur, "", 5), "--rotate"), append([]string{"--rotate"}, JournalAfterArgs(cur, "", 5)[1:]...)} {
		if Allowed("journalctl", a) == nil {
			t.Errorf("allowed %v", a)
		}
	}
	if err := Allowed("systemctl", UnitStateArgs("nut-monitor.service")); err != nil {
		t.Error(err)
	}
	for _, u := range []string{"*.service", "-H.service", "x.socket", "a b.service"} {
		if Allowed("systemctl", UnitStateArgs(u)) == nil {
			t.Errorf("allowed %q", u)
		}
	}
}
