package meetings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// A meeting's states.
const (
	Planned   = "planned"
	Completed = "completed"
	Cancelled = "cancelled"
)

// Meeting is one, as it is kept.
type Meeting struct {
	ID, Region, Kind, Mode, Title, Status, FY          string
	Owner, OwnerName, OwnerContact, Origin             string
	Activity, Item, ItemName                           string
	Starts                                             time.Time
	Ends                                               *time.Time
	Minutes                                            int
	Zone, Purpose, Description, Expected               string
	PriorityID, MilestoneID, ProjectID, Course, Cohort string
	Platform, Link, AccessNotes, Venue, District       string
	TravelNotes, Materials, Agenda, Facilitator        string
	Intervention, Outcome, Recording, Repeats          string
	EvidenceStored, EvidenceName                       string
	Series                                             string
	Place, Revision                                    int
	Reminders                                          []int
	Sent, Started, HeldFrom, HeldTo                    *time.Time
	Notes, Audience                                    []byte
	Covered, Countries                                 []string
	ActivityStatus, OwnerPosition                      string
	ActivityDay                                        *time.Time
}

const columns = `SELECT s.id::text, s.region_id::text, s.kind, s.mode, s.title, s.status, s.fy, s.owner_user_id, s.owner_name, s.owner_contact, s.origin, COALESCE(s.activity_id, ''), COALESCE(s.catalogue_item_id, ''), COALESCE(i.display_name, ''),
 s.starts_at, s.ends_on, s.minutes, s.time_zone, s.purpose, s.description, s.expected, s.priority_id, s.milestone_id, s.project_id, s.course_code, s.cohort_code, s.platform, s.join_link, s.access_notes, s.venue, s.district_id,
 s.travel_notes, s.materials, s.agenda, s.facilitator, s.ssa_intervention, s.outcome, s.recording, s.repeats, s.evidence_stored, s.evidence_name, COALESCE(s.series_id::text, ''), s.series_place, s.revision, s.reminders,
 s.sent_at, s.started_at, s.held_from, s.held_to, s.notes, s.audience, s.covered, ARRAY(SELECT k.country_id::text FROM org_structure.online_session_country k JOIN country_registry.country c ON c.id = k.country_id WHERE k.session_id = s.id ORDER BY c.name)::text[],
 COALESCE(act.status, ''), s.owner_position, COALESCE(act.planned_date, (act.scheduled_date AT TIME ZONE '%s')::date)
 FROM org_structure.online_session s LEFT JOIN activity_catalogue_item i ON i.id = s.catalogue_item_id LEFT JOIN activity act ON act.id = s.activity_id WHERE `

