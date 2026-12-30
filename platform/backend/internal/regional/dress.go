package regional

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/navigation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// menu is the regional pages in a reader's menu, but for EdTech, whose pages
// have their own (internal/edtech): Icon is the existing item
// whose drawing each uses.
var menu = []struct{ page, label, icon string }{
	{"workspace", "My Workspace", "dashboard"}, {"countries", "Countries", "country_planning_oversight"}, {"direct-reports", "Direct Reports", "staff"},
	{"priorities", "Regional Priorities", "priorities_master"}, {"work-plan", "Regional Work Plan", "work_plan"}, {"performance", "Regional Performance", "team_performance"},
	{"programs", "Program Oversight", "core_schools_oversight"}, {"hr", "HR Oversight", "hr_analytics"}, {"business-transformation", "Business Transformation", "business_transformation"},
	{"budget", "Finance", "monthly_budget"},
	{"reports", "Regional Reports", "reports"}, {"tasks", "Tasks and Follow-ups", "my_actions"}, {"warnings", "Early Warnings", "analytics"}, {"structure", "Regional Structure", "org_structure"},
}

// Online Training is not among them: Teacher Online Learning is that work's
// entry, and its dashboard links to the sessions.

// folded are the pages that the Teacher Online Learning Manager's own pages
// took over: their dashboard, meetings and reports. The two still theirs,
// the region's reports and tasks, open from that dashboard.
var folded = []string{"workspace", "reports", "tasks"}

// manages is whether somebody's only regional work is teacher online
// learning.
func manages(a *orgstructure.Access) bool {
	return len(a.Held) > 0 && !slices.ContainsFunc(a.Held, func(x orgstructure.Appointment) bool { return x.Position.Key != orgstructure.OTC })
}

// Menu is what a reader's position opens, decided as the pages decide it.
func (s *Service) Menu(ctx context.Context, p auth.Principal) ([]navigation.Extra, error) {
	if p.InActingAppointment || p.UserID == "" {
		return nil, nil
	}
	access, err := orgstructure.Resolve(ctx, s.db, p, s.today())
	if err != nil {
		return nil, err
	}
	out := []navigation.Extra{}
	for _, m := range menu {
		pg := pages[m.page]
		open := len(access.Regions(pg.permission)) > 0
		if pg.anyone && pg.permission == "" {
			open = len(access.Held) > 0
		}
		if m.page == "workspace" && len(access.Held) > 0 && access.Held[0].Position.Key == orgstructure.RVP {
			open = false // the RVP's own page is their dashboard
		}
		if slices.Contains(folded, m.page) && manages(access) {
			open = false
		}
		if m.page == "structure" && access.Admin {
			open = true
		}
		if open {
			out = append(out, navigation.Extra{Label: m.label, URL: Root + "/" + m.page, Icon: m.icon, Key: "regional_" + m.page})
		}
	}
	return out, nil
}

// Draw adds the region to the existing pages a position's work also shows
// on: the person's performance and the conversation about it.
func (s *Service) Draw(d *desk.Desk) {
	d.Draw("/my-performance", func(c *desk.Call, page *screensv1.GetPageResponse) error {
		return s.addTargets(c, c.Person.UserID, "", c.Query.Get("fy"), page)
	})
	d.Draw("/performance-conversation", func(c *desk.Call, page *screensv1.GetPageResponse) error {
		staff := c.Query.Get("staff")
		if staff == "" {
			staff = c.Person.StaffProfileID
		}
		return s.addTargets(c, "", staff, c.Query.Get("fy"), page)
	})
}

// addTargets appends the priorities the RVP gave a person, for a page whose
// own gate already let the reader see that person.
func (s *Service) addTargets(ctx context.Context, user, staff, fy string, page *screensv1.GetPageResponse) error {
	if page.GetRedirect() != "" || user == "" && staff == "" {
		return nil
	}
	if fy == "" {
		fy = schooldirectory.OperationalFY(s.now())
	}
	// Most people hold none: one question first.
	var holds bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM org_structure.goal_share x JOIN org_structure.goal g ON g.id = x.goal_id AND g.status = 'active' AND g.fy = $3
 WHERE x.status = 'active' AND (x.user_id = $1 OR x.user_id = (SELECT user_id FROM staff_profile WHERE id = $2)))`, user, staff, fy).Scan(&holds); err != nil {
		return fmt.Errorf("regional: reading whether a person holds priorities: %w", err)
	}
	if !holds {
		return nil
	}
	today := s.today()
	st, err := orgstructure.Load(ctx, s.db, today)
	if err != nil {
		return err
	}
	for _, a := range st.Appointments {
		if a.UserID != user && (staff == "" || a.StaffID != staff) || a.Position.Key == orgstructure.RVP {
			continue
		}
		region, _ := st.Region(a.RegionID)
		v := &view{Access: st.Access(auth.Principal{}), ctx: ctx, s: s, region: region, today: today, fy: fy}
		goals, err := readGoals(ctx, s.db, a.RegionID, fy)
		if err != nil {
			return err
		}
		shares, err := readShares(ctx, s.db, a.RegionID, fy)
		if err != nil {
			return err
		}
		r, err := s.result(ctx, st, a, goals, shares, fy, today)
		if err != nil {
			return err
		}
		if len(r.Goals) == 0 {
			continue
		}
		b := v.heldTable(r, false)
		b.GetTable().Title = "Regional priorities (" + a.Position.Title + ")"
		b.GetTable().Footnote = "Given by the Regional Vice President. With the approved contract they come to " + percent(r.Pct) + "."
		if a.Position.Key == orgstructure.RPL {
			b.GetTable().HeaderLink = areasLink(fy)
		}
		page.Blocks = append(page.Blocks, b)
	}
	return nil
}

// SchoolSessions is the online training a school was invited to.
func (s *Service) SchoolSessions(ctx context.Context, school string) (*screensv1.PageBlock, error) {
	rows, err := s.db.Query(ctx, `SELECT x.title, COALESCE(i.display_name, ''), x.starts_at, x.status, o.teachers_attended, o.leaders_attended, o.completed, o.follow_up, o.follow_up_done_at FROM org_structure.online_session_school o
 JOIN org_structure.online_session x ON x.id = o.session_id LEFT JOIN activity_catalogue_item i ON i.id = x.catalogue_item_id WHERE o.school_id = $1 ORDER BY x.starts_at DESC, x.id LIMIT 25`, school)
	if err != nil {
		return nil, fmt.Errorf("regional: reading a school's online training: %w", err)
	}
	var title, course, status, follow string
	var at time.Time
	var teachers, leaders, completed *int
	var done *time.Time
	out := []*screensv1.PageRow{}
	number := func(n *int) string {
		if n == nil {
			return none
		}
		return count(*n)
	}
	if _, err := pgx.ForEachRow(rows, []any{&title, &course, &at, &status, &teachers, &leaders, &completed, &follow, &done}, func() error {
		state := sessionStates[status]
		owed := orNone(follow)
		if follow != "" && done != nil {
			owed = "Done: " + follow
		}
		out = append(out, row(&screensv1.PageCell{Text: title, Strong: true}, cell(course), cell(at.In(zone).Format("2 Jan 2006")), cell(number(teachers)), cell(number(leaders)), cell(number(completed)), cell(owed), badge(state[0], state[1])))
		return nil
	}); err != nil {
		return nil, fmt.Errorf("regional: reading a school's online training: %w", err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return table("Online training", "", []*screensv1.PageColumn{col("Session"), col("Course"), col("Date"), num("Teachers"), num("Leaders"), num("Completed"), col("Follow-up"), col("State")}, out), nil
}
