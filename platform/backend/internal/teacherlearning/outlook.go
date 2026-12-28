package teacherlearning

import (
	"context"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/learnerstate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// Progress is how far one course's teachers are, as the analytics worker
// needs it: counts, and no name.
type Progress struct {
	Course                      string
	Onboarded, Completed, Quiet int
	// Elapsed is how much of its cohorts' time is over, from 0 to 1.
	Elapsed float64
	// Months are its registrations, oldest first.
	Months []int
}

// Outlook is what the worker makes of one course: where its registrations are
// going and the share that will complete at this pace.
type Outlook struct {
	Course, Trend, Why string
	Expected           *float64
	AtRisk             bool
}

// Forecaster is the Python analytics worker. It reads what it is sent and
// changes nothing.
type Forecaster interface {
	TeacherLearning(ctx context.Context, list []Progress) ([]Outlook, error)
}

// trends are the worker's words for where registrations are going.
var trends = map[string]string{"rising": "Rising", "falling": "Falling", "steady": "Steady"}

// outlook is the worker's reading of the chosen year. Without the worker the
// page stands as it is: everything it counts is counted here.
func (v *view) outlook() (*screensv1.PageBlock, error) {
	if v.s.Trends == nil {
		return nil, nil
	}
	w := v.yearly()
	w.and("h.status <> 'archived'")
	type line struct {
		Course                      string
		Onboarded, Completed, Quiet int
		Elapsed                     *float64
	}
	list, err := rowsOf[line](v.ctx, v.s.DB, "reading how far the courses are", `SELECT k.name, (count(*) FILTER (WHERE `+learnerstate.Of("onboarded")+`))::int, (count(*) FILTER (WHERE a.completed_on IS NOT NULL))::int, (count(*) FILTER (WHERE `+learnerstate.Of("inactive")+`))::int,
 avg(LEAST(1, GREATEST(0, (current_date - h.starts_on)::float8 / GREATEST(1, h.ends_on - h.starts_on))))::float8 FROM `+from+` WHERE `+w.sql()+` GROUP BY 1 ORDER BY 1`, w.args...)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	type month struct {
		Course string
		At     time.Time
		N      int
	}
	months, err := rowsOf[month](v.ctx, v.s.DB, "reading the months", `SELECT k.name, date_trunc('month', a.created_at), count(*)::int FROM `+from+` WHERE `+w.sql()+` GROUP BY 1, 2`, w.args...)
	if err != nil {
		return nil, err
	}
	by := map[string]map[string]int{}
	for _, m := range months {
		if by[m.Course] == nil {
			by[m.Course] = map[string]int{}
		}
		by[m.Course][m.At.UTC().Format("2006-01")] += m.N
	}
	start, until := v.span()
	ask := []Progress{}
	for _, x := range list {
		p := Progress{Course: x.Course, Onboarded: x.Onboarded, Completed: x.Completed, Quiet: x.Quiet}
		if x.Elapsed != nil {
			p.Elapsed = *x.Elapsed
		}
		for m := start; m.Before(until) && !m.After(v.now); m = m.AddDate(0, 1, 0) {
			p.Months = append(p.Months, by[x.Course][m.Format("2006-01")])
		}
		ask = append(ask, p)
	}
	said, err := v.s.Trends.TeacherLearning(v.ctx, ask)
	if err != nil {
		// The worker is an extra reader; the figures above are complete
		// without it.
		return regional.Note("The outlook is not available just now."), nil
	}
	rows := []*screensv1.PageRow{}
	for _, x := range said {
		risk := regional.Badge("On course", "success")
		if x.AtRisk {
			risk = regional.Badge("Needs attention", "warning")
		}
		if x.Expected == nil {
			risk = regional.Badge("Too early to say", "neutral")
		}
		rows = append(rows, regional.RowOf(regional.Cell(x.Course), regional.Cell(first(trends[x.Trend], "Too few months to say")), regional.Cell(regional.Percent(x.Expected)), risk, regional.Cell(x.Why)))
	}
	return regional.Table("Outlook", "", cols("Course", "Registrations are", "#Expected to complete", "Standing", "Because"), rows), nil
}
