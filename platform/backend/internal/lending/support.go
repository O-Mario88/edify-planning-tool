package lending

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btpages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
)

// The two pages about a school beside its loan: how its finances are run, and
// what the law asks of it. Both read records other people keep: the confirmed
// assessments, the trainings and visits in the plan, and the requirements
// seen at the school. The officer asks for the next step; the school's own
// officer does it.

const (
	aboutFinance     = "financial_health"
	aboutRequirement = "requirement"
	aboutEdTech      = "edtech"

	roleCD = "CountryDirector"
)

// openTask is an assignment x still being worked on.
const openTask = `x.status NOT IN ('verified', 'cancelled')`

// ── financial health ────────────────────────────────────────────────────────

// finance is one school's financial health: its last two confirmed scores,
// and what was done about them.
type finance struct {
	ID, Code, Name, District string
	Now                      float64
	NowOn                    time.Time
	Was                      *float64
	WasOn                    *time.Time
	Held, Planned            *time.Time
	Asked                    string
	AskedBy                  *time.Time
	Practices, InUse         int
	Limit                    float64
}

func (x finance) change() float64 {
	if x.Was == nil {
		return 0
	}
	return x.Now - *x.Was
}

// A point up or down is a change; less than that is the same (the rule the
// profile of a school uses).
func (x finance) falling() bool { return x.change() <= -1 }
func (x finance) rising() bool  { return x.change() >= 1 }
func (x finance) weak() bool    { return x.Now <= x.Limit }

// idle is a school that needs help and has none coming.
func (x finance) idle() bool {
	return (x.falling() || x.weak()) && x.Planned == nil && x.Asked == "" && (x.Held == nil || !x.Held.After(x.NowOn))
}

// stands is what happened about the school's finances, in one line.
func (x finance) stands() string {
	words := "Nothing planned"
	switch {
	case x.Planned != nil:
		words = "Training or visit planned for " + day(x.Planned)
	case x.Held != nil && x.Held.After(x.NowOn):
		words = "Helped on " + day(x.Held) + ". The next assessment shows the result"
	case x.rising() && x.Held != nil && x.WasOn != nil && x.Held.After(*x.WasOn):
		words = "Helped on " + day(x.Held) + ", and the last assessment is better"
	case x.Asked != "":
		words = "Asked " + x.Asked + ", due " + day(x.AskedBy)
	case x.Held != nil && x.WasOn != nil && x.Held.After(*x.WasOn):
		words = "Helped on " + day(x.Held) + ", before the last assessment"
	}
	if x.Practices > 0 {
		words += fmt.Sprintf(". %d of %d good practices in use", x.InUse, x.Practices)
	}
	return words
}

// finances are the schools with a confirmed score, the furthest fallen first.
func (s *Service) finances(ctx context.Context, reach func(*btportfolio.Args) string, on time.Time) ([]finance, error) {
	a := &btportfolio.Args{}
	done, day := a.Add(delivered), a.Add(on)
	rows, err := s.pool.Query(ctx, `WITH scored AS (SELECT r.school_id, c.score::float8 AS score, r.date_of_ssa, row_number() OVER (PARTITION BY r.school_id ORDER BY r.date_of_ssa DESC, r.id DESC) AS n
   FROM ssa_record r JOIN ssa_score c ON c.ssa_record_id = r.id AND c.intervention = 'financial_health' WHERE r.deleted_at IS NULL AND r.verification_status = 'confirmed'),
 work AS (SELECT u.school_id, max(COALESCE(a.actual_delivery_date, a.planned_date)) FILTER (WHERE a.status = ANY(`+done+`)) AS held,
    min(a.planned_date) FILTER (WHERE a.status <> ALL(`+done+`) AND a.status NOT IN ('cancelled', 'canceled', 'rejected') AND a.planned_date >= `+day+`::date) AS planned
   FROM activity a, LATERAL (SELECT a.school_id UNION SELECT unnest(a.attended_school_ids)) u(school_id) WHERE a.deleted_at IS NULL AND u.school_id IS NOT NULL AND `+financialTopic+` GROUP BY 1),
 asked AS (SELECT DISTINCT ON (k.school_id) k.school_id, COALESCE(u.name, '') AS who, x.due_date FROM org_structure.school_ask k JOIN hr_extra_assignment x ON x.id = k.task_id LEFT JOIN "user" u ON u.id = x.assignee_id
   WHERE k.about = 'financial_health' AND `+openTask+` ORDER BY k.school_id, k.created_at DESC),
 seen AS (SELECT DISTINCT ON (c.school_id) c.school_id, p.practices FROM bt_financial_practice_assessment p JOIN bt_case c ON c.id = p.case_id ORDER BY c.school_id, p.assessed_on DESC, p.created_at DESC)
SELECT s.id, COALESCE(s.school_id, ''), COALESCE(s.name, ''), COALESCE(d.name, ''), n.score, n.date_of_ssa, w.score, w.date_of_ssa, k.held::timestamptz, k.planned::timestamptz, COALESCE(q.who, ''), q.due_date::timestamptz,
  (SELECT count(*)::int FROM jsonb_each(CASE jsonb_typeof(e.practices) WHEN 'object' THEN e.practices ELSE '{}' END)), (SELECT count(*)::int FROM jsonb_each(CASE jsonb_typeof(e.practices) WHEN 'object' THEN e.practices ELSE '{}' END) v WHERE v.value = 'true'),
  COALESCE((SELECT financial_health_max_score::float8 FROM bt_policy WHERE active ORDER BY fy DESC LIMIT 1), 5.5)
FROM scored n JOIN school s ON s.id = n.school_id LEFT JOIN district d ON d.id = s.district_id LEFT JOIN scored w ON w.school_id = n.school_id AND w.n = 2
 LEFT JOIN work k ON k.school_id = s.id LEFT JOIN asked q ON q.school_id = s.id LEFT JOIN seen e ON e.school_id = s.id
WHERE n.n = 1 AND s.deleted_at IS NULL AND `+reach(a)+` ORDER BY n.score - COALESCE(w.score, n.score), n.score, s.name, s.id`, *a...)
	return gather[finance](rows, err, "the schools' financial health")
}

