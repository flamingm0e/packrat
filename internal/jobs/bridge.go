package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"packrat/internal/config"
	"packrat/internal/inventory"
)

// SnapRAIDBridge prepares the parity rewrite required by the 14.x
// intermediate release. It runs inside the package job, holding the array
// and package reservations together until the final upgrade completes.
func (r *Runner) SnapRAIDBridge(ctx context.Context, conf string) (*Job, error) {
	if r.Inventory == nil {
		return nil, inputErr("cannot identify the SnapRAID array")
	}
	ts, inv, _, err := r.targets(ctx, true)
	if err != nil {
		return nil, err
	}
	for _, t := range ts {
		if t.pool.Engine != "snapraid" {
			continue
		}
		if t.record.Maintenance != "packrat" || t.record.ParityReadOnly {
			return nil, inputErr("enable Packrat maintenance and writable parity before upgrading SnapRAID")
		}
		j, err := r.newPoolJob(t, "sync", inv)
		if err != nil {
			return nil, err
		}
		if j.Params["conf"] != conf || len(j.Disks) == 0 || slices.ContainsFunc(t.pool.Members, func(m inventory.Member) bool { return m.Disk == "" }) {
			return nil, inputErr("cannot identify all disks for %s", conf)
		}
		// The upgrade must never silently learn a replacement disk.
		dirs := strings.Split(j.Params["dirs"], ",")
		if len(dirs) < 2 || len(dirs) != len(t.pool.Members) {
			return nil, inputErr("incomplete SnapRAID inventory for %s", conf)
		}
		for _, pair := range dirs {
			_, dir, ok := strings.Cut(pair, "=")
			if !ok || !slices.ContainsFunc(t.record.Disks, func(d config.PoolDisk) bool { return d.Dir == dir && d.UUID != "" }) {
				return nil, inputErr("verify the array first: no recorded filesystem UUID for %s", dir)
			}
		}
		if problem, err := r.checkDisks(ctx, j, false); err != nil {
			return nil, err
		} else if problem != "" {
			return nil, inputErr("%s", problem)
		}
		body, err := r.Host.ReadFile(conf)
		if err != nil {
			return nil, err
		}
		delete(j.Params, "scrub")
		j.Commands = j.Commands[:2]
		b, _ := json.Marshal([]any{j.Pool, j.Disks, j.Params, body})
		j.Params["bridge"] = fmt.Sprintf("%x", sha256.Sum256(b))
		return j, nil
	}
	return nil, inputErr("adopt the SnapRAID array before upgrading its content format")
}

func (r *Runner) verifyBridge(ctx context.Context, j *Job) error {
	current, err := r.SnapRAIDBridge(ctx, j.Params["conf"])
	if err != nil {
		return err
	}
	if current.Params["bridge"] != j.Params["bridge"] {
		return inputErr("the SnapRAID array or its guard changed. Review the upgrade again")
	}
	return nil
}
