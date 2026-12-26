package hrdesk

import (
	"slices"
	"strconv"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/leaveapprovals"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
)

// What leave is counted against: each leave type's rules, the recorded
// public holidays, the days the organisation blocks, and the answers to
// policy comments.

const (
	policiesPage   = "/leave/policies"
	holidaysPage   = "/public-holidays"
	compliancePage = "/policy-compliance"

	holidayBlock = "PUBLIC_HOLIDAY"

	mostDays   = 365
	noteLength = 400
)

var uganda = homecountry.Name

// longest is the most a name of either calendar holds.
var longest int32 = 255

func ruleRoutes(s *Service) []desk.Route {
	editors := []string{humanResources, countryDirector, rbac.Admin}
	const denied = "Only Human Resources, a Country Director or an Admin changes the calendar."
	return []desk.Route{
		{Path: policiesPage + "/holidays/add", Gate: policiesPage, Drawer: s.holidayDrawer, Save: s.addHoliday},
		{Path: policiesPage + "/holidays/([^/]+)/remove", Gate: policiesPage, Save: s.removeHoliday,
			Drawer: desk.Confirm("Remove public holiday", "", "Leave and field work will treat it as a working day again.", "Remove holiday")},
		{Path: policiesPage + "/([a-z0-9_-]+)/edit", Gate: policiesPage, Drawer: s.policyDrawer, Save: s.savePolicy},
		{Path: holidaysPage + "/add", Gate: holidaysPage, Roles: editors, Denied: denied, Drawer: s.blockDrawer, Save: s.addBlock},
		{Path: holidaysPage + "/seed", Gate: holidaysPage, Roles: editors, Denied: denied, Save: s.seedBlocks,
			Drawer: desk.Confirm("Seed default blocks", "", "Adds the staff conference week and the Q3 planning blackout when they are not there yet.", "Add default blocks")},
		{Path: holidaysPage + "/([^/]+)/remove", Gate: holidaysPage, Roles: editors, Denied: denied, Save: s.removeBlock,
			Drawer: desk.Confirm("Remove calendar block", "", "Those days open for planning again.", "Remove block")},
		{Path: compliancePage + "/comments/([^/]+)", Gate: compliancePage, Drawer: s.commentDrawer, Save: s.answerComment},
	}
}

func ruleAudit(c *desk.Call, action, id, label string, before map[string]any) error {
	return c.Audit(action, "leave_policy", id, map[string]any{"before": before, "label": label})
}

// ── Leave types ─────────────────────────────────────────────────────────────

var approvers = []string{rbac.ProgramLead, countryDirector, "RegionalVicePresident", humanResources, rbac.Admin}

func policyOf(c *desk.Call) (leaveapprovals.Policy, error) {
	kinds, err := policies(c)
	if err != nil {
		return leaveapprovals.Policy{}, err
	}
	at := slices.IndexFunc(kinds, func(p leaveapprovals.Policy) bool { return p.Kind == c.Args[0] })
	if at < 0 {
		return leaveapprovals.Policy{}, desk.Refuse(desk.NoPage)
	}
	return kinds[at], nil
}

func yes(on bool) string {
	if on {
		return "yes"
	}
	return "no"
}

func (s *Service) policyDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	p, err := policyOf(c)
	if err != nil {
		return nil, err
	}
	roles := desk.Choices{}
	for _, r := range approvers {
		roles = append(roles, [2]string{r, r})
	}
	either := func(yes, no string) []*screensv1.DrawerOption {
		return desk.Choices{{"yes", yes}, {"no", no}}.Options("")
	}
	return desk.Form(p.Label, "Applies to requests made from now on.", "Save policy",
		desk.Input("number", "entitlement", "Entitlement (days per year)", strconv.Itoa(p.Entitlement), true),
		desk.Select("approver_role", "Approver role", p.Approver, true, roles.Options("")),
		desk.Select("requires_attachment", "Requires attachment", yes(p.NeedsDocument), true, either("Yes", "No")),
		desk.Select("weekends_count", "Weekends count", yes(p.CountsWeekends), true, either("Include weekends", "Exclude weekends")),
		desk.Select("public_holidays_count", "Public holidays count", yes(p.CountsHolidays), true, either("Include public holidays", "Exclude public holidays"))), nil
}

