package planningoversight

import (
	"net/url"
	"testing"
)

func TestPlanExportReadsTheFormatAndFiltersAsTheView(t *testing.T) {
	for query, want := range map[string]bool{
		"": false, "format=csv": false, "format=XLSX": true, "format=excel": true,
		"from_month=10": true, "period_type=fy&format=csv": false,
	} {
		q, _ := url.ParseQuery(query)
		if got := wantsExcel(q); got != want {
			t.Errorf("wantsExcel(%q) = %v, want %v", query, got, want)
		}
	}
	for query, want := range map[string]string{
		"": "", "status=completed": "", "activity_type=planned": "", "activity_type=all": "",
		"activity_type=school_visit": "&activity_type=school_visit", "district_id=d1": "&district_id=d1",
		"risk=any&status=scheduled": "&risk=any", "district_id=%20": "",
	} {
		q, _ := url.ParseQuery(query)
		if got := exportFilters(q).query(); got != want {
			t.Errorf("exportFilters(%q) = %q, want %q", query, got, want)
		}
	}
}
