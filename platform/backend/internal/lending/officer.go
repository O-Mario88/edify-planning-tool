package lending

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btpages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
)

// lateEnough is from how many days late the officer steps in: the lender
// follows a payment itself before that.
const lateEnough = 30

// officerHome is the Business Transformation Officer's Home: what waits for
// them, six figures, and the lenders and districts behind those.
func (s *Service) officerHome(ctx context.Context, p auth.Principal) (*screensv1.GetPageResponse, error) {
	on := today(s.now())
	list, err := Read(ctx, s.pool, p, s.now(), nil)
	if err != nil {
		return nil, err
	}
	t := Sum(list, on)
	needs, err := s.officerNeeds(ctx, list, t, on)
	if err != nil {
		return nil, err
	}
	what := pagedraw.Table("What needs you", "Nothing is waiting for you.", "Matter", "Why", "")
	what.Rows = needs
	verified := "—"
	if done := t.UseSeen; done+t.UseDue > 0 {
		verified = strconv.Itoa(done) + " of " + strconv.Itoa(done+t.UseDue)
	}
	lenders, err := s.byLender(ctx, "", list, on)
	if err != nil {
		return nil, err
	}
	seg := &screensv1.PageSegments{Segments: []*screensv1.PageSegment{{Label: "By partner", Active: true, Blocks: []*screensv1.PageBlock{pagedraw.Block(lenders)}},
		{Label: "By district", Blocks: []*screensv1.PageBlock{pagedraw.Block(byDistrict(list, on))}}}}
	countries, err := s.nations(ctx, func(ctx context.Context) (*frontdoor.Lending, error) { return s.figuresNow(ctx, list, on) })
	if err != nil {
		return nil, err
	}
	about := ""
	if len(countries) > 1 {
		// The loans of the others are in their own copies, in their own money.
		about = homecountry.Name + "'s loans. The other countries are under By country"
		what.Rows = append(what.Rows, abroad(countries)...)
		seg.Segments = append([]*screensv1.PageSegment{{Label: "By country", Active: true, Blocks: []*screensv1.PageBlock{pagedraw.Block(byCountry(countries, s.now()))}}}, seg.Segments...)
		seg.Segments[1].Active = false
	}
	page := &screensv1.GetPageResponse{WebPath: OfficerHome, Header: &screensv1.PageHeader{Title: "Business Transformation", Description: about}, Blocks: []*screensv1.PageBlock{pagedraw.Block(what),
		pagedraw.Strip("", metric("Schools financed", desk.Thousands(int64(t.Schools)), plural(t.Loans, "loan", "loans"), LoansPath, ""),
			metric("Principal left", short(t.Outstanding), "", LoansPath+"?show=active", ""), metric("Collected of what was due", percent(t.Collected()), "to date", "", ""),
			metric("Overdue", short(t.Overdue), plural(t.Late, "loan", "loans"), LoansPath+"?show=overdue", map[bool]string{true: "danger"}[t.Late > 0]), metric("Paid out", short(t.Disbursed), "", LoansPath, ""), metric("Use checked at the school", verified, "of those due", LoansPath+"?show=verify", ""))}}
	page.Blocks = append(page.Blocks, reportedOnly(t)...)
	page.Blocks = append(page.Blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Segments{Segments: seg}})
	return page, nil
}

// abroad are the matters of the other countries: one line for each, since
// their records are opened in their own copy.
func abroad(list []nation) []*screensv1.PageRow {
	out := []*screensv1.PageRow{}
	for _, n := range list {
		if n.Home || n.Figures == nil || n.Figures.LongLate == 0 {
			continue
		}
		out = append(out, row(&cell{Text: fmt.Sprintf("%s: %s more than %d days late", n.Name, plural(int(n.Figures.LongLate), "loan is", "loans are"), lateEnough), Strong: true},
			text(n.money(n.Figures.LongLateOverdue)+" overdue. Sign in to Edify and choose "+n.Name+" to see them"), text("")))
	}
	return out
}

// byCountry is every country of the region in its own money.
func byCountry(list []nation, now time.Time) *screensv1.PageTable {
	heads := []string{"Schools", "Active loans", "Paid out", "Principal left", "Collected of due", "Overdue"}
	t := table("", "", heads, append(append([]string{"Country"}, heads...), "Figures")...)
	var schools, active int64
	missing := []string{}
	for _, n := range list {
		f := n.Figures
		if f == nil {
			missing = append(missing, n.Name)
			r := []*cell{{Text: n.Name, Strong: true}}
			for range heads {
				r = append(r, number("—"))
			}
			t.Rows = append(t.Rows, row(append(r, text(n.standing(now)))...))
			continue
		}
		schools, active = schools+f.Schools, active+f.Active
		late := number(n.money(f.Overdue))
		if f.LongLate > 0 {
			late.Tone = "danger"
		}
		t.Rows = append(t.Rows, row(&cell{Text: n.Name, Strong: true}, number(desk.Thousands(f.Schools)), number(desk.Thousands(f.Active)), number(n.money(f.PaidOut)), number(n.money(f.Left)), number(share(f.PaidOfDue, f.DueSoFar)), late, text(n.standing(now))))
	}
	t.Rows = append(t.Rows, row(&cell{Text: "All countries", Strong: true}, number(desk.Thousands(schools)), number(desk.Thousands(active)), number("—"), number("—"), number("—"), number("—"), text("")))
	t.Footnote = "Money stays in each country's own currency, so it is not added up."
	if len(missing) > 0 {
		t.Footnote += " Not in the totals: " + strings.Join(missing, ", ") + "."
	}
	return t
}

