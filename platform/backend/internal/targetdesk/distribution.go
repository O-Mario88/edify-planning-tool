package targetdesk

import (
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pydecimal"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targets"
)

// The Uganda master's distribution (apps.hr.target_distribution): the
// Country Director confirms it, publishes it once the Regional Vice President
// agrees, Impact Assessment divides each
// target between the Program Leads, and each lead within their own team.

const (
	masterPage  = "/target-distribution"
	teamPage    = "/target-distribution/team"
	ownTeamOnly = "Program Leads distribute only their own team target."
)

var (
	masterReason = homecountry.Name + " master annual distribution."
	iaOnly       = "Impact Assessment distributes " + homecountry.Name + " targets to Program Leads."
)

func distributionRoutes() []desk.Route {
	return []desk.Route{
		{Path: masterPage + "/milestones/([^/]+)/confirm", Gate: masterPage, Drawer: confirmDrawer, Save: confirmFigure},
		{Path: masterPage + "/milestones/([^/]+)/distribute", Gate: masterPage, Drawer: teamsDrawer, Save: distributeToTeams},
		{Path: masterPage + "/publish/([0-9]{4})", Gate: masterPage, Drawer: publishDrawer, Save: publish},
		{Path: teamPage + "/([^/]+)/distribute", Gate: teamPage, Drawer: membersDrawer, Save: distributeInTeam},
		{Path: teamPage + "/([^/]+)/quarters", Gate: teamPage, Drawer: quartersDrawer, Save: approveQuarters},
	}
}

func confirmDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, err := milestoneOf(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	if !c.May(defineRight) || !c.May(allocateRight) {
		return nil, desk.Refuse("Master Priority figures are set by the Country Director and Impact Assessment.")
	}
	people := ""
	if m.Participants != nil {
		people = strconv.Itoa(*m.Participants)
	}
	items := []*desk.Item{desk.Line(m.Source)}
	if m.Source == "" {
		items = nil
	}
	return desk.Form("Confirm master milestone", m.Title, "Confirm source figure", append(items,
		number("targetValue", "Confirmed target", figure(m.Target), "", false),
		number("coreTarget", "Core target", figure(m.Core), "", false),
		number("clientTarget", "Client target", figure(m.Client), "", false),
		number("participantsPerSchool", "Participants per school", people, "", false),
		desk.Select("allocationMethod", "Allocation method", m.Method, true, methods.Options("")),
		number("confirmationNote", "Confirmation note", m.Note, "How the source ambiguity was resolved", false))...), nil
}

// confirmFigure is confirm_milestone.
func confirmFigure(c *desk.Call) (desk.Answer, error) {
	if !c.May(defineRight) || !c.May(allocateRight) {
		return desk.Answer{}, desk.Refuse("Master Priority figures are set by the Country Director and Impact Assessment.")
	}
	m, err := milestoneOf(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	if m.published() {
		return desk.Answer{}, desk.Refuse("This master is published and locked — changes go through a formal amendment.")
	}
	if m.Target, err = amount(c.Values.Text("targetValue"), "Target"); err != nil {
		return desk.Answer{}, err
	}
	if m.Core, err = amount(c.Values.Text("coreTarget"), "Core target"); err != nil {
		return desk.Answer{}, err
	}
	if m.Client, err = amount(c.Values.Text("clientTarget"), "Client target"); err != nil {
		return desk.Answer{}, err
	}
	if m.Participants, err = whole(c.Values.Text("participantsPerSchool"), "Participants per school"); err != nil {
		return desk.Answer{}, err
	}
	if method := c.Values.Text("allocationMethod"); method != "" {
		if !methods.Has(method) {
			return desk.Answer{}, desk.Refuse("Unknown allocation method.")
		}
		m.Method = method
	}
	if m.Method != nonScoreable && m.Target == nil {
		return desk.Answer{}, desk.Refuse("A scoreable milestone needs a confirmed target — or mark it non-scoreable to preserve it without scoring.")
	}
	if _, err := c.Exec(`UPDATE hr_priority_milestone SET target_value = $2::numeric, core_target = $3::numeric, client_target = $4::numeric,
  participants_per_school = $5, allocation_method = $6, confirmation_note = $7, needs_confirmation = false, version = version + 1, updated_at = $8 WHERE id = $1`,
		m.ID, m.Target, m.Core, m.Client, m.Participants, m.Method, c.Values.Text("confirmationNote"), c.Now); err != nil {
		return desk.Answer{}, err
	}
	target := "None"
	if m.Target != nil {
		target = *m.Target
	}
	return backToMaster("Source figure confirmed.", m.FY), c.Audit("hr.uganda_master_milestone_confirmed", milestoneKind, m.ID, map[string]any{"target": target, "method": m.Method})
}

func backToMaster(message, fy string) desk.Answer {
	return desk.Answer{Message: message, Redirect: masterPage + "?fy=" + fy}
}

func publishDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if !c.Is(director) {
		return nil, desk.Refuse("The %s master is published by the Country Director.", homecountry.Name)
	}
	return desk.Confirm("Publish FY"+c.Args[0]+" master", "", "The master is locked once it is published: its figures then change only with a recorded reason, and Impact Assessment can distribute them to the Program Leads.",
		"Publish FY"+c.Args[0]+" master")(c)
}

