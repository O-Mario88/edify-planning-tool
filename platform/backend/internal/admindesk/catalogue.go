package admindesk

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/catalogue"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const (
	cataloguePage   = "/settings/activity-catalogue"
	catalogueDenied = "Activity Catalogue access denied."

	inSchoolTraining = "in_school_training"
	clusterTraining  = "cluster_training"
	clusterMeeting   = "cluster_meeting"
	programmeEvent   = "programme_event"
	schoolVisit      = "school_visit"
	training         = "training"

	mostName      = 255
	mostAudience  = 128
	mostLifecycle = 1000
	mostReason    = 512
)

func catalogueRoutes(s *Service) []desk.Route {
	of := func(path string, drawer func(*desk.Call) (*screensv1.PageDrawer, error), save func(*desk.Call) (desk.Answer, error)) desk.Route {
		return desk.Route{Path: path, Gate: catalogue.Path, Roles: catalogue.Managers(), Denied: catalogueDenied, Drawer: drawer, Save: save}
	}
	return []desk.Route{
		of(cataloguePage+"/new", s.newDrawer, s.addActivity),
		of(cataloguePage+"/reviews/([^/]+)/resolve", s.reviewDrawer, s.resolveReview),
		of(cataloguePage+"/([^/]+)/edit", s.trainingDrawer, s.editTraining),
		of(cataloguePage+"/([^/]+)/lifecycle", s.lifecycleDrawer, s.moveLifecycle),
	}
}

// workflows is the operational kind each type and delivery is carried out
// as; a pair that is not here is not delivered that way.
var workflows = map[[2]string]string{
	{schoolVisit, schoolVisit}:       schoolVisit,
	{training, inSchoolTraining}:     inSchoolTraining,
	{training, clusterTraining}:      clusterTraining,
	{training, clusterMeeting}:       clusterMeeting,
	{training, "online"}:             training,
	{training, "group"}:              training,
	{training, programmeEvent}:       programmeEvent,
	{"youth_camp", "group"}:          programmeEvent,
	{programmeEvent, "group"}:        programmeEvent,
	{programmeEvent, programmeEvent}: programmeEvent,
	{"field_event", "group"}:         "field_event",
	{"admin", "admin"}:               "partner_activity",
	{"admin", clusterMeeting}:        "partner_activity",
}

// proof is what each type is proved with: the evidence profile, and the
// Salesforce record and the start of its number.
var proof = map[string][3]string{
	schoolVisit:    {"SCHOOL_VISIT_FORM", "VISIT", "SVE-"},
	training:       {"TRAINING_ATTENDANCE", "TRAINING", "TS-"},
	"youth_camp":   {"YOUTH_CAMP_SAFEGUARDING", "TRAINING", "TS-"},
	programmeEvent: {"TRAINING_ATTENDANCE", "TRAINING", "TS-"},
	"field_event":  {"ADMIN_NONE", "NONE", ""},
	"admin":        {"ADMIN_NONE", "NONE", ""},
}

// recipes is what a person calls each cost recipe.
var recipes = desk.Choices{
	{"IN_SCHOOL_TRAINING", "In-school training (a visit day)"},
	{"CLUSTER_TRAINING", "Cluster training (meals + room + facilitator)"},
	{"CLUSTER_MEETING", "Cluster meeting (snacks + room)"},
	{"ONLINE_TRAINING", "Online training (meals + room + facilitator)"},
	{"STAFF_SCHOOL_VISIT", "Client school visit (visit day shared across the day's schools)"},
	{"CORE_SCHOOL_VISIT", "Core school visit (visit day shared across the day's schools)"},
	{"ONETEST", "OneTest (visit day + OneTest)"},
	{"ADMIN_PARTNER_MEETING", "Partner meeting (Partner Meetings)"},
	{"SSA_DATA_GATHERING", "SSA data gathering (a visit day; partner-run, the partner visit rate)"},
	{"GROUP_YOUTH_CAMP", "Youth camp (meals + room + facilitator)"},
	{"TOT_TRAINING", "TOT training (session + meals + room + facilitator)"},
	{"PROGRAMME_EVENT", "Programme event (room + facilitator)"},
	{"STUDENT_CONFERENCE", "Student conference (event + room + facilitator)"},
	{"PROPRIETOR_CONFERENCE", "Proprietor conference (event + room + facilitator)"},
	{"FIELD_TRAVEL", "Field travel (per-diems per day away)"},
}

