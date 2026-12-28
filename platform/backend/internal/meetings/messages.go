package meetings

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// assignees is the SQL of Assignees.
const assignees = `SELECT DISTINCT ON (n, u.id) u.id, u.name || ' (' || CASE u.active_role WHEN 'CountryDirector' THEN 'Country Director' WHEN 'ProjectCoordinator' THEN 'Project Coordinator' WHEN 'ImpactAssessment' THEN 'Impact Assessment' WHEN 'RegionalEducationTechnologyLead' THEN 'Regional EdTech Lead'
   WHEN 'RegionalProgramLead' THEN 'Regional Program Lead' ELSE u.active_role END || ')'
 FROM (SELECT u.id, u.name, u.active_role, CASE WHEN u.id = $2 THEN '' ELSE lower(u.name) END AS n FROM "user" u WHERE u.is_active AND u.deleted_at IS NULL) u
 WHERE u.id = $2 OR u.active_role IN ('RegionalEducationTechnologyLead', 'RegionalProgramLead') OR u.active_role IN ('CCEO', 'Program Lead', 'CountryDirector', 'ProjectCoordinator', 'ImpactAssessment') AND EXISTS (SELECT 1 FROM country_registry.country k WHERE k.id::text = ANY($1)
  AND (EXISTS (SELECT 1 FROM country_registry.country_membership am WHERE am.user_id = u.id AND am.country_id = k.id AND am.revoked_at IS NULL)
   OR NOT EXISTS (SELECT 1 FROM country_registry.country_membership am WHERE am.user_id = u.id) AND k.roles_source = 'profile')) ORDER BY n, u.id`

// InvitationPath is where an invitation's page is.
const InvitationPath = "/learn/invitation/"

// Token opens one person's invitation: their id, and a signature nobody can
// make without the key. Nothing is stored, so nothing can leak.
func (s *Service) Token(person string) string {
	short := orgstructure.ShortID(person)
	return short + "." + s.sign(short)
}

func (s *Service) sign(short string) string {
	mac := hmac.New(sha256.New, s.Key)
	mac.Write([]byte("edify-meeting-invitation/v1/" + short))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:18])
}

// PersonOf is whose invitation a token opens.
func (s *Service) PersonOf(token string) (string, bool) {
	short, signed, ok := strings.Cut(token, ".")
	if !ok || !hmac.Equal([]byte(signed), []byte(s.sign(short))) {
		return "", false
	}
	id := orgstructure.LongID(short)
	return id, len(id) == 36
}

// Link is a person's invitation address.
func (s *Service) Link(person string) string { return s.BaseURL + InvitationPath + s.Token(person) }

// whenWords is a meeting's time as a sentence says it, in a place's clock.
func whenWords(m Meeting, at *time.Location) string {
	start := m.Starts.In(at)
	out := start.Format("Monday 2 January 2006, 15:04") + " to " + start.Add(time.Duration(m.Minutes)*time.Minute).Format("15:04")
	if m.Ends != nil && !m.Ends.Equal(dayOf(m.Starts, m.Zone)) {
		out += " each day until " + m.Ends.Format("2 January")
	}
	return out
}

// Invitation is one person's own view of a meeting.
type Invitation struct {
	Meeting
	Person, Name, Email, Phone, Country, CountryName string
	Answer                                           string
	Rating                                           *int
	Attendance                                       string
	Zone                                             *time.Location
}

// When is the meeting's time on the person's own clock.
func (x Invitation) When() string { return whenWords(x.Meeting, x.Zone) }

// Clock names that clock: the country, whose time it is.
func (x Invitation) Clock() string { return x.CountryName + " time" }