// publish is publish_uganda_master.
func publish(c *desk.Call) (desk.Answer, error) {
	fy := c.Args[0]
	if !c.Is(director) {
		return desk.Answer{}, desk.Refuse("The %s master is published by the Country Director.", homecountry.Name)
	}
	groups, err := desk.Column[string](c, `SELECT id FROM hr_strategic_priority WHERE fy = $1 AND level = 'country' AND country_id = $2 AND cycle_id IS NOT NULL
 ORDER BY sequence, title FOR UPDATE`, fy, homeCountry)
	if err != nil {
		return desk.Answer{}, err
	}
	if len(groups) == 0 {
		return desk.Answer{}, desk.Refuse("There is no %s master to publish for this year.", homecountry.Name)
	}
	list, err := milestones(c, "m.priority_id = ANY($1) ORDER BY m.id FOR UPDATE OF m", groups)
	if err != nil {
		return desk.Answer{}, err
	}
	open := []string{}
	for _, m := range list {
		if m.Unconfirmed && m.Method != nonScoreable {
			open = append(open, m.Title)
		}
	}
	if len(open) > 0 {
		slices.Sort(open)
		tail := ""
		if len(open) > 8 {
			open, tail = open[:8], "…"
		}
		return desk.Answer{}, desk.Refuse("%s", "Confirm these source figures before publishing: "+strings.Join(open, "; ")+tail)
	}
	type sum struct{ Title, Total, Target string }
	off, err := desk.Rows[sum](c, `SELECT m.title, sum(x.target_value)::text, m.target_value::text FROM hr_priority_milestone m
 JOIN hr_milestone_target_component x ON x.milestone_id = m.id WHERE m.priority_id = ANY($1) AND m.target_value IS NOT NULL
 GROUP BY m.id HAVING round(sum(x.target_value), 2) <> round(m.target_value, 2) ORDER BY m.id LIMIT 5`, groups)
	if err != nil {
		return desk.Answer{}, err
	}
	if len(off) > 0 {
		words := []string{}
		for _, x := range off {
			words = append(words, x.Title+": components sum to "+x.Total+", target is "+x.Target)
		}
		return desk.Answer{}, desk.Refuse("%s", "Component totals must equal their parent target before publishing: "+strings.Join(words, "; "))
	}
	if err := agreedFirst(c, fy); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE hr_priority_milestone SET active = false, updated_at = $2 WHERE priority_id = ANY($1)`, groups, c.Now); err != nil {
		return desk.Answer{}, err
	}
	activated, err := c.Exec(`UPDATE hr_priority_milestone SET active = true, requires_definition = false, definition_status = 'approved'
 WHERE priority_id = ANY($1) AND allocation_method <> 'non_scoreable' AND target_value IS NOT NULL AND metric_definition_id IS NOT NULL`, groups)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE hr_strategic_priority SET status = 'published', published_at = $2, published_by_id = $3, updated_at = $2 WHERE id = ANY($1)`,
		groups, c.Now, c.Person.UserID); err != nil {
		return desk.Answer{}, err
	}
	return backToMaster(homecountry.Name+" master published and locked — "+strconv.FormatInt(activated, 10)+" milestones are now allocatable.", fy),
		c.Audit("hr.uganda_master_published", "StrategicPriority", groups[0], map[string]any{"fy": fy, "activatedMilestones": activated})
}

