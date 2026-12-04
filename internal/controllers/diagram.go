package controllers

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"itmon.nl/locutus/internal/models"
)

// The diagram of the systems pages shows the clients on the left and the
// repositories on the right, with a line from every client to its
// repository. The layout is computed here and drawn as SVG by the "diagram"
// template, so it works without JavaScript; app.js only highlights the lines
// of the item under the mouse.
//
// The admin sees every system, grouped by the host it runs on, with its
// address or path, and each item links to its edit page. Other users only
// see the systems assigned to them, with the last backup of each client, and
// no hosts or paths: those are only known to the admin. The repository of an
// assigned client that is not assigned itself is shown by name only, without
// a link, as on the page of the client.

const (
	dgWidth      = 960
	dgMargin     = 16
	dgColWidth   = 330 // width of a host box
	dgHeader     = 40  // column titles above the first host box
	dgGroupHead  = 28  // host name at the top of a host box
	dgGroupPad   = 10
	dgGroupGap   = 16
	dgNodeHeight = 44
	dgNodeGap    = 8
	dgNameChars  = 34
	dgSubChars   = 44
)

// diagramView holds what differs between the admin and the other users.
type diagramView struct {
	admin      bool
	lastBackup map[int64]*models.Job // users: the last backup of each client
	hidden     map[int64]bool        // users: repositories shown as "not assigned to you" only
}

type diagram struct {
	Width, Height      int
	ClientX, RepoX     int // left edge of the columns
	ClientMid, RepoMid int // centre of the columns, for the titles
	Groups             []diagramGroup
	Nodes              []diagramNode
	Edges              []diagramEdge
}

type diagramGroup struct {
	X, Y, W, H int
	Label      string
	Title      string // full host name when the label is shortened
}

type diagramNode struct {
	ID         int64
	X, Y, W, H int
	Kind       string
	Name, Sub  string
	NameY      int    // baseline of the name; lower when there is no second line
	SubY       int    // baseline of the second line
	Title      string // full text for the tooltip
	Href       string // "" for an item that cannot be opened
	Warning    bool   // admin: no SSH key while one is needed
	Status     string // users: status of the last backup of a client
}

type diagramEdge struct {
	From, To int64
	Path     string
}

// hostGroup is a host with the systems of one column that run on it.
type hostGroup struct {
	key, label string
	systems    []*models.System
	order      float64
}

// hostOf returns the key and label of the host a system runs on. Only the
// admin sees hosts; for other users every system is on its own.
func (a *App) hostOf(r *http.Request, s *models.System, v *diagramView) (string, string) {
	if !v.admin {
		return fmt.Sprintf("#%d", s.ID), ""
	}
	if !s.IsRemote() {
		return "", a.t(r, "admin.systems.diagram_locutus")
	}
	return strings.ToLower(s.Host), s.Host
}

// nodeSub is the line below the name: the repository path, or for a
// client how Locutus reaches it. Without a host box around it, the host
// is included.
func (a *App) nodeSub(r *http.Request, s *models.System, g *hostGroup, boxed bool, v *diagramView) string {
	if !v.admin {
		return a.userNodeSub(r, s, v)
	}
	switch {
	case s.IsRepository() && boxed:
		return s.RepoPath
	case s.IsRepository() && !s.IsRemote():
		return a.t(r, "system.location."+s.Location) + ": " + s.RepoPath
	case s.IsRepository():
		return g.label + ":" + s.RepoPath
	case s.Location == models.LocationRemote:
		return s.SSHUser + "@" + s.Host
	case s.IsLocutusClient() && !boxed:
		return a.t(r, "system.location."+s.Location) + " · " + g.label
	default:
		return a.t(r, "system.location."+s.Location)
	}
}

