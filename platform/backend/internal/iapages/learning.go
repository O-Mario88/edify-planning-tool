package iapages

// The Programme Learning workspace (/ia/learning/,
// apps.frontend.views.ia_learning_views): what is associated with school
// change across training, lending, EdTech and visits, and the findings
// Impact Assessment draws from it. The findings are saved in
// internal/findingdesk.

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/closedschools"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iaframework"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// LearningPath is the Programme Learning workspace.
const LearningPath = "/ia/learning/"

const (
	findingDraft    = "draft"
	findingInReview = "in_review"
	findingReturned = "returned"
	findingApproved = "approved"
)

func (s *Service) learning(ctx context.Context, p auth.Principal, role Role, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	now := s.now()
	view, fy := query.Get("view"), learningYear(query.Get("fy"), now)
	if labelIn(rules.Learning.Tabs, view) == "" {
		view = learnTraining
	}
	header := &screensv1.PageHeader{Eyebrow: "Analysis & learning", Title: "Programme Learning",
		Description: "Which programmes are associated with school change, how strong that evidence is, and what Impact Assessment concludes from it."}
	records := p.ActiveRole == "ImpactAssessment"
	if records {
		header.Actions = []*screensv1.PageAction{{Key: "record_finding", Label: "Record finding", Enabled: true, Drawer: true, Href: LearningPath + "findings/new?fy=" + fy}}
	}
	tabs := &screensv1.PageLinkTabs{Label: "Programme learning tabs", Scrolls: true}
	for _, t := range rules.Learning.Tabs {
		tabs.Tabs = append(tabs.Tabs, &screensv1.PageLinkTab{Label: t[1], Active: t[0] == view, Href: LearningPath + "?" + url.Values{"view": {t[0]}, "fy": {fy}}.Encode()})
	}
	years := choice{name: "fy", label: "Financial year", value: fy}
	for _, y := range learningYears(now) {
		years.options = append(years.options, [2]string{y, fmt.Sprintf("FY%d → FY%s", mustInt(y)-1, y)})
	}
	var filters []choice
	var body []*screensv1.PageBlock
	var err error
	if view == learnFindings {
		filters, body, err = s.findingsTab(ctx, p, fy, query, now)
	} else {
		filters, body, err = s.programmeBlocks(ctx, p, view, fy, records, query)
	}
	if err != nil {
		return nil, true, err
	}
	blocks := append(workspaceStrip(role), &screensv1.PageBlock{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: tabs}},
		choiceFilters(append([]choice{years}, filters...), map[string]string{"view": view}), panelOf("", textItem(rules.Learning.Descriptions[view])))
	return &screensv1.GetPageResponse{Header: header, WebPath: LearningPath, Blocks: append(blocks, body...)}, true, nil
}

func labelIn(list [][2]string, value string) string {
	for _, o := range list {
		if o[0] == value {
			return o[1]
		}
	}
	return ""
}

func choiceFilters(list []choice, hidden map[string]string) *screensv1.PageBlock {
	out := &screensv1.PageFilters{Hidden: hidden}
	for _, c := range list {
		if len(c.options) == 0 || (c.blank != "" && len(c.options) < 2) {
			continue
		}
		f := &screensv1.PageFilter{Name: c.name, Value: c.value, Caption: c.label}
		if c.blank != "" {
			f.Options = append(f.Options, &screensv1.PageFilterOption{Label: c.blank})
		}
		for _, o := range c.options {
			f.Options = append(f.Options, &screensv1.PageFilterOption{Value: o[0], Label: o[1]})
		}
		out.Filters = append(out.Filters, f)
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Filters{Filters: out}}
}

// signed is a change with its sign, nothing when it was not measured.
func signed(v *float64) string {
	if v == nil {
		return ""
	}
	return fmt.Sprintf("%+.2f", *v)
}

// evidenceTable is partials/ia/evidence_table.html: its title, a page of its
// rows or the empty state, and its pager.
type evidenceTable struct {
	title, note, param, empty, body string
	columns                         []string
	total                           int
	// rows draws the rows from first up to last.
	rows func(first, last int) []*screensv1.PageRow
}

func (t evidenceTable) blocks(query url.Values) []*screensv1.PageBlock {
	if t.total == 0 {
		return []*screensv1.PageBlock{panelOf(t.title), tableBlock(&screensv1.PageTable{EmptyMessage: t.empty,
			Rows: []*screensv1.PageRow{{Cells: []*screensv1.PageCell{cell(t.empty + " " + t.body)}}}})}
	}
	size := rules.Learning.PageSize
	number, pages := closedschools.PageOf(query.Get(t.param), t.total, size)
	first := (number - 1) * size
	table := &screensv1.PageTable{Columns: columns(t.columns...), Rows: t.rows(first, min(first+size, t.total))}
	for _, r := range table.Rows {
		if len(r.Cells) > len(table.Columns) {
			table.Columns = append(table.Columns, &screensv1.PageColumn{})
			break
		}
	}
	title := panelOf(t.title)
	if t.note != "" {
		title = panelOf(t.title, textItem(t.note))
	}
	out := []*screensv1.PageBlock{title, tableBlock(table)}
	if pages > 1 {
		out = append(out, closedschools.PagerPanel(t.param, number, pages, t.total, size, query, rules.QueryKeysNotPassed))
	}
	return out
}