// Invited reads the invitation a token opens.
func (s *Service) Invited(ctx context.Context, q interface {
	querier
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, token string) (Invitation, error) {
	var x Invitation
	id, ok := s.PersonOf(token)
	if !ok {
		return x, ErrNone
	}
	var meeting string
	err := q.QueryRow(ctx, `SELECT p.id::text, p.session_id::text, p.name, p.email, p.phone, p.country_id::text, k.name, p.answer, p.rating, p.attendance FROM org_structure.meeting_person p JOIN country_registry.country k ON k.id = p.country_id WHERE p.id = $1::uuid AND p.removed_at IS NULL`, id).
		Scan(&x.Person, &meeting, &x.Name, &x.Email, &x.Phone, &x.Country, &x.CountryName, &x.Answer, &x.Rating, &x.Attendance)
	if errors.Is(err, pgx.ErrNoRows) {
		return x, ErrNone
	}
	if err != nil {
		return x, fmt.Errorf("meetings: reading an invitation: %w", err)
	}
	list, err := read(ctx, q, `s.id = $1::uuid`, meeting)
	if err != nil || len(list) == 0 {
		return x, errors.Join(ErrNone, err)
	}
	x.Meeting = list[0]
	zones, err := Zones(ctx, q, []string{x.Country})
	if err != nil {
		return x, err
	}
	if x.Zone = zones[x.Country]; x.Zone == nil {
		x.Zone = homecountry.Zone()
	}
	return x, nil
}

// Respond keeps a person's answer: yes, no, or help.
func (s *Service) Respond(c *desk.Call, token, answer, note string) (Invitation, error) {
	x, err := s.Invited(c, c.Q, token)
	if err != nil {
		return x, err
	}
	if !slices.Contains([]string{"yes", "no", "help"}, answer) {
		return x, desk.Refuse("Choose one of the three answers.")
	}
	if x.Status != Planned || x.Over().Before(c.Now) {
		return x, desk.Refuse("This meeting is over or was cancelled, so no answer is needed.")
	}
	if _, err := c.Exec(`UPDATE org_structure.meeting_person SET answer = $2::text, answered_at = $3, answer_note = $4, needs_support = needs_support OR $2::text = 'help' WHERE id = $1::uuid`, x.Person, answer, c.Now, cut(strings.TrimSpace(note), 1000)); err != nil {
		return x, err
	}
	if answer == "help" && x.Answer != "help" {
		who := []string{x.Owner}
		if x.Origin != "" {
			if who, err = lookedAfter(c); err != nil {
				return x, err
			}
		}
		c.Tells(desk.Notice{Event: "meeting.help", Category: "schedule", Priority: "normal", Title: "Someone invited asks for help", Body: cut(x.Name+": "+firstOf(strings.TrimSpace(note), x.Title), 300), Kind: "meeting", ID: orgstructure.ShortID(x.ID)}, who...)
	}
	x.Answer = answer
	return x, nil
}

// Rate keeps what a person who came says of the meeting.
func (s *Service) Rate(c *desk.Call, token string, rating int, comment string) (Invitation, error) {
	x, err := s.Invited(c, c.Q, token)
	if err != nil {
		return x, err
	}
	if x.Status != Completed || x.Attendance != "present" && x.Attendance != "partial" {
		return x, desk.Refuse("Only people who came can say how it was, after the meeting.")
	}
	if rating < 1 || rating > 5 {
		return x, desk.Refuse("Choose from 1 to 5.")
	}
	x.Rating = &rating
	_, err = c.Exec(`UPDATE org_structure.meeting_person SET rating = $2, comment = $3 WHERE id = $1::uuid`, x.Person, rating, cut(strings.TrimSpace(comment), 2000))
	return x, err
}

// Calendar is the meeting as a calendar file. The same meeting keeps its
// name in every calendar, so a moved one replaces the old.
func (s *Service) Calendar(x Invitation, now time.Time) string {
	esc := strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r", "", "\n", `\n`).Replace
	stamp := func(t time.Time) string { return t.UTC().Format("20060102T150405Z") }
	status, where := "CONFIRMED", x.Venue
	if x.Status == Cancelled {
		status = "CANCELLED"
	}
	about := []string{}
	for _, t := range []string{x.Purpose, x.AccessNotes, x.Agenda} {
		if t != "" {
			about = append(about, t)
		}
	}
	if x.Mode != Physical {
		where = strings.Trim(where+", "+x.Link, ", ")
		if x.Meeting.Link != "" {
			about = append(about, "Join: "+x.Meeting.Link)
		}
	}
	lines := []string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//Edify//Meetings//EN", "METHOD:PUBLISH", "BEGIN:VEVENT", "UID:" + x.ID + "@edify", "SEQUENCE:" + strconv.Itoa(x.Revision), "DTSTAMP:" + stamp(now),
		"DTSTART:" + stamp(x.Starts), "DTEND:" + stamp(x.Starts.Add(time.Duration(x.Minutes)*time.Minute))}
	if x.Ends != nil {
		if days := int(x.Ends.Sub(dayOf(x.Starts, x.Meeting.Zone)).Hours() / 24); days > 0 {
			lines = append(lines, "RRULE:FREQ=DAILY;COUNT="+strconv.Itoa(days+1))
		}
	}
	lines = append(lines, "SUMMARY:"+esc(x.Title), "LOCATION:"+esc(where), "DESCRIPTION:"+esc(strings.Join(about, "\n")), "STATUS:"+status, "END:VEVENT", "END:VCALENDAR")
	var out strings.Builder
	for _, l := range lines {
		// A calendar line is at most 75 bytes; the rest goes on, indented.
		for first := true; len(l) > 0; first = false {
			n := 73
			if first {
				n = 74
			} else {
				out.WriteString(" ")
			}
			if n >= len(l) {
				n = len(l)
			} else {
				for n > 0 && l[n]&0xC0 == 0x80 {
					n--
				}
			}
			out.WriteString(l[:n] + "\r\n")
			l = l[n:]
		}
	}
	return out.String()
}

