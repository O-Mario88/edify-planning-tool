package bulkcompletion

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

var today = time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)

func statuses(lines []*line) string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.Status
	}
	return strings.Join(out, " ")
}

func planned(id, school, kind, status string) *target {
	return &target{ID: id, School: school, Kind: kind, Status: status, FY: "2027", Here: true}
}

func directory(works ...*target) found {
	f := found{works: map[string]*target{}, holders: map[string]*target{}, schools: map[string]bool{"S1": true, "S2": true, "S3": true, "FAR": false},
		partner: func(*target) string { return "" }, fy: "2027", label: func(k string) string { return k }, state: func(s string) string { return s }}
	for _, w := range works {
		f.works[w.ID] = w
	}
	return f
}

func read(t *testing.T, k *kind, rows ...[]string) []*line {
	t.Helper()
	lines, err := k.readFile(rows, today)
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

func TestAFileOfTheOtherKindOrWithoutItsColumnsIsRefused(t *testing.T) {
	for _, c := range []struct {
		rows [][]string
		want string
	}{
		{nil, "The file is empty"},
		{[][]string{{"Activity ID", "School ID", "Training ID", "Completed Date"}, {"a", "b", "c", "d"}}, "belongs in the Trainings upload"},
		{[][]string{{"Activity ID"}, {"a"}}, "Missing column(s): School ID, School Visit ID, Completed Date."},
		{[][]string{{"Activity ID", "School ID", "School Visit ID", "Completed Date"}, {" ", "", "", ""}}, "no lines to complete"},
	} {
		if _, err := visits.readFile(c.rows, today); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: got %v, want %q", c.rows, err, c.want)
		}
	}
}

func TestAVisitsLineIsJudgedByItsActivity(t *testing.T) {
	head := []string{"School ID", "activity id", "SCHOOL VISIT ID", "Completed Date", "Notes"}
	open, other := planned("a1", "S1", "school_visit", "scheduled"), planned("a9", "S3", "school_visit", "scheduled")
	next := planned("a5", "S1", "school_visit", "scheduled")
	next.FY = "2028"
	partner := planned("a6", "S1", "school_visit", "partner_scheduled")
	partner.Delivery = "partner"
	f := directory(open, other, next, partner, planned("a2", "S2", "school_visit", "ia_verified"), planned("a3", "S2", "school_visit", "cancelled"), planned("a4", "S2", "cluster_training", "scheduled"))
	f.holders["SV-00009"] = other
	lines := read(t, visits, head,
		[]string{"S1", "a1", "sv-00001", "25/12/2026", "x"}, []string{"S1", "a1", "SV-00001", "2026-12-25"}, []string{"S2", "a2", "SV-00002", "2026-12-25"},
		[]string{"S2", "a3", "SV-00003", "2026-12-25"}, []string{"S2", "a4", "SV-00004", "2026-12-25"}, []string{"S1", "a5", "SV-00005", "2026-12-25"},
		[]string{"S1", "a6", "SV-00006", "2026-12-25"}, []string{"S2", "a9", "SV-00007", "2026-12-25"}, []string{"S1", "a1", "SV-00009", "2026-12-25"},
		[]string{"S1", "a1", "—", "-"}, []string{"FAR", "a1", "SV-00010", "2026-12-25"}, []string{"S1", "a1", "SV-00011", "2026-12-27"}, []string{"S1", "a1", "banana!", "2026-12-25"})
	visits.judge(lines, f)
	if got, want := statuses(lines), strings.Join([]string{ready, duplicate, already, invalid, invalid, review, review, review, review, notFilled, invalid, invalid, invalid}, " "); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
		for _, l := range lines {
			t.Log(l.Number, l.Status, l.Message)
		}
	}
	if *lines[0].Day != "2026-12-25" || lines[0].Salesforce != "SV-00001" {
		t.Errorf("the line reads as %s on %s", lines[0].Salesforce, *lines[0].Day)
	}
}

func TestLinesOfOneTrainingAreJoined(t *testing.T) {
	head := []string{"Activity ID", "School ID", "Training ID", "Completed Date", "Teachers Trained", "School Leaders Trained"}
	row := func(activity, school, id, day, teachers, leaders string) []string {
		return []string{activity, school, id, day, teachers, leaders}
	}
	f := directory(planned("t1", "", "cluster_training", "scheduled"), planned("t2", "", "cluster_training", "scheduled"))
	lines := read(t, trainings, head, row("t1", "S1", "TS-00001", "2026-12-20", "0", "0"), row("t1", "S2", "TS-00001", "2026-12-20", "3", "1"), row("t1", "S2", "TS-00001", "2026-12-20", "3", "1"),
		row("t1", "S3", "TS-00001", "2026-12-21", "3", "1"), row("t1", "S3", "TS-00008", "2026-12-20", "3", "1"),
		row("t2", "S1", "TS-00002", "2026-12-20", "0", "0"), row("t2", "S2", "TS-00002", "2026-12-20", "0", "0"), row("t2", "S3", "TS-00002", "2026-12-20", "1.5", "0"))
	trainings.judge(lines, f)
	if got, want := statuses(lines), strings.Join([]string{ready, merged, duplicate, review, review, review, review, invalid}, " "); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if first := lines[0]; *first.Teachers != 3 || *first.Leaders != 1 || strings.Join(first.Schools, ",") != "S1,S2" {
		t.Errorf("the training is %d teachers, %d leaders at %v", *first.Teachers, *first.Leaders, first.Schools)
	}
}

func TestAPeriodFollowsTheFinancialYear(t *testing.T) {
	for query, want := range map[string]string{
		"":                             "2026-12-01 2026-12-31 December 2026",
		"period=month&fy=2027&month=2": "2027-02-01 2027-02-28 February 2027",
		"period=quarter":               "2026-10-01 2026-12-31 Q1 FY 2027 (Oct to Dec 2026)",
		"period=quarter&quarter=q4":    "2027-07-01 2027-09-30 Q4 FY 2027 (Jul to Sep 2027)",
		"period=fy&fy=2026":            "2025-10-01 2026-09-30 FY 2026 (1 Oct 2025 to 30 Sep 2026)",
		"period=range&start=2026-12-30&end=2027-01-02": "2026-12-30 2027-01-02 30 Dec 2026 to 2 Jan 2027",
		"period=range": "Give a start date and an end date.",
		"period=range&start=2027-01-02&end=2026-01-02": "The start date is after the end date.",
		"period=range&start=2025-01-01&end=2026-06-01": "Choose a date range of one year or less.",
		"period=month&month=13":                        "Choose a month from October to September.",
		"period=week":                                  "Choose a month, a date range, a quarter or a financial year.",
	} {
		q, _ := url.ParseQuery(query)
		p, err := readPeriod(q, today)
		got := p.start.Format(time.DateOnly) + " " + p.end.Format(time.DateOnly) + " " + p.label
		if err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("%q: got %s, want %s", query, got, want)
		}
		if err == nil {
			if again, err := readPeriod(p.query(), today); err != nil || !again.start.Equal(p.start) || !again.end.Equal(p.end) {
				t.Errorf("%q does not read back: %v %v", query, again, err)
			}
		}
	}
}
