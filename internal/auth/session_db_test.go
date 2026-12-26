package auth

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestSessionsSurviveARestart(t *testing.T) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	a := &Sessions{DB: db}
	tok, _ := a.New("admin", RoleAdmin, now)
	old, _ := a.New("admin", RoleAdmin, now.Add(-13*time.Hour)) // idle too long by the next start
	other, _ := a.New("sam", RoleUser, now)

	// nothing in the database can be used as a token
	var n int
	db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE hash IN (?, ?, ?)`, tok, old, other).Scan(&n)
	if n != 0 {
		t.Fatal("a token is stored as it is")
	}

	b := &Sessions{DB: db} // packratd restarted
	if s, ok := b.Get(tok, now.Add(time.Minute)); !ok || s.User != "admin" {
		t.Fatalf("session lost over a restart: %+v %v", s, ok)
	}
	if _, ok := b.Get(old, now.Add(time.Minute)); ok {
		t.Error("an idle session came back")
	}
	b.Delete(tok) // logout
	b.DeleteUser("sam")
	c := &Sessions{DB: db}
	if _, ok := c.Get(tok, now.Add(2*time.Minute)); ok {
		t.Error("a logged-out session came back after a restart")
	}
	if _, ok := c.Get(other, now.Add(2*time.Minute)); ok {
		t.Error("a password change didn't end the user's sessions for good")
	}
	db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n)
	if n != 0 {
		t.Errorf("%d sessions left", n)
	}
}

// Sessions keep their role over a restart; a database from before roles
// were recorded gets the column, its sessions with no role (#156).
func TestSessionRoles(t *testing.T) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	// the table as it was before roles
	if _, err := db.Exec(`CREATE TABLE sessions (hash TEXT PRIMARY KEY, user TEXT NOT NULL, created INTEGER NOT NULL, seen INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	legacy := "legacy-token"
	db.Exec(`INSERT INTO sessions VALUES (?, 'robin', ?, ?)`, tokenHash(legacy), now.Unix(), now.Unix())

	a := &Sessions{DB: db}
	if s, ok := a.Get(legacy, now); !ok || s.Role != "" {
		t.Fatalf("legacy session: %+v %v", s, ok)
	}
	a.SetRole(legacy, RoleUser)
	a.SetRole(legacy, RoleAdmin) // pinned once: not changed again
	admin, _ := a.New("robin", RoleAdmin, now)
	user, _ := a.New("robin", RoleUser, now)

	b := &Sessions{DB: db} // restarted
	for tok, want := range map[string]string{legacy: RoleUser, admin: RoleAdmin, user: RoleUser} {
		if s, ok := b.Get(tok, now); !ok || s.Role != want {
			t.Errorf("after a restart: %+v %v, want role %s", s, ok, want)
		}
	}
	b.DeleteRole("robin", RoleUser)
	c := &Sessions{DB: db}
	if _, ok := c.Get(admin, now); !ok {
		t.Error("ending robin's share-user sessions ended the admin robin's")
	}
	for _, tok := range []string{legacy, user} {
		if _, ok := c.Get(tok, now); ok {
			t.Error("a share-user session survived DeleteRole")
		}
	}
}
