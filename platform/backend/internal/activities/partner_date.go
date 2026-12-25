package activities

// A Partner's first date for work handed to it (partner_views.
// partner_schedule_assignment_action over activities.services.
// _partner_schedule_from_assignment): one locked hand-over turned into one
// costed Activity the partner delivers, the hand-over marked scheduled and
// paired with it, the Core package slot it names booked, the school's open
// SSA recommendations it answers planned, the work priced on its own in the
// saver's name, and the officer who handed it over told. A cluster's
// hand-over, which no form makes, stays the existing application's.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programroom"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/visitgate"
)

// PartnerDateRequest is the Schedule drawer's save as posted.
type PartnerDateRequest struct {
	AssignmentID, Date, Contact string
	// PartnerIDs are the organisations the login works for.
	PartnerIDs []string
	// Schools narrow a team member's login to the schools given to it
	// (member_scope.narrow_to_member); nil for a login that leads its team.
	Schools []string
}

// OnTeam is delivery_team.on_team: the posted name as the organisation's
// team spells it, or the refusal that says where the team is kept.
type OnTeam func(ctx context.Context, partnerID, posted string) (string, error)

const (
	partnerDatedMessage = "Activity scheduled successfully."
	notAvailable        = "This drawer is not available."
	partnerQueueOpen    = "pending_scheduling"
	partnerSSASupport   = "ssa_support"
	scheduledPartnerFor = "Scheduled partner support"
	datingNoItem        = "This assignment has no approved Activity Catalogue item. Ask the managing staff member to repair the assignment."
)

// datingHandOver is the hand-over as the dating reads it.
type datingHandOver struct {
	id, status, partner, school, cluster, project, course, itemID, mode string
	purposeOfVisit, expected, monitoring, assigning, purpose, notes     string
	focus, sourceActivity, recReason                                    string
	// The Core package slot the hand-over names, if any.
	support, visitNumber, trainingNumber string
	// The SSA the hand-over was made from, the reason its item was chosen
	// over the recommended one, and whether its project is outside the SSA.
	sourceSSA, override string
	outsideSSA          bool
}

func readDatingHandOver(ctx context.Context, q Querier, id string, partners, schools []string, lock bool) (*datingHandOver, error) {
	query := `SELECT id, status, partner_id, COALESCE(school_id, ''), COALESCE(cluster_id, ''), COALESCE(project_id, ''),
  COALESCE(training_course_id, ''), COALESCE(catalogue_item_id, ''), COALESCE(assignment_mode, ''),
  COALESCE(purpose_of_visit, ''), COALESCE(expected_activity_type, ''), COALESCE(monitoring_staff_id, ''),
  COALESCE(assigning_staff_id, ''), COALESCE(purpose, ''), COALESCE(notes, ''), COALESCE(focus_intervention, ''),
  COALESCE(source_activity_id, ''), COALESCE(recommendation_reason, ''), COALESCE(support_type, ''),
  COALESCE(visit_number, ''), COALESCE(training_number, ''), COALESCE(source_ssa_id, ''), COALESCE(override_reason, ''),
  COALESCE(outside_ssa, false)
FROM partner_assignment WHERE id = $1 AND partner_id = ANY($2) AND status = ANY($3)`
	args := []any{id, partners, []string{handOverAssigned, partnerQueueOpen}}
	if schools != nil {
		query += ` AND school_id = ANY($4)`
		args = append(args, schools)
	}
	if lock {
		query += ` FOR UPDATE`
	}
	var h datingHandOver
	err := q.QueryRow(ctx, query, args...).Scan(&h.id, &h.status, &h.partner,
		&h.school, &h.cluster, &h.project, &h.course, &h.itemID, &h.mode, &h.purposeOfVisit, &h.expected, &h.monitoring,
		&h.assigning, &h.purpose, &h.notes, &h.focus, &h.sourceActivity, &h.recReason, &h.support, &h.visitNumber, &h.trainingNumber,
		&h.sourceSSA, &h.override, &h.outsideSSA)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("activities: reading the hand-over: %w", err)
	}
	return &h, nil
}

// datingPlan is the dating decided before its transaction.
type datingPlan struct {
	h      *datingHandOver
	school school
	row    activityRow
	first  bool
	// resolved: the hand-over named no approved item, and is given this one.
	resolved bool
	monitor  string
	day      time.Time
	itemName string
	origin   Origin
}

