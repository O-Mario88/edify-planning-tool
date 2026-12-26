package targetdesk

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pydecimal"
)

// Priority Setting (apps.hr.priority_services): a year's priorities and the
// milestones under them, defined by one person and approved by another.

const (
	settingPage    = "/strategic-priorities"
	milestoneKind  = "PriorityMilestone"
	editRight      = "strategicPriorities.edit"
	approveRight   = "strategicPriorities.approve"
	allocateRight  = "strategicPriorities.allocate"
	defineRight    = "milestones.define"
	divideRight    = "milestones.allocate"
	nonScoreable   = "non_scoreable"
	fieldCascade   = "field_cascade"
	defined        = "defined"
	approved       = "approved"
	missingFigure  = "That milestone no longer exists."
	deniedPriority = "Strategic priority access denied."
	mostFigures    = 255
)

var (
	methods = desk.Choices{{fieldCascade, "Field cascade (IA → PL → CCEO)"}, {"specialist", "Project / specialist team"},
		{"country_owned", "Country-owned (CD/IA/country office)"}, {nonScoreable, "Non-scoreable / pending definition"}}
	measures = desk.Choices{{"count", "Count"}, {"percentage", "Percentage"}, {"currency", "Currency"}, {"date", "Date"}, {"boolean", "Boolean"},
		{"ratio", "Ratio"}, {"score", "Score"}, {"composite", "Composite"}, {"manual_assessment", "Manual assessment"}}
	sources = desk.Choices{{"school_directory", "School Directory"}, {"core_school", "Core School"}, {"ssa", "SSA"}, {"activity_catalogue", "Activity Catalogue"},
		{"special_project", "Special Project"}, {"partner", "Partner"}, {"loan_or_capital", "Loan or Capital"}, {"finance", "Finance"},
		{"professional_development", "Professional Development"}, {"leave_or_hr", "Leave or HR"}, {"manual_evidence", "Manual Evidence"},
		{"external_system", "External System"}}
	definitionNames = desk.Choices{{"needs_definition", "Needs definition"}, {defined, "Defined"}, {approved, "Approved"}}
)

// milestone is an hr_priority_milestone row with its priority's facts.
type milestone struct {
	ID, Code, Title, Source, Measure         string
	Target, Core, Client                     *string
	Unit                                     string
	Participants                             *int
	Method                                   string
	Due                                      *time.Time
	Undefined                                bool
	Status, Metric, MetricKey, Service       string
	Active, Unconfirmed                      bool
	Version                                  int
	Roles, Projects, Countries               []string
	Recurrence                               *string
	Priority                                 string
	PriorityCode                             *string
	PriorityTitle, PriorityStatus, FY, Level string
	Country                                  *string
	Denominator, Note                        string
}

const milestoneSQL = `SELECT m.id, m.code, m.title, m.source_text, m.measurement_type, m.target_value::text, m.core_target::text, m.client_target::text,
  m.target_unit, m.participants_per_school, m.allocation_method, m.due_date, m.requires_definition, m.definition_status,
  COALESCE(m.metric_definition_id, ''), COALESCE(d.metric_key, ''), COALESCE(d.canonical_service, ''), m.active, m.needs_confirmation, m.version,
  ARRAY(SELECT jsonb_array_elements_text(m.role_applicability)), ARRAY(SELECT jsonb_array_elements_text(m.project_applicability)),
  ARRAY(SELECT jsonb_array_elements_text(m.country_applicability)), m.recurrence_per_month::text, p.id, p.code, p.title, p.status, p.fy, p.level,
  p.country_id, m.denominator_definition, m.confirmation_note
 FROM hr_priority_milestone m JOIN hr_strategic_priority p ON p.id = m.priority_id
 LEFT JOIN hr_milestone_metric_definition d ON d.id = m.metric_definition_id WHERE `

func milestones(c *desk.Call, where string, args ...any) ([]milestone, error) {
	return desk.Rows[milestone](c, milestoneSQL+where, args...)
}

// milestoneOf is one milestone; lock keeps it for the save.
func milestoneOf(c *desk.Call, id string, lock bool) (*milestone, error) {
	where := "m.id = $1"
	if lock {
		where += " FOR UPDATE OF m"
	}
	rows, err := milestones(c, where, id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse(missingFigure)
	}
	return &rows[0], nil
}

