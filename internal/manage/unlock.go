package manage

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"packrat/internal/inventory"
	"packrat/internal/schedule"
	"packrat/internal/storage"
	"packrat/internal/sys"
)

// Unlocking loads the key of an encrypted ZFS dataset (an encryption
// root) and mounts it and its children. Keys come from the key file the
// dataset names (keylocation=file://…) or from a passphrase, which goes
// to `zfs load-key` on stdin and is never stored, logged or echoed.

const zfsListCols = "name,type,used,avail,refer,mountpoint,volsize,compression,encryptionroot,keystatus,keyformat,keylocation,mounted"

// planUnlock plans unlocking a pool's locked datasets (or one of them).
func (m *Manager) planUnlock(p inventory.Pool, o Options) (*Plan, error) {
	if p.Engine != "zfs" || !p.Imported {
		return nil, inputErr("%s is not an imported ZFS pool", p.Name)
	}
	roots := p.Locked
	if o.Dataset != "" {
		if !slices.Contains(roots, o.Dataset) {
			return nil, inputErr("%s is not a locked encryption root in %s", o.Dataset, p.Name)
		}
		roots = []string{o.Dataset}
	}
	if len(roots) == 0 {
		return nil, inputErr("%s has no locked datasets", p.Name)
	}
	pl := &Plan{Action: "unlock", Pool: p.ID, Name: p.Name, Engine: "zfs", RunsCommands: true, Schedules: []schedule.Entry{}}
	for _, r := range roots {
		ops, needs := unlockOps(datasetOf(p.Datasets, r), o.Keys)
		if needs {
			pl.NeedsKeys = append(pl.NeedsKeys, r)
		}
		pl.Ops = append(pl.Ops, ops...)
	}
	pl.Notes = append(pl.Notes, "The key stays loaded until the pool is exported or the system restarts. Passphrases are sent to zfs on stdin and never stored.")
	pl.Pkr = "pkr pool unlock " + p.Name
	if o.Dataset != "" {
		pl.Pkr += " " + o.Dataset
	}
	pl.Text = text(pl.Ops)
	return pl, nil
}

func datasetOf(ds []storage.Dataset, name string) storage.Dataset {
	for _, d := range ds {
		if d.Name == name {
			return d
		}
	}
	return storage.Dataset{Name: name, KeyLocation: "prompt"}
}

// unlockOps returns load-key and mount for one encryption root, and
// whether it still needs a passphrase.
func unlockOps(d storage.Dataset, keys map[string]string) ([]Op, bool) {
	load := Op{Kind: "run", Cmd: []string{"zfs", "load-key", d.Name}}
	needs := false
	if strings.HasPrefix(d.KeyLocation, "file://") {
		load.Why = "Load the key from " + strings.TrimPrefix(d.KeyLocation, "file://")
	} else {
		load.Why = "Load the key (the passphrase goes to zfs on stdin)"
		if k := keys[d.Name]; k != "" {
			load.input = k + "\n"
		} else {
			needs = true
		}
	}
	return []Op{load, {Kind: "run", Cmd: []string{"zfs", "mount", "-R", d.Name}, Why: "Mount it and the datasets under it"}}, needs
}

// unlockAfterImport unlocks what it can right after an import: datasets
// with a key file, and those whose passphrase came with the request. The
// rest stay locked and are reported, to be unlocked from the pool page or
// with pkr pool unlock.
func (m *Manager) unlockAfterImport(ctx context.Context, op Op) ([]LogLine, error) {
	out, err := m.Host.Run(ctx, "zfs", "list", "-Hp", "-t", "filesystem,volume", "-o", zfsListCols, "-r", op.unlockPool)
	if err != nil {
		return []LogLine{{Op: "$ zfs list -r " + op.unlockPool, Error: err.Error()}}, err
	}
	var lines []LogLine
	for _, d := range storage.ParseZfsList(out) {
		if !d.Locked() {
			continue
		}
		ops, needs := unlockOps(d, op.keys)
		if needs {
			lines = append(lines, LogLine{Op: fmt.Sprintf("%s is locked: enter its passphrase to unlock it", d.Name)})
			continue
		}
		for _, o := range ops {
			l := LogLine{Op: opLabel(o)}
			if _, err := m.run(ctx, o, ""); err != nil {
				l.Error = err.Error()
				if ee, ok := err.(*sys.ExitError); ok && ee.Stderr != "" {
					l.Output = strings.TrimSpace(ee.Stderr)
				}
				lines = append(lines, l)
				return lines, err
			}
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		lines = append(lines, LogLine{Op: "No locked datasets in " + op.unlockPool})
	}
	return lines, nil
}
