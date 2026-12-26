package config

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/BurntSushi/toml"
)

// Shares is shares.toml: the shares Packrat manages and what it keeps
// from the hand-written files it took over (owner decision 2026-12-04,
// "Taking over existing shares"). Packrat writes smb.conf and
// /etc/exports from it.
type Shares struct {
	// SMBManaged / NFSManaged: Packrat writes smb.conf / /etc/exports.
	SMBManaged bool `toml:"smb_managed"`
	NFSManaged bool `toml:"nfs_managed"`
	// The hand-written files as they were when Packrat took them over.
	SMBBackup string `toml:"smb_backup,omitempty"`
	NFSBackup string `toml:"nfs_backup,omitempty"`
	// SMBGlobal: the [global] lines Packrat writes, word for word.
	SMBGlobal []string `toml:"smb_global,omitempty"`
	Shares    []Share  `toml:"share"`
	// Kept from before: sections and export lines Packrat doesn't manage
	// but keeps writing as they were, so they keep working.
	KeptSMB []KeptSection `toml:"kept_smb,omitempty"`
	KeptNFS []string      `toml:"kept_nfs,omitempty"`
	// RegistryBackup: Samba's registry shares (net conf list) as they were
	// before Packrat adopted some of them (Cockpit File Sharing keeps
	// shares there); stop managing imports them back from it.
	RegistryBackup string `toml:"registry_backup,omitempty"`
}

// KeptSection is an smb.conf section kept word for word.
type KeptSection struct {
	Name  string   `toml:"name"`
	Lines []string `toml:"lines"`
}

// Share is one share.
type Share struct {
	Name    string `toml:"name"`
	Path    string `toml:"path"`
	Comment string `toml:"comment,omitempty"`
	// Dataset Packrat created for the share, if any.
	Dataset string `toml:"dataset,omitempty"`
	// Access: "everyone", "@group" or a user name → "r" or "rw".
	Access map[string]string `toml:"access,omitempty"`
	SMB    SMBShare          `toml:"smb"`
	NFS    NFSShare          `toml:"nfs"`
	// Rsync: accounts may have rsync keys for this share (rsync over SSH
	// with rrsync, owner decision 2026-12-04).
	Rsync bool `toml:"rsync,omitempty"`
	// WebDAV: packratd serves the share at /dav/<name>/ to users signing
	// in with a WebDAV password (Phase 10, owner 2026-12-12).
	WebDAV  bool `toml:"webdav,omitempty"`
	Adopted bool `toml:"adopted,omitempty"`
	// Permissions: Packrat set the folder's mode and ACLs from Access, so
	// smb.conf gets the masks that keep them working.
	Permissions bool `toml:"permissions,omitempty"`
}

// SMBShare is a share's SMB settings.
type SMBShare struct {
	On bool `toml:"on"`
	// Encryption: off, desired or required.
	Encryption string `toml:"encryption,omitempty"`
	// MacOS: vfs_fruit and streams_xattr for Finder and Time Machine metadata.
	MacOS bool `toml:"macos,omitempty"`
	// TimeMachine: Macs can back up here (Phase 10, owner 2026-12-12);
	// it needs MacOS. TMLimit is the size Macs see ("1T", "500G"; "":
	// the pool's free space).
	TimeMachine bool   `toml:"time_machine,omitempty"`
	TMLimit     string `toml:"tm_limit,omitempty"`
	// Extra: options Packrat doesn't know, written word for word.
	Extra []string `toml:"extra,omitempty"`
	// Raw: an adopted section's lines, written exactly as they were until
	// the share is changed in Packrat.
	Raw []string `toml:"raw,omitempty"`
	// FromRegistry: adopted from Samba's registry (moved into smb.conf).
	FromRegistry bool `toml:"from_registry,omitempty"`
}

// NFSShare is a share's NFS export.
type NFSShare struct {
	On      bool        `toml:"on"`
	Clients []NFSClient `toml:"clients,omitempty"`
	// FSID for exports of FUSE filesystems (mergerfs), which need one.
	FSID int `toml:"fsid,omitempty"`
	// Raw: an adopted export's lines (one or more for the same path),
	// written as they were until changed.
	Raw string `toml:"raw,omitempty"`
	// From: the /etc/exports.d file the export was adopted from (moved
	// into /etc/exports).
	From string `toml:"from,omitempty"`
}

// NFSClient is one client spec of an export: host(options).
type NFSClient struct {
	Host    string `toml:"host"`
	Options string `toml:"options"`
}

// Shares loads shares.toml (missing: nothing managed yet).
func (s *Store) Shares() (Shares, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shares()
}

func (s *Store) shares() (Shares, error) {
	var c Shares
	if _, err := toml.DecodeFile(s.path("shares.toml"), &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Shares{}, fmt.Errorf("shares.toml: %w", err)
	}
	return c, nil
}

// SaveShares replaces shares.toml.
func (s *Store) SaveShares(c Shares) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("shares.toml", c, 0o644, "# Shares Packrat manages. Written by packratd; use the UI or pkr share.\n# smb.conf and /etc/exports are generated from this file.\n")
}
