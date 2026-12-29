package sys

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Reading the systemd journal (Phase 23, System › Logs), and keeping it
// across restarts.

// JournalFields is what journalctl gives of each line.
const JournalFields = "MESSAGE,PRIORITY,_TRANSPORT,_SYSTEMD_UNIT,UNIT,SYSLOG_IDENTIFIER,_COMM,_PID,_BOOT_ID"

// JournalDir makes journald keep the journal on disk when it exists.
const JournalDir = "/var/log/journal"

// JournalMost is the most lines one read may ask for (a download).
const JournalMost = 50000

// JournalKeepCmds keep the journal across restarts from now on, without
// restarting anything: the folder, its owner and rights, and what's in
// memory moved there.
var JournalKeepCmds = [][]string{
	{"mkdir", "-p", JournalDir},
	{"systemd-tmpfiles", "--create", "--prefix", JournalDir},
	{"journalctl", "--flush"},
}

// Reads about the journal itself: the starts it holds, its size, and the
// services that wrote to it or that systemd wrote about.
var (
	JournalBootsArgs = []string{"--no-pager", "-o", "json", "--list-boots"}
	JournalSizeArgs  = []string{"--disk-usage"}
	JournalUnitsArgs = [][]string{{"--no-pager", "-F", "_SYSTEMD_UNIT"}, {"--no-pager", "-F", "UNIT"}}
	// the programs, by the name they log under (postfix/postdrop)
	JournalProgramsArgs = []string{"--no-pager", "-F", "SYSLOG_IDENTIFIER"}
)

// JournalQuery is one read of the journal, newest line first.
type JournalQuery struct {
	Lines    int
	Boot     int    // 0: since the last start, -1: the start before; AnyBoot: all
	AnyBoot  bool   //
	Priority int    // 0–7: this level and worse; -1: all
	Unit     string // a service, such as smb.service
	// Programs: with Unit, also the lines of these programs, whatever
	// service they run in (cron runs postfix/postdrop).
	Programs []string
	// Only: just these programs' lines, on top of every other filter.
	Only   []string
	Kernel bool   // only the kernel's lines
	Since  string // JournalTime
	Until  string // JournalTime, itself included
	Text   string // found as it is, upper or lower case
}

// JournalArgs is journalctl's command line for q. Allowed takes exactly
// what this builds.
func JournalArgs(q JournalQuery) []string {
	a := []string{"--no-pager", "-o", "json", "--all", "--output-fields=" + JournalFields, "-r", "-n", strconv.Itoa(q.Lines)}
	if !q.AnyBoot {
		a = append(a, "-b", strconv.Itoa(q.Boot))
	}
	if q.Priority >= 0 {
		a = append(a, "--priority="+strconv.Itoa(q.Priority))
	}
	for _, p := range q.Only {
		a = append(a, "--identifier="+p)
	}
	if q.Since != "" {
		a = append(a, "--since="+q.Since)
	}
	if q.Until != "" {
		a = append(a, "--until="+q.Until)
	}
	if q.Text != "" {
		a = append(a, "--case-sensitive=no", "--grep="+regexp.QuoteMeta(q.Text))
	}
	if q.Unit != "" {
		// what --unit means, spelled out: matches can't be added to it
		a = append(a, "_SYSTEMD_UNIT="+q.Unit, "+", "_PID=1", "UNIT="+q.Unit, "+", "_UID=0", "OBJECT_SYSTEMD_UNIT="+q.Unit,
			"+", "MESSAGE_ID="+coredump, "_UID=0", "COREDUMP_UNIT="+q.Unit)
		for _, p := range q.Programs {
			a = append(a, "+", "SYSLOG_IDENTIFIER="+p)
		}
	}
	if q.Kernel {
		a = append(a, "_TRANSPORT=kernel")
	}
	return a
}

// JournalAfterArgs reads on from a line: the oldest n lines after the one
// with this cursor (or, without one, from a moment on) that the kernel
// wrote or systemd wrote about its units, oldest first. The log alerts
// read with it (Phase 23), so what they've read is never read again.
func JournalAfterArgs(cursor, since string, n int) []string {
	from := "--after-cursor=" + cursor
	if cursor == "" {
		from = "--since=" + since
	}
	return []string{"--no-pager", "-o", "json", "--all", "--output-fields=" + JournalFields, "-n", "+" + strconv.Itoa(n), from,
		"_TRANSPORT=kernel", "+", "_PID=1"}
}

// JournalCursor: a line's own ID, as journald writes it.
func JournalCursor(c string) bool { return journalCursor.MatchString(c) }

// JournalCursorTime is when the line with this ID was written, in
// microseconds.
func JournalCursorTime(c string) (int64, bool) {
	if !JournalCursor(c) {
		return 0, false
	}
	_, t, _ := strings.Cut(c, ";t=")
	t, _, _ = strings.Cut(t, ";")
	n, err := strconv.ParseInt(t, 16, 64)
	return n, err == nil
}

// JournalCursorSeq is the line's place in the journal, 0 when that isn't
// known.
func JournalCursorSeq(c string) uint64 {
	_, i, _ := strings.Cut(c, ";i=")
	i, _, _ = strings.Cut(i, ";")
	n, _ := strconv.ParseUint(i, 16, 64)
	return n
}

