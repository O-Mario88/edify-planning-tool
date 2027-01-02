package btpages

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/closedschools"
)

// portfolioRows is how many referrals and loans workspace_context lists.
const portfolioRows = 100

// referralStatuses is ReferralStatus.
var referralStatuses = [][2]string{
	{"draft", "Draft"}, {"sent", "Received by MFI"}, {"under_assessment", "Under assessment"},
	{"more_information", "Additional information required"}, {"approved", "Approved"}, {"declined", "Declined"},
	{"withdrawn", "Withdrawn"}, {"expired", "Expired"},
}

// lending is the workspace's two lower tables
// (partials/business_transformation/portfolio.html): the referrals sent to
// lenders and the loans they made. A role that reads totals only gets a line
// saying so, because its school and loan rows are not its to see.
func (s *Service) lending(ctx context.Context, p auth.Principal, f btportfolio.Filters, now time.Time, query url.Values) ([]*screensv1.PageBlock, error) {
	if btportfolio.SummaryOnly(p.ActiveRole) {
		return []*screensv1.PageBlock{panel("MFI loan portfolio", "", text("Your role sees the totals above. The schools and loans behind them are listed for the Business Transformation team."))}, nil
	}
	referrals, err := s.referrals(ctx, p, f, now, query)
	if err != nil {
		return nil, err
	}
	list, err := s.loanRows(ctx, p, f, now)
	if err != nil {
		return nil, err
	}
	columns := []string{"School ID", "School", "MFI / reference", "Purpose", "Disbursed", "Current enrolment", "Status", "Repayment data"}
	blocks := append(referrals, panel("MFI loan portfolio", "External lender facts remain separate from Edify activity costs and staff accountability."))
	if len(list) == 0 {
		return append(blocks, emptyTable(columns, "No loans found", "No MFI loans match the current filters.")), nil
	}
	shown, pager := paged(list[:min(portfolioRows, len(list))], "loans_page", query)
	rows := []*screensv1.PageRow{}
	for _, x := range shown {
		disbursed, err := ugxOr(x.disbursed, "—")
		if err != nil {
			return nil, err
		}
		if on := dmy(x.disbursedOn, ""); on != "" && x.disbursed != nil {
			disbursed += " · " + on
		}
		enrolment := "Not recorded"
		if x.enrolment != nil && *x.enrolment > 0 {
			enrolment = strconv.Itoa(*x.enrolment)
		}
		rows = append(rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			{Text: orDash(x.code)}, schoolCell(x.school, x.code, x.district),
			{Text: closedschools.Collapse(strings.Trim(x.mfi+" · "+x.ref, " ·"))}, {Text: purposeText(x.purpose, x.edtech)},
			{Text: disbursed}, {Text: enrolment},
			{Text: btportfolio.Label(btportfolio.Rules.LoanStatuses, x.status), Tone: "primary", Badge: true},
			{Text: dmy(x.lastData, "Not submitted")},
		}})
	}
	blocks = append(blocks, table(columns, rows))
	if pager != nil {
		blocks = append(blocks, pager)
	}
	return blocks, nil
}

func orDash(v string) string {
	if v == "" {
		return "—"
	}
	return v
}

func purposeText(label string, edtech bool) string {
	if edtech && !strings.Contains(label, "EdTech") {
		label += " · EdTech"
	}
	return label
}

// schoolCell is a school's name and district, leading to its profile.
func schoolCell(name, code, district string) *screensv1.PageCell {
	c := &screensv1.PageCell{Text: closedschools.Collapse(strings.Trim(name+" · "+district, " ·")), Strong: true}
	if code != "" {
		c.Href = "/schools/" + url.PathEscape(code)
	}
	return c
}

// referrals is the MFI referral pipeline, the latest first.
func (s *Service) referrals(ctx context.Context, p auth.Principal, f btportfolio.Filters, now time.Time, query url.Values) ([]*screensv1.PageBlock, error) {
	a := &btportfolio.Args{}
	where, err := btportfolio.ReferralsWhere(ctx, s.db, p, now, a)
	if err != nil {
		return nil, err
	}
	for _, by := range [][2]string{{"mfi", "r.mfi_id"}, {"region", "s.region_id"}, {"district", "s.district_id"}} {
		if v := f[by[0]]; v != "" {
			where += " AND " + by[1] + " = " + a.Add(v)
		}
	}
	if q := f["q"]; q != "" {
		like := a.Add("%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%")
		where += " AND (s.name ILIKE " + like + " OR s.school_id ILIKE " + like + ")"
	}
	rows, err := s.db.Query(ctx, `SELECT COALESCE(s.school_id, ''), COALESCE(s.name, ''), COALESCE(m.name, ''), COALESCE(u.label, ''),
  COALESCE(u.is_edtech, FALSE), r.requested_amount::text, r.status
FROM bt_finance_referral r JOIN bt_case k ON k.id = r.case_id JOIN school s ON s.id = k.school_id
  LEFT JOIN bt_mfi_organization m ON m.id = r.mfi_id LEFT JOIN bt_loan_purpose u ON u.id = r.purpose_id
WHERE `+where+` ORDER BY r.created_at DESC, r.id LIMIT `+strconv.Itoa(portfolioRows), *a...)
	if err != nil {
		return nil, fmt.Errorf("btpages: reading the referrals: %w", err)
	}
	type referral struct {
		code, school, mfi, purpose, status string
		edtech                             bool
		amount                             *string
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (referral, error) {
		var x referral
		return x, r.Scan(&x.code, &x.school, &x.mfi, &x.purpose, &x.edtech, &x.amount, &x.status)
	})
	if err != nil {
		return nil, fmt.Errorf("btpages: reading a referral: %w", err)
	}
	columns := []string{"School ID", "School", "MFI", "Purpose", "Requested", "Status"}
	blocks := []*screensv1.PageBlock{panel("MFI referral pipeline", "Edify prepares the school; the MFI independently records its decision.")}
	if len(list) == 0 {
		return append(blocks, emptyTable(columns, "No referrals found", "No MFI referrals are in this scoped pipeline.")), nil
	}
	shown, pager := paged(list, "referrals_page", query)
	out := []*screensv1.PageRow{}
	for _, x := range shown {
		amount, err := ugxOr(x.amount, "—")
		if err != nil {
			return nil, err
		}
		out = append(out, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			{Text: orDash(x.code)}, schoolCell(x.school, x.code, ""), {Text: closedschools.Collapse(x.mfi)},
			{Text: purposeText(x.purpose, x.edtech)}, {Text: amount},
			{Text: btportfolio.Label(referralStatuses, x.status), Tone: "primary", Badge: true},
		}})
	}
	blocks = append(blocks, table(columns, out))
	if pager != nil {
		blocks = append(blocks, pager)
	}
	return blocks, nil
}
