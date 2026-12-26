package webui

import (
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"packrat/internal/config"
)

// The themes (design: Appearance › Themes) are checked from the source:
// every theme config.Themes accepts has its block in app.css and its entry
// in theme.js and app.html's first-paint list; text and controls are
// readable on each theme's surfaces (4.5:1, High contrast 7:1); chart
// series stand out from the surface (3:1) and from each other for people
// with deuteranopia or protanopia (ΔE 20 or more, simulated).

func source(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../../web/src/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type rgba [4]float64

var (
	reBlock = regexp.MustCompile(`(?s)\[data-theme='(\w+)'\]\s*\{(.*?)\n\}`)
	reToken = regexp.MustCompile(`--([\w-]+):\s*([^;]+);`)
	reRGBA  = regexp.MustCompile(`^rgba\((\d+),\s*(\d+),\s*(\d+),\s*([\d.]+)\)$`)
)

func parse(v string) (rgba, bool) {
	v = strings.TrimSpace(v)
	if h, ok := strings.CutPrefix(v, "#"); ok && len(h) == 6 {
		var c rgba
		for i := range 3 {
			n, err := strconv.ParseUint(h[2*i:2*i+2], 16, 8)
			if err != nil {
				return c, false
			}
			c[i] = float64(n)
		}
		c[3] = 1
		return c, true
	}
	if m := reRGBA.FindStringSubmatch(v); m != nil {
		var c rgba
		for i := range 4 {
			c[i], _ = strconv.ParseFloat(m[i+1], 64)
		}
		return c, true
	}
	return rgba{}, false
}

// over composites a translucent color over an opaque one.
func over(fg, bg rgba) rgba {
	a := fg[3]
	return rgba{fg[0]*a + bg[0]*(1-a), fg[1]*a + bg[1]*(1-a), fg[2]*a + bg[2]*(1-a), 1}
}

func linear(c rgba) [3]float64 {
	var l [3]float64
	for i := range 3 {
		x := c[i] / 255
		if x <= 0.04045 {
			l[i] = x / 12.92
		} else {
			l[i] = math.Pow((x+0.055)/1.055, 2.4)
		}
	}
	return l
}

func luminance(c rgba) float64 {
	l := linear(c)
	return 0.2126*l[0] + 0.7152*l[1] + 0.0722*l[2]
}

func contrast(a, b rgba) float64 {
	la, lb := luminance(a), luminance(b)
	return (math.Max(la, lb) + 0.05) / (math.Min(la, lb) + 0.05)
}

// lab is CIELAB (D65) of a linear RGB color.
func lab(l [3]float64) [3]float64 {
	x := (0.4124*l[0] + 0.3576*l[1] + 0.1805*l[2]) / 0.9505
	y := 0.2126*l[0] + 0.7152*l[1] + 0.0722*l[2]
	z := (0.0193*l[0] + 0.1192*l[1] + 0.9505*l[2]) / 1.089
	f := func(t float64) float64 {
		if t > 0.008856 {
			return math.Cbrt(t)
		}
		return 7.787*t + 16.0/116
	}
	return [3]float64{116*f(y) - 16, 500 * (f(x) - f(y)), 200 * (f(y) - f(z))}
}

// Viénot, Brettel and Mollon (1999), in linear RGB.
var cvd = map[string][3][3]float64{
	"deuteranopia": {{0.29275, 0.70725, 0}, {0.29275, 0.70725, 0}, {-0.02234, 0.02234, 1}},
	"protanopia":   {{0.11238, 0.88762, 0}, {0.11238, 0.88762, 0}, {0.00401, -0.00401, 1}},
}

func simulate(m [3][3]float64, c rgba) [3]float64 {
	l := linear(c)
	var o [3]float64
	for i := range 3 {
		o[i] = m[i][0]*l[0] + m[i][1]*l[1] + m[i][2]*l[2]
	}
	return o
}

func TestThemes(t *testing.T) {
	css := source(t, "app.css")
	blocks := map[string]map[string]string{}
	for _, m := range reBlock.FindAllStringSubmatch(css, -1) {
		toks := map[string]string{}
		for _, tm := range reToken.FindAllStringSubmatch(m[2], -1) {
			toks[tm[1]] = tm[2]
		}
		blocks[m[1]] = toks
	}
	js, html := source(t, "lib/theme.js"), source(t, "app.html")
	base := blocks["aurora"]
	for _, name := range config.Themes {
		toks, ok := blocks[name]
		if !ok {
			t.Errorf("%s: no [data-theme='%s'] block in app.css", name, name)
			continue
		}
		if !strings.Contains(js, "id: '"+name+"'") {
			t.Errorf("%s: not in theme.js", name)
		}
		if !strings.Contains(html, "'"+name+"'") {
			t.Errorf("%s: not in app.html's first-paint list", name)
		}
		get := func(k string) rgba {
			v, ok := toks[k]
			if !ok {
				v = base[k] // tokens a theme doesn't set come from :root (Aurora)
			}
			c, ok := parse(v)
			if !ok {
				t.Fatalf("%s: --%s %q isn't a color this test reads", name, k, v)
			}
			return c
		}
		bg := get("bg")
		sf := over(get("sf"), bg)
		sb := over(get("sb"), sf)
		need := 4.5
		if name == "contrast" {
			need = 7
		}
		for _, k := range []string{"tx", "t2", "mu", "ac", "ok", "wn", "er"} {
			for sn, s := range map[string]rgba{"bg": bg, "sf": sf, "sb": sb} {
				if r := contrast(over(get(k), s), s); r < need {
					t.Errorf("%s: --%s on --%s is %.2f:1, needs %.1f", name, k, sn, r, need)
				}
			}
		}
		if r := contrast(get("on"), get("ac")); r < 4.5 {
			t.Errorf("%s: --on on --ac (button text) is %.2f:1", name, r)
		}
		for _, k := range []string{"c1", "c2"} {
			if r := contrast(get(k), sf); r < 3 {
				t.Errorf("%s: chart --%s on the surface is %.2f:1, needs 3", name, k, r)
			}
		}
		for kind, m := range cvd {
			a, b := lab(simulate(m, get("c1"))), lab(simulate(m, get("c2")))
			if d := math.Hypot(math.Hypot(a[0]-b[0], a[1]-b[1]), a[2]-b[2]); d < 20 {
				t.Errorf("%s: chart --c1 and --c2 are %.0f apart with %s, need 20", name, d, kind)
			}
		}
	}
	for name := range blocks {
		if !slices.Contains(config.Themes, name) {
			t.Errorf("app.css has a %s theme that config.Themes doesn't accept", name)
		}
	}
}

// Every font pair config.Fonts accepts has its tokens in app.css.
func TestFonts(t *testing.T) {
	css := source(t, "app.css")
	for _, f := range config.Fonts[1:] { // the first is :root's
		if !strings.Contains(css, "[data-fonts='"+f+"']") {
			t.Errorf("fonts %s: no [data-fonts='%s'] block in app.css", f, f)
		}
	}
}

// Every guide page the side nav's "User guide for this page" opens
// (web/src/lib/guide.js, Q24) is in docs/, with the heading it jumps to.
func TestGuideLinks(t *testing.T) {
	js := source(t, "lib/guide.js")
	re := regexp.MustCompile(`'([\w-]+\.md)(?:#([\w-]+))?'`)
	links := re.FindAllStringSubmatch(js, -1)
	if len(links) < 10 {
		t.Fatalf("found only %d guide links in guide.js", len(links))
	}
	for _, m := range links {
		b, err := os.ReadFile("../../docs/" + m[1])
		if err != nil {
			t.Errorf("guide.js links to docs/%s: %v", m[1], err)
			continue
		}
		if m[2] == "" {
			continue
		}
		found := false
		for _, l := range strings.Split(string(b), "\n") {
			if h, ok := strings.CutPrefix(l, "#"); ok {
				anchor := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(strings.TrimLeft(h, "#")), " ", "-"))
				found = found || anchor == m[2]
			}
		}
		if !found {
			t.Errorf("guide.js links to docs/%s#%s: no such heading", m[1], m[2])
		}
	}
}
