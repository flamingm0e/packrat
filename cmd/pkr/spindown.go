package main

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"packrat/internal/api"
	"packrat/internal/disks"
	"packrat/internal/spindown"
)

// Spinning idle disks down (Phase 22).

// spindownAfter reads --after: never, or a time such as 20m or 2h.
func spindownAfter(s string) (int, error) {
	if s == "never" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if m := int(d.Minutes()); err == nil && m > 0 && d == time.Duration(m)*time.Minute {
		return m, nil
	}
	return 0, fmt.Errorf("--after takes never, 10m, 20m, 30m, 1h or 2h, not %q", s)
}

// spindownFlag reads --spindown, the time for a new or imported pool.
func spindownFlag(s string) (int, error) {
	m, err := spindownAfter(s)
	if err != nil {
		return 0, fmt.Errorf("--spindown takes 10m, 20m, 30m, 1h, 2h or never, not %q", s)
	}
	return m, nil
}

func afterWords(min int) string {
	switch {
	case min == 0:
		return "never"
	case min == 60:
		return "after 1 hour idle"
	case min%60 == 0:
		return fmt.Sprintf("after %d hours idle", min/60)
	}
	return fmt.Sprintf("after %d min idle", min)
}

func cmdPoolSpindown(c *client, out *printer, pool, after string, dry bool) error {
	if pool == "" {
		return fmt.Errorf("usage: pkr pool spindown <pool> [--after 10m|20m|30m|1h|2h|never] [--dry-run]")
	}
	if after != "" {
		return postSpindown(c, out, "/api/v1/pools/"+url.PathEscape(pool)+"/spindown", after, dry)
	}
	var o spindown.Overview
	body, err := c.get("/api/v1/spindown", &o)
	if err != nil || out.raw(body) {
		return err
	}
	i := slices.IndexFunc(o.Pools, func(p spindown.Pool) bool { return p.ID == pool || p.Name == pool })
	if i < 0 {
		return fmt.Errorf("no running pool %q", pool)
	}
	fmt.Println(o.Pools[i].Name + ": " + poolSpindown(o.Pools[i]))
	if n := o.Pools[i].Note; n != "" {
		warn([]string{n})
	}
	if o.Other != nil {
		warn([]string{otherSpindown(o.Other)})
	}
	return nil
}

// wakes is "once" or "11 times", in the last 24 hours.
func wakes(n int) string {
	if n == 1 {
		return "once in the last 24 hours"
	}
	return fmt.Sprintf("%d times in the last 24 hours", n)
}

func poolSpindown(p spindown.Pool) string {
	if !p.Can {
		return "can't be set: " + p.Reason
	}
	s := afterWords(p.AfterMinutes)
	if p.AfterMinutes > 0 || p.Asleep > 0 {
		s += fmt.Sprintf(" · %d of %d asleep", p.Asleep, len(p.Disks))
	}
	if p.Wakes > 0 {
		s += " · woken " + wakes(p.Wakes)
	}
	if len(p.Cannot) > 0 {
		s += " · can't be spun down: " + strings.Join(p.Cannot, ", ")
	}
	return s
}

func otherSpindown(o *spindown.Other) string {
	return fmt.Sprintf("%s already spins disks down here. %s To let Packrat do it: %s", o.Name, o.What, o.Fix)
}

func cmdDiskSpindown(c *client, out *printer, disk, after string, dry bool) error {
	if disk == "" {
		return fmt.Errorf("usage: pkr disk spindown <disk> [--after 10m|20m|30m|1h|2h|never] [--dry-run]")
	}
	return postSpindown(c, out, "/api/v1/disks/"+url.PathEscape(strings.TrimPrefix(disk, "/dev/disk/by-id/"))+"/spindown", after, dry)
}

func postSpindown(c *client, out *printer, path, after string, dry bool) error {
	q := api.SpindownRequest{DryRun: dry}
	if after != "" {
		m, err := spindownAfter(after)
		if err != nil {
			return err
		}
		q.AfterMinutes = &m
	}
	var r spindown.Result
	if err := c.post(path, q, &r); err != nil {
		return err
	}
	msg := r.Message
	if dry {
		msg = "Dry run, nothing changed: " + msg
		for _, l := range r.Commands {
			msg += "\n  " + l
		}
	}
	out.say(msg, dry)
	return nil
}

// diskSpindown is the disk's rows in pkr disk show: its power state and
// its setting.
func diskSpindown(c *client, d disks.Disk) [][2]string {
	var o spindown.Overview
	if _, err := c.get("/api/v1/spindown", &o); err != nil {
		return nil // an older packratd
	}
	i := slices.IndexFunc(o.Disks, func(x spindown.Disk) bool { return x.Name == d.Name })
	if i < 0 {
		return nil
	}
	x := o.Disks[i]
	var rows [][2]string
	if x.Power != "" {
		s := x.Power
		if x.Since != nil {
			s += " since " + x.Since.Local().Format("2 Jan 15:04")
		}
		rows = append(rows, [2]string{"State", s})
	}
	if x.Can && x.Wakes > 0 {
		rows = append(rows, [2]string{"Woken", wakes(x.Wakes)})
	}
	set := afterWords(x.AfterMinutes)
	switch {
	case !x.Can:
		set = "not available: " + x.Reason
	case x.Pool != "":
		set += ", for all of " + x.Pool
	}
	return append(rows, [2]string{"Spin-down", set})
}
