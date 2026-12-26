package shares

import (
	"testing"

	"packrat/internal/config"
)

// A path with spaces is written as \040, which exportfs reads (#57).
func TestExportPathWithSpaces(t *testing.T) {
	s := config.Share{Path: "/srv/my share", NFS: config.NFSShare{Clients: []config.NFSClient{{Host: "192.168.1.0/24", Options: "rw,sync"}}}}
	if got := exportText(s); got != `/srv/my\040share 192.168.1.0/24(rw,sync)` {
		t.Errorf("export = %s", got)
	}
	if e := parseExports(exportText(s)); len(e) != 1 || e[0].Path != "/srv/my share" {
		t.Errorf("read back = %+v", e)
	}
}