// words are a message's subject and body for one person.
func (s *Service) words(x Invitation, occasion string) (subject, body string) {
	kind, _, _ := strings.Cut(occasion, ":")
	subject = map[string]string{"invite": "Invitation: ", "change": "Changed: ", "cancel": "Cancelled: ", "remind": "Reminder: ", "missed": "We missed you: "}[kind] + x.Title
	b := []string{"Hello " + x.Name + ",", ""}
	switch kind {
	case "cancel":
		return subject, strings.Join(append(b, x.Title+" on "+x.When()+" ("+x.Clock()+") is cancelled.", "", "Edify"), "\n")
	case "missed":
		b = append(b, "You were invited to "+x.Title+" on "+x.When()+", and we did not see you there. If you need help to take part, open your invitation and choose “I need assistance”, or write to us.")
	default:
		first := "You are invited to " + x.Title + "."
		if kind == "change" {
			first = x.Title + " has changed. These are the new details."
		} else if kind == "remind" {
			first = x.Title + " is coming up."
		}
		b = append(b, first, "", "When: "+x.When()+" ("+x.Clock()+")")
		if x.Venue != "" {
			b = append(b, "Where: "+x.Venue)
		}
		if x.Mode != Physical {
			b = append(b, "Join: "+x.Meeting.Link)
			if x.AccessNotes != "" {
				b = append(b, x.AccessNotes)
			}
		}
		if x.Facilitator != "" {
			b = append(b, "Facilitator: "+x.Facilitator)
		}
		if x.Purpose != "" {
			b = append(b, "", x.Purpose)
		}
	}
	b = append(b, "", "See the details, answer, or add it to your calendar:", s.Link(x.Person))
	if x.OwnerContact != "" {
		b = append(b, "", "Questions: "+x.OwnerContact)
	}
	return subject, strings.Join(append(b, "", "Edify"), "\n")
}

// text is the same in an SMS.
func (s *Service) text(x Invitation, occasion string) string {
	kind, _, _ := strings.Cut(occasion, ":")
	lead := map[string]string{"invite": "You are invited to ", "change": "Changed: ", "cancel": "Cancelled: ", "remind": "Reminder: ", "missed": "We missed you at "}[kind]
	return "Edify: " + lead + x.Title + ", " + x.Starts.In(x.Zone).Format("Mon 2 Jan 15:04") + ". " + s.Link(x.Person)
}

// Share is the message a person can pass on themselves, on WhatsApp or
// anywhere.
func (s *Service) Share(x Invitation) (text, whatsapp string) {
	text = s.text(x, "invite")
	return text, "https://wa.me/" + strings.TrimPrefix(x.Phone, "+") + "?text=" + url.QueryEscape(text)
}

