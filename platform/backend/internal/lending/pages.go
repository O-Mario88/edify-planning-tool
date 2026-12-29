package lending

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btpages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loanrecords"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans/ledger"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

const (
	addLoan    = "Add loan"
	payLoan    = "Record repayment"
	dueSoonIn  = 7
	recentRows = 5
)

type cell = screensv1.PageCell

func text(words string) *cell         { return &cell{Text: words} }
func number(words string) *cell       { return &cell{Text: words} }
func linked(words, href string) *cell { return &cell{Text: words, Href: href, Strong: true} }
func pill(words, tone string) *cell   { return &cell{Text: words, Tone: tone, Badge: true} }

// chips are the tones of a table's chips, by those of a heading's badges.
var chips = map[string]string{"danger": "none", "warning": "replan", "info": "awaiting", "success": "verified", "neutral": "open"}

func pills(list ...*screensv1.PageBadge) *cell {
	for _, b := range list {
		b.Tone = chips[b.Tone]
	}
	return &cell{Pills: list}
}

func acts(a ...*screensv1.PageAction) *cell {
	for i, x := range a {
		x.Key = "button"
		if i > 0 {
			x.Key = "menu"
		}
	}
	return &cell{Actions: a}
}

func row(cells ...*cell) *screensv1.PageRow { return &screensv1.PageRow{Cells: cells} }

// table is a table whose named columns are figures.
func table(title, empty string, figures []string, headings ...string) *screensv1.PageTable {
	t := pagedraw.Table(title, empty, headings...)
	for _, c := range t.Columns {
		c.Numeric = slices.Contains(figures, c.Label)
	}
	return t
}

func metric(label, value, helper, href, tone string) *screensv1.PageMetric {
	return &screensv1.PageMetric{Label: label, Value: value, Helper: helper, Href: href, Tone: tone}
}

func percent(n int, ok bool) string {
	if !ok {
		return "—"
	}
	return strconv.Itoa(n) + "%"
}

// state are a loan's status and what the app works out about it.
func state(l Loan, on time.Time, role string) []*screensv1.PageBadge {
	tone := map[string]string{active: "info", repaid: "success", defaulted: "danger", processing: "warning", canceled: "neutral"}[l.Status]
	out := []*screensv1.PageBadge{{Text: desk.Upper1(l.Status), Tone: tone}}
	if !seesMoney(role) {
		out = nil
	} else if l.Late() {
		out = append(out, &screensv1.PageBadge{Text: plural(l.DaysLate, "day late", "days late"), Tone: "danger"})
	}
	if l.Salesforce == "returned" && role != roleCCEO {
		out = append(out, &screensv1.PageBadge{Text: "To correct", Tone: "warning"})
	}
	if !lender(role) {
		switch {
		case l.UseCheck == "verified":
			out = append(out, &screensv1.PageBadge{Text: "Use verified", Tone: "success"})
		case l.UseCheck == "awaiting_verification":
			out = append(out, &screensv1.PageBadge{Text: "Use seen", Tone: "info"})
		case l.ToVerify(on):
			out = append(out, &screensv1.PageBadge{Text: "Use to check", Tone: "warning"})
		}
	}
	return out
}

// chip is the one badge of a loan in a table: what asks for something first,
// and how the loan stands when nothing does.
func chip(l Loan, on time.Time, role string) *screensv1.PageBadge {
	all := state(l, on, role)
	for _, tone := range []string{"danger", "warning"} {
		for _, b := range all {
			if b.Tone == tone {
				return b
			}
		}
	}
	return all[0]
}

// next is the one thing a reader does about a loan now.
func next(l Loan, on time.Time, role string) *screensv1.PageAction {
	at := LoansPath + "/" + l.ID
	switch {
	case lender(role) && l.Salesforce == "returned":
		return button("", "Correct", at+"/correct", true)
	case lender(role) && l.Status == processing:
		return button("", "Record payout", addPath+"?loan="+l.ID, false)
	case lender(role) && l.Ledger && (l.Status == active || l.Status == defaulted):
		return button("", "Record payment", LoansPath+"/pay?loan="+l.ID, l.Late())
	case role == roleBTO && l.ForSalesforce():
		return button("", "Confirm", LoansPath+"/salesforce/confirm?loan="+l.ID, true)
	case role == roleBTO && l.Late():
		return button("", "Ask lender", at+"/note", false)
	case role == roleIA && l.toValidate():
		return button("", "Validate", loanrecords.LoanDrawerPath(l.ID), true)
	case (role == roleCCEO || role == rolePL) && l.ToVerify(on):
		return button("", "Record check", at+"/use-check", true)
	}
	return open("Open", at)
}

