package coverage

import (
	"cmp"
	"net"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strings"

	"packrat/internal/appdata"
	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/remotes"
	"packrat/internal/storage"
)

// place is the disks a folder here is on. Two folders with one key are lost
// together.
type place struct {
	key, name string
	// apart: not one of this NAS's pools or its system disk (a USB disk, a
	// network mount), so it may stand somewhere else.
	apart bool
	// gone: a managed pool's folder, and the pool isn't running.
	gone bool
}

type places struct {
	inv    *inventory.Inventory
	pools  []config.ManagedPool
	mounts []appdata.Mount
	disks  map[string]string // a single disk's mount point and name
	// Btrfs subvolumes, as <pool>/<path>: read only when a plan sends some
	subvols []string
}

// under: p is dir, or inside it.
func under(p, dir string) bool { return appdata.Under(p, dir) }

var networkFS = []string{"nfs", "nfs4", "cifs", "smb3", "fuse.sshfs", "fuse.rclone", "fuse.davfs", "davfs", "ceph", "9p", "virtiofs"}

func (ps places) at(dir string) place {
	best, top := place{key: "system", name: "the system disk"}, ""
	take := func(mount string, p place) {
		if mount = path.Clean(mount); strings.HasPrefix(mount, "/") && mount != "/" && under(dir, mount) && len(mount) > len(top) {
			best, top = p, mount
		}
	}
	for _, m := range ps.mounts {
		if slices.Contains(networkFS, m.FSType) {
			take(m.Target, place{key: "mount:" + m.Target, name: "the network mount " + m.Target, apart: true})
		}
	}
	for mount, name := range ps.disks {
		take(mount, place{key: "disk:" + name, name: "the disk " + name, apart: true})
	}
	for _, p := range ps.inv.Pools {
		if !up(p) {
			continue
		}
		here := place{key: "pool:" + p.ID, name: p.Name}
		take(p.Mountpoint, here)
		for _, d := range p.Datasets {
			if d.Mounted {
				take(d.Mountpoint, here)
			}
		}
		// a SnapRAID or mergerfs pool's own disks are the pool too
		for _, m := range p.Members {
			take(m.Device, here)
		}
	}
	for _, r := range ps.pools {
		if slices.ContainsFunc(ps.inv.Pools, func(p inventory.Pool) bool { return up(p) && r.Is(p.ID, p.Engine, p.UUID) }) {
			continue
		}
		gone := place{key: "pool:" + r.ID, name: r.Name, gone: true}
		take(r.Mount, gone)
		if r.Mount == "" {
			take("/"+r.Name, gone)     // ZFS
			take("/mnt/"+r.Name, gone) // the others
		}
		for _, d := range r.Disks {
			take(d.Dir, gone)
		}
	}
	return best
}

// up: the pool's files are there. A running array whose filesystem isn't
// mounted has none.
func up(p inventory.Pool) bool { return p.Imported && (p.Mountpoint != "" || len(p.Datasets) > 0) }

// dataset is the mounted ZFS dataset that holds dir.
func (ps places) dataset(dir string) string {
	name, top := "", ""
	for _, p := range ps.inv.Pools {
		for _, d := range p.Datasets {
			if m := path.Clean(d.Mountpoint); mounted(d) && under(dir, m) && len(m) > len(top) {
				name, top = d.Name, m
			}
		}
	}
	return name
}

// subvolume is the Btrfs subvolume that holds dir ("": none), and the ones
// inside dir.
func (ps places) subvolume(dir string) (holds string, inside []string) {
	top := ""
	for _, s := range ps.subvols {
		name, rel, _ := strings.Cut(s, "/")
		i := slices.IndexFunc(ps.inv.Pools, func(p inventory.Pool) bool { return p.Btrfs() && p.Name == name && p.Mountpoint != "" })
		if i < 0 {
			continue
		}
		at := path.Join(ps.inv.Pools[i].Mountpoint, rel)
		switch {
		case under(dir, at) && len(at) > len(top):
			holds, top = s, at
		case at != dir && under(at, dir):
			inside = append(inside, s)
		}
	}
	return holds, inside
}

// inside lists the datasets mounted below dir.
func (ps places) inside(dir string) []string {
	var out []string
	for _, p := range ps.inv.Pools {
		for _, d := range p.Datasets {
			if m := path.Clean(d.Mountpoint); mounted(d) && m != dir && under(m, dir) {
				out = append(out, d.Name)
			}
		}
	}
	return out
}

func mounted(d storage.Dataset) bool {
	return d.Type == "filesystem" && d.Mounted && strings.HasPrefix(d.Mountpoint, "/")
}

// Dest is a place copies go to.
type Dest struct {
	ID   string `json:"id"` // repo:offsite, host:nas-parents, remote:b2, pool:vault
	Name string `json:"name"`
	What string `json:"what"`
	// Here: on one of this NAS's pools or its system disk, so it can't be
	// offsite.
	Here    bool `json:"here"`
	Offsite bool `json:"offsite"`
	// Check is a repository's last check.
	Check *Check `json:"check,omitempty"`

	// at is where on this NAS it is ("" elsewhere); unknown: on this NAS,
	// behind a server, so there's no telling which disk.
	at      place
	unknown bool
	host    string // the server it's on
	backing string // the rclone remote that keeps the files (#412)
}

