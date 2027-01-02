package regional

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/learnerstate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Early warnings: what the figures show before it is a failure. Each is one
// kind of problem in one country, or in one person's work, so that a bad week
// is one line and never fifty. What waits for the person who reads it is on
// their To-Do and is not repeated here.

// Issue is one of them.
type Issue struct {
	Key     string
	Country orgstructure.Country
	// Owner answers for it; empty where the position is vacant.
	Owner orgstructure.Appointment
	Grave bool
	// Bad is whether it is one today. A figure read again later may not be.
	Bad bool
	// What happened, why it matters, the figures behind it, and what to do.
	What, Why, Data, Action string
	// Ask is what the follow-up says.
	Ask string
	// Now is the figure and Wanted the one to reach; Higher is whether more is
	// better.
	Now, Wanted *float64
	Unit        string
	Higher      bool
	Page        string
	// Days are how long the answer may take.
	Days int
	// Asked is the follow-up already open about it.
	Asked *Asked
}

// Asked is an open follow-up about an issue.
type Asked struct {
	Task, Who, Status string
	Due               time.Time
}

// issueNames are the kinds, in the order they are read.
var issueNames = desk.Choices{{"behind", "Implementation"}, {"planning", "Planning"}, {"priority", "Priorities"}, {"ssa", "School improvement"}, {"exhausted", "Budget running out"}, {"ahead", "Spending ahead of work"},
	{"unspent", "Low use of budget"}, {"advances", "Advances not accounted for"}, {"partners", "Partners"}, {"workload", "Staff workload"}, {"loans", "Loan portfolio"}, {"edtech", "Technology not used"},
	{"dropout", "Online learning"}, {"report", "Reports"}, {"data", "Data quality"}}

// IssueName is a kind's words.
func IssueName(key string) string { return issueNames.Label(key) }

func only(list []Issue, keys ...string) []Issue {
	out := []Issue{}
	for _, x := range list {
		if slices.Contains(keys, x.Key) {
			out = append(out, x)
		}
	}
	return out
}

// The figures a warning needs behind it, so that a handful of records never
// raises one.
const fewWork, fewSchools, fewLearners, fewTeachers = 5, 5, 10, 10

// solved is whether a figure reached what was wanted.
func solved(now, wanted *float64, higher bool) bool {
	if now == nil || wanted == nil {
		return false
	}
	a, b := math.Round(*now*100), math.Round(*wanted*100)
	return higher && a >= b || !higher && a <= b
}