func opens(label, href string) *screensv1.PageCell {
	return &screensv1.PageCell{Actions: []*screensv1.PageAction{{Key: "button", Label: label, Enabled: true, Drawer: true, Href: href}}}
}

func (s *Service) programmeBlocks(ctx context.Context, p auth.Principal, view, fy string, records bool, query url.Values) ([]choice, []*screensv1.PageBlock, error) {
	l, scope, err := s.learners(ctx, p, fy)
	if err != nil {
		return nil, nil, err
	}
	t, err := s.programmeTab(ctx, p, view, l, scope, query)
	if err != nil {
		return nil, nil, err
	}
	blocks := []*screensv1.PageBlock{tileStrip(rules.Learning.OutputsNote, t.outputs)}
	compared := fmt.Sprintf("%d of %d schools have comparable confirmed SSAs in both years", len(l.windows), len(l.ids))
	if l.tooClose > 0 {
		compared += fmt.Sprintf("; %d more were assessed too close together to compare.", l.tooClose)
	} else {
		compared += "."
	}
	blocks = append(blocks, evidenceTable{title: "What changed · " + l.period(), note: rules.Learning.Design, param: "outcomes_page", total: len(t.shown),
		empty: "Nothing to compare yet", body: compared,
		columns: []string{"Programme", "Delivery", "Outcome", "Schools (exposed / comparison)", "Coverage", "Median change (exposed / comparison)", "Difference", "Verdict (Holm)", "Evidence"},
		rows: func(first, last int) []*screensv1.PageRow {
			rows := []*screensv1.PageRow{}
			for _, r := range t.shown[first:last] {
				rows = append(rows, r.drawn(fy, records))
			}
			return rows
		}}.blocks(query)...)
	for _, c := range t.caveats {
		blocks = append(blocks, panelOf("", textItem(c)))
	}
	if view == learnTraining {
		blocks = append(blocks, evidenceTable{title: "Intervention contribution (association) · " + l.period(), note: "Every SSA domain, all verified trainings and visits",
			param: "contribution_page", total: len(t.contribution), empty: "No confirmed SSA pairs", body: "Movement needs confirmed assessments in both years for the same school.",
			columns: []string{"Intervention", "Schools measured", "Median change", "Median change without focused work", "Improved / declined", "Focused trainings · visits", "Change rule", "Evidence"},
			rows: func(first, last int) []*screensv1.PageRow {
				rows := []*screensv1.PageRow{}
				for _, c := range t.contribution[first:last] {
					rows = append(rows, c.drawn())
				}
				return rows
			}}.blocks(query)...)
	}
	said, err := s.saidInTheField(ctx, t)
	if err != nil {
		return nil, nil, err
	}
	pairs := fmt.Sprintf("Pairs: a confirmed SSA in FY%s and FY%s for the same school, at least 120 days apart (%d of %d schools in scope", l.prev, l.fy, len(l.windows), len(l.ids))
	if l.tooClose > 0 {
		pairs += fmt.Sprintf("; %d assessed too close together are not compared", l.tooClose)
	}
	blocks = append(blocks, said, panelOf("How these figures are made", textItem(pairs+")."),
		textItem("Exposure: IA-verified work, a disbursed loan or a confirmed deployment dated between the school's two readings."),
		textItem("Comparison: schools that started below 7.0 on the outcome domain, with no exposure of the same kind on it. Groups under 8 schools on either side say \"insufficient data\"."),
		textItem("Each table is one family of tests: p-values are Holm-corrected and the verdict reads the corrected value."),
		textItem("Evidence grades: insufficient (under 8 schools), descriptive (before and after, or a weakened comparison) and association (a sound comparison). No grade is causal.")))
	return t.filters, blocks, nil
}

