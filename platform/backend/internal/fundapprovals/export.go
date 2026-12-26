package fundapprovals

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// weekLabel is _week_label: "Dec 21 – Dec 27, 2026".
func weekLabel(week time.Time) string {
	end := week.AddDate(0, 0, 6)
	return week.Format("Jan 02") + " – " + end.Format("Jan 02") + ", " + end.Format("2006")
}

// Export is pl_fund_approvals_view's CSV: the week's queue as the page's
// filters leave it, a row an officer.
func (s *Service) Export(ctx context.Context, p auth.Principal, query url.Values) (string, []byte, bool, error) {
	if query.Get("export") != "csv" {
		return "", nil, true, workbook.BadRequest("Only a CSV export is offered here.")
	}
	if !pageaccess.CanOpen(p.ActiveRole, false, PagePath+"?export=csv") {
		return "", nil, true, pagegate.ErrNotAvailable
	}
	query.Del("export")
	v, err := s.view(ctx, p, query)
	if err != nil || v == nil {
		return "", nil, err != nil, err
	}
	rows := [][]workbook.Cell{workbook.Texts("CCEO", "District", "Region", "Week", "Requested ("+homecountry.Currency+")", "Status",
		"Visits", "Partner visits", "Clusters", "Trainings")}
	n := func(v int) workbook.Cell { return workbook.Int(int64(v)) }
	for _, pl := range v.queue {
		rows = append(rows, append(workbook.Texts(pl.officer.name, pl.district, pl.region, weekLabel(v.week)),
			workbook.Int(pl.total), workbook.Text(pl.status), n(pl.chips.visits), n(pl.chips.partner), n(pl.chips.clusters), n(pl.chips.trainings)))
	}
	body, err := workbook.CSV(rows...)
	return fmt.Sprintf("fund-approvals-%s-week-%s.csv", v.ask.fy, v.week.Format(time.DateOnly)), body, true, err
}
