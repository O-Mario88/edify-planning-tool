package targetdesk

import (
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/allocations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/calendarpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/plreview"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pydecimal"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targets"
)

// What a milestone's target is divided into
// (apps.hr.milestone_allocations and apps.hr.target_distribution): one live
// allocation per holder for the year, reconciled to zero before it locks,
// then phased over the holder's own working days.

const (
	allocationKind = "MilestoneAllocation"
	teamScope      = "team"
	employeeScope  = "employee"
	countryScope   = "country"
	projectScope   = "project"
)

var quarterNames = []string{"Q1", "Q2", "Q3", "Q4"}

func rate(measure string) bool { return allocations.IsRateMeasurement(measure) }

func summable(measure string) bool { return measure == "count" || measure == "currency" }

// allocation is an hr_milestone_allocation row with its holder's name.
type allocation struct {
	ID, Milestone, Parent, Kind, Country, Team, Employee, Project string
	Target                                                        string
	Core, Client                                                  *string
	Split, Quarters                                               string
	Status, Spread, Holder                                        string
}

const allocationSQL = `SELECT a.id, a.milestone_id, COALESCE(a.parent_id, ''), a.allocated_to_type, COALESCE(a.country_id, ''), COALESCE(a.team_id, ''),
  COALESCE(a.employee_id, ''), COALESCE(a.project_id, ''), COALESCE(a.allocated_target, 0)::numeric(18,2)::text, a.core_target::text, a.client_target::text,
  a.component_split::text, a.quarter_distribution::text, a.status, a.quarter_status,
  COALESCE(eu.name, CASE WHEN a.allocated_to_type = 'team' THEN lu.name || ' (team)' END, 'Project ' || a.project_id, a.allocated_to_type)
 FROM hr_milestone_allocation a LEFT JOIN staff_profile e ON e.id = a.employee_id LEFT JOIN "user" eu ON eu.id = e.user_id
 LEFT JOIN staff_profile l ON l.id = a.team_id LEFT JOIN "user" lu ON lu.id = l.user_id WHERE `

const live = `a.status NOT IN ('rejected', 'superseded')`

func readAllocations(c *desk.Call, where string, args ...any) ([]allocation, error) {
	return desk.Rows[allocation](c, allocationSQL+where, args...)
}

func allocationOf(c *desk.Call, id string, lock bool) (*allocation, error) {
	where := "a.id = $1"
	if lock {
		where += " FOR UPDATE OF a"
	}
	rows, err := readAllocations(c, where, id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse("That allocation no longer exists.")
	}
	return &rows[0], nil
}

// figures is a JSON object of figures, each to the cent.
func figures(raw string) map[string]pydecimal.Decimal {
	out, held := map[string]pydecimal.Decimal{}, map[string]any{}
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if d.Decode(&held) != nil {
		return out
	}
	for k, v := range held {
		var s string
		switch x := v.(type) {
		case string:
			s = x
		case json.Number:
			s = x.String()
		}
		out[k] = q2(&s)
	}
	return out
}

// balance is _reconcile_rows.
type balance struct {
	rows                 []allocation
	summable             bool
	expected, left       pydecimal.Decimal
	coreLeft, clientLeft *pydecimal.Decimal
	errors               []string
	hasCore, hasClient   bool
}

func (b *balance) balanced() bool { return len(b.errors) == 0 && len(b.rows) > 0 }

func (b *balance) locked() bool {
	return b.balanced() && !slices.ContainsFunc(b.rows, func(a allocation) bool { return a.Status != approved })
}

