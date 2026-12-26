package screens

import (
	"context"
	"errors"
	"strconv"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/calendarpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/coreforms"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
)

// My Plan's Complete drawer (/my-plan/<id>/complete-drawer) drawn in Go with
// the existing application absent, for the work Go completes
// (activities.CompleteDrawer); every other one is handed on.

// CompleteDrawers reads what the drawer shows (internal/activities.Service).
type CompleteDrawers interface {
	CompleteDrawer(ctx context.Context, p auth.Principal, id string) (activities.CompleteFacts, error)
}

// WithCompleteDrawer makes the Complete drawer Go's with Django absent.
func (s *Service) WithCompleteDrawer(d CompleteDrawers) *Service {
	s.completeDrawers = d
	return s
}

// The drawer's fixed words (complete_drawer.html).
const (
	completedOnHelp  = "Today or an earlier day. If it was done on another day than planned, the visit and its cost move to that day, and the planned day is freed."
	registerAddHelp  = "Not in Edify? Add it in Salesforce first, then add a new school."
	observedNote     = "A short note for the activity file, if there is something to say."
	schoolCreatePerm = "school.createSingle"
	outcomeMax       = 1000
	observationsMax  = 2000
	followUpMax      = 500
)

func (s *Service) completeDrawerInGo(ctx context.Context, p auth.Principal, path string) (*screensv1.GetDrawerResponse, bool, error) {
	if s.completeDrawers == nil || s.existingApp != nil {
		return nil, false, nil
	}
	m := completeDrawer.FindStringSubmatch(strings.TrimSuffix(path, "/"))
	if m == nil {
		return nil, false, nil
	}
	f, err := s.completeDrawers.CompleteDrawer(ctx, p, m[1])
	var refusal *activities.Refusal
	switch {
	case errors.Is(err, activities.ErrHandOn):
		s.handedOn(ctx, err)
		return nil, false, nil
	case errors.As(err, &refusal):
		return &screensv1.GetDrawerResponse{Drawer: &screensv1.PageDrawer{Title: "Cannot complete", CancelLabel: "Close",
			Items: []*screensv1.DrawerItem{note(refusal.Message, "danger")}}}, true, nil
	case err != nil:
		return nil, true, err
	}
	var courses []coreforms.Course
	var followUps []coreforms.FollowUp
	if f.SSA || f.FollowsUp {
		courses, followUps, err = coreforms.NewService(s.db, s.clock).CompletionLists(ctx, f.SchoolID, f.Planned, f.FY, ssaInterventionChoices)
		if err != nil {
			return nil, true, err
		}
	}
	return &screensv1.GetDrawerResponse{Drawer: completionDrawer(f, rbac.Grants(p.RoleKey(), schoolCreatePerm), followUps, courses...)}, true, nil
}

// completionDrawer is complete_drawer.html as the feed reads it.
func completionDrawer(f activities.CompleteFacts, canAddSchool bool, followUps []coreforms.FollowUp, courses ...coreforms.Course) *screensv1.PageDrawer {
	if f.Pair {
		return pairCompletionDrawer(f)
	}
	title := "Complete " + calendarpage.ActivityTypeLabel(f.ActivityType)
	if f.SchoolName != "" {
		title += " at " + f.SchoolName
	}
	items := append(returnItems(f), drawerField(&screensv1.DrawerField{
		Name: "actual_delivery_date", Label: completedOnLabel(f.ActivityType), Kind: "date", Value: f.Delivered,
		Required: true, Help: completedOnHelp, MaxDate: f.Today,
	}))
	if f.SSA {
		items = append(items, purposeItems(f, courses)...)
	}
	if f.SSA || f.SSAOnly {
		items = append(items, ssaItems()...)
	}
	if f.NoSalesforce {
		items = append(items, drawerText("This activity has no Salesforce record, so it needs no ID. Submit to complete it."))
	} else {
		items = append(items, salesforceField(f.SalesforceKind, f.SalesforceID))
	}
	items = append(items, accountabilityItems(f)...)
	if f.SSA || f.FollowsUp {
		items = append(items, followedUpItems(f, followUps)...)
	}
	if f.Attendance {
		zero := 0.0
		items = append(items,
			drawerField(&screensv1.DrawerField{Name: "teachers_attended", Label: "Teachers attended", Kind: "number", Value: f.Teachers, Min: &zero}),
			drawerField(&screensv1.DrawerField{Name: "leaders_attended", Label: "Leaders attended", Kind: "number", Value: f.Leaders, Min: &zero}))
		if f.Cluster {
			items = append(items, registerItems(f, canAddSchool)...)
		}
	}
	items = append(items,
		&screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Heading{Heading: "What you observed (optional)"}},
		drawerText(observedNote),
		drawerField(&screensv1.DrawerField{Name: "actual_outcome", Label: "Outcome", Kind: "textarea", Value: f.Outcome, MaxLength: length(outcomeMax)}),
		drawerField(&screensv1.DrawerField{Name: "actual_observations", Label: "Observations", Kind: "textarea", Value: f.Observations, MaxLength: length(observationsMax)}),
		drawerField(&screensv1.DrawerField{Name: "follow_up_note", Label: "Follow-up needed (optional)", Kind: "text", Value: f.FollowUp, MaxLength: length(followUpMax)}),
	)
	return &screensv1.PageDrawer{
		Title: title, Subtitle: plannedFor(f), HasRequired: true, Items: items,
		SubmitLabel: "Submit completion", CancelLabel: "Cancel", CanSubmit: true,
	}
}

