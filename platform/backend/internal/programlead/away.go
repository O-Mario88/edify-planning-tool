package programlead

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/readcache"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Where each country runs its own copy of Edify, this one holds the records
// of one country. The others send their totals through the front door: they
// are read here beside the time they came, and their records stay theirs.

// Others gives what the other countries' copies sent last.
type Others interface {
	Totals(context.Context) ([]frontdoor.Total, error)
}

// away is a country kept in its own copy.
type away struct {
	at     place
	tally  *tally // nil while there are no figures to show
	goals  *float64
	missed string // why there are none
	sent   *time.Time
}

// quietAfter is how old a country's figures may be before the page says that it
// has not been heard from.
const quietAfter = 20 * time.Minute

// elsewhere is whether a country's records are in another copy.
func (s *Service) elsewhere(p place) bool {
	return s.Others != nil && !strings.EqualFold(p.Code, homecountry.Code)
}

// here are the countries whose records are in this copy.
func (s *Service) here(list []place) []place {
	return slices.DeleteFunc(slices.Clone(list), s.elsewhere)
}

// others are the totals of those of the countries kept elsewhere. A country
// with none says why, and is never read as nothing done.
func (s *Service) others(ctx context.Context, list []place, fy string) ([]away, error) {
	out := []away{}
	for _, p := range list {
		if s.elsewhere(p) {
			out = append(out, away{at: p})
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	readcache.Unkept(ctx) // Their next figures would not be noticed here.
	totals, err := s.Others.Totals(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	for i := range out {
		x := &out[i]
		j := slices.IndexFunc(totals, func(t frontdoor.Total) bool { return strings.EqualFold(t.Code, x.at.Code) })
		switch {
		case j < 0 && err != nil:
			x.missed = "Cannot be reached just now"
		case j < 0:
			x.missed = "Not on Edify yet"
		case totals[j].Figures == nil || totals[j].Figures.Program == nil:
			x.missed, x.sent = "Not sent yet", totals[j].Received
		case totals[j].Figures.FY != fy:
			x.missed, x.sent = "No figures sent for FY"+fy, totals[j].Received
		default:
			x.sent = totals[j].Received
			x.tally, x.goals = received(x.at, *totals[j].Figures.Program)
		}
	}
	return out, nil
}

// whole is whether the choices leave a country undivided: a country sends
// its year's totals, which cannot be cut by district, month or priority.
func (f *sieve) whole() bool {
	return !f.ofWork() && f.SubRegion+f.District+f.Lead+f.Owner+f.Cluster+f.Kind+f.Intervention == ""
}

// fields pairs each count sent with where it is kept here.
func fields(t *tally, p *frontdoor.Program) []struct {
	here *int
	sent *int64
} {
	type pair = struct {
		here *int
		sent *int64
	}
	return []pair{{&t.Schools, &p.Schools}, {&t.Core, &p.Core}, {&t.Client, &p.Client}, {&t.Champion, &p.Champion}, {&t.Visited, &p.Visited}, {&t.WithVisit, &p.WithVisit}, {&t.Trained, &p.Trained}, {&t.Clustered, &p.Clustered},
		{&t.Assessed, &p.Assessed}, {&t.Compared, &p.Compared}, {&t.Improved, &p.Improved}, {&t.Declined, &p.Declined}, {&t.CoreSet, &p.CoreSet}, {&t.CoreComplete, &p.CoreComplete}, {&t.OnPace, &p.CoreOnPace}, {&t.Attention, &p.Attention},
		{&t.Expected, &p.Expected}, {&t.Scheduled, &p.Scheduled}, {&t.Due, &p.Due}, {&t.Done, &p.Done}, {&t.DueDone, &p.DueDone}, {&t.OnTime, &p.OnTime}, {&t.Verified, &p.Verified}, {&t.Owed, &p.Owed}, {&t.Overdue, &p.Overdue},
		{&t.Visits, &p.Visits}, {&t.VisitsDone, &p.VisitsDone}, {&t.Trainings, &p.Trainings}, {&t.TrainingsDone, &p.TrainingsDone}, {&t.PartnerDone, &p.PartnerDone},
		{&t.Demand, &p.VisitsRequired}, {&t.Covered, &p.VisitsCovered}, {&t.Unruled, &p.SchoolsWithoutRule}, {&t.NoVisit, &p.SchoolsUnplanned}}
}

func hundredths(v float64) int64 { return int64(math.Round(v * 100)) }

func received(at place, p frontdoor.Program) (*tally, *float64) {
	t := &tally{Key: at.ID, Name: at.Name, sum: float64(p.SSASum) / 100, before: float64(p.SSABefore) / 100, now: float64(p.SSANow) / 100}
	for _, x := range fields(t, &p) {
		*x.here = int(*x.sent)
	}
	if p.PriorityTenths == nil {
		return t, nil
	}
	pct := float64(*p.PriorityTenths) / 10
	return t, &pct
}

// plus adds another country's totals to a whole.
func (t *tally) plus(x *tally) {
	var none frontdoor.Program
	into, from := fields(t, &none), fields(x, &none)
	for i := range into {
		*into[i].here += *from[i].here
	}
	t.sum, t.before, t.now = t.sum+x.sum, t.before+x.before, t.now+x.now
}

// Figures are what this copy sends the region about its own country: counts
// and sums, with nothing that names a person or a school.
func (s *Service) Figures(ctx context.Context) (*frontdoor.Program, error) {
	structure, err := orgstructure.Load(ctx, s.db, s.region.Today())
	if err != nil {
		return nil, err
	}
	r := &reader{Access: &orgstructure.Access{Structure: structure}, q: s.db, today: s.region.Today()}
	fy := schooldirectory.OperationalFY(s.now())
	for _, g := range structure.Regions {
		for _, k := range g.Countries {
			if !strings.EqualFold(k.Code, homecountry.Code) {
				continue
			}
			// Read anew: it is asked for because something was written, and a
			// kept reading may be from before that.
			t, err := s.read(ctx, []string{k.ID}, fy)
			if err != nil {
				return nil, err
			}
			all, _ := t.tallies(&sieve{}, groupings[0])
			p := &frontdoor.Program{SSASum: hundredths(all.sum), SSABefore: hundredths(all.before), SSANow: hundredths(all.now)}
			for _, x := range fields(&all, p) {
				*x.sent = int64(*x.here)
			}
			for _, a := range r.holdersOf(g.ID, k.ID, orgstructure.CD) {
				c, err := s.region.ContractOf(ctx, a, fy)
				if err != nil {
					return nil, err
				}
				if len(c.Rows) > 0 && c.Pct != nil {
					n := int64(math.Round(*c.Pct * 10))
					p.PriorityTenths = &n
				}
				break
			}
			return p, nil
		}
	}
	return nil, nil // Not placed in a region yet: there is nobody to tell.
}

// sentWords is when a country's figures came.
func (x away) sentWords(now time.Time) string {
	if x.sent == nil {
		return ""
	}
	at := x.sent.In(zone)
	words := at.Format("15:04")
	if at.Format(time.DateOnly) != now.In(zone).Format(time.DateOnly) {
		words += " on " + dayWords(at)
	}
	return words
}

// state is where a country's figures stand, in words.
func (x away) state(now time.Time) string {
	switch {
	case x.tally == nil && x.sent == nil:
		return x.missed
	case x.tally == nil:
		return x.missed + ". Last heard from at " + x.sentWords(now)
	case x.sent != nil && now.Sub(*x.sent) > quietAfter:
		return "Not heard from since " + x.sentWords(now) + ". These are its figures then"
	}
	return "Its own figures, as of " + x.sentWords(now)
}

// apart says how the countries kept elsewhere stand on this page: with
// their totals in it, or left out.
func (v *view) apart(counted bool) *screensv1.PageBlock {
	facts := []string{}
	for _, x := range v.away {
		words := x.state(v.now)
		switch {
		case !counted:
			words = "Not in this list. Its records are in its own copy of Edify"
		case x.tally == nil:
			words += ". It is not in the totals"
		case !v.sieve.whole():
			words = "Left out: it sends its whole year, which these choices would divide"
		}
		facts = append(facts, x.at.Name, words+".")
	}
	if len(facts) == 0 {
		return nil
	}
	return panel("Countries with their own copy of Edify", "", factItem(facts...))
}

// gone is what a country's row says in place of figures it did not send.
func (v *view) gone(x away, columns int) *screensv1.PageRow {
	row := regional.RowOf(regional.Cell(x.at.Name))
	for range columns - 2 {
		row.Cells = append(row.Cells, regional.Cell(regional.None))
	}
	words := x.missed
	if x.tally != nil {
		words = "Left out"
	}
	row.Cells = append(row.Cells, regional.Badge(words, "neutral"))
	row.Details = factsOf("Figures", x.state(v.now)).Facts
	return row
}

// awayAt is a country's totals when its records are elsewhere.
func (v *view) awayAt(id string) (away, bool) {
	i := slices.IndexFunc(v.away, func(x away) bool { return x.at.ID == id })
	if i < 0 {
		return away{}, false
	}
	return v.away[i], true
}

// keptAway is what a page of records says when the country chosen keeps its
// own.
func (v *view) keptAway() *screensv1.GetPageResponse {
	name := v.away[0].at.Name
	h := &screensv1.PageHeader{Eyebrow: v.away[0].at.Region.Name, Title: name, Description: "Kept in its own copy of Edify.", BackLabel: name + " in totals", BackHref: countriesPage + "/" + strings.ToLower(v.away[0].at.Code)}
	return answer(h, v.filters(), panel("", "", words("Sign in to Edify and choose "+name+" to read these lists. Its totals are here, under Countries.")))
}

// nations are the countries' tallies, those kept elsewhere among them. A
// country without figures has none: it is in v.away with the reason.
func (v *view) nations(t *tables) (tally, []*tally) {
	all, rows := t.tallies(v.sieve, groupings[0])
	if v.sieve.whole() {
		for _, x := range v.away {
			if x.tally != nil {
				all.plus(x.tally)
				rows = append(rows, x.tally)
			}
		}
	}
	return all, rows
}

// goalsAway is how far the countries kept elsewhere are with their approved
// targets; the targets themselves are read in their own copies.
func (v *view) goalsAway() *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	for _, x := range v.away {
		reached := regional.Cell(regional.None)
		if x.goals != nil {
			reached = shareCell(x.goals)
		}
		rows = append(rows, regional.RowOf(regional.Cell(x.at.Name), reached, regional.Cell(x.state(v.now))))
	}
	if len(rows) == 0 {
		return nil
	}
	return regional.Table("Countries with their own copy of Edify", "", []*screensv1.PageColumn{regional.Col("Country"), regional.Num("Achievement"), regional.Col("Figures")}, rows)
}