func reconcile(c *desk.Call, m *milestone, rows []allocation, target, core, client *string, level string) (*balance, error) {
	b := &balance{rows: rows, summable: summable(m.Measure), expected: q2(target), hasCore: core != nil, hasClient: client != nil}
	if !b.summable {
		for _, a := range rows {
			if has := q2(&a.Target); has.Cmp(b.expected) != 0 {
				b.errors = append(b.errors, a.Holder+" carries "+has.String()+"% against the "+b.expected.String()+
					"% commitment — rates cascade as the same level, they are never summed.")
			}
		}
		return b, nil
	}
	given := pydecimal.Zero()
	for _, a := range rows {
		given = given.Add(q2(&a.Target))
	}
	b.left = b.expected.Sub(given)
	switch b.left.Sign() {
	case 1:
		b.errors = append(b.errors, b.left.String()+" of the "+level+" balance is not yet allocated.")
	case -1:
		b.errors = append(b.errors, "Over-allocated by "+strings.TrimPrefix(b.left.String(), "-")+" against the approved total.")
	}
	column := func(label string, want *string, of func(allocation) *string) *pydecimal.Decimal {
		if want == nil {
			return nil
		}
		sum := pydecimal.Zero()
		for _, a := range rows {
			sum = sum.Add(q2(of(a)))
		}
		left := q2(want).Sub(sum)
		if left.Sign() != 0 {
			b.errors = append(b.errors, label+" allocations total "+sum.Quantize(-2).String()+", expected "+q2(want).String()+".")
		}
		return &left
	}
	b.coreLeft = column("Core", core, func(a allocation) *string { return a.Core })
	b.clientLeft = column("Client", client, func(a allocation) *string { return a.Client })
	type part struct{ Code, Label, Target string }
	parts, err := desk.Rows[part](c, `SELECT code, label, target_value::text FROM hr_milestone_target_component WHERE milestone_id = $1 ORDER BY sequence`, m.ID)
	if err != nil {
		return nil, err
	}
	splits, any := make([]map[string]pydecimal.Decimal, len(rows)), false
	for i, a := range rows {
		splits[i] = figures(a.Split)
		any = any || len(splits[i]) > 0
	}
	if len(rows) > 1 || any {
		for _, p := range parts {
			sum := pydecimal.Zero()
			for _, s := range splits {
				if v, ok := s[p.Code]; ok {
					sum = sum.Add(v)
				}
			}
			if sum.Cmp(q2(&p.Target)) != 0 {
				b.errors = append(b.errors, "Component “"+p.Label+"” allocations total "+sum.Quantize(-2).String()+", expected "+p.Target+".")
			}
		}
	}
	return b, nil
}

func teamBalance(c *desk.Call, m *milestone) (*balance, error) {
	rows, err := readAllocations(c, "a.milestone_id = $1 AND a.allocated_to_type = 'team' AND a.parent_id IS NULL AND "+live+" ORDER BY a.created_at, a.id", m.ID)
	if err != nil {
		return nil, err
	}
	return reconcile(c, m, rows, m.Target, m.Core, m.Client, "Program Lead")
}

func memberBalance(c *desk.Call, m *milestone, team *allocation) (*balance, error) {
	rows, err := readAllocations(c, "a.parent_id = $1 AND "+live+" ORDER BY a.created_at, a.id", team.ID)
	if err != nil {
		return nil, err
	}
	return reconcile(c, m, rows, &team.Target, team.Core, team.Client, "team member")
}

func (m *milestone) allocatable() error {
	if m.Undefined || m.Status != approved || !m.Active || m.Metric == "" {
		return desk.Refuse("This milestone is not approved and active. Define its metric, target, period, source and quality gate before allocation.")
	}
	return nil
}

// ask is what an allocation is made from (create_allocation's data).
type ask struct {
	scope, holder, target, core, client, denominator, weight, day, reason string
	parent                                                                *allocation
}

func plainRole(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, strings.ToLower(s))
}

