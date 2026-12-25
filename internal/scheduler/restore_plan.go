package scheduler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"notmi.nl/locutus/internal/borg"
	"notmi.nl/locutus/internal/models"
	"notmi.nl/locutus/internal/schedule"
)

// checkRestorePlan starts the scheduled restore of a client when it is due.
// While another job runs it waits, so a restore planned together with a
// backup restores from that backup.
func (s *Scheduler) checkRestorePlan(p *models.BackupPlan, now time.Time) {
	if !p.RestoreEnabled {
		return
	}
	if p.NextRestoreAt.IsZero() {
		s.store.SetNextRestore(p.SystemID, schedule.NextRun(p.RestoreSchedule, now))
		return
	}
	if p.NextRestoreAt.After(now) || s.IsRunning(p.SystemID) {
		return
	}
	s.store.SetNextRestore(p.SystemID, schedule.NextRun(p.RestoreSchedule, now))
	if err := s.startScheduledRestore(p); err != nil {
		log.Printf("scheduler: restore of system %d: %v", p.SystemID, err)
	}
}

func (s *Scheduler) startScheduledRestore(p *models.BackupPlan) error {
	if !borg.ValidDestination(p.RestoreDestination) {
		return fmt.Errorf("invalid destination %q", p.RestoreDestination)
	}
	// Without an archive: runScheduledRestore takes the last one.
	job := &models.Job{SystemID: p.SystemID, Kind: models.JobRestore, Trigger: models.TriggerSchedule,
		Paths: p.RestorePaths, Destination: p.RestoreDestination, Overwrite: p.RestoreOverwrite, NotifyEmail: p.RestoreEmail}
	if p.RestoreTargetID != 0 {
		// A deleted target keeps only its name in the job. The job then fails,
		// which is visible in the logging and the mail; it never falls back to
		// the Locutus container.
		job.TargetName = p.RestoreTargetName
		target, err := s.store.GetSystem(p.RestoreTargetID)
		switch {
		case err == nil:
			job.TargetID, job.TargetName = target.ID, target.Name
		case !errors.Is(err, models.ErrNotFound):
			return err
		case job.TargetName == "":
			return errors.New("the restore target no longer exists")
		}
	}
	_, err := s.start(job, "")
	return err
}

// runScheduledRestore restores the paths of the job from the last backup of
// the client. Paths that are not in that backup are reported; the rest is
// still restored.
func (s *Scheduler) runScheduledRestore(ctx context.Context, sys *models.System, repo *borg.Repo, job *models.Job, out *bytes.Buffer) (int, error) {
	list, err := s.clientArchives(ctx, sys, repo)
	if err != nil {
		return -1, err
	}
	if len(list) == 0 {
		return -1, errors.New("this client has no backups yet")
	}
	job.Archive = list[0].Name
	if err := s.store.SetJobArchives(job.ID, job.Archive, ""); err != nil {
		return -1, err
	}
	tree, err := s.borg.Tree(ctx, repo, job.Archive)
	if err != nil {
		return -1, err
	}
	var found, missing []string
	for _, p := range job.Paths {
		if _, ok := tree.Lookup(p); ok {
			found = append(found, p)
		} else {
			missing = append(missing, p)
			fmt.Fprintf(out, "Warning: /%s is not in backup %s\n", p, job.Archive)
		}
	}
	if len(found) == 0 {
		return -1, errors.New("none of the files and directories are in the last backup")
	}
	job.Paths = found
	rc, err := s.runRestore(ctx, repo, job, out)
	if err == nil && rc == borg.RCSuccess && len(missing) > 0 {
		rc = borg.RCWarning
	}
	return rc, err
}
