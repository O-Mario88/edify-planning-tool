package rolehome

import (
	"cmp"
	"context"
	"fmt"
	"math/big"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/allocations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ccelead"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/navigation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningoversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Below these shares of the work due being done, a team or a region is
// flagged.
const (
	executionWarning = 80
	executionDanger  = 50
	// networkDays is how long a cluster may go without meeting.
	networkDays   = 90
	followUpsRead = 200
	followUpRows  = 5
	needsShown    = 3
)

var leadViews = [][2]string{{"overview", "Overview"}, {"coaching", "Coaching"}, {"programmes", "Programmes"}, {"reporting", "Reporting"}}

// family is one of the programme's delivery families; work no family claims
// falls into the last row, so the rows always add up to the region's plan.
type family struct {
	label, hint string
	types       []string
}

var (
	trainingTypes = []string{"training", "in_school_training", "school_improvement_training", "cluster_training", "core_training",
		"cluster_training_ssa_collection"}
	coachingTypes = []string{"follow_up_visit", "coaching_visit", "training_follow_up_visit", "in_school_coaching_visit", "in_school_support"}
	meetingTypes  = []string{"cluster_meeting", "cluster_meeting_ssa_review"}
	families      = []family{
		{"Teacher training", "Structured training delivered to teachers and school leaders.", trainingTypes},
		{"Coaching and follow-up", "Visits that return to a school to coach and follow up on training.", coachingTypes},
		{"School visits", "Every other school visit, including SSA collection visits.", []string{"school_visit", "donor_visit",
			"story_gathering_visit", "school_invitation", "social_visit", "core_visit", "core_assessment_visit", "baseline_ssa_visit",
			"school_visit_ssa_collection", "partner_ssa_collection"}},
		{"Cluster meetings", "Convening a cluster of schools rather than visiting one.", meetingTypes},
		{"SSA assessment", "School self-assessment work that is not itself a visit.", []string{"ssa_activity"}},
		{"Partner and other work", "Partner activities, programme events and any other planned work.", nil},
	}
	completedStatuses = []string{"ia_verified", "closed", "accountant_confirmed", "completed"}
	livePlanStatuses  = []string{"planned", "scheduled", "rescheduled", "assigned_to_partner", "partner_scheduled", "awaiting_owner_approval",
		"in_progress", "completion_started"}
	operatingStatuses = []string{"active", "reopened"}
	shortNeeds        = map[string]string{"christlike_behaviour": "CB", "exposure_to_word_of_god": "WOG", "financial_health": "FH",
		"leadership": "LSHIP", "government_requirement": "GR", "learning_environment": "LE", "teaching_environment": "TE", "enrolment": "ENR"}
)

// inCountries are the activities `a` whose school, or whose cluster when it
// has no school, lies in one of the countries $1, with its country. Regions
// are joined as sr, dr and cr.
const activityPlaces = ` FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN region sr ON sr.id = s.region_id
  LEFT JOIN cluster c ON c.id = a.cluster_id LEFT JOIN district cd ON cd.id = c.district_id LEFT JOIN region dr ON dr.id = cd.region_id
  LEFT JOIN region cr ON cr.id = c.region_id
 WHERE (sr.country = ANY($1) OR (a.school_id IS NULL AND (dr.country = ANY($1) OR cr.country = ANY($1)))) AND a.deleted_at IS NULL`

const activityCountry = `COALESCE(NULLIF(sr.country, ''), NULLIF(dr.country, ''), NULLIF(cr.country, ''), '')`

// RegionalLead is the Regional Programme Lead's dashboard
// (apps.analytics.rpl_dashboard_service).
type RegionalLead struct {
	DB  *pgxpool.Pool
	Now func() time.Time
	// Menu is what the reader's regional appointment opens; the workspace is
	// linked only for someone who holds one.
	Menu func(context.Context, auth.Principal) ([]navigation.Extra, error)
	// Program is the first two views for someone appointed to the position
	// (programlead.Overview); ok is false for everyone else.
	Program func(context.Context, auth.Principal, url.Values) (blocks []*screensv1.PageBlock, ok bool, err error)
}

// appointedViews are the views of an appointed lead.
var appointedViews = slices.Insert(slices.Clone(leadViews), 1, [2]string{"analysis", "Analysis"})

const workspace = "/regional/workspace"

type leadPage struct {
	RegionalLead
	p         auth.Principal
	fy        string
	now       time.Time
	today     time.Time
	oversight *planningoversight.Service
	countries []string
	assigned  bool
	work      []planningoversight.WorkItem
	// places is the country of each piece of work, in order.
	places []string
	total  planningoversight.Figures
	home   ccelead.LeadHome
	follow followUps
	roster roster
}

// Page is the dashboard. Each view reads only what it draws; what needs the
// lead's attention is read for every view.
func (r RegionalLead) Page(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, error) {
	now := r.Now()
	fy, options := yearOf(query, now)
	held := []navigation.Extra{}
	if r.Menu != nil {
		var err error
		if held, err = r.Menu(ctx, p); err != nil {
			return nil, err
		}
	}
	pages, views := [][2]string{}, leadViews
	if slices.ContainsFunc(held, func(e navigation.Extra) bool { return e.URL == workspace }) {
		pages, views = append(pages, [2]string{workspace, "My workspace"}), appointedViews
	}
	view := viewOf(query, views)
	if r.Program != nil && (view == "overview" || view == "analysis") {
		blocks, ok, err := r.Program(ctx, p, query)
		if err != nil {
			return nil, err
		}
		if ok {
			header := &screensv1.PageHeader{Eyebrow: "Regional programs", Title: "Home", Description: "What needs you, how each country stands, and your day.",
				Actions: []*screensv1.PageAction{{Key: "button", Label: "Schedule", Primary: true, Enabled: true, Drawer: true, Href: "/regional/meetings/plan"}}}
			if view == "analysis" {
				// One of the older views, opened from Countries.
				header = &screensv1.PageHeader{Eyebrow: "Regional programs", Title: "The year compared", Description: "Each country side by side, and the region month by month.", BackLabel: "Countries", BackHref: "/regional/program/countries"}
			}
			return &screensv1.GetPageResponse{WebPath: Path, Blocks: blocks, Header: header}, nil
		}
	}
	if view == "analysis" {
		view = "overview" // The appointment ended: the view went with it.
	}
	d := &leadPage{RegionalLead: r, p: p, fy: fy, now: now, today: dayOf(now), oversight: planningoversight.NewService(r.DB, r.Now)}
	var err error
	if d.countries, d.assigned, err = schooldirectory.RegionCountries(ctx, r.DB, p.StaffProfileID); err != nil {
		return nil, err
	}
	if d.work, err = d.oversight.RegionWork(ctx, p, fy); err != nil {
		return nil, err
	}
	d.total = d.oversight.FiguresOf(d.work)
	if d.places, err = d.placesOf(ctx); err != nil {
		return nil, err
	}
	if d.home, err = ccelead.HomeOf(ctx, r.DB, p, now); err != nil {
		return nil, err
	}
	if d.follow, err = d.followUps(ctx); err != nil {
		return nil, err
	}
	if d.roster, err = d.rosterOf(ctx); err != nil {
		return nil, err
	}
	reach, err := d.reachWords(ctx)
	if err != nil {
		return nil, err
	}
	blocks := []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_ScopeLine{ScopeLine: reach}}, filterBar(view, yearFilter(fy, options))}
	if !d.assigned {
		blocks = append(blocks, pagedraw.Card("", "", pagedraw.Text("No countries are assigned to your account yet, so this dashboard reads every "+
			"country on the platform. An administrator narrows it to your region on your staff record, under geography.", "info")))
	}
	blocks = append(blocks, d.oversight.RegionStrip(d.work, "Regional pulse"))
	if list := d.attention(); len(list) > 0 {
		blocks = append(blocks, concerns("Needs your attention", list))
	}
	blocks = append(blocks, viewTabs(view, views, url.Values{"fy": {fy}}, pages...))
	body, err := d.body(ctx, view, query)
	if err != nil {
		return nil, err
	}
	return &screensv1.GetPageResponse{WebPath: Path, Blocks: append(blocks, body...), Header: leadHeader(fy)}, nil
}

