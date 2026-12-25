package activities

// The purpose a visit is given as it is completed
// (apps.activities.completion_purpose → purpose_change.change_purpose, and
// planning.services.pair_training_with_visit for an In-school Training).

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

const (
	retiredCoaching    = "in_school_coaching"
	trainingNotChosen  = "Select the training delivered on this visit."
	purposeNotOffered  = "Choose one of the purposes offered for this visit."
	trainingNotOnVisit = "This visit is an In-school Training + SSA Collection. Open Complete, choose the training delivered from the list, " +
		"and enter the training's ID and the visit's ID. If only the SSA was collected, choose SSA Support as the purpose instead."
)

// corePackagePurposes are a Core package visit's own two purposes.
var corePackagePurposes = []string{followUpPurpose, ssaSupportPurpose}

// purposeNow is completion_purpose.current_purpose.
func purposeNow(kind, purpose string) string {
	if purpose != "" {
		return purpose
	}
	if kind == coreVisitKind {
		return ssaSupportPurpose
	}
	for held, workflow := range rules.Purposes.ActivityTypes {
		if workflow == kind && !IsPairPurpose(held) {
			return held
		}
	}
	return ""
}

// purposesOffered is completion_purpose_options: the completion purposes a
// visit to one school may be given, a purpose it holds outside them first.
func purposesOffered(w *work) []string {
	if w.schoolID == "" || w.clusterID != "" || w.delivery == "partner" || w.pairID != "" {
		return nil
	}
	if w.activityType == coreVisitKind {
		if w.purpose != "" && !in(corePackagePurposes, w.purpose) {
			return nil
		}
	} else if !slices.ContainsFunc(rules.Purposes.Staff, func(p string) bool {
		return !IsPairPurpose(p) && p != retiredCoaching && rules.Purposes.ActivityTypes[p] == w.activityType
	}) {
		return nil
	}
	offered := []string{}
	if held := purposeNow(w.activityType, w.purpose); held != "" && !in(completionPurposes, held) && in(rules.Purposes.Staff, held) {
		offered = append(offered, held)
	}
	return append(offered, completionPurposes...)
}

// awaitsTraining is ssa_collection_to_training.awaits_training.
func (w *work) awaitsTraining() bool {
	return IsPairPurpose(w.purpose) && w.activityType != inSchoolTrainingType && w.pairID == ""
}

// repurposed is what a visit's new purpose left to do once it commits.
type repurposed struct {
	training *plan
}

// givePurpose is apply_completion_purpose, in the completion's transaction:
// the visit takes the purpose, and for an In-school Training the training
// delivered is made beside it. It answers nil when nothing changed.
func (s *Service) givePurpose(ctx context.Context, tx pgx.Tx, pl *workPlan, w *work, purpose, courseID string) (*repurposed, error) {
	if purpose == "" {
		return nil, nil
	}
	pairs := IsPairPurpose(purpose)
	if purpose == purposeNow(w.activityType, w.purpose) && !(pairs && w.awaitsTraining()) {
		return nil, nil
	}
	if pairs && courseID == "" {
		return nil, asNotice(refuse(trainingNotChosen))
	}
	if !in(purposesOffered(w), purpose) {
		return nil, asNotice(refuse(purposeNotOffered))
	}
	label := rules.Purposes.Labels[purpose]
	reason := "Completed as " + label
	var out *repurposed
	var err error
	if pairs {
		out, err = s.pairWithTraining(ctx, tx, pl, w, purpose, courseID, reason)
	} else {
		out, err = &repurposed{}, s.changePurpose(ctx, tx, pl, w, purpose, label, reason)
	}
	return out, asNotice(err)
}

// columnsOf are the visit's columns its catalogue entry decides
// (apply_catalogue_snapshot).
func columnsOf(ctx context.Context, tx pgx.Tx, w *work, it *item, focus string) (map[string]any, error) {
	version, ok, err := latestVersion(ctx, tx, it.ID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("activities: the catalogue entry %s has no version", it.ID)
	}
	return map[string]any{
		"catalogue_item_id": it.ID, "catalogue_version": version, "activity_name_snapshot": it.DisplayName,
		"activity_type_snapshot": it.ActivityType, "delivery_method_snapshot": it.DeliveryMethod, "evidence_profile_snapshot": it.EvidenceProfile,
		"salesforce_record_type_snapshot": it.SalesforceRecordType, "costing_profile_snapshot": it.CostingProfile,
		"recommendation_source": w.source, "focus_intervention": optString(focus),
	}, nil
}

