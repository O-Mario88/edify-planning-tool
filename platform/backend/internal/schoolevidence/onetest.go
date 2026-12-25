package schoolevidence

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// OneTest results: the class results of a delivered OneTest visit, recorded
// and corrected from the visit by whoever may complete it
// (ia_school_evidence_views.onetest_results_drawer and onetest_results_save).

const (
	oneTestTitle   = "Record learning results"
	notFromVisit   = "Learning results are recorded from a delivered OneTest visit by someone who may complete it."
	notCorrectable = "You may not correct results for this visit."
	otherVisit     = "That result is not from this visit."
)

// delivered is DELIVERED_STATUSES: a visit that took place.
var delivered = []string{"evidence_uploaded", "evidence_accepted", "salesforce_id_required", "submitted_to_pl", "awaiting_ia_verification",
	"ia_verified", "accountant_confirmed", "completed", "closed"}

// visit is a OneTest visit as its results read it.
type visit struct {
	id, status, staff, monitor, partner string
	day                                 string
	school                              school
}

// oneTestVisit is the visit when p may record its results
// (may_record_for_activity), nil when not.
func (e Evidence) oneTestVisit(ctx context.Context, p auth.Principal, id string) (*visit, error) {
	var v visit
	var oneTest bool
	var day *time.Time
	err := e.DB.QueryRow(ctx, `SELECT a.id, COALESCE(a.status, ''), COALESCE(a.responsible_staff_id, ''), COALESCE(a.monitored_by_staff_id, ''),
  COALESCE(a.assigned_partner_id, ''), COALESCE(a.actual_delivery_date, a.planned_date),
  COALESCE(a.costing_profile_snapshot, '') = 'ONETEST' OR COALESCE(i.costing_profile, '') = 'ONETEST',
  s.id, s.name, COALESCE(TRIM(g.country), '')
 FROM activity a JOIN school s ON s.id = a.school_id LEFT JOIN region g ON g.id = s.region_id
 LEFT JOIN activity_catalogue_item i ON i.id = a.catalogue_item_id
 WHERE a.id = $1 AND a.deleted_at IS NULL`, id).Scan(&v.id, &v.status, &v.staff, &v.monitor, &v.partner, &day, &oneTest,
		&v.school.id, &v.school.name, &v.school.country)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("schoolevidence: reading the visit: %w", err)
	}
	if day != nil {
		v.day = day.Format(time.DateOnly)
	}
	if !oneTest || !slices.Contains(delivered, v.status) || !mayUpload(p, &v) {
		return nil, nil
	}
	inCountry, err := e.schoolInCountry(ctx, p, v.school.id)
	if err != nil || !inCountry {
		return nil, err
	}
	visible, err := partnerassigned.ActivityVisible(ctx, e.DB, p, id, e.now())
	if err != nil || !visible {
		return nil, err
	}
	return &v, nil
}

// mayUpload is RolePermissionService.can_upload_evidence.
func mayUpload(p auth.Principal, v *visit) bool {
	switch p.ActiveRole {
	case rbac.Admin, roleIA:
		return true
	case "PartnerAdmin", "PartnerFieldOfficer":
		return v.partner != ""
	}
	mine := func(id string) bool { return id != "" && (id == p.UserID || id == p.StaffProfileID) }
	return mine(v.staff) || mine(v.monitor)
}

// schoolInCountry is whether a reader bounded to a country may read the
// school's evidence: such a reader opens every activity, and records only
// its country's.
func (e Evidence) schoolInCountry(ctx context.Context, p auth.Principal, id string) (bool, error) {
	scope, err := schooldirectory.ResolveScope(ctx, e.DB, p, e.now())
	if err != nil {
		return false, fmt.Errorf("schoolevidence: resolving the reader's scope: %w", err)
	}
	if !scope.CountryScope || scope.Country == "" {
		return true, nil
	}
	var args []any
	where, err := e.reach(ctx, p, &args)
	if err != nil {
		return false, err
	}
	args = append(args, id)
	var in bool
	if err := e.DB.QueryRow(ctx, fmt.Sprintf(`SELECT EXISTS (SELECT 1 FROM school s WHERE %s AND s.id = $%d)`, where, len(args)), args...).Scan(&in); err != nil {
		return false, fmt.Errorf("schoolevidence: reading the visit's school: %w", err)
	}
	return in, nil
}