func (r LearningRow) drawn(fy string, records bool) *screensv1.PageRow {
	coverage, medians, verdict := "Not known", "Not measured", r.Verdict
	if r.Coverage != nil {
		coverage = fmt.Sprintf("%d%% of %d reached", *r.Coverage, *r.Reached)
	}
	if r.MedianExposed != nil || r.MedianComparison != nil {
		medians = or(signed(r.MedianExposed), "—") + " / " + or(signed(r.MedianComparison), "—")
	}
	if r.PAdjusted != nil {
		verdict += " (p " + pyFloat(*r.PAdjusted) + ")"
	}
	row := &screensv1.PageRow{Cells: []*screensv1.PageCell{dashCell(r.Label), dashCell(r.Detail), dashCell(r.Outcome), cell(fmt.Sprintf("%d / %d", r.Exposed, r.Comparison)),
		cell(coverage), cell(medians), dashCell(signed(r.Difference)), cell(verdict), cell(r.GradeLabel)}}
	if records {
		row.Cells = append(row.Cells, opens("Record finding", LearningPath+"findings/new?"+url.Values{"row": {r.Key}, "fy": {fy}}.Encode()))
	}
	return row
}

func (c contribution) drawn() *screensv1.PageRow {
	change, moved := signed(c.change), ""
	switch {
	case c.measured < evidenceMinN:
		change = fmt.Sprintf("n too small (%d)", c.measured)
	case c.change == nil:
		change = "Not measured"
	}
	if c.improved != nil {
		moved = fmt.Sprintf("%d%% / %d%%", *c.improved, *c.declined)
	}
	return &screensv1.PageRow{Cells: []*screensv1.PageCell{cell(c.label), cell(strconv.Itoa(c.measured)), cell(change), cell(or(signed(c.without), "Not enough schools")),
		dashCell(moved), cell(fmt.Sprintf("%d · %d", c.trainings, c.visits)), dashCell(c.rule), cell(rules.Learning.GradeLabels[c.grade])}}
}

func (s *Service) saidInTheField(ctx context.Context, t learningTab) (*screensv1.PageBlock, error) {
	themes, err := s.fieldThemes(ctx, t.work)
	if err != nil {
		return nil, err
	}
	feedback, err := s.visitFeedback(ctx, t.work)
	if err != nil {
		return nil, err
	}
	if len(themes) == 0 {
		themes = []string{"No coded challenges in debriefs linked to this work."}
	}
	if len(feedback) == 0 {
		feedback = []string{"No visit feedback recorded on this work."}
	}
	items := []*screensv1.PagePanelItem{textItem("Qualitative evidence beside the figures")}
	for _, list := range append([]evidenceList{{title: "Field challenges reported", lines: themes}, {title: "Latest visit feedback", lines: feedback}}, t.panels...) {
		items = append(items, headingItem(list.title))
		for _, line := range list.lines {
			items = append(items, textItem(line))
		}
		for _, link := range list.links {
			items = append(items, linkItem(link[0], link[1]))
		}
	}
	return panelOf("What the field says", items...), nil
}

// ── Findings ──

// FindingsReach is visible_findings as a clause over impact_finding f and its
// argument: the reader's own country's, every country's for an Administrator
// and a reader with no country on file.
func FindingsReach(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time) (string, []any, error) {
	switch p.ActiveRole {
	case "Admin":
		return "true", nil, nil
	case "ImpactAssessment", "CountryDirector":
	default:
		return "false", nil, nil
	}
	scope, err := schooldirectory.ResolveScope(ctx, db, p, now)
	if err != nil {
		return "", nil, err
	}
	country := scope.Country
	if country == "" {
		rows, err := db.Query(ctx, `SELECT COALESCE(country, '') FROM staff_profile WHERE user_id = $1 LIMIT 1`, p.UserID)
		if err != nil {
			return "", nil, fmt.Errorf("iapages: the reader's country: %w", err)
		}
		found, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return "", nil, fmt.Errorf("iapages: the reader's country: %w", err)
		}
		country = strings.Join(found, "")
	}
	if country = strings.TrimSpace(country); country == "" {
		return "true", nil, nil
	}
	return "f.country = $1", []any{country}, nil
}

