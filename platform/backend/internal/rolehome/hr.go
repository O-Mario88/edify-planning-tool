package rolehome

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/debriefs"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrtoday"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

const (
	mattersShown = 6
	rolesShown   = 8
)

var hrViews = [][2]string{{"operations", "Operations"}, {"staffing", "Staffing"}, {"talent", "Talent"}, {"wellbeing", "Wellbeing"},
	{"compliance", "Compliance"}, {"rewards", "Pay & leave"}, {mapView, "Map"}}

// HumanResources is the Regional HR Director's dashboard: staffing,
// performance, employee relations, compliance, and leave and pay, for the
// people the reader may see (apps.accounts.hr_dashboard_service).
type HumanResources struct {
	DB    schooldirectory.Querier
	Now   func() time.Time
	Today *hrtoday.Service
	Map   CountryMap
}

// Page is the dashboard.
func (h HumanResources) Page(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, error) {
	fy, years := yearOf(query, h.Now())
	d, err := h.read(ctx, p, fy, strings.TrimSpace(query.Get("country")), strings.TrimSpace(query.Get("department")))
	if err != nil {
		return nil, err
	}
	view := viewOf(query, hrViews)
	keep := url.Values{"fy": {fy}, "country": {d.country}, "department": {d.department}}
	filters := []*screensv1.PageFilter{yearFilter(fy, years)}
	if len(d.countryOptions) > 1 || d.country != "" {
		filters = append(filters, choiceFilter("country", "Country", "All your countries", d.country, d.countryOptions))
	}
	if len(d.departmentOptions) > 0 {
		filters = append(filters, choiceFilter("department", "Department", "All departments", d.department, d.departmentOptions))
	}
	blocks := []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_ScopeLine{ScopeLine: d.scopeWords() + " · " + strconv.Itoa(d.total.headcount) + " staff"}},
		filterBar(view, filters...)}
	switch {
	case d.none:
		blocks = append(blocks, pagedraw.Card("", "", pagedraw.Text("Your account has no People record, so there is no country or team to report on. "+
			"Ask an administrator to create your staff profile.", "warning")))
	case len(d.staff) == 0:
		blocks = append(blocks, pagedraw.Card("", "", pagedraw.Text("No staff records match "+d.scopeWords()+".", "warning")))
	}
	blocks = append(blocks, pagedraw.Strip("People pulse", d.pulseStrip()...))
	if list := d.attention(); len(list) > 0 {
		blocks = append(blocks, concerns("Leadership attention required", list))
	} else {
		blocks = append(blocks, pagedraw.Card("Leadership attention required", "", pagedraw.Text("Nothing needs leadership attention in "+d.scopeWords()+" right now.", "success")))
	}
	blocks = append(blocks, d.queueStrip(), viewTabs(view, hrViews, keep))
	body, err := d.view(ctx, h.Map, view, query)
	if err != nil {
		return nil, err
	}
	keep.Set("export", "xlsx")
	for k := range keep {
		if keep.Get(k) == "" {
			keep.Del(k)
		}
	}
	waiting := 0
	for _, q := range d.queues {
		waiting += q.Open
	}
	return &screensv1.GetPageResponse{WebPath: Path, Blocks: append(blocks, body...), Header: &screensv1.PageHeader{Eyebrow: "Regional people leadership",
		Title: "Regional HR Director Dashboard", Description: "Staffing, performance, employee relations, wellbeing and employment-law compliance across the " +
			"countries you oversee, with their Country Directors and the RVP.",
		Actions: []*screensv1.PageAction{open("Export report", Path+"?"+keep.Encode(), false), open(fmt.Sprintf("Open HR Today (%d)", waiting), "/hr-today", true)}}}, nil
}

func (d *people) scopeWords() string {
	parts := []string{d.label}
	for _, narrowed := range []string{d.country, d.department} {
		if narrowed != "" && !slices.Contains(parts, narrowed) {
			parts = append(parts, narrowed)
		}
	}
	return strings.Join(parts, " · ")
}

func rate(value *float64) string {
	if value == nil {
		return "—"
	}
	return strconv.FormatFloat(*value, 'f', -1, 64) + "%"
}

func turnoverTone(value *float64) string {
	switch {
	case value == nil:
		return "neutral"
	case *value >= turnoverConcern:
		return "danger"
	case *value >= turnoverWarning:
		return "warning"
	}
	return "success"
}

func moraleTone(score *float64) string {
	switch {
	case score == nil:
		return "neutral"
	case *score < moraleConcern:
		return "danger"
	case *score < moraleWarning:
		return "warning"
	}
	return "success"
}

func outOfFive(score *float64) string {
	if score == nil {
		return "—"
	}
	return strconv.FormatFloat(*score, 'f', 1, 64)
}

