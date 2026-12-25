package ssaverify

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Lead is lead_clears_own_work: the lead role in use and held.
func Lead(p auth.Principal) bool { return isLead(p) }

// MayConfirmAny is may_confirm_any: whether the reader confirms SSA at all.
func MayConfirmAny(p auth.Principal) bool {
	return rules.Roles[p.ActiveRole].IAVerify || p.ActiveRole == rules.CountryDirectorRole || isLead(p)
}

// Found is one record as its verifier decides it.
type Found struct {
	ID, SchoolID, School, FY, Status string
	Collector, Uploader, Visit       string
	// Own is whether the reader collected or uploaded the scores, Decides
	// whether they may confirm or return them (their own aside), and
	// Kind who collected them.
	Own, Decides bool
	Kind         string
}

// Next is the oldest record waiting for this verifier (today_actions.next_ssa_row).
type Next struct {
	ID, School string
	On         *time.Time
	Average    *float64
	// Waiting is how many wait, this one included.
	Waiting int
	Scores  []Score
}

// Score is one intervention of a record, out of ten.
type Score struct {
	Intervention string
	Value        float64
}

// NextFor reads it (pending_ssa_for_verifier); nil when none waits.
func NextFor(ctx context.Context, q schooldirectory.Querier, p auth.Principal, scope schooldirectory.Scope) (*Next, error) {
	a := &args{}
	reach := readable(scope, a)
	own := a.add([]string{p.UserID, scope.StaffID})
	n := &Next{}
	err := q.QueryRow(ctx, `SELECT r.id, s.name, r.date_of_ssa, r.average_score, COUNT(*) OVER () `+from+`WHERE `+reach+`
  AND s.deleted_at IS NULL AND r.verification_status = 'pending' AND COALESCE(r.collected_by_user_id, '') <> ALL(`+own+`)
  AND COALESCE(r.uploaded_by, '') <> ALL(`+own+`) ORDER BY r.created_at, r.id LIMIT 1`, *a...).
		Scan(&n.ID, &n.School, &n.On, &n.Average, &n.Waiting)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ssaverify: reading the next record: %w", err)
	}
	rows, err := q.Query(ctx, `SELECT intervention, score FROM ssa_score WHERE ssa_record_id = $1 ORDER BY score, id`, n.ID)
	if err != nil {
		return nil, fmt.Errorf("ssaverify: reading the next record's scores: %w", err)
	}
	n.Scores, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Score])
	return n, err
}

// Find reads one of the reader's own records (readable_records); nil when it
// is not theirs to read.
func Find(ctx context.Context, q schooldirectory.Querier, p auth.Principal, scope schooldirectory.Scope, id string) (*Found, error) {
	own := []string{}
	for _, x := range []string{p.UserID, scope.StaffID} {
		if x != "" {
			own = append(own, x)
		}
	}
	a := &args{}
	reach := readable(scope, a)
	may := "FALSE"
	if d := decides(p, scope, nil, a); d != "" {
		may = d
	}
	mine := a.add(own)
	var f Found
	err := q.QueryRow(ctx, `SELECT r.id, s.id, s.name, r.fy, r.verification_status, COALESCE(r.collected_by_user_id, ''), COALESCE(r.uploaded_by, ''),
  COALESCE(r.source_activity_id, ''), COALESCE(r.collector_type, ''), COALESCE(r.collected_by_user_id = ANY(`+mine+`), FALSE) OR COALESCE(r.uploaded_by = ANY(`+mine+`), FALSE),
  COALESCE(`+may+`, FALSE) `+from+`WHERE `+reach+` AND r.id = `+a.add(id), *a...).
		Scan(&f.ID, &f.SchoolID, &f.School, &f.FY, &f.Status, &f.Collector, &f.Uploader, &f.Visit, &f.Kind, &f.Own, &f.Decides)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &f, nil
}
