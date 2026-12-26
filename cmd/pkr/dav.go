package main

import (
	"encoding/json"
	"fmt"
	"net/url"

	"packrat/internal/dav"
)

// pkr user webdav: a user's WebDAV passwords, one per device (Phase 10).

func cmdUserWebDAV(c *client, out *printer, args []string) error {
	op, user, device := at(args, 2), at(args, 3), at(args, 4)
	if op != "" && op != "list" && op != "add" && op != "remove" {
		// pkr user webdav <user>
		op, user, device = "list", op, ""
	}
	if user == "" || ((op == "add" || op == "remove") && device == "") {
		return fmt.Errorf("usage: pkr user webdav [list] <user> | add <user> <device> | remove <user> <device>")
	}
	base := "/api/v1/accounts/" + url.PathEscape(user) + "/webdav"
	switch op {
	case "add":
		var res struct{ Name, Password string }
		if err := c.post(base, map[string]string{"name": device}, &res); err != nil {
			return err
		}
		if out.json {
			b, _ := json.Marshal(map[string]string{"name": res.Name, "password": res.Password})
			out.raw(b)
			return nil
		}
		fmt.Printf("WebDAV password for %s on %s, shown this once:\n\n  %s\n\nSign in as %s with it in the device's file app. Packrat keeps only a hash of it;\nremove it with: pkr user webdav remove %s %s\n", user, res.Name, res.Password, user, user, res.Name)
		return nil
	case "remove":
		if err := c.post(base+"/remove", map[string]string{"name": device}, nil); err != nil {
			return err
		}
		fmt.Printf("Removed %s's WebDAV password for %s: that device can't sign in any more.\n", user, device)
		return nil
	}
	var ps []dav.Password
	body, err := c.get(base, &ps)
	if err != nil || out.raw(body) {
		return err
	}
	if len(ps) == 0 {
		fmt.Printf("%s has no WebDAV passwords. Make one: pkr user webdav add %s <device>\n", user, user)
		return nil
	}
	rows := [][]string{{"DEVICE", "ADDED", "LAST USED"}}
	for _, p := range ps {
		used := "never"
		if p.LastUsed != nil {
			used = ago(*p.LastUsed)
		}
		rows = append(rows, []string{p.Name, p.Added, used})
	}
	out.table(rows)
	return nil
}
