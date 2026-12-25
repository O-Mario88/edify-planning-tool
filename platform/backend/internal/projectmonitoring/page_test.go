package projectmonitoring

import (
	"testing"
	"time"
)

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func f(x float64) *float64 { return &x }

func TestInterventionPlanKeepsTheLegacyPrimaryAndDropsGeneral(t *testing.T) {
	cases := []struct {
		name       string
		p          project
		primary    string
		supporting []string
		measured   bool
	}{
		{"legacy only", project{Intervention: "leadership"}, "leadership", nil, true},
		{"ordered targets", project{Targets: []string{"financial_health", "leadership"}}, "financial_health", []string{"leadership"}, true},
		{"legacy primary among targets", project{Intervention: "leadership", Targets: []string{"financial_health", "leadership"}}, "leadership", []string{"financial_health"}, true},
		{"general alone is not measured", project{Targets: []string{"general"}}, "", nil, false},
		{"no target at all is measured", project{}, "", nil, true},
		{"unknown codes are left out", project{Targets: []string{"nonsense", "general", "leadership"}}, "leadership", nil, true},
	}
	for _, c := range cases {
		primary, supporting := c.p.plan()
		if primary != c.primary || len(supporting) != len(c.supporting) || c.p.measuredBySSA() != c.measured {
			t.Errorf("%s: got %q %v %v", c.name, primary, supporting, c.p.measuredBySSA())
		}
		for i := range c.supporting {
			if supporting[i] != c.supporting[i] {
				t.Errorf("%s: supporting %v", c.name, supporting)
			}
		}
	}
}

func TestEnrolmentInterventionIsGeneralForAnUnmeasuredProject(t *testing.T) {
	e := enrolment{SupportArea: "some_area"}
	if got := enrolmentLabel(e, project{Targets: []string{"general"}}); got != rules.General {
		t.Fatalf("got %q", got)
	}
	if got := enrolmentLabel(e, project{Intervention: "leadership"}); got != "Some Area" {
		t.Fatalf("an unknown code is spaced and titled, got %q", got)
	}
	if got := enrolmentLabel(enrolment{}, project{Intervention: "leadership"}); got != "Leadership" {
		t.Fatalf("the project's primary target, got %q", got)
	}
}

func TestReadingTakesTheScoreAtEnrolmentAndTheLatestSince(t *testing.T) {
	history := []reading{{day(2025, 3, 1), 5.1}, {day(2025, 9, 1), 6.2}, {day(2026, 2, 1), 7.0}, {day(2026, 6, 1), 7.4}}
	r := readingOf("leadership", enrolment{}, day(2025, 9, 1), history, "")
	if *r.Baseline != 6.2 || *r.Latest != 7.4 || !r.LatestOn.Equal(day(2026, 6, 1)) || *r.change() != 1.2 {
		t.Fatalf("got %v %v %v", *r.Baseline, *r.Latest, *r.change())
	}
	// The enrolment's snapshot is the baseline of its matched intervention.
	r = readingOf("leadership", enrolment{Baseline: f(4.0)}, day(2025, 9, 1), history, "leadership")
	if *r.Baseline != 4.0 || *r.Latest != 7.4 {
		t.Fatalf("snapshot: got %v", *r.Baseline)
	}
	// Nothing before enrolment: every score is since.
	r = readingOf("leadership", enrolment{}, day(2024, 1, 1), history, "")
	if r.Baseline != nil || *r.Latest != 7.4 {
		t.Fatalf("no baseline: got %v", r.Baseline)
	}
	if r.Abbreviation != "LSHIP" || r.Label != "Leadership" {
		t.Fatalf("labels: %q %q", r.Abbreviation, r.Label)
	}
}

func TestImpactLabelFollowsTheEngineThenTheMissingEvidence(t *testing.T) {
	p := project{Intervention: "leadership"}
	cases := []struct {
		e    enrolment
		p    project
		want string
	}{
		{enrolment{Impact: "not_yet_measurable"}, p, "Window not open"},
		{enrolment{Impact: "improved"}, p, "Improved"},
		{enrolment{}, project{Targets: []string{"general"}}, "No focus set"},
		{enrolment{}, p, "Previous FY SSA missing"},
		{enrolment{Baseline: f(5)}, p, "Awaiting delivery"},
	}
	for _, c := range cases {
		if got := schoolRowOf(c.e, c.p, siteWork{}, nil, nil).ImpactLabel; got != c.want {
			t.Errorf("%+v: got %q, want %q", c.e, got, c.want)
		}
	}
	if got := schoolRowOf(enrolment{Baseline: f(5)}, p, siteWork{verified: 1}, nil, nil).ImpactLabel; got != "Awaiting follow-up" {
		t.Errorf("verified work: got %q", got)
	}
}

