package apps

import (
	"context"
	ctls "crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"packrat/internal/config"
	"packrat/internal/docker"
)

var png1 = append(append([]byte{}, pngMagic...), []byte("rest of a png")...)

// fixture: a NAS with Docker (three containers), an icon server that has
// jellyfin, immich and home-assistant, and no real network.
func fixture(t *testing.T) (*Manager, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/png/jellyfin.png", "/png/immich.png", "/png/home-assistant.png":
			w.Write(png1)
		default:
			http.Error(w, "nope", http.StatusForbidden) // as jsDelivr does
		}
	}))
	t.Cleanup(srv.Close)
	ov := &docker.Overview{Installed: true, Running: true, Stacks: []docker.Stack{
		{Name: "media", Containers: []docker.Container{
			{Name: "jellyfin", Service: "jellyfin", Image: "jellyfin/jellyfin:10.10", State: "running",
				Ports: "8096→8096/tcp, 8920→8920/tcp, 7359→7359/udp", Web: []docker.Web{{Port: 8096, Scheme: "http"}, {Port: 8920, Scheme: "http"}}},
			{Name: "mosquitto", Service: "mqtt", Image: "eclipse-mosquitto:2", State: "running",
				Ports: "1883→1883/tcp", Web: []docker.Web{{Port: 1883, Scheme: "http"}}},
		}},
		{Name: "photos", Containers: []docker.Container{
			{Name: "immich_server", Service: "immich-server", Image: "ghcr.io/immich-app/immich-server:v1.122", State: "running",
				Ports: "2283→2283/tcp", Web: []docker.Web{{Port: 2283, Scheme: "http"}},
				Homepage: map[string]string{"name": "Photos", "group": "Family"}},
			{Name: "redis", Service: "redis", Image: "redis:7-alpine", State: "exited"},
		}},
	}}
	m := &Manager{
		Store:    &config.Store{Dir: t.TempDir()},
		Docker:   func(context.Context) (*docker.Overview, error) { return ov, nil },
		IconDir:  t.TempDir(),
		IconBase: srv.URL,
		Probe: func(_ context.Context, port int) string {
			switch port {
			case 8096, 2283:
				return "http"
			case 8920:
				return "https"
			}
			return ""
		},
	}
	return m, &hits
}

func TestIconSlugs(t *testing.T) {
	for _, c := range []struct {
		image, service, hp string
		want               []string
	}{
		{"jellyfin/jellyfin:10.10", "jellyfin", "", []string{"jellyfin"}},
		{"ghcr.io/immich-app/immich-server:v1.122", "immich-server", "", []string{"immich-server", "immich", "immich-app"}},
		{"lscr.io/linuxserver/sonarr:latest", "sonarr", "", []string{"sonarr"}},
		{"redis:7-alpine", "cache", "", []string{"redis", "cache"}},
		{"paperless-ngx/paperless-ngx@sha256:abc", "", "", []string{"paperless-ngx", "paperless"}},
		{"foo/bar", "", "Jellyfin.PNG", []string{"jellyfin", "bar"}},
		{"foo/bar", "", "https://x/y.png", []string{"bar"}},  // a URL label isn't followed
		{"traefik/whoami", "whoami", "", []string{"whoami"}}, // not Traefik's icon
		{"louislam/uptime-kuma:1", "", "", []string{"uptime-kuma", "uptime"}},
	} {
		if got := iconSlugs(c.image, c.service, c.hp); !slices.Equal(got, c.want) {
			t.Errorf("iconSlugs(%q, %q, %q) = %q, want %q", c.image, c.service, c.hp, got, c.want)
		}
	}
}

