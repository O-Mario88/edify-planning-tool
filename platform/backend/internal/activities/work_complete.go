package activities

// Completing any staff plan (my_plan_views.complete_activity_action over
// services.start_completion, complete and complete_in_school_training_pair),
// for the work the first completions hand on: a Core School's package visit,
// a project's work, a lead's or a coordinator's own, work returned for
// correction, a visit whose purpose is given as it is completed, and a
// session with visiting schools. One transaction holds the purpose, the
// start, the accountability, the SSA scores and the hand-in; what follows a
// commit in the services follows it here.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const (
	awaitingIAStatus = "awaiting_ia_verification"
	partnerOwned     = "Partner-owned activity — staff can only monitor."
	mayNotComplete   = "Access Denied: You are not authorized to complete this activity."
	startFirst       = "Click Complete first to unlock completion."
	dayMissing       = "Enter the date the activity was completed."
	dayAhead         = "The completion date cannot be in the future."
	idLocked         = "Salesforce ID is locked after IA confirmation. Ask IA to return the activity to make a correction."
	followUpUnnamed  = "Select the training this visit followed up. A follow-up visit is completed against the exact session it answers."
	followUpGone     = "The training you selected no longer exists."
	unknownVisitor   = "A school on the register is not in the directory, or has closed. Reload the drawer and add it again."
	pairInconsistent = "This in-school Training pair is inconsistent. Ask an administrator to repair it before completion."
	pairNotReady     = "The Training and School Visit must both be ready before completion can start."
	uploadFirst      = "Upload evidence before submitting completion."
	partnerSelfEntry = "managing_staff_for_partner"
	iaSubmittedEvent = "activity_submitted_for_verification"
	maxFinding       = 3000
	maxImprovement   = 500
	maxImprovements  = 20
	correctionAsked  = "Correction required"
)

var (
	// completableStatuses is services.COMPLETABLE_STATUSES.
	completableStatuses = []string{"completion_started", "in_progress", "evidence_uploaded", "evidence_accepted", "salesforce_id_required",
		"returned", "returned_by_pl", "returned_by_ia"}
	returnedStatuses = []string{"returned", "returned_by_pl", "returned_by_ia"}
	// ssaSupportKinds is PARTNER_SSA_SUPPORT_ACTIVITY_TYPES.
	ssaSupportKinds  = []string{"ssa_activity", "baseline_ssa_visit", "school_visit_ssa_collection", "partner_ssa_collection"}
	improvementMark  = regexp.MustCompile(`^\s*(?:[-*•]|\d+[.)])\s*`)
	completionAdmins = []string{"Admin", "ImpactAssessment"}
)

// work is a plan as its completion reads it.
type work struct {
	planned
	partner, monitor, verification, recordType, salesforceID string
	fy, followUpOf, course, focus, words, outcome            string
	salesforceKept                                           string
	collectsExpected, oneTest, reprice                       bool
	teachers, leaders                                        int
	delivered                                                *time.Time
	source, snapshot                                         map[string]any
}

// salesforceKindOf is sf_kind_for_activity: "" for work Salesforce does not
// record.
func salesforceKindOf(recordType, kind string) string {
	switch strings.ToUpper(recordType) {
	case "NONE":
		return ""
	case trainingRecordTypeKey:
		return "training"
	case "VISIT", "SSA_DATA_GATHERING":
		return "visit"
	}
	if in(rules.SalesforceTrainingKinds, kind) {
		return "training"
	}
	return "visit"
}

func (w *work) kind() string { return salesforceKindOf(w.recordType, w.activityType) }

// collects is ssa.visit_scores.collects_ssa.
func (w *work) collects() bool {
	return w.schoolID != "" && (w.collectsExpected || w.purpose == ssaSupportPurpose || in(ssaSupportKinds, w.activityType))
}

func (w *work) followsUp() bool {
	return w.schoolID != "" && (w.purpose == followUpPurpose || w.activityType == followUpActivityType)
}

func readWork(ctx context.Context, q Querier, id string) (*work, error) {
	a, err := readPlanned(ctx, q, id)
	if err != nil || a == nil {
		return nil, err
	}
	w := &work{planned: *a}
	var source, snapshot []byte
	err = q.QueryRow(ctx, `
SELECT COALESCE(a.assigned_partner_id, ''), COALESCE(a.monitored_by_staff_id, ''), COALESCE(a.ia_verification_status, ''),
       COALESCE(a.salesforce_record_type_snapshot, ''), COALESCE(a.salesforce_activity_id, ''), COALESCE(a.fy, ''),
       COALESCE(a.follow_up_of_activity_id, ''), COALESCE(a.training_course_id, ''), COALESCE(a.focus_intervention, ''),
       COALESCE(a.activity_purpose_text, ''), COALESCE(a.expected_outcome, ''), COALESCE(a.salesforce_activity_type, ''),
       a.ssa_collection_expected, a.actual_delivery_date, COALESCE(a.teachers_attended, 0), COALESCE(a.leaders_attended, 0),
       COALESCE(i.costing_profile = 'ONETEST', false) OR COALESCE(a.costing_profile_snapshot = 'ONETEST', false),
       COALESCE(a.recommendation_source, '{}'::jsonb),
       jsonb_build_object('catalogue_item_id', a.catalogue_item_id, 'catalogue_version', a.catalogue_version,
         'activity_name_snapshot', a.activity_name_snapshot, 'activity_type_snapshot', a.activity_type_snapshot,
         'delivery_method_snapshot', a.delivery_method_snapshot, 'evidence_profile_snapshot', a.evidence_profile_snapshot,
         'salesforce_record_type_snapshot', a.salesforce_record_type_snapshot, 'costing_profile_snapshot', a.costing_profile_snapshot,
         'recommendation_source', a.recommendation_source, 'focus_intervention', a.focus_intervention)
  FROM activity a LEFT JOIN activity_catalogue_item i ON i.id = a.catalogue_item_id WHERE a.id = $1`, a.id).Scan(&w.partner, &w.monitor,
		&w.verification, &w.recordType, &w.salesforceID, &w.fy, &w.followUpOf, &w.course, &w.focus, &w.words, &w.outcome, &w.salesforceKept,
		&w.collectsExpected, &w.delivered, &w.teachers, &w.leaders, &w.oneTest, &source, &snapshot)
	if err != nil {
		return nil, fmt.Errorf("activities: reading the work to complete: %w", err)
	}
	if err := errors.Join(json.Unmarshal(source, &w.source), json.Unmarshal(snapshot, &w.snapshot)); err != nil {
		return nil, fmt.Errorf("activities: reading the work's recommendation: %w", err)
	}
	return w, nil
}

