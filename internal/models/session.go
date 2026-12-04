package models

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

// Sessions are stored by the SHA-256 hash of their token, so that a copy of
// the database cannot be used to take over a session. The browser holds the
// token itself.
func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// CreateSession stores a new session token for a user. The session ends
// after idle without any request.
func (s *Store) CreateSession(token string, userID int64, idle time.Duration) error {
	_, err := s.db.Exec(`INSERT INTO sessions (token, user_id, expires_at) VALUES (?, ?, ?)`,
		tokenHash(token), userID, time.Now().Add(idle).Unix())
	return err
}

// SessionUser returns the user of a valid, non-expired session and extends
// the session to idle from now. A user of an identity provider that has been
// disabled no longer has a valid session.
func (s *Store) SessionUser(token string, idle time.Duration) (*User, error) {
	h := tokenHash(token)
	u, err := scanUser(s.db.QueryRow(`SELECT `+userColumns+userFrom+`
		JOIN sessions s ON s.user_id = u.id WHERE s.token = ? AND s.expires_at > ?
		AND (u.provider_id IS NULL OR p.enabled = 1)`, h, now()))
	if err != nil {
		return nil, err
	}
	// Written at most once a minute per session, not on every request.
	until := time.Now().Add(idle).Unix()
	_, err = s.db.Exec(`UPDATE sessions SET expires_at = ? WHERE token = ? AND expires_at < ?`, until, h, until-60)
	return u, err
}

// DeleteSession removes a session (logout).
func (s *Store) DeleteSession(token string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token = ?`, tokenHash(token))
	return err
}

// DeleteUserSessions logs a user out everywhere, except in the session
// with token keep (when not empty).
func (s *Store) DeleteUserSessions(userID int64, keep string) error {
	k := ""
	if keep != "" {
		k = tokenHash(keep)
	}
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id = ? AND token != ?`, userID, k)
	return err
}

// AuthState holds the state of a pending OIDC or SAML login.
type AuthState struct {
	State      string
	ProviderID int64
	Nonce      string
	RequestID  string
}

// CreateAuthState stores a pending external login.
func (s *Store) CreateAuthState(st AuthState, ttl time.Duration) error {
	_, err := s.db.Exec(`INSERT INTO auth_states (state, provider_id, nonce, request_id, expires_at) VALUES (?, ?, ?, ?, ?)`,
		st.State, st.ProviderID, st.Nonce, st.RequestID, time.Now().Add(ttl).Unix())
	return err
}

// ConsumeAuthState returns and deletes a pending external login.
func (s *Store) ConsumeAuthState(state string) (*AuthState, error) {
	var st AuthState
	err := s.db.QueryRow(`SELECT state, provider_id, nonce, request_id FROM auth_states WHERE state = ? AND expires_at > ?`,
		state, now()).Scan(&st.State, &st.ProviderID, &st.Nonce, &st.RequestID)
	if err != nil {
		return nil, notFound(err)
	}
	_, err = s.db.Exec(`DELETE FROM auth_states WHERE state = ?`, state)
	return &st, err
}

// PurgeExpired removes expired sessions and pending logins. Sessions from
// before v1.4, stored with the token itself instead of its hash (64 hex
// characters), can no longer be used and are removed as well.
func (s *Store) PurgeExpired() error {
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE expires_at <= ? OR length(token) != 64`, now()); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM auth_states WHERE expires_at <= ?`, now())
	return err
}