// when is tone for a count that is only worth marking when there is one.
func when(n int, tone string) string {
	if n > 0 {
		return tone
	}
	return ""
}

func (d *people) complianceTotals() (compliant, dueSoon, missing, expired, listed int) {
	for _, s := range d.standing {
		compliant, dueSoon, missing, expired, listed = compliant+s.Compliant, dueSoon+s.DueSoon, missing+s.Missing, expired+s.Expired, listed+s.Listed
	}
	return
}

func (d *people) reviewsOpen() int { return d.reviews.total() - d.reviews.of(doneReviews) }

func (d *people) pulseStrip() []*screensv1.PageMetric {
	metric := func(label, value, note, tone, href string) *screensv1.PageMetric {
		m := pagedraw.Metric(label, value, tone)
		m.Note, m.Href = note, href
		return m
	}
	turnover, leavers := d.total.turnover(), "no staff records this FY"
	if turnover != nil {
		leavers = fmt.Sprintf("%d left, %d voluntary", d.total.left, d.total.voluntary)
	}
	morale, answers, moraleOf := "—", "no pulse result yet", "neutral"
	if d.overall != nil {
		morale, answers, moraleOf = outOfFive(d.overall.score), fmt.Sprintf("of 5 · %d answers", d.overall.answers), moraleTone(d.overall.score)
	}
	compliant, _, missing, expired, listed := d.complianceTotals()
	met, unmet := "—", "no requirements set"
	if listed > 0 {
		met, unmet = strconv.Itoa(share(compliant, listed))+"%", fmt.Sprintf("%d missing or expired", missing+expired)
	}
	return []*screensv1.PageMetric{
		metric("Active employees", count(d.total.headcount), fmt.Sprintf("%d joined this FY", d.total.joined), "", "/staff"),
		metric("Open positions", count(d.vacancies.n["open"]), fmt.Sprintf("%d awaiting approval", d.vacancies.n["pending_approval"]), "", "/recruitment"),
		metric("Staff turnover", rate(turnover), leavers, turnoverTone(turnover), "/workforce-planning"),
		metric("Staff morale", morale, answers, moraleOf, "/pulse-surveys"),
		metric("Performance reviews due", count(d.reviewsOpen()), fmt.Sprintf("%d overdue", d.reviewsOverdue), when(d.reviewsOverdue, "warning"), "/performance-reviews"),
		metric("Open employee relations cases", count(d.cases.total()), fmt.Sprintf("%d disciplinary", d.caseTypes.n["disciplinary"]), when(d.cases.total(), "warning"), "/employee-relations"),
		metric("Open safety incidents", count(d.safetyOpen), fmt.Sprintf("%d serious", d.safetySerious), when(d.safetySerious, "danger"), "/health-safety"),
		metric("Compliance completion", met, unmet, when(missing+expired, "danger"), "/compliance-register"),
	}
}

func (d *people) queueStrip() *screensv1.PageBlock {
	list := []*screensv1.PageMetric{}
	for _, q := range d.queues {
		tone := when(q.Open, "warning")
		if q.Key == "people_risk" {
			tone = when(q.Open, "danger")
		}
		m := pagedraw.Metric(q.Label, count(q.Open), tone)
		m.Href = "/hr-today#queue-" + q.Key
		list = append(list, m)
	}
	return pagedraw.Strip("HR Today", list...)
}