// handedIn is what the drawer posted, once for the work it completes.
type handedIn struct {
	delivered                    time.Time
	teachers, leaders, others    int
	outcome, observations, notes *string
	attended                     []string
	guests, came                 []string
	visitors                     bool
	followUp                     string
	finding                      string
	improvements                 []string
	id, visitID                  string
	// uncounted hands in work whose form asks for no head count.
	uncounted bool
}

// counted is a head count as it is kept: none where the form asks for none.
func (f *handedIn) counted(n int) *int {
	if f.uncounted {
		return nil
	}
	return &n
}

// workPlan is one completion, and what it leaves to do after its commit.
type workPlan struct {
	p         auth.Principal
	origin    Origin
	now       time.Time
	form      handedIn
	payload   map[string]any
	main      *work // the training of a pair, else the work
	visit     *work // a pair's School Visit
	made      *repurposed
	accounted []disbursedAdvance
	netsuite  string
	key       *ssaKey
	next      map[string]string
	released  []string
}

// completeWork is the view for any staff plan.
func (s *Service) completeWork(ctx context.Context, p auth.Principal, req CompleteRequest, origin Origin) (CompleteAnswer, error) {
	pl, err := s.prepareWork(ctx, p, strings.TrimSpace(req.ActivityID), req.Form, origin)
	if err != nil {
		return CompleteAnswer{}, err
	}
	asked := pl.main.id
	if err := s.inWriteTx(ctx, func(tx pgx.Tx) error { return s.completeInTx(ctx, tx, pl, req.Form) }); err != nil {
		return CompleteAnswer{}, err
	}
	s.afterWork(ctx, pl)
	answer := CompleteAnswer{ActivityID: asked, Status: pl.next[pl.main.id], Message: rules.Move.SavedMessage}
	if pl.visit == nil && pl.main.oneTest {
		answer.Message = "Saved. Record the learning results for this OneTest visit from Learning Results."
	}
	return answer, nil
}

// mayComplete is _get_for_execution with can_upload_evidence.
func (s *Service) mayComplete(ctx context.Context, p auth.Principal, w *work) error {
	if w.delivery == "partner" {
		return &Refusal{Message: partnerOwned, Forbidden: true}
	}
	if err := s.MayChangePlan(ctx, p, w.id); err != nil {
		return err
	}
	if !in(completionAdmins, p.ActiveRole) && !ownsVisit(p, w.responsible) && !ownsVisit(p, w.monitor) {
		return &Refusal{Message: mayNotComplete, Forbidden: true}
	}
	return nil
}

// workOf reads the work p completes, and its School Visit when it is a pair:
// the training leads.
func (s *Service) workOf(ctx context.Context, p auth.Principal, id string) (main, visit *work, err error) {
	if main, err = readWork(ctx, s.db, id); err != nil {
		return nil, nil, err
	}
	if main == nil {
		return nil, nil, handOn("no such activity")
	}
	if err := s.mayComplete(ctx, p, main); err != nil {
		return nil, nil, err
	}
	if main.pairID == "" {
		return main, nil, nil
	}
	other, err := readWork(ctx, s.db, main.pairID)
	if err != nil {
		return nil, nil, err
	}
	if other == nil || other.schoolID != main.schoolID {
		return nil, nil, refuse(pairInconsistent)
	}
	if err := s.mayComplete(ctx, p, other); err != nil {
		return nil, nil, err
	}
	if other.activityType == inSchoolTrainingType {
		main, other = other, main
	}
	// One half a lead or a verifier returned is sent again by itself: the
	// other is already with them, or verified.
	switch {
	case main.ready() && !other.ready():
		return main, nil, nil
	case other.ready() && !main.ready():
		return other, nil, nil
	}
	return main, other, nil
}

// ready is whether the work may be handed in now.
func (w *work) ready() bool {
	return in(startableStatuses, w.status) || in(completableStatuses, w.status)
}

func (s *Service) prepareWork(ctx context.Context, p auth.Principal, id string, form url.Values, origin Origin) (*workPlan, error) {
	pl := &workPlan{p: p, origin: origin, now: s.now(), next: map[string]string{}}
	var err error
	if pl.main, pl.visit, err = s.workOf(ctx, p, id); err != nil {
		return nil, err
	}
	if pl.form, err = s.readWorkForm(form); err != nil {
		return nil, err
	}
	return pl, nil
}

// dayDone is completed_day.completion_day, or today.
func (s *Service) dayDone(raw string) (time.Time, error) {
	today := dateOnly(s.now().In(s.kampala))
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	if raw = pyStrip(raw); raw == "" {
		return today, nil
	}
	if len(raw) > len(time.DateOnly) {
		raw = raw[:len(time.DateOnly)]
	}
	day, err := time.Parse(time.DateOnly, raw)
	switch {
	case err != nil:
		return day, &Refusal{Message: dayMissing, Notice: true}
	case day.After(today):
		return day, &Refusal{Message: dayAhead, Notice: true}
	}
	return day, nil
}

