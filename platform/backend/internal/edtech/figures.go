package edtech

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/readcache"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// One country's EdTech figures, worked out in one place for the Home, the
// Countries page, the reports and the front door. A country whose schools are
// in another copy gives them itself; until it does, it has none, which is not
// the same as zero.

// issue is one thing a school may need followed up. The same list is the
// Schools page's filter, the Home's exceptions and a follow-up's subject.
type issue struct {
	// Code is in addresses. Title names it over a number of schools, and Ask is
	// what a follow-up asks for unless its sender writes something else.
	Code, Title, Ask string
	// To is the office that acts.
	To string
	// Days is how long the follow-up is given.
	Days int
	is   func(j regional.Journey, helped bool, today time.Time) bool
}

var issues = []issue{
	{"unused", "Devices not used", "Find out why the devices are not used, and plan the training or repair that puts them to use.", officeCoordinator, 14,
		func(j regional.Journey, _ bool, _ time.Time) bool { return j.UnitsChecked > 0 && !j.Using }},
	{"nosupport", "Core schools not supported this year", "Plan EdTech support for these core schools this year.", officeCoordinator, 14,
		func(j regional.Journey, helped bool, _ time.Time) bool { return j.Type == "core" && !helped }},
	{"untrained", "Devices but no training", "Plan EdTech Foundation Training for these schools.", officeCoordinator, 14,
		func(j regional.Journey, _ bool, _ time.Time) bool { return j.Units > 0 && j.TrainedOn == nil }},
	{"unequipped", "Trained but no devices", "Find out how these schools can get devices: a project, a loan or their own money.", officeCoordinator, 30,
		func(j regional.Journey, _ bool, _ time.Time) bool { return j.TrainedOn != nil && j.Units == 0 }},
	{"integration", "Ready for Integration training", "Plan EdTech Integration Training for these schools.", officeCoordinator, 30,
		func(j regional.Journey, _ bool, _ time.Time) bool { return j.Foundations && !j.Integration }},
	{"unobserved", "Trained, not observed in 90 days", "Observe how the teachers of these schools apply what they learned.", officeCoordinator, 14,
		func(j regional.Journey, _ bool, today time.Time) bool {
			return j.TrainedOn != nil && today.Sub(*j.TrainedOn) > 90*24*time.Hour && (j.ObservedOn == nil || j.ObservedOn.Before(*j.TrainedOn))
		}},
	{"unchecked", "Devices not checked in six months", "Check the devices at these schools and record how many work and how often they are used.", officeCoordinator, 30,
		func(j regional.Journey, _ bool, _ time.Time) bool { return j.Units > 0 && j.UnitsChecked < j.Units }},
	{"safe", "Safe use rules not in place", "Help these schools set rules for safe and wise use before learners go on.", officeCoordinator, 14,
		func(j regional.Journey, _ bool, _ time.Time) bool { return j.SafeUse != nil && *j.SafeUse < 2 }},
	{"power", "No electricity", "Find out what power these schools could use before devices are planned.", officeCoordinator, 30,
		func(j regional.Journey, _ bool, _ time.Time) bool { return j.Power == "no" }},
	{"faults", "Equipment faults not fixed", "Get these faults fixed, and say when each school works again.", officeCoordinator, 14,
		func(j regional.Journey, _ bool, _ time.Time) bool { return j.Faults > 0 }},
}

// at is the issue said of one school.
func (x issue) at() string {
	if x.Code == "nosupport" {
		return "No EdTech support this year"
	}
	return x.Title
}

// outOf is how many schools an issue could touch, and what those schools are.
// Zero is an issue whose whole nobody counts.
func (x issue) outOf(all *frontdoor.EdTech) (int64, string) {
	switch x.Code {
	case "nosupport":
		return all.CoreAssigned, "assigned core"
	case "unused", "untrained", "unchecked", "faults":
		return all.Equipped, "with devices"
	case "unequipped", "integration", "unobserved":
		return all.EverTrained, "trained"
	case "safe", "power":
		return all.Assessed, "assessed"
	}
	return 0, ""
}

func issueOf(code string) (issue, bool) {
	i := slices.IndexFunc(issues, func(x issue) bool { return x.Code == code })
	if i < 0 {
		return issue{}, false
	}
	return issues[i], true
}

// full is whether a core school has the whole minimum this year: assessed,
// Foundations, observed, and a maintenance plan.
func full(j regional.Journey, first time.Time) bool {
	_, missing := minimumParts(j, first)
	return len(missing) == 0
}

