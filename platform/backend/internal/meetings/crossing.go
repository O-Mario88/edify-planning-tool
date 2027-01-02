package meetings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/parcels"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// A meeting for countries that each keep their own copy of Edify is planned
// once, in its organizer's. The others are sent what it is and whom it is
// for, invite their own people by that, and send back how many answered and
// came. It is the same meeting everywhere, by its id, and its organizer
// alone changes it.

// keepSending is how long after a meeting is over it is still passed on, so
// that late attendance is counted.
const keepSending = 60

// hosts are the country staff who look after another country's meeting among
// their own people, beside the region's positions.
var hosts = []string{"CountryDirector", "ProjectCoordinator"}

// hostOf is whether somebody is such staff of this copy's country.
func hostOf(ctx context.Context, q orgstructure.Querier, p auth.Principal) (orgstructure.Country, bool, error) {
	var out orgstructure.Country
	if p.InActingAppointment || p.UserID == "" || !slices.Contains(hosts, p.ActiveRole) {
		return out, false, nil
	}
	rows, err := q.Query(ctx, `SELECT c.id::text, c.code, c.name FROM country_registry.country c WHERE c.code = $2 AND `+country.AccountIn("$1", "c.id::text"), p.UserID, homecountry.Code)
	if err != nil {
		return out, false, fmt.Errorf("meetings: reading a person's country: %w", err)
	}
	defer rows.Close()
	found := rows.Next()
	if found {
		if err := rows.Scan(&out.ID, &out.Code, &out.Name); err != nil {
			return out, false, fmt.Errorf("meetings: reading a person's country: %w", err)
		}
	}
	return out, found, rows.Err()
}

// Host is a meeting whose people the reader looks after: its organizer, or,
// for one another country's copy planned, the region's own positions and the
// country's director and coordinator, for this country's people.
func (s *Service) Host(c *desk.Call, id string, lock bool) (Meeting, []orgstructure.Country, error) {
	m, in, err := s.Open(c, id, lock)
	if _, said := desk.Said(err); !said || m.Origin == "" {
		return m, in, err
	}
	a, resolved := orgstructure.Resolve(c, c.Q, c.Person, c.Today())
	if resolved != nil {
		return m, nil, resolved
	}
	in = hostsAt(a, m)
	if len(in) == 0 {
		own, is, failed := hostOf(c, c.Q, c.Person)
		if failed != nil {
			return m, nil, failed
		}
		if is {
			in = hosted(m, []orgstructure.Country{own})
		}
	}
	if len(in) == 0 {
		return Meeting{}, nil, err
	}
	return m, in, nil
}

// hostsAt are the countries of a meeting whose people a regional position
// looks after here: its organizer's own position, or the region's lead.
func hostsAt(a *orgstructure.Access, m Meeting) []orgstructure.Country {
	posts := a.Posts(m.Region, orgstructure.Meetings)
	if !slices.Contains(posts, m.OwnerPosition) && !slices.Contains(posts, orgstructure.RVP) {
		return nil
	}
	return hosted(m, a.Countries(m.Region, orgstructure.Meetings))
}

func hosted(m Meeting, list []orgstructure.Country) []orgstructure.Country {
	return slices.DeleteFunc(slices.Clone(list), func(k orgstructure.Country) bool {
		return k.Code != homecountry.Code || !slices.Contains(m.Countries, k.ID)
	})
}

// lookedAfter are whom this copy tells about another country's meeting: the
// country's director and coordinators.
func lookedAfter(c *desk.Call) ([]string, error) {
	return desk.Column[string](c, `SELECT u.id FROM "user" u JOIN country_registry.country k ON k.code = $2 WHERE u.is_active AND u.deleted_at IS NULL AND u.active_role = ANY($1) AND `+country.AccountIn("u.id", "k.id::text")+` ORDER BY u.id`, hosts, homecountry.Code)
}

func (s *Service) tellHosts(c *desk.Call, m Meeting, event, title, body string) error {
	who, err := lookedAfter(c)
	if err != nil || len(who) == 0 {
		return err
	}
	c.Tells(desk.Notice{Event: event, Category: "schedule", Priority: "normal", Title: cut(title, 200), Body: cut(body, 300), Kind: "meeting", ID: orgstructure.ShortID(m.ID)}, who...)
	return nil
}