var kinds = desk.Choices{{"school", "School activity"}, {"non_school", "Non-school activity"}}

// participants is default_participant_mode for the kinds above.
func participants(workflow string, counted bool) string {
	switch {
	case desk.Among(workflow, clusterMeeting, clusterTraining):
		return "per_school"
	case desk.Among(workflow, inSchoolTraining, training, programmeEvent), counted:
		return "direct_total"
	}
	return "none"
}

func text(name, label, value string, required bool, most int32, placeholder string) *desk.Item {
	return desk.Field(&desk.F{Kind: "text", Name: name, Label: label, Value: value, Required: required, MaxLength: &most, Placeholder: placeholder})
}

func (s *Service) newDrawer(*desk.Call) (*screensv1.PageDrawer, error) {
	c := catalogue.Vocabulary()
	return desk.Form("New activity", "", "Add activity",
		text("name", "Activity name", "", true, mostName, "e.g. OneTest Diagnostic Visit"),
		desk.Select("kind", "Kind", "school", true, kinds.Options("")),
		desk.Select("activity_type", "Activity type", "", true, desk.Choices(c.ActivityTypes).Options("Choose…")),
		desk.Select("delivery_method", "Delivery", "", true, desk.Choices(c.DeliveryMethods).Options("Choose…")),
		desk.Select("costing_profile", "Cost recipe", "", true, recipes.Options("Choose…")),
		desk.Select("intervention", "Intervention", "", false, desk.Choices(c.Interventions).Options("None")),
		text("target_audience", "Target audience", "", false, mostAudience, "School staff"),
		desk.Tick("participant_counts", "Counts participants", false, ""),
		desk.Tick("multi_day", "Can run over several days", false, ""),
		text("reason", "Reason for adding", "", true, mostReason, "Kept on the activity's record"),
	), nil
}

var notCode, notAlias = regexp.MustCompile(`[^A-Z0-9]+`), regexp.MustCompile(`[^a-z0-9]+`)

// codeFor is stable_code_for: the name as a code nothing else has.
func codeFor(c *desk.Call, name string) (string, error) {
	base := strings.Trim(cut(strings.Trim(notCode.ReplaceAllString(strings.ToUpper(name), "_"), "_"), 80), "_")
	if base == "" {
		return "", desk.Refuse("Give the activity a name.")
	}
	taken, err := desk.Column[string](c, `SELECT stable_code FROM activity_catalogue_item WHERE left(stable_code, $2) = $1`, base, len(base))
	code := base
	for n := 2; slices.Contains(taken, code); n++ {
		code = base + "_" + strconv.Itoa(n)
	}
	return code, err
}

func alias(name string) string {
	return strings.TrimSpace(notAlias.ReplaceAllString(strings.ToLower(name), " "))
}

// known keeps an alias for a name no other activity goes by.
func known(c *desk.Call, item string, names ...string) error {
	for _, n := range names {
		if _, err := c.Exec(`INSERT INTO activity_catalogue_alias (id, created_at, updated_at, normalized_alias, source_alias, catalogue_item_id)
 VALUES ($1, $2, $2, $3, $4, $5) ON CONFLICT (normalized_alias) DO NOTHING`, cuid.New(), c.Now, alias(n), n, item); err != nil {
			return err
		}
	}
	return nil
}

