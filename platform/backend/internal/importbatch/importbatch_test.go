package importbatch

import (
	"context"
	"strconv"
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

func TestAnotherCountrysSchoolsAreRejected(t *testing.T) {
	g := newGround([]spot{{"d1", "Gulu", "r1"}, {"d2", "Busia", "r1"}}, []spot{{"s1", "Layibi", "d1"}})
	names := map[string]bool{"ug": true, "uganda": true}
	const columns = "school_id,name,country,district,sub_county,phone"
	for _, c := range []struct {
		what    string
		rows    []string
		refused string
		left    string
	}{
		{"this country's", []string{"1,A,Uganda,Gulu,,0772000001", "2,B,ug,,,+256 772 000001"}, "", ""},
		{"nothing says where", []string{"1,A,,,,", "2,B,,,,0772000001"}, "", ""},
		{"one row names another", []string{"1,A,Uganda,Gulu,,", "2,B,Kenya,Kiambu,,", "3,C,kenya,,,"}, "2 rows name a country other than Uganda (Kenya). The first is row 3.", ""},
		{"none of its districts is here", []string{"1,A,,Kiambu,,", "2,B,,Nakuru,,"}, "None of its places are in Uganda (Kiambu, Nakuru)", ""},
		{"none of its sub-counties is here", []string{"1,A,,,Githunguri,"}, "None of its places are in Uganda (Githunguri)", ""},
		{"only its phones say so", []string{"1,A,,,,+254712000001", "2,B,,,,254712000002"}, "The phone numbers are another country's", ""},
		{"a district both have, another's phones", []string{"1,A,,Busia,,+254712000001"}, "looks like another country's", ""},
		{"the file says this country, whatever the phone", []string{"1,A,Uganda,Busia,,+254712000001"}, "", ""},
		{"mixed", []string{"1,A,,Gulu,,", "2,B,,Kiambu,,", "3,C,,Gulu,Nowhere,", "4,D,,,Nowhere,", "5,E,,Busia,,00254712000001"}, "",
			"3: District 'Kiambu' is not in Uganda; 6: Phone '00254712000001' is another country's number. If the school is in Uganda, write Uganda in a Country column"},
	} {
		file := rowsOf(columns, c.rows...)
		away, err := abroad(file, g, names)
		if c.refused != "" {
			if err == nil || !strings.Contains(err.Error(), c.refused) {
				t.Errorf("%s: got %v, want %q", c.what, err, c.refused)
			}
			continue
		}
		got := []string{}
		for _, r := range file.rows {
			if away[r.line] != "" {
				got = append(got, strconv.Itoa(r.line)+": "+away[r.line])
			}
		}
		if err != nil || strings.Join(got, "; ") != c.left {
			t.Errorf("%s: got %v %v, want %q", c.what, got, err, c.left)
		}
		lines, _ := judgeSchools(file, known{ground: g, held: map[string]holding{}, names: map[string]bool{}, away: away}, false)
		for _, l := range lines {
			if (l.Status == blocked) != (away[l.Line] != "") {
				t.Errorf("%s: row %d is %s", c.what, l.Line, l.Status)
			}
		}
	}
}

func TestAPhoneIsAnotherCountrysOnlyWhenEveryNumberIs(t *testing.T) {
	for cell, want := range map[string]bool{"": false, "n/a": false, "1": false, "0772123456": false, "772123456": false, "+256772123456": false, "256772123456": false,
		"+254 712 000001": true, "254712000001": true, "00254712000001": true, "+254712000001 / 0772123456": false, "+254712000001, +254712000002": true} {
		if got := foreignPhone(cell, "256"); got != want {
			t.Errorf("foreignPhone(%q) = %v", cell, got)
		}
	}
}

func TestAFileIsTakenForThisCopysCountryOnly(t *testing.T) {
	list := Countries(func(context.Context) []Country { return []Country{{"KE", "Kenya"}, {"UG", "Uganda"}} })
	for code, words := range map[string]string{"UG": "", "": "Choose the country", "KE": "only Uganda's schools can be uploaded here. To upload Kenya's", "XX": "from the list"} {
		if err := list.chosen(context.Background(), code); (err == nil) != (words == "") || err != nil && !strings.Contains(err.Error(), words) {
			t.Errorf("%q: %v", code, err)
		}
	}
	if f := list.field(context.Background()); len(f.Options) != 3 || f.Options[1].Label != "Uganda" || f.Options[2].Label != "Kenya" || f.Value != "" {
		t.Errorf("the choices are %v", f)
	}
	if f := Countries(nil).field(context.Background()); len(f.Options) != 2 {
		t.Errorf("a copy alone offers %v", f.Options)
	}
}