func (s *Service) findingsTab(ctx context.Context, p auth.Principal, fy string, query url.Values, now time.Time) ([]choice, []*screensv1.PageBlock, error) {
	lr := rules.Learning
	reach, args, err := FindingsReach(ctx, s.db, p, now)
	if err != nil {
		return nil, nil, err
	}
	from, to := fyBounds(fy)
	n := len(args)
	var waiting, approved, returned int
	if err := s.db.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FILTER (WHERE f.status = '%s'), count(*) FILTER (WHERE f.status = '%s' AND f.reviewed_at >= $%d AND f.reviewed_at < $%d),
  count(*) FILTER (WHERE f.status = '%s') FROM impact_finding f WHERE %s`, findingInReview, findingApproved, n+1, n+2, findingReturned, reach), append(args[:n:n], from, to)...).
		Scan(&waiting, &approved, &returned); err != nil {
		return nil, nil, fmt.Errorf("iapages: counting the findings: %w", err)
	}
	filters := []choice{{"status", "Status", pick(query, "status", lr.FindingStatuses), "Every status", lr.FindingStatuses},
		{"programme", "Programme", pick(query, "programme", lr.FindingProgrammes), "Every programme", lr.FindingProgrammes}}
	where := reach
	for _, f := range filters {
		if f.value != "" {
			args = append(args, f.value)
			where += fmt.Sprintf(" AND f.%s = $%d", f.name, len(args))
		}
	}
	var total int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM impact_finding f WHERE `+where, args...).Scan(&total); err != nil {
		return nil, nil, fmt.Errorf("iapages: counting the register: %w", err)
	}
	number, _ := closedschools.PageOf(query.Get("register_page"), total, lr.PageSize)
	n = len(args)
	rows, err := s.db.Query(ctx, fmt.Sprintf(`SELECT f.id, f.statement, f.programme, f.metric_snapshot->>'exposed_n', f.metric_snapshot->>'comparison_n', f.metric_snapshot->>'grade_label',
  f.action_owner_role, f.author_id, COALESCE(u.name, 'Unknown'), f.status, f.review_note, f.country
FROM impact_finding f LEFT JOIN "user" u ON u.id = f.author_id WHERE %s ORDER BY f.updated_at DESC, f.created_at DESC LIMIT $%d OFFSET $%d`, where, n+1, n+2),
		append(args, lr.PageSize, max(0, number-1)*lr.PageSize)...)
	if err != nil {
		return nil, nil, fmt.Errorf("iapages: the findings register: %w", err)
	}
	type entry struct {
		id, statement, programme, owner, author, name, status, note, country string
		exposed, compared, grade                                             *string
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (e entry, err error) {
		return e, r.Scan(&e.id, &e.statement, &e.programme, &e.exposed, &e.compared, &e.grade, &e.owner, &e.author, &e.name, &e.status, &e.note, &e.country)
	})
	if err != nil {
		return nil, nil, fmt.Errorf("iapages: the findings register: %w", err)
	}
	reviewer, err := iaframework.NewReviewer(ctx, s.db, p)
	if err != nil {
		return nil, nil, err
	}
	drawn := []*screensv1.PageRow{}
	for _, e := range list {
		figures, status, action := "", labelIn(lr.FindingStatuses, e.status), "Open"
		if e.exposed != nil {
			figures = *e.exposed + " / " + or(deref(e.compared), "None") + " schools · " + deref(e.grade)
		}
		if e.status == findingReturned && e.note != "" {
			status += ": " + e.note
		}
		if e.status == findingInReview {
			may, err := reviewer.May(ctx, e.author, e.country)
			if err != nil {
				return nil, nil, err
			}
			if may {
				action = "Review"
			}
		} else if (e.status == findingDraft || e.status == findingReturned) && e.author == p.UserID && p.ActiveRole == "ImpactAssessment" {
			action = "Edit"
		}
		short := []rune(e.statement)
		drawn = append(drawn, &screensv1.PageRow{Cells: []*screensv1.PageCell{dashCell(string(short[:min(140, len(short))])), cell(labelIn(lr.FindingProgrammes, e.programme)), dashCell(figures),
			dashCell(labelIn(lr.FindingOwners, e.owner)), cell(e.name), cell(status), opens(action, LearningPath+"findings/"+e.id+"/")}})
	}
	tone := func(n int, when string) string {
		if n > 0 {
			return when
		}
		return "info"
	}
	blocks := []*screensv1.PageBlock{tileStrip("Impact findings", []metricTile{
		tile("Impact Findings Awaiting Review", strconv.Itoa(waiting), "reviewed by someone other than the author", tone(waiting, "warning"), ""),
		tile("Impact Findings Approved This Year", strconv.Itoa(approved), "FY"+fy, "info", ""),
		tile("Impact Findings Returned to Authors", strconv.Itoa(returned), "waiting for the author", tone(returned, "danger"), "")})}
	return filters, append(blocks, evidenceTable{title: "Impact findings", param: "register_page", total: total, empty: "No findings recorded",
		body:    "Record a finding from a row of a programme tab; the figures travel with it.",
		columns: []string{"Finding", "Programme", "Figures", "Recommendation for", "Author", "Status"},
		rows:    func(int, int) []*screensv1.PageRow { return drawn }}.blocks(query)...), nil
}

// FindingWords are the names a finding's form and drawer use.
type FindingWords struct{ Programmes, Owners, Statuses, Domains [][2]string }

// Findings answers those names.
func Findings() FindingWords {
	return FindingWords{Programmes: rules.Learning.FindingProgrammes, Owners: rules.Learning.FindingOwners, Statuses: rules.Learning.FindingStatuses,
		Domains: rules.Dashboard.Outcomes.Interventions}
}

// LearningYear is the year asked for when the workspace offers it, and the
// current one otherwise.
func LearningYear(asked string, now time.Time) string { return learningYear(asked, now) }
