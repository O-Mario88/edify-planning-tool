package regional

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// Purse is one country's money in a year against its work, in its own
// currency.
type Purse struct {
	// Annual is the approved Country Annual Budget; AnnualWaiting one sent to
	// the RVP and not decided.
	Annual, AnnualWaiting int64
	// Owed is what was paid out in advance and is neither accounted for nor
	// returned; Late the part of it out for more than thirty days, held by
	// LateHolders people. Asked is what is asked for and not paid.
	Owed, Late, Asked, Returned int64
	LateHolders                 int
	// Visits, Trainings and Work are what was paid, partners' payments
	// included, for the visits, trainings and all the activities delivered.
	Visits, Trainings, Work int64
	Reserve, ReserveUsed    int64
	ReserveAsked            int
}

// lateAdvance is after how many days an advance not accounted for is late.
const lateAdvance = 30

func (s *Service) purses(ctx context.Context, countries []string, fy string, today time.Time) (map[string]Purse, error) {
	return cached(ctx, s, "purse/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) (map[string]Purse, error) {
		rows, err := s.db.Query(ctx, `WITH `+work+`,
 moved AS (SELECT w.country, w.activity_type, w.status = ANY($3::text[]) AS done, ar.responsible_user_id AS who, ar.status, ar.amount, COALESCE(ar.disbursed_amount, 0) AS paid, COALESCE(ar.reimbursed_amount, 0) AS refunded, COALESCE(ar.returned_amount, 0) AS returned,
   CASE WHEN ar.status IN ('disbursed', 'accountability_pl_pending', 'accountability_pending') THEN GREATEST(COALESCE(ar.disbursed_amount, 0) - COALESCE(ar.accounted_amount, 0) - COALESCE(ar.returned_amount, 0), 0) ELSE 0 END AS owed, ar.disbursed_at
   FROM advance_request ar JOIN work w ON w.id = ar.activity_id),
 adv AS (SELECT country, sum(owed) AS owed, sum(owed) FILTER (WHERE disbursed_at < $6::date - $7::int) AS late, count(DISTINCT who) FILTER (WHERE owed > 0 AND disbursed_at < $6::date - $7::int) AS holders,
   sum(amount) FILTER (WHERE status IN ('confirmed_for_advance', 'submitted_to_accountant') AND paid = 0) AS asked, sum(returned) AS returned,
   sum(paid + refunded - returned) FILTER (WHERE done AND activity_type = ANY($5::text[])) AS visits, sum(paid + refunded - returned) FILTER (WHERE done AND activity_type = ANY($4::text[])) AS trainings, sum(paid + refunded - returned) FILTER (WHERE done) AS worked FROM moved GROUP BY 1),
 pp AS (SELECT w.country, sum(p.amount_paid) FILTER (WHERE w.activity_type = ANY($5::text[])) AS visits, sum(p.amount_paid) FILTER (WHERE w.activity_type = ANY($4::text[])) AS trainings, sum(p.amount_paid) AS worked
   FROM partner_payment p JOIN work w ON w.id = p.activity_id WHERE w.status = ANY($3::text[]) GROUP BY 1),
 yearly AS (SELECT al.country_id::text AS country, sum(b.total_amount) FILTER (WHERE b.status = 'approved_by_rvp') AS annual, sum(b.total_amount) FILTER (WHERE b.status = 'submitted_to_rvp') AS waiting
   FROM country_annual_budget b JOIN country_registry.country_alias al ON al.alias = b.country_id WHERE b.fy = $2 GROUP BY 1),
 kept AS (SELECT al.country_id::text AS country, sum(r.opening_reserve + r.approved_additions + r.cleared_savings_transferred) AS held, sum(r.amount_committed) AS used,
   (SELECT count(*) FROM strategic_reserve_activation x JOIN country_strategic_activity_reserve y ON y.id = x.reserve_id JOIN country_registry.country_alias bl ON bl.alias = y.country WHERE bl.country_id = al.country_id AND y.fy = $2 AND x.status = 'awaiting_rvp') AS asked
   FROM country_strategic_activity_reserve r JOIN country_registry.country_alias al ON al.alias = r.country WHERE r.fy = $2 AND r.status = 'approved' GROUP BY al.country_id)
 SELECT c.id::text, COALESCE(y.annual, 0)::bigint, COALESCE(y.waiting, 0)::bigint, COALESCE(a.owed, 0)::bigint, COALESCE(a.late, 0)::bigint, COALESCE(a.holders, 0), COALESCE(a.asked, 0)::bigint, COALESCE(a.returned, 0)::bigint,
  (COALESCE(a.visits, 0) + COALESCE(p.visits, 0))::bigint, (COALESCE(a.trainings, 0) + COALESCE(p.trainings, 0))::bigint, (COALESCE(a.worked, 0) + COALESCE(p.worked, 0))::bigint, COALESCE(k.held, 0)::bigint, COALESCE(k.used, 0)::bigint, COALESCE(k.asked, 0)
 FROM country_registry.country c LEFT JOIN adv a ON a.country = c.id::text LEFT JOIN pp p ON p.country = c.id::text LEFT JOIN yearly y ON y.country = c.id::text LEFT JOIN kept k ON k.country = c.id::text WHERE c.id::text = ANY($1::text[])`,
			countries, fy, rules.Delivered, rules.Training, rules.Visits, today, lateAdvance)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the countries' money: %w", err)
		}
		out := map[string]Purse{}
		var id string
		var p Purse
		if _, err := pgx.ForEachRow(rows, []any{&id, &p.Annual, &p.AnnualWaiting, &p.Owed, &p.Late, &p.LateHolders, &p.Asked, &p.Returned, &p.Visits, &p.Trainings, &p.Work, &p.Reserve, &p.ReserveUsed, &p.ReserveAsked}, func() error { out[id] = p; return nil }); err != nil {
			return nil, fmt.Errorf("regional: reading the countries' money: %w", err)
		}
		return out, nil
	})
}

