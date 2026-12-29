package syslogs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"packrat/internal/sys"
)

// Lines as journalctl 257 gives them, newest first.
const recorded = `{"__REALTIME_TIMESTAMP":"1798489502721443","__CURSOR":"s=a;i=9","MESSAGE":"smbd[2211]: \u001b[31mfailed\u001b[0m to open","PRIORITY":"3","_TRANSPORT":"stdout","_SYSTEMD_UNIT":"smb.service","SYSLOG_IDENTIFIER":"smbd","_PID":"2211","_BOOT_ID":"b1"}
{"__REALTIME_TIMESTAMP":"1798489502721443","__CURSOR":"s=a;i=8","MESSAGE":"Started smb.service - Samba SMB Daemon.","PRIORITY":"6","_TRANSPORT":"journal","_SYSTEMD_UNIT":"init.scope","UNIT":"smb.service","SYSLOG_IDENTIFIER":"systemd","_PID":"1"}
not json
{"__REALTIME_TIMESTAMP":"1798489501000000","__CURSOR":"s=a;i=7","MESSAGE":"critical medium error, dev sde, sector 2048 op 0x0:(READ)","PRIORITY":"4","_TRANSPORT":"kernel","SYSLOG_IDENTIFIER":"kernel"}
{"__REALTIME_TIMESTAMP":"1798489500000000","__CURSOR":"s=a;i=6","MESSAGE":[104,105,255,33],"PRIORITY":"6","_TRANSPORT":"syslog","_SYSTEMD_UNIT":"session-3.scope","SYSLOG_IDENTIFIER":"sudo","_PID":"9"}
{"__REALTIME_TIMESTAMP":"1798489499000000","__CURSOR":"s=a;i=5","MESSAGE":null,"_TRANSPORT":"journal","_SYSTEMD_UNIT":"wg-quick@wg0.service"}
`

func line(q sys.JournalQuery) string { return "journalctl " + strings.Join(sys.JournalArgs(q), " ") }

// file is a fixture with this text (sys.Fake serves files).
func file(t *testing.T, text string) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
	return f.Name()
}

func about(t *testing.T, kept bool) *sys.Fake {
	f := &sys.Fake{Commands: map[string]string{}, Globs: map[string][]string{}}
	for k, v := range map[string]string{
		"journalctl " + strings.Join(sys.JournalBootsArgs, " "):    `[{"index":-1,"boot_id":"b0","first_entry":1798342145695593,"last_entry":1798342497630749},{"index":0,"boot_id":"b1","first_entry":1798489498724882,"last_entry":1798489503598700}]`,
		"journalctl " + strings.Join(sys.JournalSizeArgs, " "):     "Archived and active journals take up 122.7M in the file system.\n",
		"journalctl " + strings.Join(sys.JournalUnitsArgs[0], " "): "smb.service\nsession-3.scope\nuser@1000.service\npackrat-job-1-diskh.service\n",
		"journalctl " + strings.Join(sys.JournalUnitsArgs[1], " "): "smb.service\ndocker.service\nmnt-media.mount\n",
		"journalctl " + strings.Join(sys.JournalProgramsArgs, " "): "kernel\nsmbd\nsudo\ncron/helper\npostfix/postdrop\nPOSTFIX-x\n(systemd)\n",
	} {
		f.Commands[k] = file(t, v)
	}
	if kept {
		f.Globs[sys.JournalDir+"/*"] = []string{sys.JournalDir + "/0123"}
	}
	return f
}

