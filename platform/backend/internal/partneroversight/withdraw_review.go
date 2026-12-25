package partneroversight

// The supervising Programme Lead's decision on a CCEO's withdrawal request
// (withdrawal_service.review_request, through
// partner_withdrawal_review_view): a rejection recorded, or an approval that
// performs the withdrawal under the Lead's authority in one transaction and
// then announces it. Go makes every rejection, and the approval of a recall
// whose money had not moved, returned or closed as its disposition says. An
// approval that needs a budget amendment, a hold, a replacement partner, a
// Core school's package slot or a Special Project's coordinator, and any
// decision in an acting appointment, is not made here yet: the review form
// is Go's own (the existing page posts its buttons by HTMX, which the feed
// does not read), so there is no form to hand it on to, and the Lead is told
// to decide it on the web.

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
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
)

const (
	// ReviewFormPrefix names a request's review form among the page's forms:
	// the prefix, then the withdrawal's id.
	ReviewFormPrefix   = "withdrawal-review-"
	reviewPermission   = "partnerWithdrawal.review"
	reviewNotPermitted = "Only a supervising Program Lead may decide this."
	reviewNoDecision   = "Approve or reject the request."
	reviewNotFound     = "Withdrawal request not found."
	// ReviewNotHere answers a decision Go does not make yet.
	ReviewNotHere   = "This decision cannot be made here yet. Decide it on the Edify web app's Partner Oversight page."
	reviewNoPartner = "Choose the partner this support is going to."
)

// ReviewForm is the review form's fields.
type ReviewForm struct {
	WithdrawalID, Decision, Note, ReplacementPartnerID string
}

// reviewed is a request as the review reads it.
type reviewed struct {
	state, assignment, kind, disposition, financial, activity string
	reason, told, note, attribution                           string
	requestedBy, requestedRole, cceo                          string
	cost                                                      int64
	projectID, schoolType                                     string
	scheduled                                                 *string
}

// ReviewSave decides a request and answers the view's message. A refusal is
// a *SendError.
func (s *Service) ReviewSave(ctx context.Context, pool *pgxpool.Pool, notices *notificationcenter.Writer, logger *slog.Logger,
	recaller Recaller, p auth.Principal, f ReviewForm) (string, error) {
	if p.Acting != nil || p.InActingAppointment {
		return "", refused("%s", ReviewNotHere)
	}
	decision := strings.TrimSpace(f.Decision)
	if decision != "approve" && decision != "reject" {
		return "", refused("%s", reviewNoDecision)
	}
	if !rbac.Grants(p.ActiveRole, reviewPermission) {
		return "", refused("%s", reviewNotPermitted)
	}
	id := strings.TrimSpace(f.WithdrawalID)
	r, err := readReviewed(ctx, pool, id)
	if err != nil {
		return "", err
	}
	if r == nil {
		return "", refused("%s", reviewNotFound)
	}
	if r.state != requestedState {
		return decidedMessage(r.state), nil
	}
	// assert_may_withdraw: the one gate on who may withdraw at all.
	if p.ActiveRole != "Admin" && !rbac.Grants(p.ActiveRole, withdrawPermission) {
		return "", refused("Your role cannot withdraw partner assignments.")
	}
	now := s.now()
	if decision == "reject" {
		return s.rejectRequest(ctx, pool, p, id, f.Note, now)
	}
	return s.approveRequest(ctx, pool, notices, logger, recaller, p, id, r, f, now)
}

// readReviewed reads the request and its hand-over, unlocked (the courtesy
// read; the decision re-reads under the lock).
func readReviewed(ctx context.Context, db *pgxpool.Pool, id string) (*reviewed, error) {
	var r reviewed
	err := db.QueryRow(ctx, `SELECT w.state, w.assignment_id, w.kind, w.disposition, w.financial_state_at_withdrawal,
  COALESCE(w.linked_activity_id, ''), w.reason_category, w.partner_facing_reason, w.internal_note, w.attribution,
  w.original_planned_cost, w.requested_by, w.requested_by_role, COALESCE(w.responsible_cceo_id, ''), COALESCE(h.project_id, ''), COALESCE(sc.school_type, ''), h.scheduled_activity_id
FROM partner_assignment_withdrawal w JOIN partner_assignment h ON h.id = w.assignment_id LEFT JOIN school sc ON sc.id = h.school_id
WHERE w.id = $1`, id).Scan(&r.state, &r.assignment, &r.kind, &r.disposition, &r.financial, &r.activity, &r.reason, &r.told,
		&r.note, &r.attribution, &r.cost, &r.requestedBy, &r.requestedRole, &r.cceo, &r.projectID, &r.schoolType, &r.scheduled)
	if errors.Is(err, pgx.ErrNoRows) || id == "" {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("partneroversight: reading the withdrawal request: %w", err)
	}
	return &r, nil
}

