package activities

// A Partner's first date for work handed to it (partner_views.
// partner_schedule_assignment_action over activities.services.
// _partner_schedule_from_assignment): one locked hand-over turned into one
// costed Activity the partner delivers, the hand-over marked scheduled and
// paired with it, the work priced on its own in the saver's name, and the
// officer who handed it over told. Go makes it for a client-rule or Core
// school's hand-over that names its approved standard Catalogue Activity,
// under a project the SSA measures or none, a follow-up of another activity
// among them; a Core school's package work (a slot named, or work the
// package holds), a cluster's, a training's, one stamped from an SSA other
// than the school's confirmed latest, an unmeasured project's support, an
// item the assigner left open, and a plan that would link SSA
// recommendations stay the existing application's.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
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
	h        *datingHandOver
	school   school
	row      activityRow
	first    bool
	monitor  string
	day      time.Time
	itemName string
}

// DatePartnerHandOver makes the save, or refuses it in the existing words,
// or hands it on (ErrHandOn).
func (s *Service) DatePartnerHandOver(ctx context.Context, p auth.Principal, req PartnerDateRequest, onTeam OnTeam,
	origin Origin) (Answer, error) {
	pl, err := s.prepareDating(ctx, p, req, onTeam)
	if err != nil {
		return Answer{}, err
	}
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
	if h.outsideDatingSlice() {
		return nil, handOn("a cluster's, training's or follow-up's hand-over, or one with no approved item")
	}
	sc, err := schoolByIDOrCode(ctx, s.db, h.school)
	if err != nil {
		return nil, err
	}
	if sc == nil || sc.ID != h.school || !datedSchool(sc) {
		return nil, handOn("not a client-rule or Core school")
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
		return nil, handOn("a date in another form")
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
	it, err := itemByID(ctx, s.db, h.itemID)
	if err != nil {
		return nil, err
	}
	if it == nil {
		return nil, handOn("the approved item is gone")
	}
	if it.Modes, err = mappingModes(ctx, s.db, it.ID); err != nil {
		return nil, err
	}
	if !standardDatingItem(it) {
		return nil, handOn("an item that is not standard support")
	}
	if !h.outsideCorePackage(sc, it.WorkflowKind) || h.judgedOutsideSSA(it.WorkflowKind) {
		return nil, handOn("a Core school's package work, or an unmeasured project's support")
	}
	// validate_context.
	if it.RequiresCluster {
		return nil, refuse("This Catalogue Activity requires a Cluster.")
	}
	activityType := it.WorkflowKind
	if in(rules.Gate.OutreachOnlyTypes, sc.Type) {
		return nil, handOn("a school that takes no partner work")
	}
	scheduledUTC := day.UTC()
	fy := schooldirectory.OperationalFY(scheduledUTC)
	f, err := s.planDatingFocus(ctx, sc, h, activityType, it.Modes, now)
	if err != nil {
		return nil, err
	}
	focus, focusSource, need, collects := f.focus, f.source, f.need, f.collects
	followed, err := s.datingFollowUp(ctx, h, sc)
	if err != nil {
		return nil, err
	}
	if same, err := s.sourceIsTheNeed(ctx, handOverSSA(h, followed), need); err != nil || !same {
		if err != nil {
			return nil, err
		}
		return nil, handOn("a hand-over made from an SSA the work is not stamped from")
	}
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
	ev := assess(activityType, focus, focusSource, it.Modes, need, collects, today)
	// apply_catalogue_snapshot: a follow-up takes its session's
	// recommendation source with the link back, and its secondary
	// interventions.
	source, followUpOf := map[string]any{}, ""
	var secondary []string
	if followed != nil {
		source, followUpOf, secondary = followed.inheritInto(source), followed.ID, followed.Secondary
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
		now: now, day: day, fy: fy, quarter: quarterOf(scheduledUTC), activityType: activityType,
		purpose: h.purposeOfVisit, school: *sc, item: *it, version: version, goal: goal, collects: collects,
		focus: focus, reason: reason, source: source, need: need, evidence: ev,
		followUpOf: followUpOf, secondary: secondary,
	})
	row.noOutcomeField = true
	row.planningSource, row.contextType = "partner_assignment", "school"
	monitor, err := canonicalStaff(ctx, s.db, firstNonEmpty(h.monitoring, h.assigning))
	if err != nil {
		return nil, err
	}
	row.partner = &partnerColumns{partnerID: h.partner, monitor: monitor, contact: contact, dateSetBy: partnerDateAuthor,
		projectID: h.project, override: h.override}
	return &datingPlan{h: h, school: *sc, row: row, first: !ok, monitor: monitor, day: day, itemName: it.DisplayName}, nil
}