// attention is what the director should take up this week, the most serious
// first. Only a real count puts anything here.
func (d *people) attention() []concern {
	list := []concern{}
	add := func(shown bool, tone, title, body, action, href string) {
		if shown && len(list) < mattersShown {
			list = append(list, concern{tone: tone, title: title, body: body, action: action, href: href})
		}
	}
	add(d.safetySerious > 0, "danger", plural(d.safetySerious, "serious safety incident", "serious safety incidents")+" open",
		"High or critical incidents still waiting on corrective action.", "Open Health & Safety", "/health-safety")
	triage, tone, body := d.cases.of([]string{"submitted", "triage"}), "warning", "Employee-relations concerns that have not had a first assessment"
	if d.seriousCases > 0 {
		tone, body = "danger", body+"; "+plural(d.seriousCases, "open case is", "open cases are")+" high or critical"
	}
	add(triage > 0, tone, plural(triage, "case", "cases")+" awaiting triage", body+".", "Open Employee Relations", "/employee-relations")
	low := []string{}
	for _, r := range d.rows {
		if m := d.morale[r.country]; m != nil && moraleTone(m.score) == "danger" {
			low = append(low, r.country)
		}
	}
	add(len(low) > 0, "danger", "Low staff morale in "+strings.Join(low, ", "), fmt.Sprintf("The latest pulse survey scored under %.1f of 5. Worth raising with the Country Director.",
		moraleConcern), "Open Staff Pulse Surveys", "/pulse-surveys")
	_, _, missing, expired, _ := d.complianceTotals()
	add(missing+expired > 0, "danger", plural(missing+expired, "employment-law obligation", "employment-law obligations")+" unmet",
		"Missing or expired evidence against a country requirement.", "Open Employment Compliance", "/compliance-register")
	turnover := d.total.turnover()
	add(turnoverTone(turnover) == "danger", "danger", "Turnover at "+rate(turnover)+" this FY", fmt.Sprintf("%s, %d voluntary. Review retention with country leadership.",
		plural(d.total.left, "leaver", "leavers"), d.total.voluntary), "Open Workforce Planning", "/workforce-planning")
	add(d.reviewsOverdue > 0, "warning", plural(d.reviewsOverdue, "performance review", "performance reviews")+" overdue",
		"Reviews past their due date and not yet complete.", "Open Performance Reviews", "/performance-reviews")
	pending := d.vacancies.n["pending_approval"]
	add(pending > 0, "warning", plural(pending, "vacancy request", "vacancy requests")+" awaiting approval", "Staffing requests waiting on the Country Director.",
		"Open Recruitment", "/recruitment")
	waiting := d.awaitingHR()
	add(waiting > 0, "warning", plural(waiting, "development request", "development requests")+" waiting on HR",
		"Professional development requests to approve or sign off.", "Open CPD & Learning", "/cpd-learning")
	add(d.clashes > 0, "warning", plural(d.clashes, "leave coverage clash", "leave coverage clashes")+" this week",
		"Approved leave overlapping the person's own scheduled field work.", "Open Leave Coverage", "/leave/coverage")
	add(d.payOverdue > 0, "warning", plural(d.payOverdue, "pay review", "pay reviews")+" overdue", "Compensation records past their next review date.",
		"Open Compensation & Benefits", "/compensation-benefits")
	add(d.policyReviews > 0, "warning", plural(d.policyReviews, "policy", "policies")+" due for review",
		fmt.Sprintf("Policies and manuals with a review date inside %d days.", reviewDays), "Open Policies & Documents", "/policies")
	return list
}

func (d *people) awaitingHR() int {
	return d.development.of([]string{"submitted_to_hr", "pending_exception", "awaiting_hr_signoff"})
}

func (d *people) view(ctx context.Context, country CountryMap, view string, query url.Values) ([]*screensv1.PageBlock, error) {
	switch view {
	case mapView:
		regions, err := regionTable(ctx, country, d.fy)
		return []*screensv1.PageBlock{regions}, err
	case "staffing":
		return d.staffing(query), nil
	case "talent":
		return d.talent(), nil
	case "wellbeing":
		return d.wellbeing(query), nil
	case "compliance":
		return d.compliance(query), nil
	case "rewards":
		return d.rewards(), nil
	}
	return slices.Concat(d.staffing(query), d.talent(), d.wellbeing(query), d.compliance(query), d.rewards(), d.next(query)), nil
}

func heading(words string) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Section{Section: words}}
}

func figure(label, meta, value, tone string) *screensv1.PageDataRow {
	return &screensv1.PageDataRow{Label: label, Meta: meta, Value: value, Tone: orElse(tone, "neutral")}
}

func numbers(t *screensv1.PageTable, from int) {
	for _, c := range t.Columns[from:] {
		c.Numeric = true
	}
}

func bars(title, subtitle string, names []string, series ...*screensv1.PageSeries) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Chart{Chart: &screensv1.PageChart{Title: title, Subtitle: subtitle, Horizontal: true, Categories: names, Series: series}}}
}

