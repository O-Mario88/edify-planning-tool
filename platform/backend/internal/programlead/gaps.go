package programlead

import (
	"cmp"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// A gap is something the region's records show is missing or late. Each is
// one test over the same reading the figures come from, so the number on a
// page and the list it opens are the same records.

// found is one record a gap names: a line of its list.
type found struct {
	about   subject
	country string
	name    string
	href    string
	// where, who and why are the line's other words.
	where, who, why string
	// code is the School ID, of a school or of the school an activity is at.
	code string
}

type gap struct {
	key, page, label, about string
	// issue is what a follow-up raised from it is about.
	issue string
	// count names one and many of what it lists.
	one, many string
	find      func(*view, *tables) []found
}

func ofSchools(test func(*tables, *school) (string, bool)) func(*view, *tables) []found {
	return func(v *view, t *tables) []found {
		out := []found{}
		for _, s := range t.schools {
			if !v.sieve.admits(s) {
				continue
			}
			if why, yes := test(t, s); yes {
				out = append(out, found{subject{Kind: "school", ID: s.ID}, s.Country, s.Name, recordPage("school", s.ID), s.District, s.OwnerName, why, s.Code})
			}
		}
		return out
	}
}

func ofWork(test func(*tables, *activity) (string, bool)) func(*view, *tables) []found {
	return func(v *view, t *tables) []found {
		out := []found{}
		for _, a := range t.work {
			if !v.sieve.takes(t, a) {
				continue
			}
			why, yes := test(t, a)
			if !yes {
				continue
			}
			f := found{subject{Kind: "activity", ID: a.ID}, a.Country, a.called(), a.page(), "", a.StaffName, why, ""}
			if a.Partner != "" {
				f.who = a.PartnerName
			}
			if s := t.byID[a.School]; s != nil {
				f.where, f.code = s.Name, s.Code
			} else if g := t.clusters[a.Cluster]; g != nil {
				f.where = g.Name
			}
			out = append(out, f)
		}
		return out
	}
}

func ofClusters(test func(*tables, *group) (string, bool)) func(*view, *tables) []found {
	return func(v *view, t *tables) []found {
		out := []found{}
		for _, g := range t.clusters {
			f := v.sieve
			if f.Country != "" && f.Country != g.Country || f.SubRegion != "" && f.SubRegion != g.SubRegionID || f.District != "" && f.District != g.DistrictID || f.Lead != "" && f.Lead != g.Lead || f.Cluster != "" && f.Cluster != g.ID {
				continue
			}
			if why, yes := test(t, g); yes {
				out = append(out, found{subject{Kind: "cluster", ID: g.ID}, g.Country, g.Name, recordPage("cluster", g.ID), g.District, g.Leader, why, ""})
			}
		}
		slices.SortFunc(out, func(a, b found) int {
			return cmp.Or(strings.Compare(a.name, b.name), strings.Compare(a.about.ID, b.about.ID))
		})
		return out
	}
}

// called is an activity's name.
func (a *activity) called() string {
	if a.Title != "" {
		return a.Title
	}
	return words1(a.Kind)
}

func dated(prefix string, d *time.Time) string {
	if d == nil {
		return "No day set"
	}
	return prefix + dayWords(*d)
}

func onDay(d *time.Time) string { return dated("Planned for ", d) }

func inState(states ...string) func(*tables, *activity) (string, bool) {
	return func(_ *tables, a *activity) (string, bool) {
		return words1(a.Status) + ", " + lower1(onDay(a.Day)), slices.Contains(states, a.Status)
	}
}

// lastOf is a cluster's last meetings, newest first.
func (g *group) lastOf(n int) []meeting {
	list := slices.Clone(g.Meetings)
	slices.SortFunc(list, func(a, b meeting) int { return b.On.Compare(a.On) })
	return list[:min(n, len(list))]
}

func (m meeting) share() *float64 { return regional.ShareOf(m.Came, max(m.Invited, m.Came)) }

// fewCame is the attendance under which a meeting is said to be low.
const fewCame = 60.0

// quiet is how long a cluster may go without a meeting.
const quiet = 90 * 24 * time.Hour

var gaps = []gap{
	{"no-visit", "planning", "Schools with no visit planned", "Schools the year asks a visit of, with none in the plan.", "planning", "school", "schools", ofSchools(func(_ *tables, s *school) (string, bool) { return "No visit planned", s.unplanned() })},
	{"core-missing", "planning", "Core schools missing required visits", "Core schools with fewer staff or partner visits planned than their country asks for.", "package", "school", "schools", ofSchools(func(t *tables, s *school) (string, bool) {
		r, ok := t.rules[s.Country]
		if s.Kind != "core" || !ok {
			return "", false
		}
		return "Staff visits " + regional.Of(s.byStaff, r.CoreStaff) + ", partner visits " + regional.Of(s.byPartner, r.CorePartner), s.byStaff < r.CoreStaff || s.byPartner < r.CorePartner
	})},
	{"client-twice", "planning", "Client schools planned more than once", "Client schools with more visits planned than their country asks for, while others may have none.", "planning", "school", "schools", ofSchools(func(t *tables, s *school) (string, bool) {
		r, ok := t.rules[s.Country]
		return regional.Plural(s.visits, "visit planned", "visits planned"), ok && s.Kind == "client" && s.visits > r.Client
	})},
	{"no-training", "planning", "Schools with no training planned", "Open schools without a training of their own or of their cluster in the plan.", "training", "school", "schools", ofSchools(func(_ *tables, s *school) (string, bool) {
		return "No training planned or attended", s.taught == 0 && s.trained == 0
	})},
	{"no-cluster", "planning", "Schools in no cluster", "Open schools that belong to no cluster.", "planning", "school", "schools", ofSchools(func(_ *tables, s *school) (string, bool) { return "In no cluster", s.Cluster == "" })},
	{"no-match", "planning", "Weak areas with nothing planned", "Schools whose lowest SSA areas have no activity planned for them.", "ssa", "school", "schools", ofSchools(func(_ *tables, s *school) (string, bool) {
		out := []string{}
		for _, k := range s.weak() {
			if s.answers[k] == 0 {
				out = append(out, words1(k)+" "+score(s.Scores[k]))
			}
		}
		return strings.Join(out, ", "), len(out) > 0
	})},
	{"idle-staff", "planning", "Staff who have planned nothing", "Program Leads and CCEOs with schools and no activity in the year's plan.", "support", "person", "people", idleStaff},
	{"thin-districts", "planning", "Districts without enough visits planned", "Districts where fewer than 80% of the schools have a visit planned.", "planning", "district", "districts", thinDistricts},
	{"partner-waiting", "planning", "Partner work waiting for a day", "Activities handed to a partner that has not given a day.", "partner", "activity", "activities", ofWork(inState("assigned_to_partner"))},
	{"blocked-day", "planning", "Work planned on a day off", "Activities planned on a Sunday or a public holiday.", "planning", "activity", "activities", ofWork(func(t *tables, a *activity) (string, bool) {
		if !a.waits || a.Day == nil {
			return "", false
		}
		holiday := t.holidays[a.Day.Format(time.DateOnly)]
		return onDay(a.Day) + ", " + cmp.Or(holiday, "a Sunday"), holiday != "" || a.Day.Weekday() == time.Sunday
	})},
	{"unlinked", "priorities", "Work that counts toward no priority", "Planned activities linked to no approved target.", "targets", "activity", "activities", ofWork(func(_ *tables, a *activity) (string, bool) { return onDay(a.Day), a.inPlan && !a.Linked })},
	{"overdue", "execution", "Work past its day", "Activities whose day has passed and that are not done.", "execution", "activity", "activities", ofWork(func(t *tables, a *activity) (string, bool) {
		if !a.late(t.today) {
			return "", false
		}
		return regional.Plural(int(t.today.Sub(*a.Day).Hours()/24), "day late", "days late"), true
	})},
	{"moved", "execution", "Work moved from its first day", "Activities whose day was changed. The first day is what on-time work is read against.", "execution", "activity", "activities", ofWork(func(_ *tables, a *activity) (string, bool) {
		if !a.inPlan || a.First == nil || a.Day == nil || a.First.Equal(*a.Day) {
			return "", false
		}
		return "From " + dayWords(*a.First) + " to " + dayWords(*a.Day), true
	})},
	{"evidence", "execution", "Work waiting for evidence", "Activities begun whose evidence is not in yet.", "execution", "activity", "activities", ofWork(inState("in_progress", "completion_started"))},
	{"returned", "execution", "Work sent back for correction", "Activities returned by a Program Lead or by Impact Assessment.", "quality", "activity", "activities", ofWork(inState("returned", "returned_by_pl", "returned_by_ia"))},
	{"salesforce", "execution", "Work waiting for its Salesforce ID", "Activities whose Salesforce ID is still to come.", "data", "activity", "activities", ofWork(inState("salesforce_id_required"))},
	{"unverified", "execution", "Work waiting to be verified", "Activities waiting for a Program Lead or for Impact Assessment.", "execution", "activity", "activities", ofWork(func(_ *tables, a *activity) (string, bool) {
		return words1(a.Status) + ", " + lower1(onDay(a.Day)), slices.Contains([]string{"evidence_uploaded", "evidence_accepted", "submitted_to_pl", "awaiting_ia_verification"}, a.Status) || a.Status == "completed" && a.Requires
	})},
	{"no-ssa", "ssa", "Schools with no confirmed SSA this year", "Open schools without a confirmed SSA of the year.", "data", "school", "schools", ofSchools(func(_ *tables, s *school) (string, bool) {
		return "Last year: " + regional.Decimal(s.Before), s.Now == nil
	})},
	{"declining", "ssa", "Schools whose SSA fell", "Schools whose two years compare and that scored lower.", "ssa", "school", "schools", ofSchools(func(_ *tables, s *school) (string, bool) {
		c := s.change()
		return signed(c), c != nil && *c < 0
	})},
	{"low-ssa", "ssa", "Schools with an SSA under 5", "Schools whose confirmed SSA is under 5.", "ssa", "school", "schools", ofSchools(func(_ *tables, s *school) (string, bool) {
		return regional.Decimal(s.Now), s.Now != nil && *s.Now < lowScore
	})},
	{"unrelated", "ssa", "Support that misses the weak areas", "Schools with activities planned for some area and none for the areas they scored low in.", "ssa", "school", "schools", ofSchools(func(_ *tables, s *school) (string, bool) {
		weak := s.weak()
		if len(weak) == 0 || len(s.answers) == 0 {
			return "", false
		}
		return "Weakest: " + words1(weak[0]), !slices.ContainsFunc(weak, func(k string) bool { return s.answers[k] > 0 })
	})},
	{"little-change", "ssa", "Much support, little change", "Schools with three or more visits or trainings done and an SSA that did not rise.", "ssa", "school", "schools", ofSchools(func(_ *tables, s *school) (string, bool) {
		c := s.change()
		return regional.Plural(s.done+s.trained, "activity done", "activities done") + ", SSA " + signed(c), c != nil && *c <= 0 && s.done+s.trained >= 3
	})},
	{"no-package", "core", "Core schools with no package", "Core schools whose visits and trainings for the year are not set.", "package", "school", "schools", ofSchools(func(_ *tables, s *school) (string, bool) {
		set, _ := s.packaged()
		return "No package for the year", s.Kind == "core" && !set
	})},
	{"behind-package", "core", "Core packages behind the year", "Core schools whose package is not as far along as the year is.", "package", "school", "schools", ofSchools(func(t *tables, s *school) (string, bool) {
		set, _ := s.packaged()
		if s.Kind != "core" || !set || s.onPace(t.today, t.fy) {
			return "", false
		}
		return "Visits " + regional.Of(*s.VisitsDone, *s.Visits) + ", trainings " + regional.Of(*s.TrainingsDone, *s.Trainings), true
	})},
	{"champions", "core", "Core schools to consider for Champion", "Core schools with a complete package and an SSA of 8 or more that did not fall. Only the existing verification makes a Champion School.", "champion", "school", "schools", ofSchools(func(_ *tables, s *school) (string, bool) {
		_, complete := s.packaged()
		c := s.change()
		return "SSA " + regional.Decimal(s.Now) + ", " + signed(c), complete && s.Now != nil && *s.Now >= 8 && (c == nil || *c >= 0)
	})},
	{"quiet-clusters", "clusters", "Clusters with no meeting in 90 days", "Clusters that have not met in the last 90 days.", "attendance", "cluster", "clusters", ofClusters(func(t *tables, g *group) (string, bool) {
		if g.Last == nil {
			return "No meeting this year", true
		}
		return "Last met " + dayWords(*g.Last), t.today.Sub(*g.Last) > quiet
	})},
	{"few-came", "clusters", "Clusters where few schools come", "Clusters whose last meeting had under 60% of the schools invited.", "attendance", "cluster", "clusters", ofClusters(func(_ *tables, g *group) (string, bool) {
		last := g.lastOf(1)
		if len(last) == 0 || last[0].share() == nil {
			return "", false
		}
		return regional.Of(last[0].Came, max(last[0].Invited, last[0].Came)) + " came", *last[0].share() < fewCame
	})},
	{"falling-clusters", "clusters", "Clusters where fewer come each time", "Clusters whose last three meetings each had a lower share than the one before.", "attendance", "cluster", "clusters", ofClusters(func(_ *tables, g *group) (string, bool) {
		m := g.lastOf(3)
		if len(m) < 3 || m[0].share() == nil || m[1].share() == nil || m[2].share() == nil {
			return "", false
		}
		return regional.Percent(m[2].share()) + ", " + regional.Percent(m[1].share()) + ", " + regional.Percent(m[0].share()), *m[0].share() < *m[1].share() && *m[1].share() < *m[2].share()
	})},
	{"no-leader", "clusters", "Clusters with no leader named", "Clusters without a leader on record.", "attendance", "cluster", "clusters", ofClusters(func(_ *tables, g *group) (string, bool) { return "No leader named", strings.TrimSpace(g.Leader) == "" })},
	{"not-applied", "training", "Trained and not visited since", "Schools trained this year with no visit after it, so nobody has seen the training used.", "application", "school", "schools", ofSchools(func(_ *tables, s *school) (string, bool) {
		if s.learned == nil {
			return "", false
		}
		return "Trained " + dayWords(*s.learned), s.seen == nil || s.seen.Before(*s.learned)
	})},
}

func score(v float64) string { return regional.Decimal(&v) }

func gapOf(key string) (gap, bool) {
	i := slices.IndexFunc(gaps, func(g gap) bool { return g.key == key })
	if i < 0 {
		return gap{}, false
	}
	return gaps[i], true
}

func idleStaff(v *view, t *tables) []found {
	type one struct {
		name, country, role string
		schools, planned    int
	}
	at := map[string]*one{}
	add := func(id, name, country, role string) *one {
		if at[id] == nil {
			at[id] = &one{name: name, country: country, role: role}
		}
		return at[id]
	}
	for _, s := range t.schools {
		if !v.sieve.admits(s) {
			continue
		}
		if s.Lead != "" {
			add(s.Lead, s.LeadName, s.Country, "Program Lead").schools++
		}
		if s.Owner != "" && s.Owner != s.Lead {
			add(s.Owner, s.OwnerName, s.Country, "CCEO").schools++
		}
	}
	for _, a := range t.work {
		if x := at[a.Staff]; x != nil && a.inPlan {
			x.planned++
		}
	}
	out := []found{}
	for id, x := range at {
		if x.planned == 0 {
			out = append(out, found{subject{Kind: "staff", ID: id}, x.country, x.name, recordPage("staff", id), x.role, x.name, regional.Plural(x.schools, "school", "schools"), ""})
		}
	}
	slices.SortFunc(out, func(a, b found) int {
		return cmp.Or(strings.Compare(a.name, b.name), strings.Compare(a.about.ID, b.about.ID))
	})
	return out
}

func thinDistricts(v *view, t *tables) []found {
	by := groupingOf("district")
	_, rows := t.tallies(v.sieve, by)
	out := []found{}
	for _, x := range rows {
		if x.Key == "" || x.Schools == 0 || x.WithVisit+x.NoVisit == 0 || *regional.ShareOf(x.WithVisit, x.WithVisit+x.NoVisit) >= fair {
			continue
		}
		out = append(out, found{subject{Kind: "district", ID: x.Key}, v.countryOf(t, by, x), x.Name, v.down(figuresPage+"/planning", by, x), "", "", regional.Of(x.WithVisit, x.WithVisit+x.NoVisit) + " schools have a visit planned", ""})
	}
	return out
}

// gapCount is how many a gap has now, counted once for a reading.
func (v *view) gapCount(t *tables, g gap) int {
	key := g.key + "/" + v.sieve.key() + "/" + strings.Join(idsOf(v.countries), ",")
	t.counting.Lock()
	n, ok := t.gapsSeen[key]
	t.counting.Unlock()
	if ok {
		return n
	}
	n = len(g.find(v, t))
	t.counting.Lock()
	defer t.counting.Unlock()
	if t.gapsSeen == nil {
		t.gapsSeen = map[string]int{}
	}
	if len(t.gapsSeen) < 10*most {
		t.gapsSeen[key] = n
	}
	return n
}

// gapBlock is the gaps of one page with how many each has now.
func (v *view) gapBlock(t *tables, page string, more ...*screensv1.PageRow) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	for _, g := range gaps {
		if g.page != page {
			continue
		}
		n := v.gapCount(t, g)
		if n == 0 {
			continue
		}
		rows = append(rows, regional.RowOf(regional.Link(g.label, v.at(Root+"/gaps/"+g.key)), regional.Cell(regional.Plural(n, g.one, g.many)), regional.Cell(g.about)))
	}
	rows = append(rows, more...)
	return regional.Table("What needs attention", "Nothing stands out for these choices.", []*screensv1.PageColumn{regional.Col("Issue"), regional.Col("How many"), regional.Col("What it means")}, rows)
}

