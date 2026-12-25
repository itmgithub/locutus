package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"notmi.nl/locutus/internal/mail"
	"notmi.nl/locutus/internal/models"
	"notmi.nl/locutus/internal/schedule"
	"notmi.nl/locutus/internal/tlsutil"
)

// Limits of the summary mail. Many mail providers refuse large messages, so
// it stays below 5 MB as it is sent (encoded, with headers).
const (
	maxSummaryBody   = 4_900_000 // encoded bytes
	maxSummaryRows   = 1000      // lines in the overview
	maxSummaryOutput = 16 * 1024 // output per backup
)

// summaryRetry is when a summary that could not be mailed is tried again.
const summaryRetry = time.Hour

// checkSummaryPlan mails the summary of the backups of a client when it is
// due. It is not a job: it does not use the repository, so it neither waits
// for a running job nor holds one up.
func (s *Scheduler) checkSummaryPlan(p *models.BackupPlan, now time.Time) {
	if !p.SummaryEnabled {
		return
	}
	next := schedule.NextRun(p.SummarySchedule, now)
	if p.NextSummaryAt.IsZero() {
		s.store.SetNextSummary(p.SystemID, next)
		return
	}
	if p.NextSummaryAt.After(now) {
		return
	}
	// Until the mail has been sent (at most a few minutes) the next try is
	// already planned, so a slow mail server never gets it twice.
	retry := now.Add(summaryRetry)
	if !next.IsZero() && next.Before(retry) {
		retry = next
	}
	if err := s.store.SetNextSummary(p.SystemID, retry); err != nil {
		log.Printf("scheduler: summary of system %d: %v", p.SystemID, err)
		return
	}
	s.mu.Lock()
	ctx := s.ctx
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		// The current second is left for the next summary: a backup could
		// still finish in it.
		until := now.Add(-time.Second)
		if err := s.sendSummary(context.WithoutCancel(ctx), p, until); err != nil {
			log.Printf("scheduler: mail the summary of system %d: %v", p.SystemID, err)
			// The period is kept, so the next summary includes these backups.
			if err := s.store.SetSummaryError(p.SystemID, err.Error()); err != nil {
				log.Printf("scheduler: summary of system %d: %v", p.SystemID, err)
			}
			return
		}
		if err := s.store.SummarySent(p.SystemID, until, next); err != nil {
			log.Printf("scheduler: summary of system %d: %v", p.SystemID, err)
		}
	}()
}

// sendSummary mails the backups that finished after p.SummarySince, up to and
// including until. The first summary only has the last backup.
func (s *Scheduler) sendSummary(ctx context.Context, p *models.BackupPlan, until time.Time) error {
	cfg, err := s.store.MailConfig()
	if err != nil {
		return err
	}
	if !cfg.Configured() {
		return errors.New("no mail server is configured")
	}
	to, err := mail.ParseAddresses(p.SummaryEmail)
	if err != nil || len(to) == 0 {
		return fmt.Errorf("invalid address %q", p.SummaryEmail)
	}
	sys, err := s.store.GetSystem(p.SystemID)
	if err != nil {
		return err
	}
	jobs, err := s.store.ListFinishedBackups(p.SystemID, p.SummarySince, until)
	if err != nil {
		return err
	}
	if p.SummarySince.IsZero() && len(jobs) > 1 {
		jobs = jobs[:1]
	}
	msg, err := s.summaryMail(sys.Name, jobs, p.SummarySince, until, "")
	if err != nil {
		return err
	}
	msg.To = to
	cfg.RootCAs = tlsutil.DefaultRootCAs()
	return mail.Send(ctx, cfg, msg)
}

// summaryMail builds the summary of jobs (newest first, without output):
// totals, a line per backup, and then the output, first of the backups that
// did not succeed. What does not fit is left out, oldest successful backups
// first, and the mail says so.
func (s *Scheduler) summaryMail(system string, jobs []*models.Job, since, until time.Time, lang string) (mail.Message, error) {
	t := func(key string, args ...any) string { return s.tr.T(lang, key, args...) }
	var problems, good []*models.Job
	count := map[string]int{}
	for _, j := range jobs {
		count[j.Status]++
		if j.Status == models.StatusSuccess {
			good = append(good, j)
		} else {
			problems = append(problems, j)
		}
	}
	totals := t("mail.summary.totals", len(jobs), count[models.StatusSuccess], count[models.StatusWarning], count[models.StatusFailed])

	var b strings.Builder
	size := 0
	write := func(text string) {
		b.WriteString(text)
		size += mail.EncodedSize(text)
	}
	heading := func(text string) { write(fmt.Sprintf("\n%s\n%s\n", text, strings.Repeat("=", len([]rune(text))))) }

	period := t("mail.summary.first")
	if !since.IsZero() {
		period = t("mail.summary.period", since.Format(timeFormat), until.Format(timeFormat))
	}
	write(fmt.Sprintf("%s – %s\n%s\n\n%s\n", t("mail.summary.title"), system, period, totals))
	if len(jobs) == 0 {
		write("\n" + t("mail.summary.none") + "\n")
	} else {
		heading(t("mail.summary.overview"))
	}
	for i, j := range jobs {
		if i == maxSummaryRows {
			write(t("mail.summary.more_rows", len(jobs)-i) + "\n")
			break
		}
		write(fmt.Sprintf("%s  %-14s %10s  %s\n", j.StartedAt.Format(timeFormat), t("status."+j.Status), j.Duration(), j.Archive))
	}

	// Room for the headings and notes that follow the outputs.
	const reserve = 4096
	full := false
	section := func(title string, list []*models.Job) error {
		if len(list) == 0 {
			return nil
		}
		heading(title)
		for i, j := range list {
			if !full {
				withOutput, err := s.store.GetJob(j.ID)
				if errors.Is(err, models.ErrNotFound) {
					continue // cleaned up in the meantime
				}
				if err != nil {
					return err
				}
				line := fmt.Sprintf("%s – %s", j.StartedAt.Format(timeFormat), t("status."+j.Status))
				text := fmt.Sprintf("\n%s\n%s\n%s\n", line, strings.Repeat("-", len([]rune(line))),
					shorten(strings.TrimSpace(withOutput.Output), maxSummaryOutput, t("mail.summary.shortened")))
				if size+mail.EncodedSize(text)+reserve <= maxSummaryBody {
					write(text)
					continue
				}
				full = true
			}
			write("\n" + t("mail.summary.left_out", len(list)-i) + "\n")
			return nil
		}
		return nil
	}
	if err := section(t("mail.summary.problems"), problems); err != nil {
		return mail.Message{}, err
	}
	if err := section(t("mail.summary.succeeded"), good); err != nil {
		return mail.Message{}, err
	}
	return mail.Message{Subject: fmt.Sprintf("[Locutus] %s – %s: %s", t("mail.summary.title"), system, totals), Body: b.String()}, nil
}

// shorten leaves out the middle of a text that is longer than max bytes: the
// start shows what ran, the end holds the statistics and the error.
func shorten(text string, max int, note string) string {
	if len(text) <= max {
		return text
	}
	head, tail := text[:max/4], text[len(text)-max*3/4:]
	if i := strings.LastIndex(head, "\n"); i > 0 {
		head = head[:i]
	}
	if i := strings.Index(tail, "\n"); i >= 0 && i < len(tail)-1 {
		tail = tail[i+1:]
	}
	// Without line breaks a character can be cut in half.
	return strings.ToValidUTF8(head, "") + "\n[… " + note + " …]\n" + strings.ToValidUTF8(tail, "")
}
