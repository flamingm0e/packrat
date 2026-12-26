package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultsAreReadOnly(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	st, err := s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode != ReadOnly || st.Web.Listen != ":8484" || st.Web.TLSCert != filepath.Join(s.Dir, "tls/cert.pem") || st.Appearance.Theme != "aurora" {
		t.Errorf("defaults: %+v", st)
	}
}

func TestSetModeKeepsOtherSettings(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	os.WriteFile(filepath.Join(s.Dir, "packrat.toml"), []byte("mode = \"read-only\"\n[web]\nlisten = \"0.0.0.0:9000\"\n[appearance]\nlogin_background = \"ember\"\n"), 0o644)
	if err := s.SetMode(Managing); err != nil {
		t.Fatal(err)
	}
	st, _ := s.Settings()
	if st.Mode != Managing || st.Web.Listen != "0.0.0.0:9000" || st.Appearance.Theme != "ember" {
		t.Errorf("after SetMode: %+v", st)
	}
	if err := s.SetMode("yolo"); err == nil {
		t.Error("unknown mode accepted")
	}
}

func TestBadModeIsAnError(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	os.WriteFile(filepath.Join(s.Dir, "packrat.toml"), []byte("mode = \"manage\"\n"), 0o644)
	if _, err := s.Settings(); err == nil {
		t.Error("a typo in mode must not silently mean managing")
	}
}

func TestUsersFileIsPrivate(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	if err := s.SaveUser(User{Name: "admin", Role: "admin", PasswordHash: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveUser(User{Name: "admin", Role: "admin", PasswordHash: "y"}); err != nil {
		t.Fatal(err)
	}
	us, _ := s.Users()
	if len(us) != 1 || us[0].PasswordHash != "y" {
		t.Errorf("users: %+v", us)
	}
	fi, _ := os.Stat(filepath.Join(s.Dir, "users.toml"))
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("users.toml mode %v, want 0600", fi.Mode().Perm())
	}
}

func TestAdminWritesKeepAccounts(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	err := s.UpdateAccounts(func(a []Account, g []Group) ([]Account, []Group, error) {
		return append(a, Account{Name: "sam", UID: 1001, GID: 1001, SMB: true}), append(g, Group{Name: "family", GID: 1100}), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveUser(User{Name: "admin", Role: "admin", PasswordHash: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateUser("admin", func(u *User) error { u.TOTPSecret = "s"; return nil }); err != nil {
		t.Fatal(err)
	}
	a, g, err := s.Accounts()
	if err != nil || len(a) != 1 || a[0].Name != "sam" || !a[0].SMB || len(g) != 1 {
		t.Fatalf("accounts = %+v %+v %v", a, g, err)
	}
}