func leadHeader(fy string) *screensv1.PageHeader {
	return &screensv1.PageHeader{Eyebrow: "Regional CCE leadership", Title: "Regional Program Lead Dashboard",
		Description: "Strategic direction, coaching and delivery for Christ-Centered Education across your region's country programs.",
		Actions:     []*screensv1.PageAction{open("Open Planning Oversight", "/team-planning-oversight/?fy="+url.QueryEscape(fy), true)}}
}

func (d *leadPage) body(ctx context.Context, view string, query url.Values) ([]*screensv1.PageBlock, error) {
	type section func() ([]*screensv1.PageBlock, error)
	ready := func(b *screensv1.PageBlock) section {
		return func() ([]*screensv1.PageBlock, error) { return []*screensv1.PageBlock{b}, nil }
	}
	var (
		coaching   = ready(d.rosterTable(query))
		rhythm     = ready(d.home.Rhythm)
		sent       = ready(d.followCard())
		report     = ready(d.home.Report)
		mix        = ready(d.deliveryMix())
		needs      = section(func() ([]*screensv1.PageBlock, error) { return d.needs(ctx, query) })
		quality    = section(func() ([]*screensv1.PageBlock, error) { return d.trainingQuality(ctx, query) })
		priorities = section(func() ([]*screensv1.PageBlock, error) { return d.priorities(ctx) })
		networks   = section(func() ([]*screensv1.PageBlock, error) { return d.networks(ctx) })
		impact     = section(func() ([]*screensv1.PageBlock, error) { return d.impact(ctx) })
	)
	order := map[string][]section{
		"overview":   {coaching, needs, quality, mix, priorities, rhythm, report, networks, impact, sent},
		"coaching":   {coaching, rhythm, sent},
		"programmes": {needs, priorities, quality, mix, networks},
		"reporting":  {report, impact},
	}[view]
	var out []*screensv1.PageBlock
	for _, s := range order {
		blocks, err := s()
		if err != nil {
			return nil, err
		}
		out = append(out, blocks...)
	}
	return out, nil
}

// placesOf is each piece of work's country: its school's region's, else its
// cluster's district's region's, else the cluster's own region's.
func (d *leadPage) placesOf(ctx context.Context) ([]string, error) {
	schools, clusters := map[string]string{}, map[string]string{}
	for _, w := range d.work {
		if w.School != "" {
			schools[w.School] = ""
		} else if w.Cluster != "" {
			clusters[w.Cluster] = ""
		}
	}
	read := func(sql string, into map[string]string) error {
		if len(into) == 0 {
			return nil
		}
		rows, err := d.DB.Query(ctx, sql, keysOf(into))
		if err != nil {
			return fmt.Errorf("rolehome: placing the region's work: %w", err)
		}
		var id, country string
		_, err = pgx.ForEachRow(rows, []any{&id, &country}, func() error { into[id] = country; return nil })
		if err != nil {
			return fmt.Errorf("rolehome: placing the region's work: %w", err)
		}
		return nil
	}
	if err := read(`SELECT s.id, COALESCE(r.country, '') FROM school s LEFT JOIN region r ON r.id = s.region_id WHERE s.id = ANY($1)`, schools); err != nil {
		return nil, err
	}
	if err := read(`SELECT c.id, COALESCE(NULLIF(dr.country, ''), cr.country, '') FROM cluster c LEFT JOIN district d ON d.id = c.district_id
  LEFT JOIN region dr ON dr.id = d.region_id LEFT JOIN region cr ON cr.id = c.region_id WHERE c.id = ANY($1)`, clusters); err != nil {
		return nil, err
	}
	out := make([]string, len(d.work))
	for i, w := range d.work {
		if w.School != "" {
			out[i] = schools[w.School]
		} else {
			out[i] = clusters[w.Cluster]
		}
	}
	return out, nil
}

func keysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// reachWords says whose work the page reads.
func (d *leadPage) reachWords(ctx context.Context) (string, error) {
	var leads, officers, schools int
	err := d.DB.QueryRow(ctx, `SELECT
  (SELECT count(*) FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.status = 'active' AND u.deleted_at IS NULL
     AND sp.country = ANY($1) AND u.roles @> ARRAY['Program Lead']::varchar[]),
  (SELECT count(*) FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.status = 'active' AND u.deleted_at IS NULL
     AND sp.country = ANY($1) AND u.roles @> ARRAY['CCEO']::varchar[]),
  (SELECT count(*) FROM school s JOIN region r ON r.id = s.region_id WHERE r.country = ANY($1) AND s.deleted_at IS NULL
     AND s.operational_status = ANY($2))`, d.countries, operatingStatuses).Scan(&leads, &officers, &schools)
	if err != nil {
		return "", fmt.Errorf("rolehome: reading the lead's reach: %w", err)
	}
	where := "No countries"
	if len(d.countries) == 1 {
		where = d.countries[0]
	} else if len(d.countries) > 1 {
		where = fmt.Sprintf("%d countries", len(d.countries))
	}
	return fmt.Sprintf("%s · %s · %s · %s, FY %s", where, plural(leads, "Programme Lead", "Programme Leads"),
		plural(officers, "CCEO", "CCEOs"), plural(schools, "school", "schools"), d.fy), nil
}