// plannedFor tells two visits of one kind to one school apart, in the list a
// phone keeps too.
func plannedFor(f activities.CompleteFacts) string {
	if f.Planned.IsZero() {
		return ""
	}
	return "Planned for " + f.Planned.Format("2 Jan 2006")
}

func completedOnLabel(activityType string) string {
	switch {
	case activityType == "school_visit":
		return "Date the school was visited"
	case activityType == "cluster_meeting":
		return "Date the meeting was held"
	case strings.Contains(activityType, "training"):
		return "Date the training was held"
	}
	return "Date completed"
}

func salesforceField(kind, value string) *screensv1.DrawerItem {
	if kind == "training" {
		return drawerField(&screensv1.DrawerField{Name: "salesforce_id", Label: "Training ID", Kind: "text", Required: true, Value: value,
			Help: "The training ID from Salesforce completes this activity.", Placeholder: "e.g. TS-998877"})
	}
	return drawerField(&screensv1.DrawerField{Name: "salesforce_id", Label: "Visit ID", Kind: "text", Required: true, Value: value,
		Help: "The visit ID from Salesforce completes this activity.", Placeholder: "e.g. SV-11223344 or SVE-11223344"})
}

// registerItems are the register: the cluster's schools, after the "Select
// all" box the feed reads as one more, unnamed, option, then the schools from
// outside the cluster that came, found by the search.
func registerItems(f activities.CompleteFacts, canAddSchool bool) []*screensv1.DrawerItem {
	search := &screensv1.DrawerField{Name: "q", Label: "Find a school already in Edify", Kind: "search",
		Placeholder: "School name or ID", ReloadsPath: RegisterSearchPath, ReloadsTarget: visitorsField}
	if canAddSchool {
		search.Help = registerAddHelp
	}
	var options []*screensv1.DrawerOption
	var ticked []string
	for _, school := range f.Register {
		options = append(options, &screensv1.DrawerOption{Value: school.ID, Label: school.Name, Detail: school.Code})
		if school.Ticked {
			ticked = append(ticked, school.ID)
		}
	}
	if len(options) > 0 {
		options = append(options, &screensv1.DrawerOption{Value: "on"})
	}
	var visitors []*screensv1.DrawerOption
	var came []string
	for _, school := range f.Visitors {
		visitors = append(visitors, &screensv1.DrawerOption{Value: school.ID, Label: school.Name, Detail: school.Code + " · visiting"})
		if school.Ticked {
			came = append(came, school.ID)
		}
	}
	return []*screensv1.DrawerItem{
		drawerText("Schools that attended"),
		drawerField(&screensv1.DrawerField{Name: registerField, Kind: "checklist", Options: options, Value: strings.Join(ticked, ",")}),
		drawerField(search),
		drawerField(&screensv1.DrawerField{Name: visitorsField, Label: "Visiting schools that attended", Kind: "checklist",
			Options: visitors, Value: strings.Join(came, ",")}),
	}
}

// returnItems say why returned work came back.
func returnItems(f activities.CompleteFacts) []*screensv1.DrawerItem {
	if f.ReturnNote == "" {
		return nil
	}
	return []*screensv1.DrawerItem{note("Returned by "+f.ReturnedBy+": "+f.ReturnNote, "danger"),
		drawerText("Fix this, then submit again — it goes back to the same reviewer.")}
}