// create is create_allocation.
func create(c *desk.Call, m *milestone, a ask) (string, error) {
	if err := m.allocatable(); err != nil {
		return "", err
	}
	if !desk.Among(a.scope, countryScope, teamScope, employeeScope, projectScope) {
		return "", desk.Refuse("Allocation scope must be country, team, employee or project.")
	}
	leads, own := c.Is(lead), c.Person.StaffProfileID
	if leads && desk.Among(a.scope, countryScope, projectScope) {
		return "", desk.Refuse("Program Leads distribute only the team target they received: country and project targets are allocated by the Country Director and Impact Assessment.")
	}
	target, err := pydecimal.Parse(a.target)
	if err != nil {
		return "", desk.Refuse("Allocated target must be numeric.")
	}
	if target.Sign() <= 0 {
		return "", desk.Refuse("Allocated target must be greater than zero.")
	}
	if m.Measure == "count" && target.Cmp(target.Quantize(0)) != 0 {
		return "", desk.Refuse("Count targets must be whole numbers.")
	}
	if a.day == "" {
		return "", desk.Refuse("Effective date is required.")
	}
	day, ok := desk.ISODay(a.day)
	if !ok {
		return "", desk.Refuse("Effective date must be a valid ISO date.")
	}
	if a.reason == "" {
		return "", desk.Refuse("Allocation reason is required.")
	}
	var country, team, employee, project *string
	switch a.scope {
	case employeeScope:
		employee = &a.holder
		if err := mayHold(c, m, a, leads, own); err != nil {
			return "", err
		}
	case projectScope:
		project = &a.holder
		choices, err := projectChoices(c)
		if err != nil {
			return "", err
		}
		if !choices.Has(a.holder) {
			return "", desk.Refuse("Choose a valid in-scope project.")
		}
		code := ""
		if _, err := c.One(`SELECT COALESCE(code, '') FROM project WHERE id = $1`, []any{a.holder}, &code); err != nil {
			return "", err
		}
		if len(m.Projects) > 0 && !slices.Contains(m.Projects, a.holder) && !slices.Contains(m.Projects, code) {
			return "", desk.Refuse("This milestone is not applicable to the selected Project.")
		}
	case teamScope:
		team = &a.holder
		if a.holder == "" {
			return "", desk.Refuse("Choose a valid team.")
		}
		leading := false
		if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM staff_profile WHERE id = $1) AND EXISTS (SELECT 1 FROM staff_supervisor_assignment WHERE supervisor_id = $1)`,
			[]any{a.holder}, &leading); err != nil {
			return "", err
		}
		if !leading {
			return "", desk.Refuse("Choose a valid supervised team.")
		}
		if leads && a.holder != own {
			return "", desk.Refuse("Program Leads may allocate only their own team target.")
		}
	case countryScope:
		country = &a.holder
		if a.holder == "" {
			return "", desk.Refuse("Choose a valid country.")
		}
		if len(m.Countries) > 0 && !slices.Contains(m.Countries, a.holder) {
			return "", desk.Refuse("This milestone is not applicable to that country.")
		}
	}
	number := func(raw, refusal string) (*string, error) {
		if raw == "" {
			return nil, nil
		}
		d, err := pydecimal.Parse(raw)
		if err != nil {
			return nil, desk.Refuse("%s", refusal)
		}
		s := d.String()
		return &s, nil
	}
	denominator, err := number(a.denominator, "Denominator and weight must be numeric.")
	if err != nil {
		return "", err
	}
	weight, err := number(a.weight, "Denominator and weight must be numeric.")
	if err != nil {
		return "", err
	}
	if denominator != nil && pydecimal.MustParse(*denominator).Sign() <= 0 {
		return "", desk.Refuse("Denominator must be greater than zero.")
	}
	if rate(m.Measure) && denominator == nil {
		return "", desk.Refuse("A percentage or ratio milestone needs the denominator its achievement is measured against — the eligible portfolio this holder is being asked to cover.")
	}
	if weight == nil {
		zero := "0"
		weight = &zero
	}
	if w := pydecimal.MustParse(*weight); w.Sign() < 0 || w.Cmp(pydecimal.Int(100)) > 0 {
		return "", desk.Refuse("Weight must be between 0 and 100.")
	}
	core, err := number(a.core, "Core and Client targets must be numeric.")
	if err != nil {
		return "", err
	}
	client, err := number(a.client, "Core and Client targets must be numeric.")
	if err != nil {
		return "", err
	}
	held := false
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM hr_milestone_allocation a WHERE a.milestone_id = $1 AND `+live+`
  AND (($2 = 'employee' AND a.employee_id = $3) OR ($2 = 'team' AND a.allocated_to_type = 'team' AND a.team_id = $3)))`,
		[]any{m.ID, a.scope, a.holder}, &held); err != nil {
		return "", err
	}
	if held {
		return "", desk.Refuse("This target is already allocated for the year — targets are distributed once; use a formal amendment to change the figure.")
	}
	var parent *string
	if a.parent != nil {
		parent = &a.parent.ID
	}
	id := cuid.New()
	_, err = c.Exec(`INSERT INTO hr_milestone_allocation (created_at, updated_at, id, milestone_id, parent_id, allocated_to_type, country_id, team_id, employee_id,
  project_id, allocated_target, core_target, client_target, denominator, weight, allocation_reason, allocated_by, effective_date, status, version,
  quarter_distribution, quarter_status, component_split) VALUES ($1, $1, $2, $3, $4, $5, $6, $7, $8, $9, $10::numeric, $11::numeric, $12::numeric,
  $13::numeric, $14::numeric, $15, $16, $17, 'draft', 1, '{}', 'draft', '{}')`, c.Now, id, m.ID, parent, a.scope, country, team, employee, project,
		target.String(), core, client, denominator, weight, a.reason, c.Person.UserID, day)
	return id, err
}