func (s *Service) savePolicy(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	if err := seedPolicies(c); err != nil {
		return none, err
	}
	p, err := policyOf(c)
	if err != nil {
		return none, err
	}
	days, err := strconv.Atoi(c.Values.Text("entitlement"))
	if err != nil {
		return none, desk.Refuse("Entitlement must be a whole number of days.")
	}
	if days < 0 || days > mostDays {
		return none, desk.Refuse("Entitlement must be between 0 and 365 days.")
	}
	role := c.Values.Text("approver_role")
	if !desk.Among(role, approvers...) {
		return none, desk.Refuse("Choose who approves this leave.")
	}
	var id string
	if _, err := c.One(`UPDATE leave_type_policy SET annual_entitlement = $2, requires_attachment = $3, approver_role = $4, weekends_count = $5, public_holidays_count = $6,
  updated_at = $7 WHERE leave_type = $1 RETURNING id`, []any{p.Kind, days, c.Values.Text("requires_attachment") == "yes", role,
		c.Values.Text("weekends_count") == "yes", c.Values.Text("public_holidays_count") == "yes", c.Now}, &id); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Leave policy for '" + p.Label + "' updated successfully.", Redirect: policiesPage},
		ruleAudit(c, "hr.leave_policy_updated", id, p.Label, map[string]any{"annual_entitlement": p.Entitlement, "requires_attachment": p.NeedsDocument,
			"approver_role": p.Approver, "weekends_count": p.CountsWeekends, "public_holidays_count": p.CountsHolidays})
}

// ── Public holidays ─────────────────────────────────────────────────────────

func (s *Service) holidayDrawer(*desk.Call) (*screensv1.PageDrawer, error) {
	return desk.Form("Add public holiday", "Planning treats it as a holiday for every team.", "Add holiday",
		desk.Field(&desk.F{Kind: "text", Name: "holiday_name", Label: "Holiday name", Required: true, Placeholder: "e.g. Eid al-Fitr", MaxLength: &longest}),
		desk.Day("holiday_date", "Date", "", true, "")), nil
}

func (s *Service) addHoliday(c *desk.Call) (desk.Answer, error) {
	none, name, on := desk.Answer{}, c.Values.Text("holiday_name"), c.Values.Text("holiday_date")
	if name == "" || on == "" {
		return none, desk.Refuse("A holiday name and date are both required.")
	}
	day, ok := desk.ISODay(on)
	if !ok {
		return none, desk.Refuse("Enter the holiday's date.")
	}
	id := cuid.New()
	made, err := c.Exec(`INSERT INTO public_holiday (id, created_at, updated_at, name, date) VALUES ($1, $2, $2, $3, $4) ON CONFLICT (date) DO NOTHING`, id, c.Now, name, day)
	if err != nil {
		return none, err
	}
	if made == 0 {
		return none, desk.Refuse("A holiday already exists on %s.", on)
	}
	if err := ruleAudit(c, "hr.public_holiday_added", id, name+" ("+on+")", map[string]any{}); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Public holiday '" + name + "' added.", Redirect: policiesPage}, dayOffs(c, "")
}

func (s *Service) removeHoliday(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	var name, on string
	found, err := c.One(`DELETE FROM public_holiday WHERE id = $1 RETURNING name, date::text`, []any{c.Args[0]}, &name, &on)
	if err != nil {
		return none, err
	}
	if !found {
		return none, desk.Refuse("That public holiday no longer exists.")
	}
	if err := ruleAudit(c, "hr.public_holiday_removed", c.Args[0], name+" ("+on+")", map[string]any{"name": name, "date": on}); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Public holiday removed.", Redirect: policiesPage}, dayOffs(c, "")
}

// ── The organisation's calendar ─────────────────────────────────────────────

var blockKinds = desk.Choices{{holidayBlock, "Public Holiday"}, {"BLACKOUT_DATE", "Blackout Date"}, {"STAFF_CONFERENCE", "Staff Conference Week"},
	{"REGIONAL_EVENT", "Regional Event"}, {"CUSTOM_BLOCK", "Custom Block"}}

func (s *Service) blockDrawer(*desk.Call) (*screensv1.PageDrawer, error) {
	return desk.Form("Add Calendar Block", "", "Save block",
		desk.Field(&desk.F{Kind: "text", Name: "title", Label: "Title", Required: true, MaxLength: &longest}),
		desk.Select("block_type", "Block type", holidayBlock, true, blockKinds.Options("")),
		desk.Day("start_date", "Start date", "", true, ""), desk.Day("end_date", "End date", "", true, ""),
		desk.Area("description", "Description", "", false, 2000, ""),
		desk.Tick("applies_to_all_roles", "Applies to all roles", true, "")), nil
}

func block(c *desk.Call, title, about any, kind string, start, end time.Time, everyone bool) error {
	_, err := c.Exec(`INSERT INTO calendar_block (id, created_at, updated_at, title, description, block_type, start_date, end_date, country, applies_to_all_roles, created_by, is_active)
 VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9, $10, TRUE)`, cuid.New(), c.Now, title, about, kind, start, end, uganda, everyone, c.Person.UserID)
	return err
}

