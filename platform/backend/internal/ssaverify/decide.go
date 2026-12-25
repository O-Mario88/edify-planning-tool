package ssaverify

import (
	"context"
	"errors"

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
