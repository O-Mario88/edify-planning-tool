package teacherlearning

import (
	"crypto/rand"
	"fmt"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/meetings"
)

func escape(s string) string { return url.QueryEscape(s) }

// code is a random code that people can read out: no letter or figure looks
// like another.
func code(n int) string {
	const letters = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"
	raw := make([]byte, n)
	_, _ = rand.Read(raw)
	for i, b := range raw {
		raw[i] = letters[int(b)%len(letters)]
	}
	return string(raw)
}

// The choices of the registration form.
var (
	Posts          = desk.Choices{{"teacher", "Teacher"}, {"head_teacher", "Head teacher"}, {"deputy", "Deputy head teacher"}, {"mentor", "Teacher mentor"}, {"proprietor", "School proprietor"}, {"other", "Other school staff"}}
	Grades         = desk.Choices{{"nursery", "Nursery and pre-primary"}, {"lower", "Lower primary"}, {"upper", "Upper primary"}, {"lower_secondary", "Lower secondary"}, {"upper_secondary", "Upper secondary"}}
	Qualifications = desk.Choices{{"none", "No teaching certificate yet"}, {"certificate", "Certificate"}, {"diploma", "Diploma"}, {"degree", "Degree"}, {"postgraduate", "Postgraduate"}}
	Internets      = desk.Choices{{"good", "Good most days"}, {"some", "Sometimes"}, {"none", "None"}}
	Levels         = desk.Choices{{"nursery", "Nursery"}, {"primary", "Primary"}, {"nursery_primary", "Nursery and primary"}, {"secondary", "Secondary"}, {"mixed", "Primary and secondary"}}
)

// dials are the telephone codes of the countries Edify works in or near.
var dials = map[string]string{"UG": "256", "KE": "254", "RW": "250", "TZ": "255", "BI": "257", "SS": "211", "ET": "251", "SO": "252", "CD": "243", "DJ": "253", "ER": "291", "MW": "265", "ZM": "260", "GH": "233", "NG": "234", "LR": "231", "SL": "232"}

func dialOf(countryCode string) string {
	if d := dials[countryCode]; d != "" && countryCode != homecountry.Code {
		return d
	}
	return strings.TrimPrefix(homecountry.DialCode, "+")
}

// Unlisted is a school that is not in Edify, as a teacher named it.
type Unlisted struct {
	Name, Area, Level, ContactName, ContactPhone string
	// Listed is set where the directory has the name more than once, so that
	// somebody has to say which school it is.
	Listed bool
}

// Entry is one teacher's registration on one cohort.
type Entry struct {
	Cohort, Country      string
	Key, Link, Source    string
	Name, Email          string
	Phone, Whatsapp      string
	District, Post       string
	Subjects, Grades     []string
	Qualification        string
	Experience           *int
	Language             string
	Smartphone, Computer bool
	Internet             string
	Before, HasAccount   bool
	Needs                string
	Consent, MayWrite    bool
	School               string
	Unlisted             *Unlisted
}

// Registered is what became of it.
type Registered struct {
	Application, Reference, Teacher, Status string
	// Repeat is a teacher who was on the cohort already.
	Repeat bool
}

// clean puts an entry in the shape the records keep, or refuses it.
func (e *Entry) clean(countryCode string) error {
	e.Name = cut(strings.Join(strings.Fields(e.Name), " "), 200)
	if len([]rune(e.Name)) < 3 {
		return desk.Refuse("Give the teacher's full name.")
	}
	if e.Email = strings.ToLower(strings.TrimSpace(e.Email)); e.Email != "" {
		if a, err := mail.ParseAddress(e.Email); err != nil || a.Address != e.Email || len(e.Email) > 254 {
			return desk.Refuse("“%s” is not an email address.", cut(e.Email, 80))
		}
	}
	for _, n := range []*string{&e.Phone, &e.Whatsapp} {
		if strings.TrimSpace(*n) == "" {
			*n = ""
			continue
		}
		clean, ok := meetings.Phone(*n, dialOf(countryCode))
		if !ok {
			return desk.Refuse("“%s” is not a telephone number.", cut(*n, 40))
		}
		*n = clean
	}
	if e.Email == "" && e.Phone == "" {
		return desk.Refuse("Give an email address or a telephone number.")
	}
	if !Posts.Has(e.Post) {
		e.Post = "teacher"
	}
	// Never nil: a teacher who names no class has an empty list.
	e.Grades = slices.DeleteFunc(append([]string{}, e.Grades...), func(g string) bool { return !Grades.Has(g) })
	subjects := []string{}
	for _, x := range e.Subjects {
		if x = cut(strings.Join(strings.Fields(x), " "), 60); x != "" && len(subjects) < 12 && !slices.Contains(subjects, x) {
			subjects = append(subjects, x)
		}
	}
	e.Subjects = subjects
	if !Qualifications.Has(e.Qualification) {
		e.Qualification = ""
	}
	if !Internets.Has(e.Internet) {
		e.Internet = ""
	}
	if e.Experience != nil && (*e.Experience < 0 || *e.Experience > 70) {
		e.Experience = nil
	}
	e.Language, e.Needs = cut(strings.TrimSpace(e.Language), 40), cut(strings.TrimSpace(e.Needs), 1000)
	return nil
}

