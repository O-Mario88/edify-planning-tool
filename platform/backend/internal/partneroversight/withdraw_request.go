package partneroversight

// A CCEO's request to their Programme Lead to take back work a partner has
// planned (withdrawal_service.request_withdrawal, through
// partner_withdrawal_submit_view with the drawer's intent=request, which it
// carries where _must_request says so): the ask recorded, no
// activity changed and no money moved, and the supervising Lead told. A
// request about Partner work with no hand-over (request_activity_withdrawal)
// and about project work stays the existing application's.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
)

const (
	requestSent          = "Sent to your Program Lead for a decision."
	requestBlocked       = "This work can no longer be withdrawn. Paid and closed activities are settled through a dispute, not a withdrawal."
	requestUnscheduled   = "The partner has not scheduled this yet, so you can withdraw it yourself rather than asking."
	requestNotPermitted  = "Your role cannot request partner withdrawals."
	requestNotYours      = "This assignment is not yours to withdraw."
	requestedState       = "requested"
	requestReviewRoute   = "/partner-oversight/?queue=withdrawal_requests"
	requestReviewerRole  = "Program Lead"
	requestReviewerEvent = "partner_withdrawal.requested"
)

// partnerFacingText is partner_facing_text: a safeguarding or conduct
// concern is withheld behind a neutral notice.
func partnerFacingText(reason, explanation string) string {
	sv := rules.Work.Withdrawal.Save
	if slices.Contains(sv.RestrictedReasons, reason) {
		return sv.RestrictedMessage
	}
	return explanation
}

// requestWithdrawal records the ask and tells the Lead; an open withdrawal
// already on the hand-over answers it, as the existing one does.
func (s *Service) requestWithdrawal(ctx context.Context, pool *pgxpool.Pool, notices *notificationcenter.Writer,
	logger *slog.Logger, p auth.Principal, it *item, pv preview, f WithdrawForm, now time.Time) (string, error) {
	reason, explanation, disposition, note, err := validateWithdrawal(f)
	if err != nil {
		return "", err
	}
	own, err := bothIDSpaces(ctx, s.db, []string{p.UserID, p.StaffProfileID})
	if err != nil {
		return "", err
	}
	rec := withdrawal{id: cuid.New(), assignment: it.assignmentID, reason: reason,
		told: partnerFacingText(reason, explanation), note: note, disposition: disposition,
		attribution: rules.Work.Withdrawal.Save.ReasonAttribution[reason], state: requestedState, kind: pv.kind,
		activity: it.activityID, actState: it.activityStatus}
	if it.activityID != "" {
		rec.cost = pv.plannedCost
	}
	financial := "unlocked"
	if pv.locked {
		financial = "locked"
	}
	written, err := s.writeRequest(ctx, pool, p, &rec, own, financial, now)
	if err != nil || !written {
		return requestSent, err
	}
	s.notifyReviewer(ctx, pool, notices, logger, &rec)
	return requestSent, nil
}

