package projectprofile

import (
	"context"
	"fmt"
	"net/url"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectplanning"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// rosterShown is how many schools the card holds; the rest are on the
// project's own page.
const rosterShown = 12

// Roster is the project's schools under its card on the Projects page
// (partials/projects/project_schools_table.html): where each school's
// planning has reached, and the buttons to schedule its work or hand it to a
// partner. The rows are the profile's own, so the two cannot disagree. The
// Projects page has already checked that the reader may see the project.
func (s *Service) Roster(ctx context.Context, p auth.Principal, projectID string) ([]*screensv1.PageBlock, error) {
	now := s.now()
	pr, err := readProject(ctx, s.db, projectID)
	if err != nil {
		return nil, err
	}
	schools, err := readSchools(ctx, s.db, pr.id, schooldirectory.OperationalFY(now))
	if err != nil {
		return nil, err
	}
	staff, err := readPriorities(ctx, s.db, pr.id)
	if err != nil {
		return nil, err
	}
	scope, err := schooldirectory.ResolveScope(ctx, s.db, p, now)
	if err != nil {
		return nil, fmt.Errorf("projectprofile: resolving the reader's scope: %w", err)
	}
	own, err := s.places.OwnSchools(ctx, scope)
	if err != nil {
		return nil, err
	}
	schedules, assigns := projectplanning.Offers(p.RoleKey())
	return rosterBlocks(pr, schools, adds(p, pr, staff, len(own)), schedules, assigns), nil
}

func rosterBlocks(pr project, schools []school, canAdd, schedules, assigns bool) []*screensv1.PageBlock {
	page := "/projects/" + url.PathEscape(pr.id)
	t := &screensv1.PageTable{Title: "Schools in " + pr.name, Count: count(len(schools)), EmptyMessage: "No schools assigned to this project yet."}
	for _, label := range []string{"School ID", "School", "District", "Planning", "Visit", "Partner"} {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: label})
	}
	if schedules || assigns {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: "Actions"})
	}
	plain := func(text string) *screensv1.PageCell { return &screensv1.PageCell{Text: text} }
	for _, sc := range schools[:min(rosterShown, len(schools))] {
		planning := &screensv1.PageCell{Text: sc.planning(), Tone: "success", Badge: true}
		if sc.planned == 0 {
			planning.Text, planning.Tone = "Not planned", "warning"
		}
		visit := &screensv1.PageCell{Text: sc.visit.Label, Tone: sc.visit.Tone, Badge: true}
		if sc.visit.Next != nil {
			visit.Text += " " + sc.visit.Next.Format("2 Jan")
		}
		row := &screensv1.PageRow{Cells: []*screensv1.PageCell{plain(or(sc.code, "—")),
			{Text: sc.name, Href: "/schools/" + url.PathEscape(or(sc.code, sc.SchoolID)), Strong: true},
			plain(or(sc.district, "—")), planning, visit, plain(sc.partner)}}
		actions := []*screensv1.PageAction{}
		add := func(on bool, label, href string) {
			if on {
				actions = append(actions, &screensv1.PageAction{Key: "menu", Label: label, Enabled: true, Drawer: true, Href: href})
			}
		}
		add(schedules, "Schedule", "/planning/schedule-modal?school_id="+url.QueryEscape(sc.SchoolID)+"&project_id="+url.QueryEscape(pr.id))
		add(assigns, "Assign", "/projects/planning/bulk-partner?assignments="+url.QueryEscape(sc.ID))
		if len(actions) == 1 {
			actions[0].Key = "button"
		}
		if len(actions) > 0 {
			row.Cells = append(row.Cells, &screensv1.PageCell{Actions: actions})
		}
		t.Rows = append(t.Rows, row)
	}
	blocks := []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Table{Table: t}}}
	links := []*screensv1.PageLink{}
	if canAdd {
		links = append(links, &screensv1.PageLink{Text: "Add Schools", Href: page + "/schools/bulk-assign-drawer", Drawer: true})
	}
	if len(schools) > rosterShown {
		links = append(links, &screensv1.PageLink{Text: fmt.Sprintf("See all %d schools", len(schools)), Href: page})
	}
	if len(links) > 0 {
		blocks = append(blocks, panel("", &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: links}}}))
	}
	return blocks
}
