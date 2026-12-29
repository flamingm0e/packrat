package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/syslogs"
)

// The system's log (Phase 23): pkr logs, the same lines as System › Logs.

type logFlags struct {
	boot, since, until, level, search *string
	follow, kernel                    *bool
	tail                              *int
}

// logMoment reads --since and --until: a time, or how long ago (90m, 24h,
// 7d).
func logMoment(name, s string, now time.Time) (string, error) {
	if s == "" {
		return "", nil
	}
	if d, ok := strings.CutSuffix(s, "d"); ok {
		if n, err := strconv.Atoi(d); err == nil && n > 0 && n <= 3650 {
			return now.AddDate(0, 0, -n).UTC().Format(time.RFC3339Nano), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.Add(-d).UTC().Format(time.RFC3339Nano), nil
	}
	if s[0] < '0' || s[0] > '9' {
		return "", fmt.Errorf(`--%s takes a time ("2026-12-28 14:30") or how long ago (90m, 24h, 7d), not %q`, name, s)
	}
	return s, nil // packratd reads it, in the NAS's time zone
}

func logQuery(service string, f logFlags, now time.Time) (url.Values, error) {
	q := url.Values{}
	set := func(k, v string) {
		if v != "" {
			q.Set(k, v)
		}
	}
	since, err := logMoment("since", *f.since, now)
	if err != nil {
		return nil, err
	}
	until, err := logMoment("until", *f.until, now)
	if err != nil {
		return nil, err
	}
	boot := *f.boot
	if boot == "" && (since != "" || until != "") {
		boot = "all" // a time says where to look, also before the last start
	}
	set("service", service)
	set("level", *f.level)
	set("search", *f.search)
	set("boot", boot)
	set("since", since)
	set("until", until)
	if *f.tail > 0 {
		set("limit", strconv.Itoa(*f.tail))
	}
	return q, nil
}

func cmdLogs(c *client, out *printer, service string, f logFlags) error {
	if *f.follow && (*f.until != "" || *f.boot != "" && *f.boot != "0" && *f.boot != "all") {
		return errors.New("--follow shows new lines: leave out --until, and --boot unless it's all")
	}
	if *f.kernel {
		if service != "" && service != "kernel" {
			return errors.New("--kernel shows the kernel's lines: leave out the service")
		}
		service = "kernel"
	}
	q, err := logQuery(service, f, time.Now())
	if err != nil {
		return err
	}
	var p syslogs.Page
	body, err := c.get("/api/v1/logs?"+q.Encode(), &p)
	if err != nil {
		return err
	}
	if !*f.follow && out.raw(body) {
		return nil
	}
	show := func(lines []syslogs.Line) {
		for _, l := range slices.Backward(lines) {
			if out.json {
				b, _ := json.Marshal(l)
				fmt.Println(string(b))
				continue
			}
			fmt.Println(l.Text(time.Local))
		}
	}
	show(p.Lines)
	if !*f.follow {
		switch {
		case p.Note != "":
			fmt.Fprintln(os.Stderr, p.Note)
		case len(p.Lines) == 0:
			fmt.Fprintln(os.Stderr, "No line matches.")
		case p.More:
			fmt.Fprintf(os.Stderr, "The newest %d lines; older ones match too: --tail N shows more (at most 1000).\n", len(p.Lines))
		}
		return nil
	}
	seen, newest := follower(p.Lines), time.Now().Add(-time.Second)
	if len(p.Lines) > 0 {
		newest = p.Lines[0].Time
	}
	q.Set("limit", "1000")
	failed := 0
	for {
		time.Sleep(2 * time.Second)
		q.Set("since", newest.UTC().Format(time.RFC3339Nano))
		var n syslogs.Page
		if _, err := c.get("/api/v1/logs?"+q.Encode(), &n); err != nil {
			// packratd restarting: a few tries before giving up
			if failed++; failed > 15 {
				return err
			}
			continue
		}
		failed = 0
		fresh := slices.DeleteFunc(slices.Clone(n.Lines), func(l syslogs.Line) bool { return seen[l.ID] })
		if n.More && !out.json {
			fmt.Fprintln(os.Stderr, "… more than 1000 new lines at once: some aren't shown")
		}
		show(fresh)
		if len(n.Lines) > 0 {
			seen, newest = follower(n.Lines), n.Lines[0].Time
		}
	}
}

// follower is which lines were shown already: the next read starts at the
// newest one's time, and gives those of that moment again.
func follower(lines []syslogs.Line) map[string]bool {
	m := map[string]bool{}
	for _, l := range lines {
		m[l.ID] = true
	}
	return m
}

func cmdLogsKeep(c *client, out *printer, f poolFlags) error {
	var plan syslogs.Change
	if err := c.post("/api/v1/logs/keep", map[string]bool{"dry_run": true}, &plan); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(plan, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if out.json && !*f.yes {
		return errors.New("with --json, add --dry-run to see the plan or --yes to apply it")
	}
	if !out.json {
		fmt.Print("Keep the system's log across restarts. Nothing restarts, and the log so far is kept too.\nIt takes at most a tenth of the system disk, never more than 4 GB; the oldest lines go first.\n\n")
		for _, l := range plan.Commands {
			fmt.Println("  $ " + l)
		}
	}
	if *f.dryRun {
		fmt.Println("\nDry run: nothing was changed.")
		return nil
	}
	if !*f.yes {
		fmt.Print("\nKeep the log across restarts? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errors.New("canceled: nothing was changed")
		}
	}
	var done syslogs.Change
	if err := c.post("/api/v1/logs/keep", map[string]bool{"dry_run": false}, &done); err != nil {
		return err
	}
	out.say(done.Message, false)
	return nil
}