// figuresOf works out some countries' figures from this copy's own records.
func (s *Service) figuresOf(ctx context.Context, countries []orgstructure.Country, fy string, today time.Time) (*frontdoor.EdTech, error) {
	ids := orgstructure.IDs(countries)
	m, err := s.region.EdTech(ctx, countries, fy, today)
	if err != nil {
		return nil, err
	}
	helped, err := s.region.Supported(ctx, ids, fy)
	if err != nil {
		return nil, err
	}
	came, err := s.region.EdTechAttendances(ctx, ids, fy)
	if err != nil {
		return nil, err
	}
	schools, err := s.region.Journeys(ctx, ids, today)
	if err != nil {
		return nil, err
	}
	out := &frontdoor.EdTech{FY: fy, Open: int64(m.Open), Core: int64(m.Core), CoreNever: int64(m.NeverAssessed), Unsafe: int64(m.Unsafe), Units: int64(m.Units), UnitsChecked: int64(m.UnitsChecked), UnitsWorking: int64(m.Working),
		CheckDue: int64(m.CheckDue), Faults: int64(m.Faults), Observed: int64(m.Observed), Applying: int64(m.Applying), Loans: int64(m.Loans), LoansEver: int64(m.LoansEver), Lent: m.Lent[homecountry.Currency], LentEver: m.LentEver[homecountry.Currency],
		Other: m.Financed[homecountry.Currency], Compared: int64(m.SSASchools), Issues: map[string]int64{}}
	if m.SSA != nil {
		out.Change = int64(math.Round(*m.SSA * float64(m.SSASchools) * 100))
	}
	for _, n := range came {
		out.Attendances += int64(n)
	}
	has := map[string]bool{}
	for _, x := range helped {
		has[x.ID] = true
		out.Reached++
		out.Learners += int64(x.Learners)
		if x.Trained {
			out.Trained++
		}
	}
	first, _ := regional.YearDays(fy)
	using := map[string]bool{}
	for _, j := range regional.AssignedOnly(schools) {
		tally(out, j, has[j.ID], first, today)
		using[j.ID] = j.Using
	}
	if out.Programs, err = s.programFigures(ctx, ids, fy, today, using); err != nil {
		return nil, err
	}
	targets, err := s.region.EdTechTargets(ctx, countries, fy, today)
	if err != nil {
		return nil, err
	}
	for _, t := range targets {
		if t.Value != nil {
			out.Numbers = append(out.Numbers, frontdoor.EdTechNumber{Code: t.Priority.Code, Target: int64(*t.Value), Done: int64(t.Done), Due: int64(math.Round(t.ToDate * 10))})
		}
	}
	return out, nil
}

// tally counts one school. The stages are counted each by itself: a school may
// have devices and no training, or the other way round.
func tally(out *frontdoor.EdTech, j regional.Journey, helped bool, first, today time.Time) {
	one := func(n *int64, yes bool) {
		if yes {
			*n++
		}
	}
	out.Assigned++
	one(&out.CoreAssigned, j.Type == "core")
	one(&out.AssignedReached, helped)
	one(&out.CoreUsing, j.Type == "core" && j.Using)
	one(&out.Assessed, j.AssessedOn != nil)
	one(&out.Equipped, j.Units > 0)
	one(&out.Ready, j.Working > 0)
	one(&out.EverTrained, j.TrainedOn != nil)
	one(&out.Seen, j.ObservedOn != nil)
	one(&out.Using, j.Using)
	one(&out.Sustained, j.Held && j.Maintained)
	one(&out.CoreFull, j.Type == "core" && full(j, first))
	if j.Using {
		out.UsingLearners += int64(j.Learners)
	}
	for _, x := range issues {
		if x.is(j, helped, today) {
			out.Issues[x.Code]++
		}
	}
}

// programFigures are the training programs' steps this year.
func (s *Service) programFigures(ctx context.Context, countries []string, fy string, today time.Time, using map[string]bool) ([]frontdoor.EdTechProgram, error) {
	list, err := readPrograms(ctx, s.db, countries)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	members, err := membersOf(ctx, s.db, projectsOf(list), "")
	if err != nil {
		return nil, err
	}
	members = slices.DeleteFunc(members, func(m member) bool { return !m.In(fy) })
	if err := looksOf(ctx, s.db, members, today); err != nil {
		return nil, err
	}
	reqs, err := readRequests(ctx, s.db, `r.project_id = ANY($1) AND r.fy = $2 AND r.status IN ('waiting', 'accepted', 'returned') ORDER BY r.id`, projectsOf(list), fy)
	if err != nil {
		return nil, err
	}
	uses, err := usesOf(ctx, s.db, projectsOf(list))
	if err != nil {
		return nil, err
	}
	out := []frontdoor.EdTechProgram{}
	for _, k := range programs {
		if !slices.ContainsFunc(list, func(p running) bool { return p.Code == k.Code }) {
			continue
		}
		x := frontdoor.EdTechProgram{Code: k.Code}
		for _, r := range reqs {
			if r.Program == k.Code {
				x.Submitted++
			}
		}
		for _, m := range members {
			if m.Program != k.Code {
				continue
			}
			for i, n := range map[int]*int64{stepAccepted: &x.Accepted, stepAssigned: &x.Assigned, stepScheduled: &x.Scheduled, stepVerified: &x.Completed, stepFollowed: &x.Followed} {
				if m.Step() >= i {
					*n++
				}
			}
			used := using[m.School]
			if k.Code == "olp" {
				step := onlineStep(m, uses[m.Project+"|"+m.School], today)
				used = step == onlineSteps[2] || step == onlineSteps[3]
			}
			if used {
				x.Using++
			}
		}
		// A school the Project Coordinator put in was never asked for.
		x.Submitted = max(x.Submitted, x.Accepted)
		out = append(out, x)
	}
	return out, nil
}