// DatePartnerHandOver makes the save, or refuses it in the existing words,
// or hands it on (ErrHandOn).
func (s *Service) DatePartnerHandOver(ctx context.Context, p auth.Principal, req PartnerDateRequest, onTeam OnTeam,
	origin Origin) (Answer, error) {
	pl, err := s.prepareDating(ctx, p, req, onTeam)
	if err != nil {
		return Answer{}, err
	}
	pl.origin = origin
	if err := s.writeDating(ctx, p, pl); err != nil {
		return Answer{}, err
	}
	s.afterDating(ctx, p, pl, origin)
	return Answer{ActivityID: pl.row.id, Status: "partner_scheduled", Message: partnerDatedMessage, PlanURL: "/my-plan",
		PlanLinkLabel: "Open My Plan"}, nil
}

func (s *Service) prepareDating(ctx context.Context, p auth.Principal, req PartnerDateRequest, onTeam OnTeam) (*datingPlan, error) {
	if p.InActingAppointment || len(req.PartnerIDs) == 0 || rules.CalendarBlocksRefuse || onTeam == nil {
		return nil, handOn("not a partner login dating its own hand-over")
	}
	h, err := readDatingHandOver(ctx, s.db, strings.TrimSpace(req.AssignmentID), req.PartnerIDs, req.Schools, false)
	if err != nil {
		return nil, err
	}
	if h == nil {
		// The view's get_object_or_404: the drawer is not drawn.
		return nil, refuse("%s", notAvailable)
	}
	sc, err := s.datedSchool(ctx, h)
	if err != nil {
		return nil, err
	}
	// The view: one of the organisation's team.
	contact, err := onTeam(ctx, h.partner, req.Contact)
	if err != nil {
		return nil, err
	}
	// assert_operating, then the posted day (_parse_date, assert_date_plannable).
	if sc.closed() {
		return nil, refuse("%s", rules.ClosedSchoolMessage)
	}
	now := s.now()
	today := dateOnly(now.In(s.kampala))
	posted := strings.TrimSpace(req.Date)
	if !isoDate.MatchString(posted) {
		return nil, refuse("Invalid date: %s", posted)
	}
	day, err := time.ParseInLocation(time.DateOnly, posted, s.kampala)
	if err != nil {
		return nil, refuse("Invalid date: %s", posted)
	}
	if day.Before(today) {
		return nil, refuse("%s has passed. Schedule work from %s onwards.", longDate(day), longDate(today))
	}
	if len([]rune(contact)) > 255 {
		return nil, refuse("Visitor name must be 255 characters or fewer.")
	}
	it, resolved, err := s.datingItem(ctx, h, today)
	if err != nil {
		return nil, err
	}
	// validate_context.
	if it.RequiresCluster {
		return nil, refuse("This Catalogue Activity requires a Cluster.")
	}
	activityType := it.WorkflowKind
	fy := schooldirectory.FYOfDay(day)
	c, err := readDatingCourse(ctx, s.db, h.course)
	if err != nil {
		return nil, err
	}
	if err := s.datingRoom(ctx, h, sc, activityType, fy, c != nil && c.Universal, now); err != nil {
		return nil, err
	}
	followed, err := s.datingFollowUp(ctx, h, sc)
	if err != nil {
		return nil, err
	}
	f, err := s.planDatingFocus(ctx, sc, h, it, followed, now)
	if err != nil {
		return nil, err
	}
	focus, focusSource, need, collects := f.focus, f.source, f.need, f.collects
	version, ok, err := latestVersion(ctx, s.db, it.ID)
	if err != nil {
		return nil, err
	}
	if !ok {
		version = 1
	}
	switch {
	case followed != nil:
		focusSource = sourceFocus
	case focusSource == "":
		focusSource = "catalogue"
	}
	ev := assess(activityType, focus, focusSource, f.modes, need, collects, today)
	// apply_catalogue_snapshot: a follow-up takes its session's
	// recommendation source with the link back, and its secondary
	// interventions.
	source, followUpOf := map[string]any{}, ""
	var secondary []string
	if followed != nil {
		source, followUpOf, secondary = followed.inheritInto(source), followed.ID, followed.Secondary
	}
	if c != nil {
		source["trainingCourseId"], source["trainingCourseCode"] = c.ID, c.Code
		source["trainingCategory"], source["ssaIndicator"] = c.Category, c.Indicator
	}
	goal := h.notes
	if goal == "" {
		goal = h.purpose
	}
	if goal == "" {
		goal = scheduledPartnerFor
	}
	reason := h.recReason
	if reason == "" {
		reason = reasonFor(ev)
	}
	row := newRow(rowInput{
		now: now, day: day, fy: fy, quarter: quarterOf(day), activityType: activityType,
		purpose: h.purposeOfVisit, school: *sc, item: *it, version: version, goal: goal, collects: collects,
		focus: focus, reason: reason, source: source, need: need, evidence: ev,
		followUpOf: followUpOf, secondary: secondary,
	})
	row.noOutcomeField = true
	if c != nil {
		row.trainingCourseID, row.nameSnapshot = c.ID, c.Name
	}
	if err := stampSource(ctx, s.db, &row, handOverSSA(h, followed), f.linked); err != nil {
		return nil, err
	}
	row.planningSource, row.contextType = "partner_assignment", "school"
	monitor, err := canonicalStaff(ctx, s.db, firstNonEmpty(h.monitoring, h.assigning))
	if err != nil {
		return nil, err
	}
	online, err := programroom.Online(ctx, s.db, h.id)
	if err != nil {
		return nil, err
	}
	row.partner = &partnerColumns{partnerID: h.partner, monitor: monitor, contact: contact, dateSetBy: partnerDateAuthor,
		projectID: h.project, override: h.override, online: online && in(schoolTrainingTypes, activityType)}
	return &datingPlan{h: h, school: *sc, row: row, first: !ok, resolved: resolved, monitor: monitor, day: day, itemName: it.DisplayName}, nil
}