// lock takes the cohort's row, which every registration and approval of the
// cohort takes: they are counted one after another, never at once.
func (s *Service) lock(c *desk.Call, id string) (cohort, error) {
	if _, err := c.Exec(`SELECT 1 FROM teacher_learning.cohort WHERE id::text = $1 FOR UPDATE`, id); err != nil {
		return cohort{}, err
	}
	list, err := desk.Rows[cohort](c, cohortSQL+`h.id::text = $1`, id)
	if err != nil {
		return cohort{}, err
	}
	if len(list) == 0 {
		return cohort{}, desk.Refuse("This cohort is not here any more.")
	}
	return list[0], nil
}

// room is whether a cohort has a place left for a country, counted under its
// lock.
func room(c *desk.Call, h cohort, countryID string) (bool, error) {
	var given, here, seats, kept, shared int
	if _, err := c.One(`WITH n AS (SELECT a.country_id, count(*)::int AS n FROM teacher_learning.application a WHERE a.cohort_id = $1::uuid AND a.status = 'approved' GROUP BY 1)
 SELECT COALESCE(sum(n.n), 0)::int, COALESCE(sum(n.n) FILTER (WHERE x.country_id::text = $2), 0)::int, COALESCE(max(x.seats) FILTER (WHERE x.country_id::text = $2), 0)::int, COALESCE(sum(x.seats), 0)::int, COALESCE(sum(n.n) FILTER (WHERE x.seats = 0), 0)::int
 FROM teacher_learning.cohort_country x LEFT JOIN n ON n.country_id = x.country_id WHERE x.cohort_id = $1::uuid AND NOT x.dropped`, []any{h.ID, countryID}, &given, &here, &seats, &kept, &shared); err != nil {
		return false, err
	}
	switch {
	case seats > 0:
		return here < seats, nil
	case h.Capacity == 0:
		return true, nil
	}
	return given < h.Capacity && shared < h.Capacity-kept, nil
}

// fits is whether a teacher's school may send one more to a cohort. live
// counts who registered, and otherwise only those approved.
func fits(c *desk.Call, h cohort, teacher string, live bool) (bool, error) {
	if h.PerSchool == 0 {
		return true, nil
	}
	state := "a.status = 'approved'"
	if live {
		state = "a.status NOT IN ('declined', 'withdrawn')"
	}
	n := 0
	_, err := c.One(`SELECT count(*)::int FROM teacher_learning.teacher_school mine JOIN teacher_learning.teacher_school w ON w.ends_on IS NULL AND (w.school_id = mine.school_id OR w.school_id IS NULL AND mine.school_id IS NULL AND w.prospect_id = mine.prospect_id)
 JOIN teacher_learning.application a ON a.teacher_id = w.teacher_id AND a.cohort_id = $2::uuid AND `+state+` WHERE mine.teacher_id = $1::uuid AND mine.ends_on IS NULL AND w.teacher_id <> mine.teacher_id`, []any{teacher, h.ID}, &n)
	return n < h.PerSchool, err
}

