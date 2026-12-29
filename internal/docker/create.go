package docker

// New stack (owner 2026-12-06, #128; design DockerNewStack.dc.html): a
// Compose project in a new folder on a pool, optionally in its own new ZFS
// dataset or Btrfs subvolume, from a compose file or a Docker manager
// template (Dockge, Dockhand). The file is checked with docker compose
// config (on stdin: the plan writes nothing), every mount is placed on its
// pool, and applying writes the files, records the stack as managed,
// starts it and, if asked, opens its port. Pools only.

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/datasets"
	"packrat/internal/files"
	"packrat/internal/firewall"
	"packrat/internal/inventory"
	"packrat/internal/sys"
)

// Template is a Docker manager New stack can deploy.
type Template struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	Text  string `json:"text"`
	Image string `json:"image"`
	Port  int    `json:"port"`
	// StacksDir: it keeps its own stacks in a folder (Dockge).
	StacksDir bool `json:"stacks_dir"`
}

// Templates: images and ports as their projects document them (checked
// 2026-12-06: Dockge README, Dockhand deployment docs).
var Templates = []Template{
	{Key: "dockge", Title: "Dockge", Text: "A web UI to write and run Compose stacks. Packrat still shows them.", Image: "louislam/dockge:1", Port: 5001, StacksDir: true},
	{Key: "dockhand", Title: "Dockhand", Text: "A web UI for containers, stacks, images and logs. Packrat still shows them.", Image: "fnsys/dockhand:latest", Port: 3000},
}

func template(key string) (Template, bool) {
	i := slices.IndexFunc(Templates, func(t Template) bool { return t.Key == key })
	if i < 0 {
		return Template{}, false
	}
	return Templates[i], true
}

// TemplateCompose is a template's compose.yaml for a port (and Dockge's
// stacks folder, whose path must be the same inside the container).
func TemplateCompose(key string, port int, stacksDir string) (string, error) {
	t, ok := template(key)
	if !ok {
		return "", inputErr("unknown template %q (dockge, dockhand)", key)
	}
	if port == 0 {
		port = t.Port
	}
	var b strings.Builder
	fmt.Fprintf(&b, "services:\n  %s:\n    image: %s\n    restart: unless-stopped\n    ports:\n      - \"%d:%d\"\n", t.Key, t.Image, port, t.Port)
	if t.StacksDir {
		fmt.Fprintf(&b, "    environment:\n      - DOCKGE_STACKS_DIR=%s\n", stacksDir)
	}
	b.WriteString("    volumes:\n      - /var/run/docker.sock:/var/run/docker.sock\n      - ./data:/app/data\n")
	if t.StacksDir {
		fmt.Fprintf(&b, "      - %s:%s\n", stacksDir, stacksDir)
	}
	return b.String(), nil
}

// CheckService is a service as New stack's check shows it.
type CheckService struct {
	Name  string   `json:"name"`
	Image string   `json:"image"`
	Ports []string `json:"ports"`
}

// Check is what docker compose config made of the file.
type Check struct {
	Services []CheckService `json:"services"`
	Mounts   []Mount        `json:"mounts"`
	Devices  []Device       `json:"devices"`
}

// onPool: dir is inside a running pool (its mount point or a ZFS
// dataset's).
func onPool(inv *inventory.Inventory, dir string) (inventory.Pool, bool) {
	p, _, ok := inv.PoolAt(dir)
	return p, ok
}

// notMounted is the dataset whose folder dir is in, when it isn't mounted
// there: its empty folder is part of the dataset above. The kernel says,
// not the inventory, which can be some seconds old.
func (m *Manager) notMounted(p inventory.Pool, dir string) (string, error) {
	at, name := "", ""
	for _, d := range p.Datasets {
		if strings.HasPrefix(d.Mountpoint, "/") && under(dir, path.Clean(d.Mountpoint)) && len(d.Mountpoint) > len(at) {
			at, name = path.Clean(d.Mountpoint), d.Name
		}
	}
	if at == "" {
		return "", nil
	}
	mt, err := m.mountsUnder(at)
	if err != nil {
		return "", fmt.Errorf("reading what is mounted at %s: %w", at, err)
	}
	if slices.Contains(mt, at) {
		return "", nil
	}
	return name, nil
}

