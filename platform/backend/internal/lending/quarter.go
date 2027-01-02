package lending

import (
	"bytes"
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
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// QuarterPath is the quarter's report for the Regional Vice President. Its
// figures are worked out from the dated records whenever it is opened, so
// nobody compiles them; the officer adds what the figures cannot say.
const QuarterPath = "/business-transformation/quarterly-report"

const (
	roleRVP       = "RegionalVicePresident"
	quarterExport = QuarterPath + "/export"
)

var reportReaders = []string{roleBTO, roleRVP, roleCD}

func (s *Service) quarterOf(query url.Values) (quarter, []quarter) {
	list := quarters(today(s.now()))
	list = list[:len(list)-1] // The last one is only there to compare with.
	i := slices.IndexFunc(list, func(q quarter) bool { return q.key() == query.Get("quarter") })
	return list[max(i, 0)], list
}

// remarks are the officer's own words on a quarter.
type remarks struct {
	Words, By string
	At        time.Time
	Sent      *time.Time
}

func (s *Service) remarksOn(ctx context.Context, q quarter) (*remarks, error) {
	rows, err := s.pool.Query(ctx, `SELECT r.words, COALESCE(u.name, ''), r.written_at, r.sent_at FROM org_structure.lending_report r LEFT JOIN "user" u ON u.id = r.written_by WHERE r.fy = $1 AND r.quarter = $2`, q.FY, q.Q)
	list, err := gather[remarks](rows, err, "the words on the quarter")
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

func share(n, of int64) string {
	if of <= 0 {
		return "—"
	}
	return percent(int(n*100/of), true)
}

// told is a country's quarter in sentences, from its figures only.
func (n nation) told(q quarter) []string {
	x := n.in(q)
	if x == nil {
		return []string{n.Name + ": no figures for this quarter. " + n.standing(time.Now()) + "."}
	}
	out := []string{}
	if x.Loans == 0 {
		out = append(out, n.Name+": no loan was paid out.")
	} else {
		words := fmt.Sprintf("%s: %s of %s in all went to %s", n.Name, plural(int(x.Loans), "loan", "loans"), n.money(x.Value), plural(int(x.Schools), "school", "schools"))
		if x.EdTech > 0 {
			words += fmt.Sprintf(", %d of them for technology", x.EdTech)
		}
		out = append(out, words+".")
	}
	if x.Due > 0 {
		words := fmt.Sprintf("%s of the %s that fell due was paid", share(x.Collected, x.Due), n.money(x.Due))
		if y := n.in(q.before()); y != nil && y.Due > 0 {
			words += ", against " + share(y.Collected, y.Due) + " the quarter before"
		}
		out = append(out, words+".")
	}
	if x.Left > 0 {
		out = append(out, fmt.Sprintf("%s of principal was left at the end, %s of it on loans more than %d days late.", n.money(x.Left), share(x.LongLate, x.Left), lateEnough))
	}
	if x.Trainings > 0 {
		out = append(out, fmt.Sprintf("%s in financial health reached %s.", plural(int(x.Trainings), "training or visit", "trainings and visits"), plural(int(x.SchoolsTrained), "school", "schools")))
	}
	if x.FinanceRose+x.FinanceFell > 0 {
		out = append(out, fmt.Sprintf("Financial health rose at %s and fell at %d.", plural(int(x.FinanceRose), "school", "schools"), x.FinanceFell))
	}
	return out
}

// waits is what still needs attention in a country today.
func (n nation) waits() []string {
	f, out := n.Figures, []string{}
	if f == nil {
		return out
	}
	if f.LongLate > 0 {
		out = append(out, fmt.Sprintf("%s: %s more than %d days late, %s overdue.", n.Name, plural(int(f.LongLate), "loan is", "loans are"), lateEnough, n.money(f.LongLateOverdue)))
	}
	if f.FinanceFalling > 0 {
		out = append(out, fmt.Sprintf("%s: financial health is falling at %s.", n.Name, plural(int(f.FinanceFalling), "school", "schools")))
	}
	if f.Outstanding > 0 {
		out = append(out, fmt.Sprintf("%s: %s a confirmed government requirement not met.", n.Name, plural(int(f.Outstanding), "school has", "schools have")))
	}
	return out
}

func (s *Service) quarterPage(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, error) {
	if !slices.Contains(reportReaders, p.ActiveRole) {
		return nil, pagegate.ErrNotAvailable
	}
	q, choices := s.quarterOf(query)
	from, to := q.days()
	all, err := s.nations(ctx, s.CountryFigures)
	if err != nil {
		return nil, err
	}
	if p.ActiveRole == roleCD {
		all = all[:1]
	}
	shown := all
	if code := query.Get("country"); code != "" {
		i := slices.IndexFunc(all, func(n nation) bool { return n.Code == code })
		if i < 0 {
			return nil, pagegate.ErrNotAvailable
		}
		shown = all[i : i+1]
	}
	said, err := s.remarksOn(ctx, q)
	if err != nil {
		return nil, err
	}
	title := "Quarterly report"
	page := &screensv1.GetPageResponse{WebPath: QuarterPath, Header: &screensv1.PageHeader{Title: title, Description: "Business Transformation, " + q.label()}}
	keep := "?quarter=" + q.key()
	file := keep
	if code := query.Get("country"); code != "" {
		file += "&country=" + url.QueryEscape(code)
	}
	if p.ActiveRole == roleBTO {
		label := "Write summary"
		if said != nil {
			label = "Edit summary"
			page.Header.Actions = append(page.Header.Actions, button("send", map[bool]string{true: "Send again", false: "Send to the RVP"}[said.Sent != nil], QuarterPath+"/send"+keep, said.Sent == nil))
		}
		page.Header.Actions = append(page.Header.Actions, button("write", label, QuarterPath+"/write"+keep, said == nil))
	}
	page.Header.Actions = append(page.Header.Actions, &screensv1.PageAction{Key: "download", Label: "Download", Enabled: true, Download: true, Href: quarterExport + file})
	options := [][2]string{}
	for _, x := range choices {
		options = append(options, [2]string{x.key(), x.label()})
	}
	pickQ := &screensv1.PageFilter{Name: "quarter", Label: "Quarter", Value: q.key()}
	for _, o := range options {
		pickQ.Options = append(pickQ.Options, &screensv1.PageFilterOption{Value: o[0], Label: o[1]})
	}
	filters := &screensv1.PageFilters{Filters: []*screensv1.PageFilter{pickQ}}
	if len(all) > 1 {
		places := [][2]string{}
		for _, n := range all {
			places = append(places, [2]string{n.Code, n.Name})
		}
		filters.Filters = append(filters.Filters, pick("country", "Country", "Every country", query.Get("country"), places))
	}
	page.Blocks = append(page.Blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Filters{Filters: filters}})
	items := []*screensv1.PagePanelItem{}
	if on := today(s.now()); !on.Before(from) && on.Before(to) {
		items = append(items, pagedraw.Text("This quarter runs until "+to.AddDate(0, 0, -1).Format("2 January 2006")+". The figures are up to today.", ""))
	}
	if said != nil {
		items = append(items, pagedraw.Text(said.Words, ""))
		by := "Written by " + said.By + " on " + day(&said.At)
		if said.Sent != nil {
			by += ", sent to the Regional Vice President on " + day(said.Sent)
		}
		items = append(items, pagedraw.Text(by, "muted"))
	}
	for _, n := range shown {
		items = append(items, pagedraw.Text(strings.Join(n.told(q), " "), ""))
	}
	page.Blocks = append(page.Blocks, pagedraw.Card("Summary", "", items...))
	waiting := []*screensv1.PagePanelItem{}
	for _, n := range shown {
		for _, w := range n.waits() {
			waiting = append(waiting, pagedraw.Text(w, ""))
		}
	}
	if len(waiting) > 0 {
		page.Blocks = append(page.Blocks, pagedraw.Card("Needs attention today", "", waiting...))
	}
	if len(shown) > 1 {
		page.Blocks = append(page.Blocks, pagedraw.Block(quarterByCountry(shown, q, s.now())))
	} else {
		page.Blocks = append(page.Blocks, pagedraw.Block(compared(shown[0], q)))
	}
	if shown[0].Home {
		byLender, byUse, err := s.quarterDetail(ctx, q)
		if err != nil {
			return nil, err
		}
		page.Blocks = append(page.Blocks, pagedraw.Block(byLender), pagedraw.Block(byUse))
	}
	return page, nil
}

// quarterByCountry has each country in its own money. Counts are added up;
// money of different countries never is.
func quarterByCountry(list []nation, q quarter, now time.Time) *screensv1.PageTable {
	heads := []string{"Loans paid out", "Value", "Schools", "Collected of due", "Principal left", "Over 30 days late", "Schools helped with finances"}
	t := table("By country", "", heads, append(append([]string{"Country"}, heads...), "Figures")...)
	var sum frontdoor.LendingPeriod
	missing := []string{}
	for _, n := range list {
		x := n.in(q)
		if x == nil {
			missing = append(missing, n.Name)
			r := []*cell{linked(n.Name, QuarterPath+"?quarter="+q.key()+"&country="+n.Code)}
			for range heads {
				r = append(r, number("—"))
			}
			t.Rows = append(t.Rows, row(append(r, text(n.standing(now)))...))
			continue
		}
		sum.Loans, sum.Schools, sum.SchoolsTrained = sum.Loans+x.Loans, sum.Schools+x.Schools, sum.SchoolsTrained+x.SchoolsTrained
		t.Rows = append(t.Rows, row(linked(n.Name, QuarterPath+"?quarter="+q.key()+"&country="+n.Code), number(desk.Thousands(x.Loans)), number(n.money(x.Value)), number(desk.Thousands(x.Schools)), number(share(x.Collected, x.Due)), number(n.money(x.Left)),
			number(share(x.LongLate, x.Left)), number(desk.Thousands(x.SchoolsTrained)), text(n.standing(now))))
	}
	t.Rows = append(t.Rows, row(&cell{Text: "All countries", Strong: true}, number(desk.Thousands(sum.Loans)), number("—"), number(desk.Thousands(sum.Schools)), number("—"), number("—"), number("—"), number(desk.Thousands(sum.SchoolsTrained)), text("")))
	t.Footnote = "Money stays in each country's own currency, so it is not added up."
	if len(missing) > 0 {
		t.Footnote += " Not in the totals: " + strings.Join(missing, ", ") + "."
	}
	return t
}

// compared is one country's quarter beside the one before it.
func compared(n nation, q quarter) *screensv1.PageTable {
	t := table(n.Name, "No figures for this quarter.", []string{q.Q, "Quarter before"}, "Figure", q.Q, "Quarter before")
	x, y := n.in(q), n.in(q.before())
	if x == nil {
		return t
	}
	cash := func(v int64) string { return n.Currency + " " + desk.Thousands(v) }
	add := func(label string, of func(*frontdoor.LendingPeriod) string) {
		was := "—"
		if y != nil {
			was = of(y)
		}
		t.Rows = append(t.Rows, row(text(label), number(of(x)), number(was)))
	}
	whole := func(of func(*frontdoor.LendingPeriod) int64) func(*frontdoor.LendingPeriod) string {
		return func(v *frontdoor.LendingPeriod) string { return desk.Thousands(of(v)) }
	}
	type P = *frontdoor.LendingPeriod
	add("Loans paid out", whole(func(v P) int64 { return v.Loans }))
	add("Value paid out", func(v P) string { return cash(v.Value) })
	add("Schools financed", whole(func(v P) int64 { return v.Schools }))
	add("Loans for technology", whole(func(v P) int64 { return v.EdTech }))
	add("Students in the financed schools, confirmed", whole(func(v P) int64 { return v.Students }))
	add("Fell due", func(v P) string { return cash(v.Due) })
	add("Collected of that", func(v P) string { return cash(v.Collected) + " (" + share(v.Collected, v.Due) + ")" })
	add("Payments made on time", func(v P) string { return fmt.Sprintf("%d of %d", v.OnTime, v.Installments) })
	add("Principal left at the end", func(v P) string { return cash(v.Left) })
	add("Of that, on loans over 30 days late", func(v P) string { return cash(v.LongLate) + " (" + share(v.LongLate, v.Left) + ")" })
	add("Loan use confirmed, of the checks due", func(v P) string { return fmt.Sprintf("%d of %d", v.UseVerified, v.UseDue) })
	add("Loans with a confirmed good result", whole(func(v P) int64 { return v.Positive }))
	add("Financial health trainings and visits held", whole(func(v P) int64 { return v.Trainings }))
	add("Schools helped by them", whole(func(v P) int64 { return v.SchoolsTrained }))
	add("Schools whose financial health rose", whole(func(v P) int64 { return v.FinanceRose }))
	add("Schools whose financial health fell", whole(func(v P) int64 { return v.FinanceFell }))
	add("Government requirements confirmed as met", whole(func(v P) int64 { return v.RequirementsMet }))
	return t
}

// quarterDetail is this country's quarter by lender, and by what the loans
// were for.
func (s *Service) quarterDetail(ctx context.Context, q quarter) (*screensv1.PageTable, *screensv1.PageTable, error) {
	list, err := read(ctx, s.pool, s.now(), "l.deleted_at IS NULL", &btportfolio.Args{})
	if err != nil {
		return nil, nil, err
	}
	heads := []string{"Loans paid out", "Value", "Schools", "Collected of due", "Principal left", "Over 30 days late"}
	t := table("By lender in "+homecountry.Name, "No lender has a loan yet.", heads, append([]string{"Lender"}, heads...)...)
	for _, m := range distinct(list, func(l Loan) [2]string { return [2]string{l.MfiID, l.Mfi} }) {
		x, err := s.period(ctx, idsOf(of(list, m[0])), q, today(s.now()))
		if err != nil {
			return nil, nil, err
		}
		if x.Loans+x.Due+x.Left == 0 {
			continue
		}
		t.Rows = append(t.Rows, row(linked(m[1], PartnersPath+"/"+m[0]), number(desk.Thousands(x.Loans)), number(brief(homecountry.Currency, x.Value)), number(desk.Thousands(x.Schools)), number(share(x.Collected, x.Due)), number(brief(homecountry.Currency, x.Left)), number(share(x.LongLate, x.Left))))
	}
	from, to := q.days()
	u := table("What the loans were for", "No loan was paid out in this quarter.", []string{"Loans", "Schools", "Planned value"}, "Purpose", "Loans", "Schools", "Planned value")
	rows, err := s.pool.Query(ctx, `SELECT p.label, count(DISTINCT l.id)::int, count(DISTINCT l.school_id)::int, COALESCE(sum(COALESCE(a.planned_amount, l.approved_amount)), 0)::bigint
FROM bt_mfi_loan l LEFT JOIN bt_loan_purpose_allocation a ON a.loan_id = l.id JOIN bt_loan_purpose p ON p.id = COALESCE(a.purpose_id, l.purpose_id)
WHERE l.deleted_at IS NULL AND EXISTS (SELECT 1 FROM bt_loan_disbursement d WHERE d.loan_id = l.id AND d.value_date >= $1::date AND d.value_date < $2::date AND NOT EXISTS (SELECT 1 FROM bt_loan_disbursement_reversal r WHERE r.disbursement_id = d.id))
GROUP BY p.id, p.label ORDER BY 4 DESC, 1`, from, to)
	if err != nil {
		return nil, nil, fmt.Errorf("lending: reading what the loans were for: %w", err)
	}
	var label string
	var loans, schools int
	var worth int64
	if _, err := pgx.ForEachRow(rows, []any{&label, &loans, &schools, &worth}, func() error {
		u.Rows = append(u.Rows, row(text(label), number(desk.Thousands(int64(loans))), number(desk.Thousands(int64(schools))), number(brief(homecountry.Currency, worth))))
		return nil
	}); err != nil {
		return nil, nil, fmt.Errorf("lending: reading what the loans were for: %w", err)
	}
	return t, u, nil
}

// QuarterExport is the report as a workbook: what the page shows this reader.
func (s *Service) QuarterExport(ctx context.Context, p auth.Principal, query url.Values) (string, []byte, bool, error) {
	page, err := s.quarterPage(ctx, p, query)
	if err != nil {
		return "", nil, true, err
	}
	words := workbook.Sheet{Title: "Summary", Headers: []string{page.Header.Description}}
	sheets, used := []workbook.Sheet{}, map[string]bool{"summary": true}
	for _, b := range page.Blocks {
		if c := b.GetPanel(); c != nil {
			words.Rows = append(words.Rows, []workbook.Cell{workbook.Text(c.Title)})
			for _, i := range c.Items {
				if t := i.GetText(); t != "" {
					words.Rows = append(words.Rows, []workbook.Cell{workbook.Text(workbook.SpreadsheetText(t))})
				}
			}
		}
		if t := b.GetTable(); t != nil && len(t.Rows) > 0 {
			sheets = append(sheets, regional.SheetOf(t, used))
		}
	}
	var buf bytes.Buffer
	if err := workbook.WriteIn(ctx, &buf, append([]workbook.Sheet{words}, sheets...)); err != nil {
		return "", nil, true, fmt.Errorf("lending: writing the quarter's workbook: %w", err)
	}
	q, _ := s.quarterOf(query)
	return "business-transformation-fy" + strings.ToLower(q.key()) + ".xlsx", buf.Bytes(), true, nil
}

func (s *Service) writeDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	q, _ := s.quarterOf(c.Query)
	said, err := s.remarksOn(c, q)
	if err != nil {
		return nil, err
	}
	words := ""
	if said != nil {
		words = said.Words
	}
	return desk.Form("Summary of "+q.label(), "The figures are written for you. Add what they cannot say: why, and what comes next.", "Save", desk.Area("words", "Your summary", words, true, 4000, "")), nil
}

