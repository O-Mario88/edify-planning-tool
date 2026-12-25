package targetdesk

import (
	"errors"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iaframework"
)

// The measurement rules (apps.activity_catalogue.intervention_mapping): which
// SSA domain an activity is judged by, drafted by one Impact Assessment
// officer and published by a second.

const (
	mappingGate   = "/priorities/ssa-mapping"
	rulesTab      = "/ia/framework/?tab=rules"
	mappingRight  = "ssaActivityMapping.manage"
	mappingKind   = "ActivityInterventionMapping"
	onlyIA        = "Only Impact Assessment sets which SSA intervention an activity is measured against."
	noCatalogue   = "That activity is not in the catalogue."
	noRule        = "That measurement rule no longer exists."
	reviewAsked   = "ia.framework.review_requested"
	reviewDecided = "ia.framework.review_decided"
	primary       = "primary"
	secondary     = "secondary"
	fixedMode     = "fixed"
	anyMode       = "any_ssa_intervention"
	adminMode     = "administrative"
	draft         = "draft"
	inReview      = "in_review"
	published     = "published"
	improve       = "improve"
	bothUses      = "eligibility_and_outcome"
)

var (
	interventions = desk.Choices{{"christlike_behaviour", "Christlike Behaviour"}, {"exposure_to_word_of_god", "Exposure to the Word of God"},
		{"financial_health", "Financial Health"}, {"leadership", "Leadership"}, {"government_requirement", "Government Requirements"},
		{"learning_environment", "Learning Environment"}, {"teaching_environment", "Teacher's Environment"}, {"enrolment", "Enrolment"}}
	modes = desk.Choices{{fixedMode, "This activity names its SSA domain"}, {"multiple_allowed", "One of several named domains"},
		{anyMode, "The planner selects the domain"}}
	modeNames = desk.Choices{{fixedMode, "Fixed"}, {"multiple_allowed", "Multiple allowed"}, {"inherit_from_source_activity", "Inherit from source activity"},
		{anyMode, "Any SSA intervention (planner selects)"}, {"ssa_completion_prerequisite", "SSA completion prerequisite"}, {adminMode, "Administrative"}}
	relations = desk.Choices{{primary, "Primary intervention"}, {secondary, "Secondary intervention"}}
	uses      = desk.Choices{{"eligibility_only", "Eligibility only"}, {"outcome_only", "Outcome measurement only"}, {bothUses, "Eligibility and outcome"}}
	successes = desk.Choices{{improve, "Improve the score"}, {"maintain_strong", "Maintain a Strong score"}, {"prevent_decline", "Prevent decline"},
		{"close_compliance_gap", "Close a compliance gap"}}
	bands     = desk.Choices{{"Critical", "Critical"}, {"Warning", "Warning"}, {"Improving", "Improving"}, {"Strong", "Strong"}}
	ruleNames = desk.Choices{{draft, "Draft"}, {inReview, "In review"}, {published, "Published"}, {"superseded", "Superseded"}, {"retired", "Retired"}}
	noDomain  = []string{anyMode, "inherit_from_source_activity", "ssa_completion_prerequisite", adminMode}
	authors   = desk.Choices{{"seed", "Seed data"}, {"import", "Catalogue import"}, {"reference", "Reference data"}, {"impact_assessment", "Impact Assessment"}}
)

func (s *Service) ruleRoutes() []desk.Route {
	return []desk.Route{
		{Path: mappingGate + "/rules/([^/]+)/review", Gate: mappingGate, Drawer: s.reviewDrawer, Save: s.review},
		{Path: mappingGate + "/([^/]+)/drawer", Gate: mappingGate, Drawer: ruleDrawer, Save: s.saveRule},
		{Path: mappingGate + "/([^/]+)/history", Gate: mappingGate, Drawer: historyDrawer},
	}
}

// rule is an activity_intervention_mapping row.
type rule struct {
	ID, Item, Name, Domain, Mode, Relation, Use, Success, Note, Exempt, Status string
	Version                                                                    int
	Author, Submitter, Reviewer, Basis, ReviewNote, Why, Country               string
	Active                                                                     bool
	Bands                                                                      []string
	Min, Expected, Max                                                         *int
	Change                                                                     *string
	From, To                                                                   *time.Time
}

