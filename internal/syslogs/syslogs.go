// Package syslogs reads the system's log, the systemd journal, for System ›
// Logs and pkr logs (Phase 23), and keeps it across restarts when asked.
package syslogs

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// ErrInput is a filter that can't be used; ErrRefused a change that can't
// be made.
var (
	ErrInput   = errors.New("invalid")
	ErrRefused = errors.New("refused")
)

// Message is err's text without the prefix of the errors above.
func Message(err error) string {
	return strings.TrimPrefix(strings.TrimPrefix(err.Error(), ErrInput.Error()+": "), ErrRefused.Error()+": ")
}

// Host runs journalctl and looks at its folder.
type Host interface {
	sys.Runner
	Stream(ctx context.Context, stdin io.Reader, stdout io.Writer, name string, args ...string) error
}

// Manager reads the log.
type Manager struct {
	Host Host
	// Longest is how long one read may take (default a minute).
	Longest time.Duration
	Now     func() time.Time

	mu      sync.Mutex
	changes sync.Mutex
	about   *About
	aboutAt time.Time
}

const (
	pageLines = 200      // a page, unless asked otherwise
	mostLines = 1000     // the most of a page
	mostText  = 16 << 10 // of one message
	mostBytes = 20 << 20 // of a download
	mostRaw   = 4 << 20  // of one line of journalctl's JSON
)

// Levels, as the page and pkr name them.
const (
	Error   = "error"
	Warning = "warning"
	Info    = "info"
	All     = "all"
)

// Filter is which lines to read.
type Filter struct {
	Level   string    // error, warning (and errors) or all (the default)
	Service string    // smb or smb.service; kernel: the kernel's lines
	Boot    string    // 0 (the default: since the last start), -1 (before it) or all
	Since   time.Time //
	Until   time.Time // itself included
	Text    string    // found anywhere in the message or the program's name, upper or lower case
	Limit   int
	// Before is a line's ID: only what comes after it in the answer that
	// had it, so the older lines, also those of the same moment.
	Before string
}

// Line is one line of the log.
type Line struct {
	// ID is the line's own (journald's cursor): the same line has the same
	// ID in every answer.
	ID      string    `json:"id"`
	Time    time.Time `json:"time"`
	Level   string    `json:"level"`   // error, warning or info
	Service string    `json:"service"` // kernel, or a service or program
	Unit    string    `json:"unit,omitempty"`
	Program string    `json:"program,omitempty"`
	PID     int       `json:"pid,omitempty"`
	Message string    `json:"message"`
	Kernel  bool      `json:"kernel,omitempty"`
	// Disk is the disk a kernel line since the last start names (sde),
	// filled in by the API when that disk is there, with its pool.
	Disk string `json:"disk,omitempty"`
	Pool string `json:"pool,omitempty"`
	Bay  string `json:"bay,omitempty"` // the disk's place in the enclosure
	boot string
}

// Page is lines, newest first.
type Page struct {
	Lines []Line `json:"lines"`
	// More: older lines match too.
	More bool `json:"more"`
	// Note says why there's nothing to read (no log from before the start).
	Note string `json:"note,omitempty"`
}

// About is the log itself.
type About struct {
	// Kept: the log is kept across restarts.
	Kept bool `json:"kept"`
	// Volatile: journald is set to keep it in memory, in this file.
	Volatile string    `json:"volatile,omitempty"`
	Oldest   time.Time `json:"oldest,omitzero"`
	Started  time.Time `json:"started,omitzero"` // the last start
	Boots    int       `json:"boots"`
	Size     string    `json:"size,omitempty"`
	// Services are the services in the log, and the programs that logged on
	// their own (sudo, postfix).
	Services []string `json:"services"`
	TimeZone string   `json:"time_zone"`
	units    []string // of Services, the ones that are services
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

func inputErr(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInput}, a...)...)
}