// onDisk: dir is on a disk mounted on its own (owner, 2026-12-22): fine
// for a stack, unless the disk is exFAT or FAT (apps set their files'
// owners) or mounted read-only. warn is what to know about it: nothing
// protects the data, and what happens when Docker starts without the disk.
func (m *Manager) onDisk(ctx context.Context, inv *inventory.Inventory, dir string) (d files.Place, warn []string, err error) {
	d, ok := files.DiskAt(inv, dir)
	switch {
	case !ok:
		return d, nil, inputErr("%s isn't on a pool or a single disk", dir)
	case d.Engine == "exfat" || d.Engine == "vfat":
		return d, nil, inputErr("%s is on an exFAT or FAT disk, which keeps no owners or permissions: apps need both", dir)
	}
	if out, err := m.Host.Run(ctx, "findmnt", "-n", "-o", "OPTIONS", "-T", d.Root); err == nil && slices.Contains(strings.Split(strings.TrimSpace(string(out)), ","), "ro") {
		return d, nil, inputErr("%s is mounted read-only: mount it read-write first", d.Root)
	}
	warn = append(warn, d.Root+" is a single disk, with no redundancy: if it fails, what the stack keeps there is lost. Back it up.")
	missing := " Without the disk, Docker makes empty folders at " + d.Root + " on the system disk, and the apps start from scratch there."
	fstab, err := m.Host.ReadFile("/etc/fstab")
	if err != nil {
		return d, append(warn, "Keep the disk connected."+missing), nil
	}
	for _, l := range strings.Split(string(fstab), "\n") {
		f := strings.Fields(l)
		if len(f) < 4 || strings.HasPrefix(f[0], "#") || f[1] != d.Root {
			continue
		}
		if slices.Contains(strings.Split(f[3], ","), "nofail") && !strings.Contains(f[3], sys.BeforeDocker) {
			return d, append(warn, "At boot, Docker may start before "+d.Root+" is mounted."+missing+" To make Docker wait for it, add "+sys.BeforeDocker+" to the options of its line in /etc/fstab (disks mounted from now on have it)."), nil
		}
		return d, append(warn, "Keep the disk connected."+missing), nil
	}
	return d, append(warn, d.Root+" isn't in /etc/fstab, so it isn't mounted again after a restart."+missing), nil
}

// stackOp is one step of a create: a command, or a file to write.
type stackOp struct {
	before []byte // previous contents for an edit
	cmd    []string
	file   string
	data   string
	shown  string
	record bool // save stacks.toml here
	fresh  bool // the file isn't there yet, and is never written over
}