// holder is one person a target may be divided to: a Program Lead with
// their team, or a member of one team.
type holder struct {
	ID, Name string
	members  []string
	schools  [3]int // all, Core, Client
	days     int
	load     int
	held     *allocation
	share    [3]*pydecimal.Decimal // suggested: target, Core, Client
}

type weighing struct {
	of     func(h *holder, column int) float64
	weight float64
}

func eligible(h *holder, column int) float64 { return float64(h.schools[column]) }
func size(h *holder, _ int) float64          { return float64(len(h.members)) }
func available(h *holder, _ int) float64     { return float64(h.days) }
func room(h *holder, _ int) float64 {
	return float64(len(h.members)) / float64(len(h.members)+h.load)
}

var (
	teamModel   = []weighing{{eligible, 0.60}, {size, 0.20}, {available, 0.15}, {room, 0.05}}
	memberModel = []weighing{{eligible, 0.75}, {available, 0.15}, {room, 0.10}}
)

// scores is _normalized_factor_scores: each factor as shares of its total,
// blended; a factor nobody has data for is left out.
func scores(rows []*holder, model []weighing, column int) []float64 {
	out, used := make([]float64, len(rows)), 0.0
	type factor struct {
		values []float64
		weight float64
		total  float64
	}
	factors := []factor{}
	for _, w := range model {
		f := factor{weight: w.weight}
		for _, h := range rows {
			v := w.of(h, column)
			f.values, f.total = append(f.values, v), f.total+v
		}
		if f.total > 0 {
			factors, used = append(factors, f), used+f.weight
		}
	}
	for _, f := range factors {
		for i, v := range f.values {
			out[i] += f.weight / used * (v / f.total)
		}
	}
	return out
}

// suggest divides the target, and its Core and Client parts, between the
// holders by the schools they serve and the time they have.
func suggest(m *milestone, rows []*holder, model []weighing, target, core, client *string) {
	column := 0
	switch {
	case m.Core != nil && m.Client == nil:
		column = 1
	case m.Client != nil && m.Core == nil:
		column = 2
	}
	give := func(at, column int, total *string) {
		if total == nil {
			return
		}
		if !summable(m.Measure) {
			if at == 0 {
				level := q2(total)
				for _, h := range rows {
					h.share[at] = &level
				}
			}
			return
		}
		for i, share := range split(q2(total), scores(rows, model, column)) {
			rows[i].share[at] = &share
		}
	}
	give(0, column, target)
	give(1, 1, core)
	give(2, 2, client)
}

// weigh reads what the suggestion rests on for each holder's members.
func weigh(c *desk.Call, m *milestone, rows []*holder, teams bool) error {
	staff := []string{}
	for _, h := range rows {
		staff = append(staff, h.members...)
	}
	type portfolio struct {
		Staff             string
		All, Core, Client int
	}
	held, err := desk.Rows[portfolio](c, `SELECT x.staff_id, count(*), count(*) FILTER (WHERE s.school_type IN ('core', 'champion')),
  count(*) FILTER (WHERE s.school_type IN ('client', 'core_trained')) FROM staff_school_assignment x JOIN school s ON s.id = x.school_id
 WHERE x.staff_id = ANY($1) AND s.deleted_at IS NULL AND s.operational_status IN ('active', 'reopened') GROUP BY 1`, staff)
	if err != nil {
		return err
	}
	schools := map[string][3]int{}
	for _, p := range held {
		schools[p.Staff] = [3]int{p.All, p.Core, p.Client}
	}
	type load struct {
		Staff string
		N     int
	}
	loads, err := desk.Rows[load](c, `SELECT CASE WHEN a.allocated_to_type = 'team' THEN 'team:' || a.team_id ELSE a.employee_id END, count(DISTINCT a.milestone_id)
 FROM hr_milestone_allocation a JOIN hr_priority_milestone m ON m.id = a.milestone_id JOIN hr_strategic_priority p ON p.id = m.priority_id
 WHERE `+live+` AND p.fy = $2 AND a.milestone_id <> $3
  AND ((a.allocated_to_type = 'employee' AND a.employee_id = ANY($1)) OR (a.allocated_to_type = 'team' AND a.parent_id IS NULL AND a.team_id = ANY($1))) GROUP BY 1`,
		staff, m.FY, m.ID)
	if err != nil {
		return err
	}
	busy := map[string]int{}
	for _, l := range loads {
		busy[l.Staff] = l.N
	}
	calendars, err := calendarsOf(c, staff, m.FY)
	if err != nil {
		return err
	}
	start, end := targets.FYRange(m.FY)
	for _, h := range rows {
		for _, id := range h.members {
			for i := range h.schools {
				h.schools[i] += schools[id][i]
			}
			h.days += calendars[id].WorkingDays(start, end)
			h.load += busy[id]
		}
		if teams {
			h.load += busy["team:"+h.ID]
		}
	}
	return nil
}

