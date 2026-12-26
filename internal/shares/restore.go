package shares

import (
	"fmt"
	"slices"
	"strings"

	"packrat/internal/config"
)

// restore adds the shares of a settings backup with every option they had
// (Phase 18 part 2). A folder that is there keeps its permissions: they came
// back with its pool. Only a folder that isn't is made and given them.
func (b *builder) restore(q Request) error {
	if q.Records == nil || len(q.Records.Shares) == 0 {
		return inputErr("no shares to restore")
	}
	cfg := b.st.cfg
	cfg.Shares = slices.Clone(cfg.Shares)
	smb, nfs := false, false
	for _, s := range q.Records.Shares {
		if !shareName.MatchString(s.Name) || special[strings.ToLower(s.Name)] {
			return inputErr("%q can't be a share name", s.Name)
		}
		if b.nameTaken(s.Name) {
			return inputErr("there is already a share called %s", s.Name)
		}
		source, fstype := b.m.mountOf(b.ctx, s.Path)
		if _, err := b.m.Host.ModTime(s.Path); err != nil {
			b.run("mkdir", "-p", s.Path)
			if fstype != "fuse.rclone" {
				if err := b.zfsACLs(source, fstype); err != nil {
					return err
				}
				b.permissions(s.Path, nil, s.Access, "-")
			}
			b.pl.Notes = append(b.pl.Notes, s.Path+" isn't here, so it is made, empty.")
		} else if len(principals(s.Access)) > 0 {
			b.need("acl")
		}
		b.protocols(s, fstype)
		if s.SMB.On && s.SMB.TimeMachine {
			b.announce()
		}
		smb, nfs = smb || s.SMB.On, nfs || s.NFS.On
		s.NFS.From, s.SMB.FromRegistry = "", false // files of the old system
		cfg.Shares = append(cfg.Shares, s)
		b.pl.Files = append(b.pl.Files, FileChange{Path: "/etc/packrat/shares.toml", Diff: []string{fmt.Sprintf("+ [[share]] name = %q  path = %q", s.Name, s.Path)}})
	}
	next := b.takeover(cfg, smb, nfs)
	for _, k := range q.Records.KeptSMB { // sections Packrat only passed on
		if smb && !b.nameTaken(k.Name) && !slices.ContainsFunc(next.KeptSMB, func(x config.KeptSection) bool { return strings.EqualFold(x.Name, k.Name) }) {
			next.KeptSMB = append(next.KeptSMB, k)
		}
	}
	for _, l := range q.Records.KeptNFS {
		if nfs && !slices.Contains(next.KeptNFS, l) {
			next.KeptNFS = append(next.KeptNFS, l)
		}
	}
	b.pl.cfg = b.render(next)
	b.pl.Pkr = "pkr settings restore"
	return nil
}
