package bulkcompletion

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/coreschools"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

const (
	// patience is how long a confirm waits for the lines before the page
	// shows the rest completing behind it.
	patience = 12 * time.Second
	// stopped is how long a batch goes without completing a line before it
	// may be confirmed again; the lines it finished keep their outcome.
	stopped = 3 * time.Minute

	approvedWords = "Completed and approved."
	unsaidWords   = "This line could not be completed. Try it from the activity's drawer."
)

// refusal is what the person is told of an error the platform means to say,
// or "".
func refusal(err error) string {
	var said *desk.Refused
	var plan *activities.Refusal
	switch {
	case errors.Is(err, pagegate.ErrNotAvailable):
		return "This upload was not found."
	case errors.As(err, &said):
		return said.Message
	case errors.As(err, &plan):
		return strings.TrimPrefix(plan.Message, "Error: ")
	case errors.Is(err, activities.ErrHandOn):
		return "This activity can only be completed from its drawer."
	}
	return ""
}

// confirm completes every ready line once. The batch is claimed first, so a
// second confirm finds it claimed; each line then asks again whether its
// work is still open.
func (d *Desk) confirm(c *desk.Call) (desk.Answer, error) {
	b, err := opened(c)
	if err != nil {
		return desk.Answer{}, err
	}
	n, err := count(c, c.Q, b.id)
	if err != nil {
		return desk.Answer{}, err
	}
	if b.status == staged && n.ready() == 0 {
		return desk.Answer{}, desk.Refuse("No line of this file is ready to complete.")
	}
	claimed := false
	if err := c.InTx(func() error {
		moved, err := c.Exec(`UPDATE bulk_completion_batch SET status = 'applying', applied_by = $2, updated_at = $3
 WHERE id = $1 AND (status = 'staged' OR status IN ('applying', 'queued') AND updated_at < $4)`, b.id, c.Person.UserID, c.Now, c.Now.Add(-stopped))
		claimed = moved > 0
		return err
	}); err != nil {
		return desk.Answer{}, err
	}
	if !claimed {
		return desk.Answer{}, desk.Refuse("This upload has already been confirmed or cancelled.")
	}
	// The lines outlive the request: a page closed half way loses nothing.
	run := *c
	run.Context = context.WithoutCancel(c)
	type outcome struct {
		lines counts
		err   error
	}
	done, left := make(chan outcome), make(chan struct{})
	go func() {
		lines, err := d.apply(&run, b)
		if err != nil {
			run.Logger().ErrorContext(run, "a bulk completion stopped", "batch", b.id, "error", err.Error())
		}
		select {
		case done <- outcome{lines, err}:
		case <-left:
			if err == nil {
				announce(&run, b, lines)
			}
		}
	}()
	timer := time.NewTimer(patience)
	defer timer.Stop()
	select {
	case o := <-done:
		if o.err != nil {
			return desk.Answer{}, desk.Refuse("The upload stopped part way. The lines it finished are kept: open it again in a few minutes and continue.")
		}
		return desk.Answer{Message: o.lines.words(), Redirect: b.path()}, nil
	case <-timer.C:
		close(left)
		return desk.Answer{Message: fmt.Sprintf("Completing %d lines in the background. This page shows the progress, and you will be notified when it is done.", n.ready()),
			Redirect: b.path()}, nil
	}
}

// work is a ready line as it is completed.
type work struct {
	ID, Activity, Salesforce string
	Number                   int
	Day                      *time.Time
	Teachers, Leaders        int
	Schools                  []string
}