type named struct{ ID, Name string }

// leadsAndTeams is program_lead_teams.
func leadsAndTeams(c *desk.Call) ([]*holder, error) {
	leads, err := desk.Rows[named](c, `SELECT sp.id, u.name FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
 WHERE sp.deleted_at IS NULL AND u.status = 'active' AND 'Program Lead' = ANY(u.roles) ORDER BY u.name, sp.id`)
	if err != nil {
		return nil, err
	}
	out, by, ids := []*holder{}, map[string]*holder{}, []string{}
	for _, l := range leads {
		h := &holder{ID: l.ID, Name: l.Name, members: []string{l.ID}}
		out, by[l.ID], ids = append(out, h), h, append(ids, l.ID)
	}
	pairs, err := c.Pairs(`SELECT a.supervisor_id, a.supervisee_id FROM staff_supervisor_assignment a JOIN staff_profile sp ON sp.id = a.supervisee_id
 JOIN "user" u ON u.id = sp.user_id WHERE a.supervisor_id = ANY($1) AND sp.deleted_at IS NULL AND u.status = 'active' ORDER BY u.name`, ids)
	for _, p := range pairs {
		by[p[0]].members = append(by[p[0]].members, p[1])
	}
	return out, err
}

// membersOf is a team's lead, then the officers they supervise.
func membersOf(c *desk.Call, team string) ([]*holder, error) {
	people, err := desk.Rows[named](c, `SELECT sp.id, u.name FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
 WHERE sp.deleted_at IS NULL AND u.status = 'active' AND (sp.id = $1 OR sp.id IN (SELECT supervisee_id FROM staff_supervisor_assignment WHERE supervisor_id = $1))
 ORDER BY sp.id <> $1, u.name, sp.id`, team)
	out := []*holder{}
	for _, p := range people {
		out = append(out, &holder{ID: p.ID, Name: p.Name, members: []string{p.ID}})
	}
	return out, err
}

func plainly(d *pydecimal.Decimal) string {
	if d == nil {
		return ""
	}
	s := d.Quantize(-2).String()
	return figure(&s)
}

// divideDrawer is the distribution form: a figure for each holder, the
// suggested split filled in until someone has saved one.
func divideDrawer(c *desk.Call, m *milestone, b *balance, rows []*holder, title, subtitle, reason string, core, client *string) *screensv1.PageDrawer {
	if b.locked() {
		items := []*desk.Item{desk.Note("Approved and locked. A figure changes only by a formal amendment.", "success")}
		return desk.Informs(title, subtitle, append(items, lockedFigures(c, m, b)...)...)
	}
	expected := b.expected.String()
	facts := []string{"To distribute", strings.TrimSpace(figure(&expected) + " " + m.Unit)}
	if b.summable {
		facts = append(facts, "Still to assign", plainly(&b.left))
	} else {
		facts = append(facts, "How it cascades", "Everyone carries the same level")
	}
	if b.coreLeft != nil {
		facts = append(facts, "Core still to assign", plainly(b.coreLeft)+" of "+figure(core))
	}
	if b.clientLeft != nil {
		facts = append(facts, "Client still to assign", plainly(b.clientLeft)+" of "+figure(client))
	}
	items := []*desk.Item{desk.Facts(facts...)}
	if len(rows) == 0 {
		return desk.Informs(title, subtitle, append(items, desk.Note("Nobody can receive this target yet.", "warning"))...)
	}
	if slices.ContainsFunc(b.rows, func(a allocation) bool { return a.Status == approved }) {
		items = append(items, lockedFigures(c, m, b)...)
	}
	fresh := len(b.rows) == 0
	if fresh && b.summable {
		items = append(items, desk.Line("The figures below are the suggested split, from each person's schools and working days. Change them, or clear one to leave that person out."))
	}
	for _, h := range rows {
		value, coreValue, clientValue := "", "", ""
		if h.held != nil {
			value, coreValue, clientValue = figure(&h.held.Target), figure(h.held.Core), figure(h.held.Client)
		} else if fresh {
			value, coreValue, clientValue = plainly(h.share[0]), plainly(h.share[1]), plainly(h.share[2])
		}
		field := number("target__"+h.ID, h.Name, value, "Leave out", false)
		field.GetField().Help = strconv.Itoa(h.schools[0]) + " schools · suggested " + plainly(h.share[0])
		if h.held != nil && h.held.Status == approved {
			field.GetField().Help = "Locked"
		}
		items = append(items, field)
		if core != nil {
			items = append(items, number("core__"+h.ID, h.Name+": Core", coreValue, "", false))
		}
		if client != nil {
			items = append(items, number("client__"+h.ID, h.Name+": Client", clientValue, "", false))
		}
	}
	return desk.Form(title, subtitle, "Save", append(items,
		desk.Input("text", "reason", "Reason for the split", reason, true),
		desk.Select("next", "Then", "save", true, desk.Choices{{"save", "Keep it as a draft"}, {"approve", "Approve and lock it"}}.Options("")))...)
}

