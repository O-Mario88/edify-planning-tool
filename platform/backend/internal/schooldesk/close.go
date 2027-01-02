package schooldesk

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectcapacity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

var closureTypes = desk.Choices{{"temporary", "Temporarily closed"}, {"permanent", "Permanently closed"}}

var closureReasons = desk.Choices{{"owner_decision", "Owner decision"}, {"financial", "Financial difficulties"},
	{"low_enrolment", "Low enrolment"}, {"licensing", "Licence or registration issue"}, {"government_closure", "Government closure"},
	{"merged", "Merged with another school"}, {"relocated", "Relocated outside Edify scope"}, {"facility", "Building or facility problem"},
	{"security", "Security or access problem"}, {"disaster", "Natural disaster or emergency"}, {"management", "School management breakdown"},
	{"temporary_suspension", "Temporary suspension of operations"}, {"duplicate_record", "Duplicate or incorrect school record"},
	{"unconfirmed", "Unable to confirm continued operation"}, {"other", "Other"}}

const (
	reasonLeast, reasonMost = 20, 600

	notADuplicate = "A duplicate or incorrect record is not a closure — the school never stopped operating, and recording it as one would report " +
		"a school loss that did not happen. Resolve it through the duplicate workflow so the histories can be merged."
	aSupervisees = "This school belongs to a CCEO you supervise. Send them a closure review rather than closing it yourself — the work and " +
		"targets it carries are theirs."
	noFigure = "Record the school's current enrolment. Reopening with the old figure would restore a learner count nobody has confirmed."
)

// movedMoney are the advances whose money has left (MONEY_MOVED_ADVANCE_STATUSES).
var movedMoney = []string{"disbursed", "accountability_pl_pending", "accountability_pending", "accounted", "reimbursement_pl_pending",
	"reimbursement_submitted", "reimbursement_disbursed", "reimbursed"}

// mayClose is assert_may_close.
func mayClose(c *desk.Call, s *school) error {
	if c.Is("Admin") {
		return nil
	}
	if !c.May("school.close") {
		return desk.Refuse("Your role cannot close schools.")
	}
	if c.Is("CountryDirector") {
		return nil
	}
	var holder []string
	rows, err := desk.Column[string](c, `SELECT x FROM staff_profile sp, LATERAL unnest(ARRAY[sp.id, sp.user_id]) x WHERE (sp.id = $1 OR sp.user_id = $1) AND x IS NOT NULL`, s.Owner)
	if err != nil {
		return err
	}
	holder = append(rows, s.Owner)
	if s.Owner != "" && (slices.Contains(holder, c.Person.UserID) || slices.Contains(holder, c.Person.StaffProfileID)) {
		return nil
	}
	if c.Is("Program Lead") {
		return desk.Refuse(aSupervisees)
	}
	return desk.Refuse("This school is not yours to close.")
}

// work is one of the school's activities still to come.
type work struct {
	ID     string
	Locked bool
	Cost   int64
}

func futureWork(c *desk.Call, id string, from time.Time) ([]work, error) {
	return desk.Rows[work](c, `SELECT a.id, COALESCE(NULLIF(a.payment_status, ''), 'none') NOT IN ('none', 'pending', 'pending_ia')
    OR EXISTS (SELECT 1 FROM advance_request r WHERE r.activity_id = a.id AND r.status = ANY ($3)),
  COALESCE((SELECT sum(l.amount) FROM activity_schedule_cost_line l WHERE l.activity_id = a.id), 0)::bigint
 FROM activity a WHERE a.school_id = $1 AND a.deleted_at IS NULL AND a.planned_date >= $2
  AND `+workcount.Unfinished("a")+` ORDER BY a.planned_date, a.id`, id, from, movedMoney)
}