// datedSchool reads the hand-over's school. A cluster's hand-over, and one
// with no school, are handed on: no form makes them.
func (s *Service) datedSchool(ctx context.Context, h *datingHandOver) (*school, error) {
	if h.school == "" || h.cluster != "" {
		return nil, handOn("a cluster's hand-over")
	}
	sc, err := schoolByIDOrCode(ctx, s.db, h.school)
	if err != nil {
		return nil, err
	}
	if sc == nil || sc.ID != h.school {
		return nil, handOn("the hand-over's school is gone")
	}
	return sc, nil
}

// datingItem is the hand-over's approved item with its mapping modes, or the
// standard one its purpose or type names (resolve_assignment_item): resolved
// says the hand-over is still to be given it.
func (s *Service) datingItem(ctx context.Context, h *datingHandOver, today time.Time) (it *item, resolved bool, err error) {
	if h.itemID != "" {
		it, err = itemByID(ctx, s.db, h.itemID)
	} else {
		resolved = true
		for _, kind := range []string{rules.Purposes.ActivityTypes[h.purposeOfVisit], h.expected} {
			if kind == "" {
				continue
			}
			if it, err = standardPartnerItem(ctx, s.db, kind, today); err != nil || it != nil {
				break
			}
		}
	}
	if err != nil {
		return nil, false, err
	}
	if it == nil {
		return nil, false, refuse("%s", datingNoItem)
	}
	if it.Modes, err = mappingModes(ctx, s.db, it.ID); err != nil {
		return nil, false, err
	}
	return it, resolved, nil
}

// standardPartnerItem is the first effective standard item of a kind that a
// partner may deliver.
func standardPartnerItem(ctx context.Context, q Querier, kind string, on time.Time) (*item, error) {
	it, err := scanItem(q.QueryRow(ctx, `SELECT `+itemColumns+` FROM activity_catalogue_item i
WHERE `+effective+` AND i.partner_delivery_allowed AND i.standard_support AND i.workflow_kind = $2
ORDER BY i.display_name, i.stable_code LIMIT 1`, on.Format(time.DateOnly), kind))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("activities: reading the hand-over's standard item: %w", err)
	}
	return &it, nil
}