// ── Programme Leads ─────────────────────────────────────────────────────────

type leadRow struct {
	id, name, country string
	team, officers    int
	figures           planningoversight.Figures
	tone              string
}

type roster struct {
	rows       []leadRow
	unassigned planningoversight.Figures
}

// toneOf is a team's state, in the order a coach would raise it.
func toneOf(f planningoversight.Figures) string {
	switch {
	case f.Planned == 0:
		return "neutral"
	case f.Execution != nil && *f.Execution < executionDanger, f.AtRisk*4 >= f.Planned:
		return "danger"
	case f.Execution != nil && *f.Execution < executionWarning, f.AtRisk > 0:
		return "warning"
	}
	return "success"
}

var toneWords = map[string]string{"neutral": "No plan yet", "danger": "Needs coaching", "warning": "Watch", "success": "On track"}

// rosterOf is every Programme Lead in reach, and any Lead the plan names. A
// Lead whose team planned nothing is the one to call, so the roster starts
// from the people rather than from the plan.
func (d *leadPage) rosterOf(ctx context.Context) (roster, error) {
	byLead := map[string][]planningoversight.WorkItem{}
	seen := map[string]map[string]int{}
	for i, w := range d.work {
		byLead[w.Lead] = append(byLead[w.Lead], w)
		if d.places[i] != "" {
			if seen[w.Lead] == nil {
				seen[w.Lead] = map[string]int{}
			}
			seen[w.Lead][d.places[i]]++
		}
	}
	var out roster
	out.unassigned = d.oversight.FiguresOf(byLead[""])
	delete(byLead, "")
	rows, err := d.DB.Query(ctx, `SELECT sp.id, COALESCE(NULLIF(u.name, ''), u.email, ''), COALESCE(sp.country, ''),
  (SELECT count(DISTINCT a.supervisee_id) FROM staff_supervisor_assignment a JOIN staff_profile t ON t.id = a.supervisee_id
     JOIN "user" tu ON tu.id = t.user_id WHERE a.supervisor_id = sp.id AND tu.status = 'active' AND tu.deleted_at IS NULL)
  FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
 WHERE sp.id = ANY($1) OR (u.status = 'active' AND u.deleted_at IS NULL AND u.roles @> ARRAY['Program Lead']::varchar[] AND sp.country = ANY($2))`,
		keysOf(byLead), d.countries)
	if err != nil {
		return out, fmt.Errorf("rolehome: reading the Programme Leads: %w", err)
	}
	out.rows, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (leadRow, error) {
		var l leadRow
		return l, row.Scan(&l.id, &l.name, &l.country, &l.team)
	})
	if err != nil {
		return out, fmt.Errorf("rolehome: reading the Programme Leads: %w", err)
	}
	for i := range out.rows {
		l := &out.rows[i]
		l.figures = d.oversight.FiguresOf(byLead[l.id])
		l.tone = toneOf(l.figures)
		people := map[string]bool{}
		for _, w := range byLead[l.id] {
			if w.Owner != "" {
				people[w.Owner] = true
			}
		}
		l.officers = len(people)
		if l.country == "" {
			for _, c := range keysOf(seen[l.id]) {
				if l.country == "" || seen[l.id][c] > seen[l.id][l.country] {
					l.country = c
				}
			}
		}
	}
	slices.SortFunc(out.rows, func(a, b leadRow) int {
		order := map[string]int{"danger": 0, "warning": 1, "neutral": 2, "success": 3}
		done := func(f planningoversight.Figures) int {
			if f.Execution == nil {
				return 101
			}
			return *f.Execution
		}
		return cmp.Or(cmp.Compare(order[a.tone], order[b.tone]), cmp.Compare(b.figures.AtRisk, a.figures.AtRisk),
			cmp.Compare(done(a.figures), done(b.figures)), cmp.Compare(a.name, b.name), cmp.Compare(a.id, b.id))
	})
	return out, nil
}

func (d *leadPage) planOf(lead string) string {
	return "/team-planning-oversight/?" + url.Values{"program_lead": {lead}, "fy": {d.fy}}.Encode()
}

func (d *leadPage) rosterTable(query url.Values) *screensv1.PageBlock {
	t := pagedraw.Table("Programme Lead coaching", "No Programme Leads work in your region yet. A Programme Lead appears here once their staff record "+
		"names a country in your region.", "Programme Lead", "Country", "Team", "Planned", "Delivered of due", "At risk", "Awaiting IA", "Follow-ups",
		"Last coaching", "Status", "Team plan")
	t.Subtitle = "Each country Programme Lead's team delivery, most in need of coaching first · FY " + d.fy
	for _, i := range []int{2, 3, 5, 6} {
		t.Columns[i].Numeric = true
	}
	t.HeaderLink = &screensv1.PageLink{Text: "Log a coaching conversation", Href: ccelead.EngagementsPath + "/new?kind=pl_coaching", Drawer: true}
	for _, l := range d.roster.rows {
		delivered := cell("No plan", "")
		switch {
		case l.figures.Execution != nil:
			delivered = cell(fmt.Sprintf("%d%% · %d of %d", *l.figures.Execution, l.figures.DoneOfDue, l.figures.Due), l.tone)
		case l.figures.Planned > 0:
			delivered = cell("Nothing due yet", "")
		}
		flagged := func(n int, tone string) *screensv1.PageCell {
			if n == 0 {
				return cell("0", "")
			}
			return cell(count(n), tone)
		}
		follow := cell("None", "")
		if n := d.follow.byLead[l.id]; n > 0 {
			follow = linked(fmt.Sprintf("%d open", n), "/actions/sent")
		}
		last := "None"
		if on, ok := d.home.Coached[l.id]; ok {
			last = on.Format("2 Jan 2006")
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: l.name, Strong: true}, cell(orDash(l.country), ""),
			cell(count(l.team), ""), cell(count(l.figures.Planned), ""), delivered, flagged(l.figures.AtRisk, "danger"),
			flagged(l.figures.Awaiting, "warning"), follow, cell(last, ""), badge(toneWords[l.tone], l.tone), linked("Open plan", d.planOf(l.id))}})
	}
	return pagedraw.Paged(t, query, "roster_rows_page")
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// ── Follow-ups ──────────────────────────────────────────────────────────────

type followUps struct {
	active, overdue, resolved int
	byLead                    map[string]int
	rows                      []*screensv1.PageDataRow
}