func TestRead(t *testing.T) {
	f := about(t, true)
	f.Commands[line(sys.JournalQuery{Lines: 5, Priority: -1})] = file(t, recorded)
	p, err := (&Manager{Host: f}).Read(context.Background(), Filter{Limit: 4})
	if err != nil {
		t.Fatal(err)
	}
	if !p.More || len(p.Lines) != 4 {
		t.Fatalf("more %v, %d lines", p.More, len(p.Lines))
	}
	for i, w := range []struct{ level, service, msg, disk string }{
		{Error, "smb", "smbd[2211]: failed to open", ""},
		{Info, "smb", "Started smb.service - Samba SMB Daemon.", ""},
		{Warning, "kernel", "critical medium error, dev sde, sector 2048 op 0x0:(READ)", "sde"},
		{Info, "sudo", "hi\uFFFD!", ""},
	} {
		if l := p.Lines[i]; l.Level != w.level || l.Service != w.service || l.Message != w.msg || l.DiskIn() != w.disk || l.ID == "" {
			t.Errorf("line %d: %+v, disk %q", i, l, l.DiskIn())
		}
	}
	if s := p.Lines[0].Text(time.UTC); s != "2026-12-28 20:25:02 ERROR smb smbd[2211]: smbd[2211]: failed to open" {
		t.Error(s)
	}
}

func TestFilters(t *testing.T) {
	at := time.UnixMicro(1798489502721443)
	for _, c := range []struct {
		f Filter
		q sys.JournalQuery
	}{
		{Filter{Level: Error, Service: "smb", Boot: "-1", Limit: 10}, sys.JournalQuery{Lines: 11, Boot: -1, Priority: 3, Unit: "smb.service"}},
		{Filter{Level: Warning, Service: "kernel", Boot: "all", Since: at, Until: at.Add(time.Second)}, sys.JournalQuery{Lines: 201, AnyBoot: true, Priority: 4, Kernel: true, Since: "@1798489502.721443", Until: "@1798489503.721443"}},
		// by its other distribution's name
		{Filter{Service: "smbd"}, sys.JournalQuery{Lines: 201, Priority: -1, Unit: "smb.service"}},
		{Filter{Text: "a.b (c)"}, sys.JournalQuery{Lines: 201, Priority: -1, Text: "a.b (c)"}},
	} {
		f := about(t, true)
		f.Commands[line(c.q)] = file(t, recorded)
		if p, err := (&Manager{Host: f}).Read(context.Background(), c.f); err != nil || len(p.Lines) != 5 {
			t.Errorf("%+v: %v", c.f, err)
		}
	}
	for _, f := range []Filter{{Level: "bad"}, {Boot: "1"}, {Boot: "x"}, {Service: "a b"}, {Service: "*"}, {Text: "a\nb"}, {Limit: 1001}, {Since: at, Until: at.Add(-time.Second)}} {
		if _, err := (&Manager{Host: about(t, true)}).Read(context.Background(), f); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", f, err)
		}
	}
}

// A service's lines include those of its programs another service ran, and
// a text is found in a program's name too, each line once and in order.
func TestPrograms(t *testing.T) {
	l := func(id, sec, prog, msg string) string {
		return `{"__REALTIME_TIMESTAMP":"17984895` + sec + `000000","__CURSOR":"` + id + `","MESSAGE":"` + msg + `","PRIORITY":"4","SYSLOG_IDENTIFIER":"` + prog + `","_SYSTEMD_UNIT":"crond.service"}` + "\n"
	}
	f := about(t, true)
	f.Commands[line(sys.JournalQuery{Lines: 201, Priority: -1, Unit: "postfix.service", Programs: []string{"postfix/postdrop"}})] = file(t, l("a", "09", "postfix/postdrop", "unable to look up public/pickup"))
	m := &Manager{Host: f}
	p, err := m.Read(context.Background(), Filter{Service: "postfix"})
	if err != nil || len(p.Lines) != 1 || p.Lines[0].Program != "postfix/postdrop" {
		t.Errorf("service: %+v %v", p, err)
	}
	msgs := file(t, l("d", "08", "app", "postfix is off")+l("c", "05", "postfix/postdrop", "postfix down")+l("b", "03", "app", "no postfix"))
	progs := file(t, l("a", "09", "postfix/postdrop", "unable")+l("c", "05", "postfix/postdrop", "postfix down")+l("e", "04", "POSTFIX-x", "hi"))
	for _, c := range []struct {
		limit int
		ids   string
		more  bool
	}{{10, "a d c e b", false}, {3, "a d c", true}} {
		q := sys.JournalQuery{Lines: c.limit + 1, Priority: -1, Text: "postfix"}
		f.Commands[line(q)] = msgs
		q.Text, q.Only = "", []string{"postfix/postdrop", "POSTFIX-x"}
		f.Commands[line(q)] = progs
		p, err := m.Read(context.Background(), Filter{Text: "postfix", Limit: c.limit})
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, l := range p.Lines {
			ids = append(ids, l.ID)
		}
		if got := strings.Join(ids, " "); got != c.ids || p.More != c.more {
			t.Errorf("limit %d: %s, more %v", c.limit, got, p.More)
		}
	}
}