func (s *Service) readWorkForm(form url.Values) (f handedIn, err error) {
	if f.delivered, err = s.dayDone(form.Get("actual_delivery_date")); err != nil {
		return f, err
	}
	for field, into := range map[string]*int{"teachers_attended": &f.teachers, "leaders_attended": &f.leaders, "other_participants": &f.others} {
		if *into, err = attendance(form, field); err != nil {
			return f, refuse("Enter a whole number for the head count.")
		}
	}
	f.outcome, f.observations, f.notes = posted(form, "actual_outcome"), posted(form, "actual_observations"), posted(form, "follow_up_note")
	f.attended = postedIDs(form[attendedSchoolsField])
	f.visitors = form.Get("visiting_register") == "1"
	f.guests = postedIDs(form["visiting_school_ids"])
	f.followUp = pyStrip(form.Get("follow_up_of_activity_id"))
	f.id, f.visitID = pyStrip(form.Get("salesforce_id")), pyStrip(form.Get("visit_salesforce_id"))
	if form.Has("training_salesforce_id") && pyStrip(form.Get("training_salesforce_id")) != "" {
		f.id, f.visitID = pyStrip(form.Get("training_salesforce_id")), f.id
	}
	f.finding = pyStrip(form.Get("feedback_finding"))
	for line := range strings.SplitSeq(form.Get("school_improvements"), "\n") {
		if line = pyStrip(improvementMark.ReplaceAllString(line, "")); line != "" {
			f.improvements = append(f.improvements, line)
		}
	}
	return f, nil
}

// aTrainingsID is _refuse_a_training_id_on_a_visit.
func aTrainingsID(w *work, form url.Values) error {
	entered, _ := normalizeSalesforceID(form.Get("salesforce_id"))
	if !strings.HasPrefix(entered, trainingSalesforcePart) || w.kind() != "visit" {
		return nil
	}
	trainings := []string{}
	for _, purpose := range []string{rules.Pair.TrainingPurpose, rules.Pair.CollectsSSAPurpose} {
		if in(purposesOffered(w), purpose) {
			trainings = append(trainings, rules.Purposes.Labels[purpose])
		}
	}
	message := entered + " is a training ID. This visit is completed with its visit ID from Salesforce: SV-… or SVE-…."
	if len(trainings) > 0 {
		message = entered + " is a training ID. If a training was delivered on this visit, choose “" + strings.Join(trainings, "” or “") +
			"” as the purpose: the training's TS- ID goes in Training ID, and the visit's SV- or SVE- ID in Visit ID."
	}
	return &Refusal{Message: message, Notice: true}
}

func (s *Service) completeInTx(ctx context.Context, tx pgx.Tx, pl *workPlan, form url.Values) error {
	purpose := pyStrip(form.Get("purpose_type"))
	if pl.visit == nil {
		if !IsPairPurpose(purpose) {
			if err := aTrainingsID(pl.main, form); err != nil {
				return err
			}
		}
		made, err := s.givePurpose(ctx, tx, pl, pl.main, purpose, pyStrip(form.Get("training_course_id")))
		if err != nil {
			return err
		}
		if pl.made = made; made != nil {
			id, reprice := pl.main.id, pl.main.reprice
			if made.training != nil {
				id = made.training.row.id
			}
			if pl.main, err = readWork(ctx, tx, id); err != nil {
				return err
			}
			pl.main.reprice = reprice
			if made.training != nil {
				if pl.visit, err = readWork(ctx, tx, pl.main.pairID); err != nil {
					return err
				}
				pl.main.reprice, pl.visit.reprice = false, reprice
			}
		}
	}
	halves := []*work{pl.main}
	if pl.visit != nil {
		halves = append(halves, pl.visit)
	}
	for _, w := range halves {
		if err := startInTx(ctx, tx, pl, w, len(halves) > 1); err != nil {
			return err
		}
	}
	if err := s.accountInCompletion(ctx, tx, pl, form); err != nil {
		return err
	}
	if err := s.keepScores(ctx, tx, pl, form); err != nil {
		return err
	}
	pl.payload = workPayload(pl, form)
	if err := s.handInWork(ctx, tx, pl, pl.main, pl.form.id); err != nil {
		return err
	}
	if pl.visit != nil {
		alone := pl.form
		alone.teachers, alone.leaders, alone.others, alone.attended, alone.visitors, alone.followUp = 0, 0, 0, nil, false, ""
		whole := pl.form
		pl.form = alone
		err := s.handInWork(ctx, tx, pl, pl.visit, whole.visitID)
		pl.form = whole
		if err != nil {
			return err
		}
	}
	action := completeAuditAction
	if pl.visit != nil {
		action = pairAuditAction
	}
	return s.auditInTx(ctx, tx, pl.p, action, pl.main.id, "", pl.payload, pl.origin)
}

func startInTx(ctx context.Context, tx pgx.Tx, pl *workPlan, w *work, pair bool) error {
	switch {
	case in(startableStatuses, w.status):
		var started bool
		if err := tx.QueryRow(ctx, `SELECT gateway_completion.start_work($1, $2)`, w.id, pl.now).Scan(&started); err != nil {
			return fmt.Errorf("activities: starting the work: %w", err)
		}
		if !started {
			return refuse(startFirst)
		}
	case !in(completableStatuses, w.status) && pair:
		return refuse(pairNotReady)
	case in(completionIn, w.status):
		return refuse(sentAlready)
	case !in(completableStatuses, w.status):
		return refuse(startFirst)
	}
	return nil
}