// toValidate is whether Impact Assessment still has to say that the record is
// right.
func (l Loan) toValidate() bool { return l.Salesforce == "confirmed" && l.Checked == "pending" }

// ── the register ────────────────────────────────────────────────────────────

type view struct {
	key, label string
	has        func(Loan) bool
}

func views(role string, on time.Time) []view {
	is := func(status string) func(Loan) bool { return func(l Loan) bool { return l.Status == status } }
	out := []view{{"", "All", func(Loan) bool { return true }}}
	if role == roleCCEO || role == rolePL {
		return append(out, view{"verify", "To check", func(l Loan) bool { return l.ToVerify(on) }})
	}
	out = append(out, view{active, "Active", is(active)}, view{"overdue", "Overdue", Loan.Late})
	if lender(role) {
		out = append(out, view{"correct", "To correct", func(l Loan) bool { return l.Salesforce == "returned" }})
	} else {
		out = append(out, view{"salesforce", "Salesforce", Loan.ForSalesforce}, view{"verify", "To check", func(l Loan) bool { return l.ToVerify(on) }})
	}
	if role == roleIA {
		out = append(out, view{"validate", "To validate", Loan.toValidate})
	}
	return append(out, view{processing, "Processing", is(processing)}, view{repaid, "Repaid", is(repaid)}, view{defaulted, "Defaulted", is(defaulted)}, view{canceled, "Canceled", is(canceled)})
}

