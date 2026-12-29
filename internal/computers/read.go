package computers

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/copies"
	"packrat/internal/firewall"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// View is the server and its computers.
type View struct {
	On      bool   `json:"on"`
	Running bool   `json:"running"`
	Problem string `json:"problem,omitempty"` // on, and something is wrong
	Pool    string `json:"pool,omitempty"`
	Dataset string `json:"dataset,omitempty"`
	Port    int    `json:"port"`
	Host    string `json:"host,omitempty"`
	Address string `json:"address,omitempty"`
	// ProxyCert: the reverse proxy's certificate in use ("": its own).
	ProxyCert string `json:"proxy_cert,omitempty"`
	// Certificate is the file a computer needs ("": none).
	Certificate string `json:"certificate,omitempty"`
	// From: who the firewall lets in, or that none runs.
	From      string     `json:"from,omitempty"`
	Used      int64      `json:"used_bytes"`
	Computers []Computer `json:"computers"`
	// To choose from when it's set up.
	Pools        []Pool   `json:"pools"`
	ProxyCerts   []string `json:"proxy_certs"`
	RcloneNeeded bool     `json:"rclone_needed"` // rclone isn't installed
}

// Computer is one that backs up here.
type Computer struct {
	Name string `json:"name"`
	// State: ok, waiting (no backup yet), overdue, full (almost), off (the
	// server), unread.
	State   string `json:"state"`
	Detail  string `json:"detail,omitempty"`
	Address string `json:"address"`
	Dataset string `json:"dataset"`
	Space   string `json:"space"`
	Limit   int64  `json:"limit_bytes"`
	Used    int64  `json:"used_bytes"`
	Overdue int    `json:"overdue_days"`
	// Late and Full: what State says, when both are so.
	Late      bool       `json:"late"`
	Full      bool       `json:"full"`
	Snapshots int        `json:"snapshots"`
	Newest    *time.Time `json:"newest,omitempty"`
	// Seen: when it last used the server to back up or check (restic's
	// locks come and go), newest or later.
	Seen  *time.Time `json:"seen,omitempty"`
	Added time.Time  `json:"added"`
}

// Read is the page. Allowed in read-only mode.
func (m *Manager) Read(ctx context.Context) (*View, error) {
	c, err := m.Store.Computers()
	if err != nil {
		return nil, err
	}
	v := m.view(ctx, c)
	v.Pools, _ = m.pools(ctx)
	v.ProxyCerts = m.proxied()
	if _, err := m.Host.Run(ctx, "rclone", "--version"); sys.IsNotInstalled(err) {
		v.RcloneNeeded = true
	}
	if c.On {
		v.From = m.from(ctx, c)
	}
	return v, nil
}

func (m *Manager) view(ctx context.Context, c config.Computers) *View {
	v := &View{On: c.On, Pool: c.Pool, Dataset: c.Dataset, Port: c.Port, Host: c.Host, ProxyCert: c.ProxyCert, Computers: []Computer{}, Pools: []Pool{}, ProxyCerts: []string{}}
	if v.Port == 0 {
		v.Port = DefaultPort
	}
	if c.Dataset == "" {
		return v
	}
	v.Address = Address(c, "")
	if c.On && c.ProxyCert == "" {
		v.Certificate = m.CertName()
	}
	all, err := m.datasets(ctx, c.Dataset)
	v.Used = all[c.Dataset].used
	if c.On {
		v.Running = m.active(ctx)
		switch {
		case err != nil:
			v.Problem = c.Dataset + " can't be read: " + err.Error()
		case all[c.Dataset].mountpoint != "" && all[c.Dataset].mountpoint != sys.ComputersDir:
			v.Problem = c.Dataset + " has the mount point " + all[c.Dataset].mountpoint + ", not " + sys.ComputersDir + ", so no computer can back up."
		case !all[c.Dataset].mounted:
			v.Problem = c.Dataset + " isn't mounted, so no computer can back up. The server starts by itself once it is."
		case m.certNow(c) == "":
			v.Problem = "The server's certificate is gone. Open its settings and save them again."
		case !v.Running:
			v.Problem = "The restic server isn't running, so no computer can back up. Open its settings and save them again to start it."
		}
	}
	for _, x := range c.List {
		d, ok := all[c.Dataset+"/"+x.Name]
		v.Computers = append(v.Computers, m.computer(c, x, d, ok, v.Problem == ""))
	}
	return v
}

// a restic snapshot's file, named by its content
var snapshotFile = regexp.MustCompile(`^[0-9a-f]{64}$`)

