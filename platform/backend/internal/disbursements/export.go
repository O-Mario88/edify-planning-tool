package disbursements

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/aboutfile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/budgetpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// Export is disbursements_view's two files: the filtered queue as a CSV, and
// one item's payment voucher, the paper the Accountant files with the
// payment.
func (s *Service) Export(ctx context.Context, p auth.Principal, query url.Values) (string, []byte, bool, error) {
	kind := query.Get("export")
	if kind != "csv" && kind != "voucher" {
		return "", nil, true, workbook.BadRequest("Choose the queue or a voucher to export.")
	}
	if !pageaccess.CanOpen(p.RoleKey(), false, PagePath+"?export="+kind) {
		return "", nil, true, pagegate.ErrNotAvailable
	}
	query.Del("export")
	v, err := s.view(ctx, p, query)
	if err != nil || v == nil {
		return "", nil, err != nil, err
	}
	if kind == "voucher" {
		return s.voucher(ctx, v)
	}
	rows := [][]workbook.Cell{workbook.Texts("Requester", "Fund type", "Reference", "School ID", "Amount ("+homecountry.Currency+")", "Status")}
	for _, it := range v.visible {
		rows = append(rows, append(workbook.Texts(it.name, it.kindLabel, it.subtitle, it.schoolCode), workbook.Int(it.amount), workbook.Text(it.status)))
	}
	body, err := workbook.CSV(rows...)
	return fmt.Sprintf("disbursements-%s-%02d.csv", v.ask.fy, v.ask.month), body, true, err
}

type noVoucher struct{}

func (noVoucher) Error() string  { return "No fund item selected for a voucher." }
func (noVoucher) NotFound() bool { return true }

// cost is one row of an item's funding breakdown.
type cost struct {
	label      string
	qty, total int64
	unit       int64
	unitKnown  bool
}

// voucher is _disbursement_voucher: who, what, the approval chain, the
// funding breakdown and the amount. An item asked for that is not in the
// queue is refused, where the page would open on the first one: a voucher
// must never be another payment's.
func (s *Service) voucher(ctx context.Context, v *view) (string, []byte, bool, error) {
	at := slices.IndexFunc(v.visible, func(it item) bool { return it.key == v.ask.selected })
	if at < 0 {
		return "", nil, true, noVoucher{}
	}
	it := v.visible[at]
	costs, err := s.costs(ctx, it)
	if err != nil {
		return "", nil, true, err
	}
	chain, paid, err := s.chain(ctx, it)
	if err != nil {
		return "", nil, true, err
	}
	rows := [][]workbook.Cell{
		workbook.Texts("Payment voucher", it.name), workbook.Texts("Fund type", it.kindLabel), workbook.Texts("Reference", it.subtitle),
		workbook.Texts("Period", fmt.Sprintf("%s (FY %s)", aboutfile.MonthName(v.ask.fy, v.ask.month), v.ask.fy)), workbook.Texts("Status", it.status), {},
		workbook.Texts("Approval chain", "State"),
	}
	for _, stage := range chain {
		rows = append(rows, workbook.Texts(stage[0], strings.ReplaceAll(stage[1], "_", " ")))
	}
	rows = append(rows, []workbook.Cell{}, workbook.Texts("Activity category", "Planned qty", "Unit cost ("+homecountry.Currency+")", "Total ("+homecountry.Currency+")"))
	total := it.amount
	sum := int64(0)
	for _, c := range costs {
		qty, unit := workbook.Text(""), "—"
		if c.qty != 0 {
			qty = workbook.Int(c.qty)
		}
		if c.unitKnown {
			unit = budgetpage.In(homecountry.Currency, c.unit)
		}
		sum += c.total
		rows = append(rows, []workbook.Cell{workbook.Text(c.label), qty, workbook.Text(unit), workbook.Int(c.total)})
	}
	if total == 0 {
		total = sum
	}
	rows = append(rows, append(workbook.Texts("Total", "", ""), workbook.Int(total)))
	if paid.reference != "" {
		on := ""
		if paid.at != nil {
			on = paid.at.In(zone).Format("2 Jan 2006 15:04")
		}
		rows = append(rows, []workbook.Cell{}, workbook.Texts("Disbursed", on), workbook.Texts("Method", paid.method),
			workbook.Texts("Reference", paid.reference))
	}
	body, err := workbook.CSV(rows...)
	return "voucher-" + strings.ReplaceAll(it.key, ":", "-") + ".csv", body, true, err
}

