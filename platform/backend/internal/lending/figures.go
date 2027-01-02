package lending

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/readcache"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Each country runs its own copy of Edify, with its own loans in its own
// money. This copy works out its country's figures here, sends them to the
// region, and reads what the other countries sent. Money of two countries is
// never added up.

// quartersSent is how many quarters a country tells about: a year and the one
// before the first of them, so that each can be compared.
const quartersSent = 6

// quarter is one quarter of a financial year.
type quarter struct{ FY, Q string }

func (q quarter) key() string { return q.FY + "-" + q.Q }

func (q quarter) label() string {
	from, to := q.days()
	return fmt.Sprintf("FY%s %s (%s to %s)", q.FY, q.Q, from.Format("Jan"), to.AddDate(0, 0, -1).Format("Jan 2006"))
}

func (q quarter) days() (time.Time, time.Time) {
	return btportfolio.Period(q.FY, btportfolio.Filters{"period_type": "quarter", "quarter": q.Q})
}

// before is the quarter before this one.
func (q quarter) before() quarter {
	n, _ := strconv.Atoi(q.Q[1:])
	if n > 1 {
		return quarter{q.FY, "Q" + strconv.Itoa(n-1)}
	}
	y, _ := strconv.Atoi(q.FY)
	return quarter{strconv.Itoa(y - 1), "Q4"}
}

// quarters are the last ones, the one that a day is in first.
func quarters(on time.Time) []quarter {
	fy := schooldirectory.FYOfDay(on)
	q := quarter{fy, "Q" + strconv.Itoa((int(on.Month())+2)%12/3+1)}
	out := []quarter{}
	for range quartersSent {
		out = append(out, q)
		q = q.before()
	}
	return out
}

// financialTopic picks the activities about a school's finances: by what they
// are for, or by the catalogue's own name.
const financialTopic = `(a.focus_intervention = 'financial_health' OR a.catalogue_item_id IN (SELECT id FROM activity_catalogue_item
  WHERE display_name ILIKE '%financial%' OR display_name ILIKE '%accountant%' OR display_name ILIKE '%accounting%'))`

// delivered are the states of an activity that was held.
var delivered = btportfolio.Rules.Portfolio.DeliveredStatuses

// CountryFigures are what this copy tells the region of its lending: counts
// and sums, with nothing that names a school or a lender.
func (s *Service) CountryFigures(ctx context.Context) (*frontdoor.Lending, error) {
	on := today(s.now())
	list, err := read(ctx, s.pool, s.now(), "l.deleted_at IS NULL", &btportfolio.Args{})
	if err != nil {
		return nil, err
	}
	out, err := s.figuresNow(ctx, list, on)
	if err != nil {
		return nil, err
	}
	ids := idsOf(list)
	if out.Year, err = s.period(ctx, ids, quarter{FY: schooldirectory.FYOfDay(on)}, on); err != nil {
		return nil, err
	}
	for _, q := range quarters(on) {
		x, err := s.period(ctx, ids, q, on)
		if err != nil {
			return nil, err
		}
		out.Quarters = append(out.Quarters, x)
	}
	return out, nil
}

// figuresNow is where the country's loans and schools stand today.
func (s *Service) figuresNow(ctx context.Context, list []Loan, on time.Time) (*frontdoor.Lending, error) {
	t := Sum(list, on)
	out := &frontdoor.Lending{Loans: int64(t.Loans), Schools: int64(t.Schools), Active: int64(t.Active), Late: int64(t.Late), PaidOut: t.Disbursed.Whole(), Left: t.Outstanding.Whole(),
		Overdue: t.Overdue.Whole(), DueSoFar: t.DueSoFar.Whole(), PaidOfDue: t.PaidOfDue.Whole()}
	for _, l := range list {
		if l.Status == defaulted {
			out.Defaulted++
		}
		if l.PaidOut() && l.Checked == "pending" {
			out.ToValidate++
		}
		if l.Late() && l.DaysLate > lateEnough {
			out.LongLate++
			out.LongLateOverdue += l.Overdue.Whole()
		}
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM bt_mfi_organization WHERE active AND deleted_at IS NULL`).Scan(&out.Partners); err != nil {
		return nil, fmt.Errorf("lending: counting the partners: %w", err)
	}
	money, err := s.finances(ctx, everySchool, on)
	if err != nil {
		return nil, err
	}
	for _, x := range money {
		if x.falling() {
			out.FinanceFalling++
		}
		if x.weak() {
			out.FinanceWeak++
		}
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(DISTINCT c.school_id) FROM bt_school_compliance_assessment a JOIN bt_case c ON c.id = a.case_id JOIN bt_compliance_requirement q ON q.id = a.requirement_id AND q.active
 JOIN school s ON s.id = c.school_id AND s.deleted_at IS NULL WHERE a.ia_status = 'verified' AND `+owing, on).Scan(&out.Outstanding); err != nil {
		return nil, fmt.Errorf("lending: counting the requirements: %w", err)
	}
	return out, nil
}