var actionStates = map[string]string{"open": "Open", "acknowledged": "Acknowledged", "in_progress": "In progress", "blocked": "Blocked",
	"overdue": "Overdue", "escalated": "Escalated"}

// followUps are the actions this lead has sent, and where each one stands.
func (d *leadPage) followUps(ctx context.Context) (followUps, error) {
	out := followUps{byLead: map[string]int{}}
	rows, err := d.DB.Query(ctx, `SELECT COALESCE(NULLIF(u.name, ''), 'Unknown recipient'), COALESCE(sp.id, ''), a.requested_action, a.issue_type,
  a.due_date, a.state FROM team_action a LEFT JOIN "user" u ON u.id = a.recipient_id
  LEFT JOIN LATERAL (SELECT id FROM staff_profile WHERE user_id = a.recipient_id ORDER BY id LIMIT 1) sp ON TRUE
 WHERE a.sender_id = $1 AND a.state = ANY($2) ORDER BY a.due_date NULLS LAST, a.detected_at DESC, a.id LIMIT $3`,
		d.p.UserID, keysOf(actionStates), followUpsRead)
	if err != nil {
		return out, fmt.Errorf("rolehome: reading the follow-ups sent: %w", err)
	}
	var who, lead, action, issue, state string
	var due *time.Time
	_, err = pgx.ForEachRow(rows, []any{&who, &lead, &action, &issue, &due, &state}, func() error {
		out.active++
		late := state == "overdue" || (due != nil && due.Before(d.today))
		if late {
			out.overdue++
		}
		if lead != "" {
			out.byLead[lead]++
		}
		if len(out.rows) == followUpRows {
			return nil
		}
		if action == "" {
			action = sentence(issue)
		}
		row := &screensv1.PageDataRow{Label: who, Meta: action + " · " + actionStates[state], Value: "No due date"}
		if due != nil {
			row.Value = "Due " + due.Format("2 Jan")
		}
		if late {
			row.Tone = "danger"
		}
		out.rows = append(out.rows, row)
		return nil
	})
	if err != nil {
		return out, fmt.Errorf("rolehome: reading the follow-ups sent: %w", err)
	}
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM team_action WHERE sender_id = $1 AND state = 'resolved' AND fy = $2`, d.p.UserID, d.fy).
		Scan(&out.resolved); err != nil {
		return out, fmt.Errorf("rolehome: counting the follow-ups resolved: %w", err)
	}
	return out, nil
}

// sentence is a stored key as words ("no_ssa" → "No ssa").
func sentence(key string) string {
	words := strings.ReplaceAll(key, "_", " ")
	if words == "" {
		return ""
	}
	return strings.ToUpper(words[:1]) + words[1:]
}

func (d *leadPage) followCard() *screensv1.PageBlock {
	items := []*screensv1.PagePanelItem{pagedraw.Facts("Open", count(d.follow.active), "Past due", count(d.follow.overdue),
		"Resolved this year", count(d.follow.resolved))}
	if len(d.follow.rows) == 0 {
		items = append(items, pagedraw.Text("No follow-ups are open. Send one to a Programme Lead from their team plan in Planning Oversight.", ""))
	} else {
		items = append(items, dataRows(d.follow.rows))
	}
	return pagedraw.Card("Coaching follow-ups", "Actions you have sent to Programme Leads", append(items, pagedraw.Links("Actions sent", "/actions/sent"))...)
}

// ── Attention ───────────────────────────────────────────────────────────────

const attentionShown = 3

// attention is what needs the lead first, most serious first, three at most.
func (d *leadPage) attention() []concern {
	var out []concern
	oversight := "/team-planning-oversight/?fy=" + url.QueryEscape(d.fy)
	if late := d.home.LateReport; late != nil {
		out = append(out, concern{"danger", late.Format("January") + " CCE report not submitted",
			"It was due to the RVP and the VP of CCE by " + d.home.ReportDue.Format("2 January") + ".", "Open monthly reports", ccelead.ReportsPath})
	}
	if len(d.roster.rows) > 0 && d.roster.rows[0].tone == "danger" {
		worst := d.roster.rows[0]
		body := fmt.Sprintf("%d of %d planned activities at risk", worst.figures.AtRisk, worst.figures.Planned)
		if worst.figures.Execution != nil {
			body += fmt.Sprintf("; %d%% of due work delivered", *worst.figures.Execution)
		}
		out = append(out, concern{"danger", worst.name + " needs coaching", body + ".", "Open their team plan", d.planOf(worst.id)})
	}
	if n := d.home.Attention; n > 0 {
		body := d.home.Worst.Label + " · " + d.home.Worst.Subject
		if d.home.Worst.Note != "" {
			body += ": " + d.home.Worst.Note
		}
		out = append(out, concern{"danger", plural(n, "engagement", "engagements") + " overdue", body + ".", "Open the engagement log", ccelead.EngagementsPath})
	}
	if n := d.follow.overdue; n > 0 {
		out = append(out, concern{"danger", plural(n, "follow-up", "follow-ups") + " past due", "A Programme Lead has not closed an action you sent.",
			"Review actions sent", "/actions/sent"})
	}
	if n := d.roster.unassigned.Planned; n > 0 {
		out = append(out, concern{"warning", plural(n, "activity", "activities") + " without a Programme Lead",
			"Their officers have no supervisor on record, so no Lead is coaching this work.", "See the unassigned work", d.planOf("unassigned")})
	}
	if n := d.total.Awaiting; n > 0 {
		out = append(out, concern{"warning", plural(n, "completed activity", "completed activities") + " awaiting verification",
			"Delivered work earns no credit until Impact Assessment verifies it.", "Open Planning Oversight", oversight})
	}
	if e := d.total.Execution; e != nil && *e < executionWarning {
		out = append(out, concern{"warning", fmt.Sprintf("Regional delivery at %d%% of due work", *e),
			fmt.Sprintf("%d of %d activities due so far are complete.", d.total.DoneOfDue, d.total.Due), "Open Planning Oversight", oversight})
	}
	return out[:min(len(out), attentionShown)]
}

// ── Delivery mix ────────────────────────────────────────────────────────────

func (d *leadPage) deliveryMix() *screensv1.PageBlock {
	title, subtitle := "Programme delivery", "Training, coaching and school follow-up across the region · completed of planned, FY "+d.fy
	if d.total.Planned == 0 {
		return pagedraw.Card(title, subtitle, pagedraw.Text("Nothing is planned in your region for this year yet. Delivery appears here as Programme "+
			"Leads' teams schedule their work.", ""))
	}
	last := len(families) - 1
	work := make([][]planningoversight.WorkItem, len(families))
	for _, w := range d.work {
		at := slices.IndexFunc(families, func(f family) bool { return slices.Contains(f.types, w.Type) })
		if at < 0 {
			at = last
		}
		work[at] = append(work[at], w)
	}
	var items []*screensv1.PagePanelItem
	for i, f := range families {
		n := d.oversight.FiguresOf(work[i])
		if i == last && n.Planned == 0 {
			continue
		}
		value := fmt.Sprintf("%d of %d", n.Completed, n.Planned)
		switch {
		case n.Execution != nil:
			value += fmt.Sprintf(" · %d%% of due", *n.Execution)
		case n.Planned > 0:
			value += " · Nothing due yet"
		default:
			value = "Not planned"
		}
		if n.AtRisk > 0 {
			value += fmt.Sprintf(" · %d at risk", n.AtRisk)
		}
		items = append(items, meter(f.label, value, n.Completed, n.Planned))
	}
	return pagedraw.Card(title, subtitle, items...)
}

// ── SSA needs and training priorities ───────────────────────────────────────

type need struct {
	code    string
	schools int
}

// ranked is the needs most often among the schools' weakest, then by name.
func ranked(needs map[string]int) []need {
	out := []need{}
	for code, n := range needs {
		out = append(out, need{code, n})
	}
	slices.SortFunc(out, func(a, b need) int { return cmp.Or(cmp.Compare(b.schools, a.schools), cmp.Compare(a.code, b.code)) })
	return out[:min(len(out), needsShown)]
}

// needs is what each country's schools most need, and how far plans answer
// it. A school's needs are its three weakest areas on its latest confirmed
// assessment, ties by name.
func (d *leadPage) needs(ctx context.Context, query url.Values) ([]*screensv1.PageBlock, error) {
	type country struct {
		schools, assessed, judged, informed, offPriority, open int
		needs                                                  map[string]int
	}
	at := map[string]*country{}
	region := &country{needs: map[string]int{}}
	for _, c := range d.countries {
		at[c] = &country{needs: map[string]int{}}
	}
	rows, err := d.DB.Query(ctx, `WITH reach AS (SELECT s.id, r.country FROM school s JOIN region r ON r.id = s.region_id
   WHERE r.country = ANY($1) AND s.deleted_at IS NULL AND s.operational_status = ANY($2)),
 latest AS (SELECT DISTINCT ON (x.school_id) x.id, reach.country FROM ssa_record x JOIN reach ON reach.id = x.school_id
   WHERE x.deleted_at IS NULL AND x.verification_status = 'confirmed' AND x.fy = $4 ORDER BY x.school_id, x.date_of_ssa DESC, x.created_at DESC, x.id),
 weakest AS (SELECT latest.id, latest.country, s.intervention,
   row_number() OVER (PARTITION BY latest.id ORDER BY s.score, s.intervention) n FROM latest JOIN ssa_score s ON s.ssa_record_id = latest.id)
 SELECT country, '', count(*) FROM reach GROUP BY country
 UNION ALL SELECT country, 'assessed', count(DISTINCT id) FROM weakest GROUP BY country
 UNION ALL SELECT country, intervention, count(*) FROM weakest WHERE n <= $3 GROUP BY country, intervention`, d.countries, operatingStatuses, needsShown, d.fy)
	if err != nil {
		return nil, fmt.Errorf("rolehome: reading the region's SSA needs: %w", err)
	}
	var where, what string
	var n int
	if _, err = pgx.ForEachRow(rows, []any{&where, &what, &n}, func() error {
		c := at[where]
		switch what {
		case "":
			c.schools, region.schools = n, region.schools+n
		case "assessed":
			c.assessed, region.assessed = n, region.assessed+n
		default:
			c.needs[what] = n
			region.needs[what] += n
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("rolehome: reading the region's SSA needs: %w", err)
	}
	rows, err = d.DB.Query(ctx, `SELECT `+activityCountry+`, count(*), count(*) FILTER (WHERE a.ssa_alignment IN ('priority', 'ssa_collection', 'not_applicable')),
  count(*) FILTER (WHERE a.ssa_alignment = 'off_priority')`+activityPlaces+` AND a.fy = $2 AND a.status = ANY($3) AND a.ssa_alignment <> '' GROUP BY 1`,
		d.countries, d.fy, livePlanStatuses)
	if err != nil {
		return nil, fmt.Errorf("rolehome: reading how plans answer the SSA: %w", err)
	}
	var judged, informed, off int
	if _, err = pgx.ForEachRow(rows, []any{&where, &judged, &informed, &off}, func() error {
		if c := at[where]; c != nil {
			c.judged, c.informed, c.offPriority = judged, informed, off
			region.judged, region.informed, region.offPriority = region.judged+judged, region.informed+informed, region.offPriority+off
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("rolehome: reading how plans answer the SSA: %w", err)
	}
	rows, err = d.DB.Query(ctx, `SELECT r.country, count(*) FROM ssa_recommendation x JOIN school s ON s.id = x.school_id JOIN region r ON r.id = s.region_id
 WHERE r.country = ANY($1) AND x.state IN ('generated', 'accepted', 'deferred') GROUP BY r.country`, d.countries)
	if err != nil {
		return nil, fmt.Errorf("rolehome: reading the needs not yet planned: %w", err)
	}
	if _, err = pgx.ForEachRow(rows, []any{&where, &n}, func() error { at[where].open = n; return nil }); err != nil {
		return nil, fmt.Errorf("rolehome: reading the needs not yet planned: %w", err)
	}
	top := "No confirmed assessment yet"
	if r := ranked(region.needs); len(r) > 0 {
		top = fmt.Sprintf("%s (among the three weakest for %d%% of assessed schools)", schooldirectory.InterventionLabel(r[0].code),
			share(r[0].schools, region.assessed))
	}
	answered := "No plans judged yet"
	if region.judged > 0 {
		answered = fmt.Sprintf("%d%% of %s, %d off-priority", share(region.informed, region.judged), plural(region.judged, "live plan", "live plans"),
			region.offPriority)
	}
	card := pagedraw.Card("SSA needs and training priorities", "What schools most need, and whether plans answer it · FY "+d.fy,
		pagedraw.Facts("Schools with a confirmed SSA this year", count(region.assessed)+" of "+count(region.schools), "Plans informed by the SSA", answered,
			"Top regional need", top), pagedraw.Links("Cluster Oversight", "/cluster-oversight/ssa?fy="+url.QueryEscape(d.fy)))
	t := pagedraw.Table("SSA needs by country", "No country is in your region yet.", "Country", "Assessed", "Most common needs",
		"Plans informed", "Off-priority", "Needs not yet planned")
	t.Footnote = "Needs are the three weakest interventions on each school's latest confirmed SSA of the year. \"Needs not yet planned\" are SSA recommendations " +
		"no plan answers yet."
	for _, name := range d.countries {
		c := at[name]
		words := []string{}
		for _, x := range ranked(c.needs) {
			words = append(words, fmt.Sprintf("%s %d%%", orElse(shortNeeds[x.code], x.code), share(x.schools, c.assessed)))
		}
		if len(words) == 0 {
			words = []string{"No confirmed SSA"}
		}
		informedCell := cell("No plans judged", "")
		if c.judged > 0 {
			pct := share(c.informed, c.judged)
			tone := "danger"
			if pct >= executionWarning {
				tone = "success"
			} else if pct >= executionDanger {
				tone = "warning"
			}
			informedCell = cell(strconv.Itoa(pct)+"%", tone)
		}
		offCell := cell(count(c.offPriority), "")
		if c.offPriority > 0 {
			offCell.Tone = "warning"
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: name, Strong: true}, cell(count(c.assessed)+" of "+count(c.schools), ""),
			cell(strings.Join(words, " · "), ""), informedCell, offCell, cell(count(c.open), "")}})
	}
	return []*screensv1.PageBlock{card, pagedraw.Paged(t, query, "ssa_needs_rows_page")}, nil
}

func orElse(s, other string) string {
	if s == "" {
		return other
	}
	return s
}

// ── Training quality ────────────────────────────────────────────────────────

func (d *leadPage) trainingQuality(ctx context.Context, query url.Values) ([]*screensv1.PageBlock, error) {
	rows, err := d.DB.Query(ctx, `SELECT COALESCE(a.focus_intervention, ''), count(*), count(*) FILTER (WHERE a.status = ANY($3))`+activityPlaces+`
  AND a.fy = $2 AND a.activity_type = ANY($4) AND (a.status = ANY($5) OR a.status = ANY($3)) GROUP BY 1
  ORDER BY COALESCE(a.focus_intervention, '') = '', 2 DESC, 1`, d.countries, d.fy, completedStatuses, trainingTypes, livePlanStatuses)
	if err != nil {
		return nil, fmt.Errorf("rolehome: reading the region's trainings: %w", err)
	}
	t := pagedraw.Table("Trainings by SSA need", "No training is planned in your region this year.", "SSA need targeted", "Planned", "Delivered", "Share delivered")
	for _, c := range t.Columns[1:] {
		c.Numeric = true
	}
	t.HeaderLink = &screensv1.PageLink{Text: "Observe a training", Href: ccelead.EngagementsPath + "/new?kind=training_observation", Drawer: true}
	var focus string
	var planned, delivered, allPlanned, allDelivered int
	if _, err = pgx.ForEachRow(rows, []any{&focus, &planned, &delivered}, func() error {
		label := "No intervention named"
		if focus != "" {
			label = schooldirectory.InterventionLabel(focus)
		}
		allPlanned, allDelivered = allPlanned+planned, allDelivered+delivered
		t.Rows = append(t.Rows, pagedraw.Row(label, count(planned), count(delivered), strconv.Itoa(share(delivered, planned))+"%"))
		return nil
	}); err != nil {
		return nil, fmt.Errorf("rolehome: reading the region's trainings: %w", err)
	}
	seen, err := ccelead.Coaching{DB: d.DB, Now: d.Now}.ObservedIn(ctx, d.p, d.fy)
	if err != nil {
		return nil, err
	}
	shared, average := "All shared", "No ratings yet"
	if seen.Unshared > 0 {
		shared = fmt.Sprintf("%d not shared yet", seen.Unshared)
	}
	if seen.Average != "" {
		average = seen.Average + " of 4"
	}
	items := []*screensv1.PagePanelItem{pagedraw.Facts("Trainings planned", fmt.Sprintf("%s, %d delivered", count(allPlanned), allDelivered),
		"Observed", fmt.Sprintf("%d (%s)", seen.Count, shared), "Average rating", average,
		"Feedback a Programme Lead has not acknowledged", count(seen.Awaiting))}
	if seen.Count == 0 {
		items[0].GetFields().Facts[1].Value = "None yet"
	} else {
		items = append(items, dataRows(seen.Latest))
	}
	card := pagedraw.Card("Training quality", "What your observations of trainings found · FY "+d.fy,
		append(items, pagedraw.Links("Cluster Oversight", "/cluster-oversight/impact?fy="+url.QueryEscape(d.fy)))...)
	return []*screensv1.PageBlock{card, pagedraw.Paged(t, query, "training_quality_rows_page")}, nil
}

// ── Regional priorities ─────────────────────────────────────────────────────

const prioritiesShown = 12

var priorityStates = map[string]string{"draft": "Draft", "under_review": "Under review", "published": "Published", "revised": "Revised"}

// priorities are the regional priorities and how far the plan has carried
// them. A year with none shows the latest cycle that has some, and says so.
func (d *leadPage) priorities(ctx context.Context) ([]*screensv1.PageBlock, error) {
	const title = "Regional priorities"
	register := pagedraw.Links("Priorities register", "/priorities/master")
	var shown *string
	if err := d.DB.QueryRow(ctx, `SELECT fy FROM hr_strategic_priority WHERE level = 'regional' AND status <> 'archived'
 ORDER BY fy = $1 DESC, fy DESC LIMIT 1`, d.fy).Scan(&shown); err != nil && err != pgx.ErrNoRows {
		return nil, fmt.Errorf("rolehome: reading the regional cycle: %w", err)
	}
	if shown == nil {
		return []*screensv1.PageBlock{pagedraw.Card(title, "Regional CCE goals and their milestones", pagedraw.Text("No regional priorities are recorded "+
			"yet. They appear here once the regional plan is entered in the priorities register.", ""), register)}, nil
	}
	rows, err := d.DB.Query(ctx, `SELECT p.id, p.title, p.status, (SELECT count(*) FROM hr_strategic_priority t WHERE t.parent_id = p.id)
  FROM hr_strategic_priority p WHERE p.level = 'regional' AND p.status <> 'archived' AND p.fy = $1 ORDER BY p.sequence, p.title, p.id LIMIT $2`,
		*shown, prioritiesShown)
	if err != nil {
		return nil, fmt.Errorf("rolehome: reading the regional priorities: %w", err)
	}
	type priority struct {
		id, title, status string
		countries         int
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (priority, error) {
		var x priority
		return x, row.Scan(&x.id, &x.title, &x.status, &x.countries)
	})
	if err != nil {
		return nil, fmt.Errorf("rolehome: reading the regional priorities: %w", err)
	}
	ids := make([]string, len(list))
	for i, x := range list {
		ids[i] = x.id
	}
	milestones, targets, of := []string{}, map[string]*big.Rat{}, map[string][]string{}
	rows, err = d.DB.Query(ctx, `SELECT id, priority_id, target_value::text FROM hr_priority_milestone WHERE priority_id = ANY($1) ORDER BY source_order, id`, ids)
	if err != nil {
		return nil, fmt.Errorf("rolehome: reading the priorities' milestones: %w", err)
	}
	var id, parent string
	var target *string
	if _, err = pgx.ForEachRow(rows, []any{&id, &parent, &target}, func() error {
		milestones, of[parent] = append(milestones, id), append(of[parent], id)
		if target != nil {
			targets[id], _ = new(big.Rat).SetString(*target)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("rolehome: reading the priorities' milestones: %w", err)
	}
	progress := map[string]*allocations.Progress{}
	if len(milestones) > 0 {
		if progress, err = allocations.MasterPlanProgress(ctx, d.DB, milestones, *shown, targets, d.today); err != nil {
			return nil, err
		}
	}
	items := []*screensv1.PagePanelItem{}
	for _, x := range list {
		items = append(items, priorityItems(x.title, x.status, x.countries, of[x.id], progress)...)
	}
	subtitle := "FY " + *shown + " regional plan"
	if *shown != d.fy {
		subtitle += ", the most recent regional cycle"
	}
	return []*screensv1.PageBlock{pagedraw.Card(title, subtitle+" · progress linked to the plan", append(items, register)...)}, nil
}

// priorityItems is one priority: its bar, the mean of its milestones' own
// shares, and what is behind it. A priority's milestones measure schools,
// teachers and activities, so their counts are never added together.
func priorityItems(title, status string, countries int, milestones []string, progress map[string]*allocations.Progress) []*screensv1.PagePanelItem {
	var linkedTo, onTrack, planned, done, measured int
	var sum float64
	work, started := false, true
	for _, id := range milestones {
		p := progress[id]
		if p == nil {
			continue
		}
		linkedTo++
		work = work || p.HasWork
		started = started && p.Started
		if p.Planned > 0 {
			planned++
		}
		if p.Completed > 0 {
			done++
		}
		if p.Pct != nil {
			measured++
			sum += *p.Pct
			if p.HasWork && allocations.Classify(p.Pct, true, nil, nil).Tone == "success" {
				onTrack++
			}
		}
	}
	value, bar := "Not linked to the plan yet", 0.0
	switch {
	case linkedTo == 0:
	case !work && !started:
		value = "Not started"
	case !work:
		value = "Nothing planned"
	case measured > 0:
		bar = schooldirectory.PyRound1(sum / float64(measured))
		value = strconv.FormatFloat(bar, 'f', 0, 64) + "%"
	default:
		value = fmt.Sprintf("%d of %s with results", done, plural(planned, "planned milestone", "planned milestones"))
	}
	m := &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Meter{Meter: &screensv1.PageMeter{Label: title, Value: value, Fraction: bar / 100}}}
	words := plural(len(milestones), "milestone", "milestones") + fmt.Sprintf(" · %d linked to the plan", linkedTo)
	if onTrack > 0 {
		words += fmt.Sprintf(" · %d on track", onTrack)
	}
	if countries > 0 {
		words += " · " + plural(countries, "country translation", "country translations")
	}
	if status != "published" {
		words = orElse(priorityStates[status], sentence(status)) + " · " + words
	}
	return []*screensv1.PagePanelItem{m, pagedraw.Text(words, "")}
}

// ── School networks and PLCs ────────────────────────────────────────────────

type network struct {
	clusters, meeting, sessions, attended, withAttendance, schools, clustered int
}

func (n *network) add(m network) {
	n.clusters, n.meeting, n.sessions = n.clusters+m.clusters, n.meeting+m.meeting, n.sessions+m.sessions
	n.attended, n.withAttendance = n.attended+m.attended, n.withAttendance+m.withAttendance
	n.schools, n.clustered = n.schools+m.schools, n.clustered+m.clustered
}

// networks is whether each country's clusters are meeting, and how many
// schools come. A cluster is meeting when a delivered cluster meeting or
// training took place in the last ninety days.
func (d *leadPage) networks(ctx context.Context) ([]*screensv1.PageBlock, error) {
	const title = "School networks and PLCs"
	subtitle := fmt.Sprintf("Clusters meeting in the last %d days", networkDays)
	if len(d.countries) == 0 {
		return []*screensv1.PageBlock{pagedraw.Card(title, subtitle, pagedraw.Text("No country is in your region yet.", ""))}, nil
	}
	rows, err := d.DB.Query(ctx, `WITH net AS (SELECT c.id, COALESCE(dr.country, cr.country) country FROM cluster c
   LEFT JOIN district d ON d.id = c.district_id LEFT JOIN region dr ON dr.id = d.region_id LEFT JOIN region cr ON cr.id = c.region_id
   WHERE c.deleted_at IS NULL AND c.status = 'active' AND (dr.country = ANY($1) OR (c.district_id IS NULL AND cr.country = ANY($1)))),
 held AS (SELECT a.id, a.cluster_id, net.country, (SELECT count(*) FROM cluster_activity_attendance x WHERE x.activity_id = a.id AND x.attended) came
   FROM activity a JOIN net ON net.id = a.cluster_id WHERE a.deleted_at IS NULL AND a.activity_type = ANY($2) AND a.status = ANY($3)
   AND a.planned_date BETWEEN $4 AND $5),
 reach AS (SELECT r.country, count(*) n, count(*) FILTER (WHERE s.cluster_status = 'clustered') clustered FROM school s
   JOIN region r ON r.id = s.region_id WHERE r.country = ANY($1) AND s.deleted_at IS NULL AND s.operational_status = ANY($6) GROUP BY 1)
 SELECT c, (SELECT count(*) FROM net WHERE country = c), (SELECT count(DISTINCT cluster_id) FROM held WHERE country = c),
   (SELECT count(*) FROM held WHERE country = c), (SELECT COALESCE(sum(came), 0)::bigint FROM held WHERE country = c),
   (SELECT count(*) FROM held WHERE country = c AND came > 0), COALESCE(reach.n, 0), COALESCE(reach.clustered, 0)
   FROM unnest($1::text[]) c LEFT JOIN reach ON reach.country = c ORDER BY c`, d.countries,
		append(slices.Clone(meetingTypes), "cluster_training", "cluster_training_ssa_collection"), completedStatuses,
		d.today.AddDate(0, 0, -networkDays), d.today, operatingStatuses)
	if err != nil {
		return nil, fmt.Errorf("rolehome: reading the region's clusters: %w", err)
	}
	var all, n network
	var country string
	list := []*screensv1.PageDataRow{}
	if _, err = pgx.ForEachRow(rows, []any{&country, &n.clusters, &n.meeting, &n.sessions, &n.attended, &n.withAttendance, &n.schools, &n.clustered}, func() error {
		all.add(n)
		words := plural(n.clusters, "cluster", "clusters") + fmt.Sprintf(" · %d meeting · %s", n.meeting, plural(n.sessions, "session", "sessions"))
		if n.withAttendance > 0 {
			words += fmt.Sprintf(" · %.1f schools a session", float64(n.attended)/float64(n.withAttendance))
		}
		row := &screensv1.PageDataRow{Label: country, Meta: words}
		if n.schools > 0 {
			pct := share(n.clustered, n.schools)
			row.Value = fmt.Sprintf("%d%% of schools clustered", pct)
			if pct >= 60 {
				row.Tone = "success"
			} else if pct >= 30 {
				row.Tone = "warning"
			}
		}
		list = append(list, row)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("rolehome: reading the region's clusters: %w", err)
	}
	return []*screensv1.PageBlock{pagedraw.Card(title, subtitle, pagedraw.Facts("Active clusters", count(all.clusters), "Meeting", count(all.meeting),
		"Quiet", count(all.clusters-all.meeting)), dataRows(list))}, nil
}

// ── Programme impact ────────────────────────────────────────────────────────

const (
	ssaTarget      = "6.0"
	countriesShown = 12
)

type ssaYear struct{ schools, assessed, scored int }

// impact is the year's confirmed SSA results, the latest of each school, and
// each country programme's delivery.
func (d *leadPage) impact(ctx context.Context) ([]*screensv1.PageBlock, error) {
	rows, err := d.DB.Query(ctx, `WITH reach AS (SELECT s.id, r.country FROM school s JOIN region r ON r.id = s.region_id
   WHERE r.country = ANY($1) AND s.deleted_at IS NULL AND s.operational_status = ANY($2)),
 latest AS (SELECT DISTINCT ON (x.school_id) x.school_id, COALESCE(x.average_score, (SELECT avg(s.score) FROM ssa_score s WHERE s.ssa_record_id = x.id)) score
   FROM ssa_record x JOIN reach ON reach.id = x.school_id WHERE x.fy = $3 AND x.deleted_at IS NULL AND x.verification_status = 'confirmed'
   ORDER BY x.school_id, x.date_of_ssa DESC, x.created_at DESC, x.id)
 SELECT reach.country, count(*), count(latest.school_id), count(latest.score), COALESCE(sum(latest.score), 0)
   FROM reach LEFT JOIN latest ON latest.school_id = reach.id GROUP BY reach.country`, d.countries, operatingStatuses, d.fy)
	if err != nil {
		return nil, fmt.Errorf("rolehome: reading the year's SSA results: %w", err)
	}
	var all ssaYear
	var total float64
	score := map[string]string{}
	var country string
	var one ssaYear
	var sum float64
	if _, err = pgx.ForEachRow(rows, []any{&country, &one.schools, &one.assessed, &one.scored, &sum}, func() error {
		all.schools, all.assessed, all.scored, total = all.schools+one.schools, all.assessed+one.assessed, all.scored+one.scored, total+sum
		if one.scored > 0 {
			score[country] = strconv.FormatFloat(sum/float64(one.scored), 'f', 1, 64)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("rolehome: reading the year's SSA results: %w", err)
	}
	average := "No confirmed assessment this year"
	if all.scored > 0 {
		average = strconv.FormatFloat(total/float64(all.scored), 'f', 1, 64) + " of 10 (target " + ssaTarget + ")"
	}
	assessed := count(all.assessed) + " of " + count(all.schools)
	if all.schools > 0 {
		assessed += " (" + strconv.FormatFloat(schooldirectory.PyRound1(float64(all.assessed)*100/float64(all.schools)), 'f', -1, 64) + "%)"
	}
	items := []*screensv1.PagePanelItem{pagedraw.Facts("Average SSA score", average, "Schools assessed this year", assessed)}
	if list := d.countryRows(score); len(list) > 0 {
		items = append(items, dataRows(list))
	} else {
		items = append(items, pagedraw.Text("No country programme is in your region yet.", ""))
	}
	return []*screensv1.PageBlock{pagedraw.Card("Country programmes and impact", "Confirmed SSA results and delivery by country · FY "+d.fy,
		append(items, pagedraw.Links("Cluster Oversight", "/cluster-oversight/ssa?fy="+url.QueryEscape(d.fy)))...)}, nil
}

// countryRows is each country programme's delivery. Work whose school or
// cluster names no country is still the region's, and is listed last.
func (d *leadPage) countryRows(score map[string]string) []*screensv1.PageDataRow {
	by := map[string][]planningoversight.WorkItem{}
	for i, w := range d.work {
		by[d.places[i]] = append(by[d.places[i]], w)
	}
	names := slices.Clone(d.countries)
	for _, c := range keysOf(by) {
		if c != "" && !slices.Contains(names, c) {
			names = append(names, c)
		}
	}
	if len(by[""]) > 0 {
		names = append(names, "")
	}
	out := []*screensv1.PageDataRow{}
	for _, name := range names[:min(len(names), countriesShown)] {
		leads, officers, schools := map[string]bool{}, map[string]bool{}, map[string]bool{}
		for _, w := range by[name] {
			leads[w.Lead] = true
			if w.Planned() {
				officers[w.Owner] = true
			}
			if w.Reached() {
				schools[w.School] = true
			}
		}
		for _, set := range []map[string]bool{leads, officers, schools} {
			delete(set, "")
		}
		f := d.oversight.FiguresOf(by[name])
		words := fmt.Sprintf("%s · %d staff with plans · %s reached · %s planned", plural(len(leads), "PL", "PLs"), len(officers),
			plural(len(schools), "school", "schools"), count(f.Planned))
		if score[name] != "" {
			words += " · SSA " + score[name]
		}
		row := &screensv1.PageDataRow{Label: orElse(name, "No country recorded"), Meta: words}
		if f.Execution != nil {
			row.Value, row.Tone = fmt.Sprintf("%d%% delivered", *f.Execution), toneOf(f)
		}
		out = append(out, row)
	}
	return out
}
