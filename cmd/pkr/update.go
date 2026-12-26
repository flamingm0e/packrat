package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/updates"
)

type updateFlags struct {
	channel, autoSecurity, autoPackrat, autoCheck, restart, window, feed *string
	feedToken                                                            *bool
}

// cmdUpdate shows System › Updates: what dnf or apt offers, the kernel and ZFS
// guard, whether a restart is needed, the settings and the history.
func cmdUpdate(c *client, out *printer, check bool) error {
	var v updates.View
	var body []byte
	var err error
	if check {
		body, err = c.postRaw("/api/v1/updates/check", struct{}{}, &v)
	} else {
		body, err = c.get("/api/v1/updates", &v)
	}
	if err != nil || out.raw(body) {
		return err
	}
	a := v.About
	line := []string{"Packrat " + a.Packrat, a.OS, "kernel " + a.Kernel}
	if a.ZFS != "" {
		z := "OpenZFS " + a.ZFS
		if a.ZFSKind != "" {
			z += " (" + a.ZFSKind + ")"
		}
		line = append(line, z)
	}
	if a.RootFS != "" {
		line = append(line, "root on "+strings.ToUpper(a.RootFS))
	}
	fmt.Println(strings.Join(line, " · "))
	if j := v.Job; j != nil {
		fmt.Printf("\n%s: %s (job %d)\n", j.Title, jobLine(j), j.ID)
	}
	if v.Restart.Needed {
		fmt.Println("\nRestart needed: " + v.Restart.Why)
		switch {
		case v.Restart.Asked:
			fmt.Println("It waits for the maintenance window (" + v.Settings.Describe + ").")
		default:
			fmt.Println("Restart with: pkr update restart now   (or: pkr update restart window)")
		}
	} else if v.Restart.Asked {
		fmt.Println("\nA restart waits for the maintenance window (" + v.Settings.Describe + "). Drop it with: pkr update restart cancel")
	}
	if v.Supported {
		printPackages(v, out)
		if v.Unattended {
			fmt.Println("\nNote: unattended-upgrades is on: it installs updates automatically, beside Packrat and outside the")
			fmt.Println("maintenance window. Turn it off with: sudo dpkg-reconfigure -plow unattended-upgrades (answer No)")
		}
	} else {
		// Packrat releases still install here (Debian, before Phase 8)
		fmt.Println("\nSystem updates aren't supported on this system yet.")
	}
	if rv := v.Release; rv != nil {
		printRelease(rv)
	}
	if k := v.Kernel; k != nil && k.Applies {
		fmt.Println("\nKernel and ZFS: " + k.Message)
	}
	s := v.Settings
	fmt.Println("\nSettings (change with pkr update set)")
	kv := [][2]string{
		{"Security updates automatically", onOff(s.AutoSecurity)},
		{"Packrat releases automatically", onOff(s.AutoPackrat) + " (Stable only)"},
		{"Look for Packrat releases", map[bool]string{true: "automatically (at start, every 6 hours, when System opens)", false: "only when asked (pkr update check)"}[s.AutoCheck]},
	}
	if !v.Supported {
		kv = kv[1:]
	}
	kv = append(kv, [][2]string{
		{"Restart after an update", map[string]string{"ask": "ask me (never automatically)", "window": "in the maintenance window, when one is needed"}[s.Restart]},
		{"Maintenance window", s.Describe + nextWindow(v.NextWindow)},
	}...)
	feed := dash(s.FeedURL)
	if s.Feed == "" {
		feed += " (official)"
	}
	kv = append(kv, [2]string{"Packrat channel", s.Channel}, [2]string{"Release feed", feed})
	out.kv(kv)
	if len(v.History) > 0 {
		fmt.Println("\nHistory")
		rows := [][]string{{"WHEN", "JOB", "WHAT", "RESULT"}}
		for i, h := range v.History {
			if i == 6 {
				break
			}
			rows = append(rows, []string{h.Finished.Local().Format("2 Jan 15:04"), fmt.Sprint(h.ID), h.Title, h.State + ": " + h.Result})
		}
		out.table(rows)
	}
	if v.Undo != "" {
		fmt.Printf("\nThe last update's packages can be put back with: %s (copy of /etc: %s)\n", v.Undo, v.Backup)
	}
	return nil
}