// kept is an address with the page's filters, and one of them changed.
func kept(path string, query url.Values, name, value string) string {
	q := url.Values{}
	for k, v := range query {
		if len(v) > 0 && v[0] != "" && k != "page" {
			q.Set(k, v[0])
		}
	}
	if q.Del(name); value != "" {
		q.Set(name, value)
	}
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

func pick(name, label, all, value string, options [][2]string) *screensv1.PageFilter {
	f := &screensv1.PageFilter{Name: name, Label: label, Value: value, Options: []*screensv1.PageFilterOption{{Label: all}}}
	for _, o := range options {
		f.Options = append(f.Options, &screensv1.PageFilterOption{Value: o[0], Label: o[1]})
	}
	return f
}

func distinct(list []Loan, of func(Loan) [2]string) [][2]string {
	seen := map[string]string{}
	for _, l := range list {
		if x := of(l); x[0] != "" {
			seen[x[0]] = x[1]
		}
	}
	out := [][2]string{}
	for k, v := range seen {
		out = append(out, [2]string{k, v})
	}
	slices.SortFunc(out, func(a, b [2]string) int { return strings.Compare(a[1], b[1]) })
	return out
}

// narrowed are the loans the filters leave.
func narrowed(list []Loan, query url.Values) []Loan {
	words := strings.ToLower(strings.TrimSpace(query.Get("q")))
	return slices.DeleteFunc(slices.Clone(list), func(l Loan) bool {
		if x := query.Get("mfi"); x != "" && l.MfiID != x {
			return true
		}
		if x := query.Get("district"); x != "" && l.District != x {
			return true
		}
		switch query.Get("purpose") {
		case "edtech":
			if !l.EdTech {
				return true
			}
		case "other":
			if l.EdTech {
				return true
			}
		}
		if x := query.Get("report_month"); x != "" && (l.PaidOutOn == nil || l.PaidOutOn.Format("2006-01") != x) {
			return true
		}
		return words != "" && !strings.Contains(strings.ToLower(strings.Join([]string{l.School, l.Code, l.Ref, l.Mfi, l.SalesforceID}, " ")), words)
	})
}

func (s *Service) register(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, error) {
	// An older link opens one loan on the register; the loan has its own page.
	if id := query.Get("open"); id != "" {
		return &screensv1.GetPageResponse{Redirect: LoansPath + "/" + id}, nil
	}
	role, on := p.ActiveRole, today(s.now())
	all, err := Read(ctx, s.pool, p, s.now(), nil)
	if err != nil {
		return nil, err
	}
	list := narrowed(all, query)
	show := query.Get("show")
	tabs := &screensv1.PageLinkTabs{Label: "Loans"}
	chosen := views(role, on)[0]
	for _, v := range views(role, on) {
		n := 0
		for _, l := range list {
			if v.has(l) {
				n++
			}
		}
		if v.key == show {
			chosen = v
		}
		if n > 0 || v.key == "" || v.key == show {
			tabs.Tabs = append(tabs.Tabs, &screensv1.PageLinkTab{Label: fmt.Sprintf("%s (%d)", v.label, n), Href: kept(LoansPath, query, "show", v.key), Active: v.key == show})
		}
	}
	applications := !lender(role)
	if applications {
		tabs.Tabs = append(tabs.Tabs, &screensv1.PageLinkTab{Label: "Applications", Href: LoansPath + "?show=applications", Active: show == "applications"})
	}
	t := Sum(list, on)
	page := &screensv1.GetPageResponse{WebPath: LoansPath, Header: &screensv1.PageHeader{Title: "Loans",
		Description: plural(t.Loans, "loan", "loans") + " to " + plural(t.Schools, "school", "schools")}}
	switch {
	case lender(role):
		page.Header.Title = "My Loans"
		page.Header.Actions = []*screensv1.PageAction{button("add", addLoan, addPath, true), button("pay", payLoan, LoansPath+"/pay", false)}
	case role == roleBTO && t.ForSalesforce > 0:
		page.Header.Actions = []*screensv1.PageAction{button("confirm", "Confirm in Salesforce", LoansPath+"/salesforce/confirm", true)}
	}
	if lender(role) || btportfolio.Holds(p, "businessTransformation.export") {
		page.Header.Actions = append(page.Header.Actions, &screensv1.PageAction{Key: "download", Label: "Download", Enabled: true, Download: true, Href: btpages.LoanExportPath})
	}
	page.Blocks = append(page.Blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: tabs}})
	if applications && show == "applications" {
		blocks, err := s.old.Applications(ctx, p, query)
		page.Blocks = append(page.Blocks, blocks...)
		return page, err
	}
	filters := &screensv1.PageFilters{Hidden: map[string]string{}}
	if show != "" {
		filters.Hidden["show"] = show
	}
	find := "Find school, loan or lender"
	if lender(role) {
		find = "Find school or loan"
	}
	filters.Filters = append(filters.Filters, &screensv1.PageFilter{Name: "q", Label: find, Value: query.Get("q")})
	if lenders := distinct(all, func(l Loan) [2]string { return [2]string{l.MfiID, l.Mfi} }); len(lenders) > 1 {
		filters.Filters = append(filters.Filters, pick("mfi", "Lender", "Every lender", query.Get("mfi"), lenders))
	}
	filters.Filters = append(filters.Filters, pick("district", "District", "Every district", query.Get("district"), distinct(all, func(l Loan) [2]string { return [2]string{l.District, l.District} })),
		pick("purpose", "Purpose", "Every purpose", query.Get("purpose"), [][2]string{{"edtech", "Technology"}, {"other", "Everything else"}}))
	page.Blocks = append(page.Blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Filters{Filters: filters}})
	list = slices.DeleteFunc(list, func(l Loan) bool { return !chosen.has(l) })
	if chosen.key == "overdue" {
		slices.SortStableFunc(list, func(a, b Loan) int { return b.DaysLate - a.DaysLate })
	}
	page.Blocks = append(page.Blocks, pagedraw.Paged(loanTable("", "No loan matches.", list, on, role), query, "page"))
	return page, nil
}

