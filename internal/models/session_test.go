package models

import (
	"path/filepath"
	"testing"
	"time"

	"itmon.nl/locutus/internal/db"
)

func TestSessions(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	st := NewStore(database, nil)
	local, err := st.CreateLocalUser("admin", "", "", "hash", RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO identity_providers (id, type, name, enabled, config, created_at) VALUES (1, 'oidc', 'idp', 1, '', 0)`); err != nil {
		t.Fatal(err)
	}
	ext, err := st.UpsertExternalUser(1, "sub", "ext", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []struct {
		token string
		user  int64
	}{{"a1", local.ID}, {"a2", local.ID}, {"e1", ext.ID}} {
		if err := st.CreateSession(s.token, s.user, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	valid := func(token string) bool {
		_, err := st.SessionUser(token, time.Hour)
		return err == nil
	}
	if !valid("a1") || !valid("a2") || !valid("e1") {
		t.Fatal("new sessions must be valid")
	}

	// A password change ends the other sessions of the user only.
	if err := st.DeleteUserSessions(local.ID, "a1"); err != nil {
		t.Fatal(err)
	}
	if !valid("a1") || valid("a2") || !valid("e1") {
		t.Error("DeleteUserSessions with keep: want a1 and e1 valid, a2 gone")
	}
	if err := st.DeleteUserSessions(local.ID, ""); err != nil {
		t.Fatal(err)
	}
	if valid("a1") {
		t.Error("DeleteUserSessions without keep must end all sessions")
	}

	// Users of a disabled identity provider are logged out.
	if _, err := database.Exec(`UPDATE identity_providers SET enabled = 0 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if valid("e1") {
		t.Error("session of a user of a disabled provider must not be valid")
	}

	// Only the hash of a token is stored; an old plain token is purged.
	var stored string
	database.QueryRow(`SELECT token FROM sessions LIMIT 1`).Scan(&stored)
	if stored == "" || stored == "e1" || len(stored) != 64 {
		t.Errorf("stored token %q is not a SHA-256 hash", stored)
	}
	database.Exec(`INSERT INTO sessions (token, user_id, expires_at) VALUES ('plain-old-token', ?, ?)`, local.ID, time.Now().Add(time.Hour).Unix())
	if err := st.PurgeExpired(); err != nil {
		t.Fatal(err)
	}
	var n int
	database.QueryRow(`SELECT COUNT(*) FROM sessions WHERE token = 'plain-old-token'`).Scan(&n)
	if n != 0 {
		t.Error("session with a plain token must be purged")
	}
}

func TestSessionIdleTimeout(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	st := NewStore(database, nil)
	u, err := st.CreateLocalUser("u", "", "", "hash", RoleViewer)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession("tok", u.ID, 30*time.Minute); err != nil {
		t.Fatal(err)
	}
	expires := func() int64 {
		var e int64
		database.QueryRow(`SELECT expires_at FROM sessions`).Scan(&e)
		return e
	}
	// Pretend the session was last used 10 minutes ago.
	database.Exec(`UPDATE sessions SET expires_at = expires_at - 600`)
	before := expires()
	if _, err := st.SessionUser("tok", 30*time.Minute); err != nil {
		t.Fatal(err)
	}
	if after := expires(); after < before+590 {
		t.Errorf("activity must extend the session: %d -> %d", before, after)
	}
	// An idle session has expired.
	database.Exec(`UPDATE sessions SET expires_at = ?`, time.Now().Add(-time.Second).Unix())
	if _, err := st.SessionUser("tok", 30*time.Minute); err == nil {
		t.Error("expired session must not be valid")
	}
}