func repurpose(ctx context.Context, tx pgx.Tx, pl *workPlan, id string, columns map[string]any) error {
	encoded, err := json.Marshal(columns)
	if err != nil {
		return fmt.Errorf("activities: encoding the visit's purpose: %w", err)
	}
	var changed bool
	if err := tx.QueryRow(ctx, `SELECT gateway_completion.repurpose_visit($1, $2::jsonb, $3)`, id, encoded, pl.now).Scan(&changed); err != nil {
		return fmt.Errorf("activities: giving the visit its purpose: %w", err)
	}
	if !changed {
		return refuse(purposeNotOffered)
	}
	return nil
}

func (w *work) purposeBefore() map[string]any {
	return map[string]any{"purposeType": optString(w.purpose), "purpose": optString(rules.Purposes.Labels[w.purpose]),
		"activityType": w.activityType, "catalogueItemId": optString(w.itemID), "ssaCollectionExpected": w.collectsExpected,
		"followUpOfActivityId": optString(w.followUpOf)}
}

// changePurpose is change_purpose: a Core package visit keeps its slot, its
// workflow and its price; a client school's takes the purpose's workflow and
// catalogue entry, under the school's own rules.
func (s *Service) changePurpose(ctx context.Context, tx pgx.Tx, pl *workPlan, w *work, purpose, label, reason string) error {
	before := w.purposeBefore()
	before["activityPurposeText"] = w.words
	old, words := rules.Purposes.Labels[w.purpose], w.words
	if old != "" && strings.HasPrefix(words, old) {
		words = label + words[len(old):]
	}
	columns, kind, itemID, sfKind := maps.Clone(w.snapshot), w.activityType, w.itemID, w.salesforceKept
	if w.activityType != coreVisitKind {
		kind = rules.Purposes.ActivityTypes[purpose]
		it, err := resolveForKind(ctx, tx, kind, w.plannedDate)
		if err != nil {
			return err
		}
		if it == nil {
			return refuse("No single approved Catalogue Activity costs “%s”. Ask the Country Director to define one costing for it.", label)
		}
		if in(rules.Gate.OutreachOnlyTypes, w.school.Type) || clientPool(kind, purpose) != clientPool(w.activityType, w.purpose) {
			if err := entitlement(ctx, tx, w.school, kind, purpose, w.fy, pl.now); err != nil {
				return err
			}
		}
		if it.Modes, err = mappingModes(ctx, tx, it.ID); err != nil {
			return err
		}
		if len(it.Modes) == 0 {
			return refuse("This Catalogue item has no active intervention mapping.")
		}
		focus := w.focus
		if it.Modes[0] == "ssa_completion_prerequisite" || it.Modes[0] == "administrative" {
			focus = ""
		}
		if columns, err = columnsOf(ctx, tx, w, it, focus); err != nil {
			return err
		}
		itemID, sfKind = it.ID, salesforceKindOf("", kind)
	}
	maps.Copy(columns, map[string]any{"activity_type": kind, "salesforce_activity_type": optString(sfKind), "purpose_type": purpose,
		"ssa_collection_expected": purpose == ssaSupportPurpose, "activity_purpose_text": words})
	if err := repurpose(ctx, tx, pl, w.id, columns); err != nil {
		return err
	}
	after := map[string]any{"purposeType": purpose, "purpose": label, "activityType": kind, "catalogueItemId": itemID,
		"ssaCollectionExpected": purpose == ssaSupportPurpose, "followUpOfActivityId": nil, "activityPurposeText": words}
	w.reprice = w.activityType != coreVisitKind
	return s.auditInTx(ctx, tx, pl.p, "activity.purpose_changed", w.id, reason, map[string]any{"from": before, "to": after}, pl.origin)
}

