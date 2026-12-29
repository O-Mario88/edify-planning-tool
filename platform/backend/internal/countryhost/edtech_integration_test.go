//go:build integration

package countryhost

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Two countries, each on its own copy and database, send what technology has
// reached in their schools; the Regional EdTech Lead reads each as its own
// records have it, and a country that sent nothing by its name and not as 0.
func TestEdTechTotalsFromTwoCountries(t *testing.T) {
	w := newWorld(t)
	countries := six[:2]
	tokens := w.openAll(countries)
	ug := at{w, "UG", w.uganda, map[string]string{"admin": w.boss()}}
	ug.readied()
	ug.hire("lead", "Technology Lead", "RegionalEducationTechnologyLead", "ugdistrict")
	home := []string{ug.home()}
	for _, s := range countries {
		ug.soon(s.code+" is known", "1", `SELECT count(*)::text FROM country_registry.country WHERE code = $1`, s.code)
		home = append(home, ug.sql(`SELECT id::text FROM country_registry.country WHERE code = $1`, s.code))
	}
	region := ug.region(home...)
	ug.save("admin", structurePage+"/appoint", map[string]string{"region_id": region, "position": "regional_edtech_lead", "person": ug.sql(`SELECT id FROM "user" WHERE name = 'Technology Lead'`), "kind": "substantive", "starts_on": time.Now().In(kampala(t)).Format(time.DateOnly)})

	schools := map[string][]string{}
	for i, s := range countries {
		a := at{w, s.code, "edify_country_" + strings.ToLower(s.code), map[string]string{"admin": tokens[s.code]}}
		district := a.sql(`SELECT id FROM district ORDER BY name LIMIT 1`)
		a.hire("officer", "Field Officer", "CCEO", district)
		owner := a.sql(`SELECT s.id FROM staff_profile s JOIN "user" u ON u.id = s.user_id WHERE u.name = 'Field Officer'`)
		for n := range 3 + i {
			code := fmt.Sprintf("%s-%03d", s.code, n+1)
			a.save("admin", "/schools/create-drawer", map[string]string{"school_id": code, "salesforce_account_id": fmt.Sprintf("0011a0000%sTECH%02d", s.code, n), "name": []string{"Hope Hill School", "Riverbank Academy", "Lakeside Primary", "Morning Star College"}[n],
				"district_id": district, "account_owner_id": owner, "school_type": "client", "enrollment": "200"})
			schools[s.code] = append(schools[s.code], a.sql(`SELECT id FROM school WHERE school_id = $1`, code))
		}
	}
	w.stopHost()
	type record struct{ Open, Assigned, Equipped, Units, UnitsWorking, Using int64 }
	want := map[string]record{}
	for i, s := range countries {
		a := at{w, s.code, "edify_country_" + strings.ToLower(s.code), map[string]string{"admin": tokens[s.code]}}
		who := a.sql(`SELECT id FROM "user" ORDER BY created_at LIMIT 1`)
		country := s.name
		// Its CCEO puts forward every school that gets devices.
		w.exec(a.database, fmt.Sprintf(`INSERT INTO project (id, created_at, updated_at, name, category, environment, source, target_interventions, status, school_focus) VALUES ('zt-eft', now(), now(), 'EdTech Foundation Training', 'pilot', 'production', 'test', '[]', 'active', 'all');
INSERT INTO edtech.program (project_id, code, country_id, set_by, set_at) SELECT 'zt-eft', 'eft', id, '%[1]s', now() FROM country_registry.country WHERE code = '%[2]s'`, who, s.code))
		for n, id := range schools[s.code] {
			if n == 2 {
				continue
			}
			w.exec(a.database, fmt.Sprintf(`INSERT INTO edtech.request (project_id, school_id, fy, reason, added_by, added_at) SELECT 'zt-eft', '%s', '2027', 'asked', id, now() FROM "user" WHERE name = 'Field Officer'`, id))
			units, works, hours := 10*(i+1)+n, 5+n, n*3
			w.exec(a.database, fmt.Sprintf(`INSERT INTO impact_edtech_deployment (id, created_at, updated_at, source, environment, country, fy, evidence_reference, notes, recorded_by_user_id, verification_status, verified_by_user_id, verified_at, return_reason, asset_type, quantity, deployed_on, funding, school_id)
VALUES ('%[1]s', now(), now(), 'test', 'production', '%[2]s', '2027', 'INV', '', '%[3]s', 'confirmed', '%[3]s', now(), '', 'tablet', %[4]d, CURRENT_DATE - 20, 'school', '%[1]s');
INSERT INTO impact_edtech_check (id, created_at, updated_at, source, environment, country, fy, evidence_reference, notes, recorded_by_user_id, verification_status, verified_by_user_id, verified_at, return_reason, checked_on, units_functional, teachers_using, weekly_use_hours, issues, school_id, deployment_id)
VALUES ('%[1]s', now(), now(), 'test', 'production', '%[2]s', '2027', '', '', '%[3]s', 'confirmed', '%[3]s', now(), '', CURRENT_DATE - 5, %[5]d, 3, %[6]d, '', '%[1]s', '%[1]s')`, id, country, who, units, works, hours))
		}
		var r record
		raw := w.sql(a.database, `SELECT json_build_object('Open', (SELECT count(*) FROM school WHERE deleted_at IS NULL AND closed_at IS NULL), 'Assigned', (SELECT count(*) FROM edtech.request), 'Equipped', (SELECT count(DISTINCT school_id) FROM impact_edtech_deployment WHERE verification_status = 'confirmed'), 'Units', (SELECT sum(quantity) FROM impact_edtech_deployment),
 'UnitsWorking', (SELECT sum(units_functional) FROM impact_edtech_check), 'Using', (SELECT count(DISTINCT school_id) FROM impact_edtech_check WHERE weekly_use_hours >= 2))::text`)
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			t.Fatal(err)
		}
		want[s.code] = r
	}
	// Nothing has come from either yet: they are named, and are not 0.
	w.exec(w.doorDB, `DELETE FROM door.total WHERE code <> 'UG'`)
	w.eventually("a country that sent nothing is named", func() bool {
		board := ug.page("lead", "/edtech/countries")
		for _, s := range countries {
			if row := cells(board, s.name); len(row) < 5 || row[1] != "—" || row[4] != "—" || !strings.HasPrefix(row[len(row)-1], "No figures received") {
				return false
			}
		}
		return strings.Contains(board, "Not in these totals")
	})
	w.startHost()

	totals := func() map[string]*record {
		r := w.ask("UG", w.boss(), http.MethodGet, "/api/v1/country-totals", nil)
		var in struct {
			Countries []struct {
				Code    string
				Figures *struct{ EdTech *record }
			}
		}
		if r.status != 200 || json.Unmarshal(r.body, &in) != nil {
			t.Fatalf("totals: %d %.300s", r.status, r.body)
		}
		for _, name := range []string{"Hope Hill", "Riverbank", "Lakeside", "Morning Star"} {
			if strings.Contains(string(r.body), name) {
				t.Fatal("what the countries send names a school")
			}
		}
		out := map[string]*record{}
		for _, c := range in.Countries {
			if c.Figures != nil {
				out[c.Code] = c.Figures.EdTech
			}
		}
		return out
	}
	w.eventually("both countries' technology arrives", func() bool {
		got := totals()
		for code, r := range want {
			if got[code] == nil || *got[code] != r {
				return false
			}
		}
		return true
	})
	// The region's page asks the front door again within a minute.
	var board string
	w.eventually("the region's page draws both", func() bool {
		board = ug.page("lead", "/edtech/countries")
		return !strings.Contains(board, "No figures received")
	})
	for _, s := range countries {
		row, r := cells(board, s.name), want[s.code]
		if len(row) < 8 || row[1] != fmt.Sprint(r.Open) || row[2] != fmt.Sprint(r.Assigned) || row[4] != fmt.Sprint(r.Equipped) || row[7] != fmt.Sprint(r.Using) {
			t.Errorf("%s is drawn as %v, its records hold %+v", s.name, row, r)
		}
	}
	sum := want[countries[0].code].Equipped + want[countries[1].code].Equipped
	if row := cells(board, "All countries"); len(row) < 5 || row[4] != fmt.Sprint(sum) {
		t.Errorf("all countries together are %v, want %d schools with devices", row, sum)
	}
}
