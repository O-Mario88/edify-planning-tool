package activities

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programroom"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// The schools of an EdTech program handed to a partner in one save
// (docs/migration/195-edtech-partner-work.md): the project's own hand-over,
// for the program's training, a Training Follow Up of one, or a visit about
// the equipment. The form decides who may, which schools and what is asked;
// this makes the hand-overs, all of them or none.

// ProgramHandOver is one such save.
type ProgramHandOver struct {
	Project, Partner, Purpose string
	// Course is the training's stable code, for an In-school Training.
	Course  string
	Schools []string
	Notes   string
}

// The purposes a program hands over, and nothing else does for the last.
const (
	ProgramTraining  = "in_school_training"
	ProgramFollowUp  = followUpPurpose
	ProgramEquipment = "equipment_visit"
)

// ProgramHandedOver is what was made, to be told once it is kept.
type ProgramHandedOver struct {
	list []*handOver
	// Partner is its name and User its login, empty when it has none.
	Partner, User string
}

// IDs are the hand-overs by their schools.
func (d *ProgramHandedOver) IDs() map[string]string {
	out := make(map[string]string, len(d.list))
	for _, h := range d.list {
		out[h.school] = h.id
	}
	return out
}

// programRoom refuses a partner that is full in an EdTech program. before is
// the hand-over this one replaces.
func (s *Service) programRoom(ctx context.Context, tx pgx.Tx, h *handOver, before string) error {
	why, err := programroom.Check(ctx, tx, h.projectID, h.partnerID, h.partnerName, h.school, before, s.now())
	if err != nil {
		return err
	}
	if why != "" {
		return refuse("%s", why)
	}
	return nil
}

