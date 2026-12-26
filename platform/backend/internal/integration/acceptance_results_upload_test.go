//go:build integration

package integration

import (
	"testing"
	"time"
)

// Class results come in from the template the page gives out: all of a file
// or none of it, never twice, and only for schools of the reader's country.
func TestClassResultsAreUploadedFromTheirTemplate(t *testing.T) {
	r := asPeople(t)
	const page, form, field = "/ia/school-evidence", "/ia/school-evidence/learning/upload", "results_file"
	code, sheet, _ := r.file("ia", page+"/learning/template.csv")
	if code != 200 || len(sheet) != 2 {
		t.Fatalf("the template came with %d and %d lines", code, len(sheet))
	}
	day := time.Now().In(eastAfrica).AddDate(0, 0, -20).Format(time.DateOnly)
	row := func(school string, change map[string]string) []string {
		out := append([]string{}, sheet[1]...)
		for i, heading := range sheet[0] {
			switch v, ok := change[heading]; {
			case ok:
				out[i] = v
			case heading == "school_id":
				out[i] = school
			case heading == "assessed_on":
				out[i] = day
			}
		}
		return out
	}
	const held = `SELECT count(*)::text FROM impact_learning_result`
	before := r.one(held)
	first, second := r.one(`SELECT min(s.school_id) FROM school s JOIN region g ON g.id = s.region_id WHERE TRIM(g.country) = 'Uganda' AND s.deleted_at IS NULL`),
		r.one(`SELECT max(s.school_id) FROM school s JOIN region g ON g.id = s.region_id WHERE TRIM(g.country) = 'Uganda' AND s.deleted_at IS NULL`)
	elsewhere := r.one(`SELECT COALESCE(min(s.school_id), 'NO-SUCH') FROM school s JOIN region g ON g.id = s.region_id WHERE TRIM(g.country) = 'Kenya'`)

	r.refused(r.send("ia", page, form, field, "results-bad.csv", [][]string{sheet[0], row(first, nil), row(first, nil), row(elsewhere, nil)}), "Nothing was recorded")
	r.is(held, before)
	r.refused(r.send("cceo", page, form, field, "results-cceo.csv", [][]string{sheet[0], row(first, nil)}), "do not have permission")
	r.is(held, before)
	r.kept(r.send("ia", page, form, field, "results.csv", [][]string{sheet[0], row(first, nil), row(second, nil)}), "2 learning results recorded")
	r.refused(r.send("ia", page, form, field, "results-again.csv", [][]string{sheet[0], row(first, nil)}), "already has this result recorded")
	r.is(`SELECT string_agg(DISTINCT verification_status, ',') FROM impact_learning_result WHERE created_at > now() - interval '1 minute'`, "pending")
	r.shows("ia", page+"/", r.one(`SELECT name FROM school WHERE school_id = '`+first+`'`), "Literacy")
}