// journalAfter: exactly what JournalAfterArgs builds.
func journalAfter(args []string) bool {
	if len(args) != 11 {
		return false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(args[6], "+"))
	if err != nil || n < 1 || n > JournalMost {
		return false
	}
	if c, ok := strings.CutPrefix(args[7], "--after-cursor="); ok {
		return JournalCursor(c) && slices.Equal(args, JournalAfterArgs(c, "", n))
	}
	t, ok := strings.CutPrefix(args[7], "--since=")
	return ok && journalTime.MatchString(t) && slices.Equal(args, JournalAfterArgs("", t, n))
}

// UnitStateArgs: how a service is doing, for the alert that it failed.
func UnitStateArgs(unit string) []string {
	return []string{"show", "-p", "Id", "-p", "LoadState", "-p", "ActiveState", "-p", "SubState", "-p", "Result", "-p", "NRestarts", "--", unit}
}

// unitState: exactly what UnitStateArgs builds, for a service.
func unitState(name string, args []string) bool {
	return name == "systemctl" && len(args) == 15 && JournalUnit(args[14]) && slices.Equal(args, UnitStateArgs(args[14]))
}

// coredump is the message a crashed program's report has.
const coredump = "fc2e22bc6ee647b6b90729ab34a250b1"

// JournalTime is a moment as journalctl takes it: @seconds.microseconds.
func JournalTime(usec int64) string {
	s := strconv.FormatInt(usec%1e6, 10)
	return "@" + strconv.FormatInt(usec/1e6, 10) + "." + strings.Repeat("0", 6-len(s)) + s
}

var (
	journalUnit = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9:_.@\\-]{0,200}\.service$`)
	journalTime = regexp.MustCompile(`^@[0-9]{1,12}\.[0-9]{6}$`)

	journalCursor = regexp.MustCompile(`^s=[0-9a-f]{32};i=[0-9a-f]{1,16};b=[0-9a-f]{32};m=[0-9a-f]{1,16};t=[0-9a-f]{1,16};x=[0-9a-f]{1,16}$`)
)

// JournalUnit: a service's name, nothing journalctl would take as a
// pattern or an option.
func JournalUnit(u string) bool { return journalUnit.MatchString(u) }

// JournalProgram: the name a program logs under, any text of one line.
func JournalProgram(s string) bool { return len(s) <= 100 && JournalText(s) }

// JournalText: a text to look for, one line of at most 200 bytes.
func JournalText(s string) bool {
	return s != "" && len(s) <= 200 && !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' && r != '\t' || r == 0x7f })
}

// journalRead: reading the journal, with every value checked. It reads
// the arguments back into a query and builds them again: only the exact
// same command line passes.
func journalRead(name string, args []string) bool {
	if name != "journalctl" {
		return false
	}
	if slices.Equal(args, JournalBootsArgs) || slices.Equal(args, JournalSizeArgs) || slices.Equal(args, JournalProgramsArgs) || slices.ContainsFunc(JournalUnitsArgs, func(a []string) bool { return slices.Equal(args, a) }) {
		return true
	}
	if journalAfter(args) {
		return true
	}
	q := JournalQuery{AnyBoot: true, Priority: -1}
	text := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		k, v, _ := strings.Cut(a, "=")
		var err error
		switch {
		case a == "-n" && i+1 < len(args):
			i++
			q.Lines, err = strconv.Atoi(args[i])
		case a == "-b" && i+1 < len(args):
			i++
			q.AnyBoot = false
			q.Boot, err = strconv.Atoi(args[i])
		case k == "--priority":
			q.Priority, err = strconv.Atoi(v)
		case k == "_SYSTEMD_UNIT":
			if !JournalUnit(v) {
				return false
			}
			q.Unit = v
		case k == "SYSLOG_IDENTIFIER", k == "--identifier":
			if !JournalProgram(v) {
				return false
			}
			if k == "--identifier" {
				q.Only = append(q.Only, v)
			} else {
				q.Programs = append(q.Programs, v)
			}
		case k == "--since", k == "--until":
			if !journalTime.MatchString(v) {
				return false
			}
			if k == "--since" {
				q.Since = v
			} else {
				q.Until = v
			}
		case k == "--grep":
			text = v
		case a == "_TRANSPORT=kernel":
			q.Kernel = true
		}
		if err != nil {
			return false
		}
	}
	if q.Lines < 1 || q.Lines > JournalMost || q.Boot > 0 || q.Boot < -100 || q.Priority > 7 {
		return false
	}
	if text != "" {
		// the text as it was before QuoteMeta: unescaped, it must give the
		// same pattern again
		q.Text = unquoteMeta(text)
		if !JournalText(q.Text) {
			return false
		}
	}
	return slices.Equal(args, JournalArgs(q))
}

func unquoteMeta(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// journalWrite: keeping the journal across restarts (JournalKeepCmds).
func journalWrite(name string, args []string) bool {
	return slices.ContainsFunc(JournalKeepCmds, func(c []string) bool { return c[0] == name && slices.Equal(c[1:], args) })
}