// period is what happened with these loans, and in the support beside them,
// in one quarter, or in the whole year when no quarter is named.
func (s *Service) period(ctx context.Context, ids []string, q quarter, on time.Time) (frontdoor.LendingPeriod, error) {
	out := frontdoor.LendingPeriod{FY: q.FY, Quarter: q.Q}
	f := btportfolio.Filters{}
	if q.Q != "" {
		f["period_type"], f["quarter"] = "quarter", q.Q
	}
	m, err := btportfolio.MetricsOf(ctx, s.pool, ids, q.FY, f, s.now())
	if err != nil {
		return out, err
	}
	out.Loans, out.Value, out.Schools, out.EdTech, out.Students = int64(m.LoansDisbursed), m.ValueDisbursed.Whole(), int64(m.SchoolsImpacted), int64(m.EdtechLoans), int64(m.StudentsReached)
	out.Due, out.Collected, out.Installments, out.OnTime = m.AmountDue.Whole(), m.AmountCollected.Whole(), int64(m.InstallmentsDue), int64(m.InstallmentsOnTime)
	out.Left, out.LongLate = m.Outstanding.Whole(), m.PAR30.Whole()
	from, to := btportfolio.Period(q.FY, f)
	if err := s.pool.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM bt_loan_verification_requirement WHERE loan_id = ANY($1) AND due_date >= $2::date AND due_date < $3::date AND due_date <= $4::date),
 (SELECT count(*) FROM bt_loan_verification_requirement WHERE loan_id = ANY($1) AND due_date >= $2::date AND due_date < $3::date AND due_date <= $4::date AND status = 'verified'),
 (SELECT count(DISTINCT loan_id) FROM bt_loan_impact_assessment WHERE loan_id = ANY($1) AND ia_status = 'verified' AND classification = ANY($5) AND updated_at >= $2 AND updated_at < $3)`,
		ids, from, to, on, btportfolio.Rules.PositiveImpact).Scan(&out.UseDue, &out.UseVerified, &out.Positive); err != nil {
		return out, fmt.Errorf("lending: counting the checks of a quarter: %w", err)
	}
	if err := s.pool.QueryRow(ctx, `WITH held AS (SELECT a.id, a.school_id, a.attended_school_ids FROM activity a WHERE a.deleted_at IS NULL AND a.status = ANY($3) AND `+financialTopic+`
   AND COALESCE(a.actual_delivery_date, a.planned_date) >= $1::date AND COALESCE(a.actual_delivery_date, a.planned_date) < $2::date),
 scored AS (SELECT r.school_id, r.date_of_ssa, c.score, lag(c.score) OVER (PARTITION BY r.school_id ORDER BY r.date_of_ssa, r.id) AS was
   FROM ssa_record r JOIN ssa_score c ON c.ssa_record_id = r.id AND c.intervention = 'financial_health' WHERE r.deleted_at IS NULL AND r.verification_status = 'confirmed')
