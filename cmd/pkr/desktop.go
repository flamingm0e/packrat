package main

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"packrat/internal/api"
	"packrat/internal/config"
)

// The desktop (owner, 2026-12-14): pkr desktop [list] | show NAME |
// reset NAME | default set --from NAME | default clear. The same API as the
// desktop's own settings; a desktop is changed on the desktop itself.

func desktopRole(share bool) string {
	if share {
		return "user"
	}
	return "admin"
}

func roleWord(role string) string {
	if role == "user" {
		return "share user"
	}
	return "admin"
}

// aRole: "an admin" or "a share user", for sentences.
func aRole(role string) string {
	if role == "user" {
		return "a share user"
	}
	return "an admin"
}

func cmdDesktops(c *client, out *printer) error {
	var l api.DesktopList
	body, err := c.get("/api/v1/desktop", &l)
	if err != nil || out.raw(body) {
		return err
	}
	if l.Default == nil {
		fmt.Println("Default desktop: none set (people without their own get the built-in one).")
	} else {
		fmt.Printf("Default desktop: set (%s).\n", desktopSummary(*l.Default, l.DefaultWallpaper))
	}
	if len(l.Desktops) == 0 {
		fmt.Println("\nNobody has changed their desktop yet.")
		return nil
	}
	fmt.Println()
	rows := [][]string{{"ACCOUNT", "KIND", "SAVED"}}
	for _, d := range l.Desktops {
		rows = append(rows, []string{d.User, roleWord(d.Role), d.SavedAt.Local().Format(time.DateTime)})
	}
	out.table(rows)
	return nil
}

func wallWord(d config.Desktop, pic bool) string {
	if d.Wallpaper != "photo" {
		return d.Wallpaper
	}
	if !pic {
		return "a picture (missing)"
	}
	return "a picture"
}

func desktopSummary(d config.Desktop, pic bool) string {
	home := map[string]string{"icons": "icons", "dash": "the dashboard", "both": "icons and the dashboard"}[d.Home]
	sum := fmt.Sprintf("home %s, wallpaper %s, dock %s", home, wallWord(d, pic), d.Dock)
	if d.Start == "desktop" {
		sum += ", opens at sign-in"
	}
	return sum
}

func cmdDesktopShow(c *client, out *printer, name string, share bool) error {
	if name == "" {
		return fmt.Errorf("usage: pkr desktop show NAME [--share-user]")
	}
	role := desktopRole(share)
	var v api.DesktopView
	body, err := c.get("/api/v1/desktop/"+role+"/"+url.PathEscape(name), &v)
	if err != nil || out.raw(body) {
		return err
	}
	switch v.Source {
	case "none":
		fmt.Printf("%s (%s) hasn't changed their desktop, and no default is set: they get the built-in one.\n", name, aRole(role))
		return nil
	case "default":
		fmt.Printf("%s (%s) hasn't changed their desktop: they get the default.\n", name, aRole(role))
	default:
		fmt.Printf("%s (%s): their own desktop.\n", name, aRole(role))
	}
	d := *v.Desktop
	onOff := map[bool]string{true: "on", false: "off"}
	// a share user's desktop shows Files, their shares and their own
	// shortcuts; an admin's, Packrat's apps and the Apps shortcuts
	apps, cuts := "Packrat's apps", "Apps shortcuts"
	if role == "user" {
		apps, cuts = "Files and their shares", "their own shortcuts"
	}
	shows := []string{}
	if d.ShowApps {
		shows = append(shows, apps)
	}
	if d.ShowShortcuts {
		shows = append(shows, cuts)
	}
	if len(shows) == 0 {
		shows = []string{"no icons"}
	}
	// as the desktop shows it: a share user's has icons only, and no admin
	// apps on the dock (a default made from an admin's has them)
	home, pinned := d.Home, d.Pinned
	if role == "user" {
		home, pinned = "icons", nil
		for _, p := range d.Pinned {
			if p == "files" || p == "desktop" {
				pinned = append(pinned, p)
			}
		}
	}
	// where signing in opens (owner, 2026-12-21)
	opens := "the classic view"
	if role == "user" {
		opens = "Files"
	}
	if d.Start == "desktop" {
		opens = "the desktop"
	}
	rows := [][]string{
		{"Sign-in opens", opens},
		{"Home", home},
		{"Icons", fmt.Sprintf("%s; size %s, %s", strings.Join(shows, " and "), d.IconSize, map[string]string{"grid": "in a grid", "free": "placed freely"}[d.Arrange])},
		{"Wallpaper", wallWord(d, v.Wallpaper)},
		{"Dock", fmt.Sprintf("%s; hide %s, magnify %s", d.Dock, onOff[d.DockAutohide], onOff[d.DockMagnify])},
		{"Pinned", strings.Join(pinned, ", ")},
	}
	if role == "admin" {
		rows = append(rows, []string{"Widgets", fmt.Sprint(len(d.Widgets))})
		if e := d.Enclosure; e != nil {
			rows = append(rows, []string{"Enclosure", fmt.Sprintf("size %d%%, opacity %d%%", e.Size, e.Opacity)})
		}
	}
	if d.Wallpaper == "photo" {
		rows[3][1] += fmt.Sprintf(" (%s, dimmed %d%%)", d.WallpaperFit, d.WallpaperDim)
	}
	if len(d.Shortcuts) > 0 {
		var cs []string
		for _, s := range d.Shortcuts {
			cs = append(cs, s.Name+" "+s.URL)
		}
		rows = append(rows, []string{"Shortcuts", strings.Join(cs, "; ")})
	}
	out.table(rows)
	return nil
}

func cmdDesktopReset(c *client, out *printer, name string, share, dry bool) error {
	if name == "" {
		return fmt.Errorf("usage: pkr desktop reset NAME [--share-user]")
	}
	role := desktopRole(share)
	if dry {
		out.say(fmt.Sprintf("Would remove %s's desktop (%s) and picture: they get the default desktop again.", name, aRole(role)), true)
		return nil
	}
	if err := c.post("/api/v1/desktop/reset", api.DesktopWho{User: name, Role: role}, nil); err != nil {
		return err
	}
	out.say(fmt.Sprintf("Reset %s's desktop: they get the default desktop the next time it loads.", name), false)
	return nil
}

func cmdDesktopDefault(c *client, out *printer, verb, from string, share, dry bool) error {
	switch verb {
	case "set":
		if from == "" {
			return fmt.Errorf("usage: pkr desktop default set --from NAME [--share-user]")
		}
		role := desktopRole(share)
		if dry {
			out.say(fmt.Sprintf("Would make a copy of %s's desktop (%s) the default, in /etc/packrat/desktops/default.toml. Nobody's own desktop changes.", from, aRole(role)), true)
			return nil
		}
		if err := c.post("/api/v1/desktop/default", api.DesktopFrom{From: from, Role: role}, nil); err != nil {
			return err
		}
		out.say(fmt.Sprintf("The default desktop is now a copy of %s's. New accounts, people who haven't changed theirs and anyone who resets get it.", from), false)
	case "clear":
		if dry {
			out.say("Would remove the default desktop: people without their own get the built-in one.", true)
			return nil
		}
		if err := c.post("/api/v1/desktop/default/clear", struct{}{}, nil); err != nil {
			return err
		}
		out.say("Removed the default desktop: people without their own get the built-in one.", false)
	default:
		return fmt.Errorf("usage: pkr desktop default set --from NAME [--share-user] | pkr desktop default clear")
	}
	return nil
}