func (s *Service) closeDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	sc, err := read(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	if sc == nil {
		return desk.Informs("Not available", "", desk.Line("This school could not be found.")), nil
	}
	title, sub := "Close "+sc.Name, sc.Code
	if sc.DistrictName != "" {
		sub += " · " + sc.DistrictName
	}
	if sc.closed() {
		return desk.Informs(title, sub, desk.Line("This school is already closed."),
			desk.Line("Its record stays in the Closed Schools archive, where it can be reopened.")), nil
	}
	if err := mayClose(c, sc); err != nil {
		var no *desk.Refused
		if errors.As(err, &no) {
			return desk.Informs(title, sub, desk.Note(no.Message, "warning")), nil
		}
		return nil, err
	}
	future, err := futureWork(c, sc.ID, c.Today())
	if err != nil {
		return nil, err
	}
	var cancelled, locked, released, held int64
	for _, w := range future {
		if w.Locked {
			locked++
		} else {
			cancelled++
			released += w.Cost
		}
	}
	if _, err := c.One(`SELECT count(*) FROM partner_assignment WHERE school_id = $1 AND status <> 'returned_to_staff'`, []any{sc.ID}, &held); err != nil {
		return nil, err
	}
	learners, enrolment := "No figure recorded", "Active enrolment"
	missing := sc.Enrollment == nil || *sc.Enrollment <= 0
	if !missing {
		learners = desk.Thousands(-*sc.Enrollment) + " learners"
		enrolment += " (recorded at onboarding)"
		if sc.EnrolledOn != nil {
			enrolment = "Active enrolment (recorded " + desk.DayText(sc.EnrolledOn) + ")"
		}
	}
	items := []*desk.Item{desk.Heading("Impact"), desk.Lines("Active schools", "-1", enrolment, learners,
		"Future work cancelled", strconv.FormatInt(cancelled, 10), "Budget released", homecountry.Currency+" "+desk.Thousands(released))}
	if missing {
		items = append(items, desk.Line("No enrolment count is recorded, so the loss is reported as a gap. It can still be closed."))
	}
	if locked > 0 {
		items = append(items, desk.Note(say("%d needing finance review. Money has already moved against these, so the accountant settles them.", locked), "warning"))
	}
	if held > 0 {
		items = append(items, desk.Line(say("%d partner assignment(s) will be withdrawn and the partners told to stop.", held)))
	}
	why := desk.Area("reason", "Explanation", "", true, reasonMost, "Why the school is closing, and any follow-up")
	reasons := desk.Select("reason_category", "Reason", "", true, closureReasons.Options("Select a reason"))
	reasons.GetField().Help = "A duplicate or incorrect record is routed to the duplicate workflow instead."
	items = append(items,
		desk.Line("Nothing is deleted. History, evidence, finance and target credit stay; the record moves to the Closed Schools archive."),
		desk.Select("closure_type", "Closure type", "", true, closureTypes.Options("Select a type")),
		desk.Day("effective_date", "Effective date", c.Today().Format(time.DateOnly), true,
			"When the school stopped operating. Work planned before this date is kept."), reasons, why)
	return desk.Form(title, sub, "Close school", items...), nil
}

