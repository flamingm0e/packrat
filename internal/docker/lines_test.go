package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"packrat/internal/sys"
)

func TestLevelOf(t *testing.T) {
	for s, want := range map[string]string{
		"2026-12-28 15:20:22.146 UTC [27] LOG:  checkpoint starting: time": "info",
		"2026-12-28 15:20:22.146 UTC [27] ERROR:  relation \"x\" missing":  "error",
		"[15:20:22] [INF] [1] Main: Startup complete":                      "info",
		"[Warn] RefreshSeries: slow":                                       "warning",
		"2026/12/28 15:20:22 [error] 31#31: *1 open() failed":              "error",
		"2026-12-28T15:20:22Z ERR Cannot start the provider":               "error",
		`time="2026-12-28T15:20:22Z" level=warning msg="retrying"`:         "warning",
		`t=1 lvl=eror msg=x`:                            "error",
		"npm: x":                                        "",
		"warn: Microsoft.Hosting[0]":                    "warning",
		"fail: Microsoft.Hosting[0]":                    "error",
		`{"level":30,"msg":"error in the text"}`:        "info",
		`{"level":50,"msg":"x"}`:                        "error",
		`{"severity":"WARNING","message":"x"}`:          "warning",
		`{"msg":"ERROR no level"}`:                      "",
		"192.168.1.2 - - GET /error 200":                "",
		"1:M 28 Dec 2026 15:20:22.1 * Background saved": "",
		"an error happened":                             "",
		strings.Repeat("x ", 60) + "ERROR":              "",
		"":                                              "",
	} {
		if got := levelOf(s); got != want {
			t.Errorf("%q = %q, not %q", s, got, want)
		}
	}
}

func TestLineText(t *testing.T) {
	l := describeLine("a/b", rawLine{text: "\x1b[2J\x1b]0;title\x07\x1b[32mINFO\x1b[0m ok\ttab\x07\r"})
	if l.Text != "INFO ok\ttab" || l.Color != "\x1b[32mINFO\x1b[0m ok\ttab" || l.Level != "info" {
		t.Errorf("%+v", l)
	}
	if l := describeLine("a/b", rawLine{text: "10%\r100%\r"}); l.Text != "100%" || l.Color != "" {
		t.Errorf("%+v", l)
	}
	if l := describeLine("a/b", rawLine{text: "a\xffb\x1b"}); l.Text != "a\uFFFDb" {
		t.Errorf("%+v", l)
	}
	l = describeLine("a/b", rawLine{text: `{"level":"info","msg":"request completed","ms":14,"user":{"id":1},"x":null}`})
	if l.Message != "request completed" || fmt.Sprint(l.Fields) != `[{level info} {msg request completed} {ms 14} {user {"id":1}} {x null}]` {
		t.Errorf("%+v", l)
	}
	for _, s := range []string{`{"a":1} x}`, `{"a":1`, `{a}`, `{"a":1}{"b":2}`, `[1]`} {
		if m, f := jsonLine(s); m != "" || f != nil {
			t.Errorf("%s = %q %v", s, m, f)
		}
	}
}

// fakeLogs are containers' logs as Docker gives them.
func fakeLogs(m *Manager, logs map[string][]string) *[]string {
	var mu sync.Mutex
	asked := &[]string{}
	m.OpenLog = func(_ context.Context, id string, tail int, piece func(bool, []byte)) error {
		mu.Lock()
		*asked = append(*asked, fmt.Sprint(id, " ", tail))
		mu.Unlock()
		ls, ok := logs[id]
		if !ok {
			return errors.New("docker: configured logging driver does not support reading")
		}
		for _, l := range ls[max(0, len(ls)-tail):] {
			err, isErr := strings.CutPrefix(l, "E:")
			piece(isErr, []byte(err))
		}
		return nil
	}
	return asked
}