// accountInCompletion is _submit_accountability: the expense's NetSuite ID
// entered with the completion, for the disbursed advance on the work's first
// cost line.
func (s *Service) accountInCompletion(ctx context.Context, tx pgx.Tx, pl *workPlan, form url.Values) error {
	pl.netsuite = pyStrip(form.Get("netsuite_id"))
	if pl.netsuite == "" {
		return nil
	}
	advance, err := advanceToAccount(ctx, tx, pl.main.id)
	if err != nil || advance == nil {
		return err
	}
	spent, returned, err := accountabilityAmounts(form.Get("amount_spent"), form.Get("amount_returned"), advance.share)
	if err != nil {
		return err
	}
	advance.accounted = [2]int64{spent, returned}
	pl.accounted = []disbursedAdvance{*advance}
	return accountInTx(ctx, tx, pl.p, pl.accounted, pl.netsuite, pyStrip(form.Get("variance_note")), pl.now)
}

// advanceToAccount is the advance the Complete drawer asks to account for:
// the newest on the work's first cost line, disbursed and not accounted.
func advanceToAccount(ctx context.Context, q Querier, id string) (*disbursedAdvance, error) {
	var a disbursedAdvance
	var status, netsuite string
	err := q.QueryRow(ctx, `SELECT r.id, COALESCE(r.responsible_user_id, ''), COALESCE(NULLIF(r.disbursed_amount, 0), NULLIF(r.amount, 0), 0)::bigint,
  r.status, COALESCE(r.accountability_netsuite_id, '') FROM advance_request r
 WHERE r.budget_line_id = (SELECT c.id FROM activity_schedule_cost_line c WHERE c.activity_id = $1 ORDER BY c.id LIMIT 1)
 ORDER BY r.created_at DESC LIMIT 1`, id).Scan(&a.id, &a.owner, &a.share, &status, &netsuite)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (status != "disbursed" || netsuite != "")) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("activities: reading the work's advance: %w", err)
	}
	return &a, nil
}

// keepScores is _record_completion_ssa: the eight scores, or why none were
// taken, kept on the visit that collects them.
func (s *Service) keepScores(ctx context.Context, tx pgx.Tx, pl *workPlan, form url.Values) error {
	w := pl.main
	if pl.visit != nil {
		w = pl.visit
	}
	if pl.visit == nil && !w.collects() {
		return nil
	}
	entered := slices.ContainsFunc(ssaScoreFields, func(field string) bool { return pyStrip(form.Get(field)) != "" })
	if form.Get("ssa_collected") == "yes" && entered {
		scores, refusal, err := completionScoresOf(form)
		if err != nil || refusal != "" {
			if refusal == "" {
				refusal = "Each score is a number from 0 to 10."
			}
			return &Refusal{Message: refusal, Notice: true}
		}
		visit := &completedVisit{id: w.id, schoolID: w.schoolID}
		if pl.key, err = s.prepareSSAKey(ctx, visit, scores, pl.form.delivered, pl.now); err != nil {
			return asNotice(err)
		}
		if err := s.keySSAInTx(ctx, tx, pl.p, visit, pl.key, pl.now); err != nil {
			return asNotice(err)
		}
		if err := s.appendSSARowFor(ctx, tx, &completionPlan{p: pl.p, origin: pl.origin, ssaKey: pl.key}, visit); err != nil {
			return err
		}
	}
	if !w.collects() {
		return nil
	}
	reason := ""
	if pl.key == nil {
		reason = pyStrip(form.Get("ssa_not_collected_reason"))
	}
	if _, err := tx.Exec(ctx, `SELECT gateway_completion.note_no_ssa($1, NULLIF($2, ''), $3)`, w.id, reason, pl.now); err != nil {
		return fmt.Errorf("activities: keeping why no SSA was taken: %w", err)
	}
	return nil
}

// workPayload is _completion_payload with the view's paired visit.
func workPayload(pl *workPlan, form url.Values) map[string]any {
	f := &pl.form
	payload := map[string]any{
		"ssaCollected": pl.key != nil, "actualDeliveryDate": f.delivered.Format(time.DateOnly), "salesforceId": f.id,
		"trainingSalesforceId": f.id, "visitSalesforceId": f.visitID, "teachersAttended": f.teachers, "leadersAttended": f.leaders,
		"otherParticipants": f.others, "attendedSchoolIds": anyStrings(form[attendedSchoolsField]), "visitingSchoolIds": nil,
		"followUpOfActivityId": f.followUp, "paired_school_visit_id": nil,
	}
	if f.visitors {
		payload["visitingSchoolIds"] = anyStrings(form["visiting_school_ids"])
	}
	if pl.visit != nil {
		payload["paired_school_visit_id"] = pl.visit.id
	}
	for key, value := range map[string]*string{"actualOutcome": f.outcome, "actualObservations": f.observations, "followUpNote": f.notes} {
		if value != nil {
			payload[key] = *value
		}
	}
	if form.Has("feedback_finding") || form.Has("school_improvements") {
		payload["feedbackFinding"] = f.finding
		payload["schoolImprovements"] = anyStrings(strings.Split(form.Get("school_improvements"), "\n"))
	}
	return payload
}

