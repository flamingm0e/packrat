package main

// pkr subvolume: Btrfs subvolumes and snapshots (Phase 6).

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"packrat/internal/subvols"
)

type subvolFlags struct {
	preset, name         *string
	recursive, withSnaps *bool
}

func getSubvols(c *client, pool string) (*subvols.Overview, []byte, error) {
	var r struct {
		Overview subvols.Overview `json:"overview"`
	}
	body, err := c.get("/api/v1/subvolumes?pool="+url.QueryEscape(pool), &r)
	return &r.Overview, body, err
}

func cmdSubvolList(c *client, out *printer, pool string, snaps bool) error {
	if pool == "" {
		return fmt.Errorf("usage: pkr subvolume %s <pool>", map[bool]string{true: "snapshots", false: "list"}[snaps])
	}
	ov, body, err := getSubvols(c, pool)
	if err != nil || out.raw(body) {
		return err
	}
	if snaps {
		rows := [][]string{{"SNAPSHOT", "OF", "TAKEN"}}
		for _, s := range ov.Snapshots {
			t := "-"
			if s.Created != nil {
				t = s.Created.Format("2 Jan 2006 15:04")
			}
			rows = append(rows, []string{s.Path, orDash(s.Of), t})
		}
		out.table(rows)
		return nil
	}
	fmt.Printf("%s · %s · mounted at %s · compression %s\n\n", ov.Name, ov.Layout, ov.Mount, orDash(ov.MountCompression))
	rows := [][]string{{"SUBVOLUME", "COMPRESSION", "COPY-ON-WRITE", "READ-ONLY", "SNAPSHOTS", "NEWEST"}}
	for _, s := range ov.Subvolumes {
		comp := s.Compression
		if comp == "" {
			comp = orDash(ov.MountCompression) + " (mount)"
		}
		newest := "-"
		if s.Newest != nil {
			newest = s.Newest.Format("2 Jan 15:04")
		}
		rows = append(rows, []string{s.Path, comp, map[bool]string{true: "off", false: "on"}[s.NoCOW], map[bool]string{true: "yes", false: "no"}[s.ReadOnly], strconv.Itoa(s.Snapshots), newest})
	}
	out.table(rows)
	if ov.ReadOnly != "" {
		fmt.Println("\n" + ov.ReadOnly)
	}
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// splitPoolPath: vault/photos/2025 → vault, photos/2025.
func splitPoolPath(s string) (string, string, error) {
	pool, p, ok := strings.Cut(s, "/")
	if !ok || pool == "" || p == "" {
		return "", "", fmt.Errorf("%q: give POOL/PATH, like vault/photos", s)
	}
	return pool, p, nil
}

func cmdSubvolChange(c *client, out *printer, action string, args []string, f poolFlags, sf subvolFlags) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: pkr subvolume %s <pool>/<path> …", action)
	}
	pool, p, err := splitPoolPath(args[0])
	if err != nil {
		return err
	}
	q := subvols.Request{Action: action, Pool: pool, Path: p}
	switch action {
	case "create":
		q.Preset = *sf.preset
	case "set":
		for _, kv := range args[1:] {
			k, v, ok := strings.Cut(kv, "=")
			switch {
			case ok && k == "compression":
				q.Compression = &v
			case ok && (k == "read-only" || k == "ro"):
				b, err := strconv.ParseBool(v)
				if err != nil {
					return fmt.Errorf("read-only=true or read-only=false")
				}
				q.ReadOnly = &b
			default:
				return fmt.Errorf("use compression=none|zstd:1|zstd:3|lzo|inherit or read-only=true|false")
			}
		}
	case "snapshot":
		q.Name = *sf.name
	case "rename":
		if len(args) < 2 {
			return fmt.Errorf("usage: pkr subvolume rename <pool>/<path> <pool>/<new-path>")
		}
		np, nq, err := splitPoolPath(args[1])
		if err != nil {
			return err
		}
		if np != pool {
			return fmt.Errorf("the new path must be in the same pool (%s)", pool)
		}
		q.NewPath = nq
	case "delete":
		q.WithSnapshots = *sf.withSnaps
	}
	var pl subvols.Plan
	if err := c.post("/api/v1/subvolumes/plan", q, &pl); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	label := pl.Pool + "/" + pl.Path
	if err := jsonNeeds(out, action == "delete" && *f.confirm == "", "add --confirm "+label+" (delete always wants the name)"); err != nil {
		return err
	}
	unmute, err := jsonChange(out, *f.yes)
	if err != nil {
		return err
	}
	defer unmute()
	fmt.Printf("%s %s\n\nWhat Packrat will run:\n", strings.ToUpper(action[:1])+action[1:], label)
	for _, cmd := range pl.Commands {
		fmt.Println("  " + cmd)
	}
	if len(pl.Deletes) > 1 {
		fmt.Printf("\nThis deletes for good:\n  %s\n", strings.Join(pl.Deletes, "\n  "))
		if !*sf.recursive && !*f.dryRun && action == "delete" {
			kids := 0
			for _, d := range pl.Deletes {
				if strings.HasPrefix(d, label+"/") {
					kids++
				}
			}
			if kids > 0 {
				return fmt.Errorf("%s has subvolumes inside it: add --recursive to delete them too", label)
			}
		}
	}
	printInUse(pl.InUse)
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
	if pl.Blocked != "" {
		return fmt.Errorf("%s", pl.Blocked)
	}
	q.Revision = pl.Revision
	switch {
	case action == "delete":
		if !typedName(label, *f.confirm, "delete it") {
			return fmt.Errorf("nothing deleted: the name given didn't match %s", label)
		}
		q.Confirm = label
	case !*f.yes:
		fmt.Print("\nApply this plan? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	var res subvols.Result
	if err := c.post("/api/v1/subvolumes/apply", q, &res); err != nil {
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
	if !out.json {
		fmt.Println("\nDone.")
	}
	return nil
}
