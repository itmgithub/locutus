package controllers

import (
	"net/http"
	"path"
	"strings"
	"time"

	"notmi.nl/locutus/internal/borg"
	"notmi.nl/locutus/internal/models"
	"notmi.nl/locutus/internal/schedule"
	"notmi.nl/locutus/internal/views"
)

type restorePlanData struct {
	System   *models.System
	Plan     *models.BackupPlan
	Schedule scheduleEditor
	Notify   notifyField
	// Targets are the clients the user may restore to. TargetHidden: the
	// stored target is not one of them (not assigned to this user, restores
	// switched off, or deleted); its name is not shown.
	Targets      []*models.System
	TargetHidden bool
	Paths        string // as typed, one absolute path per line
}

func (a *App) renderRestorePlan(w http.ResponseWriter, r *http.Request, status int, s *models.System, p *models.BackupPlan,
	preset schedule.Preset, paths string, errs []string) {
	targets, err := a.restoreTargets(r)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	data := restorePlanData{System: s, Plan: p, Schedule: a.newScheduleEditor(r, s.ID, "restore", preset),
		Notify: a.notifyField(r), Targets: targets, Paths: paths,
		TargetHidden: p.RestoreTargetID != 0 && findSystem(targets, p.RestoreTargetID) == nil}
	a.render(w, r, status, "restore_schedule", &views.Page{Title: a.t(r, "plan.restore_title", s.Name), Data: data, Errors: errs})
}

func findSystem(list []*models.System, id int64) *models.System {
	for _, s := range list {
		if s.ID == id {
			return s
		}
	}
	return nil
}

func (a *App) restorePlanForm(w http.ResponseWriter, r *http.Request) {
	s, p := a.loadPlan(w, r)
	if s == nil {
		return
	}
	var lines []string
	for _, rp := range p.RestorePaths {
		lines = append(lines, "/"+rp)
	}
	a.renderRestorePlan(w, r, http.StatusOK, s, p, schedule.Detect(p.RestoreSchedule), strings.Join(lines, "\n"), nil)
}

// archivePaths converts absolute paths to paths in an archive, without
// duplicates. invalid are the ones that cannot be used.
func archivePaths(lines []string) (paths, invalid []string) {
	seen := map[string]bool{}
	for _, l := range lines {
		p := strings.TrimPrefix(path.Clean(l), "/")
		// Names are never passed to a shell; only the format is checked here.
		if !strings.HasPrefix(l, "/") || p == "" || strings.ContainsAny(l, "\r\x00") {
			invalid = append(invalid, l)
			continue
		}
		if !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	return paths, invalid
}

// restorePlanSubmit stores what is restored from the last backup, where to
// and when.
func (a *App) restorePlanSubmit(w http.ResponseWriter, r *http.Request) {
	s, p := a.loadPlan(w, r)
	if s == nil {
		return
	}
	targets, err := a.restoreTargets(r)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	var errs []string
	p.RestoreEnabled = r.FormValue("restore_enabled") == "1"
	p.RestoreOverwrite = r.FormValue("overwrite") == "1"
	var invalid []string
	p.RestorePaths, invalid = archivePaths(parseLines(r.FormValue("paths")))
	for _, l := range invalid {
		errs = append(errs, a.t(r, "error.restore_path_invalid", l))
	}
	if p.RestoreEnabled && len(p.RestorePaths) == 0 && len(invalid) == 0 {
		errs = append(errs, a.t(r, "error.restore_paths_required"))
	}

	// Only a target the user may restore to can be chosen. The stored target
	// of somebody else may stay in a schedule that is switched off, but never
	// in one that runs: this user could then write to a client that is not
	// assigned to them.
	local := false
	id := formID(r, "target")
	target := findSystem(targets, id)
	switch {
	case r.FormValue("target") == "0":
		p.RestoreTargetID, p.RestoreTargetName, local = 0, "", true
	case target != nil:
		p.RestoreTargetID, p.RestoreTargetName, local = target.ID, target.Name, !target.IsRemote()
	case p.RestoreEnabled || p.RestoreTargetID == 0:
		errs = append(errs, a.t(r, "error.restore_target_required"))
	}
	p.RestoreDestination = formText(r, "destination")
	if p.RestoreDestination != "" {
		p.RestoreDestination = path.Clean(p.RestoreDestination)
	}
	switch {
	case p.RestoreDestination == "" && !p.RestoreEnabled: // may be filled in later
	case !borg.ValidDestination(p.RestoreDestination):
		errs = append(errs, a.t(r, "restore.destination_invalid"))
	case local && a.borg.LocalTarget().Refused(path.Join(p.RestoreDestination, "x")) != "":
		errs = append(errs, a.t(r, "restore.destination_protected", p.RestoreDestination))
	}
	if a.store.MailConfigured() {
		if email, ok := a.notifyEmail(r); ok {
			p.RestoreEmail = email
		} else {
			p.RestoreEmail = r.FormValue("notify_email")
			errs = append(errs, a.t(r, "error.email_invalid"))
		}
	}
	preset, expr, err := presetFromForm(r, "restore")
	if err != nil {
		errs = append(errs, a.t(r, "error.schedule_invalid"))
	}
	if len(errs) > 0 {
		a.renderRestorePlan(w, r, http.StatusUnprocessableEntity, s, p, preset, r.FormValue("paths"), errs)
		return
	}
	p.RestoreSchedule = expr
	p.NextRestoreAt = time.Time{}
	if p.RestoreEnabled {
		p.NextRestoreAt = schedule.NextRun(p.RestoreSchedule, time.Now())
	}
	a.audit(r, "restore schedule of client %q (id %d) saved: enabled %v, target id %d, destination %q", s.Name, s.ID,
		p.RestoreEnabled, p.RestoreTargetID, p.RestoreDestination)
	a.savePlan(w, r, s, p, "plan.restore_saved")
}