// key is the same for copies that are lost together.
func (d Dest) key() string {
	if d.at.key != "" {
		return d.at.key
	}
	if d.host != "" {
		return "host:" + strings.ToLower(d.host)
	}
	return cmp.Or(d.backing, d.ID)
}

func loopback(host string) bool {
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return true
	}
	a, err := netip.ParseAddr(host)
	return err == nil && (a.IsLoopback() || a.IsUnspecified())
}

// local: a host name or address that's only reachable at home.
func local(host string) bool {
	if a, err := netip.ParseAddr(host); err == nil {
		return a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLoopback()
	}
	h := strings.ToLower(host)
	return !strings.Contains(h, ".") || slices.ContainsFunc([]string{".local", ".lan", ".home", ".internal", ".arpa"}, func(s string) bool { return strings.HasSuffix(h, s) })
}

// hostOf is the host in a URL, an address with a port, or a bare host.
func hostOf(s string) string {
	if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	s, _, _ = strings.Cut(s, "/")
	if h, _, err := net.SplitHostPort(s); err == nil {
		return h
	}
	return strings.Trim(s, "[]")
}

// clouds are the rclone remotes that are a company's storage. (S3 is told
// by its endpoint.)
var clouds = strings.Fields("drive onedrive dropbox box b2 pcloud mega jottacloud koofr protondrive iclouddrive googlephotos azureblob azurefiles sharefile hidrive internetarchive mailru yandex zoho putio premiumizeme opendrive fichier filefabric linkbox pikpak storj oracleobjectstorage qingstor netstorage quatrix ulozto uptobox gofile pixeldrain filen sugarsync")

func server(d *Dest, kind, host string) {
	d.What, d.host = kind, host
	if d.Name != host {
		d.What += " · " + host
	}
	if loopback(host) {
		d.Here, d.unknown = true, true
		d.What = kind + " on this NAS: Packrat can’t tell which disk it’s on"
	}
}

func (ps places) folder(d *Dest, dir string) {
	d.at = ps.at(dir)
	d.Here = !d.at.apart
	d.What = "Folder on " + d.at.name
}

func s3(d *Dest, endpoint string) {
	host := hostOf(endpoint)
	if host == "" {
		d.What, d.Offsite = "S3 · cloud storage, so it starts as offsite", true
		return
	}
	if server(d, "S3", host); !d.Here && !local(host) {
		d.What, d.Offsite = d.What+" · cloud storage, so it starts as offsite", true
	}
}

// remote describes the folder p on an rclone remote.
func (ps places) remote(d *Dest, rs []remotes.Remote, name, p string) {
	d.What = "rclone remote"
	ls := remotes.Leaves(rs, name, p)
	if len(ls) != 1 { // a union of several: a place of its own
		if i := slices.IndexFunc(rs, func(r remotes.Remote) bool { return r.Name == name }); i >= 0 {
			d.What = "rclone, " + rs[i].Type
		}
		d.backing = "remote:" + name
		return
	}
	l := ls[0]
	if l.Name != "" {
		d.backing = "remote:" + l.Name
	}
	switch {
	case l.Type == "":
		return
	case l.Type == "local":
		ps.folder(d, path.Join("/", l.Path))
		return
	case l.Type == "s3":
		s3(d, l.Fields["endpoint"])
		return
	case slices.Contains(clouds, l.Type):
		d.What, d.Offsite = "rclone, "+l.Type+" · cloud storage, so it starts as offsite", true
		return
	}
	host := l.Fields["host"]
	if host == "" {
		host = hostOf(l.Fields["url"])
	}
	if host == "" {
		d.What = "rclone, " + l.Type
		return
	}
	server(d, "rclone, "+l.Type, host)
}

func (ps places) repo(rs []remotes.Remote, r config.ResticRepo) Dest {
	d := Dest{ID: "repo:" + r.Name, Name: r.Name}
	switch r.Repo.Kind {
	case "local":
		ps.folder(&d, r.Repo.Path)
	case "s3":
		s3(&d, r.Repo.Endpoint)
	case "b2":
		d.What, d.Offsite = "Backblaze B2 · cloud storage, so it starts as offsite", true
	case "rclone":
		ps.remote(&d, rs, r.Repo.Remote, r.Repo.Path)
	case "rest":
		server(&d, "REST server", hostOf(r.Repo.URL))
	case "ssh":
		server(&d, r.Repo.Tool()+" over SSH", r.Repo.Host)
	}
	return d
}

// pool is a ZFS pool here, for replication.
func (ps places) pool(dataset string) Dest {
	name, _, _ := strings.Cut(dataset, "/")
	d := Dest{ID: "pool:" + name, Name: name, What: "ZFS pool, for replication", Here: true, at: place{key: "pool:zfs-" + name, name: name}}
	for _, p := range ps.inv.Pools {
		if p.Engine == "zfs" && p.Name == name {
			d.at.key = "pool:" + p.ID
		}
	}
	return d
}