// mayHold is whether an employee may hold a share of the milestone, and
// whether this person may give it.
func mayHold(c *desk.Call, m *milestone, a ask, leads bool, own string) error {
	var title, name string
	var roles []string
	found, err := c.One(`SELECT COALESCE(sp.title, ''), u.name, u.roles FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = $1`,
		[]any{a.holder}, &title, &name, &roles)
	if err != nil {
		return err
	}
	if !found {
		return desk.Refuse("Choose a valid employee.")
	}
	fromOwn := leads && a.parent != nil && a.parent.Kind == teamScope && a.parent.Team == own && a.parent.Status == approved
	self := a.holder == own
	fits := len(m.Roles) == 0
	for _, r := range m.Roles {
		want := plainRole(r)
		fits = fits || want == "all" || want == plainRole(title) || slices.ContainsFunc(roles, func(has string) bool { return plainRole(has) == want })
	}
	if !fits && !(fromOwn && self) {
		return desk.Refuse("This milestone is not applicable to the selected employee's role.")
	}
	if !leads {
		return nil
	}
	if !fromOwn {
		return desk.Refuse("Program Leads may allocate only from their own approved team target.")
	}
	supervised := false
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM staff_supervisor_assignment WHERE supervisor_id = $1 AND supervisee_id = $2)`, []any{own, a.holder}, &supervised); err != nil {
		return err
	}
	if !self && !supervised {
		return desk.Refuse("Program Leads may allocate only to themselves or their supervised team.")
	}
	return nil
}

// mayApproveSpread is _assert_may_approve_spread.
func mayApproveSpread(c *desk.Call, a *allocation) error {
	switch {
	case a.Kind == teamScope && !c.Is(ia):
		return desk.Refuse("The Program Lead quarterly spread is approved by Impact Assessment.")
	case a.Kind != employeeScope || c.Is(ia):
		return nil
	}
	if own := c.Person.StaffProfileID; c.Is(lead) && own != "" {
		theirs := false
		if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM hr_milestone_allocation WHERE id = $1 AND team_id = $2)
  OR EXISTS (SELECT 1 FROM staff_supervisor_assignment WHERE supervisor_id = $2 AND supervisee_id = $3)`, []any{a.Parent, own, a.Employee}, &theirs); err != nil {
			return err
		}
		if theirs {
			return nil
		}
	}
	return desk.Refuse("A CCEO quarterly spread is approved by their supervising Program Lead.")
}

// lock is approve_allocation: the annual figure locks once what it is part
// of reconciles, and its quarters and months are written.
func lock(c *desk.Call, m *milestone, id string) error {
	a, err := allocationOf(c, id, true)
	if err != nil {
		return err
	}
	if err := m.allocatable(); err != nil {
		return err
	}
	if a.Status == approved {
		return nil
	}
	if a.Kind == employeeScope && a.Parent != "" {
		err = mayApproveSpread(c, a)
	} else if !c.Is(ia) {
		err = desk.Refuse("Only the distribution approver may lock an annual allocation.")
	}
	if err != nil {
		return err
	}
	if summable(m.Measure) {
		wrong := []string{}
		switch {
		case a.Kind == teamScope:
			b, err := teamBalance(c, m)
			if err != nil {
				return err
			}
			wrong = b.errors
		case a.Parent != "":
			team, err := allocationOf(c, a.Parent, false)
			if err != nil {
				return err
			}
			b, err := memberBalance(c, m, team)
			if err != nil {
				return err
			}
			wrong = b.errors
		case m.Target == nil || q2(m.Target).Cmp(q2(&a.Target)) != 0:
			want := "None"
			if m.Target != nil {
				want = *m.Target
			}
			wrong = append(wrong, "A single-holder allocation must equal the milestone target exactly ("+want+" — got "+a.Target+").")
		}
		if len(wrong) > 0 {
			return desk.Refuse("%s", "Approval blocked — the distribution does not reconcile to zero: "+strings.Join(wrong[:min(3, len(wrong))], " · "))
		}
	}
	if _, err := phase(c, m, a, nil); err != nil {
		return err
	}
	if _, err := c.Exec(`UPDATE hr_milestone_allocation SET status = 'approved', approved_by = $2, locked_at = $3, updated_at = $3 WHERE id = $1`,
		a.ID, c.Person.UserID, c.Now); err != nil {
		return err
	}
	return plreview.RefreshPeriodTargets(c, c.Tx(), m.ID, c.Now)
}