// Remind queues the reminders that are due: once each, only to people who
// did not say no, and only the latest when several are due at once.
func (s *Service) Remind(c *desk.Call) error {
	type due struct {
		ID       string
		Starts   time.Time
		Revision int
		Sent     time.Time
		Minutes  []int
	}
	list, err := desk.Rows[due](c, `SELECT s.id::text, s.starts_at, s.revision, s.sent_at, s.reminders FROM org_structure.online_session s WHERE s.status = 'planned' AND s.sent_at IS NOT NULL AND s.starts_at > $1 AND s.starts_at < $1::timestamptz + interval '8 days' AND s.reminders <> '{}' ORDER BY s.starts_at, s.id`, c.Now)
	if err != nil {
		return err
	}
	for _, m := range list {
		soonest := 0
		for _, n := range m.Minutes {
			at := m.Starts.Add(-time.Duration(n) * time.Minute)
			if !at.After(c.Now) && at.After(m.Sent) && (soonest == 0 || n < soonest) {
				soonest = n
			}
		}
		if soonest == 0 {
			continue
		}
		key := "remind:" + strconv.Itoa(soonest) + ":" + strconv.Itoa(m.Revision)
		// People invited after it was sent got the details just now.
		if _, err := s.queue(c, m.ID, key, "p.answer <> 'no' AND p.added_at < $3", m.Starts.Add(-time.Duration(soonest)*time.Minute), &m.Starts); err != nil {
			return err
		}
	}
	return nil
}

// Late tells people of the follow-ups they have not done by their day, and
// whoever they report to: in one notice each, in the morning, and again
// after a week.
func (s *Service) Late(c *desk.Call) error {
	if c.Now.In(homecountry.Zone()).Hour() < 8 {
		return nil
	}
	list, err := desk.Rows[struct {
		User, Name, Lead, What string
		N                      int
	}](c, `WITH late AS (UPDATE org_structure.meeting_action x SET told_on = $1::date WHERE x.done_at IS NULL AND x.due_on < $1::date AND (x.told_on IS NULL OR x.told_on <= $1::date - 7) RETURNING x.assigned_to, x.what, x.due_on)
 SELECT u.id, u.name, COALESCE((SELECT l.user_id FROM staff_profile f JOIN staff_supervisor_assignment v ON v.supervisee_id = f.id JOIN staff_profile l ON l.id = v.supervisor_id WHERE f.user_id = u.id ORDER BY v.id LIMIT 1), ''),
  (array_agg(late.what ORDER BY late.due_on, late.what))[1], count(*)::int FROM late JOIN "user" u ON u.id = late.assigned_to GROUP BY u.id, u.name ORDER BY u.id`, c.Today())
	if err != nil {
		return err
	}
	tell := func(to, title, body string) {
		c.Tells(desk.Notice{Event: "meeting.action_late", Category: "schedule", Priority: "normal", Title: title, Body: cut(body, 500), Kind: "meeting_action", ID: to}, to)
	}
	team, leads := map[string][]string{}, []string{}
	for _, x := range list {
		body := x.What
		if x.N > 1 {
			body += ", and " + strconv.Itoa(x.N-1) + " more"
		}
		tell(x.User, "A meeting follow-up is late", body+".")
		if x.Lead != "" {
			if team[x.Lead] == nil {
				leads = append(leads, x.Lead)
			}
			team[x.Lead] = append(team[x.Lead], x.Name+": "+body)
		}
	}
	for _, lead := range leads {
		tell(lead, "Meeting follow-ups are late in your team", strings.Join(team[lead], "; ")+".")
	}
	return nil
}

// Mailer hands an email to its provider, and Texter an SMS: no error means
// the provider took it, never that anyone got it.
type Mailer func(ctx context.Context, to, subject, body string) (ref string, err error)

// Texter sends an SMS.
type Texter func(ctx context.Context, to, body string) (ref string, err error)

// Worker sends what waits. Any number may run: a message is taken by one.
type Worker struct {
	Pool    *pgxpool.Pool
	Service *Service
	Desk    *desk.Desk
	Mail    Mailer
	Text    Texter
	Logger  *slog.Logger
	Now     func() time.Time
}

// tries is how often a message is tried before it has failed.
const tries = 6

// Run follows the plans, queues the reminders and sends what waits, until
// ctx ends. ready says whether the tables are there.
func (w *Worker) Run(ctx context.Context, ready func(context.Context) error) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		if ready(ctx) == nil {
			if err := w.Once(ctx); err != nil && ctx.Err() == nil {
				w.Logger.Error("meetings: sending messages failed", slog.String("error", err.Error()))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Once is one round.
func (w *Worker) Once(ctx context.Context) error {
	c := w.Desk.System(ctx)
	if err := c.InTx(func() error {
		if _, err := w.Service.Follow(c); err != nil {
			return err
		}
		if err := w.Service.Remind(c); err != nil {
			return err
		}
		return w.Service.Late(c)
	}); err != nil {
		return err
	}
	if err := write(ctx, w.Pool, `UPDATE org_structure.meeting_message SET state = 'dropped', settled_at = $1, problem = 'The meeting began first.' WHERE state = 'waiting' AND stale_at < $1`, w.Now()); err != nil {
		return fmt.Errorf("meetings: dropping stale messages: %w", err)
	}
	for {
		n, err := w.send(ctx)
		if err != nil || n == 0 {
			return err
		}
	}
}

// write makes one change outside a save: the gateway's connections only read
// unless a transaction says otherwise.
func write(ctx context.Context, pool *pgxpool.Pool, sql string, args ...any) error {
	return pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{AccessMode: pgx.ReadWrite}, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	})
}

