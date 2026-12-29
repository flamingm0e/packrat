package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Notify is notifications.toml (mode 0600: it holds passwords and
// tokens). One channel of each kind.
type Notify struct {
	Channels    []Channel  `toml:"channel" json:"channels"`
	Rules       []Rule     `toml:"rule" json:"rules"`
	Quiet       QuietHours `toml:"quiet" json:"quiet"`
	PausedUntil time.Time  `toml:"paused_until,omitempty" json:"paused_until,omitempty"`
	Heartbeat   *Heartbeat `toml:"heartbeat,omitempty" json:"-"` // nil: off
}

// Channel kinds (owner decision 2026-12-04: Packrat's own code, no library).
var ChannelKinds = []string{"email", "ntfy", "telegram", "gotify"}

// Channel is one way to send alerts. Which fields apply depends on Kind.
type Channel struct {
	Kind    string `toml:"kind" json:"kind"`
	Enabled bool   `toml:"enabled" json:"enabled"`
	// email
	SMTPHost string   `toml:"smtp_host,omitempty" json:"smtp_host,omitempty"`
	SMTPPort int      `toml:"smtp_port,omitempty" json:"smtp_port,omitempty"`
	Security string   `toml:"security,omitempty" json:"security,omitempty"` // starttls, tls, none
	Username string   `toml:"username,omitempty" json:"username,omitempty"`
	Password string   `toml:"password,omitempty" json:"password,omitempty"`
	From     string   `toml:"from,omitempty" json:"from,omitempty"`
	To       []string `toml:"to,omitempty" json:"to,omitempty"`
	// ntfy (URL is server + topic) and gotify (URL is the server)
	URL   string `toml:"url,omitempty" json:"url,omitempty"`
	Token string `toml:"token,omitempty" json:"token,omitempty"` // ntfy access token, gotify app token
	// telegram
	BotToken string `toml:"bot_token,omitempty" json:"bot_token,omitempty"`
	ChatID   string `toml:"chat_id,omitempty" json:"chat_id,omitempty"`
	APIURL   string `toml:"api_url,omitempty" json:"api_url,omitempty"` // default https://api.telegram.org
}

// Rule routes an event: its level and the channels it goes to.
type Rule struct {
	Event    string   `toml:"event" json:"event"`
	Level    string   `toml:"level" json:"level"` // critical, warning, info
	Channels []string `toml:"channels" json:"channels"`
}

// QuietHours hold Info and Warning alerts until they end; Critical
// always sends.
type QuietHours struct {
	Enabled bool   `toml:"enabled" json:"enabled"`
	Start   string `toml:"start" json:"start"`
	End     string `toml:"end" json:"end"`
}

// Notify loads notifications.toml; missing → nothing configured, quiet
// hours 23:00–07:00 (from the design).
func (s *Store) Notify() (Notify, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := Notify{Quiet: QuietHours{Enabled: true, Start: "23:00", End: "07:00"}}
	if _, err := toml.DecodeFile(s.path("notifications.toml"), &n); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return n, fmt.Errorf("notifications.toml: %w", err)
	}
	return n, nil
}

// SaveNotify writes notifications.toml after checking it.
func (s *Store) SaveNotify(n Notify) error {
	for _, c := range n.Channels {
		if err := c.Valid(); err != nil {
			return err
		}
	}
	if n.Heartbeat != nil {
		if err := n.Heartbeat.Valid(); err != nil {
			return err
		}
	}
	if n.Quiet.Enabled && (!hhmm.MatchString(n.Quiet.Start) || !hhmm.MatchString(n.Quiet.End)) {
		return errors.New("quiet hours: use HH:MM (24 hours)")
	}
	for _, r := range n.Rules {
		if r.Level != "critical" && r.Level != "warning" && r.Level != "info" {
			return fmt.Errorf("%s: level must be critical, warning or info", r.Event)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("notifications.toml", n, 0o600, "# Where Packrat sends alerts. Holds passwords and tokens: keep it 0600. Written by packratd.\n")
}

// Channel returns the channel of a kind.
func (n Notify) Channel(kind string) (Channel, bool) {
	for _, c := range n.Channels {
		if c.Kind == kind {
			return c, true
		}
	}
	return Channel{}, false
}

var (
	hostRe  = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}$`)
	chatRe  = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z0-9_]{5,32})$`)
	tokenRe = regexp.MustCompile(`^[A-Za-z0-9:_.\-]{1,200}$`)
)