// decidedMessage is the view's answer for a request already decided.
func decidedMessage(state string) string {
	return "Request " + strings.ToLower(first(rules.Work.Withdrawal.Save.StateLabels[state], state)) + "."
}

// rejectRequest is the rejection, re-read under the lock so a second
// decision reports the first.
func (s *Service) rejectRequest(ctx context.Context, pool *pgxpool.Pool, p auth.Principal, id, note string, now time.Time) (string, error) {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return "", fmt.Errorf("partneroversight: opening the rejection: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var state, internal string
	if err := tx.QueryRow(ctx, `SELECT state, internal_note FROM partner_assignment_withdrawal WHERE id = $1 FOR UPDATE`, id).
		Scan(&state, &internal); err != nil {
		return "", fmt.Errorf("partneroversight: locking the request: %w", err)
	}
	if state != requestedState {
		return decidedMessage(state), nil
	}
	note = strings.TrimSpace(internal + "\n\nRejected: " + strings.TrimSpace(note))
	if _, err := tx.Exec(ctx, `UPDATE partner_assignment_withdrawal SET state = 'rejected', approved_by = $2, approved_at = $3,
  internal_note = $4, updated_at = $3 WHERE id = $1`, id, p.UserID, now, note); err != nil {
		return "", fmt.Errorf("partneroversight: rejecting the request: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("partneroversight: committing the rejection: %w", err)
	}
	return decidedMessage("rejected"), nil
}

// approveRequest performs the withdrawal the CCEO asked for, where Go makes
// it.
func (s *Service) approveRequest(ctx context.Context, pool *pgxpool.Pool, notices *notificationcenter.Writer, logger *slog.Logger,
	recaller Recaller, p auth.Principal, id string, r *reviewed, f ReviewForm, now time.Time) (string, error) {
	if r.projectID != "" && !directsProjects(p) {
		name, err := s.projectNamed(ctx, &item{projectID: r.projectID})
		if err != nil {
			return "", err
		}
		return "", projectRefusal(name)
	}
	replacement := strings.TrimSpace(f.ReplacementPartnerID)
	if r.disposition == reassignPartner && replacement == "" {
		return "", refused("%s", reviewNoPartner)
	}
	if (r.kind != recallScheduled && !isHold(r.kind)) || r.activity == "" ||
		r.scheduled == nil || *r.scheduled != r.activity || recaller == nil {
		return "", refused("%s", ReviewNotHere)
	}
	rec := withdrawal{id: id, assignment: r.assignment, reason: r.reason, told: r.told, note: r.note, disposition: r.disposition,
		attribution: r.attribution, state: stateFor(r.disposition), kind: r.kind, activity: r.activity, cost: r.cost,
		requestedBy: r.requestedBy, requestedRole: r.requestedRole, cceo: r.cceo, financial: r.financial}
	var partner string
	if err := pool.QueryRow(ctx, `SELECT COALESCE(partner_id, '') FROM partner_assignment WHERE id = $1`, r.assignment).
		Scan(&partner); err != nil {
		return "", fmt.Errorf("partneroversight: the hand-over's partner: %w", err)
	}
	if isHold(r.kind) {
		rec.state = suspendedState
	} else {
		recall, err := recaller.PrepareRecall(ctx, p, r.activity, partner,
			"Partner withdrawal: "+first(rules.Work.Withdrawal.ReasonLabels[r.reason], r.reason), activities.Origin{})
		if errors.Is(err, activities.ErrHandOn) {
			return "", refused("%s", ReviewNotHere)
		}
		if err != nil {
			return "", err
		}
		rec.recall = recall
		if r.disposition == reassignPartner {
			if rec.replacement, err = recaller.PrepareReplacement(ctx, p, r.assignment, replacement); err != nil {
				var refusal *activities.Refusal
				if errors.As(err, &refusal) {
					return "", refused("%s", refusal.Message)
				}
				return "", err
			}
		}
	}
	decided, err := s.writeApproval(ctx, pool, recaller, p, &rec, now)
	if err != nil {
		if errors.Is(err, ErrDetailHandOn) {
			return "", refused("%s", ReviewNotHere)
		}
		return "", err
	}
	if decided != "" {
		return decidedMessage(decided), nil
	}
	if rec.recall != nil {
		recaller.SyncPartnerReview(ctx, rec.school)
		recaller.AfterRecall(ctx, rec.recall)
	}
	if rec.replacement != nil {
		recaller.AfterReplacement(ctx, p, rec.replacement)
	}
	s.announceWithdrawal(ctx, pool, notices, logger, p, &rec, now)
	return decidedMessage(rec.state), nil
}

// writeApproval is the approval's transaction: the hand-over and then the
// request locked, a decision already made reported (its state), the
// approver stamped and the withdrawal performed.
func (s *Service) writeApproval(ctx context.Context, pool *pgxpool.Pool, recaller Recaller, p auth.Principal, rec *withdrawal,
	now time.Time) (string, error) {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return "", fmt.Errorf("partneroversight: opening the approval: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var scheduled *string
	if err := tx.QueryRow(ctx, `SELECT h.status, h.scheduled_activity_id, COALESCE(h.partner_id, ''), COALESCE(pa.name, ''),
  COALESCE(h.school_id, ''), COALESCE(sc.name, '')
FROM partner_assignment h LEFT JOIN partner pa ON pa.id = h.partner_id LEFT JOIN school sc ON sc.id = h.school_id
WHERE h.id = $1 FOR UPDATE OF h`, rec.assignment).Scan(&rec.assignmentState, &scheduled, &rec.partner, &rec.partnerName,
		&rec.school, &rec.schoolName); err != nil {
		return "", fmt.Errorf("partneroversight: locking the hand-over: %w", err)
	}
	var state string
	if err := tx.QueryRow(ctx, `SELECT state FROM partner_assignment_withdrawal WHERE id = $1 FOR UPDATE`, rec.id).Scan(&state); err != nil {
		return "", fmt.Errorf("partneroversight: locking the request: %w", err)
	}
	if state != requestedState {
		return state, nil
	}
	if scheduled == nil || *scheduled != rec.activity {
		return "", ErrDetailHandOn
	}
	if _, err := tx.Exec(ctx, `UPDATE partner_assignment_withdrawal SET approved_by = $2, approved_at = $3, updated_at = $3
WHERE id = $1`, rec.id, p.UserID, now); err != nil {
		return "", fmt.Errorf("partneroversight: stamping the approval: %w", err)
	}
	if isHold(rec.kind) {
		// Work stopped, nothing released; the request is decided.
		if err := recaller.HoldInTx(ctx, tx, rec.activity, first(rules.Work.Withdrawal.Labels[rec.kind], rec.kind), now); err != nil {
			return "", err
		}
		if _, err := tx.Exec(ctx, `UPDATE partner_assignment_withdrawal SET state = $2 WHERE id = $1`, rec.id, rec.state); err != nil {
			return "", fmt.Errorf("partneroversight: recording the hold: %w", err)
		}
	} else if err := performInTx(ctx, tx, recaller, p, rec, now); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("partneroversight: committing the approval: %w", err)
	}
	return "", nil
}

// reviewFormBlock is a request's decision for the Lead: approve or reject,
// with a note, saved as the page form ReviewFormPrefix+id.
func reviewFormBlock(id string) *screensv1.PageBlock {
	field := func(f *screensv1.DrawerField) *screensv1.PageFormItem {
		return &screensv1.PageFormItem{Kind: &screensv1.PageFormItem_Field{Field: f}}
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Form{Form: &screensv1.PageForm{
		Items: []*screensv1.PageFormItem{
			field(&screensv1.DrawerField{Name: "decision", Label: "Decision", Kind: "select", Required: true,
				Options: []*screensv1.DrawerOption{{Label: "Choose…"}, {Value: "approve", Label: "Approve"},
					{Value: "reject", Label: "Reject"}}}),
			field(&screensv1.DrawerField{Name: "note", Label: "Note", Kind: "text", Placeholder: "Add a note (optional)"}),
		},
		SubmitLabel: "Send decision", Key: ReviewFormPrefix + id, CanSave: true,
	}}}
}