func (f Filter) query() (sys.JournalQuery, error) {
	q := sys.JournalQuery{Lines: f.Limit, Priority: -1, Text: f.Text}
	switch f.Level {
	case "", All:
	case Error:
		q.Priority = 3
	case Warning:
		q.Priority = 4
	default:
		return q, inputErr("the level is error, warning or all, not %q", f.Level)
	}
	switch f.Boot {
	case "", "0":
	case "all":
		q.AnyBoot = true
	default:
		n, err := strconv.Atoi(f.Boot)
		if err != nil || n > 0 || n < -100 {
			return q, inputErr("the start is 0 (the last one), -1 (the one before) and so on, or all, not %q", f.Boot)
		}
		q.Boot = n
	}
	switch f.Service {
	case "":
	case "kernel", "Kernel":
		q.Kernel = true
	default:
		q.Unit = f.Service
		if !strings.HasSuffix(q.Unit, ".service") {
			q.Unit += ".service"
		}
		if !sys.JournalUnit(q.Unit) {
			return q, inputErr("%q isn't a service's name", f.Service)
		}
	}
	if f.Text != "" && !sys.JournalText(f.Text) {
		return q, inputErr("the text to find is one line of at most 200 characters")
	}
	if !f.Since.IsZero() {
		if f.Since.Unix() < 0 {
			return q, inputErr("that time is too long ago")
		}
		q.Since = sys.JournalTime(f.Since.UnixMicro())
	}
	if !f.Until.IsZero() {
		if f.Until.Unix() < 0 {
			return q, inputErr("that time is too long ago")
		}
		q.Until = sys.JournalTime(f.Until.UnixMicro())
	}
	if !f.Since.IsZero() && !f.Until.IsZero() && f.Until.Before(f.Since) {
		return q, inputErr("the end is before the beginning")
	}
	return q, nil
}

// Read is a page of the lines that match, newest first.
func (m *Manager) Read(ctx context.Context, f Filter) (*Page, error) {
	if f.Limit == 0 {
		f.Limit = pageLines
	}
	if f.Limit < 1 || f.Limit > mostLines {
		return nil, inputErr("a page is 1 to %d lines", mostLines)
	}
	want := f.Limit
	f.Limit++ // one more tells whether there are older ones
	var lines []Line
	var note string
	var err error
	if f.Before != "" {
		lines, note, err = m.before(ctx, f)
	} else {
		lines, note, err = m.read(ctx, f, 0)
	}
	if err != nil {
		return nil, err
	}
	p := &Page{Lines: lines, Note: note}
	if len(lines) > want {
		p.Lines, p.More = lines[:want], true
	}
	return p, nil
}

// before reads the lines after f.Before, newest first. journalctl can start
// at a moment, or at a line but then without since: so it's asked for that
// moment, and for more until the line itself is among them.
func (m *Manager) before(ctx context.Context, f Filter) ([]Line, string, error) {
	us, ok := sys.JournalCursorTime(f.Before)
	if !ok {
		return nil, "", inputErr("before is a line's id")
	}
	at := time.UnixMicro(us)
	if f.Until.IsZero() || f.Until.After(at) {
		f.Until = at
	}
	if f.Until.Before(f.Since) {
		return []Line{}, "", nil
	}
	want := f.Limit
	for f.Limit = 2 * want; ; f.Limit = min(4*f.Limit, sys.JournalMost) {
		lines, note, err := m.read(ctx, f, 0)
		if err != nil {
			return nil, "", err
		}
		all := len(lines) < f.Limit
		i := slices.IndexFunc(lines, func(l Line) bool { return l.ID == f.Before })
		if i < 0 && all { // it's gone from the log since
			i = slices.IndexFunc(lines, func(l Line) bool { return l.Time.Before(at) }) - 1
			if i < -1 {
				return []Line{}, note, nil
			}
		}
		if (i >= 0 || all) && (all || len(lines)-i-1 >= want) {
			return lines[i+1:], note, nil
		}
		if f.Limit == sys.JournalMost {
			return nil, "", fmt.Errorf("%w: too many lines were written at that moment: narrow the time, the service or the level", ErrRefused)
		}
	}
}

// A service by the name people know it by, and what it's called on EL or
// Debian: the journal knows only the real name, not a unit's aliases.
var alsoCalled = map[string][]string{
	"smb": {"smbd"}, "samba": {"smb", "smbd"}, "smbd": {"smb"}, "nmb": {"nmbd"}, "nmbd": {"nmb"},
	"nfs": {"nfs-server"}, "nfs-kernel-server": {"nfs-server"}, "ssh": {"sshd"}, "sshd": {"ssh"},
	"avahi": {"avahi-daemon"}, "tailscale": {"tailscaled"}, "zerotier": {"zerotier-one"}, "cron": {"crond"}, "crond": {"cron"},
}

