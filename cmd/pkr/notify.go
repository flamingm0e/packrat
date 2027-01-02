package main

import (
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/notify"
)

type notifyFlags struct {
	smtp, security, user, from, to, url, chat, level *string
	secret, all                                      *bool
}

func target(c config.Channel) string {
	switch c.Kind {
	case "email":
		return strings.Join(c.To, ", ") + " via " + c.SMTPHost + ":" + strconv.Itoa(c.SMTPPort) + " (" + c.Security + ")"
	case "ntfy", "gotify":
		return c.URL
	case "telegram":
		return "chat " + c.ChatID
	}
	return ""
}

func cmdNotify(c *client, out *printer) error {
	var ov notify.Overview
	body, err := c.get("/api/v1/notifications", &ov)
	if err != nil || out.raw(body) {
		return err
	}
	fmt.Println("Channels")
	if len(ov.Channels) == 0 {
		fmt.Println("  none yet. Add one with: pkr notify set ntfy --url https://ntfy.sh/<your-topic>")
	} else {
		rows := [][]string{{"  CHANNEL", "ON", "SENDS TO"}}
		for _, ch := range ov.Channels {
			rows = append(rows, []string{"  " + ch.Kind, onOff(ch.Enabled), target(ch)})
		}
		out.table(rows)
	}
	fmt.Println("\nWhere alerts go")
	rows := [][]string{{"  EVENT", "LEVEL", "CHANNELS"}}
	for _, r := range ov.Rules {
		chs := strings.Join(r.Channels, ", ")
		if chs == "" {
			chs = "none"
		}
		rows = append(rows, []string{"  " + r.Event, r.Level, chs})
	}
	out.table(rows)
	q := "off"
	if ov.Quiet.Enabled {
		q = ov.Quiet.Start + "–" + ov.Quiet.End + ": Info and Warning wait until they end; Critical always sends"
	}
	fmt.Println("\nQuiet hours: " + q)
	fmt.Println("Heartbeat: " + strings.Join(heartbeatLines(ov.Heartbeat), "\n           "))
	if ov.PausedUntil != nil {
		fmt.Println("Paused until " + ov.PausedUntil.Local().Format("15:04") + ": only Critical alerts are sent")
	}
	fmt.Printf("\nOpen alerts: %d · sent this week: %d · failed: %d\n", ov.Stats.Open, ov.Stats.SentWeek, ov.Stats.FailedWeek)
	// every open alert with its number, however old (#241)
	for _, a := range ov.Open {
		fmt.Println("  " + alertLine(a))
	}
	if len(ov.Open) > 0 {
		fmt.Println("\nLatest:")
	}
	for i, a := range ov.History {
		if i == 8 {
			break
		}
		fmt.Println("  " + alertLine(a))
	}
	return nil
}

func alertLine(a *notify.Alert) string {
	state := map[string]string{"open": "OPEN", "resolved": "resolved", "event": ""}[a.State]
	var sent []string
	for _, what := range []string{"opened", "test", "resolved"} {
		var part []string
		for _, d := range a.Deliveries {
			if d.What == what {
				part = append(part, d.Channel+" "+d.Status)
			}
		}
		if len(part) > 0 {
			p := strings.Join(part, ", ")
			if what == "resolved" {
				p = "resolved: " + p
			}
			sent = append(sent, p)
		}
	}
	title := a.Title
	if a.State == "open" {
		// its number, for pkr alerts dismiss
		title = fmt.Sprintf("#%d %s", a.ID, a.Title)
		if a.Dismissed != nil {
			title += " (dismissed)"
		}
	}
	s := fmt.Sprintf("%s  %-8s %-8s %s", a.Opened.Local().Format("2 Jan 15:04"), a.Level, state, title)
	if len(sent) > 0 {
		s += "  [" + strings.Join(sent, " · ") + "]"
	}
	return s
}

