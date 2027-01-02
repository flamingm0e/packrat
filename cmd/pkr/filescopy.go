package main

// pkr files cp: copy between shares, pools and disks (Phase 16), and to or
// from a remote: the same API as Copy to… in Files.

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"packrat/internal/api"
	"packrat/internal/files"
	"packrat/internal/jobs"
)

const cpUsage = "usage: pkr files cp FROM:PATH… TO:FOLDER [--replace newer|differ] [--dry-run] [--yes] [--wait], like pkr files cp pool/tank:photos pool/archive:old"

// copyRequest reads FROM:PATH… TO:FOLDER. Every FROM is in one place;
// after the first, its name can be left out.
func copyRequest(args []string) (files.CopyRequest, error) {
	var q files.CopyRequest
	if len(args) < 2 {
		return q, errors.New(cpUsage)
	}
	for i, a := range args[:len(args)-1] {
		if i > 0 && !strings.Contains(a, ":") {
			q.Paths = append(q.Paths, strings.Trim(a, "/"))
			continue
		}
		place, p, err := splitPlace(a)
		if err != nil {
			return q, err
		}
		if i > 0 && place != q.Place {
			return q, fmt.Errorf("copy from one place at a time: %s and %s are two", q.Place, place)
		}
		if p == "" {
			return q, fmt.Errorf("%s: name what to copy inside %s", a, place)
		}
		q.Place, q.Paths = place, append(q.Paths, p)
	}
	last := args[len(args)-1]
	if !strings.Contains(last, ":") {
		return q, fmt.Errorf("give the destination as TO:FOLDER (%s: is its top)", last)
	}
	var err error
	q.ToPlace, q.To, err = splitPlace(last)
	return q, err
}

const mvUsage = "usage: pkr files mv SHARE:PATH NEW-PATH (in the same place), or pkr files mv FROM:PATH… TO:FOLDER [--replace newer|differ] [--dry-run] [--yes] [--wait]"

// moveRequest tells the two kinds of pkr files mv apart: with TO:FOLDER it's
// a move to another place, a job with a review; false is a new path in the
// same place. A new path can have a colon in it, with or without its
// place's name in front: isPlace knows the places, isFolder their folders.
func moveRequest(args []string, isPlace func(string) bool, isFolder func(place, p string) bool) (files.CopyRequest, bool, error) {
	if len(args) < 2 {
		return files.CopyRequest{}, false, errors.New(mvUsage)
	}
	if len(args) == 2 && !strings.Contains(args[1], ":") {
		return files.CopyRequest{}, false, nil
	}
	if len(args) == 2 && !strings.HasPrefix(args[1], "remote:") {
		from, _, err := splitPlace(args[0])
		if err != nil {
			return files.CopyRequest{}, false, err
		}
		to, p, err := splitPlace(args[1])
		if err != nil || !isPlace(to) || to == from && p != "" && !isFolder(to, p) {
			return files.CopyRequest{}, false, nil
		}
	}
	q, err := copyRequest(args)
	if err != nil {
		return q, false, err
	}
	if strings.HasPrefix(q.Place, "remote:") || strings.HasPrefix(q.ToPlace, "remote:") {
		return q, false, errors.New("files can't be moved to or from a remote: use pkr files cp, look at the copy, then pkr files rm")
	}
	q.Move = true
	return q, true, nil
}

func cmdFilesCopy(c *client, out *printer, args []string, replace string, po poolFlags, mf maintFlags) error {
	q, err := copyRequest(args)
	if err != nil {
		return err
	}
	return runCopy(c, out, q, replace, po, mf)
}