// loanTable is the one table of loans, for every role.
func loanTable(title, empty string, list []Loan, on time.Time, role string) *screensv1.PageTable {
	if !seesMoney(role) {
		t := table(title, empty, nil, "School", "What the loan is for", "Paid out", "State", "")
		for _, l := range list {
			t.Rows = append(t.Rows, row(linked(l.School, LoansPath+"/"+l.ID), text(l.Use), text(day(l.PaidOutOn)), pills(state(l, on, role)...), acts(next(l, on, role))))
		}
		return t
	}
	worth, left := "Loan ("+homecountry.Currency+")", "Principal left"
	columns, sizes := []string{"School", "Lender", worth, left}, []string{worth, left}
	if lender(role) {
		// A lender knows its loans by their numbers; what each was is on its page.
		columns, sizes = []string{"School", "Number", left}, []string{left}
	}
	// The school's name opens the loan: a button is for something to do.
	todo := make([]*screensv1.PageAction, len(list))
	asks := false
	for i, l := range list {
		if do := next(l, on, role); do.Label != "Open" {
			todo[i], asks = do, true
		}
	}
	columns = append(columns, "Next payment", "State")
	if asks {
		columns = append(columns, "")
	}
	t := table(title, empty, sizes, columns...)
	for i, l := range list {
		size, owed := l.Disbursed, desk.Thousands(l.Outstanding.Whole())
		if !l.PaidOut() {
			size, owed = l.Approved, "—"
		}
		due := "—"
		if l.Late() {
			due = desk.Thousands(l.Overdue.Whole()) + " now"
		} else if l.NextDue != nil {
			due = desk.Thousands(l.NextAmount.Whole()) + " on " + near(*l.NextDue, on)
		}
		cells := []*cell{linked(l.School, LoansPath+"/"+l.ID)}
		if lender(role) {
			cells = append(cells, text(l.Ref))
		} else {
			cells = append(cells, text(l.Mfi), number(desk.Thousands(size.Whole())))
		}
		cells = append(cells, number(owed), text(due), pills(chip(l, on, role)))
		if todo[i] != nil {
			cells = append(cells, acts(todo[i]))
		} else if asks {
			cells = append(cells, &cell{})
		}
		x := row(cells...)
		if l.Late() {
			x.Tone = "overdue"
		}
		t.Rows = append(t.Rows, x)
	}
	return t
}

// near is a day without its year when it is less than ten months away.
func near(d, on time.Time) string {
	if d.Before(on.AddDate(0, 10, 0)) {
		return d.Format("2 Jan")
	}
	return d.Format("2 Jan 2006")
}

// reportedOnly says which figures leave some loans out.
func reportedOnly(t Totals) []*screensv1.PageBlock {
	if t.Reported == 0 {
		return nil
	}
	return []*screensv1.PageBlock{pagedraw.Card("", "", pagedraw.Text(plural(t.Reported, "older loan has", "older loans have")+" only the figures the lender typed. They are counted, and their money is left out of these totals.", "warning"))}
}

// ── a lender's Home ─────────────────────────────────────────────────────────

func (s *Service) partnerHome(ctx context.Context, p auth.Principal) (*screensv1.GetPageResponse, error) {
	on := today(s.now())
	list, err := Read(ctx, s.pool, p, s.now(), nil)
	if err != nil {
		return nil, err
	}
	t := Sum(list, on)
	asks, err := s.asks(ctx, p, list)
	if err != nil {
		return nil, err
	}
	first, _, _ := strings.Cut(p.Name, " ")
	page := &screensv1.GetPageResponse{WebPath: PartnerHome, Header: &screensv1.PageHeader{Title: "Hello, " + first,
		Description: map[bool]string{true: "Nothing is waiting for you", false: plural(len(asks), "thing", "things") + " to do"}[len(asks) == 0],
		Actions:     []*screensv1.PageAction{button("add", addLoan, addPath, true), button("pay", payLoan, LoansPath+"/pay", true)}}}
	todo := table("To do", "Nothing is waiting for you.", nil, "School", "What is needed", "By", "")
	for _, a := range asks[:min(len(asks), 8)] {
		by := pill(a.By, a.Tone)
		todo.Rows = append(todo.Rows, row(linked(a.About, a.Link), text(a.What), by, acts(a.Act)))
	}
	if len(asks) > 8 {
		todo.FooterLink = &screensv1.PageLink{Text: "All " + strconv.Itoa(len(asks)), Href: "/todos"}
	}
	page.Blocks = append(page.Blocks, pagedraw.Block(todo),
		pagedraw.Strip("", metric("Active loans", desk.Thousands(int64(t.Active)), "", LoansPath+"?show=active", ""),
			metric("Principal left", short(t.Outstanding), "", LoansPath+"?show=active", ""), metric("Still due this month", short(t.DueThisMonth), "", LoansPath+"?show=active", ""),
			metric("Overdue", short(t.Overdue), plural(t.Late, "loan", "loans"), LoansPath+"?show=overdue", map[bool]string{true: "danger"}[t.Late > 0])))
	page.Blocks = append(page.Blocks, reportedOnly(t)...)
	recent := loanTable("Newest loans", "Your loans will be here. Start with Add loan.", list[:min(len(list), recentRows)], on, p.ActiveRole)
	if len(list) > recentRows {
		recent.FooterLink = &screensv1.PageLink{Text: "All " + desk.Thousands(int64(len(list))) + " loans", Href: LoansPath}
	}
	page.Blocks = append(page.Blocks, pagedraw.Block(recent))
	return page, nil
}

