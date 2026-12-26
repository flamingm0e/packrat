package config

// Account is a NAS user Packrat manages (owner decision 2026-12-04, open
// question 9): Packrat's record is the source of truth and it writes the
// Linux account and the Samba password from it. The web admin login
// ([[user]]) is separate.
type Account struct {
	Name     string `toml:"name"`
	UID      int    `toml:"uid"`
	GID      int    `toml:"gid"` // primary group
	FullName string `toml:"full_name,omitempty"`
	// Service accounts are for apps and backups: no home folder.
	Service bool `toml:"service,omitempty"`
	// SMB: the account has a Samba password.
	SMB bool `toml:"smb,omitempty"`
	// Groups Packrat manages that the account is in. Groups Packrat
	// doesn't manage (wheel, docker) are left alone.
	Groups []string `toml:"groups,omitempty"`
	// Adopted: the account existed before Packrat; Packrat recorded it
	// without recreating it.
	Adopted bool `toml:"adopted,omitempty"`
	// SFTP and Rsync: sign-in over SSH with the keys below (owner decision
	// 2026-12-04, "SSH and SFTP"). Keys only; every key is limited to SFTP
	// or to rsync in one share.
	SFTP  bool `toml:"sftp,omitempty"`
	Rsync bool `toml:"rsync,omitempty"`
	// Shell the account had before Packrat gave it /bin/sh for rsync; it gets
	// it back when rsync is turned off. Empty: Packrat didn't change it.
	Shell string   `toml:"shell,omitempty"`
	Keys  []SSHKey `toml:"key,omitempty"`
	// WebDAV: the account's WebDAV passwords, one per device (Phase 10,
	// owner 2026-12-12). Hashes only: a password is shown once.
	WebDAV []DAVPassword `toml:"webdav,omitempty"`
}

// DAVPassword is one device's WebDAV password: its SHA-256, hex. The
// password is 80 random bits, so a fast hash is enough (as for API
// tokens), and WebDAV checks it on every request.
type DAVPassword struct {
	Name  string `toml:"name"`
	Hash  string `toml:"hash"`
	Added string `toml:"added"` // YYYY-MM-DD
}

// SSHKey is a public key an account signs in with.
type SSHKey struct {
	Name string `toml:"name"`
	// Key: "type base64", without the comment.
	Key string `toml:"key"`
	// Use: sftp, or rsync to Share (read-only when ReadOnly, or when the
	// account can only read the share).
	Use      string `toml:"use"`
	Share    string `toml:"share,omitempty"`
	ReadOnly bool   `toml:"read_only,omitempty"`
	Added    string `toml:"added,omitempty"` // YYYY-MM-DD
}

// Group is a NAS group Packrat manages.
type Group struct {
	Name    string `toml:"name"`
	GID     int    `toml:"gid"`
	Adopted bool   `toml:"adopted,omitempty"`
}

// Accounts loads the NAS accounts and groups from users.toml.
func (s *Store) Accounts() ([]Account, []Group, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.usersFile()
	return f.Accounts, f.Groups, err
}

// UpdateAccounts changes the NAS accounts and groups under the store lock,
// keeping the admin logins as they are.
func (s *Store) UpdateAccounts(change func(accounts []Account, groups []Group) ([]Account, []Group, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.usersFile()
	if err != nil {
		return err
	}
	a, g, err := change(f.Accounts, f.Groups)
	if err != nil {
		return err
	}
	f.Accounts, f.Groups = a, g
	return s.writeUsers(f)
}