// version keeps the item as it now stands, with why it changed.
func version(c *desk.Call, item, reason string) error {
	_, err := c.Exec(`INSERT INTO activity_catalogue_version (id, created_at, updated_at, catalogue_item_id, version, snapshot, change_reason, created_by)
SELECT $1, $2, $2, i.id, COALESCE((SELECT max(v.version) FROM activity_catalogue_version v WHERE v.catalogue_item_id = i.id), 0) + 1, `+snapshot+`, $4, $5
  FROM activity_catalogue_item i WHERE i.id = $3`, cuid.New(), c.Now, item, reason, c.Person.UserID)
	return err
}

// snapshot is ActivityCatalogueItem.snapshot of i.
const snapshot = `jsonb_build_object('stableCode', i.stable_code, 'displayName', i.display_name, 'sourceName', i.source_name,
  'activityType', i.activity_type, 'deliveryMethod', i.delivery_method, 'workflowKind', i.workflow_kind, 'targetAudience', i.target_audience,
  'salesforceRecordType', i.salesforce_record_type, 'salesforceExpectedPrefix', i.salesforce_expected_prefix, 'evidenceProfile', i.evidence_profile,
  'costingProfile', i.costing_profile, 'supportObjective', i.support_objective, 'standardSupport', i.standard_support,
  'isTrainingCourse', i.is_training_course, 'trainingCategory', i.training_category, 'ssaIndicatorLabel', i.ssa_indicator_label,
  'participantMode', i.participant_mode, 'certifiedAgencyDeliveryAllowed', i.certified_agency_delivery_allowed,
  'mappingModes', COALESCE((SELECT jsonb_agg(m.mapping_mode ORDER BY m.is_primary DESC, m.priority, m.id) FROM activity_intervention_mapping m
    WHERE m.catalogue_item_id = i.id AND m.active), '[]'::jsonb),
  'interventions', COALESCE((SELECT jsonb_agg(m.intervention ORDER BY m.is_primary DESC, m.priority, m.id) FROM activity_intervention_mapping m
    WHERE m.catalogue_item_id = i.id AND m.active AND m.intervention IS NOT NULL), '[]'::jsonb))`

