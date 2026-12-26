//go:build integration

package integration

import (
	"strconv"
	"strings"
	"testing"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// The parts the old pages fetched after they opened are in the page now: no
// page may leave a reader a waiting line that nothing will ever replace.
func TestNoPageWaitsForAPartThatNeverComes(t *testing.T) {
	r := asPeople(t)
	for _, c := range [][2]string{
		{"cceo", "/core-schools"}, {"admin", "/core-schools"}, {"coordinator", "/projects"}, {"admin", "/projects"},
		{"business-transformation", "/business-transformation/"}, {"rvp", "/business-transformation/"},
		{"cd", "/country-map/"}, {"ia", "/country-map/"},
	} {
		body, err := r.get(c[0], c[1])
		if err != nil {
			t.Errorf("%s at %s: %v", c[0], c[1], err)
			continue
		}
		for _, wait := range []string{"Loading", "could not load", "Try again"} {
			if strings.Contains(body, wait) {
				t.Errorf("%s at %s still reads %q", c[0], c[1], wait)
			}
		}
	}
}

// The country map's rows are the country's own work: their schools add up to
// the operating schools, and each kind of work to what is planned.
func TestTheCountryMapsRowsAddUpToTheCountry(t *testing.T) {
	r := asPeople(t)
	var table *screensv1.PageTable
	page, err := pageOf(r.tokens["cd"], "/country-map/", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range page.GetBlocks() {
		if x := b.GetTable(); x.GetTitle() == "Performance by Sub-Region" {
			table = x
		}
	}
	if table == nil || len(table.GetRows()) == 0 {
		t.Fatal("the map has no sub-region rows")
	}
	sums := make([]int, len(table.GetColumns()))
	for _, row := range table.GetRows() {
		for i, c := range row.GetCells()[1:] {
			n := 0
			for _, d := range c.GetText() {
				n = n*10 + int(d-'0')
			}
			sums[i+1] += n
		}
	}
	const live = ` WHERE a.deleted_at IS NULL AND a.fy = '` + "%FY%" + `' AND a.status NOT IN ('cancelled','deferred','not_planned','rejected','returned','returned_by_ia')`
	where := strings.ReplaceAll(live, "%FY%", fyNow())
	if want := r.one(`SELECT count(*)::text FROM school s JOIN district d ON d.id = s.district_id WHERE d.sub_region_id IS NOT NULL
  AND s.deleted_at IS NULL AND s.operational_status IN ('active', 'reopened')`); strconv.Itoa(sums[1]) != want {
		t.Errorf("the rows hold %d schools, the country %s", sums[1], want)
	}
	if want := r.one(`SELECT count(*)::text FROM activity a JOIN cluster c ON c.id = a.cluster_id JOIN district d ON d.id = c.district_id` + where +
		` AND a.school_id IS NULL AND c.deleted_at IS NULL AND d.sub_region_id IS NOT NULL
  AND a.activity_type IN ('cluster_meeting','cluster_meeting_ssa_review')`); strconv.Itoa(sums[5]) != want {
		t.Errorf("the rows hold %d cluster meetings, the plan %s", sums[5], want)
	}
	for i := 3; i <= 7; i += 2 {
		if sums[i+1] > sums[i] {
			t.Errorf("%s: more done (%d) than planned (%d)", table.GetColumns()[i].GetLabel(), sums[i+1], sums[i])
		}
	}
}
