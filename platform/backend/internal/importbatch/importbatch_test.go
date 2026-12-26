package importbatch

import (
	"strings"
	"testing"
	"time"
)

func TestADateCellReadsInItsCommonForms(t *testing.T) {
	for raw, want := range map[string]string{"2026-12-05": "2026-12-05", "5/12/2026": "2026-12-05", "12/25/2026": "2026-12-25", "2026-12-05 00:00:00": "2026-12-05",
		"5 Dec 2026": "2026-12-05", "46361": "2026-12-05", "2026": "", "31/02/2026": "", "soon": "", "": ""} {
		day, ok := Day(raw)
		if got := day.Format(time.DateOnly); ok != (want != "") || ok && got != want {
			t.Errorf("Day(%q) = %s %v, want %q", raw, got, ok, want)
		}
	}
}

func TestPlacesAreMatchedAsTheDirectoryNamesThem(t *testing.T) {
	g := newGround([]spot{{"d1", "Gulu", "r1"}, {"d2", "Lira", "r1"}}, []spot{{"s1", "Central", "d1"}, {"s2", "Central", "d2"}, {"s3", "Adekokwok", "d2"}})
	g.districtAlso["gulu city"] = "d1"
	for _, c := range [][3]string{{"gulu", "", "d1/"}, {" Gulu City ", "central", "d1/s1"}, {"", "Adekokwok", "d2/s3"}, {"", "Central", "/ unsure Gulu,Lira"}, {"Nowhere", "", "/"}, {"Lira", "Nowhere", "d2/"}} {
		district, sub, unsure := g.find(c[0], c[1])
		got := "/"
		if district != nil {
			got = district.ID + "/"
		}
		if sub != nil {
			got += sub.ID
		}
		if unsure != nil {
			got += " unsure " + strings.Join(unsure, ",")
		}
		if got != c[2] {
			t.Errorf("find(%q, %q) = %s, want %s", c[0], c[1], got, c[2])
		}
	}
}

func rowsOf(columns string, rows ...string) sheet {
	s := sheet{columns: map[string]int{}}
	for i, c := range strings.Split(columns, ",") {
		s.columns[c] = i
	}
	for i, r := range rows {
		s.rows = append(s.rows, sourceRow{line: i + 2, cells: strings.Split(r, ",")})
	}
	return s
}

func TestASchoolsRowIsNewHeldOrBlocked(t *testing.T) {
	k := known{ground: newGround(nil, nil), held: map[string]holding{"A": {here: true}, "B": {}, "C": {here: true, removed: true}}, names: map[string]bool{"hill school": true}}
	file := rowsOf("school_id,name,enrollment", "N1,New,10", "N1,Again,10", "A,Held,10", "B,Abroad,10", "C,Removed,10", "N2,Hill School,10", ",Nameless,10", "N3,,10", "N4,Odd,many")
	for updating, want := range map[bool]string{false: "ready duplicate duplicate duplicate blocked duplicate blocked blocked ready", true: "ready duplicate update blocked blocked duplicate blocked blocked ready"} {
		lines, counts := judgeSchools(file, k, updating)
		got := []string{}
		for _, l := range lines {
			got = append(got, l.Status)
		}
		if strings.Join(got, " ") != want || counts[ready] != 2 {
			t.Errorf("updating %v: got %v, want %s", updating, got, want)
		}
	}
}

func TestAnUpdateNeverClearsWhatTheSchoolHas(t *testing.T) {
	n := int64(300)
	was := standing{ID: "x", Name: "Hill", Kind: "core", District: "d1", DistrictName: "Gulu", Sub: "s1", SubName: "Central", Phone: "1", OwnerID: "p1", OwnerName: "Ann", OwnerStatus: "matched", Enrollment: &n}
	set, log := was.changes(importing{Name: "Hill"}, nil, nil, "client", holder{})
	if len(set) != 0 || len(log) != 0 {
		t.Errorf("an empty row changes %v", set)
	}
	set, log = was.changes(importing{Name: "Hill", Owner: "Nobody"}, &spot{"d2", "Lira", "r1"}, nil, "client", holder{name: "Nobody"})
	if set["district_id"] != "d2" || set["sub_county_id"] != nil || len(log) != 2 || set["account_owner_id"] != nil {
		t.Errorf("a new district changes %v %v", set, log)
	}
}

func TestAScoresRowIsReadyParkedOrLeftOut(t *testing.T) {
	today := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	schools := map[string]assessed{"A": {id: "a", inside: true}, "B": {id: "b", inside: true, held: []string{"2027"}}, "C": {id: "c", inside: true, unsure: true}, "D": {id: "d"}}
	good := ",1,2,3,4,5,6,7,8"
	columns := "school_id,date,year"
	columns += "," + strings.Join([]string{"christlike_behaviour", "exposure_to_word_of_god", "financial_health", "leadership", "learning_environment", "government_requirement", "teaching_environment", "enrolment"}, ",")
	lines, _ := judgeScores(rowsOf(columns, "A,2026-12-01,"+good, "A,2026-12-02,"+good, "B,2026-12-01,"+good, "C,2026-12-01,"+good, "C,2026-01-01,"+good, "C,2026-12-01,"+good,
		"D,2026-12-01,"+good, "Z,2026-12-01,"+good, "A,2027-01-01,"+good, "A,2025-12-01,,1,2,3,4,5,6,7,NaN", ",,"+good), schools, today)
	got := []string{}
	for _, l := range lines {
		got = append(got, l.Status)
	}
	if want := "ready duplicate duplicate blocked ready ready blocked unmatched blocked blocked blocked"; strings.Join(got, " ") != want {
		t.Errorf("got  %v\nwant %s", got, want)
		for _, l := range lines {
			t.Log(l.Line, l.Status, l.Errors)
		}
	}
}