// handInWork is services.complete for one activity, in its transaction.
func (s *Service) handInWork(ctx context.Context, tx pgx.Tx, pl *workPlan, w *work, rawID string) error {
	f := &pl.form
	if w.awaitsTraining() {
		return refuse(trainingNotOnVisit)
	}
	if w.delivery == "partner" {
		if err := partnerForm(ctx, tx, w); err != nil {
			return err
		}
	}
	feedback := strings.HasSuffix(w.activityType, "_visit") || w.activityType == plainSchoolVisit || w.kind() == "visit"
	feedback = feedback && (f.finding != "" || len(f.improvements) > 0)
	if feedback {
		switch {
		case utf8.RuneCountInString(f.finding) > maxFinding:
			return refuse("The school visit finding must be 3,000 characters or fewer.")
		case slices.ContainsFunc(f.improvements, func(x string) bool { return utf8.RuneCountInString(x) > maxImprovement }):
			return refuse("Each school improvement must be 500 characters or fewer.")
		case len(f.improvements) > maxImprovements:
			return refuse("List no more than 20 school improvements.")
		}
	}
	followed, err := followedUp(ctx, tx, w, f.followUp)
	if err != nil {
		return err
	}
	if w.verification == confirmedVerification {
		return &Refusal{Message: idLocked, Forbidden: true}
	}
	kind := w.kind()
	if kind == "training" && f.teachers <= 0 && f.leaders <= 0 {
		return refuse(trainingAttendanceAsked)
	}
	source := staffSelfEntry
	if w.delivery == "partner" {
		source = partnerSelfEntry
	}
	if kind != "" && (rawID != "" || w.delivery != "partner") {
		if err := s.reserveID(ctx, tx, pl, w.id, rawID, kind, source); err != nil {
			return err
		}
	}
	guests, err := visitingSchools(ctx, tx, w, f)
	if err != nil {
		return err
	}
	next, err := nextReviewer(ctx, tx, pl.p, w)
	if err != nil {
		return err
	}
	pl.next[w.id] = next
	var answer string
	var released []string
	var came []string
	if guests != nil {
		for _, id := range guests {
			if in(f.attended, id) {
				came = append(came, id)
			}
		}
	}
	if err := tx.QueryRow(ctx, `SELECT answer, released FROM gateway_completion.hand_in_work($1, $2, $3, $4, $5, COALESCE($6::varchar[], '{}'),
  $7, COALESCE($8::varchar[], '{}'), $9, $10, $11, NULLIF($12, ''), $13, $14, $15, $16)`, w.id, f.delivered, f.counted(f.teachers), f.counted(f.leaders), f.counted(f.others),
		f.attended, guests, came, f.outcome, f.observations, f.notes, followed, next, pl.p.UserID, pl.now, cuid.New()).Scan(&answer, &released); err != nil {
		return fmt.Errorf("activities: handing the work in: %w", err)
	}
	if answer != "" {
		return refuse(startFirst)
	}
	if len(released) > 0 {
		if err := s.auditInTx(ctx, tx, pl.p, absentReleasedAction, w.id, absentReleasedReason, map[string]any{"schoolIds": anyStrings(released)}, pl.origin); err != nil {
			return err
		}
	}
	if feedback {
		improvements, err := json.Marshal(append([]string{}, f.improvements...))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT gateway_completion.keep_feedback($1, $2, $3::jsonb, $4, $5, $6)`, w.id, f.finding, improvements,
			pl.p.UserID, pl.now, cuid.New()); err != nil {
			return fmt.Errorf("activities: keeping the school's feedback: %w", err)
		}
	}
	if w.clusterID != "" {
		if err := s.settleRegister(ctx, tx, pl, w, released); err != nil {
			return err
		}
	}
	return MirrorSlots(ctx, tx, w.id, s.kampala, pl.now)
}

// followedUp is _bind_followed_up_training: the session a follow-up visit
// answers, "" for any other work.
func followedUp(ctx context.Context, q Querier, w *work, posted string) (string, error) {
	if !w.followsUp() {
		return "", nil
	}
	if posted == "" {
		posted = w.followUpOf
	}
	if posted == "" {
		return "", refuse(followUpUnnamed)
	}
	session, err := readFollowedSession(ctx, q, posted, w.schoolID)
	if err != nil {
		return "", err
	}
	if session == nil {
		return "", refuse(followUpGone)
	}
	if problem := session.problem(w.schoolID, w.fy); problem != "" {
		return "", refuse("%s", problem)
	}
	return posted, nil
}

// reserveID is reserve_salesforce_id with its audit row.
func (s *Service) reserveID(ctx context.Context, tx pgx.Tx, pl *workPlan, id, raw, kind, source string) error {
	normalized, err := EntrySalesforceID(raw, kind)
	if err != nil {
		return err
	}
	var answer string
	if err := tx.QueryRow(ctx, `SELECT gateway_completion.reserve_id($1, $2, $3, $4, $5, $6, $7, $8)`, id, raw, normalized, kind, source,
		pl.p.UserID, pl.now, cuid.New()).Scan(&answer); err != nil {
		return handInAnswer(ctx, tx, err, "", "the work")
	}
	if holder, held := strings.CutPrefix(answer, "held:"); held {
		message, err := takenBy(ctx, tx, holder)
		if err != nil {
			return err
		}
		return refuse("%s", message)
	}
	released, _ := strings.CutPrefix(answer, "released:")
	return s.auditInTx(ctx, tx, pl.p, salesforceAuditAction, id, "", map[string]any{"normalized_value": normalized, "entry_source": source,
		"released_from_activity_id": optString(released)}, pl.origin)
}

// visitingSchools is _visiting_school_attendance: the register's schools
// from outside the cluster, nil when the form drew no such list.
func visitingSchools(ctx context.Context, q Querier, w *work, f *handedIn) ([]string, error) {
	if !f.visitors || w.clusterID == "" {
		return nil, nil
	}
	guests := []string{}
	for _, id := range f.guests {
		var cluster *string
		err := q.QueryRow(ctx, `SELECT cluster_id FROM school WHERE id = $1 AND deleted_at IS NULL AND operational_status = ANY ($2)`, id,
			rules.OperatingStatuses).Scan(&cluster)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, refuse(unknownVisitor)
		}
		if err != nil {
			return nil, fmt.Errorf("activities: reading the visiting schools: %w", err)
		}
		if text(cluster) != w.clusterID {
			guests = append(guests, id)
		}
	}
	return guests, nil
}

// nextReviewer is routes_to_lead.
func nextReviewer(ctx context.Context, q Querier, p auth.Principal, w *work) (string, error) {
	if w.delivery == "partner" {
		return awaitingIAStatus, nil
	}
	if p.ActiveRole == officerRole {
		return handedInStatus, nil
	}
	owner := w.responsible
	if owner == "" {
		owner = w.monitor
	}
	var lead bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM staff_profile sp LEFT JOIN "user" u ON u.id = sp.user_id
 WHERE sp.deleted_at IS NULL AND (sp.id = $1 OR sp.user_id = $1) AND (u.roles && ARRAY[$2, $3]::varchar[] OR EXISTS (
   SELECT 1 FROM staff_supervisor_assignment l JOIN staff_profile sv ON sv.id = l.supervisor_id JOIN "user" su ON su.id = sv.user_id
    WHERE l.supervisee_id = sp.id AND sv.deleted_at IS NULL AND su.roles @> ARRAY[$3]::varchar[])))`, owner, officerRole, programmeLeadRole).Scan(&lead)
	if err != nil {
		return "", fmt.Errorf("activities: reading who reviews the work: %w", err)
	}
	if lead {
		return handedInStatus, nil
	}
	return awaitingIAStatus, nil
}