func priorityRoutes() []desk.Route {
	one, group := settingPage+"/milestones/([^/]+)/", settingPage+"/priorities/([^/]+)/"
	may := func(rights ...string) func(*desk.Call) error {
		return func(c *desk.Call) error {
			for _, r := range rights {
				if !c.May(r) {
					return desk.Refuse(deniedPriority)
				}
			}
			return nil
		}
	}
	route := func(path string, open func(*desk.Call) error, draw func(*desk.Call) (*screensv1.PageDrawer, error), save func(*desk.Call) (desk.Answer, error)) desk.Route {
		return desk.Route{Path: path, Gate: settingPage, Drawer: checked(open, draw), Save: allowed(open, save)}
	}
	return []desk.Route{
		route(one+"edit", may(editRight), editDrawer, editTargets),
		route(one+"define", may(defineRight), defineDrawer, define),
		route(one+"approve", may(approveRight), approveDrawer, approveDefinition),
		route(one+"allocate", may(divideRight, allocateRight), allocateDrawer, allocate),
		route(one+"remove", may(editRight), removeDrawer, removeMilestone),
		route(group+"remove", may(editRight), removeGroupDrawer, removePriority),
		route(settingPage+"/cycles/([^/]+)/approve", may(approveRight), cycleDrawer, approveCycle),
	}
}

func checked(open func(*desk.Call) error, draw func(*desk.Call) (*screensv1.PageDrawer, error)) func(*desk.Call) (*screensv1.PageDrawer, error) {
	return func(c *desk.Call) (*screensv1.PageDrawer, error) {
		if err := open(c); err != nil {
			return nil, err
		}
		return draw(c)
	}
}

func allowed(open func(*desk.Call) error, save func(*desk.Call) (desk.Answer, error)) func(*desk.Call) (desk.Answer, error) {
	return func(c *desk.Call) (desk.Answer, error) {
		if err := open(c); err != nil {
			return desk.Answer{}, err
		}
		return save(c)
	}
}

func backToSetting(message, fy string) desk.Answer {
	return desk.Answer{Message: message, Redirect: settingPage + "?fy=" + fy}
}

func q2(s *string) pydecimal.Decimal {
	if s == nil {
		return pydecimal.Zero().Quantize(-2)
	}
	d, err := pydecimal.Parse(strings.TrimSpace(*s))
	if err != nil {
		return pydecimal.Zero().Quantize(-2)
	}
	return d.Quantize(-2)
}

// figure is a stored number as the forms show it: no trailing zeros.
func figure(s *string) string {
	if s == nil {
		return ""
	}
	out := *s
	if strings.Contains(out, ".") {
		out = strings.TrimRight(strings.TrimRight(out, "0"), ".")
	}
	return out
}

// amount is a figure of a form to the cent; none when it is left empty.
func amount(raw, label string) (*string, error) {
	if raw = strings.TrimSpace(strings.ReplaceAll(raw, ",", "")); raw == "" {
		return nil, nil
	}
	d, err := pydecimal.Parse(raw)
	if err != nil {
		return nil, desk.Refuse("%s must be a number.", label)
	}
	if d = d.Quantize(-2); d.Sign() < 0 {
		return nil, desk.Refuse("%s cannot be negative.", label)
	}
	s := d.String()
	return &s, nil
}

func whole(raw, label string) (*int, error) {
	if raw = strings.TrimSpace(raw); raw == "" {
		return nil, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return nil, desk.Refuse("%s must be a whole number.", label)
	}
	if n < 0 {
		return nil, desk.Refuse("%s cannot be negative.", label)
	}
	return &n, nil
}

func dueDay(raw string) (*time.Time, error) {
	if raw == "" {
		return nil, nil
	}
	day, ok := desk.ISODay(raw)
	if !ok {
		return nil, desk.Refuse("Due date must be a date (YYYY-MM-DD).")
	}
	return &day, nil
}

