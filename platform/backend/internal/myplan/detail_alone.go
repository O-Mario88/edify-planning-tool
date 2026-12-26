package myplan

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// What an activity's drawer and its own page show besides the plan: why the
// work came back, and the files uploaded for it.

// returnedBy is return_notes.RETURNED_BY.
var returnedBy = map[string]string{
	"returned_by_pl": "Programme Lead", "returned_by_ia": "Impact Assessment", "returned": "Impact Assessment",
}

// ReturnNote is who returned the activity and why (my_plan_views.
// _return_context), empty while it is not returned.
func ReturnNote(ctx context.Context, db schooldirectory.Querier, id string) (string, error) {
	var status, note string
	err := db.QueryRow(ctx, `SELECT COALESCE(status, ''), btrim(COALESCE(pl_review_note, '')) FROM activity WHERE id = $1`, id).Scan(&status, &note)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("myplan: reading why the activity was returned: %w", err)
	}
	if !in(rules.Detail.ReturnedStatuses, status) {
		return "", nil
	}
	if note == "" {
		note = "Correction required"
	}
	who := returnedBy[status]
	if who == "" {
		who = "the reviewer"
	}
	return "Returned by " + who + ": " + note + " Fix what is described, then complete the activity again to resubmit it.", nil
}

// EvidenceFiles are the files uploaded for the activity, each opening it
// (evidence_records_for_activity).
func EvidenceFiles(ctx context.Context, db schooldirectory.Querier, id string) ([]*screensv1.PageLink, error) {
	rows, err := db.Query(ctx, `SELECT id, original_name, COALESCE(status, ''), to_char(created_at AT TIME ZONE '`+homecountry.ZoneName+`', 'Mon FMDD, YYYY')
 FROM evidence_record WHERE activity_id = $1 AND NOT COALESCE(quarantined, false) ORDER BY created_at, id`, id)
	if err != nil {
		return nil, fmt.Errorf("myplan: reading the activity's evidence: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*screensv1.PageLink, error) {
		var file, name, status, day string
		err := row.Scan(&file, &name, &status, &day)
		return &screensv1.PageLink{Text: name + " · " + detailTitle(status) + " · Uploaded " + day, Href: "/api/evidence/" + file + "/file"}, err
	})
	if err != nil {
		return nil, fmt.Errorf("myplan: reading the activity's evidence: %w", err)
	}
	return out, nil
}

// EvidenceReached is whether the reader's role may list the activity's
// files: the Accountant's reach is work with money moving on it.
func EvidenceReached(ctx context.Context, db schooldirectory.Querier, p auth.Principal, id string) (bool, error) {
	if p.ActiveRole != "Accountant" {
		return true, nil
	}
	return accountantReaches(ctx, db, id)
}

// evidencePanel lists the files, nil when there are none.
func evidencePanel(files []*screensv1.PageLink) []*screensv1.PageBlock {
	if len(files) == 0 {
		return nil
	}
	return []*screensv1.PageBlock{panel("", heading("Uploaded evidence"),
		&screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: files}}})}
}
