package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"packrat/internal/api"
	"packrat/internal/jobs"
	"packrat/internal/system"
	"packrat/internal/tools"
)

func cmdSetupCode(c *client) error {
	var r struct{ Code string }
	if _, err := c.get("/api/v1/setup/code", &r); err != nil {
		return err
	}
	fmt.Println("Setup code:", r.Code)
	fmt.Println("Open the web UI and enter it to create the admin account. Or skip the web wizard with: sudo pkr admin init")
	return nil
}

func cmdSystem(c *client, out *printer) error {
	var v system.View
	body, err := c.get("/api/v1/system", &v)
	if err != nil || out.raw(body) {
		return err
	}
	hw := v.Hardware
	rows := [][2]string{{"Hostname", v.Hostname}, {"Time zone", v.TimeZone}, {"OS", dash(hw.OS)},
		{"CPU", fmt.Sprintf("%s (%d threads)", dash(hw.CPU), hw.CPUs)}, {"Memory", bytes(hw.MemBytes)}, {"Disks", fmt.Sprint(hw.Disks)}}
	var a api.AuthState
	if _, err := c.get("/api/v1/auth/state", &a); err == nil {
		rows = append(rows, [2]string{"Theme", a.Theme + " (the default; each browser can pick its own)"}, [2]string{"Fonts", a.Fonts})
	}
	out.kv(rows)
	fmt.Println("\nNetwork (change it with pkr net):")
	ports := [][]string{{"PORT", "LINK", "SPEED", "ADDRESS", "DRIVER"}}
	for _, p := range v.Network.Ports {
		speed := "-"
		if p.SpeedMbps >= 1000 {
			speed = fmt.Sprintf("%g GbE", float64(p.SpeedMbps)/1000)
		} else if p.SpeedMbps > 0 {
			speed = fmt.Sprintf("%d Mb/s", p.SpeedMbps)
		}
		addr := dash(strings.Join(p.Addresses, " "))
		if p.DHCP {
			addr += " (DHCP)"
		}
		ports = append(ports, []string{p.Name, p.Link, speed, addr, dash(p.Driver)})
	}
	out.table(ports)
	if v.Network.Gateway != "" || len(v.Network.DNS) > 0 {
		fmt.Printf("Gateway %s · DNS %s\n", dash(v.Network.Gateway), dash(strings.Join(v.Network.DNS, ", ")))
	}
	fmt.Println("\nServices:")
	svcs := [][]string{{"SERVICE", "UNIT", "STATE"}}
	for _, s := range v.Services {
		state := "not installed"
		switch {
		case s.Running:
			state = "running"
		case s.Installed:
			state = "installed, stopped"
		}
		svcs = append(svcs, []string{s.Label, s.Unit, state})
	}
	out.table(svcs)
	return nil
}

