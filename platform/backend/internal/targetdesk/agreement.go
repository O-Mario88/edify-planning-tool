package targetdesk

import (
	"context"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targets"
)

// The Regional Vice President's answer to a country's priorities, before the
// Country Director publishes them (targets.Agreement).

const vicePresident = "RegionalVicePresident"

// reads lets targets read as the call does, in a save or before one.
type reads struct{ c *desk.Call }

type oneRow struct {
	c    *desk.Call
	sql  string
	args []any
}

func (r reads) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	return oneRow{r.c, sql, args}
}

func (r oneRow) Scan(dest ...any) error {
	found, err := r.c.One(r.sql, r.args, dest...)
	if err == nil && !found {
		return pgx.ErrNoRows
	}
	return err
}

func agreementRoute() desk.Route {
	return desk.Route{Path: settingPage + "/agree/([0-9]{4})", Gate: settingPage, Drawer: agreeDrawer, Save: agree}
}

// toAgree is the year's priorities, ready for the Vice President's answer.
func toAgree(c *desk.Call) (*targets.Agreement, error) {
	if !c.Is(vicePresident) || !c.May(approveRight) {
		return nil, desk.Refuse("The Regional Vice President agrees a country's priorities with its Country Director.")
	}
	a, err := targets.ReadAgreement(c, reads{c}, c.Args[0])
	switch {
	case err != nil:
		return nil, err
	case a == nil:
		return nil, desk.Refuse("%s has no priorities for FY%s yet.", homecountry.Name, c.Args[0])
	case a.Published:
		return nil, desk.Refuse("These priorities are already published. A figure now changes only with a recorded reason.")
	case a.Open > 0:
		return nil, desk.Refuse("The Country Director has still to confirm %s of these priorities.", plural(int64(a.Open), "figure"))
	case a.Agreed():
		return nil, desk.Refuse("These priorities are already agreed.")
	}
	return a, nil
}

func agreeDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, err := toAgree(c)
	if err != nil {
		return nil, err
	}
	var goals, measured int
	if _, err := c.One(`SELECT count(DISTINCT p.id), count(*) FROM hr_priority_milestone m JOIN hr_strategic_priority p ON p.id = m.priority_id
 WHERE p.fy = $1 AND p.level = 'country' AND p.country_id = $2 AND p.cycle_id IS NOT NULL`, []any{c.Args[0], homeCountry}, &goals, &measured); err != nil {
		return nil, err
	}
	note := desk.Area("note", "What should change", "", true, 0, "Name the milestone and the figure")
	note.ShowWhen = []*screensv1.DrawerCondition{{Field: "answer", Values: []string{"return"}}}
	return desk.Form("Agree "+homecountry.Name+"'s priorities", "FY"+c.Args[0], "Save answer",
		desk.Facts("Priorities", strconv.Itoa(goals), "Milestones", strconv.Itoa(measured)),
		desk.Line("The page behind this form lists every milestone with its target. Once you agree, the Country Director publishes them, and Impact Assessment and the Program Leads set each lead's target."),
		desk.Field(&desk.F{Kind: "hidden", Name: "figures", Value: a.Figures}),
		desk.Select("answer", "Your answer", "", true, desk.Choices{{"agree", "Agree these priorities"}, {"return", "Ask for changes"}}.Options("Choose")), note), nil
}

// agree keeps the answer against the figures the Vice President read.
func agree(c *desk.Call) (desk.Answer, error) {
	if _, err := c.Exec(`SELECT 1 FROM hr_strategic_priority WHERE fy = $1 AND level = 'country' AND country_id = $2 FOR UPDATE`, c.Args[0], homeCountry); err != nil {
		return desk.Answer{}, err
	}
	a, err := toAgree(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if c.Values.Text("figures") != a.Figures {
		return desk.Answer{}, desk.Refuse("A figure changed while this was open. Read the priorities again, then answer.")
	}
	fy, note := c.Args[0], strings.TrimSpace(c.Values.Text("note"))
	directors, err := desk.Column[string](c, `SELECT sp.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
 WHERE sp.deleted_at IS NULL AND u.status = 'active' AND $1 = ANY(u.roles) ORDER BY sp.id`, director)
	if err != nil {
		return desk.Answer{}, err
	}
	tell := desk.Notice{Event: "country_priorities.agreed", Category: "performance", Priority: "high", Title: "The Vice President agreed the priorities",
		Body: homecountry.Name + "'s priorities for FY" + fy + " are agreed. You can publish them now.", Kind: targets.PrioritiesKind, ID: a.Figures}
	action, message := targets.PrioritiesAgreed, homecountry.Name+"'s priorities for FY"+fy+" are agreed. The Country Director can publish them now."
	switch c.Values.Text("answer") {
	case "agree":
	case "return":
		if note == "" {
			return desk.Answer{}, desk.Refuse("Say what should change.")
		}
		action, message = targets.PrioritiesReturned, "Your note was sent to the Country Director. You are asked again once a figure changes."
		tell.Event, tell.Title, tell.Body = "country_priorities.returned", "The Vice President asks for changes to the priorities", clip(note, 500)
	default:
		return desk.Answer{}, desk.Refuse("Choose whether you agree or ask for changes.")
	}
	if err := c.Audit(action, targets.PrioritiesKind, a.Figures, map[string]any{"fy": fy, "country": homeCountry, "note": note}); err != nil {
		return desk.Answer{}, err
	}
	c.Tells(tell, directors...)
	return backToSetting(message, fy), nil
}

// agreedFirst refuses to publish what the Vice President has not agreed.
func agreedFirst(c *desk.Call, fy string) error {
	a, err := targets.ReadAgreement(c, reads{c}, fy)
	if err != nil || a == nil || a.Agreed() {
		return err
	}
	if a.Action == targets.PrioritiesReturned {
		return desk.Refuse("The Regional Vice President asked for changes to these priorities. Change the figures, and they are asked again.")
	}
	return desk.Refuse("The Regional Vice President has not agreed these priorities yet. They were asked on their To-Do list.")
}
