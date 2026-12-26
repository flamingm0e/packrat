// Package notify sends alerts to Email, ntfy, Telegram and Gotify, and
// watches the system for things worth an alert. Each channel is a few
// lines of Go's standard library (owner decision 2026-12-04: no
// notification library).
package notify

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/tz"
)

// Message is one notification.
type Message struct {
	Level string // critical, warning, info
	Title string
	Body  string
	Link  string // the Packrat page about it
	Host  string // the NAS's name
}

// Priorities per level (from the design: ntfy 5/3/2, Gotify 8/5/2).
func ntfyPriority(level string) string {
	return map[string]string{"critical": "5", "warning": "3", "info": "2"}[level]
}

func gotifyPriority(level string) int {
	return map[string]int{"critical": 8, "warning": 5, "info": 2}[level]
}

func levelWord(level string) string {
	return map[string]string{"critical": "Critical", "warning": "Warning", "info": "Info"}[level]
}

var httpClient = &http.Client{Timeout: 20 * time.Second}

// Send delivers one message over one channel.
func Send(ctx context.Context, c config.Channel, m Message) error {
	switch c.Kind {
	case "email":
		return sendEmail(ctx, c, m)
	case "ntfy":
		return sendNtfy(ctx, c, m)
	case "telegram":
		return sendTelegram(ctx, c, m)
	case "gotify":
		return sendGotify(ctx, c, m)
	}
	return fmt.Errorf("unknown channel %q", c.Kind)
}

func subject(m Message) string {
	s := m.Title
	if m.Host != "" {
		s = "[" + m.Host + "] " + s
	}
	return s
}

func text(m Message) string {
	t := m.Body
	if m.Link != "" {
		t += "\n\n" + m.Link
	}
	return strings.TrimSpace(t)
}

func post(ctx context.Context, u string, body []byte, hdr map[string]string) error {
	req, err := http.NewRequestWithContext(ctx, "POST", u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	return nil
}

func sendNtfy(ctx context.Context, c config.Channel, m Message) error {
	hdr := map[string]string{"Title": subject(m), "Priority": ntfyPriority(m.Level), "Tags": map[string]string{"critical": "rotating_light", "warning": "warning", "info": "information_source"}[m.Level]}
	if m.Link != "" {
		hdr["Click"] = m.Link
	}
	if c.Token != "" {
		hdr["Authorization"] = "Bearer " + c.Token
	}
	return post(ctx, c.URL, []byte(m.Body), hdr)
}

func sendGotify(ctx context.Context, c config.Channel, m Message) error {
	b, _ := json.Marshal(map[string]any{"title": subject(m), "message": text(m), "priority": gotifyPriority(m.Level)})
	u := strings.TrimRight(c.URL, "/") + "/message"
	return post(ctx, u, b, map[string]string{"Content-Type": "application/json", "X-Gotify-Key": c.Token})
}

func sendTelegram(ctx context.Context, c config.Channel, m Message) error {
	api := c.APIURL
	if api == "" {
		api = "https://api.telegram.org"
	}
	b, _ := json.Marshal(map[string]any{
		"chat_id": c.ChatID, "text": subject(m) + "\n\n" + text(m),
		"disable_notification":     m.Level == "info", // Info arrives without sound
		"disable_web_page_preview": true,
	})
	err := post(ctx, strings.TrimRight(api, "/")+"/bot"+c.BotToken+"/sendMessage", b, map[string]string{"Content-Type": "application/json"})
	if err != nil {
		// Never show the bot token in an error.
		return errors.New(strings.ReplaceAll(err.Error(), c.BotToken, "<token>"))
	}
	return nil
}

func sendEmail(ctx context.Context, c config.Channel, m Message) error {
	addr := net.JoinHostPort(c.SMTPHost, strconv.Itoa(c.SMTPPort))
	tlsConf := &tls.Config{ServerName: c.SMTPHost, MinVersion: tls.VersionTLS12}
	var conn net.Conn
	var err error
	d := &net.Dialer{Timeout: 20 * time.Second}
	if c.Security == "tls" {
		conn, err = (&tls.Dialer{NetDialer: d, Config: tlsConf}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	deadline := tz.Now().Add(60 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl // the whole exchange ends with the caller's timeout
	}
	conn.SetDeadline(deadline) //nolint:errcheck
	cl, err := smtp.NewClient(conn, c.SMTPHost)
	if err != nil {
		conn.Close()
		return err
	}
	defer cl.Close()
	if c.Security == "starttls" {
		if ok, _ := cl.Extension("STARTTLS"); !ok {
			return errors.New("the server does not offer STARTTLS")
		}
		if err := cl.StartTLS(tlsConf); err != nil {
			return err
		}
	}
	if c.Username != "" {
		if err := cl.Auth(smtp.PlainAuth("", c.Username, c.Password, c.SMTPHost)); err != nil {
			return err
		}
	}
	from, _ := parseAddr(c.From)
	if err := cl.Mail(from); err != nil {
		return err
	}
	for _, t := range c.To {
		a, _ := parseAddr(t)
		if err := cl.Rcpt(a); err != nil {
			return err
		}
	}
	w, err := cl.Data()
	if err != nil {
		return err
	}
	id := make([]byte, 12)
	rand.Read(id) //nolint:errcheck
	host := c.SMTPHost
	if _, h, ok := strings.Cut(from, "@"); ok {
		host = h
	}
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\n", c.From, strings.Join(c.To, ", "),
		mime.QEncoding.Encode("utf-8", subject(m)), tz.Now().Format(time.RFC1123Z), hex.EncodeToString(id), host)
	if m.Level == "critical" {
		b.WriteString("X-Priority: 1\r\nImportance: high\r\n")
	}
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n")
	b.WriteString(strings.ReplaceAll(levelWord(m.Level)+": "+text(m), "\n", "\r\n") + "\r\n")
	if _, err := w.Write([]byte(b.String())); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return cl.Quit()
}

func parseAddr(s string) (string, error) {
	if i := strings.LastIndex(s, "<"); i >= 0 && strings.HasSuffix(s, ">") {
		return s[i+1 : len(s)-1], nil
	}
	return s, nil
}

// redact hides a channel's secrets in an error message.
func redact(c config.Channel, s string) string {
	for _, sec := range []string{c.Password, c.Token, c.BotToken} {
		if len(sec) >= 4 {
			s = strings.ReplaceAll(s, sec, "<secret>")
		}
	}
	return s
}
