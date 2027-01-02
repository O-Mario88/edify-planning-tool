package targetdesk

import (
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targets"
)

// Fiscal Year Planning (apps.planning.fy_policy): a later year opened for
// planning, and its follow-up rule.

const (
	yearsPage   = "/planning/fiscal-years"
	yearPolicy  = "fiscal_year_planning_policy"
	policyRight = "planningPolicy.manage"
)

var homeCountry = homecountry.Name

func yearRoutes() []desk.Route {
	return []desk.Route{
		{Path: yearsPage, Form: "open", Save: openYear},
		{Path: yearsPage + `/(\d{4})/follow-up-rule`, Gate: yearsPage, Drawer: followUpDrawer, Save: followUpRule},
	}
}

type yearRow struct {
	ID         string
	OpenAt     *time.Time
	Start, End time.Time
	Training   bool
}

func policyOf(c *desk.Call, fy, lock string) (*yearRow, error) {
	rows, err := desk.Rows[yearRow](c, `SELECT id, planning_open_at, execution_start, execution_end, follow_up_visit_requires_prior_training
 FROM fiscal_year_planning_policy WHERE country = $1 AND fy = $2`+lock, homeCountry, fy)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// openYear is open_fy_planning for the year after the operational one.
func openYear(c *desk.Call) (desk.Answer, error) {
	var at *time.Time
	if raw := c.Values.Text("planning_open_at"); raw != "" {
		var day time.Time
		var err error
		for _, form := range []string{"2006-01-02T15:04", "2006-01-02T15:04:05", time.DateOnly} {
			if day, err = time.ParseInLocation(form, raw, c.Zone); err == nil {
				break
			}
		}
		if err != nil {
			return desk.Answer{}, desk.Refuse("Enter the opening date as a date and time.")
		}
		at = &day
	}
	if !c.May(policyRight) {
		return desk.Answer{}, desk.Refuse("Only the Country Director or Admin opens a fiscal year.")
	}
	fy := nextYear(c)
	start, end := targets.FYRange(fy)
	end = end.AddDate(0, 0, -1)
	made, err := c.Exec(`INSERT INTO fiscal_year_planning_policy (created_at, updated_at, id, country, fy, execution_start, execution_end,
  follow_up_visit_requires_prior_training, opened_by, updated_by, notes) VALUES ($1, $1, $2, $3, $4, $5, $6, false, '', '', '') ON CONFLICT (country, fy) DO NOTHING`,
		c.Now, cuid.New(), homeCountry, fy, start, end)
	if err != nil {
		return desk.Answer{}, err
	}
	row, err := policyOf(c, fy, " FOR UPDATE")
	if err != nil {
		return desk.Answer{}, err
	}
	var previous any
	if made == 0 {
		previous = map[string]any{"planningOpenAt": stampOrNull(row.OpenAt), "followUpRequiresTraining": row.Training}
	}
	was := row.OpenAt != nil && !row.OpenAt.After(c.Now)
	opens := c.Now
	switch {
	case at != nil:
		opens = *at
	case row.OpenAt != nil:
		opens = *row.OpenAt
	}
	training, notes := c.Values.Text("follow_up_requires_training") == "yes", c.Values.Text("notes")
	if _, err := c.Exec(`UPDATE fiscal_year_planning_policy SET planning_open_at = $2, follow_up_visit_requires_prior_training = $3,
  opened_by = COALESCE(NULLIF(opened_by, ''), $4), updated_by = $4, notes = COALESCE(NULLIF($5, ''), notes), updated_at = $6 WHERE id = $1`,
		row.ID, opens, training, c.Person.UserID, notes, c.Now); err != nil {
		return desk.Answer{}, err
	}
	action := "fy.planning_opened"
	if was {
		action = "fy.planning_policy_updated"
	}
	if err := c.AuditRow(desk.Row{Action: action, Kind: yearPolicy, ID: row.ID, Reason: notes, Payload: map[string]any{"fy": fy, "country": homeCountry,
		"previous": previous, "new": map[string]any{"planningOpenAt": moment(at, opens), "executionStart": row.Start.Format(time.DateOnly),
			"executionEnd": row.End.Format(time.DateOnly), "followUpRequiresTraining": training}}}); err != nil {
		return desk.Answer{}, err
	}
	if !was {
		if err := announce(c, row.ID, fy, row.Start); err != nil {
			return desk.Answer{}, err
		}
	}
	return desk.Answer{Message: "FY" + fy + " is open for planning.", Redirect: yearsPage}, nil
}

// announce is announce_fy_planning: the people who plan are told.
func announce(c *desk.Call, id, fy string, start time.Time) error {
	planners, err := desk.Column[string](c, `SELECT id FROM "user" WHERE is_active AND deleted_at IS NULL AND roles && ARRAY['CCEO', 'Program Lead', 'ProjectCoordinator']::varchar[]`)
	if err != nil {
		return err
	}
	c.Tells(desk.Notice{Event: "fy_planning_opened", Category: "planning", Priority: "normal", Title: "FY" + fy + " is open for planning",
		Body: "Plan FY" + fy + " activities for dates from " + start.Format("2 January 2006") + ".", Kind: yearPolicy, ID: id}, planners...)
	return nil
}

func followUpDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	fy := c.Args[0]
	row, err := policyOf(c, fy, "")
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, desk.Refuse("FY%s has no planning policy yet. Open the year first.", fy)
	}
	title, now := "Require a training", "No"
	if row.Training {
		title, now = "Allow without training", "Yes"
	}
	reason := desk.Input("text", "reason", "Reason", "", true)
	reason.GetField().Placeholder = "Reason for the change"
	return desk.Form(title, "FY"+fy, title, desk.Facts("Follow-up needs a prior training", now), reason), nil
}