// HandOverProgram makes the hand-overs in the caller's transaction, which
// holds the program. A refusal is a *Refusal that names each school at fault.
func (s *Service) HandOverProgram(ctx context.Context, tx pgx.Tx, p auth.Principal, req ProgramHandOver) (*ProgramHandedOver, error) {
	now := s.now()
	today := dateOnly(now.In(s.kampala))
	partner, err := readAssignablePartner(ctx, tx, req.Partner)
	if err != nil {
		return nil, err
	}
	if partner == nil {
		return nil, partnerRefusal(ctx, tx, req.Partner)
	}
	project := ProjectAssignRow{ProjectID: req.Project}
	if err := tx.QueryRow(ctx, `SELECT name, COALESCE(intervention, ''), COALESCE(target_interventions, '[]'::jsonb) FROM project WHERE id = $1 AND deleted_at IS NULL`, req.Project).
		Scan(&project.ProjectName, &project.intervention, &project.targets); err != nil {
		return nil, fmt.Errorf("activities: reading the program's project: %w", err)
	}
	it, err := resolveForKind(ctx, tx, rules.Purposes.ActivityTypes[req.Purpose], today)
	if err != nil {
		return nil, err
	}
	if it == nil {
		return nil, refuse("The Activity Catalogue has no approved item for this work. Ask an administrator to approve one.")
	}
	mappings, err := readMappings(ctx, tx, it.ID)
	if err != nil {
		return nil, err
	}
	var c *course
	if req.Course != "" {
		if c, err = programCourse(ctx, tx, req.Course, s); err != nil {
			return nil, err
		}
	}
	label := rules.Purposes.Labels[req.Purpose]
	out := &ProgramHandedOver{Partner: partner.Name, User: partner.UserID}
	faults := []string{}
	schools := slices.Compact(slices.Sorted(slices.Values(req.Schools)))
	for _, id := range schools {
		if _, err := tx.Exec(ctx, `SELECT gateway_lock.lock_school($1)`, id); err != nil {
			return nil, fmt.Errorf("activities: locking the school: %w", err)
		}
		sc, err := schoolByIDOrCode(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if sc == nil {
			return nil, refuse("One of these schools is no longer there. Open the form again.")
		}
		h := &handOver{id: cuid.New(), school: sc.ID, schoolName: sc.Name, partnerID: partner.ID, partnerName: partner.Name,
			partnerUser: partner.UserID, partnerRole: partner.UserRole, staff: p.StaffProfileID, purpose: req.Purpose, what: label,
			blankAsNull: true, notes: req.Notes, reason: visitHandOverReason(label), itemID: it.ID, kind: it.WorkflowKind,
			assignmentPurpose: projectAssignPurpose + project.ProjectName, projectID: req.Project, outsideSSA: !project.measured()}
		why, err := s.programSchool(ctx, tx, h, *sc, project, c, mappings)
		if err != nil {
			return nil, err
		}
		if why != "" {
			faults = append(faults, sc.Name+": "+strings.TrimSuffix(why, "."))
			continue
		}
		if err := insertHandOver(ctx, tx, h, now); err != nil {
			return nil, err
		}
		if err := s.holdNextSlot(ctx, tx, h, *sc, c != nil && c.Universal, now); err != nil {
			return nil, err
		}
		out.list = append(out.list, h)
	}
	if len(faults) > 0 {
		more := ""
		if n := len(faults) - 5; n > 0 {
			faults, more = faults[:5], fmt.Sprintf(" And %d more.", n)
		}
		return nil, refuse("Nothing was assigned. Untick these first: %s.%s", strings.Join(faults, "; "), more)
	}
	return out, nil
}

// programSchool decides one school's hand-over, or says why it cannot be.
func (s *Service) programSchool(ctx context.Context, tx pgx.Tx, h *handOver, sc school, project ProjectAssignRow, c *course, mappings []mapping) (string, error) {
	if sc.closed() {
		return rules.ClosedSchoolMessage, nil
	}
	open, err := projectOpenDuplicate(ctx, tx, h, false)
	if err != nil {
		return "", err
	}
	if open {
		return h.partnerName + " has this school already and has not set a day", nil
	}
	need, err := schoolNeedOf(ctx, pgNeed{tx}, sc.ID, sc.ClusterID, s.now())
	if err != nil {
		return "", err
	}
	if need.Record != nil {
		h.sourceSSA = need.Record.ID
	}
	var source *followedSession
	switch {
	case c != nil:
		h.courseID, h.what, h.reason = c.ID, h.what+": "+c.Name, trainingHandOverReason(nil, c.Category)
		h.focus, err = c.focus("")
		return "", err
	case h.purpose == followUpPurpose:
		if source, err = s.programSession(ctx, tx, h); err != nil {
			return "", err
		}
		if source == nil {
			return "its training in this program is not delivered yet this year, so there is nothing to follow up", nil
		}
		h.sourceActivityID = source.ID
	}
	h.focus, err = mappedIntervention(mappings, project.projectFocus("", h.purpose), source)
	if why, no := IsRefusal(err); no {
		return why, nil
	}
	return "", err
}

// programCourse is the program's own training. The learning platform's is in
// the catalogue without being one of the courses staff choose from.
func programCourse(ctx context.Context, tx pgx.Tx, code string, s *Service) (*course, error) {
	var id string
	err := tx.QueryRow(ctx, `SELECT id FROM activity_catalogue_item WHERE stable_code = $1`, code).Scan(&id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("activities: reading the program's training: %w", err)
	}
	c, err := readCourse(ctx, tx, id, " AND i.partner_delivery_allowed", dateOnly(s.now().In(s.kampala)))
	if err == nil && c == nil {
		return nil, refuse("The program's training is not in the approved Activity Catalogue now, or partners may not deliver it.")
	}
	return c, err
}

// programSession is the last training of the program delivered at the school
// this year, which a follow-up is about.
func (s *Service) programSession(ctx context.Context, tx pgx.Tx, h *handOver) (*followedSession, error) {
	var id string
	err := tx.QueryRow(ctx, `SELECT id FROM activity WHERE project_id = $1 AND deleted_at IS NULL AND status = ANY($3) AND fy = $4
  AND (school_id = $2 AND activity_type = ANY($5) OR activity_type = ANY($6) AND $2 = ANY(attended_school_ids))
ORDER BY COALESCE(actual_delivery_date, planned_date) DESC NULLS LAST, id LIMIT 1`, h.projectID, h.school, followUpSourceStatuses,
		schooldirectory.OperationalFY(s.now()), schoolTrainingTypes, clusterSessionTypes).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("activities: reading the training to follow up: %w", err)
	}
	return readFollowedSession(ctx, tx, id, h.school)
}

// AnnounceProgram is each hand-over's audit row and its school's Partner
// review, once the save is kept. The partner is told of the whole batch by
// the form, in one message.
func (s *Service) AnnounceProgram(ctx context.Context, d *ProgramHandedOver, origin Origin) {
	for _, h := range d.list {
		s.recordHandOver(ctx, h, origin)
	}
}

// followProgram gives a replacing hand-over what the one before it asked for, and
// its training, which the replacement does not carry itself.
func followProgram(ctx context.Context, tx pgx.Tx, before, after, by string, now time.Time) error {
	rows, err := tx.Query(ctx, `WITH kept AS (INSERT INTO edtech.assignment (assignment_id, project_id, work, online, fy, quarter, follow_ups, evidence, instructions, made_by, made_at)
 SELECT $2, project_id, work, online, fy, quarter, follow_ups, evidence, instructions, $3, $4 FROM edtech.assignment WHERE assignment_id = $1 RETURNING 1)
 UPDATE partner_assignment n SET training_course_id = o.training_course_id FROM partner_assignment o, kept WHERE n.id = $2 AND o.id = $1 AND n.training_course_id IS NULL AND o.training_course_id IS NOT NULL`, before, after, by, now)
	if err != nil {
		return fmt.Errorf("activities: keeping what the hand-over asks: %w", err)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("activities: keeping what the hand-over asks: %w", err)
	}
	return nil
}