func (d *people) staffing(query url.Values) []*screensv1.PageBlock {
	t := pagedraw.Table("Staffing by country", "No country is in your reach yet. Countries appear once your staff record names your region or country.",
		"Country", "Headcount", "Joined", "Left", "Voluntary", "Turnover", "Leaving soon", "Open roles", "Awaiting approval")
	t.Subtitle = "Headcount, joiners, leavers and turnover this FY, with the vacancies open to replace or grow"
	t.HeaderLink = &screensv1.PageLink{Text: "Workforce planning", Href: "/workforce-planning"}
	numbers(t, 1)
	for _, r := range d.rows {
		turnover := cell(rate(r.turnover()), turnoverTone(r.turnover()))
		if r.population == 0 {
			turnover = cell("No staff", "")
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{cell(r.country, ""), cell(count(r.headcount), ""), cell(count(r.joined), ""), cell(count(r.left), ""),
			cell(count(r.voluntary), ""), turnover, cell(count(r.leavingSoon), when(r.leavingSoon, "warning")), cell(count(r.openRoles), ""),
			cell(count(r.awaitingApproval), when(r.awaitingApproval, "warning"))}})
	}
	blocks := []*screensv1.PageBlock{heading("Staffing and retention"), pagedraw.Paged(t, query, "workforce_by_country_page")}
	if len(d.months) == 0 {
		blocks = append(blocks, pagedraw.Card("Workforce through the year", "FY "+d.fy, pagedraw.Text("This fiscal year has not started yet.", "")))
	} else {
		names, series := []string{}, []*screensv1.PageSeries{{Name: "Headcount"}, {Name: "Joined"}, {Name: "Left"}}
		for _, m := range d.months {
			names = append(names, m.label)
			for i, n := range []int{m.headcount, m.joined, m.left} {
				series[i].Values = append(series[i].Values, float64(n))
			}
		}
		blocks = append(blocks, bars("Workforce through the year", "Headcount at each month end, with joiners and leavers · FY "+d.fy, names, series...))
	}
	hire := "none in the pipeline yet"
	if d.daysToHire != nil {
		hire = fmt.Sprintf("median %d days to hire", *d.daysToHire)
	} else if d.hired > 0 {
		hire = "no start dates on record"
	}
	card := pagedraw.Card("Recruitment", "Roles open, requests awaiting the Country Director, and candidates in selection", dataRows([]*screensv1.PageDataRow{
		figure("Open roles", plural(d.replacements, "replacement", "replacements"), count(d.vacancies.n["open"]), ""),
		figure("Awaiting approval", "with the Country Director", count(d.vacancies.n["pending_approval"]), when(d.vacancies.n["pending_approval"], "warning")),
		figure("Hired this FY", hire, count(d.hired), when(d.hired, "success"))}))
	funnel, whole := []*screensv1.PagePanelItem{}, d.hired
	for _, s := range hiringStages {
		whole += d.stages.of(s.codes)
	}
	for _, s := range hiringStages {
		n := d.stages.of(s.codes)
		funnel = append(funnel, meter(s.label, count(n), n, whole))
	}
	if whole == 0 {
		funnel = []*screensv1.PagePanelItem{pagedraw.Text("No candidates are in selection. They appear here as you record them against an open role.", "")}
	} else {
		funnel = append(funnel, meter("Hired this FY", count(d.hired), d.hired, whole))
	}
	card.GetPanel().Items = append(card.GetPanel().Items, append(funnel, pagedraw.Links("Candidate pipeline", "/candidate-pipeline"))...)
	return append(blocks, card)
}

func (d *people) talent() []*screensv1.PageBlock {
	total, done := d.reviews.total(), d.reviews.of(doneReviews)
	cycle := pagedraw.Card("Review cycle", "", pagedraw.Text("No performance reviews are open for this year. Reviews appear when the performance cycle opens for your countries.", ""))
	if total > 0 {
		cycle = pagedraw.Card("Review cycle", fmt.Sprintf("%d of %d complete · %d overdue", done, total, d.reviewsOverdue))
		for _, s := range reviewStages {
			n := d.reviews.of(s.codes)
			cycle.GetPanel().Items = append(cycle.GetPanel().Items, meter(s.label, fmt.Sprintf("%d · %d%%", n, share(n, total)), n, total))
		}
	}
	cycle.GetPanel().Items = append(cycle.GetPanel().Items, pagedraw.Links("Performance cycle", "/hr/performance-cycle"))
	final := pagedraw.Card("Final ratings", "Calibrated ratings by country: exceeds, met, or below priority",
		pagedraw.Text("No review has a final rating yet. Ratings appear once reviews pass calibration.", ""))
	if all := d.rated[""]; all != nil {
		names, series := []string{"All staff"}, []*screensv1.PageSeries{}
		for _, r := range d.rows {
			if d.rated[r.country] != nil && len(names) <= ratedCountries {
				names = append(names, r.country)
			}
		}
		for _, b := range ratings {
			s := &screensv1.PageSeries{Name: fmt.Sprintf("%s (%d%%)", b.label, share(all.n[b.key], all.total())), Values: []float64{float64(all.n[b.key])}}
			for _, c := range names[1:] {
				s.Values = append(s.Values, float64(d.rated[c].n[b.key]))
			}
			series = append(series, s)
		}
		final = bars("Final ratings", "Calibrated ratings by country: exceeds, met, or below priority", names, series...)
	}
	recovery := pagedraw.Card("Recovery plans", "People being supported back to performance", dataRows([]*screensv1.PageDataRow{
		figure("Active", fmt.Sprintf("%d formal · %d informal", d.formal, d.recovery-d.formal), count(d.recovery), ""),
		figure(fmt.Sprintf("Ending in %d days", deadlineDays), "decide the outcome", count(d.ending), when(d.ending, "warning")),
		figure("Past end date", "no outcome recorded", count(d.pastEnd), when(d.pastEnd, "danger"))}), pagedraw.Links("Recovery plans", "/recovery-plans"))
	developing := "FY " + d.fy
	if d.total.headcount > 0 {
		developing = strconv.Itoa(share(d.developing, d.total.headcount)) + "% of staff developing this FY"
	}
	courses := pagedraw.Card("Professional development", "Training, courses and certification · "+developing, dataRows([]*screensv1.PageDataRow{
		figure("Awaiting HR", fmt.Sprintf("%d to sign off", d.development.n["awaiting_hr_signoff"]), count(d.awaitingHR()), when(d.awaitingHR(), "warning")),
		figure("In progress", "courses under way", count(d.development.of(courseUnderWay)), ""),
		figure("Completed", "courses finished", count(d.development.of(courseDone)), when(d.development.of(courseDone), "success"))}), pagedraw.Links("CPD & Learning", "/cpd-learning"))
	return []*screensv1.PageBlock{heading("Performance and talent"), cycle, final, recovery, courses}
}

