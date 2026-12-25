package scheduler

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"notmi.nl/locutus/internal/borg"
	"notmi.nl/locutus/internal/db"
	"notmi.nl/locutus/internal/i18n"
	"notmi.nl/locutus/internal/models"
)

type fixture struct {
	*Scheduler
	t      *testing.T
	client *models.System
	src    string // directory that is backed up
	dest   string // destination of the scheduled restore
}

// newFixture sets up a local client with a real, empty borg repository.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	for _, name := range []string{"borg", "tar"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("%s is not installed", name)
		}
	}
	base := t.TempDir()
	database, err := db.Open(filepath.Join(base, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	store := models.NewStore(database, nil)
	svc, err := borg.NewService(borg.Options{Binary: "borg", BaseDir: filepath.Join(base, "borg"),
		KnownHosts: filepath.Join(base, "known_hosts")})
	if err != nil {
		t.Fatal(err)
	}
	tr, err := i18n.New("en")
	if err != nil {
		t.Fatal(err)
	}
	repo := &models.System{Name: "repo", Kind: models.KindRepository, Location: models.LocationLocal,
		RepoPath: filepath.Join(base, "repo"), AllowUnencrypted: true}
	if err := store.SaveSystem(repo); err != nil {
		t.Fatal(err)
	}
	client := &models.System{Name: "web", Kind: models.KindClient, Location: models.LocationLocal, RepositoryID: repo.ID,
		ArchivePrefix: "web", AllowRestore: true}
	if err := store.SaveSystem(client); err != nil {
		t.Fatal(err)
	}
	r, err := RepoFor(store, repo)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := svc.Init(context.Background(), r, "none"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	f := &fixture{Scheduler: New(store, svc, tr), t: t, client: client, src: filepath.Join(base, "src"), dest: filepath.Join(base, "dest")}
	if err := os.Mkdir(f.src, 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) write(name, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.src, name), []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// backup makes an archive of the source directory.
func (f *fixture) backup(archive string) {
	f.t.Helper()
	repoSys, err := f.store.GetSystem(f.client.RepositoryID)
	if err != nil {
		f.t.Fatal(err)
	}
	repo, err := RepoFor(f.store, repoSys)
	if err != nil {
		f.t.Fatal(err)
	}
	var out strings.Builder
	rc, err := f.borg.Create(context.Background(), borg.Client{Local: true}, repo, archive, borg.CreateOptions{Paths: []string{f.src}}, &out)
	if err != nil || rc != 0 {
		f.t.Fatalf("rc %d, err %v\n%s", rc, err, out.String())
	}
}

// runPlan stores the plan, lets the scheduler check it and returns the last
// job of the given kind.
func (f *fixture) runPlan(p *models.BackupPlan, kind string) *models.Job {
	f.t.Helper()
	if err := f.store.SavePlan(p); err != nil {
		f.t.Fatal(err)
	}
	f.checkPlans()
	f.wg.Wait()
	last, err := f.store.LastJob(f.client.ID, kind)
	if err != nil || last == nil {
		f.t.Fatalf("no %s job (%v)", kind, err)
	}
	job, err := f.store.GetJob(last.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	return job
}

func TestScheduledDiff(t *testing.T) {
	f := newFixture(t)
	plan := models.DefaultPlan(f.client.ID)
	plan.DiffEnabled, plan.NextDiffAt = true, time.Now().Add(-time.Minute)

	f.write("a", "one")
	f.backup("web.1")
	if job := f.runPlan(plan, models.JobDiff); job.Status != models.StatusWarning || !strings.Contains(job.Output, "Nothing to compare") {
		t.Errorf("one backup: %s\n%s", job.Status, job.Output)
	}

	f.write("b", "two")
	time.Sleep(time.Second) // archives are ordered by their start time
	f.backup("web.2")
	f.write("c", "three")
	time.Sleep(time.Second)
	f.backup("web.3")
	job := f.runPlan(plan, models.JobDiff)
	if job.Status != models.StatusSuccess || job.Archive != "web.3" || job.BaseArchive != "web.2" || job.Trigger != models.TriggerSchedule {
		t.Fatalf("job %+v", job)
	}
	if !strings.Contains(job.Output, "/c  (5 B)") || strings.Contains(job.Output, "/b  (") {
		t.Errorf("the last two backups are not compared:\n%s", job.Output)
	}
	if p, err := f.store.GetPlan(f.client.ID); err != nil || !p.NextDiffAt.After(time.Now()) {
		t.Errorf("next diff at %v (%v)", p.NextDiffAt, err)
	}

	// The summary is the end of the mail.
	body := f.jobMail(job, []string{"a@example.com"}, "nl").Body
	i := strings.Index(body, "\nSummary\n")
	if i < 0 || !strings.HasSuffix(strings.TrimSpace(body), "1 difference(s)") {
		t.Errorf("mail:\n%s", body)
	}

	// By hand any two backups can be compared.
	manual, err := f.StartDiff(DiffRequest{SystemID: f.client.ID, Older: "web.1", Newer: "web.3", Username: "u"})
	if err != nil {
		t.Fatal(err)
	}
	f.wg.Wait()
	if job, err = f.store.GetJob(manual.ID); err != nil || job.Status != models.StatusSuccess ||
		!strings.Contains(job.Output, "/b  (3 B)") || !strings.Contains(job.Output, "/c  (5 B)") {
		t.Errorf("%v %+v", err, job)
	}
	if _, err := f.StartDiff(DiffRequest{SystemID: f.client.ID, Older: "other.1", Newer: "web.3"}); err == nil {
		t.Error("an archive of another client was accepted")
	}
}

func TestScheduledRestore(t *testing.T) {
	f := newFixture(t)
	file := filepath.Join(f.src, "a")
	inArchive := strings.TrimPrefix(file, "/")
	plan := models.DefaultPlan(f.client.ID)
	plan.RestoreEnabled, plan.NextRestoreAt = true, time.Now().Add(-time.Minute)
	plan.RestorePaths, plan.RestoreDestination = []string{inArchive}, f.dest
	restored := func() string {
		b, _ := os.ReadFile(filepath.Join(f.dest, file))
		return string(b)
	}

	if job := f.runPlan(plan, models.JobRestore); job.Status != models.StatusFailed {
		t.Errorf("without backups: %s", job.Status)
	}
	f.write("a", "one")
	f.backup("web.1")
	if job := f.runPlan(plan, models.JobRestore); job.Status != models.StatusSuccess || job.Archive != "web.1" || restored() != "one" {
		t.Fatalf("restored %q\n%s", restored(), job.Output)
	}

	// The next run takes the newest backup and replaces the file. A path that
	// is not in the backup is a warning.
	f.write("a", "changed")
	time.Sleep(time.Second)
	f.backup("web.2")
	plan.RestorePaths = []string{inArchive, "missing"}
	job := f.runPlan(plan, models.JobRestore)
	if job.Status != models.StatusWarning || restored() != "changed" || !strings.Contains(job.Output, "/missing is not in backup web.2") {
		t.Errorf("status %s, restored %q\n%s", job.Status, restored(), job.Output)
	}

	// Without overwriting, an existing file is left alone.
	os.WriteFile(filepath.Join(f.dest, file), []byte("mine"), 0o644)
	plan.RestorePaths, plan.RestoreOverwrite = []string{inArchive}, false
	if f.runPlan(plan, models.JobRestore); restored() != "mine" {
		t.Errorf("overwritten with %q", restored())
	}

	// A deleted target never turns into the Locutus container.
	plan.RestoreOverwrite, plan.RestoreTargetID, plan.RestoreTargetName = true, 999, "gone"
	job = f.runPlan(plan, models.JobRestore)
	if job.Status != models.StatusFailed || !strings.Contains(job.Output, "gone no longer exists") || restored() != "mine" {
		t.Errorf("deleted target: %s, %q\n%s", job.Status, restored(), job.Output)
	}

	// Nor is a client written to that no longer allows restores.
	f.client.AllowRestore = false
	if err := f.store.SaveSystem(f.client); err != nil {
		t.Fatal(err)
	}
	plan.RestoreTargetID, plan.RestoreTargetName = f.client.ID, f.client.Name
	job = f.runPlan(plan, models.JobRestore)
	if job.Status != models.StatusFailed || !strings.Contains(job.Output, "not allowed") || restored() != "mine" {
		t.Errorf("restores not allowed: %s, %q\n%s", job.Status, restored(), job.Output)
	}
}