func hold(rows []*holder, b *balance, of func(allocation) string) {
	for i := range b.rows {
		for _, h := range rows {
			if h.ID == of(b.rows[i]) {
				h.held = &b.rows[i]
			}
		}
	}
}

// masterMilestone is a milestone Impact Assessment may distribute.
func masterMilestone(c *desk.Call, lock bool) (*milestone, error) {
	if !c.Is(ia) || !c.May(allocateRight) {
		return nil, desk.Refuse("%s", iaOnly)
	}
	m, err := milestoneOf(c, c.Args[0], lock)
	switch {
	case err != nil:
		return nil, err
	case m.Level != countryScope || m.Country == nil || *m.Country != homeCountry:
		return nil, desk.Refuse("Choose a valid %s master milestone.", homecountry.Name)
	case !m.published() || m.Unconfirmed:
		return nil, desk.Refuse("This milestone must be confirmed and published before distribution.")
	case m.Method != fieldCascade:
		return nil, desk.Refuse("Only field-cascade milestones distribute to Program Leads.")
	}
	return m, nil
}

func teamsDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, err := masterMilestone(c, false)
	if err != nil {
		return nil, err
	}
	b, err := teamBalance(c, m)
	if err != nil {
		return nil, err
	}
	rows, err := leadsAndTeams(c)
	if err != nil {
		return nil, err
	}
	if err := weigh(c, m, rows, true); err != nil {
		return nil, err
	}
	suggest(m, rows, teamModel, m.Target, m.Core, m.Client)
	hold(rows, b, func(a allocation) string { return a.Team })
	return divideDrawer(c, m, b, rows, "Distribute to Program Leads", m.Title, "Balanced against portfolio, team capacity and availability", m.Core, m.Client), nil
}