// elsewhere is the SQL of a count that other countries' copies sent back for
// the meeting s, in the countries of $1 of the caller's.
func elsewhere(key, countries string) string {
	return `COALESCE((SELECT sum((ke.counts->>'` + key + `')::int) FROM org_structure.online_session_country ke WHERE ke.session_id = s.id AND ke.delivery <> 'here' AND ke.country_id::text = ANY(` + countries + `)), 0)::int`
}

// add puts what other copies counted beside this copy's own.
func (n *Count) add(x parcels.MeetingCounts) {
	n.Invited, n.Yes, n.No, n.Help = n.Invited+x.Invited, n.Yes+x.Yes, n.No+x.No, n.Help+x.Help
	n.Present, n.Absent, n.Waiting = n.Present+x.Came, n.Absent+x.Absent, n.Waiting+x.Invited-x.Came-x.Absent
	n.Teachers, n.Leaders, n.Others = n.Teachers+x.TeachersCame, n.Leaders+x.LeadersCame, n.Others+x.OthersCame
	n.Schools, n.Districts = n.Schools+x.SchoolsCame, n.Districts+x.DistrictsCame
}

// counted is who a meeting invited and who came in some countries, whichever
// copy keeps them; none is every country.
func counted(ctx context.Context, q querier, id string, countries []string) (Count, error) {
	var n Count
	rows, err := q.Query(ctx, `SELECT `+counts+` FROM org_structure.meeting_person p WHERE p.session_id = $1::uuid AND p.removed_at IS NULL AND ($2::text[] = '{}' OR p.country_id::text = ANY($2))`, id, list(countries))
	if err != nil {
		return n, fmt.Errorf("meetings: counting the people: %w", err)
	}
	for rows.Next() {
		if err = rows.Scan(n.into()...); err != nil {
			break
		}
	}
	rows.Close()
	if err = errors.Join(err, rows.Err()); err != nil {
		return n, fmt.Errorf("meetings: counting the people: %w", err)
	}
	rows, err = q.Query(ctx, `SELECT k.counts FROM org_structure.online_session_country k WHERE k.session_id = $1::uuid AND k.delivery <> 'here' AND ($2::text[] = '{}' OR k.country_id::text = ANY($2))`, id, list(countries))
	if err != nil {
		return n, fmt.Errorf("meetings: counting the people elsewhere: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		var x parcels.MeetingCounts
		if err := rows.Scan(&raw); err != nil {
			return n, fmt.Errorf("meetings: counting the people elsewhere: %w", err)
		}
		if err := json.Unmarshal(raw, &x); err != nil {
			return n, fmt.Errorf("meetings: counting the people elsewhere: %w", err)
		}
		n.add(x)
	}
	return n, rows.Err()
}

func (s *Service) count(c *desk.Call, id string) (Count, error) { return counted(c, c.Q, id, nil) }

// askOthers keeps a group added for countries that have their own copy: they
// invite it from there. It answers whether there is any.
func (s *Service) askOthers(c *desk.Call, m Meeting, rule Rule, picked []orgstructure.Country) (bool, error) {
	if m.Origin != "" || rule.Empty() {
		return false, nil
	}
	own := s.here(picked)
	x := Added{Rule: rule}
	for _, k := range picked {
		if !slices.Contains(own, k) {
			x.Countries = append(x.Countries, k.Code)
		}
	}
	if len(x.Countries) == 0 {
		return false, nil
	}
	var r Rule
	if err := json.Unmarshal(m.Audience, &r); err != nil {
		return false, fmt.Errorf("meetings: reading whom a meeting is for: %w", err)
	}
	r.Also = append(r.Also, x)
	raw, err := json.Marshal(r)
	if err != nil {
		return false, err
	}
	_, err = c.Exec(`UPDATE org_structure.online_session SET audience = $2, updated_at = $3 WHERE id = $1::uuid`, m.ID, raw, c.Now)
	return true, err
}

// abroad is a rule in words every country can follow. A place, an officer
// or a lead is one country's own, so those only narrow the organizer's.
func (r Rule) abroad() parcels.Audience {
	return parcels.Audience{Groups: r.Groups, SchoolType: r.SchoolType, Courses: r.Courses, Cohorts: r.Cohorts, Subject: r.Subject, Grade: r.Grade, Post: r.Post, Ready: r.Ready, Missed: r.Missed}
}

func ruleOf(a parcels.Audience) Rule {
	return Rule{Groups: a.Groups, SchoolType: a.SchoolType, Courses: a.Courses, Cohorts: a.Cohorts, Subject: a.Subject, Grade: a.Grade, Post: a.Post, Ready: a.Ready, Missed: a.Missed}
}

func parcel(kind, id, to string, body any) (parcels.Parcel, error) {
	raw, err := json.Marshal(body)
	return parcels.Parcel{Kind: kind, ID: id, To: to, Body: raw}, err
}

func day(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

// Outgoing is what this copy has for the others: each meeting planned here
// for a country that keeps its own copy, and how many came here to each
// meeting planned elsewhere.
func (s *Service) Outgoing(c *desk.Call) ([]parcels.Parcel, error) {
	out := []parcels.Parcel{}
	since := c.Now.AddDate(0, 0, -keepSending)
	sent, err := read(c, c.Q, `s.origin = '' AND EXISTS (SELECT 1 FROM org_structure.online_session_country k WHERE k.session_id = s.id AND k.delivery <> 'here') AND (s.starts_at > $1 OR s.updated_at > $1) ORDER BY s.starts_at, s.id`, since)
	if err != nil {
		return nil, err
	}
	for _, m := range sent {
		where, err := desk.Rows[struct{ Code, Delivery string }](c, `SELECT c.code, k.delivery FROM org_structure.online_session_country k JOIN country_registry.country c ON c.id = k.country_id WHERE k.session_id = $1::uuid ORDER BY c.code`, m.ID)
		if err != nil {
			return nil, err
		}
		var item string
		if _, err := c.One(`SELECT stable_code FROM activity_catalogue_item WHERE id = $1`, []any{m.Item}, &item); err != nil {
			return nil, err
		}
		var r Rule
		if err := json.Unmarshal(m.Audience, &r); err != nil {
			return nil, fmt.Errorf("meetings: reading whom a meeting is for: %w", err)
		}
		x := parcels.Meeting{ID: m.ID, Revision: m.Revision, Status: m.Status, Kind: m.Kind, Mode: m.Mode, Title: m.Title, Item: item, Starts: m.Starts.UTC(), Minutes: m.Minutes, LastDay: day(m.Ends), Zone: m.Zone, Purpose: m.Purpose, Description: m.Description, Expected: m.Expected,
			Course: m.Course, Cohort: m.Cohort, Intervention: m.Intervention, Platform: m.Platform, Link: m.Link, AccessNotes: m.AccessNotes, Venue: m.Venue, TravelNotes: m.TravelNotes, Agenda: m.Agenda, Materials: m.Materials, Facilitator: m.Facilitator, Organizer: m.OwnerName, Position: m.OwnerPosition, Contact: m.OwnerContact,
			Reminders: m.Reminders, Series: m.Series, Place: m.Place, Repeats: m.Repeats, Sent: utc(m.Sent), Started: utc(m.Started), HeldFrom: utc(m.HeldFrom), HeldTo: utc(m.HeldTo)}
		if m.Status == Cancelled {
			x.Outcome = m.Outcome
		}
		for _, k := range where {
			x.Countries = append(x.Countries, k.Code)
		}
		for _, k := range where {
			if k.Delivery == "here" {
				continue
			}
			x.Audience = []parcels.Audience{r.abroad()}
			for _, a := range r.Also {
				if slices.Contains(a.Countries, k.Code) {
					x.Audience = append(x.Audience, a.Rule.abroad())
				}
			}
			p, err := parcel(parcels.OfMeeting, m.ID, k.Code, x)
			if err != nil {
				return nil, err
			}
			out = append(out, p)
		}
	}
	type line struct {
		ID, Origin string
		parcels.MeetingCounts
	}
	back, err := desk.Rows[line](c, `SELECT s.id::text, s.origin, count(DISTINCT NULLIF(p.district_id, ''))::int, count(DISTINCT p.school_id)::int, (count(*) FILTER (WHERE p.kind = 'teacher'))::int, (count(*) FILTER (WHERE p.kind = 'leader'))::int, (count(p.id) FILTER (WHERE p.kind NOT IN ('teacher', 'leader')))::int, count(p.id)::int,
  (count(*) FILTER (WHERE p.answer = 'yes'))::int, (count(*) FILTER (WHERE p.answer = 'no'))::int, (count(*) FILTER (WHERE p.answer = 'help'))::int, (count(*) FILTER (WHERE `+cameSQL+`))::int, (count(*) FILTER (WHERE p.attendance = 'absent'))::int,
  (count(*) FILTER (WHERE p.kind = 'teacher' AND `+cameSQL+`))::int, (count(*) FILTER (WHERE p.kind = 'leader' AND `+cameSQL+`))::int, (count(*) FILTER (WHERE p.kind NOT IN ('teacher', 'leader') AND `+cameSQL+`))::int, (count(DISTINCT p.school_id) FILTER (WHERE `+cameSQL+`))::int, (count(DISTINCT NULLIF(p.district_id, '')) FILTER (WHERE `+cameSQL+`))::int
 FROM org_structure.online_session s LEFT JOIN org_structure.meeting_person p ON p.session_id = s.id AND p.removed_at IS NULL WHERE s.origin <> '' AND (s.starts_at > $1 OR s.updated_at > $1) GROUP BY s.id ORDER BY s.id`, since)
	if err != nil {
		return nil, err
	}
	for _, x := range back {
		p, err := parcel(parcels.OfMeetingCounts, x.ID, x.Origin, x.MeetingCounts)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

const cameSQL = `p.attendance IN ('present', 'partial')`

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	at := t.UTC()
	return &at
}

// Reached notes how far each country's copy has got with the meetings sent
// to it.
func (s *Service) Reached(c *desk.Call, list []parcels.Receipt) error {
	for _, r := range list {
		if _, err := c.Exec(`UPDATE org_structure.online_session_country k SET delivery = $3::text, problem = $4::text, tried_at = $5, sent_revision = CASE WHEN $3::text = 'sent' THEN s.revision ELSE k.sent_revision END
 FROM org_structure.online_session s, country_registry.country c WHERE s.id = k.session_id AND c.id = k.country_id AND s.id::text = $1 AND s.origin = '' AND c.code = $2 AND k.delivery <> 'here' AND (k.delivery <> $3::text OR k.problem <> $4::text OR $3::text = 'sent' AND k.sent_revision <> s.revision)`,
			r.ID, r.To, map[bool]string{true: "sent", false: "waiting"}[r.Taken], cut(r.Problem, 300), c.Now); err != nil {
			return err
		}
	}
	return nil
}

// Counted keeps what another country's copy counted for a meeting of this
// one's.
func (s *Service) Counted(c *desk.Call, from, id string, n parcels.MeetingCounts) error {
	raw, err := json.Marshal(n)
	if err != nil {
		return err
	}
	done, err := c.Exec(`UPDATE org_structure.online_session_country k SET counts = $3, counted_at = $4 FROM org_structure.online_session s, country_registry.country c WHERE s.id = k.session_id AND c.id = k.country_id AND s.id::text = $1 AND s.origin = '' AND c.code = $2 AND k.delivery <> 'here'`, id, from, raw, c.Now)
	if err == nil && done == 0 {
		return desk.Refuse("This meeting is not one of ours for that country.")
	}
	return err
}

// RegionWith is the region that this copy's country and another belong to,
// or this copy's own region where the other is not known here.
func RegionWith(c *desk.Call, other string) (region, home string, err error) {
	found, err := c.One(`SELECT r.region_id::text, r.country_id::text FROM org_structure.region_country r JOIN country_registry.country k ON k.id = r.country_id WHERE k.code = $1 AND r.ends_on IS NULL
 ORDER BY EXISTS (SELECT 1 FROM org_structure.region_country o JOIN country_registry.country ok ON ok.id = o.country_id WHERE o.region_id = r.region_id AND o.ends_on IS NULL AND ok.code = $2) DESC, r.region_id LIMIT 1`, []any{homecountry.Code, other}, &region, &home)
	if err == nil && !found {
		err = desk.Refuse("%s is not in a region yet, in its own copy of Edify.", homecountry.Name)
	}
	return region, home, err
}

// Receive takes a meeting another country's copy planned for this one, or a
// change to it. The same one twice changes nothing.
func (s *Service) Receive(c *desk.Call, from string, x parcels.Meeting) error {
	if !slices.Contains(x.Countries, homecountry.Code) {
		return desk.Refuse("This meeting is not for %s.", homecountry.Name)
	}
	if !Modes.Has(x.Mode) || !Kinds.Has(x.Kind) || !slices.Contains([]string{Planned, Completed, Cancelled}, x.Status) || x.Title == "" || x.Minutes < 10 || x.Minutes > 720 || len(x.Audience) == 0 {
		return desk.Refuse("This meeting could not be read here.")
	}
	var last *time.Time
	if x.LastDay != "" {
		d, ok := desk.ISODay(x.LastDay)
		if !ok {
			return desk.Refuse("This meeting could not be read here.")
		}
		last = &d
	}
	region, home, err := RegionWith(c, from)
	if err != nil {
		return err
	}
	was, err := read(c, c.Q, `s.id::text = $1 FOR UPDATE OF s`, x.ID)
	if err != nil {
		return err
	}
	isNew := len(was) == 0
	switch {
	case isNew && x.Status == Cancelled:
		return nil // Nobody here ever heard of it.
	case !isNew && was[0].Origin != from:
		return desk.Refuse("Another country planned this meeting.")
	case !isNew && was[0].Status != Planned && was[0].Status == x.Status && was[0].Revision >= x.Revision:
		return nil
	}
	rule := ruleOf(x.Audience[0])
	for _, a := range x.Audience[1:] {
		rule.Also = append(rule.Also, Added{Countries: []string{homecountry.Code}, Rule: ruleOf(a)})
	}
	raw, err := json.Marshal(rule)
	if err != nil {
		return err
	}
	if x.Status == Cancelled {
		if err := s.cancelled(c, was[0], x.Outcome); err != nil {
			return err
		}
		_, err := c.Exec(`UPDATE org_structure.online_session SET revision = $2 WHERE id = $1::uuid`, x.ID, x.Revision)
		return err
	}
	post := x.Position
	if _, known := orgstructure.PositionOf(post); !known {
		post = orgstructure.OTC // The only role that planned with other countries at first.
	}
	var item string
	if _, err := c.One(`SELECT id FROM activity_catalogue_item WHERE stable_code = $1`, []any{x.Item}, &item); err != nil {
		return err
	}
	if _, err := c.Exec(`INSERT INTO org_structure.online_session (id, region_id, origin, catalogue_item_id, fy, title, starts_at, minutes, ends_on, facilitator, join_link, ssa_intervention, created_by, created_at, kind, mode, owner_name, owner_contact, time_zone, purpose, description, expected, course_code, cohort_code, platform, access_notes,
  venue, travel_notes, materials, agenda, audience, reminders, series_id, series_place, repeats, revision, started_at, owner_position, updated_at)
 VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, '', $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $31, NULLIF($32, '')::uuid, $33, $34, $35, $36, $37, $13)
 ON CONFLICT (id) DO UPDATE SET fy = EXCLUDED.fy, title = EXCLUDED.title, starts_at = EXCLUDED.starts_at, minutes = EXCLUDED.minutes, ends_on = EXCLUDED.ends_on, facilitator = EXCLUDED.facilitator, join_link = EXCLUDED.join_link, owner_name = EXCLUDED.owner_name, owner_contact = EXCLUDED.owner_contact, purpose = EXCLUDED.purpose,
  description = EXCLUDED.description, expected = EXCLUDED.expected, platform = EXCLUDED.platform, access_notes = EXCLUDED.access_notes, venue = EXCLUDED.venue, travel_notes = EXCLUDED.travel_notes, materials = EXCLUDED.materials, agenda = EXCLUDED.agenda, audience = EXCLUDED.audience, reminders = EXCLUDED.reminders,
  revision = EXCLUDED.revision, started_at = EXCLUDED.started_at, updated_at = EXCLUDED.updated_at`,
		x.ID, region, from, item, schooldirectory.FYOfDay(dayOf(x.Starts, homecountry.ZoneName)), cut(x.Title, 200), x.Starts, x.Minutes, last, cut(x.Facilitator, 160), x.Link, cut(x.Intervention, 60), c.Now, x.Kind, x.Mode, cut(x.Organizer, 160), cut(x.Contact, 254), x.Zone, x.Purpose, x.Description, x.Expected,
		x.Course, x.Cohort, cut(x.Platform, 48), x.AccessNotes, cut(x.Venue, 255), x.TravelNotes, x.Materials, x.Agenda, raw, reminders(x.Reminders), x.Series, max(x.Place, 1), x.Repeats, x.Revision, x.Started, post); err != nil {
		return err
	}
	if _, err := c.Exec(`INSERT INTO org_structure.online_session_country (session_id, country_id) VALUES ($1::uuid, $2::uuid) ON CONFLICT DO NOTHING`, x.ID, home); err != nil {
		return err
	}
	now, err := read(c, c.Q, `s.id::text = $1`, x.ID)
	if err != nil || len(now) != 1 {
		return errors.Join(errors.New("meetings: a meeting received is not here"), err)
	}
	m := now[0]
	if x.Status == Completed {
		return s.overElsewhere(c, m, x)
	}
	if m.Starts.After(c.Now) {
		if err := s.fill(c, m.ID, rule, []string{home}, false); err != nil {
			return err
		}
	}
	if isNew {
		if err := s.tellHosts(c, m, "meeting.for_country", "For your country: "+m.Title, whenWords(m, homecountry.Zone())+". "+m.OwnerName+" planned it."); err != nil {
			return err
		}
	}
	if x.Sent != nil && m.Starts.After(c.Now) {
		if m.Sent == nil {
			if _, err := c.Exec(`UPDATE org_structure.online_session SET sent_at = $2 WHERE id = $1::uuid`, m.ID, c.Now); err != nil {
				return err
			}
		} else if x.Revision > was[0].Revision {
			if _, err := c.Exec(`UPDATE org_structure.meeting_message x SET state = 'dropped', settled_at = $2, problem = 'The meeting moved.' FROM org_structure.meeting_person p WHERE p.id = x.person_id AND p.session_id = $1::uuid AND x.state = 'waiting' AND x.occasion <> 'invite'`, m.ID, c.Now); err != nil {
				return err
			}
			if _, err := s.invite(c, m, "change"); err != nil {
				return err
			}
			return c.AuditRow(desk.Row{Action: "meeting.changed_elsewhere", Kind: "Meeting", ID: m.ID, System: true, Payload: map[string]any{"by": from, "revision": x.Revision}})
		}
		// Whoever is new on the list hears of it now, once.
		if _, err := s.invite(c, m, "invite"); err != nil {
			return err
		}
	}
	return c.AuditRow(desk.Row{Action: "meeting.received", Kind: "Meeting", ID: m.ID, System: true, Payload: map[string]any{"from": from, "revision": x.Revision, "new": isNew}})
}

// overElsewhere closes here a meeting its organizer has completed. Whoever
// is not marked yet can still be: their country's staff are asked to.
func (s *Service) overElsewhere(c *desk.Call, m Meeting, x parcels.Meeting) error {
	if _, err := c.Exec(`UPDATE org_structure.online_session SET status = 'completed', started_at = COALESCE($2, started_at, starts_at), held_from = $2, held_to = $3, closed_at = $4 WHERE id = $1::uuid`, m.ID, x.HeldFrom, x.HeldTo, c.Now); err != nil {
		return err
	}
	if _, err := c.Exec(`UPDATE org_structure.meeting_message x SET state = 'dropped', settled_at = $2, problem = 'The meeting is over.' FROM org_structure.meeting_person p WHERE p.id = x.person_id AND p.session_id = $1::uuid AND x.state = 'waiting'`, m.ID, c.Now); err != nil {
		return err
	}
	n, err := s.count(c, m.ID)
	if err != nil {
		return err
	}
	if n.Waiting > 0 {
		if err := s.tellHosts(c, m, "meeting.mark", "Mark who came: "+m.Title, fmt.Sprintf("It was held on %s. %d people of your country are not marked yet.", m.Starts.In(homecountry.Zone()).Format("2 January 2006"), n.Waiting)); err != nil {
			return err
		}
	}
	return c.AuditRow(desk.Row{Action: "meeting.held_elsewhere", Kind: "Meeting", ID: m.ID, System: true, Payload: map[string]any{"unmarked": n.Waiting}})
}
