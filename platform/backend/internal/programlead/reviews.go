package programlead

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Country reviews. The figures come by themselves; the people in the room
// add what they make of them and what will be done. When a review is
// completed its figures are kept as they were, and what was decided opens
// the next one.

const reviewPage = Root + "/reviews"

var rhythms = desk.Choices{{"weekly", "Weekly"}, {"monthly", "Monthly"}, {"quarterly", "Quarterly"}, {"mid_year", "Mid-year"}, {"annual", "Annual"}, {"visit", "Country visit"}}

func reviewForms() []act {
	at := "/reviews/([0-9a-f-]{36})"
	return []act{
		{"/reviews/new", newReview, saveReview},
		{at + "/confirm", reviewMove("Confirm the day", "The Country Director is told the day and what it is about.", "planned"), moveReview("scheduled")},
		{at + "/reschedule", rescheduleForm, saveReschedule},
		{at + "/start", reviewMove("Start review", "The figures stay live until you complete it.", "planned", "scheduled"), moveReview("in_progress")},
		{at + "/comment", commentForm, saveComment},
		{at + "/complete", completeForm, saveComplete},
		{at + "/close", reviewMove("Close review", "Every action from it is settled.", "completed"), moveReview("closed")},
		{at + "/cancel", reviewMove("Cancel review", "It stays on record as cancelled.", "planned", "scheduled"), moveReview("cancelled")},
	}
}

// area is one line of a review: what was asked, what was reached, and which
// way it is going.
type area struct {
	Key, Label, Target, Actual, Variance, Trend, Tone, Issue string
	// Year is whether it is of the year so far, not of the period.
	Year bool
}

// empty is a line with nothing to say: none was due and none was done.
func (a area) empty() bool { return a.Target == "0" && a.Actual == "0" }

type pack struct {
	At    time.Time
	Areas []area
	// Notes are the figures that have no target of their own.
	Notes [][2]string
}

type review struct {
	ID, Region, Country, Rhythm, FY                    string
	Starts, Ends, Held                                 time.Time
	Status, Purpose, Summary, Decisions, Previous, Who string
	Pack                                               *pack
	Open, Late                                         int
	Completed                                          *time.Time
}

const reviewSQL = `SELECT w.id::text, w.region_id::text, w.country_id::text, w.rhythm, w.fy, w.period_start, w.period_end, w.held_on, w.status, w.purpose, w.summary, w.decisions, COALESCE(w.previous_id::text, ''), COALESCE(u.name, ''), w.pack,
 (SELECT count(*)::int FROM program_lead.follow_up f JOIN hr_extra_assignment x ON x.id = f.task_id WHERE f.origin_kind = 'review' AND f.origin_id = w.id AND f.root_id IS NULL AND x.status NOT IN ('verified', 'cancelled')),
 (SELECT count(*)::int FROM program_lead.follow_up f JOIN hr_extra_assignment x ON x.id = f.task_id WHERE f.origin_kind = 'review' AND f.origin_id = w.id AND f.root_id IS NULL AND x.status NOT IN ('submitted', 'verified', 'cancelled') AND x.due_date < current_date), w.completed_at
 FROM program_lead.review w LEFT JOIN "user" u ON u.id = w.created_by WHERE `

func readReviews(ctx ctxt, q orgstructure.Querier, where string, args ...any) ([]review, error) {
	return collect[review](ctx, q, "reading the reviews", reviewSQL+where, args...)
}

// state is what a review is in now: a completed one waits for its actions.
func (w review) state() (string, string) {
	switch w.Status {
	case "planned":
		return "Planned", "neutral"
	case "scheduled":
		return "Scheduled", "info"
	case "in_progress":
		return "In progress", "warning"
	case "completed":
		if w.Late > 0 {
			return "Follow-up due", "danger"
		}
		if w.Open > 0 {
			return "Actions outstanding", "warning"
		}
		return "Completed", "success"
	case "closed":
		return "Closed", "success"
	}
	return "Cancelled", "neutral"
}

func (w review) name(in string) string {
	return in + ", " + lower1(rhythms.Label(w.Rhythm)) + " review"
}