// saveRows is _save_allocation_rows: a figure for each holder; a cleared
// draft is removed, a locked figure stays.
func saveRows(c *desk.Call, m *milestone, scope string, parent *allocation, rows []*holder) (string, error) {
	reason := c.Values.Text("reason")
	if reason == "" {
		reason = masterReason
	}
	if rate(m.Measure) {
		if err := weigh(c, m, rows, false); err != nil {
			return "", err
		}
	}
	saved, removed, kept := 0, 0, 0
	for _, h := range rows {
		raw, sent := c.Values["target__"+h.ID]
		if !sent {
			continue
		}
		raw = strings.ReplaceAll(strings.TrimSpace(raw), ",", "")
		core, client := strings.ReplaceAll(c.Values.Text("core__"+h.ID), ",", ""), strings.ReplaceAll(c.Values.Text("client__"+h.ID), ",", "")
		if raw == "" {
			switch {
			case h.held == nil:
			case h.held.Status == draft:
				if _, err := c.Exec(`DELETE FROM hr_milestone_period_target WHERE allocation_id = $1`, h.held.ID); err != nil {
					return "", err
				}
				if _, err := c.Exec(`DELETE FROM hr_milestone_allocation WHERE id = $1`, h.held.ID); err != nil {
					return "", err
				}
				removed++
			default:
				kept++
			}
			continue
		}
		value, err := pydecimal.Parse(raw)
		if err != nil {
			return "", desk.Refuse("Targets must be numeric.")
		}
		if h.held != nil && h.held.Status == approved {
			if value.Cmp(q2(&h.held.Target)) != 0 {
				kept++
			}
			continue
		}
		schools := strconv.Itoa(h.schools[0])
		if h.held == nil {
			a := ask{scope: scope, holder: h.ID, target: raw, core: core, client: client, day: c.Today().Format(time.DateOnly), reason: reason, parent: parent}
			if rate(m.Measure) {
				a.denominator = schools
			}
			if _, err := create(c, m, a); err != nil {
				return "", err
			}
			saved++
			continue
		}
		if value.Sign() <= 0 {
			return "", desk.Refuse("Allocated target must be greater than zero.")
		}
		parts, given := pydecimal.Zero(), [2]*string{}
		for i, s := range []string{core, client} {
			if s == "" {
				continue
			}
			d, err := pydecimal.Parse(s)
			if err != nil {
				return "", desk.Refuse("Core/Client splits must be numeric.")
			}
			text := d.String()
			given[i], parts = &text, parts.Add(d)
		}
		if parts.Cmp(value) > 0 {
			return "", desk.Refuse("Core plus Client cannot exceed the allocated target.")
		}
		if m.Measure == "count" && value.Cmp(value.Quantize(0)) != 0 {
			return "", desk.Refuse("Count targets must be whole numbers.")
		}
		var denominator *string
		if rate(m.Measure) && h.schools[0] > 0 {
			denominator = &schools
		}
		if _, err := c.Exec(`UPDATE hr_milestone_allocation SET allocated_target = $2::numeric, core_target = $3::numeric, client_target = $4::numeric,
  allocation_reason = $5, denominator = COALESCE($6::numeric, denominator), updated_at = $7 WHERE id = $1`,
			h.held.ID, value.String(), given[0], given[1], reason, denominator, c.Now); err != nil {
			return "", err
		}
		saved++
	}
	words := []string{}
	if kept > 0 {
		words = append(words, strconv.Itoa(kept)+" approved allocation(s) were not changed — approved figures are locked; use a formal amendment.")
	}
	if saved+removed > 0 {
		s := "Saved " + strconv.Itoa(saved) + " allocation(s)"
		if removed > 0 {
			s += ", removed " + strconv.Itoa(removed) + " draft(s)"
		}
		words = append(words, s+".")
	}
	return strings.Join(words, " "), nil
}

// lockAll approves every draft of a balanced distribution at once.
func lockAll(c *desk.Call, m *milestone, b *balance, none string) (newly int, err error) {
	if len(b.rows) == 0 {
		return 0, desk.Refuse("%s", none)
	}
	if len(b.errors) > 0 {
		return 0, desk.Refuse("%s", "Reconciliation failed: "+strings.Join(b.errors, " "))
	}
	for _, a := range b.rows {
		if a.Status == approved {
			continue
		}
		if err := lock(c, m, a.ID); err != nil {
			return newly, err
		}
		newly++
	}
	return newly, nil
}

// settled is what an approval says: when it locked nothing new, that the
// locked figures someone retyped stayed as they were.
func settled(said string, newly int, done string) string {
	if newly == 0 && said != "" {
		return said
	}
	return done
}

func heldBy(b *balance, of func(allocation) string) []string {
	out := []string{}
	for _, a := range b.rows {
		if id := of(a); id != "" {
			out = append(out, id)
		}
	}
	return out
}