// gapPage is the list behind one of them.
func (v *view) gapPage(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) != 1 {
		return nil, pagegate.ErrNotAvailable
	}
	g, ok := gapOf(args[0])
	if !ok {
		return nil, pagegate.ErrNotAvailable
	}
	t, err := v.read()
	if err != nil {
		return nil, err
	}
	filters, err := v.allFilters(t)
	if err != nil {
		return nil, err
	}
	list := g.find(v, t)
	rows, columns := []*screensv1.PageRow{}, []*screensv1.PageColumn{regional.Col(desk.Upper1(g.one))}
	// A list of schools, or of work at schools, names each by its School ID.
	coded := g.one == "school" || g.one == "activity"
	if coded {
		columns = append(columns, regional.Col("School ID"))
	}
	columns = append(columns, regional.Col("Country"), regional.Col("Where"), regional.Col("Responsible"), regional.Col("What was found"))
	for _, f := range list {
		name := regional.Cell(f.name)
		if f.href != "" {
			name = regional.Link(f.name, f.href)
		}
		row := regional.RowOf(name)
		if coded {
			row.Cells = append(row.Cells, regional.Cell(regional.OrNone(f.code)))
		}
		row.Cells = append(row.Cells, regional.Cell(v.nameOf(f.country)), regional.Cell(regional.OrNone(f.where)), regional.Cell(regional.OrNone(f.who)), regional.Cell(regional.OrNone(f.why)))
		if v.leads(f.country) {
			desk.Act(row, v.raise("Follow up", f.about, g.issue))
		}
		rows = append(rows, row)
	}
	h := v.header(g.label, g.about)
	h.BackLabel, h.BackHref = "Program oversight", v.at(oversightPage, "tab", g.page)
	h.Actions = append(h.Actions, v.export())
	b := regional.Paged(regional.Plural(len(list), g.one, g.many), "None for these choices.", columns, rows, v.query, "gap_page")
	return answer(h, filters, b, v.apart(false)), nil
}