// periodOf is the last whole period before the day a review is held: what a
// monthly review in January reviews is December.
func periodOf(rhythm string, held time.Time) (from, to time.Time) {
	month := time.Date(held.Year(), held.Month(), 1, 0, 0, 0, 0, time.UTC)
	fy := schooldirectory.FYOfDay(held)
	starts, _ := regional.YearDays(fy)
	switch rhythm {
	case "weekly":
		monday := held.AddDate(0, 0, -(int(held.Weekday())+6)%7)
		return monday.AddDate(0, 0, -7), monday.AddDate(0, 0, -1)
	case "monthly":
		return month.AddDate(0, -1, 0), month.AddDate(0, 0, -1)
	case "quarterly":
		quarter := starts
		for !quarter.AddDate(0, 3, 0).After(held) {
			quarter = quarter.AddDate(0, 3, 0)
		}
		return quarter.AddDate(0, -3, 0), quarter.AddDate(0, 0, -1)
	case "mid_year":
		if half := starts.AddDate(0, 6, 0); held.Before(half) {
			return starts, held
		}
		return starts, starts.AddDate(0, 6, -1)
	case "annual":
		if held.Before(starts.AddDate(0, 3, 0)) {
			return starts.AddDate(-1, 0, 0), starts.AddDate(0, 0, -1)
		}
		return starts, held
	}
	return starts, held // A visit looks at the year so far.
}

func newReview(c *call) (*sheet, error) {
	places := c.who.places(c.who.leads)
	if len(places) == 0 {
		return nil, closed()
	}
	value := c.Query.Get("country_id")
	if value == "" && len(places) == 1 {
		value = places[0].ID
	}
	return &sheet{title: "Plan a country review", submit: "Plan review", in: []in{{name: "country", label: "Country", kind: "select", must: true, pick: countryChoices(places), value: value, blank: "Choose a country"},
		{name: "rhythm", label: "Kind of review", kind: "select", must: true, pick: rhythms, value: "monthly", help: "It covers the last whole week, month, quarter or half-year before the day it is held."},
		{name: "held_on", label: "Day", kind: "date", must: true, ahead: true, value: inDays(7, c.Today())}, {name: "purpose", label: "What it is about", kind: "textarea", long: 1000, place: "Leave it empty for the usual review of every area"}}}, nil
}

func saveReview(c *call, _ *sheet) (desk.Answer, error) {
	none := desk.Answer{}
	at, _ := c.who.placeOf(c.text("country"))
	held := *c.day("held_on")
	if err := c.OpenDay(held); err != nil {
		return none, err
	}
	from, to := periodOf(c.text("rhythm"), held)
	same, err := readReviews(c, c.Q, `w.country_id = $1::uuid AND w.rhythm = $2 AND w.period_start = $3 AND w.status <> 'cancelled' LIMIT 1`, at.ID, c.text("rhythm"), from)
	if err != nil {
		return none, err
	}
	if len(same) > 0 && c.text("rhythm") != "visit" {
		return none, desk.Refuse("%s already has this review, for %s to %s.", at.Name, dayWords(from), dayWords(to))
	}
	var id string
	if _, err := c.One(`INSERT INTO program_lead.review (region_id, country_id, rhythm, fy, period_start, period_end, held_on, purpose, previous_id, created_by, created_at)
 VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, (SELECT id FROM program_lead.review WHERE country_id = $2::uuid AND status IN ('completed', 'closed') ORDER BY held_on DESC, completed_at DESC LIMIT 1), $9, $10) RETURNING id::text`,
		[]any{at.Region.ID, at.ID, c.text("rhythm"), schooldirectory.FYOfDay(to), from, to, held, c.text("purpose"), c.Person.UserID, c.Now}, &id); err != nil {
		return none, err
	}
	return done("Review planned.", reviewPage+"/"+id), c.Audit("program_lead.review_planned", "ProgramReview", id, map[string]any{"country": at.Name, "rhythm": c.text("rhythm"), "held_on": held.Format(time.DateOnly)})
}

// review is the review a form is about, for the Regional Program Lead (or
// whoever else is admitted) and only in the states given.
func (c *call) review(admits func(string) bool, from ...string) (review, error) {
	list, err := readReviews(c, c.Q, `w.id::text = $1`+c.lock("w"), c.Args[0])
	if err != nil {
		return review{}, err
	}
	if len(list) == 0 || !admits(list[0].Country) || !slices.Contains(from, list[0].Status) {
		return review{}, closed()
	}
	return list[0], nil
}