// writeRequest is request_withdrawal's transaction: the hand-over locked,
// an open withdrawal answered with itself (false), the kind and the asker
// checked, the request recorded.
func (s *Service) writeRequest(ctx context.Context, pool *pgxpool.Pool, p auth.Principal, rec *withdrawal, own []string,
	financial string, now time.Time) (bool, error) {
	sv := rules.Work.Withdrawal.Save
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return false, fmt.Errorf("partneroversight: opening the request: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// request_activity_withdrawal: the hand-over is written with the
	// request, or not at all.
	if rec.assignment == "" {
		if rec.assignment, err = adoptHandOver(ctx, tx, rec.activity, p, now); err != nil {
			return false, err
		}
	}
	var scheduled *string
	var monitoring, assigning string
	err = tx.QueryRow(ctx, `SELECT h.status, h.scheduled_activity_id, COALESCE(h.partner_id, ''), COALESCE(h.school_id, ''),
  COALESCE(sc.name, ''), COALESCE(h.monitoring_staff_id, ''), COALESCE(h.assigning_staff_id, '')
FROM partner_assignment h LEFT JOIN school sc ON sc.id = h.school_id
WHERE h.id = $1 FOR UPDATE OF h`, rec.assignment).Scan(&rec.assignmentState, &scheduled, &rec.partner, &rec.school,
		&rec.schoolName, &monitoring, &assigning)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, refused("Assignment not found.")
	}
	if err != nil {
		return false, fmt.Errorf("partneroversight: locking the hand-over: %w", err)
	}
	var open bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM partner_assignment_withdrawal WHERE assignment_id = $1 AND state = ANY($2))`,
		rec.assignment, sv.OpenStates).Scan(&open); err != nil {
		return false, fmt.Errorf("partneroversight: reading the open withdrawals: %w", err)
	}
	if open {
		return false, nil
	}
	// Work dated or undated since the page read it is another kind; that
	// request is the existing application's.
	if (scheduled == nil) != (rec.activity == "") || (scheduled != nil && *scheduled != rec.activity) {
		return false, ErrDetailHandOn
	}
	if rec.assignmentState == sv.ReturnedToStaff {
		rec.kind = "blocked"
	}
	switch rec.kind {
	case "blocked":
		return false, refused("%s", requestBlocked)
	case withdrawUnscheduled:
		return false, refused("%s", requestUnscheduled)
	}
	// _assert_owns: the CCEO asks, so only the scope is checked.
	if !rbac.Grants(p.ActiveRole, withdrawPermission) {
		return false, refused("%s", requestNotPermitted)
	}
	if !(monitoring != "" && slices.Contains(own, monitoring)) && !(assigning != "" && slices.Contains(own, assigning)) {
		return false, refused("%s", requestNotYours)
	}
	rec.cceo = first(monitoring, assigning)
	var supervisor *string
	if rec.cceo != "" {
		// _supervisor_of: the officer's profile, by either id, and its first
		// supervisor link.
		if err := tx.QueryRow(ctx, `SELECT (SELECT l.supervisor_id FROM staff_supervisor_assignment l
  WHERE l.supervisee_id = COALESCE((SELECT id FROM staff_profile WHERE id = $1),
    (SELECT id FROM staff_profile WHERE user_id = $1 ORDER BY id LIMIT 1))
  ORDER BY l.id LIMIT 1)`, rec.cceo).Scan(&supervisor); err != nil {
			return false, fmt.Errorf("partneroversight: the officer's supervisor: %w", err)
		}
	}
	if supervisor != nil {
		rec.supervisor = *supervisor
	}
	role := first(p.ActiveRole, "CCEO")
	if _, err := tx.Exec(ctx, `
INSERT INTO partner_assignment_withdrawal (created_at, updated_at, id, requested_by, requested_by_role, requested_at,
  responsible_cceo_id, supervising_pl_id, kind, state, reason_category, partner_facing_reason, internal_note, attribution,
  disposition, assignment_state_at_withdrawal, activity_state_at_withdrawal, financial_state_at_withdrawal,
  original_planned_cost, partner_response, assignment_id, partner_id, school_id, linked_activity_id)