// Register keeps one teacher's registration. The same form sent twice, and
// the same teacher registering twice, are one registration.
func (s *Service) Register(c *desk.Call, e Entry) (Registered, error) {
	var out Registered
	if e.Key != "" {
		if found, err := c.One(`SELECT id::text, reference, teacher_id::text, status FROM teacher_learning.application WHERE form_key = $1`, []any{e.Key}, &out.Application, &out.Reference, &out.Teacher, &out.Status); err != nil || found {
			return out, err
		}
	}
	h, err := s.lock(c, e.Cohort)
	if err != nil {
		return out, err
	}
	// Whoever waited for the lock may have been the same form.
	if e.Key != "" {
		if found, err := c.One(`SELECT id::text, reference, teacher_id::text, status FROM teacher_learning.application WHERE form_key = $1`, []any{e.Key}, &out.Application, &out.Reference, &out.Teacher, &out.Status); err != nil || found {
			return out, err
		}
	}
	if !slices.Contains(h.Countries, e.Country) {
		return out, desk.Refuse("This cohort is not for that country.")
	}
	public := e.Source == "public"
	if h.Status == "archived" || public && (h.Status != "open" || c.Today().Before(h.Opens) || c.Today().After(h.Closes)) {
		return out, desk.Refuse("Registration for this cohort is closed.")
	}
	var at string
	if _, err := c.One(`SELECT code FROM country_registry.country WHERE id::text = $1`, []any{e.Country}, &at); err != nil {
		return out, err
	}
	if err := e.clean(at); err != nil {
		return out, err
	}
	if e.Unlisted != nil && !e.Unlisted.Listed && e.School == "" && !h.Unlisted {
		return out, desk.Refuse("This cohort is only for teachers of schools that work with Edify. Look for your school in the list.")
	}
	id, stated, err := s.keepTeacher(c, e, at)
	if err != nil {
		return out, err
	}
	out.Teacher = id
	if found, err := c.One(`SELECT id::text, reference, status FROM teacher_learning.application WHERE cohort_id = $1::uuid AND teacher_id = $2::uuid`, []any{h.ID, id}, &out.Application, &out.Reference, &out.Status); err != nil {
		return out, err
	} else if found {
		out.Repeat = true
		return out, nil
	}
	free, err := room(c, h, e.Country)
	if err != nil {
		return out, err
	}
	more, err := fits(c, h, id, true)
	if err != nil {
		return out, err
	}
	out.Status = "received"
	if !free || !more {
		if !h.Waitlist {
			if !free {
				return out, desk.Refuse("This cohort is full.")
			}
			return out, desk.Refuse("This cohort takes at most %d teachers from one school, and yours has them already.", h.PerSchool)
		}
		out.Status = "waitlisted"
	}
	var link *string
	if e.Link != "" {
		link = &e.Link
	}
	var key *string
	if e.Key != "" {
		key = &e.Key
	}
	out.Reference = at + "-" + code(8)
	if _, err := c.One(`INSERT INTO teacher_learning.application (reference, cohort_id, country_id, teacher_id, link_id, form_key, status, created_at, updated_at) VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6, $7, $8, $8) RETURNING id::text`, []any{out.Reference, h.ID, e.Country, id, link, key, out.Status, c.Now}, &out.Application); err != nil {
		return out, err
	}
	if err := event(c, out.Application, out.Status, ""); err != nil {
		return out, err
	}
	if stated != "" {
		if err := event(c, out.Application, "said", stated); err != nil {
			return out, err
		}
	}
	words := "We have received your registration for " + h.Course + ", " + h.Name + ". Your reference is " + out.Reference + ". We will write again when it is decided."
	if out.Status == "waitlisted" {
		words = "You are on the waiting list for " + h.Course + ", " + h.Name + ". Your reference is " + out.Reference + ". We will write if a place becomes free."
	}
	return out, s.write(c, id, "received:"+out.Application, "Your registration for "+h.Course, words)
}

// event keeps one step of an application, with whoever took it.
func event(c *desk.Call, application, what, note string) error {
	var by *string
	if c.Person.UserID != "" {
		by = &c.Person.UserID
	}
	_, err := c.Exec(`INSERT INTO teacher_learning.application_event (application_id, what, note, by_user_id, at) VALUES ($1::uuid, $2, $3, $4, $5)`, application, what, note, by, c.Now)
	return err
}