// accountabilityItems ask for the expense behind a disbursed advance.
func accountabilityItems(f activities.CompleteFacts) []*screensv1.DrawerItem {
	if !f.Accountable {
		return nil
	}
	zero, given := 0.0, ""
	if f.Disbursed > 0 {
		given = " (" + homecountry.Currency + " " + strconv.FormatInt(f.Disbursed, 10) + ")"
	}
	return []*screensv1.DrawerItem{
		{Kind: &screensv1.DrawerItem_Heading{Heading: "Accountability"}},
		drawerText("This activity was disbursed" + given + ". The Accountant clears it once you account for it."),
		drawerField(&screensv1.DrawerField{Name: "netsuite_id", Label: "NetSuite expense ID", Kind: "text", Required: true, Placeholder: "e.g. EXP-2026-00889"}),
		drawerField(&screensv1.DrawerField{Name: "amount_spent", Label: "Amount spent (" + homecountry.Currency + ")", Kind: "number", Required: true, Min: &zero,
			Placeholder: strconv.FormatInt(f.Disbursed, 10)}),
		drawerField(&screensv1.DrawerField{Name: "amount_returned", Label: "Amount returned (" + homecountry.Currency + ")", Kind: "number", Min: &zero, Placeholder: "0"}),
		drawerField(&screensv1.DrawerField{Name: "variance_note", Label: "Variance explanation", Kind: "textarea", Placeholder: "Why the amounts differ",
			Help: "Needed when the amount spent and the amount returned do not add up to the amount given."}),
	}
}

// followedUpItems name the training a follow-up visit answers, shown with the
// purpose when the drawer offers one.
func followedUpItems(f activities.CompleteFacts, followUps []coreforms.FollowUp) []*screensv1.DrawerItem {
	var shown []*screensv1.DrawerCondition
	if f.SSA {
		shown = []*screensv1.DrawerCondition{{Field: "purpose_type", Values: []string{"training_follow_up"}}}
	}
	heading := &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Heading{Heading: "Training followed up"}, ShowWhen: shown}
	if len(followUps) == 0 {
		return []*screensv1.DrawerItem{heading, shownWhen(note("This school is not recorded as attending any training or cluster session in FY"+f.FY+
			". Submit that session's completion with the school ticked as attended first — a follow-up visit is completed against the session it answers.", "danger"), shown)}
	}
	options, value := []*screensv1.DrawerOption{{Value: "", Label: "Select the training"}}, ""
	for _, x := range followUps {
		options = append(options, &screensv1.DrawerOption{Value: x.ID, Label: x.Label + " · " + x.InterventionLabel})
		if x.ID == f.FollowUpOf {
			value = x.ID
		}
	}
	return []*screensv1.DrawerItem{heading, drawerField(&screensv1.DrawerField{Name: "follow_up_of_activity_id", Label: "Which training did this visit follow up?",
		Kind: "select", Value: value, Required: true, Options: options, Help: "The follow-up is reported against this session.", ShowWhen: shown})}
}

func length(n int32) *int32 { return &n }

// The purposes a School Visit + SSA Collection may be completed as
// (completion_purpose_options), and the sections that follow the choice.
var (
	completionPurposeChoices = [][2]string{{"ssa_support", "SSA Support"}, {"in_school_training", "In-school Training"},
		{"in_school_training_ssa", "In-school Training + SSA Collection"}, {"training_follow_up", "Training Follow Up"}}
	inSchoolTrainingShown  = []*screensv1.DrawerCondition{{Field: "purpose_type", Values: []string{"in_school_training", "in_school_training_ssa"}}}
	ssaNotCollectedReasons = [][2]string{{"", "Choose a reason…"}, {"School leader unavailable", "School leader unavailable"},
		{"Assessment not completed", "Assessment not completed"}, {"Time insufficient", "Not enough time"},
		{"Data collection postponed", "Data collection postponed"}, {"Wrong school visited", "Wrong school visited"},
		{"Other", "Other"}}
)

// RegisterSearchPath answers the register's search: the operating schools
// in the directory that match.
const RegisterSearchPath = "/my-plan/register-school-search"

const visitorsField = "visiting_school_ids"

const completionPurposeHelp = "What the visit was for. Completing it as an In-school Training (with or without SSA Collection) adds the training to this visit, and each takes its own Salesforce ID."

