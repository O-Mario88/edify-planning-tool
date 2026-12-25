package btpages

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

func TestTheLoanExportIsOnlyForRolesThatMayExport(t *testing.T) {
	for _, role := range []string{"CCEO", "Accountant", "MfiPartnerAdmin", "MfiLoanOfficer", ""} {
		_, _, served, err := LoanExport(nil, time.Now)(context.Background(), auth.Principal{ActiveRole: role}, nil)
		if !served || !errors.Is(err, pagegate.ErrForbidden) {
			t.Errorf("%q: served %v, %v", role, served, err)
		}
	}
}

func TestWordsASchoolTypedAreNeverAFormula(t *testing.T) {
	raw, err := workbook.CSV([]workbook.Cell{textCell("=HYPERLINK(1)"), textCell("Grace")})
	if err != nil {
		t.Fatal(err)
	}
	if got := textCell("=1+1"); got != workbook.Text("'=1+1") {
		t.Errorf("%v (%s)", got, raw)
	}
}

func TestTheReportMonthIsAWholeCalendarMonth(t *testing.T) {
	start, end, ok := loanExport{f: btportfolio.Filters{"report_month": "2026-12"}}.month()
	if !ok || start.Format(time.DateOnly) != "2026-12-01" || end.Format(time.DateOnly) != "2027-01-01" {
		t.Errorf("%v %v %v", start, end, ok)
	}
	if _, _, ok := (loanExport{f: btportfolio.Filters{"report_month": "2026-1"}}).month(); ok {
		t.Error("a half-written month was read")
	}
}
