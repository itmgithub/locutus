package controllers

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"itmon.nl/locutus/internal/config"
	"itmon.nl/locutus/internal/db"
	"itmon.nl/locutus/internal/i18n"
	"itmon.nl/locutus/internal/models"
	"itmon.nl/locutus/internal/views"
)

func TestSettings(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store := models.NewStore(database, nil)
	u, err := store.CreateLocalUser("admin", "", "", "", models.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateSession("session-token", u.ID, time.Hour); err != nil {
		t.Fatal(err)
	}
	tr, _ := i18n.New("en")
	renderer, err := views.New(tr, "test", "test")
	if err != nil {
		t.Fatal(err)
	}
	h := New(&config.Config{}, store, renderer, tr, nil, nil).Routes()
	const csrf = "0123456789abcdefghijklmnop"
	do := func(method, target string, form url.Values) *httptest.ResponseRecorder {
		var body *strings.Reader
		if form != nil {
			form.Set("csrf", csrf)
			body = strings.NewReader(form.Encode())
		} else {
			body = strings.NewReader("")
		}
		r := httptest.NewRequest(method, target, body)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Accept-Language", "en")
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: "session-token"})
		r.AddCookie(&http.Cookie{Name: csrfCookie, Value: csrf})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	if w := do("GET", "/admin/systems", nil); !strings.Contains(w.Body.String(), "There are no clients yet") {
		t.Fatal("list view must be the default")
	}
	if w := do("POST", "/settings", url.Values{"lang": {"nl"}, "systems_view": {"diagram"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("save settings: status %d", w.Code)
	}
	got, err := store.GetUser(u.ID)
	if err != nil || got.Language != "nl" || got.SystemsView != models.ViewDiagram {
		t.Fatalf("settings not stored: %+v %v", got, err)
	}
	// The language of the user goes before the browser; the diagram is now
	// the default view, and ?view=list still shows the list.
	w := do("GET", "/admin/systems", nil)
	if !strings.Contains(w.Body.String(), `lang="nl"`) || !strings.Contains(w.Body.String(), `<a href="/admin/systems?view=diagram" aria-current="page">`) {
		t.Error("settings are not applied to the systems page")
	}
	if w := do("GET", "/admin/systems?view=list", nil); strings.Contains(w.Body.String(), `?view=diagram" aria-current`) {
		t.Error("?view=list must show the list")
	}
	if w := do("GET", "/account", nil); w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/settings" {
		t.Errorf("/account: %d %s", w.Code, w.Header().Get("Location"))
	}
}