SELECT (SELECT count(*) FROM held), (SELECT count(DISTINCT x) FROM held, LATERAL (SELECT school_id AS x UNION SELECT unnest(attended_school_ids)) u WHERE x IS NOT NULL),
 (SELECT count(DISTINCT school_id) FROM scored WHERE date_of_ssa >= $1 AND date_of_ssa < $2 AND score - was >= 1),
 (SELECT count(DISTINCT school_id) FROM scored WHERE date_of_ssa >= $1 AND date_of_ssa < $2 AND was - score >= 1),
 (SELECT count(*) FROM bt_school_compliance_assessment WHERE status = 'compliant' AND ia_status = 'verified' AND ia_verified_at >= $1 AND ia_verified_at < $2)`, from, to, delivered).
		Scan(&out.Trainings, &out.SchoolsTrained, &out.FinanceRose, &out.FinanceFell, &out.RequirementsMet); err != nil {
		return out, fmt.Errorf("lending: counting the support of a quarter: %w", err)
	}
	return out, nil
}

// Others gives what the other countries' copies sent last.
type Others interface {
	Totals(context.Context) ([]frontdoor.Total, error)
}

// nation is one country of the reader's region with its lending figures.
type nation struct {
	Code, Name, Currency string
	Home                 bool
	Figures              *frontdoor.Lending // nil while there are none to show
	Missed               string             // why there are none
	Sent                 *time.Time
}

func (n nation) money(whole int64) string { return brief(n.Currency, whole) }

// standing is where a country's figures come from, in words.
func (n nation) standing(now time.Time) string {
	switch {
	case n.Home:
		return "This copy, now"
	case n.Figures == nil && n.Sent == nil:
		return n.Missed
	}
	at := n.Sent.In(homecountry.Zone())
	words := at.Format("15:04")
	if at.Format(time.DateOnly) != now.In(homecountry.Zone()).Format(time.DateOnly) {
		words += " on " + day(&at)
	}
	switch {
	case n.Figures == nil:
		return n.Missed + ". Last heard from at " + words
	case now.Sub(*n.Sent) > 20*time.Minute:
		return "Not heard from since " + words
	}
	return "As of " + words
}

// nations are the countries of this country's region: this one from its own
// records, the others from what they sent. A country with nothing sent says
// so, and is never read as one without loans. home works out this one's.
func (s *Service) nations(ctx context.Context, home func(context.Context) (*frontdoor.Lending, error)) ([]nation, error) {
	mine := nation{Code: homecountry.Code, Name: homecountry.Name, Currency: homecountry.Currency, Home: true}
	var err error
	if mine.Figures, err = home(ctx); err != nil {
		return nil, err
	}
	out := []nation{mine}
	if s.Others == nil {
		return out, nil
	}
	structure, err := orgstructure.Load(ctx, s.pool, today(s.now()))
	if err != nil {
		return nil, err
	}
	var near []orgstructure.Country
	for _, g := range structure.Regions {
		if slices.ContainsFunc(g.Countries, func(c orgstructure.Country) bool { return strings.EqualFold(c.Code, homecountry.Code) }) {
			near = g.Countries
		}
	}
	if len(near) < 2 {
		return out, nil
	}
	readcache.Unkept(ctx) // Their next figures would not be noticed here.
	totals, err := s.Others.Totals(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	for _, c := range near {
		if strings.EqualFold(c.Code, homecountry.Code) {
			continue
		}
		n := nation{Code: c.Code, Name: c.Name}
		i := slices.IndexFunc(totals, func(t frontdoor.Total) bool { return strings.EqualFold(t.Code, c.Code) })
		switch {
		case i < 0 && err != nil:
			n.Missed = "Cannot be reached just now"
		case i < 0:
			n.Missed = "Not on Edify yet"
		case totals[i].Figures == nil || totals[i].Figures.Lending == nil:
			n.Missed, n.Sent = "Not sent yet", totals[i].Received
		default:
			n.Figures, n.Sent, n.Currency = totals[i].Figures.Lending, totals[i].Received, totals[i].Figures.Currency
		}
		out = append(out, n)
	}
	return out, nil
}

// Abroad is a country kept in its own copy: its figures for the year so far,
// its currency, and in words when they came or why there are none.
func (s *Service) Abroad(ctx context.Context) (map[string]regional.Abroad, error) {
	list, err := s.nations(ctx, func(context.Context) (*frontdoor.Lending, error) { return nil, nil })
	if err != nil {
		return nil, err
	}
	out := map[string]regional.Abroad{}
	for _, n := range list[1:] {
		out[n.Code] = regional.Abroad{Lending: n.Figures, Currency: n.Currency, Standing: n.standing(s.now())}
	}
	return out, nil
}

// in is a country's figures for one quarter, or nil when it sent none.
func (n nation) in(q quarter) *frontdoor.LendingPeriod {
	if n.Figures == nil {
		return nil
	}
	for i := range n.Figures.Quarters {
		if x := &n.Figures.Quarters[i]; x.FY == q.FY && x.Quarter == q.Q {
			return x
		}
	}
	return nil
}

// everySchool is the reach of a figure that is about the whole country.
var everySchool = func(*btportfolio.Args) string { return "TRUE" }

// schoolsOf is the reader's schools as a condition on school s.
func (s *Service) schoolsOf(ctx context.Context, p auth.Principal) (func(*btportfolio.Args) string, error) {
	if btportfolio.UgandaWide(p.ActiveRole) {
		return everySchool, nil
	}
	scope, err := schooldirectory.ResolveScope(ctx, s.pool, p, s.now())
	if err != nil {
		return nil, fmt.Errorf("lending: reading the reader's schools: %w", err)
	}
	ids := scope.SchoolIDs
	if ids == nil || scope.SummaryOnly {
		ids = []string{}
	}
	return func(a *btportfolio.Args) string { return "s.id = ANY(" + a.Add(ids) + ")" }, nil
}

func gather[T any](rows pgx.Rows, err error, what string) ([]T, error) {
	if err == nil {
		var out []T
		if out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[T]); err == nil {
			return out, nil
		}
	}
	return nil, fmt.Errorf("lending: reading %s: %w", what, err)
}