func (d *people) wellbeing(query url.Values) []*screensv1.PageBlock {
	t := pagedraw.Table("Motivation signals by country", "No country is in your reach yet.", "Country", "Morale", "Lowest statement", "Sick days per head",
		"Grievances and disputes", "Disciplinary", "Safety incidents", "Voluntary exits", "Recognitions")
	t.Subtitle = fmt.Sprintf("Morale from the latest pulse survey (shown from %d answers), sick leave, open grievances and disciplinary matters, safety and recognition", pulseFloor)
	t.HeaderLink = &screensv1.PageLink{Text: "Pulse surveys", Href: "/pulse-surveys"}
	numbers(t, 3)
	for _, r := range d.rows {
		morale, lowest, ill := cell("Too few answers", ""), cell("—", ""), "—"
		if m := d.morale[r.country]; m != nil && m.score != nil {
			morale = cell(outOfFive(m.score)+" of 5", moraleTone(m.score))
			if low := m.lowest(); low != nil {
				lowest = cell(low.words+" · "+outOfFive(&low.score), "")
			}
		}
		if r.headcount > 0 {
			ill = strconv.FormatFloat(schooldirectory.PyRound1(float64(r.ill)/float64(r.headcount)), 'f', -1, 64)
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{cell(r.country, ""), morale, lowest, cell(ill, ""), cell(count(r.grievances), when(r.grievances, "warning")),
			cell(count(r.disciplinary), when(r.disciplinary, "warning")), cell(count(r.safety), when(r.safety, "danger")), cell(count(r.voluntary), ""),
			cell(count(r.recognised), when(r.recognised, "success"))}})
	}
	about := "Disciplinary matters, disputes and investigations"
	if d.oldestCase != nil {
		about += " · oldest open " + plural(*d.oldestCase, "day", "days")
	}
	triage := d.cases.of([]string{"submitted", "triage"})
	quarrels := d.caseTypes.of(grievances)
	relations := pagedraw.Card("Employee relations", about, dataRows([]*screensv1.PageDataRow{
		figure("Awaiting triage", "no first assessment yet", count(triage), when(triage, "danger")),
		figure("Investigating", "facts being gathered", count(d.cases.of([]string{"investigation", "findings"})), ""),
		figure("Action or appeal", "decided, or under appeal", count(d.cases.of([]string{"action", "appeal"})), ""),
		figure("Resolved this FY", "closed cases", count(d.casesClosed), "")}),
		pagedraw.Text(fmt.Sprintf("%d disciplinary · %s · %d high or critical. Confidential cases are counted, never named.", d.caseTypes.n["disciplinary"],
			plural(quarrels, "grievance or dispute", "grievances or disputes"), d.seriousCases), ""), pagedraw.Links("Cases", "/employee-relations"))
	safety := pagedraw.Card("Health and safety", "Incidents, near misses and hazards · FY "+d.fy+" to date", dataRows([]*screensv1.PageDataRow{
		figure("Open", "not yet closed", count(d.safetyOpen), when(d.safetyOpen, "warning")), figure("Serious open", "high or critical", count(d.safetySerious), when(d.safetySerious, "danger")),
		figure("Reported this FY", "every report", count(d.safetyReported), ""), figure("Days lost this FY", "work missed after an incident", count(d.lost), "")}),
		pagedraw.Text(plural(d.nearMisses, "near miss", "near misses")+" reported this FY. A near miss reported is an injury prevented.", ""), pagedraw.Links("Incidents", "/health-safety"))
	about, score, tone := fmt.Sprintf("No pulse survey has %d answers yet", pulseFloor), "—", ""
	if d.overall != nil {
		about, score, tone = fmt.Sprintf("%s · %d anonymous answers", d.overall.survey, d.overall.answers), outOfFive(d.overall.score)+" of 5", moraleTone(d.overall.score)
	}
	morale := pagedraw.Card("Morale and recognition", about, dataRows([]*screensv1.PageDataRow{figure("Morale", "the latest result", score, tone),
		figure("Open surveys", plural(d.openAnswers, "answer", "answers")+" so far", count(d.openSurveys), ""),
		figure("Recognitions this FY", "good work named", count(d.recognitions), when(d.recognitions, "success")), figure("People recognised", "this FY", count(d.recognised), "")}))
	if d.overall != nil {
		for _, s := range d.overall.statements {
			morale.GetPanel().Items = append(morale.GetPanel().Items, meter(s.words, outOfFive(&s.score), int(math.Round(s.score*10)), 50))
		}
	}
	morale.GetPanel().Items = append(morale.GetPanel().Items, pagedraw.Links("Pulse surveys", "/pulse-surveys", "Recognition", "/recognition"))
	blocks := []*screensv1.PageBlock{heading("Employee relations and wellbeing"), pagedraw.Paged(t, query, "motivation_rows_page"), relations, safety, morale}
	if d.signalsKnown {
		words := "No field debriefs filed in this window."
		if d.signals.TopChallenge != "" {
			words = fmt.Sprintf("Most reported challenge: %s (%s).", d.signals.TopChallenge, plural(d.signals.TopChallengeCount, "debrief", "debriefs"))
		} else if d.signals.Filed > 0 {
			words = "No challenge was named in these debriefs."
		}
		blocks = append(blocks, pagedraw.Card("Field capacity signals", fmt.Sprintf("What staff and partners raise in their field debriefs · last %d days", debriefs.SignalDays),
			dataRows([]*screensv1.PageDataRow{figure("Debriefs filed", "", count(d.signals.Filed), ""), figure("Critical risk", "", count(d.signals.Critical), when(d.signals.Critical, "danger")),
				figure("Action required", "", count(d.signals.ActionRequired), when(d.signals.ActionRequired, "warning")),
				figure("Escalated", "", count(d.signals.Escalated), when(d.signals.Escalated, "danger"))}), pagedraw.Text(words, ""), pagedraw.Links("Field Debrief", "/debriefs")))
	}
	return blocks
}