func score(v float64) string {
	return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0")
}

// tabbed is one tab of a page about schools.
type tabbed[T any] struct {
	key, label string
	has        func(T) bool
}

func tabsOf[T any](label, path string, query url.Values, show string, all []T, list []tabbed[T]) (*screensv1.PageBlock, []T) {
	out, chosen := &screensv1.PageLinkTabs{Label: label}, []T{}
	for _, t := range list {
		mine := []T{}
		for _, x := range all {
			if t.has(x) {
				mine = append(mine, x)
			}
		}
		if t.key == show {
			chosen = mine
		}
		out.Tabs = append(out.Tabs, &screensv1.PageLinkTab{Label: fmt.Sprintf("%s (%d)", t.label, len(mine)), Href: kept(path, query, "show", t.key), Active: t.key == show})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: out}}, chosen
}

// held is the value of a tab in the address, or the first tab with a school.
func held[T any](query url.Values, all []T, list []tabbed[T]) string {
	show := query.Get("show")
	if slices.ContainsFunc(list, func(t tabbed[T]) bool { return t.key == show }) {
		return show
	}
	for _, t := range list {
		if slices.ContainsFunc(all, t.has) {
			return t.key
		}
	}
	return list[0].key
}

// schoolFilters are the search and the district, over the schools listed.
func schoolFilters(query url.Values, show string, districts []string, more ...*screensv1.PageFilter) *screensv1.PageBlock {
	slices.Sort(districts)
	options := [][2]string{}
	for _, d := range slices.Compact(districts) {
		if d != "" {
			options = append(options, [2]string{d, d})
		}
	}
	f := &screensv1.PageFilters{Hidden: map[string]string{"show": show}, Filters: []*screensv1.PageFilter{{Name: "q", Label: "Find school", Value: query.Get("q")}, pick("district", "District", "Every district", query.Get("district"), options)}}
	f.Filters = append(f.Filters, more...)
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Filters{Filters: f}}
}

func matches(query url.Values, name, code, district string) bool {
	words := strings.ToLower(strings.TrimSpace(query.Get("q")))
	return (query.Get("district") == "" || query.Get("district") == district) && strings.Contains(strings.ToLower(name+" "+code), words)
}

