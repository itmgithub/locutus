package controllers

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"notmi.nl/locutus/internal/borg"
	"notmi.nl/locutus/internal/models"
	"notmi.nl/locutus/internal/schedule"
	"notmi.nl/locutus/internal/scheduler"
	"notmi.nl/locutus/internal/views"
)

func (a *App) diffPlanForm(w http.ResponseWriter, r *http.Request) {
	if s, p := a.loadPlan(w, r); s != nil {
		a.renderPlan(w, r, http.StatusOK, "diff_schedule", s, p, schedule.Detect(p.DiffSchedule), nil)
	}
}

// diffPlanSubmit stores when the last two backups are compared.
func (a *App) diffPlanSubmit(w http.ResponseWriter, r *http.Request) {
	s, p := a.loadPlan(w, r)
	if s == nil {
		return
	}
	var errs []string
	p.DiffEnabled = r.FormValue("diff_enabled") == "1"
	if a.store.MailConfigured() {
		if email, ok := a.notifyEmail(r); ok {
			p.DiffEmail = email
		} else {
			p.DiffEmail = r.FormValue("notify_email")
			errs = append(errs, a.t(r, "error.email_invalid"))
		}
	}
	preset, expr, err := presetFromForm(r, "diff")
	if err != nil {
		errs = append(errs, a.t(r, "error.schedule_invalid"))
	}
	if len(errs) > 0 {
		a.renderPlan(w, r, http.StatusUnprocessableEntity, "diff_schedule", s, p, preset, errs)
		return
	}
	p.DiffSchedule = expr
	p.NextDiffAt = time.Time{}
	if p.DiffEnabled {
		p.NextDiffAt = schedule.NextRun(p.DiffSchedule, time.Now())
	}
	a.savePlan(w, r, s, p, "plan.diff_saved")
}

type diffData struct {
	System     *models.System
	Archives   []borg.Archive // newest first
	ArchiveErr string
	Older      string // the chosen archives
	Newer      string
	Notify     notifyField
	Email      string
}

// diffArchives lists the archives of a client for the diff page.
func (a *App) diffArchives(r *http.Request, s *models.System) ([]borg.Archive, error) {
	repo, err := scheduler.RepoFor(a.store, repositoryOf(s))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), borgTimeout)
	defer cancel()
	return a.borg.Archives(ctx, repo, s.ArchiveGlob())
}

// diffForm lets the user choose two backups of a client to compare; the last
// two are filled in.
func (a *App) diffForm(w http.ResponseWriter, r *http.Request) {
	s := a.planClient(w, r)
	if s == nil {
		return
	}
	notify := a.notifyField(r)
	data := diffData{System: s, Notify: notify, Email: notify.Default}
	var err error
	if data.Archives, err = a.diffArchives(r, s); err != nil {
		log.Printf("list archives of %s: %v", s.Name, err)
		data.ArchiveErr = err.Error()
	}
	if len(data.Archives) >= 2 {
		data.Newer, data.Older = data.Archives[0].Name, data.Archives[1].Name
	}
	a.render(w, r, http.StatusOK, "diff", &views.Page{Title: a.t(r, "diff.title", s.Name), Data: data})
}

// orderArchives looks up two chosen archives in list (newest first) and
// returns them as older and newer, whatever the order they were chosen in.
func orderArchives(list []borg.Archive, x, y string) (older, newer string, ok bool) {
	if x == y {
		return "", "", false
	}
	for _, ar := range list {
		if ar.Name != x && ar.Name != y {
			continue
		}
		if newer == "" {
			newer = ar.Name
		} else {
			return ar.Name, newer, true
		}
	}
	return "", "", false
}

// diffSubmit starts comparing the two chosen backups.
func (a *App) diffSubmit(w http.ResponseWriter, r *http.Request) {
	s := a.planClient(w, r)
	if s == nil {
		return
	}
	data := diffData{System: s, Older: r.FormValue("older"), Newer: r.FormValue("newer"),
		Notify: a.notifyField(r), Email: r.FormValue("notify_email")}
	var err error
	if data.Archives, err = a.diffArchives(r, s); err != nil {
		log.Printf("list archives of %s: %v", s.Name, err)
		data.ArchiveErr = err.Error()
		a.render(w, r, http.StatusBadGateway, "diff", &views.Page{Title: a.t(r, "diff.title", s.Name), Data: data})
		return
	}
	var errs []string
	older, newer, ok := orderArchives(data.Archives, data.Older, data.Newer)
	if !ok {
		errs = append(errs, a.t(r, "error.diff_archives"))
	}
	email, ok := a.notifyEmail(r)
	if !ok {
		errs = append(errs, a.t(r, "error.email_invalid"))
	}
	if len(errs) == 0 {
		var job *models.Job
		job, err = a.sched.StartDiff(scheduler.DiffRequest{SystemID: s.ID, Older: older, Newer: newer,
			Username: currentUser(r).Username, NotifyEmail: email, Lang: a.tr.Language(r)})
		if err == nil {
			http.Redirect(w, r, "/systems/"+itoa(s.ID)+"/jobs/"+itoa(job.ID), http.StatusSeeOther)
			return
		}
		if !errors.Is(err, scheduler.ErrBusy) {
			a.serverError(w, r, err)
			return
		}
		errs = append(errs, a.t(r, "error.job_running"))
	}
	a.render(w, r, http.StatusUnprocessableEntity, "diff",
		&views.Page{Title: a.t(r, "diff.title", s.Name), Data: data, Errors: errs})
}