func (d *people) compliance(query url.Values) []*screensv1.PageBlock {
	compliant, _, _, _, listed := d.complianceTotals()
	t := pagedraw.Table("Employment compliance by requirement", "No employment-law requirement is set for your countries. Add each country's requirements on the Employment "+
		"Compliance register, then record each employee's evidence.", "Requirement", "Country", "Compliant", "Due soon", "Expired", "Missing")
	t.Subtitle = "No requirement is set for your countries"
	if listed > 0 {
		t.Subtitle = fmt.Sprintf("%d%% of %s met", share(compliant, listed), plural(listed, "obligation", "obligations"))
	} else if len(d.standing) > 0 {
		t.Subtitle = "No one is bound by these requirements yet"
	}
	numbers(t, 2)
	for _, s := range d.standing {
		country := s.Country
		if country == "All" {
			country = "Every country"
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{cell(s.Requirement, ""), cell(country, ""), cell(count(s.Compliant), when(s.Compliant, "success")),
			cell(count(s.DueSoon), when(s.DueSoon, "warning")), cell(count(s.Expired), when(s.Expired, "danger")), cell(count(s.Missing), when(s.Missing, "danger"))}})
	}
	agreed, asked := d.answers.n["agreed"], d.answers.total()
	acknowledged, tone := "—", ""
	if asked > 0 {
		pct := share(agreed, asked)
		acknowledged, tone = strconv.Itoa(pct)+"%", "danger"
		if pct >= 90 {
			tone = "success"
		} else if pct >= 70 {
			tone = "warning"
		}
	}
	policies := pagedraw.Card("Policies", "Published policies and manuals, and who has acknowledged them", dataRows([]*screensv1.PageDataRow{
		figure("Published", fmt.Sprintf("%d in review", d.policies.of([]string{"draft", "under_review", "returned"})), count(d.policies.of([]string{"published", "effective"})), ""),
		figure("Acknowledged", fmt.Sprintf("%d of %d asked", agreed, asked), acknowledged, tone),
		figure("Reviews due", fmt.Sprintf("within %d days", reviewDays), count(d.policyReviews), when(d.policyReviews, "warning")),
		figure("Disagreements", "staff who did not agree", count(d.answers.n["disagreed"]), when(d.answers.n["disagreed"], "danger"))}), pagedraw.Links("Policies", "/policies"))
	return []*screensv1.PageBlock{heading("Policy and compliance"), pagedraw.Paged(t, query, "compliance_status_page"), policies}
}