func (s *Service) write(c *desk.Call) (desk.Answer, error) {
	q, _ := s.quarterOf(c.Query)
	words := c.Values.Text("words")
	if words == "" || len([]rune(words)) > 4000 {
		return desk.Answer{}, desk.Refuse("Write the summary, in 4,000 characters at most.")
	}
	// Changed words were not sent yet.
	if _, err := c.Exec(`INSERT INTO org_structure.lending_report (fy, quarter, words, written_by, written_at) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (fy, quarter) DO UPDATE SET words = EXCLUDED.words, written_by = EXCLUDED.written_by, written_at = EXCLUDED.written_at, sent_at = NULL, sent_by = NULL`, q.FY, q.Q, words, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Saved."}, c.Audit("bt.lending_report.written", "LendingReport", q.key(), nil)
}

func (s *Service) sendDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	q, _ := s.quarterOf(c.Query)
	return desk.Form("Send to the Regional Vice President", q.label(), "Send", desk.Line("They get a notice that opens this report, with your summary at the top.")), nil
}

func (s *Service) send(c *desk.Call) (desk.Answer, error) {
	q, _ := s.quarterOf(c.Query)
	to, err := c.RoleRecipients(roleRVP, c.Person.UserID, "")
	if err != nil {
		return desk.Answer{}, err
	}
	if len(to) == 0 {
		return desk.Answer{}, desk.Refuse("No Regional Vice President has an account here. Download the report instead.")
	}
	n, err := c.Exec(`UPDATE org_structure.lending_report SET sent_at = $3, sent_by = $4 WHERE fy = $1 AND quarter = $2`, q.FY, q.Q, c.Now, c.Person.UserID)
	if err != nil {
		return desk.Answer{}, err
	}
	if n == 0 {
		return desk.Answer{}, desk.Refuse("Write the summary first.")
	}
	if err := c.Audit("bt.lending_report.sent", "LendingReport", q.key(), nil); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Sent to the Regional Vice President."}, c.Trigger(desk.Notice{Event: "bt.lending_report.sent", Category: btCategory, Priority: "normal", Kind: "LendingReport", ID: q.key(), Sender: c.Person.UserID, Title: "Business Transformation report, FY" + q.FY + " " + q.Q, Body: "The quarter's loans, repayment and school support, with a summary."}, to...)
}
