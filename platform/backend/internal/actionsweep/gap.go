package actionsweep

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningmonitor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// GapAsks is "Send to <CCEO>" from the Planning Monitor's school lists
// (planning_monitor_send_view): the officer who holds a school with a
// planning gap is asked to close it, and the ask closes when their plan does.
type GapAsks struct {
	DB     *pgxpool.Pool
	Push   activities.NoticePush
	Logger *slog.Logger
	Now    func() time.Time
}

// gapYear is the year asked for, else the running one.
func (g GapAsks) gapYear(fy string) string {
	if fy = strings.TrimSpace(fy); fy != "" {
		return fy
	}
	return schooldirectory.OperationalFY(g.Now())
}

// Drawer is the ask before it is sent: the school, the gap and a note.
func (g GapAsks) Drawer(ctx context.Context, p auth.Principal, gap, schoolID, fy string) (*screensv1.PageDrawer, string, error) {
	found, refusal, err := planningmonitor.GapFor(ctx, g.DB, p, strings.TrimSpace(gap), strings.TrimSpace(schoolID), g.gapYear(fy), g.Now())
	if err != nil || refusal != "" {
		return nil, refusal, err
	}
	return &screensv1.PageDrawer{
		Title: "Send to " + found.OfficerName, Subtitle: found.SchoolName, CanSubmit: true, SubmitLabel: "Send", CancelLabel: "Cancel",
		Items: []*screensv1.DrawerItem{
			{Kind: &screensv1.DrawerItem_Text{Text: fmt.Sprintf("Ask %s to plan for %s: %s. It is tracked under Actions Sent until their plan closes the gap.",
				found.OfficerName, found.SchoolName, strings.ToLower(found.Gap))}},
			{Kind: &screensv1.DrawerItem_Field{Field: &screensv1.DrawerField{Name: "note", Label: "Note (optional)", Kind: "textarea"}}},
		},
	}, "", nil
}

// Send sends it; a *SendError is a refusal to show.
func (g GapAsks) Send(ctx context.Context, p auth.Principal, gap, schoolID, fy, note string, origin activities.Origin) (string, error) {
	now, year := g.Now().Truncate(time.Microsecond), g.gapYear(fy)
	gap = strings.TrimSpace(gap)
	found, refusal, err := planningmonitor.GapFor(ctx, g.DB, p, gap, strings.TrimSpace(schoolID), year, now)
	if err != nil {
		return "", err
	}
	if refusal != "" {
		return "", refuse("%s", refusal)
	}
	tx, err := g.DB.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return "", fmt.Errorf("actionsweep: opening the ask: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var recipient string
	err = tx.QueryRow(ctx, `SELECT COALESCE(user_id, '') FROM staff_profile WHERE id = $1 AND deleted_at IS NULL`, found.Officer).Scan(&recipient)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", refuse("That school's officer could not be found.")
	}
	if err != nil {
		return "", fmt.Errorf("actionsweep: the officer: %w", err)
	}
	action := planningmonitor.GapAction(gap)
	local := now.In(kampala())
	sent, err := Send(ctx, tx, g.Push, g.Logger, now, time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC), Ask{
		IssueType: action, ConditionKey: planningmonitor.GapConditionKey(action, found.SchoolID, year), Severity: "high",
		SchoolID: found.SchoolID, FY: year, Recipient: recipient, SenderID: p.UserID, SenderRole: p.ActiveRole, SenderName: p.Name,
		Note: note, Origin: origin})
	if err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("actionsweep: keeping the ask: %w", err)
	}
	return "Sent to " + first(sent.RecipientName, "the responsible staff member") + ". Tracked under Actions Sent.", nil
}

// kampala is the application's TIME_ZONE: an ask is sent on its day there.
func kampala() *time.Location {
	z, err := time.LoadLocation(homecountry.ZoneName)
	if err != nil {
		return homecountry.Zone()
	}
	return z
}
