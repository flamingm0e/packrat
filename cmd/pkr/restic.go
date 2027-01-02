package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"

	"packrat/internal/appdata"
	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/restic"
	"packrat/internal/sys"
)

type resticFlags struct {
	sources, repo, region, cacert, after, repository *string
	stacks, stop, leaveOut, take                     *string
	keys, appendOnly, noLogin                        *bool
	plans, match, test                               *string
	afterBackups, existing                           *bool
	trust                                            *string
}

// backupTool is the program whose commands are run: pkr restic … or pkr
// borg …, which share everything here (Phase 24 part 4).
var backupTool = "restic"

// toolName is it for people.
func toolName() string { return config.Repo{Program: backupTool}.Tool() }

// notThis is the error for another program's plan or repository.
func notThis(what, name string, r config.Repo) error {
	if c := restic.Command(r); c != backupTool {
		return fmt.Errorf("%s is a %s %s: pkr %s …", name, restic.Title(r), what, c)
	}
	return nil
}

// getTool is getRestic, with only this program's plans and repositories.
func getTool(c *client, fresh bool) (*restic.Overview, error) {
	ov, _, err := getRestic(c, fresh)
	if err != nil {
		return nil, err
	}
	other := func(r config.Repo) bool { return restic.Command(r) != backupTool }
	ov.Plans = slices.DeleteFunc(ov.Plans, func(p restic.PlanView) bool { return other(p.Repo) })
	ov.Repos = slices.DeleteFunc(ov.Repos, func(r restic.RepoView) bool { return other(r.Repo) })
	for _, p := range ov.Programs {
		if p.Key == backupTool {
			ov.Installed, ov.Version = p.Installed, p.Version
		}
	}
	return ov, nil
}

func getRestic(c *client, fresh bool) (*restic.Overview, []byte, error) {
	var ov restic.Overview
	p := "/api/v1/restic"
	if fresh {
		p += "?fresh=1"
	}
	body, err := c.get(p, &ov)
	return &ov, body, err
}

func cmdResticList(c *client, out *printer) error {
	ov, err := getTool(c, false)
	if err != nil {
		return err
	}
	if out.json {
		return printJSON(ov)
	}
	if !ov.Installed {
		fmt.Println(toolName() + " isn't installed yet: adding the first repository installs it.")
	}
	if len(ov.Plans) == 0 {
		where := map[string]string{"restic": "b2:bucket:nas --keys", "borg": "ssh://backup@borg.example.com:22/./nas"}[backupTool]
		fmt.Printf("No %s plans yet. Add a repository (pkr %s repo add <name> --repo %s), then: pkr %s create <plan> --sources /tank/photos --repository <name>\n", toolName(), backupTool, where, backupTool)
		return nil
	}
	rows := [][]string{{"PLAN", "SOURCES", "REPOSITORY", "SCHEDULE", "SNAPSHOTS", "LAST RUN"}}
	for _, p := range ov.Plans {
		n := fmt.Sprint(len(p.Snapshots))
		if p.RepoError != "" {
			n = "? (" + p.RepoError + ")"
		} else if p.Reading {
			n += "? (the repository hasn't answered yet: ask again in a moment)"
		}
		rows = append(rows, []string{p.Name, sourcesText(p.ResticPlan), p.Repository, p.Schedule + map[bool]string{false: " (off)"}[p.Enabled], n, lastText(p.Last)})
	}
	out.table(rows)
	return nil
}