// ── reports ─────────────────────────────────────────────────────────────────

func (s *Service) reports(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, error) {
	on := today(s.now())
	list, err := Read(ctx, s.pool, p, s.now(), nil)
	if err != nil {
		return nil, err
	}
	months := [][2]string{}
	for i := range 24 {
		m := time.Date(on.Year(), on.Month()-time.Month(i), 1, 0, 0, 0, 0, time.UTC)
		months = append(months, [2]string{m.Format("2006-01"), m.Format("January 2006")})
	}
	month, href, title := query.Get("report_month"), btpages.LoanExportPath, "All dates"
	if at := slices.IndexFunc(months, func(m [2]string) bool { return m[0] == month }); at >= 0 {
		href += "?report_month=" + month
		title = months[at][1]
	} else {
		month = ""
	}
	paid := slices.DeleteFunc(narrowed(list, url.Values{"report_month": {month}}), func(l Loan) bool { return !l.PaidOut() })
	made := Sum(paid, on)
	where := ""
	args := []any{idsOf(list)}
	if month != "" {
		where = ` AND to_char(t.value_date, 'YYYY-MM') = $2`
		args = append(args, month)
	}
	var got string
	var payments int
	if err := s.pool.QueryRow(ctx, `SELECT COALESCE(sum(CASE t.kind WHEN 'reversal' THEN -t.amount ELSE t.amount END), 0)::text, count(*) FILTER (WHERE t.kind = 'payment')
FROM bt_repayment_transaction t WHERE t.loan_id = ANY($1)`+where, args...).Scan(&got, &payments); err != nil {
		return nil, fmt.Errorf("lending: totalling the payments: %w", err)
	}
	collected, err := ledger.ParseMoney(got)
	if err != nil {
		return nil, err
	}
	return &screensv1.GetPageResponse{WebPath: ReportsPath, Header: &screensv1.PageHeader{Title: "Reports", Description: "Made from the loans and payments you recorded. There is no monthly form to fill in.",
		Actions: []*screensv1.PageAction{{Key: "download", Label: "Download Excel", Primary: true, Enabled: true, Download: true, Href: href}}},
		Blocks: []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Filters{Filters: &screensv1.PageFilters{Filters: []*screensv1.PageFilter{pick("report_month", "Month", "All dates", month, months)}}}},
			pagedraw.Strip(title, metric("Loans paid out", desk.Thousands(int64(made.Loans)), "", "", ""), metric("Amount paid out", short(made.Disbursed), "", "", ""),
				metric("Payments received", desk.Thousands(int64(payments)), "", "", ""), metric("Amount received", short(collected), "principal, interest and fees", "", ""))}}, nil
}

func idsOf(list []Loan) []string {
	out := make([]string, len(list))
	for i, l := range list {
		out[i] = l.ID
	}
	return out
}

// ── one loan ────────────────────────────────────────────────────────────────

type event struct {
	Dimension, Before, After, Reason, By string
	At                                   time.Time
}

