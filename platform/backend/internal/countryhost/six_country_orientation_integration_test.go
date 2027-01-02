//go:build integration

package countryhost

import (
	"strings"
	"testing"
	"time"
)

// One orientation for six countries, each with its own copy of Edify: every
// country has it once, on its own clock, and it is one activity.
func TestOneOrientationForSixCountries(t *testing.T) {
	w := newWorld(t)
	tokens := w.openAll(six)
	ug := at{w, "UG", w.uganda, map[string]string{"admin": w.boss()}}
	ug.readied()
	others := []at{}
	for _, s := range six {
		others = append(others, at{w, s.code, "edify_country_" + strings.ToLower(s.code), map[string]string{"admin": tokens[s.code]}})
	}
	home := func(code string) string {
		return ug.sql(`SELECT id::text FROM country_registry.country WHERE code = $1`, code)
	}
	all := []string{home("UG")}
	for _, a := range others {
		ug.soon(a.code+" is known", "1", `SELECT count(*)::text FROM country_registry.country WHERE code = $1`, a.code)
		all = append(all, home(a.code))
		a.hire("director", a.code+" Director", "CountryDirector", a.sql(`SELECT id FROM district ORDER BY id LIMIT 1`))
		a.region(a.home())
	}
	ug.appointsManager(ug.region(all...))
	when := time.Now().UTC().AddDate(0, 0, 21)
	for when.Weekday() == time.Saturday || when.Weekday() == time.Sunday {
		when = when.AddDate(0, 0, 1)
	}
	ug.save("tolm", meetingsPage+"/plan", map[string]string{"kind": "orientation", "item": ug.sql(`SELECT id FROM activity_catalogue_item WHERE stable_code = 'REGIONAL_ONLINE_ORIENTATION'`), "title": "Six countries", "purpose": "How to begin", "day": when.Format(time.DateOnly), "time": "10:00", "minutes": "60", "zone": "Africa/Kampala",
		"mode": "online", "link": "https://meet.example.test/six", "countries": strings.Join(all, ","), "reminders": "1440", "groups": "directors"})
	meeting := ug.sql(`SELECT id::text FROM org_structure.online_session`)
	page := meetingsPage + "/" + meeting
	ug.save("tolm", page+"/send", nil)
	for _, a := range others {
		a.soon("the orientation arrives", "1", `SELECT count(*)::text FROM org_structure.online_session WHERE id::text = $1 AND origin = 'UG'`, meeting)
		a.soon("its director is invited", "1", `SELECT count(*)::text FROM org_structure.meeting_person WHERE kind = 'staff' AND removed_at IS NULL`)
		a.is("activities", "0", `SELECT count(*)::text FROM activity`)
		ug.soon(a.code+" has it", "sent", `SELECT x.delivery FROM org_structure.online_session_country x JOIN country_registry.country k ON k.id = x.country_id WHERE x.session_id::text = $1 AND k.code = $2`, meeting, a.code)
	}
	ug.is("activities", "1", `SELECT count(*)::text FROM activity`)
	ug.is("orientations", "1", `SELECT count(*)::text FROM org_structure.online_session`)
	ug.is("countries", "6", `SELECT count(*)::text FROM org_structure.online_session_country`)
	// Ten in Kampala is ten in Nairobi, Addis Ababa and Dar es Salaam, and
	// nine in Kigali and Blantyre.
	text := ug.page("tolm", page)
	for clock, want := range map[string]int{" 10:00": 4, " 09:00": 2} {
		if n := strings.Count(text, `"`+when.Format("2 Jan")+clock+`"`); n < want {
			t.Errorf("%s is said %d times, want %d: %.3000s", clock, n, want, text)
		}
	}
	for _, name := range []string{"Uganda", "Rwanda", "Kenya", "Ethiopia", "Tanzania", "Malawi"} {
		if !strings.Contains(text, name) {
			t.Errorf("the page leaves %s out", name)
		}
	}
}