func TestBeforeTheStart(t *testing.T) {
	f := about(t, false)
	f.Commands["journalctl "+strings.Join(sys.JournalBootsArgs, " ")] = file(t, `[{"index":0,"first_entry":1798489498724882,"last_entry":1798489503598700}]`)
	p, err := (&Manager{Host: f}).Read(context.Background(), Filter{Boot: "-1"})
	if err != nil || len(p.Lines) != 0 || !strings.Contains(p.Note, "memory only") {
		t.Errorf("%+v %v", p, err)
	}
	a, err := (&Manager{Host: about(t, true)}).About(context.Background())
	if err != nil || !a.Kept || a.Boots != 2 || a.Size != "122.7 MB" || strings.Join(a.Services, " ") != "POSTFIX-x cron docker postfix smb smbd sudo" || a.Oldest.Unix() != 1798342145 || a.Started.Unix() != 1798489498 {
		t.Errorf("%+v %v", a, err)
	}
}

func TestKeep(t *testing.T) {
	ctx := context.Background()
	f := about(t, false)
	m := &Manager{Host: f}
	c, err := m.Keep(ctx, true)
	if err != nil || len(c.Commands) != 3 || len(f.Calls) != 0 {
		t.Fatalf("dry run: %+v %v, ran %v", c, err, f.Calls)
	}
	f.OK = []string{"mkdir", "systemd-tmpfiles", "journalctl --flush"}
	f.OnRun = func(cmd string) {
		if cmd == "journalctl --flush" {
			f.Globs[sys.JournalDir+"/*"] = []string{sys.JournalDir + "/0123"}
		}
	}
	if _, err := m.Keep(ctx, false); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Keep(ctx, true); !errors.Is(err, ErrRefused) {
		t.Errorf("kept already: %v", err)
	}
	f = about(t, true)
	f.Files = map[string]string{"/etc/systemd/journald.conf": file(t, "[Journal]\n#Storage=auto\nStorage=volatile\n")}
	if _, err := (&Manager{Host: f}).Keep(ctx, true); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "journald.conf") {
		t.Errorf("volatile: %v", err)
	}
}

// slow is a journalctl that finds nothing until it's stopped, or one that
// never ends.
type slow struct {
	*sys.Fake
	text string
}

