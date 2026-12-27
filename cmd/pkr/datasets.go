package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"packrat/internal/datasets"
)

type dsFlags struct {
	preset, volume, quota, encrypt *string
	recursive                      *bool
}

func cmdDatasetList(c *client, out *printer, pool string) error {
	if pool == "" {
		return fmt.Errorf("usage: pkr dataset list <pool>")
	}
	var r struct {
		Datasets []datasets.Dataset `json:"datasets"`
	}
	body, err := c.get("/api/v1/datasets?pool="+url.QueryEscape(pool), &r)
	if err != nil || out.raw(body) {
		return err
	}
	rows := [][]string{{"DATASET", "TYPE", "USED", "AVAIL", "COMPRESS", "RECORD", "QUOTA", "SNAPS", "MOUNTPOINT"}}
	for _, d := range r.Datasets {
		p := func(k string) string { return d.Props[k].Value }
		rec := p("recordsize")
		if d.Type == "volume" {
			rec = p("volblocksize")
		}
		mp := p("mountpoint")
		if d.Type == "volume" {
			mp = "/dev/zvol/" + d.Name
		}
		rows = append(rows, []string{d.Name, d.Type, size(p("used")), size(p("available")), p("compression"), size(rec), quota(p("quota")), strconv.Itoa(d.Snapshots), mp})
	}
	out.table(rows)
	return nil
}

func size(v string) string {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || v == "-" {
		return v
	}
	return bytes(n)
}

func snapBytes(n int64) string {
	if n == 0 {
		return "0 B"
	}
	return bytes(n)
}

func quota(v string) string {
	if v == "0" || v == "" || v == "-" {
		return "none"
	}
	return size(v)
}