func (s *Service) close(c *desk.Call) (desk.Answer, error) {
	kind, category, reason := c.Values.Text("closure_type"), c.Values.Text("reason_category"), c.Values.Text("reason")
	switch n := utf8.RuneCountInString(reason); {
	case !closureTypes.Has(kind):
		return desk.Answer{}, desk.Refuse("Choose whether this closure is temporary or permanent.")
	case !closureReasons.Has(category):
		return desk.Answer{}, desk.Refuse("Choose a closure reason.")
	case n < reasonLeast:
		return desk.Answer{}, desk.Refuse("Explain briefly why the school is closing, when it stopped operating, and any follow-up required (at least 20 characters).")
	case n > reasonMost:
		return desk.Answer{}, desk.Refuse("Keep the explanation under 600 characters.")
	}
	effective := c.Today()
	if raw := c.Values.Text("effective_date"); raw != "" {
		day, ok := desk.ISODay(raw)
		if !ok {
			return desk.Answer{}, desk.Refuse("Enter a valid closure date.")
		}
		effective = day
	}
	sc, err := read(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	if sc == nil {
		return desk.Answer{}, desk.Refuse("School not found.")
	}
	already := func() (desk.Answer, bool, error) {
		var n int64
		found, err := c.One(`SELECT activities_cancelled FROM school_closure WHERE school_id = $1 AND reopened_at IS NULL`, []any{sc.ID}, &n)
		return desk.Answer{Message: say("%s is closed. %d future activity(s) cancelled.", sc.Name, n)}, found, err
	}
	if answer, found, err := already(); err != nil || found {
		return answer, err
	}
	if err := mayClose(c, sc); err != nil {
		return desk.Answer{}, err
	}
	if category == "duplicate_record" {
		return desk.Answer{}, desk.Refuse(notADuplicate)
	}
	future, err := futureWork(c, sc.ID, effective)
	if err != nil {
		return desk.Answer{}, err
	}
	// The cancels' own checks read the pool, so they are made before the
	// closure's locks are taken.
	stops := map[string]*activities.ClosureWork{}
	for _, w := range future {
		if w.Locked {
			continue
		}
		stop, err := s.visits.PrepareClosure(c, c.Person, w.ID, "School closed — "+closureReasons.Label(category), c.Origin)
		if err != nil {
			return desk.Answer{}, refusalOf(err)
		}
		stops[w.ID] = stop
	}
	closure := cuid.New()
	var made *string
	if _, err := c.One(`SELECT gateway_desk.close_school($1, $2, $3, $4, $5, $6, $7, $8, $9)`, []any{sc.ID, closure, kind, category, reason,
		effective, c.Person.UserID, c.Person.ActiveRole, c.Now}, &made); err != nil {
		return desk.Answer{}, err
	}
	if made == nil {
		answer, _, err := already()
		return answer, err
	}
	var cancelled, locked, released, withdrawn int64
	for _, w := range future {
		stop := stops[w.ID]
		if stop == nil {
			locked++
			continue
		}
		if err := s.visits.StopInTx(c, c.Tx(), stop); err != nil {
			return desk.Answer{}, refusalOf(err)
		}
		c.AfterCommit(func(ctx context.Context) { s.visits.AfterStop(ctx, stop) })
		cancelled++
		released += w.Cost
	}
	if withdrawn, err = s.takeBack(c, sc, closure); err != nil {
		return desk.Answer{}, err
	}
	if err := s.leave(c, sc, effective); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`SELECT gateway_desk.count_closure($1, $2, $3, $4, $5, $6)`, closure, cancelled, locked, released, withdrawn, c.Now); err != nil {
		return desk.Answer{}, err
	}
	var enrolled any
	if sc.Enrollment != nil {
		enrolled = *sc.Enrollment
	}
	if err := c.Audit("school.closed", "SchoolClosure", closure, map[string]any{"school_id": sc.ID, "closure_type": kind,
		"reason_category": category, "effective_date": effective.Format(time.DateOnly), "enrollment_at_closure": enrolled,
		"cluster_at_closure": orNull(sc.Cluster), "activities_cancelled": cancelled, "locked_activities_for_review": locked,
		"budget_released": released, "partner_assignments_withdrawn": withdrawn}); err != nil {
		return desk.Answer{}, err
	}
	if locked > 0 {
		if _, err := c.NudgeQueue(desk.Nudge{Role: "Accountant", Subject: "School closed with committed funds — " + sc.Name,
			Body: say("%s closed on %s. %d activity(s) have committed or disbursed funds and need settling.", sc.Name, desk.DayText(&effective), locked),
			Kind: "SchoolClosure", ID: closure, Event: "school_closure.locked_finance", Route: "/accounts/accountability",
			Action: "Review committed funds", Priority: "high"}); err != nil {
			return desk.Answer{}, err
		}
	}
	return desk.Answer{Message: say("%s is closed. %d future activity(s) cancelled.", sc.Name, cancelled)}, nil
}

// refusalOf passes another save's refusal on as this one's.
func refusalOf(err error) error {
	var no *activities.Refusal
	if errors.As(err, &no) {
		return &desk.Refused{Message: no.Message}
	}
	return err
}

// takeBack withdraws the partners' hand-overs at a closing school; one that
// cannot be taken back is left, as the school has still shut.
func (s *Service) takeBack(c *desk.Call, sc *school, closure string) (int64, error) {
	held, err := desk.Column[string](c, `SELECT id FROM partner_assignment WHERE school_id = $1 AND status <> 'returned_to_staff' ORDER BY created_at, id`, sc.ID)
	if err != nil {
		return 0, err
	}
	var n int64
	for _, id := range held {
		var w *partneroversight.ClosureWithdrawal
		err := c.Try(func() (err error) {
			if err := releaseHeldSlot(c, id); err != nil {
				return err
			}
			w, err = partneroversight.WithdrawForClosure(c, c.Tx(), s.visits, c.Person, id, sc.Name, closure, c.Origin, c.Now)
			return err
		})
		if err != nil {
			c.Logger().InfoContext(c, "a closed school's hand-over was left as it was", "assignment", id, "why", err.Error())
			continue
		}
		n++
		c.AfterCommit(func(ctx context.Context) {
			s.partners.AfterClosure(ctx, c.Pool, s.notices, c.Logger(), s.visits, c.Person, w, c.Now)
		})
	}
	return n, nil
}

