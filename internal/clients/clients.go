// Package clients lists who is connected to the NAS now: SMB, NFS and
// SSH clients (the Overview's network panel; owner approval 2026-12-05).
// Everything is read-only: established TCP connections (ss), Samba's
// sessions and shares (smbstatus --json), the NFS server's client list
// (/proc/fs/nfsd/clients) and logind's sessions (loginctl). Traffic per client
// isn't measured: Linux can't attribute it cheaply.
package clients

import (
	"context"
	"encoding/json"
	"net"
	"sort"
	"strconv"
	"strings"

	"packrat/internal/sys"
)

// Client is one machine connected over one protocol.
type Client struct {
	Address string   `json:"address"`
	Name    string   `json:"name,omitempty"` // the machine's own name (SMB, NFSv4)
	Proto   string   `json:"proto"`          // smb, nfs, ssh
	Users   []string `json:"users,omitempty"`
	Shares  []string `json:"shares,omitempty"` // SMB shares in use
	Conns   int      `json:"connections"`
}

var ports = map[int]string{445: "smb", 139: "smb", 2049: "nfs", 22: "ssh"}

// Read lists the clients connected now.
func Read(ctx context.Context, h sys.Runner) ([]Client, error) {
	out, err := h.Run(ctx, "ss", "-Htn", "state", "established")
	if err != nil {
		return nil, err
	}
	byKey := map[string]*Client{}
	var order []string
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) < 4 {
			continue
		}
		_, lport, ok1 := hostPort(f[2])
		peer, _, ok2 := hostPort(f[3])
		proto := ports[lport]
		if !ok1 || !ok2 || proto == "" || peer == "" || isLoopback(peer) {
			continue
		}
		k := proto + " " + peer
		c := byKey[k]
		if c == nil {
			c = &Client{Address: peer, Proto: proto}
			byKey[k] = c
			order = append(order, k)
		}
		c.Conns++
	}
	if hasProto(byKey, "smb") {
		smb(ctx, h, byKey)
	}
	if hasProto(byKey, "nfs") {
		nfs(h, byKey)
	}
	if hasProto(byKey, "ssh") {
		ssh(ctx, h, byKey)
	}
	res := make([]Client, 0, len(order))
	for _, k := range order {
		c := *byKey[k]
		sort.Strings(c.Users)
		sort.Strings(c.Shares)
		res = append(res, c)
	}
	rank := map[string]int{"smb": 0, "nfs": 1, "ssh": 2}
	sort.SliceStable(res, func(i, j int) bool {
		if rank[res[i].Proto] != rank[res[j].Proto] {
			return rank[res[i].Proto] < rank[res[j].Proto]
		}
		return res[i].Address < res[j].Address
	})
	return res, nil
}

func hasProto(m map[string]*Client, p string) bool {
	for _, c := range m {
		if c.Proto == p {
			return true
		}
	}
	return false
}

// hostPort splits 192.168.1.5:445, [fe80::1%eth0]:22 and
// [::ffff:192.168.1.5]:445 (IPv4 shown plainly).
func hostPort(s string) (string, int, bool) {
	i := strings.LastIndex(s, ":")
	if i <= 0 {
		return "", 0, false
	}
	p, err := strconv.Atoi(s[i+1:])
	if err != nil {
		return "", 0, false
	}
	h := strings.Trim(s[:i], "[]")
	if j := strings.Index(h, "%"); j > 0 {
		h = h[:j]
	}
	h = strings.TrimPrefix(h, "::ffff:")
	return h, p, true
}

func isLoopback(ip string) bool {
	p := net.ParseIP(ip)
	return p != nil && p.IsLoopback()
}

func add(list []string, v string) []string {
	if v == "" {
		return list
	}
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

// smbStatus is the part of smbstatus --json Packrat reads.
type smbStatus struct {
	Sessions map[string]struct {
		SessionID     string `json:"session_id"`
		Username      string `json:"username"`
		RemoteMachine string `json:"remote_machine"`
		Hostname      string `json:"hostname"` // ipv4:192.168.1.42:52114
	} `json:"sessions"`
	Tcons map[string]struct {
		Service   string `json:"service"`
		SessionID string `json:"session_id"`
		Machine   string `json:"machine"`
	} `json:"tcons"`
}

func smb(ctx context.Context, h sys.Runner, by map[string]*Client) {
	out, err := h.Run(ctx, "smbstatus", "--json")
	if err != nil {
		return
	}
	var st smbStatus
	if json.Unmarshal(out, &st) != nil {
		return
	}
	ipOf := map[string]string{} // session → address
	for _, s := range st.Sessions {
		ip := s.RemoteMachine
		if parts := strings.Split(s.Hostname, ":"); len(parts) >= 3 && strings.HasPrefix(s.Hostname, "ipv") {
			ip = strings.Join(parts[1:len(parts)-1], ":")
		}
		ip = strings.TrimPrefix(strings.Trim(ip, "[]"), "::ffff:")
		ipOf[s.SessionID] = ip
		c := by["smb "+ip]
		if c == nil {
			continue
		}
		c.Users = add(c.Users, s.Username)
		if net.ParseIP(s.RemoteMachine) == nil && s.RemoteMachine != "" {
			c.Name = s.RemoteMachine
		}
	}
	for _, t := range st.Tcons {
		ip := ipOf[t.SessionID]
		if ip == "" {
			ip = t.Machine
		}
		if c := by["smb "+ip]; c != nil && t.Service != "IPC$" {
			c.Shares = add(c.Shares, t.Service)
		}
	}
}

// nfs names NFSv4 clients from the server's client list (NFSv3 clients
// keep no state there and show by address only).
func nfs(h sys.Runner, by map[string]*Client) {
	files, _ := h.Glob("/proc/fs/nfsd/clients/*/info")
	for _, f := range files {
		b, err := h.ReadFile(f)
		if err != nil {
			continue
		}
		var addr, name string
		for _, l := range strings.Split(string(b), "\n") {
			k, v, ok := strings.Cut(l, ":")
			if !ok {
				continue
			}
			v = strings.Trim(strings.TrimSpace(v), `"`)
			switch strings.TrimSpace(k) {
			case "address":
				addr, _, _ = hostPort(v)
			case "name":
				// "Linux NFSv4.2 proxmox"
				if fs := strings.Fields(v); len(fs) > 0 {
					name = fs[len(fs)-1]
				}
			}
		}
		if c := by["nfs "+addr]; c != nil && name != "" {
			c.Name = name
		}
	}
}

// ssh names the users of SSH sessions from logind (loginctl): each
// session's user and remote host.
func ssh(ctx context.Context, h sys.Runner, by map[string]*Client) {
	out, err := h.Run(ctx, "loginctl", "list-sessions", "--json=short")
	if err != nil {
		return
	}
	var ss []struct {
		Session string `json:"session"`
	}
	if json.Unmarshal(out, &ss) != nil {
		return
	}
	for i, s := range ss {
		if i == 50 {
			break // a busy box: enough to name the users
		}
		b, err := h.Run(ctx, "loginctl", "show-session", s.Session, "-p", "Name", "-p", "RemoteHost")
		if err != nil {
			continue
		}
		var user, host string
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "Name="); ok {
				user = strings.TrimSpace(v)
			}
			if v, ok := strings.CutPrefix(l, "RemoteHost="); ok {
				host = strings.TrimPrefix(strings.TrimSpace(v), "::ffff:")
			}
		}
		if c := by["ssh "+host]; c != nil && host != "" {
			c.Users = add(c.Users, user)
		}
	}
}