func (s slow) Stream(ctx context.Context, _ io.Reader, w io.Writer, _ string, _ ...string) error {
	for s.text != "" && ctx.Err() == nil {
		io.WriteString(w, s.text) //nolint:errcheck
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestStops(t *testing.T) {
	m := &Manager{Host: slow{Fake: about(t, true)}, Longest: 20 * time.Millisecond}
	if _, err := m.Read(context.Background(), Filter{Text: "x"}); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "narrow") {
		t.Errorf("too long: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(10*time.Millisecond, cancel)
	m.Longest = time.Minute
	if _, err := m.Read(ctx, Filter{Text: "x"}); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: %v", err)
	}
	// a download ends at its size, newest kept, oldest first
	big := `{"__REALTIME_TIMESTAMP":"1798489502721443","__CURSOR":"c","PRIORITY":"6","SYSLOG_IDENTIFIER":"app","MESSAGE":"` + strings.Repeat("x", 15000) + "\"}\n"
	m = &Manager{Host: slow{about(t, true), big}}
	var b strings.Builder
	if err := m.Download(context.Background(), Filter{}, time.UTC, func() {}, &b); err != nil {
		t.Fatal(err)
	}
	if n := b.Len(); n < mostBytes*9/10 || n > mostBytes+100000 || !strings.HasPrefix(b.String(), "# Only the newest") {
		t.Errorf("%d bytes: %.60s", n, b.String())
	}
}

func TestDownload(t *testing.T) {
	f := about(t, true)
	f.Commands[line(sys.JournalQuery{Lines: sys.JournalMost, Priority: -1})] = file(t, recorded)
	var b strings.Builder
	if err := (&Manager{Host: f}).Download(context.Background(), Filter{}, time.UTC, func() {}, &b); err != nil {
		t.Fatal(err)
	}
	l := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(l) != 5 || !strings.Contains(l[0], "wg-quick@wg0") || !strings.Contains(l[4], "ERROR smb") {
		t.Errorf("%q", l)
	}
}

// #426: Show older gets past any number of lines of one moment, each once.
func TestOlder(t *testing.T) {
	const at = int64(1798489502000000)
	id := func(i int, us int64) string {
		return fmt.Sprintf("s=%032x;i=%x;b=%032x;m=1;t=%x;x=1", 1, i, 2, us)
	}
	var all []string // newest first
	add := func(i int, us int64, prog string) {
		all = append(all, fmt.Sprintf(`{"__REALTIME_TIMESTAMP":"%d","__CURSOR":"%s","MESSAGE":"x","SYSLOG_IDENTIFIER":"%s"}`+"\n", us, id(i, us), prog))
	}
	add(500, at+5, "app")
	for i := 401; i > 0; i-- {
		add(i+1, at, []string{"app", "xapp"}[i%2])
	}
	add(1, at-1, "app")
	for _, text := range []string{"", "x"} { // "x" reads the programs' lines apart
		f := about(t, true)
		f.Commands["journalctl "+strings.Join(sys.JournalProgramsArgs, " ")] = file(t, "app\nxapp\n")
		// what journalctl answers for as many lines as it may be asked for
		for _, until := range []string{"", sys.JournalTime(at + 5), sys.JournalTime(at), sys.JournalTime(at - 1)} {
			var match, only []string
			for _, l := range all {
				if until == sys.JournalTime(at) && strings.Contains(l, fmt.Sprint(at+5)) || until == sys.JournalTime(at-1) && !strings.Contains(l, fmt.Sprint(at-1)) {
					continue
				}
				if match = append(match, l); strings.Contains(l, "xapp") {
					only = append(only, l)
				}
			}
			for _, n := range []int{101, 202, 808, 3232} {
				q := sys.JournalQuery{Lines: n, Priority: -1, Until: until, Text: text}
				f.Commands[line(q)] = file(t, strings.Join(match[:min(n, len(match))], ""))
				q.Text, q.Only = "", []string{"xapp"}
				f.Commands[line(q)] = file(t, strings.Join(only[:min(n, len(only))], ""))
			}
		}
		m, seen, before := &Manager{Host: f}, map[string]bool{}, ""
		for more := true; more; {
			p, err := m.Read(context.Background(), Filter{Limit: 100, Text: text, Before: before})
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range p.Lines {
				if seen[l.ID] {
					t.Fatalf("%q: twice: %s", text, l.ID)
				}
				seen[l.ID], before = true, l.ID
			}
			if more = p.More; more && len(p.Lines) != 100 {
				t.Fatalf("%q: a page of %d", text, len(p.Lines))
			}
		}
		if len(seen) != len(all) {
			t.Errorf("%q: %d lines of %d", text, len(seen), len(all))
		}
		// one that's gone since: what's older than its moment
		if p, err := m.Read(context.Background(), Filter{Limit: 100, Text: text, Before: id(999, at)}); err != nil || len(p.Lines) != 1 || p.More {
			t.Errorf("%q: gone: %+v %v", text, p, err)
		}
	}
	if _, err := (&Manager{Host: about(t, true)}).Read(context.Background(), Filter{Before: "x"}); !errors.Is(err, ErrInput) {
		t.Error(err)
	}
}
