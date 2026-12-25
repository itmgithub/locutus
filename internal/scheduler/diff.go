package scheduler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"notmi.nl/locutus/internal/borg"
	"notmi.nl/locutus/internal/models"
	"notmi.nl/locutus/internal/schedule"
)

// DiffRequest describes a comparison of two archives started by a user.
type DiffRequest struct {
	SystemID    int64
	Older       string
	Newer       string
	Username    string
	NotifyEmail string // where the output is mailed; "" is nowhere
	Lang        string // language of that mail; "" is the default language
}

// StartDiff begins comparing two archives of a client in the background.
func (s *Scheduler) StartDiff(req DiffRequest) (*models.Job, error) {
	if !borg.ValidArchiveName(req.Older) || !borg.ValidArchiveName(req.Newer) || req.Older == req.Newer {
		return nil, errors.New("a diff needs two different archives")
	}
	return s.start(&models.Job{SystemID: req.SystemID, Kind: models.JobDiff, Trigger: models.TriggerManual,
		Username: req.Username, Archive: req.Newer, BaseArchive: req.Older, NotifyEmail: req.NotifyEmail}, req.Lang)
}

// checkDiffPlan starts the scheduled diff of a client when it is due. While
// another job runs it waits, so a diff planned together with a backup
// includes that backup.
func (s *Scheduler) checkDiffPlan(p *models.BackupPlan, now time.Time) {
	if !p.DiffEnabled {
		return
	}
	if p.NextDiffAt.IsZero() {
		s.store.SetNextDiff(p.SystemID, schedule.NextRun(p.DiffSchedule, now))
		return
	}
	if p.NextDiffAt.After(now) || s.IsRunning(p.SystemID) {
		return
	}
	s.store.SetNextDiff(p.SystemID, schedule.NextRun(p.DiffSchedule, now))
	// Without archives: runDiff takes the last two.
	if _, err := s.start(&models.Job{SystemID: p.SystemID, Kind: models.JobDiff, Trigger: models.TriggerSchedule,
		NotifyEmail: p.DiffEmail}, ""); err != nil {
		log.Printf("scheduler: diff of system %d: %v", p.SystemID, err)
	}
}

// clientArchives lists the archives of a client, newest first.
func (s *Scheduler) clientArchives(ctx context.Context, sys *models.System, repo *borg.Repo) ([]borg.Archive, error) {
	all, err := s.borg.Archives(ctx, repo, sys.ArchiveGlob())
	if err != nil {
		return nil, fmt.Errorf("list the backups: %w", err)
	}
	var own []borg.Archive
	for _, a := range all {
		if strings.HasPrefix(a.Name, sys.ArchivePrefix+".") {
			own = append(own, a)
		}
	}
	return own, nil
}

// runDiff compares the archives of the job, or the last two of the client
// when the job has none.
func (s *Scheduler) runDiff(ctx context.Context, sys *models.System, repo *borg.Repo, job *models.Job, out *bytes.Buffer) (int, error) {
	if job.Archive == "" {
		list, err := s.clientArchives(ctx, sys, repo)
		if err != nil {
			return -1, err
		}
		if len(list) < 2 {
			fmt.Fprintf(out, "Nothing to compare: this client has %d backup(s), a diff needs two.\n", len(list))
			return borg.RCWarning, nil
		}
		job.Archive, job.BaseArchive = list[0].Name, list[1].Name
		if err := s.store.SetJobArchives(job.ID, job.Archive, job.BaseArchive); err != nil {
			return -1, err
		}
	}
	return s.borg.Diff(ctx, repo, job.BaseArchive, job.Archive, out)
}