// alertLog is what an open alert found in the system's log: how often, its
// first and latest lines, and the command that shows them all.
func alertLog(a *notify.Alert) []string {
	if a.Log == nil {
		return nil
	}
	g := a.Log
	when := g.First.Local().Format("2 Jan 15:04:05")
	if !g.Latest.Equal(g.First) {
		when += " to " + g.Latest.Local().Format("2 Jan 15:04:05")
	}
	out := []string{fmt.Sprintf("%d in the log, %s", g.Count, when)}
	if g.Hidden {
		return append(out, "This link may watch only, so the log's lines stay there.")
	}
	for i, l := range g.Lines {
		if g.Dropped > 0 && i == 2 {
			out = append(out, fmt.Sprintf("  … %d more", g.Dropped))
		}
		out = append(out, "  "+strings.ReplaceAll(l.Text(time.Local), "\n", " "))
	}
	service := "--kernel"
	if a.Event == "log_service" {
		service = "--service " + strings.TrimPrefix(a.Key, "log_service:")
	}
	return append(out, fmt.Sprintf("pkr logs %s --boot all --since '%s'", service, g.First.Local().Format("2006-01-02 15:04")))
}

func cmdNotifySet(c *client, out *printer, kind string, f notifyFlags) error {
	var ov notify.Overview
	if _, err := c.get("/api/v1/notifications", &ov); err != nil {
		return err
	}
	ch := config.Channel{Kind: kind, Enabled: true}
	had := false
	for _, x := range ov.Channels {
		if x.Kind == kind {
			ch, had = x, true // secrets come back masked: saving them keeps the real ones
		}
	}
	ask := func(what string, required bool) error {
		if !*f.secret && (!required || had) {
			return nil
		}
		v, err := readSecret(what + ": ")
		if err != nil {
			return err
		}
		if v == "" && required {
			return fmt.Errorf("no %s given", strings.ToLower(what))
		}
		switch kind {
		case "email":
			ch.Password = v
		case "telegram":
			ch.BotToken = v
		default:
			ch.Token = v
		}
		return nil
	}
	switch kind {
	case "email":
		if *f.smtp != "" {
			h, p, err := net.SplitHostPort(*f.smtp)
			if err != nil {
				h, p = *f.smtp, ""
			}
			ch.SMTPHost, ch.SMTPPort = h, 0
			if p != "" {
				ch.SMTPPort, _ = strconv.Atoi(p)
			}
		}
		if *f.security != "" {
			ch.Security = *f.security
		}
		if *f.from != "" {
			ch.From = *f.from
		}
		if *f.to != "" {
			ch.To = strings.Split(*f.to, ",")
			for i := range ch.To {
				ch.To[i] = strings.TrimSpace(ch.To[i])
			}
		}
		if *f.user != "" {
			if *f.user != ch.Username {
				*f.secret = true // a new user needs its password
			}
			ch.Username = *f.user
		}
		if ch.Username != "" {
			if err := ask("SMTP password", true); err != nil {
				return err
			}
		}
	case "ntfy":
		if *f.url != "" {
			ch.URL = *f.url
		}
		if err := ask("ntfy access token (for a protected topic)", false); err != nil {
			return err
		}
	case "gotify":
		if *f.url != "" {
			ch.URL = *f.url
		}
		if err := ask("Gotify application token", true); err != nil {
			return err
		}
	case "telegram":
		if *f.chat != "" {
			ch.ChatID = *f.chat
		}
		if err := ask("Telegram bot token (from @BotFather)", true); err != nil {
			return err
		}
	default:
		return fmt.Errorf("usage: pkr notify set email|ntfy|telegram|gotify [settings]")
	}
	return cmdNotifyPost(c, out, "/api/v1/notifications/channel", ch, kind+" saved. Try it: pkr notify test "+kind)
}

func cmdNotifyPost(c *client, out *printer, path string, body any, msg string) error {
	var ov notify.Overview
	b, err := c.postRaw(path, body, &ov)
	if err != nil || out.raw(b) {
		return err
	}
	fmt.Println(msg)
	return nil
}

