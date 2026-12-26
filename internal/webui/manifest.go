package webui

import (
	"encoding/json"
	"net/http"
	"strings"
)

// iconBg is the app icon's background (the brand pack's slate, #1E293B):
// the home-screen app's splash and title bar color before the page's own
// theme color takes over.
const iconBg = "#1E293B"

// Manifest serves the web app manifest that makes Packrat installable as a
// home-screen app (owner, 2026-12-11). Its short name is the NAS's short
// hostname, so several Packrat systems on one phone tell apart, as their
// browser tabs do (owner, 2026-12-08). hostname may return "".
func Manifest(hostname func() string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := strings.Cut(hostname(), ".")
		name, short := "Packrat", "Packrat"
		if host != "" {
			name, short = "Packrat · "+host, host
		}
		w.Header().Set("Content-Type", "application/manifest+json")
		w.Header().Set("Cache-Control", "no-cache")
		json.NewEncoder(w).Encode(manifest(name, short)) //nolint:errcheck
	})
}

type icon struct {
	Src     string `json:"src"`
	Sizes   string `json:"sizes"`
	Type    string `json:"type"`
	Purpose string `json:"purpose"`
}

type webManifest struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	ShortName       string `json:"short_name"`
	Description     string `json:"description"`
	StartURL        string `json:"start_url"`
	Scope           string `json:"scope"`
	Display         string `json:"display"`
	BackgroundColor string `json:"background_color"`
	ThemeColor      string `json:"theme_color"`
	Icons           []icon `json:"icons"`
}

func manifest(name, short string) webManifest {
	return webManifest{ID: "/", Name: name, ShortName: short, Description: "Manage this NAS: storage, shares, backups and more.",
		StartURL: "/", Scope: "/", Display: "standalone", BackgroundColor: iconBg, ThemeColor: iconBg,
		Icons: []icon{
			{"/icons/icon-192.png", "192x192", "image/png", "any"},
			{"/icons/icon-512.png", "512x512", "image/png", "any"},
			{"/icons/maskable-512.png", "512x512", "image/png", "maskable"},
		}}
}
