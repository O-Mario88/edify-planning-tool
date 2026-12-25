package moneydesk

import (
	"fmt"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
)

// The Regional Vice President's own decisions (rvp_views): the annual
// budget, a Special Project's future and the strategy notes to a Country
// Director. The General Budget's are country.go's.

var executives = []string{regional, "Admin"}

// verdict is one decision on a Special Project and the stage it moves the
// project to, empty when it moves nothing.
type verdict struct{ Key, Label, Stage string }

var verdicts = []verdict{
	{"scale", "Approve Scale", "scaling"}, {"continue", "Continue Current Scope", "active"}, {"redesign", "Request Redesign", "under_review"},
	{"pause", "Pause New Assignments", "paused"}, {"reduce_budget", "Reduce Budget", ""}, {"increase_budget", "Increase Budget", ""},
	{"close", "Close Project", "closed"}, {"measure", "Request Additional Measurement", ""},
}

func (s *Service) annualDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	var fy, status string
	found, err := c.One(`SELECT fy, status FROM country_annual_budget WHERE id = $1`, []any{c.Args[0]}, &fy, &status)
	switch {
	case err != nil:
		return nil, err
	case !found:
		return nil, desk.Refuse(noAnnual)
	case status != "submitted_to_rvp":
		return nil, desk.Refuse(notWaiting)
	}
	if c.Args[1] == "approve" {
		return desk.Confirm("Approve annual budget", "FY "+fy, "The annual budget is approved and its baseline is locked. This cannot be undone here.", "Approve & lock baseline")(c)
	}
	return desk.Form("Return annual budget", "FY "+fy, "Return", desk.Area("note", "Reason for returning it", "", true, 512, "")), nil
}

func (s *Service) decideYear(c *desk.Call) (desk.Answer, error) {
	approve := c.Args[1] == "approve"
	fy, err := decideAnnual(c, c.Args[0], approve)
	if err != nil {
		return desk.Answer{}, err
	}
	if approve {
		return desk.Answer{Message: "Annual budget FY " + fy + " approved — baseline locked."}, nil
	}
	return desk.Answer{Message: "Annual budget FY " + fy + " returned."}, nil
}

func (s *Service) projectDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	var name string
	found, err := c.One(`SELECT name FROM project WHERE id = $1 AND deleted_at IS NULL`, []any{c.Args[0]}, &name)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, desk.Refuse("Project not found.")
	}
	options := desk.Choices{}
	for _, v := range verdicts {
		options = append(options, [2]string{v.Key, v.Label})
	}
	return desk.Form("Record a strategic decision", name, "Record decision",
		desk.Select("action", "Decision", "", true, options.Options("Choose a decision")),
		desk.Area("reason", "Reason", "", false, 2000, "Required when the decision changes the project's status"),
		desk.Line("Scaling, continuing, redesigning, pausing or closing changes the project's status. The Country Director is told.")), nil
}

func (s *Service) decideProject(c *desk.Call) (desk.Answer, error) {
	var v *verdict
	for i := range verdicts {
		if verdicts[i].Key == c.Values.Text("action") {
			v = &verdicts[i]
		}
	}
	if v == nil {
		return desk.Answer{}, desk.Refuse("Unknown project decision.")
	}
	id, reason := c.Args[0], c.Values.Text("reason")
	var stage any
	if v.Stage != "" {
		if reason == "" {
			return desk.Answer{}, desk.Refuse("%s changes the project's status — a reason is required.", v.Label)
		}
		stage = v.Stage
	}
	var name, was *string
	if _, err := c.One(`SELECT name, was FROM gateway_money_desk.decide_project($1, $2, $3, $4, $5, $6)`,
		[]any{id, v.Key, stage, c.Person.UserID, reason, c.Now}, &name, &was); err != nil {
		return desk.Answer{}, err
	}
	if name == nil {
		return desk.Answer{}, desk.Refuse("Project not found.")
	}
	moved := ""
	if v.Stage != "" && v.Stage != *was {
		moved = fmt.Sprintf(" Status: %s → %s.", *was, v.Stage)
	}
	directors, err := desk.Column[string](c, `SELECT id FROM "user" WHERE roles @> ARRAY['CountryDirector']::varchar[] AND status = 'active' ORDER BY id`)
	if err != nil {
		return desk.Answer{}, err
	}
	body := reason
	if body == "" {
		body = "strategic decision recorded."
	}
	for _, director := range directors {
		tell(c, "Project", id, "special_project_decision", "RVP decision: "+v.Label, *name+" — "+body+moved, director)
	}
	return desk.Answer{Message: fmt.Sprintf("%s recorded for %s.%s", v.Label, *name, moved)}, nil
}

// directors are who a strategy note can be addressed to.
func directors(c *desk.Call) (desk.Choices, error) {
	return c.Pairs(`SELECT id, name FROM "user" WHERE active_role = 'CountryDirector' AND status = 'active' AND is_active AND deleted_at IS NULL ORDER BY name, id`)
}

func (s *Service) noteDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	people, err := directors(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("New strategy note", "Guidance to a Country Director", "Send note",
		desk.Input("text", "priority", "Strategic priority", "", false), desk.Input("text", "scope", "Scope", "Regional", false),
		desk.Area("instruction", "Instruction", "", true, 4000, ""), desk.Area("expected_outcome", "Expected outcome", "", false, 2000, ""),
		desk.Select("responsible_cd_id", "Responsible Country Director", "", false, people.Options("No one yet")),
		desk.Day("deadline", "Deadline", "", false, ""), desk.Day("review_date", "Review date", "", false, "")), nil
}

func (s *Service) addNote(c *desk.Call) (desk.Answer, error) {
	instruction := c.Values.Text("instruction")
	if instruction == "" {
		return desk.Answer{}, desk.Refuse("Strategy note instruction is required.")
	}
	people, err := directors(c)
	if err != nil {
		return desk.Answer{}, err
	}
	var to, deadline, review any
	director := c.Values.Text("responsible_cd_id")
	if director != "" {
		if !people.Has(director) {
			return desk.Answer{}, desk.Refuse("Choose an active Country Director.")
		}
		to = director
	}
	for _, d := range []struct {
		field, words string
		into         *any
	}{{"deadline", "Deadline", &deadline}, {"review_date", "Review date", &review}} {
		if raw := c.Values.Text(d.field); raw != "" {
			day, err := time.Parse(time.DateOnly, raw)
			if err != nil {
				return desk.Answer{}, desk.Refuse("%s must be a date.", d.words)
			}
			*d.into = day
		}
	}
	var id string
	if _, err := c.One(`SELECT gateway_money_desk.strategy_note($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		[]any{c.Person.UserID, or(c.Values.Text("priority"), "General", 128), or(c.Values.Text("scope"), "Regional", 128), instruction,
			c.Values.Text("expected_outcome"), to, deadline, review, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	if director == "" {
		return desk.Answer{Message: "Strategy note recorded."}, nil
	}
	tell(c, "StrategyNote", id, "strategy_note_issued", "New strategic guidance from RVP", clip(instruction, 300), director)
	return desk.Answer{Message: "Strategy note recorded — the Country Director has been notified and a To-Do created."}, nil
}

// or is what was typed, at most n characters, or the default.
func or(typed, otherwise string, n int) string {
	if strings.TrimSpace(typed) == "" {
		return otherwise
	}
	return clip(typed, n)
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