// leave is _leave_what_it_was_in: the sessions, projects and data queues
// that still named the school.
func (s *Service) leave(c *desk.Call, sc *school, effective time.Time) error {
	type session struct {
		ID      string
		Counted bool
	}
	sessions, err := desk.Rows[session](c, `SELECT out_activity, out_recounted FROM gateway_desk.release_invitations($1, $2, $3)`, sc.ID, effective, c.Now)
	if err != nil {
		return err
	}
	for _, x := range sessions {
		if x.Counted {
			c.AfterCommit(func(ctx context.Context) { s.visits.RepriceSession(ctx, x.ID) })
		}
	}
	type enrolment struct {
		ID, Project, Name, Staff, StaffName string
		Joined                              time.Time
	}
	enrolled, err := desk.Rows[enrolment](c, `SELECT a.id, a.project_id, p.name, COALESCE(a.assigned_staff_id, ''), COALESCE(u.name, ''), a.created_at
 FROM project_school_assignment a JOIN project p ON p.id = a.project_id LEFT JOIN staff_profile sp ON sp.id = a.assigned_staff_id
 LEFT JOIN "user" u ON u.id = sp.user_id WHERE a.school_id = $1 ORDER BY a.created_at, a.id`, sc.ID)
	if err != nil {
		return err
	}
	for _, e := range enrolled {
		block, err := projectcapacity.BlockIn(c, c.Q, e.Project, sc.ID)
		if err != nil {
			return err
		}
		if block != "" {
			continue
		}
		var answer string
		if _, err := c.One(`SELECT gateway_project_profile.withdraw($1, $2, '', 'The school closed.', '', $3)`, []any{e.ID, cuid.New(), c.Now}, &answer); err != nil {
			return err
		}
		if answer != "ok" {
			continue
		}
		if err := c.AuditRow(desk.Row{Action: "project.school_withdrawn", Kind: "School", ID: sc.ID, System: true, NoRole: true,
			Reason: "The school closed.", Payload: map[string]any{"projectId": e.Project, "project": e.Name, "school": sc.Name,
				"staffId": orNull(e.Staff), "staff": orNull(e.StaffName), "assignedAt": projectcapacity.PythonISO(e.Joined),
				"previous": map[string]any{"projectId": e.Project, "enrolled": true},
				"new":      map[string]any{"projectId": e.Project, "enrolled": false}}}); err != nil {
			return err
		}
	}
	_, err = c.Exec(`SELECT gateway_desk.settle_closed_school($1, $2)`, sc.ID, c.Now)
	return err
}

func (s *Service) reopenDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	sc, err := read(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	if sc == nil {
		return desk.Informs("Not available", "", desk.Line("This school could not be found.")), nil
	}
	title := "Reopen " + sc.Name
	if !sc.closed() {
		return desk.Informs(title, sc.Code, desk.Line("This school is not closed.")), nil
	}
	if err := mayClose(c, sc); err != nil {
		var no *desk.Refused
		if errors.As(err, &no) {
			return desk.Informs(title, sc.Code, desk.Note(no.Message, "warning")), nil
		}
		return nil, err
	}
	enrolled := desk.Input("number", "enrollment", "Current enrolment", "", true)
	least := 1.0
	enrolled.GetField().Min, enrolled.GetField().Help = &least, "The number of pupils now, confirmed with the school."
	return desk.Form(title, sc.Code, "Reopen school",
		desk.Line("The school returns to the directory and the current counts. Work that was cancelled when it closed stays cancelled."),
		enrolled, desk.Area("reason", "Why it is reopening", "", true, 0, "Confirm that the school is operating")), nil
}

func (s *Service) reopen(c *desk.Call) (desk.Answer, error) {
	reason, raw := c.Values.Text("reason"), c.Values.Text("enrollment")
	if utf8.RuneCountInString(reason) < reasonLeast {
		return desk.Answer{}, desk.Refuse("Explain why the school is reopening and confirm it is operating (at least 20 characters).")
	}
	if raw == "" {
		return desk.Answer{}, desk.Refuse(noFigure)
	}
	enrolled, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		return desk.Answer{}, desk.Refuse("Enter the current enrolment as a number.")
	}
	if enrolled <= 0 {
		return desk.Answer{}, desk.Refuse("Enter the current enrolment as a positive number.")
	}
	sc, err := read(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	if sc == nil {
		return desk.Answer{}, desk.Refuse("School not found.")
	}
	if err := mayClose(c, sc); err != nil {
		return desk.Answer{}, err
	}
	var closure *string
	if _, err := c.One(`SELECT gateway_desk.reopen_school($1, $2, $3, $4, $5, $6)`, []any{sc.ID, reason, enrolled, c.Today(), c.Person.UserID, c.Now}, &closure); err != nil {
		return desk.Answer{}, err
	}
	if closure == nil {
		return desk.Answer{}, desk.Refuse("This school is not closed.")
	}
	var closedOn time.Time
	if _, err := c.One(`SELECT effective_date FROM school_closure WHERE id = $1`, []any{*closure}, &closedOn); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "School reopened."}, c.Audit("school.reopened", "SchoolClosure", *closure, map[string]any{"school_id": sc.ID,
		"enrollment": enrolled, "closed_on": closedOn.Format(time.DateOnly)})
}