func cmdResticShow(c *client, out *printer, name string) error {
	ov, _, err := getRestic(c, true)
	if err != nil {
		return err
	}
	for _, p := range ov.Plans {
		if p.Name != name {
			continue
		}
		if err := notThis("plan", name, p.Repo); err != nil {
			return err
		}
		if out.json {
			b, _ := json.MarshalIndent(p, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		next := "-"
		if p.Next != nil {
			next = p.Next.Local().Format("Mon 2 Jan 15:04")
		}
		rows := [][]string{{"Plan", p.Name}, {"Sources", sourcesText(p.ResticPlan)}, {"Repository", p.Repository + " · " + p.Where}, {"Schedule", p.Schedule + map[bool]string{false: " (off)"}[p.Enabled]},
			{"Keep", p.KeepText}, {"Next run", next}, {"Last run", lastText(p.Last)}}
		test := "Off"
		if p.Test == "monthly" {
			test = "Monthly, up to 1 GB"
			if p.NextTest != nil {
				test += " · next " + p.NextTest.Local().Format("2 Jan 15:04")
			}
		}
		if len(p.Tests) > 0 {
			t := p.Tests[0]
			test += " · last " + t.Finished.Local().Format("2 Jan 15:04") + ": " + testText(t)
		}
		rows = append(rows, []string{"Test restore", test})
		if len(p.Excludes) > 0 {
			rows = append(rows, []string{"Leaves out", strings.Join(p.Excludes, ", ")})
		}
		for _, s := range p.Stacks {
			t := strings.Join(s.Folders, ", ")
			if len(s.LeftOut) > 0 {
				t += " (not " + strings.Join(s.LeftOut, ", ") + ")"
			}
			if s.Stop {
				t += " · stopped during its backup"
			}
			rows = append(rows, []string{"Stack " + s.Name, t})
		}
		out.table(rows)
		if p.Last != nil && p.Last.Result != "" {
			fmt.Println("\n" + p.Last.Result)
		}
		if len(p.Tests) > 0 && len(p.Tests[0].Failed) > 0 {
			fmt.Println("\nFiles that didn't restore:")
			for i, f := range p.Tests[0].Failed {
				if i == 20 {
					fmt.Printf("  and %d more: pkr job show %d has the list\n", p.Tests[0].FailedCount-i, p.Tests[0].ID)
					break
				}
				fmt.Println("  " + f)
			}
		}
		if p.RepoError != "" {
			fmt.Fprintln(os.Stderr, "\nThe repository can't be read: "+p.RepoError)
		} else if p.Reading {
			fmt.Fprintln(os.Stderr, "\nThe repository hasn't answered yet: its snapshots below are the ones read before, if any. Ask again in a moment.")
		}
		if len(p.Snapshots) > 0 {
			fmt.Println("\nNewest snapshots:")
			for _, s := range p.Snapshots {
				fmt.Printf("  %s  %s  %s\n", s.ID, s.Time.Local().Format("2 Jan 15:04"), strings.Join(s.Paths, ", "))
			}
		}
		return nil
	}
	return fmt.Errorf("no %s plan %s (pkr %s list shows them)", toolName(), name, backupTool)
}

func cmdResticChange(c *client, out *printer, action, name string, f poolFlags, uf userFlags, mf maintFlags, snf snapFlags, yf syncFlags, rf resticFlags) error {
	if name == "" {
		return fmt.Errorf("usage: pkr %s %s <name> …", backupTool, action)
	}
	for _, k := range []string{"repo", "keys", "region", "cacert", "append-only", "no-login", "password"} {
		if uf.set[k] {
			return fmt.Errorf("--%s is a repository's: set it up once with pkr %s repo add NAME --repo … (or pkr %s repo set), then give the plan --repository NAME", k, backupTool, backupTool)
		}
	}
	q := restic.Request{Action: action}
	q.Name = name
	if action == "set" {
		ov, _, err := getRestic(c, false)
		if err != nil {
			return err
		}
		found := false
		for _, p := range ov.Plans {
			if p.Name == name {
				if err := notThis("plan", name, p.Repo); err != nil {
					return err
				}
				q.ResticPlan, found = p.ResticPlan, true
			}
		}
		if !found {
			return fmt.Errorf("no %s plan %s", toolName(), name)
		}
	}
	if action == "create" {
		q.Enabled, q.Every = true, "daily"
		q.Time = "03:30"
	}
	if action != "delete" {
		if uf.set["sources"] {
			q.Sources = listOf(*rf.sources)
		}
		if err := planStackFlags(&q.ResticPlan, uf, rf); err != nil {
			return err
		}
		if uf.set["repository"] {
			q.Repository = *rf.repository
		}
		if uf.set["every"] {
			q.Every = *snf.every
		}
		if uf.set["after"] {
			if uf.set["every"] {
				return fmt.Errorf("give --after JOB or --every, not both")
			}
			q.Every, q.After = "after", *rf.after
		}
		if uf.set["at"] {
			q.Time = *mf.at
		}
		if uf.set["exclude"] {
			q.Excludes = listOf(*yf.exclude)
		}
		if uf.set["keep"] {
			k, err := parseKeep(*snf.keep)
			if err != nil {
				return err
			}
			q.Keep = k
		}
		if uf.set["test"] {
			if q.Test = *rf.test; q.Test == "off" {
				q.Test = ""
			}
		}
		if *mf.off {
			q.Enabled = false
		}
		if *mf.on {
			q.Enabled = true
		}
	}
	if err := checkParts(c, name, uf, rf); err != nil {
		return err
	}
	var pl restic.Plan
	if err := c.post("/api/v1/restic/plan", q, &pl); err != nil {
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
	fmt.Printf("%s %s plan %s\n", map[string]string{"create": "Create", "set": "Change", "delete": "Delete"}[action], toolName(), name)
	for _, s := range pl.Stacks {
		fmt.Printf("\nThe stack %s: %s\n", s.Name, strings.Join(s.Folders, ", "))
		if len(s.LeftOut) > 0 {
			fmt.Println("  Left out: " + strings.Join(s.LeftOut, ", "))
		}
		fmt.Println("  " + s.Note)
		for _, t := range s.Missed {
			fmt.Println("  " + t)
		}
	}
	if err := review(pl.Commands, pl.Notes, pl.Warnings, f); err != nil {
		if errors.Is(err, errDryRun) {
			return nil
		}
		return err
	}
	q.Revision = pl.Revision
	var res restic.Result
	if err := c.post("/api/v1/restic/apply", q, &res); err != nil {
		return err
	}
	unmute()
	return applied(out, res, res.OK, res.Error, res.Log, "")
}

func sourcesText(p config.ResticPlan) string {
	l := slices.Clone(p.Sources)
	for _, s := range p.Stacks {
		l = append(l, "stack "+s.Name)
	}
	return strings.Join(l, ", ")
}

// planStackFlags changes a plan's stacks: --stacks names them (the ones it had
// keep their choices), --stop the ones to stop, --leave-out and --take what
// to change of what a plan takes, as STACK:FOLDER or STACK:VOLUME.
func planStackFlags(p *config.ResticPlan, uf userFlags, rf resticFlags) error {
	if uf.set["stacks"] {
		var l []config.PlanStack
		for _, n := range listOf(*rf.stacks) {
			s := config.PlanStack{Name: n}
			if i := slices.IndexFunc(p.Stacks, func(x config.PlanStack) bool { return x.Name == n }); i >= 0 {
				s = p.Stacks[i]
			}
			l = append(l, s)
		}
		p.Stacks = l
	}
	at := func(flag, n string) (*config.PlanStack, error) {
		i := slices.IndexFunc(p.Stacks, func(x config.PlanStack) bool { return x.Name == n })
		if i < 0 {
			return nil, fmt.Errorf("--%s: the plan doesn't back up a stack %s (add it with --stacks)", flag, n)
		}
		return &p.Stacks[i], nil
	}
	if uf.set["stop"] {
		for i := range p.Stacks {
			p.Stacks[i].Stop = false
		}
		for _, n := range listOf(*rf.stop) {
			s, err := at("stop", n)
			if err != nil {
				return err
			}
			s.Stop = true
		}
	}
	for flag, v := range map[string]string{"leave-out": *rf.leaveOut, "take": *rf.take} {
		if !uf.set[flag] {
			continue
		}
		for _, x := range listOf(v) {
			n, folder, ok := strings.Cut(x, ":")
			if !ok || folder == "" {
				return fmt.Errorf("--%s: give STACK:FOLDER or STACK:VOLUME, as pkr restic stacks lists them", flag)
			}
			s, err := at(flag, n)
			if err != nil {
				return err
			}
			drop := func(l []string) []string {
				return slices.DeleteFunc(slices.Clone(l), func(f string) bool { return f == folder })
			}
			s.Folders, s.LeftOut = drop(s.Folders), drop(s.LeftOut)
			if flag == "take" {
				s.Folders = append(s.Folders, folder)
			} else {
				s.LeftOut = append(s.LeftOut, folder)
			}
		}
	}
	return nil
}

// checkParts refuses a folder or volume the stacks don't use: a typing
// mistake would leave the wrong thing out.
func checkParts(c *client, plan string, uf userFlags, rf resticFlags) error {
	if !uf.set["leave-out"] && !uf.set["take"] {
		return nil
	}
	ss, _, err := getStacks(c, plan, false)
	if err != nil {
		return err
	}
	for _, x := range append(listOf(*rf.leaveOut), listOf(*rf.take)...) {
		n, folder, _ := strings.Cut(x, ":")
		for _, s := range ss {
			if s.Name == n && !slices.ContainsFunc(s.Parts, func(p appdata.Part) bool { return p.ID == folder }) {
				return fmt.Errorf("the stack %s doesn't use %s (pkr restic stacks lists what it uses)", n, folder)
			}
		}
	}
	return nil
}

func getStacks(c *client, plan string, sizes bool) ([]appdata.Stack, []byte, error) {
	var r struct{ Stacks []appdata.Stack }
	q := url.Values{"plan": {plan}}
	if sizes {
		q.Set("sizes", "1")
	}
	body, err := c.get("/api/v1/restic/stacks?"+q.Encode(), &r)
	return r.Stacks, body, err
}

// cmdResticStacks lists what a plan can back up of each stack.
func cmdResticStacks(c *client, out *printer, plan string) error {
	ss, body, err := getStacks(c, plan, true)
	if err != nil || out.raw(body) {
		return err
	}
	if len(ss) == 0 {
		fmt.Println("Packrat doesn't manage any stacks (pkr stack list; pkr stack adopt <name>).")
		return nil
	}
	rows := [][]string{{"STACK", "FOLDER OR VOLUME", "SIZE", "TAKEN", "SNAPSHOT"}}
	for _, s := range ss {
		n := s.Name
		if s.Problem != "" {
			rows = append(rows, []string{n, "can't be read: " + s.Problem, "", "", ""})
		}
		for _, p := range s.Parts {
			sz, in, snap := "-", "yes", "yes"
			if p.Bytes != nil {
				sz = size0(*p.Bytes)
				if p.Partial {
					sz = "over " + sz
				}
			}
			if !p.In {
				in = "no: " + p.Why
			}
			if p.Live != "" {
				snap = "no: " + p.Live
			}
			rows = append(rows, []string{n, p.ID, sz, in, snap})
			n = ""
		}
	}
	out.table(rows)
	for _, s := range ss {
		for _, t := range s.Missed {
			fmt.Println("\n" + s.Name + ": " + t)
		}
	}
	return nil
}

// review prints a plan's commands, notes and warnings and asks before
// applying (unless --yes); a dry run stops here.
func review(cmds, notes, warnings []string, f poolFlags) error {
	if len(cmds) > 0 {
		fmt.Println("\nWhat Packrat will run:")
		for _, cmd := range cmds {
			fmt.Println("  " + cmd)
		}
	}
	for _, n := range notes {
		fmt.Println("\nNote: " + n)
	}
	for _, w := range warnings {
		fmt.Fprintln(os.Stderr, "\nWarning: "+w)
	}
	if *f.dryRun {
		fmt.Println("\n(dry run: nothing was changed)")
		return errDryRun
	}
	if !*f.yes {
		fmt.Print("\nApply this plan? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	return nil
}

// errDryRun ends a command after a dry run's review, without an error.
var errDryRun = fmt.Errorf("dry run")

// applied prints what an apply did; password is one Packrat made.
func applied(out *printer, res any, ok bool, failure string, log []string, password string) error {
	if out.json {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
	} else {
		fmt.Println()
		for _, l := range log {
			fmt.Println("  " + l)
		}
	}
	if !ok {
		return fmt.Errorf("failed: %s", failure)
	}
	if password != "" && !out.json {
		fmt.Printf("\nThe repository password Packrat made (shown only now; without it the backups can't be restored):\n  %s\nKeep it somewhere safe, away from this NAS.\n", password)
	}
	if !out.json {
		fmt.Println("\nDone.")
	}
	return nil
}

// cmdResticRepos lists the restic repositories and the plans using them.
func cmdResticRepos(c *client, out *printer) error {
	ov, err := getTool(c, false)
	if err != nil {
		return err
	}
	if out.json {
		return printJSON(ov)
	}
	if ov.Note != "" {
		fmt.Println(ov.Note + "\n(pkr restic repo dismiss hides this note)\n")
	}
	if len(ov.Repos) == 0 {
		fmt.Printf("No %s repositories yet. Add one with: pkr %s repo add <name> --repo %s\n", toolName(), backupTool, map[string]string{"restic": "b2:bucket:nas --keys", "borg": "ssh://backup@borg.example.com:22/./nas"}[backupTool])
		return nil
	}
	rows := [][]string{{"REPOSITORY", "WHERE", "PLANS", "LAST CHECK", "PRUNED"}}
	for _, r := range ov.Repos {
		plans := usersText(ov, r)
		if r.Settings {
			plans = strings.TrimPrefix(plans+", this NAS's settings", ", ")
		}
		if plans == "" {
			plans = "-"
		}
		pruned := "-"
		if r.LastPrune != nil {
			pruned = r.LastPrune.Local().Format("2 Jan 15:04")
		}
		rows = append(rows, []string{r.Name, r.Where, plans, lastText(r.LastCheck), pruned})
	}
	out.table(rows)
	return nil
}

// cmdResticRepoShow shows one repository.
func cmdResticRepoShow(c *client, out *printer, name string) error {
	ov, _, err := getRestic(c, false)
	if err != nil {
		return err
	}
	for _, r := range ov.Repos {
		if r.Name != name {
			continue
		}
		if err := notThis("repository", name, r.Repo); err != nil {
			return err
		}
		if out.json {
			b, _ := json.MarshalIndent(r, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		plans := usersText(ov, r)
		if r.Settings {
			plans = strings.TrimPrefix(plans+", this NAS's settings", ", ")
		}
		if plans == "" {
			plans = "no plan"
		}
		pruned, next := "never", "-"
		if r.LastPrune != nil {
			pruned = r.LastPrune.Local().Format("Mon 2 Jan 15:04")
		}
		if r.NextCheck != nil {
			next = r.NextCheck.Local().Format("Mon 2 Jan 15:04")
		}
		rows := [][]string{{"Repository", r.Name}, {"Where", r.Where}, {backupTool, restic.RepoArg(r.Repo)}, {"Used by", plans},
			{"Last check", lastText(r.LastCheck)}, {"Next check", next}, {map[string]string{"restic": "Pruned", "borg": "Compacted"}[backupTool], pruned}}
		if r.Repo.AppendOnly {
			rows = append(rows, []string{"Append-only", "yes: nothing is forgotten or pruned"})
		}
		if r.Repo.Program == "borg" {
			out.table(rows)
			fmt.Printf("\nBorg by hand (repairs: see the guide, Backups › When a check finds problems):\n  sudo bash -c 'set -a; . %s; set +a; borg <command> %s'\n", sys.BorgEnvPath(r.Name), restic.RepoArg(r.Repo))
			return nil
		}
		// its locks, read now (Phase 14)
		var ls restic.Locks
		switch _, err := c.get("/api/v1/restic/repos/"+url.PathEscape(name)+"/locks", &ls); {
		case err != nil:
			rows = append(rows, []string{"Locks", "couldn't be read: " + err.Error()})
		case len(ls.Locks) == 0 && ls.Unread > 0:
			// there, but nothing is known about them (#374)
			rows = append(rows, []string{"Locks", unreadLocks(ls)})
		case len(ls.Locks) == 0:
			rows = append(rows, []string{"Locks", "none"})
		default:
			for i, l := range ls.Locks {
				k := ""
				if i == 0 {
					k = "Locks"
				}
				d := l.Describe()
				if !l.Stale {
					d += ", live"
				}
				rows = append(rows, []string{k, d})
			}
			if ls.Unread > 0 {
				rows = append(rows, []string{"", unreadLocks(ls)})
			}
			if ls.More > 0 {
				rows = append(rows, []string{"", fmt.Sprintf("and %d more", ls.More)})
			}
		}
		out.table(rows)
		// what a repair by hand starts from (Phase 14, Q34)
		env := ""
		if r.Repo.Kind != "local" {
			env = "set -a; . " + sys.ResticEnvPath(r.Name) + "; set +a; "
		}
		fmt.Fprintf(os.Stdout, "\nrestic by hand (repairs: see the guide, Backups › When a check finds problems):\n  sudo bash -c '%srestic -r %s --password-file %s --cache-dir %s <command>'\n", env, restic.RepoArg(r.Repo), sys.ResticPasswordFile(r.Name), sys.ResticCache)
		return nil
	}
	return fmt.Errorf("no %s repository %s (pkr %s repo list shows them)", toolName(), name, backupTool)
}

// cmdResticRepoChange adds, changes or removes a repository, or dismisses
// the note about the move to repositories.
func cmdResticRepoChange(c *client, out *printer, verb, name string, f poolFlags, uf userFlags, rf resticFlags) error {
	action := map[string]string{"add": "create", "set": "set", "remove": "delete", "dismiss": "dismiss"}[verb]
	if name == "" && action != "dismiss" {
		return fmt.Errorf("usage: pkr %s repo %s <name> …", backupTool, verb)
	}
	q := restic.RepoRequest{Action: action}
	q.Name = name
	if action == "set" {
		ov, _, err := getRestic(c, false)
		if err != nil {
			return err
		}
		found := false
		for _, r := range ov.Repos {
			if r.Name == name {
				if err := notThis("repository", name, r.Repo); err != nil {
					return err
				}
				q.ResticRepo, found = r.ResticRepo, true
			}
		}
		if !found {
			return fmt.Errorf("no %s repository %s", toolName(), name)
		}
	}
	if action == "create" || action == "set" {
		if uf.set["repo"] {
			r, err := restic.ParseRepo(*rf.repo)
			if err != nil {
				return err
			}
			if r.Kind == "rest" && q.Repo.Kind == "rest" {
				r.CACert, r.AppendOnly = q.Repo.CACert, q.Repo.AppendOnly // another address on a REST server keeps its settings
			}
			if r.Kind == "ssh" && q.Repo.Kind == "ssh" {
				r.AppendOnly = q.Repo.AppendOnly
			}
			if q.Repo = r; backupTool != "restic" {
				q.Repo.Program = backupTool
			}
		} else if action == "create" && backupTool == "borg" {
			return fmt.Errorf("give --repo: a folder, or ssh://USER@HOST:PORT/PATH (/./PATH: in the user's home there)")
		} else if action == "create" {
			return fmt.Errorf("give --repo: a folder, s3:https://HOST/BUCKET[/PREFIX], b2:BUCKET[:PREFIX], rclone:REMOTE:PATH or rest:https://HOST:PORT/PATH/")
		}
		if uf.set["cacert"] {
			if *rf.cacert == "none" {
				q.Repo.CACert = false
			} else {
				b, err := os.ReadFile(*rf.cacert)
				if err != nil {
					return err
				}
				q.Repo.CACert, q.CACertPEM = true, string(b)
			}
		}
		if uf.set["append-only"] {
			q.Repo.AppendOnly = *rf.appendOnly
		}
		q.Region, q.Match, q.Existing, q.TrustKey = *rf.region, *rf.match, *rf.existing, *rf.trust
		if *uf.pw {
			pw, err := readSecret("Repository password (an existing repository's, or a new one): ")
			if err != nil {
				return err
			}
			q.Password = pw
		}
		if *rf.noLogin {
			if *rf.keys || q.Repo.Kind != "rest" {
				return fmt.Errorf("--no-login is for REST server repositories, without --keys")
			}
			q.NoLogin = true
		}
		if *rf.keys {
			label := map[string][2]string{"s3": {"S3 access key ID: ", "S3 secret key: "}, "b2": {"B2 account ID or key ID: ", "B2 application key: "},
				"rest": {"REST server user name: ", "REST server password: "}}[q.Repo.Kind]
			if label[0] == "" {
				return fmt.Errorf("--keys is for S3, B2 and REST server repositories")
			}
			fmt.Print(label[0])
			q.KeyID = strings.TrimSpace(readLine())
			k, err := readSecret(label[1])
			if err != nil {
				return err
			}
			q.Key = k
		}
	}
	var pl restic.RepoPlan
	if err := c.post("/api/v1/restic/repos/plan", q, &pl); err != nil {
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
	if action == "dismiss" {
		*f.yes = true
	} else {
		fmt.Printf("%s %s repository %s\n", map[string]string{"create": "Add", "set": "Change", "delete": "Remove"}[action], toolName(), name)
	}
	if len(pl.HostKeys) > 0 {
		if err := trustRepoHost(c, &q, &pl, f, unmute); err != nil {
			return err
		}
	}
	if err := review(pl.Commands, pl.Notes, pl.Warnings, f); err != nil {
		if errors.Is(err, errDryRun) {
			return nil
		}
		return err
	}
	q.Revision = pl.Revision
	var res restic.RepoResult
	if err := c.post("/api/v1/restic/repos/apply", q, &res); err != nil {
		return err
	}
	unmute()
	return applied(out, res, res.OK, res.Error, res.Log, res.Password)
}

// trustRepoHost shows the host keys of a machine Packrat doesn't know, and
// asks which one is right. The review is made again with it.
func trustRepoHost(c *client, q *restic.RepoRequest, pl *restic.RepoPlan, f poolFlags, unmute func()) error {
	fmt.Printf("\n%s's host keys:\n", q.Repo.Host)
	for _, k := range pl.HostKeys {
		fmt.Printf("  %-8s %s\n", k.Type, k.Fingerprint)
	}
	if q.TrustKey != "" || *f.dryRun {
		return nil
	}
	if *f.yes {
		unmute()
		return fmt.Errorf("%s isn't trusted yet: check one of its keys, and add --trust SHA256:…", q.Repo.Host)
	}
	fmt.Printf("\nDoes a key match what that machine shows? Type its fingerprint's first 8 characters after SHA256: to trust it: ")
	a := strings.TrimSpace(readLine())
	for _, k := range pl.HostKeys {
		if len(a) >= 8 && strings.HasPrefix(strings.TrimPrefix(k.Fingerprint, "SHA256:"), a) {
			q.TrustKey = k.Fingerprint
		}
	}
	if q.TrustKey == "" {
		return fmt.Errorf("not trusted: nothing changed")
	}
	*pl = restic.RepoPlan{}
	return c.post("/api/v1/restic/repos/plan", *q, pl)
}

// ---- Restore points (Phase 13) -------------------------------------------------

// cmdResticSnapshots lists a repository's restore points (--plan: one
// plan's; "other": another restic client's).
func cmdResticSnapshots(c *client, out *printer, repo, plan string) error {
	if repo == "" {
		return fmt.Errorf("usage: pkr %s snapshots <repository> [--plan PLAN|other]", backupTool)
	}
	var v struct {
		Snapshots []restic.RepoSnapshot `json:"snapshots"`
	}
	body, err := c.get("/api/v1/restic/repos/"+url.PathEscape(repo)+"/snapshots?fresh=1", &v)
	if err != nil {
		return err
	}
	if plan != "" {
		// before anything is printed: --json lists the same snapshots (#379)
		v.Snapshots = slices.DeleteFunc(v.Snapshots, func(s restic.RepoSnapshot) bool {
			return s.Plan != plan && !(plan == "other" && s.Plan == "")
		})
		if v.Snapshots == nil {
			v.Snapshots = []restic.RepoSnapshot{}
		}
		if out.json {
			b, _ := json.MarshalIndent(v, "", "  ")
			fmt.Println(string(b))
			return nil
		}
	}
	if out.raw(body) {
		return nil
	}
	rows := [][]string{{"SNAPSHOT", "TAKEN", "PLAN", "FOLDERS", "ADDED"}}
	if backupTool == "borg" { // it doesn't list what each one added
		rows = [][]string{{"ARCHIVE", "TAKEN", "PLAN", "FOLDERS"}}
	}
	for _, s := range v.Snapshots {
		p := s.Plan
		if p == "" {
			p = "other (" + s.Host + ")"
			if s.Archive != "" {
				p = "other (" + s.Archive + ")"
			}
		}
		added := "-"
		if s.Added > 0 {
			added = "+" + bytes(s.Added)
		}
		rows = append(rows, []string{s.ID, s.Time.Local().Format("2 Jan 2006 15:04"), p, strings.Join(s.Paths, ", "), added}[:len(rows[0])])
	}
	out.table(rows)
	return nil
}

// unreadLocks says how many locks are there but couldn't be read.
func unreadLocks(ls restic.Locks) string {
	s := fmt.Sprintf("%d that couldn't be read", ls.Unread)
	if ls.UnreadWhy != "" {
		s += " (" + ls.UnreadWhy + ")"
	}
	return s
}

// cmdResticLs lists a folder in a snapshot.
func cmdResticLs(c *client, out *printer, repo, id, dir string) error {
	if repo == "" || id == "" {
		return fmt.Errorf("usage: pkr %s ls <repository> <snapshot> [PATH]", backupTool)
	}
	if dir == "" {
		var v struct {
			Snapshots []restic.RepoSnapshot `json:"snapshots"`
		}
		if _, err := c.get("/api/v1/restic/repos/"+url.PathEscape(repo)+"/snapshots", &v); err != nil {
			return err
		}
		hits := 0
		for _, s := range v.Snapshots {
			if s.ID == id || strings.HasPrefix(s.Full, id) {
				if hits++; hits > 1 {
					return fmt.Errorf("more than one snapshot in %s begins with %s: give more of its ID (pkr %s snapshots %s)", repo, id, backupTool, repo)
				}
				if len(s.Paths) == 1 {
					dir = s.Paths[0]
				} else if len(s.Paths) == 0 { // Borg can't always say
					dir = "/"
				} else {
					// an error, also with --json: nothing was listed (#379)
					return fmt.Errorf("the snapshot %s holds %s: give one of them, or a folder inside (pkr %s ls %s %s %s)", id, strings.Join(s.Paths, ", "), backupTool, repo, id, s.Paths[0])
				}
			}
		}
		if dir == "" {
			return fmt.Errorf("no snapshot %s in %s (pkr %s snapshots %s)", id, repo, backupTool, repo)
		}
	}
	var v struct {
		Nodes []restic.Node `json:"nodes"`
	}
	body, err := c.get("/api/v1/restic/repos/"+url.PathEscape(repo)+"/ls?"+q("snapshot", id, "path", dir), &v)
	if err != nil || out.raw(body) {
		return err
	}
	rows := [][]string{{"MODE", "OWNER", "SIZE", "MODIFIED", "NOW", "NAME"}}
	for _, n := range v.Nodes {
		size, name := bytes(n.Size), n.Name
		if n.Dir {
			size, name = "-", name+"/"
		}
		user, group := n.User, n.Group
		if user == "" {
			user = fmt.Sprint(n.UID)
		}
		if group == "" {
			group = fmt.Sprint(n.GID)
		}
		owner, when := user+":"+group, n.MTime.Local().Format("2 Jan 2006 15:04")
		if n.MTime.IsZero() { // a folder on the way to the ones in the archive
			owner, when = "", ""
		}
		rows = append(rows, []string{n.Perms, owner, size, when, n.Now, name})
	}
	out.table(rows)
	return nil
}

// cmdResticGet downloads a file from a snapshot, or a folder as a .zip.
func cmdResticGet(c *client, repo, id, p, dst string) error {
	if repo == "" || id == "" || p == "" {
		return fmt.Errorf("usage: pkr %s get <repository> <snapshot> PATH [LOCAL|-]", backupTool)
	}
	resp, err := c.http.Get(c.url("/api/v1/restic/repos/" + url.PathEscape(repo) + "/dump?" + q("snapshot", id, "path", p)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return apiErr(resp)
	}
	if dst == "" {
		dst = path.Base(p)
		if resp.Header.Get("Content-Type") == "application/zip" {
			dst += ".zip"
		}
	}
	if dst == "-" {
		_, err = io.Copy(os.Stdout, resp.Body)
		return err
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
		return err
	}
	fmt.Printf("Saved %s (%s)\n", dst, bytes(n))
	return nil
}

// cmdResticRestore restores from a snapshot, after a review, as a job.
func cmdResticRestore(c *client, out *printer, args []string, to string, f poolFlags, mf maintFlags) error {
	if len(args) < 3 {
		return fmt.Errorf("usage: pkr %s restore <repository> <snapshot> PATH… [--to DIR]", backupTool)
	}
	q := restic.RestoreRequest{Repository: args[0], Snapshot: args[1], Paths: args[2:], To: to}
	return reviewRestore(out, f, mf, c,
		func(pl *restic.RestorePlan) error { return c.post("/api/v1/restic/restore/plan", q, pl) },
		func(rev string, res any) error {
			q.Revision = rev
			return c.post("/api/v1/restic/restore/apply", q, res)
		})
}

// reviewRestore shows a restore's review and, once confirmed, queues it
// (pkr restic restore, and pkr files restore from a backup).
func reviewRestore(out *printer, f poolFlags, mf maintFlags, c *client, plan func(*restic.RestorePlan) error, apply func(string, any) error) error {
	pl := &restic.RestorePlan{}
	if err := plan(pl); err != nil {
		return err
	}
	if pl.Repository == "" { // the Files answer wraps it
		return fmt.Errorf("no review came back")
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if !out.json {
		fmt.Printf("Restore %s · %s from %s (snapshot %s)\n", count(len(pl.Paths), "item"), bytes(pl.Bytes), pl.Repository, pl.Snapshot)
		for _, p := range pl.Paths {
			fmt.Printf("  %s → %s\n", p, pl.Into[p])
		}
	}
	unmute, err := jsonChange(out, *f.yes)
	if err != nil {
		return err
	}
	err = review(pl.Commands, pl.Notes, pl.Warnings, f)
	unmute()
	if err != nil {
		if errors.Is(err, errDryRun) {
			return nil
		}
		return err
	}
	var res struct {
		Plan *restic.RestorePlan `json:"plan"`
		Job  *jobs.Job           `json:"job"`
	}
	if err := apply(pl.Revision, &res); err != nil {
		return err
	}
	if res.Job == nil {
		return fmt.Errorf("the restore wasn't queued")
	}
	if out.json && !*mf.wait {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if !out.json {
		fmt.Printf("\nStarted job %d. Follow it with: pkr job show %d\n", res.Job.ID, res.Job.ID)
	}
	if *mf.wait {
		return waitJob(c, out, res.Job.ID)
	}
	return nil
}