func TestLines(t *testing.T) {
	m, _ := setup(t)
	ctx := context.Background()
	cs, err := m.listContainers(ctx, false, false)
	if err != nil {
		t.Fatal(err)
	}
	dz, wh := cs["dozzle"][0], cs["whoami"][0]
	if dz.LogName != "dozzle" {
		t.Errorf("log name = %q", dz.LogName)
	}
	at := time.Date(2026, 12, 28, 15, 0, 0, 0, time.UTC)
	var many []string
	for i := range 1000 {
		lv := "INFO"
		if i%100 == 7 {
			lv = "ERROR"
		}
		many = append(many, fmt.Sprintf("%s %s line %d\n", at.Add(time.Duration(i)*time.Second).Format(time.RFC3339Nano), lv, i))
	}
	logs := map[string][]string{dz.ID: many, wh.ID: {
		"2026-12-28T15:00:00.5Z unmarked\n", "E:2026-12-28T15:00:01.5Z ERROR one\n", "2026-12-28T15:00:02.5Z same\n", "2026-12-28T15:00:02.5Z same\n",
		"2026-12-28T15:00:03Z long ", "2026-12-28T15:00:03.1Z goes on\n", "2026-12-28T15:00:04Z no end"}}
	asked := fakeLogs(m, logs)
	texts := func(p *LogPage) (r []string) {
		for _, l := range p.Lines {
			r = append(r, l.Text)
		}
		return
	}
	read := func(q LogQuery) *LogPage {
		t.Helper()
		*asked = nil
		p, err := m.Lines(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		ids := map[string]bool{}
		for _, l := range p.Lines {
			if ids[l.ID] {
				t.Errorf("twice: %s", l.ID)
			}
			ids[l.ID] = true
		}
		return p
	}
	p := read(LogQuery{Of: []string{"whoami/whoami", "whoami"}})
	if got := texts(p); !slices.Equal(got, []string{"unmarked", "ERROR one", "same", "same", "long goes on", "no end"}) || len(p.Of) != 1 || p.Of[0].More {
		t.Errorf("%q %+v", got, p.Of)
	}
	// two stacks, in time order, the newest of each
	p = read(LogQuery{Of: []string{"whoami", "dozzle/dozzle"}, Tail: 3})
	if got := texts(p); !slices.Equal(got, []string{"same", "long goes on", "no end", "INFO line 997", "INFO line 998", "INFO line 999"}) {
		t.Errorf("%q", got)
	}
	if !p.Of[0].More || !p.Of[1].More {
		t.Errorf("more: %+v", p.Of)
	}
	// all of it, page by page
	var got []string
	q := LogQuery{Of: []string{"dozzle"}, Tail: 300}
	for {
		p := read(q)
		got = append(texts(p), got...)
		if !p.Of[0].More {
			break
		}
		q.Before = []string{p.Lines[0].ID}
	}
	if len(got) != 1000 || got[0] != "INFO line 0" || got[7] != "ERROR line 7" {
		t.Errorf("pages gave %d lines", len(got))
	}
	// a line of the same moment and text comes before the one with .2
	p = read(LogQuery{Of: []string{"whoami"}})
	if p = read(LogQuery{Of: []string{"whoami"}, Before: []string{p.Lines[3].ID}}); !slices.Equal(texts(p), []string{"unmarked", "ERROR one", "same"}) {
		t.Errorf("before = %q", texts(p))
	}
	// the last page's line is gone from the log
	if p = read(LogQuery{Of: []string{"whoami"}, Before: []string{"whoami/whoami@" + fmt.Sprint(at.Add(1500*time.Millisecond).UnixNano()) + ".0"}}); !slices.Equal(texts(p), []string{"unmarked"}) {
		t.Errorf("before a line that's gone = %q", texts(p))
	}
	// level and text look further back than a page
	p = read(LogQuery{Of: []string{"dozzle"}, Level: "error", Tail: 5})
	if got := texts(p); len(got) != 5 || got[4] != "ERROR line 907" || !p.Of[0].More || p.Of[0].Unmarked {
		t.Errorf("errors %q %+v", got, p.Of)
	}
	if p = read(LogQuery{Of: []string{"whoami"}, Level: "warning"}); !slices.Equal(texts(p), []string{"ERROR one"}) || !p.Of[0].Unmarked {
		t.Errorf("warnings %q %+v", texts(p), p.Of)
	}
	if p = read(LogQuery{Of: []string{"dozzle"}, Text: "LINE 12", Tail: 200}); len(p.Lines) != 11 || p.Of[0].More || p.Of[0].Looked != 0 {
		t.Errorf("text %q %+v", texts(p), p.Of)
	}
	// following asks for little
	p = read(LogQuery{Of: []string{"dozzle"}, Since: at.Add(998 * time.Second), Tail: 1})
	if !slices.Equal(texts(p), []string{"INFO line 999"}) || !p.Of[0].More || !slices.Equal(*asked, []string{dz.ID + " 200"}) {
		t.Errorf("since %q, asked %q", texts(p), *asked)
	}
	if p = read(LogQuery{Of: []string{"dozzle"}, Since: at.Add(10 * time.Second), Until: at.Add(12 * time.Second)}); len(p.Lines) != 3 || p.Of[0].More {
		t.Errorf("range %q", texts(p))
	}
	// one that can't be read, one that isn't there: the others still show
	delete(logs, dz.ID)
	p = read(LogQuery{Of: []string{"dozzle", "whoami", "nope", "whoami/nope"}})
	if len(p.Lines) != 6 || !strings.Contains(p.Of[0].Error, "logging driver") || p.Of[2].State != "missing" || p.Of[3].State != "missing" {
		t.Errorf("%d lines, %+v", len(p.Lines), p.Of)
	}
	for _, q := range []LogQuery{{}, {Of: []string{"whoami"}, Level: "loud"}, {Of: []string{"whoami"}, Text: "a\nb"}, {Of: []string{"whoami"}, Before: []string{"x"}},
		{Of: []string{"whoami"}, Since: at, Until: at.Add(-1)}} {
		if _, err := m.Lines(ctx, q); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", q, err)
		}
	}
	var b bytes.Buffer
	begun := false
	if err := m.DownloadLines(ctx, LogQuery{Of: []string{"whoami"}, Text: "same"}, time.UTC, func() { begun = true }, &b); err != nil || !begun || b.String() != "2026-12-28 15:00:02.500 same\n2026-12-28 15:00:02.500 same\n" {
		t.Errorf("download %v %q", err, b.String())
	}
	if err := m.DownloadLines(ctx, LogQuery{Of: []string{"dozzle"}}, time.UTC, func() { t.Error("begun") }, &b); err == nil {
		t.Error("a download of what can't be read")
	}
}

