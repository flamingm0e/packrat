package docker

// The log viewer (owner, 2026-12-30; docker-logs/Main.dc.html): lines of one
// or several containers, of any stacks, in time order, with their level and
// the fields of a JSON line.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/sys"
	"packrat/internal/tz"
)

const (
	mostLogLines = 5000     // of each container, in a page
	mostLogText  = 32 << 10 // of one line
	mostLogBytes = 20 << 20 // of a download
	mostLogOf    = 100      // containers at once
)

// LogQuery is which lines to read.
type LogQuery struct {
	// Of are the containers: stack/name (a service, or the container when a
	// service has several), or stack for all of a stack's.
	Of    []string
	Level string // error, warning (and errors), or all (the default)
	Text  string // found anywhere in the line, upper or lower case
	Since time.Time
	Until time.Time // itself included
	// Newer narrows Since and Started further, for a live view that has the
	// lines before it: without it, each read could go back to the start (#459).
	Newer time.Time
	// Started: only since each container's own last start.
	Started bool
	// Tail is how many lines of each container (default 200, of several
	// 100, at most 5000).
	Tail int
	// Before are line IDs, one of a container: only its lines older than
	// that one.
	Before []string
	most   int // of a download
}

// LogField is a field of a JSON line, in the line's own order.
type LogField struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// LogLine is one line.
type LogLine struct {
	// ID is the same for the same line in every answer.
	ID    string    `json:"id"`
	Time  time.Time `json:"time"`
	Of    string    `json:"of"`              // stack/name
	Level string    `json:"level,omitempty"` // error, warning, info; "" when the line doesn't say
	Text  string    `json:"text"`            // as written, without colors
	// Color is the text with its color codes (ESC [ … m), and no others.
	Color string `json:"color,omitempty"`
	// Message and Fields are a JSON line's.
	Message string     `json:"message,omitempty"`
	Fields  []LogField `json:"fields,omitempty"`
}

// LogSource is a container the lines are from.
type LogSource struct {
	Of    string `json:"of"`
	State string `json:"state"` // running, exited, …; missing: there's none by that name
	// More: older lines match too.
	More bool `json:"more,omitempty"`
	// Looked: it stopped looking after this many lines; there are older ones.
	Looked int `json:"looked,omitempty"`
	// Unmarked: with a level, lines were left out that don't say theirs.
	Unmarked bool       `json:"unmarked,omitempty"`
	ExitCode *int       `json:"exit_code,omitempty"`
	Stopped  *time.Time `json:"stopped,omitempty"`
	Error    string     `json:"error,omitempty"` // why its log can't be read
	id, full string
	started  time.Time
}

// LogPage is lines, oldest first.
type LogPage struct {
	Lines    []LogLine   `json:"lines"`
	Of       []LogSource `json:"of"`
	TimeZone string      `json:"time_zone"`
}

// rawLine is a line as Docker keeps it.
type rawLine struct {
	id   string
	at   time.Time
	text string
}

// Lines reads the newest lines that match. It only reads: it works in
// read-only mode, for found stacks too.
func (m *Manager) Lines(ctx context.Context, q LogQuery) (*LogPage, error) {
	p, raw, err := m.readLines(ctx, q)
	if err != nil {
		return nil, err
	}
	p.Lines = []LogLine{}
	for i, ls := range raw {
		for _, l := range ls {
			p.Lines = append(p.Lines, describeLine(p.Of[i].Of, l))
		}
	}
	slices.SortStableFunc(p.Lines, func(a, b LogLine) int { return a.Time.Compare(b.Time) })
	return p, nil
}

