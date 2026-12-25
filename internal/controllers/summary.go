package controllers

import (
	"net/http"
	"time"

	"notmi.nl/locutus/internal/schedule"
)

func (a *App) summaryPlanForm(w http.ResponseWriter, r *http.Request) {
	if s, p := a.loadPlan(w, r); s != nil {
		a.renderPlan(w, r, http.StatusOK, "summary_schedule", s, p, schedule.Detect(p.SummarySchedule), nil)
	}
}

// summaryPlanSubmit stores when a summary of the backups is mailed.
func (a *App) summaryPlanSubmit(w http.ResponseWriter, r *http.Request) {
	s, p := a.loadPlan(w, r)
	if s == nil {
		return
	}
	var errs []string
	wasEnabled := p.SummaryEnabled
	p.SummaryEnabled = r.FormValue("summary_enabled") == "1"
	if a.store.MailConfigured() {
		email, ok := a.notifyEmail(r)
		switch {
		case !ok:
			p.SummaryEmail = r.FormValue("notify_email")
			errs = append(errs, a.t(r, "error.email_invalid"))
		case email == "" && p.SummaryEnabled:
			p.SummaryEmail = ""
			errs = append(errs, a.t(r, "error.summary_email_required"))
		default:
			p.SummaryEmail = email
		}
	} else if p.SummaryEnabled && !wasEnabled {
		errs = append(errs, a.t(r, "plan.summary_no_mail"))
	}
	preset, expr, err := presetFromForm(r, "summary")
	if err != nil {
		errs = append(errs, a.t(r, "error.schedule_invalid"))
	}
	if len(errs) > 0 {
		a.renderPlan(w, r, http.StatusUnprocessableEntity, "summary_schedule", s, p, preset, errs)
		return
	}
	// SummarySince stays: also after a pause, a summary covers everything
	// since the previous one.
	p.SummarySchedule = expr
	p.NextSummaryAt, p.SummaryError = time.Time{}, ""
	if p.SummaryEnabled {
		p.NextSummaryAt = schedule.NextRun(p.SummarySchedule, time.Now())
	}
	a.savePlan(w, r, s, p, "plan.summary_saved")
}