func (s *Service) financePage(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, error) {
	reach, err := s.schoolsOf(ctx, p)
	if err != nil {
		return nil, err
	}
	all, err := s.finances(ctx, reach, today(s.now()))
	if err != nil {
		return nil, err
	}
	districts := []string{}
	for _, x := range all {
		districts = append(districts, x.District)
	}
	list := slices.DeleteFunc(slices.Clone(all), func(x finance) bool { return !matches(query, x.Name, x.Code, x.District) })
	tabs := []tabbed[finance]{{"falling", "Falling", finance.falling}, {"weak", "Weak", finance.weak}, {"idle", "Nothing planned", finance.idle}, {"rising", "Rising", finance.rising}, {"all", "All assessed", func(finance) bool { return true }}}
	show := held(query, list, tabs)
	bar, chosen := tabsOf("Schools", btpages.FinancePath, query, show, list, tabs)
	page := &screensv1.GetPageResponse{WebPath: btpages.FinancePath, Header: &screensv1.PageHeader{Title: "School finances", Description: "Schools whose financial health score is falling or weak, and what is being done"}}
	if n := count(chosen, finance.idle); asks(p.ActiveRole) && n > 0 && show != "all" && show != "rising" {
		page.Header.Actions = []*screensv1.PageAction{button("ask", "Ask for training", asking(aboutFinance, "", query.Get("district"), show), true)}
	}
	t := table("", "No school is in this list.", []string{"Before", "Now", "Change"}, "School", "District", "Before", "Now", "Change", "What is being done", "")
	for _, x := range chosen {
		before, change := "—", &cell{Text: "—"}
		if x.Was != nil {
			before = score(*x.Was)
			change = number(signed(x.change()))
			switch {
			case x.falling():
				change.Tone = "danger"
			case x.rising():
				change.Tone = "success"
			}
		}
		last := &cell{}
		switch {
		case x.idle() && asks(p.ActiveRole):
			last = acts(button("", "Ask", asking(aboutFinance, x.ID, "", ""), false))
		case (x.falling() || x.weak()) && x.Planned == nil && plans(p.ActiveRole):
			last = acts(open("Plan training", "/planning?q="+url.QueryEscape(x.Code)))
		}
		t.Rows = append(t.Rows, row(linked(x.Name, "/schools/"+x.Code), text(x.District), number(before), number(score(x.Now)), change, text(x.stands()), last))
	}
	b := pagedraw.Paged(t, query, "page")
	limit := 5.5
	if len(all) > 0 {
		limit = all[0].Limit
	}
	b.GetTable().Footnote = "The last two confirmed school self-assessments, out of 10. Falling is one point or more down. Weak is " + score(limit) + " or less."
	page.Blocks = []*screensv1.PageBlock{bar, schoolFilters(query, show, districts), b}
	return page, nil
}

func signed(v float64) string {
	if v > 0 {
		return "+" + score(v)
	}
	return strings.Replace(score(v), "-", "−", 1)
}

func count[T any](list []T, is func(T) bool) int {
	n := 0
	for _, x := range list {
		if is(x) {
			n++
		}
	}
	return n
}

// asks is who asks a school's officer for something; plans is who plans it.
func asks(role string) bool  { return role == roleBTO || role == roleCD }
func plans(role string) bool { return role == roleCCEO || role == rolePL }

// ── what the law asks of a school ───────────────────────────────────────────

// owing is a requirement a that is not met, on the day $1: said so, or met
// until a day that has passed.
const owing = `(a.status IN ('action_required', 'not_started', 'expired') OR a.status = 'compliant' AND a.expiry_date < $1::date)`

// renewSoon is how many days before its end a paper is to be renewed.
const renewSoon = 60

var standings = desk.Choices{{"compliant", "Met"}, {"in_progress", "In progress"}, {"action_required", "Not met"}, {"exempt", "Not needed for this school"}}

type requirement struct {
	ID, Label, Authority string
	Months               *int
}