// datingFocus is the intervention the dated work answers and what it reads.
type datingFocus struct {
	focus, source string
	need          schoolNeed
	collects      bool
}

// planDatingFocus is the dating's focus: the planner's, else the one the
// school's need suggests. A focus that is not canonical is refused; a plan
// that would link the school's open SSA recommendations is handed on.
func (s *Service) planDatingFocus(ctx context.Context, sc *school, h *datingHandOver, activityType string, modes []string,
	now time.Time) (datingFocus, error) {
	f := datingFocus{collects: h.purposeOfVisit == partnerSSASupport || in(ssaCollectionTypes, activityType)}
	var err error
	if f.need, err = schoolNeedOf(ctx, pgNeed{s.db}, sc.ID, sc.ClusterID, now); err != nil {
		return f, err
	}
	f.focus = h.focus
	switch {
	case f.focus != "":
		f.source = "planner"
	case h.sourceActivity != "":
		// A follow-up's session decides its own intervention: the SSA lends
		// it none.
	default:
		if f.focus, f.source = plannedFocus("", activityType, modes, f.need, f.collects); f.focus == "" {
			f.source = ""
		}
	}
	if !canonicalFocus(f.focus) {
		return f, refuse("Choose a valid canonical SSA intervention.")
	}
	if f.focus == "" {
		return f, nil
	}
	var open bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ssa_recommendation WHERE school_id = $1 AND intervention = $2
  AND state = ANY($3))`, sc.ID, f.focus, []string{"generated", "accepted", "deferred"}).Scan(&open); err != nil {
		return f, fmt.Errorf("activities: reading the open recommendations: %w", err)
	}
	if open {
		return f, handOn("a plan that links SSA recommendations")
	}
	return f, nil
}

// outsideDatingSlice is a hand-over Go does not date: a cluster's,
// training's or follow-up's, one with no approved item, one whose item the
// assigner left open.
func (h *datingHandOver) outsideDatingSlice() bool {
	return h.cluster != "" || h.course != "" || h.itemID == "" || h.mode != "specific_activity" || h.school == ""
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

// judgedOutsideSSA is a project's hand-over no SSA intervention measures
// whose work the SSA would judge: plan_alignment's outside_ssa makes such
// support "not_applicable", which Go's assessment does not read. Work that
// collects the SSA is "collection" either way, so it is dated alike.
func (h *datingHandOver) judgedOutsideSSA(activityType string) bool {
	return h.outsideSSA && h.purposeOfVisit != partnerSSASupport && !in(ssaCollectionTypes, activityType)
}

// sourceIsTheNeed is whether the SSA a hand-over stamps (handOverSSA) is the
// record the dated work is stamped from anyway: apply_catalogue_snapshot
// stamps it, its verification state and its score for the focus, which Go's
// row stamps from the school's need (the record, "confirmed", its score).
// The same record, confirmed, stamps the same; any other is handed on. No
// SSA named is the need's.
func (s *Service) sourceIsTheNeed(ctx context.Context, ssa string, need schoolNeed) (bool, error) {
	if ssa == "" {
		return true, nil
	}
	if need.Record == nil || need.Record.ID != ssa {
		return false, nil
	}
	var state string
	if err := s.db.QueryRow(ctx, `SELECT COALESCE(verification_status, '') FROM ssa_record WHERE id = $1`, ssa).
		Scan(&state); err != nil {
		return false, fmt.Errorf("activities: reading the hand-over's SSA: %w", err)
	}
	return state == "confirmed", nil
}

// datedSchool is a school whose hand-over Go dates: a client-rule school
// or a Core school.
func datedSchool(sc *school) bool {
	return in(rules.Gate.ClientRuleTypes, sc.Type) || in(rules.Gate.CoreRuleTypes, sc.Type)
}

// outsideCorePackage is a hand-over the Core package plays no part in: any
// school's but a Core school's, and at a Core school one that names no
// package slot (support_type, visit_number, training_number) for work the
// package does not hold when a partner delivers it (package_kind_for), so
// neither the partner's half (assert_side_open) nor a slot is touched.
func (h *datingHandOver) outsideCorePackage(sc *school, activityType string) bool {
	if !in(rules.Gate.CoreRuleTypes, sc.Type) {
		return true
	}
	support := strings.ToLower(strings.TrimSpace(h.support))
	if support == "visit" || support == "training" || h.visitNumber != "" || h.trainingNumber != "" {
		return false
	}
	return packageKindFor(activityType, h.purposeOfVisit, "", "partner") == ""
}

// standardDatingItem is an approved item Go dates: standard support, no
// training, no client visit, no participants, any SSA intervention first.
func standardDatingItem(it *item) bool {
	return it.StandardSupport && !it.IsTrainingCourse && !it.CountsTowardClientVisit &&
		(it.ParticipantMode == "" || it.ParticipantMode == "none") && len(it.Modes) > 0 && it.Modes[0] == "any_ssa_intervention"
}

// DatingDrawer is what the Schedule drawer shows of a hand-over Go dates.
type DatingDrawer struct {
	PartnerID, SchoolID, SchoolName         string
	ItemID, ItemName, WorkflowKind, Profile string
	PurposeOfVisit                          string
}

// PartnerDatingDrawer reads the hand-over the Schedule drawer dates
// (partner_schedule_assignment_drawer), or refuses as the view's 404, or
// hands on (ErrHandOn) whatever the save would hand on, and a closed
// school, whose drawer is the gate's refusal. Schools narrow a team
// member's login as PartnerDateRequest's do.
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
	if h.outsideDatingSlice() {
		return nil, handOn("a cluster's, training's or follow-up's hand-over, or one with no approved item")
	}
	sc, err := schoolByIDOrCode(ctx, s.db, h.school)
	if err != nil {
		return nil, err
	}
	if sc == nil || sc.ID != h.school || !datedSchool(sc) || in(rules.Gate.OutreachOnlyTypes, sc.Type) || sc.closed() {
		return nil, handOn("not an open client-rule or Core school that takes partner work")
	}
	it, err := itemByID(ctx, s.db, h.itemID)
	if err != nil {
		return nil, err
	}
	if it == nil {
		return nil, handOn("the approved item is gone")
	}
	if it.Modes, err = mappingModes(ctx, s.db, it.ID); err != nil {
		return nil, err
	}
	if !standardDatingItem(it) || !h.outsideCorePackage(sc, it.WorkflowKind) || h.judgedOutsideSSA(it.WorkflowKind) {
		return nil, handOn("an item that is not standard support, or a Core school's package work")
	}
	// The save's own refusals (a cluster item, a focus that is not
	// canonical) come after the date: the drawer is drawn as it is.
	var refusal *Refusal
	f, err := s.planDatingFocus(ctx, sc, h, it.WorkflowKind, it.Modes, s.now())
	if err != nil && !errors.As(err, &refusal) {
		return nil, err
	}
	followed, err := s.datingFollowUp(ctx, h, sc)
	if err != nil {
		return nil, err
	}
	if same, err := s.sourceIsTheNeed(ctx, handOverSSA(h, followed), f.need); err != nil || !same {
		if err != nil {
			return nil, err
		}
		return nil, handOn("a hand-over made from an SSA the work is not stamped from")
	}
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
	if err := insertActivity(ctx, tx, pl.row); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE partner_assignment SET status = 'partner_scheduled', scheduled_date = $2,
  scheduled_activity_id = $3, assigning_staff_id = COALESCE(NULLIF($4, ''), assigning_staff_id), updated_at = $5 WHERE id = $1`,
		h.id, pl.day.Format(time.DateOnly), pl.row.id, pl.monitor, pl.row.now); err != nil {
		return fmt.Errorf("activities: scheduling the hand-over: %w", err)
	}
	inputs, err := storedCostInputs(ctx, tx, pl.row.id)
	if err != nil {
		return err
	}
	// _apply_schedule_cost_snapshot: priced in the saver's name, as the work
	// has no responsible staff (_funding_owner_id).
	if err := pricer.PriceAloneForInTx(ctx, tx, pl.row.id, "", "", p.UserID, inputs); err != nil {
		if errors.Is(err, errCostMissing) || errors.Is(err, errReferenceCard) {
			return handOn("work the catalogue cannot price alone")
		}
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("activities: committing the dating: %w", err)
	}
	return nil
}

// datingDuplicate is assert_not_duplicate_client_visit for the new day.
func datingDuplicate(ctx context.Context, q Querier, pl *datingPlan) error {
	if pl.row.purpose == rules.Gate.CompanionPurpose {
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
	s.SyncPartnerReview(ctx, pl.school.ID)
}