// After is the oldest n lines after the one with this ID that the kernel
// wrote, or systemd wrote about its units, oldest first. When that line
// can't be used (another system's, a journal journalctl can't find it in),
// it reads on from the moment instead.
func (m *Manager) After(ctx context.Context, id string, at time.Time, n int) ([]Line, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	read := func(args []string) ([]Line, error) {
		c := &collector{lines: []Line{}}
		err := m.Host.Stream(ctx, nil, c, "journalctl", args...)
		c.end()
		return c.lines, err
	}
	if sys.JournalCursor(id) {
		lines, err := read(sys.JournalAfterArgs(id, "", n))
		var ee *sys.ExitError
		if !errors.As(err, &ee) || at.IsZero() || ctx.Err() != nil {
			return lines, err
		}
	}
	if at.IsZero() {
		return nil, inputErr("no line to read on from")
	}
	return read(sys.JournalAfterArgs("", sys.JournalTime(at.UnixMicro()+1), n))
}

// Newest is the log's newest line of any kind; none in an empty log.
func (m *Manager) Newest(ctx context.Context) (Line, bool, error) {
	lines, err := m.run(ctx, ctx, sys.JournalQuery{Lines: 1, AnyBoot: true, Priority: -1}, 0, time.Minute)
	if err != nil || len(lines) == 0 {
		return Line{}, false, err
	}
	return lines[0], true, nil
}

// Boot is the start of the system the line is from, as journald names it.
func (l Line) Boot() string { return l.boot }

// CurrentBoot is the system's present start, by the same name; "" when it
// can't be told.
func CurrentBoot(h sys.Runner) string {
	b, err := h.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.ReplaceAll(strings.TrimSpace(string(b)), "-", "")
}

// named is the service f means, by the name it has in this log.
func (m *Manager) named(ctx context.Context, service string) string {
	name := strings.TrimSuffix(service, ".service")
	others := alsoCalled[name]
	if len(others) == 0 {
		return service
	}
	a, err := m.About(ctx)
	if err != nil || slices.Contains(a.units, name) {
		return service
	}
	for _, o := range others {
		if slices.Contains(a.units, o) {
			return o
		}
	}
	return service
}

// mostPrograms is how many programs one search or service may add.
const mostPrograms = 100

// read reads the lines that match f, newest first; bytes limits how much
// text is kept (0: no limit). A service's lines include those of programs
// with its name that another one ran (cron's postfix/postdrop), and a text
// is also looked for in the programs' names: journalctl's --grep sees only
// the message, so those are read apart and put in between.
func (m *Manager) read(ctx context.Context, f Filter, bytes int) ([]Line, string, error) {
	f.Service = m.named(ctx, f.Service)
	q, err := f.query()
	if err != nil {
		return nil, "", err
	}
	if !q.AnyBoot && q.Boot < 0 {
		a, err := m.About(ctx)
		if err != nil {
			return nil, "", err
		}
		if a.Boots <= -q.Boot {
			if !a.Kept {
				return []Line{}, "There's no log from before the last start: this system keeps its log in memory only.", nil
			}
			return []Line{}, "The log doesn't go back that far.", nil
		}
	}
	longest := m.Longest
	if longest == 0 {
		longest = time.Minute
	}
	tctx, cancel := context.WithTimeout(ctx, longest)
	defer cancel()
	var also []string // programs whose name has the text
	if q.Unit != "" || q.Text != "" {
		programs, err := m.programs(tctx)
		if err != nil && tctx.Err() == nil {
			return nil, "", err
		}
		name := strings.TrimSuffix(q.Unit, ".service")
		for _, p := range programs {
			if q.Unit != "" && (p == name || strings.HasPrefix(p, name+"/")) && len(q.Programs) < mostPrograms {
				q.Programs = append(q.Programs, p)
			}
			if q.Text != "" && strings.Contains(strings.ToLower(p), strings.ToLower(q.Text)) && len(also) < mostPrograms {
				also = append(also, p)
			}
		}
	}
	lines, err := m.run(ctx, tctx, q, bytes, longest)
	if err != nil || len(also) == 0 {
		return lines, "", err
	}
	q.Text, q.Only = "", also
	more, err := m.run(ctx, tctx, q, bytes, longest)
	if err != nil {
		return nil, "", err
	}
	return merge(lines, more, q.Lines, bytes), "", nil
}

