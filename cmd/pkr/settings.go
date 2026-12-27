package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"packrat/internal/jobs"
	"packrat/internal/restic"
)

// pkr settings: the backup of this NAS's own settings (Phase 18 part 1),
// as Backups › Settings.

func getSettings(c *client, fresh bool) (*restic.SettingsView, []byte, error) {
	var v restic.SettingsView
	p := "/api/v1/settings-backup"
	if fresh {
		p += "?fresh=1"
	}
	body, err := c.get(p, &v)
	return &v, body, err
}

func sheetText(s restic.SheetState) string {
	switch {
	case s.Saved == "":
		return "not saved yet: pkr settings sheet FILE"
	case s.Current:
		return "saved " + day(s.Saved) + ", still right"
	}
	return "saved " + day(s.Saved) + ", but it no longer matches: save a new one (pkr settings sheet FILE)"
}

func day(s string) string {
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.Format("Jan 2, 2006")
	}
	return s
}

// cmdSettingsList shows the settings backup and its copies.
func cmdSettingsList(c *client, out *printer) error {
	v, body, err := getSettings(c, true)
	if err != nil || out.raw(body) {
		return err
	}
	if !v.On {
		fmt.Println("This NAS's settings aren't backed up. If the system disk fails, users, shares, backup plans, keys and passwords are lost with it.")
		if len(v.Repos)+len(v.Systems) == 0 {
			fmt.Println("Add a restic repository first (pkr restic repo add <name> --repo …), then: pkr settings backup --repository <name>")
			return nil
		}
		fmt.Println("Turn it on with: pkr settings backup --repository NAME[,NAME], --to-system NAME, or both")
		fmt.Println()
	}
	rows := [][]string{{"PLACE", "WHERE", "USED", "HELPS IF", "LAST RUN"}}
	for _, s := range v.Systems {
		used, last := "no", "-"
		if s.Picked {
			used, last = "yes", lastText(s.Last)
		}
		switch {
		case s.Error != "":
			last += " (can't be read: " + s.Error + ")"
		case !s.OK && s.Picked:
			last += " (" + s.Reason + ")"
		case !s.OK:
			last = s.Reason
		}
		rows = append(rows, []string{s.Name, "Linked system", used, "the whole NAS is lost", last})
	}
	for _, r := range v.Repos {
		used := "no"
		if r.Picked {
			used = "yes"
		}
		last := "-"
		if r.Picked {
			last = lastText(r.Last)
		}
		if r.Error != "" {
			last += " (can't be read: " + r.Error + ")"
		}
		rows = append(rows, []string{r.Name, r.Where, used, map[string]string{"nas": "the whole NAS is lost", "system": "the system disk fails", "nothing": "- (on the system disk)", "unknown": "its disk survives (a server on this NAS)"}[r.Survives], last})
	}
	out.table(rows)
	if !v.On {
		return nil
	}
	next := "-"
	if v.Next != nil {
		next = v.Next.Local().Format("Mon 2 Jan 15:04")
	}
	in := fmt.Sprintf("Packrat's settings, secrets and dataset keys (%d); SMB passwords (%d)", v.InIt.DatasetKeys, v.InIt.SMBPasswords)
	if v.InIt.WireGuard {
		in += "; WireGuard's keys"
	}
	if v.InIt.Caddy {
		in += "; the reverse proxy's files"
	}
	if len(v.InIt.Stacks) > 0 {
		in += "; compose files of " + strings.Join(v.InIt.Stacks, ", ")
	}
	fmt.Println()
	keep := v.KeepText
	if len(v.Repositories) == 0 {
		keep = "every copy, until the other system's admin removes them"
	}
	out.table([][]string{{"Schedule", v.Schedule}, {"Keep", keep}, {"Next run", next}, {"In it", in}, {"Recovery sheet", sheetText(v.Sheet)}})
	for _, u := range v.InIt.Unread {
		fmt.Fprintln(os.Stderr, "\nCouldn't be read: "+u)
	}
	fmt.Println()
	if len(v.Copies) == 0 {
		fmt.Println("No copies yet.")
		return nil
	}
	rows = [][]string{{"COPY", "TAKEN", "PLACE", "SIZE"}}
	for _, s := range v.Copies {
		rows = append(rows, []string{s.ID, s.Time.Local().Format("2 Jan 2006 15:04"), s.Repository + s.System, bytes(s.SizeBytes)})
	}
	out.table(rows)
	return nil
}