func TestSchoolRowReadsItsScoresAndImprovement(t *testing.T) {
	e := enrolment{SchoolPK: "s1", CreatedAt: time.Date(2025, 9, 1, 22, 0, 0, 0, time.UTC)}
	readings := map[string]map[string][]reading{"s1": {"leadership": {{day(2025, 8, 1), 6.0}, {day(2026, 2, 1), 5.5}}}}
	p := project{Intervention: "leadership"}
	site := (&projectWork{}).at(e, p)
	if site.rowStatus() != rules.RowStatusLabels["awaiting_coordinator"] || site.executionSummary() != "No activity" {
		t.Fatalf("a school nobody planned: %q %q", site.rowStatus(), site.executionSummary())
	}
	r := schoolRowOf(e, p, site, map[string]string{}, readings)
	if score(r.Previous) != "6.0" || score(r.Current) != "5.5" || floatStr(*r.improvement()) != "-0.5" {
		t.Fatalf("got %s %s", score(r.Previous), score(r.Current))
	}
	if r.AddedBy != "—" || dayLabel(e.enrolledOn()) != "1 Sep 2025" {
		t.Fatalf("got %q %q", r.AddedBy, dayLabel(e.enrolledOn()))
	}
	facts := details(r)
	if facts[2].Label != "LSHIP" || facts[2].Value != "6.0 → 5.5 (-0.5)" {
		t.Fatalf("details: %v", facts[2])
	}
}

func TestStageAndColumnFiltersOnASchoolNobodyPlanned(t *testing.T) {
	r := schoolRow{e: enrolment{District: "Mukono"}, Purpose: "Pilot", site: siteWork{stage: "not_planned", execution: "none"}}
	cases := []struct {
		stage string
		picks map[string]string
		want  bool
	}{
		{"", nil, true},
		{"not_planned", nil, true},
		{"none", nil, true},
		{"staff_planned", nil, false},
		{"delivered", nil, false},
		{"", map[string]string{"district": "Mukono"}, true},
		{"", map[string]string{"district": "Wakiso"}, false},
		{"", map[string]string{"purpose": "Pilot"}, true},
		{"", map[string]string{"partner": "Anyone"}, false},
	}
	for _, c := range cases {
		if got := r.matches(c.stage, c.picks); got != c.want {
			t.Errorf("%q %v: got %v", c.stage, c.picks, got)
		}
	}
}

// A measured cohort draws its movement, and a table past one page a pager.
func TestAMeasuredProjectPastOnePageIsDrawn(t *testing.T) {
	many := make([]schoolRow, rules.PageSize+1)
	for i := range many {
		many[i].site = siteWork{stage: "not_planned", execution: "none"}
	}
	i := projectImpact([]enrolment{{Baseline: f(4), FollowUp: f(5.5), Impact: "improved"}, {Baseline: f(5), FollowUp: f(4.5), Impact: "declined"},
		{Baseline: f(3)}, {}})
	if i.Added != 4 || i.Cohort != 2 || i.Improved != 1 || i.Declined != 1 || i.AwaitingFollowUp != 1 || *i.Change != 0.5 || *i.Baseline != 4.5 {
		t.Fatalf("impact: %+v", i)
	}
	v := view{projects: []projectRow{{p: project{ID: "p1"}, impact: i, rows: many, everyone: many}}}
	page, err := v.choose("")
	if err != nil {
		t.Fatal(err)
	}
	drawn, measured := 0, false
	for _, b := range page.GetBlocks() {
		if b.GetTable() != nil {
			if drawn = len(b.GetTable().GetRows()); b.GetTable().GetPager() == nil {
				t.Error("no pager")
			}
		}
		measured = measured || b.GetPanel().GetTitle() == "Contribution to SSA improvement" && len(b.GetPanel().GetItems()) == 5
	}
	if drawn != rules.PageSize || !measured {
		t.Errorf("drew %d rows, measured %v", drawn, measured)
	}
}