func cmdNotifyTest(c *client, out *printer, kind string) error {
	if kind == "" {
		return fmt.Errorf("usage: pkr notify test <channel>")
	}
	var a notify.Alert
	b, err := c.postRaw("/api/v1/notifications/test", map[string]string{"channel": kind}, &a)
	if err != nil {
		return err
	}
	out.raw(b)
	if len(a.Deliveries) == 0 {
		return fmt.Errorf("nothing was sent")
	}
	d := a.Deliveries[0]
	if d.Status != "sent" {
		return fmt.Errorf("%s: %s", kind, d.Error)
	}
	if !out.json {
		fmt.Printf("Test message sent via %s.\n", kind)
	}
	return nil
}

func cmdNotifyRoute(c *client, out *printer, event, chans string, f notifyFlags) error {
	if event == "" || chans == "" {
		return fmt.Errorf("usage: pkr notify route <event> <channel,…|none> [--level critical|warning|info]")
	}
	r := config.Rule{Event: event, Level: *f.level, Channels: []string{}}
	if chans != "none" {
		for _, ch := range strings.Split(chans, ",") {
			r.Channels = append(r.Channels, strings.TrimSpace(ch))
		}
	}
	return cmdNotifyPost(c, out, "/api/v1/notifications/rule", r, "Saved: "+event+" → "+chans)
}

func cmdNotifyQuiet(c *client, out *printer, spec string) error {
	q := config.QuietHours{}
	switch {
	case spec == "off":
	case strings.Contains(spec, "-"):
		a, b, _ := strings.Cut(spec, "-")
		q = config.QuietHours{Enabled: true, Start: a, End: b}
	default:
		return fmt.Errorf("usage: pkr notify quiet HH:MM-HH:MM|off")
	}
	msg := "Quiet hours off."
	if q.Enabled {
		msg = "Quiet hours " + q.Start + "–" + q.End + ": Info and Warning wait; Critical always sends."
	}
	return cmdNotifyPost(c, out, "/api/v1/notifications/quiet", q, msg)
}

func cmdNotifyPause(c *client, out *printer, spec string) error {
	m := 60
	if spec == "off" {
		m = 0
	} else if spec != "" {
		v, err := strconv.Atoi(spec)
		if err != nil {
			return fmt.Errorf("usage: pkr notify pause [MINUTES|off]")
		}
		m = v
	}
	msg := "Notifications resumed."
	if m > 0 {
		msg = fmt.Sprintf("Paused for %d minutes: only Critical alerts are sent.", m)
	}
	return cmdNotifyPost(c, out, "/api/v1/notifications/pause", map[string]int{"minutes": m}, msg)
}

// heartbeatLines tell how the heartbeat does.
func heartbeatLines(h notify.Heartbeat) []string {
	if !h.On {
		return []string{"off. Turn it on with: pkr notify heartbeat set"}
	}
	at := func(t time.Time) string { return t.Local().Format("2 Jan 15:04:05") }
	out := []string{"on, " + h.Address + ", every 5 minutes"}
	switch {
	case h.Last == nil:
		out = append(out, "no call yet: the first is made within a minute")
	case h.Last.OK:
		out = append(out, "last call "+at(h.Last.At)+": "+beatLine(*h.Last))
	default:
		out = append(out, "last try "+at(h.Last.At)+": "+h.Last.Error)
		if h.Answered != nil {
			out = append(out, "last answer "+at(*h.Answered))
		}
	}
	if h.Stalled {
		out = append(out, "no calls now: Packrat's alert check doesn't finish (pkr logs --service packratd)")
	}
	return out
}

func beatLine(b notify.Beat) string { return fmt.Sprintf("answered %d in %d ms", b.Status, b.MS) }