// keepTeacher finds or makes the teacher of an entry: one record for a
// person in a country, found by their email or, without one, their phone,
// never by a name alone. A form anybody can send only fills in what the
// record does not say. stated is what the form
// says that differs, for somebody to look at.
func (s *Service) keepTeacher(c *desk.Call, e Entry, at string) (id, stated string, err error) {
	type match struct{ ID, Name, Email string }
	find := func() (match, string, error) {
		list, err := desk.Rows[match](c, `SELECT id::text, name, email FROM teacher_learning.teacher WHERE country_id::text = $1 AND merged_into IS NULL AND ($2 <> '' AND email = $2 OR $3 <> '' AND phone = $3) ORDER BY (email = $2 AND $2 <> '') DESC, created_at, id`, e.Country, e.Email, e.Phone)
		if err != nil || len(list) == 0 {
			return match{}, "", err
		}
		if e.Email != "" && list[0].Email == e.Email {
			return list[0], "", nil
		}
		for _, x := range list {
			// The same phone and the same name, and no email that says
			// otherwise.
			if sameName(x.Name, e.Name) && (x.Email == "" || e.Email == "") {
				return x, "", nil
			}
		}
		return match{}, list[0].ID, nil
	}
	who, like, err := find()
	if err != nil {
		return "", "", err
	}
	made := who.ID == ""
	if made {
		var consent *time.Time
		if e.Consent {
			consent = &c.Now
		}
		var by, near *string
		if c.Person.UserID != "" {
			by = &c.Person.UserID
		}
		if like != "" {
			near = &like
		}
		account := ""
		if e.HasAccount {
			account = "stated"
		}
		found, err := c.One(`INSERT INTO teacher_learning.teacher (number, country_id, name, email, phone, whatsapp, district_id, post, subjects, grades, qualification, experience, language, smartphone, computer, internet, online_before, needs, consent_at, may_write, account, same_as, source, created_by, created_at, updated_at)
 VALUES ('new-' || substr(md5(random()::text), 1, 14), $1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21::uuid, $22, $23, $24, $24) ON CONFLICT DO NOTHING RETURNING id::text`,
			[]any{e.Country, e.Name, e.Email, e.Phone, e.Whatsapp, e.District, e.Post, e.Subjects, e.Grades, e.Qualification, e.Experience, e.Language, e.Smartphone, e.Computer, e.Internet, e.Before, e.Needs, consent, e.MayWrite, account, near, first(e.Source, "manual"), by, c.Now}, &who.ID)
		if err != nil {
			return "", "", err
		}
		if !found {
			// Somebody made the record a moment ago, or two people share a
			// phone and neither gives an email.
			if who, _, err = find(); err != nil {
				return "", "", err
			}
			if who.ID == "" {
				return "", "", desk.Refuse("Another teacher is registered with this telephone number. Give an email address too, so that we can tell you apart.")
			}
		} else if _, err := c.Exec(`UPDATE teacher_learning.teacher SET number = $2 || '-T' || lpad(serial::text, 6, '0') WHERE id::text = $1`, who.ID, at); err != nil {
			return "", "", err
		}
	} else if e.Source == "public" && (e.Email != "" && who.Email != e.Email || e.Whatsapp != "") {
		// Anybody can send the form, so it never adds an address that
		// messages to this teacher would go to: somebody looks first.
		stated = strings.TrimSpace(strings.Join([]string{e.Email, e.Whatsapp}, " "))
		if who.Email == e.Email || e.Email == "" {
			stated = ""
		}
		e.Email, e.Whatsapp = "", ""
	}
	if made {
		// It says everything already.
	} else if _, err := c.Exec(`UPDATE teacher_learning.teacher SET email = CASE WHEN email = '' THEN $2 ELSE email END, phone = CASE WHEN phone = '' THEN $3 ELSE phone END, whatsapp = CASE WHEN whatsapp = '' THEN $4 ELSE whatsapp END, district_id = CASE WHEN district_id = '' THEN $5 ELSE district_id END,
  subjects = CASE WHEN subjects = '{}' THEN $6 ELSE subjects END, grades = CASE WHEN grades = '{}' THEN $7 ELSE grades END, qualification = CASE WHEN qualification = '' THEN $8 ELSE qualification END, experience = COALESCE(experience, $9), language = CASE WHEN language = '' THEN $10 ELSE language END,
  internet = CASE WHEN internet = '' THEN $11 ELSE internet END, smartphone = smartphone OR $12, computer = computer OR $13, online_before = online_before OR $14, may_write = may_write OR $15, consent_at = COALESCE(consent_at, CASE WHEN $16 THEN $17::timestamptz END),
  account = CASE WHEN account = '' AND $18 THEN 'stated' ELSE account END, updated_at = $17 WHERE id::text = $1`, who.ID, e.Email, e.Phone, e.Whatsapp, e.District, e.Subjects, e.Grades, e.Qualification, e.Experience, e.Language, e.Internet, e.Smartphone, e.Computer, e.Before, e.MayWrite, e.Consent, c.Now, e.HasAccount); err != nil {
		return "", "", err
	}
	school, prospect, name, err := s.schoolOf(c, e)
	if err != nil {
		return "", "", err
	}
	if stated != "" {
		stated = "Gives another address: " + stated + ". "
	}
	if school == nil && prospect == nil {
		return who.ID, stated, nil
	}
	var nowSchool, nowProspect *string
	placed, err := c.One(`SELECT school_id, prospect_id::text FROM teacher_learning.teacher_school WHERE teacher_id::text = $1 AND ends_on IS NULL`, []any{who.ID}, &nowSchool, &nowProspect)
	if err != nil {
		return "", "", err
	}
	if placed {
		if same(nowSchool, school) || school == nil && same(nowProspect, prospect) {
			return who.ID, stated, nil
		}
		return who.ID, stated + "Says they now teach at " + name + ".", nil
	}
	return who.ID, stated, place1(c, who.ID, school, prospect)
}

