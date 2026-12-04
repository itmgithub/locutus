package controllers

import (
	"net/http/httptest"
	"strings"
	"testing"

	"itmon.nl/locutus/internal/i18n"
	"itmon.nl/locutus/internal/models"
)

func TestBuildDiagram(t *testing.T) {
	tr, err := i18n.New("en")
	if err != nil {
		t.Fatal(err)
	}
	a := &App{tr: tr}
	r := httptest.NewRequest("GET", "/admin/systems?view=diagram", nil)
	remote := func(id int64, kind, name, host string, repo int64) *models.System {
		return &models.System{ID: id, Kind: kind, Name: name, Location: models.LocationRemote, Host: host,
			SSHUser: "borg", RepoPath: "/srv/" + name, RepositoryID: repo, HasSSHKey: true}
	}
	repos := []*models.System{
		remote(1, models.KindRepository, "web", "backup.example", 0),
		remote(2, models.KindRepository, "mail", "backup.example", 0),
		remote(3, models.KindRepository, "offsite", "offsite.example", 0),
	}
	clients := []*models.System{
		remote(4, models.KindClient, "db", "db.example", 3),
		remote(5, models.KindClient, "web1", "web1.example", 1),
		remote(6, models.KindClient, "mx", "mx.example", 2),
	}
	clients[0].HasSSHKey = false
	d := a.buildDiagram(r, repos, clients, &diagramView{admin: true})

	// Only backup.example holds more than one system and gets a host box.
	if len(d.Groups) != 1 || d.Groups[0].Label != "backup.example" {
		t.Fatalf("groups: %+v", d.Groups)
	}
	if len(d.Edges) != 3 {
		t.Fatalf("edges: %d, want 3", len(d.Edges))
	}
	y := map[int64]int{}
	for _, n := range d.Nodes {
		y[n.ID] = n.Y
		if n.ID == 4 && !n.Warning {
			t.Error("client without SSH key must be marked")
		}
	}
	// Repositories by host and name: mail, web (backup.example), offsite.
	if !(y[2] < y[1] && y[1] < y[3]) {
		t.Errorf("repository order: %v", y)
	}
	// Clients follow their repositories, so no lines cross: mx, web1, db.
	if !(y[6] < y[5] && y[5] < y[4]) {
		t.Errorf("client order: %v", y)
	}
	if d.Height <= 0 || d.Width != dgWidth {
		t.Errorf("size %dx%d", d.Width, d.Height)
	}
}

func TestBuildUserDiagram(t *testing.T) {
	tr, err := i18n.New("en")
	if err != nil {
		t.Fatal(err)
	}
	a := &App{tr: tr}
	r := httptest.NewRequest("GET", "/systems?view=diagram", nil)
	repo := &models.System{ID: 1, Kind: models.KindRepository, Name: "web", Location: models.LocationRemote, Host: "backup.example", RepoPath: "/srv/web"}
	other := &models.System{ID: 2, Kind: models.KindRepository} // not assigned: anonymous
	c1 := &models.System{ID: 3, Kind: models.KindClient, Name: "web1", Location: models.LocationRemote, Host: "web1.example", SSHUser: "locutus", RepositoryID: 1}
	c2 := &models.System{ID: 4, Kind: models.KindClient, Name: "mx", Location: models.LocationRemote, Host: "mx.example", SSHUser: "locutus", RepositoryID: 2}
	v := &diagramView{lastBackup: map[int64]*models.Job{3: {Status: models.StatusFailed}}, hidden: map[int64]bool{2: true}}
	d := a.buildDiagram(r, []*models.System{repo, other}, []*models.System{c1, c2}, v)

	if len(d.Groups) != 0 {
		t.Errorf("users must not see host boxes: %+v", d.Groups)
	}
	if len(d.Edges) != 2 {
		t.Errorf("edges: %d, want 2", len(d.Edges))
	}
	for _, n := range d.Nodes {
		for _, secret := range []string{"backup.example", "/srv/web", "web1.example", "locutus@"} {
			if strings.Contains(n.Sub+n.Title, secret) {
				t.Errorf("node %s shows %q to a user: %q", n.Name, secret, n.Sub)
			}
		}
		switch n.ID {
		case 2:
			if n.Href != "" || n.Name != "Not assigned to you" || n.Sub != "" || n.Title != n.Name {
				t.Errorf("a repository that is not assigned must be anonymous: %+v", n)
			}
		case 3:
			if n.Href != "/systems/3" || n.Status != models.StatusFailed || n.Warning {
				t.Errorf("client node: %+v", n)
			}
		}
	}
}

// TestUserDiagramAnonymous checks that the page of a user does not contain
// the name or id of a repository that is not assigned to the user.
func TestUserDiagramAnonymous(t *testing.T) {
	tr, err := i18n.New("en")
	if err != nil {
		t.Fatal(err)
	}
	a := &App{tr: tr}
	r := httptest.NewRequest("GET", "/systems?view=diagram", nil)
	data := systemsData{Clients: []systemRow{{System: &models.System{ID: 3, Kind: models.KindClient, Name: "web1", RepositoryID: 42}}}}
	// userDiagram must not need the repository itself: a nil store would panic.
	d, err := a.userDiagram(r, data)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range d.Nodes {
		if n.ID == 42 {
			t.Error("the id of the repository is in the diagram")
		}
	}
	if len(d.Edges) != 1 || d.Edges[0].To >= 0 {
		t.Errorf("edge to the anonymous repository: %+v", d.Edges)
	}
}