// readDatingCourse is the training the hand-over names, whatever its state
// now: staff chose it, the partner only dates it.
func readDatingCourse(ctx context.Context, q Querier, id string) (*course, error) {
	if id == "" {
		return nil, nil
	}
	var c course
	err := q.QueryRow(ctx, `SELECT id, stable_code, display_name, workflow_kind, training_category, ssa_indicator_label,
  is_training_course AND universal_training FROM activity_catalogue_item WHERE id = $1`, id).
		Scan(&c.ID, &c.Code, &c.Name, &c.Kind, &c.Category, &c.Indicator, &c.Universal)
	if err != nil {
		return nil, fmt.Errorf("activities: reading the hand-over's training: %w", err)
	}
	return &c, nil
}

// datingRoom is whether the school still has room for the work: a Champion
// school takes none from a partner, and a Core package's partner half holds
// two of each. A project's hand-over goes past both, and a universal
// training is on top of the package.
func (s *Service) datingRoom(ctx context.Context, h *datingHandOver, sc *school, activityType, fy string, universal bool,
	now time.Time) error {
	if h.outsideSSA || h.project != "" {
		return nil
	}
	if reason := partnerNeverDates(sc); reason != "" {
		return refuse("%s", reason)
	}
	kind := packageKindFor(activityType, h.purposeOfVisit, "", "partner")
	if kind == "" || universal || !in(rules.Gate.CoreRuleTypes, sc.Type) {
		return nil
	}
	split, err := visitgate.SplitWithout(ctx, s.db, schoolprofile.GateRules(),
		visitgate.School{ID: sc.ID, Code: sc.Code, Name: sc.Name, Type: sc.Type}, fy,
		schooldirectory.OperationalFY(now.In(s.kampala)), h.id)
	if err != nil {
		return fmt.Errorf("activities: reading the package's split: %w", err)
	}
	used := split.PartnerHeldVisits()
	if kind == coreSlotTraining {
		used = split.PartnerHeldTrainings()
	}
	if split.HasPackage && used >= coreSideCap {
		return refuse("%s", corePartnerSideRefusal(sc.Name, kind, used))
	}
	return nil
}

// partnerNeverDates is programme_school_partner_refusal for a school only
// staff deliver to, or "".
func partnerNeverDates(sc *school) string {
	if !in(rules.Gate.OutreachOnlyTypes, sc.Type) {
		return ""
	}
	return fmt.Sprintf("%s is a %s school. Edify staff deliver its visits and trainings themselves; it is never assigned to a partner.",
		sc.Name, firstNonEmpty(rules.Gate.SchoolTypeLabels[sc.Type], "Programme"))
}

// datingFocus is the intervention the dated work answers and what it reads.
type datingFocus struct {
	focus, source string
	need          schoolNeed
	collects      bool
	// modes are what the SSA judges the work by (projectWork.modes).
	modes []string
	// linked: the focus is the course's own, filled in after the hand-over's
	// SSA was scored for none.
	linked bool
}

// planDatingFocus is the dating's focus: the planner's, else the one the
// school's need suggests, as the item's mapping settles it.
func (s *Service) planDatingFocus(ctx context.Context, sc *school, h *datingHandOver, it *item, followed *followedSession,
	now time.Time) (datingFocus, error) {
	f := datingFocus{collects: h.purposeOfVisit == partnerSSASupport || in(ssaCollectionTypes, it.WorkflowKind), modes: it.Modes}
	if h.outsideSSA {
		f.modes = []string{rules.Pair.AdministrativeMode}
	}
	var err error
	if f.need, err = schoolNeedOf(ctx, pgNeed{s.db}, sc.ID, sc.ClusterID, now); err != nil {
		return f, err
	}
	f.focus = h.focus
	switch {
	case f.focus != "":
		f.source = "planner"
	case h.sourceActivity != "" || h.course != "":
		// A follow-up's session, or the course, decides its own
		// intervention: the SSA lends it none.
	default:
		f.focus, f.source = plannedFocus("", it.WorkflowKind, f.modes, f.need, f.collects)
	}
	optional := f.collects || in(rules.Purposes.InterventionFree, h.purposeOfVisit) || h.course != "" ||
		(followed != nil && followed.inherited() == "")
	if f.focus, err = settledIntervention(ctx, s.db, it, f.focus, followed, optional); err != nil || f.focus != "" ||
		!in(schoolTrainingTypes, it.WorkflowKind) {
		return f, err
	}
	// Activity.save: a training saved without one carries its course's.
	f.focus, err = fixedIntervention(ctx, s.db, h.course, it.ID)
	f.linked = f.focus != ""
	return f, err
}