// destination checks the folder a stack is made in or moved to (Dir, in
// NewDataset or NewSubvolume when given) and adds the steps that make it.
// newRoot is the new dataset's or subvolume's folder, or "".
func (m *Manager) destination(ctx context.Context, q Request, name string, pl *Plan) (inv *inventory.Inventory, newRoot, dir string, err error) {
	if m.Inventory == nil {
		return nil, "", "", inputErr("the pools can't be read")
	}
	inv, err = m.Inventory(ctx)
	if err != nil {
		return nil, "", "", err
	}
	dir = filepath.Clean(q.Dir)
	if !strings.HasPrefix(q.Dir, "/") {
		return nil, "", "", inputErr("give the stack's folder as a full path on a pool or a single disk, like /tank/apps/%s", name)
	}
	// a new dataset or subvolume for the stack
	switch {
	case q.NewDataset != "" && q.NewSubvolume != "":
		return nil, "", "", inputErr("a new dataset or a new subvolume, not both")
	case q.NewDataset != "":
		ds := q.NewDataset
		if !sys.ChildDataset(ds) {
			return nil, "", "", inputErr("%q: name the new dataset inside a pool, like tank/apps/%s", ds, name)
		}
		pool, parent := strings.SplitN(ds, "/", 2)[0], ds[:strings.LastIndex(ds, "/")]
		var pm string
		for _, p := range inv.Pools {
			if p.Engine != "zfs" || p.Name != pool || !p.Imported {
				continue
			}
			for _, d := range p.Datasets {
				if d.Name == ds {
					return nil, "", "", inputErr("%s exists already: pick it as an existing dataset, or another name", ds)
				}
				if d.Name == parent {
					pm = d.Mountpoint
				}
			}
			if parent == pool && pm == "" {
				pm = p.Mountpoint
			}
		}
		if !strings.HasPrefix(pm, "/") {
			return nil, "", "", inputErr("%s isn't a mounted dataset of a running ZFS pool", parent)
		}
		newRoot = path.Join(pm, ds[strings.LastIndex(ds, "/")+1:])
		args, err := datasets.CreateArgs(ds, "db")
		if err != nil {
			return nil, "", "", err
		}
		pl.sops = append(pl.sops, stackOp{cmd: args, shown: strings.Join(args, " ") + "   (a new dataset for the stack, tuned for apps)"})
	case q.NewSubvolume != "":
		pool, rel, _ := strings.Cut(q.NewSubvolume, "/")
		var mp string
		for _, p := range inv.Pools {
			if p.Btrfs() && p.Name == pool && p.Imported {
				mp = p.Mountpoint
			}
		}
		if !sys.MountDir(mp) || rel == "" || strings.Contains(rel, "..") || strings.HasPrefix(rel, ".") {
			return nil, "", "", inputErr("%q: name the new subvolume as <pool>/<path> on a Btrfs pool mounted under /mnt, /srv or /media", q.NewSubvolume)
		}
		newRoot = path.Join(mp, rel)
		if _, err := m.Host.ModTime(newRoot); err == nil {
			return nil, "", "", inputErr("%s exists already", newRoot)
		}
		if _, err := m.Host.ModTime(path.Dir(newRoot)); err != nil {
			return nil, "", "", inputErr("%s doesn't exist: create it first", path.Dir(newRoot))
		}
		cmd := []string{"btrfs", "subvolume", "create", newRoot}
		pl.sops = append(pl.sops, stackOp{cmd: cmd, shown: strings.Join(cmd, " ") + "   (a new subvolume for the stack)"})
	}
	if newRoot != "" {
		if dir != newRoot && !strings.HasPrefix(dir, newRoot+"/") {
			return nil, "", "", inputErr("the folder must be in the new %s (%s)", map[bool]string{true: "dataset", false: "subvolume"}[q.NewDataset != ""], newRoot)
		}
	} else {
		p, ok := onPool(inv, dir)
		if ok {
			ds, err := m.notMounted(p, dir)
			if err != nil {
				return nil, "", "", err
			}
			if ds != "" {
				return nil, "", "", inputErr("the dataset %s isn't mounted, so files in %s would land in the dataset above it: unlock or mount it first", ds, dir)
			}
		}
		if !ok {
			d, warn, err := m.onDisk(ctx, inv, dir)
			if err != nil {
				return nil, "", "", err
			}
			p.Mountpoint = d.Root
			pl.Warnings = append(pl.Warnings, warn...)
		}
		if dir == filepath.Clean(p.Mountpoint) {
			return nil, "", "", inputErr("pick a folder for the stack inside %s, not the top of it", p.Mountpoint)
		}
		if _, err := m.Host.ModTime(dir); err == nil {
			if ls, _ := m.Host.Glob(dir + "/*"); len(ls) > 0 {
				return nil, "", "", inputErr("%s isn't empty: pick a new or empty folder, such as %s", dir, path.Join(dir, name))
			}
		}
	}
	if !sys.ShareDir(dir) {
		return nil, "", "", inputErr("%s can't hold a stack", dir)
	}
	if err := m.folderFree(q.self, dir, cmp.Or(newRoot, dir)); err != nil {
		return nil, "", "", err
	}
	if shares, err := m.Store.Shares(); err == nil {
		for _, s := range shares.Shares {
			if path.Clean(s.Path) != dir {
				continue
			}
			w := "The share " + s.Name + " is this folder: whoever can open it sees the stack's files, which can hold passwords"
			if q.Action == "move" { // the last copy removes what isn't the stack's
				w += ", and anything saved there during the move is deleted"
			}
			pl.Warnings = append(pl.Warnings, w+". Give the stack a folder or dataset of its own instead.")
		}
	}
	if dir != newRoot {
		pl.sops = append(pl.sops, stackOp{cmd: []string{"mkdir", "-p", dir}})
	}
	return inv, newRoot, dir, nil
}

// destinationAgain checks the folder of a stack that didn't start, for
// another try: still on a pool or a single disk, and free.
func (m *Manager) destinationAgain(ctx context.Context, q Request, dir string, pl *Plan) (*inventory.Inventory, error) {
	if m.Inventory == nil {
		return nil, inputErr("the pools can't be read")
	}
	inv, err := m.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	if _, ok := onPool(inv, dir); !ok {
		_, warn, err := m.onDisk(ctx, inv, dir)
		if err != nil {
			return nil, err
		}
		pl.Warnings = append(pl.Warnings, warn...)
	}
	return inv, m.folderFree(q.self, dir)
}

