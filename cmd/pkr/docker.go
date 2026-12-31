package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/docker"
)

func getDocker(c *client) (*docker.Overview, []byte, error) {
	var ov docker.Overview
	body, err := c.get("/api/v1/docker", &ov)
	return &ov, body, err
}

func stackState(s docker.Stack) string {
	switch s.State {
	case "none":
		return "no containers"
	case "running", "stopped", "partial":
		return fmt.Sprintf("%s (%d of %d running)", s.State, s.Running, len(s.Containers))
	}
	return s.State
}

// imageWord says what a check found (docker.Container.Update).
func imageWord(s string) string {
	return cmp.Or(map[string]string{"newer": "newer image", "current": "up to date", "pinned": "pinned", "built": "built here", "unchecked": "can't be checked"}[s], "-")
}

func updatesLine(u *docker.Updates) string {
	s := "Newer images: not checked yet"
	if u.Checked != nil || u.Stacks > 0 {
		s = fmt.Sprintf("%d stacks have newer images", u.Stacks)
		if u.Stacks == 1 {
			s = "1 stack has newer images"
		}
	}
	if u.Checked != nil {
		s += " (checked " + u.Checked.Local().Format("2 Jan 15:04") + ")"
	}
	if !u.Daily {
		s += ". The daily check is off"
	}
	return s + ". Check now: pkr stack check"
}

// updateRows is an update's review.
func updateRows(u *docker.UpdatePlan) [][]string {
	rows := [][]string{}
	add := func(k, v string) { rows = append(rows, []string{"  " + k, v}) }
	if len(u.Changes) > 0 {
		add("Newer image", strings.Join(u.Changes, ", "))
	} else {
		add("Newer image", "none known (pkr stack check looks)")
	}
	if len(u.Stays) > 0 {
		add("Others", strings.Join(u.Stays, ", "))
	}
	if u.Snapshot == "" {
		add("Snapshot", "none: "+u.NoSnapshot)
	} else {
		add("Snapshot", u.Snapshot+", just before the new containers start")
		if len(u.NotIn) > 0 {
			add("Not in it", strings.Join(u.NotIn, ", "))
		}
	}
	return rows
}

// updatedLine is a stack's last update.
func updatedLine(name string, u *docker.Updated) string {
	at := u.At.Local().Format("2 Jan 15:04")
	var s string
	switch u.State {
	case "failed":
		what := "The update"
		if u.Auto {
			what = "The automatic update"
		}
		if u.Undo {
			what = "Going back"
		}
		s = what + " of " + at + " didn't come up: " + u.Trouble + ". " + u.Rest
		if u.Left != "" {
			s += " Because " + u.Left + ", Packrat left it as it is."
		}
		for _, l := range u.Log {
			s += "\n  " + l
		}
	case "back":
		s = "It runs its previous images again since " + at + "."
		if u.Auto {
			s = "The automatic update didn't come up (" + u.Trouble + "), so Packrat went back on " + at + ". It won't try this image by itself again; it waits for a newer one."
		}
	default:
		s = "Updated " + at + "."
	}
	if len(u.Back) > 0 {
		s += "\nGo back to the images from before with: pkr stack rollback " + name
	}
	return s
}

