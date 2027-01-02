package main

// pkr remote: Storage › Remotes (rclone, #115) from a terminal.

import (
	"fmt"
	"os"
	"strings"

	"packrat/internal/api"
	"packrat/internal/remotes"
)

type remoteFlags struct{ at, path, cache, cacheSize, cacheOn string }

func cmdRemote(c *client, out *printer, sub string, args []string, dryRun, yes bool, rf remoteFlags) error {
	switch sub {
	case "", "list":
		var v api.RemotesView
		body, err := c.get("/api/v1/remotes", &v)
		if err != nil || out.raw(body) {
			return err
		}
		if !v.Installed {
			fmt.Println("rclone isn't installed: pkr system tools install rclone")
		}
		rows := [][]string{{"REMOTE", "TYPE", "DETAIL", "CHECKED", "USED BY"}}
		for _, r := range v.Remotes {
			chk := "not tested"
			if r.Check != nil {
				chk = map[bool]string{true: "OK", false: "failed: " + r.Check.Message}[r.Check.OK]
			}
			rows = append(rows, []string{r.Name, r.Type, dash(r.Detail), chk, dash(strings.Join(r.UsedBy, ", "))})
		}
		out.table(rows)
		return nil
	case "test":
		var ck remotes.Check
		body, err := c.postRaw("/api/v1/remotes/test", api.RemoteName{Name: at(args, 0)}, &ck)
		if err != nil {
			return err
		}
		if !out.raw(body) && ck.OK {
			fmt.Println(ck.Message)
		}
		if !ck.OK {
			return fmt.Errorf("%s: %s", at(args, 0), ck.Message)
		}
		return nil
	case "add":
		// pkr remote add NAME TYPE key=value… (a secret value "-" is read from stdin)
		name, typ := at(args, 0), at(args, 1)
		if name == "" || typ == "" {
			return fmt.Errorf("usage: pkr remote add NAME TYPE [key=value …]   (key=- reads that value from stdin)")
		}
		opts := map[string]string{}
		for _, kv := range args[min(2, len(args)):] {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				return fmt.Errorf("%q isn't key=value", kv)
			}
			if v == "-" {
				fmt.Fprintf(os.Stderr, "%s: ", k)
				v = strings.TrimSpace(readLine())
			}
			opts[k] = v
		}
		var res struct {
			Check remotes.Check `json:"check"`
		}
		body, err := c.postRaw("/api/v1/remotes/add", remotes.AddRequest{Name: name, Type: typ, Options: opts}, &res)
		if err != nil || out.raw(body) {
			return err
		}
		fmt.Printf("Added %s · %s\n", name, res.Check.Message)
		return nil
	case "import":
		b, err := os.ReadFile(at(args, 0))
		if err != nil {
			return fmt.Errorf("usage: pkr remote import RCLONE.CONF [NAME …]: %w", err)
		}
		var pv remotes.ImportPreview
		if err := c.post("/api/v1/remotes/import/preview", api.RemoteImport{Content: string(b)}, &pv); err != nil {
			return err
		}
		if !out.json { // with --json: only the result, below
			for _, r := range pv.Remotes {
				fmt.Printf("  %s (%s)%s\n", r.Name, r.Type, map[bool]string{true: ": already here, kept as it is", false: ""}[r.Exists])
			}
		}
		var res struct {
			Added  []string                 `json:"added"`
			Checks map[string]remotes.Check `json:"checks"`
		}
		body, err := c.postRaw("/api/v1/remotes/import", api.RemoteImport{Content: string(b), Pick: args[min(1, len(args)):]}, &res)
		if err != nil || out.raw(body) {
			return err
		}
		for _, n := range res.Added {
			fmt.Printf("Imported %s · %s\n", n, res.Checks[n].Message)
		}
		return nil
	case "mount":
		q := remotes.MountRequest{Remote: at(args, 0), At: rf.at, Path: rf.path, Cache: rf.cache, CacheSize: rf.cacheSize, CacheOn: rf.cacheOn}
		if q.CacheOn == "" && q.Cache != "off" {
			var v api.RemotesView
			if _, err := c.get("/api/v1/remotes", &v); err == nil && len(v.PoolRoots) > 0 {
				q.CacheOn = v.PoolRoots[0]
			}
		}
		var pl remotes.MountPlan
		body, err := c.postRaw("/api/v1/remotes/mount/plan", q, &pl)
		if err != nil {
			return err
		}
		// --json: the plan with --dry-run, the result with --yes; one
		// JSON value either way, never a question (#314)
		if out.json && dryRun {
			out.raw(body)
			return nil
		}
		if out.json && !yes {
			return fmt.Errorf("with --json, add --dry-run to see the plan or --yes to apply it")
		}
		if out.json {
			q.Revision = pl.Revision
			body, err := c.postRaw("/api/v1/remotes/mount/apply", q, nil)
			if err != nil {
				return err
			}
			if !out.raw(body) || len(strings.TrimSpace(string(body))) == 0 {
				out.say("Mounted "+q.Remote+".", false)
			}
			return nil
		}
		fmt.Println("What Packrat will do:")
		for _, cmd := range pl.Commands {
			fmt.Println("  " + cmd)
		}
		fmt.Println("\n" + pl.UnitText)
		for _, n := range pl.Notes {
			fmt.Println("Note: " + n)
		}
		for _, w := range pl.Warnings {
			fmt.Fprintln(os.Stderr, "Warning: "+w)
		}
		if dryRun {
			fmt.Println("\n(dry run: nothing was changed)")
			return nil
		}
		if !yes {
			fmt.Print("\nMount? [y/N] ")
			if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
				return errNotConfirmed
			}
		}
		q.Revision = pl.Revision
		if err := c.post("/api/v1/remotes/mount/apply", q, nil); err != nil {
			return err
		}
		fmt.Printf("Mounted %s. Share it from Shares › New share, or: pkr share create NAME --path %s --smb\n", q.Remote, map[bool]string{true: q.At, false: "/mnt/rclone/" + q.Remote}[q.At != ""])
		return nil
	case "unmount", "remove":
		if err := c.post("/api/v1/remotes/"+sub, api.RemoteName{Name: at(args, 0)}, nil); err != nil {
			return err
		}
		out.say(map[string]string{"unmount": "Unmounted ", "remove": "Removed "}[sub]+at(args, 0)+".", false)
		return nil
	}
	return fmt.Errorf("usage: pkr remote [list|test|add|import|remove] …")
}