const ruleSQL = `SELECT m.id, m.catalogue_item_id, i.display_name, COALESCE(m.intervention, ''), m.mapping_mode, m.relationship, m.measurement_role,
  m.expected_direction, m.eligibility_note, m.not_ssa_measured_reason, m.status, m.version, m.authored_by, m.submitted_by, m.reviewed_by, m.review_basis,
  m.review_note, m.change_reason, m.country, m.active, COALESCE(m.eligible_bands, '{}')::text[], m.follow_up_min_days, m.follow_up_expected_days,
  m.follow_up_max_days, m.min_meaningful_change::text, m.effective_from, m.effective_to
 FROM activity_intervention_mapping m JOIN activity_catalogue_item i ON i.id = m.catalogue_item_id WHERE `

func readRules(c *desk.Call, where string, args ...any) ([]rule, error) {
	return desk.Rows[rule](c, ruleSQL+where, args...)
}

func firstRule(c *desk.Call, where string, args ...any) (*rule, error) {
	rows, err := readRules(c, where, args...)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// liveRule is _live_base.
func liveRule(c *desk.Call, item, relation, domain string) (*rule, error) {
	return firstRule(c, `m.catalogue_item_id = $1 AND m.active AND m.relationship = $2 AND ($2 = 'primary' OR COALESCE(m.intervention, '') = $3)
 ORDER BY m.is_primary DESC, m.priority LIMIT 1`, item, relation, domain)
}

// pendingRule is _pending_slot.
func pendingRule(c *desk.Call, item, relation, domain, lock string) (*rule, error) {
	return firstRule(c, `m.catalogue_item_id = $1 AND NOT m.active AND m.status IN ('draft', 'in_review') AND m.relationship = $2
  AND ($2 = 'primary' OR COALESCE(m.intervention, '') = $3) ORDER BY m.version DESC LIMIT 1`+lock, item, relation, domain)
}

const lockRule = " FOR UPDATE OF m"

// facts is rule_snapshot.
func (r *rule) facts() map[string]any {
	var domain, change any
	if r.Domain != "" {
		domain = r.Domain
	}
	if r.Change != nil {
		change = *r.Change
	}
	list := make([]any, 0, len(r.Bands))
	for _, b := range r.Bands {
		list = append(list, b)
	}
	days := func(p *int) any {
		if p == nil {
			return nil
		}
		return *p
	}
	return map[string]any{"intervention": domain, "mapping_mode": r.Mode, "relationship": r.Relation, "measurement_role": r.Use,
		"expected_direction": r.Success, "eligible_bands": list, "eligibility_note": r.Note, "follow_up_min_days": days(r.Min),
		"follow_up_expected_days": days(r.Expected), "follow_up_max_days": days(r.Max), "min_meaningful_change": change,
		"not_ssa_measured_reason": r.Exempt, "country": r.Country}
}

func (r *rule) audit(c *desk.Call, action string, payload map[string]any) error {
	all := map[string]any{"catalogue_item": r.Item, "version": r.Version, "status": r.Status}
	for k, v := range payload {
		all[k] = v
	}
	reason, _ := payload["reason"].(string)
	return c.AuditRow(desk.Row{Action: action, Kind: mappingKind, ID: r.ID, Reason: reason, Payload: all})
}

// state is framework.rule_state.
func (r *rule) state() string {
	switch {
	case slices.Contains([]string{"seed", "import", "reference"}, r.Author) && r.Status != published:
		return "Reference default – not yet reviewed by IA"
	case r.Status == draft && r.ReviewNote != "":
		return "Returned"
	}
	return ruleNames.Label(r.Status)
}

func (r *rule) domain() string {
	switch {
	case r.Exempt != "":
		return "Not measured by a score"
	case r.Domain != "":
		return interventions.Label(r.Domain)
	case r.Mode == anyMode:
		return "Planner selects"
	case r.Mode == "inherit_from_source_activity":
		return "Inherited from the source activity"
	case r.Mode == "ssa_completion_prerequisite":
		return "SSA completion (prerequisite)"
	}
	return "—"
}

func (r *rule) window() string {
	if r.Min == nil && r.Expected == nil && r.Max == nil {
		return "No window"
	}
	part := func(p *int) string {
		if p == nil {
			return "—"
		}
		return strconv.Itoa(*p)
	}
	return part(r.Min) + " / " + part(r.Expected) + " / " + part(r.Max) + " days"
}

func (r *rule) change() string {
	if r.Change == nil {
		return "Any change (no approved threshold)"
	}
	n := *r.Change
	if strings.Contains(n, ".") {
		n = strings.TrimRight(strings.TrimRight(n, "0"), ".")
	}
	return "±" + n
}

// described is _rule_facts, each label under a prefix.
func (r *rule) described(prefix string) []string {
	bands, scope := strings.Join(r.Bands, ", "), r.Country
	if bands == "" {
		bands = "Any band"
	}
	if scope == "" {
		scope = "All countries"
	}
	out := []string{}
	for _, f := range [][2]string{{"SSA domain", r.domain()}, {"Used for", uses.Label(r.Use)}, {"Success looks like", successes.Label(r.Success)},
		{"Schools it is for", bands}, {"Eligibility note", r.Note}, {"Follow-up window (earliest / expected / latest)", r.window()},
		{"Meaningful change", r.change()}, {"Scope", scope}} {
		if f[1] != "" {
			out = append(out, prefix+f[0], f[1])
		}
	}
	return out
}

func daysText(p *int) string {
	if p == nil {
		return ""
	}
	return strconv.Itoa(*p)
}

func names(c *desk.Call, ids ...string) (map[string]string, error) {
	pairs, err := c.Pairs(`SELECT id, COALESCE(name, '') FROM "user" WHERE id = ANY($1)`, ids)
	out := map[string]string{}
	for _, p := range pairs {
		out[p[0]] = p[1]
	}
	return out, err
}

// history are the item's versions, newest first, in words.
func history(c *desk.Call, item string) ([]string, error) {
	rows, err := readRules(c, `m.catalogue_item_id = $1 ORDER BY m.version DESC, m.created_at DESC`, item)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for _, r := range rows {
		ids = append(ids, r.Submitter, r.Reviewer)
	}
	who, err := names(c, ids...)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for i := range rows {
		r := &rows[i]
		dates := ""
		if r.From != nil {
			dates = " · from " + desk.DayText(r.From)
			if r.To != nil {
				dates += " to " + desk.DayText(r.To)
			}
		}
		author := who[r.Submitter]
		if author == "" {
			author = authors.Label(r.Author)
		}
		lines := []string{r.state() + dates, r.domain() + " · " + r.window() + " · " + r.change(), "Written by " + author}
		if by := who[r.Reviewer]; by != "" {
			basis := map[string]string{"peer_ia": "second IA officer", "cd_fallback": "Country Director acknowledgement"}[r.Basis]
			lines = append(lines, "Reviewed by "+by+" ("+basis+")")
		}
		if r.Why != "" {
			lines = append(lines, "Why: "+r.Why)
		}
		if r.ReviewNote != "" {
			lines = append(lines, "Review note: "+r.ReviewNote)
		}
		out = append(out, "v"+strconv.Itoa(r.Version), strings.Join(lines, "\n"))
	}
	return out, nil
}

func itemOf(c *desk.Call) (name, code string, err error) {
	ok, err := c.One(`SELECT display_name, COALESCE(stable_code, '') FROM activity_catalogue_item WHERE id = $1`, []any{c.Args[0]}, &name, &code)
	if err == nil && !ok {
		err = desk.Refuse(noCatalogue)
	}
	return name, code, err
}

func historyDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	name, _, err := itemOf(c)
	if err != nil {
		return nil, err
	}
	rows, err := history(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	body := desk.Lines(rows...)
	if len(rows) == 0 {
		body = desk.Line("No rule has been recorded for this activity.")
	}
	return desk.Informs("Rule history: "+name, "Superseded versions stay readable: enrolments measured under them keep them.", body), nil
}

func shown(it *desk.Item, name string, values ...string) *desk.Item {
	it.GetField().ShowWhen = []*screensv1.DrawerCondition{{Field: name, Values: values}}
	return it
}

func ruleDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if !c.May(mappingRight) {
		return nil, desk.Refuse(onlyIA)
	}
	name, code, err := itemOf(c)
	if err != nil {
		return nil, err
	}
	live, err := liveRule(c, c.Args[0], primary, "")
	if err != nil {
		return nil, err
	}
	pending, err := pendingRule(c, c.Args[0], primary, "", "")
	if err != nil {
		return nil, err
	}
	past, err := history(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	title := "Measurement rule for " + name
	facts := []string{"Live rule", "None — the activity needs a rule"}
	if live != nil {
		facts[1] = "v" + strconv.Itoa(live.Version) + " · " + live.state()
	}
	if pending != nil {
		facts = append(facts, "Working version", "v"+strconv.Itoa(pending.Version)+" · "+pending.state())
		if pending.ReviewNote != "" {
			facts = append(facts, "Review note", pending.ReviewNote)
		}
	}
	items := []*desk.Item{desk.Facts(facts...)}
	versions := []*desk.Item{}
	if len(past) > 0 {
		versions = append(versions, desk.Heading("Version history"), desk.Lines(past...))
	}
	if pending != nil && pending.Status == inReview {
		items = append(items, desk.Note("This version is with a reviewer. It can change again once they return it.", "info"))
		return desk.Informs(title, code, append(items, versions...)...), nil
	}
	now := &rule{Mode: fixedMode, Relation: primary, Use: bothUses, Success: improve}
	switch {
	case pending != nil:
		now = pending
	case live != nil:
		now = live
	}
	measured := "yes"
	if now.Exempt != "" {
		measured = "no"
	}
	why := ""
	if pending != nil {
		why = pending.Why
	}
	items = append(items, desk.Select("measured", "Is this activity measured by an SSA score?", measured, true,
		desk.Choices{{"yes", "Yes"}, {"no", "No: administrative, governance or internal work"}}.Options("")),
		shown(desk.Area("not_ssa_measured_reason", "Why it is not measured", now.Exempt, false, 0, ""), "measured", "no"))
	mode := desk.Select("mapping_mode", "How the SSA domain is chosen", now.Mode, false, modes.Options(""))
	mode.GetField().Help = "When the planner selects, the rule below applies to whichever domain they choose."
	if live != nil && slices.Contains(noDomain, live.Mode) && live.Mode != anyMode {
		mode = desk.Line(modeNames.Label(live.Mode) + " — set by catalogue governance and kept as it is.")
	} else {
		mode = shown(mode, "measured", "yes")
	}
	number := func(name, label, value, help string) *desk.Item {
		it := desk.Input("number", name, label, value, false)
		least := 0.0
		it.GetField().Min, it.GetField().Help = &least, help
		return shown(it, "measured", "yes")
	}
	relation := desk.Select("relationship", "Relationship", now.Relation, false, relations.Options(""))
	relation.GetField().Help = "One primary per activity. A second replaces the first when it is published."
	bandsField := desk.Checks("eligible_bands", "Which schools this is for", now.Bands, bands.Options(""))
	bandsField.GetField().Help = "Leave every band unticked where the work is not targeted by weakness."
	threshold := ""
	if now.Change != nil {
		threshold = *now.Change
	}
	change := number("min_meaningful_change", "Minimum meaningful change", threshold, "Leave empty unless Edify has approved a threshold; empty means any movement counts.")
	most, step := 10.0, 0.01
	change.GetField().Max, change.GetField().Step = &most, &step
	reason := desk.Area("change_reason", "What changed and why", why, false, 0, "")
	reason.GetField().Help = "Required to submit for review."
	items = append(items, mode,
		shown(desk.Select("intervention", "SSA intervention", now.Domain, false, interventions.Options("None — the planner or source activity names it")), "measured", "yes"),
		shown(relation, "measured", "yes"),
		shown(desk.Select("measurement_role", "This score is used for", now.Use, false, uses.Options("")), "measured", "yes"),
		shown(desk.Select("expected_direction", "Success looks like", now.Success, false, successes.Options("")), "measured", "yes"),
		shown(bandsField, "measured", "yes"),
		shown(desk.Area("eligibility_note", "Eligibility note", now.Note, false, 0, ""), "measured", "yes"),
		number("follow_up_min_days", "Earliest valid follow-up, days after delivery", daysText(now.Min), ""),
		number("follow_up_expected_days", "Expected follow-up, days after delivery", daysText(now.Expected), "Sets the date the follow-up is due."),
		number("follow_up_max_days", "Latest valid follow-up, days after delivery", daysText(now.Max), ""),
		change, reason,
		desk.Select("next", "When you save", "draft", true, desk.Choices{{"draft", "Save draft"}, {"submit", "Submit for review"}}.Options("")))
	return desk.Form(title, code, "Save", append(items, versions...)...), nil
}

// window is _validated_window.
func window(c *desk.Call) (low, mid, high *int, err error) {
	read := func(name string) *int {
		raw := c.Values.Text(name)
		if raw == "" || err != nil {
			return nil
		}
		n, bad := strconv.Atoi(raw)
		switch {
		case bad != nil:
			err = desk.Refuse("Follow-up windows are a number of days.")
		case n < 0:
			err = desk.Refuse("A follow-up window cannot be negative.")
		}
		return &n
	}
	low, mid, high = read("follow_up_min_days"), read("follow_up_expected_days"), read("follow_up_max_days")
	switch {
	case err != nil:
	case low != nil && high != nil && *low > *high:
		err = desk.Refuse("The earliest valid follow-up cannot fall after the latest one.")
	case mid != nil && ((low != nil && *mid < *low) || (high != nil && *mid > *high)):
		err = desk.Refuse("The expected follow-up has to fall inside the earliest and latest days.")
	}
	return low, mid, high, err
}

// threshold is _threshold.
func threshold(raw string) (*string, error) {
	if raw == "" {
		return nil, nil
	}
	n, ok := new(big.Rat).SetString(raw)
	if !ok || strings.Contains(raw, "/") {
		return nil, desk.Refuse("The minimum meaningful change is a number of points.")
	}
	if n.Sign() < 0 || n.Cmp(big.NewRat(10, 1)) > 0 {
		return nil, desk.Refuse("A meaningful change sits between 0 and 10 SSA points.")
	}
	return &raw, nil
}

func or(v, blank string) string {
	if v == "" {
		return blank
	}
	return v
}

// written is save_draft's reading of the form.
func written(c *desk.Call, item string) (*rule, error) {
	r := &rule{Item: item, Relation: or(c.Values.Text("relationship"), primary), Why: c.Values.Text("change_reason")}
	if !relations.Has(r.Relation) {
		return nil, desk.Refuse("Choose a primary or secondary relationship.")
	}
	posted, asked := c.Values.Text("intervention"), c.Values.Text("mapping_mode")
	base, err := liveRule(c, item, r.Relation, posted)
	if err != nil {
		return nil, err
	}
	switch {
	case asked != "" && !modes.Has(asked):
		return nil, desk.Refuse("Choose whether the activity names its intervention or the planner selects one.")
	case base != nil && base.Mode != adminMode && (asked == "" || !modes.Has(base.Mode)):
		r.Mode = base.Mode
	default:
		r.Mode = or(asked, fixedMode)
	}
	if slices.Contains(noDomain, r.Mode) {
		if r.Relation == secondary {
			return nil, desk.Refuse("A secondary intervention has to name the intervention.")
		}
	} else if r.Domain = posted; !interventions.Has(posted) {
		return nil, desk.Refuse("Choose one of the eight SSA interventions.")
	}
	r.Success, r.Use = or(c.Values.Text("expected_direction"), improve), or(c.Values.Text("measurement_role"), bothUses)
	if !successes.Has(r.Success) {
		return nil, desk.Refuse("Choose what success looks like for this activity.")
	}
	if !uses.Has(r.Use) {
		return nil, desk.Refuse("Choose what the score is used for.")
	}
	r.Bands = []string{}
	for _, b := range c.Values.List("eligible_bands") {
		if bands.Has(b) {
			r.Bands = append(r.Bands, b)
		}
	}
	if r.Min, r.Expected, r.Max, err = window(c); err != nil {
		return nil, err
	}
	r.Note = c.Values.Text("eligibility_note")
	r.Change, err = threshold(c.Values.Text("min_meaningful_change"))
	return r, err
}

// keepDraft is _write_draft: the officer's draft made, or edited again.
func keepDraft(c *desk.Call, r *rule) error {
	me := c.Person.UserID
	held, err := pendingRule(c, r.Item, r.Relation, r.Domain, lockRule)
	if err != nil {
		return err
	}
	store := []any{nil, r.Domain, r.Mode, r.Relation, r.Relation == primary, r.Use, r.Success, r.Bands, r.Note, r.Min, r.Expected, r.Max, r.Change, r.Exempt, me, c.Now}
	if held != nil {
		switch {
		case held.Status == inReview:
			return desk.Refuse("This rule is with a reviewer. It can change again once they return it.")
		case held.Submitter != "" && held.Submitter != me:
			return desk.Refuse("Another Impact Assessment officer started this draft; they finish it, or you review it once they submit it.")
		}
		r.ID, r.Version, r.Status, r.Name, r.Country, r.Why = held.ID, held.Version, held.Status, held.Name, held.Country, or(r.Why, held.Why)
		store[0] = r.ID
		if _, err := c.Exec(`UPDATE activity_intervention_mapping SET intervention = NULLIF($2, ''), mapping_mode = $3, relationship = $4, is_primary = $5,
  measurement_role = $6, expected_direction = $7, eligible_bands = $8, eligibility_note = $9, follow_up_min_days = $10, follow_up_expected_days = $11,
  follow_up_max_days = $12, min_meaningful_change = $13::text::numeric, not_ssa_measured_reason = $14, submitted_by = $15, fy = '', change_reason = $17,
  updated_at = $16 WHERE id = $1`, append(store, r.Why)...); err != nil {
			return err
		}
		return r.audit(c, "ia.mapping.draft_updated", map[string]any{"before": held.facts(), "after": r.facts()})
	}
	r.ID, r.Status, r.Submitter = cuid.New(), draft, me
	if _, err := c.One(`SELECT COALESCE((SELECT max(version) FROM activity_intervention_mapping WHERE catalogue_item_id = $1), 0) + 1,
  (SELECT display_name FROM activity_catalogue_item WHERE id = $1), COALESCE((SELECT btrim(country) FROM staff_profile WHERE user_id = $2 LIMIT 1), '')`,
		[]any{r.Item, me}, &r.Version, &r.Name, &r.Country); err != nil {
		return err
	}
	store[0] = r.ID
	if _, err := c.Exec(`INSERT INTO activity_intervention_mapping (id, intervention, mapping_mode, relationship, is_primary, measurement_role, expected_direction,
  eligible_bands, eligibility_note, follow_up_min_days, follow_up_expected_days, follow_up_max_days, min_meaningful_change, not_ssa_measured_reason,
  submitted_by, created_at, updated_at, change_reason, catalogue_item_id, version, country, status, active, authored_by, priority, approved_by, reviewed_by,
  review_basis, review_note, fy) VALUES ($1, NULLIF($2, ''), $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13::text::numeric, $14, $15, $16, $16, $17, $18, $19, $20,
  'draft', false, 'impact_assessment', 100, '', '', '', '', '')`, append(store, r.Why, r.Item, r.Version, r.Country)...); err != nil {
		return err
	}
	live, err := liveRule(c, r.Item, r.Relation, r.Domain)
	if err != nil {
		return err
	}
	var before any
	if live != nil {
		before = live.facts()
	}
	return r.audit(c, "ia.mapping.drafted", map[string]any{"before": before, "after": r.facts()})
}

// saveRule is ssa_mapping_action.
func (s *Service) saveRule(c *desk.Call) (desk.Answer, error) {
	name, _, err := itemOf(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if !c.May(mappingRight) {
		return desk.Answer{}, desk.Refuse(onlyIA)
	}
	var r *rule
	if c.Values.Text("measured") == "no" {
		reason := c.Values.Text("not_ssa_measured_reason")
		if reason == "" {
			return desk.Answer{}, desk.Refuse("Say why this activity is not measured by an SSA score. An unexplained exemption is indistinguishable from an oversight.")
		}
		r = &rule{Item: c.Args[0], Mode: adminMode, Relation: primary, Use: bothUses, Success: improve, Bands: []string{}, Exempt: reason, Why: c.Values.Text("change_reason")}
	} else if r, err = written(c, c.Args[0]); err != nil {
		return desk.Answer{}, err
	}
	if err := keepDraft(c, r); err != nil {
		return desk.Answer{}, err
	}
	said := name + ": rule v" + strconv.Itoa(r.Version)
	if c.Values.Text("next") != "submit" {
		return desk.Answer{Message: said + " saved as a draft.", Redirect: rulesTab}, nil
	}
	if r.Why == "" {
		return desk.Answer{}, desk.Refuse("Say what changed and why. A reviewer cannot judge a rule change whose reason nobody recorded.")
	}
	if _, err := c.Exec(`UPDATE activity_intervention_mapping SET status = 'in_review', submitted_by = $2, submitted_at = $3, change_reason = $4, reviewed_by = '',
  reviewed_at = NULL, review_basis = '', review_note = '', updated_at = $3 WHERE id = $1`, r.ID, c.Person.UserID, c.Now, r.Why); err != nil {
		return desk.Answer{}, err
	}
	r.Status = inReview
	if err := r.audit(c, "ia.mapping.submitted", map[string]any{"reason": r.Why}); err != nil {
		return desk.Answer{}, err
	}
	reviewers, err := s.Reviews.Asked(c, r.Country, c.Person.UserID)
	if err != nil {
		return desk.Answer{}, err
	}
	c.Tells(desk.Notice{Event: reviewAsked, Category: "ia", Priority: "high", Title: "Measurement rule to review",
		Body: clip(name+" (v"+strconv.Itoa(r.Version)+"): "+r.Why, 500), Kind: mappingKind, ID: r.ID}, reviewers...)
	return desk.Answer{Message: said + " submitted for review.", Redirect: rulesTab}, nil
}

// basis is how the reader may review a rule, or why not.
func (s *Service) basis(c *desk.Call, r *rule) (string, error) {
	how, err := s.Reviews.Reviewer(c, c.Person, r.Submitter, r.Country)
	var no *iaframework.Refusal
	if errors.As(err, &no) {
		return "", desk.Refuse("%s", no.Message)
	}
	return how, err
}

func (s *Service) reviewDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	r, err := firstRule(c, "m.id = $1", c.Args[0])
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, desk.Refuse(noRule)
	}
	live, err := liveRule(c, r.Item, primary, "")
	if err != nil {
		return nil, err
	}
	who, err := names(c, r.Submitter)
	if err != nil {
		return nil, err
	}
	facts := append([]string{"Activity", r.Name, "Proposed version", "v" + strconv.Itoa(r.Version), "Written by", or(who[r.Submitter], "—"),
		"Why", or(r.Why, "—")}, r.described("Proposed · ")...)
	if r.Exempt != "" {
		facts = append(facts, "Not measured because", r.Exempt)
	}
	if live != nil && live.ID != r.ID {
		facts = append(facts, live.described("Live v"+strconv.Itoa(live.Version)+" · ")...)
	}
	title := "Review rule: " + r.Name
	how := ""
	if r.Status == inReview {
		if how, err = s.basis(c, r); err != nil {
			if _, refused := desk.Said(err); !refused {
				return nil, err
			}
		}
	}
	if how == "" {
		why := "This rule is not waiting for review."
		if r.Status == inReview {
			why = "A second Impact Assessment officer in the rule's country reviews it; the Country Director acknowledges only where there is none. Nobody reviews a rule they wrote."
		}
		return desk.Informs(title, "Measurement rules", desk.Lines(facts...), desk.Line(why)), nil
	}
	sub := "Review as a second Impact Assessment officer"
	if how == "cd_fallback" {
		sub = "Acknowledge as Country Director (no second IA officer in the country)"
	}
	note := desk.Area("note", "Review note", "", false, 0, "")
	note.GetField().Help = "Required when returning it."
	return desk.Form(title, sub, "Record decision", desk.Lines(facts...),
		desk.Select("decision", "Decision", "approve", true, desk.Choices{{"approve", "Approve and publish"}, {"return", "Return with a note"}}.Options("")), note), nil
}