// CountryFigures are what this copy tells the region of its schools'
// technology: counts and sums, with nothing that names a school or a vendor.
func (s *Service) CountryFigures(ctx context.Context) (*frontdoor.EdTech, error) {
	today := s.region.Today()
	// A country's own copy holds no region: only Uganda's does.
	list, err := rowsOf[orgstructure.Country](ctx, s.db, "reading the country", `SELECT id::text, code, name FROM country_registry.country WHERE code = $1`, homecountry.Code)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return s.figuresOf(ctx, list, fiscal(today), today)
}

// Others gives what the other countries' copies sent last.
type Others interface {
	Totals(context.Context) ([]frontdoor.Total, error)
}

// quietAfter is how long after a country last sent its figures it counts as
// silent: a copy sends them at least every quarter of an hour.
const quietAfter = 20 * time.Minute

// Abroad is what each country kept in its own copy sent, by its code.
func (s *Service) Abroad(ctx context.Context) (map[string]regional.Abroad, error) {
	if s.Others == nil {
		return nil, nil
	}
	readcache.Unkept(ctx) // Their next figures would not be noticed here.
	totals, err := s.Others.Totals(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	structure, failed := orgstructure.Load(ctx, s.db, s.region.Today())
	if failed != nil {
		return nil, failed
	}
	out, now := map[string]regional.Abroad{}, s.now()
	for _, g := range structure.Regions {
		for _, c := range g.Countries {
			if s.region.Kept(c) {
				continue
			}
			i := slices.IndexFunc(totals, func(t frontdoor.Total) bool { return strings.EqualFold(t.Code, c.Code) })
			switch {
			case i < 0 && err != nil:
				out[c.Code] = regional.Abroad{Standing: "Cannot be reached just now"}
			case i < 0:
				out[c.Code] = regional.Abroad{Standing: "Not on Edify yet"}
			default:
				x := totals[i]
				a := regional.Abroad{Standing: "No figures received"}
				if x.Received != nil {
					at := x.Received.In(homecountry.Zone())
					words := at.Format("15:04")
					if at.Format(time.DateOnly) != now.In(homecountry.Zone()).Format(time.DateOnly) {
						words = at.Format("2 Jan")
					}
					a.Standing = "No figures received. Last heard from " + words
					if x.Figures != nil && x.Figures.EdTech != nil {
						a.EdTech, a.Currency, a.Standing = x.Figures.EdTech, x.Figures.Currency, "As of "+words
						if now.Sub(*x.Received) > quietAfter {
							a.Standing = "Not heard from since " + words
						}
					}
				}
				out[c.Code] = a
			}
		}
	}
	return out, nil
}

// nation is a country and its figures; Figures is nil while it sent none, and
// Standing says since when.
type nation struct {
	place
	Figures  *frontdoor.EdTech
	Standing string
}

// nations are the countries chosen, each with its own figures.
func (v *view) nations() ([]nation, error) { return v.s.nations(v.ctx, v.countries, v.fy, v.today) }

func (s *Service) nations(ctx context.Context, countries []place, fy string, today time.Time) ([]nation, error) {
	out, abroad := []nation{}, map[string]regional.Abroad(nil)
	for _, p := range countries {
		if s.region.Kept(p.Country) {
			f, err := s.figuresOf(ctx, []orgstructure.Country{p.Country}, fy, today)
			if err != nil {
				return nil, err
			}
			out = append(out, nation{p, f, "Now"})
			continue
		}
		if abroad == nil {
			var err error
			if abroad, err = s.Abroad(ctx); err != nil {
				return nil, err
			}
		}
		n := nation{place: p, Standing: "No figures received"}
		if a, ok := abroad[p.Code]; ok {
			n.Figures, n.Standing = a.EdTech, a.Standing
		}
		if n.Figures != nil && n.Figures.FY != fy {
			n.Figures, n.Standing = nil, "No figures received for FY"+fy
		}
		out = append(out, n)
	}
	return out, nil
}

// together adds the countries' figures up. Money is left out: it is never
// added across currencies.
func together(list []nation) *frontdoor.EdTech {
	t := &frontdoor.EdTech{Issues: map[string]int64{}}
	for _, n := range list {
		x := n.Figures
		if x == nil {
			continue
		}
		for _, pair := range [][2]*int64{{&t.Open, &x.Open}, {&t.Assigned, &x.Assigned}, {&t.CoreAssigned, &x.CoreAssigned}, {&t.AssignedReached, &x.AssignedReached}, {&t.Core, &x.Core}, {&t.Reached, &x.Reached}, {&t.Learners, &x.Learners}, {&t.Trained, &x.Trained}, {&t.Attendances, &x.Attendances}, {&t.Assessed, &x.Assessed}, {&t.Equipped, &x.Equipped},
			{&t.Ready, &x.Ready}, {&t.EverTrained, &x.EverTrained}, {&t.Seen, &x.Seen}, {&t.Using, &x.Using}, {&t.UsingLearners, &x.UsingLearners}, {&t.CoreUsing, &x.CoreUsing}, {&t.CoreFull, &x.CoreFull}, {&t.CoreNever, &x.CoreNever},
			{&t.Sustained, &x.Sustained}, {&t.Unsafe, &x.Unsafe}, {&t.Units, &x.Units}, {&t.UnitsChecked, &x.UnitsChecked}, {&t.UnitsWorking, &x.UnitsWorking}, {&t.CheckDue, &x.CheckDue}, {&t.Faults, &x.Faults}, {&t.Observed, &x.Observed},
			{&t.Applying, &x.Applying}, {&t.Loans, &x.Loans}, {&t.LoansEver, &x.LoansEver}, {&t.Compared, &x.Compared}, {&t.Change, &x.Change}} {
			*pair[0] += *pair[1]
		}
		for k, n := range x.Issues {
			t.Issues[k] += n
		}
		for _, p := range x.Programs {
			i := slices.IndexFunc(t.Programs, func(q frontdoor.EdTechProgram) bool { return q.Code == p.Code })
			if i < 0 {
				t.Programs = append(t.Programs, p)
				continue
			}
			q := &t.Programs[i]
			q.Submitted, q.Accepted, q.Assigned, q.Scheduled = q.Submitted+p.Submitted, q.Accepted+p.Accepted, q.Assigned+p.Assigned, q.Scheduled+p.Scheduled
			q.Completed, q.Followed, q.Using = q.Completed+p.Completed, q.Followed+p.Followed, q.Using+p.Using
		}
		for _, p := range x.Numbers {
			i := slices.IndexFunc(t.Numbers, func(q frontdoor.EdTechNumber) bool { return q.Code == p.Code })
			if i < 0 {
				t.Numbers = append(t.Numbers, p)
				continue
			}
			q := &t.Numbers[i]
			q.Target, q.Done, q.Due = q.Target+p.Target, q.Done+p.Done, q.Due+p.Due
		}
	}
	return t
}

// absent says which countries are not in a total.
func absent(list []nation) string {
	out := []string{}
	for _, n := range list {
		if n.Figures == nil {
			out = append(out, n.Name+" ("+lower1(n.Standing)+")")
		}
	}
	if len(out) == 0 {
		return ""
	}
	return "Not in these totals: " + strings.Join(out, ", ") + "."
}

// behind are the priorities a country is under 80 per cent of what is due on.
func behind(x *frontdoor.EdTech) []string {
	out := []string{}
	for _, n := range x.Numbers {
		if p, ok := regional.EdTechPriorityOf(n.Code); ok && n.Due >= 5 && float64(n.Done)*10 < float64(n.Due)*behindBelow {
			out = append(out, strings.TrimPrefix(p.Title, "EdTech "))
		}
	}
	return out
}

const behindBelow = 0.8

// program is one program's figures, and whether the country runs it.
func program(x *frontdoor.EdTech, code string) (frontdoor.EdTechProgram, bool) {
	i := slices.IndexFunc(x.Programs, func(p frontdoor.EdTechProgram) bool { return p.Code == code })
	if i < 0 {
		return frontdoor.EdTechProgram{Code: code}, false
	}
	return x.Programs[i], true
}

// numberOf is the year's number behind a priority, and whether there is one.
func numberOf(x *frontdoor.EdTech, code string) (frontdoor.EdTechNumber, bool) {
	i := slices.IndexFunc(x.Numbers, func(p frontdoor.EdTechNumber) bool { return p.Code == code })
	if i < 0 {
		return frontdoor.EdTechNumber{Code: code}, false
	}
	return x.Numbers[i], true
}