// Valid checks a channel's settings.
func (c Channel) Valid() error {
	switch c.Kind {
	case "email":
		if !hostRe.MatchString(c.SMTPHost) {
			return errors.New("email: give the SMTP server's host name")
		}
		if c.SMTPPort < 1 || c.SMTPPort > 65535 {
			return errors.New("email: the SMTP port must be 1–65535")
		}
		if c.Security != "starttls" && c.Security != "tls" && c.Security != "none" {
			return errors.New("email: security must be starttls, tls or none")
		}
		if _, err := mail.ParseAddress(c.From); err != nil {
			return fmt.Errorf("email: from address: %v", err)
		}
		if len(c.To) == 0 {
			return errors.New("email: give at least one address to send to")
		}
		for _, t := range c.To {
			if _, err := mail.ParseAddress(t); err != nil {
				return fmt.Errorf("email: %q: %v", t, err)
			}
		}
		if c.Security == "none" && c.Password != "" {
			return errors.New("email: a password over an unencrypted connection is refused; use starttls or tls")
		}
	case "ntfy", "gotify":
		u, err := url.Parse(c.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("%s: give the URL (https://…)", c.Kind)
		}
		if c.Kind == "ntfy" && strings.Trim(u.Path, "/") == "" {
			return errors.New("ntfy: the URL needs a topic, e.g. https://ntfy.sh/my-nas")
		}
		if c.Kind == "gotify" && c.Token == "" {
			return errors.New("gotify: give the application token")
		}
		if c.Token != "" && !tokenRe.MatchString(c.Token) {
			return fmt.Errorf("%s: the token has unexpected characters", c.Kind)
		}
	case "telegram":
		if !tokenRe.MatchString(c.BotToken) || !strings.Contains(c.BotToken, ":") {
			return errors.New("telegram: give the bot token from @BotFather (123456:ABC…)")
		}
		if !chatRe.MatchString(c.ChatID) {
			return errors.New("telegram: the chat ID is a number (or @channelname)")
		}
		if c.APIURL != "" {
			if u, err := url.Parse(c.APIURL); err != nil || u.Host == "" {
				return errors.New("telegram: bad API URL")
			}
		}
	default:
		return fmt.Errorf("unknown channel kind %q (email, ntfy, telegram, gotify)", c.Kind)
	}
	return nil
}

// Masked returns the channel with its secrets hidden, for the API.
func (c Channel) Masked() Channel {
	m := func(s string) string {
		if s == "" {
			return ""
		}
		if len(s) <= 8 {
			return "••••"
		}
		return "••••" + s[len(s)-4:]
	}
	c.Password, c.Token, c.BotToken = m(c.Password), m(c.Token), m(c.BotToken)
	return c
}

// QuietAt reports whether t falls in the quiet hours, and when they end.
func (q QuietHours) QuietAt(t time.Time) (bool, time.Time) {
	if !q.Enabled || !hhmm.MatchString(q.Start) || !hhmm.MatchString(q.End) || q.Start == q.End {
		return false, time.Time{}
	}
	var sh, sm, eh, em int
	fmt.Sscanf(q.Start, "%d:%d", &sh, &sm)
	fmt.Sscanf(q.End, "%d:%d", &eh, &em)
	// DayAt, like every schedule: a time the spring clock change skips is
	// just after the gap. Whether the hours go over midnight is read from
	// the times as set, not from the instants: Go turns a skipped 02:15
	// into 01:15, which made 01:45–02:15 an overnight window that held
	// alerts until the next day (#376).
	start, end := DayAt(t, 0, sh, sm), DayAt(t, 0, eh, em)
	if sh*60+sm < eh*60+em { // same day, e.g. 13:00–15:00
		return !t.Before(start) && t.Before(end), end
	}
	// over midnight, e.g. 23:00–07:00
	if !t.Before(start) {
		return true, DayAt(t, 1, eh, em)
	}
	if t.Before(end) {
		return true, end
	}
	return false, time.Time{}
}
