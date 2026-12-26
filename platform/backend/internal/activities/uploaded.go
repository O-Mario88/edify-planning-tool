package activities

// Staff work a bulk upload completes (apps.bulk_completion.apply): the file is
// the Salesforce export, so each line's work is completed as its drawer
// completes it and then approved by the uploader, no lead verifying it.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// Uploaded is one line of a bulk upload, for staff work.
type Uploaded struct {
	ActivityID, SalesforceID, BatchID string
	Delivered                         time.Time
	// Training completes a training with its head counts and the schools
	// (record ids) that attended; otherwise the line is a visit.
	Training          bool
	Teachers, Leaders int
	Attended          []string
}

// UploadApproval approves work a bulk upload completed
// (plreview.ReviewService); the service's LeadApproval, when it does so too.
type UploadApproval interface {
	ApproveUploaded(ctx context.Context, activityID, batchID, salesforceID string, by auth.Principal, kampala *time.Location) (bool, error)
}

// CompleteUploaded completes one line's staff work and says its status after.
func (s *Service) CompleteUploaded(ctx context.Context, p auth.Principal, u Uploaded, origin Origin) (string, error) {
	w, err := s.staffWork(ctx, p, u.ActivityID)
	if err != nil {
		return "", err
	}
	pl := &workPlan{p: p, origin: origin, now: s.now(), main: w, next: map[string]string{},
		form: handedIn{delivered: u.Delivered, teachers: u.Teachers, leaders: u.Leaders, id: u.SalesforceID, attended: u.Attended}}
	complete := s.uploadedVisit
	if u.Training {
		complete = s.uploadedTraining
	}
	if err := s.inWriteTx(ctx, func(tx pgx.Tx) error { return complete(ctx, tx, pl) }); err != nil {
		return "", err
	}
	var approve func(context.Context) error
	if by, ok := s.leadApproval.(UploadApproval); ok {
		approve = func(ctx context.Context) error {
			approved, err := by.ApproveUploaded(ctx, w.id, u.BatchID, u.SalesforceID, p, s.kampala)
			if err == nil && !approved {
				err = errors.New("the work no longer waited for its approval")
			}
			return err
		}
	}
	s.afterHandInBy(ctx, p, origin, w, u.Delivered, pl.next[w.id], approve)
	var status string
	if err := s.db.QueryRow(ctx, `SELECT status FROM activity WHERE id = $1`, w.id).Scan(&status); err != nil {
		return "", fmt.Errorf("activities: reading the uploaded work's status: %w", err)
	}
	return status, nil
}

// uploadedVisit is hand_in_with_id: the ID reserved, the day kept and the
// visit submitted, its attendance and notes left as they stand.
func (s *Service) uploadedVisit(ctx context.Context, tx pgx.Tx, pl *workPlan) error {
	w := pl.main
	if w.verification == confirmedVerification {
		return &Refusal{Message: idLocked, Forbidden: true}
	}
	if kind := w.kind(); kind != "" {
		if err := s.reserveID(ctx, tx, pl, w.id, pl.form.id, kind, staffSelfEntry); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `SELECT gateway_completion.set_delivered($1, $2, $3)`, w.id, pl.form.delivered, pl.now); err != nil {
		return fmt.Errorf("activities: keeping the day the work was done: %w", err)
	}
	if in(startableStatuses, w.status) {
		if err := startInTx(ctx, tx, pl, w, false); err != nil {
			return err
		}
	}
	now, err := readWork(ctx, tx, w.id)
	if err != nil || now == nil {
		return errors.Join(err, refuseGone(now))
	}
	if err := submitGates(ctx, tx, now); err != nil {
		return err
	}
	next, err := nextReviewer(ctx, tx, pl.p, now)
	if err != nil {
		return err
	}
	pl.next[w.id] = next
	if err := submitInTx(ctx, tx, pl.p, now, next, pl.now); err != nil {
		return err
	}
	return MirrorSlots(ctx, tx, w.id, s.kampala, pl.now)
}

func refuseGone(w *work) error {
	if w == nil {
		return refuse(noSuchActivity)
	}
	return nil
}

// uploadedTraining is the Complete drawer's path with the register the lines
// name: a school from outside the training's cluster attends as a visitor.
func (s *Service) uploadedTraining(ctx context.Context, tx pgx.Tx, pl *workPlan) error {
	if len(pl.form.attended) > 0 && pl.main.clusterID != "" {
		pl.form.visitors, pl.form.guests = true, pl.form.attended
	}
	if err := startInTx(ctx, tx, pl, pl.main, false); err != nil {
		return err
	}
	return s.handInWork(ctx, tx, pl, pl.main, pl.form.id)
}