// distributeToTeams saves the Program Leads' figures, and approves them
// (approve_team_distribution) when asked.
func distributeToTeams(c *desk.Call) (desk.Answer, error) {
	m, err := masterMilestone(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	rows, err := leadsAndTeams(c)
	if err != nil {
		return desk.Answer{}, err
	}
	b, err := teamBalance(c, m)
	if err != nil {
		return desk.Answer{}, err
	}
	hold(rows, b, func(a allocation) string { return a.Team })
	said, err := saveRows(c, m, teamScope, nil, rows)
	if err != nil {
		return desk.Answer{}, err
	}
	if c.Values.Text("next") != "approve" {
		return backToMaster(said, m.FY), nil
	}
	if b, err = teamBalance(c, m); err != nil {
		return desk.Answer{}, err
	}
	newly, err := lockAll(c, m, b, "Nothing to approve — no Program Lead allocations yet.")
	if err != nil {
		return desk.Answer{}, err
	}
	tellHolders(c, m, heldBy(b, func(a allocation) string { return a.Team }), "Your team's FY"+m.FY+" annual target for “"+m.Title+
		"” is approved. Distribute only this received figure once across yourself and your supervised CCEOs.")
	return backToMaster(settled(said, newly, "Target distributed to Program Leads and locked at a zero balance."), m.FY),
		c.Audit("hr.uganda_master_team_distribution_approved", milestoneKind, m.ID, map[string]any{"allocations": len(b.rows), "newlyApproved": newly})
}

// receivedTarget is the team target a lead divides.
func receivedTarget(c *desk.Call, lock bool) (*milestone, *allocation, error) {
	if !c.May(divideRight) {
		return nil, nil, desk.Refuse("Only the team's Program Lead completes this distribution.")
	}
	team, err := allocationOf(c, c.Args[0], lock)
	if err != nil {
		return nil, nil, err
	}
	if team.Kind != teamScope || c.Is(lead) && team.Team != c.Person.StaffProfileID {
		return nil, nil, desk.Refuse(ownTeamOnly)
	}
	m, err := milestoneOf(c, team.Milestone, false)
	return m, team, err
}

func membersDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, team, err := receivedTarget(c, false)
	if err != nil {
		return nil, err
	}
	b, err := memberBalance(c, m, team)
	if err != nil {
		return nil, err
	}
	rows, err := membersOf(c, team.Team)
	if err != nil {
		return nil, err
	}
	if err := weigh(c, m, rows, false); err != nil {
		return nil, err
	}
	suggest(m, rows, memberModel, &team.Target, team.Core, team.Client)
	hold(rows, b, func(a allocation) string { return a.Employee })
	return divideDrawer(c, m, b, rows, "Distribute within the team", m.Title, "Balanced against each person's schools and availability", team.Core, team.Client), nil
}

