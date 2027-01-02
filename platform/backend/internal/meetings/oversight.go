package meetings

import (
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// A regional lead's Planning page holds their own work and lists no school.
// The Regional Program Lead's plans oversight alone: their own
// coaching, trainings, visits, reviews and meetings. It lists no school; the
// schools are read under Planning oversight (the owner, 2026-12-28).

const (
	planningPath = "/planning"
	schoolsPath  = "/regional/program/oversight?tab=planning"
)

// plan is how a role that plans here reads its own work.
type plan struct {
	areas                      desk.Choices
	area                       func(Brief) string
	kind, all, about, title    string
	none, openLabel, openWhere string
}

var plansFor = map[string]plan{
	"RegionalProgramLead": {areas, Brief.area, "Kind of oversight", "All oversight", "Plan your oversight: coach Program Leads, train Program Leads and CCEOs, and follow how each country carries out its work.",
		"Planned oversight", "Nothing is planned for this year and these filters. Schedule coaching, a training or a visit to start.", "Open planning oversight", schoolsPath},
	"RegionalEducationTechnologyLead": {desk.Choices{{"visit", "Visits"}, {"meeting", "Meetings"}, {"training", "Workshops and training"}, {"other", "Other"}}, func(b Brief) string {
		switch b.Kind {
		case "visit", "meeting":
			return b.Kind
		case "training", "workshop", "orientation":
			return "training"
		}
		return "other"
	}, "Kind of work", "All work", "Your own visits, meetings and workshops, in one country or several. The Regional Vice President approves the money.",
		"Planned", "Nothing is planned for this year and these filters.", "", ""},
}

// areas are what a Regional Program Lead's plan is made of, in the order the
// role puts them.
var areas = desk.Choices{{"coaching", "Coaching"}, {"leads", "Program Lead training"}, {"officers", "CCEO training"}, {"visits", "Oversight visits"}, {"reviews", "Reviews and meetings"}, {"other", "Other oversight"}}

func (b Brief) area() string {
	switch {
	case b.Code == orgstructure.LeadershipCoaching:
		return "coaching"
	case b.Code == "REGIONAL_PL_TRAINING":
		return "leads"
	case b.Code == "REGIONAL_CCEO_TRAINING":
		return "officers"
	case b.Kind == "visit":
		return "visits"
	case b.Kind == "meeting" || b.Kind == "workshop":
		return "reviews"
	}
	return "other"
}

func (v *view) planning() (*screensv1.GetPageResponse, error) {
	own := plansFor[v.p.ActiveRole]
	list, err := Briefs(v.ctx, v.s.DB, v.allowed(), `s.owner_user_id = $2 AND s.fy = $3 ORDER BY s.starts_at, s.id`, v.p.UserID, v.fy)
	if err != nil {
		return nil, err
	}
	year := &screensv1.PageFilter{Name: "fy", Label: "Fiscal year", Value: v.fy}
	for _, y := range schooldirectory.FYOptions(v.now) {
		year.Options = append(year.Options, &screensv1.PageFilterOption{Value: y, Label: "FY" + y})
	}
	area, in := v.query.Get("area"), v.query.Get("country")
	kinds := &screensv1.PageFilter{Name: "area", Label: own.kind, Value: area, Options: []*screensv1.PageFilterOption{{Label: own.all}}}
	where := &screensv1.PageFilter{Name: "country", Label: "Country", Value: in, Options: []*screensv1.PageFilterOption{{Label: "Every country"}}}
	for _, r := range v.regions {
		for _, c := range v.countries(r.ID) {
			where.Options = append(where.Options, &screensv1.PageFilterOption{Value: c.Name, Label: c.Name})
		}
	}
	metrics := []*screensv1.PageMetric{}
	for _, a := range own.areas {
		kinds.Options = append(kinds.Options, &screensv1.PageFilterOption{Value: a[0], Label: a[1]})
		planned, held := 0, 0
		for _, x := range list {
			if own.area(x) == a[0] && x.Status == Planned {
				planned++
			} else if own.area(x) == a[0] && x.Status == Completed {
				held++
			}
		}
		metrics = append(metrics, regional.MetricOf(a[1], regional.Count(planned), regional.Count(held)+" held this year", planningPath+"?fy="+v.fy+"&area="+a[0]))
	}
	find := strings.ToLower(strings.TrimSpace(v.query.Get("q")))
	// The next days carry what is needed on the way, so the page read here
	// still says it where there is no signal.
	ahead, err := v.s.Ahead(v.ctx, v.p)
	if err != nil {
		return nil, err
	}
	next, past := []*screensv1.PageRow{}, []*screensv1.PageRow{}
	for _, x := range list {
		if area != "" && own.area(x) != area || in != "" && !slices.Contains(x.Countries, in) || find != "" && !strings.Contains(strings.ToLower(x.Title+" "+x.Item), find) {
			continue
		}
		text, tone := x.State(v.now)
		r := regional.RowOf(regional.Cell(x.Starts.In(homecountry.Zone()).Format("2 Jan 2006 15:04")), regional.Link(x.Title, Root+"/"+x.ID), regional.Cell(x.Item), regional.Cell(strings.Join(x.Countries, ", ")), regional.Cell(people(x)), regional.Cell(Modes.Label(x.Mode)), regional.Badge(text, tone))
		x.offer(r, v.now)
		if i := slices.IndexFunc(ahead, func(c Carried) bool { return c.ID == x.ID }); i >= 0 {
			r.Details = append(r.Details, &screensv1.PageFact{Label: "Where", Value: ahead[i].Place})
			for _, line := range ahead[i].Lines {
				label, words, _ := strings.Cut(line, ": ")
				r.Details = append(r.Details, &screensv1.PageFact{Label: label, Value: words})
			}
		}
		if x.Status == Planned {
			next = append(next, r)
		} else {
			past = append(past, r)
		}
	}
	columns := func() []*screensv1.PageColumn {
		return []*screensv1.PageColumn{regional.Col("When (" + homecountry.ClockName() + ")"), regional.Col("Title"), regional.Col("Activity"), regional.Col("Countries"), regional.Num("People"), regional.Col("Mode"), regional.Col("Status")}
	}
	slices.Reverse(past)
	out := &screensv1.GetPageResponse{Header: &screensv1.PageHeader{Eyebrow: v.regions[0].Name, Title: "Planning", Description: own.about}}
	if own.openWhere != "" {
		out.Header.Actions = []*screensv1.PageAction{desk.Button(own.openLabel, own.openWhere, false)}
		out.Header.Actions[0].Drawer = false
	}
	out.Blocks = []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Filters{Filters: &screensv1.PageFilters{Filters: []*screensv1.PageFilter{year, kinds, where}}}}, regional.Strip("", metrics...),
		regional.Paged(own.title, own.none, columns(), next, v.query, "planned_page")}
	if len(past) > 0 {
		out.Blocks = append(out.Blocks, regional.Paged("Held or cancelled", "", columns(), past, v.query, "past_page"))
	}
	return out, nil
}

// offer puts what the organizer may do next on a meeting's row.
func (b Brief) offer(r *screensv1.PageRow, now time.Time) {
	if b.Status != Planned {
		return
	}
	at := Root + "/" + b.ID
	if b.Starts.Before(now) || b.Started != nil {
		desk.Act(r, desk.Menu("Complete", at+"/complete"))
	}
	if b.Started == nil {
		desk.Act(r, desk.Menu("Start", at+"/start"), desk.Menu("Reschedule", at+"/move"))
	}
	desk.Act(r, desk.Menu("Edit", at+"/edit"), desk.Menu("Add people", at+"/people"))
	if b.Starts.After(now) {
		if b.Sent == nil {
			desk.Act(r, desk.Menu("Send invitations", at+"/send"))
		} else {
			desk.Act(r, desk.Menu("Send a reminder", at+"/remind"))
		}
	}
	if b.Started == nil {
		desk.Act(r, desk.Menu("Cancel", at+"/cancel"))
	}
}