func reviewMove(title, line string, from ...string) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		w, err := c.review(c.who.leads, from...)
		if err != nil {
			return nil, err
		}
		if title == "Close review" && w.Open > 0 {
			return nil, desk.Refuse("%s still open. Settle them first.", regional.Plural(w.Open, "action is", "actions are"))
		}
		return &sheet{title: title, sub: w.name(c.who.nameOf(w.Country)), submit: title, about: w, above: []*desk.Item{desk.Facts("Day", dayWords(w.Held), "Covers", dayWords(w.Starts)+" to "+dayWords(w.Ends)), desk.Line(line)}}, nil
	}
}

func moveReview(to string) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, f *sheet) (desk.Answer, error) {
		w, none := f.about.(review), desk.Answer{}
		at := map[string]string{"in_progress": ", started_at = $3", "closed": ", closed_at = $3"}[to]
		args := []any{w.ID, to}
		if at != "" {
			args = append(args, c.Now)
		}
		if _, err := c.Exec(`UPDATE program_lead.review SET status = $2`+at+` WHERE id::text = $1`, args...); err != nil {
			return none, err
		}
		name := w.name(c.who.nameOf(w.Country))
		director := usersOf(c.who.holdersOf(w.Region, w.Country, orgstructure.CD))
		switch to {
		case "scheduled":
			body := dayWords(w.Held) + ". It covers " + dayWords(w.Starts) + " to " + dayWords(w.Ends) + "."
			if w.Purpose != "" {
				body += " " + w.Purpose
			}
			c.says("review", w.ID, "Country review: "+dayWords(w.Held), body, "high", director...)
		case "cancelled":
			if w.Status == "scheduled" {
				c.says("review", w.ID, "Country review cancelled", name+", "+dayWords(w.Held)+".", "normal", director...)
			}
		case "closed":
			c.says("review", w.ID, "Country review closed", name+": every action is settled.", "normal", director...)
		}
		return done(map[string]string{"scheduled": "Day confirmed.", "in_progress": "Review started.", "closed": "Review closed.", "cancelled": "Review cancelled."}[to], reviewPage+"/"+w.ID), c.Audit("program_lead.review_"+to, "ProgramReview", w.ID, nil)
	}
}

func rescheduleForm(c *call) (*sheet, error) {
	w, err := c.review(c.who.leads, "planned", "scheduled")
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Change the day", sub: w.name(c.who.nameOf(w.Country)), submit: "Change day", about: w, in: []in{{name: "held_on", label: "New day", kind: "date", must: true, ahead: true, value: w.Held.Format(time.DateOnly), help: "The period it covers stays the same."}}}, nil
}

func saveReschedule(c *call, f *sheet) (desk.Answer, error) {
	w, none := f.about.(review), desk.Answer{}
	day := *c.day("held_on")
	if err := c.OpenDay(day); err != nil {
		return none, err
	}
	if _, err := c.Exec(`UPDATE program_lead.review SET held_on = $2, reminded_on = NULL WHERE id::text = $1`, w.ID, day); err != nil {
		return none, err
	}
	if w.Status == "scheduled" {
		c.says("review", w.ID, "Country review moved to "+dayWords(day), "It was "+dayWords(w.Held)+".", "high", usersOf(c.who.holdersOf(w.Region, w.Country, orgstructure.CD))...)
	}
	return done("Day changed."), c.Audit("program_lead.review_moved", "ProgramReview", w.ID, map[string]any{"from": w.Held.Format(time.DateOnly), "to": day.Format(time.DateOnly)})
}

var areaNames = desk.Choices{{"priorities", "Priorities"}, {"planning", "School visits planned"}, {"visits", "School visits"}, {"training", "Training"}, {"core", "Core package"}, {"ssa", "SSA improvement"}, {"clusters", "Cluster meetings"}, {"partners", "Partner delivery"}, {"verified", "Verification"},
	{"edtech", "Education Technology"}, {"business", "Business Transformation"}, {"projects", "Special Projects"}, {"money", "Budget used"}, {"general", "The country as a whole"}}

