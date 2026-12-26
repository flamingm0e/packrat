package inventory

import (
	"context"
	"slices"
	"strings"

	"packrat/internal/sys"
)

// ZFSIDs are the running ZFS pools' IDs, by name. The inventory knows only
// those of pools that aren't imported (zpool import lists them), and a
// restore finds a pool by its ID.
func ZFSIDs(ctx context.Context, r sys.Runner, pools []Pool) (map[string]string, error) {
	ids := map[string]string{}
	if !slices.ContainsFunc(pools, func(p Pool) bool { return p.Engine == "zfs" && p.Imported }) {
		return ids, nil
	}
	out, err := r.Run(ctx, "zpool", "get", "-H", "-o", "name,value", "guid")
	if err != nil {
		return ids, err
	}
	for _, l := range strings.Split(string(out), "\n") {
		if n, id, ok := strings.Cut(l, "\t"); ok {
			ids[n] = strings.TrimSpace(id)
		}
	}
	return ids, nil
}