// DownloadLines writes the lines that match as text, oldest first: at most
// the newest 50,000 of each container, and 20 MB. start is called before
// the first byte.
func (m *Manager) DownloadLines(ctx context.Context, q LogQuery, loc *time.Location, start func(), w io.Writer) error {
	q.most = sys.DockerLogMost
	p, raw, err := m.readLines(ctx, q)
	if err != nil {
		return err
	}
	type line struct {
		rawLine
		of int
	}
	var ls []line
	width := 0
	for i, r := range raw {
		if e := p.Of[i].Error; e != "" {
			return fmt.Errorf("%s: %s", p.Of[i].Of, e)
		}
		width = max(width, len(p.Of[i].Of))
		for _, l := range r {
			ls = append(ls, line{l, i})
		}
	}
	slices.SortStableFunc(ls, func(a, b line) int { return a.at.Compare(b.at) })
	start()
	for _, l := range ls {
		name := ""
		if len(p.Of) > 1 {
			name = fmt.Sprintf("%-*s | ", width, p.Of[l.of].Of)
		}
		if _, err := fmt.Fprintf(w, "%s %s%s\n", l.at.In(loc).Format("2006-01-02 15:04:05.000"), name, plainText(l.text)); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) readLines(ctx context.Context, q LogQuery) (*LogPage, [][]rawLine, error) {
	if len(q.Of) == 0 {
		return nil, nil, inputErr("which container? (stack/service, or a stack)")
	}
	switch q.Level {
	case "", "all", "error", "warning":
	default:
		return nil, nil, inputErr("the level is error, warning or all, not %q", q.Level)
	}
	if len(q.Text) > 200 || strings.ContainsAny(q.Text, "\r\n") {
		return nil, nil, inputErr("the text to find is one line of at most 200 characters")
	}
	if !q.Since.IsZero() && !q.Until.IsZero() && q.Until.Before(q.Since) {
		return nil, nil, inputErr("the end is before the beginning")
	}
	before := map[string]string{}
	for _, id := range q.Before {
		of, _, ok := lineAt(id)
		if !ok {
			return nil, nil, inputErr("before is a line's id")
		}
		before[of] = id
	}
	of, err := m.logSources(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	if q.Tail <= 0 {
		q.Tail = 200
		if len(of) > 1 {
			q.Tail = 100
		}
	}
	q.Tail = min(q.Tail, mostLogLines)
	if q.most > 0 {
		q.Tail = q.most
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	raw := make([][]rawLine, len(of))
	lanes := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i := range of {
		if of[i].id == "" {
			continue
		}
		wg.Go(func() {
			lanes <- struct{}{}
			defer func() { <-lanes }()
			ls, err := m.containerLines(ctx, &of[i], q, before[of[i].Of], mostLogBytes/len(of))
			if err != nil {
				of[i].Error = err.Error()
				return
			}
			raw[i] = ls
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("reading the logs took too long: %w", err)
	}
	return &LogPage{Of: of, TimeZone: tz.Name()}, raw, nil
}

// logSources are the containers q means, each once.
func (m *Manager) logSources(ctx context.Context, q LogQuery) ([]LogSource, error) {
	cs, err := m.listContainers(ctx, false, false)
	if err != nil {
		return nil, err
	}
	var of []LogSource
	have := map[string]bool{}
	add := func(s LogSource) {
		if !have[s.Of] {
			have[s.Of] = true
			of = append(of, s)
		}
	}
	for _, ref := range q.Of {
		stack, name, _ := strings.Cut(ref, "/")
		found := false
		for _, c := range cs[stack] {
			if name == "" || name == c.LogName || name == c.Service {
				found = true
				add(LogSource{Of: stack + "/" + c.LogName, State: c.State, id: c.ID, full: c.full})
			}
		}
		if !found {
			e := "there’s no container by this name now"
			if name == "" {
				e = "there’s no stack by this name with containers"
			}
			add(LogSource{Of: ref, State: "missing", Error: e})
		}
	}
	if len(of) > mostLogOf {
		return nil, inputErr("that’s %d containers: at most %d at once", len(of), mostLogOf)
	}
	args := []string{"container", "inspect"}
	for _, s := range of {
		if s.full != "" && (q.Started || s.State == "exited" || s.State == "dead") {
			args = append(args, s.full)
		}
	}
	if len(args) == 2 {
		return of, nil
	}
	var in []struct {
		ID    string `json:"Id"`
		State struct {
			ExitCode              int
			StartedAt, FinishedAt time.Time
		}
	}
	out, err := m.Host.Run(ctx, "docker", args...)
	if err == nil {
		err = json.Unmarshal(out, &in)
	}
	if err != nil {
		if q.Started {
			return nil, fmt.Errorf("asking Docker when they started: %w", err)
		}
		return of, nil // the lines are there without it
	}
	for i := range of {
		for _, c := range in {
			if c.ID != of[i].full {
				continue
			}
			of[i].started = c.State.StartedAt
			if of[i].State == "exited" || of[i].State == "dead" {
				of[i].ExitCode, of[i].Stopped = &c.State.ExitCode, &c.State.FinishedAt
			}
		}
	}
	return of, nil
}

// containerLines reads a container's newest lines that match, oldest first.
// Docker takes the newest lines first and only then looks at since and
// until, so it's asked for more until there are enough, up to 50,000.
func (m *Manager) containerLines(ctx context.Context, s *LogSource, q LogQuery, before string, mostBytes int) ([]rawLine, error) {
	open := m.OpenLog
	if open == nil {
		open = sys.DockerLogs
	}
	since := q.Since
	if q.Started && s.started.After(since) {
		since = s.started
	}
	if q.Newer.After(since) {
		since = q.Newer
	}
	beforeAt := time.Time{}
	if before != "" {
		_, beforeAt, _ = lineAt(before)
	}
	find := strings.ToLower(q.Text)
	for tail := min(max(q.Tail+1, 200), sys.DockerLogMost); ; tail = min(tail*8, sys.DockerLogMost) {
		var kept []rawLine
		var oldest time.Time
		all, size, read, reached, unmarked := false, 0, 0, false, false
		each := func(l rawLine) {
			if read++; read == 1 {
				oldest = l.at
			}
			if reached || l.id == before && before != "" {
				reached = true
				return
			}
			if !beforeAt.IsZero() && l.at.After(beforeAt) || l.at.Before(since) || !q.Until.IsZero() && l.at.After(q.Until) {
				return
			}
			if find != "" && !strings.Contains(strings.ToLower(plainText(l.text)), find) {
				return
			}
			if q.Level == "error" || q.Level == "warning" {
				switch lv := levelOf(plainText(l.text)); {
				case lv == "":
					unmarked = true
					return
				case lv != "error" && lv != q.Level:
					return
				}
			}
			kept = append(kept, l)
			size += len(l.text) + 60
			if len(kept) > 2*q.Tail+100 {
				for _, d := range kept[:len(kept)-q.Tail-1] {
					size -= len(d.text) + 60
				}
				kept = slices.Clone(kept[len(kept)-q.Tail-1:])
			}
			for size > mostBytes && len(kept) > 1 {
				size -= len(kept[0].text) + 60
				kept = kept[1:]
				s.More = true
			}
		}
		j := joiner{of: s.Of, line: each}
		if err := open(ctx, s.id, tail, j.piece); err != nil {
			return nil, err
		}
		j.end()
		// (Docker counts what a program wrote without a line end as lines too)
		all = j.pieces < tail
		if !beforeAt.IsZero() && !reached {
			// that line is gone: only what's surely older
			kept = slices.DeleteFunc(kept, func(l rawLine) bool { return !l.at.Before(beforeAt) })
		}
		enough := len(kept) > q.Tail
		if enough || all || tail == sys.DockerLogMost || read > 0 && oldest.Before(since) {
			if enough {
				kept = kept[len(kept)-q.Tail:]
				s.More = true
			} else if !all && !oldest.Before(since) {
				s.Looked = tail
			}
			s.Unmarked = unmarked
			return kept, nil
		}
		s.More = false
	}
}

// joiner makes lines of the pieces Docker gives: a line longer than 16 KB
// comes in several, each with a time.
type joiner struct {
	of     string
	line   func(rawLine)
	open   [2]*rawLine // of stdout and stderr
	pieces int
	same   map[string]int // lines by their ID so far: the same text at the same time
}

func (j *joiner) piece(stderr bool, b []byte) {
	j.pieces++
	k := 0
	if stderr {
		k = 1
	}
	stamp, text, _ := bytes.Cut(b, []byte(" "))
	at, err := time.Parse(time.RFC3339Nano, string(bytes.TrimRight(stamp, "\r\n")))
	if err != nil {
		text = b // the rest of a terminal's long line has no time
	}
	l := j.open[k]
	if l == nil {
		if err != nil {
			return
		}
		l = &rawLine{at: at}
		j.open[k] = l
	}
	text, done := bytes.CutSuffix(text, []byte("\n"))
	if room := mostLogText - len(l.text); len(text) > room {
		text = append(bytes.Clone(text[:max(room, 0)]), []byte(cutMark(l.text))...)
	}
	l.text += string(text)
	if done || bytes.HasSuffix(b, []byte("\n")) {
		j.done(k)
	}
}

func cutMark(sofar string) string {
	if strings.HasSuffix(sofar, " …") {
		return ""
	}
	return " …"
}

func (j *joiner) done(k int) {
	l := j.open[k]
	j.open[k] = nil
	h := fnv.New32a()
	h.Write([]byte(l.text)) //nolint:errcheck // never fails
	l.id = fmt.Sprintf("%s@%d.%08x", j.of, l.at.UnixNano(), h.Sum32())
	if j.same == nil {
		j.same = map[string]int{}
	}
	// (stdout's and stderr's lines aren't always in time order, so the same
	// one can come again later, not only next)
	id := l.id
	if j.same[id]++; j.same[id] > 1 {
		l.id += "." + strconv.Itoa(j.same[id])
	}
	j.line(*l)
}

func (j *joiner) end() {
	for k := range j.open {
		if j.open[k] != nil {
			j.done(k)
		}
	}
}

// lineAt takes a line's ID apart: its container and its time.
func lineAt(id string) (string, time.Time, bool) {
	i := strings.LastIndex(id, "@")
	if i < 1 {
		return "", time.Time{}, false
	}
	ns, _, _ := strings.Cut(id[i+1:], ".")
	n, err := strconv.ParseInt(ns, 10, 64)
	return id[:i], time.Unix(0, n), err == nil && n > 0
}

// Escape sequences: colors (ESC [ 1;31 m), and all the others, which could
// move a terminal's cursor or change its title.
var (
	escapes = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]|\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)?|\x1b[ -/]*[0-~]?|[\x00-\x08\x0b-\x1a\x1c-\x1f\x7f]|\u009b")
	colors  = regexp.MustCompile("^\x1b\\[[0-9;]*m$")
)

func shown(s string) string {
	s = strings.ToValidUTF8(strings.TrimRight(s, "\r"), "\uFFFD")
	if i := strings.LastIndexByte(s, '\r'); i >= 0 {
		s = s[i+1:] // a progress bar: what it ended as
	}
	return s
}

func plainText(s string) string { return escapes.ReplaceAllString(shown(s), "") }

func colorText(s string) string {
	return escapes.ReplaceAllStringFunc(shown(s), func(e string) string {
		if colors.MatchString(e) {
			return e
		}
		return ""
	})
}

func describeLine(of string, l rawLine) LogLine {
	r := LogLine{ID: l.id, Time: l.at, Of: of, Text: plainText(l.text)}
	if strings.Contains(l.text, "\x1b[") {
		if c := colorText(l.text); c != r.Text {
			r.Color = c
		}
	}
	r.Level = levelOf(r.Text)
	r.Message, r.Fields = jsonLine(r.Text)
	return r
}

// jsonLine reads a line that is a JSON object: its message, and its fields
// in their order. None when it isn't one.
func jsonLine(s string) (string, []LogField) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") || !strings.HasSuffix(s, "}") {
		return "", nil
	}
	d := json.NewDecoder(strings.NewReader(s))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return "", nil
	}
	var fs []LogField
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return "", nil
		}
		var v json.RawMessage
		if d.Decode(&v) != nil {
			return "", nil
		}
		var str string
		if json.Unmarshal(v, &str) != nil || string(v) == "null" {
			str = string(v)
		}
		if len(fs) < 100 {
			fs = append(fs, LogField{fmt.Sprint(k), str})
		}
	}
	if _, err := d.Token(); err != nil || d.InputOffset() != int64(len(s)) {
		return "", nil
	}
	for _, k := range []string{"msg", "message", "@m", "@mt", "event"} {
		if i := slices.IndexFunc(fs, func(f LogField) bool { return f.Name == k && f.Value != "" }); i >= 0 {
			return fs[i].Value, fs
		}
	}
	return "", fs
}

