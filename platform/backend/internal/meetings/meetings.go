// Package meetings is one regional meeting: any dated work of a regional
// position that brings people together (a meeting, an orientation, a
// workshop, a training, a visit), online, in person or both, in one country
// or several. It is one record and one activity in its organizer's plan,
// whoever and however many come; who came is kept by country
// (docs/migration/210-teacher-online-learning-manager.md).
//
// The plan's side (the price, the budget, the hand-in, the review) is the
// existing activity's and is made by its own service: a meeting only follows
// it.
package meetings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/calendarpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// How people take part.
const (
	Online   = "online"
	Physical = "physical"
	Hybrid   = "hybrid"
)

// Modes, Kinds and Reminders are the forms' choices.
var (
	Modes = desk.Choices{{Online, "Online"}, {Physical, "In person"}, {Hybrid, "Online and in person"}}
	Kinds = desk.Choices{{"meeting", "Meeting"}, {"orientation", "Orientation"}, {"training", "Training"}, {"workshop", "Workshop"},
		{"visit", "Visit"}, {"followup", "Follow-up"}, {"other", "Other activity"}}
	Reminders = desk.Choices{{"10080", "7 days before"}, {"4320", "3 days before"}, {"1440", "1 day before"}, {"60", "1 hour before"}, {"15", "15 minutes before"}}
	Repeats   = desk.Choices{{"daily", "Every day"}, {"weekly", "Every week"}, {"fortnightly", "Every two weeks"}, {"monthly", "Every month"}, {"quarterly", "Every three months"}, {"custom", "Every so many days"}}
)

// mostTimes is how many occurrences one form plans.
const mostTimes = 52

// Service makes and changes meetings.
type Service struct {
	// Work is the existing activity service: the plan, its price, its moves
	// and its hand-in.
	Work *activities.Service
	// BaseURL is where links in messages lead; Key signs them.
	BaseURL string
	Key     []byte
	// Email and SMS are whether a provider is set up for each.
	Email, SMS bool
	Files      desk.Files
	// Joined is whether every other country keeps its own copy of Edify, which
	// this one reaches through the front door.
	Joined bool
	// Prepared fills the form of a meeting with a lender: the activity, the
	// guests and what there is to settle with them.
	Prepared func(c *desk.Call, lender string) (url.Values, error)
}

// here are the countries whose people this copy keeps.
func (s *Service) here(list []orgstructure.Country) []orgstructure.Country {
	if !s.Joined {
		return list
	}
	return slices.DeleteFunc(slices.Clone(list), func(k orgstructure.Country) bool { return k.Code != homecountry.Code })
}

// near puts this copy's own country first: who belongs to no country in
// particular is counted there.
func (s *Service) near(list []orgstructure.Country) []orgstructure.Country {
	own := s.here(list)
	if len(own) == 0 || len(own) == len(list) {
		return list
	}
	return append(own, slices.DeleteFunc(slices.Clone(list), func(k orgstructure.Country) bool { return slices.Contains(own, k) })...)
}

// Plan is what a form, or another package, asks for.
type Plan struct {
	// ItemID is the activity catalogue's: a dated activity planned without a
	// school. Kind is one of Kinds; blank follows the item.
	ItemID, Kind, Title, Mode string
	Starts                    time.Time
	Minutes                   int
	// EndsOn is the last day of a meeting over several days.
	EndsOn *time.Time
	// Zone is the organizer's own, an IANA name; blank is the home country's.
	Zone                                 string
	Purpose, Description, Expected       string
	PriorityID, MilestoneID, ProjectID   string
	CourseCode, CohortCode, Intervention string
	Platform, Link, AccessNotes          string
	Venue, DistrictID, TravelNotes       string
	Facilitator, Agenda, Materials       string
	Contact                              string
	Countries                            []orgstructure.Country
	Audience                             Rule
	Expect                               int
	Reminders                            []int
	Repeats                              string
	// Every is the days between two occurrences of a custom repeat, and
	// Times how many there are in all.
	Every, Times int
	// Required are the staff who must be free: they may not have another
	// meeting then.
	Required []string
}

// Made is what Create planned.
type Made struct {
	IDs, Activities []string
	// Warnings are what the organizer should know and may still go ahead
	// with: a Sunday, a blackout, someone's leave.
	Warnings []string
}