func (d *Desk) apply(c *desk.Call, b batch) (counts, error) {
	lines, err := desk.Rows[work](c, `SELECT id, activity_id, salesforce_id, row_number, completed_on::timestamp, COALESCE(teachers_attended, 0), COALESCE(leaders_attended, 0),
  ARRAY(SELECT jsonb_array_elements_text(participating_school_codes)) FROM bulk_completion_row WHERE batch_id = $1 AND status = 'ready' ORDER BY row_number`, b.id)
	if err != nil {
		return nil, err
	}
	for _, l := range lines {
		status, words := d.complete(c, b, l)
		if err := desk.Write(c, c.Pool, `WITH kept AS (UPDATE bulk_completion_row SET status = $2, message = $3, updated_at = $4 WHERE id = $1)
UPDATE bulk_completion_batch SET updated_at = $4 WHERE id = $5`, l.ID, status, words, time.Now().UTC(), b.id); err != nil {
			return nil, err
		}
	}
	var out counts
	c.Now = time.Now().UTC()
	err = c.InTx(func() error {
		// A line joined to another shares the outcome of the line it joined.
		if _, err := c.Exec(`UPDATE bulk_completion_row j SET updated_at = $2, status = COALESCE(r.status, 'failed'),
  message = CASE WHEN r.status = 'completed' THEN 'Completed with row ' || r.row_number || '''s training.'
    WHEN r.status IS NOT NULL THEN 'Not completed: see row ' || r.row_number || '.' ELSE j.message END
 FROM bulk_completion_row x LEFT JOIN LATERAL (SELECT status, row_number FROM bulk_completion_row o WHERE o.batch_id = x.batch_id
   AND o.activity_id = x.activity_id AND o.status IN ('completed', 'failed', 'already_completed') ORDER BY o.row_number LIMIT 1) r ON true
 WHERE j.id = x.id AND x.batch_id = $1 AND x.status = 'merged'`, b.id, c.Now); err != nil {
			return err
		}
		var err error
		if out, err = count(c, c.Q, b.id); err != nil {
			return err
		}
		outcomes := map[string]any{}
		for status, n := range out {
			outcomes[status] = n
		}
		if _, err := c.Exec(`UPDATE bulk_completion_batch SET status = 'applied', applied_at = $2, updated_at = $2, outcome_counts = $3 WHERE id = $1`,
			b.id, c.Now, outcomes); err != nil {
			return err
		}
		return b.audit(c, "bulk_completion.applied", map[string]any{"outcomes": outcomes})
	})
	return out, err
}

// complete completes one line's work in transactions of its own, so a
// refusal leaves the other lines alone.
func (d *Desk) complete(c *desk.Call, b batch, l work) (status, words string) {
	c.Now = time.Now().UTC()
	fail := func(err error) (string, string) {
		if said := refusal(err); said != "" {
			return failed, said
		}
		c.Logger().ErrorContext(c, "a bulk completion line failed", "batch", b.id, "row", l.Number, "error", err.Error())
		return failed, unsaidWords
	}
	var t target
	switch there, err := c.One(`SELECT status, COALESCE(delivery_type, ''), COALESCE(ia_verification_status, '') FROM activity WHERE id = $1 AND deleted_at IS NULL`,
		[]any{l.Activity}, &t.Status, &t.Delivery, &t.Verification); {
	case err != nil:
		return fail(err)
	case !there:
		return failed, "The activity no longer exists."
	case t.done():
		return already, "Already completed before this upload."
	case !t.open():
		return failed, "The activity is now " + strings.ToLower(coreschools.ActivityStatusLabel(t.Status)) + "."
	case l.Day == nil:
		return failed, unsaidWords
	}
	if t.partner() {
		if err := c.InTx(func() error {
			return d.Verifies.ConfirmUploaded(c, l.Activity, l.Salesforce, "Confirmed by bulk upload "+b.file+".")
		}); err != nil {
			return fail(err)
		}
		return completed, approvedWords
	}
	u := activities.Uploaded{ActivityID: l.Activity, SalesforceID: l.Salesforce, BatchID: b.id, Delivered: *l.Day, Training: b.kind == trainings,
		Teachers: l.Teachers, Leaders: l.Leaders}
	if u.Training {
		var err error
		if u.Attended, err = desk.Column[string](c, `SELECT id FROM school WHERE school_id = ANY ($1) AND deleted_at IS NULL ORDER BY name, id`, l.Schools); err != nil {
			return fail(err)
		}
	}
	after, err := d.Work.CompleteUploaded(c, c.Person, u, c.Origin)
	if err != nil {
		return fail(err)
	}
	switch after {
	case "submitted_to_pl":
		return completed, "Completed. It counts once the Programme Lead approves it."
	case "awaiting_ia_verification":
		return completed, "Completed. It counts once Impact Assessment verifies it."
	}
	return completed, approvedWords
}

// announce tells the person a batch they left has finished.
func announce(c *desk.Call, b batch, out counts) {
	if err := c.InTx(func() error {
		c.Tells(desk.Notice{Event: "bulk_completion_finished", Category: "activity", Priority: "normal", Title: "Bulk upload completed",
			Body: b.file + ": " + out.words(), Kind: "bulk_completion_batch", ID: b.id}, c.Person.UserID)
		return nil
	}); err != nil {
		c.Logger().WarnContext(c, "a finished bulk upload was not announced", "batch", b.id, "error", err.Error())
	}
}
