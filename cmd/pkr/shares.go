package main

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"packrat/internal/shares"
)

type shareFlags struct {
	dataset, path, rw, ro, everyone, guest, encryption, comment, clients *string
	nfs, noNFS, macos, noMacOS, dropUnknown, resetGlobal                 *bool
	timeMachine, noTimeMachine                                           *bool
	tmLimit                                                              *string
}

func getShares(c *client) (*shares.Overview, []byte, error) {
	var ov shares.Overview
	body, err := c.get("/api/v1/shares", &ov)
	return &ov, body, err
}

func accessText(a map[string]string) string {
	var parts []string
	for k, v := range a {
		parts = append(parts, k+" "+map[string]string{"r": "read", "rw": "read-write"}[v])
	}
	sort.Strings(parts)
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ", ")
}

func cmdShareList(c *client, out *printer) error {
	ov, body, err := getShares(c)
	if err != nil || out.raw(body) {
		return err
	}
	rows := [][]string{{"SHARE", "PATH", "SMB", "NFS", "RSYNC", "WEBDAV", "ACCESS"}}
	for _, s := range ov.Shares {
		rows = append(rows, []string{s.Name, s.Path, onOff(s.SMB.On), onOff(s.NFS.On), onOff(s.Rsync.On), onOff(s.WebDAV), accessText(s.Access)})
	}
	if len(ov.Shares) == 0 {
		fmt.Println("Packrat doesn't manage any shares yet.")
	} else {
		out.table(rows)
	}
	if len(ov.Found) > 0 {
		fmt.Println("\nFound on this system (not managed by Packrat):")
		rows = [][]string{{"SHARE", "PATH", "PROTOCOLS", "WHO", "IN"}}
		for _, f := range ov.Found {
			var p []string
			if f.SMB {
				p = append(p, "SMB")
			}
			if f.NFS {
				p = append(p, "NFS")
			}
			path := f.Path
			if path == "" {
				path = "-"
			}
			rows = append(rows, []string{f.Name, path, strings.Join(p, " "), f.Who, f.Where})
		}
		out.table(rows)
	}
	for _, k := range []string{"smb", "nfs"} {
		s := ov.Services[k]
		state := "not installed"
		if s.Installed {
			state = map[bool]string{true: "running", false: "installed, not running"}[s.Active]
		}
		who := "none yet (Packrat writes it with the first share)"
		switch {
		case s.Managed:
			who = "written by Packrat"
		case s.Existing:
			who = "existing file (Packrat takes it over, with a backup, at the first share)"
		}
		fmt.Printf("\n%s: %s · %s %s", strings.ToUpper(k), state, s.Config, who)
	}
	fmt.Println()
	return nil
}