// The coordinator's doors sit on the piece of work the row speaks of.
func TestTheCoordinatorDecidesOnPartnerWork(t *testing.T) {
	e, p := enrolment{ID: "e1", ProjectID: "p1", SchoolPK: "s1"}, project{ID: "p1", Intervention: "leadership"}
	key := siteKey{"p1", "s1"}
	w := &projectWork{live: map[siteKey][]*projectActivity{}, byActivity: map[string]*projectHandover{}, open: map[siteKey][]*projectHandover{
		key: {{id: "h1", status: rules.Work.ReturnedHandover, partner: "Kaya"}}}}
	r := schoolRow{e: e, site: w.at(e, p)}
	if c := actions(view{l: lens{controls: true}}, r); len(c.GetActions()) != 2 || c.GetActions()[1].GetHref() != "/projects/monitoring/resolve?handover=h1" {
		t.Fatalf("handed back: %v", c)
	}
	if r.site.planningStage() != "Returned by Kaya" || r.site.isPlanned() {
		t.Fatalf("stage: %q", r.site.planningStage())
	}
	w.open[key] = []*projectHandover{{id: "h2", status: rules.Work.UnscheduledHandover[0], partner: "Kaya"}}
	r.site = w.at(e, p)
	if c := actions(view{l: lens{controls: true}}, r); c.GetActions()[1].GetHref() != "/projects/monitoring/withdraw?handover=h2" {
		t.Fatalf("waiting: %v", c)
	}
	if c := actions(view{l: lens{whole: true}}, r); len(c.GetActions()) != 1 {
		t.Fatalf("a watcher decides nothing: %v", c)
	}
	// Its day passed with nothing delivered.
	past := day(2026, 1, 5)
	w.live[key], w.today = []*projectActivity{{id: "a1", status: "scheduled", planned: &past}}, day(2026, 2, 1)
	if site := w.at(e, p); !site.overdue(w.today) || len(site.lines) != 2 || site.stage != "staff_planned" {
		t.Fatalf("overdue: %+v", site)
	}
}

func TestAllocationsReadAsTheirPill(t *testing.T) {
	list := []allocation{{project: "p1", staff: "a", maximum: 10, assigned: 8}, {project: "p1", staff: "b", maximum: 5, assigned: 6}}
	if got := capacityLine(list, "p1", "", true); got != "Capacity: 14 / 15 allocated · 2 left" {
		t.Errorf("whole: %q", got)
	}
	if got := capacityLine(list, "p1", "a", false); got != "Your allocation: 8 of 10 used · 2 left" {
		t.Errorf("own: %q", got)
	}
	if got := capacityLine(list, "p1", "c", false) + capacityLine(list, "p2", "", true); got != "" {
		t.Errorf("none: %q", got)
	}
	if near, _ := list[0].status(); near != "Near capacity" {
		t.Errorf("near: %q", near)
	}
	if v := (view{l: lens{staffID: "a"}, held: list, fy: "2027"}); len(v.ownAllocations().GetTable().GetRows()) != 1 {
		t.Error("the reader's own allocation is not listed")
	}
}

func TestActionsByReader(t *testing.T) {
	r := schoolRow{e: enrolment{ID: "e1"}}
	if c := actions(view{fy: "2027"}, r); len(c.GetActions()) != 1 || c.GetActions()[0].GetLabel() != "View" {
		t.Fatalf("a watcher with no door reads View: %v", c)
	}
	r.LeaveURL = "/projects/capacity/withdraw?enrolment=e1"
	c := actions(view{fy: "2027", l: lens{controls: true}}, r)
	if c.GetText() != pausedNote || len(c.GetActions()) != 2 || c.GetActions()[0].GetHref() != "/projects/monitoring/school?enrolment=e1&fy=2027" {
		t.Fatalf("a paused project's coordinator: %v", c)
	}
	r.ScheduleURL, r.PartnerURL = "/s", "/p"
	if c := actions(view{l: lens{controls: true}}, r); len(c.GetActions()) != 4 || c.GetActions()[3].GetKey() != "danger" {
		t.Fatalf("the coordinator: %v", c)
	}
}

func TestFormatting(t *testing.T) {
	if horizonLabel([]string{"2027", "2028"}) != "FY 2027–2028" || horizonLabel([]string{"2026"}) != "FY 2026" || horizonLabel(nil) != "" {
		t.Fatal("horizon label")
	}
	if intcomma(1234567) != "1,234,567" || intcomma(12) != "12" || floatStr(7) != "7.0" || pyTitle("o'neil area") != "O'Neil Area" {
		t.Fatal("python formatting")
	}
	got := sortedFold(map[string]bool{"wakiso": true, "Mukono": true, "Busia": true})
	if got[0] != "Busia" || got[1] != "Mukono" || got[2] != "wakiso" {
		t.Fatalf("casefold order: %v", got)
	}
	if plural(1) != "" || plural(0) != "s" {
		t.Fatal("pluralize")
	}
}