func TestAddDockerApp(t *testing.T) {
	m, _ := fixture(t)
	ctx := context.Background()
	res, err := m.Add(ctx, AddRequest{Container: "jellyfin"})
	if err != nil {
		t.Fatal(err)
	}
	a := res.App
	if a.ID != "jellyfin" || a.Name != "Jellyfin" || a.Group != "Uncategorized" || a.Port != 8096 || a.Scheme != "http" || a.Icon != "di:jellyfin" || a.Kind != "docker" {
		t.Fatalf("added %+v", a)
	}
	if _, err := os.Stat(filepath.Join(m.IconDir, "jellyfin.png")); err != nil {
		t.Fatal("icon not downloaded:", err)
	}
	// homepage labels name and group it; the icon comes from the org name
	res, err = m.Add(ctx, AddRequest{Container: "immich_server", Port: 2283})
	if err != nil {
		t.Fatal(err)
	}
	if res.App.Name != "Photos" || res.App.Group != "Family" || res.App.Icon != "di:immich" {
		t.Fatalf("immich %+v", res.App)
	}
	// the same container and port twice
	if _, err := m.Add(ctx, AddRequest{Container: "jellyfin", Port: 8096}); !errors.Is(err, ErrInput) {
		t.Fatalf("twice: %v", err)
	}
	// a port it doesn't publish, and UDP
	for _, p := range []int{9999, 7359} {
		if _, err := m.Add(ctx, AddRequest{Container: "jellyfin", Port: p}); !errors.Is(err, ErrInput) {
			t.Fatalf("port %d: %v", p, err)
		}
	}
	// the HTTPS port, probed
	res, err = m.Add(ctx, AddRequest{Container: "jellyfin", Port: 8920, Name: "Jellyfin TLS"})
	if err != nil || res.App.Scheme != "https" || res.App.ID != "jellyfin-tls" {
		t.Fatalf("https: %+v %v", res, err)
	}
	// no icon: initials
	res, err = m.Add(ctx, AddRequest{Container: "mosquitto"})
	if err != nil || res.App.Icon != "" || !strings.Contains(res.IconNote, "initials") {
		t.Fatalf("mosquitto: %+v %v", res, err)
	}

	l, err := m.List(ctx)
	if err != nil || !l.Docker || len(l.Apps) != 4 {
		t.Fatalf("list %+v %v", l, err)
	}
	if l.Apps[0].State != "running" || l.Apps[0].Stack != "media" || !slices.Equal(l.Apps[0].Ports, []int{8096, 8920}) || l.Apps[0].IconURL != "/api/v1/app-icons/jellyfin.png" {
		t.Fatalf("jellyfin view %+v", l.Apps[0])
	}
}

func TestShortcutAndEdits(t *testing.T) {
	m, hits := fixture(t)
	ctx := context.Background()
	if _, err := m.Add(ctx, AddRequest{Name: "Router", URL: "javascript:alert(1)"}); !errors.Is(err, ErrInput) {
		t.Fatalf("bad url: %v", err)
	}
	if _, err := m.Add(ctx, AddRequest{URL: "https://x"}); !errors.Is(err, ErrInput) {
		t.Fatalf("no name: %v", err)
	}
	res, err := m.Add(ctx, AddRequest{Name: "Home Assistant", URL: "https://ha.home.lan:8123"})
	if err != nil || res.App.Group != "Shortcuts" || res.App.Icon != "di:home-assistant" || res.App.Kind != "shortcut" {
		t.Fatalf("shortcut %+v %v", res, err)
	}
	if _, err := m.Add(ctx, AddRequest{Name: "Printer", URL: "http://printer.lan", Icon: "letters"}); err != nil {
		t.Fatal(err)
	}
	// an icon already downloaded isn't fetched again
	before := hits.Load()
	if _, err := m.Add(ctx, AddRequest{Name: "HA two", URL: "https://ha2.lan", Icon: "home-assistant"}); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != before {
		t.Fatal("downloaded an icon it had")
	}

	name, group, url := "Lights", "Home", "https://ha.lan"
	if _, err := m.Set(ctx, SetRequest{ID: "home-assistant", Name: &name, Group: &group, URL: &url}); err != nil {
		t.Fatal(err)
	}
	port := 80
	if _, err := m.Set(ctx, SetRequest{ID: "printer", Port: &port}); !errors.Is(err, ErrInput) {
		t.Fatalf("port on a shortcut: %v", err)
	}
	bogus := "no-such-icon"
	res, err = m.Set(ctx, SetRequest{ID: "printer", Icon: &bogus})
	if err != nil || res.App.Icon != "" || !strings.Contains(res.IconNote, "no icon") {
		t.Fatalf("bogus icon: %+v %v", res, err)
	}
	if _, err := m.Set(ctx, SetRequest{ID: "nope", Name: &name}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}

	if err := m.Order([]string{"printer", "home-assistant"}); !errors.Is(err, ErrInput) {
		t.Fatalf("short order: %v", err)
	}
	if err := m.Order([]string{"printer", "ha-two", "home-assistant"}); err != nil {
		t.Fatal(err)
	}
	if err := m.RenameGroup("Shortcuts", "Home"); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove("ha-two"); err != nil {
		t.Fatal(err)
	}
	cfg, _ := m.Store.Apps()
	var got []string
	for _, a := range cfg.Apps {
		got = append(got, a.ID+"/"+a.Group+"/"+a.Name)
	}
	if want := []string{"printer/Home/Printer", "home-assistant/Home/Lights"}; !slices.Equal(got, want) {
		t.Fatalf("apps = %q, want %q", got, want)
	}
}