// daysOf is the holder's calendar for the year: a person's approved leave
// comes out of theirs, a team's has none.
func daysOf(c *desk.Call, a *allocation, fy string) (targets.Calendar, error) {
	staff := ""
	if a.Kind == employeeScope {
		staff = a.Employee
	}
	all, err := calendarsOf(c, []string{staff}, fy)
	return all[staff], err
}

func calendarsOf(c *desk.Call, staff []string, fy string) (map[string]targets.Calendar, error) {
	start, end := targets.FYRange(fy)
	holidays, err := calendarpage.PublicHolidayDays(c, c.Q, start, end.AddDate(0, 0, -1))
	if err != nil {
		return nil, err
	}
	type span struct{ Staff, Start, End string }
	spans, err := desk.Rows[span](c, `SELECT staff_id, COALESCE(start_date::text, ''), COALESCE(end_date::text, '') FROM leave WHERE status = 'approved' AND staff_id = ANY($1)`, staff)
	if err != nil {
		return nil, err
	}
	away, out := map[string][][2]time.Time{}, map[string]targets.Calendar{}
	for _, s := range spans {
		if from, to, ok := targets.Span(s.Start, s.End); ok {
			away[s.Staff] = append(away[s.Staff], [2]time.Time{from, to})
		}
	}
	for _, id := range staff {
		out[id] = targets.NewCalendar(holidays, away[id])
	}
	return out, nil
}

// split is weighted_split: the total divided by weight to the cent, the
// cents left over to the largest fractions.
func split(total pydecimal.Decimal, weights []float64) []pydecimal.Decimal {
	if len(weights) == 0 {
		return nil
	}
	sum := 0.0
	for _, w := range weights {
		sum += w
	}
	if sum <= 0 {
		weights = slices.Repeat([]float64{1}, len(weights))
		sum = float64(len(weights))
	}
	cents, _ := strconv.ParseInt(total.Quantize(-2).Mul(pydecimal.Int(100)).Quantize(0).String(), 10, 64)
	floors, parts, order, left := make([]int64, len(weights)), make([]float64, len(weights)), make([]int, len(weights)), cents
	for i, w := range weights {
		share := float64(cents) * w / sum
		floors[i] = int64(share)
		parts[i], order[i] = share-float64(floors[i]), i
		left -= floors[i]
	}
	sort.SliceStable(order, func(i, j int) bool { return parts[order[i]] > parts[order[j]] })
	for _, i := range order[:min(max(left, 0), int64(len(order)))] {
		floors[i]++
	}
	out := make([]pydecimal.Decimal, len(floors))
	for i, f := range floors {
		out[i] = pydecimal.Int(f).Div(pydecimal.Int(100)).Quantize(-2)
	}
	return out
}

// suggested is recommend_quarters.
func suggested(m *milestone, a *allocation, days targets.Calendar) map[string]pydecimal.Decimal {
	out, target := map[string]pydecimal.Decimal{}, q2(&a.Target)
	weights := make([]float64, len(quarterNames))
	for i, q := range quarterNames {
		out[q] = target
		weights[i] = float64(days.WorkingDays(targets.QuarterRange(m.FY, q)))
	}
	if summable(m.Measure) {
		for i, share := range split(target, weights) {
			out[quarterNames[i]] = share
		}
	}
	return out
}

