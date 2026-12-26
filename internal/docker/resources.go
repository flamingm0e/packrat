package docker

// Images, volumes and networks (Phase 10, owner 2026-12-12; design
// DockerResources.dc.html): what's on the engine, what uses each, the
// space it takes, and removing what nothing uses. Volumes hold data:
// they're removed one at a time, only when unused, with the name typed.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/sys"
)

// noContainer is the State of a Use by a stack's compose file alone.
const noContainer = "no container"

// Use is a container using an image, volume or network, or a stack whose
// compose files name a volume that none of its containers is on (Container
// empty, State "no container"): it needs it at its next start.
type Use struct {
	Container string `json:"container"`
	Stack     string `json:"stack,omitempty"`
	Service   string `json:"service,omitempty"`
	State     string `json:"state"`
}

// Image is one image on the engine.
type Image struct {
	ID      string    `json:"id"`   // sha256:…
	Tags    []string  `json:"tags"` // repo:tag; none: untagged
	Size    int64     `json:"size"`
	Created time.Time `json:"created"`
	Used    []Use     `json:"used"`
}

// Volume is one volume.
type Volume struct {
	Name       string `json:"name"`
	Driver     string `json:"driver"`
	Mountpoint string `json:"mountpoint"`
	Where      string `json:"where,omitempty"` // the pool or disk holding it
	Size       int64  `json:"size"`            // -1: not known
	Used       []Use  `json:"used"`
	project    string // the stack Compose made it for
}

// Network is one network.
type Network struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Driver  string `json:"driver"`
	Subnet  string `json:"subnet,omitempty"`
	Builtin bool   `json:"builtin"` // bridge, host, none: Docker's own
	Used    []Use  `json:"used"`
	// Clash: the subnet overlaps the NAS's LAN.
	Clash string `json:"clash,omitempty"`
}

// Space is what the engine's things take.
type Space struct {
	Images        int64 `json:"images"`
	ImagesUnused  int64 `json:"images_unused"`
	Volumes       int64 `json:"volumes"`
	VolumesUnused int64 `json:"volumes_unused"`
	Containers    int64 `json:"containers"` // their writable layers
	BuildCache    int64 `json:"build_cache"`
}

// Resources is GET /api/v1/docker/resources.
type Resources struct {
	Running  bool      `json:"running"`
	Space    Space     `json:"space"`
	Images   []Image   `json:"images"`
	Volumes  []Volume  `json:"volumes"`
	Networks []Network `json:"networks"`
}

var sizeText = regexp.MustCompile(`^([0-9.]+)\s*([kKMGTP]?)B$`)

// parseSize reads Docker's sizes ("101.5MB", "13.3kB", "0B"): decimal units.
func parseSize(s string) int64 {
	m := sizeText.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return -1
	}
	v, _ := strconv.ParseFloat(m[1], 64)
	mult := map[string]float64{"": 1, "k": 1e3, "K": 1e3, "M": 1e6, "G": 1e9, "T": 1e12, "P": 1e15}[m[2]]
	return int64(v * mult)
}

var builtinNet = map[string]bool{"bridge": true, "host": true, "none": true}

// usage inspects every container. A container removed between docker ps and
// docker container inspect (compose recreating a service) is a race, not a
// failure: list again, because its replacement may use the same volumes and
// networks. Any other error, or a race that persists, fails the read.
func (m *Manager) usage(ctx context.Context) ([]inspected, error) {
	const tries = 3
	for try := 1; ; try++ {
		ctrs, err := m.inspectAll(ctx)
		var exit *sys.ExitError
		if err == nil || try == tries || !errors.As(err, &exit) || !strings.Contains(strings.ToLower(exit.Stderr), "no such container") {
			return ctrs, err
		}
	}
}

