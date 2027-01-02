package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"packrat/internal/config"
	"packrat/internal/syncs"
)

// rcloneSyncFlags make an rclone job (#115): --rclone MODE with --from
// and --to (shared with notify's flags), --bwlimit, --transfers, --flags.
type rcloneSyncFlags struct {
	mode, from, to, bwlimit, flags *string
	transfers, guard               *int
	backupNew                      *bool
}

type syncFlags struct {
	push, pull, del, password *bool
	noPassword                *bool
	local, remote, exclude    *string
	trust                     *string
	port                      *int
}

func getSyncs(c *client) (*syncs.Overview, []byte, error) {
	var ov syncs.Overview
	body, err := c.get("/api/v1/syncs", &ov)
	return &ov, body, err
}

func cmdSyncList(c *client, out *printer) error {
	ov, body, err := getSyncs(c)
	if err != nil || out.raw(body) {
		return err
	}
	if len(ov.Jobs) == 0 && len(ov.Rclone) == 0 {
		fmt.Println("No sync jobs yet. Create one with: pkr sync create <name> --push --local /tank/photos --remote user@host:/data/photos")
		fmt.Println("or, with rclone: pkr sync create <name> --rclone copy --from /tank/photos --to b2-backup:nas-photos")
	} else {
		rows := [][]string{{"JOB", "FROM", "TO", "SCHEDULE", "LAST RUN"}}
		for _, j := range ov.Jobs {
			sched := j.Schedule
			if !j.Enabled {
				sched += " (off)"
			}
			rows = append(rows, []string{j.Name, j.From, j.To, sched, lastText(j.Last)})
		}
		for _, j := range ov.Rclone {
			sched := j.Schedule
			if !j.Enabled {
				sched += " (off)"
			}
			rows = append(rows, []string{j.Name, j.From, j.To, sched, lastText(j.Last)})
		}
		out.table(rows)
	}
	if ov.Key != nil {
		fmt.Println("\nPackrat's SSH key for sync jobs (add it to authorized_keys on the other machine):\n  " + ov.Key.Public)
	}
	return nil
}

