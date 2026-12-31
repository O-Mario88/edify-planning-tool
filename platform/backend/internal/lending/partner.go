package lending

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans/ledger"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/meetings"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

// quietAfter is how many days without a payment recorded are worth asking
// about.
const quietAfter = 45

// lending is one lender, with the money it lends from Edify.
type lending struct {
	ID, Name, Contact, Email, Phone     string
	Received, Lent, Own, Left, Awaiting string
	Last                                *time.Time
}

type lenderSums struct {
	lending
	received, lent, own, left, awaiting ledger.Money
}

// lendersSQL reads each lender's money; a deleted loan's is in none of it.
const lendersSQL = `SELECT m.id, m.name, m.contact_name, m.contact_email, m.contact_phone,
  COALESCE((SELECT sum(t.amount) FROM bt_funding_facility_tranche t JOIN bt_funding_facility f ON f.id = t.facility_id WHERE f.mfi_id = m.id AND t.reconciliation_status <> 'awaiting_lender'
    AND NOT EXISTS (SELECT 1 FROM bt_funding_facility_tranche_reversal r WHERE r.tranche_id = t.id)), 0)::text,
  COALESCE((SELECT sum(d.amount) FROM bt_loan_disbursement d JOIN bt_mfi_loan l ON l.id = d.loan_id WHERE l.mfi_id = m.id AND l.deleted_at IS NULL AND d.allocation_id IS NOT NULL
    AND NOT EXISTS (SELECT 1 FROM bt_loan_disbursement_reversal r WHERE r.disbursement_id = d.id)), 0)::text,
  COALESCE((SELECT sum(d.amount) FROM bt_loan_disbursement d JOIN bt_mfi_loan l ON l.id = d.loan_id WHERE l.mfi_id = m.id AND l.deleted_at IS NULL AND d.allocation_id IS NULL
    AND NOT EXISTS (SELECT 1 FROM bt_loan_disbursement_reversal r WHERE r.disbursement_id = d.id)), 0)::text,
  COALESCE((SELECT sum(GREATEST(gateway_loans_ledger.facility_available(f.id, 'original'), 0) + GREATEST(gateway_loans_ledger.facility_available(f.id, 'recovered'), 0)) FROM bt_funding_facility f WHERE f.mfi_id = m.id AND f.status = 'active'), 0)::text,
  COALESCE((SELECT sum(t.amount) FROM bt_funding_facility_tranche t JOIN bt_funding_facility f ON f.id = t.facility_id WHERE f.mfi_id = m.id AND t.reconciliation_status = 'awaiting_lender'), 0)::text,
  (SELECT max(t.posted_at) FROM bt_repayment_transaction t JOIN bt_mfi_loan l ON l.id = t.loan_id WHERE l.mfi_id = m.id AND l.deleted_at IS NULL AND t.kind = 'payment')
FROM bt_mfi_organization m WHERE m.deleted_at IS NULL AND m.active AND ($1::text[] IS NULL OR m.id = ANY($1)) ORDER BY m.name, m.id`

