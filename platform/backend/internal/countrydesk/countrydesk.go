// Package countrydesk is what country leadership records about the country as
// a whole, saved through Go: the decisions its two rules engines recommend
// (apps.leadership, apps.budget_intelligence and the Country Profile's review
// of them), its calendar's organization events, and the triage of a Business
// Transformation case.
package countrydesk

import (
	"slices"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
)

// The roles rbac does not name.
const (
	director       = "CountryDirector"
	humanResources = "HumanResources"
)

const (
	calendarPage = "/calendar"
	eventPath    = "/calendar/events"
	composer     = "Add an organization event"
	eventTitle   = 255
	eventDetails = 2000

	workspacePage = "/business-transformation"
	manageCases   = "businessTransformation.case.manage"
)

// Service makes the saves.
type Service struct{}

// Routes are the paths it saves.
func (s *Service) Routes() []desk.Route {
	return []desk.Route{
		{Path: eventPath, Gate: eventPath, Roles: []string{director, rbac.Admin, rbac.ImpactAssessment},
			Denied: "Only the Country Director can add calendar events.", Drawer: eventDrawer, Save: addEvent},
		{Path: workspacePage + "/cases/([^/]+)/triage", Gate: workspacePage, Drawer: triageDrawer, Save: triage},
		{Path: decisionsPath + "/rescan", Gate: decisionsPath, Drawer: rescanDrawer, Save: rescan},
		{Path: decisionsPath + "/(" + operational + "|" + financial + ")/([^/]+)", Gate: decisionsPath, Drawer: decisionDrawer, Save: decide},
	}
}

// Draw adds the controls the pages' own builders leave out.
func (s *Service) Draw(d *desk.Desk) {
	d.Draw(calendarPage, func(c *desk.Call, page *screensv1.GetPageResponse) error {
		// Added from the reader's own calendar: on somebody else's it would
		// read as an entry in theirs.
		if c.Is(director, rbac.Admin, rbac.ImpactAssessment) && c.Query.Get("person") == "" && page.GetHeader() != nil {
			// The page's own composer opens on the existing web; this takes
			// its place.
			page.Blocks = slices.DeleteFunc(page.Blocks, func(b *screensv1.PageBlock) bool { return b.GetPanel().GetTitle() == composer })
			page.Header.Actions = append(page.Header.Actions, desk.Button("Add other event", eventPath, false))
		}
		return nil
	})
	d.Draw(profilePage, drawDecisions)
}

// ── An organization event ──────────────────────────────────────────────────

func eventDrawer(*desk.Call) (*screensv1.PageDrawer, error) {
	title := desk.Input("text", "title", "Event name", "", true)
	most := int32(eventTitle)
	title.GetField().MaxLength, title.GetField().Placeholder = &most, "e.g. Annual strategy summit"
	return desk.Form(composer, "Country calendar", "Add and block date",
		desk.Line("The complete event date range will be unavailable for new visits and trainings."),
		title, desk.Day("start_date", "Start date", "", true, ""), desk.Day("end_date", "End date (optional)", "", false, ""),
		desk.Area("description", "Details (optional)", "", false, eventDetails, "Add venue or context for the team")), nil
}

func addEvent(c *desk.Call) (desk.Answer, error) {
	v := c.Values
	title, details := v.Text("title"), v.Text("description")
	from, to := v.Text("start_date"), v.Text("end_date")
	if to == "" {
		to = from
	}
	if title == "" || from == "" {
		return desk.Answer{}, desk.Refuse("Event name and start date are required.")
	}
	if len([]rune(title)) > eventTitle {
		return desk.Answer{}, desk.Refuse("Event name must be 255 characters or fewer.")
	}
	if len([]rune(details)) > eventDetails {
		return desk.Answer{}, desk.Refuse("Event details must be 2,000 characters or fewer.")
	}
	start, ok := desk.ISODay(from)
	end, also := desk.ISODay(to)
	if !ok || !also {
		return desk.Answer{}, desk.Refuse("Enter valid event dates.")
	}
	if end.Before(start) {
		return desk.Answer{}, desk.Refuse("End date cannot be before the start date.")
	}
	country := ""
	if _, err := c.One(`SELECT COALESCE(country, '') FROM staff_profile WHERE user_id = $1 LIMIT 1`, []any{c.Person.UserID}, &country); err != nil {
		return desk.Answer{}, err
	}
	if country == "" {
		country = homecountry.Name
	}
	var there bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM calendar_block WHERE title = $1 AND block_type = 'ORG_EVENT' AND start_date = $2 AND end_date = $3 AND country = $4)`,
		[]any{title, start, end, country}, &there); err != nil {
		return desk.Answer{}, err
	}
	if there {
		return desk.Answer{}, desk.Refuse("That calendar event already exists.")
	}
	id := cuid.New()
	if _, err := c.Exec(`INSERT INTO calendar_block (id, created_at, updated_at, title, description, block_type, start_date, end_date, country, applies_to_all_roles, created_by, is_active)
VALUES ($1, $2, $2, $3, $4, 'ORG_EVENT', $5, $6, $7, true, $8, true)`, id, c.Now, title, details, start, end, country, c.Person.UserID); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Audit("calendar.organization_event_created", "CalendarBlock", id, map[string]any{"title": title,
		"start_date": start.Format(time.DateOnly), "end_date": end.Format(time.DateOnly), "country": country}); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "'" + title + "' added. Visits and trainings are blocked on the event date(s).", Redirect: calendarPage}, nil
}

// ── A Business Transformation case ─────────────────────────────────────────

const (
	noCase     = "Business Transformation case not found."
	mayNotCase = "Only an authorized Business Transformation or country owner may triage a case."
	recorded   = "This case has already been triaged."
)

// openCase is the case as its reader may open it: its school and status.
func openCase(c *desk.Call, lock string) (school, status string, err error) {
	if !c.May(manageCases) {
		return "", "", desk.Refuse(mayNotCase)
	}
	a := &btportfolio.Args{}
	scoped, err := btportfolio.CasesWhere(c, c.Pool, c.Person, c.Now, a)
	if err != nil {
		return "", "", err
	}
	id := a.Add(c.Args[0])
	found, err := c.One(`SELECT COALESCE(s.name, ''), c.status FROM bt_case c JOIN school s ON s.id = c.school_id WHERE `+scoped+` AND c.id = `+id+lock,
		*a, &school, &status)
	if err == nil && !found {
		err = desk.Refuse(noCase)
	}
	return school, status, err
}

func triageDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	school, status, err := openCase(c, "")
	if err != nil {
		return nil, err
	}
	if status != "recommended" {
		return desk.Informs("Accept review", school, desk.Line(recorded)), nil
	}
	return desk.Confirm("Accept review", school, "The recommendation becomes an active Business Transformation case.", "Accept review")(c)
}

func triage(c *desk.Call) (desk.Answer, error) {
	_, status, err := openCase(c, " FOR UPDATE OF c")
	if err != nil {
		return desk.Answer{}, err
	}
	if status != "recommended" {
		return desk.Answer{}, desk.Refuse(recorded)
	}
	if _, err := c.Exec(`UPDATE bt_case SET status = 'active', triage_decision = 'accept', triage_reason = '', triaged_by = $2, triaged_at = $3,
 deferred_until = NULL, updated_at = $3 WHERE id = $1`, c.Args[0], c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Business Transformation triage decision saved.", Redirect: workspacePage}, nil
}