// reviewer is whether they take part in a country's reviews: they comment.
func (r *reader) reviewer(country string) bool { return r.leads(country) || r.directs(country) }

func commentForm(c *call) (*sheet, error) {
	w, err := c.review(c.who.reviewer, "scheduled", "in_progress", "completed")
	if err != nil {
		return nil, err
	}
	area := c.Query.Get("area")
	if !areaNames.Has(area) {
		area = "general"
	}
	return &sheet{title: "Add a comment", sub: w.name(c.who.nameOf(w.Country)), submit: "Add comment", about: w, in: []in{{name: "area", label: "About", kind: "select", must: true, pick: areaNames, value: area}, {name: "comment", label: "Comment", kind: "textarea", must: true}}}, nil
}

func saveComment(c *call, f *sheet) (desk.Answer, error) {
	w := f.about.(review)
	_, err := c.Exec(`INSERT INTO program_lead.review_line (review_id, area, comment, by_user_id, at) VALUES ($1::uuid, $2, $3, $4, $5)`, w.ID, c.text("area"), c.text("comment"), c.Person.UserID, c.Now)
	return done("Comment added."), err
}

func completeForm(c *call) (*sheet, error) {
	w, err := c.review(c.who.leads, "in_progress")
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Complete review", sub: w.name(c.who.nameOf(w.Country)), submit: "Complete review", about: w, above: []*desk.Item{desk.Line("The figures are kept as they are now, and the Country Director is told what was decided.")},
		in: []in{{name: "summary", label: "Summary", kind: "textarea", must: true}, {name: "decisions", label: "What was decided", kind: "textarea", must: true, help: "It opens the next review of this country."}, {name: "attachment", label: "Minutes or another document", kind: "file"}}}, nil
}

func saveComplete(c *call, f *sheet) (desk.Answer, error) {
	w, none := f.about.(review), desk.Answer{}
	at, ok := c.who.placeOf(w.Country)
	if !ok {
		return none, closed()
	}
	p, err := c.s.pack(c, c.who, at, w.FY, w.Starts, w.Ends)
	if err != nil {
		return none, err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return none, err
	}
	if _, err := c.Exec(`UPDATE program_lead.review SET status = 'completed', summary = $2, decisions = $3, pack = $4, completed_at = $5 WHERE id::text = $1`, w.ID, c.text("summary"), c.text("decisions"), raw, c.Now); err != nil {
		return none, err
	}
	if err := c.keepFile("review", w.ID, "attachment"); err != nil {
		return none, err
	}
	c.says("review", w.ID, "Country review completed", c.text("decisions"), "normal", usersOf(c.who.holdersOf(w.Region, w.Country, orgstructure.CD))...)
	return done("Review completed.", reviewPage+"/"+w.ID), c.Audit("program_lead.review_completed", "ProgramReview", w.ID, nil)
}