func isoOf(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

func orNothing[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

// targets is milestone_targets: the figures an edit may change.
func (m *milestone) targets() map[string]any {
	var due any
	if m.Due != nil {
		due = isoOf(m.Due)
	}
	return map[string]any{"title": m.Title, "target_value": orNothing(m.Target), "target_unit": m.Unit, "core_target": orNothing(m.Core),
		"client_target": orNothing(m.Client), "participants_per_school": orNothing(m.Participants), "allocation_method": m.Method, "due_date": due}
}

func (m *milestone) published() bool { return m.PriorityStatus == published }

func (m *milestone) unlocked() error {
	if m.published() {
		return desk.Refuse("This priority is published and locked — changes to its milestones require an amendment, not a redefinition.")
	}
	return nil
}

func standing(c *desk.Call, id string) (all, locked int, err error) {
	_, err = c.One(`SELECT count(*), count(*) FILTER (WHERE status = 'approved') FROM hr_milestone_allocation WHERE milestone_id = $1`, []any{id}, &all, &locked)
	return all, locked, err
}

func number(name, label, value, placeholder string, required bool) *desk.Item {
	it := desk.Input("text", name, label, value, required)
	it.GetField().Placeholder = placeholder
	return it
}

func editDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, err := milestoneOf(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	people := ""
	if m.Participants != nil {
		people = strconv.Itoa(*m.Participants)
	}
	items := []*desk.Item{
		desk.Input("text", "title", "Milestone title", m.Title, true),
		number("targetValue", "Target value", figure(m.Target), "", false),
		number("targetUnit", "Target unit", m.Unit, "Schools, %, "+homecountry.Currency+"…", false),
		number("coreTarget", "Core schools share", figure(m.Core), "", false),
		number("clientTarget", "Client schools share", figure(m.Client), "", false),
		number("participantsPerSchool", "Participants per school", people, "", false),
		desk.Select("allocationMethod", "Allocation method", m.Method, false, methods.Options("Not set")),
		desk.Day("dueDate", "Due date", isoOf(m.Due), false, ""),
	}
	if m.published() {
		items = append(items, desk.Area("reason", "Reason for changing a published figure", "", true, 0, "This priority is published. Say why the figure is changing."))
	}
	_, locked, err := standing(c, m.ID)
	if err != nil {
		return nil, err
	}
	if locked > 0 {
		items = append(items, desk.Note(plural(int64(locked), "allocation")+" already distributed keep their figures until amended.", "warning"))
	}
	return desk.Form("Edit targets for "+m.Title, "FY"+m.FY+" · "+m.PriorityTitle, "Save targets", items...), nil
}

// editTargets is edit_milestone_targets.
func editTargets(c *desk.Call) (desk.Answer, error) {
	m, err := milestoneOf(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	name, before, reason := m.Title, m.targets(), c.Values.Text("reason")
	refuse := func(err error) (desk.Answer, error) {
		if words, ok := desk.Said(err); ok {
			return desk.Answer{}, desk.Refuse("%s", name+": "+words)
		}
		return desk.Answer{}, err
	}
	if m.published() && reason == "" {
		return refuse(desk.Refuse("This priority is published: say why the figure is changing. The reason is recorded against the change."))
	}
	if m.Title = clip(c.Values.Text("title"), mostFigures); m.Title == "" {
		return refuse(desk.Refuse("A milestone needs a title."))
	}
	if m.Target, err = amount(c.Values.Text("targetValue"), "Target"); err != nil {
		return refuse(err)
	}
	m.Unit = clip(c.Values.Text("targetUnit"), 64)
	if m.Core, err = amount(c.Values.Text("coreTarget"), "Core target"); err != nil {
		return refuse(err)
	}
	if m.Client, err = amount(c.Values.Text("clientTarget"), "Client target"); err != nil {
		return refuse(err)
	}
	if m.Participants, err = whole(c.Values.Text("participantsPerSchool"), "Participants per school"); err != nil {
		return refuse(err)
	}
	if m.Method = c.Values.Text("allocationMethod"); m.Method != "" && !methods.Has(m.Method) {
		return refuse(desk.Refuse("Unknown allocation method."))
	}
	if m.Due, err = dueDay(c.Values.Text("dueDate")); err != nil {
		return refuse(err)
	}
	if m.Method != nonScoreable && q2(m.Target).Sign() <= 0 {
		return refuse(desk.Refuse("Target must be greater than zero — or mark the milestone non-scoreable to keep it without a figure."))
	}
	if m.Target != nil && q2(m.Core).Add(q2(m.Client)).Cmp(q2(m.Target)) > 0 {
		return refuse(desk.Refuse("Core and Client are shares of the target: together they cannot exceed it."))
	}
	after, changed := m.targets(), []string{}
	for _, k := range slices.Sorted(maps.Keys(after)) {
		if after[k] != before[k] {
			changed = append(changed, k)
		}
	}
	if len(changed) == 0 {
		return refuse(desk.Refuse("Nothing changed — the figures are as they were."))
	}
	if _, err := c.Exec(`UPDATE hr_priority_milestone SET title = $2, target_value = $3::numeric, target_unit = $4, core_target = $5::numeric,
  client_target = $6::numeric, participants_per_school = $7, allocation_method = $8, due_date = $9, version = version + 1, updated_at = $10 WHERE id = $1`,
		m.ID, m.Title, m.Target, m.Unit, m.Core, m.Client, m.Participants, m.Method, m.Due, c.Now); err != nil {
		return desk.Answer{}, err
	}
	all, locked, err := standing(c, m.ID)
	if err != nil {
		return desk.Answer{}, err
	}
	return backToSetting(m.Title+": targets saved.", m.FY), c.Audit("priorities.milestone.targets_edited", milestoneKind, m.ID, map[string]any{
		"version": m.Version + 1, "priority_id": m.Priority, "priority_code": orNothing(m.PriorityCode), "priority_status": m.PriorityStatus, "fy": m.FY,
		"code": m.Code, "changed": changed, "before": before, "after": after, "reason": reason, "allocations": all, "approved_allocations": locked})
}

func defineDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, err := milestoneOf(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	if err := m.unlocked(); err != nil {
		return nil, err
	}
	return desk.Form("Define "+m.Title, m.Source, "Save definition for approval",
		desk.Input("text", "canonicalTitle", "Canonical title", m.Title, true),
		number("metricKey", "Metric key", m.MetricKey, "stable_metric_key", true),
		desk.Select("measurementType", "Measurement type", m.Measure, true, measures.Options("Choose how it is measured")),
		number("targetValue", "Target value", figure(m.Target), "", true),
		number("targetUnit", "Target unit", m.Unit, "Schools, %, "+homecountry.Currency+"…", true),
		desk.Select("dataSource", "Progress source", "", true, sources.Options("Choose where progress is read")),
		number("canonicalService", "Canonical service", m.Service, "apps.domain.service.function", true),
		number("qualityGate", "Quality gate", "", "Verified or approved state", true),
		desk.Day("dueDate", "Due date", isoOf(m.Due), true, ""),
		desk.Input("text", "responsibleRoles", "Responsible roles", strings.Join(m.Roles, ", "), true),
		desk.Area("denominatorDefinition", "Denominator definition", "", false, 0, "Required for percentages and ratios"),
	), nil
}

// metric is a shared metric definition as the audit records it.
type metric struct{ Key, Label, Service, Numerator, Denominator, Dates, Counting, Gate string }

func (m metric) facts() map[string]any {
	return map[string]any{"metric_key": m.Key, "canonical_label": m.Label, "canonical_service": m.Service, "numerator": m.Numerator,
		"denominator": m.Denominator, "date_basis": m.Dates, "counting_basis": m.Counting, "quality_gate": m.Gate}
}

// define is define_milestone.
func define(c *desk.Call) (desk.Answer, error) {
	m, err := milestoneOf(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := m.unlocked(); err != nil {
		return desk.Answer{}, err
	}
	v, missing := c.Values, []string{}
	for _, need := range [][2]string{{"canonicalTitle", "Canonical title"}, {"metricKey", "Metric key"}, {"measurementType", "Measurement type"},
		{"targetValue", "Target"}, {"targetUnit", "Unit"}, {"dataSource", "Data source"}, {"canonicalService", "Canonical service"},
		{"qualityGate", "Quality gate"}, {"dueDate", "Due date"}} {
		if v.Text(need[0]) == "" {
			missing = append(missing, need[1])
		}
	}
	roles := []string{}
	for _, r := range strings.Split(v.Text("responsibleRoles"), ",") {
		if r = strings.TrimSpace(r); r != "" {
			roles = append(roles, r)
		}
	}
	if len(roles) == 0 {
		missing = append(missing, "Responsible roles")
	}
	if len(missing) > 0 {
		return desk.Answer{}, desk.Refuse("%s", "Definition is incomplete: "+strings.Join(missing, ", ")+".")
	}
	target, err := pydecimal.Parse(v.Text("targetValue"))
	if err != nil {
		return desk.Answer{}, desk.Refuse("Target must be numeric.")
	}
	if target.Sign() <= 0 {
		return desk.Answer{}, desk.Refuse("Target must be greater than zero.")
	}
	measure, source := v.Text("measurementType"), v.Text("dataSource")
	if !measures.Has(measure) {
		return desk.Answer{}, desk.Refuse("Choose how the milestone is measured.")
	}
	if !sources.Has(source) {
		return desk.Answer{}, desk.Refuse("Choose where progress is read.")
	}
	denominator := v.Text("denominatorDefinition")
	if rate(measure) && denominator == "" {
		return desk.Answer{}, desk.Refuse("Percentage and ratio milestones require a denominator.")
	}
	due, err := dueDay(v.Text("dueDate"))
	if err != nil {
		return desk.Answer{}, err
	}
	key := v.Text("metricKey")
	was, err := desk.Rows[metric](c, `SELECT metric_key, canonical_label, canonical_service, numerator_definition, denominator_definition, date_basis,
  counting_basis, quality_gate FROM hr_milestone_metric_definition WHERE metric_key = $1 FOR UPDATE`, key)
	if err != nil {
		return desk.Answer{}, err
	}
	before := map[string]any{}
	if len(was) > 0 {
		before = was[0].facts()
	}
	now := metric{Key: key, Label: v.Text("canonicalTitle"), Service: v.Text("canonicalService"), Denominator: denominator, Gate: v.Text("qualityGate")}
	var id string
	if _, err := c.One(`INSERT INTO hr_milestone_metric_definition (created_at, updated_at, id, metric_key, canonical_label, description, source_models,
  canonical_service, numerator_definition, denominator_definition, included_states, excluded_states, date_basis, financial_year_basis, counting_basis,
  quality_gate, rounding_rule, null_behavior, provisional_behavior, verified_behavior)
 VALUES ($1, $1, $2, $3, $4, '', jsonb_build_array($5::text), $6, '', $7, '[]', '[]', '', 'Operational FY', '', $8, 'Whole units', 'Zero', 'Exclude', 'Include')
 ON CONFLICT (metric_key) DO UPDATE SET updated_at = EXCLUDED.updated_at, canonical_label = EXCLUDED.canonical_label, description = '',
  source_models = EXCLUDED.source_models, canonical_service = EXCLUDED.canonical_service, numerator_definition = '',
  denominator_definition = EXCLUDED.denominator_definition, included_states = '[]', excluded_states = '[]', date_basis = '',
  financial_year_basis = EXCLUDED.financial_year_basis, counting_basis = '', quality_gate = EXCLUDED.quality_gate, rounding_rule = EXCLUDED.rounding_rule,
  null_behavior = EXCLUDED.null_behavior, provisional_behavior = EXCLUDED.provisional_behavior, verified_behavior = EXCLUDED.verified_behavior
 RETURNING id`, []any{c.Now, cuid.New(), key, now.Label, source, now.Service, denominator, now.Gate}, &id); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE hr_priority_milestone SET title = $2, measurement_type = $3, progress_source = $4, metric_definition_id = $5,
  target_value = $6::numeric, target_unit = $7, denominator_definition = $8, quality_gate = $9, role_applicability = to_jsonb($10::text[]), due_date = $11,
  requires_definition = false, definition_status = 'defined', active = false, version = version + 1, updated_at = $12 WHERE id = $1`,
		m.ID, now.Label, measure, source, id, target.String(), v.Text("targetUnit"), denominator, now.Gate, roles, due, c.Now); err != nil {
		return desk.Answer{}, err
	}
	shared := 0
	if _, err := c.One(`SELECT count(*) FROM hr_priority_milestone WHERE metric_definition_id = $1 AND id <> $2`, []any{id, m.ID}, &shared); err != nil {
		return desk.Answer{}, err
	}
	return backToSetting(now.Label+": definition saved for approval.", m.FY), c.Audit("priorities.milestone.defined", milestoneKind, m.ID,
		map[string]any{"version": m.Version + 1, "before": before, "after": now.facts(), "shared_with_milestones": shared})
}

func approveDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, err := milestoneOf(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	return desk.Form("Approve definition", m.Title, "Approve definition",
		desk.Facts("Measured as", measures.Label(m.Measure), "Target", strings.TrimSpace(figure(m.Target)+" "+m.Unit), "Metric", m.MetricKey, "Due", desk.DayText(m.Due)),
		desk.Line("The milestone becomes active and its target can be allocated.")), nil
}

// approveDefinition is approve_milestone.
func approveDefinition(c *desk.Call) (desk.Answer, error) {
	m, err := milestoneOf(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := m.unlocked(); err != nil {
		return desk.Answer{}, err
	}
	if m.Undefined || m.Status != defined || m.Metric == "" || q2(m.Target).Sign() == 0 || m.Due == nil || len(m.Roles) == 0 {
		return desk.Answer{}, desk.Refuse("Only a complete, defined milestone may be approved.")
	}
	definer := ""
	if _, err := c.One(`SELECT COALESCE(actor_id, '') FROM audit_log WHERE action = 'priorities.milestone.defined' AND subject_kind = $1 AND subject_id = $2
 ORDER BY created_at DESC LIMIT 1`, []any{milestoneKind, m.ID}, &definer); err != nil {
		return desk.Answer{}, err
	}
	if definer == c.Person.UserID {
		return desk.Answer{}, desk.Refuse("You defined this milestone, so someone else approves its definition.")
	}
	if _, err := c.Exec(`UPDATE hr_priority_milestone SET definition_status = 'approved', active = true, updated_at = $2 WHERE id = $1`, m.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return backToSetting(m.Title+": definition approved.", m.FY),
		c.Audit("priorities.milestone.approved", milestoneKind, m.ID, map[string]any{"version": m.Version, "defined_by": definer})
}

func removeDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, err := milestoneOf(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	return desk.Form("Remove "+m.Title+" from FY"+m.FY+"?", m.PriorityTitle, "Remove from FY"+m.FY,
		desk.Line("It leaves this year's priority set for good, with its source wording kept in the audit trail. A milestone with targets already distributed cannot be removed."),
		desk.Area("reason", "Why this milestone is not being worked on this FY", "", true, 0, "")), nil
}

// dependants is milestone_dependants.
func dependants(c *desk.Call, id string) ([]string, error) {
	var given, phased, credited int64
	if _, err := c.One(`SELECT (SELECT count(*) FROM hr_milestone_allocation WHERE milestone_id = $1), (SELECT count(*) FROM hr_milestone_period_target WHERE milestone_id = $1),
  (SELECT count(*) FROM hr_milestone_progress_credit x JOIN hr_milestone_activity_rule r ON r.id = x.rule_id WHERE r.milestone_id = $1)`,
		[]any{id}, &given, &phased, &credited); err != nil {
		return nil, err
	}
	out := []string{}
	if given > 0 {
		out = append(out, fmt.Sprintf("%s already distributed", counted(given, "allocation")))
	}
	if phased > 0 {
		out = append(out, counted(phased, "phased period target"))
	}
	if credited > 0 {
		out = append(out, counted(credited, "progress credit"))
	}
	return out, nil
}

func counted(n int64, one string) string {
	if n != 1 {
		one += "s"
	}
	return strconv.FormatInt(n, 10) + " " + one
}

func (m *milestone) snapshot() map[string]any {
	var key any
	if m.MetricKey != "" {
		key = m.MetricKey
	}
	return map[string]any{"milestone_id": m.ID, "code": m.Code, "title": m.Title, "fy": m.FY, "level": m.Level, "country_id": orNothing(m.Country),
		"priority_id": m.Priority, "priority_code": orNothing(m.PriorityCode), "priority_title": m.PriorityTitle, "priority_status": m.PriorityStatus,
		"source_text": m.Source, "measurement_type": m.Measure, "definition_status": m.Status, "metric_key": key, "version": m.Version, "targets": m.targets()}
}

// drop deletes milestones, what hangs from them, and the links to them.
func drop(c *desk.Call, ids []string) error {
	for _, sql := range []string{
		`UPDATE hr_priority_import_row SET imported_milestone_id = NULL WHERE imported_milestone_id = ANY($1)`,
		`UPDATE hr_extra_assignment SET linked_milestone_id = NULL WHERE linked_milestone_id = ANY($1)`,
		`UPDATE cce_team_guidance SET milestone_id = NULL WHERE milestone_id = ANY($1)`,
		`DELETE FROM hr_milestone_target_component WHERE milestone_id = ANY($1)`,
		`DELETE FROM hr_milestone_activity_rule WHERE milestone_id = ANY($1)`,
		`DELETE FROM hr_priority_milestone WHERE id = ANY($1)`,
	} {
		if _, err := c.Exec(sql, ids); err != nil {
			return err
		}
	}
	return nil
}

// removeMilestone is remove_milestone.
func removeMilestone(c *desk.Call) (desk.Answer, error) {
	reason := c.Values.Text("reason")
	if reason == "" {
		return desk.Answer{}, desk.Refuse("Say why this milestone is leaving the FY. The reason is recorded with the change.")
	}
	m, err := milestoneOf(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	held, err := dependants(c, m.ID)
	if err != nil {
		return desk.Answer{}, err
	}
	if len(held) > 0 {
		return desk.Answer{}, desk.Refuse("%s", m.Title+" has "+strings.Join(held, ", ")+
			". Withdraw them first — a milestone with distributed targets cannot be removed from the FY.")
	}
	if err := drop(c, []string{m.ID}); err != nil {
		return desk.Answer{}, err
	}
	record := m.snapshot()
	record["reason"] = reason
	return backToSetting(m.Title+" removed from FY"+m.FY+".", m.FY), c.Audit("priorities.milestone.removed", milestoneKind, m.ID, record)
}

// priority is an hr_strategic_priority row.
type priority struct {
	ID               string
	Code             *string
	Title, FY, Level string
	Country          *string
	Status           string
	Cycle            *string
	Version          int
	Purpose          string
	Min, Max         int
}

func priorityOf(c *desk.Call, id, lock string) (*priority, error) {
	rows, err := desk.Rows[priority](c, `SELECT id, code, title, fy, level, country_id, status, cycle_id, version, strategic_purpose, weight_min, weight_max
 FROM hr_strategic_priority WHERE id = $1`+lock, id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse("That priority no longer exists.")
	}
	return &rows[0], nil
}

func removeGroupDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	p, err := priorityOf(c, c.Args[0], "")
	if err != nil {
		return nil, err
	}
	n := int64(0)
	if _, err := c.One(`SELECT count(*) FROM hr_priority_milestone WHERE priority_id = $1`, []any{p.ID}, &n); err != nil {
		return nil, err
	}
	return desk.Form("Remove "+p.Title+" from FY"+p.FY+"?", "", "Remove from FY"+p.FY,
		desk.Line("For a priority the country will not work on this FY. Its "+counted(n, "milestone")+
			" leave with it; the audit trail keeps what they said. A group with targets already distributed cannot be removed."),
		desk.Area("reason", "Why this priority is not being worked on this FY", "", true, 0, "")), nil
}

// roleRule is what a priority asks of a role.
type roleRule struct {
	Role, Accountability string
	Metric               *string
	Weight               *int
}

// removePriority is remove_priority.
func removePriority(c *desk.Call) (desk.Answer, error) {
	reason := c.Values.Text("reason")
	if reason == "" {
		return desk.Answer{}, desk.Refuse("Say why this priority is leaving the FY. The reason is recorded with the change.")
	}
	p, err := priorityOf(c, c.Args[0], " FOR UPDATE")
	if err != nil {
		return desk.Answer{}, err
	}
	list, err := milestones(c, "m.priority_id = $1 ORDER BY m.source_order, m.created_at, m.id", p.ID)
	if err != nil {
		return desk.Answer{}, err
	}
	blocked, ids, brief := []string{}, []string{}, []any{}
	for i := range list {
		m := &list[i]
		held, err := dependants(c, m.ID)
		if err != nil {
			return desk.Answer{}, err
		}
		if len(held) > 0 {
			blocked = append(blocked, m.Title+" ("+strings.Join(held, ", ")+")")
		}
		ids = append(ids, m.ID)
		brief = append(brief, map[string]any{"milestone_id": m.ID, "code": m.Code, "title": m.Title, "targets": m.targets()})
	}
	if len(blocked) > 0 {
		return desk.Answer{}, desk.Refuse("%s", p.Title+" cannot be removed from FY"+p.FY+": "+strings.Join(blocked, "; ")+
			". Withdraw those first — a priority with distributed targets stays in the FY.")
	}
	held, err := desk.Rows[roleRule](c, `SELECT role, accountability, metric_key, default_weight::int FROM hr_strategic_priority_role_rule WHERE priority_id = $1`, p.ID)
	if err != nil {
		return desk.Answer{}, err
	}
	roleRules := []any{}
	for _, r := range held {
		roleRules = append(roleRules, map[string]any{"role": r.Role, "accountability": r.Accountability, "metric_key": orNothing(r.Metric), "default_weight": orNothing(r.Weight)})
	}
	if err := drop(c, ids); err != nil {
		return desk.Answer{}, err
	}
	for _, sql := range []string{
		`UPDATE hr_strategic_priority SET parent_id = NULL WHERE parent_id = $1`,
		`UPDATE hr_extra_assignment SET linked_priority_id = NULL WHERE linked_priority_id = $1`,
		`UPDATE cce_team_guidance SET priority_id = NULL WHERE priority_id = $1`,
		`DELETE FROM hr_strategic_priority_role_rule WHERE priority_id = $1`,
		`DELETE FROM hr_strategic_priority WHERE id = $1`,
	} {
		if _, err := c.Exec(sql, p.ID); err != nil {
			return desk.Answer{}, err
		}
	}
	for i := range list {
		record := list[i].snapshot()
		record["reason"], record["removed_with_priority"] = reason, p.ID
		if err := c.Audit("priorities.milestone.removed", milestoneKind, list[i].ID, record); err != nil {
			return desk.Answer{}, err
		}
	}
	return backToSetting(p.Title+" removed from FY"+p.FY+" with its "+counted(int64(len(list)), "milestone")+".", p.FY),
		c.Audit("priorities.priority.removed", "StrategicPriority", p.ID, map[string]any{"priority_id": p.ID, "code": orNothing(p.Code), "title": p.Title,
			"fy": p.FY, "level": p.Level, "country_id": orNothing(p.Country), "status": p.Status, "cycle_id": orNothing(p.Cycle), "version": p.Version,
			"strategic_purpose": p.Purpose, "weight_min": p.Min, "weight_max": p.Max, "milestones": brief, "role_rules": roleRules, "reason": reason})
}

func cycleDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	year, err := yearOfCycle(c, "")
	if err != nil {
		return nil, err
	}
	return desk.Confirm("Approve FY"+year+" cycle", "", "Every active milestone must already be approved. The year's priorities are locked when you approve.",
		"Approve FY"+year+" cycle")(c)
}

func yearOfCycle(c *desk.Call, lock string) (string, error) {
	year := ""
	found, err := c.One(`SELECT financial_year FROM hr_strategic_priority_cycle WHERE id = $1`+lock, []any{c.Args[0]}, &year)
	if err == nil && !found {
		err = desk.Refuse("That priority cycle no longer exists.")
	}
	return year, err
}

// approveCycle is approve_cycle.
func approveCycle(c *desk.Call) (desk.Answer, error) {
	year, err := yearOfCycle(c, " FOR UPDATE")
	if err != nil {
		return desk.Answer{}, err
	}
	var priorities, invalid int
	if _, err := c.One(`SELECT count(DISTINCT p.id), count(m.id) FILTER (WHERE m.active AND m.definition_status <> 'approved')
 FROM hr_strategic_priority p LEFT JOIN hr_priority_milestone m ON m.priority_id = p.id WHERE p.cycle_id = $1`, []any{c.Args[0]}, &priorities, &invalid); err != nil {
		return desk.Answer{}, err
	}
	if priorities == 0 {
		return desk.Answer{}, desk.Refuse("A priority cycle cannot be approved without priorities.")
	}
	if invalid > 0 {
		return desk.Answer{}, desk.Refuse("Every active milestone must be approved.")
	}
	_, err = c.Exec(`UPDATE hr_strategic_priority_cycle SET status = 'approved', approved_at = $2, locked_at = $2, updated_by = $3, updated_at = $2 WHERE id = $1`,
		c.Args[0], c.Now, c.Person.UserID)
	return backToSetting("FY"+year+" cycle approved.", year), err
}