func (m *Manager) inspectAll(ctx context.Context) ([]inspected, error) {
	var ctrs []inspected
	ps, err := m.Host.Run(ctx, "docker", "ps", "-a", "--no-trunc", "--format", "json")
	if err != nil {
		return nil, fmt.Errorf("listing container usage: %w", err)
	}
	var ids []string
	for _, line := range strings.Split(string(ps), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var c struct{ ID string }
		if json.Unmarshal([]byte(line), &c) != nil || !hexID.MatchString(c.ID) {
			return nil, fmt.Errorf("incomplete docker ps response")
		}
		ids = append(ids, c.ID)
	}
	for batch := range slices.Chunk(ids, 500) {
		b, err := m.Host.Run(ctx, "docker", append([]string{"container", "inspect"}, batch...)...)
		if err != nil {
			return nil, fmt.Errorf("checking container usage: %w", err)
		}
		var part []inspected
		if json.Unmarshal(b, &part) != nil || len(part) != len(batch) {
			return nil, fmt.Errorf("incomplete container inspection")
		}
		missing := map[string]bool{}
		for _, id := range batch {
			missing[id] = true
		}
		for _, c := range part {
			if !missing[c.ID] || c.Image == "" || c.Mounts == nil || c.NetworkSettings.Networks == nil {
				return nil, fmt.Errorf("incomplete usage for container %s", c.ID)
			}
			delete(missing, c.ID)
		}
		ctrs = append(ctrs, part...)
	}
	return ctrs, nil
}

