package trainingsummary

import (
	"context"
	"net/url"
	"slices"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolcode"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// The schools behind a training summary figure (training_ceiling_views.
// training_summary_schools_drawer, training_coverage.schools_behind):
// read-only, one row per school and session.

// DrawerPath is the drawer's address.
const DrawerPath = "/training-summary/schools"

// drawerFigures are FIGURE_LABELS, in the order the drawer switches between
// them.
var drawerFigures = [][2]string{
	{"staff", "Staff planned"},
	{"partner", "Partner assigned"},
	{"partner_scheduled", "Partner scheduled"},
	{"awaiting", "Awaiting partner scheduling"},
	{"group", "Group scheduled"},
	{"covered", "Schools covered"},
	{showRemaining, "Schools not yet covered"},
}

// drawerDeliveries are the two deliveries a summary link used to name.
var drawerDeliveries = map[string]struct {
	label  string
	routes []string
}{
	"group":     {"Group Training", []string{routeGroup}},
	"in_school": {"In-School Training", []string{routeStaff, routePartner}},
}

func summaryRefusal(reason string) *screensv1.PageDrawer {
	return &screensv1.PageDrawer{Title: "Training summary", CancelLabel: "Close",
		Items: []*screensv1.DrawerItem{{Kind: &screensv1.DrawerItem_Note{Note: &screensv1.DrawerNote{Text: reason, Tone: "warning"}}}}}
}

// mayRead is training_ceilings.may_view_staff: their own; a Programme Lead,
// the officers they supervise; the country's readers, their country's staff.
func (s *Service) mayRead(ctx context.Context, p auth.Principal, target profile) (bool, error) {
	if target.id == p.StaffProfileID {
		return true, nil
	}
	switch p.ActiveRole {
	case rules.ProgramLeadRole:
		team, err := teamMembers(ctx, s.db, p.StaffProfileID, s.now())
		return slices.ContainsFunc(team, func(m profile) bool { return m.id == target.id }), err
	case rbac.Admin, "CountryDirector", rbac.ImpactAssessment:
		country, err := readerPlace(ctx, s.db, p.UserID, p.Country)
		if err != nil {
			return false, err
		}
		staff, err := countryIdentities(ctx, s.db, country)
		return slices.Contains(staff, target.id), err
	}
	return false, nil
}

// progressLine is training_coverage.progress: schools, each once and at the
// furthest it has reached.
func progressLine(rows []coverageRow) [3]int {
	seen := [3]map[[2]string]bool{{}, {}, {}}
	for _, r := range rows {
		key := [2]string{r.schoolPK, r.trainingID}
		if r.scheduled() {
			seen[0][key] = true
		}
		if r.status == inProgress || r.status == completed {
			seen[1][key] = true
		}
		if r.status == completed {
			seen[2][key] = true
		}
	}
	return [3]int{len(seen[0]), len(seen[1]), len(seen[2])}
}

// Drawer is training_summary_schools_drawer for p.
func (s *Service) Drawer(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.PageDrawer, bool, error) {
	get := func(key string) string { return strings.TrimSpace(query.Get(key)) }
	target, err := ownProfile(ctx, s.db, get("staff"))
	if err != nil {
		return nil, true, err
	}
	may := false
	if target != nil {
		if may, err = s.mayRead(ctx, p, *target); err != nil {
			return nil, true, err
		}
	}
	if !may {
		return summaryRefusal("That training summary is not yours to open."), true, nil
	}
	now := s.now()
	training, err := findTraining(ctx, s.db, get("training"))
	if err != nil {
		return nil, true, err
	}
	if training == nil && get("training") != "" {
		return summaryRefusal("That training was not found."), true, nil
	}
	fy := get("fy")
	if fy == "" {
		fy = schooldirectory.OperationalFY(now)
	}
	course := ""
	if training != nil {
		course = training.id
	}
	every, err := coverageCommitments(ctx, s.db, []profile{*target}, fy, course, now)
	if err != nil {
		return nil, true, err
	}
	figure, label := "", ""
	for _, f := range drawerFigures {
		if f[0] == get("figure") {
			figure, label = f[0], f[1]
		}
	}
	rows := every
	delivery, narrowed := drawerDeliveries[get("delivery")]
	switch {
	case figure == showRemaining && training != nil:
		covered := map[string]bool{}
		for _, r := range every {
			covered[r.schoolPK] = true
		}
		if rows, err = uncovered(ctx, s.db, *target, *training, covered); err != nil {
			return nil, true, err
		}
	case narrowed && figure == "":
		label = delivery.label
		rows = slices.DeleteFunc(slices.Clone(every), func(r coverageRow) bool { return !slices.Contains(delivery.routes, r.route) })
	default:
		rows = ofFigure(every, figure)
	}
	rows = remark(slices.Clone(rows))
	refs := make([]string, 0, len(rows))
	for _, r := range rows {
		refs = append(refs, r.schoolPK)
	}
	codes, err := schoolcode.Lookup(ctx, s.db, refs)
	if err != nil {
		return nil, true, err
	}
	for i := range rows {
		rows[i].code = codes.Of(rows[i].schoolPK)
	}
	var summary *summaryRow
	if training != nil {
		all, err := summaryForStaff(ctx, s.db, []profile{*target}, fy, now)
		if err != nil {
			return nil, true, err
		}
		for i := range all {
			if all[i].trainingID == training.id {
				summary = &all[i]
			}
		}
	}
	return schoolsDrawer(*target, training, fy, figure, label, rows, progressLine(every), summary), true, nil
}

func schoolsDrawer(target profile, training *item, fy, figure, label string, rows []coverageRow, progress [3]int, summary *summaryRow) *screensv1.PageDrawer {
	name := "All trainings"
	if training != nil {
		name = training.name
	}
	count := len(schoolsOf(rows))
	subtitle := intcomma(count) + " school"
	if count != 1 {
		subtitle += "s"
	}
	if label != "" {
		subtitle = label + " · " + subtitle
	}
	d := &screensv1.PageDrawer{Title: collapse(name + " · " + target.display()), Subtitle: subtitle + " · FY " + fy, CancelLabel: "Close"}
	facts := func(pairs ...[2]string) {
		f := &screensv1.PageFacts{}
		for _, p := range pairs {
			f.Facts = append(f.Facts, &screensv1.PageFact{Label: p[0], Value: p[1]})
		}
		d.Items = append(d.Items, &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Facts{Facts: f}})
	}
	if summary != nil {
		ceiling, left := "None set", [2]string{"Not yet covered", "—"}
		if summary.ceiling != nil {
			ceiling, left = intcomma(*summary.ceiling), [2]string{"Remaining", intcomma(*summary.balance())}
		}
		line := [][2]string{{"Ceiling", ceiling}, {"Staff planned", intcomma(summary.inSchool)}, {"Partner assigned", intcomma(summary.partner)},
			{"Partner scheduled", intcomma(summary.partnerScheduled)}, {"Awaiting partner scheduling", intcomma(summary.awaitingPartner())},
			{"Group scheduled", intcomma(summary.group)}, {"Schools covered", intcomma(summary.total())}}
		if summary.ceiling != nil {
			line = append(line, left, [2]string{"Excess", intcomma(summary.excess())})
		}
		facts(append(line, [2]string{"Status", summary.flag()})...)
	}
	facts([2]string{"Scheduled", intcomma(progress[0])}, [2]string{"Started", intcomma(progress[1])}, [2]string{"Completed", intcomma(progress[2])})
	t := &screensv1.PageTable{Title: "Schools"}
	columns := []string{"School ID", "School", "Status", "Next Action", "Route"}
	if training == nil {
		columns = slices.Insert(columns, 2, "Training")
	}
	for _, c := range columns {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: c})
	}
	for _, r := range rows {
		status := &screensv1.PageCell{Text: rules.Coverage.StatusLabels[r.status], Tone: rules.Coverage.StatusTones[r.status]}
		if r.date != nil {
			status.Text += " · " + r.date.Format("2 Jan 2006")
		}
		switch {
		case r.activityID != "":
			status.Href = "/my-plan/" + r.activityID
		case r.assignmentID != "":
			status.Href = "/partner-oversight/"
		}
		route := rules.Coverage.RouteLabels[r.route]
		if route == "" {
			route = dash
		}
		for _, part := range []string{r.partner, r.cluster} {
			if part != "" {
				route += " · " + part
			}
		}
		if r.repeat {
			route += " · same school, counted once"
		}
		cells := []*screensv1.PageCell{plain(r.code), {Text: collapse(r.schoolName), Href: "/schools/" + r.schoolPK}, status,
			plain(r.nextAction()), plain(collapse(route))}
		if training == nil {
			cells = slices.Insert(cells, 2, plain(collapse(r.trainingName)))
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: cells})
	}
	if len(rows) == 0 {
		t.Columns = nil
		switch figure {
		case showRemaining:
			t.EmptyMessage = "Every school this person holds is covered for this training."
		case "awaiting":
			t.EmptyMessage = "No school is waiting for a partner to schedule it."
		default:
			t.EmptyMessage = "No school is covered for this training yet."
		}
	}
	if figure == showRemaining {
		t.Footnote = "The schools " + target.display() + " holds that take a training and have no commitment to this one yet: " +
			"not planned by staff, not assigned to a partner and on no group training for it."
	}
	d.Items = append(d.Items, &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Block{Block: &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: t}}}})
	return d
}