// querier reads for a page or a save.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func read(ctx context.Context, q querier, where string, args ...any) ([]Meeting, error) {
	rows, err := q.Query(ctx, fmt.Sprintf(columns, homecountry.ZoneName)+where, args...)
	if err != nil {
		return nil, fmt.Errorf("meetings: reading the meetings: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Meeting])
	if err != nil {
		return nil, fmt.Errorf("meetings: reading the meetings: %w", err)
	}
	return out, nil
}

// Over is when the meeting's last day is over.
func (m Meeting) Over() time.Time { return ends(m.Starts, m.Minutes, m.Ends, m.Zone) }

// Open is one the reader runs: its owner, or whoever holds the permission
// where it is held. lock keeps it for the save.
func (s *Service) Open(c *desk.Call, id string, lock bool) (Meeting, []orgstructure.Country, error) {
	where := `s.id::text = $1`
	if lock {
		where += ` FOR UPDATE OF s`
	}
	list, err := read(c, c.Q, where, id)
	if err != nil {
		return Meeting{}, nil, err
	}
	a, err := orgstructure.Resolve(c, c.Q, c.Person, c.Today())
	if err != nil {
		return Meeting{}, nil, err
	}
	if len(list) == 1 && list[0].Owner == c.Person.UserID {
		in := []orgstructure.Country{}
		for _, k := range a.Countries(list[0].Region, orgstructure.Meetings) {
			if slices.Contains(list[0].Countries, k.ID) {
				in = append(in, k)
			}
		}
		if len(in) > 0 {
			return list[0], in, nil
		}
	}
	refused := desk.Refuse("This meeting is not open to you.")
	if len(list) == 1 && list[0].Origin != "" {
		// Host opens it to whoever looks after this country's people.
		return list[0], nil, refused
	}
	return Meeting{}, nil, refused
}

func (m Meeting) planned() error {
	if m.Status != Planned {
		return desk.Refuse("This meeting is no longer planned.")
	}
	return nil
}

// Send lets the invitations go: from now everybody invited is written to,
// also those added later.
func (s *Service) Send(c *desk.Call, id string) (int, error) {
	m, _, err := s.Open(c, id, true)
	if err != nil {
		return 0, err
	}
	if err := m.planned(); err != nil {
		return 0, err
	}
	if !m.Starts.After(c.Now) {
		return 0, desk.Refuse("This meeting has begun.")
	}
	if m.Mode != Physical && m.Link == "" {
		return 0, desk.Refuse("Add the meeting link first, so that people can join.")
	}
	if _, err := c.Exec(`UPDATE org_structure.online_session SET sent_at = COALESCE(sent_at, $2) WHERE id = $1::uuid`, id, c.Now); err != nil {
		return 0, err
	}
	return s.invite(c, m, "invite")
}

// invite queues one message for each person invited who has not had this
// one, and tells staff in Edify.
func (s *Service) invite(c *desk.Call, m Meeting, occasion string) (int, error) {
	key := occasion
	if occasion != "invite" {
		key += ":" + strconv.Itoa(m.Revision)
	}
	n, err := s.queue(c, m.ID, key, "p.answer <> 'no' OR $2::text LIKE 'change%'", c.Now, &m.Starts)
	if err != nil {
		return 0, err
	}
	staff, err := desk.Column[string](c, `SELECT p.user_id FROM org_structure.meeting_person p WHERE p.session_id = $1::uuid AND p.user_id IS NOT NULL AND p.removed_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM org_structure.meeting_message x WHERE x.person_id = p.id AND x.occasion = $2::text AND x.channel = 'app')`, m.ID, key)
	if err != nil {
		return 0, err
	}
	if len(staff) > 0 {
		if _, err := c.Exec(`INSERT INTO org_structure.meeting_message (person_id, occasion, channel, state, due_at, settled_at, created_at)
 SELECT p.id, $2::text, 'app', 'accepted', $3, $3, $3 FROM org_structure.meeting_person p WHERE p.session_id = $1::uuid AND p.user_id = ANY($4) ON CONFLICT DO NOTHING`, m.ID, key, c.Now, staff); err != nil {
			return 0, err
		}
		title := map[string]string{"invite": "You are invited: ", "change": "Meeting changed: ", "cancel": "Meeting cancelled: "}[occasion]
		c.Tells(desk.Notice{Event: "meeting." + occasion, Category: "schedule", Priority: "normal", Title: cut(title+m.Title, 200), Body: whenWords(m, homecountry.Zone()) + ".", Kind: "meeting", ID: orgstructure.ShortID(m.ID), Sender: c.Person.UserID}, staff...)
	}
	return int(n) + len(staff), nil
}

// queue writes the messages waiting to go: an email where there is an
// address, else an SMS where one can be sent.
func (s *Service) queue(c *desk.Call, id, occasion, who string, due time.Time, stale *time.Time) (int64, error) {
	return c.Exec(`INSERT INTO org_structure.meeting_message (person_id, occasion, channel, due_at, stale_at, created_at)
 SELECT p.id, $2::text, CASE WHEN p.email <> '' THEN 'email' ELSE 'sms' END, $3, $4, $5 FROM org_structure.meeting_person p
 WHERE p.session_id = $1::uuid AND p.removed_at IS NULL AND (`+who+`) AND (p.email <> '' OR p.phone <> '' AND $6) ON CONFLICT DO NOTHING`, id, occasion, due, stale, c.Now, s.SMS)
}

// Change is what an edit may change besides the day.
type Change struct {
	Title, Purpose, Description, Expected string
	Platform, Link, AccessNotes           string
	Venue, TravelNotes, Facilitator       string
	Agenda, Materials, Contact            string
	Reminders                             []int
}

// Edit changes a meeting's words. People are told again when where they go
// to changed.
func (s *Service) Edit(c *desk.Call, id string, x Change) error {
	m, _, err := s.Open(c, id, true)
	if err != nil {
		return err
	}
	if err := m.planned(); err != nil {
		return err
	}
	p := Plan{Title: x.Title, Mode: m.Mode, Minutes: m.Minutes, Link: x.Link, Venue: x.Venue, Platform: x.Platform, AccessNotes: x.AccessNotes, TravelNotes: x.TravelNotes, Zone: m.Zone, Starts: c.Now.Add(time.Hour), Countries: []orgstructure.Country{{}}}
	if err := p.check(c); err != nil {
		return err
	}
	moved := p.Link != m.Link || p.Venue != m.Venue || p.Platform != m.Platform
	if _, err := c.Exec(`UPDATE org_structure.online_session SET title = $2, purpose = $3, description = $4, expected = $5, platform = $6, join_link = $7, access_notes = $8, venue = $9, travel_notes = $10, facilitator = $11, agenda = $12, materials = $13,
  owner_contact = $14, reminders = $15, revision = revision + $16, updated_at = $17 WHERE id = $1::uuid`, id, p.Title, x.Purpose, x.Description, x.Expected, cut(p.Platform, 48), p.Link, p.AccessNotes, cut(p.Venue, 255), p.TravelNotes, cut(x.Facilitator, 160), x.Agenda, x.Materials,
		cut(x.Contact, 254), reminders(x.Reminders), one(moved), c.Now); err != nil {
		return err
	}
	if moved && m.Sent != nil {
		m.Revision++
		m.Title, m.Link, m.Venue = p.Title, p.Link, p.Venue
		if _, err := s.invite(c, m, "change"); err != nil {
			return err
		}
	}
	return c.Audit("meeting.edited", "Meeting", id, map[string]any{"title": p.Title, "told": moved && m.Sent != nil})
}

func one(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Move gives a meeting another day or hour. The same activity and the same
// meeting stay: the plan moves first by its own rules, then the invitations
// are sent again. It opens its own transactions.
func (s *Service) Move(c *desk.Call, id string, starts time.Time, minutes int, reason string) ([]string, error) {
	m, in, err := s.Open(c, id, false)
	if err != nil {
		return nil, err
	}
	if err := m.planned(); err != nil {
		return nil, err
	}
	if m.Started != nil {
		return nil, desk.Refuse("This meeting has begun.")
	}
	if !starts.After(c.Now) {
		return nil, desk.Refuse("This time has passed. Choose a coming one.")
	}
	if minutes < 10 || minutes > 720 {
		return nil, desk.Refuse("Give a length from 10 to 720 minutes a day.")
	}
	if strings.TrimSpace(reason) == "" {
		return nil, desk.Refuse("Say why it moves.")
	}
	warnings := []string{}
	var last *time.Time
	if m.Ends != nil {
		days := int(m.Ends.Sub(dayOf(m.Starts, m.Zone)).Hours() / 24)
		d := dayOf(starts, m.Zone).AddDate(0, 0, days)
		last = &d
	}
	check := func() error {
		people, err := desk.Column[string](c, `SELECT p.user_id FROM org_structure.meeting_person p WHERE p.session_id = $1::uuid AND p.required AND p.removed_at IS NULL AND p.user_id IS NOT NULL`, id)
		if err != nil {
			return err
		}
		return s.free(c, in, starts, last, minutes, append(people, m.Owner), id, &warnings)
	}
	if err := check(); err != nil {
		return nil, err
	}
	was, now := dayOf(m.Starts, homecountry.ZoneName), dayOf(starts, homecountry.ZoneName)
	if m.Activity != "" && !was.Equal(now) {
		if _, err := s.Work.Reschedule(c, c.Person, activities.MoveRequest{ActivityID: m.Activity, Date: now.Format(time.DateOnly), Reason: reason, Sessions: true}, c.Origin); err != nil {
			return nil, refusal(err)
		}
	}
	return warnings, c.InTx(func() error {
		m, _, err := s.Open(c, id, true)
		if err != nil {
			return err
		}
		return s.moved(c, m, starts, minutes, last, reason)
	})
}

// moved writes a meeting's new time and tells everybody.
func (s *Service) moved(c *desk.Call, m Meeting, starts time.Time, minutes int, last *time.Time, reason string) error {
	if _, err := c.Exec(`UPDATE org_structure.online_session SET starts_at = $2, minutes = $3, ends_on = $4, revision = revision + 1, updated_at = $5, fy = $6 WHERE id = $1::uuid`, m.ID, starts, minutes, last, c.Now, schooldirectory.FYOfDay(dayOf(starts, homecountry.ZoneName))); err != nil {
		return err
	}
	// A reminder of the old time must not go.
	if _, err := c.Exec(`UPDATE org_structure.meeting_message x SET state = 'dropped', settled_at = $2, problem = 'The meeting moved.' FROM org_structure.meeting_person p WHERE p.id = x.person_id AND p.session_id = $1::uuid AND x.state = 'waiting' AND x.occasion <> 'invite'`, m.ID, c.Now); err != nil {
		return err
	}
	from := m.Starts
	m.Starts, m.Minutes, m.Ends, m.Revision = starts, minutes, last, m.Revision+1
	if m.Sent != nil {
		if _, err := s.invite(c, m, "change"); err != nil {
			return err
		}
	}
	return c.AuditRow(desk.Row{Action: "meeting.moved", Kind: "Meeting", ID: m.ID, System: c.Person.UserID == "", Payload: map[string]any{"from": from.Format(time.RFC3339), "to": starts.Format(time.RFC3339), "reason": reason}})
}

// Cancel cancels the plan by its own rules, then the meeting. rest cancels
// the later ones of a repeating meeting too.
func (s *Service) Cancel(c *desk.Call, id, reason string, rest bool) (int, error) {
	m, _, err := s.Open(c, id, false)
	if err != nil {
		return 0, err
	}
	if err := m.planned(); err != nil {
		return 0, err
	}
	if reason = strings.TrimSpace(reason); reason == "" {
		return 0, desk.Refuse("Say why it is cancelled.")
	}
	list := []Meeting{m}
	if rest && m.Series != "" {
		if list, err = read(c, c.Pool, `s.series_id::text = $1 AND s.series_place >= $2 AND s.status = 'planned' AND s.owner_user_id = $3 ORDER BY s.series_place`, m.Series, m.Place, c.Person.UserID); err != nil {
			return 0, err
		}
	}
	done := 0
	for _, x := range list {
		if x.Activity != "" {
			if _, err := s.Work.Cancel(c, c.Person, activities.CancelRequest{ActivityID: x.Activity, Reason: reason, Sessions: true}, c.Origin); err != nil {
				if done > 0 {
					return done, desk.Refuse("%d cancelled. The one on %s was not: %s", done, x.Starts.In(homecountry.Zone()).Format("2 January 2006"), refusal(err))
				}
				return 0, refusal(err)
			}
		}
		if err := c.InTx(func() error { return s.cancelled(c, x, reason) }); err != nil {
			return done, err
		}
		done++
	}
	return done, nil
}

func (s *Service) cancelled(c *desk.Call, m Meeting, reason string) error {
	n, err := c.Exec(`UPDATE org_structure.online_session SET status = 'cancelled', outcome = $2, closed_by = NULLIF($3, ''), closed_at = $4, revision = revision + 1, updated_at = $4 WHERE id = $1::uuid AND status = 'planned'`, m.ID, reason, c.Person.UserID, c.Now)
	if err != nil || n == 0 {
		return err
	}
	if _, err := c.Exec(`UPDATE org_structure.meeting_message x SET state = 'dropped', settled_at = $2, problem = 'The meeting was cancelled.' FROM org_structure.meeting_person p WHERE p.id = x.person_id AND p.session_id = $1::uuid AND x.state = 'waiting'`, m.ID, c.Now); err != nil {
		return err
	}
	if m.Sent != nil && m.Starts.After(c.Now) {
		m.Revision++
		if _, err := s.invite(c, m, "cancel"); err != nil {
			return err
		}
	}
	return c.AuditRow(desk.Row{Action: "meeting.cancelled", Kind: "Meeting", ID: m.ID, System: c.Person.UserID == "", Payload: map[string]any{"reason": reason}})
}

// Start begins the plan's work by its own rules.
func (s *Service) Start(c *desk.Call, id string) error {
	m, _, err := s.Open(c, id, false)
	if err != nil {
		return err
	}
	if err := m.planned(); err != nil {
		return err
	}
	if m.Started != nil {
		return nil
	}
	if m.Activity != "" && activities.Startable(m.ActivityStatus) {
		if _, err := s.Work.StartActivity(c, c.Person, m.Activity, "", c.Origin); err != nil {
			return refusal(err)
		}
	}
	return c.InTx(func() error {
		if _, err := c.Exec(`UPDATE org_structure.online_session SET started_at = $2, updated_at = $2 WHERE id = $1::uuid AND started_at IS NULL`, id, c.Now); err != nil {
			return err
		}
		return c.Audit("meeting.started", "Meeting", id, nil)
	})
}

// Attend writes who came. ids are people of the meeting; none is everybody
// not yet marked.
func (s *Service) Attend(c *desk.Call, id string, people []string, state string) (int64, error) {
	if !slices.Contains([]string{"present", "partial", "absent"}, state) {
		return 0, desk.Refuse("Choose present, part of it, or absent.")
	}
	m, in, err := s.Host(c, id, true)
	if err != nil {
		return 0, err
	}
	if m.Status == Cancelled {
		return 0, desk.Refuse("This meeting was cancelled.")
	}
	if m.Started == nil && m.Starts.After(c.Now) {
		return 0, desk.Refuse("This meeting has not started yet.")
	}
	n, err := c.Exec(`UPDATE org_structure.meeting_person SET attendance = $3::text, recorded_by = $4, recorded_at = $5,
  outcome = CASE WHEN $3::text = 'absent' THEN 'again' WHEN outcome IN ('', 'again') THEN CASE WHEN $6 THEN 'done' ELSE '' END ELSE outcome END
 WHERE session_id = $1::uuid AND removed_at IS NULL AND country_id::text = ANY($7) AND (id::text = ANY($2) OR cardinality($2::text[]) = 0 AND attendance = '')`, id, list(people), state, c.Person.UserID, c.Now, m.Kind == "orientation", orgstructure.IDs(in))
	if err != nil {
		return 0, err
	}
	if n == 0 && len(people) > 0 {
		return 0, desk.Refuse("None of these people are in this meeting.")
	}
	return n, c.Audit("meeting.attendance", "Meeting", id, map[string]any{"state": state, "people": n})
}

// Action is something a meeting decided somebody will do.
type Action struct {
	What, Kind, AssignedTo, Country, Person string
	Due                                     time.Time
}

// Held is what the organizer says of a meeting that was held.
type Held struct {
	Day                                     time.Time
	From, To                                string
	Topics, Achieved, Challenges, Technical string
	Questions, Actions, Gaps, GoodPractices string
	Covered                                 []string
	Recording                               string
	// Form is what the activity's own completion asks for besides.
	Form url.Values
	// Evidence is a kept file's stored name and own name.
	EvidenceStored, EvidenceName string
}

// Notes are the parts of a meeting's record, in the order they are read.
var Notes = desk.Choices{{"topics", "Topics covered"}, {"achieved", "Objectives achieved"}, {"challenges", "Challenges"}, {"technical", "Technical issues"}, {"questions", "Questions raised"}, {"actions", "Agreed actions"}, {"gaps", "Gaps found"}, {"practices", "Good practices"}}

// Count is who a meeting invited and who came.
type Count struct {
	Invited, Yes, No, Help, Present, Partial, Absent, Waiting int
	Teachers, Leaders, Others                                 int
	Schools, Districts                                        int
}

// Came is everybody who was there, for all or part of it.
func (n Count) Came() int { return n.Present + n.Partial }

const counts = `count(*), count(*) FILTER (WHERE p.answer = 'yes'), count(*) FILTER (WHERE p.answer = 'no'), count(*) FILTER (WHERE p.answer = 'help'),
 count(*) FILTER (WHERE p.attendance = 'present'), count(*) FILTER (WHERE p.attendance = 'partial'), count(*) FILTER (WHERE p.attendance = 'absent'), count(*) FILTER (WHERE p.attendance = ''),
 count(*) FILTER (WHERE p.kind = 'teacher' AND p.attendance IN ('present', 'partial')), count(*) FILTER (WHERE p.kind = 'leader' AND p.attendance IN ('present', 'partial')), count(*) FILTER (WHERE p.kind NOT IN ('teacher', 'leader') AND p.attendance IN ('present', 'partial')),
 count(DISTINCT p.school_id) FILTER (WHERE p.attendance IN ('present', 'partial')), count(DISTINCT NULLIF(p.district_id, '')) FILTER (WHERE p.attendance IN ('present', 'partial'))`

func (n *Count) into() []any {
	return []any{&n.Invited, &n.Yes, &n.No, &n.Help, &n.Present, &n.Partial, &n.Absent, &n.Waiting, &n.Teachers, &n.Leaders, &n.Others, &n.Schools, &n.Districts}
}

// Complete hands the plan's work in with the head count of the register,
// then closes the meeting. Whoever was not marked was not there.
func (s *Service) Complete(c *desk.Call, id string, h Held) error {
	m, _, err := s.Open(c, id, false)
	if err != nil {
		return err
	}
	if err := m.planned(); err != nil {
		return err
	}
	if m.Starts.After(c.Now) && m.Started == nil {
		return desk.Refuse("This meeting has not started yet.")
	}
	zone, err := time.LoadLocation(m.Zone)
	if err != nil {
		zone = homecountry.Zone()
	}
	from, to, err := h.times(zone)
	if err != nil {
		return err
	}
	if h.Day.After(c.Today()) {
		return desk.Refuse("The day it was held cannot be in the future.")
	}
	if h.Recording != "" && (!strings.HasPrefix(h.Recording, "https://") || len(h.Recording) > 500) {
		return desk.Refuse("Give the recording as an address that starts with https://.")
	}
	n, err := s.count(c, id)
	if err != nil {
		return err
	}
	if n.Invited > 0 && n.Came() == 0 {
		return desk.Refuse("Mark who came first. If nobody came, cancel the meeting instead.")
	}
	if m.Activity != "" && !activities.HandedIn(m.ActivityStatus) {
		form := url.Values{}
		for k, v := range h.Form {
			form[k] = v
		}
		form.Set("actual_delivery_date", h.Day.Format(time.DateOnly))
		form.Set("teachers_attended", strconv.Itoa(n.Teachers))
		form.Set("leaders_attended", strconv.Itoa(n.Leaders))
		form.Set("other_participants", strconv.Itoa(n.Others))
		form.Set("actual_outcome", firstOf(h.Achieved, h.Topics))
		form.Set("actual_observations", h.Challenges)
		form.Set("follow_up_note", h.Actions)
		if _, err := s.Work.Complete(c, c.Person, activities.CompleteRequest{ActivityID: m.Activity, Form: form, Sessions: true}, c.Origin); err != nil {
			return refusal(err)
		}
	}
	notes, err := json.Marshal(map[string]string{"topics": h.Topics, "achieved": h.Achieved, "challenges": h.Challenges, "technical": h.Technical, "questions": h.Questions, "actions": h.Actions, "gaps": h.Gaps, "practices": h.GoodPractices})
	if err != nil {
		return err
	}
	return c.InTx(func() error {
		done, err := c.Exec(`UPDATE org_structure.online_session SET status = 'completed', started_at = COALESCE(started_at, $3), held_from = $3, held_to = $4, notes = $5, covered = $6, recording = $7, evidence_stored = $8, evidence_name = $9, outcome = $10, closed_by = $11, closed_at = $12, updated_at = $12
 WHERE id = $1::uuid AND status = 'planned' AND owner_user_id = $2`, id, c.Person.UserID, from, to, notes, list(h.Covered), h.Recording, h.EvidenceStored, h.EvidenceName, firstOf(h.Achieved, h.Topics), c.Person.UserID, c.Now)
		if err != nil {
			return err
		}
		if done == 0 {
			return desk.Refuse("This meeting is no longer planned.")
		}
		if _, err := c.Exec(`UPDATE org_structure.meeting_person SET attendance = 'absent', outcome = 'again', recorded_by = $2, recorded_at = $3 WHERE session_id = $1::uuid AND removed_at IS NULL AND attendance = ''`, id, c.Person.UserID, c.Now); err != nil {
			return err
		}
		if _, err := c.Exec(`UPDATE org_structure.meeting_message x SET state = 'dropped', settled_at = $2, problem = 'The meeting is over.' FROM org_structure.meeting_person p WHERE p.id = x.person_id AND p.session_id = $1::uuid AND x.state = 'waiting'`, id, c.Now); err != nil {
			return err
		}
		if m.Sent != nil {
			// Whoever missed it hears so once, while it is still fresh.
			stale := c.Now.AddDate(0, 0, 3)
			if _, err := s.queue(c, id, "missed", "p.attendance = 'absent' AND p.answer <> 'no'", c.Now, &stale); err != nil {
				return err
			}
		}
		return c.Audit("meeting.completed", "Meeting", id, map[string]any{"invited": n.Invited, "came": n.Came(), "held_on": h.Day.Format(time.DateOnly)})
	})
}

func (h Held) times(zone *time.Location) (from, to time.Time, err error) {
	at := func(clock string) (time.Time, error) {
		return time.ParseInLocation("2006-01-02 15:04", h.Day.Format(time.DateOnly)+" "+clock, zone)
	}
	if from, err = at(h.From); err == nil {
		to, err = at(h.To)
	}
	if err != nil {
		return from, to, desk.Refuse("Give when it began and ended, such as 14:30.")
	}
	if to.Before(from) && from.Sub(to) >= 12*time.Hour {
		to = to.AddDate(0, 0, 1) // It ran past midnight.
	}
	if !to.After(from) {
		return from, to, desk.Refuse("It ended before it began. Check the times.")
	}
	return from, to, nil
}

// Assign gives somebody something to do, as the meeting decided.
func (s *Service) Assign(c *desk.Call, id string, x Action) (string, error) {
	m, in, err := s.Host(c, id, true)
	if err != nil {
		return "", err
	}
	if m.Status == Cancelled {
		return "", desk.Refuse("This meeting was cancelled.")
	}
	if x.What = strings.TrimSpace(x.What); x.What == "" || len([]rune(x.What)) > 500 {
		return "", desk.Refuse("Say what is to be done, in up to 500 characters.")
	}
	if x.Due.Before(c.Today()) {
		return "", desk.Refuse("Choose a coming day for it.")
	}
	if x.Country != "" && !slices.ContainsFunc(in, func(k orgstructure.Country) bool { return k.ID == x.Country }) {
		return "", desk.Refuse("Choose a country of this meeting.")
	}
	offered, err := s.Assignees(c, in)
	if err != nil {
		return "", err
	}
	if !offered.Has(x.AssignedTo) {
		return "", desk.Refuse("Choose a person from the list.")
	}
	var made string
	if _, err := c.One(`INSERT INTO org_structure.meeting_action (session_id, country_id, person_id, what, kind, assigned_to, due_on, created_by, created_at)
 VALUES ($1::uuid, NULLIF($2, '')::uuid, (SELECT p.id FROM org_structure.meeting_person p WHERE p.session_id = $1::uuid AND p.id::text = $3), $4, $5, $6, $7, $8, $9) RETURNING id::text`,
		[]any{id, x.Country, x.Person, x.What, firstOf(x.Kind, "action"), x.AssignedTo, x.Due, c.Person.UserID, c.Now}, &made); err != nil {
		return "", err
	}
	if x.AssignedTo != c.Person.UserID {
		c.Tells(desk.Notice{Event: "meeting.action", Category: "schedule", Priority: "normal", Title: "Follow-up asked of you", Body: cut(x.What, 300) + " Due " + x.Due.Format("2 Jan 2006") + ".", Kind: "meeting_action", ID: orgstructure.ShortID(made), Sender: c.Person.UserID}, x.AssignedTo)
	}
	return made, c.Audit("meeting.action_assigned", "Meeting", id, map[string]any{"action": made, "to": x.AssignedTo, "due": x.Due.Format(time.DateOnly)})
}

// Assignees are the staff a follow-up may be asked of: the organizer, the
// meeting's countries' CCEOs, leads, directors, coordinators and assessors,
// and the region's own positions.
func (s *Service) Assignees(c *desk.Call, in []orgstructure.Country) (desk.Choices, error) {
	return c.Pairs(assignees, orgstructure.IDs(in), c.Person.UserID)
}

// Done closes a follow-up: whoever it was asked of, or the organizer.
func (s *Service) Done(c *desk.Call, action, note string) error {
	if note = strings.TrimSpace(note); note == "" {
		return desk.Refuse("Say what was done.")
	}
	var meeting, owner, what string
	found, err := c.One(`UPDATE org_structure.meeting_action x SET done_at = $3, done_by = $2, done_note = $4 FROM org_structure.online_session s WHERE s.id = x.session_id AND x.id::text = $1 AND x.done_at IS NULL AND (x.assigned_to = $2 OR s.owner_user_id = $2) RETURNING s.id::text, s.owner_user_id, x.what`,
		[]any{action, c.Person.UserID, c.Now, note}, &meeting, &owner, &what)
	if err != nil {
		return err
	}
	if !found {
		return desk.Refuse("This follow-up is done already, or is not yours.")
	}
	// Somebody who was helped needs it no more, once all that was asked for
	// them is done.
	if _, err := c.Exec(`UPDATE org_structure.meeting_person p SET needs_support = false FROM org_structure.meeting_action x WHERE x.id::text = $1 AND p.id = x.person_id AND NOT EXISTS (SELECT 1 FROM org_structure.meeting_action y WHERE y.person_id = p.id AND y.done_at IS NULL)`, action); err != nil {
		return err
	}
	if owner != c.Person.UserID {
		c.Tells(desk.Notice{Event: "meeting.done", Category: "schedule", Priority: "low", Title: "Follow-up done", Body: cut(what, 300), Kind: "meeting", ID: orgstructure.ShortID(meeting), Sender: c.Person.UserID}, owner)
	}
	return c.Audit("meeting.action_done", "Meeting", meeting, map[string]any{"action": action, "note": cut(note, 200)})
}

// Follow brings the meetings in step with their plan: one moved, cancelled or
// handed in from My Plan or the Calendar is the same here. It answers how
// many it changed.
func (s *Service) Follow(c *desk.Call) (int, error) {
	list, err := read(c, c.Q, `s.status = 'planned' AND s.activity_id IS NOT NULL AND (act.id IS NULL OR act.deleted_at IS NOT NULL OR act.status = 'cancelled' OR COALESCE(act.planned_date, (act.scheduled_date AT TIME ZONE '`+homecountry.ZoneName+`')::date) <> (s.starts_at AT TIME ZONE '`+homecountry.ZoneName+`')::date)
 AND act.actual_delivery_date IS NULL ORDER BY s.starts_at, s.id LIMIT 200 FOR UPDATE OF s SKIP LOCKED`)
	if err != nil {
		return 0, err
	}
	for _, m := range list {
		if m.ActivityStatus == "" || m.ActivityStatus == Cancelled || m.ActivityDay == nil {
			if err := s.cancelled(c, m, "Cancelled in the plan."); err != nil {
				return 0, err
			}
			continue
		}
		shift := int(m.ActivityDay.Sub(dayOf(m.Starts, homecountry.ZoneName)).Hours() / 24)
		at, err := time.LoadLocation(m.Zone)
		if err != nil {
			at = homecountry.Zone()
		}
		last := m.Ends
		if last != nil {
			d := last.AddDate(0, 0, shift)
			last = &d
		}
		if err := s.moved(c, m, m.Starts.In(at).AddDate(0, 0, shift), m.Minutes, last, "Moved in the plan."); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}

// ErrNone is a token that opens nothing.
var ErrNone = errors.New("meetings: no such invitation")