// merge puts two reads of the same time together, newest first, each line
// once. Each read holds the newest lines it matched, so what the limits
// leave has no gaps.
func merge(a, b []Line, most, bytes int) []Line {
	seen := make(map[string]bool, len(a))
	for _, l := range a {
		seen[l.ID] = true
	}
	all := append(a, slices.DeleteFunc(b, func(l Line) bool { return seen[l.ID] })...)
	slices.SortStableFunc(all, func(x, y Line) int {
		// of one moment in the journal's own order: the same in every answer
		return cmp.Or(y.Time.Compare(x.Time), cmp.Compare(sys.JournalCursorSeq(y.ID), sys.JournalCursorSeq(x.ID)))
	})
	if len(all) > most {
		all = all[:most]
	}
	size := 0
	for i, l := range all {
		if size += len(l.Message) + 60; bytes > 0 && size > bytes {
			return all[:i+1]
		}
	}
	return all
}

// run runs journalctl once. ctx is the request's, tctx the same with the
// time a read may take.
func (m *Manager) run(ctx, tctx context.Context, q sys.JournalQuery, bytes int, longest time.Duration) ([]Line, error) {
	tctx, cancel := context.WithCancel(tctx)
	defer cancel()
	c := &collector{most: bytes, lines: []Line{}, full: cancel}
	err := m.Host.Stream(tctx, nil, c, "journalctl", sys.JournalArgs(q)...)
	c.end()
	var ee *sys.ExitError
	switch {
	case c.isFull:
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case tctx.Err() != nil:
		return nil, fmt.Errorf("%w: reading the log took longer than %s, so it was stopped: narrow the time, the service or the level", ErrRefused, longest)
	case errors.As(err, &ee) && ee.Code == 1 && q.Text != "" && len(c.lines) == 0 && strings.TrimSpace(ee.Stderr) == "":
		// journalctl --grep found nothing
	case err != nil:
		return nil, err
	}
	return c.lines, nil
}

// collector takes journalctl's JSON, a line each, as it comes.
type collector struct {
	buf    bytes.Buffer
	skip   bool // inside a line that's too long
	lines  []Line
	size   int
	most   int
	isFull bool
	full   func()
}

func (c *collector) Write(p []byte) (int, error) {
	n := len(p)
	if c.isFull {
		return n, nil
	}
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		part := p
		if i >= 0 {
			part = p[:i]
		}
		if !c.skip {
			if c.buf.Len()+len(part) > mostRaw {
				c.skip = true
				c.buf.Reset()
			} else {
				c.buf.Write(part)
			}
		}
		if i < 0 {
			break
		}
		c.end()
		c.skip = false
		p = p[i+1:]
	}
	return n, nil
}

func (c *collector) end() {
	defer c.buf.Reset()
	if c.isFull {
		return
	}
	l, ok := parse(c.buf.Bytes())
	if !ok {
		return
	}
	c.lines = append(c.lines, l)
	if c.size += len(l.Message) + 60; c.most > 0 && c.size > c.most {
		c.isFull = true
		c.full()
	}
}

// field is a value of the journal's JSON: a string, a list of bytes when
// it isn't plain text, null when it was too long, or several of these.
func field(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var b []int
	if json.Unmarshal(raw, &b) == nil {
		out := make([]byte, len(b))
		for i, n := range b {
			out[i] = byte(n)
		}
		return string(out)
	}
	var many []json.RawMessage
	if json.Unmarshal(raw, &many) == nil && len(many) > 0 {
		return field(many[0])
	}
	return ""
}

// color codes (ESC [ … m and the like) some programs write, and other
// control characters: they'd garble the page and a terminal.
var escapes = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")

func clean(s string) string {
	s = escapes.ReplaceAllString(strings.ToValidUTF8(s, "\uFFFD"), "")
	s = strings.Map(func(r rune) rune {
		if r < ' ' && r != '\n' && r != '\t' || r >= 0x7f && r < 0xa0 {
			return -1
		}
		return r
	}, s)
	s = strings.TrimRight(s, "\n")
	if len(s) > mostText {
		s = strings.ToValidUTF8(s[:mostText], "") + " … (cut: the message is longer)"
	}
	return s
}