// KindOf is the kind of meeting a catalogue activity is.
func KindOf(code, category string) string {
	switch {
	case strings.Contains(code, "WORKSHOP"):
		return "workshop"
	case strings.Contains(code, "FOLLOW_UP"):
		return "followup"
	}
	switch category {
	case "Orientation":
		return "orientation"
	case "Online Training", "Staff Training":
		return "training"
	case "Field Implementation":
		return "visit"
	case "Course Management", "Monitoring", "Evaluation", "Reporting", "Program Development":
		return "other"
	}
	return "meeting"
}

func (p *Plan) check(c *desk.Call) error {
	if p.Title = strings.TrimSpace(p.Title); p.Title == "" || len([]rune(p.Title)) > 200 {
		return desk.Refuse("Give the meeting a title of up to 200 characters.")
	}
	if !Modes.Has(p.Mode) {
		return desk.Refuse("Choose online, in person, or both.")
	}
	if p.Minutes < 10 || p.Minutes > 720 {
		return desk.Refuse("Give a length from 10 to 720 minutes a day.")
	}
	if p.Mode == Online {
		p.Venue, p.DistrictID, p.TravelNotes = "", "", ""
	} else if p.Venue == "" {
		return desk.Refuse("Say where people meet.")
	}
	if p.Mode == Physical {
		p.Platform, p.Link, p.AccessNotes = "", "", ""
	}
	if p.Link != "" && (!strings.HasPrefix(p.Link, "https://") || len(p.Link) > 500) {
		return desk.Refuse("Give the meeting link as an address that starts with https://.")
	}
	if len(p.Countries) == 0 {
		return desk.Refuse("Tick at least one country.")
	}
	if p.Zone == "" {
		p.Zone = homecountry.ZoneName
	}
	if _, err := time.LoadLocation(p.Zone); err != nil {
		return desk.Refuse("Choose a time zone from the list.")
	}
	if !p.Starts.After(c.Now) {
		return desk.Refuse("This time has passed. Choose a coming one.")
	}
	if p.EndsOn != nil && p.EndsOn.Before(dayOf(p.Starts, p.Zone)) {
		return desk.Refuse("The last day is before the first.")
	}
	if p.Repeats == "" {
		p.Times = 1
	} else {
		if !Repeats.Has(p.Repeats) {
			return desk.Refuse("Choose how it repeats from the list.")
		}
		if p.EndsOn != nil && !p.EndsOn.Equal(dayOf(p.Starts, p.Zone)) {
			return desk.Refuse("A meeting over several days cannot repeat. Plan each one.")
		}
		if p.Repeats == "custom" && (p.Every < 1 || p.Every > 366) {
			return desk.Refuse("Say how many days apart they are, from 1 to 366.")
		}
		if p.Times < 2 || p.Times > mostTimes {
			return desk.Refuse("Say how many times in all, from 2 to %d.", mostTimes)
		}
	}
	return nil
}

