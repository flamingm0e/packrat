package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/recovery"
	"packrat/internal/restic"
	"packrat/internal/systems"
)

// pkr settings restore (Phase 18 part 2), as the web setup's Restore from a
// backup and System › Restore.

type restoreFlags struct {
	pool, backup, leaveOut, answer, rcloneConf *string
	fromSystem, name, code                     *string
	oldOff                                     *bool
}

type restoreStatus struct {
	recovery.Status
	Mode string `json:"mode"`
}

func getRestore(c *client) (*restoreStatus, []byte, error) {
	var st restoreStatus
	body, err := c.get("/api/v1/recovery", &st)
	return &st, body, err
}

// cmdSettingsRestore reviews and restores a settings backup. Without
// --repository it goes on with the one that is loaded.
func cmdSettingsRestore(c *client, out *printer, f poolFlags, uf userFlags, mf maintFlags, rf resticFlags, sf restoreFlags) error {
	unmute := func() {}
	if !*f.dryRun {
		var err error
		if unmute, err = jsonChange(out, *f.yes); err != nil {
			return err
		}
		defer unmute()
	}
	st, _, err := getRestore(c)
	if err != nil {
		return err
	}
	if p := st.Progress; p != nil && !p.Over {
		return fmt.Errorf("a restore is running: pkr job show %d", p.Job)
	}
	say := func(a ...any) {
		if !out.json {
			fmt.Println(a...)
		}
	}
	if uf.set["from-system"] {
		if uf.set["repository"] {
			return fmt.Errorf("give --repository or --from-system, not both")
		}
		if err := loadLinked(c, out, f, sf, st.Mode, say); err != nil {
			return err
		}
	} else if uf.set["repository"] {
		if err := loadBackup(c, out, f, uf, rf, sf, st.Mode, say); err != nil {
			return err
		}
	} else if st.Loaded == nil {
		return fmt.Errorf("give the repository from the recovery sheet: --repository rest:https://HOST:PORT/PATH/, s3:…, b2:…, rclone:REMOTE:PATH, or a folder on a pool here. Or the linked system it is on: --from-system ADDRESS --name THIS-NAS'S-OLD-NAME")
	}

	ch := recovery.Choices{LeaveOut: listOf(*sf.leaveOut), Answers: map[string]string{}}
	for _, a := range listOf(*sf.answer) {
		q, v, ok := strings.Cut(a, "=")
		if !ok {
			return fmt.Errorf("--answer is QUESTION=ANSWER, as the review shows them")
		}
		ch.Answers[q] = v
	}
	var r recovery.Review
	for {
		if err := c.post("/api/v1/recovery/review", ch, &r); err != nil {
			return err
		}
		if r.Open == 0 || *f.dryRun || *f.yes || out.json {
			break
		}
		for _, q := range r.Questions {
			if q.Answer != "" {
				continue
			}
			fmt.Printf("\n%s\n%s\n", q.Title, q.Why)
			for i, o := range q.Options {
				fmt.Printf("  %d. %s\n", i+1, o.Label)
			}
			fmt.Print("Which? ")
			n, err := strconv.Atoi(strings.TrimSpace(readLine()))
			if err != nil || n < 1 || n > len(q.Options) {
				return errNotConfirmed
			}
			ch.Answers[q.ID] = q.Options[n-1].Value
		}
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(r, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	printReview(out, r)
	var notes, warnings []string
	if p := r.Packages; p != nil && p.Plan != nil {
		notes, warnings = append(notes, p.Plan.Notes...), append(warnings, p.Plan.Warnings...)
	} else if p != nil && p.Cannot != "" {
		warnings = append(warnings, "What comes back needs tools Packrat can't install here: "+p.Cannot)
	}
	notes = append(notes, "Nothing is formatted, and nothing starts by itself afterwards. Files replaced here are kept in /etc/packrat/backup.")
	if st.Mode == "read-only" {
		warnings = append(warnings, "Packrat is in read-only mode: restoring switches it to managing.")
	}
	if r.Open > 0 {
		warnings = append(warnings, "Answer the questions first, with --answer QUESTION=ANSWER[,…].")
	}
	if r.Open > 0 && !*f.dryRun {
		return errors.New(warnings[len(warnings)-1])
	}
	if err := review(nil, notes, warnings, f); err != nil {
		if errors.Is(err, errDryRun) {
			return nil
		}
		return err
	}
	var j jobs.Job
	if err := c.post("/api/v1/recovery/start", map[string]any{"choices": ch, "revision": r.Revision, "managing": true}, &j); err != nil {
		return err
	}
	unmute()
	return restoreJob(c, out, j.ID)
}

func restoreJob(c *client, out *printer, id int64) error {
	if !out.json {
		fmt.Printf("Started as job %d. It goes on if you press Ctrl+C.\n", id)
	}
	err := waitJob(c, out, id)
	if out.json {
		return err
	}
	st, _, e := getRestore(c)
	if e != nil {
		return errors.Join(err, e)
	}
	printRestored(out, st)
	return err
}

// loadBackup finds the backups in the repository and fetches one.
func loadBackup(c *client, out *printer, f poolFlags, uf userFlags, rf resticFlags, sf restoreFlags, mode string, say func(...any)) error {
	repo, err := restic.ParseRepo(*rf.repository)
	if err != nil {
		return err
	}
	q := recovery.Request{Access: restic.Access{Repo: repo, Region: *rf.region}, OldOff: *sf.oldOff}
	if repo.Kind == "local" {
		var ps struct {
			Pools []recovery.Source `json:"pools"`
		}
		if _, err := c.get("/api/v1/recovery/pools", &ps); err != nil {
			return err
		}
		var names []string
		for _, p := range ps.Pools {
			names = append(names, p.Name)
			if p.ID == *sf.pool || p.Name == *sf.pool || (*sf.pool == "" && len(ps.Pools) == 1) {
				q.Pool = p.ID
			}
		}
		if q.Pool == "" {
			return fmt.Errorf("say which pool the folder is on: --on-pool %s", strings.Join(names, "|"))
		}
	}
	if err := readTools(c, out, f, repo.Kind, mode, say); err != nil {
		return err
	}
	if uf.set["cacert"] {
		b, err := os.ReadFile(*rf.cacert)
		if err != nil {
			return err
		}
		q.CACertPEM = string(b)
	}
	if repo.Kind == "rclone" {
		if *sf.rcloneConf == "" {
			return fmt.Errorf("give --rclone-conf FILE: the lines of the remote %s from the recovery sheet", repo.Remote)
		}
		b, err := os.ReadFile(*sf.rcloneConf)
		if err != nil {
			return err
		}
		q.RcloneConf = string(b)
	}
	if label := map[string][2]string{"s3": {"S3 access key ID: ", "S3 secret key: "}, "b2": {"B2 account ID or key ID: ", "B2 application key: "},
		"rest": {"REST server user name (Enter: none): ", "REST server password: "}}[repo.Kind]; label[0] != "" {
		prompt(out, label[0])
		if q.KeyID = strings.TrimSpace(readLine()); q.KeyID != "" {
			if q.Key, err = secret(out, label[1]); err != nil {
				return err
			}
		}
	}
	return pickBackup(c, out, q, "Repository password: ", sf, say)
}

// loadLinked reads the backup from a linked system: an address links to it
// first, as the old NAS, and a linked system's name goes on with that link.
func loadLinked(c *client, out *printer, f poolFlags, sf restoreFlags, mode string, say func(...any)) error {
	if err := readTools(c, out, f, "linked", mode, say); err != nil {
		return err
	}
	var v struct {
		Systems     []recovery.LinkedSource `json:"systems"`
		Certificate string                  `json:"certificate"`
	}
	find := func(name string) (*recovery.LinkedSource, error) {
		if _, err := c.get("/api/v1/recovery/linked", &v); err != nil {
			return nil, err
		}
		for i := range v.Systems {
			if v.Systems[i].Name == name {
				return &v.Systems[i], nil
			}
		}
		return nil, nil
	}
	s, err := find(*sf.fromSystem)
	if err != nil {
		return err
	}
	if s == nil {
		if *sf.name == "" {
			return fmt.Errorf("give this NAS's old name too, as it is on the recovery sheet: --name NAME")
		}
		q := recovery.LinkedRequest{Address: *sf.fromSystem, Name: *sf.name}
		if q.Code = *sf.code; q.Code != "" { // given
		} else if q.Code, err = secret(out, "Link code from the other system (System › Systems there, or pkr systems code --watch-only): "); err != nil {
			return err
		}
		var p systems.Preview
		if err := c.post("/api/v1/recovery/linked/check", q, &p); err != nil {
			return err
		}
		q.Address, q.Fingerprint = p.URL, p.Fingerprint
		say("\n" + p.Name + " answered (" + p.About + "). Its certificate is\n  " + p.Fingerprint + "\nCheck that it's the one on your recovery sheet.")
		var warn []string
		if mode == "read-only" {
			warn = append(warn, "Packrat is in read-only mode: linking switches it to managing.")
		}
		if err := review(nil, []string{"Links this NAS to " + p.Name + " as " + q.Name + ", watch only."}, warn, f); err != nil {
			if errors.Is(err, errDryRun) {
				return errors.New("link first: the review can only be made once the backup can be read")
			}
			return err
		}
		s = &recovery.LinkedSource{}
		if err := c.post("/api/v1/recovery/linked", map[string]any{"address": q.Address, "code": q.Code, "fingerprint": q.Fingerprint, "name": q.Name, "managing": true}, s); err != nil {
			return err
		}
		if s, err = find(s.Name); err != nil {
			return err
		}
	}
	for told := false; s != nil && s.State == "waiting"; {
		if !told {
			told = true
			say(fmt.Sprintf("\nWaiting for %s: its admin has to confirm that this is the same NAS as before.\nThere, open Backups › Copies from other systems › %s, or run: pkr systems copies %s   (it shows the command for your yes)\nThis NAS's certificate, to compare:\n  %s\nIf you press Ctrl+C, go on later with: pkr settings restore --from-system %s", s.Name, s.As, s.As, v.Certificate, s.Name))
		}
		time.Sleep(5 * time.Second)
		if s, err = find(s.Name); err != nil {
			return err
		}
	}
	if s == nil {
		return fmt.Errorf("the link is gone: link again")
	}
	if s.State != "ready" {
		return fmt.Errorf("%s: %s", s.Name, s.Reason)
	}
	if n := len(s.Datasets); n > 0 {
		say(fmt.Sprintf("%s also keeps %s of %s. To bring them back after the settings: pkr replication copies %s", s.Name, count(n, "dataset"), s.As, s.Name))
	}
	return pickBackup(c, out, recovery.Request{Access: restic.Access{Repo: config.Repo{Kind: "linked", System: s.Name}}}, "Password (on the recovery sheet): ", sf, say)
}

// pickBackup asks for the password, lists the backups and fetches one.
func pickBackup(c *client, out *printer, q recovery.Request, ask string, sf restoreFlags, say func(...any)) (err error) {
	if q.Password, err = secret(out, ask); err != nil {
		return err
	}
	var found struct {
		Backups []restic.FoundSettings `json:"backups"`
	}
	if err := c.post("/api/v1/recovery/find", q, &found); err != nil {
		return err
	}
	if len(found.Backups) == 0 {
		return fmt.Errorf("there's no settings backup there")
	}
	pick := -1
	for i, b := range found.Backups {
		if *sf.backup == "" && i == 0 || *sf.backup != "" && strings.HasPrefix(b.ID, *sf.backup) {
			pick = i
			break
		}
	}
	rows := [][]string{{"", "BACKUP", "TAKEN", "OF", "SIZE"}}
	for i, b := range found.Backups {
		rows = append(rows, []string{map[bool]string{true: "*"}[i == pick], b.ID[:8], b.Time.Local().Format("2 Jan 2006 15:04"), b.Host, bytes(b.SizeBytes)})
	}
	if !out.json {
		out.table(rows)
	}
	if pick < 0 {
		return fmt.Errorf("no backup %s there", *sf.backup)
	}
	say("Reading " + found.Backups[pick].ID[:8] + " (another one: --backup ID)")
	return c.post("/api/v1/recovery/load", map[string]string{"id": found.Backups[pick].ID}, nil)
}

// readTools installs what reading a backup of this kind needs.
func readTools(c *client, out *printer, f poolFlags, kind, mode string, say func(...any)) error {
	var needs recovery.Needs
	if _, err := c.get("/api/v1/recovery/tools?kind="+url.QueryEscape(kind), &needs); err != nil {
		return err
	}
	if len(needs.Missing) > 0 {
		say("To read the backup, and to see the pools here, Packrat needs:")
		for _, n := range needs.Missing {
			say("  " + n.Name + ", " + n.Why)
		}
		if needs.Plan == nil {
			return errors.New(needs.Cannot)
		}
		warnings := needs.Plan.Warnings
		if mode == "read-only" {
			warnings = append(warnings, "Packrat is in read-only mode: installing switches it to managing.")
		}
		if err := review(needs.Plan.Commands, needs.Plan.Notes, warnings, f); err != nil {
			if errors.Is(err, errDryRun) {
				return errors.New("install these first: the review can only be made once the backup can be read")
			}
			return err
		}
		var j jobs.Job
		if err := c.post("/api/v1/recovery/tools", map[string]any{"kind": kind, "revision": needs.Plan.Revision, "managing": true}, &j); err != nil {
			return err
		}
		if j2, err := followJob(c, out, j.ID); err != nil {
			return err
		} else if !jobSucceeded(j2) {
			return fmt.Errorf("installing didn't work: pkr job show %d", j.ID)
		}
	}
	return nil
}

// prompt and secret ask on stderr with --json, whose output is only JSON.
func prompt(out *printer, s string) {
	if out.json {
		fmt.Fprint(os.Stderr, s)
		return
	}
	fmt.Print(s)
}

func secret(out *printer, s string) (string, error) {
	if out.json {
		fmt.Fprint(os.Stderr, s)
		s = ""
	}
	return readSecret(s)
}

var stateWords = map[string]string{recovery.Restored: "restored", recovery.Same: "already here", recovery.Differs: "differs, stays as it is here", recovery.Waits: "waits",
	recovery.Missing: "missing", recovery.Ask: "question", recovery.Left: "left out", recovery.Cannot: "can't be restored"}

func printReview(out *printer, r recovery.Review) {
	fmt.Printf("\nFrom %s, %s, Packrat %s on %s. This system is %s.\n\n", r.Backup.Host, r.Backup.Time.Local().Format("2 Jan 2006 15:04"), r.Packrat, r.Distribution, r.Here)
	rows := [][]string{{"GROUP", "WHAT", "", "WHY"}}
	for _, g := range r.Groups {
		name := g.Title + map[bool]string{false: " (" + g.Key + ")"}[g.Fixed]
		if g.State == recovery.Left {
			rows = append(rows, []string{name, "", "left out", ""})
			continue
		}
		for _, i := range g.Items {
			rows = append(rows, []string{name, i.Name, stateWords[i.State], i.Why})
			name = ""
		}
	}
	out.table(rows)
	if p := r.Packages; p != nil && p.Plan != nil {
		fmt.Println("\nInstalled first")
		for _, c := range p.Plan.Commands {
			fmt.Println("  $ " + strings.ReplaceAll(c, "\n", "\n    "))
		}
	}
	for _, g := range r.Groups {
		if len(g.Commands)+len(g.Files) == 0 || g.State == recovery.Left {
			continue
		}
		fmt.Println("\n" + g.Title)
		for _, c := range g.Commands {
			fmt.Println("  $ " + c)
		}
		for _, p := range g.Files {
			fmt.Println("  ~ " + p)
		}
	}
	for _, q := range r.Questions {
		fmt.Printf("\n? %s\n  %s\n", q.Title, q.Why)
		for _, o := range q.Options {
			mark := " "
			if o.Value == q.Answer {
				mark = "*"
			}
			fmt.Printf("  %s --answer %s=%s   %s\n", mark, q.ID, o.Value, o.Label)
		}
	}
	for _, u := range r.Unknown {
		fmt.Fprintln(os.Stderr, "\nThe backup couldn't say: "+u)
	}
}

// printRestored is the result page: what is paused, off, waiting, by hand.
func printRestored(out *printer, st *restoreStatus) {
	list := func(head string, ps []recovery.Pending) {
		if len(ps) == 0 {
			return
		}
		fmt.Println("\n" + head)
		for _, p := range ps {
			fmt.Println("  " + strings.TrimSuffix(p.Title+" · "+p.Waits, " · "))
		}
	}
	if st.Host != "" {
		fmt.Println("\nRestored from " + st.Host + ".")
	}
	if p := st.Progress; p != nil {
		for _, x := range p.Problems {
			fmt.Fprintln(os.Stderr, "! "+x)
		}
	}
	list("Paused: look at your files and shares first, then pkr settings resume", st.Paused)
	list("Turned off, because they must not run twice: when the old NAS is off, pkr settings turn-on --old-nas-off", st.Off)
	if len(st.Waiting) > 0 {
		fmt.Println("\nWaiting: bring the pool here, then pkr settings restore")
		for _, i := range st.Waiting {
			fmt.Println("  " + i.Name + " · " + i.Why)
		}
	}
	if len(st.Network) > 0 {
		fmt.Println("\nThe old NAS's network, to set by hand (pkr net set):")
		for _, n := range st.Network {
			if n.Address != "" || n.Mode != "" {
				fmt.Println("  " + strings.TrimSpace(n.Name+"  "+n.Mode+"  "+n.Address))
			}
		}
	}
	if len(st.Stacks) > 0 {
		fmt.Println("\nStacks are listed, not started: " + strings.Join(st.Stacks, ", ") + " (pkr stack start NAME)")
	}
	if len(st.Locked) > 0 {
		fmt.Println("\nStill locked: " + strings.Join(st.Locked, ", "))
	}
	if st.Tailscale {
		fmt.Println("\nTailscale: sign in again (pkr tailscale up)")
	}
}

func cmdSettingsRestored(c *client, out *printer) error {
	st, body, err := getRestore(c)
	if err != nil || out.raw(body) {
		return err
	}
	if st.Host == "" && st.Loaded == nil {
		fmt.Println("No settings were restored here.")
		return nil
	}
	if st.Loaded != nil && st.Progress == nil {
		fmt.Println("The backup of " + st.Loaded.Host + " is loaded, not restored: pkr settings restore, or pkr settings restore forget")
	}
	printRestored(out, st)
	return nil
}

// cmdSettingsResume and cmdSettingsTurnOn: all, or one KIND NAME.
func cmdSettingsResume(c *client, out *printer, what []string, f poolFlags, turnOn, oldOff bool) error {
	st, _, err := getRestore(c)
	if err != nil {
		return err
	}
	from := st.Paused
	if turnOn {
		from = st.Off
	}
	var pick []recovery.Pending
	for _, p := range from {
		if len(what) == 0 && p.Waits == "" || len(what) > 0 && (what[0] == p.Name || len(what) == 2 && what[0] == p.Kind && what[1] == p.Name) {
			pick = append(pick, p)
		}
	}
	if len(pick) == 0 {
		return fmt.Errorf("there's nothing like that to %s: pkr settings restore status", map[bool]string{false: "resume", true: "turn on"}[turnOn])
	}
	if turnOn && !oldOff && !*f.dryRun {
		return fmt.Errorf("make sure the old NAS is off, or no longer has these settings, then add --old-nas-off")
	}
	unmute, err := jsonChange(out, *f.yes || *f.dryRun)
	if err != nil {
		return err
	}
	defer unmute()
	fmt.Println(map[bool]string{false: "Resume:", true: "Turn on:"}[turnOn])
	paused, off := []config.PausedJob{}, []config.HeldAccess{}
	for _, p := range pick {
		fmt.Println("  " + p.Title)
		paused, off = append(paused, config.PausedJob{Kind: p.Kind, Name: p.Name}), append(off, config.HeldAccess{Kind: p.Kind, Name: p.Name})
	}
	if err := review(nil, nil, nil, f); err != nil {
		if errors.Is(err, errDryRun) {
			return nil
		}
		return err
	}
	var res struct {
		Done     []string `json:"done"`
		Problems []string `json:"problems"`
	}
	if turnOn {
		err = c.post("/api/v1/recovery/turn-on", map[string]any{"items": off, "confirmed": true}, &res)
	} else {
		err = c.post("/api/v1/recovery/resume", map[string]any{"items": paused}, &res)
	}
	if err != nil {
		return err
	}
	unmute()
	if len(res.Problems) > 0 {
		return applied(out, res, false, strings.Join(res.Problems, "\n"), nil, "")
	}
	return applied(out, res, true, "", res.Done, "")
}
