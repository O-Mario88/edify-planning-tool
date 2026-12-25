package partneroversight

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
)

const (
	schoolUnavailable = "school_unavailable"
	cancelSupport     = "cancel_support"
)

// ClosureWithdrawal is a hand-over taken back because its school closed.
type ClosureWithdrawal struct{ rec withdrawal }

// WithdrawForClosure is withdraw(school_closure=True) inside the closure's
// transaction: the hand-over taken back with its support cancelled, a
// Special Project's too. The caller runs it in a savepoint, as a hand-over
// that cannot be taken back (paid, in review) never stops the closure.
func WithdrawForClosure(ctx context.Context, tx pgx.Tx, recaller Recaller, p auth.Principal, assignmentID, schoolName, closureID string,
	origin activities.Origin, now time.Time) (*ClosureWithdrawal, error) {
	return withdrawIn(ctx, tx, recaller, p, assignmentID, schoolName, schoolUnavailable, cancelSupport, "School closure "+closureID+".",
		schoolName+" has closed, so this assignment has been withdrawn. Please stop any preparation for it.", origin, now)
}

// TakeBack is a hand-over nobody has dated taken back from its partner in
// one step, inside another save's transaction; told is what the partner
// reads. A dated one is refused. AfterClosure follows the commit.
func TakeBack(ctx context.Context, tx pgx.Tx, recaller Recaller, p auth.Principal, assignmentID, schoolName, told string, now time.Time) (*ClosureWithdrawal, error) {
	w, err := withdrawIn(ctx, tx, recaller, p, assignmentID, schoolName, "strategic_reallocation", "return_to_planning", "", told, activities.Origin{}, now)
	if err != nil {
		return nil, err
	}
	if w.rec.reused || w.rec.kind != withdrawUnscheduled {
		return nil, refused("The partner has set a day for this work, or it is being withdrawn already. It stays.")
	}
	// Whoever took it back need not be told that they did.
	w.rec.cceo = ""
	return w, nil
}

func withdrawIn(ctx context.Context, tx pgx.Tx, recaller Recaller, p auth.Principal, assignmentID, schoolName, reason, disposition, note, told string,
	origin activities.Origin, now time.Time) (*ClosureWithdrawal, error) {
	if p.ActiveRole != rbac.Admin && !rbac.Grants(p.ActiveRole, withdrawPermission) {
		return nil, refused("Your role cannot withdraw partner assignments.")
	}
	sv := rules.Work.Withdrawal.Save
	it := &item{assignmentID: assignmentID}
	rec := withdrawal{id: cuid.New(), assignment: assignmentID, reason: reason, note: note,
		disposition: disposition, attribution: sv.ReasonAttribution[reason], state: stateFor(disposition), financial: "unlocked"}
	rec.told = partnerFacingText(reason, told)
	var locked, held bool
	if err := tx.QueryRow(ctx, `
SELECT h.status, COALESCE(h.scheduled_activity_id, ''), COALESCE(h.partner_id, ''), COALESCE(pa.name, ''), COALESCE(h.school_id, ''),
       COALESCE(NULLIF(h.monitoring_staff_id, ''), h.assigning_staff_id, ''), COALESCE(a.status, ''), COALESCE(a.evidence_status, ''),
       COALESCE(a.payment_status, ''),
       COALESCE(a.payment_status, 'none') NOT IN ('none', 'pending', 'pending_ia')
         OR EXISTS (SELECT 1 FROM advance_request r WHERE r.activity_id = a.id AND r.status = ANY($2)),
       COALESCE((SELECT sum(l.amount) FROM activity_schedule_cost_line l WHERE l.activity_id = a.id), 0),
       EXISTS (SELECT 1 FROM partner_assignment_withdrawal w WHERE w.assignment_id = h.id AND w.state = ANY($3))
  FROM partner_assignment h LEFT JOIN partner pa ON pa.id = h.partner_id LEFT JOIN activity a ON a.id = h.scheduled_activity_id
 WHERE h.id = $1 FOR UPDATE OF h`, assignmentID, rules.Work.Withdrawal.MoneyMovedAdvanceStatuses, sv.OpenStates).Scan(&rec.assignmentState,
		&rec.activity, &rec.partner, &rec.partnerName, &rec.school, &rec.cceo, &rec.actState, &it.evidenceStatus, &it.paymentStatus, &locked,
		&rec.cost, &held); err != nil {
		return nil, fmt.Errorf("partneroversight: the hand-over taken back: %w", err)
	}
	rec.schoolName = schoolName
	if held {
		return &ClosureWithdrawal{rec: withdrawal{reused: true}}, nil
	}
	it.assignmentStatus, it.activityID, it.activityStatus = rec.assignmentState, rec.activity, rec.actState
	rec.kind = it.withdrawalKind()
	if rec.kind == "blocked" {
		return nil, refused("%s", withdrawBlocked)
	}
	if locked {
		rec.financial = "locked"
	}
	if isHold(rec.kind) {
		rec.state = suspendedState
	}
	if rec.kind == recallScheduled {
		recall, err := recaller.PrepareRecall(ctx, p, rec.activity, rec.partner,
			"Partner withdrawal: "+first(rules.Work.Withdrawal.ReasonLabels[reason], reason), origin)
		if err != nil {
			return nil, err
		}
		rec.recall = recall
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO partner_assignment_withdrawal (created_at, updated_at, id, requested_by, requested_by_role, requested_at,
  responsible_cceo_id, kind, state, reason_category, partner_facing_reason, internal_note, attribution, disposition,
  assignment_state_at_withdrawal, activity_state_at_withdrawal, financial_state_at_withdrawal, original_planned_cost,
  partner_response, assignment_id, partner_id, school_id, linked_activity_id)
VALUES ($1, $1, $2, $3, $4, $1, NULLIF($5, ''), $6, $19, $7, $8, $9, $10, $11, $12, $13, $20, $14, '', $15, $16,
  NULLIF($17, ''), NULLIF($18, ''))`, now, rec.id, p.UserID, p.ActiveRole, rec.cceo, rec.kind, rec.reason, rec.told, rec.note,
		rec.attribution, rec.disposition, rec.assignmentState, activityState(&rec), rec.cost, rec.assignment, rec.partner, rec.school,
		rec.activity, initialState(rec.kind), rec.financial); err != nil {
		return nil, fmt.Errorf("partneroversight: recording the withdrawal: %w", err)
	}
	if isHold(rec.kind) {
		return &ClosureWithdrawal{rec: rec}, recaller.HoldInTx(ctx, tx, rec.activity, first(rules.Work.Withdrawal.Labels[rec.kind], rec.kind), now)
	}
	return &ClosureWithdrawal{rec: rec}, performInTx(ctx, tx, recaller, p, &rec, now)
}

// AfterClosure is what follows the closure's commit for each hand-over taken
// back: the recall's money, the audit row and the partner and officer told.
func (s *Service) AfterClosure(ctx context.Context, pool *pgxpool.Pool, notices *notificationcenter.Writer, logger *slog.Logger,
	recaller Recaller, p auth.Principal, w *ClosureWithdrawal, now time.Time) {
	if w.rec.reused {
		return
	}
	if w.rec.recall != nil {
		recaller.AfterRecall(ctx, w.rec.recall)
	}
	if !isHold(w.rec.kind) {
		recaller.SyncPartnerReview(ctx, w.rec.school)
		s.announceWithdrawal(ctx, pool, notices, logger, p, &w.rec, now)
	}
}