func cmdSyncShow(c *client, out *printer, name string) error {
	ov, _, err := getSyncs(c)
	if err != nil {
		return err
	}
	for _, j := range ov.Rclone {
		if j.Name == name {
			if out.json {
				b, _ := json.MarshalIndent(j, "", "  ")
				fmt.Println(string(b))
				return nil
			}
			kv := [][2]string{{"Job", j.Name + " (rclone " + j.Mode + ")"}, {"From", j.From}, {"To", j.To}, {"Schedule", j.Schedule}, {"Runs", j.Command}, {"Last run", lastText(j.Last)}}
			if len(j.FollowedBy) > 0 {
				kv = append(kv, [2]string{"Then", "restic plan " + strings.Join(j.FollowedBy, ", restic plan ") + " (when this job finishes OK)"})
			}
			out.kv(kv)
			return nil
		}
	}
	for _, j := range ov.Jobs {
		if j.Name != name {
			continue
		}
		if out.json {
			b, _ := json.MarshalIndent(j, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		next := "-"
		if j.Next != nil {
			next = j.Next.Local().Format("Mon 2 Jan 15:04")
		}
		rows := [][]string{{"Job", j.Name}, {"From", j.From}, {"To", j.To}, {"Schedule", j.Schedule + map[bool]string{false: " (off)"}[j.Enabled]}, {"Next run", next}, {"Last run", lastText(j.Last)}}
		if len(j.Excludes) > 0 {
			rows = append(rows, []string{"Excludes", strings.Join(j.Excludes, ", ")})
		}
		if j.Versions != nil {
			rows = append(rows, []string{"Versions", fmt.Sprintf("%d kept (%s)", j.VersionCount, j.KeepText)})
		}
		if len(j.Trusted) > 0 {
			rows = append(rows, []string{"Host key", strings.Join(j.Trusted, ", ")})
		}
		out.table(rows)
		if j.Last != nil && j.Last.Result != "" {
			fmt.Println("\n" + j.Last.Result)
		}
		if len(j.VersionList) > 0 {
			fmt.Println("\nNewest versions: " + strings.Join(j.VersionList, " "))
		}
		return nil
	}
	return fmt.Errorf("no sync job %s (pkr sync list shows them)", name)
}

func cmdSyncTest(c *client, name string) error {
	var r struct {
		OK     bool   `json:"ok"`
		Output string `json:"output"`
		Error  string `json:"error"`
	}
	if err := c.post("/api/v1/syncs/test", map[string]string{"name": name}, &r); err != nil {
		return err
	}
	fmt.Println(r.Output)
	if !r.OK {
		return fmt.Errorf("the connection test failed: %s", r.Error)
	}
	fmt.Println("\nConnection OK.")
	return nil
}

// parseRemote reads user@host:/path or rsync://[user@]host[:port]/module/path;
// a pull may name several folders, comma-separated (user@host:/a,/b).
func parseRemote(s string, port int) (config.Remote, error) {
	r, err := parseRemoteOne(s, port)
	if p := strings.Split(r.Path, ","); err == nil && len(p) > 1 {
		r.Path, r.Paths = "", p
	}
	return r, err
}

func parseRemoteOne(s string, port int) (config.Remote, error) {
	if rest, ok := strings.CutPrefix(s, "rsync://"); ok {
		r := config.Remote{Kind: "daemon"}
		hostPart, p, _ := strings.Cut(rest, "/")
		if u, h, has := strings.Cut(hostPart, "@"); has {
			r.User, hostPart = u, h
		}
		h, ps, hasPort := strings.Cut(hostPart, ":")
		r.Host = h
		if hasPort {
			n, err := strconv.Atoi(ps)
			if err != nil {
				return r, fmt.Errorf("--remote: %q isn't a port", ps)
			}
			r.Port = n
		}
		r.Module, r.Path, _ = strings.Cut(p, "/")
		return r, nil
	}
	u, rest, ok := strings.Cut(s, "@")
	h, p, ok2 := strings.Cut(rest, ":")
	if !ok || !ok2 {
		return config.Remote{}, fmt.Errorf("--remote: user@host:/path (SSH) or rsync://host/module/path (daemon)")
	}
	return config.Remote{Kind: "ssh", User: u, Host: h, Path: p, Port: port}, nil
}

func cmdSyncChange(c *client, out *printer, action, name string, f poolFlags, uf userFlags, mf maintFlags, snf snapFlags, yf syncFlags, rc rcloneSyncFlags) error {
	if name == "" {
		return fmt.Errorf("usage: pkr sync %s <name> …", action)
	}
	q := syncs.Request{Action: action, TrustKey: *yf.trust}
	q.Name = name
	if action != "delete" {
		var rj *config.RcloneJob
		if action == "set" {
			ov, _, err := getSyncs(c)
			if err != nil {
				return err
			}
			for _, j := range ov.Rclone {
				if j.Name == name {
					x := j.RcloneJob
					rj = &x
				}
			}
		}
		if rj == nil && *rc.mode != "" {
			rj = &config.RcloneJob{Name: name, Every: "manual", Enabled: true}
		}
		if rj != nil {
			if *rc.mode != "" {
				rj.Mode = *rc.mode
			}
			if uf.set["from"] {
				rj.From = *rc.from
			}
			if uf.set["to"] {
				rj.To = *rc.to
			}
			if uf.set["every"] {
				rj.Every = *snf.every
			}
			if uf.set["at"] {
				rj.Time = *mf.at
			}
			if uf.set["bwlimit"] {
				rj.BWLimit = *rc.bwlimit
			}
			if uf.set["transfers"] {
				rj.Transfers = *rc.transfers
			}
			if uf.set["guard"] {
				rj.Guard = *rc.guard
			}
			if uf.set["exclude"] {
				rj.Excludes = listOf(*yf.exclude)
			}
			if uf.set["flags"] {
				rj.Flags = listOf(*rc.flags)
			}
			if *mf.off {
				rj.Enabled = false
			}
			if *mf.on {
				rj.Enabled = true
			}
			q.Rclone = rj
			q.BackupNewFolder = *rc.backupNew
		}
	}
	if action == "set" && q.Rclone == nil { // an rclone job was read above
		ov, _, err := getSyncs(c)
		if err != nil {
			return err
		}
		found := false
		for _, j := range ov.Jobs {
			if j.Name == name {
				q.RsyncJob, found = j.RsyncJob, true
			}
		}
		if !found {
			return fmt.Errorf("no sync job %s", name)
		}
	}
	if action == "create" {
		q.Enabled, q.Every, q.Direction = true, "manual", "push"
	}
	if action != "delete" {
		switch {
		case *yf.push:
			q.Direction = "push"
		case *yf.pull:
			q.Direction = "pull"
		}
		if uf.set["local"] {
			q.Local = *yf.local
		}
		if uf.set["remote"] {
			r, err := parseRemote(*yf.remote, *yf.port)
			if err != nil {
				return err
			}
			r.Password = q.Remote.Password && r.Kind == "daemon" // keep the saved password
			q.Remote = r
		} else if uf.set["port"] {
			q.Remote.Port = *yf.port
		}
		if uf.set["every"] {
			q.Every = *snf.every
		}
		if uf.set["at"] {
			q.Time = *mf.at
		}
		if uf.set["delete"] {
			q.Delete = *yf.del
		}
		if uf.set["exclude"] {
			q.Excludes = listOf(*yf.exclude)
		}
		if uf.set["keep"] {
			// none: the job stops keeping versions, as the form's Keep
			// versions box unticked does
			if v := strings.ToLower(strings.TrimSpace(*snf.keep)); v == "none" || v == "off" {
				q.Versions = nil
			} else {
				k, err := parseKeep(*snf.keep)
				if err != nil {
					return err
				}
				q.Versions = &k
			}
		}
		if *mf.off {
			q.Enabled = false
		}
		if *mf.on {
			q.Enabled = true
		}
		if *yf.noPassword {
			q.Remote.Password = false
		}
		if *yf.password {
			pw, err := readSecret("rsync daemon password: ")
			if err != nil {
				return err
			}
			q.Password = pw
		}
	}
	var pl syncs.Plan
	if err := c.post("/api/v1/syncs/plan", q, &pl); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if err := jsonNeeds(out, len(pl.HostKeys) > 0 && q.TrustKey == "", q.Remote.Host+" isn't trusted yet: see its keys with --dry-run, check one, and add --trust SHA256:…"); err != nil {
		return err
	}
	unmute, err := jsonChange(out, *f.yes)
	if err != nil {
		return err
	}
	defer unmute()
	fmt.Printf("%s sync job %s\n", map[string]string{"create": "Create", "set": "Change", "delete": "Delete"}[action], name)
	if len(pl.Commands) > 0 {
		fmt.Println("\nWhat Packrat will run:")
		for _, cmd := range pl.Commands {
			fmt.Println("  " + cmd)
		}
	}
	for _, n := range pl.Notes {
		fmt.Println("\nNote: " + n)
	}
	for _, w := range pl.Warnings {
		fmt.Fprintln(os.Stderr, "\nWarning: "+w)
	}
	if len(pl.HostKeys) > 0 {
		fmt.Printf("\n%s's host keys:\n", q.Remote.Host)
		for _, k := range pl.HostKeys {
			fmt.Printf("  %-8s %s\n", k.Type, k.Fingerprint)
		}
	}
	if *f.dryRun {
		fmt.Println("\n(dry run: nothing was changed)")
		return nil
	}
	if len(pl.HostKeys) > 0 && q.TrustKey == "" {
		fmt.Printf("\nDoes %s's key match what that machine shows? Type its fingerprint's first 8 characters after SHA256: to trust it: ", q.Remote.Host)
		a := strings.TrimSpace(readLine())
		for _, k := range pl.HostKeys {
			if len(a) >= 8 && strings.HasPrefix(strings.TrimPrefix(k.Fingerprint, "SHA256:"), a) {
				q.TrustKey = k.Fingerprint
			}
		}
		if q.TrustKey == "" {
			return fmt.Errorf("not trusted: nothing changed")
		}
	} else if !*f.yes {
		fmt.Print("\nApply this plan? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	q.Revision = pl.Revision
	var res syncs.Result
	if err := c.post("/api/v1/syncs/apply", q, &res); err != nil {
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
	if res.Key != nil && q.Remote.Kind == "ssh" && !out.json {
		fmt.Printf("\nAdd Packrat's key to ~%s/.ssh/authorized_keys on %s:\n  %s\n", q.Remote.User, q.Remote.Host, res.Key.Public)
	}
	if !out.json {
		fmt.Println("\nDone.")
	}
	return nil
}