func (s *Service) loan(ctx context.Context, p auth.Principal, id string, query url.Values) (*screensv1.GetPageResponse, error) {
	if !btportfolio.Opens(p.ActiveRole, LoansPath) && p.ActiveRole != rolePL {
		return nil, pagegate.ErrNotAvailable
	}
	l, found, err := s.one(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, pagegate.ErrNotAvailable
	}
	role, on := p.ActiveRole, today(s.now())
	at := LoansPath + "/" + l.ID
	c := &desk.Call{Context: ctx, Person: p, Q: s.pool, Pool: s.pool, Now: s.now().UTC()}
	about := []string{l.Use, l.Mfi, place(l)}
	if seesMoney(role) {
		about = append([]string{"Loan " + l.Ref}, about...)
	}
	page := &screensv1.GetPageResponse{WebPath: at, Header: &screensv1.PageHeader{BackLabel: "Loans", BackHref: LoansPath, Title: l.School, Description: strings.Join(about, " · "), Badges: state(l, on, role)}}
	if role == rolePL {
		page.Header.BackLabel, page.Header.BackHref = "", ""
	}
	add := func(a ...*screensv1.PageAction) { page.Header.Actions = append(page.Header.Actions, a...) }
	first := next(l, on, role)
	if first.Drawer {
		first.Key = "next"
		first.Primary = true
		add(first)
	}
	switch {
	case lender(role):
		if l.Salesforce == "pending" {
			add(button("correct", "Correct", at+"/correct", false))
		}
		add(button("note", "Write to Edify", at+"/note", false))
		if len(changes(l)) > 0 {
			add(button("status", "Change status", at+"/status", false))
		}
	case role == roleBTO:
		if l.ForSalesforce() {
			add(button("back", "Send back", at+"/send-back", false))
		}
		if !l.Late() || l.ForSalesforce() {
			add(button("note", "Ask lender", at+"/note", false))
		}
		if l.ToVerify(on) {
			add(button("check", "Record check", at+"/use-check", false))
		}
	case role == roleIA && l.toValidate(), !btportfolio.Opens(role, LoansPath):
	case l.EdTech && role != roleCCEO:
		add(button("bought", "Devices bought", loanrecords.LoanDrawerPath(l.ID), false))
	}
	if l.Salesforce == "returned" && lender(role) {
		page.Blocks = append(page.Blocks, pagedraw.Card("Edify asks you to correct this loan", "", pagedraw.Text(l.SentBack, "warning")))
	}
	uses, err := usesOf(c, l.ID)
	if err != nil {
		return nil, err
	}
	seen, err := s.seen(c, l, uses, role)
	if err != nil {
		return nil, err
	}
	trained, err := s.training(c, l, role)
	if err != nil {
		return nil, err
	}
	seen = append(seen, trained...)
	if asks(role) {
		if missing, err := s.trainingMissing(c, l); err != nil {
			return nil, err
		} else if missing {
			add(button("train", "Ask for training", asking(aboutEdTech, l.SchoolPK, "", ""), false))
		}
	}
	if !seesMoney(role) {
		page.Blocks = append(page.Blocks, seen...)
		return page, nil
	}
	left := metric("Principal left", short(l.Outstanding), amount(l.PrincipalPaid)+" paid back", "", "")
	if !l.PaidOut() {
		left = metric("Approved", short(l.Approved), "not paid out yet", "", "")
	}
	ahead := metric("Next payment", "None", "", "", "")
	if l.NextDue != nil {
		ahead = metric("Next payment", day(l.NextDue), amount(l.NextAmount), "", "")
	}
	late := metric("Overdue", short(l.Overdue), "", "", "")
	if l.Late() {
		late = metric("Overdue", short(l.Overdue), plural(l.DaysLate, "day", "days"), "", "danger")
	}
	page.Blocks = append(page.Blocks, pagedraw.Strip("", metric("Paid out", short(l.Disbursed), day(l.PaidOutOn), "", ""), left, late, ahead))
	page.Blocks = append(page.Blocks, reportedOnly(Totals{Reported: map[bool]int{true: 1}[l.PaidOut() && !l.Ledger]})...)
	plan, err := s.plan(c, l, on)
	if err != nil {
		return nil, err
	}
	paid, err := s.payments(c, l, role)
	if err != nil {
		return nil, err
	}
	history, err := s.history(c, l)
	if err != nil {
		return nil, err
	}
	record := pagedraw.Card("Record", "", pagedraw.Facts("Lender", l.Mfi, "Loan officer's reference", l.Officer, "Salesforce number", map[bool]string{true: l.SalesforceID, false: map[string]string{"returned": "Sent back to the lender", "pending": "Waiting"}[l.Salesforce]}[l.SalesforceID != ""],
		"School ID", l.Code, "Sub-region", l.Region))
	page.Blocks = append(page.Blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Segments{Segments: &screensv1.PageSegments{Segments: []*screensv1.PageSegment{
		{Label: "Payment plan", Active: true, Blocks: []*screensv1.PageBlock{plan}}, {Label: "Payments received", Blocks: []*screensv1.PageBlock{paid}},
		{Label: map[bool]string{true: "What it paid for, and training", false: "What it paid for"}[len(trained) > 0], Blocks: seen}, {Label: "History", Blocks: []*screensv1.PageBlock{history, record}}}}}})
	return page, nil
}

