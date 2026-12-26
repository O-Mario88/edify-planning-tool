package batchpayments

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// Export is batch_payments_view's payment file: the advances or the partner
// work, all of it or the ticked payments, as batch_<kind>_<all|selected>.csv.
func (s *Service) Export(ctx context.Context, p auth.Principal, query url.Values) (string, []byte, bool, error) {
	kindAsked := strings.TrimSpace(query.Get("export"))
	if kindAsked != "advances" && kindAsked != "partners" {
		return "", nil, true, workbook.BadRequest("Choose the advances or the partner payments to export.")
	}
	if !pageaccess.CanOpen(p.ActiveRole, false, PagePath+"?export="+kindAsked) {
		return "", nil, true, pagegate.ErrNotAvailable
	}
	advances, partners, err := s.payable(ctx, p)
	if err != nil {
		return "", nil, true, err
	}
	list, who := partners, "Partner ID"
	if kindAsked == "advances" {
		list, who = advances, "Responsible Staff ID"
	}
	selected := []string{}
	for _, id := range query["activity_ids"] {
		if strings.TrimSpace(id) != "" && !slices.Contains(selected, id) {
			selected = append(selected, id)
		}
	}
	if query.Get("scope") == "selected" && len(selected) == 0 {
		return "", nil, true, workbook.BadRequest("Tick at least one payment to export, or use Export all eligible.")
	}
	suffix := "all"
	if len(selected) > 0 {
		suffix = "selected"
		list = slices.DeleteFunc(list, func(x payment) bool { return !slices.Contains(selected, x.id) })
		if missing := len(selected) - len(list); missing > 0 {
			words := " is"
			if missing != 1 {
				words = "s are"
			}
			return "", nil, true, workbook.BadRequest(fmt.Sprintf("%d selected payment%s no longer eligible or outside your reach. "+
				"Refresh the page and select again.", missing, words))
		}
	}
	slices.SortFunc(list, func(a, b payment) int { return strings.Compare(a.id, b.id) })
	rows := [][]workbook.Cell{workbook.Texts("Activity ID", "Activity Type", "School ID", "School Name", who, "Amount ("+homecountry.Currency+")")}
	for _, x := range list {
		school, person := x.school, x.partner
		if !x.hasSchool {
			school = "Cluster-wide"
		}
		if kindAsked == "advances" {
			person = x.staff
		}
		rows = append(rows, append(workbook.Texts(x.id, kind(x), x.schoolCode, school, person), workbook.Int(x.amount)))
	}
	body, err := workbook.CSV(rows...)
	return "batch_" + kindAsked + "_" + suffix + ".csv", body, true, err
}