// review is intervention_mapping.review.
func (s *Service) review(c *desk.Call) (desk.Answer, error) {
	decision, note := c.Values.Text("decision"), c.Values.Text("note")
	r, err := firstRule(c, "m.id = $1"+lockRule, c.Args[0])
	switch {
	case err != nil:
		return desk.Answer{}, err
	case r == nil:
		return desk.Answer{}, desk.Refuse(noRule)
	case !desk.Among(decision, "approve", "return"):
		return desk.Answer{}, desk.Refuse("Approve the rule or return it with a note.")
	case r.Status != inReview:
		return desk.Answer{}, desk.Refuse("Only a rule submitted for review can be reviewed.")
	}
	how, err := s.basis(c, r)
	if err != nil {
		return desk.Answer{}, err
	}
	me := c.Person.UserID
	message, title, priority := "Rule published.", "Measurement rule published", "normal"
	if decision == "return" {
		if note == "" {
			return desk.Answer{}, desk.Refuse("Say what has to change before it can be approved.")
		}
		message, title, priority = "Rule returned to its author.", "Measurement rule returned", "high"
		if _, err := c.Exec(`UPDATE activity_intervention_mapping SET status = 'draft', reviewed_by = $2, reviewed_at = $3, review_basis = $4, review_note = $5,
  updated_at = $3 WHERE id = $1`, r.ID, me, c.Now, how, note); err != nil {
			return desk.Answer{}, err
		}
		r.Status = draft
		if err := r.audit(c, "ia.mapping.returned", map[string]any{"reason": note}); err != nil {
			return desk.Answer{}, err
		}
	} else {
		if r.Domain == "" && r.Exempt == "" && !slices.Contains(noDomain, r.Mode) {
			return desk.Answer{}, desk.Refuse("A mapping needs an intervention before it can govern anything.")
		}
		prior, err := readRules(c, `m.catalogue_item_id = $1 AND m.active AND m.id <> $2 AND ($3 OR ($4 = 'primary' AND m.relationship = 'primary')
   OR (m.mapping_mode = $5 AND COALESCE(m.intervention, '') = $6)) ORDER BY m.priority, i.display_name`+lockRule, r.Item, r.ID, r.Exempt != "", r.Relation, r.Mode, r.Domain)
		if err != nil {
			return desk.Answer{}, err
		}
		for i := range prior {
			p := &prior[i]
			before := p.facts()
			if _, err := c.Exec(`UPDATE activity_intervention_mapping SET status = 'superseded', active = false, effective_to = $2, updated_at = $3 WHERE id = $1`,
				p.ID, c.Today(), c.Now); err != nil {
				return desk.Answer{}, err
			}
			p.Status = "superseded"
			if err := p.audit(c, "ia.mapping.superseded", map[string]any{"superseded_by": r.ID, "before": before}); err != nil {
				return desk.Answer{}, err
			}
		}
		if _, err := c.Exec(`UPDATE activity_intervention_mapping SET status = 'published', active = true, reviewed_by = $2, reviewed_at = $3, review_basis = $4,
  review_note = $5, approved_by = $2, approved_at = $3, effective_from = $6, effective_to = NULL, updated_at = $3 WHERE id = $1`,
			r.ID, me, c.Now, how, note, c.Today()); err != nil {
			return desk.Answer{}, err
		}
		r.Status = published
		if err := r.audit(c, "ia.mapping.published", map[string]any{"basis": how, "after": r.facts()}); err != nil {
			return desk.Answer{}, err
		}
	}
	if err := c.Settle(reviewAsked, mappingKind, r.ID); err != nil {
		return desk.Answer{}, err
	}
	if r.Submitter != "" {
		body := r.Name + " (v" + strconv.Itoa(r.Version) + ")"
		if note != "" {
			body += ": " + note
		}
		c.Tells(desk.Notice{Event: reviewDecided, Category: "ia", Priority: priority, Title: title, Body: clip(body, 500), Kind: mappingKind, ID: r.ID}, r.Submitter)
	}
	return desk.Answer{Message: message, Redirect: rulesTab}, nil
}