// ratio64 is a share of money.
func ratio64(n, total int64) *float64 {
	if total <= 0 {
		return nil
	}
	return ptr(float64(n) / float64(total) * 100)
}

// base is what a country's spending is read against: the annual budget where
// one is approved, else the months approved so far.
func base(m Money, p Purse) (int64, string) {
	if p.Annual > 0 {
		return p.Annual, "of the annual budget"
	}
	return m.Envelope, "of the months approved so far"
}

// delivered is the work spending is read beside: the year's plan where the
// money is the year's, and what was due by today where only months are
// approved.
func delivered(p Purse, w Pulse) (*float64, string) {
	if p.Annual > 0 {
		return w.progress(), "of the year's work"
	}
	return w.execution(), "of the work due by today"
}

// lasts is the day the annual budget runs out at the pace so far; nil when it
// lasts the year, or no pace can be read.
func lasts(m Money, p Purse, fy string, today time.Time) *time.Time {
	past := gone(fy, 0, today)
	if p.Annual <= 0 || m.Paid <= 0 || past < early || past >= 1 {
		return nil
	}
	first, last := yearDays(fy)
	all := last.Sub(first).Hours()/24 + 1
	day := first.AddDate(0, 0, int(all*past*float64(p.Annual)/float64(m.Paid)))
	if !day.Before(last) {
		return nil
	}
	return &day
}

func each(sum int64, n int) string {
	if n <= 0 || sum <= 0 {
		return none
	}
	return big(int64(math.Round(float64(sum) / float64(n))))
}