func cmdNotifyHeartbeat(c *client, out *printer, what string) error {
	const path = "/api/v1/notifications/heartbeat"
	switch what {
	case "", "show":
		var ov notify.Overview
		if _, err := c.get("/api/v1/notifications", &ov); err != nil {
			return err
		}
		if out.json {
			b, _ := json.MarshalIndent(ov.Heartbeat, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		s := strings.Join(heartbeatLines(ov.Heartbeat), "\n")
		fmt.Println(strings.ToUpper(s[:1]) + s[1:])
		return nil
	case "off":
		return cmdNotifyPost(c, out, path+"/off", struct{}{}, "Heartbeat off: no more calls, and its address was removed.")
	case "set":
		a, err := readSecret("The address to call (https://…): ")
		if err != nil {
			return err
		}
		if a == "" {
			return fmt.Errorf("no address given")
		}
		if _, err := c.postRaw(path, map[string]string{"address": a}, nil); err != nil {
			return err
		}
		if !out.json {
			fmt.Println("Heartbeat on: a call every 5 minutes. Let the service wait at least 15 minutes, so a restart raises no alarm.")
		}
	case "test":
	default:
		return fmt.Errorf("usage: pkr notify heartbeat [set|test|off]")
	}
	var b notify.Beat
	raw, err := c.postRaw(path+"/test", struct{}{}, &b)
	if err != nil {
		return err
	}
	out.raw(raw)
	if !b.OK {
		return fmt.Errorf("the call didn't get through: %s", b.Error)
	}
	if !out.json {
		fmt.Println("Called now: " + beatLine(b) + ".")
	}
	return nil
}

// cmdAlertDismiss takes an open alert off the open alerts.
func cmdAlertDismiss(c *client, out *printer, id string) error {
	if _, err := strconv.ParseInt(strings.TrimPrefix(id, "#"), 10, 64); err != nil {
		return fmt.Errorf("usage: pkr alerts dismiss <id> (the #number pkr alerts shows for an open alert)")
	}
	var a notify.Alert
	if err := c.post("/api/v1/alerts/"+strings.TrimPrefix(id, "#")+"/dismiss", struct{}{}, &a); err != nil {
		return err
	}
	if out.json {
		b, _ := json.MarshalIndent(a, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if a.State == "resolved" {
		fmt.Printf("Dismissed #%d %s. It has ended; a new line in the log opens a new one.\n", a.ID, a.Title)
		return nil
	}
	fmt.Printf("Dismissed #%d %s. It stays open until it clears; if it starts again, it shows again.\n", a.ID, a.Title)
	return nil
}

func cmdAlerts(c *client, out *printer, all bool) error {
	// the latest 50; --all pages through the whole history (#241)
	var list []*notify.Alert
	var before int64
	for {
		limit := 50
		if all {
			limit = 1000
		}
		var r struct {
			Alerts []*notify.Alert `json:"alerts"`
		}
		q := "/api/v1/alerts?limit=" + strconv.Itoa(limit)
		if before > 0 {
			q += "&before=" + strconv.FormatInt(before, 10)
		}
		if _, err := c.get(q, &r); err != nil {
			return err
		}
		list = append(list, r.Alerts...)
		if !all || len(r.Alerts) < limit {
			break
		}
		before = r.Alerts[len(r.Alerts)-1].ID
	}
	// open alerts older than the page still show, first, with their #ID
	var ov notify.Overview
	if _, err := c.get("/api/v1/notifications", &ov); err == nil {
		seen := map[int64]bool{}
		for _, a := range list {
			seen[a.ID] = true
		}
		var older []*notify.Alert
		for _, a := range ov.Open {
			if !seen[a.ID] {
				older = append(older, a)
			}
		}
		list = append(older, list...)
	}
	if out.json {
		b, _ := json.MarshalIndent(map[string]any{"alerts": list}, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if len(list) == 0 {
		fmt.Println("No alerts yet.")
	}
	for _, a := range list {
		fmt.Println(alertLine(a))
		if a.Detail != "" {
			fmt.Println("                         " + a.Detail)
		}
		if a.State == "open" {
			for _, l := range alertLog(a) {
				fmt.Println("                         " + l)
			}
		}
		for _, d := range a.Deliveries {
			if d.Error != "" {
				fmt.Printf("                         %s failed: %s\n", d.Channel, d.Error)
			}
		}
	}
	return nil
}
