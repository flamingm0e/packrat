package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"packrat/internal/beszel"
	"packrat/internal/docker"
	"packrat/internal/firewall"
	"packrat/internal/netbird"
	"packrat/internal/pangolin"
	"packrat/internal/proxy"
	"packrat/internal/quotas"
	"packrat/internal/remotes"
	"packrat/internal/tailscale"
	"packrat/internal/wireguard"
)

// A plan that changed after it was reviewed is 409 plan_changed, which the
// web UI answers by planning again and showing the new plan; a bad request
// stays 400. (The firewall's said "invalid request" with no way back.)
func TestStalePlansAre409(t *testing.T) {
	for name, c := range map[string]struct {
		write        func(http.ResponseWriter, error)
		stale, input error
	}{
		"firewall":  {writeFirewallError, firewall.ErrStale, firewall.ErrInput},
		"tailscale": {writeTailscaleError, tailscale.ErrStale, tailscale.ErrInput},
		"netbird":   {writeNetBirdError, netbird.ErrStale, netbird.ErrInput},
		"beszel":    {writeBeszelError, beszel.ErrStale, beszel.ErrInput},
		"pangolin":  {writePangolinError, pangolin.ErrStale, pangolin.ErrInput},
		"wireguard": {writeRemoteError, wireguard.ErrStale, wireguard.ErrInput},
		"proxy":     {writeProxyError, proxy.ErrStale, proxy.ErrInput},
		"quotas":    {writeQuotaError, quotas.ErrStale, quotas.ErrInput},
		"docker":    {writeDockerResourceError, docker.ErrStale, docker.ErrInput},
		"remotes":   {writeRemotesError, remotes.ErrStale, remotes.ErrInput},
	} {
		rec := httptest.NewRecorder()
		c.write(rec, fmt.Errorf("%w: it changed since you reviewed this plan", c.stale))
		var e Error
		json.Unmarshal(rec.Body.Bytes(), &e) //nolint:errcheck
		if rec.Code != http.StatusConflict || e.Code != "plan_changed" {
			t.Errorf("%s stale: %d %q", name, rec.Code, e.Code)
		}
		rec = httptest.NewRecorder()
		c.write(rec, fmt.Errorf("%w: bad", c.input))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s input: %d", name, rec.Code)
		}
	}
}