// computer is one computer's row. d is its dataset, when it exists (ok).
func (m *Manager) computer(c config.Computers, x config.Computer, d dataset, ok, works bool) Computer {
	v := Computer{Name: x.Name, State: "ok", Address: Address(c, x.Name), Dataset: c.Dataset + "/" + x.Name, Space: x.Space, Limit: copies.LimitBytes(x.Space),
		Used: d.used, Overdue: x.Overdue, Added: x.Added.In(tz.Local())}
	dir := sys.ComputersDir + "/" + x.Name
	if c.On { // its space is known also while it isn't mounted
		v.Full = v.Limit > 0 && float64(v.Used) >= Full*float64(v.Limit)
	}
	if !ok || !d.mounted || d.mountpoint != dir {
		v.State = "unread"
		switch {
		case !ok:
			v.Detail = v.Dataset + " isn't there"
		case d.mountpoint != dir:
			v.Detail = v.Dataset + " has the mount point " + d.mountpoint + ", not " + dir
		default:
			v.Detail = v.Dataset + " isn't mounted"
		}
		v.Detail += ", so its backups can't be seen now."
		if !c.On {
			v.State = "off"
		}
		return v
	}
	files, _ := m.Host.Glob(dir + "/snapshots/*")
	later := func(p **time.Time, f string) {
		if t, err := m.Host.ModTime(f); err == nil && (*p == nil || t.After(**p)) {
			t = t.In(tz.Local())
			*p = &t
		}
	}
	for _, f := range files {
		if snapshotFile.MatchString(f[strings.LastIndexByte(f, '/')+1:]) {
			v.Snapshots++
			later(&v.Newest, f)
		}
	}
	if v.Newest != nil {
		t := *v.Newest
		v.Seen = &t
	}
	later(&v.Seen, dir+"/locks")
	if !c.On {
		v.State, v.Detail = "off", "The restic server is off, so nothing arrives. Its backups stay."
		return v
	}
	from, since := x.Added, "since you added it"
	if v.Newest != nil {
		from, since = *v.Newest, ""
	}
	if days := int(m.now().Sub(from).Hours() / 24); works && x.Overdue > 0 && days >= x.Overdue {
		v.Late = true
		if since != "" {
			v.Detail = fmt.Sprintf("No backup has arrived %s, %s ago; you asked for a warning after %d.", since, dayCount(days), x.Overdue)
		} else {
			v.Detail = fmt.Sprintf("No backup has arrived for %s; you asked for a warning after %d. Nothing here was removed.", dayCount(days), x.Overdue)
		}
		v.Detail += " Is " + x.Name + " at home and switched on?"
	}
	switch {
	case v.Late:
		v.State = "overdue"
	case v.Full:
		v.State = "full"
	case v.Newest == nil:
		v.State = "waiting"
	}
	if v.Full {
		v.Detail = strings.TrimSpace(v.Detail + " " + fmt.Sprintf("Its backups take %s of the %s it may use. Once that's full, its next backups fail; the ones here stay.", human(v.Used), human(v.Limit)))
	}
	return v
}

func dayCount(n int) string {
	if n == 1 {
		return "1 day"
	}
	return fmt.Sprintf("%d days", n)
}

// from says who reaches the port.
func (m *Manager) from(ctx context.Context, c config.Computers) string {
	st, err := firewall.Read(ctx, m.Host, m.Platform, m.Store, firewall.Want(config.Shares{}, nil, c))
	if err != nil {
		return ""
	}
	if !st.Running {
		return "any network: no firewall runs"
	}
	if len(st.Needs) > 0 && !st.Needs[0].Open {
		return "nowhere yet: the firewall doesn't allow it"
	}
	var in []string
	nets := st.Networks
	if !st.LANOnly {
		nets = nil
		for _, l := range st.Local {
			nets = append(nets, l.Network)
		}
	}
	lan, tail := false, false
	for _, n := range nets {
		if n == firewall.TailscaleNet4 || n == firewall.TailscaleNet6 {
			tail = true
		} else {
			lan = true
		}
	}
	if lan {
		in = append(in, "LAN")
	}
	if tail {
		in = append(in, "Tailscale")
	}
	return strings.Join(in, " and ") + " only"
}

// Condition is an alert to raise.
type Condition struct{ Event, Key, Title, Detail, Link string }

// Conditions are what needs someone: the server down, a computer's dataset
// away, a computer overdue or almost out of space.
func (m *Manager) Conditions(ctx context.Context) []Condition {
	c, err := m.Store.Computers()
	if err != nil || !c.On {
		return nil
	}
	v := m.view(ctx, c)
	var out []Condition
	if v.Problem != "" {
		out = append(out, Condition{"computers_down", "computers_down:server", "Other computers can't back up here", v.Problem, "/backups?computers=server"})
	}
	for _, x := range v.Computers {
		link := "/backups?computer=" + x.Name
		if x.State == "unread" && v.Problem == "" { // with the server down, that is the alert
			out = append(out, Condition{"computers_down", "computers_down:" + x.Name, x.Name + " can't back up here", x.Detail, link})
		}
		if x.Late {
			out = append(out, Condition{"computer_overdue", "computer_overdue:" + x.Name, x.Name + "'s backup is overdue", x.Detail, link})
		}
		if x.Full {
			out = append(out, Condition{"computer_full", "computer_full:" + x.Name, x.Name + "'s space for backups is almost full",
				fmt.Sprintf("Its backups take %s of the %s it may use. Once that's full, its next backups fail; the ones here stay. Give it more space, or remove it and add it again to start empty.", human(x.Used), human(x.Limit)), link})
		}
	}
	return out
}