func cmdDatasetShow(c *client, out *printer, name string) error {
	if name == "" {
		return fmt.Errorf("usage: pkr dataset show <dataset>")
	}
	pool := strings.SplitN(name, "/", 2)[0]
	var r struct {
		Datasets []datasets.Dataset `json:"datasets"`
	}
	if _, err := c.get("/api/v1/datasets?pool="+url.QueryEscape(pool), &r); err != nil {
		return err
	}
	for _, d := range r.Datasets {
		if d.Name != name {
			continue
		}
		if out.json {
			b, _ := json.MarshalIndent(d, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		fmt.Printf("%s (%s) · %d snapshots\n\n", d.Name, d.Type, d.Snapshots)
		rows := [][]string{{"PROPERTY", "VALUE", "SOURCE"}}
		for _, k := range datasets.Props {
			if p, ok := d.Props[k]; ok && p.Value != "-" {
				v := p.Value
				switch k {
				case "used", "available", "referenced", "quota", "reservation", "volsize", "recordsize", "volblocksize":
					if k == "quota" || k == "reservation" {
						v = quota(v)
					} else {
						v = size(v)
					}
				}
				rows = append(rows, []string{k, v, p.Source})
			}
		}
		out.table(rows)
		return nil
	}
	return fmt.Errorf("no dataset %s", name)
}

func cmdDatasetSnapshots(c *client, out *printer, name string) error {
	if name == "" {
		return fmt.Errorf("usage: pkr dataset snapshots <dataset>")
	}
	var r struct {
		Snapshots []datasets.Snapshot `json:"snapshots"`
	}
	body, err := c.get("/api/v1/datasets/snapshots?name="+url.QueryEscape(name), &r)
	if err != nil || out.raw(body) {
		return err
	}
	rows := [][]string{{"SNAPSHOT", "TAKEN", "UNIQUE", "REFERENCED"}}
	for _, s := range r.Snapshots {
		rows = append(rows, []string{s.Name, s.Created.Local().Format("2006-01-02 15:04"), snapBytes(s.Used), snapBytes(s.Referenced)})
	}
	out.table(rows)
	return nil
}

func cmdDatasetChange(c *client, out *printer, action string, args []string, f poolFlags, df dsFlags) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: pkr dataset %s <dataset> …", action)
	}
	q := datasets.Request{Action: action, Name: args[0]}
	switch action {
	case "create":
		q.Preset, q.Volume, q.Quota, q.Encrypt = *df.preset, *df.volume, *df.quota, *df.encrypt
	case "set":
		q.Props = map[string]string{}
		for _, kv := range args[1:] {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				return fmt.Errorf("use prop=value, e.g. pkr dataset set %s recordsize=1M", args[0])
			}
			q.Props[k] = v
		}
	case "rename":
		if len(args) < 2 {
			return fmt.Errorf("usage: pkr dataset rename <dataset> <new-name>")
		}
		q.NewName = args[1]
	}
	var pl datasets.Plan
	if err := c.post("/api/v1/datasets/plan", q, &pl); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if err := jsonNeeds(out, action == "destroy" && *f.confirm == "", "add --confirm "+pl.Name+" (destroy always wants the name)"); err != nil {
		return err
	}
	if err := jsonNeeds(out, action == "create" && q.Encrypt == "passphrase", "--encrypt passphrase can't ask for the passphrase: run it without --json"); err != nil {
		return err
	}
	unmute, err := jsonChange(out, *f.yes)
	if err != nil {
		return err
	}
	defer unmute()
	fmt.Printf("%s %s\n\nWhat Packrat will run:\n", strings.ToUpper(action[:1])+action[1:], pl.Name)
	for _, cmd := range pl.Commands {
		fmt.Println("  " + cmd)
	}
	if l := pl.Loses; l != nil {
		fmt.Printf("\nThis destroys for good:\n  %s of data in %s\n", bytes(l.Used), pl.Name)
		if len(l.Children) > 0 {
			fmt.Printf("  %d datasets inside it: %s\n", len(l.Children), strings.Join(l.Children, ", "))
		}
		if l.Snapshots > 0 {
			fmt.Printf("  %d %s\n", l.Snapshots, map[bool]string{true: "snapshot", false: "snapshots"}[l.Snapshots == 1])
		}
		if (len(l.Children) > 0 || l.Snapshots > 0) && !*df.recursive && !*f.dryRun {
			return fmt.Errorf("%s has datasets or snapshots inside it: add --recursive to destroy them too", pl.Name)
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
		if pl.Blocked != "" {
			fmt.Fprintln(os.Stderr, "\nThis can't be done now: "+pl.Blocked)
		}
		fmt.Println("\n(dry run: nothing was changed)")
		return nil
	}
	if pl.Blocked != "" {
		var stop []string
		for _, h := range pl.InUse {
			if h.Share != "" {
				stop = append(stop, "pkr share delete "+h.Share)
			}
		}
		if len(stop) == 0 {
			return fmt.Errorf("%s", pl.Blocked)
		}
		return fmt.Errorf("%s\n  Stop sharing it with: %s", pl.Blocked, strings.Join(stop, "; "))
	}
	q.Revision = pl.Revision
	switch {
	case action == "destroy":
		// Always the name, --yes or not: destroying data is never one
		// keystroke. Typed when asked, or given with --confirm.
		if !typedName(pl.Name, *f.confirm, "destroy it") {
			return fmt.Errorf("nothing destroyed: the name given didn't match %s", pl.Name)
		}
		q.Confirm = pl.Name
	case action == "create" && q.Encrypt == "passphrase":
		p1, _ := readSecret("Passphrase (8+ characters): ")
		p2, _ := readSecret("Repeat it: ")
		if p1 != p2 {
			return fmt.Errorf("the passphrases don't match")
		}
		q.Passphrase = p1
	case !*f.yes:
		fmt.Print("\nApply this plan? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	var res datasets.Result
	if err := c.post("/api/v1/datasets/apply", q, &res); err != nil {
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
		if len(res.InUse) > 0 && !out.json {
			printInUse(res.InUse)
		}
		return fmt.Errorf("failed: %s", res.Error)
	}
	if !out.json {
		fmt.Println("\nDone.")
	}
	return nil
}

// printInUse lists what uses a dataset, with what to do about each.
func printInUse(hs []datasets.Holder) {
	if len(hs) == 0 {
		return
	}
	fmt.Println("\nIn use by:")
	for _, h := range hs {
		what := map[string]string{"share": "share", "smb": "SMB client", "export": "NFS export", "container": "container", "process": "process"}[h.Kind]
		line := fmt.Sprintf("  %-11s %s", what, h.Name)
		if h.Detail != "" {
			line += " · " + h.Detail
		}
		fmt.Println(line)
	}
}