// unstarted is a stack New stack made that didn't start: create again, with
// the same name and folder, writes its files anew and starts it. Only while
// its files are as Packrat wrote them, and until anything else is done with
// it; kept in memory, so after a restart it's edited and started like any other.
type unstarted struct{ dir, compose, env string }

// retry is the unstarted stack a create tries again.
func (m *Manager) retry(q Request) (*unstarted, error) {
	v, ok := m.unstarted.Load(q.Name)
	if !ok {
		return nil, inputErr("Packrat already manages a stack called %s", q.Name)
	}
	u := v.(unstarted)
	if filepath.Clean(q.Dir) != u.dir {
		return nil, inputErr("%s was created in %s but didn't start: keep that folder to try again, or delete %s from the Docker page first", q.Name, u.dir, q.Name)
	}
	compose, err := m.Host.ReadFile(path.Join(u.dir, "compose.yaml"))
	if err != nil {
		return nil, fmt.Errorf("reading %s's compose.yaml: %w", q.Name, err)
	}
	env, err := m.Host.ReadFile(path.Join(u.dir, ".env"))
	if err != nil && !sys.IsNotExist(err) {
		return nil, fmt.Errorf("reading %s's .env: %w", q.Name, err)
	}
	if string(compose) != u.compose || string(env) != u.env {
		return nil, inputErr("%s's files in %s changed since Packrat wrote them: edit and start it from the Docker page", q.Name, u.dir)
	}
	return &u, nil
}

// checkMu: one check with a .env at a time (they share sys.StackCheckEnv).
var checkMu sync.Mutex