VALUES ($1, $1, $2, $3, $4, $1, NULLIF($5, ''), NULLIF($6, ''), $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, '', $18,
  $19, NULLIF($20, ''), NULLIF($21, ''))`, now, rec.id, p.UserID, role, rec.cceo, rec.supervisor, rec.kind, requestedState,
		rec.reason, rec.told, rec.note, rec.attribution, rec.disposition, rec.assignmentState, rec.actState, financial,
		rec.cost, rec.assignment, rec.partner, rec.school, rec.activity); err != nil {
		return false, fmt.Errorf("partneroversight: recording the request: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("partneroversight: committing the request: %w", err)
	}
	return true, nil
}

// notifyReviewer is _notify_reviewer: the request on the supervising Lead's
// desk. It cannot undo the request.
func (s *Service) notifyReviewer(ctx context.Context, pool *pgxpool.Pool, notices *notificationcenter.Writer, logger *slog.Logger,
	rec *withdrawal) {
	if notices == nil || rec.supervisor == "" {
		return
	}
	var user string
	if err := pool.QueryRow(ctx, `SELECT COALESCE(user_id, '') FROM staff_profile WHERE id = $1`, rec.supervisor).Scan(&user); err != nil ||
		user == "" {
		return
	}
	w := rules.Work.Withdrawal
	if _, err := notices.Deliver(ctx, notificationcenter.Delivery{RecipientID: user,
		Title: "Withdrawal requested — " + first(rec.schoolName, "a school"),
		Body:  labelOr(w.ReasonLabels, rec.reason) + ". " + rec.told, Category: "planning",
		ContextType: "PartnerAssignmentWithdrawal", ContextID: rec.id, TargetRoute: requestReviewRoute,
		ActionLabel: "Review request", ActionRequired: true, Priority: "high", SourceEventType: requestReviewerEvent,
		RecipientRole: requestReviewerRole}); err != nil && logger != nil {
		logger.WarnContext(ctx, "partneroversight: the Programme Lead was not told of the request",
			slog.String("withdrawal", rec.id), slog.String("error", err.Error()))
	}
}

// adoptedNote is ADOPTED_NOTE.
const adoptedNote = "Hand-over recorded at withdrawal: this work was created for the partner without one."

// adoptHandOver is handover_for_activity inside the withdrawal's
// transaction: the hand-over record Partner work never had, written as the
// existing bulk_create writes it (no model checks, no creation signal: it
// records work the partner already holds), or the one paired with it since.
// It answers the hand-over's id.
func adoptHandOver(ctx context.Context, tx pgx.Tx, activityID string, p auth.Principal, now time.Time) (string, error) {
	var found bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM activity WHERE id = $1 AND deleted_at IS NULL AND delivery_type = 'partner'
  AND COALESCE(assigned_partner_id, '') <> '' FOR UPDATE)`, activityID).Scan(&found); err != nil {
		return "", fmt.Errorf("partneroversight: locking the partner work: %w", err)
	}
	if !found {
		return "", refused("That partner work was not found.")
	}
	var paired string
	err := tx.QueryRow(ctx, `SELECT id FROM partner_assignment WHERE scheduled_activity_id = $1 ORDER BY id LIMIT 1`, activityID).Scan(&paired)
	switch {
	case err == nil:
		return paired, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return "", fmt.Errorf("partneroversight: the work's hand-over: %w", err)
	}
	id := cuid.New()
	if _, err := tx.Exec(ctx, `
INSERT INTO partner_assignment (id, created_at, updated_at, school_id, cluster_id, partner_id, assigning_staff_id,
  monitoring_staff_id, assignment_mode, catalogue_item_id, training_course_id, source_ssa_id, project_id, outside_ssa, purpose,
  purpose_of_visit, focus_intervention, expected_activity_type, scheduled_date, scheduled_activity_id, status, notes,
  catalogue_snapshot, override_reason, recommendation_reason, resolution, resolution_note, reassignment_sequence)
SELECT $2, $3, $3, a.school_id, a.cluster_id, a.assigned_partner_id, s.staff, s.staff, 'specific_activity', a.catalogue_item_id,
  a.training_course_id, a.source_ssa_id, NULL, false, NULLIF(a.activity_purpose_text, ''), NULLIF(a.purpose_type, ''),
  NULLIF(a.focus_intervention, ''), a.activity_type,
  COALESCE(a.planned_date, (a.scheduled_date AT TIME ZONE '`+homecountry.ZoneName+`')::date), a.id, 'partner_scheduled', $6, '{}'::jsonb,
  '', '', '', '', 0
FROM activity a, LATERAL (SELECT COALESCE(NULLIF(a.monitored_by_staff_id, ''), NULLIF(a.responsible_staff_id, ''),
  NULLIF($4, ''), NULLIF($5, '')) AS staff) s
WHERE a.id = $1`, activityID, id, now, p.StaffProfileID, p.UserID, adoptedNote); err != nil {
		return "", fmt.Errorf("partneroversight: recording the work's hand-over: %w", err)
	}
	return id, nil
}