func (s *Service) addActivity(c *desk.Call) (desk.Answer, error) {
	none, v, words := desk.Answer{}, c.Values, catalogue.Vocabulary()
	name, kind, sort, delivery, recipe := v.Text("name"), v.Text("kind"), v.Text("activity_type"), v.Text("delivery_method"), v.Text("costing_profile")
	if name == "" {
		return none, desk.Refuse("Give the activity a name.")
	}
	if len([]rune(name)) > mostName || len([]rune(v.Text("target_audience"))) > mostAudience {
		return none, desk.Refuse("That name or audience is too long.")
	}
	var same bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM activity_catalogue_item WHERE upper(display_name) = upper($1))`, []any{name}, &same); err != nil {
		return none, err
	}
	workflow, delivered := workflows[[2]string{sort, delivery}]
	switch {
	case same:
		return none, desk.Refuse("An activity with this name already exists.")
	case !kinds.Has(kind):
		return none, desk.Refuse("Say whether this is a school activity or a non-school activity.")
	case !desk.Choices(words.ActivityTypes).Has(sort):
		return none, desk.Refuse("Choose the activity type.")
	case !desk.Choices(words.DeliveryMethods).Has(delivery):
		return none, desk.Refuse("Choose how the activity is delivered.")
	case !delivered:
		return none, desk.Refuse("That activity type is not delivered that way.")
	case !recipes.Has(recipe):
		return none, desk.Refuse("Choose the cost recipe.")
	}
	var aim *string
	mode, objective := "administrative", ""
	if i := v.Text("intervention"); i != "" {
		if !desk.Choices(words.Interventions).Has(i) {
			return none, desk.Refuse("Unknown intervention.")
		}
		aim, mode, objective = &i, "fixed", "SSA_INTERVENTION_SUPPORT"
	}
	reason := v.Text("reason")
	if reason == "" {
		return none, desk.Refuse("A change reason is required.")
	}
	school, cluster := kind == "school", desk.Among(delivery, clusterTraining, clusterMeeting)
	audience := v.Text("target_audience")
	if audience == "" {
		audience = "Programme"
		if school {
			audience = "School staff"
		}
	}
	code, err := codeFor(c, name)
	if err != nil {
		return none, err
	}
	id, who, shown := cuid.New(), c.Person.UserID, proof[sort]
	if _, err := c.Exec(`INSERT INTO activity_catalogue_item (id, created_at, updated_at, stable_code, source_name, display_name, description, activity_type, delivery_method,
  workflow_kind, target_audience, status, staff_delivery_allowed, partner_delivery_allowed, individual_school_allowed, cluster_delivery_allowed, project_delivery_allowed,
  requires_school, requires_cluster, requires_project, requires_current_ssa, requires_source_activity, new_school_only, counts_toward_client_visit, counts_toward_client_training,
  salesforce_record_type, salesforce_expected_prefix, evidence_profile, costing_profile, support_objective, follow_up_required, override_reason_required, created_by, updated_by,
  ia_verification_required, multi_day_allowed, non_school_allowed, programme_category, requires_participant_counts, salesforce_id_required, certified_agency_delivery_allowed,
  participant_mode, standard_support, is_training_course, training_category, ssa_indicator_label, edited_fields, universal_training)
 VALUES ($1, $2, $2, $3, $4, $4, $5, $6, $7, $8, $9, 'active', true, $10, $11, $12, $10, $11, $12, false, false, false, false, false, false,
  $13, $14, $15, $16, $17, false, true, $18, $18, true, $19, $20, '', $21, true, false, $22, false, false, '', '', '{}', false)`,
		id, c.Now, code, name, v.Text("description"), sort, delivery, workflow, audience, school, school && !cluster, cluster,
		shown[1], shown[2], shown[0], recipe, objective, who, v.On("multi_day"), !school || desk.Among(delivery, "group", programmeEvent), v.On("participant_counts"),
		participants(workflow, v.On("participant_counts"))); err != nil {
		return none, err
	}
	if _, err := c.Exec(`INSERT INTO activity_intervention_mapping (id, created_at, updated_at, catalogue_item_id, intervention, mapping_mode, priority, is_primary, active, authored_by,
  relationship, measurement_role, expected_direction, eligible_bands, eligibility_note, not_ssa_measured_reason, status, version, approved_by, submitted_by, reviewed_by,
  review_basis, review_note, change_reason, country, fy)
 VALUES ($1, $2, $2, $3, $4, $5, 10, true, true, 'seed', 'primary', 'eligibility_and_outcome', 'improve', '{}', '', '', 'draft', 1, '', '', '', '', '', '', '', '')`,
		cuid.New(), c.Now, id, aim, mode); err != nil {
		return none, err
	}
	if _, err := c.Exec(`INSERT INTO activity_eligibility_rule (id, created_at, updated_at, catalogue_item_id, eligible_school_levels, eligible_school_categories, eligible_support_tiers,
  allowed_target_audiences, core_school_only, client_school_only, requires_project_membership, requires_cluster_membership, counts_toward_entitlement)
 VALUES ($1, $2, $2, $3, '{}', '{}', '{}', ARRAY[$4::varchar], false, false, false, $5, false)`, cuid.New(), c.Now, id, audience, cluster); err != nil {
		return none, err
	}
	if err := known(c, id, name, code); err != nil {
		return none, err
	}
	return desk.Answer{Message: name + " added to the Activity Catalogue.", Redirect: catalogue.Path + "?status=active"}, version(c, id, reason)
}

// ── A training's own record ─────────────────────────────────────────────────

type course struct {
	ID, Name, Description, Category, Indicator, Audience, Intervention string
	Universal                                                          bool
	Edited                                                             []string
	Uses                                                               int
}

func courseOf(c *desk.Call) (course, error) {
	lock := ""
	if c.Tx() != nil {
		lock = " FOR UPDATE OF i"
	}
	rows, err := desk.Rows[course](c, `SELECT i.id, i.display_name, i.description, i.training_category, i.ssa_indicator_label, i.target_audience,
  COALESCE((SELECT m.intervention FROM activity_intervention_mapping m WHERE m.catalogue_item_id = i.id AND m.active AND m.mapping_mode = 'fixed' AND m.intervention <> ''
    ORDER BY m.is_primary DESC, m.priority, m.id LIMIT 1), ''), i.universal_training, i.edited_fields::text[],
  (SELECT count(*) FROM activity a WHERE (a.catalogue_item_id = i.id OR a.training_course_id = i.id) AND a.deleted_at IS NULL)::int
 FROM activity_catalogue_item i WHERE i.id = $1 AND i.is_training_course`+lock, c.Args[0])
	if err != nil {
		return course{}, err
	}
	if len(rows) == 0 {
		return course{}, desk.Refuse(desk.NoPage)
	}
	return rows[0], nil
}

func (s *Service) trainingDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	t, err := courseOf(c)
	if err != nil {
		return nil, err
	}
	aim := "Not SSA-scored"
	if t.Intervention != "" {
		aim = desk.Choices(catalogue.Vocabulary().Interventions).Label(t.Intervention)
	}
	items := []*desk.Item{desk.Facts("SSA intervention", aim), desk.Line("Every schedule of this training takes this intervention. Impact Assessment changes it.")}
	if c.Opens("/priorities/ssa-mapping") {
		items = append(items, desk.Link("SSA Activity Mapping", "/priorities/ssa-mapping"))
	}
	if t.Universal {
		items = append(items, desk.Note("Universal training: every school that takes training may attend it, on top of the trainings its type is entitled to in the year.", "info"))
	}
	kept := "Kept on the training's history."
	switch {
	case t.Uses == 1:
		kept += " The 1 time this training is already scheduled keeps what it was scheduled with."
	case t.Uses > 1:
		kept += " The " + strconv.Itoa(t.Uses) + " times this training is already scheduled keep what they were scheduled with."
	}
	reason := text("reason", "Reason for the change", "", true, mostReason, "")
	reason.GetField().Help = kept
	indicator := text("ssa_indicator_label", "SSA intervention association", t.Indicator, false, mostAudience, "")
	indicator.GetField().Help = "The programme's own wording, shown beside the training when it is scheduled."
	return desk.Form("Edit "+t.Name, "", "Save training", append([]*desk.Item{text("name", "Training name", t.Name, true, mostName, "")}, append(items,
		text("training_category", "Training category", t.Category, false, 64, ""), indicator,
		text("target_audience", "Target audience", t.Audience, true, mostAudience, ""),
		desk.Area("description", "Description", t.Description, false, mostText, ""), reason)...)...), nil
}

func (s *Service) editTraining(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	t, err := courseOf(c)
	if err != nil {
		return none, err
	}
	reason := c.Values.Text("reason")
	if reason == "" {
		return none, desk.Refuse("Say why the training is changing.")
	}
	changed := []string{}
	for _, f := range []struct {
		column, name string
		value        *string
		most         int
	}{{"display_name", "name", &t.Name, mostName}, {"description", "description", &t.Description, mostText}, {"training_category", "training_category", &t.Category, 64},
		{"ssa_indicator_label", "ssa_indicator_label", &t.Indicator, mostAudience}, {"target_audience", "target_audience", &t.Audience, mostAudience}} {
		given, sent := c.Values[f.name]
		if !sent {
			continue
		}
		given = strings.TrimSpace(given)
		if len([]rune(given)) > f.most {
			return none, desk.Refuse("That text is longer than %d characters.", f.most)
		}
		switch f.column {
		case "display_name":
			if given == "" {
				return none, desk.Refuse("Give the training a name.")
			}
			var same bool
			if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM activity_catalogue_item WHERE upper(display_name) = upper($1) AND id <> $2)`, []any{given, t.ID}, &same); err != nil {
				return none, err
			}
			if same {
				return none, desk.Refuse("Another activity already has this name.")
			}
		case "target_audience":
			if given == "" {
				return none, desk.Refuse("Say who the training is for.")
			}
		}
		if *f.value != given {
			*f.value = given
			changed = append(changed, f.column)
		}
	}
	if len(changed) == 0 {
		return none, desk.Refuse("Nothing was changed.")
	}
	edited := append(slices.Clone(t.Edited), changed...)
	slices.Sort(edited)
	if _, err := c.Exec(`UPDATE activity_catalogue_item SET display_name = $2, description = $3, training_category = $4, ssa_indicator_label = $5, target_audience = $6,
  edited_fields = $7, updated_by = $8, updated_at = $9 WHERE id = $1`, t.ID, t.Name, t.Description, t.Category, t.Indicator, t.Audience, slices.Compact(edited), c.Person.UserID, c.Now); err != nil {
		return none, err
	}
	if slices.Contains(changed, "display_name") {
		if err := known(c, t.ID, t.Name); err != nil {
			return none, err
		}
	}
	return desk.Answer{Message: t.Name + " updated.", Redirect: catalogue.Path}, version(c, t.ID, reason)
}

