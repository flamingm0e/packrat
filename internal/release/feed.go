package release

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// The public release feed (owner, 2026-12-15): releases are published on
// packrat.jmf.tech, a website served from a Garage bucket, and listed in
// releases/feed.json. The file has the shape of Gitea's releases API, so
// packratd reads it as it reads a Gitea feed; nothing in it is trusted,
// since each release's manifest is checked against PublicKey.

// FeedKeep is how many releases the feed lists, newest first. packratd
// asks a feed for 20.
const FeedKeep = 20

// FeedRelease is one release in the feed, as Gitea's API lists it.
type FeedRelease struct {
	ID         int64       `json:"id"`
	Tag        string      `json:"tag_name"`
	Name       string      `json:"name"`
	Body       string      `json:"body"`
	Draft      bool        `json:"draft"`
	Prerelease bool        `json:"prerelease"`
	Published  time.Time   `json:"published_at"`
	Assets     []FeedAsset `json:"assets"`
}

// FeedAsset is one file of a release in the feed.
type FeedAsset struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	URL  string `json:"browser_download_url"`
}

// AddToFeed returns the feed prev (empty: a new one) with the release m
// added at the top, its files at base + "/" + tag + "/" + name. A release
// with the same tag is replaced. sigSize and manSize are the sizes of the
// manifest and its signature. The feed keeps the newest FeedKeep releases.
func AddToFeed(prev []byte, base string, m Manifest, manSize, sigSize int64) ([]byte, error) {
	var rs []FeedRelease
	if len(strings.TrimSpace(string(prev))) > 0 {
		if err := json.Unmarshal(prev, &rs); err != nil {
			return nil, fmt.Errorf("the feed isn't a release list: %w", err)
		}
	}
	if err := m.Check(); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(base, "https://") {
		return nil, errors.New("the feed's base URL must start with https://")
	}
	base = strings.TrimRight(base, "/") + "/" + m.Version
	published, err := time.Parse(time.RFC3339, m.Date)
	if err != nil {
		return nil, fmt.Errorf("the manifest's date: %w", err)
	}
	r := FeedRelease{Tag: m.Version, Name: "Packrat " + m.Version, Body: m.Notes,
		Prerelease: m.Channel == Beta, Published: published}
	for _, f := range m.Files {
		r.Assets = append(r.Assets, FeedAsset{Name: f.Name, Size: f.Size, URL: base + "/" + f.Name})
	}
	r.Assets = append(r.Assets,
		FeedAsset{Name: ManifestName, Size: manSize, URL: base + "/" + ManifestName},
		FeedAsset{Name: SignatureName, Size: sigSize, URL: base + "/" + SignatureName})
	out := []FeedRelease{r}
	for _, o := range rs {
		if o.Tag != r.Tag {
			out = append(out, o)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Published.After(out[j].Published) })
	if len(out) > FeedKeep {
		out = out[:FeedKeep]
	}
	for i := range out {
		out[i].ID = int64(len(out) - i)
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
