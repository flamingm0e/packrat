package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"

	"packrat/internal/inventory"
	"packrat/internal/manage"
)

// cmdPoolDisks lists the disks the pool builder may use.
func cmdPoolDisks(c *client, out *printer) error {
	var b manage.Builder
	body, err := c.get("/api/v1/builder", &b)
	if err != nil || out.raw(body) {
		return err
	}
	rows := [][]string{{"DISK", "SIZE", "MODEL", "SERIAL", "STATE", "NOTE"}}
	for _, d := range b.Disks {
		note := d.Old + d.Reason
		if d.State == "old" {
			note += " (wipe with --wipe " + d.Name + "=" + d.Confirm + ")"
		}
		rows = append(rows, []string{d.Name, bytes(d.SizeBytes), dash(d.Model), dash(d.Serial), d.State, dash(note)})
	}
	out.table(rows)
	if b.SnapRAID != "" {
		fmt.Println("\nSnapRAID: " + b.SnapRAID)
	}
	if b.Creating != nil {
		fmt.Println("\n" + settingUp(b.Creating))
	}
	return nil
}

// settingUp says which pool is being made right now.
func settingUp(s *inventory.Setup) string {
	t := s.Pool + " (" + s.Engine + ") is being created"
	if s.ProgressText != "" {
		t += ": " + s.ProgressText
	}
	if s.JobID > 0 {
		t += fmt.Sprintf(" (pkr job show %d)", s.JobID)
	}
	return t
}

