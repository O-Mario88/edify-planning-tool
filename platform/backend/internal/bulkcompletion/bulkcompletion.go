// Package bulkcompletion completes many school visits or trainings from one
// spreadsheet (apps.bulk_completion): the work planned for a period is
// exported, what was done is filled in, and the file comes back. Every line is
// matched to the activity it names and shown on a preview; confirming it
// completes each ready line through the activity's own completion.
package bulkcompletion

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/importbatch"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Path is where the uploads live; each kind and each batch has a page below.
const Path = "/uploads/bulk-completion"

const (
	bulkRight = "activity.bulkComplete"
	denied    = "Bulk completion is run by Impact Assessment and administrators. Complete your own work from its Complete drawer."
	mostRows  = 5000
	stamp     = "2 Jan 2006, 15:04"
	dayWords  = "2 Jan 2006"
)

// A batch's states.
const (
	staged    = "staged"
	queued    = "queued"
	applying  = "applying"
	applied   = "applied"
	cancelled = "cancelled"
)

// A line's states: the first seven as the file is staged, the last two once
// it is applied.
const (
	ready     = "ready"
	already   = "already_completed"
	duplicate = "duplicate"
	merged    = "merged"
	notFilled = "not_filled"
	review    = "review"
	invalid   = "invalid"
	completed = "completed"
	failed    = "failed"
)

var (
	batchWords = map[string]string{staged: "Awaiting confirmation", queued: "Queued to complete", applying: "Completing",
		applied: "Completed", cancelled: "Cancelled"}
	lineWords = map[string]string{ready: "Ready to complete", already: "Already completed — skipped", duplicate: "Duplicate in this file — skipped",
		merged: "Joined to an earlier row of the same training", notFilled: "Left blank — skipped", review: "Needs review",
		invalid: "Invalid", completed: "Completed", failed: "Not completed"}
)

// column is a file's column: its field, its heading and the earlier headings
// still read.
type column struct {
	field, heading string
	also           []string
}

var (
	activityID    = column{"activity_id", "Activity ID", []string{"planned_activity_id"}}
	schoolID      = column{"school_code", "School ID", nil}
	visitID       = column{"visit_sf_id", "School Visit ID", []string{"visit_sf_id"}}
	trainingID    = column{"training_sf_id", "Training ID", []string{"training_sf_id"}}
	completedDate = column{"completed_on", "Completed Date", nil}
	teachers      = column{"teachers", "Teachers Trained", nil}
	leaders       = column{"leaders", "School Leaders Trained", nil}
)

// kind is one of the two uploads.
type kind struct {
	key, title, tab, noun, stem, note, record string
	own, other                                column
	columns                                   []column
	// fill are the cells the uploader fills in: a line with none of them
	// was left for later.
	fill  []string
	types []string
}

var (
	visits = &kind{key: "visit", title: "Bulk Upload — School Visits", tab: "School Visits", noun: "school visits", stem: "bulk-school-visit-completion",
		record: "visit", own: visitID, other: trainingID, columns: []column{activityID, schoolID, visitID, completedDate}, fill: []string{"visit_sf_id", "completed_on"},
		note: "One line per planned visit: its Activity ID, School ID and Planned Date. For each visit that was done, fill in the School Visit ID " +
			"(Salesforce) and the Completed Date (YYYY-MM-DD, today or earlier). Leave a line blank to skip it. Do not change the Activity ID or the " +
			"School ID: together they name the visit to complete.",
		types: []string{"school_visit", "follow_up_visit", "coaching_visit", "in_school_support", "donor_visit", "story_gathering_visit", "school_invitation",
			"social_visit", "training_follow_up_visit", "in_school_coaching_visit", "core_visit", "core_assessment_visit", "baseline_ssa_visit",
			"school_visit_ssa_collection", "partner_ssa_collection"}}
	trainings = &kind{key: "training", title: "Bulk Upload — Trainings", tab: "Trainings", noun: "trainings", stem: "bulk-training-completion",
		record: "training", own: trainingID, other: visitID, columns: []column{activityID, schoolID, trainingID, completedDate, teachers, leaders},
		fill: []string{"training_sf_id", "completed_on", "teachers", "leaders"},
		note: "One line per school invited to each planned training, with the training's Activity ID. For each school that took part fill in the " +
			"Training ID (Salesforce), the Completed Date (YYYY-MM-DD) and that school's Teachers Trained and School Leaders Trained. Lines with the " +
			"same Activity ID are one training: its schools are linked to it and their counts added up. Leave a school's line blank if it did not " +
			"attend, or a whole training's lines blank to skip it. Do not change the Activity ID or the School ID; every other column is ignored.",
		types: []string{"training", "in_school_training", "school_improvement_training", "cluster_training", "core_training", "cluster_training_ssa_collection"}}
	kinds = []*kind{visits, trainings}
)

