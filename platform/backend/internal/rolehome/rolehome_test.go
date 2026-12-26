package rolehome

import (
	"net/url"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningoversight"
)

func TestFiguresAreRoundedAndWrittenAsTheExistingPagesWriteThem(t *testing.T) {
	for _, c := range []struct{ n, of, want int }{{1, 3, 33}, {2, 3, 67}, {1, 8, 12}, {3, 8, 38}, {5, 0, 0}} {
		if got := share(c.n, c.of); got != c.want {
			t.Errorf("share(%d, %d) = %d, want %d", c.n, c.of, got, c.want)
		}
	}
	for n, want := range map[int64]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", -4500: "-4,500"} {
		if got := commas(n); got != want {
			t.Errorf("commas(%d) = %q, want %q", n, got, want)
		}
	}
	if turnoverOf(1, 0) != nil || *turnoverOf(1, 36) != 2.8 || rate(turnoverOf(9, 36)) != "25%" || rate(nil) != "—" {
		t.Error("turnover is a share of those employed to one decimal, and nothing when nobody was")
	}
}

func TestAViewAskedForIsOneThePageHas(t *testing.T) {
	for asked, want := range map[string]string{"": "operations", " Talent ": "talent", "nonsense": "operations", "map": "map"} {
		if got := viewOf(url.Values{"view": {asked}}, hrViews); got != want {
			t.Errorf("view %q is %q, want %q", asked, got, want)
		}
	}
}

func TestATeamIsJudgedByTheWorkThatWasDue(t *testing.T) {
	at := func(n int) *int { return &n }
	for name, c := range map[string]struct {
		figures planningoversight.Figures
		want    string
	}{
		"nothing planned":     {planningoversight.Figures{}, "neutral"},
		"nothing due yet":     {planningoversight.Figures{Planned: 9}, "success"},
		"half not done":       {planningoversight.Figures{Planned: 9, Execution: at(49)}, "danger"},
		"behind":              {planningoversight.Figures{Planned: 9, Execution: at(79)}, "warning"},
		"a quarter at risk":   {planningoversight.Figures{Planned: 8, AtRisk: 2, Execution: at(100)}, "danger"},
		"one of many at risk": {planningoversight.Figures{Planned: 9, AtRisk: 1, Execution: at(100)}, "warning"},
	} {
		if got := toneOf(c.figures); got != c.want {
			t.Errorf("%s reads %s, want %s", name, got, c.want)
		}
	}
}

func TestTheCommonestNeedsComeFirst(t *testing.T) {
	got := ranked(map[string]int{"b": 2, "a": 2, "c": 9, "d": 1})
	if len(got) == 0 || got[0].code != "c" || got[1].code != "a" {
		t.Errorf("ranked as %v", got)
	}
}

func TestAPulseScoreIsTheMeanOfItsStatements(t *testing.T) {
	p := pulseOf("Pulse", []map[string]any{{"purpose": 5.0, "support": 2.0}, {"purpose": 4.0, "support": nil}, {"purpose": 0.0}})
	if p.answers != 3 || len(p.statements) != 2 || *p.score != 3.2 && *p.score != 3.3 || p.lowest().score != 2 {
		t.Errorf("scored %+v", p)
	}
	if empty := pulseOf("Pulse", nil); empty.score != nil || empty.lowest() != nil || moraleTone(empty.score) != "neutral" {
		t.Error("a survey nobody answered has no score")
	}
}

func TestAttentionNamesOnlyWhatIsThereMostSeriousFirst(t *testing.T) {
	if list := (&people{}).attention(); len(list) != 0 {
		t.Errorf("a calm week lists %v", list)
	}
	d := &people{safetySerious: 1, seriousCases: 2, reviewsOverdue: 3, clashes: 1, payOverdue: 1, policyReviews: 1, total: countryRow{population: 10, left: 3, voluntary: 1}}
	d.cases.add("triage", 4)
	d.vacancies.add("pending_approval", 1)
	list := d.attention()
	if len(list) != mattersShown || list[0].title != "1 serious safety incident open" || list[1].tone != "danger" ||
		list[1].body != "Employee-relations concerns that have not had a first assessment; 2 open cases are high or critical." ||
		list[2].title != "Turnover at 30% this FY" || list[5].href != "/leave/coverage" {
		t.Errorf("listed %+v", list)
	}
}

func TestStaffAreCountedWhereTheyWereInTheYear(t *testing.T) {
	day := func(month, day int) *time.Time {
		at := time.Date(2026, time.Month(month), day, 0, 0, 0, 0, time.UTC)
		return &at
	}
	d := &people{today: *day(12, 15), from: *day(10, 1), until: *day(10, 1), toDate: *day(12, 16), at: map[string]*countryRow{}}
	d.until = d.until.AddDate(1, 0, 0)
	old := *day(1, 5)
	d.staff = []person{
		{country: "Uganda", active: true, created: old, state: "active", role: "CCEO"},
		{country: "Uganda", active: true, created: *day(11, 3), started: day(11, 2), state: "active", role: "CCEO"},
		{country: "Uganda", created: old, state: "exited", lastDay: day(11, 20), exitReason: "resignation", leaving: true, exitStatus: "Closed"},
		{country: "Uganda", created: old, state: "exited", lastDay: day(9, 20), exitReason: "resignation", leaving: true, exitStatus: "Closed"},
		{country: "Uganda", created: old, state: "exited"},
		{country: "Kenya", active: true, created: old, state: "active", lastDay: day(12, 31), leaving: true, exitStatus: "Initiated", role: "Admin"},
	}
	d.countStaff()
	uganda := *d.at["Uganda"]
	if uganda.headcount != 2 || uganda.population != 3 || uganda.joined != 1 || uganda.left != 1 || uganda.voluntary != 1 || uganda.leavingSoon != 0 {
		t.Errorf("Uganda reads %+v", uganda)
	}
	if d.at["Kenya"].leavingSoon != 1 || d.total.headcount != 3 || d.roles.most()[0] != "CCEO" {
		t.Errorf("Kenya reads %+v, all %+v", *d.at["Kenya"], d.total)
	}
	want := []month{{"Oct 2026", 3, 0, 0}, {"Nov 2026", 3, 1, 1}, {"Dec 2026", 3, 0, 0}}
	for i, m := range d.months {
		if m != want[i] {
			t.Errorf("month %d reads %+v, want %+v", i, m, want[i])
		}
	}
}
