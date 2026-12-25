package controllers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"notmi.nl/locutus/internal/borg"
	"notmi.nl/locutus/internal/config"
	"notmi.nl/locutus/internal/db"
	"notmi.nl/locutus/internal/i18n"
	"notmi.nl/locutus/internal/models"
	"notmi.nl/locutus/internal/scheduler"
	"notmi.nl/locutus/internal/views"
)

// site is Locutus with one user per role (the username is the role), a
// client "web" that is assigned to all of them, and a client "secret" that
// is assigned to nobody.
type site struct {
	t           *testing.T
	h           http.Handler
	store       *models.Store
	web, secret *models.System
	borg        *borg.Service
	sched       *scheduler.Scheduler
}

func newSite(t *testing.T) *site {
	t.Helper()
	base := t.TempDir()
	database, err := db.Open(filepath.Join(base, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	st := &site{t: t, store: models.NewStore(database, nil)}
	tr, err := i18n.New("en")
	if err != nil {
		t.Fatal(err)
	}
	renderer, err := views.New(tr, "test", "test")
	if err != nil {
		t.Fatal(err)
	}
	svc, err := borg.NewService(borg.Options{Binary: "borg", BaseDir: filepath.Join(base, "borg"),
		KnownHosts: filepath.Join(base, "known_hosts"), Protected: []string{"/data"}})
	if err != nil {
		t.Fatal(err)
	}
	repo := &models.System{Name: "repo", Kind: models.KindRepository, Location: models.LocationLocal, RepoPath: filepath.Join(base, "none")}
	if err := st.store.SaveSystem(repo); err != nil {
		t.Fatal(err)
	}
	st.web = &models.System{Name: "web", Kind: models.KindClient, Location: models.LocationLocal, RepositoryID: repo.ID,
		ArchivePrefix: "web", AllowRestore: true}
	st.secret = &models.System{Name: "topsecret", Kind: models.KindClient, Location: models.LocationLocal, RepositoryID: repo.ID,
		ArchivePrefix: "topsecret", AllowRestore: true}
	var ids []int64
	for _, role := range models.Roles {
		u, err := st.store.CreateLocalUser(role, "", "", "", role)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.store.CreateSession(role, u.ID, time.Hour); err != nil {
			t.Fatal(err)
		}
		if role != models.RoleAdmin {
			ids = append(ids, u.ID)
		}
	}
	for _, s := range []*models.System{st.web, st.secret} {
		if err := st.store.SaveSystem(s); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.store.SetSystemUsers(st.web.ID, ids); err != nil {
		t.Fatal(err)
	}
	st.borg, st.sched = svc, scheduler.New(st.store, svc, tr)
	st.h = New(&config.Config{SessionTimeout: time.Hour}, st.store, renderer, tr, svc, st.sched).Routes()
	return st
}

// do sends a request as the user with the given role; a nil form is a GET.
func (st *site) do(role, target string, form url.Values) *httptest.ResponseRecorder {
	const csrf = "0123456789abcdefghijklmnop"
	r := httptest.NewRequest("GET", target, nil)
	if form != nil {
		form.Set("csrf", csrf)
		r = httptest.NewRequest("POST", target, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	r.AddCookie(&http.Cookie{Name: csrfCookie, Value: csrf})
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: role})
	w := httptest.NewRecorder()
	st.h.ServeHTTP(w, r)
	return w
}

// TestRoles checks which role may use which page of an assigned client.
func TestRoles(t *testing.T) {
	st := newSite(t)
	base := "/systems/" + itoa(st.web.ID)
	const (
		v, r, b, br = models.RoleViewer, models.RoleRestorer, models.RoleBackupper, models.RoleBackupRestorer
	)
	post := url.Values{}
	for _, c := range []struct {
		target  string
		form    url.Values
		allowed string
	}{
		{base, nil, strings.Join([]string{v, r, b, br}, " ")},
		{base + "/schedule/backup", nil, b + " " + br},
		{base + "/schedule/prune", nil, b + " " + br},
		{base + "/schedule/diff", nil, b + " " + br},
		{base + "/schedule/summary", nil, b + " " + br},
		{base + "/schedule/summary", post, b + " " + br},
		{base + "/schedule/restore", nil, br},
		{base + "/schedule/restore", post, br},
		{base + "/diff", nil, strings.Join([]string{r, b, br}, " ")},
		{base + "/diff", post, strings.Join([]string{r, b, br}, " ")},
		{base + "/archives/web.1/download", post, r + " " + br},
		{base + "/archives/web.1/restore", post, r + " " + br},
		{base + "/run/unknown", post, b + " " + br},
	} {
		for _, role := range models.Roles {
			w := st.do(role, c.target, c.form)
			want := false
			for _, a := range strings.Fields(c.allowed) {
				want = want || a == role
			}
			if got := w.Code != http.StatusForbidden; got != want {
				t.Errorf("%s %s (post %v): status %d, want allowed %v", role, c.target, c.form != nil, w.Code, want)
			}
		}
	}
	// The buttons follow the same rules.
	if page := st.do(b, base, nil).Body.String(); strings.Contains(page, "/schedule/restore") || !strings.Contains(page, "/schedule/diff") {
		t.Error("wrong buttons for a backupper")
	}
	if page := st.do(br, base, nil).Body.String(); !strings.Contains(page, "/schedule/restore") {
		t.Error("no restore schedule for a backup and restore user")
	}
}

func TestRestorePlanSubmit(t *testing.T) {
	if _, err := exec.LookPath("tar"); err != nil {
		t.Skip("tar is not installed")
	}
	st := newSite(t)
	target := "/systems/" + itoa(st.web.ID) + "/schedule/restore"
	form := func(kv ...string) url.Values {
		f := url.Values{"restore_enabled": {"1"}, "paths": {"/etc/hosts\n/srv//www/\n/etc/hosts"}, "target": {itoa(st.web.ID)},
			"destination": {"/restore/"}, "overwrite": {"1"}, "restore_kind": {"daily"}, "restore_time": {"05:30"}}
		for i := 0; i < len(kv); i += 2 {
			f.Set(kv[i], kv[i+1])
		}
		return f
	}
	if w := st.do(models.RoleBackupRestorer, target, form()); w.Code != http.StatusSeeOther {
		t.Fatalf("status %d\n%s", w.Code, w.Body)
	}
	p, err := st.store.GetPlan(st.web.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !p.RestoreEnabled || strings.Join(p.RestorePaths, " ") != "etc/hosts srv/www" || p.RestoreTargetID != st.web.ID ||
		p.RestoreDestination != "/restore" || p.RestoreSchedule != "30 5 * * *" || p.NextRestoreAt.IsZero() || !p.RestoreOverwrite {
		t.Errorf("plan %+v", p)
	}
	for name, f := range map[string]url.Values{
		"client that is not assigned": form("target", itoa(st.secret.ID)),
		"no target":                   form("target", ""),
		"relative path":               form("paths", "etc/hosts"),
		"everything":                  form("paths", "/"),
		"no paths":                    form("paths", ""),
		"no destination":              form("destination", ""),
		"protected destination":       form("destination", "/data/x"),
		"bad schedule":                form("restore_time", "25:00"),
	} {
		if w := st.do(models.RoleBackupRestorer, target, f); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: status %d", name, w.Code)
		}
	}

	// A target of somebody else: its name is not shown, and the schedule can
	// be switched off but not kept running.
	p.RestoreTargetID, p.RestoreTargetName = st.secret.ID, st.secret.Name
	if err := st.store.SavePlan(p); err != nil {
		t.Fatal(err)
	}
	if page := st.do(models.RoleBackupRestorer, target, nil).Body.String(); strings.Contains(page, "topsecret") {
		t.Error("the name of a client that is not assigned is shown")
	}
	if w := st.do(models.RoleBackupRestorer, target, form("target", "", "restore_enabled", "")); w.Code != http.StatusSeeOther {
		t.Errorf("switching off: status %d", w.Code)
	}
	if p, _ = st.store.GetPlan(st.web.ID); p.RestoreEnabled || p.RestoreTargetID != st.secret.ID {
		t.Errorf("after switching off: %+v", p)
	}
}

// TestManualDiff compares two backups through the web pages.
func TestManualDiff(t *testing.T) {
	if _, err := exec.LookPath("borg"); err != nil {
		t.Skip("borg is not installed")
	}
	st := newSite(t)
	repo, err := scheduler.RepoFor(st.store, func() *models.System { s, _ := st.store.GetSystem(st.web.RepositoryID); return s }())
	if err != nil {
		t.Fatal(err)
	}
	repo.AllowUnencrypted = true // only for the first use; borg remembers the repository
	ctx := context.Background()
	if out, err := st.borg.Init(ctx, repo, "none"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	dir := t.TempDir()
	for i, name := range []string{"web.1", "web.2"} {
		if i > 0 {
			time.Sleep(time.Second) // archives are ordered by their start time
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		if rc, err := st.borg.Create(ctx, borg.Client{Local: true}, repo, name, borg.CreateOptions{Paths: []string{dir}}, &out); err != nil || rc != 0 {
			t.Fatalf("rc %d, err %v\n%s", rc, err, out.String())
		}
	}
	target := "/systems/" + itoa(st.web.ID) + "/diff"
	page := st.do(models.RoleBackupper, target, nil).Body.String()
	if strings.Count(page, `<option value="web.1" selected>`) != 1 || strings.Count(page, `<option value="web.2" selected>`) != 1 {
		t.Errorf("the last two backups are not chosen:\n%s", page)
	}
	if w := st.do(models.RoleBackupper, target, url.Values{"older": {"web.1"}, "newer": {"web.1"}}); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("same backup twice: status %d", w.Code)
	}
	// Chosen the wrong way around.
	w := st.do(models.RoleBackupper, target, url.Values{"older": {"web.2"}, "newer": {"web.1"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status %d\n%s", w.Code, w.Body)
	}
	st.sched.Wait(30 * time.Second)
	page = st.do(models.RoleViewer, w.Header().Get("Location"), nil).Body.String()
	for _, want := range []string{"Compared with", "/web.2  (1 B)", "Older backup:   web.1", "Total:          1 difference(s)"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q on the page of the job:\n%s", want, page)
		}
	}
}

func TestOrderArchives(t *testing.T) {
	list := []borg.Archive{{Name: "w.3"}, {Name: "w.2"}, {Name: "w.1"}} // newest first
	for _, c := range []struct {
		x, y, older, newer string
		ok                 bool
	}{
		{"w.1", "w.3", "w.1", "w.3", true},
		{"w.3", "w.1", "w.1", "w.3", true},
		{"w.2", "w.2", "", "", false},
		{"w.1", "other.1", "", "", false},
		{"", "", "", "", false},
	} {
		if older, newer, ok := orderArchives(list, c.x, c.y); older != c.older || newer != c.newer || ok != c.ok {
			t.Errorf("orderArchives(%q, %q) = %q, %q, %v", c.x, c.y, older, newer, ok)
		}
	}
}