func printPackages(v updates.View, out *printer) {
	fmt.Println("\nSystem packages")
	switch ck := v.Check; {
	case ck == nil:
		fmt.Println("  Not checked yet. Check with: pkr update check")
	case len(ck.Packages) == 0:
		fmt.Printf("  Up to date (checked %s)\n", ago(ck.CheckedAt))
	default:
		from := count(ck.Advisories, "advisory")
		if ck.Advisories == 0 && ck.Security > 0 {
			from = "from the security archive"
		}
		n := 0
		for _, p := range ck.Packages {
			if !p.Held {
				n++
			}
		}
		fmt.Printf("  %s, %d with security fixes (%s) · checked %s\n\n", count(n, "update"), ck.Security, from, ago(ck.CheckedAt))
		rows := [][]string{{"GROUP", "PACKAGE", "FROM", "TO", "WHY"}}
		for _, p := range ck.Packages {
			group := p.Group
			if p.Held {
				group = "held"
			}
			why := []string{}
			for _, ad := range p.Advisories {
				w := ad.ID
				if w == "" {
					why = append(why, "security archive")
					continue
				}
				if ad.Severity != "" {
					w += " (" + strings.ToLower(ad.Severity) + ")"
				} else if ad.Kind != "" {
					w += " (" + ad.Kind + ")"
				}
				why = append(why, w)
			}
			if p.Note != "" {
				why = append(why, p.Note)
			}
			rows = append(rows, []string{group, p.Name, fromVer(p), toVer(p), dash(strings.Join(why, " · "))})
		}
		out.table(rows)
		if n == 0 {
			fmt.Println("\nNothing to install: what's held back installs once an OpenZFS update supports it.")
		} else {
			fmt.Println("\nInstall with: pkr update install system   (or only the security fixes: pkr update install security)")
		}
	}
}

func printRelease(rv *updates.ReleaseView) {
	fmt.Println("\nPackrat")
	running := rv.Running
	if rv.Dev {
		running += " (a development build)"
	}
	if rv.Install == "rpm" || rv.Install == "deb" {
		running += ", from its ." + rv.Install
	}
	fmt.Println("  Running " + running + " · channel " + rv.Channel)
	switch {
	case !rv.Feed:
		fmt.Println("  The release feed is off (pkr update set --feed official)")
	case rv.Error != "":
		fmt.Println("  The release feed has a problem: " + rv.Error)
	case rv.CheckedAt == nil:
		fmt.Println("  Releases not checked since packratd started (pkr update check)")
	case rv.Latest == nil:
		fmt.Println("  No release on the " + rv.Channel + " channel yet")
	case rv.Available:
		fmt.Printf("  Packrat %s is available (released %s, %s)\n", rv.Latest.Version, rv.Latest.Date.Local().Format("2 Jan 2006"), bytes(rv.Latest.Size))
		for _, l := range strings.Split(strings.TrimSpace(rv.Latest.Notes), "\n") {
			if l = plainNotes(strings.TrimSpace(l)); l != "" {
				fmt.Println("    " + l)
			}
		}
		fmt.Println("  Install with: pkr update install packrat")
	default:
		fmt.Println("  Up to date")
	}
	if rv.Installing != "" {
		fmt.Println("  Installing: " + rv.Installing)
	}
	if rv.Previous != "" {
		fmt.Println("  Go back to " + rv.Previous + " with: pkr update install packrat-previous")
	}
}

func nextWindow(t *time.Time) string {
	if t == nil {
		return ""
	}
	return " (next: " + t.Local().Format("Mon 2 Jan 15:04") + ")"
}

func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return t.Local().Format("15:04")
	}
	return t.Local().Format("2 Jan 15:04")
}

// shortVer drops the epoch and the distro tag: 1:3.5.9-3.el10_3 → 3.5.9-3.
func shortVer(v string) string {
	if _, rest, ok := strings.Cut(v, ":"); ok {
		v = rest
	}
	if i := strings.Index(v, ".el"); i > 0 {
		return v[:i]
	}
	return v
}

