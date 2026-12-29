package notify

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"packrat/internal/config"
)

// ErrInput is a problem with a request (HTTP 400).
var ErrInput = errors.New("invalid request")

func inputErr(err error) error { return fmt.Errorf("%w: %v", ErrInput, err) }

// Overview is GET /api/v1/notifications.
type Overview struct {
	Channels    []config.Channel  `json:"channels"` // secrets masked
	Kinds       []string          `json:"kinds"`
	Rules       []RuleView        `json:"rules"`
	Quiet       config.QuietHours `json:"quiet"`
	QuietNow    bool              `json:"quiet_now"`
	PausedUntil *time.Time        `json:"paused_until,omitempty"`
	Stats       Stats             `json:"stats"`
	// Open: every open alert not dismissed, newest first (History holds
	// only the latest 50 of any kind).
	Open    []*Alert `json:"open"`
	History []*Alert `json:"history"`
	// ChannelLast: each set-up channel's newest delivery, from the whole
	// history.
	ChannelLast map[string]Delivery `json:"channel_last"`
	Heartbeat   Heartbeat           `json:"heartbeat"`
}

// RuleView is one row of the routing table.
type RuleView struct {
	config.Rule
	Name         string `json:"name"`
	DefaultLevel string `json:"default_level"`
	Hint         string `json:"hint,omitempty"`
}

// Overview builds the Notifications page.
func (n *Notifier) Overview() (*Overview, error) {
	cfg, err := n.Config.Notify()
	if err != nil {
		return nil, err
	}
	ov := &Overview{Kinds: config.ChannelKinds, Quiet: cfg.Quiet, Channels: []config.Channel{}, Rules: []RuleView{}, Heartbeat: n.heartbeatView(cfg)}
	for _, k := range config.ChannelKinds { // always email, ntfy, telegram, gotify
		if c, ok := cfg.Channel(k); ok {
			ov.Channels = append(ov.Channels, c.Masked())
		}
	}
	for _, e := range Events {
		ov.Rules = append(ov.Rules, RuleView{Rule: Route(cfg, e.Event), Name: e.Name, DefaultLevel: e.Level, Hint: e.Hint})
	}
	now := n.now()
	ov.QuietNow, _ = cfg.Quiet.QuietAt(now)
	if cfg.PausedUntil.After(now) {
		t := cfg.PausedUntil
		ov.PausedUntil = &t
	}
	if ov.Stats, err = n.Stats(); err != nil {
		return nil, err
	}
	if ov.History, err = n.History(50); err != nil {
		return nil, err
	}
	open, err := n.Open()
	if err != nil {
		return nil, err
	}
	ov.Open = []*Alert{}
	for _, a := range open {
		if a.Dismissed == nil {
			ov.Open = append(ov.Open, a)
		}
	}
	kinds := []string{}
	for _, c := range ov.Channels {
		kinds = append(kinds, c.Kind)
	}
	if ov.ChannelLast, err = n.ChannelLast(kinds); err != nil {
		return nil, err
	}
	return ov, nil
}

func masked(s string) bool { return strings.HasPrefix(s, "••••") }

// complete fills in what a channel leaves out, the way saving does: a
// secret still masked keeps the saved channel's (old); an empty one clears
// it (#44), except in a draft (emptyKeeps), which the setup wizard tests
// without the saved secret. Email gets its default port and security, the
// port follows a change of security while it's still the old default
// (#46), and security "none" drops a saved password. It returns the
// channel checked.
func complete(c, old config.Channel, emptyKeeps bool) (config.Channel, error) {
	keep := func(nu *string, o string) {
		if masked(*nu) || (*nu == "" && emptyKeeps) {
			*nu = o
		}
	}
	keep(&c.Password, old.Password)
	keep(&c.Token, old.Token)
	keep(&c.BotToken, old.BotToken)
	if c.Kind == "email" {
		if c.Security == "" {
			c.Security = "starttls"
		}
		def := map[string]int{"tls": 465, "none": 25, "starttls": 587, "": 587}
		if c.SMTPPort == 0 || (c.Security != old.Security && c.SMTPPort == def[old.Security]) {
			c.SMTPPort = def[c.Security]
		}
		if c.Security == "none" && c.Password == old.Password {
			c.Password = "" // a saved password never goes over a plain connection
		}
	}
	if err := c.Valid(); err != nil {
		return c, inputErr(err)
	}
	return c, nil
}