// pairWithTraining is pair_training_with_visit: the visit becomes the School
// Visit of an In-school Training made beside it on its day, which costs
// nothing of its own.
func (s *Service) pairWithTraining(ctx context.Context, tx pgx.Tx, pl *workPlan, w *work, purpose, courseID, reason string) (*repurposed, error) {
	day := w.plannedDate
	c, err := offeredCourse(ctx, tx, courseID, day)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, refuse(notOffered)
	}
	focus, taken := c.focus()
	if !taken {
		return nil, handOn("a course whose intervention Go does not read")
	}
	trainingItem, err := resolveForKind(ctx, tx, inSchoolTrainingType, day)
	if err != nil {
		return nil, err
	}
	visitItem, err := resolveForKind(ctx, tx, plainSchoolVisit, day)
	if err != nil {
		return nil, err
	}
	if trainingItem == nil || visitItem == nil {
		return nil, refuse("The standard In-school Training and School Visit profiles must both be active before this work can be completed as a training.")
	}
	before := w.purposeBefore()
	collects := purpose == rules.Pair.CollectsSSAPurpose
	columns, err := columnsOf(ctx, tx, w, visitItem, focus)
	if err != nil {
		return nil, err
	}
	maps.Copy(columns, map[string]any{"activity_type": plainSchoolVisit, "salesforce_activity_type": "visit", "purpose_type": rules.Gate.CompanionPurpose,
		"ssa_collection_expected": collects, "activity_purpose_text": "School visit accompanying " + c.Name})
	if err := repurpose(ctx, tx, pl, w.id, columns); err != nil {
		return nil, err
	}
	project, err := s.projectOf(ctx, w.projectID)
	if err != nil {
		return nil, err
	}
	if err := pairTrainingAllowed(ctx, tx, project, w.school, *c, w.fy, pl.now); err != nil {
		return nil, err
	}
	outcome := w.outcome
	if outcome == "" {
		outcome = fmt.Sprintf("Complete the school visit and %s training.", c.Name)
	}
	at := onDoneDay(w.scheduled, day, s.kampala)
	t, err := s.trainingRow(ctx, pl.p, Request{Goal: c.Name, Outcome: outcome}, pl.origin, pl.now, dateOnly(pl.now.In(s.kampala)), at,
		w.school, w.responsible, "", *c, focus, trainingItem, project)
	if err != nil {
		return nil, err
	}
	if project == nil {
		if err := reserveCeiling(ctx, tx, t.row.responsible, c.ID, t.row.fy, []string{w.schoolID}, pl.now); err != nil {
			return nil, err
		}
	}
	recommended, err := planRecommendations(ctx, tx, t)
	if err != nil {
		return nil, err
	}
	t.row.pairedVisitID = w.id
	if err := insertActivity(ctx, tx, t.row); err != nil {
		return nil, err
	}
	if len(recommended) > 0 {
		if err := markPlanned(ctx, tx, t, recommended); err != nil {
			return nil, err
		}
	}
	// One mission, one SSA verdict: the visit carries the training's.
	ssa := map[string]any{}
	if held, ok := t.row.source["ssa"].(map[string]any); ok {
		maps.Copy(ssa, held)
	}
	ssa["pairedWithActivityId"] = t.row.id
	source := maps.Clone(w.source)
	if source == nil {
		source = map[string]any{}
	}
	source["ssa"] = ssa
	columns["recommendation_source"], columns["ssa_alignment"] = source, t.row.alignment
	if err := repurpose(ctx, tx, pl, w.id, columns); err != nil {
		return nil, err
	}
	w.reprice = true
	after := map[string]any{"purposeType": purpose, "purpose": rules.Purposes.Labels[purpose], "activityType": plainSchoolVisit,
		"catalogueItemId": visitItem.ID, "ssaCollectionExpected": collects, "trainingActivityId": t.row.id, "trainingCourseId": c.ID}
	return &repurposed{training: t}, s.auditInTx(ctx, tx, pl.p, "activity.purpose_changed", w.id, reason,
		map[string]any{"from": before, "to": after}, pl.origin)
}

// clientPool names the count a client school's visit of this kind uses
// (visit_gate.client_visit_pool), "" for one with no limit.
func clientPool(kind, purpose string) string {
	switch {
	case purpose == rules.Gate.CompanionPurpose:
		return ""
	case in(rules.Gate.SSASupportVisitTypes, kind):
		return "ssa"
	case in(rules.Gate.InSchoolSupportTypes, kind), in(rules.Gate.FollowUpVisitTypes, kind):
		return "support"
	}
	return ""
}