func same(a, b *string) bool { return a != nil && b != nil && *a == *b }

func place1(c *desk.Call, teacher string, school, prospect *string) error {
	var by *string
	if c.Person.UserID != "" {
		by = &c.Person.UserID
	}
	_, err := c.Exec(`INSERT INTO teacher_learning.teacher_school (teacher_id, school_id, prospect_id, starts_on, by_user_id) VALUES ($1::uuid, $2, $3::uuid, $4, $5)`, teacher, school, prospect, c.Today(), by)
	return err
}

func sameName(a, b string) bool {
	words := func(s string) []string {
		out := strings.Fields(strings.ToLower(s))
		slices.Sort(out)
		return out
	}
	return slices.Equal(words(a), words(b))
}

// schoolOf is the official school of an entry, or its prospective one.
func (s *Service) schoolOf(c *desk.Call, e Entry) (school, prospect *string, name string, err error) {
	if e.School != "" {
		found, err := c.One(`SELECT s.name FROM school s WHERE s.id = $1 AND s.deleted_at IS NULL AND s.closed_at IS NULL AND `+country.SchoolIn("s", "ARRAY[$2::text]"), []any{e.School, e.Country}, &name)
		if err != nil {
			return nil, nil, "", err
		}
		if !found {
			return nil, nil, "", desk.Refuse("Choose the school from the list again.")
		}
		return &e.School, nil, name, nil
	}
	if e.Unlisted == nil {
		return nil, nil, "", nil
	}
	u := *e.Unlisted
	u.Name = cut(strings.Join(strings.Fields(u.Name), " "), 300)
	norm := loans.NormalizeSchoolName(u.Name)
	if len(norm) < 3 {
		return nil, nil, "", desk.Refuse("Give the school's full name.")
	}
	if e.District == "" {
		return nil, nil, "", desk.Refuse("Choose the school's district.")
	}
	if u.ContactPhone != "" {
		u.ContactPhone = cut(u.ContactPhone, 32)
	}
	if !Levels.Has(u.Level) {
		u.Level = ""
	}
	// A school of the same name in the same district may be the very one:
	// it is looked at before it counts as new.
	type held struct{ ID, Name string }
	list, err := desk.Rows[held](c, `SELECT id, name FROM school WHERE deleted_at IS NULL AND district_id = $1`, e.District)
	if err != nil {
		return nil, nil, "", err
	}
	status, note := "identified", ""
	for _, x := range list {
		if loans.NormalizeSchoolName(x.Name) == norm {
			status, note = "review", "The directory has “"+x.Name+"” in the same district."
		}
	}
	var id string
	var official *string
	var made bool
	if _, err := c.One(`INSERT INTO teacher_learning.prospect (country_id, name, match_name, district_id, area, level, contact_name, contact_phone, status, created_at, updated_at) VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $10)
 ON CONFLICT (country_id, district_id, match_name) DO UPDATE SET area = CASE WHEN prospect.area = '' THEN EXCLUDED.area ELSE prospect.area END, contact_name = CASE WHEN prospect.contact_name = '' THEN EXCLUDED.contact_name ELSE prospect.contact_name END, contact_phone = CASE WHEN prospect.contact_phone = '' THEN EXCLUDED.contact_phone ELSE prospect.contact_phone END, updated_at = EXCLUDED.updated_at
 RETURNING id::text, school_id, xmax = 0`, []any{e.Country, u.Name, norm, e.District, cut(u.Area, 200), u.Level, cut(u.ContactName, 200), u.ContactPhone, status, c.Now}, &id, &official, &made); err != nil {
		return nil, nil, "", err
	}
	if made {
		if err := prospectEvent(c, id, status, first(note, "Named by a teacher who registered.")); err != nil {
			return nil, nil, "", err
		}
	}
	return official, &id, u.Name, nil
}