func parse(b []byte) (Line, bool) {
	if len(b) == 0 || b[0] != '{' {
		return Line{}, false
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(b, &raw) != nil {
		return Line{}, false
	}
	get := func(k string) string {
		if v, ok := raw[k]; ok {
			return field(v)
		}
		return ""
	}
	us, err := strconv.ParseInt(get("__REALTIME_TIMESTAMP"), 10, 64)
	if err != nil {
		return Line{}, false
	}
	l := Line{ID: get("__CURSOR"), Time: time.UnixMicro(us).UTC(), Level: Info, Message: clean(get("MESSAGE")), Program: clean(get("SYSLOG_IDENTIFIER")), boot: get("_BOOT_ID")}
	if l.Program == "" {
		l.Program = clean(get("_COMM"))
	}
	l.PID, _ = strconv.Atoi(get("_PID"))
	if p, err := strconv.Atoi(get("PRIORITY")); err == nil {
		switch {
		case p <= 3:
			l.Level = Error
		case p == 4:
			l.Level = Warning
		}
	}
	// systemd's own lines are about the unit they name
	if l.Unit = get("UNIT"); l.Unit == "" {
		l.Unit = get("_SYSTEMD_UNIT")
	}
	name, isService := strings.CutSuffix(l.Unit, ".service")
	switch {
	case get("_TRANSPORT") == "kernel":
		l.Kernel, l.Service, l.Unit, l.Program = true, "kernel", "", "kernel"
		// journald's own lines come the same way
		if id := get("SYSLOG_IDENTIFIER"); id != "" && id != "kernel" {
			l.Service, l.Program = clean(id), clean(id)
		}
	case isService && !strings.HasPrefix(name, "user@"):
		l.Service = name
	case l.Program != "":
		l.Service = l.Program
	default:
		l.Service = l.Unit
	}
	return l, true
}

// A disk's name in a kernel line: dev sde, [sde], (sde1), nvme0n1p2.
var diskName = regexp.MustCompile(`\b(sd[a-z]{1,3}|vd[a-z]{1,2}|nvme[0-9]+n[0-9]+)(?:p?[0-9]+)?\b`)

// DiskIn is the disk a kernel line names, if any.
func (l Line) DiskIn() string {
	if !l.Kernel {
		return ""
	}
	if m := diskName.FindStringSubmatch(l.Message); m != nil {
		return m[1]
	}
	return ""
}

// Text is the line as a download and pkr logs show it, in loc.
func (l Line) Text(loc *time.Location) string {
	who := l.Service
	if l.Program != "" && l.Program != l.Service {
		who += " " + l.Program
	}
	if l.PID > 0 {
		who += "[" + strconv.Itoa(l.PID) + "]"
	}
	s := l.Time.In(loc).Format("2006-01-02 15:04:05") + " "
	if l.Level != Info {
		s += strings.ToUpper(l.Level) + " "
	}
	return s + who + ": " + strings.ReplaceAll(l.Message, "\n", "\n    ")
}

// Download writes the lines that match, oldest first: the newest 50,000,
// or 20 MB of them.
func (m *Manager) Download(ctx context.Context, f Filter, loc *time.Location, start func(), w io.Writer) error {
	f.Limit = sys.JournalMost
	lines, note, err := m.read(ctx, f, mostBytes)
	if err != nil {
		return err
	}
	start()
	b := bufio.NewWriter(w)
	if note != "" {
		fmt.Fprintln(b, "# "+note)
	}
	if len(lines) == sys.JournalMost || cut(lines) {
		fmt.Fprintf(b, "# Only the newest %d lines: older ones match too.\n", len(lines))
	}
	for _, l := range slices.Backward(lines) {
		fmt.Fprintln(b, l.Text(loc))
	}
	return b.Flush()
}

func cut(lines []Line) bool {
	n := 0
	for _, l := range lines {
		n += len(l.Message) + 60
	}
	return n > mostBytes
}

// ---- the log itself ---------------------------------------------------------

type bootEntry struct {
	First int64 `json:"first_entry"`
	Last  int64 `json:"last_entry"`
}

// About is what the log holds and whether it's kept across restarts. It's
// remembered for a minute: counting the starts reads through the log.
func (m *Manager) About(ctx context.Context) (*About, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.about != nil && m.now().Sub(m.aboutAt) < time.Minute && m.now().After(m.aboutAt) {
		c := *m.about
		return &c, nil
	}
	a := &About{Services: []string{}, TimeZone: tz.Name()}
	out, err := m.Host.Run(ctx, "journalctl", sys.JournalBootsArgs...)
	if err != nil {
		return nil, fmt.Errorf("reading the log: %w", err)
	}
	var boots []bootEntry
	if i := bytes.IndexByte(out, '['); i >= 0 {
		_ = json.Unmarshal(out[i:], &boots)
	}
	a.Boots = len(boots)
	if len(boots) > 0 {
		a.Oldest = time.UnixMicro(boots[0].First).UTC()
		a.Started = time.UnixMicro(boots[len(boots)-1].First).UTC()
	}
	if out, err := m.Host.Run(ctx, "journalctl", sys.JournalSizeArgs...); err == nil {
		if s := diskUsage.FindSubmatch(out); s != nil {
			a.Size = string(s[1]) + " " + string(s[2]) + "B"
		}
	}
	seen := map[string]bool{}
	for _, args := range sys.JournalUnitsArgs {
		out, err := m.Host.Run(ctx, "journalctl", args...)
		if err != nil {
			continue
		}
		for _, u := range strings.Fields(string(out)) {
			n, ok := strings.CutSuffix(u, ".service")
			// a job's log is on Jobs; a login's lines go by its program
			if ok && sys.JournalUnit(u) && !strings.HasPrefix(n, "packrat-job-") && !strings.HasPrefix(n, "user@") && !strings.HasPrefix(n, "user-runtime-dir@") && !strings.HasPrefix(n, "run-") {
				seen[n] = true
			}
		}
	}
	for n := range seen {
		a.units = append(a.units, n)
	}
	if ps, err := m.programs(ctx); err == nil {
		for _, p := range ps {
			// postfix/postdrop is one of postfix's
			if p, _, _ = strings.Cut(p, "/"); p != "kernel" && sys.JournalUnit(p+".service") {
				seen[p] = true
			}
		}
	}
	for n := range seen {
		a.Services = append(a.Services, n)
	}
	slices.Sort(a.Services)
	a.Kept, a.Volatile = m.kept()
	m.about, m.aboutAt = a, m.now()
	c := *a
	return &c, nil
}

// programs are the names programs logged under.
func (m *Manager) programs(ctx context.Context) ([]string, error) {
	out, err := m.Host.Run(ctx, "journalctl", sys.JournalProgramsArgs...)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(strings.Split(string(out), "\n"), func(s string) bool { return !sys.JournalProgram(s) }), nil
}

var diskUsage = regexp.MustCompile(`take up ([0-9.]+) ?([KMGT]?)B?`)

// kept: journald keeps the log on disk when its folder there holds one.
// volatile is the settings file that says to keep it in memory.
func (m *Manager) kept() (bool, string) {
	files := []string{"/etc/systemd/journald.conf"}
	for _, g := range []string{"/usr/lib/systemd/journald.conf.d/*.conf", "/etc/systemd/journald.conf.d/*.conf"} {
		more, _ := m.Host.Glob(g)
		slices.Sort(more)
		files = append(files, more...)
	}
	storage, from := "", ""
	for _, f := range files {
		b, err := m.Host.ReadFile(f)
		if err != nil {
			continue
		}
		for _, l := range strings.Split(string(b), "\n") {
			if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && strings.TrimSpace(k) == "Storage" {
				storage, from = strings.TrimSpace(v), f
			}
		}
	}
	if storage == "volatile" || storage == "none" {
		return false, from
	}
	dirs, _ := m.Host.Glob(sys.JournalDir + "/*")
	return len(dirs) > 0, ""
}

// Change is what keeping the log does, or did.
type Change struct {
	Message  string   `json:"message"`
	Commands []string `json:"commands"`
}

// Keep keeps the log across restarts from now on. dry: only what it would
// do.
func (m *Manager) Keep(ctx context.Context, dry bool) (*Change, error) {
	m.changes.Lock()
	defer m.changes.Unlock()
	switch kept, volatile := m.kept(); {
	case kept:
		return nil, fmt.Errorf("%w: the log is already kept across restarts", ErrRefused)
	case volatile != "":
		return nil, fmt.Errorf("%w: %s says to keep the log in memory (Storage=). Somebody chose that, so Packrat doesn't change it: take that line out first, then run systemctl restart systemd-journald", ErrRefused, volatile)
	}
	c := &Change{Message: "The log is kept across restarts from now on."}
	for _, cmd := range sys.JournalKeepCmds {
		c.Commands = append(c.Commands, strings.Join(cmd, " "))
	}
	if dry {
		return c, nil
	}
	for _, cmd := range sys.JournalKeepCmds {
		if _, err := m.Host.Run(ctx, cmd[0], cmd[1:]...); err != nil {
			return nil, fmt.Errorf("%s: %w", strings.Join(cmd, " "), err)
		}
	}
	m.mu.Lock()
	m.about = nil
	m.mu.Unlock()
	if kept, _ := m.kept(); !kept {
		return nil, fmt.Errorf("the folder %s is there, but journald hasn't moved its log to it: see journalctl -u systemd-journald", sys.JournalDir)
	}
	return c, nil
}