// purposeItems are the purpose and the training delivered.
func purposeItems(f activities.CompleteFacts, courses []coreforms.Course) []*screensv1.DrawerItem {
	trainings := []*screensv1.DrawerOption{{Value: "", Label: "Select the training"}}
	for _, c := range courses {
		trainings = append(trainings, &screensv1.DrawerOption{Value: c.ID, Label: c.Label + " · " + c.InterventionLabel})
	}
	zero := 0.0
	return []*screensv1.DrawerItem{
		drawerField(&screensv1.DrawerField{Name: "purpose_type", Label: "Purpose of the visit", Kind: "select",
			Value: f.CurrentPurpose, Required: true, Help: completionPurposeHelp, Options: purposeChoices(f.CurrentPurpose)}),
		{Kind: &screensv1.DrawerItem_Heading{Heading: "Training delivered"}, ShowWhen: inSchoolTrainingShown},
		drawerField(&screensv1.DrawerField{Name: "training_course_id", Label: "Which training was delivered?", Kind: "select",
			Required: true, Options: trainings, ShowWhen: inSchoolTrainingShown}),
		drawerField(&screensv1.DrawerField{Name: "teachers_attended", Label: "Teachers attended", Kind: "number", Value: "0", Min: &zero, ShowWhen: inSchoolTrainingShown}),
		drawerField(&screensv1.DrawerField{Name: "leaders_attended", Label: "Leaders attended", Kind: "number", Value: "0", Min: &zero, ShowWhen: inSchoolTrainingShown}),
		drawerField(&screensv1.DrawerField{Name: "training_salesforce_id", Label: "Training ID", Kind: "text", Required: true,
			Help:        "The training's ID from Salesforce. The visit's ID is asked below; both are checked together.",
			Placeholder: "e.g. TS-998877", ShowWhen: inSchoolTrainingShown}),
	}
}

// ssaItems are the SSA section: collected or not, the eight scores, or why
// none were taken.
func ssaItems() []*screensv1.DrawerItem {
	const asked = "Were SSA scores collected on this activity?"
	zero, ten, tenth := 0.0, 10.0, 0.1
	collected := []*screensv1.DrawerCondition{{Field: "ssa_collected", Values: []string{"yes"}}}
	items := []*screensv1.DrawerItem{
		{Kind: &screensv1.DrawerItem_Heading{Heading: "SSA scores (optional)"}},
		drawerText("Enter all eight scores if they were collected, or leave them blank. The Salesforce ID below is what completes the visit."),
		drawerField(&screensv1.DrawerField{Name: "ssa_collected", Label: asked, Kind: "radio", Value: "yes",
			Options: choiceOptions([][2]string{{"yes", "SSA data collected"}, {"no", "No, not collected"}})}),
		shownWhen(drawerText("Each score is from 0 to 10."), collected),
	}
	for _, c := range ssaInterventionChoices {
		items = append(items, drawerField(&screensv1.DrawerField{Name: "score_" + c[0], Label: c[1], Kind: "number",
			Min: &zero, Max: &ten, Step: &tenth, ShowWhen: collected}))
	}
	return append(items, ssaReasonItem())
}

func ssaReasonItem() *screensv1.DrawerItem {
	return drawerField(&screensv1.DrawerField{Name: "ssa_not_collected_reason",
		Label: "Reason SSA was not collected (optional)", Kind: "select", Options: choiceOptions(ssaNotCollectedReasons),
		ShowWhen: []*screensv1.DrawerCondition{{Field: "ssa_collected", Values: []string{"no"}}}})
}

// shownWhen is the item, shown only under the conditions.
func shownWhen(item *screensv1.DrawerItem, when []*screensv1.DrawerCondition) *screensv1.DrawerItem {
	item.ShowWhen = when
	return item
}

// heldPurposeLabels are STAFF_VISIT_PURPOSES' labels for the purposes a visit
// holds outside the completion purposes.
var heldPurposeLabels = map[string]string{
	"donor_visit": "Donor Visit", "story_gathering": "Content/Story Collection",
	"school_invitation": "School Invitation", "social_visit": "Social Visit",
}

