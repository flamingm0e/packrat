package config

import (
	"errors"
	"net/url"
	"strings"
)

// Heartbeat is a web address that Packrat calls every few minutes; the
// service behind it tells when the calls stop (Phase 23, part 3). No
// address: it's off.
type Heartbeat struct {
	// Address is a secret: whoever has it can call it too, and so hide that
	// this NAS went silent.
	Address string `toml:"address"`
}

// Valid checks the address. Its errors never show it.
func (h Heartbeat) Valid() error {
	u, err := url.Parse(h.Address)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || len(h.Address) > 2000 {
		return errors.New("heartbeat: give the whole web address to call (https://…)")
	}
	if strings.Trim(u.Path, "/") == "" && u.RawQuery == "" {
		return errors.New("heartbeat: the address needs the part after the server's name, which says whose call it is")
	}
	return nil
}

// Server is the name of the server that's called, which is no secret.
func (h Heartbeat) Server() string {
	u, err := url.Parse(h.Address)
	if err != nil {
		return ""
	}
	return u.Host
}

// Masked is the address as it's shown: the server, and the end of the path
// when that's long enough to give nothing away.
func (h Heartbeat) Masked() string {
	u, err := url.Parse(h.Address)
	if err != nil {
		return "••••"
	}
	p := strings.TrimRight(u.Path, "/")
	p = p[strings.LastIndex(p, "/")+1:]
	end := ""
	if len(p) > 8 {
		end = strings.ToValidUTF8(p[len(p)-4:], "")
	}
	return u.Scheme + "://" + u.Host + "/••••" + end
}