// cmdStackUpdate: pkr stack update <name>… | --all: one job each, which
// run one after the other.
func cmdStackUpdate(c *client, out *printer, names []string, all bool, f poolFlags, wait bool) error {
	if (len(names) == 0) == !all {
		return fmt.Errorf("usage: pkr stack update <name>… | --all")
	}
	if all {
		ov, _, err := getDocker(c)
		if err != nil {
			return err
		}
		for _, s := range ov.Stacks {
			switch {
			case !s.Managed || s.Update != "newer":
			case s.Running == 0:
				if !out.json {
					fmt.Println("Left out: " + s.Name + " is stopped. Update it with: pkr stack redeploy " + s.Name)
				}
			case s.Job != nil:
				if !out.json {
					fmt.Printf("Left out: job %d is working on %s\n", s.Job.ID, s.Name)
				}
			default:
				names = append(names, s.Name)
			}
		}
		if len(names) == 0 {
			if out.json {
				fmt.Println("[]")
			} else {
				fmt.Println("No running stack has a newer image. Look again with: pkr stack check")
			}
			return nil
		}
	}
	var pls []docker.Plan
	for _, n := range names {
		var pl docker.Plan
		if err := c.post("/api/v1/docker/plan", docker.Request{Action: "redeploy", Name: n}, &pl); err != nil {
			return fmt.Errorf("%s: %w", n, err)
		}
		pls = append(pls, pl)
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pls, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	unmute, err := jsonChange(out, *f.yes)
	if err != nil {
		return err
	}
	defer unmute()
	fmt.Println("Update, one after the other. If one doesn't come up, the rest still go on.")
	for _, pl := range pls {
		fmt.Println("\n" + pl.Name)
		out.table(updateRows(pl.Update))
		for _, w := range pl.Warnings {
			fmt.Fprintln(os.Stderr, "  Warning: "+w)
		}
		for _, cmd := range pl.Commands {
			fmt.Println("  " + cmd)
		}
	}
	if *f.dryRun {
		fmt.Println("\n(dry run: nothing was changed)")
		return nil
	}
	if !*f.yes {
		fmt.Printf("\nUpdate %s? [y/N] ", strings.Join(names, ", "))
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	res := []docker.Result{}
	var failed []string
	for _, pl := range pls {
		var r docker.Result
		if err := c.post("/api/v1/docker/apply", docker.Request{Action: "redeploy", Name: pl.Name, Revision: pl.Revision}, &r); err != nil {
			fmt.Fprintln(os.Stderr, pl.Name+": "+err.Error())
			failed = append(failed, pl.Name)
			continue
		}
		res = append(res, r)
		fmt.Printf("Started job %d (%s)\n", r.Job.ID, r.Job.Title)
	}
	unmute()
	if out.json {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
	}
	if wait {
		for _, r := range res {
			j, err := followJob(c, out, r.Job.ID)
			if err != nil {
				return err
			}
			if !jobSucceeded(j) {
				failed = append(failed, r.Plan.Name)
			}
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("not updated, or not up afterwards: %s", strings.Join(failed, ", "))
	}
	return nil
}

// autoLine says what an automatic update of the stack does.
func autoLine(ov *docker.Overview, s docker.Stack) string {
	l := "updates by itself in the maintenance window"
	if ov.Updates != nil && ov.Updates.Window != "" {
		l += " (" + ov.Updates.Window + ")"
	}
	l += ", when there's a newer image and it runs. "
	switch {
	case s.Database:
		return l + "It has a database: if an update doesn't come up, Packrat warns you and leaves it as it is, because going back could harm the data."
	case s.NoBack != "":
		return l + "If an update doesn't come up, Packrat warns you and can't go back: " + s.NoBack + "."
	}
	return l + "If an update doesn't come up, Packrat goes back to the previous images once, and warns you."
}

// cmdStackAuto: pkr stack auto-update <name> on|off.
func cmdStackAuto(c *client, out *printer, args []string) error {
	if len(args) != 2 || args[1] != "on" && args[1] != "off" {
		return fmt.Errorf("usage: pkr stack auto-update <name> on|off")
	}
	name, on := args[0], args[1] == "on"
	var res map[string]any
	if err := c.post("/api/v1/docker/updates/auto", map[string]any{"name": name, "on": on}, &res); err != nil {
		return err
	}
	if out.json {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if !on {
		fmt.Println(name + " doesn't update by itself. Update it with: pkr stack redeploy " + name)
		return nil
	}
	ov, _, err := getDocker(c)
	if err != nil {
		return err
	}
	for _, s := range ov.Stacks {
		if s.Name == name {
			fmt.Println(name + " " + autoLine(ov, s))
		}
	}
	return nil
}

// cmdStackCheck: pkr stack check [daily on|off].
func cmdStackCheck(c *client, out *printer, args []string) error {
	switch a := strings.Join(args, " "); a {
	case "":
	case "daily on", "daily off":
		daily := args[1]
		if err := c.post("/api/v1/docker/updates/daily", map[string]bool{"on": daily == "on"}, nil); err != nil {
			return err
		}
		fmt.Println("The daily check for newer images is " + daily + ".")
		return nil
	default:
		return fmt.Errorf("usage: pkr stack check [daily on|off]")
	}
	var ov docker.Overview
	if err := c.post("/api/v1/docker/updates/check", map[string]any{}, &ov); err != nil {
		return err
	}
	if out.json {
		b, _ := json.MarshalIndent(ov, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	rows := [][]string{{"STACK", "IMAGE", "REGISTRY"}}
	var notes []string
	for _, s := range ov.Stacks {
		if !s.Managed {
			continue
		}
		for _, ct := range s.Containers {
			rows = append(rows, []string{s.Name, ct.Image, imageWord(ct.Update)})
			if ct.UpdateNote != "" {
				notes = append(notes, ct.Image+": "+ct.UpdateNote)
			}
		}
	}
	if len(rows) == 1 {
		fmt.Println("Packrat manages no stacks with containers, so there's nothing to check.")
		return nil
	}
	out.table(rows)
	for _, n := range notes {
		fmt.Println("\n" + n)
	}
	if ov.Updates != nil && ov.Updates.Stacks > 0 {
		fmt.Println("\nUpdate a stack with: pkr stack redeploy <name>, or all of them with: pkr stack update --all")
	}
	return nil
}

func cmdDocker(c *client, out *printer) error {
	ov, body, err := getDocker(c)
	if err != nil || out.raw(body) {
		return err
	}
	switch {
	case !ov.Installed:
		fmt.Println("Docker isn't installed. Install it with: pkr system tools install docker")
		return nil
	case !ov.Running:
		fmt.Println("Docker: " + ov.Error + "\nStart it with: pkr docker start")
		return nil
	}
	fmt.Printf("Docker %s · Compose %s · data root %s · %d stacks · %d containers\n\n", ov.Engine, ov.Compose, ov.DataRoot, len(ov.Stacks), ov.Containers)
	rows := [][]string{{"STACK", "STATE", "PACKRAT", "IMAGES", "FOLDER"}}
	for _, s := range ov.Stacks {
		rows = append(rows, []string{s.Name, stackState(s), map[bool]string{true: "managed", false: "found"}[s.Managed], imageWord(s.Update), s.Dir})
	}
	out.table(rows)
	if u := ov.Updates; u != nil {
		fmt.Println("\n" + updatesLine(u))
	}
	for _, s := range ov.Stacks {
		for _, w := range s.Warnings {
			fmt.Fprintln(os.Stderr, "\nWarning ("+s.Name+"): "+w)
		}
	}
	return nil
}

func cmdStackShow(c *client, out *printer, name string) error {
	if name == "" {
		return fmt.Errorf("usage: pkr stack show <name>")
	}
	ov, _, err := getDocker(c)
	if err != nil {
		return err
	}
	for _, s := range ov.Stacks {
		if s.Name != name {
			continue
		}
		if out.json {
			b, _ := json.MarshalIndent(s, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		out.table([][]string{{"Stack", s.Name}, {"Files", strings.Join(s.Files, ", ")}, {"State", stackState(s)},
			{"Packrat", map[bool]string{true: "managed", false: "found (pkr stack adopt " + s.Name + " to manage it)"}[s.Managed]}})
		if s.Job != nil {
			fmt.Printf("\n%s: job %d (pkr job show %d)\n", s.Job.Title, s.Job.ID, s.Job.ID)
		}
		if s.MovedFrom != "" {
			fmt.Printf("\nMoved from %s, which is still there (pkr stack delete-old %s deletes it)\n", s.MovedFrom, s.Name)
		}
		if len(s.Containers) > 0 {
			fmt.Println()
			rows := [][]string{{"CONTAINER", "IMAGE", "REGISTRY", "STATE", "CPU", "MEMORY", "PORTS"}}
			for _, ct := range s.Containers {
				rows = append(rows, []string{ct.Name, ct.Image, imageWord(ct.Update), ct.State, dash(ct.CPU), dash(ct.Memory), dash(ct.Ports)})
			}
			out.table(rows)
			for _, ct := range s.Containers {
				if ct.UpdateNote != "" {
					fmt.Printf("\n%s can't be checked: %s\n", ct.Image, ct.UpdateNote)
				}
			}
			if s.AutoUpdate {
				fmt.Println("\n" + s.Name + " " + autoLine(ov, s))
			}
			if u := s.Updated; u != nil {
				fmt.Println("\n" + updatedLine(s.Name, u))
			}
			if s.Update == "newer" {
				fmt.Println("\nUpdate it with: pkr stack redeploy " + s.Name)
			}
		}
		if len(s.Mounts) > 0 {
			fmt.Println("\nStorage:")
			rows := [][]string{}
			for _, m := range s.Mounts {
				rows = append(rows, []string{"  " + m.Host, map[bool]string{true: "read only", false: "read / write"}[m.ReadOnly], m.Where})
			}
			out.table(rows)
		}
		for _, d := range s.Devices {
			fmt.Printf("\nDevice: %s → %s%s\n", d.Host, d.Service, map[bool]string{true: " (GPU)"}[d.GPU])
		}
		if s.ConfigError != "" {
			fmt.Fprintln(os.Stderr, "\nThe compose file can't be read: "+s.ConfigError)
		}
		for _, w := range s.Warnings {
			fmt.Fprintln(os.Stderr, "\nWarning: "+w)
		}
		var urls []string
		for _, ct := range s.Containers {
			for _, w := range ct.Web {
				urls = append(urls, fmt.Sprintf("%s://%s  (%s)", w.Scheme, net.JoinHostPort(c.nasHost(), strconv.Itoa(w.Port)), ct.Service))
			}
		}
		if len(urls) > 0 {
			fmt.Println("\nOpen: " + strings.Join(urls, "\n      "))
		}
		if len(s.Containers) > 0 {
			fmt.Println("\nShell: " + s.Containers[0].Shell)
		}
		return nil
	}
	return fmt.Errorf("no stack %s (pkr docker lists them)", name)
}

// logsOf is the containers pkr stack logs names: a stack, a stack and some
// of its services, or stack/service (stack/: the whole stack) of any stacks.
func logsOf(args []string) ([]string, error) {
	if len(args) == 0 || args[0] == "" {
		return nil, fmt.Errorf("usage: pkr stack logs <stack> [<service>…], or pkr stack logs <stack/service> <stack/>…")
	}
	of := []string{}
	for i, a := range args {
		switch {
		case strings.Contains(a, "/"):
			of = append(of, a)
		case i > 0 && strings.Contains(args[0], "/"):
			return nil, fmt.Errorf("%s: with containers of several stacks, name each as stack/service (or %s/ for the whole stack)", a, a)
		case i > 0:
			of = append(of, args[0]+"/"+a)
		}
	}
	// the stack alone, or with containers of other stacks: all of it
	if !strings.Contains(args[0], "/") && !slices.ContainsFunc(of, func(o string) bool { return strings.HasPrefix(o, args[0]+"/") }) {
		of = append([]string{args[0]}, of...)
	}
	return of, nil
}

func cmdStackLogs(c *client, out *printer, args []string, f logFlags) error {
	of, err := logsOf(args)
	if err != nil {
		return err
	}
	if *f.follow && *f.until != "" {
		return errors.New("--follow shows new lines: leave out --until")
	}
	q := url.Values{"of": of}
	if *f.since == "start" {
		q.Set("since", "start")
	} else if since, err := logMoment("since", *f.since, time.Now()); err != nil {
		return err
	} else if since != "" {
		q.Set("since", since)
	}
	until, err := logMoment("until", *f.until, time.Now())
	if err != nil {
		return err
	}
	for k, v := range map[string]string{"until": until, "level": *f.level, "search": *f.search} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if *f.tail > 0 {
		q.Set("tail", strconv.Itoa(*f.tail))
	}
	var p docker.LogPage
	body, err := c.get("/api/v1/docker/lines?"+q.Encode(), &p)
	if err != nil {
		if err.Error() == "no such API route" { // a linked system
			return errors.New("the Packrat on that system is older than v1.14.14: update it to read its containers' logs from here")
		}
		return err
	}
	if !*f.follow && out.raw(body) {
		return nil
	}
	st, _ := os.Stdout.Stat()
	color := st != nil && st.Mode()&os.ModeCharDevice != 0 && os.Getenv("NO_COLOR") == ""
	width := 0
	show := func(p docker.LogPage, seen map[string]bool) {
		for _, s := range p.Of {
			width = max(width, len(logName(s.Of, p.Of)))
		}
		for _, l := range p.Lines {
			if seen[l.ID] {
				continue
			}
			if out.json {
				b, _ := json.Marshal(l)
				fmt.Println(string(b))
				continue
			}
			text := l.Text
			if color && l.Color != "" {
				text = l.Color + "\x1b[0m"
			}
			if len(p.Of) > 1 {
				fmt.Printf("%-*s | ", width, logName(l.Of, p.Of))
			}
			fmt.Println(l.Time.UTC().Format(logStamp), text)
		}
	}
	show(p, nil)
	bad := 0
	for _, s := range p.Of {
		switch {
		case s.Error != "":
			bad++
			fmt.Fprintf(os.Stderr, "%s: %s\n", s.Of, s.Error)
		case s.Looked > 0:
			fmt.Fprintf(os.Stderr, "%s: only its newest %d lines were looked through.\n", s.Of, s.Looked)
		case s.Unmarked:
			fmt.Fprintf(os.Stderr, "%s: lines that don't say their level were left out.\n", s.Of)
		}
	}
	if bad == len(p.Of) {
		return errors.New("no log could be read")
	}
	if !*f.follow {
		return nil
	}
	seen := map[string]bool{}
	newest := time.Now().Add(-time.Second)
	next := func(p docker.LogPage) {
		if len(p.Lines) == 0 {
			return
		}
		newest = p.Lines[len(p.Lines)-1].Time
		seen = map[string]bool{}
		for _, l := range p.Lines {
			seen[l.ID] = true
		}
	}
	next(p)
	since := q.Get("since")
	q.Set("tail", "1000")
	failed := 0
	for {
		time.Sleep(2 * time.Second)
		// a little back: containers' lines don't arrive in time order
		cutoff := newest.Add(-logBack)
		// newer spares the NAS a read back to since each time; an older
		// linked system ignores it, so the lines are filtered here too
		q.Set("since", followSince(since, cutoff))
		q.Set("newer", cutoff.UTC().Format(time.RFC3339Nano))
		var n docker.LogPage
		if _, err := c.get("/api/v1/docker/lines?"+q.Encode(), &n); err != nil {
			// packratd restarting: a few tries before giving up
			if failed++; failed > 15 {
				return err
			}
			continue
		}
		failed = 0
		// The NAS resolves start and local dates. Only count a gap if the
		// truncated page did not already reach the overlap.
		for _, l := range n.Lines {
			if !l.Time.Before(cutoff) {
				break
			}
			for i := range n.Of {
				if n.Of[i].Of == l.Of {
					n.Of[i].More = false
				}
			}
		}
		n.Lines = slices.DeleteFunc(n.Lines, func(l docker.LogLine) bool { return l.Time.Before(cutoff) })
		if !out.json && slices.ContainsFunc(n.Of, func(s docker.LogSource) bool { return s.More }) {
			fmt.Fprintln(os.Stderr, "… more than 1000 new lines at once: some aren't shown")
		}
		show(n, seen)
		next(n)
	}
}

// Keep NAS-local times and each container's start on the server. Absolute
// timestamps can be narrowed to the overlap without changing the filter.
func followSince(since string, cutoff time.Time) string {
	if since != "" {
		if at, err := time.Parse(time.RFC3339Nano, since); err != nil || at.After(cutoff) {
			return since
		}
	}
	return cutoff.UTC().Format(time.RFC3339Nano)
}

// logStamp is Docker's own, with all nine digits.
const logStamp = "2006-01-02T15:04:05.000000000Z07:00"

// logBack is how far a follower looks back at each read.
const logBack = 5 * time.Second

// logName is a container's name without its stack's, unless there are
// several stacks.
func logName(of string, all []docker.LogSource) string {
	stack, name, ok := strings.Cut(of, "/")
	if !ok || slices.ContainsFunc(all, func(s docker.LogSource) bool { return !strings.HasPrefix(s.Of, stack+"/") }) {
		return of
	}
	return name
}

// stackFlags: pkr stack create (#128).
type stackFlags struct {
	file, env, template, newDataset, newSubvolume, stacksDir *string
	openPort                                                 *bool
}

func (f stackFlags) request(name, dir string, port int) (docker.Request, error) {
	q := docker.Request{Action: "create", Name: name, Dir: dir, Template: *f.template, Port: port, StacksDir: *f.stacksDir,
		NewDataset: *f.newDataset, NewSubvolume: *f.newSubvolume, OpenPort: *f.openPort}
	if name == "" || dir == "" || (*f.file == "") == (*f.template == "") {
		return q, fmt.Errorf("usage: pkr stack create <name> --dir DIR (--file compose.yaml | --template dockge|dockhand)")
	}
	read := func(p string) (string, error) {
		var b []byte
		var err error
		if p == "-" {
			b, err = io.ReadAll(os.Stdin)
		} else {
			b, err = os.ReadFile(p)
		}
		return string(b), err
	}
	var err error
	if *f.file != "" {
		if q.Compose, err = read(*f.file); err != nil {
			return q, err
		}
	}
	if *f.env != "" {
		if q.Env, err = read(*f.env); err != nil {
			return q, err
		}
	}
	return q, nil
}

func cmdStackChange(c *client, out *printer, q docker.Request, f poolFlags, wait bool) error {
	action, name := q.Action, q.Name
	if name == "" && !(action == "adopt" && q.Dir != "") {
		return fmt.Errorf("usage: pkr stack %s <name>", action)
	}
	var pl docker.Plan
	if err := c.post("/api/v1/docker/plan", q, &pl); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	unmute, err := jsonChange(out, *f.yes)
	if err != nil {
		return err
	}
	defer unmute()
	title := map[string]string{"edit": "Edit the compose file of", "env": "Edit the .env of", "create": "New stack", "adopt": "Adopt stack", "unmanage": "Stop managing stack", "start": "Start", "up": "Redeploy", "stop": "Stop", "restart": "Restart", "redeploy": "Update stack", "rollback": "Go back to the previous images of", "move": "Move stack", "delete-old": "Delete the old folder of", "delete": "Delete stack"}[action]
	fmt.Printf("%s %s\n", title, pl.Name)
	if mv := pl.Move; mv != nil {
		printMove(mv)
	}
	if d := pl.Delete; d != nil {
		printDelete(d, q)
	}
	if u := pl.Update; u != nil {
		fmt.Println()
		out.table(updateRows(u))
	}
	if len(pl.Commands) > 0 {
		fmt.Println("\nWhat Packrat will run:")
		for _, cmd := range pl.Commands {
			fmt.Println("  " + cmd)
		}
	}
	if len(pl.Diff) > 0 {
		fmt.Println("\nThe change:")
		for _, l := range pl.Diff {
			fmt.Println("  " + l)
		}
	}
	if ck := pl.Check; ck != nil {
		fmt.Println("\nChecked with docker compose config:")
		for _, s := range ck.Services {
			fmt.Printf("  %-14s %s  %s\n", s.Name, s.Image, strings.Join(s.Ports, ", "))
		}
		for _, m := range ck.Mounts {
			fmt.Printf("  %-14s %s → %s   %s\n", m.Service, m.Host, m.Target, m.Where)
		}
	}
	for _, n := range pl.Notes {
		fmt.Println("\nNote: " + n)
	}
	for _, w := range pl.Warnings {
		fmt.Fprintln(os.Stderr, "\nWarning: "+w)
	}
	if *f.dryRun {
		fmt.Println("\n(dry run: nothing was changed)")
		return nil
	}
	// an old folder that is gone already runs no commands: it's only forgotten
	if action == "delete" || (action == "delete-old" && len(pl.Commands) > 0) {
		// the name, typed or given with --confirm; --yes alone isn't enough
		if q.Confirm == "" && !*f.yes {
			fmt.Printf("\nType %s to delete it: ", pl.Name)
			q.Confirm = strings.TrimSpace(readLine())
		}
		if q.Confirm != pl.Name {
			if *f.yes && q.Confirm == "" {
				what := "a stack"
				if action == "delete-old" {
					what = "a stack's old folder"
				}
				return fmt.Errorf("deleting %s needs its name: add --confirm %s", what, pl.Name)
			}
			return errNotConfirmed
		}
	} else if !*f.yes {
		fmt.Print("\nApply this plan? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	q.Revision = pl.Revision
	var res docker.Result
	if err := c.post("/api/v1/docker/apply", q, &res); err != nil {
		return err
	}
	unmute()
	if out.json {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
	} else {
		fmt.Println()
		for _, l := range res.Log {
			fmt.Println("  " + l)
		}
	}
	if !res.OK {
		return fmt.Errorf("failed: %s", res.Error)
	}
	if res.Job != nil {
		if !out.json {
			fmt.Printf("Started job %d (%s). Follow it with: pkr job show %d\n", res.Job.ID, res.Job.Title, res.Job.ID)
		}
		if wait {
			return waitJob(c, out, res.Job.ID)
		}
		return nil
	}
	if !out.json {
		fmt.Println("\nDone.")
	}
	return nil
}

// printMove shows a move's folders, size and changed lines (or what a
// delete-old deletes).
func printMove(mv *docker.MovePlan) {
	if mv.To == "" {
		if mv.Files > 0 {
			fmt.Printf("\n%s: %s in %d files\n", mv.From, bytes(mv.Bytes), mv.Files)
		}
		return
	}
	more := ""
	if mv.Partial {
		more = "more than "
	}
	fmt.Printf("\n%s → %s\n", mv.From, mv.To)
	fmt.Printf("  %-10s %s%s in %d files (%s free there)\n", "Copies", more, bytes(mv.Bytes), mv.Files, bytes(mv.Free))
	for _, l := range []struct {
		name string
		list []string
	}{{"Stacks", mv.Stacks}, {"Stops", mv.Stopped}, {"Stays", mv.Stays}, {"Volumes", mv.Volumes}} {
		if len(l.list) > 0 {
			fmt.Printf("  %-10s %s\n", l.name, strings.Join(l.list, ", "))
		}
	}
	if len(mv.Changes) == 0 {
		fmt.Println("\nNo file changes: the compose files use no full paths in the old folder.")
	}
	for _, ch := range mv.Changes {
		fmt.Printf("\nChanges in %s:\n", ch.File)
		for _, d := range ch.Diff {
			fmt.Println("  " + d)
		}
	}
}

// cmdDockerStart starts the Docker engine (#124).
func cmdDockerStart(c *client) error {
	var r map[string]any
	if err := c.post("/api/v1/docker/start", nil, &r); err != nil {
		return err
	}
	fmt.Println("The Docker engine is running, and starts at boot.")
	return nil
}

// nasHost is the name to open a stack's web port at: the host of a remote
// Packrat URL, else the NAS's hostname.
func (c *client) nasHost() string {
	if h := c.remoteHost(); h != "" {
		return h
	}
	var sys struct {
		Hostname string `json:"hostname"`
	}
	if _, err := c.get("/api/v1/system", &sys); err == nil && sys.Hostname != "" {
		return sys.Hostname
	}
	return "localhost"
}

// remoteHost: the host of --addr (a Packrat reached over the network), or "".
func (c *client) remoteHost() string {
	u, err := url.Parse(c.base)
	if err != nil || u.Hostname() == "" || u.Hostname() == "packratd" {
		return ""
	}
	return u.Hostname()
}

// cmdStackEnv: pkr stack env <name> [--values]: the names in a managed
// stack's .env, or the file itself.
func cmdStackEnv(c *client, out *printer, name string, values bool) error {
	if name == "" {
		return fmt.Errorf("usage: pkr stack env <name> [--values]")
	}
	e, raw, err := getStackEnv(c, name, values)
	if err != nil {
		return err
	}
	switch {
	case out.json:
		fmt.Println(string(raw))
	case values:
		if e.Text != nil {
			fmt.Print(*e.Text)
		}
	case !e.Exists:
		fmt.Printf("%s has no .env (%s).\n", name, e.File)
	default:
		fmt.Println(e.File)
		for _, n := range e.Names {
			fmt.Println("  " + n)
		}
		fmt.Printf("\nWith the values: pkr stack env %s --values\n", name)
	}
	return nil
}

func getStackEnv(c *client, name string, values bool) (*docker.EnvFile, []byte, error) {
	q := url.Values{"stack": {name}}
	if values {
		q.Set("values", "1")
	}
	var e docker.EnvFile
	raw, err := c.get("/api/v1/docker/env?"+q.Encode(), &e)
	return &e, raw, err
}

// cmdStackEdit: pkr stack edit <name> --file FILE [--redeploy]: the stack's
// first compose file becomes FILE's text, after a review; refused if the
// file on the NAS changes between the look and the save. --env FILE: its
// .env instead.
func cmdStackEdit(c *client, out *printer, name, file, env string, redeploy bool, f poolFlags) error {
	if name == "" || (file == "") == (env == "") {
		return fmt.Errorf("usage: pkr stack edit <name> --file compose.yaml [--redeploy], or --env FILE for its .env (one of them at a time)")
	}
	if env != "" {
		b, err := os.ReadFile(env)
		if env == "-" {
			b, err = io.ReadAll(os.Stdin)
		}
		if err != nil {
			return err
		}
		e, _, err := getStackEnv(c, name, false)
		if err != nil {
			return err
		}
		return cmdStackChange(c, out, docker.Request{Action: "env", Name: name, Env: string(b), Base: e.Hash, Redeploy: redeploy}, f, false)
	}
	b, err := os.ReadFile(file)
	if file == "-" {
		b, err = io.ReadAll(os.Stdin)
	}
	if err != nil {
		return err
	}
	ov, _, err := getDocker(c)
	if err != nil {
		return err
	}
	q := docker.Request{Action: "edit", Name: name, Compose: string(b), Redeploy: redeploy}
	for _, s := range ov.Stacks {
		if s.Name == name {
			q.Base = s.ComposeHash
		}
	}
	return cmdStackChange(c, out, q, f, false)
}

// printDelete says what goes with a stack and what stays.
func printDelete(d *docker.DeletePlan, q docker.Request) {
	fate := func(goes bool, why, flag string) string {
		switch {
		case goes:
			return "deleted"
		case why != "":
			return "stays (" + why + ")"
		}
		return "stays (" + flag + " deletes it)"
	}
	fmt.Println()
	fmt.Printf("  %-11s %s\n", "Containers", dash(strings.Join(d.Containers, ", ")))
	size := ""
	if d.Files > 0 {
		size = fmt.Sprintf(", %s in %d files", bytes(d.Bytes), d.Files)
		if d.Partial {
			size = strings.Replace(size, ", ", ", more than ", 1)
		}
	}
	fmt.Printf("  %-11s %s%s: %s\n", "Folder", d.Dir, size, fate(q.Folder, d.NoFolder, "--folder"))
	if d.Dataset != "" {
		snaps := "no snapshots"
		if d.Snapshots > 0 {
			snaps = fmt.Sprintf("%d snapshots", d.Snapshots)
			if d.Snapshots == 1 {
				snaps = "1 snapshot"
			}
			if t, err := time.Parse(time.RFC3339, d.Oldest); err == nil {
				snaps += ", the oldest from " + t.Local().Format("2 Jan 2006")
			}
		}
		fate := "stays with the folder"
		if q.Folder {
			fate = "destroyed, snapshots included"
		}
		fmt.Printf("  %-11s %s, %s: %s\n", "Dataset", d.Dataset, snaps, fate)
	}
	if len(d.Volumes) == 0 && d.NoVolumes != "" { // they couldn't be listed
		fmt.Printf("  %-11s %s\n", "Volumes", fate(false, d.NoVolumes, ""))
	}
	for _, v := range d.Volumes {
		size := ""
		if v.Bytes >= 0 {
			size = ", " + bytes(v.Bytes)
		}
		fmt.Printf("  %-11s %s%s: %s\n", "Volume", v.Name, size, fate(q.Volumes, d.NoVolumes, "--volumes"))
	}
}
