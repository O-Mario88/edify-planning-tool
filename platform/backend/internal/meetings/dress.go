package meetings

import (
	"slices"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Draw puts a person's meetings where they plan and follow their work: the
// buttons on Planning, the meetings on My Plan, and the way from an activity
// to its meeting.
func (s *Service) Draw(d *desk.Desk) {
	d.Draw("/planning", func(c *desk.Call, page *screensv1.GetPageResponse) error {
		if !slices.Contains(orgstructure.Planners, c.Person.RoleKey()) || page.GetHeader() == nil {
			return nil
		}
		a, _, err := regionOf(c)
		if err != nil {
			if _, said := desk.Said(err); said {
				return nil
			}
			return err
		}
		page.Header.Actions = append(PlanActions(a), slices.DeleteFunc(page.Header.Actions, func(a *screensv1.PageAction) bool { a.Primary = false; return false })...)
		return nil
	})
	d.Draw("/my-plan", s.drawPlan)
	d.Draw("/my-plan/([0-9a-z]{20,30})", func(c *desk.Call, page *screensv1.GetPageResponse) error {
		var id, title string
		found, err := c.One(`SELECT id::text, title FROM org_structure.online_session WHERE activity_id = $1 AND owner_user_id = $2`, []any{c.Args[0], c.Person.UserID}, &id, &title)
		if err != nil || !found || page.GetHeader() == nil {
			return err
		}
		for _, a := range page.Header.Actions {
			a.Primary = false
		}
		page.Header.Actions = append([]*screensv1.PageAction{{Key: "meeting", Label: "Open “" + cut(title, 60) + "”", Primary: true, Enabled: true, Href: Root + "/" + id}}, page.Header.Actions...)
		return nil
	})
}

func (s *Service) drawPlan(c *desk.Call, page *screensv1.GetPageResponse) error {
	fy := c.Query.Get("fy")
	if fy == "" {
		fy = schooldirectory.OperationalFY(c.Now)
	}
	in, err := desk.Column[string](c, `SELECT DISTINCT k.country_id::text FROM org_structure.online_session_country k JOIN org_structure.online_session s ON s.id = k.session_id WHERE s.owner_user_id = $1 AND s.fy = $2`, c.Person.UserID, fy)
	if err != nil || len(in) == 0 {
		return err
	}
	list, err := Briefs(c, c.Q, in, `s.owner_user_id = $2 AND s.fy = $3 AND s.status <> 'cancelled' ORDER BY s.status <> 'planned', s.starts_at, s.id`, c.Person.UserID, fy)
	if err != nil || len(list) == 0 {
		return err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		text, tone := x.State(c.Now)
		at := Root + "/" + x.ID
		r := regional.RowOf(regional.Cell(x.Starts.In(homecountry.Zone()).Format("2 Jan 2006 15:04")), regional.Link(x.Title, at), regional.Cell(regional.OrNone(strings.Trim(x.Course+" "+x.Cohort, " "))), regional.Cell(strings.Join(x.Countries, ", ")), regional.Cell(regional.Count(x.Schools)), regional.Cell(people(x)), regional.Cell(Modes.Label(x.Mode)), regional.Badge(text, tone))
		if x.Status == Planned {
			if x.Starts.Before(c.Now) || x.Started != nil {
				desk.Act(r, desk.Menu("Complete", at+"/complete"))
			}
			if x.Started == nil {
				desk.Act(r, desk.Menu("Start", at+"/start"), desk.Menu("Reschedule", at+"/move"))
			}
			desk.Act(r, desk.Menu("Edit", at+"/edit"), desk.Menu("Add people", at+"/people"))
			if x.Starts.After(c.Now) {
				if x.Sent == nil {
					desk.Act(r, desk.Menu("Send invitations", at+"/send"))
				} else {
					desk.Act(r, desk.Menu("Send a reminder", at+"/remind"))
				}
			}
			if x.Started == nil {
				desk.Act(r, desk.Menu("Cancel", at+"/cancel"))
			}
		}
		rows = append(rows, r)
	}
	b := regional.Paged("Meetings and orientations", "", []*screensv1.PageColumn{regional.Col("Date"), regional.Col("Activity"), regional.Col("Course"), regional.Col("Countries"), regional.Num("Schools"), regional.Num("Participants"), regional.Col("Mode"), regional.Col("Status")}, rows, c.Query, "meetings_page")
	i := slices.IndexFunc(page.Blocks, func(b *screensv1.PageBlock) bool { return b.GetTable() != nil })
	if i < 0 {
		i = len(page.Blocks)
	}
	page.Blocks = slices.Insert(page.Blocks, i, b)
	return nil
}