// fixedIntervention is training_intervention.intervention_for: the one
// intervention the course taught is fixed to, else the item's, or "".
func fixedIntervention(ctx context.Context, q Querier, courseID, itemID string) (string, error) {
	var fixed string
	err := q.QueryRow(ctx, `SELECT intervention FROM activity_intervention_mapping
WHERE active AND mapping_mode = 'fixed' AND COALESCE(intervention, '') <> '' AND catalogue_item_id IN ($1, $2)
ORDER BY catalogue_item_id = $1 DESC, is_primary DESC, priority, id LIMIT 1`, courseID, itemID).Scan(&fixed)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("activities: reading the training's fixed intervention: %w", err)
	}
	return fixed, nil
}

// settledIntervention is resolve_activity_intervention: the one intervention
// the work records for this item.
func settledIntervention(ctx context.Context, q Querier, it *item, requested string, followed *followedSession, optional bool) (string, error) {
	if len(it.Modes) == 0 {
		return "", refuse("This Catalogue item has no active intervention mapping.")
	}
	switch it.Modes[0] {
	case "ssa_completion_prerequisite", rules.Pair.AdministrativeMode:
		return "", nil
	case "inherit_from_source_activity":
		switch {
		case followed != nil && followed.inherited() != "":
			return followed.inherited(), nil
		case followed != nil && optional:
			return "", nil
		case followed != nil:
			return "", refuse("The selected source Activity has no intervention to inherit. Choose a valid source Training or ask IA to repair its mapping.")
		case requested == "" && optional:
			return "", nil
		case requested == "":
			return "", refuse("Choose the Training or support Activity being followed up, or select one current unresolved SSA intervention.")
		}
	}
	if !canonicalFocus(requested) {
		return "", refuse("Choose a valid canonical SSA intervention.")
	}
	if requested != "" || it.Modes[0] == "any_ssa_intervention" || it.Modes[0] == "inherit_from_source_activity" {
		return requested, nil
	}
	// The item's primary intervention, else its first by name.
	var own string
	err := q.QueryRow(ctx, `SELECT COALESCE(intervention, '') FROM activity_intervention_mapping
WHERE catalogue_item_id = $1 AND active AND COALESCE(intervention, '') <> ''
ORDER BY is_primary DESC, CASE WHEN is_primary THEN priority END, intervention COLLATE "C" LIMIT 1`, it.ID).Scan(&own)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("activities: reading the item's interventions: %w", err)
	}
	return own, nil
}

// stampSource stamps the SSA a hand-over names, its verification status and
// its score for the focus; none named leaves the school's need stamped.
func stampSource(ctx context.Context, q Querier, row *activityRow, ssa string, unscored bool) error {
	if ssa == "" {
		return nil
	}
	rec := ssaRecord{ID: ssa}
	if err := q.QueryRow(ctx, `SELECT COALESCE(verification_status, '') FROM ssa_record WHERE id = $1`, ssa).
		Scan(&row.sourceState); err != nil {
		return fmt.Errorf("activities: reading the hand-over's SSA: %w", err)
	}
	rows, err := q.Query(ctx, `SELECT intervention, score FROM ssa_score WHERE ssa_record_id = $1 ORDER BY intervention, id`, ssa)
	if err != nil {
		return fmt.Errorf("activities: reading the hand-over's SSA scores: %w", err)
	}
	if rec.Scores, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (ssaScore, error) {
		var v ssaScore
		return v, r.Scan(&v.Intervention, &v.Score)
	}); err != nil {
		return fmt.Errorf("activities: reading the hand-over's SSA scores: %w", err)
	}
	row.sourceSSA = &rec
	row.scoreSource()
	if unscored {
		row.sourceScore, row.sourceBand = nil, ""
	}
	return nil
}

// datingFollowUp is the session a follow-up hand-over names, or nil for a
// hand-over that names none. A session gone hands the dating on.
func (s *Service) datingFollowUp(ctx context.Context, h *datingHandOver, sc *school) (*followedSession, error) {
	if h.sourceActivity == "" {
		return nil, nil
	}
	followed, err := readFollowedSession(ctx, s.db, h.sourceActivity, sc.ID)
	if err != nil {
		return nil, err
	}
	if followed == nil {
		return nil, handOn("the session followed up is gone")
	}
	return followed, nil
}