func kindOf(key string) *kind {
	for _, k := range kinds {
		if k.key == key {
			return k
		}
	}
	return nil
}

func (k *kind) otherKind() *kind {
	if k == visits {
		return trainings
	}
	return visits
}

func (k *kind) headings() []string {
	out := make([]string, 0, len(k.columns))
	for _, c := range k.columns {
		out = append(out, c.heading)
	}
	return out
}

// Completer completes the staff work a line names (activities.Service).
type Completer interface {
	CompleteUploaded(ctx context.Context, p auth.Principal, u activities.Uploaded, origin activities.Origin) (string, error)
}

// Verifier confirms the partner work a line names (iadesk.Service).
type Verifier interface {
	ConfirmUploaded(c *desk.Call, id, salesforceID, note string) error
}

// Service draws the uploads' pages and their downloads.
type Service struct {
	db   schooldirectory.Querier
	now  func() time.Time
	zone *time.Location
}

// NewService is the pages over db.
func NewService(db schooldirectory.Querier, now func() time.Time, zone *time.Location) *Service {
	return &Service{db: db, now: now, zone: zone}
}

func may(p auth.Principal) bool {
	return !p.InActingAppointment && rbac.Grants(p.ActiveRole, bulkRight)
}

const idPart = `([A-Za-z0-9]{1,30})`

var (
	kindPath     = regexp.MustCompile(`^` + Path + `/(visit|training)/?$`)
	batchPath    = regexp.MustCompile(`^` + Path + `/batch/` + idPart + `/?$`)
	templatePath = regexp.MustCompile(`^` + Path + `/(visit|training)/template/?$`)
	reportPath   = regexp.MustCompile(`^` + Path + `/batch/` + idPart + `/report/?$`)
)

// batch is one uploaded file.
type batch struct {
	id, file, sha, by, status string
	kind                      *kind
	total                     int
	at, moved                 time.Time
	finished                  *time.Time
}

func (b batch) path() string { return Path + "/batch/" + b.id }

const batchSQL = `SELECT b.id, b.kind, b.file_name, b.file_sha256, b.uploaded_by, b.status, b.total_rows, b.created_at, b.updated_at, b.applied_at
 FROM bulk_completion_batch b WHERE `

func scanBatch(row pgx.CollectableRow) (batch, error) {
	var b batch
	var key string
	err := row.Scan(&b.id, &key, &b.file, &b.sha, &b.by, &b.status, &b.total, &b.at, &b.moved, &b.finished)
	if b.kind = kindOf(key); err == nil && b.kind == nil {
		err = fmt.Errorf("bulkcompletion: batch %s is of kind %q", b.id, key)
	}
	return b, err
}

// readBatch is a batch this person may open.
func readBatch(ctx context.Context, q schooldirectory.Querier, p auth.Principal, now time.Time, id string) (batch, error) {
	where, args, err := importbatch.Visible(ctx, q, p, now, id)
	if err != nil {
		return batch{}, err
	}
	rows, err := q.Query(ctx, batchSQL+`b.id = $1`+where, args...)
	if err != nil {
		return batch{}, fmt.Errorf("bulkcompletion: reading a batch: %w", err)
	}
	b, err := pgx.CollectExactlyOneRow(rows, scanBatch)
	if errors.Is(err, pgx.ErrNoRows) {
		return b, pagegate.ErrNotAvailable
	}
	return b, err
}

// counts are a batch's lines by state.
type counts map[string]int

func count(ctx context.Context, q schooldirectory.Querier, id string) (counts, error) {
	rows, err := q.Query(ctx, `SELECT status, count(*) FROM bulk_completion_row WHERE batch_id = $1 GROUP BY status`, id)
	if err != nil {
		return nil, fmt.Errorf("bulkcompletion: counting lines: %w", err)
	}
	out := counts{}
	var status string
	var n int
	_, err = pgx.ForEachRow(rows, []any{&status, &n}, func() error {
		out[status] = n
		return nil
	})
	return out, err
}

func (n counts) ready() int { return n[ready] + n[merged] }

// words says how an applied batch came out.
func (n counts) words() string {
	return fmt.Sprintf("%d completed, %d skipped, %d not completed.", n[completed], n[already]+n[duplicate], n[review]+n[invalid]+n[failed])
}

func dash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}