// pack is a country's figures for a period, each against what was asked and
// against the period of the same length before it.
func (s *Service) pack(ctx ctxt, r *reader, at place, fy string, from, to time.Time) (*pack, error) {
	t, err := s.facts(ctx, []string{at.ID}, fy)
	if err != nil {
		return nil, err
	}
	p := &pack{At: s.now()}
	read := func(a, b time.Time) tally {
		all, _ := t.tallies(&sieve{From: &a, To: &b}, groupings[0])
		return all
	}
	now := read(from, to)
	days := int(to.Sub(from).Hours()/24) + 1
	before := read(from.AddDate(0, 0, -days), from.AddDate(0, 0, -1))
	compare := from.AddDate(0, 0, -days).After(first(regional.YearDays(fy)).AddDate(0, 0, -1))
	add := func(key, issue string, target, actual int, was *float64) {
		share := regional.ShareOf(actual, target)
		a := area{Key: key, Label: areaNames.Label(key), Target: regional.Count(target), Actual: regional.Count(actual), Variance: signedWhole(actual - target), Trend: regional.None, Tone: toneOf(share), Issue: issue}
		if target == 0 {
			a.Tone, a.Variance = "neutral", regional.None
		}
		if share != nil && was != nil && compare {
			d := *share - *was
			switch {
			case d > 2:
				a.Trend = "Up from " + regional.Percent(was)
			case d < -2:
				a.Trend = "Down from " + regional.Percent(was)
			default:
				a.Trend = "Steady at " + regional.Percent(was)
			}
		}
		p.Areas = append(p.Areas, a)
	}
	line := func(a area) { p.Areas = append(p.Areas, a) }
	// year marks the line just added as the year's.
	year := func() { p.Areas[len(p.Areas)-1].Year = true }
	for _, cd := range r.holdersOf(at.Region.ID, at.ID, orgstructure.CD) {
		c, err := s.region.ContractOf(ctx, cd, fy)
		if err != nil {
			return nil, err
		}
		if c.Pct != nil {
			d := *c.Pct - 100
			line(area{Key: "priorities", Label: areaNames.Label("priorities"), Target: "100%", Actual: regional.Percent(c.Pct), Variance: signed(&d), Trend: regional.None, Tone: toneOf(c.Pct), Issue: "priority", Year: true})
		}
		break
	}
	if now.Demand > 0 {
		add("planning", "planning", now.Demand, now.Covered, nil)
		year()
	}
	add("visits", "execution", now.Visits, now.VisitsDone, regional.ShareOf(before.VisitsDone, before.Visits))
	add("training", "training", now.Trainings, now.TrainingsDone, regional.ShareOf(before.TrainingsDone, before.Trainings))
	add("core", "package", now.Core, now.OnPace, nil)
	year()
	add("ssa", "ssa", now.Compared, now.Improved, nil)
	year()
	if n := len(p.Areas) - 1; now.Compared > 0 {
		p.Areas[n].Trend = "Average " + signed(now.change())
	}
	add("clusters", "attendance", now.Meetings, now.MeetingsDone, regional.ShareOf(before.MeetingsDone, before.Meetings))
	add("partners", "partner", now.ByPartner, now.PartnerDone, regional.ShareOf(before.PartnerDone, before.ByPartner))
	add("verified", "execution", now.Owed, now.Verified, regional.ShareOf(before.Verified, before.Owed))
	ids := []string{at.ID}
	program, err := s.region.ProgrammeByCountry(ctx, ids, fy)
	if err != nil {
		return nil, err
	}
	tech, err := s.region.TechnologyByCountry(ctx, ids, fy)
	if err != nil {
		return nil, err
	}
	online, err := s.region.OnlineByCountry(ctx, ids, fy)
	if err != nil {
		return nil, err
	}
	loans, err := s.region.LendingByCountry(ctx, ids, fy)
	if err != nil {
		return nil, err
	}
	money, err := s.region.MoneyByCountry(ctx, ids, fy)
	if err != nil {
		return nil, err
	}
	g, x, o, l, m := program[at.ID], tech[at.ID], online[at.ID], loans[at.ID], money[at.ID]
	add("edtech", "edtech", g.Schools, x.Schools, nil)
	year()
	add("projects", "execution", g.ProjectActivities, g.ProjectDelivered, nil)
	year()
	if m.Envelope > 0 {
		used := float64(m.Accounted) / float64(m.Envelope) * 100
		line(area{Key: "money", Label: areaNames.Label("money"), Target: regional.MoneyOf(m.Currency, m.Envelope), Actual: regional.MoneyOf(m.Currency, m.Accounted), Variance: regional.MoneyOf(m.Currency, m.Accounted-m.Envelope), Trend: regional.Percent(&used) + " used", Tone: "neutral", Issue: "execution", Year: true})
	}
	p.Notes = [][2]string{{"Schools", regional.Count(now.Schools)}, {"Schools needing attention", regional.Count(now.Attention)}, {"Activities overdue", regional.Count(now.Overdue)}, {"Teachers who attended trainings", regional.Count(now.Teachers)}, {"School leaders who attended", regional.Count(now.Leaders)},
		{"Loans paid out this year", regional.Count(l.LoansDisbursed)}, {"Schools financed", regional.Count(l.SchoolsImpacted)}, {"Online sessions held", regional.Count(o.Held)}, {"Online training completed", regional.Count(o.Completed)}}
	return p, nil
}