// settleRegister gives back the package slots of Core schools that did not
// come and credits the ones that did (credit_cluster_session).
func (s *Service) settleRegister(ctx context.Context, tx pgx.Tx, pl *workPlan, w *work, released []string) error {
	for _, id := range released {
		var code string
		if err := tx.QueryRow(ctx, `SELECT school_id FROM school WHERE id = $1`, id).Scan(&code); err != nil {
			return fmt.Errorf("activities: reading a school that did not come: %w", err)
		}
		if err := s.giveBackSlots(ctx, tx, w.id, code, pl.now); err != nil {
			return err
		}
	}
	rows, err := tx.Query(ctx, `SELECT x.school_id FROM cluster_activity_attendance x JOIN school s ON s.id = x.school_id
 WHERE x.activity_id = $1 AND x.invited AND (x.attended OR NOT EXISTS (
   SELECT 1 FROM cluster_activity_attendance y WHERE y.activity_id = $1 AND y.attended)) AND NOT EXISTS (SELECT 1 FROM core_activity_slot c
   WHERE c.activity_id = $1 AND c.school_id = s.school_id AND c.activity_type = 'training')`, w.id)
	if err != nil {
		return fmt.Errorf("activities: reading the session's package slots: %w", err)
	}
	owed, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("activities: reading the session's package slots: %w", err)
	}
	gp := &groupPlan{invited: owed, cluster: cluster{ID: w.clusterID}, plan: &plan{p: pl.p, now: pl.now}}
	row := &gp.plan.row
	gp.plan.item.ID = w.itemID
	row.id, row.activityType, row.trainingCourseID, row.fy = w.id, w.activityType, w.course, w.fy
	row.responsible, row.scheduled, row.plannedDate = w.responsible, w.scheduled, w.plannedDate
	row.plannedMonth, row.plannedWeek = int(w.plannedDate.Month()), min(5, (w.plannedDate.Day()-1)/7+1)
	credits, err := s.sessionCredits(ctx, tx, gp)
	if err != nil {
		return err
	}
	return s.creditSession(ctx, tx, gp, credits)
}

// auditInTx is one of the services' audit rows about a plan, inside the save.
func (s *Service) auditInTx(ctx context.Context, tx pgx.Tx, p auth.Principal, action, id, reason string, payload map[string]any, origin Origin) error {
	cover, err := coverageStamp(ctx, tx, p.UserID, s.now())
	if err != nil {
		return err
	}
	if _, err := audit.Append(ctx, tx, audit.Entry{Action: action, SubjectKind: audit.Text("Activity"), SubjectID: audit.Text(id),
		ActorID: audit.Text(p.UserID), ActorRole: &p.ActiveRole, Success: true, Reason: audit.Text(reason), Payload: withStamps(payload, cover),
		IPAddress: nilIfEmpty(origin.IP), UserAgent: nilIfEmpty(origin.UserAgent), CorrelationID: nilIfEmpty(origin.CorrelationID)}, s.now()); err != nil {
		return fmt.Errorf("activities: writing %s: %w", action, err)
	}
	return nil
}

// afterWork is what follows the completion's commit: the money of a visit
// whose purpose moved, the day it was done, the reviewers, and the ledger.
func (s *Service) afterWork(ctx context.Context, pl *workPlan) {
	warn := func(what, id string, err error) {
		if err != nil {
			s.logger.Warn("activities: "+what, "activity", id, "err", err)
		}
	}
	if pl.made != nil && pl.made.training != nil {
		warn("the scheduled audit row was not written", pl.main.id, s.auditScheduled(ctx, pl.made.training))
	}
	halves := []*work{pl.main}
	if pl.visit != nil {
		halves = append(halves, pl.visit)
	}
	if len(pl.accounted) > 0 {
		a := pl.accounted[0]
		warn("the advance's audit row was not written", pl.main.id, s.auditAccountability(ctx, pl.p, "advance_request.submit_accountability",
			"AdvanceRequest", a.id, map[string]any{"accounted": a.accounted[0], "returned": a.accounted[1], "netsuite_id": pl.netsuite}, pl.origin))
		warn("the accountability's lead was not told", pl.main.id, s.tellAccountabilityLead(ctx, pl.p, a, pl.netsuite, pl.origin))
	}
	for _, w := range halves {
		s.afterHandIn(ctx, pl.p, pl.origin, w, pl.form.delivered, pl.next[w.id])
	}
	if pl.key != nil {
		warn("the SSA's ledger was not marked", pl.main.id, s.markOwnerYears(ctx, pl.p.UserID, pl.key.day))
	}
}

// afterHandIn is _handed_in for work just handed in, with the notices, the
// ledger's mark and the package credit its save makes.
func (s *Service) afterHandIn(ctx context.Context, p auth.Principal, origin Origin, w *work, delivered time.Time, next string) {
	s.afterHandInBy(ctx, p, origin, w, delivered, next, nil)
}

