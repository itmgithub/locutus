package controllers

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"itmon.nl/locutus/internal/config"
	"itmon.nl/locutus/internal/db"
	"itmon.nl/locutus/internal/i18n"
	"itmon.nl/locutus/internal/models"
	"itmon.nl/locutus/internal/views"
)

func testHandler(t *testing.T) http.Handler {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	store := models.NewStore(database, nil)
	if _, err := store.CreateLocalUser("admin", "", "", "", models.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	tr, err := i18n.New("en")
	if err != nil {
		t.Fatal(err)
	}
	renderer, err := views.New(tr, "test", "test")
	if err != nil {
		t.Fatal(err)
	}
	return New(&config.Config{}, store, renderer, tr, nil, nil).Routes()
}

func TestSecurityHeaders(t *testing.T) {
	h := testHandler(t)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/login", nil))
	for name, want := range map[string]string{
		"Cache-Control":              "no-store",
		"X-Frame-Options":            "DENY",
		"X-Content-Type-Options":     "nosniff",
		"Cross-Origin-Opener-Policy": "same-origin",
	} {
		if got := w.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "base-uri 'none'") {
		t.Errorf("CSP without base-uri: %q", csp)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/static/app.js", nil))
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "" {
		t.Errorf("static file: status %d, Cache-Control %q", w.Code, w.Header().Get("Cache-Control"))
	}
}

func TestCSRF(t *testing.T) {
	h := testHandler(t)
	login := func(csrfField, fetchSite string) int {
		form := url.Values{"username": {"admin"}, "password": {"wrong password"}, "csrf": {csrfField}}
		r := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(&http.Cookie{Name: csrfCookie, Value: "0123456789abcdefghijklmnop"})
		if fetchSite != "" {
			r.Header.Set("Sec-Fetch-Site", fetchSite)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if got := login("0123456789abcdefghijklmnop", "same-origin"); got != http.StatusUnauthorized {
		t.Errorf("same-origin with token: status %d, want 401 (login failed)", got)
	}
	if got := login("wrong", "same-origin"); got != http.StatusForbidden {
		t.Errorf("wrong token: status %d, want 403", got)
	}
	if got := login("0123456789abcdefghijklmnop", "cross-site"); got != http.StatusForbidden {
		t.Errorf("cross-site with token: status %d, want 403", got)
	}
	// After the free attempts a wrong password locks the username, also
	// with the right token.
	for i := 0; i < loginFreeAttempts; i++ {
		login("0123456789abcdefghijklmnop", "same-origin")
	}
	if got := login("0123456789abcdefghijklmnop", "same-origin"); got != http.StatusTooManyRequests {
		t.Errorf("after failed attempts: status %d, want 429", got)
	}
	// The IdP posts the SAML response from another site.
	r := httptest.NewRequest("POST", "/auth/saml/1/acs", strings.NewReader("RelayState=x"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code == http.StatusForbidden {
		t.Errorf("SAML ACS must accept cross-site posts, got %d", w.Code)
	}
}
