package controllers

import (
	"net/http"

	"itmon.nl/locutus/internal/auth"
	"itmon.nl/locutus/internal/i18n"
	"itmon.nl/locutus/internal/mail"
	"itmon.nl/locutus/internal/models"
	"itmon.nl/locutus/internal/views"
)

// The settings page: every user chooses the language and the default view of
// the systems page; local users also change their password and email
// address there (users of an identity provider get those from the provider).

func (a *App) renderSettings(w http.ResponseWriter, r *http.Request, status int, errs []string) {
	a.render(w, r, status, "settings", &views.Page{Title: a.t(r, "settings.title"), Errors: errs})
}

func (a *App) settingsForm(w http.ResponseWriter, r *http.Request) {
	a.renderSettings(w, r, http.StatusOK, nil)
}

// settingsSubmit stores the language and the default systems view.
func (a *App) settingsSubmit(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	lang := r.FormValue("lang")
	if lang != "" && !a.tr.Has(lang) {
		lang = ""
	}
	view := ""
	if r.FormValue("systems_view") == models.ViewDiagram {
		view = models.ViewDiagram
	}
	if err := a.store.SetUserSettings(u.ID, lang, view); err != nil {
		a.serverError(w, r, err)
		return
	}
	// The confirmation is shown in the language just chosen.
	r = i18n.WithLanguage(r, lang)
	a.flash(w, r, "success", "settings.saved")
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

// passwordSubmit lets a local user change the own password. The other
// sessions of the user are ended.
func (a *App) passwordSubmit(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !u.IsLocal() {
		http.Redirect(w, r, "/settings", http.StatusSeeOther)
		return
	}
	errs := validatePassword(r.FormValue("password"), r.FormValue("password2"))
	if !auth.CheckPassword(u.PasswordHash, r.FormValue("current")) {
		errs = append([]string{"error.current_password"}, errs...)
	}
	if len(errs) > 0 {
		a.renderSettings(w, r, http.StatusUnprocessableEntity, a.translateAll(r, errs))
		return
	}
	hash, err := auth.HashPassword(r.FormValue("password"))
	if err == nil {
		err = a.store.SetUserPassword(u.ID, hash)
	}
	if err == nil {
		// Other sessions, for example on a lost device, are ended.
		err = a.store.DeleteUserSessions(u.ID, sessionToken(r))
	}
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	a.audit(r, "own password changed")
	a.flash(w, r, "success", "account.changed")
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

// emailSubmit lets a local user change the own email address, to which the
// output of the jobs they start is mailed by default.
func (a *App) emailSubmit(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !u.IsLocal() {
		http.Redirect(w, r, "/settings", http.StatusSeeOther)
		return
	}
	email := formText(r, "email")
	if email != "" {
		addr, err := mail.ParseAddress(email)
		if err != nil {
			a.renderSettings(w, r, http.StatusUnprocessableEntity, []string{a.t(r, "error.email_invalid")})
			return
		}
		email = addr
	}
	if err := a.store.SetUserEmail(u.ID, email); err != nil {
		a.serverError(w, r, err)
		return
	}
	a.flash(w, r, "success", "account.email_changed")
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

// systemsView returns the view of a systems page: the one in the URL
// (?view=diagram or ?view=list), else the default chosen by the user.
func systemsView(r *http.Request) string {
	switch r.URL.Query().Get("view") {
	case models.ViewDiagram:
		return models.ViewDiagram
	case "list":
		return ""
	}
	if u := currentUser(r); u != nil {
		return u.SystemsView
	}
	return ""
}