// afterHandInBy is afterHandIn for work approve approves as it lands: whoever
// would have reviewed it is told only when that fails.
func (s *Service) afterHandInBy(ctx context.Context, p auth.Principal, origin Origin, w *work, delivered time.Time, next string,
	approve func(context.Context) error) {
	warn := func(what string, err error) {
		if err != nil {
			s.logger.Warn("activities: "+what, "activity", w.id, "err", err)
		}
	}
	days := []time.Time{w.plannedDate}
	done, err := s.dayMove(ctx, p, origin, w, delivered)
	warn("the day the work was done was not judged", err)
	if done != nil {
		if done.move == nil {
			warn("the kept day's audit row was not written", s.auditDoneDay(ctx, p.UserID, p.ActiveRole, w.id, origin, done.planned, delivered, done.kept))
		} else {
			s.moveToDoneDay(ctx, done)
			days = append(days, done.move.newDay)
		}
	}
	approved := false
	if approve != nil {
		err := approve(ctx)
		warn("the uploaded completion was not approved", err)
		approved = err == nil
	}
	if approved {
		warn("the overdue reminder was not closed", s.settlePlanNotices(ctx, w.id))
	} else if leadsOwn(p) && ownsVisit(p, w.responsible) && next == handedInStatus && s.leadApproval != nil {
		warn("the lead's own completion was not approved", s.leadApproval.ApproveLeadsOwn(ctx, w.id, p.UserID))
		warn("the overdue reminder was not closed", s.settlePlanNotices(ctx, w.id))
	} else if next == handedInStatus {
		if follower, ok := s.pricing.(CompletionFollower); ok {
			warn("the hand-in's notices were not sent", follower.HandedIn(ctx, w.id, p.UserID, p.ActiveRole))
		}
	} else {
		warn("Impact Assessment was not told", s.tellVerifiers(ctx, p, w))
		warn("the overdue reminder was not closed", s.settlePlanNotices(ctx, w.id))
	}
	if in(rules.LedgerCreditedTypes, w.activityType) {
		warn("the target ledger was not marked", s.markOwnerYears(ctx, w.responsible, days...))
	}
	if w.schoolID != "" {
		warn("the Core package was not credited", s.inWriteTx(ctx, func(tx pgx.Tx) error {
			_, err := CreditSchoolActivity(ctx, tx, w.id, s.kampala, s.now())
			return err
		}))
	}
	switch {
	case done != nil && done.move != nil && done.row != 0:
		s.settleDoneDay(ctx, done)
	case w.reprice || done != nil && done.move != nil:
		s.RepriceSession(ctx, w.id)
	}
}

// dayMove is move_to_completed_day's decision for any staff plan: nil on its
// own day, else the move, or why the work stays.
func (s *Service) dayMove(ctx context.Context, p auth.Principal, origin Origin, w *work, delivered time.Time) (*doneDay, error) {
	if w.plannedDate.IsZero() || delivered.IsZero() || sameDay(delivered, w.plannedDate) || w.delivery == "partner" {
		return nil, nil
	}
	now, err := readPlanned(ctx, s.db, w.id)
	if err != nil || now == nil {
		return nil, err
	}
	done := &doneDay{planned: w.plannedDate}
	if err := s.db.QueryRow(ctx, `SELECT COALESCE(last_reason, '') FROM activity WHERE id = $1`, w.id).Scan(&done.lastReason); err != nil {
		return nil, fmt.Errorf("activities: reading the work's last reason: %w", err)
	}
	if schooldirectory.FYOfDay(delivered) != w.fy {
		done.kept = otherFinancialYear
		return done, nil
	}
	mover, ok := s.pricing.(MovePricing)
	if !ok {
		return nil, fmt.Errorf("activities: the pricing cannot check a move")
	}
	ownerUID, err := fundingOwner(ctx, s.db, w.responsible, p.UserID)
	if err != nil {
		return nil, err
	}
	reason, posted := completedOnReason(delivered), delivered.Format(time.DateOnly)
	verdict, err := mover.MoveCheck(ctx, w.id, posted, reason)
	if err != nil {
		return nil, err
	}
	if verdict.LeftFrozen && verdict.Refusal == "" {
		verdict.Refusal = weekAlreadySent
	}
	if verdict.Refusal != "" {
		done.kept = verdict.Refusal
		return done, nil
	}
	weeks, months, err := lineBuckets(ctx, s.db, w.id)
	if err != nil {
		return nil, err
	}
	var it *item
	if w.itemID != "" {
		if it, err = itemByID(ctx, s.db, w.itemID); err != nil {
			return nil, err
		}
	}
	home, err := staffHomeOf(ctx, s.db, w.responsible)
	if err != nil {
		return nil, err
	}
	mv := now.moved
	mv.nameSnapshot = now.name
	done.end = now.end
	done.move = &movePlan{p: p, a: mv, school: now.school, item: it, home: home, ownerUID: ownerUID, reason: reason, posted: posted,
		scheduled: onDoneDay(now.scheduled, delivered, s.kampala), newDay: delivered, fy: w.fy, quarter: quarterOf(delivered),
		month: int(delivered.Month()), week: min(5, (delivered.Day()-1)/7+1), weeks: weeks, months: months, verdict: verdict, origin: origin,
		now: s.now(), session: w.schoolID == "" && w.clusterID != "", clusterName: now.school.Name, unnoted: true}
	return done, nil
}