// officerNeeds are the matters one person can move today, each with its one
// button.
func (s *Service) officerNeeds(ctx context.Context, list []Loan, t Totals, on time.Time) ([]*screensv1.PageRow, error) {
	out := []*screensv1.PageRow{}
	if t.ForSalesforce > 0 {
		out = append(out, row(linked(plural(t.ForSalesforce, "loan waits", "loans wait")+" for a Salesforce number", LoansPath+"?show=salesforce"), text("Lenders recorded them"), acts(button("", "Confirm", LoansPath+"/salesforce/confirm", true))))
	}
	lenders, err := s.lenders(ctx, nil)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(lenders, func(a, b lenderSums) int { return late(of(list, b.ID)) - late(of(list, a.ID)) })
	for _, x := range lenders {
		mine := of(list, x.ID)
		if n := late(mine); n > 0 {
			sum := Sum(slices.DeleteFunc(mine, func(l Loan) bool { return l.DaysLate <= lateEnough }), on)
			out = append(out, row(linked(x.Name+": "+plural(n, "loan is", "loans are")+" more than "+strconv.Itoa(lateEnough)+" days late", LoansPath+"?show=overdue&mfi="+x.ID), text(amount(sum.Overdue)+" overdue"),
				acts(button("", "Send reminder", PartnersPath+"/"+x.ID+"/remind", false))))
			continue
		}
		if Sum(mine, on).Active > 0 && (x.Last == nil || on.Sub(*x.Last) > quietAfter*24*time.Hour) {
			why := "None is recorded yet"
			if x.Last != nil {
				why = "The last was recorded on " + day(x.Last)
			}
			out = append(out, row(linked(x.Name+": no payment recorded lately", PartnersPath+"/"+x.ID), text(why), acts(button("", "Send reminder", PartnersPath+"/"+x.ID+"/remind", false))))
		}
	}
	answers, err := s.questions(ctx, idsOf(list), false)
	if err != nil {
		return nil, err
	}
	for _, l := range list {
		if words, ok := answers[l.ID]; ok {
			out = append(out, row(linked(l.Mfi+" wrote about "+l.School, LoansPath+"/"+l.ID), text(words), acts(button("", "Reply", LoansPath+"/"+l.ID+"/note", false))))
		}
	}
	if t.UseDue > 0 {
		out = append(out, row(linked(plural(t.UseDue, "loan's use is", "loans' use is")+" not checked at the school", LoansPath+"?show=verify"), text("The check is on the school officer's To-Do list"), acts(open("Open", LoansPath+"?show=verify"))))
	}
	return s.supportNeeds(ctx, out, on)
}

// supportNeeds adds what schools need beside their loans.
func (s *Service) supportNeeds(ctx context.Context, out []*screensv1.PageRow, on time.Time) ([]*screensv1.PageRow, error) {
	money, err := s.finances(ctx, everySchool, on)
	if err != nil {
		return nil, err
	}
	if n := count(money, func(x finance) bool { return x.falling() && x.idle() }); n > 0 {
		out = append(out, row(linked("Financial health is falling at "+plural(n, "school", "schools"), btpages.FinancePath), text("Nobody was asked, and no help is planned"), acts(open("Open", btpages.FinancePath))))
	}
	of, err := s.requirements(ctx)
	if err != nil || len(of) == 0 {
		return out, err
	}
	papers, err := s.papersOf(ctx, everySchool, of, on)
	if err != nil {
		return nil, err
	}
	for _, r := range of {
		n := 0
		for _, x := range papers {
			if a := x.has[r.ID]; a.Checked == "verified" && a.owes(on) && x.asked[r.ID].School == "" {
				n++
			}
		}
		if n > 0 {
			at := btpages.GovernmentPath + "?requirement=" + r.ID
			out = append(out, row(linked(r.Label+" is not met at "+plural(n, "school", "schools"), at), text("Confirmed, and nobody was asked to follow up"), acts(open("Open", at))))
		}
	}
	return out, nil
}

// late is how many loans are late enough for the officer.
func late(list []Loan) int {
	n := 0
	for _, l := range list {
		if l.Late() && l.DaysLate > lateEnough {
			n++
		}
	}
	return n
}

func byDistrict(list []Loan, on time.Time) *screensv1.PageTable {
	t := table("", "No loan is recorded yet.", []string{"Schools", "Active loans", "Paid out", "Principal left", "Overdue"}, "District", "Schools", "Active loans", "Paid out", "Principal left", "Overdue")
	for _, d := range distinct(list, func(l Loan) [2]string { return [2]string{l.District, l.District} }) {
		sum := Sum(slices.DeleteFunc(slices.Clone(list), func(l Loan) bool { return l.District != d[0] }), on)
		t.Rows = append(t.Rows, row(linked(d[0], kept(LoansPath, nil, "district", d[0])), number(desk.Thousands(int64(sum.Schools))), number(desk.Thousands(int64(sum.Active))), number(short(sum.Disbursed)), number(short(sum.Outstanding)), number(short(sum.Overdue))))
	}
	return t
}