func (w *Worker) send(ctx context.Context) (int, error) {
	channels := []string{}
	if w.Mail != nil {
		channels = append(channels, "email")
	}
	if w.Text != nil {
		channels = append(channels, "sms")
	}
	if len(channels) == 0 || w.Service.BaseURL == "" {
		return 0, nil // They wait, and the page says that nothing is set up.
	}
	type message struct {
		ID, Person, Occasion, Channel string
		Tries                         int
	}
	now := w.Now()
	var batch []message
	if err := pgx.BeginTxFunc(ctx, w.Pool, pgx.TxOptions{AccessMode: pgx.ReadWrite}, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `WITH taken AS (UPDATE org_structure.meeting_message SET tries = tries + 1, due_at = $1::timestamptz + interval '2 minutes' WHERE id IN (SELECT id FROM org_structure.meeting_message WHERE state = 'waiting' AND due_at <= $1 AND channel = ANY($2) ORDER BY due_at LIMIT 50 FOR UPDATE SKIP LOCKED)
 RETURNING id::text, person_id::text, occasion, channel, tries, created_at)
 SELECT id, person_id, occasion, channel, tries FROM taken ORDER BY created_at, id`, now, channels)
		if err != nil {
			return err
		}
		batch, err = pgx.CollectRows(rows, pgx.RowToStructByPos[message])
		return err
	}); err != nil {
		return 0, fmt.Errorf("meetings: taking messages: %w", err)
	}
	for _, m := range batch {
		x, err := w.Service.Invited(ctx, w.Pool, w.Service.Token(m.Person))
		if errors.Is(err, ErrNone) {
			err = w.settle(ctx, m.ID, "dropped", "", "No longer invited.")
			if err != nil {
				return 0, err
			}
			continue
		}
		if err != nil {
			return 0, err
		}
		var ref string
		if m.Channel == "email" {
			subject, body := w.Service.words(x, m.Occasion)
			ref, err = w.Mail(ctx, x.Email, cut(strings.Join(strings.Fields(subject), " "), 200), body)
		} else {
			ref, err = w.Text(ctx, x.Phone, w.Service.text(x, m.Occasion))
		}
		switch {
		case err == nil:
			err = w.settle(ctx, m.ID, "accepted", ref, "")
		case m.Tries >= tries:
			err = w.settle(ctx, m.ID, "failed", "", cut(err.Error(), 300))
		default:
			err = write(ctx, w.Pool, `UPDATE org_structure.meeting_message SET due_at = $2, problem = $3 WHERE id = $1::uuid`, m.ID, now.Add(time.Duration(m.Tries*m.Tries)*time.Minute), cut(err.Error(), 300))
		}
		if err != nil {
			return 0, err
		}
	}
	return len(batch), nil
}

func (w *Worker) settle(ctx context.Context, id, state, ref, problem string) error {
	if err := write(ctx, w.Pool, `UPDATE org_structure.meeting_message SET state = $2, provider_ref = $3, problem = $4, settled_at = $5 WHERE id = $1::uuid`, id, state, cut(ref, 200), problem, w.Now()); err != nil {
		return fmt.Errorf("meetings: keeping what became of a message: %w", err)
	}
	return nil
}

// Delivered keeps a provider's own delivery report. It is the only thing
// that makes a message delivered.
func Delivered(ctx context.Context, pool *pgxpool.Pool, ref string, delivered bool, problem string) error {
	state := "failed"
	if delivered {
		state = "delivered"
	}
	return write(ctx, pool, `UPDATE org_structure.meeting_message SET state = $2, problem = $3 WHERE provider_ref = $1 AND $1 <> '' AND state = 'accepted'`, ref, state, cut(problem, 300))
}