const levelNames = `emerg|emergency|alert|fatal|panic|critical|crit|severe|error|err|eror|fail|warning|warn|wrn|notice|note|information|info|inf|debug|dbg|trace|trc|verbose|log`

// Where programs write a line's level: level=warn; [error] or (error);
// error: at the start; or a word in capitals near the start.
var (
	levelKey  = regexp.MustCompile(`(?i)(?:^|[\s,{])(?:level|lvl|severity)=["']?(` + levelNames + `)\b`)
	levelWord = regexp.MustCompile(`(?i:[\[(<](` + levelNames + `)[\])>])|^(?i:(` + levelNames + `)):|\b(` + strings.ToUpper(levelNames) + `)\b`)
)

const levelWithin = 100 // characters: later, a word is part of the message

// levelOf is what a line says about itself: error, warning or info, or ""
// when it doesn't. Where it was written (stderr) says nothing: many
// programs write everything there.
func levelOf(s string) string {
	if _, fs := jsonLine(s); fs != nil {
		for _, f := range fs {
			switch strings.ToLower(f.Name) {
			case "level", "lvl", "severity", "@l", "loglevel", "log.level", "levelname":
				return levelNamed(f.Value)
			}
		}
		return ""
	}
	if len(s) > 400 {
		s = s[:400]
	}
	if m := levelKey.FindStringSubmatch(s); m != nil {
		return levelNamed(m[1])
	}
	if len(s) > levelWithin {
		s = s[:levelWithin]
	}
	if m := levelWord.FindStringSubmatch(s); m != nil {
		return levelNamed(m[1] + m[2] + m[3])
	}
	return ""
}

func levelNamed(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if n, err := strconv.Atoi(s); err == nil {
		switch { // bunyan and pino: 30 is info; syslog: 3 is error
		case n >= 50 || n >= 0 && n <= 3:
			return "error"
		case n >= 40 || n == 4:
			return "warning"
		}
		return "info"
	}
	switch s {
	case "emerg", "emergency", "alert", "fatal", "panic", "dpanic", "critical", "crit", "severe", "error", "err", "eror", "fail":
		return "error"
	case "warning", "warn", "wrn":
		return "warning"
	case "":
		return ""
	}
	return "info"
}