func TestUpload(t *testing.T) {
	m, _ := fixture(t)
	ctx := context.Background()
	if _, err := m.Add(ctx, AddRequest{Name: "Wiki", URL: "http://wiki.lan"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Upload("wiki", []byte("<svg onload=alert(1)>")); !errors.Is(err, ErrInput) {
		t.Fatalf("svg: %v", err)
	}
	res, err := m.Upload("wiki", png1)
	if err != nil || res.App.Icon != "upload:png" {
		t.Fatalf("upload %+v %v", res, err)
	}
	p, ct, err := m.UploadFile("wiki")
	if err != nil || ct != "image/png" {
		t.Fatal(p, ct, err)
	}
	// back to initials removes the file
	letters := "letters"
	if _, err := m.Set(ctx, SetRequest{ID: "wiki", Icon: &letters}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("upload kept:", err)
	}
	if _, err := m.IconFile("../etc/passwd"); !errors.Is(err, ErrNotFound) {
		t.Fatal("path in a slug:", err)
	}
}

func TestCandidates(t *testing.T) {
	m, hits := fixture(t)
	ctx := context.Background()
	if _, err := m.Add(ctx, AddRequest{Container: "jellyfin"}); err != nil {
		t.Fatal(err)
	}
	before := hits.Load()
	c, err := m.Candidates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if hits.Load() != before {
		t.Fatal("listing candidates downloaded icons")
	}
	var names []string
	for _, x := range c.Containers {
		names = append(names, x.Container)
	}
	// running only; web ports first, added last
	if want := []string{"immich_server", "mosquitto", "jellyfin"}; !slices.Equal(names, want) {
		t.Fatalf("candidates %q, want %q", names, want)
	}
	j := c.Containers[2]
	if j.Added != "jellyfin" || j.IconURL == "" || j.Ports[0].Web != "http" || j.Ports[1].Web != "https" || j.Ports[2].Proto != "udp" || j.Ports[2].Web != "" {
		t.Fatalf("jellyfin candidate %+v", j)
	}
	for _, x := range c.Containers {
		if x.Ports == nil {
			t.Fatalf("%s: ports nil (null in JSON)", x.Container)
		}
	}
	if c.Containers[1].Ports[0].Web != "" {
		t.Fatal("mosquitto's port marked web")
	}
}

func TestProbePort(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	if got := probePort(context.Background(), strings.TrimPrefix(srv.URL, "http://")); got != "http" {
		t.Errorf("http server: %q", got)
	}
	tls := httptest.NewTLSServer(http.NotFoundHandler())
	defer tls.Close()
	if got := probePort(context.Background(), strings.TrimPrefix(tls.URL, "https://")); got != "https" {
		t.Errorf("https server: %q", got)
	}
	// TLS that isn't HTTPS (#278): a handshake, then no HTTP reply
	tlsOnly := httptest.NewUnstartedServer(nil)
	tlsOnly.Config.Handler = http.NotFoundHandler()
	tlsOnly.StartTLS()
	tlsLn, _ := ctls.Listen("tcp", "127.0.0.1:0", tlsOnly.TLS)
	defer tlsLn.Close()
	tlsOnly.Close()
	go func() {
		for {
			c, err := tlsLn.Accept()
			if err != nil {
				return
			}
			go func() {
				_ = c.(*ctls.Conn).Handshake()
				c.Write([]byte("* OK IMAP ready\r\n"))
				c.Close()
			}()
		}
	}()
	if got := probePort(context.Background(), tlsLn.Addr().String()); got != "" {
		t.Errorf("TLS, not HTTPS: %q", got)
	}
	// something that isn't HTTP: accepts and says nothing useful
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Write([]byte("MQTT"))
			c.Close()
		}
	}()
	if got := probePort(context.Background(), ln.Addr().String()); got != "" {
		t.Errorf("not http: %q", got)
	}
}

// #405: a group given for the import goes before the homepage.group label.
func TestAddInGroup(t *testing.T) {
	m, _ := fixture(t)
	for _, c := range []string{"jellyfin", "immich_server"} {
		res, err := m.Add(context.Background(), AddRequest{Container: c, Group: " Media "})
		if err != nil || res.App.Group != "Media" {
			t.Errorf("%s: %+v %v", c, res, err)
		}
	}
}

// #275: a container made without Compose can be added.
func TestLooseContainer(t *testing.T) {
	m, _ := fixture(t)
	orig := m.Docker
	m.Docker = func(ctx context.Context) (*docker.Overview, error) {
		ov, _ := orig(ctx)
		o := *ov
		o.Stacks = append(append([]docker.Stack{}, ov.Stacks...), docker.Stack{Name: "", Containers: []docker.Container{
			{Name: "homarr", Image: "ghcr.io/ajnart/homarr:latest", State: "running", Ports: "7575→7575/tcp", Web: []docker.Web{{Port: 7575, Scheme: "http"}}}}})
		return &o, nil
	}
	c, err := m.Candidates(context.Background())
	if err != nil || !slices.ContainsFunc(c.Containers, func(x Candidate) bool { return x.Container == "homarr" && x.Stack == "" }) {
		t.Fatalf("candidates %+v %v", c, err)
	}
	res, err := m.Add(context.Background(), AddRequest{Container: "homarr"})
	if err != nil || res.App.Group != "Uncategorized" || res.App.Name != "Homarr" || res.App.Port != 7575 {
		t.Fatalf("added %+v %v", res, err)
	}
}