func (n *Notifier) SaveChannel(c config.Channel) error {
	n.cfgMu.Lock()
	defer n.cfgMu.Unlock()
	cfg, err := n.Config.Notify()
	if err != nil {
		return err
	}
	old, had := cfg.Channel(c.Kind)
	c, err = complete(c, old, false)
	if err != nil {
		return err
	}
	if had {
		for i := range cfg.Channels {
			if cfg.Channels[i].Kind == c.Kind {
				cfg.Channels[i] = c
			}
		}
	} else {
		cfg.Channels = append(cfg.Channels, c)
		// A new channel joins every rule that was saved before it existed,
		// like the defaults do.
		for i := range cfg.Rules {
			if !slices.Contains(cfg.Rules[i].Channels, c.Kind) {
				cfg.Rules[i].Channels = append(cfg.Rules[i].Channels, c.Kind)
			}
		}
	}
	return n.Config.SaveNotify(cfg)
}

// SetEnabled turns a channel on or off, keeping its settings.
func (n *Notifier) SetEnabled(kind string, on bool) error {
	n.cfgMu.Lock()
	defer n.cfgMu.Unlock()
	cfg, err := n.Config.Notify()
	if err != nil {
		return err
	}
	for i := range cfg.Channels {
		if cfg.Channels[i].Kind == kind {
			cfg.Channels[i].Enabled = on
			return n.Config.SaveNotify(cfg)
		}
	}
	return ErrNoChannel
}

// RemoveChannel forgets a channel and its secrets.
func (n *Notifier) RemoveChannel(kind string) error {
	n.cfgMu.Lock()
	defer n.cfgMu.Unlock()
	cfg, err := n.Config.Notify()
	if err != nil {
		return err
	}
	out := cfg.Channels[:0]
	found := false
	for _, c := range cfg.Channels {
		if c.Kind == kind {
			found = true
			continue
		}
		out = append(out, c)
	}
	if !found {
		return ErrNoChannel
	}
	cfg.Channels = out
	return n.Config.SaveNotify(cfg)
}

// SetRule changes where an event goes and its level.
func (n *Notifier) SetRule(r config.Rule) error {
	known := false
	for _, e := range Events {
		known = known || e.Event == r.Event
	}
	if !known {
		return inputErr(fmt.Errorf("unknown event %q", r.Event))
	}
	n.cfgMu.Lock()
	defer n.cfgMu.Unlock()
	cfg, err := n.Config.Notify()
	if err != nil {
		return err
	}
	if r.Level == "" {
		r.Level = Route(cfg, r.Event).Level
	}
	if r.Channels == nil {
		r.Channels = []string{}
	}
	for _, c := range r.Channels {
		if !slices.Contains(config.ChannelKinds, c) {
			return inputErr(fmt.Errorf("unknown channel %q", c))
		}
	}
	done := false
	for i := range cfg.Rules {
		if cfg.Rules[i].Event == r.Event {
			cfg.Rules[i], done = r, true
		}
	}
	if !done {
		cfg.Rules = append(cfg.Rules, r)
	}
	if err := n.Config.SaveNotify(cfg); err != nil {
		return inputErr(err)
	}
	return nil
}

// SetQuiet changes the quiet hours.
func (n *Notifier) SetQuiet(q config.QuietHours) error {
	n.cfgMu.Lock()
	defer n.cfgMu.Unlock()
	cfg, err := n.Config.Notify()
	if err != nil {
		return err
	}
	cfg.Quiet = q
	if err := n.Config.SaveNotify(cfg); err != nil {
		return inputErr(err)
	}
	return nil
}

// Pause mutes everything but Critical for some minutes (0 resumes).
func (n *Notifier) Pause(minutes int) error {
	n.cfgMu.Lock()
	defer n.cfgMu.Unlock()
	if minutes < 0 || minutes > 7*24*60 {
		return inputErr(errors.New("pause for 0 minutes to 7 days"))
	}
	cfg, err := n.Config.Notify()
	if err != nil {
		return err
	}
	cfg.PausedUntil = time.Time{}
	if minutes > 0 {
		cfg.PausedUntil = n.now().Add(time.Duration(minutes) * time.Minute).Truncate(time.Second)
	}
	return n.Config.SaveNotify(cfg)
}
