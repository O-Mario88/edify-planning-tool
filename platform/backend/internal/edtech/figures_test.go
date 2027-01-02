package edtech

import (
	"strings"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

func nationOf(name string, x *frontdoor.EdTech) nation {
	return nation{place: place{Country: orgstructure.Country{Name: name}}, Figures: x, Standing: "No figures received"}
}

// A country that sent nothing is named beside the totals and adds no 0.
func TestCountriesTogether(t *testing.T) {
	ug := &frontdoor.EdTech{Open: 704, Equipped: 42, Using: 18, Issues: map[string]int64{"unused": 10}, Programs: []frontdoor.EdTechProgram{{Code: "eft", Submitted: 5, Completed: 2}}}
	ke := &frontdoor.EdTech{Open: 1000, Equipped: 60, Using: 25, Issues: map[string]int64{"unused": 25}, Programs: []frontdoor.EdTechProgram{{Code: "eft", Submitted: 7, Completed: 3}}}
	list := []nation{nationOf("Ethiopia", nil), nationOf("Kenya", ke), nationOf("Uganda", ug)}
	all := together(list)
	if all.Open != 1704 || all.Equipped != 102 || all.Using != 43 || all.Issues["unused"] != 35 {
		t.Errorf("together they are %+v", all)
	}
	if p, ok := program(all, "eft"); !ok || p.Submitted != 12 || p.Completed != 5 {
		t.Errorf("the program is %+v, %v", p, ok)
	}
	if ug.Open != 704 || ug.Issues["unused"] != 10 {
		t.Errorf("adding changed Uganda's own figures: %+v", ug)
	}
	if got := absent(list); got != "Not in these totals: Ethiopia (no figures received)." {
		t.Errorf("absent says %q", got)
	}
	if got := absent(list[1:]); got != "" {
		t.Errorf("nobody is absent, and it says %q", got)
	}
	rows := reportCountries(list).Rows
	if rows[0][1] != "—" || strings.Contains(strings.Join(rows[0], " "), " 0") {
		t.Errorf("the report draws Ethiopia as %v", rows[0])
	}
}

// Every issue a list shows is one a follow-up can be about.
func TestIssueKeys(t *testing.T) {
	for _, x := range issues {
		f := followed{Key: issueKey(x, "00000000-0000-0000-0000-000000000000", 12)}
		if got, ok := f.issue(); !ok || got.Code != x.Code {
			t.Errorf("%s comes back as %v, %v", x.Code, got.Code, ok)
		}
		if x.Title == "" || x.Ask == "" || x.Days == 0 {
			t.Errorf("%s has no words or day to answer by", x.Code)
		}
	}
	if _, ok := (followed{Key: "training:2027"}).issue(); ok {
		t.Error("another suggestion is taken for an issue")
	}
}

// A week with a monthly report in it owes no weekly one.
func TestTheWeekOfAMonthlyReport(t *testing.T) {
	day := func(d int, m time.Month) time.Time { return time.Date(2027, m, d, 0, 0, 0, 0, time.UTC) }
	list := owed("2027", day(1, 1), day(12, 2))
	weeks := map[string]bool{}
	for _, d := range list {
		if d.Period == "weekly" {
			weeks[d.From.Format(time.DateOnly)] = true
		}
	}
	// January's report is due on 2 February, in the week of the 1st.
	for monday, want := range map[string]bool{"2027-01-18": true, "2027-01-25": true, "2027-02-01": false, "2027-02-08": true} {
		if weeks[monday] != want {
			t.Errorf("the week of %s owes a weekly report: %v", monday, weeks[monday])
		}
	}
}