func cmdShareShow(c *client, out *printer, name string) error {
	if name == "" {
		return fmt.Errorf("usage: pkr share show <name>")
	}
	ov, _, err := getShares(c)
	if err != nil {
		return err
	}
	for _, s := range ov.Shares {
		if s.Name != name {
			continue
		}
		if out.json {
			b, _ := json.MarshalIndent(s, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		on := s.Source
		if s.FSType != "" {
			on += " (" + s.FSType + ")"
		}
		out.table([][]string{{"Share", s.Name}, {"Path", s.Path}, {"On", on}, {"Access", accessText(s.Access)}})
		if s.SMB.On {
			fmt.Printf("\nSMB: %s\n", s.Connect["smb"])
			for _, l := range s.SMB.Lines {
				fmt.Println("  " + l)
			}
			if s.SMB.TimeMachine {
				lim := "up to the pool's free space"
				if s.SMB.TMLimit != "" {
					lim = "limit " + s.SMB.TMLimit
				}
				av := ov.Services["avahi"]
				ann := "announced to Macs (Avahi running)"
				if !av.Active {
					ann = "not announced: Avahi isn't running, so Macs need the address (smb://…)"
				}
				fmt.Printf("\nTime Machine: on, %s; %s\n", lim, ann)
			}
		}
		if s.NFS.On {
			fmt.Printf("\nNFS: %s\n  %s\n", s.Connect["nfs"], strings.ReplaceAll(s.NFS.Line, "\n", "\n  "))
		}
		if s.WebDAV {
			fmt.Printf("\nWebDAV: %s\n  users sign in with a WebDAV password (pkr user webdav add USER DEVICE)\n", s.Connect["webdav"])
		}
		if s.Rsync.On {
			fmt.Printf("\nrsync over SSH: %s\n", s.Connect["rsync"])
			for _, k := range s.Rsync.Keys {
				st := map[bool]string{true: "read-only", false: "read-write"}[k.RO]
				if !k.Works {
					st += ", off: " + k.Why
				}
				fmt.Printf("  key %s of %s (%s)\n", k.Key, k.User, st)
			}
			if len(s.Rsync.Keys) == 0 {
				fmt.Println("  no keys yet: pkr user key add <user> <key-name> --share " + s.Name + " --key-file FILE.pub")
			}
		}
		return nil
	}
	return fmt.Errorf("no share %s (pkr share list shows them)", name)
}

// accessFrom builds the access map from --rw, --ro and --everyone.
func accessFrom(sf shareFlags) map[string]string {
	a := map[string]string{}
	for _, n := range listOf(*sf.ro) {
		a[n] = "r"
	}
	for _, n := range listOf(*sf.rw) {
		a[n] = "rw"
	}
	if e := *sf.everyone; e != "" {
		a["everyone"] = e
	}
	if g := *sf.guest; g != "" {
		a["guest"] = g
	}
	return a
}

// currentAccess is a share's access now (pkr share set --guest alone
// changes only the guests).
func currentAccess(c *client, name string) (map[string]string, error) {
	var ov shares.Overview
	if _, err := c.get("/api/v1/shares", &ov); err != nil {
		return nil, err
	}
	for _, s := range ov.Shares {
		if s.Name == name {
			a := map[string]string{}
			for k, v := range s.Access {
				a[k] = v
			}
			return a, nil
		}
	}
	return nil, fmt.Errorf("no share %s (pkr share list shows them)", name)
}

func cmdShareChange(c *client, out *printer, action string, args []string, f poolFlags, uf userFlags, sf shareFlags, preset string) error {
	if len(args) == 0 && action != "unmanage" {
		return fmt.Errorf("usage: pkr share %s <name> …", action)
	}
	if action == "unmanage" {
		args = []string{""}
	}
	q := shares.Request{Action: action, Name: args[0]}
	t, fls := true, false
	switch action {
	case "enable", "disable":
		if len(args) < 2 || (args[1] != "smb" && args[1] != "nfs" && args[1] != "rsync") {
			return fmt.Errorf("usage: pkr share %s <name> smb|nfs|rsync", action)
		}
		v := &t
		if action == "disable" {
			v = &fls
		}
		switch args[1] {
		case "smb":
			q.SMB = v
		case "nfs":
			q.NFS = v
		default:
			q.Rsync = v
		}
		q.Action = "set"
	case "create", "set":
		q.Dataset, q.Path = *sf.dataset, *sf.path
		q.Preset = preset
		if uf.set["comment"] {
			q.Comment = sf.comment
		}
		switch {
		case *uf.smb:
			q.SMB = &t
		case *uf.noSMB:
			q.SMB = &fls
		}
		switch {
		case *sf.nfs:
			q.NFS = &t
		case *sf.noNFS:
			q.NFS = &fls
		}
		switch {
		case *uf.rsync:
			q.Rsync = &t
		case *uf.noRsync:
			q.Rsync = &fls
		}
		switch {
		case *uf.webdav:
			q.WebDAV = &t
		case *uf.noWebDAV:
			q.WebDAV = &fls
		}
		switch {
		case *sf.macos:
			q.MacOS = &t
		case *sf.noMacOS:
			q.MacOS = &fls
		}
		switch {
		case *sf.timeMachine:
			q.TimeMachine = &t
		case *sf.noTimeMachine:
			q.TimeMachine = &fls
		}
		if uf.set["tm-limit"] {
			q.TMLimit = sf.tmLimit
		}
		q.Encryption = *sf.encryption
		switch {
		case uf.set["rw"] || uf.set["ro"] || uf.set["everyone"]:
			q.Access = accessFrom(sf)
		case uf.set["guest"] && action == "set":
			a, err := currentAccess(c, q.Name)
			if err != nil {
				return err
			}
			a["guest"] = *sf.guest
			q.Access = a
		case uf.set["guest"]:
			q.Access = accessFrom(sf)
		}
		if uf.set["nfs-clients"] {
			q.NFSClients = []shares.ClientRequest{}
			for _, x := range listOf(*sf.clients) {
				host, mode, _ := strings.Cut(x, "=")
				switch mode {
				case "", "rw", "ro":
				default:
					return fmt.Errorf("--nfs-clients: %q: give HOST (read-write), HOST=rw or HOST=ro", x)
				}
				q.NFSClients = append(q.NFSClients, shares.ClientRequest{Host: host, RW: mode != "ro"})
			}
		}
	case "adopt":
		q.Name, q.Names = "", args
		if *sf.dropUnknown {
			q.KeepUnknown = &fls
		}
		if *sf.resetGlobal {
			q.KeepGlobal = &fls
		}
	case "delete":
	}
	var pl shares.Plan
	if err := c.post("/api/v1/shares/plan", q, &pl); err != nil {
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
	title := map[string]string{"create": "Create share", "set": "Change share", "delete": "Stop sharing", "adopt": "Adopt", "unmanage": "Stop managing"}[q.Action]
	fmt.Printf("%s %s\n", title, pl.Name)
	if len(pl.Commands) > 0 {
		fmt.Println("\nWhat Packrat will run:")
		for _, cmd := range pl.Commands {
			fmt.Println("  " + cmd)
		}
	}
	if len(pl.Accounts) > 0 {
		fmt.Println("\nAccounts these shares use, recorded too (nothing changes for them):")
		for _, a := range pl.Accounts {
			if a.Kind == "user" {
				fmt.Printf("  user %s (UID %d)%s\n", a.Name, a.ID, map[bool]string{true: ", keeps its Samba password"}[a.SMB])
			} else {
				fmt.Printf("  group %s (GID %d, %d %s)\n", a.Name, a.ID, a.Members, map[bool]string{true: "member", false: "members"}[a.Members == 1])
			}
		}
	}
	if len(pl.Unknown) > 0 {
		fmt.Println("\nSettings Packrat doesn't know, kept word for word:")
		for _, u := range pl.Unknown {
			fmt.Println("  " + u)
		}
	}
	if len(pl.Global) > 0 {
		fmt.Println("\n[global]: " + strings.Join(pl.Global, " · "))
	}
	for _, fc := range pl.Files {
		fmt.Printf("\n~ %s", fc.Path)
		if fc.Backup != "" {
			fmt.Printf("   (backup: %s)", fc.Backup)
		}
		fmt.Println()
		for _, l := range fc.Diff {
			fmt.Println("  " + l)
		}
	}
	for _, n := range pl.Notes {
		fmt.Println("\nNote: " + n)
	}
	if len(pl.Inside) > 0 {
		fmt.Println("\nAlready inside: " + strings.Join(pl.Inside, "\n  "))
	}
	for _, w := range pl.Warnings {
		fmt.Fprintln(os.Stderr, "\nWarning: "+w)
	}
	if *f.dryRun {
		fmt.Println("\n(dry run: nothing was changed)")
		return nil
	}
	if !*f.yes {
		fmt.Print("\nApply this plan? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	q.Revision = pl.Revision
	var res shares.Result
	if err := c.post("/api/v1/shares/apply", q, &res); err != nil {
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