func prospectEvent(c *desk.Call, id, status, note string) error {
	var by *string
	if c.Person.UserID != "" {
		by = &c.Person.UserID
	}
	_, err := c.Exec(`INSERT INTO teacher_learning.prospect_event (prospect_id, status, note, by_user_id, at) VALUES ($1::uuid, $2, $3, $4, $5)`, id, status, note, by, c.Now)
	return err
}

// write queues a message to a teacher who agreed to be written to: an email,
// or an SMS when they have none and one can be sent. Once for each occasion.
func (s *Service) write(c *desk.Call, teacher, occasion, subject, body string) error {
	_, err := c.Exec(`INSERT INTO teacher_learning.message (teacher_id, occasion, channel, subject, body, due_at, created_at)
 SELECT t.id, $2, CASE WHEN t.email <> '' THEN 'email' ELSE 'sms' END, $3, $4, $5, $5 FROM teacher_learning.teacher t WHERE t.id::text = $1 AND t.may_write AND (t.email <> '' OR t.phone <> '' AND $6) ON CONFLICT DO NOTHING`, teacher, cut(occasion, 64), cut(subject, 200), body, c.Now, s.SMS)
	return err
}

// applied is an application as a decision reads it.
type applied struct{ ID, Cohort, Country, Teacher, Name, Status, Onboarding, Account string }

// picked are the applications somebody may decide, their cohorts locked in
// one order so that two people deciding never wait for each other.
func (s *Service) picked(c *desk.Call, list []string) ([]applied, map[string]cohort, error) {
	_, m, err := s.runner(c)
	if err != nil {
		return nil, nil, err
	}
	if len(list) == 0 {
		return nil, nil, desk.Refuse("Tick at least one.")
	}
	in, err := desk.Column[string](c, `SELECT DISTINCT cohort_id::text FROM teacher_learning.application WHERE id::text = ANY($1) AND country_id::text = ANY($2) ORDER BY 1`, list, ids(m))
	if err != nil {
		return nil, nil, err
	}
	of := map[string]cohort{}
	for _, id := range in {
		if of[id], err = s.lock(c, id); err != nil {
			return nil, nil, err
		}
	}
	out, err := desk.Rows[applied](c, `SELECT a.id::text, a.cohort_id::text, a.country_id::text, a.teacher_id::text, t.name, a.status, a.onboarding, t.account FROM teacher_learning.application a JOIN teacher_learning.teacher t ON t.id = a.teacher_id WHERE a.id::text = ANY($1) AND a.country_id::text = ANY($2) ORDER BY a.created_at, a.id FOR UPDATE OF a`, list, ids(m))
	if err != nil {
		return nil, nil, err
	}
	if len(out) == 0 {
		return nil, nil, desk.Refuse("These registrations are not here any more.")
	}
	return out, of, nil
}

// decided is how many of each a decision made.
type decided struct{ Approved, Waiting, Left int }

func (d decided) words() string {
	parts := []string{}
	add := func(n int, words string) {
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, words))
		}
	}
	add(d.Approved, "approved and waiting for TalentLMS onboarding")
	add(d.Waiting, "put on the waiting list, because there is no place left")
	add(d.Left, "left as they were")
	return strings.Join(parts, ", ") + "."
}