// #276: only routes to this NAS are suggested for a tile's port.
func TestProxyNamesThisNAS(t *testing.T) {
	m, _ := fixture(t)
	m.Addrs = func() []string { return []string{"192.168.1.10", "nas"} }
	m.Proxy = func() (*config.Proxy, error) {
		return &config.Proxy{On: true, Routes: []config.ProxyRoute{
			{Name: "jf.home.lan", To: "localhost:8096"},
			{Name: "lan.home.lan", To: "https://192.168.1.10:8096"},
			{Name: "other-box.home.lan", To: "172.16.5.30:8096"}, // another machine in 172.16/12
			{Name: "container-ip.home.lan", To: "172.18.0.5:8096"},
			{Name: "v6.home.lan", To: "[::1]:8096"},
		}}, nil
	}
	if _, err := m.Add(context.Background(), AddRequest{Container: "jellyfin"}); err != nil {
		t.Fatal(err)
	}
	l, _ := m.List(context.Background())
	if got := l.Apps[0].ProxyNames; !slices.Equal(got, []string{"jf.home.lan", "lan.home.lan", "v6.home.lan"}) {
		t.Fatalf("proxy names %q", got)
	} // for shortcuts: every name, sorted, wherever it goes; none while off
	if got := l.ProxyNames; len(got) != 5 || got[0] != "container-ip.home.lan" || got[4] != "v6.home.lan" {
		t.Errorf("all names %q", got)
	}
	m.Proxy = func() (*config.Proxy, error) {
		return &config.Proxy{On: false, Routes: []config.ProxyRoute{{Name: "jf.home.lan", To: "localhost:8096"}}}, nil
	}
	if l, _ := m.List(context.Background()); len(l.ProxyNames) != 0 {
		t.Errorf("names while off: %q", l.ProxyNames)
	}
}

// #277: changing a tile's port checks it as adding does.
func TestSetPortChecked(t *testing.T) {
	m, _ := fixture(t)
	ctx := context.Background()
	m.Add(ctx, AddRequest{Container: "jellyfin", Port: 8096})
	res, _ := m.Add(ctx, AddRequest{Container: "jellyfin", Port: 8920, Name: "Jellyfin TLS"})
	for _, p := range []int{8096, 9999, 7359} { // another tile's, not published, UDP
		p := p
		if _, err := m.Set(ctx, SetRequest{ID: res.App.ID, Port: &p}); !errors.Is(err, ErrInput) {
			t.Errorf("port %d: %v", p, err)
		}
	}
}

// #282, #283, #284: uploads live apart from downloaded icons, a failed
// save keeps the picture the tile had, and a new picture gets a new URL.
func TestUploadStorage(t *testing.T) {
	m, _ := fixture(t)
	ctx := context.Background()
	m.Add(ctx, AddRequest{Name: "Wiki", URL: "http://wiki.lan", Icon: "letters"})
	r1, err := m.Upload("wiki", png1)
	if err != nil {
		t.Fatal(err)
	}
	p, _, _ := m.UploadFile("wiki")
	if filepath.Dir(p) != filepath.Join(m.IconDir, "uploads") {
		t.Fatalf("upload at %s", p)
	}
	png2 := append(append([]byte{}, png1...), 'x')
	r2, err := m.Upload("wiki", png2)
	if err != nil || r2.App.IconURL == r1.App.IconURL {
		t.Fatalf("a replaced picture kept its URL: %q %q %v", r1.App.IconURL, r2.App.IconURL, err)
	}
	// the settings can't be saved: the new JPEG is dropped, the PNG stays
	if os.Getuid() != 0 {
		os.Chmod(m.Store.Dir, 0o500)
		defer os.Chmod(m.Store.Dir, 0o755)
		if _, err := m.Upload("wiki", []byte("\xff\xd8\xff\xe0 a jpeg")); err == nil {
			t.Fatal("upload saved into a read-only settings folder")
		}
		if b, err := os.ReadFile(p); err != nil || string(b) != string(png2) {
			t.Fatalf("the picture the tile had is gone: %v", err)
		}
		letters := "letters"
		if _, err := m.Set(ctx, SetRequest{ID: "wiki", Icon: &letters}); err == nil {
			t.Fatal("set saved into a read-only settings folder")
		}
		if _, err := os.Stat(p); err != nil {
			t.Fatal("a failed save removed the uploaded picture")
		}
	}
}
