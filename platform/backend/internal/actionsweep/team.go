package actionsweep

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningoversight"
)

// teamIssues are the asks a Country Director may make of a Programme Lead
// (cd_workspace.html), in the page's order.
var teamIssues = [][2]string{{"team_execution_risk", "Recovery plan"}, {"team_partner_backlog", "Partner backlog"},
	{"team_costing_backlog", "Costing backlog"}}

const (
	teamNotTheirs = "Delegating work here belongs to the Country Director. You can read this page but not send from it."
	teamNoPlan    = "That team has no planned work in this period."
	teamNotTrue   = "That condition is not currently true of this team, so there is nothing to send."
	teamNoLead    = "That team has no Program Lead on record, so there is nobody to hold responsible."
	teamNoSchool  = "This team has no planned school work in the period, so there is no record to attach the ask to."
)

func (g GapAsks) team(ctx context.Context, p auth.Principal, query url.Values) (planningoversight.TeamAsk, error) {
	return planningoversight.NewService(g.DB, g.Now).TeamAskFor(ctx, p, strings.TrimSpace(query.Get("program_lead")), query)
}

// TeamDrawer is "Send to <Programme Lead>" on the Country Plan: the asks
// that are true of their team in the period, and a note.
func (g GapAsks) TeamDrawer(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.PageDrawer, string, error) {
	if !planningoversight.MayAskLeads(p.ActiveRole) {
		return nil, teamNotTheirs, nil
	}
	ask, err := g.team(ctx, p, query)
	switch {
	case err != nil:
		return nil, "", err
	case !ask.Planned:
		return nil, teamNoPlan, nil
	case len(ask.Issues) == 0:
		return nil, teamNotTrue, nil
	}
	var name string
	err = g.DB.QueryRow(ctx, `SELECT COALESCE(NULLIF(u.name, ''), u.email) FROM staff_profile s JOIN "user" u ON u.id = s.user_id WHERE s.id = $1`,
		strings.TrimSpace(query.Get("program_lead"))).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, teamNoLead, nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("actionsweep: the team's Lead: %w", err)
	}
	issue := &screensv1.DrawerField{Name: "issue", Label: "What to ask for", Kind: "select", Required: true, Value: ask.Issues[0]}
	for _, i := range teamIssues {
		if slices.Contains(ask.Issues, i[0]) {
			issue.Options = append(issue.Options, &screensv1.DrawerOption{Value: i[0], Label: i[1]})
		}
	}
	return &screensv1.PageDrawer{
		Title: "Send to " + name, CanSubmit: true, SubmitLabel: "Send", CancelLabel: "Cancel",
		Items: []*screensv1.DrawerItem{
			{Kind: &screensv1.DrawerItem_Text{Text: "Ask " + name + " to act on their team's plan. It is tracked under Actions Sent until it is resolved."}},
			{Kind: &screensv1.DrawerItem_Field{Field: issue}},
			{Kind: &screensv1.DrawerItem_Field{Field: &screensv1.DrawerField{Name: "note", Label: "Note (optional)", Kind: "textarea"}}},
		},
	}, "", nil
}

// TeamSend is country_planning_send_action_view: the condition is read again
// before the ask is written. A *SendError is a refusal to show.
func (g GapAsks) TeamSend(ctx context.Context, p auth.Principal, query url.Values, issue, note string, origin activities.Origin) (string, error) {
	if !planningoversight.MayAskLeads(p.ActiveRole) {
		return "", refuse("%s", teamNotTheirs)
	}
	ask, err := g.team(ctx, p, query)
	switch {
	case err != nil:
		return "", err
	case !ask.Planned:
		return "", refuse("%s", teamNoPlan)
	case !slices.Contains(ask.Issues, strings.TrimSpace(issue)):
		return "", refuse("%s", teamNotTrue)
	}
	issue = strings.TrimSpace(issue)
	now := g.Now().Truncate(time.Microsecond)
	tx, err := g.DB.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return "", fmt.Errorf("actionsweep: opening the ask: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var lead, recipient string
	err = tx.QueryRow(ctx, `SELECT id, COALESCE(user_id, '') FROM staff_profile WHERE id = $1`,
		strings.TrimSpace(query.Get("program_lead"))).Scan(&lead, &recipient)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && recipient == "") {
		return "", refuse("%s", teamNoLead)
	}
	if err != nil {
		return "", fmt.Errorf("actionsweep: the team's Lead: %w", err)
	}
	if ask.SchoolID == "" {
		return "", refuse("%s", teamNoSchool)
	}
	local := now.In(kampala())
	sent, err := Send(ctx, tx, g.Push, g.Logger, now, time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC), Ask{
		IssueType: issue, ConditionKey: "oversight|" + issue + "|team|" + lead + "|" + ask.FY, Severity: "high",
		SchoolID: ask.SchoolID, FY: ask.FY, Recipient: recipient, SenderID: p.UserID, SenderRole: p.ActiveRole, SenderName: p.Name,
		Note: strings.TrimSpace(note), Origin: origin})
	if err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("actionsweep: keeping the ask: %w", err)
	}
	return "Sent to " + first(sent.RecipientName, "the responsible staff member") + ". Tracked under Actions Sent.", nil
}