// cmdUpdateInstall reviews and installs updates as a job.
func cmdUpdateInstall(c *client, out *printer, what, ver string, f poolFlags, mf maintFlags) error {
	if what != "system" && what != "security" && what != "packrat" && what != "packrat-previous" {
		return fmt.Errorf("usage: pkr update install system|security|packrat [VERSION]|packrat-previous [--dry-run] [--yes] [--wait]")
	}
	q := updates.Request{What: what, Version: ver}
	var pl updates.Plan
	if err := c.post("/api/v1/updates/plan", q, &pl); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if out.json && !*f.yes {
		return fmt.Errorf("with --json, add --dry-run to see the plan or --yes to apply it")
	}
	if !out.json {
		switch what {
		case "packrat":
			fmt.Printf("Install Packrat %s\n", pl.Version)
		case "packrat-previous":
			fmt.Printf("Go back to Packrat %s\n", pl.Version)
		default:
			kind := map[string]string{"system": "update", "security": "security update"}[what]
			fmt.Printf("Install %s\n\n", count(len(pl.Packages), kind))
			rows := [][]string{{"PACKAGE", "FROM", "TO"}}
			for _, p := range pl.Packages {
				rows = append(rows, []string{p.Name, fromVer(p), toVer(p)})
			}
			out.table(rows)
		}
		fmt.Println("\nWhat Packrat will run:")
		for _, cmd := range pl.Commands {
			fmt.Println("  " + cmd)
		}
		for _, n := range pl.Notes {
			fmt.Println("\nNote: " + n)
		}
		for _, w := range pl.Warnings {
			fmt.Fprintln(os.Stderr, "\nWarning: "+w)
		}
	}
	if *f.dryRun {
		fmt.Println("\n(dry run: nothing was installed)")
		return nil
	}
	if !*f.yes {
		fmt.Print("\nInstall? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	q.Revision = pl.Revision
	var j jobs.Job
	if err := c.post("/api/v1/updates/apply", q, &j); err != nil {
		return err
	}
	if out.json && !*mf.wait {
		b, _ := json.MarshalIndent(j, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if !out.json {
		fmt.Printf("\nStarted job %d. It keeps going if you close this. Follow it with: pkr job show %d\n", j.ID, j.ID)
	}
	if *mf.wait {
		return waitJob(c, out, j.ID)
	}
	return nil
}

// cmdUpdateRestart restarts now, in the window, or drops a waiting restart.
func cmdUpdateRestart(c *client, out *printer, when string, f poolFlags) error {
	if when != "now" && when != "window" && when != "cancel" {
		return fmt.Errorf("usage: pkr update restart now|window|cancel")
	}
	if when == "now" && !*f.yes {
		if out.json {
			return fmt.Errorf("with --json, add --yes to restart")
		}
		fmt.Print("Restart the NAS now? Shares disconnect and containers stop until it is back. [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	var res updates.RestartResult
	body, err := c.postRaw("/api/v1/updates/restart", updates.RestartRequest{When: when}, &res)
	if err != nil || out.raw(body) {
		return err
	}
	fmt.Println(res.Message)
	if res.Job != nil {
		fmt.Printf("(job %d)\n", res.Job.ID)
	}
	return nil
}

// cmdShutdown turns the NAS off.
func cmdShutdown(c *client, out *printer, f poolFlags) error {
	if !*f.yes {
		if out.json {
			return fmt.Errorf("with --json, add --yes to shut down")
		}
		fmt.Print("Shut the NAS down now? Shares disconnect, containers stop, and it stays off until you turn it on again. [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	var res updates.RestartResult
	body, err := c.postRaw("/api/v1/system/shutdown", struct{}{}, &res)
	if err != nil || out.raw(body) {
		return err
	}
	fmt.Println(res.Message)
	if res.Job != nil {
		fmt.Printf("(job %d)\n", res.Job.ID)
	}
	return nil
}

var reWindow = regexp.MustCompile(`^(daily|sun|mon|tue|wed|thu|fri|sat)\s+([0-9]{2}:[0-9]{2})\s*[-–]\s*([0-9]{2}:[0-9]{2})$`)

// cmdUpdateSet changes updates.toml.
func cmdUpdateSet(c *client, out *printer, uf updateFlags) error {
	var q updates.SettingsChange
	onoff := func(name, v string) (*bool, error) {
		switch v {
		case "":
			return nil, nil
		case "on":
			b := true
			return &b, nil
		case "off":
			b := false
			return &b, nil
		}
		return nil, fmt.Errorf("--%s is on or off", name)
	}
	var err error
	if q.AutoSecurity, err = onoff("auto-security", *uf.autoSecurity); err != nil {
		return err
	}
	if q.AutoPackrat, err = onoff("auto-packrat", *uf.autoPackrat); err != nil {
		return err
	}
	if q.AutoCheck, err = onoff("auto-check", *uf.autoCheck); err != nil {
		return err
	}
	if *uf.channel != "" {
		q.Channel = uf.channel
	}
	if *uf.restart != "" {
		q.Restart = uf.restart
	}
	if *uf.feed != "" {
		v := *uf.feed
		if v == "official" {
			v = "" // the official feed, also when it changes
		}
		q.Feed = &v
	}
	if *uf.window != "" {
		m := reWindow.FindStringSubmatch(strings.ToLower(strings.TrimSpace(*uf.window)))
		if m == nil {
			return fmt.Errorf(`--window is "DAY HH:MM-HH:MM" (DAY: daily or sun … sat), such as "sun 04:00-06:00"`)
		}
		q.Window = &config.Window{Days: m[1], Start: m[2], End: m[3]}
	}
	if *uf.feedToken {
		tok, err := readSecret("Release feed token (empty: none): ")
		if err != nil {
			return err
		}
		q.FeedToken = &tok
	}
	if q == (updates.SettingsChange{}) {
		return fmt.Errorf("usage: pkr update set [--auto-security on|off] [--auto-packrat on|off] [--auto-check on|off]\n       [--restart ask|window] [--window \"sun 04:00-06:00\"] [--channel stable|beta] [--feed URL|official|none] [--feed-token]")
	}
	var s updates.Settings
	body, err := c.postRaw("/api/v1/updates/settings", q, &s)
	if err != nil || out.raw(body) {
		return err
	}
	fmt.Printf("Saved. Security updates automatically: %s · restart: %s · window: %s · channel: %s\n", onOff(s.AutoSecurity), s.Restart, s.Describe, s.Channel)
	return nil
}

// count says "1 update", "3 updates", "2 advisories", "14 days".
func count(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	if strings.HasSuffix(one, "y") && !strings.ContainsAny(one[max(len(one)-2, 0):len(one)-1], "aeiou") {
		return fmt.Sprintf("%d %sies", n, strings.TrimSuffix(one, "y"))
	}
	return fmt.Sprintf("%d %ss", n, one)
}

var (
	mdLink = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^)\s]+)\)`)
	mdCode = regexp.MustCompile("`([^`]+)`")
)

// plainNotes turns a line of release notes (Markdown) into text for a
// terminal: no ** for bold, a link as "text (url)", code without its
// backticks.
func plainNotes(l string) string {
	l = strings.ReplaceAll(l, "**", "")
	l = mdLink.ReplaceAllString(l, "$1 ($2)")
	return mdCode.ReplaceAllString(l, "$1")
}

// toVer is the version a package goes to, or "removed" (Fedora: dnf
// removes it, or another package replaces it).
func toVer(p updates.Package) string {
	if p.Remove {
		return "removed"
	}
	if from, to := shortVer(p.From), shortVer(p.To); from != "" && from == to {
		return noEpoch(p.To) // a rebuild: only the distro tag differs
	}
	return shortVer(p.To)
}

// fromVer is the version a package comes from ("–": new), with its
// distro tag when that's all that changes (Rocky: dbus 1.14.10-6.el10
// to 1.14.10-6.el10_3.1).
func fromVer(p updates.Package) string {
	if from := shortVer(p.From); from != "" && from == shortVer(p.To) {
		return noEpoch(p.From)
	}
	return dash(shortVer(p.From))
}

// noEpoch drops only the epoch: 1:1.14.10-6.el10_3.1 → 1.14.10-6.el10_3.1.
func noEpoch(v string) string {
	if _, rest, ok := strings.Cut(v, ":"); ok {
		return rest
	}
	return v
}