func (s *Service) addBlock(c *desk.Call) (desk.Answer, error) {
	none, title, kind := desk.Answer{}, c.Values.Text("title"), c.Values.Text("block_type")
	start, ok := desk.ISODay(c.Values.Text("start_date"))
	end, ok2 := desk.ISODay(c.Values.Text("end_date"))
	switch {
	case title == "":
		return none, desk.Refuse("Give the block a title.")
	case !blockKinds.Has(kind):
		return none, desk.Refuse("Choose what kind of block this is.")
	case !ok || !ok2:
		return none, desk.Refuse("Enter the first and last day.")
	case end.Before(start):
		return none, desk.Refuse("End date cannot be before start date.")
	}
	if err := block(c, title, c.Values.Text("description"), kind, start, end, c.Values.On("applies_to_all_roles")); err != nil {
		return none, err
	}
	done := desk.Answer{Message: "Calendar Block added successfully.", Redirect: holidaysPage}
	if kind != holidayBlock {
		return done, nil
	}
	return done, dayOffs(c, "")
}

func (s *Service) removeBlock(c *desk.Call) (desk.Answer, error) {
	var kind string
	found, err := c.One(`DELETE FROM calendar_block WHERE id = $1 RETURNING block_type`, []any{c.Args[0]}, &kind)
	if err != nil {
		return desk.Answer{}, err
	}
	done := desk.Answer{Message: "Calendar Block removed.", Redirect: holidaysPage}
	if !found || kind != holidayBlock {
		return done, nil
	}
	return done, dayOffs(c, "")
}

func (s *Service) seedBlocks(c *desk.Call) (desk.Answer, error) {
	for _, b := range []struct {
		title, kind string
		start, end  time.Time
	}{
		{"Staff Conference Week", "STAFF_CONFERENCE", date(2026, 7, 20), date(2026, 7, 24)},
		{"Q3 Planning Blackout", "BLACKOUT_DATE", date(2026, 9, 1), date(2026, 9, 4)},
	} {
		var some bool
		if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM calendar_block WHERE title = $1 AND start_date = $2 AND end_date = $3)`, []any{b.title, b.start, b.end}, &some); err != nil {
			return desk.Answer{}, err
		}
		if some {
			continue
		}
		if err := block(c, b.title, nil, b.kind, b.start, b.end, true); err != nil {
			return desk.Answer{}, err
		}
	}
	return desk.Answer{Message: "Default calendar blocks seeded successfully.", Redirect: holidaysPage}, nil
}

func date(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// ── Policy comments ─────────────────────────────────────────────────────────

type comment struct{ ID, Author, Role, Country, Body, Response, Title string }

// commentOf is a comment in the reader's queue (CommentService.queue): a
// Country Director's are the ones that name no country, as the page lists
// them.
func commentOf(c *desk.Call, lock bool) (*comment, error) {
	if !c.May("policies.review_comments") {
		return nil, desk.Refuse("Policy comments are private.")
	}
	sql := `SELECT k.id, k.author_id, k.author_role, k.author_country, k.body, k.response, d.title FROM document_comment k JOIN document_asset d ON d.id = k.document_id
 WHERE k.id = $1 AND k.status <> 'archived'`
	if c.Is(countryDirector) {
		sql += " AND k.author_country = ''"
	}
	if lock {
		sql += " FOR UPDATE OF k"
	}
	rows, err := desk.Rows[comment](c, sql, c.Args[0])
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse(desk.NoPage)
	}
	return &rows[0], nil
}

func (s *Service) commentDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	k, err := commentOf(c, false)
	if err != nil {
		return nil, err
	}
	return desk.Form("Reply to a policy comment", k.Title+" · "+k.Role, "Send response",
		desk.Line(k.Body), desk.Area("response", "Your response", k.Response, true, 4000, "Reply to this person"),
		desk.Tick("resolve", "Resolve", false, "")), nil
}

func (s *Service) answerComment(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	k, err := commentOf(c, true)
	if err != nil {
		return none, err
	}
	said, resolve := c.Values.Text("response"), c.Values.On("resolve")
	if said == "" {
		return none, desk.Refuse("Write a response before sending it.")
	}
	status := "responded"
	if resolve {
		status = "resolved"
	}
	if _, err := c.Exec(`UPDATE document_comment SET response = $2, responded_by = $3::varchar, responded_at = $4, status = $5, owner_id = COALESCE(NULLIF(owner_id, ''), $3::varchar),
  resolved_at = CASE WHEN $6 THEN $4 ELSE resolved_at END, updated_at = $4 WHERE id = $1`, k.ID, said, c.Person.UserID, c.Now, status, resolve); err != nil {
		return none, err
	}
	if err := c.Audit("documents.comment_reviewed", "document_comment", k.ID, map[string]any{"resolved": resolve}); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Response sent.", Redirect: compliancePage}, c.Trigger(desk.Notice{Event: "documents.comment_response", Category: "policy", Priority: "normal",
		Title: "Response on " + k.Title, Body: clip(said, noteLength), Kind: "document_comment", ID: k.ID}, k.Author)
}

func clip(s string, most int) string {
	if r := []rune(s); len(r) > most {
		return string(r[:most])
	}
	return s
}