// handOverSSA is the SSA apply_catalogue_snapshot stamps: the hand-over's,
// else its session's.
func handOverSSA(h *datingHandOver, followed *followedSession) string {
	if h.sourceSSA == "" && followed != nil {
		return followed.SSAID
	}
	return h.sourceSSA
}

// DatingDrawer is what the Schedule drawer shows of a hand-over Go dates.
type DatingDrawer struct {
	PartnerID, SchoolID, SchoolName         string
	ItemID, ItemName, WorkflowKind, Profile string
	PurposeOfVisit                          string
	// Blocked is why the partner cannot date the work; the drawer says only
	// that.
	Blocked string
}

// PartnerDatingDrawer reads the hand-over the Schedule drawer dates
// (partner_schedule_assignment_drawer), or refuses as the view's 404. Schools
// narrow a team member's login as PartnerDateRequest's do.
func (s *Service) PartnerDatingDrawer(ctx context.Context, p auth.Principal, assignmentID string, partners, schools []string) (*DatingDrawer, error) {
	if p.InActingAppointment || len(partners) == 0 || rules.CalendarBlocksRefuse {
		return nil, handOn("not a partner login dating its own hand-over")
	}
	h, err := readDatingHandOver(ctx, s.db, strings.TrimSpace(assignmentID), partners, schools, false)
	if err != nil {
		return nil, err
	}
	if h == nil {
		return nil, refuse("%s", notAvailable)
	}
	sc, err := s.datedSchool(ctx, h)
	if err != nil {
		return nil, err
	}
	if sc.closed() {
		return &DatingDrawer{Blocked: rules.ClosedSchoolMessage}, nil
	}
	if h.project == "" {
		if reason := partnerNeverDates(sc); reason != "" {
			return &DatingDrawer{Blocked: reason}, nil
		}
	}
	it, _, err := s.datingItem(ctx, h, dateOnly(s.now().In(s.kampala)))
	var refusal *Refusal
	if errors.As(err, &refusal) {
		return &DatingDrawer{Blocked: refusal.Message}, nil
	}
	if err != nil {
		return nil, err
	}
	// The save's own refusals come after the date: the drawer is drawn as it
	// is.
	return &DatingDrawer{PartnerID: h.partner, SchoolID: sc.ID, SchoolName: sc.Name, ItemID: it.ID, ItemName: it.DisplayName,
		WorkflowKind: firstNonEmpty(it.WorkflowKind, h.expected, "school_visit"), Profile: it.CostingProfile,
		PurposeOfVisit: h.purposeOfVisit}, nil
}

// partnerDateAuthor is date_author for a Partner's own login.
const partnerDateAuthor = "partner"