func (m *Manager) planCreate(ctx context.Context, q Request, pl *Plan, rec config.Stacks) error {
	name := q.Name
	if !sys.ComposeProject(name) {
		return inputErr("%q isn't a stack name: lowercase letters, digits, - and _, starting with a letter or digit", name)
	}
	var again *unstarted
	if slices.ContainsFunc(rec.Stacks, func(s config.Stack) bool { return s.Name == name }) {
		var err error
		if again, err = m.retry(q); err != nil {
			return err
		}
	} else if found, err := m.stacks(ctx); err == nil && slices.ContainsFunc(found, func(s Stack) bool { return s.Name == name }) {
		return inputErr("a Compose project called %s exists already: pick another name", name)
	}
	var inv *inventory.Inventory
	var newRoot, dir string
	var err error
	if again != nil {
		// its folder (and dataset or subvolume) is there from the first try
		dir = again.dir
		inv, err = m.destinationAgain(ctx, q, dir, pl)
	} else {
		inv, newRoot, dir, err = m.destination(ctx, q, name, pl)
	}
	if err != nil {
		return err
	}
	// the compose file: given, or from a template
	compose := q.Compose
	var tpl Template
	if q.Template != "" {
		var ok bool
		if tpl, ok = template(q.Template); !ok {
			return inputErr("unknown template %q (dockge, dockhand)", q.Template)
		}
		if q.Port != 0 && (q.Port < 1024 || q.Port > 65535) {
			return inputErr("the port: 1024 to 65535")
		}
		if tpl.StacksDir {
			sd := filepath.Clean(q.StacksDir)
			if !strings.HasPrefix(q.StacksDir, "/") {
				return inputErr("%s's stacks folder must be on a pool or a single disk, like /tank/apps/stacks", tpl.Title)
			}
			if _, ok := onPool(inv, sd); !ok {
				_, warn, err := m.onDisk(ctx, inv, sd)
				if err != nil {
					return fmt.Errorf("%w (%s's stacks folder)", err, tpl.Title)
				}
				for _, w := range warn {
					if !slices.Contains(pl.Warnings, w) {
						pl.Warnings = append(pl.Warnings, w)
					}
				}
			}
			pl.sops = append(pl.sops, stackOp{cmd: []string{"mkdir", "-p", sd}, shown: "mkdir -p " + sd + "   (where " + tpl.Title + " keeps its stacks)"})
			q.StacksDir = sd
		}
		if strings.TrimSpace(compose) == "" {
			if compose, err = TemplateCompose(q.Template, q.Port, q.StacksDir); err != nil {
				return err
			}
		}
	}
	if strings.TrimSpace(compose) == "" || len(compose) > 256<<10 {
		return inputErr("give the compose file (up to 256 KB)")
	}
	if err := envOK(q.Env); err != nil {
		return err
	}
	// the check: docker compose config, the file on stdin, and the .env
	// given (#134), so it resolves the same variables the stack will
	checkArgs := []string{"compose", "-p", name, "--project-directory", dir}
	if strings.TrimSpace(q.Env) != "" {
		checkMu.Lock()
		defer checkMu.Unlock()
		w, ok := m.Host.(sys.Writer)
		if !ok {
			return errors.New("this host can't stage the .env for the check")
		}
		werr := w.WriteFile(sys.StackCheckEnv, []byte(strings.TrimRight(q.Env, "\n")+"\n"))
		var na *sys.ErrNotAllowed
		switch {
		case werr == nil:
			defer w.WriteFile(sys.StackCheckEnv, nil) // the values don't stay behind
			checkArgs = append(checkArgs, "--env-file", sys.StackCheckEnv)
		case errors.As(werr, &na) && strings.Contains(na.Cmd, "read-only mode"):
			// a preview only: read-only mode never applies it
			pl.Notes = append(pl.Notes, "The check ran without the .env values (Packrat can't write them for the check in read-only mode): variables they set show as their defaults here.")
		default:
			// managing mode: never review one thing and start another (#143)
			return fmt.Errorf("staging the .env for the check (%s): %w", sys.StackCheckEnv, werr)
		}
	}
	out, err := m.Host.RunInput(ctx, []byte(compose), "docker", append(checkArgs, "-f", "-", "config", "--format", "json")...)
	if err != nil {
		msg := strings.TrimSpace(err.Error())
		if ee, ok := err.(*sys.ExitError); ok && strings.TrimSpace(ee.Stderr) != "" {
			msg = strings.TrimSpace(ee.Stderr)
		}
		return inputErr("the compose file doesn't check out (docker compose config): %s", msg)
	}
	var cfg composeConfig
	if err := json.Unmarshal(out, &cfg); err != nil {
		return inputErr("reading docker compose config: %v", err)
	}
	where := m.locator(ctx, "")
	st := &Stack{Name: name}
	placeConfig(&cfg, st, func(p string) (string, bool) {
		if newRoot != "" && (p == newRoot || strings.HasPrefix(p, newRoot+"/")) {
			if q.NewDataset != "" {
				return q.NewDataset + " · ZFS dataset (new)", false
			}
			return q.NewSubvolume + " · Btrfs subvolume (new)", false
		}
		if p == "/var/run/docker.sock" || p == "/run/docker.sock" {
			return "Docker socket: root on this NAS", false
		}
		if where == nil {
			return "", false
		}
		return where(p)
	})
	pl.Check = &Check{Mounts: st.Mounts, Devices: st.Devices, Services: []CheckService{}}
	names := make([]string, 0, len(cfg.Services))
	for n := range cfg.Services {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		sv := cfg.Services[n]
		cs := CheckService{Name: n, Image: sv.Image, Ports: []string{}}
		for _, pt := range sv.Ports {
			if pt.Published != "" {
				cs.Ports = append(cs.Ports, pt.Published+"→"+strconv.Itoa(pt.Target))
			}
		}
		pl.Check.Services = append(pl.Check.Services, cs)
	}
	pl.Warnings = append(pl.Warnings, st.Warnings...)
	if slices.ContainsFunc(st.Mounts, func(mt Mount) bool { return mt.Host == "/var/run/docker.sock" || mt.Host == "/run/docker.sock" }) {
		pl.Warnings = append(pl.Warnings, "It gets Docker's socket, which is root on this NAS. "+map[bool]string{true: tpl.Title + " has its own login, without Packrat's two-factor: pick a strong password on its first page, and keep its port off the internet.", false: "Only give it to software you trust."}[tpl.Title != ""])
	}
	// the files, the record, then start it
	file := path.Join(dir, "compose.yaml")
	env, envFile := "", path.Join(dir, ".env")
	if strings.TrimSpace(q.Env) != "" {
		env = strings.TrimRight(q.Env, "\n") + "\n"
	}
	state := "new"
	if again != nil {
		state = "replaces the first try's"
		pl.Notes = append(pl.Notes, name+" was created but didn't start. This writes its files again in "+dir+" and starts it.")
	}
	// (before: what the first try wrote, never saved over if it changed)
	op := stackOp{file: file, data: compose, shown: "~ " + file + "   (" + state + ", as reviewed)"}
	if again != nil {
		op.before = []byte(again.compose)
	}
	pl.sops = append(pl.sops, op)
	if env != "" || again != nil && again.env != "" {
		op := stackOp{file: envFile, data: env, shown: "~ " + envFile + "   (" + state + ", root only)"}
		if again != nil && again.env != "" {
			op.before = []byte(again.env)
		}
		pl.sops = append(pl.sops, op)
	}
	pl.made = &unstarted{dir: dir, compose: compose, env: env}
	// a second try's record takes the first one's place
	rec.Stacks = append(slices.DeleteFunc(slices.Clone(rec.Stacks), func(s config.Stack) bool { return s.Name == name }), config.Stack{Name: name, Dir: dir, Files: []string{file}, Adopted: m.now().UTC().Format(time.RFC3339)})
	s := Stack{Name: name, Files: []string{file}}
	// recorded before it starts: if the start fails, it's managed and can be started again
	pl.sops = append(pl.sops, stackOp{record: true}, stackOp{cmd: append([]string{"docker"}, s.args("up", "-d")...)})
	// the port, in firewalld when it runs
	port := 0
	if q.OpenPort {
		port = q.Port
		if port == 0 && tpl.Port != 0 {
			port = tpl.Port
		}
		if port < 1024 || port > 65535 {
			return inputErr("which port to open? 1024 to 65535")
		}
		fw, err := firewall.Read(ctx, m.Host, m.Platform, m.Store, nil)
		if err == nil && fw.Running && sys.FirewallZoneArg("--zone="+fw.Zone) {
			p := strconv.Itoa(port) + "/tcp"
			for _, perm := range []bool{false, true} {
				c := []string{"firewall-cmd"}
				if perm {
					c = append(c, "--permanent")
				}
				c = append(c, "--zone="+fw.Zone, "--add-port="+p)
				pl.sops = append(pl.sops, stackOp{cmd: c})
			}
			i := len(rec.Stacks) - 1
			rec.Stacks[i].Ports = []string{p + "@" + fw.Zone}
			pl.Notes = append(pl.Notes, fmt.Sprintf("Firewall: opens %d/tcp in the %s zone, for %s.", port, fw.Zone, name))
		} else if err == nil && fw.Backend == "ufw" {
			// Docker writes its own rules ahead of ufw's (Q18, amended
			// 2026-12-07): a ufw rule would change nothing
			pl.Notes = append(pl.Notes, fmt.Sprintf("Firewall: ufw is active, but Docker publishes container ports past ufw's rules, so %d/tcp is reachable already and Packrat adds no ufw rule.", port))
		} else {
			pl.Notes = append(pl.Notes, "No firewall is running, so there's no port to open: the port is reachable already.")
		}
	}
	pl.record = &rec
	pl.Notes = append(pl.Notes, "Packrat manages it from the start: start, stop, restart and update it from the Docker page. Its files stay in "+dir+".")
	pl.Pkr = "pkr stack create " + name
	if q.Template != "" {
		pl.Pkr += " --template " + q.Template
	}
	if q.NewDataset != "" {
		pl.Pkr += " --new-dataset " + q.NewDataset
	}
	if q.NewSubvolume != "" {
		pl.Pkr += " --new-subvolume " + q.NewSubvolume
	}
	pl.Pkr += " --dir " + dir
	if q.Template == "" {
		pl.Pkr += " --file compose.yaml"
	} else {
		if q.Port != 0 {
			pl.Pkr += " --port " + strconv.Itoa(q.Port)
		}
		if tpl.StacksDir {
			pl.Pkr += " --stacks-dir " + q.StacksDir
		}
	}
	if q.OpenPort {
		pl.Pkr += " --open-port"
	}
	for _, o := range pl.sops {
		switch {
		case o.record:
			pl.Commands = append(pl.Commands, "~ /etc/packrat/stacks.toml   (+ "+name+", managed by Packrat)")
		case o.shown != "":
			pl.Commands = append(pl.Commands, o.shown)
		default:
			pl.Commands = append(pl.Commands, strings.Join(o.cmd, " "))
		}
	}
	// the reviewed files are part of the revision
	h := sha256.Sum256([]byte(compose + "\x00" + q.Env))
	pl.content = hex.EncodeToString(h[:])
	return nil
}

// envOK checks a .env: KEY=VALUE lines, comments and blank lines.
func envOK(env string) error {
	if len(env) > 64<<10 {
		return inputErr(".env: up to 64 KB")
	}
	sc := bufio.NewScanner(strings.NewReader(env))
	for n := 1; sc.Scan(); n++ {
		l := strings.TrimSpace(sc.Text())
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		k, _, ok := strings.Cut(l, "=")
		if !ok || k == "" || strings.ContainsAny(k, " \t") {
			return inputErr(".env line %d: KEY=VALUE", n)
		}
	}
	return nil
}