// inspected is the part of docker container inspect Packrat reads.
type inspected struct {
	ID     string `json:"Id"`
	Name   string `json:"Name"`
	Image  string `json:"Image"`
	State  struct{ Status string }
	Config struct {
		Labels map[string]string `json:"Labels"`
	}
	Mounts []struct {
		Type        string `json:"Type"`
		Name        string `json:"Name"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
	}
	NetworkSettings struct {
		Networks map[string]struct {
			NetworkID string `json:"NetworkID"`
		}
	}
}

var hexID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ReadResources lists images, volumes and networks with what uses them:
// containers, and for volumes the stacks that name them too.
func (m *Manager) ReadResources(ctx context.Context) (*Resources, error) {
	res, _, err := m.resourcesAndStacks(ctx)
	return res, err
}

// resourcesAndStacks also returns the stacks it checked.
func (m *Manager) resourcesAndStacks(ctx context.Context) (*Resources, *Overview, error) {
	res, err := m.engineResources(ctx)
	if err != nil || !res.Running {
		return res, nil, err
	}
	ov, err := m.Read(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("checking which stacks use the volumes: %w", err)
	}
	if !ov.Running {
		return nil, nil, fmt.Errorf("checking which stacks use the volumes: %s", ov.Error)
	}
	m.nameVolumes(ctx, ov)
	for i := range res.Volumes {
		v := &res.Volumes[i]
		free := len(v.Used) == 0
		for _, s := range ov.Stacks {
			if slices.Contains(s.refs, v.Name) && !slices.ContainsFunc(v.Used, func(u Use) bool { return u.Stack == s.Name }) {
				v.Used = append(v.Used, Use{Stack: s.Name, State: noContainer})
			}
		}
		if free && len(v.Used) > 0 {
			res.Space.VolumesUnused -= max(v.Size, 0)
		}
	}
	return res, ov, nil
}

// engineResources is what Docker itself tells: only containers use things.
func (m *Manager) engineResources(ctx context.Context) (*Resources, error) {
	res := &Resources{Images: []Image{}, Volumes: []Volume{}, Networks: []Network{}}
	out, err := m.Host.Run(ctx, "docker", "system", "df", "-v", "--format", "json")
	if err != nil {
		return res, nil // not installed or not running: nothing to show
	}
	res.Running = true
	var df struct {
		Images []struct {
			ID, Repository, Tag, Size, CreatedAt string
		}
		Containers []struct{ Size string }
		Volumes    []struct {
			Name, Driver, Mountpoint, Size, Labels string
		}
		BuildCache []struct{ Size string }
	}
	if err := json.Unmarshal(out, &df); err != nil {
		return nil, fmt.Errorf("docker system df: %w", err)
	}
	// who uses what: every container, inspected once
	ctrs, err := m.usage(ctx)
	if err != nil {
		return nil, err
	}
	useOf := func(c inspected) Use {
		return Use{Container: strings.TrimPrefix(c.Name, "/"), Stack: c.Config.Labels["com.docker.compose.project"], Service: c.Config.Labels["com.docker.compose.service"], State: c.State.Status}
	}
	seen := map[string]int{}
	for _, d := range df.Images {
		if i, ok := seen[d.ID]; ok { // one entry per tag
			if d.Repository != "<none>" {
				res.Images[i].Tags = append(res.Images[i].Tags, d.Repository+":"+d.Tag)
			}
			continue
		}
		im := Image{ID: d.ID, Tags: []string{}, Size: parseSize(d.Size), Used: []Use{}}
		if d.Repository != "<none>" {
			im.Tags = append(im.Tags, d.Repository+":"+d.Tag)
		}
		im.Created, _ = time.Parse("2006-01-02 15:04:05 -0700 MST", d.CreatedAt)
		for _, c := range ctrs {
			if c.Image == d.ID {
				im.Used = append(im.Used, useOf(c))
			}
		}
		seen[d.ID] = len(res.Images)
		res.Images = append(res.Images, im)
		res.Space.Images += max(im.Size, 0)
		if len(im.Used) == 0 {
			res.Space.ImagesUnused += max(im.Size, 0)
		}
	}
	var where func(string) (string, bool)
	if info, err := m.Host.Run(ctx, "docker", "info", "--format", "{{json .}}"); err == nil {
		var i struct{ DockerRootDir string }
		json.Unmarshal(info, &i) //nolint:errcheck
		where = m.locator(ctx, i.DockerRootDir)
	}
	for _, d := range df.Volumes {
		v := Volume{Name: d.Name, Driver: d.Driver, Mountpoint: d.Mountpoint, Size: parseSize(d.Size), Used: []Use{}, project: labels(d.Labels)["com.docker.compose.project"]}
		if where != nil {
			v.Where, _ = where(d.Mountpoint)
		}
		for _, c := range ctrs {
			for _, mt := range c.Mounts {
				if mt.Type == "volume" && mt.Name == d.Name {
					v.Used = append(v.Used, useOf(c))
				}
			}
		}
		res.Volumes = append(res.Volumes, v)
		res.Space.Volumes += max(v.Size, 0)
		if len(v.Used) == 0 {
			res.Space.VolumesUnused += max(v.Size, 0)
		}
	}
	for _, c := range df.Containers {
		res.Space.Containers += max(parseSize(c.Size), 0)
	}
	for _, b := range df.BuildCache {
		res.Space.BuildCache += max(parseSize(b.Size), 0)
	}
	res.Networks = m.networks(ctx, ctrs, useOf)
	slices.SortFunc(res.Images, func(a, b Image) int { return b.Created.Compare(a.Created) })
	slices.SortFunc(res.Volumes, func(a, b Volume) int { return strings.Compare(a.Name, b.Name) })
	return res, nil
}

func (m *Manager) networks(ctx context.Context, ctrs []inspected, useOf func(inspected) Use) []Network {
	out := []Network{}
	ls, err := m.Host.Run(ctx, "docker", "network", "ls", "--no-trunc", "--format", "json")
	if err != nil {
		return out
	}
	var ids []string
	for _, l := range strings.Split(string(ls), "\n") {
		var n struct{ ID string }
		if json.Unmarshal([]byte(l), &n) == nil && hexID.MatchString(n.ID) {
			ids = append(ids, n.ID)
		}
	}
	if len(ids) == 0 {
		return out
	}
	b, err := m.Host.Run(ctx, "docker", append([]string{"network", "inspect"}, ids...)...)
	if err != nil {
		return out
	}
	var nets []struct {
		ID     string `json:"Id"`
		Name   string `json:"Name"`
		Driver string `json:"Driver"`
		IPAM   struct {
			Config []struct{ Subnet string }
		}
	}
	json.Unmarshal(b, &nets) //nolint:errcheck
	var lan netip.Prefix
	if m.LAN != nil {
		lan, _ = netip.ParsePrefix(m.LAN())
	}
	for _, n := range nets {
		nw := Network{ID: n.ID, Name: n.Name, Driver: n.Driver, Builtin: builtinNet[n.Name], Used: []Use{}}
		for _, c := range n.IPAM.Config {
			if p, err := netip.ParsePrefix(c.Subnet); err == nil && p.Addr().Is4() {
				nw.Subnet = c.Subnet
				if lan.IsValid() && p.Overlaps(lan) {
					nw.Clash = "overlaps your LAN " + lan.String() + ": containers on it can't reach that part of the LAN"
				}
				break
			}
		}
		for _, c := range ctrs {
			for _, cn := range c.NetworkSettings.Networks {
				if cn.NetworkID == n.ID {
					nw.Used = append(nw.Used, useOf(c))
				}
			}
		}
		out = append(out, nw)
	}
	slices.SortFunc(out, func(a, b Network) int {
		if a.Builtin != b.Builtin {
			if a.Builtin {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// ResourceRequest is a removal: image-rm (ID), images-untagged,
// images-unused, volume-rm (Name; Confirm: the name typed), network-rm
// (ID), networks-unused, build-cache.
type ResourceRequest struct {
	Action   string `json:"action"`
	ID       string `json:"id,omitempty"`
	Name     string `json:"name,omitempty"`
	Confirm  string `json:"confirm,omitempty"`
	Revision string `json:"revision,omitempty"`
}

// ResourcePlan is what a removal runs.
type ResourcePlan struct {
	Action   string   `json:"action"`
	Commands []string `json:"commands"`
	Lost     string   `json:"lost"` // what goes, for people
	Notes    []string `json:"notes"`
	Pkr      string   `json:"pkr"`
	Revision string   `json:"revision"`
	cmds     [][]string
}

func imageName(im Image) string {
	if len(im.Tags) > 0 {
		return strings.Join(im.Tags, ", ")
	}
	return "untagged " + strings.TrimPrefix(im.ID, "sha256:")[:12]
}

// volumeIdentity tells a volume from another made later under its name.
func (m *Manager) volumeIdentity(ctx context.Context, name string) (string, error) {
	raw, err := m.Host.Run(ctx, "docker", "volume", "inspect", name)
	if err != nil {
		return "", fmt.Errorf("checking volume identity: %w", err)
	}
	var l []struct{ Name, CreatedAt, Driver, Mountpoint string }
	if json.Unmarshal(raw, &l) != nil || len(l) != 1 || l[0].Name != name || l[0].Driver == "" {
		return "", fmt.Errorf("incomplete inspection of %s", name)
	}
	return fmt.Sprintf("%q", l[0]), nil
}

// PlanResource plans a removal. It changes nothing.
func (m *Manager) PlanResource(ctx context.Context, q ResourceRequest) (*ResourcePlan, error) {
	var res *Resources
	var ov *Overview
	var err error
	if q.Action == "volume-rm" {
		res, ov, err = m.resourcesAndStacks(ctx)
	} else {
		res, err = m.engineResources(ctx)
	}
	if err != nil {
		return nil, err
	}
	if !res.Running {
		return nil, inputErr("Docker isn't running")
	}
	pl := &ResourcePlan{Action: q.Action, Commands: []string{}, Notes: []string{}}
	imagesRm := func(ims []Image, what string) error {
		if len(ims) == 0 {
			return inputErr("no %s images", what)
		}
		cmd := []string{"docker", "image", "rm"}
		var size int64
		var names []string
		for _, im := range ims {
			cmd = append(cmd, im.ID)
			size += max(im.Size, 0)
			names = append(names, imageName(im))
		}
		pl.cmds = append(pl.cmds, cmd)
		pl.Lost = fmt.Sprintf("%d %s, %s: %s", len(ims), map[bool]string{true: "image", false: "images"}[len(ims) == 1], humanSize(size), strings.Join(names, "; "))
		pl.Notes = append(pl.Notes, "Nothing uses them. A stack that needs one again pulls it at its next start.")
		return nil
	}
	var identity string
	switch q.Action {
	case "image-rm":
		// the full ID, or a unique prefix of at least 12 (as docker shows it)
		want := strings.TrimPrefix(q.ID, "sha256:")
		i, n := -1, 0
		for j, im := range res.Images {
			if id := strings.TrimPrefix(im.ID, "sha256:"); id == want || (len(want) >= 12 && strings.HasPrefix(id, want)) {
				i, n = j, n+1
			}
		}
		if n > 1 {
			return nil, inputErr("%q matches %d images: give more of the ID", q.ID, n)
		}
		if i < 0 {
			return nil, inputErr("there is no image %q", q.ID)
		}
		if u := res.Images[i].Used; len(u) > 0 {
			return nil, inputErr("%s is used by %s: it stays while a container uses it", imageName(res.Images[i]), u[0].Container)
		}
		if err := imagesRm(res.Images[i:i+1], ""); err != nil {
			return nil, err
		}
		if n := m.keptImages()[res.Images[i].ID]; n != "" {
			pl.Notes = append(pl.Notes, "It's a previous image of "+n+": without it, "+n+" can't go back to before its last update.")
		}
		pl.Pkr = "pkr docker image rm " + strings.TrimPrefix(res.Images[i].ID, "sha256:")[:12]
	case "images-untagged", "images-unused":
		var ims []Image
		kept, stays := m.keptImages(), []string{}
		for _, im := range res.Images {
			if n := kept[im.ID]; n != "" && len(im.Used) == 0 {
				if !slices.Contains(stays, n) {
					stays = append(stays, n)
				}
				continue
			}
			if len(im.Used) == 0 && (q.Action == "images-unused" || len(im.Tags) == 0) {
				ims = append(ims, im)
			}
		}
		if err := imagesRm(ims, map[bool]string{true: "untagged", false: "unused"}[q.Action == "images-untagged"]); err != nil {
			if len(ims) == 0 && len(stays) > 0 {
				return nil, inputErr("nothing to remove: the images left are the previous ones of %s, kept so you can go back to them", strings.Join(stays, ", "))
			}
			return nil, err
		}
		if len(stays) > 0 {
			slices.Sort(stays)
			pl.Notes = append(pl.Notes, "The previous images of "+strings.Join(stays, ", ")+" stay, so you can go back to them. They go at the next update that comes up.")
		}
		pl.Pkr = "pkr docker image prune" + map[bool]string{true: " --all", false: ""}[q.Action == "images-unused"]
	case "volume-rm":
		i := slices.IndexFunc(res.Volumes, func(v Volume) bool { return v.Name == q.Name })
		if i < 0 {
			return nil, inputErr("there is no volume %q", q.Name)
		}
		v := res.Volumes[i]
		if len(v.Used) > 0 {
			if u := v.Used[0]; u.Container == "" {
				return nil, inputErr("the stack %s uses %s: it has no container on it now, but its compose file names it, so it needs it at its next start. Delete the stack with its volumes, or take the volume out of its compose file first", u.Stack, v.Name)
			}
			return nil, inputErr("%s is used by %s: it stays while a container uses it (a stopped one too)", v.Name, v.Used[0].Container)
		}
		// a file that can't be read may name it. With containers, those tell
		// what the stack uses; without, nothing does.
		for _, s := range ov.Stacks {
			if s.refsError == "" {
				continue
			}
			if len(s.Containers) == 0 {
				return nil, inputErr("%s has no containers and its compose file can't be read, so Packrat can't tell whether it uses %s: fix it first (%s)", s.Name, v.Name, s.refsError)
			}
			pl.Notes = append(pl.Notes, s.Name+"'s compose file can't be read: Packrat only knows the volumes its containers use, and "+v.Name+" isn't one.")
		}
		id, err := m.volumeIdentity(ctx, v.Name)
		if err != nil {
			return nil, err
		}
		identity = fmt.Sprintf("%s/%d", id, v.Size)
		pl.cmds = append(pl.cmds, []string{"docker", "volume", "rm", v.Name})
		size := "its data"
		if v.Size >= 0 {
			size = "its " + humanSize(v.Size) + " of data"
		}
		pl.Lost = "The volume " + v.Name + " and " + size + ", for good. No container or stack uses it."
		pl.Pkr = "pkr docker volume rm " + v.Name
	case "network-rm", "networks-unused":
		var ids, names []string
		for _, n := range res.Networks {
			if n.Builtin || len(n.Used) > 0 || (q.Action == "network-rm" && n.ID != q.ID && n.Name != q.ID) {
				continue
			}
			ids, names = append(ids, n.ID), append(names, n.Name)
		}
		if len(ids) == 0 {
			if q.Action == "network-rm" {
				return nil, inputErr("%q isn't a network Packrat can remove: Docker's own stay, and one a container uses stays too", q.ID)
			}
			return nil, inputErr("no unused networks")
		}
		pl.cmds = append(pl.cmds, append([]string{"docker", "network", "rm"}, ids...))
		pl.Lost = "The networks " + strings.Join(names, ", ") + ". A stack's network comes back when the stack starts."
		pl.Pkr = "pkr docker network prune"
		if q.Action == "network-rm" {
			pl.Pkr = "pkr docker network rm " + names[0]
		}
	case "build-cache":
		pl.cmds = append(pl.cmds, []string{"docker", "builder", "prune", "-f"})
		pl.Lost = "The build cache, " + humanSize(res.Space.BuildCache) + ": images you build are built from scratch next time."
		pl.Pkr = "pkr docker builder prune"
	default:
		return nil, inputErr("action: image-rm, images-untagged, images-unused, volume-rm, network-rm, networks-unused or build-cache")
	}
	for _, c := range pl.cmds {
		pl.Commands = append(pl.Commands, strings.Join(c, " "))
	}
	sum := sha256.Sum256([]byte(q.Action + identity + "\n" + strings.Join(pl.Commands, "\n")))
	pl.Revision = hex.EncodeToString(sum[:8])
	return pl, nil
}

// ApplyResource runs a reviewed removal.
func (m *Manager) ApplyResource(ctx context.Context, q ResourceRequest) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	pl, err := m.PlanResource(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" || q.Revision != pl.Revision {
		return nil, ErrStale
	}
	if q.Action == "volume-rm" && q.Confirm != q.Name {
		return nil, inputErr("type the volume's name, %s, to remove it", q.Name)
	}
	var log []string
	for _, c := range pl.cmds {
		out, err := m.Host.Run(context.WithoutCancel(ctx), c[0], c[1:]...)
		log = append(log, "$ "+strings.Join(c, " "))
		if s := strings.TrimSpace(string(out)); s != "" {
			log = append(log, s)
		}
		if err != nil {
			return log, err
		}
	}
	return log, nil
}

func humanSize(n int64) string {
	f, u := float64(n), []string{"B", "KiB", "MiB", "GiB", "TiB"}
	i := 0
	for f >= 1024 && i < len(u)-1 {
		f /= 1024
		i++
	}
	if i == 0 || f >= 100 {
		return fmt.Sprintf("%.0f %s", f, u[i])
	}
	return fmt.Sprintf("%.1f %s", f, u[i])
}

// Execer starts a shell in a container (sys.Host does).
type Execer interface {
	DockerExec(ctx context.Context, container, shell string, cols, rows int) (*sys.Exec, error)
}

// Shell starts shell in a running container, for the terminal in the
// browser.
func (m *Manager) Shell(ctx context.Context, container, shell string, cols, rows int) (*sys.Exec, error) {
	out, err := m.Host.Run(ctx, "docker", "ps", "-a", "--no-trunc", "--format", "json")
	if err != nil {
		return nil, fmt.Errorf("listing containers: %w", err)
	}
	found := false
	for _, l := range strings.Split(string(out), "\n") {
		var c struct{ Names, State string }
		if json.Unmarshal([]byte(l), &c) == nil && c.Names == container {
			if c.State != "running" {
				return nil, inputErr("%s isn't running: start its stack first", container)
			}
			found = true
		}
	}
	if !found {
		return nil, inputErr("there is no container %q", container)
	}
	if !sys.ExecShells[shell] {
		return nil, inputErr("the shell is /bin/bash or /bin/sh")
	}
	x, ok := m.Host.(Execer)
	if !ok {
		return nil, inputErr("this host can't open a shell")
	}
	return x.DockerExec(ctx, container, shell, cols, rows)
}