// issues are the region's problems today, the gravest first.
func (v *view) issues() ([]Issue, error) {
	all, err := v.readings()
	if err != nil {
		return nil, err
	}
	out := slices.DeleteFunc(all, func(x Issue) bool { return !x.Bad })
	asked, err := v.asked()
	if err != nil {
		return nil, err
	}
	for i, x := range out {
		for _, a := range asked {
			if a.Issue == x.Key && a.Country == x.Country.ID && (a.Assignee == x.Owner.UserID || x.Key != "priority" && x.Key != "report") {
				out[i].Asked = &a.Asked
				break
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Issue) int {
		n := func(x Issue) int {
			w := 0
			if !x.Grave {
				w++
			}
			if x.Asked != nil {
				w += 2
			}
			return w
		}
		return n(a) - n(b)
	})
	return out, nil
}

type askedLine struct {
	Asked
	Issue, Country, Assignee string
}

func (v *view) asked() ([]askedLine, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT x.id, COALESCE(u.name, ''), x.status, x.due_date, g.issue, COALESCE(g.country_id::text, ''), x.assignee_id FROM org_structure.gap g JOIN org_structure.task t ON t.task_id = g.task_id
 JOIN hr_extra_assignment x ON x.id = g.task_id LEFT JOIN "user" u ON u.id = x.assignee_id WHERE t.region_id::text = $1 AND (x.status NOT IN ('verified', 'cancelled') OR g.outcome = 'watching') ORDER BY x.created_at DESC, x.id`, v.region.ID)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the open follow-ups: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (askedLine, error) {
		var x askedLine
		return x, r.Scan(&x.Task, &x.Who, &x.Status, &x.Due, &x.Issue, &x.Country, &x.Assignee)
	})
}

// holder is who holds a position for a country, or in the region.
func (v *view) holder(position string, c orgstructure.Country) orgstructure.Appointment {
	for _, a := range v.Structure.Reports(v.region.ID) {
		if a.Position.Key == position && a.Working && (c.ID == "" || a.Position.Scope == orgstructure.ScopeRegion || slices.Contains(a.Countries, c)) {
			return a
		}
	}
	return orgstructure.Appointment{}
}

// adoption is how far a country's teachers use the technology they have.
type adoption struct {
	Units, Seen, Applying, Trained, Using int
}

// use is the share of teachers who use it: those seen applying it in class,
// or, where too few were seen, those using it at a check among those trained
// on it.
func (a adoption) use() (*float64, string) {
	if a.Seen >= fewTeachers {
		return share(a.Applying, a.Seen), of(a.Applying, a.Seen) + " teachers seen in class apply it"
	}
	if a.Trained >= fewTeachers {
		return share(min(a.Using, a.Trained), a.Trained), of(min(a.Using, a.Trained), a.Trained) + " teachers trained on it use it, at the last checks"
	}
	return nil, ""
}

func (s *Service) adoptions(ctx context.Context, countries []string, fy string) (map[string]adoption, error) {
	return cached(ctx, s, "adoption/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) (map[string]adoption, error) {
		first, last := yearDays(fy)
		rows, err := s.db.Query(ctx, `WITH `+placed+`,
 kit AS (SELECT p.country, d.id, d.quantity, COALESCE(d.teachers_trained, 0) AS trained FROM impact_edtech_deployment d JOIN placed p ON p.id = d.school_id AND NOT p.closed WHERE d.deleted_at IS NULL AND d.verification_status = 'confirmed' AND d.asset_type IN `+DevicesSQL+`),
 looked AS (SELECT DISTINCT ON (k.deployment_id) k.deployment_id, COALESCE(k.teachers_using, 0) AS teachers FROM impact_edtech_check k WHERE k.deleted_at IS NULL AND k.verification_status = 'confirmed' ORDER BY k.deployment_id, k.checked_on DESC, k.id),
 seen AS (SELECT p.country, sum(o.observed) AS seen, sum(o.applying) AS applying FROM edtech.observation o JOIN placed p ON p.id = o.school_id WHERE o.status = 'confirmed' AND o.observed_on BETWEEN $2::date AND $3::date GROUP BY 1)
 SELECT c.id::text, COALESCE((SELECT sum(quantity) FROM kit WHERE country = c.id::text), 0)::int, COALESCE((SELECT sum(seen) FROM seen WHERE country = c.id::text), 0)::int, COALESCE((SELECT sum(applying) FROM seen WHERE country = c.id::text), 0)::int,
  COALESCE((SELECT sum(k.trained) FROM kit k JOIN looked l ON l.deployment_id = k.id WHERE k.country = c.id::text), 0)::int, COALESCE((SELECT sum(l.teachers) FROM kit k JOIN looked l ON l.deployment_id = k.id WHERE k.country = c.id::text), 0)::int
 FROM country_registry.country c WHERE c.id::text = ANY($1::text[])`, countries, first, last)
		if err != nil {
			return nil, fmt.Errorf("regional: reading how the technology is used: %w", err)
		}
		out := map[string]adoption{}
		var id string
		var a adoption
		_, err = pgx.ForEachRow(rows, []any{&id, &a.Units, &a.Seen, &a.Applying, &a.Trained, &a.Using}, func() error { out[id] = a; return nil })
		return out, err
	})
}

// stay is how many of the teachers onboarded in a year still learn.
type stay struct{ Onboarded, Completed, Active, Stopped, Unknown int }

func (s *Service) stays(ctx context.Context, countries []string, fy string) (map[string]stay, error) {
	return cached(ctx, s, "stay/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) (map[string]stay, error) {
		first, last := yearDays(fy)
		n := func(sql string) string { return "count(DISTINCT a.teacher_id) FILTER (WHERE " + sql + ")::int" }
		rows, err := s.db.Query(ctx, `SELECT a.country_id::text, `+strings.Join([]string{n(learnerstate.Of("onboarded")), n(learnerstate.Of("onboarded") + " AND " + learnerstate.Of("completed")), n(learnerstate.Of("active")), n("(" + learnerstate.Of("inactive") + " OR a.status = 'withdrawn')"), n(learnerstate.Of("unknown"))}, ", ")+`
 FROM teacher_learning.application a WHERE a.country_id::text = ANY($1) AND a.onboarded_on BETWEEN $2::date AND $3::date GROUP BY 1`, countries, first, last)
		if err != nil {
			return nil, fmt.Errorf("regional: reading who still learns online: %w", err)
		}
		out := map[string]stay{}
		var id string
		var x stay
		_, err = pgx.ForEachRow(rows, []any{&id, &x.Onboarded, &x.Completed, &x.Active, &x.Stopped, &x.Unknown}, func() error { out[id] = x; return nil })
		return out, err
	})
}

// filed is the last report somebody sent, and the one that is late.
type filed struct {
	Last string
	Sent *time.Time
	// Late is the report due and not sent.
	Late string
	Due  time.Time
}

// A month's or a quarter's report is expected within these days of its end.
const monthDays, quarterDays = 10, 15

// filings are the regional officers' reports to the Vice President. The HR
// Director and the Country Directors send none in the app.
func (v *view) filings() (map[string]filed, error) {
	var otc, rpl, retl *time.Time
	var bto *string
	var btoSent *time.Time
	month := time.Date(v.today.Year(), v.today.Month()-1, 1, 0, 0, 0, 0, time.UTC)
	var otcMonth, rplMonth, retlMonth bool
	if err := v.s.db.QueryRow(v.ctx, `SELECT (SELECT max(submitted_at) FROM teacher_learning.report WHERE region_id::text = $1), EXISTS (SELECT 1 FROM teacher_learning.report WHERE region_id::text = $1 AND period <> 'weekly' AND ends_on >= $2),
  (SELECT max(submitted_at) FROM program_lead.report WHERE region_id::text = $1 AND status <> 'draft'), EXISTS (SELECT 1 FROM program_lead.report WHERE region_id::text = $1 AND kind NOT IN ('weekly', 'visit', 'country') AND status NOT IN ('draft', 'returned') AND period_end >= $2),
  (SELECT max(submitted_at) FROM edtech.document WHERE region_id::text = $1 AND kind = 'report' AND status NOT IN ('draft', 'returned')), EXISTS (SELECT 1 FROM edtech.document WHERE region_id::text = $1 AND kind = 'report' AND period <> 'weekly' AND status NOT IN ('draft', 'returned') AND period_end >= $2),
  (SELECT fy || ' ' || quarter FROM org_structure.lending_report WHERE sent_at IS NOT NULL ORDER BY sent_at DESC LIMIT 1), (SELECT max(sent_at) FROM org_structure.lending_report)`, v.region.ID, month.AddDate(0, 1, -1)).
		Scan(&otc, &otcMonth, &rpl, &rplMonth, &retl, &retlMonth, &bto, &btoSent); err != nil {
		return nil, fmt.Errorf("regional: reading the regional reports: %w", err)
	}
	out := map[string]filed{}
	due := month.AddDate(0, 1, monthDays)
	monthly := func(key string, sent *time.Time, has bool) {
		x := filed{Sent: sent}
		if !has && !v.today.Before(due) {
			x.Late, x.Due = month.Format("January 2006")+" report", due
		}
		out[key] = x
	}
	monthly(orgstructure.OTC, otc, otcMonth)
	monthly(orgstructure.RPL, rpl, rplMonth)
	monthly(orgstructure.RETL, retl, retlMonth)
	x := filed{Sent: btoSent}
	first, _ := yearDays(v.fy)
	quarter := int(v.today.Month()-first.Month()+12)%12/3 + 1
	if v.today.Before(first) {
		quarter = 0
	}
	if quarter > 1 {
		_, end := QuarterDays(v.fy, quarter-1)
		if by := end.AddDate(0, 0, quarterDays); !v.today.Before(by) {
			want := fmt.Sprintf("%s Q%d", v.fy, quarter-1)
			if bto == nil || *bto < want {
				x.Late, x.Due = fmt.Sprintf("Quarter %d report", quarter-1), by
			}
		}
	}
	out[orgstructure.BTO] = x
	return out, nil
}

func pct0(v *float64) string { return percent(ptr(math.Round(*v))) }

// readings are every figure a warning watches, bad or not.
func (v *view) readings() ([]Issue, error) {
	kept := slices.DeleteFunc(slices.Clone(v.countries), v.s.elsewhere)
	ids := orgstructure.IDs(kept)
	pulses, err := v.s.pulses(v.ctx, ids, v.fy, v.today)
	if err != nil {
		return nil, err
	}
	purse, err := v.s.money(v.ctx, ids, v.fy)
	if err != nil {
		return nil, err
	}
	purses, err := v.s.purses(v.ctx, ids, v.fy, v.today)
	if err != nil {
		return nil, err
	}
	people, err := v.s.people(v.ctx, ids, v.fy, v.today)
	if err != nil {
		return nil, err
	}
	loans, err := v.s.lending(v.ctx, ids, v.fy, v.s.now())
	if err != nil {
		return nil, err
	}
	tech, err := v.s.adoptions(v.ctx, ids, v.fy)
	if err != nil {
		return nil, err
	}
	learners, err := v.s.stays(v.ctx, ids, v.fy)
	if err != nil {
		return nil, err
	}
	past := gone(v.fy, 0, v.today)
	out := []Issue{}
	for _, c := range kept {
		w, m, p, h, l, t, s := pulses[c.ID], purse[c.ID], purses[c.ID], people[c.ID], loans[c.ID], tech[c.ID], learners[c.ID]
		cd := v.holder(orgstructure.CD, c)
		profile := func(tab string) string { return v.at(Root+"/countries/"+strings.ToLower(c.Code), "tab", tab) }
		add := func(x Issue) { x.Country = c; out = append(out, x) }

		if done, due := w.progress(), w.expected(); w.Due >= fewWork {
			add(Issue{Key: "behind", Owner: cd, Bad: *done < *due*Fair/100, Grave: *done < *due*0.75, Now: done, Wanted: due, Unit: "%", Higher: true, Page: profile("work"), Days: 7,
				What:   fmt.Sprintf("%s has done %s of the year's work; %s was due by today", c.Name, pct0(done), pct0(due)),
				Why:    "Work that slips now has to fit into fewer months, and schools wait for it.",
				Data:   fmt.Sprintf("%s activities delivered of %s planned for the year. %s were due by today.", count(w.Done), count(w.Planned), count(w.Due)),
				Action: "Ask the Country Director for the reasons, the corrective actions and the day it recovers",
				Ask:    fmt.Sprintf("Your country's implementation stands at %s against an expected progress of %s. Please provide the reasons for the variance, proposed corrective actions and the expected recovery date.", pct0(done), pct0(due))})
		}
		if held := w.coverage(); held != nil && w.Schools >= fewSchools {
			add(Issue{Key: "planning", Owner: cd, Bad: *held < Fair && past >= early, Grave: *held < Low && past >= 0.25, Now: held, Wanted: ptr(Fair), Unit: "%", Higher: true, Page: profile("work"), Days: 10,
				What:   fmt.Sprintf("%s has %s of %s without any work planned", c.Name, count(w.Schools-w.Covered), plural(w.Schools, "school", "schools")),
				Why:    "A school with nothing on the plan gets no visit and no training this year.",
				Data:   fmt.Sprintf("%s schools have at least one activity on the year's plan (%s).", of(w.Covered, w.Schools), pct0(held)),
				Action: "Ask when the rest will be planned, or why some should not be",
				Ask:    fmt.Sprintf("%s of your country's %s schools have no activity on this year's plan. Please say when they will be planned, which will not be and why.", count(w.Schools-w.Covered), count(w.Schools))})
		}
		if moved := w.change(); moved != nil && w.Compared >= fewSchools {
			add(Issue{Key: "ssa", Owner: cd, Bad: *moved < 0, Grave: *moved <= -0.3, Now: moved, Wanted: ptr(0.0), Unit: "points", Higher: true, Page: profile("schools"), Days: 14,
				What:   fmt.Sprintf("SSA scores in %s fell by %s", c.Name, decimal2(ptr(-*moved))),
				Why:    "The schools compared are doing worse than a year ago in the same areas.",
				Data:   fmt.Sprintf("%s schools scored in the same areas in both years: from %s to %s on average. %s improved and %s declined.", count(w.Compared), decimal2(w.Before), decimal2(w.Now), count(w.Improved), count(w.Declined)),
				Action: "Ask which areas and schools fell, and what support they will get",
				Ask:    fmt.Sprintf("The average SSA of the %s schools we can compare fell from %s to %s. Please say in which areas and schools, what you believe is behind it, and what support they will get.", count(w.Compared), decimal2(w.Before), decimal2(w.Now))})
		}
		spentOf, spentFrom := base(m, p)
		spent := ratio64(m.Paid, spentOf)
		even := ptr(past * 100)
		if p.Annual > 0 && past >= early {
			share := ratio64(m.Paid, p.Annual)
			end := lasts(m, p, v.fy, v.today)
			words, grave := "the year ends", false
			if end != nil {
				words, grave = end.Format("2 January 2006"), end.Before(time.Date(end.Year(), time.August, 1, 0, 0, 0, 0, time.UTC)) || end.Month() >= time.October
			}
			add(Issue{Key: "exhausted", Owner: cd, Bad: end != nil && *share > *even*1.1, Grave: grave, Now: share, Wanted: even, Unit: "%", Page: profile("finance"), Days: 7,
				What:   fmt.Sprintf("%s will run out of money on %s at this pace", c.Name, words),
				Why:    "Work planned for the last months could not be paid for.",
				Data:   fmt.Sprintf("%s of the annual budget is spent and %s of the year has passed. The day is a straight line from the pace so far.", pct0(share), pct0(even)),
				Action: "Ask for a spending plan to the end of the year before approving more",
				Ask:    fmt.Sprintf("%s of your annual budget is spent and %s of the year has passed. At this pace it runs out on %s. Please send a spending plan to 30 September and what you propose to hold back.", pct0(share), pct0(even), words)})
			add(Issue{Key: "unspent", Owner: cd, Bad: *share < *even*0.6, Now: share, Wanted: ptr(*even * Fair / 100), Unit: "%", Higher: true, Page: profile("finance"), Days: 10,
				What:   fmt.Sprintf("%s has used %s of its annual budget; %s of the year has passed", c.Name, pct0(share), pct0(even)),
				Why:    "Money and the work it pays for may both be left undone in September.",
				Data:   fmt.Sprintf("%s paid out of %s. Work done: %s of the year's plan.", money(m.Currency, m.Paid), money(m.Currency, p.Annual), percent(w.progress())),
				Action: "Ask what holds the spending back, and what could be moved forward",
				Ask:    fmt.Sprintf("Your country has used %s of its annual budget while %s of the year has passed. Please say what holds it back, what you will move forward, and what should be given back.", pct0(share), pct0(even))})
		}
		if done, work := delivered(p, w); spent != nil && done != nil && w.Due >= fewWork {
			add(Issue{Key: "ahead", Owner: cd, Bad: *spent-*done >= apart, Grave: *spent-*done >= 1.6*apart, Now: ptr(*spent - *done), Wanted: ptr(apart - 5), Unit: "points", Page: profile("finance"), Days: 7,
				What:   fmt.Sprintf("%s spent %s %s and did %s %s", c.Name, pct0(spent), spentFrom, pct0(done), work),
				Why:    "The work costs more than planned, or work was done and not recorded.",
				Data:   fmt.Sprintf("%s paid out. %s activities of the year delivered.", money(m.Currency, m.Paid), of(w.Done, w.Planned)),
				Action: "Ask for the difference between what was paid for and what was delivered",
				Ask:    fmt.Sprintf("Your country spent %s %s and delivered %s %s. Please explain the difference, activity by activity where you can, and what will change.", pct0(spent), spentFrom, pct0(done), work)})
		}
		add(Issue{Key: "advances", Owner: cd, Bad: p.Late > 0, Grave: p.Late > 0 && p.Asked > 0, Now: ptr(float64(p.LateHolders)), Wanted: ptr(0.0), Unit: "staff", Page: profile("finance"), Days: 7,
			What:   map[bool]string{true: c.Name + " asks for more money while " + plural(p.LateHolders, "advance holder is", "advance holders are") + " late with accounts", false: plural(p.LateHolders, "person", "people") + " in " + c.Name + " have not accounted for an advance"}[p.Asked > 0],
			Why:    "Money that is not accounted for cannot be shown to have done its work.",
			Data:   fmt.Sprintf("%s was paid out more than %d days ago and is not accounted for.%s", money(m.Currency, p.Late), lateAdvance, map[bool]string{true: " " + money(m.Currency, p.Asked) + " more is asked for."}[p.Asked > 0]),
			Action: "Ask for the accounts before new money is approved",
			Ask:    fmt.Sprintf("%s paid out in advance more than %d days ago is not accounted for. Please have the accounts sent, or the money returned, and tell me who needs help with it.", money(m.Currency, p.Late), lateAdvance)})
		if done := w.partners(); w.PartnerDue >= fewWork {
			add(Issue{Key: "partners", Owner: cd, Bad: *done < 60, Grave: *done < 40, Now: done, Wanted: ptr(Fair), Unit: "%", Higher: true, Page: profile("partners"), Days: 10,
				What:   fmt.Sprintf("Partners in %s delivered %s of what they had to by today", c.Name, pct0(done)),
				Why:    "Schools given to a partner have nobody else to visit or train them.",
				Data:   fmt.Sprintf("%s activities given to %s and due by today are delivered.", of(w.PartnerDone, w.PartnerDue), plural(w.Partners, "partner", "partners")),
				Action: "Ask which partners miss their days, and what happens to their schools",
				Ask:    fmt.Sprintf("Partners delivered %s of the activities given to them and due by today. Please say which partners are behind, what was agreed with them, and which schools you will take back.", of(w.PartnerDone, w.PartnerDue))})
		}
		add(Issue{Key: "workload", Owner: cd, Bad: h.Overloaded > 0, Grave: h.Overloaded*4 >= h.Staff && h.Overloaded > 1, Now: ptr(float64(h.Overloaded)), Wanted: ptr(0.0), Unit: "staff", Page: profile("people"), Days: 10,
			What:   fmt.Sprintf("%s in %s has ten or more overdue activities", plural(h.Overloaded, "staff member", "staff members"), c.Name),
			Why:    "Somebody this far behind seldom recovers without help.",
			Data:   fmt.Sprintf("%s staff. No name is shown here: the Country Director knows who.", of(h.Overloaded, h.Staff)),
			Action: "Ask how their work will be shared out",
			Ask:    fmt.Sprintf("%s in your country has ten or more overdue activities. Please say how the work will be shared out, and whether a post is missing.", plural(h.Overloaded, "staff member", "staff members"))})
		if risk := ratio(int64(l.PAR30), int64(l.Outstanding)); risk != nil {
			add(Issue{Key: "loans", Owner: v.holder(orgstructure.BTO, orgstructure.Country{}), Bad: *risk > 10, Grave: *risk > 20, Now: risk, Wanted: ptr(10.0), Unit: "%", Page: v.at(Root+"/business-transformation", "country", c.Code), Days: 10,
				What:   fmt.Sprintf("%s of the loans in %s are more than 30 days late", pct0(risk), c.Name),
				Why:    "Lenders stop lending to schools when repayment slips.",
				Data:   fmt.Sprintf("%s of %s still owed is on loans more than 30 days late. %s in default.", money(m.Currency, l.PAR30.Whole()), money(m.Currency, l.Outstanding.Whole()), plural(l.Defaulted, "loan is", "loans are")),
				Action: "Ask which schools are late and what the lenders agreed with them",
				Ask:    fmt.Sprintf("In %s, %s of what schools still owe is on loans more than 30 days late. Please say which schools, why, and what the lender and the school agreed.", c.Name, pct0(risk))})
		}
		if use, words := t.use(); use != nil && t.Units > 0 {
			add(Issue{Key: "edtech", Owner: v.holder(orgstructure.RETL, orgstructure.Country{}), Bad: *use < Low, Grave: *use < 25, Now: use, Wanted: ptr(Low), Unit: "%", Higher: true, Page: v.at(Root+"/edtech", "country", c.Code), Days: 14,
				What:   fmt.Sprintf("%s has %s and %s of teachers use them", c.Name, plural(t.Units, "device", "devices"), pct0(use)),
				Why:    "Devices nobody teaches with do not change a lesson.",
				Data:   upper(words) + ".",
				Action: "Ask what stops teachers, and which schools get follow-up training",
				Ask:    fmt.Sprintf("%s has %s in schools, but only %s of teachers use them (%s). Please say what stops teachers, and which schools will get follow-up training or repairs.", c.Name, plural(t.Units, "device", "devices"), pct0(use), words)})
		}
		if s.Onboarded >= fewLearners {
			lost := share(s.Stopped, s.Onboarded)
			add(Issue{Key: "dropout", Owner: v.holder(orgstructure.OTC, orgstructure.Country{}), Bad: *lost >= 25, Grave: *lost >= 50, Now: lost, Wanted: ptr(20.0), Unit: "%", Page: v.at(Root+"/online-training", "country", c.Code), Days: 14,
				What:   fmt.Sprintf("%s of the teachers onboarded in %s stopped learning", pct0(lost), c.Name),
				Why:    "A teacher who stops seldom comes back without a call.",
				Data:   fmt.Sprintf("%s of %s onboarded teachers withdrew or have not learned for %s days. %s completed.", count(s.Stopped), count(s.Onboarded), learnerstate.Idle, count(s.Completed)),
				Action: "Ask why they stopped, and who will call them",
				Ask:    fmt.Sprintf("In %s, %s of the teachers onboarded this year stopped learning. Please say why, who will reach them and by when.", c.Name, pct0(lost))})
		}
		if checked := share(w.Verified, w.Done); w.Done >= 2*fewWork {
			add(Issue{Key: "data", Owner: cd, Bad: *checked < 60, Now: checked, Wanted: ptr(Fair), Unit: "%", Higher: true, Page: profile("work"), Days: 10,
				What:   upper(map[bool]string{true: "none", false: "only " + pct0(checked)}[checked == nil || *checked < 0.5]) + " of the delivered work in " + c.Name + " is verified",
				Why:    "Figures about this country may be too high, or too low, until the work is checked.",
				Data:   fmt.Sprintf("%s delivered activities are verified by Impact Assessment.", of(w.Verified, w.Done)),
				Action: "Ask for the evidence that is missing",
				Ask:    fmt.Sprintf("Impact Assessment has verified %s of your country's delivered activities. Please have the missing evidence sent, and say what slows the checks.", of(w.Verified, w.Done))})
		}
	}
	if v.country == "" {
		more, err := v.personReadings(past)
		if err != nil {
			return nil, err
		}
		out = append(out, more...)
	}
	return out, nil
}

// personReadings are the problems in one direct report's own work: priorities
// that will not be met at this pace, and a report that is late.
func (v *view) personReadings(past float64) ([]Issue, error) {
	result, err := v.s.regionResult(v.ctx, v.Structure, v.region.ID, v.fy, v.today)
	if err != nil {
		return nil, err
	}
	bands, err := ReadBands(v.ctx, v.s.db, v.region.ID)
	if err != nil {
		return nil, err
	}
	filings, err := v.filings()
	if err != nil {
		return nil, err
	}
	out := []Issue{}
	for _, r := range result.Results {
		a := r.Holder
		page := v.at(Root + "/direct-reports/" + a.UserID)
		in := orgstructure.Country{}
		if len(a.Countries) == 1 && a.Position.Scope != orgstructure.ScopeRegion {
			in = a.Countries[0]
		}
		if go_ := r.Against(); go_ != nil && past >= early {
			ahead := ""
			// A target due early in the year, or a level to hold, has no
			// straight line to its end.
			if end := *r.Pct / past; *r.Expected <= past*100+10 {
				ahead = fmt.Sprintf(" At this pace the year ends near %s: a straight line, not a promise.", pct0(ptr(math.Min(end, 100))))
			}
			out = append(out, Issue{Key: "priority", Owner: a, Country: in, Bad: *go_ < bands.MetSome, Grave: *go_ < Low, Now: r.Pct, Wanted: r.Expected, Unit: "%", Higher: true, Page: page, Days: 10,
				What:   fmt.Sprintf("%s is at %s of the year's priorities; %s was due by today", a.Name, percent(r.Pct), percent(r.Expected)),
				Why:    "What is missed is missing from the region's own result.",
				Data:   fmt.Sprintf("From %s.%s", plural(len(r.Goals), "regional target and the approved contract", "regional targets and the approved contract"), ahead),
				Action: "Ask what is behind it, and what will be done first",
				Ask:    fmt.Sprintf("Your priorities stand at %s, and %s was due by today. Please say which ones are behind and why, what you will do first, and what you need from me.", percent(r.Pct), percent(r.Expected))})
		}
		if f, ok := filings[a.Position.Key]; ok && v.fy == schoolYear(v) {
			late := 0.0
			if f.Late != "" {
				late = v.today.Sub(f.Due).Hours() / 24
			}
			x := Issue{Key: "report", Owner: a, Country: in, Bad: f.Late != "", Now: ptr(late), Wanted: ptr(0.0), Unit: "days late", Page: page, Days: 3, Why: "Without it, this field is judged from figures alone.", Action: "Ask for it, or for the day it comes"}
			if f.Late != "" {
				x.What, x.Data = fmt.Sprintf("%s has not sent the %s", a.Name, f.Late), fmt.Sprintf("It was expected by %s. Last report sent: %s.", f.Due.Format("2 January 2006"), when(f.Sent))
				x.Ask = fmt.Sprintf("Your %s was expected by %s and is not in the app yet. Please send it, or tell me the day it will come.", f.Late, f.Due.Format("2 January 2006"))
			}
			out = append(out, x)
		}
	}
	return out, nil
}

func schoolYear(v *view) string { return schooldirectory.OperationalFY(v.s.now()) }

func upper(s string) string { return desk.Upper1(s) }

// decimal2 is a score or a change in one, to two places.
func decimal2(v *float64) string {
	if v == nil {
		return none
	}
	return fmt.Sprintf("%.2f", *v)
}

// raise is where the follow-up about an issue starts.
func (v *view) raise(x Issue, ask string) string {
	q := url.Values{"issue": {x.Key}, "ask": {ask}, "region": {v.region.ID}}
	if x.Country.Code != "" {
		q.Set("country", x.Country.Code)
	}
	if x.Owner.UserID != "" {
		q.Set("person", x.Owner.UserID)
	}
	return Root + "/tasks/raise?" + q.Encode()
}

// answersFor is who a problem is with.
// answers is the person alone, where their work is said beside it.
func answers(x Issue) string {
	if x.Owner.UserID == "" {
		return "Vacant"
	}
	return x.Owner.Name
}

func answersFor(x Issue) string {
	if x.Owner.UserID == "" {
		return "Vacant"
	}
	return x.Owner.Name + ", " + x.Owner.Position.Title
}

func (v *view) issueRow(x Issue) *screensv1.PageRow {
	where := x.Country.Name
	if where == "" {
		where = v.region.Name
	}
	level := "Watch"
	if x.Grave {
		level = "Serious"
	}
	r := row(link(x.What, x.Page), cell(answers(x)), cell(v.today.AddDate(0, 0, x.Days).Format("2 Jan")))
	if x.Grave {
		r.Cells[0].Tone = "danger"
	}
	r.Details = []*screensv1.PageFact{{Label: "Recommended", Value: x.Action}, {Label: "Why it matters", Value: x.Why}, {Label: "Figures", Value: x.Data}, {Label: "Where", Value: where}, {Label: "Level", Value: level}, {Label: "Answers for it", Value: answersFor(x)}}
	switch {
	case x.Asked != nil:
		r.Cells[1] = cell(x.Asked.Who)
		r.Cells[2] = &screensv1.PageCell{Text: "Asked, " + x.Asked.Due.Format("2 Jan"), Href: Root + "/tasks/" + x.Asked.Task}
	case v.leads() && x.Owner.UserID != "" && v.may(orgstructure.TasksAssign):
		desk.Act(r, desk.Button("Follow up", v.raise(x, "correct"), false))
	}
	return r
}

func (v *view) issueTable(title, empty string, list []Issue) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		rows = append(rows, v.issueRow(x))
	}
	return paged(title, empty, []*screensv1.PageColumn{col("What happened"), col("Who answers for it"), col("Answer by")}, rows, v.query, "issues_page")
}

// warnings is every one of them, by kind.
func (v *view) warnings([]string) (*screensv1.GetPageResponse, error) {
	list, err := v.issues()
	if err != nil {
		return nil, err
	}
	kind := v.query.Get("kind")
	grave, asked := 0, 0
	for _, x := range list {
		if x.Grave {
			grave++
		}
		if x.Asked != nil {
			asked++
		}
	}
	shown := list
	if issueNames.Has(kind) {
		shown = only(list, kind)
	}
	f := &screensv1.PageFilter{Name: "kind", Label: "Kind", Value: kind, Options: []*screensv1.PageFilterOption{{Label: "Every kind"}}}
	for _, k := range issueNames {
		f.Options = append(f.Options, &screensv1.PageFilterOption{Value: k[0], Label: k[1]})
	}
	b := v.issueTable("Early warnings", "Nothing needs a warning today.", shown)
	b.GetTable().Footnote = "One line for each kind of problem in a country, or in one person's work. A red line is serious. Small numbers raise none. A forecast is a straight line from the pace so far, and does not know what is planned for later months. Open a row for what is recommended, why it matters and the figures."
	return v.answer(v.header("Early Warnings", "What the figures show before it becomes a failure, and who to ask."), v.filters(true, f), strip("", metric("Open", count(len(list)), "", ""), metric("Serious", count(grave), "", ""),
		metric("Already asked", count(asked), "A follow-up is open", v.at(Root+"/tasks", "state", "open")), metric("Not asked yet", count(len(list)-asked), "", "")), b), nil
}