// visitResults are the results recorded from the visit.
func (e Evidence) visitResults(ctx context.Context, id string) ([]row, error) {
	rows, err := e.DB.Query(ctx, `SELECT jsonb_build_object('id', id, 'assessment_type', assessment_type, 'assessed_on', assessed_on,
  'grade_level', grade_level, 'subject', subject, 'learners_tested', learners_tested, 'mean_score', mean_score::text, 'max_score', max_score::text,
  'learners_proficient', learners_proficient, 'evidence_reference', evidence_reference, 'notes', notes,
  'recorded_by_user_id', recorded_by_user_id, 'verification_status', verification_status, 'return_reason', return_reason)
 FROM impact_learning_result WHERE source_activity_id = $1 AND deleted_at IS NULL ORDER BY grade_level, subject`, id)
	if err != nil {
		return nil, fmt.Errorf("schoolevidence: reading the visit's results: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var body []byte
		if err := r.Scan(&body); err != nil {
			return nil, err
		}
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		var one row
		err := dec.Decode(&one)
		return one, err
	})
	if err != nil {
		return nil, fmt.Errorf("schoolevidence: reading the visit's results: %w", err)
	}
	return out, nil
}

// VisitDrawer records a class's results from the visit, or corrects the one
// asked for or the first sent back to p.
func (e Evidence) VisitDrawer(ctx context.Context, p auth.Principal, id, wanted string) (*screensv1.PageDrawer, error) {
	v, err := e.oneTestVisit(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return drawer(spec{title: oneTestTitle, subtitle: "OneTest diagnostic visit", empty: notFromVisit}), nil
	}
	results, err := e.visitResults(ctx, id)
	if err != nil {
		return nil, err
	}
	facts := [][2]string{{"School", v.school.name}}
	var asked, sentBack row
	for _, r := range results {
		status := r.str("verification_status")
		text, reason := label(rules.Statuses, status), r.str("return_reason")
		if reason != "" && status == returned {
			text += ": " + reason
		}
		facts = append(facts, [2]string{r.str("grade_level") + " · " + r.str("subject"), r.str("learners_tested") + " learners · " + text})
		if r.str("recorded_by_user_id") != p.UserID {
			continue
		}
		if wanted != "" && r.str("id") == wanted && status != confirmed {
			asked = r
		}
		if sentBack == nil && status == returned {
			sentBack = r
		}
	}
	correcting := asked
	if correcting == nil {
		correcting = sentBack
	}
	s := spec{title: oneTestTitle, subtitle: "OneTest · " + v.school.name, submit: "Record result", facts: facts,
		note: "One class and subject at a time — no pupil names. Impact Assessment confirms each result before it counts."}
	if correcting == nil {
		s.fields = learningFields(row{"assessed_on": v.day})
		return drawer(s), nil
	}
	s.title, s.submit, s.noteTone = "Correct a returned learning result", "Save result", "warning"
	if reason := correcting.str("return_reason"); reason != "" {
		s.note = "Returned: " + reason
	}
	s.fields = append(learningFields(correcting), &screensv1.DrawerField{Name: "result_id", Kind: "hidden", Value: correcting.str("id")})
	return drawer(s), nil
}

// RecordFromVisit records or corrects the visit's result: what to say.
func (e Evidence) RecordFromVisit(ctx context.Context, p auth.Principal, id string, values map[string]string) (string, error) {
	v, err := e.oneTestVisit(ctx, p, id)
	if err != nil {
		return "", err
	}
	f := form(values)
	what := f.raw("grade_level") + " " + f.raw("subject")
	if result := f.raw("result_id"); result != "" {
		if v == nil {
			return "", refuse(notCorrectable)
		}
		var from bool
		if err := e.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM impact_learning_result WHERE id = $1 AND source_activity_id = $2 AND deleted_at IS NULL)`,
			result, id).Scan(&from); err != nil {
			return "", fmt.Errorf("schoolevidence: reading the visit's result: %w", err)
		}
		if !from {
			return "", missing(otherVisit)
		}
		if _, err := e.Correct(ctx, p, learning, result, values); err != nil {
			return "", err
		}
		return "Result for " + what + " sent for verification.", nil
	}
	if v == nil {
		return "", refuse(notFromVisit)
	}
	if err := e.record(ctx, p, learning, values, &v.school, id); err != nil {
		return "", err
	}
	return what + " results recorded; Impact Assessment confirms them before they count.", nil
}

// MayRecordFromVisit is may_record_for_activity.
func (e Evidence) MayRecordFromVisit(ctx context.Context, p auth.Principal, id string) (bool, error) {
	v, err := e.oneTestVisit(ctx, p, id)
	return v != nil, err
}