// tellVerifiers is _notify_ia_submitted: Impact Assessment in the owner's
// country, or the Country Director for an Impact Assessment officer's work.
func (s *Service) tellVerifiers(ctx context.Context, p auth.Principal, w *work) error {
	var country, owner string
	var officer bool
	err := s.db.QueryRow(ctx, `SELECT COALESCE(sp.country, ''), COALESCE(sp.user_id, ''), COALESCE(u.roles @> ARRAY['ImpactAssessment']::varchar[], false)
  FROM staff_profile sp LEFT JOIN "user" u ON u.id = sp.user_id WHERE sp.id = $1 OR sp.user_id = $1 ORDER BY (sp.id = $1) DESC LIMIT 1`,
		w.responsible).Scan(&country, &owner, &officer)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("activities: reading the work's owner: %w", err)
	}
	role := "ImpactAssessment"
	if officer {
		role, owner = "CountryDirector", ""
	}
	rows, err := s.db.Query(ctx, `SELECT u.id, COALESCE(u.active_role, '') FROM "user" u WHERE u.roles @> ARRAY[$1]::varchar[] AND u.is_active
  AND u.deleted_at IS NULL AND u.id <> $2 AND ($3 = '' OR EXISTS (SELECT 1 FROM staff_profile sp WHERE sp.user_id = u.id AND sp.country = $3))
  ORDER BY u.created_at DESC`, role, owner, country)
	if err != nil {
		return fmt.Errorf("activities: reading the verifiers: %w", err)
	}
	context, route, label := "activity", "/ia/verification/"+w.id+"/", "Verify Activity"
	if w.delivery == "partner" {
		context = "partner_activity"
	}
	people, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x noticeRecipient, err error) {
		var working string
		err = r.Scan(&x.id, &working)
		x.route, x.label = route, label
		if working == "ImpactAssessment" && w.delivery == "partner" {
			x.route, x.label = "/ia/partner-evidence/"+w.id+"/", "Review Partner Evidence"
		}
		return x, err
	})
	if err != nil || len(people) == 0 {
		return err
	}
	where := w.planned.school.Name
	if where == "" {
		where = "field work"
	}
	return workflowNotices{db: s.db, push: s.noticePush, live: s.live, logger: s.logger}.sendTo(ctx, s.now(), w.id, p.UserID, Origin{}, scheduledNotice{
		title: "Work submitted for verification", body: fmt.Sprintf("%s: %s is waiting for you.", where, myplan.TypeLabel(w.activityType)),
		event: iaSubmittedEvent, category: "verification", contextType: context,
	}, people)
}

// completeFactsOfWork is the drawer of any staff plan. The existing drawer
// starts the work as it opens; this one writes nothing, and the completion
// starts it.
func (s *Service) completeFactsOfWork(ctx context.Context, p auth.Principal, id string) (CompleteFacts, error) {
	w, visit, err := s.workOf(ctx, p, id)
	if err != nil {
		return CompleteFacts{}, err
	}
	for _, half := range []*work{w, visit} {
		if half != nil && !half.ready() {
			return CompleteFacts{}, refuse(startFirst)
		}
	}
	var f CompleteFacts
	if w.clusterID != "" {
		if f, err = s.registerFacts(ctx, w.id, w.clusterID); err != nil {
			return f, err
		}
		if f.Visitors, err = s.visitorsOf(ctx, w); err != nil {
			return f, err
		}
	} else {
		var teachers, leaders *int
		if f, teachers, leaders, _, err = s.workFacts(ctx, w.id); err != nil {
			return f, err
		}
		f.Teachers, f.Leaders = countValue(teachers), countValue(leaders)
	}
	f.Attendance = in(attendanceKinds, w.activityType)
	f.Cluster = f.Attendance && w.clusterID != ""
	f.SalesforceKind, f.NoSalesforce, f.SalesforceID = w.kind(), w.kind() == "", w.salesforceID
	f.SchoolID, f.Planned, f.FY = w.schoolID, w.plannedDate, w.fy
	f.FollowsUp, f.FollowUpOf = w.followsUp(), w.followUpOf
	if in(returnedStatuses, w.status) {
		if err := s.db.QueryRow(ctx, `SELECT TRIM(COALESCE(pl_review_note, '')) FROM activity WHERE id = $1`, w.id).Scan(&f.ReturnNote); err != nil {
			return f, fmt.Errorf("activities: reading why the work came back: %w", err)
		}
		if f.ReturnNote == "" {
			f.ReturnNote = correctionAsked
		}
		if f.ReturnedBy = "Impact Assessment"; w.status == "returned_by_pl" {
			f.ReturnedBy = "Programme Lead"
		}
	}
	advance, err := advanceToAccount(ctx, s.db, w.id)
	if err != nil {
		return f, err
	}
	if advance != nil {
		f.Accountable, f.Disbursed = true, advance.share
	}
	if visit != nil {
		f.Pair, f.Name, f.PairCollects, f.VisitSalesforceID = true, w.name, visit.collects(), visit.salesforceID
		return f, nil
	}
	if f.SSA = len(purposesOffered(w)) > 0; f.SSA {
		f.CurrentPurpose = purposeNow(w.activityType, w.purpose)
	} else {
		f.SSAOnly = w.collects()
	}
	return f, nil
}

// attendanceKinds is ATTENDANCE_ACTIVITY_TYPES.
var attendanceKinds = []string{"training", "in_school_training", "school_improvement_training", "cluster_training",
	"cluster_training_ssa_collection", "cluster_meeting", "cluster_meeting_ssa_review", "core_training"}

// visitorsOf is the register's schools from outside the cluster.
func (s *Service) visitorsOf(ctx context.Context, w *work) ([]RegisterSchool, error) {
	rows, err := s.db.Query(ctx, `SELECT s.id, s.name, COALESCE(s.school_id, ''), x.attended
  FROM cluster_activity_attendance x JOIN school s ON s.id = x.school_id
 WHERE x.activity_id = $1 AND x.is_guest AND NOT (s.cluster_id IS NOT DISTINCT FROM $2 AND s.deleted_at IS NULL
   AND s.operational_status = ANY ($3)) ORDER BY LOWER(s.name)`, w.id, w.clusterID, rules.OperatingStatuses)
	if err != nil {
		return nil, fmt.Errorf("activities: reading the visiting schools: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[RegisterSchool])
}