func (s *Service) plan(c *desk.Call, l Loan, on time.Time) (*screensv1.PageBlock, error) {
	type installment struct {
		Due                              time.Time
		Principal, Interest, Paid, Asked string
	}
	list, err := desk.Rows[installment](c, `SELECT i.due_date, i.principal_due::text, (i.interest_due + i.fee_due)::text,
  COALESCE((SELECT sum(CASE t.kind WHEN 'reversal' THEN -a.amount ELSE a.amount END) FROM bt_repayment_allocation a JOIN bt_repayment_transaction t ON t.id = a.transaction_id WHERE a.installment_id = i.id), 0)::text,
  (i.principal_due + i.interest_due + i.fee_due)::text
FROM bt_loan_repayment_installment i WHERE i.loan_id = $1 AND i.schedule_version = (SELECT max(schedule_version) FROM bt_loan_repayment_installment WHERE loan_id = $1) ORDER BY i.due_date, i.installment_number`, l.ID)
	if err != nil {
		return nil, err
	}
	t := table("", "This loan has no payment plan yet.", []string{"Principal", "Interest and fees", "Paid"}, "Due", "Principal", "Interest and fees", "Paid", "State")
	for _, x := range list {
		m := [4]ledger.Money{}
		for i, raw := range []string{x.Principal, x.Interest, x.Paid, x.Asked} {
			if m[i], err = ledger.ParseMoney(raw); err != nil {
				return nil, err
			}
		}
		words, tone := "Later", "neutral"
		switch {
		case m[2] >= m[3]:
			words, tone = "Paid", "success"
		case x.Due.Before(on):
			words, tone = "Overdue", "danger"
			if m[2] > 0 {
				words = "Part paid, overdue"
			}
		case !x.Due.After(on.AddDate(0, 0, 30)):
			words, tone = "Due soon", "warning"
		}
		t.Rows = append(t.Rows, row(text(day(&x.Due)), number(amount(m[0])), number(amount(m[1])), number(amount(m[2])), pills(&screensv1.PageBadge{Text: words, Tone: tone})))
	}
	return pagedraw.Block(t), nil
}

func (s *Service) payments(c *desk.Call, l Loan, role string) (*screensv1.PageBlock, error) {
	list, err := desk.Rows[payment](c, paymentsSQL+` ORDER BY t.posted_at DESC, t.id`, l.ID)
	if err != nil {
		return nil, err
	}
	t := table("", "No payment is recorded yet.", []string{"Amount"}, "Received", "Amount", "Number", "Recorded by", "")
	for _, x := range list {
		m, err := ledger.ParseMoney(x.Amount)
		if err != nil {
			return nil, err
		}
		what, last := amount(m), &cell{}
		switch {
		case x.Kind == "reversal":
			what, last = "− "+what, text(x.Reason)
		case x.Reversed:
			last = pill("Reversed", "slate")
		case role == roleLender:
			last = acts(button("", "Reverse", LoansPath+"/"+l.ID+"/payments/"+x.ID+"/reverse", false))
		}
		t.Rows = append(t.Rows, row(text(day(&x.On)), number(what), text(x.Reference), text(x.By), last))
	}
	return pagedraw.Block(t), nil
}

// noted is the dimension of the words people leave on a loan.
const noted = "note"