// costs is the item's breakdown (_monthly_detail, _weekly_detail,
// _partner_detail and _reimb_detail).
func (s *Service) costs(ctx context.Context, it item) ([]cost, error) {
	var sql string
	switch it.kind {
	case kindMonthly:
		sql = `SELECT COALESCE(a.activity_type, ''), COALESCE(a.delivery_type, ''), 0::bigint, l.amount::bigint, a.id
FROM fund_request_item i JOIN activity_schedule_cost_line l ON l.id = i.activity_schedule_cost_line_id JOIN activity a ON a.id = l.activity_id
WHERE i.fund_request_id = $1`
	case kindWeekly:
		sql = `SELECT COALESCE(line_item_type, ''), '', quantity::bigint, total_cost::bigint, '' FROM weekly_fund_request_line WHERE weekly_fund_request_id = $1`
	case kindPartner:
		sql = `SELECT COALESCE(label, ''), '', quantity::bigint, amount::bigint, '' FROM activity_schedule_cost_line WHERE activity_id = $1`
	default:
		sql = `SELECT 'Approved budget', '', 1::bigint, amount::bigint, '' FROM advance_request WHERE id = $1
UNION ALL SELECT 'Actual spend (claimed)', '', 1::bigint, accounted_amount::bigint, '' FROM advance_request WHERE id = $1 AND accounted_amount IS NOT NULL`
	}
	rows, err := s.db.Query(ctx, sql, it.id)
	if err != nil {
		return nil, fmt.Errorf("disbursements: reading the voucher's lines: %w", err)
	}
	out := []cost{}
	acts := map[[2]string]bool{}
	err = forEach(rows, func(r pgx.Rows) error {
		var label, delivery, act string
		var qty, total int64
		if err := r.Scan(&label, &delivery, &qty, &total, &act); err != nil {
			return err
		}
		switch it.kind {
		case kindMonthly:
			label = category(label, delivery, "")
			if !acts[[2]string{label, act}] {
				acts[[2]string{label, act}] = true
				qty = 1
			}
		case kindWeekly:
			known := false
			var words string
			if words, known = rules.LineTypeLabels[label]; !known {
				words = budgetpage.PyTitle(strings.ReplaceAll(label, "_", " "))
			}
			label = words
		default:
			out = append(out, cost{label: label, qty: qty, total: total})
			return nil
		}
		at := slices.IndexFunc(out, func(c cost) bool { return c.label == label })
		if at < 0 {
			out = append(out, cost{label: label})
			at = len(out) - 1
		}
		out[at].qty += qty
		out[at].total += total
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("disbursements: reading the voucher's lines: %w", err)
	}
	switch it.kind {
	case kindMonthly:
		sort.SliceStable(out, func(i, j int) bool {
			return slices.Index(rules.CategoryOrder, out[i].label) < slices.Index(rules.CategoryOrder, out[j].label)
		})
	case kindWeekly:
		sort.SliceStable(out, func(i, j int) bool { return out[i].total > out[j].total })
	}
	for i := range out {
		if out[i].qty != 0 {
			out[i].unit, out[i].unitKnown = pyRound(float64(out[i].total)/float64(out[i].qty)), true
		}
	}
	return out, nil
}

type payment struct {
	at                *time.Time
	method, reference string
}

// chain is _monthly_chain, _weekly_chain and the two fixed chains, with what
// the payment recorded.
func (s *Service) chain(ctx context.Context, it item) ([][2]string, payment, error) {
	var status string
	var paid payment
	read := func(sql string) error {
		err := s.db.QueryRow(ctx, sql, it.id).Scan(&status, &paid.at, &paid.method, &paid.reference)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("disbursements: reading the payment: %w", err)
		}
		return nil
	}
	switch it.kind {
	case kindMonthly:
		if err := read(`SELECT status, disbursed_at, COALESCE(disburse_method, ''), COALESCE(disburse_reference, '') FROM fund_request WHERE id = $1`); err != nil {
			return nil, paid, err
		}
		pl, finance, done := "pending", "not_started", "not_started"
		switch {
		case slices.Contains(rules.MonthlyReturned, status):
			pl = "approved"
			if status == "returned_by_pl" || status == "returned" {
				pl = "returned"
			}
			if status == "returned_by_accountant" {
				finance = "returned"
			}
		case slices.Contains(rules.MonthlyPendingDisbursement, status):
			pl, finance = "approved", "pending"
		case status == "held":
			pl, finance = "approved", "held"
		case status == "disbursed" || status == "closed":
			pl, finance, done = "approved", "approved", "done"
		}
		return [][2]string{{"PL", pl}, {"CD", "not_required"}, {"RVP", "not_required"}, {"Finance", finance}, {"Disbursement", done}}, paid, nil
	case kindWeekly:
		if err := read(`SELECT status, disbursed_at, COALESCE(disburse_method, ''), COALESCE(disburse_reference, '') FROM weekly_fund_request WHERE id = $1`); err != nil {
			return nil, paid, err
		}
		owner, finance, done := "approved", "not_started", "not_started"
		if status == "pending_responsible_confirmation" {
			owner = "pending"
		}
		switch status {
		case "confirmed_for_advance":
			finance = "pending"
		case "disbursed", "accounted":
			finance, done = "approved", "done"
		case "returned_by_accountant", "returned":
			finance = "returned"
		}
		return [][2]string{{"Owner", owner}, {"Finance", finance}, {"Disbursement", done}}, paid, nil
	case kindPartner:
		return [][2]string{{"IA Verification", "approved"}, {"Finance", "pending"}, {"Payment", "not_started"}}, paid, nil
	}
	if err := read(`SELECT status, disbursed_at, COALESCE(disburse_method, ''), COALESCE(disburse_reference, '') FROM advance_request WHERE id = $1`); err != nil {
		return nil, paid, err
	}
	return [][2]string{{"Owner Claim", "approved"}, {"Finance", "pending"}, {"Payment", "not_started"}}, paid, nil
}