// followUpRule is set_follow_up_rule: the rule turned the other way.
func followUpRule(c *desk.Call) (desk.Answer, error) {
	fy, reason := c.Args[0], c.Values.Text("reason")
	if !c.May(policyRight) {
		return desk.Answer{}, desk.Refuse("Only the Country Director or Admin changes this rule.")
	}
	if reason == "" {
		return desk.Answer{}, desk.Refuse("Give the reason the follow-up rule changes.")
	}
	row, err := policyOf(c, fy, " FOR UPDATE")
	if err != nil {
		return desk.Answer{}, err
	}
	if row == nil {
		return desk.Answer{}, desk.Refuse("FY%s has no planning policy yet. Open the year first.", fy)
	}
	if _, err := c.Exec(`UPDATE fiscal_year_planning_policy SET follow_up_visit_requires_prior_training = $2, updated_by = $3, updated_at = $4 WHERE id = $1`,
		row.ID, !row.Training, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "FY" + fy + " follow-up rule updated.", Redirect: yearsPage},
		c.AuditRow(desk.Row{Action: "planning.follow_up_rule_changed", Kind: yearPolicy, ID: row.ID, Reason: reason, Payload: map[string]any{"fy": fy,
			"previous": map[string]any{"followUpRequiresTraining": row.Training}, "new": map[string]any{"followUpRequiresTraining": !row.Training}}})
}

func nextYear(c *desk.Call) string {
	fy := schooldirectory.OperationalFY(c.Now.AddDate(1, 0, 0))
	return strings.TrimSpace(fy)
}

// stampOrNull is datetime.isoformat() of a moment read from the database.
func stampOrNull(t *time.Time) *string {
	if t == nil {
		return nil
	}
	form := "2006-01-02T15:04:05.000000-07:00"
	if t.Nanosecond()/1000 == 0 {
		form = "2006-01-02T15:04:05-07:00"
	}
	s := t.UTC().Format(form)
	return &s
}

// moment is an opening moment as it was given, in the reader's offset, or
// as the database holds it.
func moment(given *time.Time, opens time.Time) string {
	if given != nil {
		return given.Format("2006-01-02T15:04:05-07:00")
	}
	return *stampOrNull(&opens)
}

// drawYears gives each year's follow-up rule its button.
func drawYears(c *desk.Call, page *screensv1.GetPageResponse) error {
	if !c.May(policyRight) {
		return nil
	}
	desk.Tables(page, func(t *screensv1.PageTable) {
		for _, row := range t.Rows {
			if len(row.Cells) != 5 {
				continue
			}
			for _, flip := range []string{"Require a training", "Allow without training"} {
				if text, found := strings.CutSuffix(row.Cells[4].Text, " "+flip); found {
					row.Cells[4].Text = text
					desk.Act(row, desk.Button(flip, yearsPage+"/"+strings.TrimPrefix(row.Cells[0].Text, "FY")+"/follow-up-rule", false))
				}
			}
		}
	})
	return nil
}

// Draw puts the actions on the pages.
func (s *Service) Draw(d *desk.Desk) {
	d.Draw(yearsPage, drawYears)
	d.Draw(teamTargetsPage, drawTeamTargets)
	d.Draw(officerPage, drawInbox)
}