func dayOf(t time.Time, zone string) time.Time {
	at, err := time.LoadLocation(zone)
	if err != nil {
		at = homecountry.Zone()
	}
	y, m, d := t.In(at).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// occurrences are the starts of every one of a repeating meeting: the same
// clock time, a month's last day where the day does not exist.
func occurrences(start time.Time, zone, repeats string, every, times int) []time.Time {
	at, err := time.LoadLocation(zone)
	if err != nil {
		at = homecountry.Zone()
	}
	first := start.In(at)
	months := func(n int) time.Time {
		y, m, d := first.Date()
		last := time.Date(y, m+time.Month(n)+1, 0, 0, 0, 0, 0, at).Day()
		return time.Date(y, m+time.Month(n), min(d, last), first.Hour(), first.Minute(), 0, 0, at)
	}
	out := []time.Time{first}
	for i := 1; i < times; i++ {
		switch repeats {
		case "daily":
			out = append(out, first.AddDate(0, 0, i))
		case "weekly":
			out = append(out, first.AddDate(0, 0, 7*i))
		case "fortnightly":
			out = append(out, first.AddDate(0, 0, 14*i))
		case "monthly":
			out = append(out, months(i))
		case "quarterly":
			out = append(out, months(3*i))
		case "custom":
			out = append(out, first.AddDate(0, 0, every*i))
		}
	}
	return out
}

// Create plans the meeting, and each of its occurrences, in the caller's
// save: the activity in the organizer's plan with its price, the meeting and
// its countries, then the people its audience names. Nobody is written to
// until Send.
func (s *Service) Create(c *desk.Call, a *orgstructure.Access, region orgstructure.Region, p Plan) (Made, error) {
	var out Made
	at, held := a.Position(region.ID)
	if !held || !a.May(region.ID, orgstructure.Meetings) {
		return out, desk.Refuse(desk.NoPage)
	}
	allowed := a.Countries(region.ID, orgstructure.Meetings)
	for _, k := range p.Countries {
		if !slices.Contains(allowed, k) {
			return out, desk.Refuse("Choose countries from the list.")
		}
	}
	if err := p.check(c); err != nil {
		return out, err
	}
	var code, category, item string
	if found, err := c.One(`SELECT i.stable_code, i.programme_category, i.display_name FROM activity_catalogue_item i WHERE i.id = $1 AND i.status = 'active' AND i.workflow_kind = 'field_event' AND i.non_school_allowed`, []any{p.ItemID}, &code, &category, &item); err != nil {
		return out, err
	} else if !found {
		return out, desk.Refuse("Choose an activity from the catalogue.")
	}
	if slices.Contains(orgstructure.ClosedActivities(at.Position.Key), code) {
		return out, desk.Refuse("%s is not an activity your role plans. Choose one from the list.", item)
	}
	if code == orgstructure.LeadershipCoaching {
		if err := coachesLeads(c, p.Audience.Groups, p.Required, p.Countries); err != nil {
			return out, err
		}
	}
	if p.Kind == "" {
		p.Kind = KindOf(code, category)
	} else if !Kinds.Has(p.Kind) {
		return out, desk.Refuse("Choose a kind of activity from the list.")
	}
	rule, err := json.Marshal(p.Audience)
	if err != nil {
		return out, err
	}
	people := slices.Clone(p.Required)
	if !slices.Contains(people, c.Person.UserID) {
		people = append(people, c.Person.UserID)
	}
	// One plan at a time for each of these people, so that two forms sent
	// together cannot take the same hour.
	slices.Sort(people)
	for _, id := range people {
		if _, err := c.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('meeting:' || $1, 0))`, id); err != nil {
			return out, err
		}
	}
	own, series := s.here(p.Countries), ""
	starts := occurrences(p.Starts, p.Zone, p.Repeats, p.Every, p.Times)
	for place, start := range starts {
		day := dayOf(start, homecountry.ZoneName)
		var last *time.Time
		if p.EndsOn != nil && p.EndsOn.After(day) {
			last = p.EndsOn
		}
		if err := s.free(c, p.Countries, start, last, p.Minutes, people, "", &out.Warnings); err != nil {
			if words, said := desk.Said(err); said && len(starts) > 1 {
				return out, desk.Refuse("%s: %s", start.Format("2 January 2006"), words)
			}
			return out, err
		}
		activity, after, err := s.Work.AddMeetingInTx(c, c.Tx(), c.Person, activities.MeetingWork{ItemID: p.ItemID, Day: day, End: last, Mode: p.Mode, Participants: p.Expect, Venue: p.Venue,
			DistrictID: p.DistrictID, Purpose: firstOf(p.Purpose, p.Title), ExpectedOutcome: p.Expected}, c.Origin)
		if err != nil {
			return out, refusal(err)
		}
		c.AfterCommit(after)
		var id string
		if _, err := c.One(`INSERT INTO org_structure.online_session (region_id, catalogue_item_id, fy, title, starts_at, minutes, facilitator, join_link, ssa_intervention, created_by, created_at, kind, mode, owner_user_id, owner_position, owner_name, owner_contact,
  activity_id, ends_on, time_zone, purpose, description, expected, priority_id, milestone_id, project_id, course_code, cohort_code, platform, access_notes, venue, district_id, travel_notes, materials, agenda, audience, reminders, series_id, series_place, repeats, updated_at)
 VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $10, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $31, $32, $33, $34, $35, $36, NULLIF($37, '')::uuid, $38, $39, $11) RETURNING id::text`,
			[]any{region.ID, p.ItemID, schooldirectory.FYOfDay(day), p.Title, start, p.Minutes, cut(p.Facilitator, 160), p.Link, cut(p.Intervention, 60), c.Person.UserID, c.Now, p.Kind, p.Mode, at.Position.Key, cut(c.Person.Name, 160), cut(p.Contact, 254),
				activity, last, p.Zone, p.Purpose, p.Description, p.Expected, p.PriorityID, p.MilestoneID, p.ProjectID, p.CourseCode, p.CohortCode, cut(p.Platform, 48), p.AccessNotes, cut(p.Venue, 255), p.DistrictID, p.TravelNotes, p.Materials, p.Agenda, rule, reminders(p.Reminders), series, place + 1, p.Repeats}, &id); err != nil {
			return out, err
		}
		if len(starts) > 1 && series == "" {
			series = id
			if _, err := c.Exec(`UPDATE org_structure.online_session SET series_id = id WHERE id = $1::uuid`, id); err != nil {
				return out, err
			}
		}
		for i, k := range p.Countries {
			// The cost is asked for once, in the organizer's budget: each
			// country's equal part is noted, not asked again.
			share := 100 / len(p.Countries)
			if i < 100%len(p.Countries) {
				share++
			}
			if _, err := c.Exec(`INSERT INTO org_structure.online_session_country (session_id, country_id, cost_share, delivery) VALUES ($1::uuid, $2::uuid, $3, CASE WHEN $4 THEN 'here' ELSE 'waiting' END)`, id, k.ID, share, slices.Contains(own, k)); err != nil {
				return out, err
			}
		}
		if err := s.fill(c, id, p.Audience, orgstructure.IDs(own), false); err != nil {
			return out, err
		}
		if err := addRequired(c, id, p.Required, s.near(p.Countries)); err != nil {
			return out, err
		}
		out.IDs, out.Activities = append(out.IDs, id), append(out.Activities, activity)
	}
	if len(out.IDs) == 0 {
		return out, errors.New("meetings: nothing was planned")
	}
	return out, c.Audit("meeting.planned", "Meeting", out.IDs[0], map[string]any{"title": p.Title, "activity": item, "kind": p.Kind, "mode": p.Mode, "countries": orgstructure.IDs(p.Countries), "starts_at": p.Starts.Format(time.RFC3339), "times": len(out.IDs)})
}

func reminders(list []int) []int {
	out := []int{}
	for _, r := range Reminders {
		for _, x := range list {
			if fmt.Sprint(x) == r[0] {
				out = append(out, x)
			}
		}
	}
	return out
}

// free is whether everybody who must be there can be: nobody plans on a
// public holiday, and nobody has two meetings at once. What only warns is
// added to warn.
func (s *Service) free(c *desk.Call, countries []orgstructure.Country, start time.Time, last *time.Time, minutes int, people []string, except string, warn *[]string) error {
	day := dayOf(start, homecountry.ZoneName)
	end := day
	if last != nil && last.After(day) {
		end = *last
	}
	said, err := calendarpage.HolidayRefusal(c, c.Q, day, end)
	if err != nil {
		return err
	}
	if said != "" {
		return desk.Refuse("%s", said)
	}
	type taken struct {
		Title, Name string
		Starts      time.Time
	}
	list, err := desk.Rows[taken](c, `SELECT s.title, COALESCE(u.name, ''), s.starts_at FROM org_structure.online_session s
 LEFT JOIN LATERAL (SELECT m.user_id FROM org_structure.meeting_person m WHERE m.session_id = s.id AND m.user_id = ANY($1) AND m.required AND m.removed_at IS NULL LIMIT 1) x ON true
 LEFT JOIN "user" u ON u.id = CASE WHEN s.owner_user_id = ANY($1) THEN s.owner_user_id ELSE x.user_id END
 WHERE s.status = 'planned' AND s.id::text <> $5 AND (s.owner_user_id = ANY($1) OR x.user_id IS NOT NULL)
  AND s.starts_at < $3 AND s.starts_at + make_interval(days => COALESCE(s.ends_on - (s.starts_at AT TIME ZONE $4)::date, 0), mins => s.minutes) > $2 ORDER BY s.starts_at, s.id LIMIT 1`,
		people, start, start.AddDate(0, 0, int(end.Sub(day).Hours()/24)).Add(time.Duration(minutes)*time.Minute), homecountry.ZoneName, except)
	if err != nil {
		return err
	}
	if len(list) > 0 {
		x := list[0]
		return desk.Refuse("%s is already in “%s” on %s. Choose another time.", firstOf(x.Name, "One of the people needed"), x.Title, x.Starts.In(homecountry.Zone()).Format("2 January 2006 at 15:04"))
	}
	add := func(text string) {
		if !slices.Contains(*warn, text) {
			*warn = append(*warn, text)
		}
	}
	for d := day; !d.After(end); d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Sunday {
			add(d.Format("2 January 2006") + " is a Sunday.")
		}
	}
	type block struct {
		Title, Country string
		From           time.Time
	}
	blocks, err := desk.Rows[block](c, `SELECT b.title, k.name, b.start_date FROM calendar_block b JOIN country_registry.country_alias al ON al.alias = b.country JOIN country_registry.country k ON k.id = al.country_id
 WHERE b.is_active AND k.id::text = ANY($1) AND b.start_date <= $3::date AND b.end_date >= $2::date ORDER BY k.name, b.start_date, b.id LIMIT 12`, orgstructure.IDs(countries), day, end)
	if err != nil {
		return err
	}
	for _, b := range blocks {
		add(b.Country + " has “" + b.Title + "” then.")
	}
	away, err := desk.Column[string](c, `SELECT DISTINCT u.name FROM leave l JOIN staff_profile sp ON sp.id = l.staff_id JOIN "user" u ON u.id = sp.user_id WHERE u.id = ANY($1) AND l.status = 'approved' AND left(l.start_date, 10) <= to_char($3::date, 'YYYY-MM-DD') AND left(l.end_date, 10) >= to_char($2::date, 'YYYY-MM-DD') ORDER BY 1`, people, day, end)
	if err != nil {
		return err
	}
	for _, name := range away {
		add(name + " is on approved leave then.")
	}
	return nil
}

func addRequired(c *desk.Call, id string, users []string, countries []orgstructure.Country) error {
	if len(users) == 0 {
		return nil
	}
	_, err := c.Exec(`INSERT INTO org_structure.meeting_person (session_id, country_id, kind, user_id, name, email, phone, required, added_by, added_at)
 SELECT $1::uuid, COALESCE((SELECT k.id FROM country_registry.country k JOIN country_registry.country_alias al ON al.country_id = k.id JOIN staff_profile sp ON sp.user_id = u.id AND sp.country = al.alias WHERE k.id::text = ANY($3) LIMIT 1), $3[1]::uuid),
  'facilitator', u.id, left(u.name, 200), COALESCE(u.email, ''), '', true, $4, $5 FROM "user" u WHERE u.id = ANY($2) AND u.is_active AND u.deleted_at IS NULL
 ON CONFLICT (session_id, user_id) WHERE user_id IS NOT NULL DO UPDATE SET required = true, kind = 'facilitator', removed_at = NULL`, id, users, orgstructure.IDs(countries), c.Person.UserID, c.Now)
	return err
}

// refusal is the activity service's refusal as the desk's.
func refusal(err error) error {
	var r *activities.Refusal
	if errors.As(err, &r) {
		return desk.Refuse("%s", r.Message)
	}
	return err
}

func firstOf(list ...string) string {
	for _, s := range list {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func cut(s string, most int) string {
	if r := []rune(s); len(r) > most {
		return string(r[:most])
	}
	return s
}

// Zones are the countries' own time zones today, by country.
func Zones(ctx context.Context, q orgstructure.Querier, countries []string) (map[string]*time.Location, error) {
	rows, err := q.Query(ctx, `SELECT v.country_id::text, v.time_zone FROM country_registry.country_config_version v WHERE v.country_id::text = ANY($1) AND v.effective_from <= current_date AND (v.effective_until IS NULL OR v.effective_until > current_date) ORDER BY v.version`, countries)
	if err != nil {
		return nil, fmt.Errorf("meetings: reading the countries' time zones: %w", err)
	}
	out := map[string]*time.Location{}
	var id, name string
	if _, err := pgx.ForEachRow(rows, []any{&id, &name}, func() error {
		if at, err := time.LoadLocation(name); err == nil {
			out[id] = at
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("meetings: reading the countries' time zones: %w", err)
	}
	return out, nil
}