// purposeChoices is completion_purpose_options: a purpose the visit holds
// outside the four first, so completing it does not change it, then the four.
func purposeChoices(current string) []*screensv1.DrawerOption {
	options := choiceOptions(completionPurposeChoices)
	if label, ok := heldPurposeLabels[current]; ok {
		options = append([]*screensv1.DrawerOption{{Value: current, Label: label}}, options...)
	}
	return options
}

// pairCompletionDrawer is the template for an In-school Training and its
// visit (is_paired_in_school_training): the training's day, the SSA taken on
// the visit, both IDs, the head counts and the notes.
func pairCompletionDrawer(f activities.CompleteFacts) *screensv1.PageDrawer {
	title := "Complete training + visit"
	if f.SchoolName != "" {
		title += " at " + f.SchoolName
	}
	items := append(returnItems(f), drawerField(&screensv1.DrawerField{
		Name: "actual_delivery_date", Label: completedOnLabel(f.ActivityType), Kind: "date", Value: f.Delivered,
		Required: true, Help: completedOnHelp, MaxDate: f.Today,
	}))
	items = append(items, pairSSAItems(f.PairCollects)...)
	items = append(items, accountabilityItems(f)...)
	zero := 0.0
	items = append(items,
		&screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Heading{Heading: "Salesforce records"}},
		drawerText("Both IDs are checked together. Neither record completes unless both are valid."),
		drawerField(&screensv1.DrawerField{Name: "salesforce_id", Label: "Training ID", Kind: "text", Required: true, Value: f.SalesforceID, Placeholder: "TS-…"}),
		drawerField(&screensv1.DrawerField{Name: "visit_salesforce_id", Label: "School visit ID", Kind: "text", Required: true, Value: f.VisitSalesforceID, Placeholder: "SV-… or SVE-…"}),
		drawerField(&screensv1.DrawerField{Name: "teachers_attended", Label: "Teachers attended", Kind: "number", Value: f.Teachers, Min: &zero}),
		drawerField(&screensv1.DrawerField{Name: "leaders_attended", Label: "Leaders attended", Kind: "number", Value: f.Leaders, Min: &zero}),
		&screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Heading{Heading: "What you observed (optional)"}},
		drawerText(observedNote),
		drawerField(&screensv1.DrawerField{Name: "actual_outcome", Label: "Outcome", Kind: "textarea", Value: f.Outcome, MaxLength: length(outcomeMax)}),
		drawerField(&screensv1.DrawerField{Name: "actual_observations", Label: "Observations", Kind: "textarea", Value: f.Observations, MaxLength: length(observationsMax)}),
		drawerField(&screensv1.DrawerField{Name: "follow_up_note", Label: "Follow-up needed (optional)", Kind: "text", Value: f.FollowUp, MaxLength: length(followUpMax)}),
	)
	return &screensv1.PageDrawer{
		Title: title, Subtitle: strings.Trim(f.Name+" · "+plannedFor(f), " ·"), HasRequired: true, Items: items,
		SubmitLabel: "Submit training + visit", CancelLabel: "Cancel", CanSubmit: true,
	}
}

// pairSSAItems are the SSA section on a pair: when its visit was not planned
// to collect it, no answer chosen and no reason asked.
func pairSSAItems(collects bool) []*screensv1.DrawerItem {
	const asked = "Were SSA scores collected on this activity?"
	zero, ten, tenth := 0.0, 10.0, 0.1
	collected := []*screensv1.DrawerCondition{{Field: "ssa_collected", Values: []string{"yes"}}}
	answer := ""
	if collects {
		answer = "yes"
	}
	items := []*screensv1.DrawerItem{
		{Kind: &screensv1.DrawerItem_Heading{Heading: "SSA scores (optional)"}},
		drawerText("If the school's SSA was collected at this training, enter all eight scores. They are recorded on the school visit. The Salesforce IDs below are what complete the training and the visit."),
		drawerField(&screensv1.DrawerField{Name: "ssa_collected", Label: asked, Kind: "radio", Value: answer,
			Options: choiceOptions([][2]string{{"yes", "SSA data collected"}, {"no", "No, not collected"}})}),
		shownWhen(drawerText("Each score is from 0 to 10."), collected),
	}
	for _, c := range ssaInterventionChoices {
		items = append(items, drawerField(&screensv1.DrawerField{Name: "score_" + c[0], Label: c[1], Kind: "number",
			Min: &zero, Max: &ten, Step: &tenth, ShowWhen: collected}))
	}
	if collects {
		items = append(items, ssaReasonItem())
	}
	return items
}
