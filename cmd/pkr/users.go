package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"packrat/internal/accounts"
)

type userFlags struct {
	uid, gid                        *int
	fullName, groups, members       *string
	service, person, smb, noSMB, pw *bool
	set                             map[string]bool // flags given on the command line
	sftp, noSFTP, rsync, noRsync    *bool
	webdav, noWebDAV                *bool
	share, keyFile                  *string
}

func listOf(s string) []string {
	out := []string{}
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func getAccounts(c *client) (*accounts.Overview, []byte, error) {
	var ov accounts.Overview
	body, err := c.get("/api/v1/accounts", &ov)
	return &ov, body, err
}

func managedWord(managed bool, state string) string {
	switch {
	case !managed:
		return "found (not managed)"
	case state != "ok":
		return state
	}
	return "managed"
}

func cmdUserList(c *client, out *printer) error {
	ov, body, err := getAccounts(c)
	if err != nil || out.raw(body) {
		return err
	}
	rows := [][]string{{"USER", "UID", "KIND", "GROUPS", "SMB", "SSH", "STATUS"}}
	for _, u := range ov.Users {
		kind := "person"
		if u.Service {
			kind = "service"
		}
		smb := "off"
		if u.SMB {
			smb = "on"
		}
		g := strings.Join(u.Groups, ",")
		if g == "" {
			g = "-"
		}
		var ssh []string
		if u.SFTP {
			ssh = append(ssh, "sftp")
		}
		if u.Rsync {
			ssh = append(ssh, "rsync")
		}
		rows = append(rows, []string{u.Name, strconv.Itoa(u.UID), kind, g, smb, dash(strings.Join(ssh, ",")), managedWord(u.Managed, u.State)})
	}
	out.table(rows)
	if !ov.Samba {
		fmt.Println("\nSamba isn't installed: users can't get SMB access yet.")
	}
	return nil
}

func cmdUserShow(c *client, out *printer, name string) error {
	if name == "" {
		return fmt.Errorf("usage: pkr user show <name>")
	}
	ov, _, err := getAccounts(c)
	if err != nil {
		return err
	}
	for _, u := range ov.Users {
		if u.Name != name {
			continue
		}
		if out.json {
			b, _ := json.MarshalIndent(u, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		kind := "person"
		if u.Service {
			kind = "service account"
		}
		full := u.FullName
		if full == "" {
			full = "-"
		}
		out.table([][]string{
			{"Name", u.Name}, {"Full name", full}, {"Kind", kind}, {"UID / GID", fmt.Sprintf("%d / %d", u.UID, u.GID)},
			{"Home", u.Home}, {"Shell", u.Shell}, {"Groups", strings.Join(append([]string{}, u.Groups...), ", ")},
			{"SMB", map[bool]string{true: "on (has a Samba password)", false: "off"}[u.SMB]},
			{"SFTP", onOff(u.SFTP)}, {"rsync", onOff(u.Rsync)}, {"SSH keys", strconv.Itoa(len(u.Keys))},
			{"Status", managedWord(u.Managed, u.State)},
		})
		return nil
	}
	return fmt.Errorf("no user %s", name)
}

func cmdGroupList(c *client, out *printer) error {
	ov, body, err := getAccounts(c)
	if err != nil || out.raw(body) {
		return err
	}
	rows := [][]string{{"GROUP", "GID", "MEMBERS", "STATUS"}}
	for _, g := range ov.Groups {
		m := strings.Join(g.Members, ",")
		if m == "" {
			m = "-"
		}
		rows = append(rows, []string{g.Name, strconv.Itoa(g.GID), m, managedWord(g.Managed, g.State)})
	}
	out.table(rows)
	return nil
}

// cmdAccountChange plans a user or group change, shows it, asks, and applies it.
func cmdAccountChange(c *client, out *printer, kind, action string, args []string, f poolFlags, uf userFlags) error {
	verb := map[string]string{"add": "create", "passwd": "set"}[action]
	if verb == "" {
		verb = action
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: pkr %s %s <name>", kind, action)
	}
	q := accounts.Request{Kind: kind, Action: verb, Name: args[0]}
	if verb == "adopt" {
		q.Name, q.Names = "", args
	}
	if uf.set["full-name"] {
		q.FullName = uf.fullName
	}
	if uf.set["groups"] {
		g := listOf(*uf.groups)
		q.Groups = &g
	}
	if uf.set["members"] {
		m := listOf(*uf.members)
		q.Members = &m
	}
	switch {
	case *uf.service:
		q.Service = uf.service
	case *uf.person:
		q.Service = new(bool)
	}
	switch {
	case *uf.smb:
		q.SMB = uf.smb
	case *uf.noSMB:
		q.SMB = new(bool)
	}
	if kind == "user" && verb == "set" {
		switch {
		case *uf.sftp:
			q.SFTP = uf.sftp
		case *uf.noSFTP:
			q.SFTP = new(bool)
		}
		switch {
		case *uf.rsync:
			q.Rsync = uf.rsync
		case *uf.noRsync:
			q.Rsync = new(bool)
		}
	}
	if kind == "user" && verb == "create" && uf.set["uid"] {
		q.ID = *uf.uid
	}
	if kind == "group" && verb == "create" && uf.set["gid"] {
		q.ID = *uf.gid
	}
	q.NewPassword = action == "passwd" || *uf.pw
	return applyAccount(c, out, q, f, verb)
}

// applyAccount shows an account plan, asks, and applies it.
func applyAccount(c *client, out *printer, q accounts.Request, f poolFlags, verb string) error {
	kind := q.Kind
	var pl accounts.Plan
	if err := c.post("/api/v1/accounts/plan", q, &pl); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if err := jsonNeeds(out, kind == "user" && verb == "delete" && *f.confirm == "", "add --confirm "+q.Name+" (delete always wants the name)"); err != nil {
		return err
	}
	if err := jsonNeeds(out, pl.NeedsPassword, "this can't ask for the SMB password: run it without --json"); err != nil {
		return err
	}
	unmute, err := jsonChange(out, *f.yes)
	if err != nil {
		return err
	}
	defer unmute()
	title := map[string]string{"create": "Create", "set": "Change", "delete": "Delete", "adopt": "Adopt", "unmanage": "Stop managing"}[verb]
	fmt.Printf("%s %s %s\n", title, kind, strings.Join(pl.Names, ", "))
	if len(pl.Commands) > 0 {
		fmt.Println("\nWhat Packrat will run:")
		for _, cmd := range pl.Commands {
			fmt.Println("  " + cmd)
		}
	} else {
		fmt.Println("\nNothing runs on the system.")
	}
	for _, fc := range pl.Files {
		fmt.Println("\n~ " + fc.Path)
		for _, l := range fc.Diff {
			fmt.Println("  " + l)
		}
	}
	if len(pl.Records) > 0 {
		fmt.Println("\nWhat Packrat will record:")
		for _, r := range pl.Records {
			fmt.Println("  " + r)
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
	q.Revision = pl.Revision
	switch {
	case kind == "user" && verb == "delete":
		// Always the name, --yes or not: typed when asked, or --confirm.
		if !typedName(q.Name, *f.confirm, "delete the account") {
			return fmt.Errorf("nothing deleted: the name given didn't match %s", q.Name)
		}
		q.Confirm = q.Name
	case !*f.yes && !pl.NeedsPassword:
		fmt.Print("\nApply this plan? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	if pl.NeedsPassword {
		fmt.Println()
		p1, _ := readSecret("SMB password for " + q.Name + " (8+ characters): ")
		p2, _ := readSecret("Repeat it: ")
		if p1 != p2 {
			return fmt.Errorf("the passwords don't match")
		}
		q.Password = p1
	}
	var res accounts.Result
	if err := c.post("/api/v1/accounts/apply", q, &res); err != nil {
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

// keyUse is what a key allows, as one phrase.
func keyUse(k accounts.KeyView) string {
	if k.Use == "sftp" {
		return "SFTP"
	}
	u := "rsync in " + k.Share
	if k.RO || k.ReadOnly {
		u += " (read-only)"
	}
	return u
}

func cmdUserKeys(c *client, out *printer, name string) error {
	if name == "" {
		return fmt.Errorf("usage: pkr user key list <user>")
	}
	ov, _, err := getAccounts(c)
	if err != nil {
		return err
	}
	for _, u := range ov.Users {
		if u.Name != name {
			continue
		}
		if out.json {
			b, _ := json.MarshalIndent(u.Keys, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		if len(u.Keys) == 0 {
			fmt.Printf("%s has no SSH keys. Add one with: pkr user key add %s <key-name> --sftp --key-file FILE.pub\n", name, name)
			return nil
		}
		rows := [][]string{{"KEY", "TYPE", "FINGERPRINT", "ALLOWS", "ADDED", "STATUS"}}
		for _, k := range u.Keys {
			st := "works"
			if !k.Works {
				st = "off: " + k.Why
			}
			rows = append(rows, []string{k.Name, k.Type, k.Fingerprint, keyUse(k), k.Added, st})
		}
		out.table(rows)
		return nil
	}
	return fmt.Errorf("no user %s", name)
}

// cmdUserKey adds or removes an SSH key.
func cmdUserKey(c *client, out *printer, action string, args []string, f poolFlags, uf userFlags) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: pkr user key %s <user> <key-name> …", action)
	}
	q := accounts.Request{Kind: "user", Action: "set", Name: args[0]}
	if action == "remove" {
		q.RemoveKey = args[1]
		return applyAccount(c, out, q, f, "set")
	}
	k := &accounts.KeyRequest{Name: args[1], Use: "sftp", Share: *uf.share, ReadOnly: *f.readOnly}
	switch {
	case *uf.share != "":
		k.Use = "rsync"
	case !*uf.sftp:
		return fmt.Errorf("say what the key is for: --sftp, or --share SHARE for rsync in one share")
	}
	switch {
	case *uf.keyFile != "":
		b, err := os.ReadFile(*uf.keyFile)
		if err != nil {
			return err
		}
		k.Key = strings.TrimSpace(string(b))
	case len(args) > 2:
		k.Key = strings.Join(args[2:], " ")
	default:
		return fmt.Errorf("give the public key: --key-file FILE.pub, or the key line itself")
	}
	q.AddKey = k
	return applyAccount(c, out, q, f, "set")
}