var dimensions = map[string]string{"lifecycle": "Status", "salesforce": "Salesforce", "ia_validation": "Impact Assessment", "repayment": "Repayment", noted: "Message"}

func (s *Service) history(c *desk.Call, l Loan) (*screensv1.PageBlock, error) {
	list, err := desk.Rows[event](c, `SELECT h.dimension, h.previous_value, h.new_value, h.reason, COALESCE(u.name, ''), h.effective_at FROM bt_loan_status_history h LEFT JOIN "user" u ON u.id = h.changed_by
WHERE h.loan_id = $1 ORDER BY h.effective_at DESC, h.id LIMIT 200`, l.ID)
	if err != nil {
		return nil, err
	}
	t := table("", "Nothing has happened yet.", nil, "When", "What", "Words", "By")
	for _, x := range list {
		at := x.At.In(homecountry.Zone())
		what := dimensions[x.Dimension]
		if what == "" {
			what = desk.Upper1(strings.ReplaceAll(x.Dimension, "_", " "))
		}
		if x.Dimension != noted {
			what += ": " + strings.ReplaceAll(x.After, "_", " ")
		}
		t.Rows = append(t.Rows, row(text(day(&at)), text(what), text(x.Reason), text(x.By)))
	}
	return pagedraw.Block(t), nil
}

// seen is what the loan paid for: as the lender reported it, as somebody saw
// it, and as Impact Assessment confirmed it.
func (s *Service) seen(c *desk.Call, l Loan, uses []use, role string) ([]*screensv1.PageBlock, error) {
	type output struct {
		Allocation               string
		Saw, Works, Sure, Worked *int
	}
	list, err := desk.Rows[output](c, `SELECT o.allocation_id, o.reported_quantity, o.reported_operational_quantity, o.verified_quantity, o.verified_operational_quantity
FROM bt_purpose_asset_output o JOIN bt_loan_purpose_allocation a ON a.id = o.allocation_id WHERE a.loan_id = $1`, l.ID)
	if err != nil {
		return nil, err
	}
	n := func(x *int) string {
		if x == nil {
			return "—"
		}
		return desk.Thousands(int64(*x))
	}
	t := table("What it paid for", "The lender has not said what this loan is for.", []string{"Seen", "Working or finished", "Confirmed"}, "Reported by the lender", "Seen", "Working or finished", "Confirmed")
	for _, u := range uses {
		x := output{}
		if i := slices.IndexFunc(list, func(o output) bool { return o.Allocation == u.ID }); i >= 0 {
			x = list[i]
		}
		t.Rows = append(t.Rows, row(text(u.name()), number(n(x.Saw)), number(n(x.Works)), number(n(x.Sure))))
	}
	facts := []string{"Learners when it was paid out", "", "Use check", "Not due yet"}
	var learners *int
	if _, err := c.One(`SELECT learner_count FROM bt_enrolment_snapshot WHERE loan_id = $1 AND kind = 'baseline' ORDER BY as_of_date DESC, created_at DESC LIMIT 1`, []any{l.ID}, &learners); err != nil {
		return nil, err
	}
	facts[1] = n(learners)
	switch {
	case l.UseCheck == "verified":
		facts[3] = "Verified by Impact Assessment"
	case l.UseCheck == "awaiting_verification":
		facts[3] = "Seen at the school, waiting for Impact Assessment"
	case l.UseDue != nil:
		facts[3] = "Due " + day(l.UseDue)
	}
	var notes, by *string
	var when *time.Time
	if _, err := c.One(`SELECT r.notes, u.name, r.updated_at FROM bt_loan_use_result r JOIN bt_loan_verification_requirement q ON q.id = r.requirement_id LEFT JOIN "user" u ON u.id = r.recorded_by WHERE q.loan_id = $1`,
		[]any{l.ID}, &notes, &by, &when); err != nil {
		return nil, err
	}
	if notes != nil && !lender(role) {
		facts = append(facts, "What was seen", *notes)
		if by != nil {
			facts = append(facts, "Seen by", *by+", "+day(when))
		}
	}
	return []*screensv1.PageBlock{pagedraw.Block(t), pagedraw.Card("", "", pagedraw.Facts(facts...))}, nil
}