func (v *view) reviews(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) == 1 {
		return v.reviewed(args[0])
	}
	if len(args) > 1 {
		return nil, pagegate.ErrNotAvailable
	}
	list, err := readReviews(v.ctx, v.s.db, `w.fy = $1 AND w.country_id::text = ANY($2) ORDER BY w.held_on DESC, w.id`, v.fy, idsOf(v.countries))
	if err != nil {
		return nil, err
	}
	h := v.header("Country Reviews", "Regular reviews of each country's program: the figures, what was decided and what is still open.")
	if v.may(v.leads) {
		h.Actions = append(h.Actions, desk.Button("Plan a review", reviewPage+"/new", true))
	}
	rows, coming, open := []*screensv1.PageRow{}, 0, 0
	last := map[string]time.Time{}
	for _, w := range list {
		if w.Status == "planned" && !v.leads(w.Country) {
			continue // The country is told once the day is confirmed.
		}
		state, tone := w.state()
		if w.Status == "planned" || w.Status == "scheduled" {
			coming++
		}
		open += w.Open
		if (w.Status == "completed" || w.Status == "closed") && last[w.Country].Before(w.Held) {
			last[w.Country] = w.Held
		}
		rows = append(rows, regional.RowOf(regional.Link(w.name(v.nameOf(w.Country)), reviewPage+"/"+w.ID), regional.Cell(dayWords(w.Starts)+" to "+dayWords(w.Ends)), regional.Cell(dayWords(w.Held)), num(w.Open), regional.Badge(state, tone)))
	}
	never := []string{}
	for _, p := range v.countries {
		if last[p.ID].IsZero() {
			never = append(never, p.Name)
		}
	}
	strip := regional.Strip("", regional.MetricOf("Coming up", regional.Count(coming), "Planned or scheduled", ""), regional.MetricOf("Actions outstanding", regional.Count(open), "From completed reviews", v.at(followPage, "state", "open")), regional.MetricOf("Countries reviewed", regional.Of(len(v.countries)-len(never), len(v.countries)), "At least once in FY"+v.fy, ""))
	return answer(h, v.filters(), strip, regional.Paged("Reviews", "No review yet this year.", []*screensv1.PageColumn{regional.Col("Review"), regional.Col("Covers"), regional.Col("Day"), regional.Num("Actions open"), regional.Col("Status")}, rows, v.query, "reviews_page")), nil
}