func (s *Service) lenders(ctx context.Context, ids []string) ([]lenderSums, error) {
	rows, err := s.pool.Query(ctx, lendersSQL, ids)
	if err != nil {
		return nil, fmt.Errorf("lending: reading the lenders: %w", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[lending])
	if err != nil {
		return nil, fmt.Errorf("lending: reading the lenders: %w", err)
	}
	out := make([]lenderSums, len(list))
	for i, x := range list {
		out[i].lending = x
		for _, m := range []struct {
			raw string
			to  *ledger.Money
		}{{x.Received, &out[i].received}, {x.Lent, &out[i].lent}, {x.Own, &out[i].own}, {x.Left, &out[i].left}, {x.Awaiting, &out[i].awaiting}} {
			if *m.to, err = ledger.ParseMoney(m.raw); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func (s *Service) partners(ctx context.Context, p auth.Principal) (*screensv1.GetPageResponse, error) {
	on := today(s.now())
	list, err := Read(ctx, s.pool, p, s.now(), nil)
	if err != nil {
		return nil, err
	}
	table, err := s.byLender(ctx, "", list, on)
	if err != nil {
		return nil, err
	}
	return &screensv1.GetPageResponse{WebPath: PartnersPath, Header: &screensv1.PageHeader{Title: "Lending partners"}, Blocks: append(reportedOnly(Sum(list, on)), pagedraw.Block(table))}, nil
}

// byLender sets the lenders side by side.
func (s *Service) byLender(ctx context.Context, title string, list []Loan, on time.Time) (*screensv1.PageTable, error) {
	lenders, err := s.lenders(ctx, nil)
	if err != nil {
		return nil, err
	}
	t := table(title, "No lending partner is on record. The Country Director or an administrator adds one under Partners, as a Loan Partner.", []string{"Active loans", "Paid out", "Principal left", "Collected of what was due", "Late loans", "Overdue", "Left to lend"},
		"Partner", "Active loans", "Paid out", "Principal left", "Collected of what was due", "Late loans", "Overdue", "Left to lend")
	for _, x := range lenders {
		sum := Sum(of(list, x.ID), on)
		late := number(short(sum.Overdue))
		if sum.Late > 0 {
			late.Href, late.Tone = LoansPath+"?show=overdue&mfi="+x.ID, "danger"
		}
		t.Rows = append(t.Rows, row(linked(x.Name, PartnersPath+"/"+x.ID), number(desk.Thousands(int64(sum.Active))), number(short(sum.Disbursed)), number(short(sum.Outstanding)), number(percent(sum.Collected())), number(desk.Thousands(int64(sum.Late))), late, number(short(x.left))))
	}
	return t, nil
}

func of(list []Loan, lender string) []Loan {
	return slices.DeleteFunc(slices.Clone(list), func(l Loan) bool { return l.MfiID != lender })
}

func (s *Service) partner(ctx context.Context, p auth.Principal, id string) (*screensv1.GetPageResponse, error) {
	if lender(p.ActiveRole) {
		own, err := btportfolio.MfiIDs(ctx, s.pool, p.UserID)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(own, id) {
			return nil, pagegate.ErrNotAvailable
		}
	}
	found, err := s.lenders(ctx, []string{id})
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, pagegate.ErrNotAvailable
	}
	x, on := found[0], today(s.now())
	list, err := Read(ctx, s.pool, p, s.now(), func(a *btportfolio.Args) string { return " AND l.mfi_id = " + a.Add(id) })
	if err != nil {
		return nil, err
	}
	t := Sum(list, on)
	at := PartnersPath + "/" + id
	page := &screensv1.GetPageResponse{WebPath: at, Header: &screensv1.PageHeader{Title: x.Name, BackLabel: "Lending partners", BackHref: PartnersPath,
		Description: strings.Join(slices.DeleteFunc([]string{x.Contact, x.Phone, x.Email}, func(w string) bool { return w == "" }), " · ")}}
	if lender(p.ActiveRole) {
		page.Header.BackLabel, page.Header.BackHref = "Home", PartnerHome
	}
	points := agenda(x, list, t, on)
	if p.ActiveRole == roleBTO {
		page.Header.Actions = []*screensv1.PageAction{button("meet", "Plan meeting", meetings.Root+"/plan?lender="+id, true), button("remind", "Send reminder", at+"/remind", false), button("money", "Record money sent", at+"/money", false), button("person", "Add person", at+"/people/add", false)}
	}
	loans := LoansPath + "?mfi=" + id
	page.Blocks = append(page.Blocks, pagedraw.Strip("", metric("Active loans", desk.Thousands(int64(t.Active)), "", loans+"&show=active", ""), metric("Principal left", short(t.Outstanding), "", loans+"&show=active", ""),
		metric("Collected of what was due", percent(t.Collected()), "", "", ""), metric("Overdue", short(t.Overdue), plural(t.Late, "loan", "loans"), loans+"&show=overdue", map[bool]string{true: "danger"}[t.Late > 0])))
	page.Blocks = append(page.Blocks, reportedOnly(t)...)
	sent, err := s.sent(ctx, id, p.ActiveRole)
	if err != nil {
		return nil, err
	}
	if !lender(p.ActiveRole) {
		talk := pagedraw.Table("To talk about", "Nothing is late or waiting.", "Matter", "")
		for _, m := range points {
			talk.Rows = append(talk.Rows, row(text(m.words), acts(open("Open", m.link))))
		}
		page.Blocks = append(page.Blocks, pagedraw.Block(talk))
	}
	money := []string{"Received from Edify", "Lent from it", "Lent from its own money", "Left to lend"}
	sums := table("Money to lend", "", money, append([]string{"Currency"}, money...)...)
	sums.Rows = append(sums.Rows, row(text(homecountry.Currency), number(desk.Thousands(x.received.Whole())), number(desk.Thousands(x.lent.Whole())), number(desk.Thousands(x.own.Whole())), number(desk.Thousands(x.left.Whole()))))
	page.Blocks = append(page.Blocks, pagedraw.Block(sums), pagedraw.Block(sent))
	if p.ActiveRole == roleBTO {
		team, err := s.team(ctx, id)
		if err != nil {
			return nil, err
		}
		page.Blocks = append(page.Blocks, team)
	}
	return page, nil
}

// sent is the money Edify sent a lender, and whether it arrived.
func (s *Service) sent(ctx context.Context, lender, role string) (*screensv1.PageTable, error) {
	rows, err := s.pool.Query(ctx, trancheSQL+`f.mfi_id = $1 ORDER BY t.value_date DESC, t.id`, lender)
	if err != nil {
		return nil, fmt.Errorf("lending: reading the money sent: %w", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[tranche])
	if err != nil {
		return nil, fmt.Errorf("lending: reading the money sent: %w", err)
	}
	t := table("Money sent by Edify", "No money is recorded yet.", []string{"Amount"}, "Sent on", "Amount", "Number", "State", "")
	for _, x := range list {
		m, err := ledger.ParseMoney(x.Amount)
		if err != nil {
			return nil, err
		}
		state, last := pill("Arrived", "emerald"), &cell{}
		switch x.Status {
		case "awaiting_lender":
			state = pill("Waiting for the lender", "amber")
			if role == roleLender {
				last = acts(button("", "Answer", PartnersPath+"/money/"+x.ID+"/answer", true))
			}
		case "disputed":
			state = pill("Did not arrive", "rose")
		case "confirmed":
		default:
			state = pill("Not confirmed", "slate")
		}
		t.Rows = append(t.Rows, row(text(day(&x.On)), number(amount(m)), text(x.Reference), state, last))
	}
	return t, nil
}

// ── what to talk about, and the meeting ─────────────────────────────────────

type matter struct{ words, link string }

// agenda is what a meeting with a lender should settle, from its own loans.
func agenda(x lenderSums, list []Loan, t Totals, on time.Time) []matter {
	out, at := []matter{}, LoansPath+"?mfi="+x.ID
	if t.Late > 0 {
		worst := slices.MaxFunc(list, func(a, b Loan) int { return a.DaysLate - b.DaysLate })
		out = append(out, matter{fmt.Sprintf("%s late, %s in all. The longest is %s, %s.", plural(t.Late, "loan is", "loans are"), amount(t.Overdue), worst.School, plural(worst.DaysLate, "day", "days")), at + "&show=overdue"})
	}
	if t.Active > 0 && (x.Last == nil || on.Sub(*x.Last) > quietAfter*24*time.Hour) {
		words := "No payment has been recorded in the app yet."
		if x.Last != nil {
			words = "No payment has been recorded since " + day(x.Last) + "."
		}
		out = append(out, matter{words, at + "&show=active"})
	}
	back := 0
	for _, l := range list {
		if l.Salesforce == "returned" {
			back++
		}
	}
	if back > 0 {
		out = append(out, matter{plural(back, "loan sent back is", "loans sent back are") + " not corrected yet.", at})
	}
	if x.awaiting > 0 {
		out = append(out, matter{"The lender has not said whether " + amount(x.awaiting) + " from Edify arrived.", PartnersPath + "/" + x.ID})
	}
	if t.ToVerify > 0 {
		out = append(out, matter{plural(t.ToVerify, "loan's use is", "loans' use is") + " not checked at the school yet.", at + "&show=verify"})
	}
	if x.left > 0 {
		out = append(out, matter{amount(x.left) + " of Edify's money is left to lend.", at})
	}
	return out
}

// partnerMeeting is the activity of the catalogue a meeting with a lender is.
const partnerMeeting = "REGIONAL_PARTNER_REVIEW"

// Meeting fills in the form of a meeting with a lender: what there is to
// settle becomes its agenda. The address of a form only carries the lender,
// because an address cannot be long.
func (s *Service) Meeting(c *desk.Call, id string) (url.Values, error) {
	ctx := c.Context
	if c.Person.ActiveRole != roleBTO {
		return nil, desk.Refuse("Only Business Transformation plans a meeting with a lender here.")
	}
	found, err := s.lenders(ctx, []string{id})
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, desk.Refuse("This lender was not found.")
	}
	x := found[0]
	list, err := Read(ctx, s.pool, c.Person, s.now(), func(a *btportfolio.Args) string { return " AND l.mfi_id = " + a.Add(id) })
	if err != nil {
		return nil, err
	}
	on := today(s.now())
	points := agenda(x, list, Sum(list, on), on)
	var item string
	err = s.pool.QueryRow(ctx, `SELECT COALESCE((SELECT id FROM activity_catalogue_item WHERE stable_code = $1 AND status = 'active' LIMIT 1), '')`, partnerMeeting).Scan(&item)
	if err != nil {
		return nil, fmt.Errorf("lending: reading the meeting's activity: %w", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT u.name, u.email FROM bt_mfi_membership b JOIN "user" u ON u.id = b.user_id WHERE b.mfi_id = $1 AND b.active AND b.role = 'admin' AND u.is_active AND u.deleted_at IS NULL ORDER BY u.name LIMIT 5`, x.ID)
	if err != nil {
		return nil, fmt.Errorf("lending: reading who works for the lender: %w", err)
	}
	guests := []string{}
	var name, email string
	if _, err := pgx.ForEachRow(rows, []any{&name, &email}, func() error { guests = append(guests, name+", "+email); return nil }); err != nil {
		return nil, fmt.Errorf("lending: reading who works for the lender: %w", err)
	}
	lines := []string{}
	for i, m := range points {
		lines = append(lines, fmt.Sprintf("%d. %s", i+1, m.words))
	}
	return url.Values{"item": {item}, "title": {"Loan review with " + x.Name}, "purpose": {"Review school loans with " + x.Name}, "agenda": {strings.Join(lines, "\n")}, "guests": {strings.Join(guests, "\n")}}, nil
}