// distributeInTeam saves the team members' figures, and approves them
// (approve_employee_distribution) when asked.
func distributeInTeam(c *desk.Call) (desk.Answer, error) {
	m, team, err := receivedTarget(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	rows, err := membersOf(c, team.Team)
	if err != nil {
		return desk.Answer{}, err
	}
	b, err := memberBalance(c, m, team)
	if err != nil {
		return desk.Answer{}, err
	}
	hold(rows, b, func(a allocation) string { return a.Employee })
	said, err := saveRows(c, m, employeeScope, team, rows)
	if err != nil {
		return desk.Answer{}, err
	}
	back := teamPage + "?fy=" + m.FY
	if c.Values.Text("next") != "approve" {
		return desk.Answer{Message: said, Redirect: back}, nil
	}
	if !c.Is(lead, ia) {
		return desk.Answer{}, desk.Refuse("Only the team's Program Lead completes this distribution.")
	}
	if team.Status != approved {
		return desk.Answer{}, desk.Refuse("The IA→PL allocation must be approved first.")
	}
	if b, err = memberBalance(c, m, team); err != nil {
		return desk.Answer{}, err
	}
	newly, err := lockAll(c, m, b, "Nothing to approve — no team-member allocations yet.")
	if err != nil {
		return desk.Answer{}, err
	}
	tellHolders(c, m, heldBy(b, func(a allocation) string { return a.Employee }), "Your FY"+m.FY+" target for “"+m.Title+
		"” is approved and now appears under My Priorities. Plan activities against your monthly and quarterly targets.")
	return desk.Answer{Message: settled(said, newly, "Received priority distributed within the team and locked at a zero balance."), Redirect: back},
		c.Audit("hr.uganda_master_employee_distribution_approved", allocationKind, team.ID, map[string]any{"allocations": len(b.rows), "newlyApproved": newly})
}

func quartersDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, err := allocationOf(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	m, err := milestoneOf(c, a.Milestone, false)
	if err != nil {
		return nil, err
	}
	if err := mayApproveSpread(c, a); err != nil {
		return nil, err
	}
	days, err := daysOf(c, a, m.FY)
	if err != nil {
		return nil, err
	}
	was, now := figures(a.Quarters), suggested(m, a, days)
	items := []*desk.Item{desk.Facts("Holder", a.Holder, "Annual target", strings.TrimSpace(figure(&a.Target)+" "+m.Unit)),
		desk.Line("The figures below follow the working days in each quarter. Together they must equal the annual target.")}
	for _, q := range quarterNames {
		v, ok := was[q]
		if !ok || v.Sign() == 0 {
			v = now[q]
		}
		items = append(items, number(strings.ToLower(q), q, plainly(&v), "", true))
	}
	return desk.Form("Approve the quarterly spread", m.Title, "Approve spread", items...), nil
}

// projectChoices are the projects of the reader's country.
func projectChoices(c *desk.Call) (desk.Choices, error) {
	home := ""
	if c.Person.Country != nil {
		home = c.Person.Country.Name
	}
	return c.Pairs(`SELECT p.id, p.name FROM project p WHERE p.deleted_at IS NULL AND ($1 = '' OR EXISTS (SELECT 1 FROM project_school_assignment a
  JOIN school sc ON sc.id = a.school_id JOIN region r ON r.id = sc.region_id WHERE a.project_id = p.id AND r.country = $1)
  OR p.manager_staff_id IN (SELECT id FROM staff_profile WHERE country = $1 AND deleted_at IS NULL)
  OR (NOT EXISTS (SELECT 1 FROM project_school_assignment a WHERE a.project_id = p.id) AND COALESCE(p.manager_staff_id, '') = '')) ORDER BY p.name`, home)
}

var scopes = desk.Choices{{employeeScope, "Employee target"}, {teamScope, "Team target"}, {countryScope, "Country target"}, {projectScope, "Project target"}}

func allocateDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, err := milestoneOf(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	if err := m.allocatable(); err != nil {
		return nil, err
	}
	const staffSQL = `SELECT sp.id, u.name FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.deleted_at IS NULL AND u.status = 'active'`
	staff, err := c.Pairs(staffSQL + ` ORDER BY u.name`)
	if err != nil {
		return nil, err
	}
	teams, err := c.Pairs(staffSQL + ` AND sp.id IN (SELECT supervisor_id FROM staff_supervisor_assignment) ORDER BY u.name`)
	if err != nil {
		return nil, err
	}
	for i := range teams {
		teams[i][1] += "’s team"
	}
	countries, err := c.Pairs(`SELECT DISTINCT sp.country, sp.country FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
 WHERE sp.deleted_at IS NULL AND u.status = 'active' AND COALESCE(sp.country, '') <> '' ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	projects, err := projectChoices(c)
	if err != nil {
		return nil, err
	}
	when := func(name, label, scope, blank string, list desk.Choices) *desk.Item {
		it := desk.Select(name, label, "", false, list.Options(blank))
		it.ShowWhen = []*screensv1.DrawerCondition{{Field: "scope", Values: []string{scope}}}
		return it
	}
	submit := "Allocate and approve"
	if !c.Is(ia) {
		submit = "Allocate target"
	}
	return desk.Form("Allocate approved target", m.Title, submit,
		desk.Facts("Target", strings.TrimSpace(figure(m.Target)+" "+m.Unit)),
		desk.Select("scope", "Allocation scope", employeeScope, true, scopes.Options("")),
		when(countryScope, "Country", countryScope, "Select country", countries),
		when(teamScope, "Team", teamScope, "Select supervised team", teams),
		when(employeeScope, "Employee", employeeScope, "Select employee", staff),
		when(projectScope, "Project", projectScope, "Select project", projects),
		number("allocatedTarget", "FY target", "", "", true),
		number("weight", "Weight %", "", "", false),
		desk.Day("effectiveDate", "Effective date", c.Today().Format(time.DateOnly), true, ""),
		number("allocationReason", "Allocation rationale", "", "Explain the cascade source and accountability", true)), nil
}

// allocate is create_allocation then approve_allocation. Only Impact
// Assessment locks an annual figure, so anyone else leaves it waiting for them,
// where Django keeps the same row but answers with an error.
func allocate(c *desk.Call) (desk.Answer, error) {
	m, err := milestoneOf(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	scope := c.Values.Text("scope")
	id, err := create(c, m, ask{scope: scope, holder: c.Values.Text(scope), target: c.Values.Text("allocatedTarget"), weight: c.Values.Text("weight"),
		day: c.Values.Text("effectiveDate"), reason: c.Values.Text("allocationReason")})
	if err != nil {
		return desk.Answer{}, err
	}
	if !c.Is(ia) {
		return backToSetting(m.Title+": target allocated. Impact Assessment approves it.", m.FY), nil
	}
	return backToSetting(m.Title+": target allocated and approved.", m.FY), lock(c, m, id)
}