// canonicalStaff is canonical_staff_identity: the staff profile id for a
// person named by either id, else the id given.
func canonicalStaff(ctx context.Context, q Querier, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	var out string
	if err := q.QueryRow(ctx, `SELECT COALESCE((SELECT id FROM staff_profile WHERE id = $1),
  (SELECT id FROM staff_profile WHERE user_id = $1 ORDER BY id LIMIT 1), $1)`, id).Scan(&out); err != nil {
		return "", fmt.Errorf("activities: the staff identity: %w", err)
	}
	return out, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// writeDating is the dating's transaction: the hand-over locked and still
// waiting, the duplicate test, the Activity, the hand-over scheduled and
// paired, the price.
func (s *Service) writeDating(ctx context.Context, p auth.Principal, pl *datingPlan) error {
	pricer, ok := s.pricing.(interface {
		PriceAloneForInTx(ctx context.Context, tx pgx.Tx, activityID, actorID, actorRole, fallback string, inputs map[string]any) error
	})
	if !ok {
		return handOn("the pricing cannot price work on its own")
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite, IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return fmt.Errorf("activities: opening the dating: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	h, err := readDatingHandOver(ctx, tx, pl.h.id, []string{pl.h.partner}, nil, true)
	if err != nil {
		return err
	}
	if h == nil {
		return refuse("This assignment is already scheduled.")
	}
	if err := datingDuplicate(ctx, tx, pl); err != nil {
		return err
	}
	if pl.first {
		if err := establishVersion(ctx, tx, pl.row.item.ID, pl.row.now); err != nil {
			return err
		}
	}
	answered := &plan{row: pl.row, origin: pl.origin, now: pl.row.now}
	recommendations, err := planRecommendations(ctx, tx, answered)
	if err != nil {
		return err
	}
	if err := insertActivity(ctx, tx, answered.row); err != nil {
		return err
	}
	if len(recommendations) > 0 {
		if err := markPlanned(ctx, tx, answered, recommendations); err != nil {
			return err
		}
	}
	if pl.resolved {
		if _, err := tx.Exec(ctx, `UPDATE partner_assignment SET catalogue_item_id = i.id, catalogue_snapshot = `+catalogueSnapshotSQL+`
FROM activity_catalogue_item i WHERE partner_assignment.id = $1 AND i.id = $2`, h.id, pl.row.item.ID); err != nil {
			return fmt.Errorf("activities: giving the hand-over its item: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE partner_assignment SET status = 'partner_scheduled', scheduled_date = $2,
  scheduled_activity_id = $3, assigning_staff_id = COALESCE(NULLIF($4, ''), assigning_staff_id), updated_at = $5 WHERE id = $1`,
		h.id, pl.day.Format(time.DateOnly), pl.row.id, pl.monitor, pl.row.now); err != nil {
		return fmt.Errorf("activities: scheduling the hand-over: %w", err)
	}
	if err := bookHandOverSlot(ctx, tx, pl); err != nil {
		return err
	}
	inputs, err := storedCostInputs(ctx, tx, pl.row.id)
	if err != nil {
		return err
	}
	// _apply_schedule_cost_snapshot: priced in the saver's name, as the work
	// has no responsible staff (_funding_owner_id).
	if err := pricer.PriceAloneForInTx(ctx, tx, pl.row.id, "", "", p.UserID, inputs); err != nil {
		if errors.Is(err, errCostMissing) {
			return refuse("The Cost Catalogue has no rate for this work yet. Ask your Country Director to set it, then schedule the work.")
		}
		return err
	}
	if err := MirrorSlots(ctx, tx, pl.row.id, s.kampala, pl.row.now); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("activities: committing the dating: %w", err)
	}
	return nil
}

// bookHandOverSlot puts the work on the Core package slot its hand-over
// names: the one held for this partner, else the year's own, else the only
// one of that number. One carrying other live work is left, and the work is
// credited after the save like any other.
func bookHandOverSlot(ctx context.Context, tx pgx.Tx, pl *datingPlan) error {
	kind, number := pl.h.slot()
	if pl.school.Type != "core" || kind == "" {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT sl.id, COALESCE(sl.status, ''), COALESCE(sl.activity_id, ''), COALESCE(sl.assigned_partner_id, '') = $4,
  COALESCE(p.fy, '') = $5 FROM core_activity_slot sl JOIN core_plan p ON p.id = sl.core_plan_id
WHERE sl.school_id = $1 AND sl.activity_type = $2 AND sl.sequence_number = $3 ORDER BY sl.id FOR UPDATE OF sl`,
		pl.school.Code, kind, number, pl.h.partner, pl.row.fy)
	if err != nil {
		return fmt.Errorf("activities: reading the hand-over's package slot: %w", err)
	}
	type candidate struct {
		id, status, activity string
		held, thisYear       bool
	}
	slots, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (candidate, error) {
		var c candidate
		return c, r.Scan(&c.id, &c.status, &c.activity, &c.held, &c.thisYear)
	})
	if err != nil {
		return fmt.Errorf("activities: reading the hand-over's package slot: %w", err)
	}
	at := slices.IndexFunc(slots, func(c candidate) bool { return c.held })
	if at < 0 {
		at = slices.IndexFunc(slots, func(c candidate) bool { return c.thisYear })
	}
	if at < 0 && len(slots) == 1 {
		at = 0
	}
	if at < 0 || (slots[at].activity != "" && coreSlotTaken(slots[at].status)) {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE core_activity_slot SET status = 'Scheduled', activity_id = $2, scheduled_for = $3,
  scheduled_month = $4, scheduled_week = $5, updated_at = $6 WHERE id = $1`, slots[at].id, pl.row.id,
		pl.day.Format(time.DateOnly), strconv.Itoa(pl.row.plannedMonth), pl.row.plannedWeek, pl.row.now); err != nil {
		return fmt.Errorf("activities: booking the hand-over's package slot: %w", err)
	}
	return nil
}

// slot is the package slot the hand-over names, kind "" for none.
func (h *datingHandOver) slot() (kind string, number int) {
	kind = strings.ToLower(strings.TrimSpace(h.support))
	if kind != coreSlotVisit && kind != coreSlotTraining {
		switch {
		case h.visitNumber != "":
			kind = coreSlotVisit
		case h.trainingNumber != "":
			kind = coreSlotTraining
		default:
			return "", 0
		}
	}
	named := h.trainingNumber
	if kind == coreSlotVisit {
		named = h.visitNumber
	}
	if number, err := strconv.Atoi(strings.TrimSpace(named)); err == nil && number != 0 {
		return kind, number
	}
	return kind, 1
}

// datingDuplicate is assert_not_duplicate_client_visit for the new day.
func datingDuplicate(ctx context.Context, q Querier, pl *datingPlan) error {
	if pl.row.purpose == rules.Gate.CompanionPurpose || !in(rules.Gate.ClientRuleTypes, pl.school.Type) {
		return nil
	}
	if !pl.row.item.CountsTowardClientVisit && !in(rules.Gate.FollowUpVisitTypes, pl.row.activityType) {
		return nil
	}
	var same bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM activity WHERE deleted_at IS NULL AND school_id = $1
  AND planned_date = $2 AND activity_type = $3 AND catalogue_item_id IS NOT DISTINCT FROM $4
  AND NOT (status = ANY($5)) AND NOT COALESCE(purpose_type = $6, false))`,
		pl.school.ID, pl.day.Format(time.DateOnly), pl.row.activityType, optString(pl.row.item.ID),
		rules.DuplicateGoneStatuses, rules.Gate.CompanionPurpose).Scan(&same); err != nil {
		return fmt.Errorf("activities: reading the school's visits that day: %w", err)
	}
	if same {
		return refuse("%s already has this visit on %s. Open that visit instead of planning a second one for the same day.",
			pl.school.Name, shortDate(pl.day))
	}
	return nil
}

// afterDating is what follows the commit: the queue's notice resolved, the
// officer told, the school's multiple-Partner review kept.
func (s *Service) afterDating(ctx context.Context, p auth.Principal, pl *datingPlan, origin Origin) {
	if err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{AccessMode: pgx.ReadWrite}, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `SELECT gateway_notifications.resolve_condition($1, $2, $3, $4)`,
			"partner_scheduled_activity", "partner_assignment", pl.h.id, s.now())
		return err
	}); err != nil {
		s.logger.Warn("activities: the partner's queue notice was not resolved", "assignment", pl.h.id, "err", err)
	}
	recipient := firstNonEmpty(pl.monitor, pl.h.assigning)
	if recipient != "" {
		var user string
		if err := s.db.QueryRow(ctx, `SELECT COALESCE((SELECT user_id FROM staff_profile WHERE id = $1), $1)`, recipient).
			Scan(&user); err == nil && user != "" {
			if err := s.sendNotice(ctx, pl.row.id, "", origin, scheduledNotice{
				title: "A partner scheduled the assigned work",
				body: fmt.Sprintf("%s at %s is booked for %d %s %d.", pl.row.name(), pl.school.Name, pl.day.Day(),
					pl.day.Month().String()[:3], pl.day.Year()),
				event: "partner_scheduled_assignment", category: "partner", contextType: "activity",
				route: "/my-plan/" + pl.row.id, label: "Open Activity", recipient: user,
			}); err != nil {
				s.logger.Warn("activities: the officer was not told of the date", "activity", pl.row.id, "err", err)
			}
		}
	}
	if err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{AccessMode: pgx.ReadWrite}, func(tx pgx.Tx) error {
		_, err := CreditSchoolActivity(ctx, tx, pl.row.id, s.kampala, s.now())
		return err
	}); err != nil {
		s.logger.Warn("activities: the Core package was not credited", "activity", pl.row.id, "err", err)
	}
	s.SyncPartnerReview(ctx, pl.school.ID)
}