// runCopy reviews and starts a copy, or a move (q.Move).
func runCopy(c *client, out *printer, q files.CopyRequest, replace string, po poolFlags, mf maintFlags) error {
	if q.Replace = replace; !slices.Contains([]string{"", files.ReplaceNewer, files.ReplaceDiffer}, replace) {
		return errors.New("give --replace newer (files older than the copy) or --replace differ (every file that differs)")
	}
	req := api.FilesCopy{CopyRequest: q}
	if strings.HasPrefix(q.Place, "remote:") || strings.HasPrefix(q.ToPlace, "remote:") {
		if replace != "" {
			return errors.New("--replace is for copies between shares, pools and disks: to or from a remote, files that changed are always replaced")
		}
		if !out.json {
			fmt.Printf("Copy %s from %s to %s:%s\n", count(len(q.Paths), "item"), q.Place, q.ToPlace, q.To)
		}
		notes := []string{"rclone copies them as a job. Files already there unchanged are skipped, changed ones are replaced (the old ones are not kept), and nothing is deleted at the destination."}
		if out.json && *po.dryRun {
			b, _ := json.MarshalIndent(map[string]any{"copy": q, "notes": notes}, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		unmute, err := jsonChange(out, *po.yes)
		if err != nil {
			return err
		}
		err = review(nil, notes, nil, po)
		unmute()
		if err != nil {
			if errors.Is(err, errDryRun) {
				return nil
			}
			return err
		}
	} else {
		var pl files.CopyPlan
		body, err := c.postRaw("/api/v1/files/copy/plan", q, &pl)
		if err != nil {
			return err
		}
		if out.json && (*po.dryRun || pl.Problem != "") {
			fmt.Println(string(body))
			if pl.Problem != "" {
				return errors.New(pl.Problem)
			}
			return nil
		}
		if !out.json {
			printCopyPlan(&pl)
		}
		if pl.Problem != "" {
			return errors.New(pl.Problem)
		}
		if out.json {
			if !*po.yes {
				return errors.New("--json needs --dry-run or --yes")
			}
		} else if err := review(strings.Split(pl.Command, "\n"), pl.Notes, pl.Warnings, po); err != nil {
			if errors.Is(err, errDryRun) {
				return nil
			}
			return err
		}
		req.Revision = pl.Revision
	}
	var j jobs.Job
	if err := c.post("/api/v1/files/copy", req, &j); err != nil {
		return err
	}
	if out.json && !*mf.wait {
		b, _ := json.MarshalIndent(j, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if !out.json {
		fmt.Printf("\nStarted job %d. Follow it with: pkr job show %d\n", j.ID, j.ID)
	}
	if *mf.wait {
		return waitJob(c, out, j.ID)
	}
	return nil
}

func printCopyPlan(pl *files.CopyPlan) {
	verb := "Copy"
	if pl.Move {
		verb = "Move"
	}
	fmt.Printf("%s %s from %s to %s\n", verb, count(len(pl.Paths), "item"), pl.Place, pl.ToPlace)
	for _, p := range pl.Paths {
		fmt.Println("  " + p)
	}
	fmt.Println()
	fmt.Println("Into:    " + pl.Into)
	size := fmt.Sprintf("%s in %s", files.Size(pl.Bytes), count(int(pl.Files), "file"))
	if pl.Same > 0 {
		size += fmt.Sprintf("; %s already there, %s to copy", count(int(pl.Same), "file"), files.Size(pl.NewBytes))
	}
	fmt.Println("Size:    " + size)
	if pl.ReplacesCount > 0 {
		fmt.Printf("Replace: %s, %s; the old ones go to the recycle bin of %s\n", count(int(pl.ReplacesCount), "file"), files.Size(pl.ReplacesBytes), strings.Join(pl.Bins, ", "))
	}
	fmt.Println("Room:    " + files.Size(pl.Free) + " free")
	fmt.Println("Owners:  " + pl.Owners)
	list := func(what string, names []string, n int64) {
		if n == 0 {
			return
		}
		fmt.Printf("\n%s (%d):\n", what, n)
		for _, d := range names {
			fmt.Println("  " + d)
		}
		if more := n - int64(len(names)); more > 0 {
			fmt.Printf("  … and %d more\n", more)
		}
	}
	if len(pl.OriginBins) > 0 {
		fmt.Println("Then:    the originals go to the recycle bin of " + strings.Join(pl.OriginBins, ", "))
	}
	list("Not moved, nor copied", pl.Stays, int64(len(pl.Stays)))
	list("Replaced", pl.Replaces, pl.ReplacesCount)
	list("Not copied, a different file has the name", pl.Differ, pl.DifferCount)
	if pl.Replace == "" && pl.CanDiffer > 0 {
		fmt.Printf("To replace them: --replace differ (%d), or --replace newer for those older than the copy (%d)\n", pl.CanDiffer, pl.CanNewer)
	}
}

// replaceFlag is --replace: on its own for files put and restore, with
// newer or differ for files cp.
type replaceFlag string

func (f *replaceFlag) String() string {
	if f == nil {
		return ""
	}
	return string(*f)
}
func (f *replaceFlag) Set(s string) error { *f = replaceFlag(s); return nil }
func (f *replaceFlag) IsBoolFlag() bool   { return true }
func (f *replaceFlag) on() bool           { return *f != "" && *f != "false" }