// phase is phase_allocation_periods: the quarter and month rows, a month
// already gone keeping its figure. It returns what does not fit.
func phase(c *desk.Call, m *milestone, a *allocation, quarters map[string]pydecimal.Decimal) ([]string, error) {
	days, err := daysOf(c, a, m.FY)
	if err != nil {
		return nil, err
	}
	if quarters == nil {
		if quarters = figures(a.Quarters); len(quarters) == 0 {
			quarters = suggested(m, a, days)
		}
	}
	type held struct {
		ID, Kind string
		Start    time.Time
		Planned  string
	}
	rows, err := desk.Rows[held](c, `SELECT id, period_type, period_start, planned_value::text FROM hr_milestone_period_target WHERE allocation_id = $1`, a.ID)
	if err != nil {
		return nil, err
	}
	have := map[string]held{}
	at := func(kind string, start time.Time) string { return kind + start.Format(time.DateOnly) }
	for _, r := range rows {
		have[at(r.Kind, r.Start)] = r
	}
	none := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	write := func(kind string, start, end time.Time, planned pydecimal.Decimal) error {
		args := []any{none(a.Country), none(a.Team), none(a.Employee), a.Kind, end.AddDate(0, 0, -1), planned.String(), m.Service, c.Now}
		if r, ok := have[at(kind, start)]; ok {
			_, err := c.Exec(`UPDATE hr_milestone_period_target SET country_id = $2, team_id = $3, employee_id = $4, scope = $5, period_end = $6,
  planned_value = $7::numeric, actual_source = $8, updated_at = $9 WHERE id = $1`, append([]any{r.ID}, args...)...)
			return err
		}
		_, err := c.Exec(`INSERT INTO hr_milestone_period_target (country_id, team_id, employee_id, scope, period_end, planned_value, actual_source, created_at,
  updated_at, id, milestone_id, allocation_id, period_type, period_start, actual_value, achievement_percentage, status)
 VALUES ($1, $2, $3, $4, $5, $6::numeric, $7, $8, $8, $9, $10, $11, $12, $13, 0, 0, 'not_started')`,
			append(args, cuid.New(), m.ID, a.ID, kind, start)...)
		return err
	}
	warnings, today := []string{}, c.Today()
	for _, q := range quarterNames {
		months := targets.MonthsOfQuarter(q)
		qs, qe := targets.QuarterRange(m.FY, q)
		if m.Recurrence != nil && q2(m.Recurrence).Sign() != 0 {
			each := q2(m.Recurrence)
			if err := write("quarter", qs, qe, each.Mul(pydecimal.Int(3))); err != nil {
				return nil, err
			}
			for _, n := range months {
				start, end := targets.MonthRange(m.FY, n)
				if err := write("month", start, end, each); err != nil {
					return nil, err
				}
			}
			continue
		}
		want, ok := quarters[q]
		if !ok {
			want = q2(nil)
		}
		want = want.Quantize(-2)
		if err := write("quarter", qs, qe, want); err != nil {
			return nil, err
		}
		plan, gone, open, weights, room := make([]pydecimal.Decimal, len(months)), pydecimal.Zero(), []int{}, []float64{}, 0.0
		for i, n := range months {
			start, end := targets.MonthRange(m.FY, n)
			plan[i] = want
			if !summable(m.Measure) {
				continue
			}
			if r, ok := have[at("month", start)]; ok && !end.After(today) {
				plan[i] = q2(&r.Planned)
				gone = gone.Add(plan[i])
				continue
			}
			w := float64(days.WorkingDays(start, end))
			open, weights, room = append(open, i), append(weights, w), room+w
		}
		if summable(m.Measure) {
			left := want.Sub(gone)
			if left.Sign() < 0 {
				warnings = append(warnings, q+": elapsed months already carry "+gone.Quantize(-2).String()+" against a quarter target of "+want.String()+"; remaining months hold 0.")
				left = q2(nil)
			}
			switch {
			case len(open) == 0 && left.Sign() > 0:
				warnings = append(warnings, q+": "+left.String()+" remains but every month has elapsed — the commitment is unchanged; recovery planning or a reforecast is required.")
			case len(open) > 0 && left.Sign() > 0 && room == 0:
				warnings = append(warnings, q+": "+left.String()+" cannot fit in the remaining capacity (no available working days) — the commitment is unchanged; plan recovery or reforecast.")
			}
			for i, share := range split(left, weights) {
				plan[open[i]] = share
			}
		}
		for i, n := range months {
			start, end := targets.MonthRange(m.FY, n)
			if err := write("month", start, end, plan[i]); err != nil {
				return nil, err
			}
		}
	}
	return warnings, nil
}