func TestLongLine(t *testing.T) {
	var got []rawLine
	j := joiner{of: "a/b", line: func(l rawLine) { got = append(got, l) }}
	for range 4 {
		j.piece(false, []byte("2026-12-28T15:00:00Z "+strings.Repeat("x", 16<<10)))
	}
	j.piece(false, []byte("2026-12-28T15:00:01Z end\n"))
	j.piece(false, []byte("2026-12-28T15:00:02Z next\n"))
	if len(got) != 2 || !strings.HasSuffix(got[0].text, "x …") || len(got[0].text) != mostLogText+len(" …") || got[1].text != "next" {
		t.Errorf("%d lines, the first %d long", len(got), len(got[0].text))
	}
}

// A stopped container says when and how it stopped; since its start.
func TestLinesStopped(t *testing.T) {
	m, f := setup(t)
	f.Commands["docker ps -a --no-trunc --format json"] = "ps-exited.json"
	id := strings.Repeat("e", 64)
	f.Commands["docker container inspect "+id] = "inspect-exited.json"
	fakeLogs(m, map[string][]string{id[:12]: {"2026-12-28T13:00:00Z an earlier start\n", "2026-12-28T13:58:37Z Starting\n", "2026-12-28T13:58:40Z Startup failed\n"}})
	p, err := m.Lines(context.Background(), LogQuery{Of: []string{"tools"}, Started: true})
	if err != nil {
		t.Fatal(err)
	}
	s := p.Of[0]
	if len(p.Lines) != 2 || s.ExitCode == nil || *s.ExitCode != 1 || s.Stopped == nil || s.Stopped.Format(time.TimeOnly) != "13:58:40" || s.Of != "tools/pdf" {
		t.Errorf("%d lines, %+v", len(p.Lines), s)
	}
}

// The same line at the same time, with another between them, still has an ID
// of its own: the page can't show two with one ID.
func TestLineIDsOutOfOrder(t *testing.T) {
	ids := map[string]bool{}
	j := joiner{of: "photos/server", line: func(l rawLine) { ids[l.id] = true }}
	for _, p := range []struct {
		stderr bool
		s      string
	}{{false, "2026-12-30T10:00:00.000000002Z started\n"}, {true, "2026-12-30T10:00:00.000000001Z warning\n"}, {false, "2026-12-30T10:00:00.000000002Z started\n"}} {
		j.piece(p.stderr, []byte(p.s))
	}
	if len(ids) != 3 {
		t.Errorf("IDs: %v", ids)
	}
}

