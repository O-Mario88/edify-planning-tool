package edtech

import (
	"cmp"
	"context"
	"slices"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programroom"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// What the EdTech partners plan and what they have done (the owner,
// 2026-12-30): the Project Coordinator assigns schools to partners, a partner
// sets the day with the school, and the coordinator and the Regional EdTech
// Lead follow the plan and the work. Nobody types any of it here.

const (
	partnersPage = Root + "/partners"
	plansTab     = "plans"
)

// given is one piece of work a partner was given at a school.
type given struct {
	ID, Project, Program, Country, Partner, PartnerName string
	School, SchoolName, Code, District, Member          string
	Work, Status                                        string
	Given                                               time.Time
	Day, Did                                            *time.Time
	// Profile and Kind say which form the work is handed in with, and Forms
	// are those uploaded.
	Profile, Kind string
	Forms         []string
}

// The states of a piece of work, those that need somebody first.
const (
	planLate     = "late"
	planUndated  = "undated"
	planReturned = "returned"
	planStarted  = "started"
	planAhead    = "planned"
	planDone     = "done"
	planSure     = "confirmed"
)

var planStates = desk.Choices{{planLate, "Late"}, {planUndated, "No day set"}, {planReturned, "Returned to the partner"}, {planStarted, "Started"}, {planAhead, "Planned"}, {planDone, "Done, to be confirmed"}, {planSure, "Confirmed"}}

var planTones = map[string]string{planLate: "danger", planUndated: "warning", planReturned: "warning", planStarted: "info", planAhead: "neutral", planDone: "info", planSure: "success"}

func (w given) state(today time.Time) string {
	in := func(list []string) bool { return slices.Contains(list, w.Status) }
	switch {
	case in(regional.VerifiedStatuses()):
		return planSure
	case in(regional.DeliveredStatuses()), in(handedIn):
		return planDone
	case in([]string{"returned", "returned_by_ia", "returned_by_pl"}):
		return planReturned
	case w.Status == "" || w.Day == nil:
		return planUndated
	case w.Day.Format(time.DateOnly) < today.Format(time.DateOnly):
		return planLate
	case !slices.Contains(regional.NotStartedStatuses(), w.Status):
		return planStarted
	}
	return planAhead
}

// document is the form the partner hands its work in with: a visit's or a
// training's. The partner cannot complete the work before it is uploaded.
func (w given) document() string {
	if w.Kind == "" {
		return regional.None
	}
	form := activities.FormKind(w.Profile, w.Kind)
	name := "Visit form"
	if form == activities.AttendanceForm {
		name = "Training attendance"
	}
	if slices.Contains(w.Forms, form) {
		return name + ", uploaded"
	}
	return name + ", not yet"
}

// plannedState is whether a day was set, and didState whether the work was
// done and handed in.
func plannedState(s string) bool { return s != planUndated }
func didState(s string) bool     { return s == planDone || s == planSure }

// partnerPlans is the work partners hold in some programs in a year.
func partnerPlans(ctx context.Context, q orgstructure.Querier, projects []string, fy string) ([]given, error) {
	if len(projects) == 0 {
		return nil, nil
	}
	return rowsOf[given](ctx, q, "reading the partners' plans", `SELECT k.id, k.project_id, g.code, g.country_id::text, p.id, p.name, s.id, s.name, COALESCE(s.school_id, ''), COALESCE(d.name, ''),
  COALESCE((SELECT m.id FROM project_school_assignment m WHERE m.project_id = k.project_id AND m.school_id = k.school_id LIMIT 1), ''),
  COALESCE(x.work, ''), COALESCE(k.activity_status, ''), h.created_at, a.planned_date, a.actual_delivery_date,
  COALESCE(a.evidence_profile_snapshot, ''), COALESCE(a.activity_type, ''), ARRAY(SELECT DISTINCT e.kind::text FROM evidence_record e WHERE e.activity_id = a.id AND NOT e.quarantined)
 FROM (`+programroom.Held+`) k JOIN partner_assignment h ON h.id = k.id JOIN edtech.program g ON g.project_id = k.project_id JOIN partner p ON p.id = k.partner_id JOIN school s ON s.id = k.school_id AND s.deleted_at IS NULL
 LEFT JOIN district d ON d.id = s.district_id LEFT JOIN edtech.assignment x ON x.assignment_id = k.id LEFT JOIN activity a ON a.id = k.scheduled_activity_id
 WHERE k.fy = $3 ORDER BY COALESCE(a.planned_date, h.created_at::date), s.name, k.id`, projects, programroom.NotHeld, fy)
}

// partnerSum is a partner's work counted by its state.
type partnerSum struct {
	id, name, country string
	schools           map[string]bool
	given, dated, did int
	by                map[string]int
	next              *time.Time
}

func (v *view) partnerPlansTab(h *screensv1.PageHeader) ([]*screensv1.PageBlock, *screensv1.PageSelection, error) {
	watched := slices.DeleteFunc(slices.Clone(v.countries), func(p place) bool { return !v.watches(p.ID) })
	running, err := readPrograms(v.ctx, v.s.db, idsOf(watched))
	if err != nil {
		return nil, nil, err
	}
	every, err := partnerPlans(v.ctx, v.s.db, projectsOf(running), v.fy)
	if err != nil {
		return nil, nil, err
	}
	names, kinds := desk.Choices{}, desk.Choices{}
	for _, w := range every {
		if !names.Has(w.Partner) {
			names = append(names, [2]string{w.Partner, w.PartnerName})
		}
	}
	slices.SortStableFunc(names, func(a, b [2]string) int { return cmp.Compare(a[1], b[1]) })
	for _, k := range programs {
		kinds = append(kinds, [2]string{k.Code, k.Title})
	}
	partner, program, state := v.filter("partner", "Partner", "Every partner", names), v.filter("program", "Program", "Every program", kinds), v.filter("standing", "Standing", "Every standing", planStates)
	list := slices.DeleteFunc(slices.Clone(every), func(w given) bool {
		return partner.Value != "" && w.Partner != partner.Value || program.Value != "" && w.Program != program.Value
	})

	// A partner may work in two countries, each with its own coordinator.
	sums, order := map[string]*partnerSum{}, []*partnerSum{}
	schools, by := map[string]bool{}, map[string]int{}
	dated, did := 0, 0
	for _, w := range list {
		key := w.Partner + "|" + w.Country
		x := sums[key]
		if x == nil {
			x = &partnerSum{id: w.Partner, name: w.PartnerName, country: w.Country, schools: map[string]bool{}, by: map[string]int{}}
			sums[key], order = x, append(order, x)
		}
		s := w.state(v.today)
		x.schools[w.School], schools[w.School] = true, true
		x.given++
		x.by[s]++
		by[s]++
		if plannedState(s) {
			x.dated++
			dated++
		}
		if didState(s) {
			x.did++
			did++
		}
		if s == planAhead && (x.next == nil || w.Day.Before(*x.next)) {
			x.next = w.Day
		}
	}
	slices.SortStableFunc(order, func(a, b *partnerSum) int {
		return cmp.Or(cmp.Compare(b.by[planLate]+b.by[planUndated], a.by[planLate]+a.by[planUndated]), cmp.Compare(a.name, b.name))
	})
	strip := regional.Strip("", regional.MetricOf("Schools with a partner", regional.Count(len(schools)), "FY"+v.fy, ""), regional.MetricOf("Planned", regional.Of(dated, len(list)), "The partner set a day with the school", ""),
		regional.MetricOf("Implemented", regional.Of(did, len(list)), "Done, and the document uploaded", ""), regional.MetricOf("Late", regional.Count(by[planLate]), "The day has passed", ""))

	labels := []string{"Partner", "#Planned", "#Implemented", "#Late", "#No day set", "#Started", "#To be confirmed", "#Confirmed", "#Schools", "Next day"}
	if by[planReturned] > 0 {
		labels = append(labels, "#Returned to correct")
	}
	if v.several() {
		labels = append(labels, "Country")
	}
	rows := []*screensv1.PageRow{}
	for _, x := range order {
		more := []string{"tab", plansTab, "partner", x.id}
		if program.Value != "" {
			more = append(more, "program", program.Value)
		}
		cells := []*screensv1.PageCell{regional.Link(x.name, v.at(partnersPage, more...)), regional.Cell(regional.Of(x.dated, x.given)), regional.Cell(regional.Of(x.did, x.given)), regional.Cell(regional.Count(x.by[planLate])), regional.Cell(regional.Count(x.by[planUndated])),
			regional.Cell(regional.Count(x.by[planStarted])), regional.Cell(regional.Count(x.by[planDone])), regional.Cell(regional.Count(x.by[planSure])), regional.Cell(regional.Count(len(x.schools))), regional.Cell(regional.When(x.next))}
		if by[planReturned] > 0 {
			cells = append(cells, regional.Cell(regional.Count(x.by[planReturned])))
		}
		if v.several() {
			cells = append(cells, regional.Cell(v.nameOfCountry(x.country)))
		}
		rows = append(rows, regional.RowOf(cells...))
	}
	totals := regional.Paged("Partners", "No partner holds a school in an EdTech program this year.", cols(labels...), rows, v.query, "partners_page")
	totals.GetTable().Footnote = "Planned is how much of the work given has a day, and Implemented how much was done and handed in with its document. One school can be given more than one piece of work, such as a training and a follow-up."

	shown := slices.DeleteFunc(list, func(w given) bool { return state.Value != "" && w.state(v.today) != state.Value })
	slices.SortStableFunc(shown, func(a, b given) int {
		place := func(w given) int {
			return slices.IndexFunc(planStates, func(c [2]string) bool { return c[0] == w.state(v.today) })
		}
		return cmp.Compare(place(a), place(b))
	})
	labels = []string{"School", "Standing", "Partner", "Day", "Document", "Work", "Program", "School ID", "District"}
	if v.several() {
		labels = append(labels, "Country")
	}
	plan := regional.PagedBy("Plan and work, school by school", "No work matches.", cols(labels...), len(shown), func(i int) *screensv1.PageRow {
		w := shown[i]
		s := w.state(v.today)
		day := regional.When(w.Day)
		switch {
		case s == planUndated:
			day = "None for " + regional.Plural(max(int(v.today.Sub(w.Given).Hours()/24), 0), "day", "days")
		case w.Did != nil:
			day = "Done " + dayWords(*w.Did)
		}
		title := workOf(w.Work).Title
		if w.Work == "" {
			title = "Visit or training"
		}
		cells := []*screensv1.PageCell{regional.Badge(planStates.Label(s), planTones[s]), regional.Cell(w.PartnerName), regional.Cell(day), regional.Cell(w.document()), regional.Cell(title), regional.Cell(kindOf(w.Program).Short), regional.Cell(w.Code), regional.Cell(regional.OrNone(w.District))}
		if v.several() {
			cells = append(cells, regional.Cell(v.nameOfCountry(w.Country)))
		}
		row := v.pickable(w.School, w.SchoolName, w.Country, cells...)
		if s == planUndated && w.Status == "" && w.Member != "" && v.plans(w.Country) {
			desk.Act(row, desk.Menu("Take it back", programsPage+"/members/"+w.Member+"/take-back"))
		}
		return row
	}, v.query, "plans_page")

	if v.plans(v.home.ID) {
		h.Actions = append(h.Actions, desk.Button("Assign schools", v.at(programsPage), true))
	}
	var pick *screensv1.PageSelection
	if v.may(v.convenes) {
		pick = &screensv1.PageSelection{Noun: "schools selected", Actions: []*screensv1.PageSelectionAction{{Label: "Follow up", Href: asksPage + "/new?about=partner", Param: "ids", Joined: true}}}
	}
	return []*screensv1.PageBlock{v.filters(partner, program, state), strip, totals, plan, v.apart()}, pick, nil
}

// plansLate is one line for the coordinator: work whose day has passed.
func (s *Service) plansLate(ctx context.Context, r *reader) ([]Item, error) {
	list, err := readPrograms(ctx, r.q, []string{r.home.ID})
	if err != nil {
		return nil, err
	}
	work, err := partnerPlans(ctx, r.q, projectsOf(list), fiscal(r.today))
	if err != nil {
		return nil, err
	}
	late := map[string]bool{}
	n := 0
	for _, w := range work {
		if w.state(r.today) == planLate {
			late[w.PartnerName] = true
			n++
		}
	}
	if n == 0 {
		return nil, nil
	}
	return []Item{{"eplt-" + r.home.ID, "Ask partners about late work", regional.Plural(n, "visit or training", "visits or trainings") + ", " + regional.Plural(len(late), "partner", "partners"), "Open", partnersPage + "?tab=" + plansTab + "&standing=" + planLate, nil}}, nil
}