// entered reads the four quarters of a form (validate_quarters).
func entered(c *desk.Call, m *milestone, a *allocation) (map[string]pydecimal.Decimal, error) {
	out, sum := map[string]pydecimal.Decimal{}, pydecimal.Zero()
	for _, q := range quarterNames {
		raw := c.Values.Text(strings.ToLower(q))
		if raw == "" {
			return nil, desk.Refuse("%s is required — all four quarters are set.", q)
		}
		d, err := pydecimal.Parse(raw)
		if err != nil {
			return nil, desk.Refuse("%s must be numeric.", q)
		}
		if d = d.Quantize(-2); d.Sign() < 0 {
			return nil, desk.Refuse("%s cannot be negative.", q)
		}
		out[q], sum = d, sum.Add(d)
	}
	if want := q2(&a.Target); summable(m.Measure) && sum.Cmp(want) != 0 {
		return nil, desk.Refuse("Q1+Q2+Q3+Q4 must equal the annual target: entered %s, annual is %s.", sum.String(), want.String())
	}
	return out, nil
}

// approveQuarters is approve_quarters.
func approveQuarters(c *desk.Call) (desk.Answer, error) {
	a, err := allocationOf(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	m, err := milestoneOf(c, a.Milestone, false)
	if err != nil {
		return desk.Answer{}, err
	}
	if a.Status != approved {
		return desk.Answer{}, desk.Refuse("Approve the annual allocation before its quarterly spread.")
	}
	if err := mayApproveSpread(c, a); err != nil {
		return desk.Answer{}, err
	}
	want, err := entered(c, m, a)
	if err != nil {
		return desk.Answer{}, err
	}
	same := func(x, y pydecimal.Decimal) bool { return x.Cmp(y) == 0 }
	if was := figures(a.Quarters); a.Spread == approved && len(was) > 0 && !maps.EqualFunc(was, want, same) {
		return desk.Answer{}, desk.Refuse("The quarterly spread is already approved — changing it is a reforecast amendment, not a re-approval.")
	}
	spread := map[string]any{}
	for q, v := range want {
		spread[q] = v.String()
	}
	if _, err := c.Exec(`UPDATE hr_milestone_allocation SET quarter_distribution = $2, quarter_status = 'approved', quarter_approved_by = $3, quarter_approved_at = $4,
  updated_at = $4 WHERE id = $1`, a.ID, spread, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	warnings, err := phase(c, m, a, want)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := plreview.RefreshPeriodTargets(c, c.Tx(), m.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	holder := a.Employee
	if holder == "" {
		holder = a.Team
	}
	if holder != "" {
		tellHolders(c, m, []string{holder}, "Your FY"+m.FY+" quarterly spread for “"+m.Title+"” is approved — monthly targets are phased to your calendar.")
	}
	message := "Quarterly spread approved."
	for _, w := range warnings {
		message += " Capacity warning — " + w
	}
	return desk.Answer{Message: message, Redirect: homePage(c) + "?fy=" + m.FY},
		c.Audit("hr.milestone_allocation_quarters_approved", allocationKind, a.ID, map[string]any{"quarters": spread, "warnings": warnings})
}

// tellHolders is _notify_allocation_holders.
func tellHolders(c *desk.Call, m *milestone, staff []string, body string) {
	c.Tells(desk.Notice{Event: "target_allocation.approved", Category: "performance", Priority: "high", Title: "Annual target allocated", Body: body,
		Kind: milestoneKind, ID: m.ID}, staff...)
}

// Rephase is rephase_staff_allocations: the months still ahead of a person's
// approved targets, spread again over the days they will work.
func Rephase(c *desk.Call, staff string, years ...string) error {
	rows, err := readAllocations(c, `a.allocated_to_type = 'employee' AND a.employee_id = $1 AND a.status = 'approved' AND EXISTS (
  SELECT 1 FROM hr_priority_milestone m JOIN hr_strategic_priority p ON p.id = m.priority_id WHERE m.id = a.milestone_id AND p.fy = ANY($2)) ORDER BY a.id`, staff, years)
	if err != nil {
		return err
	}
	for i := range rows {
		m, err := milestoneOf(c, rows[i].Milestone, false)
		if err != nil {
			return err
		}
		if _, err := phase(c, m, &rows[i], nil); err != nil {
			return err
		}
	}
	return nil
}