func cmdSystemSet(c *client, out *printer, hostname, tz, start, theme, fonts string, f poolFlags) error {
	q := system.Request{Hostname: hostname, TimeZone: tz}
	for _, s := range strings.Split(start, ",") {
		if s = strings.TrimSpace(s); s != "" {
			q.Start = append(q.Start, s)
		}
	}
	if q.Hostname == "" && q.TimeZone == "" && len(q.Start) == 0 && theme == "" && fonts == "" {
		return fmt.Errorf("usage: pkr system set [--hostname NAME] [--timezone AREA/CITY] [--start smb,nfs] [--theme NAME] [--fonts NAME]")
	}
	if theme != "" || fonts != "" {
		// Packrat's own settings (packrat.toml): no plan, nothing runs
		if *f.dryRun {
			if !out.json || q.Hostname == "" && q.TimeZone == "" && len(q.Start) == 0 { // else the plan is the JSON
				out.say(fmt.Sprintf("Would set the appearance in /etc/packrat/packrat.toml:%s%s", map[bool]string{true: " theme " + theme}[theme != ""], map[bool]string{true: " fonts " + fonts}[fonts != ""]), true)
			}
		} else {
			var res api.AppearanceRequest
			if err := c.post("/api/v1/appearance", api.AppearanceRequest{Theme: theme, Fonts: fonts}, &res); err != nil {
				return err
			}
			if !out.json {
				fmt.Printf("Appearance: theme %s, fonts %s (browsers that picked their own theme keep it)\n", res.Theme, res.Fonts)
			} else if q.Hostname == "" && q.TimeZone == "" && len(q.Start) == 0 {
				b, _ := json.MarshalIndent(res, "", "  ")
				fmt.Println(string(b))
				return nil
			}
		}
		if q.Hostname == "" && q.TimeZone == "" && len(q.Start) == 0 {
			return nil
		}
	}
	var pl system.Plan
	if err := c.post("/api/v1/system/plan", q, &pl); err != nil {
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
	if len(pl.Commands) == 0 {
		out.say("Nothing to change.", false)
		return nil
	}
	unmute, err := jsonChange(out, *f.yes)
	if err != nil {
		return err
	}
	defer unmute()
	fmt.Println("Change system settings")
	fmt.Println("\nWhat Packrat will run:")
	for _, cmd := range pl.Commands {
		fmt.Println("  " + cmd)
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
		fmt.Print("\nApply this plan? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	q.Revision = pl.Revision
	var res system.Result
	if err := c.post("/api/v1/system/apply", q, &res); err != nil {
		return err
	}
	unmute()
	if out.json {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
	} else {
		for _, l := range res.Log {
			fmt.Println(l)
		}
	}
	if !res.OK {
		return fmt.Errorf("%s", res.Error)
	}
	if !out.json {
		fmt.Println("Done.")
	}
	return nil
}

// cmdTools lists the storage tools and whether each is installed.
func cmdTools(c *client, out *printer) error {
	var v tools.View
	body, err := c.get("/api/v1/system/tools", &v)
	if err != nil || out.raw(body) {
		return err
	}
	rows := [][]string{{"TOOL", "FOR", "STATE"}}
	var manual []tools.Tool
	for _, t := range v.Tools {
		st := "missing"
		switch {
		case t.Unavailable != "" && t.Installed:
			st = "installed, not available here (below)"
		case t.Unavailable != "":
			st = "not available here (below)"
		case t.Installed && t.SecureBoot == "unenrolled":
			st = "installed, can't load (Secure Boot) · pkr system tools enroll-key"
		case t.Installed && t.SecureBoot == "pending":
			st = "installed, key queued · restart and confirm at the console"
		case t.Installed && t.Version != "":
			st = "installed · " + t.Version
		case t.Installed:
			st = "installed"
		case t.Missing != "" && t.CanInstall:
			st = "incomplete · pkr system tools install " + t.Key
		case t.Optional && t.CanInstall:
			st = "not installed (optional) · pkr system tools install " + t.Key
		case t.CanInstall:
			st = "missing · pkr system tools install " + t.Key
		case len(t.Manual) > 0:
			st = "missing · install it by hand (below)"
			manual = append(manual, t)
		}
		rows = append(rows, []string{t.Name, t.For, st})
	}
	out.table(rows)
	for _, t := range v.Tools {
		if t.Unavailable != "" {
			fmt.Printf("\n%s: %s\n", t.Name, t.Unavailable)
		}
		if t.Missing != "" {
			fmt.Printf("\n%s: %s\n", t.Name, t.Missing)
		}
		switch {
		case t.Newer && t.Latest == t.Tested:
			fmt.Printf("\n%s: %s is out, the version Packrat is tested with (this system has %s): pkr system tools install %s --latest\n", t.Name, t.Latest, t.Version, t.Key)
		case t.Newer:
			fmt.Printf("\n%s: upstream has %s (Packrat is tested with %s): pkr system tools install %s --latest\n", t.Name, t.Latest, t.Tested, t.Key)
		}
	}
	for _, t := range manual {
		fmt.Printf("\n%s: Packrat can't install it on this system. By hand:\n", t.Name)
		for _, l := range t.Manual {
			fmt.Println("  " + l)
		}
	}
	if !v.Supported {
		fmt.Println("\nPackrat installs storage tools on AlmaLinux 10, Rocky Linux 10, Debian 13 and Fedora 45 only.")
	}
	if v.Job != 0 {
		fmt.Printf("\nAn install is under way: pkr job show %d\n", v.Job)
	}
	return nil
}

// cmdToolsInstall reviews and installs storage tools as a job.
func cmdToolsInstall(c *client, out *printer, keys string, f poolFlags, mf maintFlags) error {
	q := tools.Request{}
	if keys == "all" { // every missing tool Packrat can install here
		var v tools.View
		if _, err := c.get("/api/v1/system/tools", &v); err != nil {
			return err
		}
		var ks []string
		for _, t := range v.Tools {
			if !t.Installed && t.CanInstall && !t.Optional {
				ks = append(ks, t.Key)
			}
		}
		if len(ks) == 0 {
			if out.json {
				fmt.Println("{}")
			} else {
				fmt.Println("No tool is missing.")
			}
			return nil
		}
		keys = strings.Join(ks, ",")
	}
	for _, k := range strings.Split(keys, ",") {
		if k = strings.TrimSpace(k); k != "" {
			q.Install = append(q.Install, k)
		}
	}
	if *f.tested {
		for _, k := range q.Install {
			if k == "snapraid" || k == "mergerfs" {
				q.Tested = append(q.Tested, k)
			}
		}
		if len(q.Tested) == 0 || *f.latest {
			return fmt.Errorf("--tested is for snapraid and mergerfs, and not with --latest")
		}
	}
	if *f.latest {
		for _, k := range q.Install {
			if k == "snapraid" || k == "mergerfs" {
				q.Latest = append(q.Latest, k)
			}
		}
		if len(q.Latest) == 0 {
			return fmt.Errorf("--latest is for snapraid and mergerfs")
		}
	}
	if len(q.Install) == 0 {
		return fmt.Errorf("usage: pkr system tools install KEY,KEY… | all [--dry-run] [--yes] [--wait] (keys: pkr system tools)")
	}
	var pl tools.Plan
	if err := c.post("/api/v1/system/tools/plan", q, &pl); err != nil {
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
	if !out.json {
		fmt.Println("Install storage tools\n\nWhat Packrat will run:")
		for _, cmd := range pl.Commands {
			fmt.Println("  " + cmd)
		}
		for _, n := range pl.Notes {
			fmt.Println("\nNote: " + n)
		}
		for _, w := range pl.Warnings {
			fmt.Fprintln(os.Stderr, "\nWarning: "+w)
		}
	}
	if *f.dryRun {
		fmt.Println("\n(dry run: nothing was installed)")
		return nil
	}
	if !*f.yes {
		fmt.Print("\nInstall? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	q.Revision = pl.Revision
	var j jobs.Job
	if err := c.post("/api/v1/system/tools/apply", q, &j); err != nil {
		return err
	}
	if out.json {
		if !*mf.wait {
			b, _ := json.MarshalIndent(j, "", "  ")
			fmt.Println(string(b))
		}
	} else {
		fmt.Printf("\nStarted job %d. Follow it with: pkr job show %d\n", j.ID, j.ID)
	}
	if *mf.wait {
		return waitJob(c, out, j.ID)
	}
	return nil
}

// cmdToolsEnrollKey queues DKMS's signing key under Secure Boot (#136):
// the plan, the one-time password (asked twice, never echoed), then what
// to do at the console at the next boot.
func cmdToolsEnrollKey(c *client, out *printer, f poolFlags) error {
	var pl tools.KeyPlan
	if err := c.post("/api/v1/system/tools/zfs-key/plan", struct{}{}, &pl); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if out.json {
		return fmt.Errorf("with --json, add --dry-run to see the plan: the one-time password can't go on a command line")
	}
	fmt.Println("Enroll the ZFS module's signing key (Secure Boot)")
	fmt.Println("\nWhat Packrat will run:")
	for _, l := range pl.Commands {
		fmt.Println("  " + l)
	}
	for _, n := range pl.Notes {
		fmt.Println("\nNote: " + n)
	}
	fmt.Println("\nThen, at the console:")
	for i, l := range pl.Console {
		fmt.Printf("  %d. %s\n", i+1, l)
	}
	if *f.dryRun {
		fmt.Println("\n(dry run: nothing was changed)")
		return nil
	}
	fmt.Println()
	a, err := readSecret("One-time password (8-64 characters, typed again at the console): ")
	if err != nil {
		return err
	}
	b, err := readSecret("Repeat it: ")
	if err != nil {
		return err
	}
	if a != b {
		return fmt.Errorf("the passwords don't match")
	}
	var res tools.KeyResult
	if err := c.post("/api/v1/system/tools/zfs-key/apply", tools.KeyRequest{Password: a, Revision: pl.Revision}, &res); err != nil {
		return err
	}
	for _, l := range res.Log {
		fmt.Println("  ok   " + l)
	}
	fmt.Println("\nQueued. Now restart the NAS and confirm the key at the console (steps above).")
	return nil
}