// userNodeSub is the line below the name for users other than the admin:
// the last backup of a client, the location of a repository.
func (a *App) userNodeSub(r *http.Request, s *models.System, v *diagramView) string {
	switch {
	case v.hidden[s.ID]:
		return ""
	case s.IsRepository():
		return a.t(r, "system.location."+s.Location)
	}
	j := v.lastBackup[s.ID]
	if j == nil {
		return a.t(r, "systems.last_backup") + ": " + a.t(r, "systems.no_log")
	}
	return a.t(r, "systems.last_backup") + ": " + a.t(r, "status."+j.Status) + " · " + j.StartedAt.Local().Format("02-01 15:04")
}

// groupHeight is the height of a host box, or of a single system.
func groupHeight(g *hostGroup) int {
	h := len(g.systems)*(dgNodeHeight+dgNodeGap) - dgNodeGap
	if len(g.systems) > 1 {
		h += dgGroupHead + dgGroupPad
	}
	return h
}

func columnHeight(groups []*hostGroup) int {
	h := 0
	for _, g := range groups {
		h += groupHeight(g) + dgGroupGap
	}
	return h
}

func shorten(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

func (a *App) groupByHost(r *http.Request, systems []*models.System, v *diagramView) []*hostGroup {
	byKey := map[string]*hostGroup{}
	var groups []*hostGroup
	for _, s := range systems {
		key, label := a.hostOf(r, s, v)
		g := byKey[key]
		if g == nil {
			g = &hostGroup{key: key, label: label}
			byKey[key] = g
			groups = append(groups, g)
		}
		g.systems = append(g.systems, s)
	}
	return groups
}

// buildDiagram lays out the systems. The repositories are sorted by host and
// name; the clients are placed in the order of their repositories, so that
// few lines cross.
func (a *App) buildDiagram(r *http.Request, repos, clients []*models.System, v *diagramView) *diagram {
	d := &diagram{Width: dgWidth, ClientX: dgMargin, RepoX: dgWidth - dgMargin - dgColWidth}
	d.ClientMid, d.RepoMid = d.ClientX+dgColWidth/2, d.RepoX+dgColWidth/2

	repoGroups := a.groupByHost(r, repos, v)
	for _, g := range repoGroups {
		sort.SliceStable(g.systems, func(i, j int) bool { return g.systems[i].Name < g.systems[j].Name })
	}
	sort.SliceStable(repoGroups, func(i, j int) bool {
		if repoGroups[i].label != repoGroups[j].label {
			return repoGroups[i].label < repoGroups[j].label
		}
		si, sj := repoGroups[i].systems[0], repoGroups[j].systems[0]
		if v.hidden[si.ID] != v.hidden[sj.ID] {
			return !v.hidden[si.ID] // repositories that are not assigned come last
		}
		return si.Name < sj.Name || (si.Name == sj.Name && si.ID > sj.ID)
	})
	repoIndex := map[int64]int{}
	for _, g := range repoGroups {
		for _, s := range g.systems {
			repoIndex[s.ID] = len(repoIndex)
		}
	}
	clientGroups := a.groupByHost(r, clients, v)
	for _, g := range clientGroups {
		sort.SliceStable(g.systems, func(i, j int) bool {
			ri, rj := repoIndex[g.systems[i].RepositoryID], repoIndex[g.systems[j].RepositoryID]
			if ri != rj {
				return ri < rj
			}
			return g.systems[i].Name < g.systems[j].Name
		})
		sum := 0
		for _, s := range g.systems {
			sum += repoIndex[s.RepositoryID]
		}
		g.order = float64(sum) / float64(len(g.systems))
	}
	sort.SliceStable(clientGroups, func(i, j int) bool {
		if clientGroups[i].order != clientGroups[j].order {
			return clientGroups[i].order < clientGroups[j].order
		}
		if clientGroups[i].label != clientGroups[j].label {
			return clientGroups[i].label < clientGroups[j].label
		}
		return clientGroups[i].systems[0].Name < clientGroups[j].systems[0].Name
	})

	pos := map[int64]diagramNode{}
	bottom := 0
	// The longer column is placed from the top without gaps; every group of
	// the other column is moved down to the middle of the items it is
	// connected to (when there is room), so that lines stay short.
	place := func(groups []*hostGroup, x int, linked func(*models.System) []int64) {
		y := dgHeader
		for _, g := range groups {
			// A host box is only drawn around two or more systems; a single
			// system shows its host in the line below its name.
			boxed := len(g.systems) > 1
			h := groupHeight(g)
			if linked != nil {
				sum, n := 0, 0
				for _, s := range g.systems {
					for _, id := range linked(s) {
						if o, ok := pos[id]; ok {
							sum += o.Y + o.H/2
							n++
						}
					}
				}
				if n > 0 {
					y = max(y, sum/n-h/2)
				}
			}
			ny := y
			if boxed {
				ny += dgGroupHead
				d.Groups = append(d.Groups, diagramGroup{X: x, Y: y, W: dgColWidth, H: h,
					Label: shorten(g.label, dgSubChars), Title: g.label})
			}
			for _, s := range g.systems {
				n := diagramNode{ID: s.ID, X: x + dgGroupPad, Y: ny, W: dgColWidth - 2*dgGroupPad, H: dgNodeHeight,
					Kind: s.Kind, Name: shorten(s.Name, dgNameChars), Title: s.Name}
				n.Sub = a.nodeSub(r, s, g, boxed, v)
				switch {
				case v.admin:
					n.Href = "/admin/systems/" + itoa(s.ID) + "/edit"
					n.Warning = s.IsRemote() && !s.HasSSHKey
				case !v.hidden[s.ID]:
					n.Href = "/systems/" + itoa(s.ID)
					if j := v.lastBackup[s.ID]; j != nil {
						n.Status = j.Status
					}
				}
				if v.hidden[s.ID] {
					n.Name = a.t(r, "systems.diagram_not_assigned")
					n.Title = n.Name
				} else {
					if s.Description != "" {
						n.Title += "\n" + s.Description
					}
					n.Title += "\n" + n.Sub
				}
				n.Sub = shorten(n.Sub, dgSubChars)
				n.NameY, n.SubY = n.Y+19, n.Y+35
				if n.Sub == "" {
					n.NameY = n.Y + 27
				}
				d.Nodes = append(d.Nodes, n)
				pos[s.ID] = n
				ny += dgNodeHeight + dgNodeGap
			}
			y += h + dgGroupGap
		}
		bottom = max(bottom, y)
	}
	clientsOf := map[int64][]int64{}
	for _, c := range clients {
		clientsOf[c.RepositoryID] = append(clientsOf[c.RepositoryID], c.ID)
	}
	repoOf := func(c *models.System) []int64 { return []int64{c.RepositoryID} }
	if columnHeight(clientGroups) > columnHeight(repoGroups) {
		place(clientGroups, d.ClientX, nil)
		place(repoGroups, d.RepoX, func(r *models.System) []int64 { return clientsOf[r.ID] })
	} else {
		place(repoGroups, d.RepoX, nil)
		place(clientGroups, d.ClientX, repoOf)
	}
	d.Height = bottom - dgGroupGap + dgMargin

	for _, c := range clients {
		from, ok1 := pos[c.ID]
		to, ok2 := pos[c.RepositoryID]
		if !ok1 || !ok2 {
			continue
		}
		x1, y1 := from.X+from.W, from.Y+from.H/2
		x2, y2 := to.X-6, to.Y+to.H/2 // leave room for the arrow head
		mid := (x1 + x2) / 2
		d.Edges = append(d.Edges, diagramEdge{From: c.ID, To: c.RepositoryID,
			Path: fmt.Sprintf("M%d %d C%d %d %d %d %d %d", x1, y1, mid, y1, mid, y2, x2, y2)})
	}
	return d
}