func (s *Service) requirements(ctx context.Context) ([]requirement, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, label, responsible_authority, renewal_months::int FROM bt_compliance_requirement WHERE active ORDER BY label, id`)
	return gather[requirement](rows, err, "the requirements")
}

// seenAt is how one requirement stands at one school.
type seenAt struct {
	ID, School, Requirement, Status, Checked, Number, Note string
	Expires                                                *time.Time
	At                                                     time.Time
}

func (x seenAt) owes(on time.Time) bool {
	return slices.Contains([]string{"action_required", "not_started", "expired"}, x.Status) || x.Status == "compliant" && x.Expires != nil && x.Expires.Before(on)
}

func (x seenAt) known() bool {
	return x.ID != "" && x.Status != "unknown" && x.Status != "not_assessed"
}

func (x seenAt) renews(on time.Time) bool {
	return x.Status == "compliant" && x.Expires != nil && !x.Expires.Before(on) && x.Expires.Before(on.AddDate(0, 0, renewSoon))
}

func (x seenAt) badge(on time.Time) *screensv1.PageBadge {
	b := &screensv1.PageBadge{Text: "Not checked", Tone: "neutral"}
	switch {
	case !x.known():
		return b
	case x.Status == "compliant" && x.owes(on), x.Status == "expired":
		b.Text, b.Tone = "Expired", "danger"
	case x.owes(on):
		b.Text, b.Tone = "Not met", "danger"
	case x.renews(on):
		b.Text, b.Tone = "Renew by "+x.Expires.Format("2 Jan"), "warning"
	case x.Status == "compliant":
		b.Text, b.Tone = "Met", "success"
	case x.Status == "exempt":
		b.Text = "Not needed"
	default:
		b.Text, b.Tone = "In progress", "info"
	}
	switch x.Checked {
	case "pending":
		b.Text += ", to confirm"
		if b.Tone == "danger" || b.Tone == "success" {
			b.Tone = "info"
		}
	case "returned":
		b.Text, b.Tone = "Sent back", "warning"
	}
	return b
}

// followUp is who was asked about one requirement of a school, and by when.
type followUp struct {
	School, Requirement, Who string
	By                       *time.Time
}

// papers is one school with how each requirement stands.
type papers struct {
	ID, Code, Name, District string
	asked                    map[string]followUp // by requirement
	has                      map[string]seenAt
	of                       []requirement
	on                       time.Time
}

func (x papers) any(is func(seenAt) bool) bool {
	return slices.ContainsFunc(x.of, func(r requirement) bool { return is(x.has[r.ID]) })
}

func (x papers) owes() bool {
	return x.any(func(a seenAt) bool { return a.Checked == "verified" && a.owes(x.on) })
}
func (x papers) waits() bool {
	return x.any(func(a seenAt) bool { return a.known() && a.Checked == "pending" })
}
func (x papers) renews() bool {
	return x.any(func(a seenAt) bool { return a.Checked == "verified" && a.renews(x.on) })
}
func (x papers) unknown() bool {
	return x.any(func(a seenAt) bool { return !a.known() || a.Checked == "returned" })
}

func (s *Service) papersOf(ctx context.Context, reach func(*btportfolio.Args) string, of []requirement, on time.Time) ([]papers, error) {
	ids := []string{}
	for _, r := range of {
		ids = append(ids, r.ID)
	}
	a := &btportfolio.Args{}
	type line struct {
		ID, Code, Name, District string
	}
	rows, err := s.pool.Query(ctx, `SELECT s.id, COALESCE(s.school_id, ''), COALESCE(s.name, ''), COALESCE(d.name, '') FROM school s LEFT JOIN district d ON d.id = s.district_id
WHERE s.deleted_at IS NULL AND s.operational_status = 'active' AND `+reach(a)+` ORDER BY s.name, s.id`, *a...)
	list, err := gather[line](rows, err, "the schools")
	if err != nil {
		return nil, err
	}
	rows, err = s.pool.Query(ctx, `SELECT DISTINCT ON (c.school_id, a.requirement_id) a.id, c.school_id, a.requirement_id, a.status, a.ia_status, a.registration_number, a.ia_note, a.expiry_date::timestamptz, a.assessed_at
FROM bt_school_compliance_assessment a JOIN bt_case c ON c.id = a.case_id WHERE a.requirement_id = ANY($1) ORDER BY c.school_id, a.requirement_id, a.assessed_at DESC`, ids)
	seen, err := gather[seenAt](rows, err, "the requirements seen")
	if err != nil {
		return nil, err
	}
	has := map[string]map[string]seenAt{}
	for _, x := range seen {
		if has[x.School] == nil {
			has[x.School] = map[string]seenAt{}
		}
		has[x.School][x.Requirement] = x
	}
	rows, err = s.pool.Query(ctx, `SELECT DISTINCT ON (q.school_id, q.requirement_id) q.school_id, q.requirement_id, COALESCE(u.name, ''), x.due_date::timestamptz FROM org_structure.school_ask q JOIN hr_extra_assignment x ON x.id = q.task_id LEFT JOIN "user" u ON u.id = x.assignee_id
WHERE q.about = 'requirement' AND q.requirement_id = ANY($1) AND `+openTask+` ORDER BY q.school_id, q.requirement_id, q.created_at DESC`, ids)
	follow, err := gather[followUp](rows, err, "the follow-ups")
	if err != nil {
		return nil, err
	}
	asked := map[string]map[string]followUp{}
	for _, x := range follow {
		if asked[x.School] == nil {
			asked[x.School] = map[string]followUp{}
		}
		asked[x.School][x.Requirement] = x
	}
	out := make([]papers, len(list))
	for i, x := range list {
		out[i] = papers{x.ID, x.Code, x.Name, x.District, asked[x.ID], has[x.ID], of, on}
	}
	return out, nil
}

func paperTabs(role string) []tabbed[papers] {
	out := []tabbed[papers]{{"owing", "Not met", papers.owes}, {"waiting", "To confirm", papers.waits}, {"renew", "To renew", papers.renews}, {"unknown", "Not checked", papers.unknown}, {"all", "All schools", func(papers) bool { return true }}}
	if role == roleIA {
		out[0], out[1] = out[1], out[0]
	}
	return out
}

func (s *Service) requirementsPage(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, error) {
	role, on := p.ActiveRole, today(s.now())
	page := &screensv1.GetPageResponse{WebPath: btpages.GovernmentPath, Header: &screensv1.PageHeader{Title: "Government requirements", Description: "What each school still has to put in order with the authorities"}}
	of, err := s.requirements(ctx)
	if err != nil {
		return nil, err
	}
	if asks(role) {
		page.Header.Actions = []*screensv1.PageAction{button("add", "Add requirement", btpages.GovernmentPath+"/add", len(of) == 0)}
	}
	if len(of) == 0 {
		page.Blocks = []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Empty{Empty: "No requirement is listed for this country yet. Business Transformation or the Country Director adds what the law asks of a school here."}}}
		return page, nil
	}
	options := [][2]string{}
	for _, r := range of {
		options = append(options, [2]string{r.ID, r.Label})
	}
	chosenOne := query.Get("requirement")
	if i := slices.IndexFunc(of, func(r requirement) bool { return r.ID == chosenOne }); i >= 0 {
		of = of[i : i+1]
	} else {
		chosenOne = ""
	}
	reach, err := s.schoolsOf(ctx, p)
	if err != nil {
		return nil, err
	}
	all, err := s.papersOf(ctx, reach, of, on)
	if err != nil {
		return nil, err
	}
	districts := []string{}
	for _, x := range all {
		districts = append(districts, x.District)
	}
	list := slices.DeleteFunc(slices.Clone(all), func(x papers) bool { return !matches(query, x.Name, x.Code, x.District) })
	tabs := paperTabs(role)
	show := held(query, list, tabs)
	bar, chosen := tabsOf("Schools", btpages.GovernmentPath, query, show, list, tabs)
	free := count(chosen, func(x papers) bool { return x.unasked() != "" })
	if asks(role) && show == "owing" && chosenOne != "" && free > 0 {
		page.Header.Actions = append([]*screensv1.PageAction{button("ask", "Ask the school officers", asking(aboutRequirement, "", query.Get("district"), show)+"&requirement="+url.QueryEscape(chosenOne), true)}, page.Header.Actions...)
	}
	heads := []string{"School", "District"}
	for _, r := range of {
		heads = append(heads, r.Label)
	}
	t := table("", "No school is in this list.", nil, append(heads, "Follow-up", "")...)
	for _, x := range chosen {
		cells := []*cell{linked(x.Name, "/schools/"+x.Code), text(x.District)}
		for _, r := range of {
			cells = append(cells, pills(x.has[r.ID].badge(on)))
		}
		follow, last := "—", &cell{}
		if said := x.followed(); len(said) > 0 {
			follow = strings.Join(said, ". ")
		}
		switch {
		case role == roleIA && x.waits():
			last = acts(button("", "Confirm", btpages.GovernmentPath+"/confirm?school="+x.ID, true))
		case records(role):
			last = acts(button("", "Record", btpages.GovernmentPath+"/record?school="+x.ID, false))
		case asks(role) && x.unasked() != "":
			last = acts(button("", "Ask", asking(aboutRequirement, x.ID, "", "")+"&requirement="+url.QueryEscape(x.unasked()), false))
		}
		t.Rows = append(t.Rows, row(append(cells, text(follow), last)...))
	}
	b := pagedraw.Paged(t, query, "page")
	b.GetTable().Footnote = "A school nobody has checked is “Not checked”, never “Not met”. Only what Impact Assessment confirmed is counted as not met."
	page.Blocks = []*screensv1.PageBlock{bar, schoolFilters(query, show, districts, pick("requirement", "Requirement", "Every requirement", chosenOne, options)), b}
	return page, nil
}

// unasked is the first requirement a school does not meet that nobody was
// asked to follow up.
func (x papers) unasked() string {
	for _, r := range x.of {
		if a := x.has[r.ID]; a.Checked == "verified" && a.owes(x.on) && x.asked[r.ID].School == "" {
			return r.ID
		}
	}
	return ""
}

// followed says who was asked, naming the requirement when there are several.
func (x papers) followed() []string {
	out := []string{}
	for _, r := range x.of {
		if a := x.asked[r.ID]; a.School != "" {
			words := "Asked " + a.Who + ", due " + day(a.By)
			if len(x.of) > 1 {
				words = r.Label + ": asked " + a.Who + ", due " + day(a.By)
			}
			out = append(out, words)
		}
	}
	return out
}

// records is who sees a school's papers and says how they stand.
func records(role string) bool { return plans(role) || role == roleCD }