func (d *people) rewards() []*screensv1.PageBlock {
	leave := pagedraw.Card("Leave", plural(d.leave.total(), "day", "days")+" of approved leave this FY, by type", dataRows([]*screensv1.PageDataRow{
		figure("Awaiting decision", "requests with a manager or HR", count(d.leavePending), when(d.leavePending, "warning")), figure("Out today", "on approved leave", count(d.outToday), ""),
		figure("Coverage clashes", "in the next 7 days", count(d.clashes), when(d.clashes, "danger")), figure("Sick days this FY", "approved sick leave", count(d.leave.n["sick_leave"]), "")}))
	for _, kind := range d.leave.most() {
		label := orElse(leaveTypes[kind], sentence(orElse(kind, "other")))
		leave.GetPanel().Items = append(leave.GetPanel().Items, meter(label, plural(d.leave.n[kind], "day", "days"), d.leave.n[kind], d.leave.total()))
	}
	if d.leave.total() == 0 {
		leave.GetPanel().Items = append(leave.GetPanel().Items, pagedraw.Text("No approved leave this fiscal year.", ""))
	}
	if d.holiday != nil {
		leave.GetPanel().Items = append(leave.GetPanel().Items, pagedraw.Text("Next public holiday: "+d.holiday.Label+", "+d.holiday.Date.Format("2 Jan"), ""))
	}
	leave.GetPanel().Items = append(leave.GetPanel().Items, pagedraw.Links("Leave approvals", "/leave/approvals", "Leave tracker", "/leave/tracker", "Leave coverage", "/leave/coverage"))
	cover := "—"
	if d.total.headcount > 0 {
		cover = strconv.Itoa(share(d.covered, d.total.headcount)) + "%"
	}
	missing := max(d.total.headcount-d.pay, 0)
	pay := pagedraw.Card("Compensation and benefits", "Pay reviews and benefit cover for active staff; amounts stay on the register", dataRows([]*screensv1.PageDataRow{
		figure("Pay reviews due", fmt.Sprintf("within %d days", reviewDays), count(d.payDue), when(d.payDue, "warning")),
		figure("Reviews overdue", "past the review date", count(d.payOverdue), when(d.payOverdue, "danger")), figure("Medical cover", "of active staff", cover, ""),
		figure("No record yet", fmt.Sprintf("%d in HR review", d.payReview), count(missing), when(missing, "warning"))}), pagedraw.Links("Compensation & Benefits", "/compensation-benefits"))
	roles := pagedraw.Card("Headcount by role", "Active staff in "+d.scopeWords())
	names := d.roles.most()
	for _, role := range names[:min(len(names), rolesShown)] {
		n := d.roles.n[role]
		roles.GetPanel().Items = append(roles.GetPanel().Items, meter(orElse(peopleRoleLabels[role], role), fmt.Sprintf("%d · %d%%", n, share(n, d.roles.total())), n, d.roles.total()))
	}
	if len(names) == 0 {
		roles.GetPanel().Items = append(roles.GetPanel().Items, pagedraw.Text("No active staff in this scope.", ""))
	}
	if more := len(names) - rolesShown; more > 0 {
		roles.GetPanel().Items = append(roles.GetPanel().Items, pagedraw.Text(plural(more, "more role", "more roles")+" on the organisation structure.", ""))
	}
	if pageaccess.CanOpen(d.p.RoleKey(), false, "/org-structure") {
		roles.GetPanel().Items = append(roles.GetPanel().Items, pagedraw.Links("Organisation structure", "/org-structure"))
	}
	return []*screensv1.PageBlock{heading("Leave, pay and benefits"), leave, pay, roles}
}