// budget is what was approved, asked for, paid and accounted for, what the
// work cost, and where money and work do not go together.
func (v *view) budget([]string) (*screensv1.GetPageResponse, error) {
	list, err := v.s.money(v.ctx, v.ids(), v.fy)
	if err != nil {
		return nil, err
	}
	purses, err := v.s.purses(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	pulses, err := v.s.pulses(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	programme, err := v.s.programme(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	main, costs, pace, kept := []*screensv1.PageRow{}, []*screensv1.PageRow{}, []*screensv1.PageRow{}, []*screensv1.PageRow{}
	waiting, holders := 0, 0
	for _, c := range v.countries {
		here := v.at(Root+"/countries/"+strings.ToLower(c.Code), "tab", "finance")
		if v.s.elsewhere(c) {
			main, costs = append(main, blank(link(c.Name, here), 8)), append(costs, blank(link(c.Name, here), 5))
			pace, kept = append(pace, blank(link(c.Name, here), 7)), append(kept, blank(link(c.Name, here), 5))
			continue
		}
		m, p, w, g := list[c.ID], purses[c.ID], pulses[c.ID], programme[c.ID]
		waiting += m.MonthsWaiting
		holders += p.LateHolders
		annual := cell(money(m.Currency, p.Annual))
		switch {
		case p.Annual == 0 && p.AnnualWaiting > 0:
			annual = badge("Waiting for you", "warning")
		case p.Annual == 0:
			annual = cell("Not approved")
		}
		main = append(main, row(link(c.Name, here), annual, cell(money(m.Currency, m.Envelope)), cell(money(m.Currency, m.Requested)), cell(money(m.Currency, m.Paid)), cell(money(m.Currency, m.Accounted)),
			&screensv1.PageCell{Text: money(m.Currency, p.Owed), Tone: map[bool]string{true: "warning"}[p.Late > 0]}, cell(percent(m.use()))))
		costs = append(costs, row(link(c.Name, here), cell(each(p.Work, w.Supported)), cell(each(p.Trainings, int(g.Teachers))), cell(each(p.Visits, g.Visits)), cell(each(p.Work, g.Delivered))))
		of, words := base(m, p)
		spent := ratio64(m.Paid, of)
		end := "Lasts the year"
		tone := ""
		switch day := lasts(m, p, v.fy, v.today); {
		case p.Annual == 0:
			end = "No annual budget"
		case gone(v.fy, 0, v.today) < early:
			end = "Too early to say"
		case day != nil:
			end, tone = "Runs out "+day.Format("2 Jan 2006"), "danger"
		}
		forecast, left := none, none
		if past := gone(v.fy, 0, v.today); past >= early && m.Paid > 0 {
			f := int64(float64(m.Paid) / past)
			forecast = money(m.Currency, f)
			if p.Annual > 0 {
				left = money(m.Currency, p.Annual-f)
			}
		}
		r := row(link(c.Name, here), &screensv1.PageCell{Text: percent(spent)}, cell(percent(w.progress())), cell(percent(w.expected())), cell(forecast), cell(left), &screensv1.PageCell{Text: end, Tone: tone})
		r.Details = []*screensv1.PageFact{{Label: "Spending is read as a share", Value: words}, {Label: "What it says", Value: v.moneyWords(c, m, p, w)}}
		pace = append(pace, r)
		kept = append(kept, row(link(c.Name, here), cell(money(m.Currency, p.Reserve)), cell(money(m.Currency, p.ReserveUsed)), cell(count(p.ReserveAsked)), cell(money(m.Currency, p.Late))))
	}
	envelope, paid, used := sums(list, v.countries)
	usedWords := "Of the months approved"
	if words := outOf(list, v.countries); words != approvedWords {
		usedWords = words
	}
	if envelope == "By country" {
		usedWords = "Mean of the countries' own shares"
	}
	h := v.header("Finance", "What each country was given, asked for, spent and accounted for, and what the work cost. Every country's money is in its own currency and is never added to another's.")
	if v.leads() {
		h.Actions = append(h.Actions, &screensv1.PageAction{Key: "budget", Label: "Approve budgets", Enabled: true, Primary: waiting > 0, Href: "/dashboard?view=operations"})
	}
	own, err := v.spending()
	if err != nil {
		return nil, err
	}
	issues, err := v.issues()
	if err != nil {
		return nil, err
	}
	blocks := append([]*screensv1.PageBlock{v.filters(true)}, own...)
	look := v.issueTable("Money that needs a look", "Money and work go together in every country.", only(issues, "exhausted", "unspent", "ahead", "advances"))
	costly := table("What the work cost", "", []*screensv1.PageColumn{col("Country"), num("Each school supported"), num("Each teacher trained"), num("Each school visit"), num("Each activity delivered")}, costs)
	costly.GetTable().Footnote = "What was paid for delivered activities, partners' payments included and money returned taken off, in the country's own currency. A teacher trained twice counts twice."
	going := table("Spending against the work", "", []*screensv1.PageColumn{col("Country"), num("Spent"), num("Work done"), num("Work due by today"), num("Year's spending at this pace"), num("Left at this pace"), col("Until 30 September")}, pace)
	going.GetTable().Footnote = "The pace is a straight line from the money paid so far: it does not know what is planned for later months. Open a row for what it says."
	return v.answer(h, append(blocks, strip("", metric("Approved so far", envelope, "Months approved, FY"+v.fy, ""), metric("Paid out", paid, "Advances disbursed", ""), metric("Budget used", percent(used), usedWords, ""),
		metric("Waiting for approval", count(waiting), "Monthly budgets with the RVP", ""), metric("Late advances", count(holders), fmt.Sprintf("Staff with one not accounted for after %d days", lateAdvance), "")), look,
		table("Budgets by country", "No country in this region yet.", []*screensv1.PageColumn{col("Country"), num("Annual budget"), num("Approved so far"), num("Requested"), num("Disbursed"), num("Accounted for"), num("Outstanding"), num("Utilization")}, main),
		going, costly,
		table("Reserves and late advances", "", []*screensv1.PageColumn{col("Country"), num("Strategic reserve"), num("Committed"), num("Requests to decide"), num(fmt.Sprintf("Advances over %d days", lateAdvance))}, kept))...), nil
}

// moneyWords is what a country's money and work say together.
func (v *view) moneyWords(c orgstructure.Country, m Money, p Purse, w Pulse) string {
	of, from := base(m, p)
	spent := ratio64(m.Paid, of)
	done, work := delivered(p, w)
	switch {
	case spent == nil || done == nil:
		return "Not enough on record to compare money with work."
	case *spent-*done >= apart:
		return fmt.Sprintf("%s spent %s %s and did %s %s: the work costs more than planned, or was not recorded.", c.Name, percent(spent), from, percent(done), work)
	case *done-*spent >= apart:
		return fmt.Sprintf("%s did %s %s with %s %s: there may be savings, or bills not yet paid.", c.Name, percent(done), work, percent(spent), from)
	}
	return "Money and work go together."
}

// apart is how many points spending and work may differ before it is said.
const apart = 25.0