// ── An activity's lifecycle ─────────────────────────────────────────────────

type listed struct {
	ID, Code, Name, Status, Workflow string
	Standard, Partner                bool
}

func listedAs(c *desk.Call, column, value string) (listed, error) {
	lock := ""
	if c.Tx() != nil {
		lock = " FOR UPDATE"
	}
	rows, err := desk.Rows[listed](c, `SELECT id, stable_code, display_name, status, workflow_kind, standard_support, partner_delivery_allowed FROM activity_catalogue_item WHERE `+column+` = $1`+lock, value)
	if err != nil {
		return listed{}, err
	}
	if len(rows) == 0 {
		return listed{}, desk.Refuse("Choose an activity from the catalogue.")
	}
	return rows[0], nil
}

func (s *Service) lifecycleDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	it, err := listedAs(c, "id", c.Args[0])
	if err != nil {
		return nil, err
	}
	return desk.Form("Change lifecycle", it.Name, "Save lifecycle",
		desk.Select("status", "New status", it.Status, true, desk.Choices(catalogue.Vocabulary().Statuses).Options("")),
		text("reason", "Lifecycle reason", "", true, mostLifecycle, "")), nil
}

func (s *Service) moveLifecycle(c *desk.Call) (desk.Answer, error) {
	none, to, reason := desk.Answer{}, c.Values.Text("status"), c.Values.Text("reason")
	if reason == "" {
		return none, desk.Refuse("A lifecycle change reason is required.")
	}
	it, err := listedAs(c, "id", c.Args[0])
	if err != nil {
		return none, err
	}
	words := desk.Choices(catalogue.Vocabulary().Statuses)
	if !words.Has(to) {
		return none, desk.Refuse("Unknown Catalogue lifecycle status.")
	}
	var used, covered bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM activity WHERE catalogue_item_id = $1), EXISTS (SELECT 1 FROM activity_catalogue_item
 WHERE standard_support AND status = 'active' AND workflow_kind = $2 AND id <> $1)`, []any{it.ID, it.Workflow}, &used, &covered); err != nil {
		return none, err
	}
	if to == "draft" && used {
		return none, desk.Refuse("A used Catalogue item cannot return to Draft.")
	}
	if to == "active" && it.Standard && covered {
		return none, desk.Refuse("Another active item is already the standard support for this kind of work.")
	}
	if _, err := c.Exec(`UPDATE activity_catalogue_item SET status = $2, updated_by = $3, updated_at = $4 WHERE id = $1`, it.ID, to, c.Person.UserID, c.Now); err != nil {
		return none, err
	}
	return desk.Answer{Message: it.Name + " is now " + words.Label(to) + ".", Redirect: catalogue.Path}, version(c, it.ID, reason)
}

// ── Mappings that wait for a person ─────────────────────────────────────────

type review struct {
	ID, Kind, Model, Record, Source string
	Candidates                      []string
}

func reviewOf(c *desk.Call) (review, error) {
	lock := ""
	if c.Tx() != nil {
		lock = " FOR UPDATE"
	}
	rows, err := desk.Rows[review](c, `SELECT id, review_kind, source_model, source_record_id, source_value, COALESCE(candidate_codes, '{}')::text[]
 FROM activity_catalogue_review_queue WHERE id = $1 AND status = 'needs_review'`+lock, c.Args[0])
	if err != nil {
		return review{}, err
	}
	if len(rows) == 0 {
		return review{}, desk.Refuse(desk.NoPage)
	}
	return rows[0], nil
}

func (s *Service) reviewDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	r, err := reviewOf(c)
	if err != nil {
		return nil, err
	}
	items, err := c.Pairs(`SELECT stable_code, stable_code || ' · ' || display_name FROM activity_catalogue_item ORDER BY display_name`)
	if err != nil {
		return nil, err
	}
	source := r.Source
	if source == "" {
		source = "(blank)"
	}
	return desk.Form("Resolve the catalogue mapping", words(r.Kind, r.Model+" #"+r.Record), "Resolve",
		desk.Facts("Source", source, "Candidates", orDash(strings.Join(r.Candidates, ", "))),
		desk.Select("stable_code", "Verified Catalogue item", "", true, items.Options("Choose the verified Catalogue item…")),
		text("resolution_note", "Correction rationale", "", true, mostLifecycle, "Required correction rationale and source checked")), nil
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func (s *Service) resolveReview(c *desk.Call) (desk.Answer, error) {
	none, note := desk.Answer{}, c.Values.Text("resolution_note")
	r, err := reviewOf(c)
	if err != nil {
		return none, err
	}
	it, err := listedAs(c, "stable_code", c.Values.Text("stable_code"))
	if err != nil {
		return none, err
	}
	if note == "" {
		return none, desk.Refuse("A resolution note is required.")
	}
	switch r.Model {
	case "activities.Activity":
		err = mapActivity(c, r.Record, it, note)
	case "partners.PartnerAssignment":
		if !it.Partner {
			return none, desk.Refuse("The selected Catalogue item disallows Partner delivery.")
		}
		var found int64
		found, err = c.Exec(`UPDATE partner_assignment p SET catalogue_item_id = i.id, assignment_mode = 'specific_activity', catalogue_snapshot = `+snapshot+`,
  expected_activity_type = i.workflow_kind, updated_at = $3 FROM activity_catalogue_item i WHERE i.id = $2 AND p.id = $1`, r.Record, it.ID, c.Now)
		if err == nil && found == 0 {
			return none, desk.Refuse("That record no longer exists.")
		}
	default:
		return none, desk.Refuse("This review type requires a dedicated correction workflow.")
	}
	if err != nil {
		return none, err
	}
	if _, err := c.Exec(`UPDATE activity_catalogue_review_queue SET status = 'resolved', resolution_note = $2, resolved_by = $3, resolved_at = $4, updated_at = $4 WHERE id = $1`,
		r.ID, note, c.Person.UserID, c.Now); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Mapped to " + it.Name + ".", Redirect: catalogue.Path},
		c.AuditRow(desk.Row{Action: "activity_catalogue_review_resolved", Kind: "ActivityCatalogueReviewQueue", ID: r.ID, Actor: c.Person.UserID, NoRole: true, Reason: note,
			Payload: map[string]any{"sourceModel": r.Model, "sourceRecordId": r.Record, "stableCode": it.Code}})
}

// aimOf is resolve_activity_intervention for recorded work: the
// intervention an activity of this item records.
func aimOf(c *desk.Call, item, asked, source string, follows bool) (string, error) {
	rows, err := c.Pairs(`SELECT mapping_mode, COALESCE(intervention, '') FROM activity_intervention_mapping WHERE catalogue_item_id = $1 AND active
 ORDER BY is_primary DESC, priority, id`, item)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "", desk.Refuse("This Catalogue item has no active intervention mapping.")
	}
	valid := asked == "" || desk.Choices(catalogue.Vocabulary().Interventions).Has(asked)
	const canonical = "Choose a valid canonical SSA intervention."
	switch rows[0][0] {
	case "administrative", "ssa_completion_prerequisite":
		return "", nil
	case "inherit_from_source_activity":
		switch {
		case follows && source == "":
			return "", desk.Refuse("The selected source Activity has no intervention to inherit. Choose a valid source Training or ask IA to repair its mapping.")
		case follows:
			return source, nil
		case asked == "":
			return "", desk.Refuse("Choose the Training or support Activity being followed up, or select one current unresolved SSA intervention.")
		}
	}
	if !valid {
		return "", desk.Refuse(canonical)
	}
	if asked != "" || rows[0][0] == "any_ssa_intervention" {
		return asked, nil
	}
	var primary bool
	if _, err := c.One(`SELECT is_primary FROM activity_intervention_mapping WHERE catalogue_item_id = $1 AND active ORDER BY is_primary DESC, priority, id LIMIT 1`, []any{item}, &primary); err != nil {
		return "", err
	}
	if primary && rows[0][1] != "" {
		return rows[0][1], nil
	}
	named := []string{}
	for _, m := range rows {
		if m[1] != "" {
			named = append(named, m[1])
		}
	}
	slices.Sort(named)
	if len(named) == 0 {
		return "", nil
	}
	return named[0], nil
}

// mapActivity is apply_catalogue_snapshot for an activity recorded before
// the catalogue knew it.
func mapActivity(c *desk.Call, id string, it listed, note string) error {
	var asked, follows, inherited, record, state string
	found, err := c.One(`SELECT COALESCE(a.focus_intervention, ''), COALESCE(f.id, ''), COALESCE(NULLIF(f.focus_intervention, ''), f.purpose_intervention, ''),
  COALESCE(r.id, ''), COALESCE(r.verification_status, '')
 FROM activity a LEFT JOIN activity f ON f.id = a.follow_up_of_activity_id LEFT JOIN ssa_record r ON r.id = f.source_ssa_id WHERE a.id = $1`,
		[]any{id}, &asked, &follows, &inherited, &record, &state)
	if err != nil {
		return err
	}
	if !found {
		return desk.Refuse("That record no longer exists.")
	}
	aim, err := aimOf(c, it.ID, asked, inherited, follows != "")
	if err != nil {
		return err
	}
	var has bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM activity_catalogue_version WHERE catalogue_item_id = $1)`, []any{it.ID}, &has); err != nil {
		return err
	}
	if !has {
		if err := version(c, it.ID, "Version established when first scheduled."); err != nil {
			return err
		}
	}
	changes := map[string]any{"intervention": aim, "override_reason": note, "recommendation_reason": "Authorized historical Catalogue review."}
	if record != "" {
		changes["source_ssa_id"], changes["source_ssa_verification_state"], changes["source_score"] = record, state, nil
		var score float64
		if scored, err := c.One(`SELECT score::float8 FROM ssa_score WHERE ssa_record_id = $1 AND intervention = $2 LIMIT 1`, []any{record, aim}, &score); err != nil {
			return err
		} else if scored {
			band, _ := schooldirectory.SSABand(score)
			changes["source_score"], changes["source_classification"] = score, band
		}
	}
	_, err = c.Exec(`SELECT gateway_desk.map_activity($1, $2, $3, $4)`, id, it.ID, changes, c.Now)
	return err
}
