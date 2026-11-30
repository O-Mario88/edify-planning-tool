package iareports

// Removing a draft report's recommendation (impact_report_views.
// recommendation_remove over reports.remove_recommendation). The existing
// page posts it from a one-button form the feed does not read, so neither
// the web nor the app could reach it; Go gives it a confirmation drawer of
// its own, opened from the recommendation's Actions menu, and saves it as
// the service does: the author's draft, the recommendation on it, and the
// audit row.

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// removePath is a draft's recommendation's Remove.
var removePath = regexp.MustCompile(`^/ia/impact-reports/([A-Za-z0-9]{1,30})/recommendations/([A-Za-z0-9]{1,30})/remove$`)

const notOnReport = "That recommendation is not on this report."

// removeDrawer asks the author to confirm the removal.
func (r Reports) removeDrawer(ctx context.Context, p auth.Principal, report, recommendation string) (*screensv1.PageDrawer, error) {
	x, err := r.visible(ctx, r.DB, p, report, false)
	if err != nil || x == nil {
		if err == nil {
			err = errNoReport
		}
		return nil, err
	}
	if !x.canEdit(p) {
		return emptyDrawer("Remove recommendation", x.title, "Only the author removes recommendations, while the report is a draft."), nil
	}
	var words string
	err = r.DB.QueryRow(ctx, `SELECT text FROM impact_report_recommendation WHERE id = $1 AND report_id = $2`, recommendation, report).
		Scan(&words)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, &Refusal{Message: notOnReport, NotFound: true}
	}
	if err != nil {
		return nil, fmt.Errorf("iareports: reading the recommendation: %w", err)
	}
	return &screensv1.PageDrawer{Title: "Remove recommendation", Subtitle: x.title, SubmitLabel: "Remove", CancelLabel: "Cancel",
		CanSubmit: true, Items: []*screensv1.DrawerItem{
			{Kind: &screensv1.DrawerItem_Text{Text: words}},
		}}, nil
}

// removeRecommendation is reports.remove_recommendation.
func (r Reports) removeRecommendation(ctx context.Context, p auth.Principal, report, recommendation string) (Saved, error) {
	now := r.now()
	err := pgx.BeginTxFunc(ctx, r.DB, pgx.TxOptions{AccessMode: pgx.ReadWrite, IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		x, err := r.ownDraft(ctx, tx, p, report)
		if err != nil {
			return err
		}
		// The removal is the owner's function: the gateway's role deletes
		// nothing (deploy/db/activities_roles.sql).
		var removed int
		if err := tx.QueryRow(ctx, `SELECT gateway_ia_reports.remove_recommendation($1, $2)`, report, recommendation).
			Scan(&removed); err != nil {
			return fmt.Errorf("iareports: removing the recommendation: %w", err)
		}
		if removed == 0 {
			// NotFoundError answered on the page, as the view's _refused says it.
			return refuse(notOnReport)
		}
		_, err = audit.Append(ctx, tx, reportAudit("ia.report.recommendation_removed", report, p, x.country, x.version, x.status, "",
			map[string]any{"recommendation_id": recommendation}), now)
		return err
	})
	if err != nil {
		return Saved{}, err
	}
	return Saved{Message: "Recommendation removed.", ReportID: report}, nil
}