// cmdPoolCreate plans a new pool, shows the plan and, once the operator
// types the pool's name, creates it.
func cmdPoolCreate(c *client, out *printer, name string, f poolFlags, encrypt string) error {
	if name == "" || *f.engine == "" || *f.disks == "" {
		return fmt.Errorf("usage: pkr pool create <name> --engine zfs|mdadm|snapraid|btrfs --disks sdb,sdc,… (see pkr pool disks)")
	}
	o := manage.Options{Action: "create", Pool: name, Engine: *f.engine, Layout: *f.layout, Mount: *f.mount,
		Compression: *f.compression, Metadata: *f.metadata, FS: *f.fsType, Chunk: *f.chunk, Parity: *f.parity, Policy: *f.policy, MinFree: *f.minFree}
	for _, d := range strings.Split(*f.disks, ",") {
		if d = strings.TrimSpace(d); d != "" {
			o.Disks = append(o.Disks, d)
		}
	}
	if *f.wipe != "" {
		o.Wipe = map[string]string{}
		for _, kv := range strings.Split(*f.wipe, ",") {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				return fmt.Errorf("--wipe takes DISK=SERIAL, e.g. sdh=ZA1B2C3D")
			}
			o.Wipe[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if *f.spindown != "" {
		var err error
		if o.SpindownMinutes, err = spindownFlag(*f.spindown); err != nil {
			return err
		}
	}
	o.DisableOld = *f.disableOld
	if *f.noMaint {
		o.Maintenance = new(bool)
	}
	if *f.noAlerts {
		o.Alerts = new(bool)
	}
	switch encrypt {
	case "":
	case "passphrase":
		if *f.engine != "zfs" {
			return fmt.Errorf("--encrypt is for ZFS pools")
		}
		if out.json && !*f.dryRun {
			return fmt.Errorf("--encrypt asks for the passphrase: run it without --json")
		}
		if !*f.dryRun {
			p1, err := readSecret("Passphrase for " + name + ": ")
			if err != nil {
				return err
			}
			p2, err := readSecret("Again: ")
			if err != nil {
				return err
			}
			if p1 != p2 {
				return fmt.Errorf("the passphrases differ: nothing changed")
			}
			o.Passphrase = p1
		} else {
			o.Passphrase = "dry-run-placeholder" // shapes the plan; never sent to apply
		}
	default:
		return fmt.Errorf("--encrypt for a pool takes passphrase")
	}
	var pl manage.Plan
	if err := c.post("/api/v1/builder/plan", o, &pl); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if out.json && !*f.yes {
		return fmt.Errorf("with --json, add --dry-run to see the plan or --yes to apply it")
	}
	o.Revision = pl.Revision
	if out.json {
		var res manage.Result
		if err := c.post("/api/v1/builder/apply", o, &res); err != nil {
			return err
		}
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		if !res.OK {
			os.Exit(1)
		}
		return nil
	}
	fmt.Printf("Create %s (%s)\n\nWhat Packrat will run:\n", pl.Name, pl.Engine)
	for _, l := range strings.Split(pl.Text, "\n") {
		fmt.Println("  " + l)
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
	if !*f.yes {
		fmt.Printf("\nThis erases every disk listed above. Type %s to create the pool: ", pl.Name)
		if strings.TrimSpace(readLine()) != pl.Name {
			return errNotConfirmed
		}
	}
	var res manage.Result
	if err := c.post("/api/v1/builder/apply", o, &res); err != nil {
		return err
	}
	fmt.Println()
	for _, l := range res.Log {
		mark := "ok  "
		if l.Error != "" {
			mark = "FAIL"
		}
		fmt.Printf("  %s %s\n", mark, l.Op)
		if l.Error != "" {
			fmt.Printf("       %s\n", l.Error)
		}
		if l.Output != "" {
			for _, x := range strings.Split(l.Output, "\n") {
				fmt.Printf("       %s\n", x)
			}
		}
	}
	if !res.OK {
		return applyFailed(res)
	}
	if id := res.Plan.JobID; id > 0 {
		fmt.Printf("\nThe disks are ready. Job %d formats them and finishes %s, which can take minutes; it goes on without this terminal: pkr job show %d\n", id, pl.Name, id)
		return nil
	}
	fmt.Printf("\nDone: %s is created and managed by Packrat.\n", pl.Name)
	return nil
}

func splitList(s string) []string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

func wipeMap(s string) (map[string]string, error) {
	if s == "" {
		return nil, nil
	}
	m := map[string]string{}
	for _, kv := range splitList(s) {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return nil, fmt.Errorf("--wipe takes DISK=SERIAL, e.g. sdh=ZA1B2C3D")
		}
		m[k] = v
	}
	return m, nil
}

// planAndApply shows a pool disk plan, asks for the confirm word and
// applies it.
func planAndApply(c *client, out *printer, o manage.Options, f poolFlags, head, confirm string) error {
	var pl manage.Plan
	if err := c.post("/api/v1/pooldisks/plan", o, &pl); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if out.json && !*f.yes {
		return fmt.Errorf("with --json, add --dry-run to see the plan or --yes to apply it")
	}
	o.Revision = pl.Revision
	var res manage.Result
	if out.json {
		if err := c.post("/api/v1/pooldisks/apply", o, &res); err != nil {
			return err
		}
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		if !res.OK {
			os.Exit(1)
		}
		return nil
	}
	fmt.Printf("%s\n\nWhat Packrat will run:\n", head)
	for _, l := range strings.Split(pl.Text, "\n") {
		fmt.Println("  " + l)
	}
	if len(pl.Change) > 0 {
		fmt.Println()
		for _, ch := range pl.Change {
			fmt.Printf("  %-12s %s → %s\n", ch.Label, ch.Before, ch.After)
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
	if !*f.yes {
		fmt.Printf("\nType %s to go ahead: ", confirm)
		if strings.TrimSpace(readLine()) != confirm {
			return errNotConfirmed
		}
	}
	if err := c.post("/api/v1/pooldisks/apply", o, &res); err != nil {
		return err
	}
	fmt.Println()
	for _, l := range res.Log {
		mark := "ok  "
		if l.Error != "" {
			mark = "FAIL"
		}
		fmt.Printf("  %s %s\n", mark, l.Op)
		if l.Error != "" {
			fmt.Printf("       %s\n", l.Error)
		}
	}
	if !res.OK {
		return applyFailed(res)
	}
	if res.Plan.JobID > 0 {
		fmt.Printf("\nDone. The rest runs as job %d: pkr job show %d\n", res.Plan.JobID, res.Plan.JobID)
	} else {
		fmt.Println("\nDone.")
	}
	return nil
}

func cmdPoolAddDisk(c *client, out *printer, pool string, f poolFlags) error {
	if pool == "" || *f.purpose == "" || *f.disks == "" {
		return fmt.Errorf("usage: pkr pool add-disk <pool> --for PURPOSE --disks DISK[,DISK] (see pkr pool disks)")
	}
	w, err := wipeMap(*f.wipe)
	if err != nil {
		return err
	}
	o := manage.Options{Action: "add-disk", Pool: pool, Purpose: *f.purpose, Disks: splitList(*f.disks), Wipe: w}
	return planAndApply(c, out, o, f, "Add "+strings.Join(o.Disks, " and ")+" to "+pool, pool)
}

func cmdPoolReplaceDisk(c *client, out *printer, pool, old string, f poolFlags) error {
	if pool == "" || old == "" || *f.with == "" {
		return fmt.Errorf("usage: pkr pool replace-disk <pool> <old-disk> --with DISK [--copy|--rebuild]")
	}
	if *f.copyOld && *f.rebuild {
		return fmt.Errorf("--copy or --rebuild, not both")
	}
	mode := "copy"
	if *f.rebuild {
		mode = "rebuild"
	}
	w, err := wipeMap(*f.wipe)
	if err != nil {
		return err
	}
	o := manage.Options{Action: "replace-disk", Pool: pool, Old: old, Disks: []string{*f.with}, Mode: mode, Wipe: w}
	return planAndApply(c, out, o, f, "Replace "+old+" in "+pool+" with "+*f.with+" ("+mode+")", old)
}

// cmdPoolRemoveDisk takes a disk out of a Btrfs pool (Phase 6).
func cmdPoolRemoveDisk(c *client, out *printer, pool, disk string, f poolFlags) error {
	if pool == "" || disk == "" {
		return fmt.Errorf("usage: pkr pool remove-disk <pool> <disk>   (Btrfs pools)")
	}
	o := manage.Options{Action: "remove-disk", Pool: pool, Old: disk}
	return planAndApply(c, out, o, f, "Remove "+disk+" from "+pool, disk)
}

func cmdDiskLocate(c *client, out *printer, disk string, off bool) error {
	if disk == "" {
		return fmt.Errorf("usage: pkr disk locate <disk> [--off]")
	}
	var r map[string]string
	if err := c.post("/api/v1/disks/"+disk+"/locate", map[string]bool{"on": !off}, &r); err != nil {
		return err
	}
	fmt.Println(r["message"])
	return nil
}

// cmdPoolDestroy destroys a managed pool (owner, 2026-12-06). The name is
// always typed (or given with --confirm), --yes or not, as for dataset
// destroy.
func cmdPoolDestroy(c *client, out *printer, pool string, f poolFlags) error {
	if pool == "" {
		return fmt.Errorf("usage: pkr pool destroy <pool> [--wipe-disks] [--dry-run] [--confirm <pool>]")
	}
	body := map[string]any{"wipe_disks": *f.wipeDisks}
	var pl manage.Plan
	if err := c.post("/api/v1/pools/"+url.PathEscape(pool)+"/destroy/plan", body, &pl); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if out.json && (!*f.yes || *f.confirm == "") {
		return fmt.Errorf("with --json, add --dry-run to see the plan, or --yes --confirm %s to apply it", pl.Name)
	}
	if !out.json {
		printDestroyPlan(pl)
	}
	if pl.Blocked != "" {
		return fmt.Errorf("%s", pl.Blocked)
	}
	if *f.dryRun {
		fmt.Println("\n(dry run: nothing was changed)")
		return nil
	}
	if !typedName(pl.Name, *f.confirm, "destroy it") {
		return errNotConfirmed
	}
	body["confirm"], body["revision"] = pl.Name, pl.Revision
	var res manage.Result
	if err := c.post("/api/v1/pools/"+url.PathEscape(pool)+"/destroy/apply", body, &res); err != nil {
		return err
	}
	if out.json {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		if !res.OK {
			os.Exit(1)
		}
		return nil
	}
	fmt.Println()
	for _, l := range res.Log {
		mark := "ok  "
		if l.Error != "" {
			mark = "FAIL"
		}
		fmt.Printf("  %s %s\n", mark, l.Op)
		if l.Error != "" {
			fmt.Printf("       %s\n", l.Error)
		}
	}
	if !res.OK {
		return applyFailed(res)
	}
	fmt.Printf("\nDone. %s is gone.\n", pl.Name)
	return nil
}

func printDestroyPlan(pl manage.Plan) {
	fmt.Printf("Destroy %s (%s)\n", pl.Name, pl.Engine)
	if len(pl.Lost) > 0 {
		fmt.Println("\nWhat will be lost:")
		for _, l := range pl.Lost {
			fmt.Printf("  %-12s %s\n", l.Label, l.Value)
		}
	}
	if len(pl.Uses) > 0 {
		fmt.Println("\nWhat uses it:")
		for _, u := range pl.Uses {
			fmt.Printf("  %-12s %s: %s\n", u.Kind, u.Name, u.Action)
		}
	}
	if len(pl.Disks) > 0 {
		fmt.Println("\nIts disks:")
		for _, d := range pl.Disks {
			fmt.Printf("  %-6s %s %s (%s)\n", d.Name, d.Model, d.Serial, d.Role)
		}
	}
	fmt.Println("\nWhat Packrat will run:")
	for _, l := range strings.Split(pl.Text, "\n") {
		fmt.Println("  " + l)
	}
	for _, n := range pl.Notes {
		fmt.Println("\nNote: " + n)
	}
	for _, w := range pl.Warnings {
		fmt.Fprintln(os.Stderr, "\nWarning: "+w)
	}
	if pl.Blocked != "" {
		fmt.Fprintln(os.Stderr, "\nCan't destroy it now: "+pl.Blocked)
	}
}
