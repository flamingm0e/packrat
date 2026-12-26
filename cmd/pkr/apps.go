package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"

	"packrat/internal/api"
	"packrat/internal/apps"
)

// Overview › Apps (owner, 2026-12-13): pkr apps list|candidates|add|set|
// remove|order|rename-group, the same API as the Overview page.

type appFlags struct {
	container, group, description, icon, iconFile, scheme *string
	name, url                                             *string
	port                                                  *int
	set                                                   map[string]bool
}

func (c *client) appOpensAt(a apps.App, host func() string) string {
	if a.URL != "" {
		return a.URL
	}
	if a.Port == 0 {
		return ""
	}
	return a.Scheme + "://" + net.JoinHostPort(host(), strconv.Itoa(a.Port)) // [v6]:port (#279)
}

func cmdApps(c *client, out *printer) error {
	var l apps.List
	body, err := c.get("/api/v1/apps", &l)
	if err != nil || out.raw(body) {
		return err
	}
	if len(l.Apps) == 0 {
		fmt.Println("No apps on Overview yet. Add one: pkr apps candidates, then pkr apps add --container NAME; or pkr apps add NAME --url URL.")
		return nil
	}
	host := ""
	hostOf := func() string {
		if host == "" {
			host = c.nasHost()
		}
		return host
	}
	rows := [][]string{{"GROUP", "ID", "NAME", "OPENS AT", "STATE", "ICON"}}
	for _, a := range l.Apps {
		state := a.State
		if a.Kind == "shortcut" {
			state = "shortcut"
		} else if state == "" {
			state = "?"
		}
		icon := "initials"
		switch {
		case strings.HasPrefix(a.Icon, "di:"):
			icon = strings.TrimPrefix(a.Icon, "di:")
		case strings.HasPrefix(a.Icon, "upload:"):
			icon = "uploaded"
		}
		rows = append(rows, []string{a.Group, a.ID, a.Name, c.appOpensAt(a, hostOf), state, icon})
	}
	out.table(rows)
	return nil
}

func cmdAppCandidates(c *client, out *printer) error {
	var cd apps.Candidates
	body, err := c.get("/api/v1/apps/candidates", &cd)
	if err != nil || out.raw(body) {
		return err
	}
	if len(cd.Containers) == 0 {
		fmt.Println("No running containers.")
		return nil
	}
	rows := [][]string{{"CONTAINER", "STACK", "PORTS", "ON APPS"}}
	for _, x := range cd.Containers {
		var ps []string
		for _, p := range x.Ports {
			s := strconv.Itoa(p.Port) + "/" + p.Proto
			if p.Web != "" {
				s += " " + p.Web
			}
			ps = append(ps, s)
		}
		if len(ps) == 0 {
			ps = []string{"none"}
		}
		stack := x.Stack
		if stack == "" {
			stack = "-" // not made with Compose
		}
		rows = append(rows, []string{x.Container, stack, strings.Join(ps, ", "), x.Added})
	}
	out.table(rows)
	fmt.Println("\nhttp/https: the port answered as a web page. Add one: pkr apps add --container NAME [--port N]")
	return nil
}

// say prints a message, or with --json one document {"ok": true,
// "message": …} (and "dry_run" for --dry-run), so a script reads exactly
// one JSON value (#280).
func (p *printer) say(msg string, dry bool) {
	if !p.json {
		fmt.Println(msg)
		return
	}
	b, _ := json.Marshal(map[string]any{"ok": true, "dry_run": dry, "message": msg})
	fmt.Println(string(b))
}

func printAppResult(out *printer, body []byte, verb string, res apps.Result) {
	if out.raw(body) {
		return
	}
	fmt.Printf("%s %s (%s, group %s).\n", verb, res.App.Name, res.App.ID, res.App.Group)
	if res.IconNote != "" {
		fmt.Println(res.IconNote)
	}
}

// cmdAppAdd: pkr apps add --container NAME [--port N] … or pkr apps add NAME --url URL ….
func cmdAppAdd(c *client, out *printer, name string, f appFlags, dry bool) error {
	q := apps.AddRequest{Container: *f.container, Port: *f.port, Scheme: *f.scheme, Name: name, Description: *f.description, Group: *f.group, URL: *f.url, Icon: *f.icon}
	if q.Name == "" {
		q.Name = *f.name
	}
	if q.Container == "" && (q.Name == "" || q.URL == "") {
		return fmt.Errorf("usage: pkr apps add --container NAME [--port N] [--name …] [--group …] [--description …] [--icon auto|letters|ICON]\n       pkr apps add NAME --url URL [--group …] [--description …] [--icon …]")
	}
	if dry {
		what := q.URL
		if q.Container != "" {
			what = "container " + q.Container
			if q.Port != 0 {
				what += " port " + strconv.Itoa(q.Port)
			}
		}
		out.say(fmt.Sprintf("Would add %s to Overview's apps (/etc/packrat/apps.toml) and download its icon.", what), true)
		return nil
	}
	var res apps.Result
	body, err := c.postRaw("/api/v1/apps/add", q, &res)
	if err != nil {
		return err
	}
	printAppResult(out, body, "Added", res)
	return nil
}

