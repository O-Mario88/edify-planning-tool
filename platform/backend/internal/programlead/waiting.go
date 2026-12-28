package programlead

import (
	"context"
	"slices"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// Ask is something that waits for a person here. Follow-ups are tasks and
// are on the To-Do list as such; these are the rest.
type Ask struct {
	Key, ID, Title, About, Label string
	// Page is where it is answered, Shape the same with {id} for the id.
	Page, Shape string
	Due         *time.Time
}

// Waiting is what waits for a person now, each opening where it is answered.
func (s *Service) Waiting(ctx context.Context, p auth.Principal) ([]Ask, error) {
	if p.UserID == "" || p.InActingAppointment {
		return nil, nil
	}
	r, err := open(ctx, s.db, p, s.region.Today())
	if err != nil {
		return nil, err
	}
	out := []Ask{}
	add := func(key, id, title, about, label, page string, due *time.Time) {
		shape := page
		if id != "" {
			page, shape = page+"/"+id, page+"/{id}"
		}
		out = append(out, Ask{key, id, title, about, label, page, shape, due})
	}
	// A supervisor may be outside every position, so this is asked of anyone.
	needs, err := readNeeds(ctx, s.db, `n.supervisor_id = $1 AND n.status = 'recommended' ORDER BY n.created_at, n.id LIMIT 50`, p.UserID)
	if err != nil {
		return nil, err
	}
	for _, n := range needs {
		add("need-"+n.ID, "", "Answer a Development Recommendation", n.StaffName, "Open", peoplePage+"?tab=needs", nil)
	}
	coaching, err := readCoaching(ctx, s.db, `g.coach_id = $1 AND g.status = 'active' AND g.next_on <= $2::date ORDER BY g.next_on, g.id LIMIT 50`, p.UserID, r.today)
	if err != nil {
		return nil, err
	}
	for _, g := range coaching {
		add("coaching", g.ID, "Record a Coaching Session", g.names(), "Open", peoplePage, g.Next)
	}
	if !r.anywhere(func(c string) bool { return r.reviewsWork(c) || r.judges(c) }) {
		return out, nil
	}
	regions := []string{}
	for _, g := range r.regionList() {
		regions = append(regions, g.ID)
	}
	reports, err := readReports(ctx, s.db, `w.region_id::text = ANY($1) AND (w.status IN ('submitted', 'clarify', 'returned') OR w.status = 'draft' AND w.period_end < $2::date) ORDER BY w.period_end, w.id LIMIT 200`, regions, r.today)
	if err != nil {
		return nil, err
	}
	for _, w := range reports {
		week := w.Ends.AddDate(0, 0, 7)
		switch {
		case r.writes(w) && w.Status == "draft":
			add("report", w.ID, "Finish a Program Report", r.reportName(w)+", "+spanWords(w), "Open", reportPage, &week)
		case r.writes(w) && w.Status == "clarify":
			add("report", w.ID, "Answer About a Report", r.reportName(w), "Open", reportPage, nil)
		case r.writes(w) && w.Status == "returned":
			add("report", w.ID, "Revise a Returned Report", r.reportName(w), "Open", reportPage, nil)
		case r.decides(w) && w.Status == "submitted":
			add("report", w.ID, "Read a Program Report", r.reportName(w)+", "+spanWords(w), "Open", reportPage, nil)
		}
	}
	reviews, err := readReviews(ctx, s.db, `w.region_id::text = ANY($1) AND w.status IN ('planned', 'scheduled', 'in_progress') AND w.held_on <= $2::date + 1 ORDER BY w.held_on, w.id LIMIT 100`, regions, r.today)
	if err != nil {
		return nil, err
	}
	for _, w := range reviews {
		if r.leads(w.Country) || w.Status != "planned" && r.directs(w.Country) {
			held := w.Held
			add("review", w.ID, "Hold a Country Review", w.name(r.nameOf(w.Country)), "Open", reviewPage, &held)
		}
	}
	type one struct{ ID, Region, Country, About string }
	rubrics, err := collect[one](ctx, s.db, "reading the rubrics waiting", `SELECT id::text, region_id::text, '', title FROM program_lead.rubric WHERE status = 'submitted' AND region_id::text = ANY($1) ORDER BY created_at, id`, regions)
	if err != nil {
		return nil, err
	}
	for _, x := range rubrics {
		if r.Leads(x.Region) {
			add("rubric-"+x.ID, "", "Approve a Quality Rubric", x.About, "Open", qualityPage+"?tab=rubrics", nil)
		}
	}
	uses, err := collect[one](ctx, s.db, "reading the practices waiting", `SELECT g.id::text, g.region_id::text, u.country_id::text, g.title FROM program_lead.practice_use u JOIN program_lead.practice g ON g.id = u.practice_id AND g.withdrawn_at IS NULL WHERE u.status = 'recommended' AND g.region_id::text = ANY($1) ORDER BY u.created_at, u.id`, regions)
	if err != nil {
		return nil, err
	}
	for _, x := range uses {
		if r.directs(x.Country) {
			add("practice", x.ID, "Answer a Good Practice", x.About, "Open", practicePage, nil)
		}
	}
	weights, err := readWeightings(ctx, s.db, `w.region_id::text = ANY($1) AND w.status = 'proposed' ORDER BY w.fy, w.id`, regions)
	if err != nil {
		return nil, err
	}
	for _, w := range weights {
		if w.HR == "" && r.staffs(w.Region) || w.VP == "" && r.Leads(w.Region) {
			add("weights-"+w.ID, "", "Approve Performance Weights", "Regional Program Lead, FY"+w.FY, "Open", performancePage+"?fy="+w.FY, nil)
		}
	}
	return out, nil
}

// personnel are the Human Resources staff of a country and of its region.
func (r *reader) personnel(ctx ctxt, at place) ([]string, error) {
	hr, err := r.people(ctx, at.ID, roleHR)
	if err != nil {
		return nil, err
	}
	out := usersOf(r.holdersOf(at.Region.ID, "", orgstructure.HRD))
	for _, x := range hr {
		if !slices.Contains(out, x.User) {
			out = append(out, x.User)
		}
	}
	return out, nil
}

// employs is whether they do a country's Human Resources.
func (r *reader) employs(country string) bool {
	at, ok := r.placeOf(country)
	return ok && (r.staffs(at.Region.ID) || r.works(country, roleHR))
}