// Approve gives places in the order people registered. When there is none
// left, the rest wait.
func (s *Service) Approve(c *desk.Call, list []string) (decided, error) {
	var out decided
	who, of, err := s.picked(c, list)
	if err != nil {
		return out, err
	}
	cohorts := map[string]bool{}
	for _, a := range who {
		if !slices.Contains([]string{"received", "review", "correction", "waitlisted"}, a.Status) {
			out.Left++
			continue
		}
		h := of[a.Cohort]
		free, err := room(c, h, a.Country)
		if err != nil {
			return out, err
		}
		more, err := fits(c, h, a.Teacher, false)
		if err != nil {
			return out, err
		}
		if !free || !more {
			if a.Status != "waitlisted" {
				if err := s.settle(c, a.ID, "waitlisted", "", ""); err != nil {
					return out, err
				}
			}
			out.Waiting++
			continue
		}
		// An account somebody confirmed is used for every course.
		next := "awaiting"
		if slices.Contains([]string{"created", "existing", "active"}, a.Account) {
			next = "existing"
		}
		if err := s.settle(c, a.ID, "approved", next, ""); err != nil {
			return out, err
		}
		if err := s.write(c, a.Teacher, "approved:"+a.ID, "You have a place on "+h.Course, "Good news: you have a place on "+h.Course+", "+h.Name+". Learning begins on "+h.Starts.Format("2 January 2006")+". You will get a TalentLMS invitation; use the email address or telephone number you registered with."); err != nil {
			return out, err
		}
		cohorts[h.Code] = true
		out.Approved++
	}
	if s.Meetings != nil && len(cohorts) > 0 {
		codes := []string{}
		for k := range cohorts {
			codes = append(codes, k)
		}
		slices.Sort(codes)
		if err := s.Meetings.Welcome(c, codes); err != nil {
			return out, err
		}
	}
	return out, c.Audit("teacher_learning.registrations_approved", "TeacherApplication", who[0].ID, map[string]any{"approved": out.Approved, "waitlisted": out.Waiting, "left": out.Left})
}

func (s *Service) settle(c *desk.Call, id, status, onboarding, note string) error {
	if _, err := c.Exec(`UPDATE teacher_learning.application SET status = $2, onboarding = $3, note = $4, decided_by = $5, decided_at = $6, updated_at = $6 WHERE id::text = $1`, id, status, onboarding, note, c.Person.UserID, c.Now); err != nil {
		return err
	}
	return event(c, id, status, note)
}

// decisions are what else can be decided of a registration, and from which
// states.
var decisions = map[string]struct {
	Label, Verb string
	From        []string
	Reason      bool
}{
	"review":     {"Take under review", "taken under review", []string{"received", "correction", "waitlisted"}, false},
	"correction": {"Ask for a correction", "asked for a correction", []string{"received", "review", "waitlisted"}, true},
	"waitlisted": {"Put on the waiting list", "put on the waiting list", []string{"received", "review", "correction"}, false},
	"declined":   {"Decline", "declined", []string{"received", "review", "correction", "waitlisted"}, true},
	"withdrawn":  {"Withdraw from the cohort", "withdrawn", []string{"received", "review", "correction", "waitlisted", "approved"}, true},
	"received":   {"Take up again", "taken up again", []string{"declined", "withdrawn"}, true},
}

// Decide makes one of them for each registration it is open to.
func (s *Service) Decide(c *desk.Call, list []string, to, note string) (int, int, error) {
	d, known := decisions[to]
	if !known {
		return 0, 0, desk.Refuse("Choose what to do.")
	}
	if d.Reason && note == "" {
		return 0, 0, desk.Refuse("Say why, so that it can be answered.")
	}
	who, of, err := s.picked(c, list)
	if err != nil {
		return 0, 0, err
	}
	n, left := 0, 0
	for _, a := range who {
		if !slices.Contains(d.From, a.Status) {
			left++
			continue
		}
		onboarding := ""
		if to == "withdrawn" {
			onboarding = a.Onboarding
		}
		if err := s.settle(c, a.ID, to, onboarding, note); err != nil {
			return n, left, err
		}
		h := of[a.Cohort]
		switch to {
		case "correction":
			err = s.write(c, a.Teacher, "correction:"+a.ID+":"+fmt.Sprint(c.Now.Unix()), "Your registration for "+h.Course+" needs a correction", "Something in your registration for "+h.Course+", "+h.Name+", needs putting right: "+note+" Please answer whoever sent you the registration link.")
		case "declined":
			err = s.write(c, a.Teacher, "declined:"+a.ID+":"+fmt.Sprint(c.Now.Unix()), "Your registration for "+h.Course, "Thank you for registering for "+h.Course+", "+h.Name+". We could not give you a place this time: "+note)
		}
		if err != nil {
			return n, left, err
		}
		n++
	}
	return n, left, c.Audit("teacher_learning.registrations_"+to, "TeacherApplication", who[0].ID, map[string]any{"decided": n, "left": left, "note": note})
}