// Nextcloud AIO: the main container's service is "nextcloud", and another
// container is nextcloud-aio-nextcloud, without a service. Each has a name
// of its own in the viewer, and its own lines.
func TestLogNamesOfTheirOwn(t *testing.T) {
	const row = `{"ID":"%s","Names":"%s","State":"running","Labels":"com.docker.compose.project=nextcloud-aio%s"}` + "\n"
	ps := filepath.Join(t.TempDir(), "ps.json")
	if err := os.WriteFile(ps, []byte(fmt.Sprintf(row, strings.Repeat("a", 64), "nextcloud-aio-mastercontainer", ",com.docker.compose.service=nextcloud")+
		fmt.Sprintf(row, strings.Repeat("b", 64), "nextcloud-aio-nextcloud", "")), 0o600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{Now: time.Now, Host: &sys.Fake{Dir: "/", Commands: map[string]string{"docker ps -a --no-trunc --format json": ps}},
		OpenLog: func(_ context.Context, id string, _ int, piece func(bool, []byte)) error {
			piece(false, []byte("2026-12-30T10:00:00Z from "+id[:1]+"\n"))
			return nil
		}}
	for of, want := range map[string]string{"nextcloud-aio": "nextcloud: from a, nextcloud-aio-nextcloud: from b", "nextcloud-aio/nextcloud": "nextcloud: from a", "nextcloud-aio/nextcloud-aio-nextcloud": "nextcloud-aio-nextcloud: from b"} {
		p, err := m.Lines(context.Background(), LogQuery{Of: []string{of}})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, l := range p.Lines {
			got = append(got, strings.TrimPrefix(l.Of, "nextcloud-aio/")+": "+l.Text)
		}
		if g := strings.Join(got, ", "); g != want {
			t.Errorf("%s: %s, want %s", of, g, want)
		}
	}
}

func TestDownloadRequiresEveryLog(t *testing.T) {
	m, _ := setup(t)
	cs, err := m.listContainers(t.Context(), false, false)
	if err != nil {
		t.Fatal(err)
	}
	fakeLogs(m, map[string][]string{cs["whoami"][0].ID: {"2026-12-28T13:58:35Z available\n"}})
	for _, of := range [][]string{{"missing", "gone"}, {"whoami", "dozzle"}, {"dozzle", "whoami"}} {
		var b bytes.Buffer
		err := m.DownloadLines(t.Context(), LogQuery{Of: of}, time.UTC, func() { t.Error("download started") }, &b)
		if err == nil || b.Len() != 0 {
			t.Fatalf("%v: %v", of, err)
		}
	}
}

// #459: a live read with a far start and a filter that finds nothing reads
// only the newest lines.
func TestNewerBoundsLiveReads(t *testing.T) {
	m, _ := setup(t)
	cs, err := m.listContainers(t.Context(), false, false)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	var ls []string
	for i := range 3000 {
		ls = append(ls, start.Add(time.Duration(i)*time.Second).Format(time.RFC3339Nano)+" INFO: request\n")
	}
	asked := fakeLogs(m, map[string][]string{cs["whoami"][0].ID: ls})
	q := LogQuery{Of: []string{"whoami"}, Since: start, Newer: start.Add(2995 * time.Second), Tail: 1000}
	if p, err := m.Lines(t.Context(), q); err != nil || len(p.Lines) != 5 || p.Of[0].More {
		t.Fatalf("%v %+v", err, p)
	}
	*asked, q.Level = nil, "error"
	if p, err := m.Lines(t.Context(), q); err != nil || len(p.Lines) != 0 || len(*asked) != 1 {
		t.Fatalf("%v, reads %v", err, *asked)
	}
	// it never widens since
	q.Level, q.Since, q.Newer = "", start.Add(2998*time.Second), start
	if p, err := m.Lines(t.Context(), q); err != nil || len(p.Lines) != 2 {
		t.Fatalf("%v %+v", err, p)
	}
}