// cmdSettingsBackup turns the backup on, changes it or turns it off, and
// without any of those flags runs it now.
func cmdSettingsBackup(c *client, out *printer, f poolFlags, uf userFlags, mf maintFlags, snf snapFlags, rf resticFlags, toSystem string) error {
	v, _, err := getSettings(c, false)
	if err != nil {
		return err
	}
	change := uf.set["repository"] || uf.set["to-system"] || uf.set["at"] || uf.set["keep"]
	if !change && !*mf.off {
		if !v.On {
			return fmt.Errorf("the backup of this NAS's settings is off: turn it on with pkr settings backup --repository NAME[,NAME], --to-system NAME, or both")
		}
		return runSettings(c, out, v, f, mf)
	}
	q := restic.SettingsRequest{Action: "off"}
	if !*mf.off {
		q = restic.SettingsRequest{Action: "set", Repositories: v.Repositories, Time: v.Time, Keep: v.Keep}
		for _, s := range v.Systems {
			if s.Picked {
				q.Systems = append(q.Systems, s.Name)
			}
		}
		// what isn't given stays as it is; none: no more
		if uf.set["repository"] {
			q.Repositories = noneOr(*rf.repository)
		}
		if uf.set["to-system"] {
			q.Systems = noneOr(toSystem)
		}
		if uf.set["at"] {
			q.Time = *mf.at
		}
		if uf.set["keep"] {
			if q.Keep, err = parseKeep(*snf.keep); err != nil {
				return err
			}
		}
	} else if change {
		return fmt.Errorf("give --off alone")
	}
	var pl restic.SettingsPlan
	if err := c.post("/api/v1/settings-backup/plan", q, &pl); err != nil {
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
	fmt.Println(map[bool]string{true: "Stop backing up this NAS's settings", false: "Back up this NAS's settings"}[q.Action == "off"])
	if err := review(pl.Commands, pl.Notes, pl.Warnings, f); err != nil {
		if errors.Is(err, errDryRun) {
			return nil
		}
		return err
	}
	q.Revision = pl.Revision
	var res restic.SettingsResult
	if err := c.post("/api/v1/settings-backup/apply", q, &res); err != nil {
		return err
	}
	unmute()
	if err := applied(out, res, res.OK, res.Error, res.Log, ""); err != nil || v.On || q.Action == "off" || out.json {
		return err
	}
	// just turned on: back up now, as the page does
	if v, _, err = getSettings(c, false); err != nil {
		return err
	}
	fmt.Println()
	if err := runSettings(c, out, v, f, mf); err != nil {
		return err
	}
	if v.Sheet.Saved == "" || !v.Sheet.Current {
		fmt.Println("\nSave the recovery sheet too, somewhere that isn't this NAS: pkr settings sheet FILE\nWithout it, this backup can't be opened when the system disk is gone.")
	}
	return nil
}

func noneOr(s string) []string {
	if s == "none" {
		return nil
	}
	return listOf(s)
}

// runSettings starts a run to each place.
func runSettings(c *client, out *printer, v *restic.SettingsView, f poolFlags, mf maintFlags) error {
	var errs []error
	run := func(name, run string) {
		if err := cmdRunJob(c, out, jobs.Request{Pool: run, Task: "restic"}, f, mf); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	for _, s := range v.Systems {
		if s.Picked {
			run(s.Name, s.Run)
		}
	}
	for _, r := range v.Repos {
		if r.Picked {
			run(r.Name, r.Run)
		}
	}
	return errors.Join(errs...)
}

// sheetDoc is the recovery sheet as text.
func sheetDoc(s restic.Sheet) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s - recovery sheet\n%s - Packrat %s - %s\n\nWhoever has this sheet can read every secret in the backup. Keep it somewhere\nthat isn't this NAS.\n", s.Hostname, day(s.Date), s.Packrat, s.Distribution)
	for _, r := range s.Repos {
		fmt.Fprintf(&b, "\n%s\n", r.Name)
		for _, l := range r.Lines {
			if strings.Contains(l.Value, "\n") {
				fmt.Fprintf(&b, "  %s:\n    %s\n", l.Label, strings.ReplaceAll(l.Value, "\n", "\n    "))
				continue
			}
			fmt.Fprintf(&b, "  %-15s %s\n", l.Label, l.Value)
		}
	}
	b.WriteString("\nTo bring this NAS back\n")
	for i, x := range s.Steps {
		fmt.Fprintf(&b, "  %d. %s\n", i+1, x)
	}
	return b.String()
}

// cmdSettingsSheet prints the recovery sheet, or saves it as a new file
// only its owner can read.
func cmdSettingsSheet(c *client, out *printer, file string, f poolFlags) error {
	if *f.dryRun { // asking for it would log that it was shown
		where := "print the recovery sheet"
		if file != "" {
			where = "save the recovery sheet as " + file + ", readable by its owner only"
		}
		fmt.Println("Would " + where + ".\n\n(dry run: nothing was shown or written)")
		return nil
	}
	if file != "" {
		if _, err := os.Lstat(file); err == nil {
			return fmt.Errorf("%s is already there: give another name", file)
		}
	}
	var s restic.Sheet
	if err := c.post("/api/v1/settings-backup/sheet", struct{}{}, &s); err != nil {
		return err
	}
	if out.json {
		b, _ := json.MarshalIndent(s, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if file == "" {
		fmt.Print(sheetDoc(s))
		if fi, err := os.Stdout.Stat(); err != nil || fi.Mode()&os.ModeCharDevice == 0 {
			return nil
		}
		fmt.Print("\nDid you print it or copy it somewhere safe? Then Packrat stops asking for it. [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return nil
		}
	} else {
		w, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, err = w.WriteString(sheetDoc(s))
		if err = errors.Join(err, w.Close()); err != nil {
			return err
		}
		fmt.Println("Saved as " + file + ". Move it somewhere that isn't this NAS: whoever has it can read every secret in the backup.")
	}
	if err := c.post("/api/v1/settings-backup/sheet/saved", map[string]string{"hash": s.Hash}, nil); err != nil {
		return fmt.Errorf("the sheet is right, but Packrat couldn't note that it was saved: %w", err)
	}
	return nil
}