func cmdAppSet(c *client, out *printer, id string, f appFlags, dry bool) error {
	if id == "" {
		return fmt.Errorf("usage: pkr apps set ID [--name …] [--group …] [--description …] [--url URL] [--port N] [--scheme http|https] [--icon auto|letters|ICON] [--icon-file FILE]")
	}
	q := apps.SetRequest{ID: id}
	str := func(flag string, v *string) *string {
		if f.set[flag] {
			return v
		}
		return nil
	}
	q.Name, q.Group, q.Description, q.URL, q.Scheme, q.Icon = str("name", f.name), str("group", f.group), str("description", f.description), str("url", f.url), str("scheme", f.scheme), str("icon", f.icon)
	if f.set["port"] {
		q.Port = f.port
	}
	changes := q.Name != nil || q.Group != nil || q.Description != nil || q.URL != nil || q.Scheme != nil || q.Icon != nil || q.Port != nil
	if !changes && *f.iconFile == "" {
		return fmt.Errorf("nothing to change: give --name, --group, --description, --url, --port, --scheme, --icon or --icon-file")
	}
	if dry {
		out.say(fmt.Sprintf("Would change app %s in /etc/packrat/apps.toml.", id), true)
		return nil
	}
	if changes {
		var res apps.Result
		body, err := c.postRaw("/api/v1/apps/set", q, &res)
		if err != nil {
			return err
		}
		// with an icon file too, --json prints only the last answer (the
		// tile as it ends up): one document (#280)
		if *f.iconFile == "" || !out.json {
			printAppResult(out, body, "Changed", res)
		}
	}
	if *f.iconFile != "" {
		b, err := os.ReadFile(*f.iconFile)
		if err != nil {
			return err
		}
		var res apps.Result
		body, err := c.postBytes("/api/v1/apps/"+id+"/icon", b, &res)
		if err != nil {
			return err
		}
		printAppResult(out, body, "Changed", res)
	}
	return nil
}

// postBytes posts a raw body (an icon).
func (c *client) postBytes(path string, b []byte, v any) ([]byte, error) {
	req, _ := http.NewRequest("POST", c.url(path), strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Packrat", "1")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach packratd (is it running?): %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		var e api.Error
		if json.Unmarshal(data, &e) == nil && e.Message != "" {
			return nil, fmt.Errorf("%s", e.Message)
		}
		return nil, fmt.Errorf("packratd: %s", resp.Status)
	}
	return data, json.Unmarshal(data, v)
}

func cmdAppRemove(c *client, out *printer, id string, dry bool) error {
	if id == "" {
		return fmt.Errorf("usage: pkr apps remove ID")
	}
	if dry {
		out.say(fmt.Sprintf("Would take %s off Overview's apps (a container keeps running).", id), true)
		return nil
	}
	if err := c.post("/api/v1/apps/remove", api.AppRef{ID: id}, nil); err != nil {
		return err
	}
	out.say("Removed "+id+" from Overview's apps.", false)
	return nil
}

func cmdAppOrder(c *client, out *printer, ids []string, dry bool) error {
	if len(ids) == 0 {
		return fmt.Errorf("usage: pkr apps order ID ID … (every app, in page order)")
	}
	if dry {
		out.say("Would put the apps in this order: "+strings.Join(ids, ", "), true)
		return nil
	}
	if err := c.post("/api/v1/apps/order", api.AppOrder{IDs: ids}, nil); err != nil {
		return err
	}
	out.say("Reordered the apps.", false)
	return nil
}

func cmdAppRenameGroup(c *client, out *printer, from, to string, dry bool) error {
	if from == "" || to == "" {
		return fmt.Errorf("usage: pkr apps rename-group FROM TO")
	}
	if dry {
		out.say(fmt.Sprintf("Would rename the group %s to %s.", from, to), true)
		return nil
	}
	if err := c.post("/api/v1/apps/group", api.AppGroup{From: from, To: to}, nil); err != nil {
		return err
	}
	out.say("Renamed the group "+from+" to "+to+".", false)
	return nil
}