// next is the coming deadlines and the forms a programme starts from.
func (d *people) next(query url.Values) []*screensv1.PageBlock {
	t := pagedraw.Table("Upcoming people deadlines", fmt.Sprintf("No people deadlines in the next %d days.", deadlineDays), "Employee", "Country", "Deadline", "Date", "Status")
	t.Subtitle = fmt.Sprintf("Reviews, probation decisions, recovery outcomes, document expiries and last working days in the next %d days", deadlineDays)
	t.HeaderLink = &screensv1.PageLink{Text: "HR Today", Href: "/hr-today"}
	for _, x := range d.deadlines {
		status := badge("Upcoming", "neutral")
		if left := x.day.Sub(d.today); left < 0 {
			status = badge("Overdue", "danger")
		} else if left <= 5*24*time.Hour {
			status = badge("Due soon", "warning")
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{cell(x.name, ""), cell(x.country, ""), linked(x.kind, x.url), cell(x.day.Format("2 Jan 2006"), ""), status}})
	}
	forms := []*screensv1.PageLink{}
	for _, f := range [][2]string{{"Request a vacancy", "/recruitment/new"}, {"Open a case", "/employee-relations/new"}, {"Report an incident", "/health-safety/new"},
		{"Recognise someone", "/recognition/new"}, {"Open a pulse survey", "/pulse-surveys/new"}, {"Record compliance evidence", "/compliance-register/new"},
		{"Start an offboarding", "/offboarding/new"}} {
		forms = append(forms, &screensv1.PageLink{Text: f[0], Href: f[1], Drawer: true})
	}
	return []*screensv1.PageBlock{heading("Deadlines and programme actions"), pagedraw.Paged(t, query, "deadlines_page"),
		pagedraw.Card("Start a programme action", "Each opens the form its register uses and brings you back here",
			&screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: forms}}})}
}

// Export is the figures as a workbook, counts only: a file leaves the
// platform's own access rules behind, so it never names a person.
func (h HumanResources) Export(ctx context.Context, p auth.Principal, query url.Values) (string, []byte, bool, error) {
	asked := strings.ToLower(strings.TrimSpace(query.Get("export")))
	if p.ActiveRole != "HumanResources" || !slices.Contains([]string{"csv", "xlsx", "excel"}, asked) {
		return "", nil, false, nil
	}
	fy, _ := yearOf(query, h.Now())
	d, err := h.read(ctx, p, fy, strings.TrimSpace(query.Get("country")), strings.TrimSpace(query.Get("department")))
	if err != nil {
		return "", nil, true, err
	}
	where := d.scopeWords() + " · FY " + fy
	sheet := workbook.Sheet{Title: "HR dashboard", Headers: []string{"Section", "Metric", "Value", "Context"}}
	add := func(section, metric string, value workbook.Cell, context string) {
		sheet.Rows = append(sheet.Rows, []workbook.Cell{workbook.Text(section), workbook.Text(metric), value, workbook.Text(context)})
	}
	number := func(n int) workbook.Cell { return workbook.Int(int64(n)) }
	decimal := func(v *float64) workbook.Cell {
		if v == nil {
			return workbook.Text("")
		}
		return workbook.Number(*v)
	}
	for _, m := range d.pulseStrip() {
		add("People pulse", m.Label, workbook.Text(m.Value), where)
	}
	for _, r := range d.rows {
		for i, label := range []string{"Headcount", "Joiners this FY", "Leavers this FY", "Voluntary exits this FY"} {
			add("Staffing by country", label, number([]int{r.headcount, r.joined, r.left, r.voluntary}[i]), where+" · "+r.country)
		}
		add("Staffing by country", "Turnover this FY (%)", decimal(r.turnover()), where+" · "+r.country)
		add("Staffing by country", "Leaving soon", number(r.leavingSoon), where+" · "+r.country)
	}
	for _, s := range hiringStages {
		add("Recruitment pipeline", s.label, number(d.stages.of(s.codes)), where)
	}
	add("Recruitment pipeline", "Hired this FY", number(d.hired), where)
	for _, s := range reviewStages {
		add("Review cycle", s.label, number(d.reviews.of(s.codes)), where)
	}
	for _, r := range d.rows {
		var score *float64
		if m := d.morale[r.country]; m != nil {
			score = m.score
		}
		add("Wellbeing by country", "Morale score (of 5)", decimal(score), where+" · "+r.country)
		for i, label := range []string{"Sick-leave days this FY", "Open grievances and disputes", "Open disciplinary matters", "Open safety incidents", "Recognitions this FY"} {
			add("Wellbeing by country", label, number([]int{r.ill, r.grievances, r.disciplinary, r.safety, r.recognised}[i]), where+" · "+r.country)
		}
	}
	for _, s := range d.standing {
		for i, label := range []string{"compliant", "due soon", "expired", "missing"} {
			add("Employment compliance", s.Requirement+": "+label, number([]int{s.Compliant, s.DueSoon, s.Expired, s.Missing}[i]), where+" · "+s.Country)
		}
	}
	name := "hr_director_dashboard_fy" + fy
	if asked == "csv" {
		body, err := workbook.FirstSheetCSV([]workbook.Sheet{sheet})
		return name + ".csv", body, true, err
	}
	var file bytes.Buffer
	err = workbook.WriteIn(ctx, &file, []workbook.Sheet{sheet})
	return name + ".xlsx", file.Bytes(), true, err
}
