package scheduler

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"notmi.nl/locutus/internal/db"
	"notmi.nl/locutus/internal/i18n"
	"notmi.nl/locutus/internal/mail"
	"notmi.nl/locutus/internal/models"
)

// summaryFixture is a scheduler with one client and no repository access.
func summaryFixture(t *testing.T) (*Scheduler, int64) {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	tr, err := i18n.New("en")
	if err != nil {
		t.Fatal(err)
	}
	s := New(models.NewStore(database, nil), nil, tr)
	client := &models.System{Name: "web", Kind: models.KindClient, Location: models.LocationLocal, ArchivePrefix: "web"}
	if err := s.store.SaveSystem(client); err != nil {
		t.Fatal(err)
	}
	return s, client.ID
}

func addJob(t *testing.T, s *Scheduler, id int64, kind, status, output string) *models.Job {
	t.Helper()
	j := &models.Job{SystemID: id, Kind: kind, Trigger: models.TriggerSchedule, Archive: "web.x"}
	if err := s.store.CreateJob(j); err != nil {
		t.Fatal(err)
	}
	if status != models.StatusRunning {
		if err := s.store.FinishJob(j.ID, status, output, 0); err != nil {
			t.Fatal(err)
		}
	}
	return j
}

func TestSummaryMail(t *testing.T) {
	s, id := summaryFixture(t)
	addJob(t, s, id, models.JobBackup, models.StatusSuccess, "output of the good one")
	addJob(t, s, id, models.JobBackup, models.StatusFailed, "output of the bad one")
	addJob(t, s, id, models.JobBackup, models.StatusSuccess, "output of the last one")
	addJob(t, s, id, models.JobBackup, models.StatusRunning, "")
	addJob(t, s, id, models.JobPrune, models.StatusSuccess, "output of a prune")

	now := time.Now()
	since, until := now.Add(-time.Hour), now.Add(time.Second)
	jobs, err := s.store.ListFinishedBackups(id, since, until)
	if err != nil || len(jobs) != 3 {
		t.Fatalf("%d jobs, %v", len(jobs), err)
	}
	m, err := s.summaryMail("web", jobs, since, until, "en")
	if err != nil {
		t.Fatal(err)
	}
	if want := "[Locutus] Backup summary – web: 3 backups, 2 succeeded, 0 with warnings, 1 failed"; m.Subject != want {
		t.Errorf("subject %q", m.Subject)
	}
	bad, last, good := strings.Index(m.Body, "the bad one"), strings.Index(m.Body, "the last one"), strings.Index(m.Body, "the good one")
	if bad < 0 || last < bad || good < last || strings.Contains(m.Body, "prune") {
		t.Errorf("wrong order or contents:\n%s", m.Body)
	}
	// The end of a period belongs to it, the start does not.
	if jobs, _ = s.store.ListFinishedBackups(id, until, until.Add(time.Hour)); len(jobs) != 0 {
		t.Errorf("%d backups are in two summaries", len(jobs))
	}
	if m, err = s.summaryMail("web", nil, since, until, "nl"); err != nil || !strings.Contains(m.Body, "geen backups uitgevoerd") {
		t.Errorf("empty period: %v\n%s", err, m.Body)
	}
}

// TestSummaryMailSize checks the limit with output that grows when encoded.
func TestSummaryMailSize(t *testing.T) {
	s, id := summaryFixture(t)
	long := "first line\n" + strings.Repeat(strings.Repeat("é=", 30)+"\n", 600) + "last line"
	for i := 0; i < 1200; i++ {
		status := models.StatusSuccess
		if i == 0 { // the oldest: must not be left out
			status = models.StatusFailed
		}
		addJob(t, s, id, models.JobBackup, status, fmt.Sprintf("backup %d\n%s", i, long))
	}
	now := time.Now()
	jobs, err := s.store.ListFinishedBackups(id, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.summaryMail("web", jobs, now.Add(-time.Hour), now, "nl")
	if err != nil {
		t.Fatal(err)
	}
	if n := mail.EncodedSize(m.Body); n > maxSummaryBody || n < maxSummaryBody*9/10 {
		t.Errorf("encoded size %d", n)
	}
	for _, want := range []string{"\nbackup 0\n", "\nbackup 1199\n", "last line", "deel van de uitvoer weggelaten",
		"en 200 eerdere backups", "backups is weggelaten"} {
		if !strings.Contains(m.Body, want) {
			t.Errorf("no %q in the mail", want)
		}
	}
	if strings.Contains(m.Body, "\nbackup 1\n") {
		t.Error("the oldest successful backup is not left out")
	}
}

func TestSummaryFailureKeepsPeriod(t *testing.T) {
	s, id := summaryFixture(t)
	since := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	plan := models.DefaultPlan(id)
	plan.SummaryEnabled, plan.SummaryEmail = true, "a@example.com"
	plan.SummarySince, plan.NextSummaryAt = since, time.Now().Add(-time.Minute)
	if err := s.store.SavePlan(plan); err != nil {
		t.Fatal(err)
	}
	s.checkPlans() // there is no mail server
	s.wg.Wait()
	p, err := s.store.GetPlan(id)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.SummaryError, "no mail server") || !p.SummarySince.Equal(since) {
		t.Errorf("error %q, since %v (want %v)", p.SummaryError, p.SummarySince, since)
	}
	if d := time.Until(p.NextSummaryAt); d <= 0 || d > summaryRetry {
		t.Errorf("next try in %v", d)
	}
}

// TestMailOnlyFailed checks that with the option only a failed backup is
// mailed. Without a mail server the attempt is noted in the output.
func TestMailOnlyFailed(t *testing.T) {
	f := newFixture(t)
	f.write("a", "one")
	plan := models.DefaultPlan(f.client.ID)
	plan.Enabled, plan.BackupEmail, plan.BackupEmailFailed = true, "a@example.com", true
	plan.Paths, plan.NextBackupAt = []string{f.src}, time.Now().Add(-time.Minute)
	job := f.runPlan(plan, models.JobBackup)
	if job.Status != models.StatusSuccess || job.NotifyEmail != "" || strings.Contains(job.Output, "mailed") {
		t.Errorf("successful backup: %s, mail to %q\n%s", job.Status, job.NotifyEmail, job.Output)
	}
	plan.Paths = nil // makes the backup fail
	job = f.runPlan(plan, models.JobBackup)
	if job.Status != models.StatusFailed || job.NotifyEmail != "a@example.com" || !strings.Contains(job.Output, "not mailed to a@example.com") {
		t.Errorf("failed backup: %s, mail to %q\n%s", job.Status, job.NotifyEmail, job.Output)
	}
	plan.Paths, plan.BackupEmailFailed = []string{f.src}, false
	time.Sleep(time.Second) // the name of an archive has seconds
	job = f.runPlan(plan, models.JobBackup)
	if job.Status != models.StatusSuccess || job.NotifyEmail != "a@example.com" {
		t.Errorf("without the option: %s, mail to %q", job.Status, job.NotifyEmail)
	}
}

func TestShorten(t *testing.T) {
	if got := shorten("short", 100, "x"); got != "short" {
		t.Errorf("%q", got)
	}
	if got := shorten(strings.Repeat("é", 1000), 99, "cut"); strings.ContainsRune(got, '\uFFFD') || len(got) > 120 {
		t.Errorf("%d bytes: %q", len(got), got)
	}
}