func (v *view) reviewed(id string) (*screensv1.GetPageResponse, error) {
	list, err := readReviews(v.ctx, v.s.db, `w.id::text = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || !v.reviewsWork(list[0].Country) || list[0].Status == "planned" && !v.leads(list[0].Country) {
		return nil, pagegate.ErrNotAvailable
	}
	w := list[0]
	at, _ := v.placeOf(w.Country)
	state, tone := w.state()
	h := &screensv1.PageHeader{Eyebrow: at.Name, Title: w.name(at.Name), Description: "Covers " + dayWords(w.Starts) + " to " + dayWords(w.Ends) + ". Held " + dayWords(w.Held) + ".", BackLabel: "Country Reviews", BackHref: reviewPage, Badges: []*screensv1.PageBadge{{Text: state, Tone: tone}}}
	do := func(on bool, label, action string, primary bool) {
		if on {
			h.Actions = append(h.Actions, desk.Button(label, reviewPage+"/"+w.ID+"/"+action, primary))
		}
	}
	leads := v.leads(w.Country)
	do(leads && w.Status == "planned", "Confirm the day", "confirm", true)
	do(leads && (w.Status == "planned" || w.Status == "scheduled"), "Change the day", "reschedule", false)
	do(leads && (w.Status == "planned" || w.Status == "scheduled"), "Start review", "start", w.Status == "scheduled")
	do(v.reviewer(w.Country) && slices.Contains([]string{"scheduled", "in_progress", "completed"}, w.Status), "Add a comment", "comment", false)
	do(leads && w.Status == "in_progress", "Complete review", "complete", true)
	do(leads && w.Status == "completed" && w.Open == 0, "Close review", "close", true)
	do(leads && (w.Status == "planned" || w.Status == "scheduled"), "Cancel review", "cancel", false)
	p := w.Pack
	if p == nil {
		if p, err = v.s.pack(v.ctx, v.reader, at, w.FY, w.Starts, w.Ends); err != nil {
			return nil, err
		}
	}
	type said1 struct {
		Area, Comment, Who string
		At                 time.Time
	}
	comments, err := collect[said1](v.ctx, v.s.db, "reading a review's comments", `SELECT l.area, l.comment, COALESCE(u.name, ''), l.at FROM program_lead.review_line l LEFT JOIN "user" u ON u.id = l.by_user_id WHERE l.review_id::text = $1 ORDER BY l.at, l.id`, id)
	if err != nil {
		return nil, err
	}
	active := slices.Contains([]string{"scheduled", "in_progress", "completed"}, w.Status)
	rows := []*screensv1.PageRow{}
	for _, a := range p.Areas {
		actual := regional.Cell(a.Actual)
		if a.Tone == "danger" || a.Tone == "warning" {
			actual.Tone = a.Tone
		}
		row := regional.RowOf(regional.Cell(a.Label), regional.Cell(a.Target), actual, regional.Cell(a.Variance), regional.Cell(a.Trend))
		notes := []string{}
		for _, c := range comments {
			if c.Area == a.Key {
				notes = append(notes, c.Who+", "+dayWords(c.At.In(zone)), c.Comment)
			}
		}
		if len(notes) > 0 {
			row.Details = factsOf(notes...).Facts
		}
		if active && leads {
			desk.Act(row, v.raise("Add action", subject{Kind: "country", ID: w.Country}, a.Issue, "origin", "review", "origin_id", w.ID))
		}
		if active && v.reviewer(w.Country) {
			desk.Act(row, desk.Menu("Comment", reviewPage+"/"+w.ID+"/comment?area="+a.Key))
		}
		rows = append(rows, row)
	}
	table := regional.Table("What is reviewed", "", []*screensv1.PageColumn{regional.Col("Review area"), regional.Num("Target"), regional.Num("Actual"), regional.Num("Variance"), regional.Col("Trend")}, rows)
	if w.Pack != nil {
		table.GetTable().Footnote = "Figures as they were on " + p.At.In(zone).Format("2 Jan 2006, 15:04") + "."
	} else {
		table.GetTable().Footnote = "Live figures. They are kept when the review is completed. Visits, trainings, meetings and partner work are of the period; the others are of the year."
	}
	notes := []string{}
	for _, n := range p.Notes {
		notes = append(notes, n[0], n[1])
	}
	blocks := []*screensv1.PageBlock{}
	if w.Purpose != "" {
		blocks = append(blocks, regional.Note(w.Purpose))
	}
	if w.Previous != "" {
		before, err := readReviews(v.ctx, v.s.db, `w.id::text = $1`, w.Previous)
		if err != nil {
			return nil, err
		}
		if len(before) > 0 {
			b := before[0]
			blocks = append(blocks, panel("From the last review", dayWords(b.Held), said("What was decided", b.Decisions)...))
			open, err := v.follows(v.ctx, `f.root_id IS NULL AND f.country_id::text = $1 AND f.origin_kind = 'review' AND f.origin_id::text <> $2 AND x.status NOT IN ('verified', 'cancelled') ORDER BY x.due_date, x.id`, w.Country, w.ID)
			if err != nil {
				return nil, err
			}
			if len(open) > 0 {
				blocks = append(blocks, v.followTable("Still open from earlier reviews", "", open))
			}
		}
	}
	blocks = append(blocks, table, panel("Also worth knowing", "", factItem(notes...)))
	general := []*screensv1.PagePanelItem{}
	for _, c := range comments {
		if c.Area == "general" || !slices.ContainsFunc(p.Areas, func(a area) bool { return a.Key == c.Area }) {
			general = append(general, said(c.Who+", "+dayWords(c.At.In(zone)), strings.TrimSpace(c.Comment))...)
		}
	}
	if len(general) > 0 {
		blocks = append(blocks, panel("Comments", "", general...))
	}
	if w.Summary != "" {
		blocks = append(blocks, panel("What came of it", "", slices.Concat(said("Summary", w.Summary), said("What was decided", w.Decisions))...))
	}
	follow, err := v.origin("review", w.ID)
	if err != nil {
		return nil, err
	}
	files, err := v.keptFiles("review", w.ID)
	if err != nil {
		return nil, err
	}
	return answer(h, append(blocks, follow, files)...), nil
}
