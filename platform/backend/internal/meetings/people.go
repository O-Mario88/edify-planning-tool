package meetings

import (
	"encoding/json"
	"fmt"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/learnerstate"
)

// Rule is whom a meeting is for. It is kept with the meeting, because each
// country invites its own people by it and no name leaves a country.
type Rule struct {
	// Groups are whole groups of people (Groups below); a person in several
	// is invited once.
	Groups []string `json:"groups,omitempty"`
	// Places narrow a country to some of its places, any of them. A country
	// with none of these places is taken whole.
	SubRegions []string `json:"sub_regions,omitempty"`
	Districts  []string `json:"districts,omitempty"`
	Clusters   []string `json:"clusters,omitempty"`
	Schools    []string `json:"schools,omitempty"`
	// The rest narrow teachers and school leaders, all of them together.
	SchoolType string   `json:"school_type,omitempty"`
	Officers   []string `json:"officers,omitempty"`
	Leads      []string `json:"leads,omitempty"`
	Courses    []string `json:"courses,omitempty"`
	Cohorts    []string `json:"cohorts,omitempty"`
	Subject    string   `json:"subject,omitempty"`
	Grade      string   `json:"grade,omitempty"`
	Post       string   `json:"post,omitempty"`
	Ready      string   `json:"ready,omitempty"`
	// Missed is a meeting whose absent people this one is for.
	Missed string `json:"missed,omitempty"`
	// Also are people added later in countries that keep their own copy, by
	// those countries' codes.
	Also []Added `json:"also,omitempty"`
}

// Added is a group added to a meeting after it was planned.
type Added struct {
	Countries []string `json:"countries"`
	Rule      Rule     `json:"rule"`
}

// The groups that are not states of a teacher's learning.
const (
	groupTeachers    = "teachers"
	groupMentors     = "mentors"
	groupHeads       = "heads"
	groupProprietors = "proprietors"
	groupPartners    = "partners"
)

var staffGroups = map[string]string{"officers": "CCEO", "leads": "Program Lead", "directors": "CountryDirector", "coordinators": "ProjectCoordinator", "assessors": "ImpactAssessment", "edtech": "RegionalEducationTechnologyLead"}

// Groups are the audience form's choices.
func Groups() desk.Choices {
	out := desk.Choices{{groupTeachers, "Every teacher in the directory"}}
	for _, s := range learnerstate.Choices() {
		out = append(out, [2]string{"is_" + s[0], "Teachers: " + strings.ToLower(s[1][:1]) + s[1][1:]})
	}
	return append(out, desk.Choices{{groupMentors, "Teacher mentors"}, {groupHeads, "Head teachers"}, {groupProprietors, "School proprietors"}, {"officers", "CCEOs"}, {"leads", "Program Leads"}, {"directors", "Country Directors"},
		{"coordinators", "Project Coordinators"}, {"assessors", "Impact Assessment"}, {"edtech", "Education technology staff"}, {groupPartners, "Training partners"}}...)
}

// Empty is whether the rule names nobody.
func (r Rule) Empty() bool { return len(r.Groups) == 0 && r.Missed == "" }

// located is the SQL that a school (its row aliased s) or, for a teacher of
// no known school, the district is in the places chosen: $3 the countries
// that have any, $4 to $7 the places.
const located = `(%[1]s <> ALL($3::text[]) OR %[2]s.sub_region_id = ANY($4::text[]) OR %[3]s = ANY($5::text[]) OR s.cluster_id = ANY($6::text[]) OR s.id = ANY($7::text[]))`

// led is the SQL of the school's officer and that officer's lead.
const led = `($8::text[] = '{}' OR EXISTS (SELECT 1 FROM staff_profile o WHERE o.id = s.account_owner_id AND o.user_id = ANY($8::text[])))
 AND ($9::text[] = '{}' OR EXISTS (SELECT 1 FROM staff_supervisor_assignment sv JOIN staff_profile l ON l.id = sv.supervisor_id WHERE sv.supervisee_id = s.account_owner_id AND l.user_id = ANY($9::text[])))
 AND ($10 = '' OR s.school_type = $10)`

// fill invites everybody the rule names in these countries, once each, and
// leaves whoever is already there (or was taken off) as they are.
func (s *Service) fill(c *desk.Call, id string, r Rule, countries []string, late bool) error {
	for _, x := range r.Also {
		if slices.Contains(x.Countries, homecountry.Code) {
			if err := s.fill(c, id, x.Rule, countries, late); err != nil {
				return err
			}
		}
	}
	if r.Empty() {
		return nil
	}
	for _, g := range r.Groups {
		if !Groups().Has(g) {
			return desk.Refuse("Choose people from the list.")
		}
	}
	narrowed, err := desk.Column[string](c, `SELECT DISTINCT al.country_id::text FROM (
  SELECT d.region_id FROM district d WHERE d.id = ANY($2::text[]) OR d.sub_region_id = ANY($1::text[]) UNION SELECT cl.region_id FROM cluster cl WHERE cl.id = ANY($3::text[]) UNION SELECT sc.region_id FROM school sc WHERE sc.id = ANY($4::text[])) x
 JOIN region r ON r.id = x.region_id JOIN country_registry.country_alias al ON al.alias = r.country`, list(r.SubRegions), list(r.Districts), list(r.Clusters), list(r.Schools))
	if err != nil {
		return err
	}
	common := []any{id, countries, narrowed, list(r.SubRegions), list(r.Districts), list(r.Clusters), list(r.Schools), list(r.Officers), list(r.Leads), r.SchoolType}
	states, everyone, mentors := []string{}, false, false
	for _, g := range r.Groups {
		if k, is := strings.CutPrefix(g, "is_"); is {
			states = append(states, k)
		}
		everyone, mentors = everyone || g == groupTeachers, mentors || g == groupMentors
	}
	learning := `EXISTS (SELECT 1 FROM teacher_learning.application a JOIN teacher_learning.cohort h ON h.id = a.cohort_id JOIN teacher_learning.course k ON k.id = h.course_id
   WHERE a.teacher_id = t.id AND ($13::text[] = '{}' OR k.code = ANY($13::text[])) AND ($14::text[] = '{}' OR h.code = ANY($14::text[])) AND %s)`
	who := []string{}
	if everyone || mentors {
		one := "true"
		if !everyone {
			one = "t.post = 'mentor'"
		}
		if len(r.Courses)+len(r.Cohorts) > 0 {
			one += " AND " + fmt.Sprintf(learning, "a.status NOT IN ('declined', 'withdrawn')")
		}
		who = append(who, "("+one+")")
	}
	if len(states) > 0 {
		who = append(who, fmt.Sprintf(learning, learnerstate.Any(states)))
	}
	if r.Missed != "" {
		who = append(who, `EXISTS (SELECT 1 FROM org_structure.meeting_person mp WHERE mp.session_id::text = $15 AND mp.teacher_id = t.id AND mp.attendance = 'absent' AND mp.removed_at IS NULL)`)
	}
	if len(who) > 0 {
		args := append(slices.Clone(common), c.Person.UserID, c.Now, list(r.Courses), list(r.Cohorts), r.Missed, r.Subject, r.Grade, r.Post, late)
		if _, err := c.Exec(`INSERT INTO org_structure.meeting_person (session_id, country_id, kind, teacher_id, name, email, phone, school_id, school_name, district_id, added_by, added_at, added_late)
 SELECT $1::uuid, t.country_id, 'teacher', t.id, t.name, t.email, t.phone, s.id, COALESCE(s.name, p.name, ''), COALESCE(s.district_id, NULLIF(p.district_id, ''), t.district_id), $11, $12, $19
 FROM teacher_learning.teacher t LEFT JOIN teacher_learning.teacher_school w ON w.teacher_id = t.id AND w.ends_on IS NULL LEFT JOIN school s ON s.id = w.school_id LEFT JOIN teacher_learning.prospect p ON p.id = w.prospect_id
  LEFT JOIN district d ON d.id = COALESCE(s.district_id, NULLIF(p.district_id, ''), t.district_id)
 WHERE t.country_id::text = ANY($2::text[]) AND t.merged_into IS NULL AND (`+strings.Join(who, " OR ")+`)
  AND `+fmt.Sprintf(located, "t.country_id::text", "d", "d.id")+` AND `+led+`
  AND ($13::text[] IS NOT NULL AND $14::text[] IS NOT NULL AND $15::text IS NOT NULL)
  AND ($16 = '' OR $16 = ANY(t.subjects)) AND ($17 = '' OR $17 = ANY(t.grades)) AND ($18 = '' OR t.post = $18) AND `+learnerstate.ReadySQL(r.Ready)+`
 ON CONFLICT DO NOTHING`, args...); err != nil {
			return err
		}
	}
	for _, g := range r.Groups {
		if g != groupHeads && g != groupProprietors {
			continue
		}
		// A leader who is in the teachers' directory is invited by that
		// record; the rest by what the school's own record says.
		name, phone, key, post := `s.headteacher_name`, `COALESCE(NULLIF(s.school_phone, ''), s.primary_contact_phone, '')`, "head:", "head_teacher"
		if g == groupProprietors {
			name, phone, key, post = `s.director_name`, `COALESCE(NULLIF(s.primary_contact_phone, ''), s.school_phone, '')`, "director:", "proprietor"
		}
		if _, err := c.Exec(`WITH listed AS (INSERT INTO org_structure.meeting_person (session_id, country_id, kind, teacher_id, name, email, phone, school_id, school_name, district_id, added_by, added_at, added_late)
   SELECT $1::uuid, t.country_id, 'leader', t.id, t.name, t.email, t.phone, s.id, s.name, s.district_id, $11, $12, $13 FROM teacher_learning.teacher t JOIN teacher_learning.teacher_school w ON w.teacher_id = t.id AND w.ends_on IS NULL JOIN school s ON s.id = w.school_id LEFT JOIN district d ON d.id = s.district_id
   WHERE t.post = '`+post+`' AND t.country_id::text = ANY($2::text[]) AND t.merged_into IS NULL AND `+fmt.Sprintf(located, "t.country_id::text", "d", "d.id")+` AND `+led+` ON CONFLICT DO NOTHING)
 INSERT INTO org_structure.meeting_person (session_id, country_id, kind, guest_key, name, phone, school_id, school_name, district_id, added_by, added_at, added_late)
 SELECT $1::uuid, k.id, 'leader', '`+key+`' || s.id, left(`+name+`, 200), left(`+phone+`, 32), s.id, left(s.name, 300), COALESCE(s.district_id, ''), $11, $12, $13
 FROM school s JOIN country_registry.country k ON k.id::text = ANY($2::text[]) AND `+country.SchoolIn("s", "ARRAY[k.id::text]")+` LEFT JOIN district d ON d.id = s.district_id
 WHERE s.deleted_at IS NULL AND s.closed_at IS NULL AND COALESCE(s.operational_status, '') <> 'closed' AND COALESCE(`+name+`, '') <> '' AND `+fmt.Sprintf(located, "k.id::text", "d", "d.id")+` AND `+led+`
  AND NOT EXISTS (SELECT 1 FROM teacher_learning.teacher t JOIN teacher_learning.teacher_school w ON w.teacher_id = t.id AND w.ends_on IS NULL WHERE w.school_id = s.id AND t.post = '`+post+`')
 ON CONFLICT DO NOTHING`, append(slices.Clone(common), c.Person.UserID, c.Now, late)...); err != nil {
			return err
		}
	}
	roles := []string{}
	for _, g := range r.Groups {
		if role := staffGroups[g]; role != "" {
			roles = append(roles, role)
		}
	}
	if len(roles) > 0 {
		if _, err := c.Exec(`INSERT INTO org_structure.meeting_person (session_id, country_id, kind, user_id, name, email, added_by, added_at, added_late)
 SELECT $1::uuid, k.id, 'staff', u.id, left(u.name, 200), COALESCE(u.email, ''), $4::text, $5, $6 FROM "user" u
 JOIN LATERAL (SELECT c.id FROM country_registry.country c WHERE c.id::text = ANY($2::text[]) AND (u.active_role = 'RegionalEducationTechnologyLead' OR `+country.AccountIn("u.id", "c.id::text")+`) ORDER BY c.code LIMIT 1) k ON true
 WHERE u.is_active AND u.deleted_at IS NULL AND u.roles && $3::varchar[] AND u.id <> $4::text ON CONFLICT DO NOTHING`, id, countries, roles, c.Person.UserID, c.Now, late); err != nil {
			return err
		}
	}
	if slices.Contains(r.Groups, groupPartners) {
		if _, err := c.Exec(`INSERT INTO org_structure.meeting_person (session_id, country_id, kind, guest_key, name, email, phone, school_name, added_by, added_at, added_late)
 SELECT $1::uuid, k.id, 'partner', 'partner:' || p.id, left(COALESCE(NULLIF(p.contact_person, ''), p.name), 200), COALESCE(p.email, ''), left(COALESCE(p.phone, ''), 32), left(p.name, 300), $3, $4, $5 FROM partner p
 JOIN LATERAL (SELECT c.id FROM country_registry.country c WHERE c.id::text = ANY($2::text[]) AND `+country.PartnerIn("p", "ARRAY[c.id::text]")+` ORDER BY c.code LIMIT 1) k ON true
 WHERE p.deleted_at IS NULL AND p.active_status AND p.loan_lender_id IS NULL ON CONFLICT DO NOTHING`, id, countries, c.Person.UserID, c.Now, late); err != nil {
			return err
		}
	}
	return nil
}

func list(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// Guest is somebody Edify has no record of: an outside facilitator, an
// invited speaker.
type Guest struct{ Name, Email, Phone string }

var digits = regexp.MustCompile(`[^0-9+]`)

// Phone is a number with its country code, or false: one written as people
// write it at home gets the home country's code.
func Phone(raw, dial string) (string, bool) {
	n := digits.ReplaceAllString(strings.TrimSpace(raw), "")
	switch {
	case n == "":
		return "", false
	case strings.HasPrefix(n, "+"):
		n = n[1:]
	case strings.HasPrefix(n, "00"):
		n = n[2:]
	case strings.HasPrefix(n, "0"):
		n = dial + strings.TrimLeft(n, "0")
	case !strings.HasPrefix(n, dial) || len(n) <= 9:
		n = dial + n
	}
	if strings.Contains(n, "+") || len(n) < 10 || len(n) > 15 {
		return "", false
	}
	return "+" + n, true
}

// ReadGuests reads one guest a line: a name, then an email address or a
// phone number, with a comma between.
func ReadGuests(text string) ([]Guest, error) {
	out := []Guest{}
	for line := range strings.SplitSeq(text, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		name, reach, _ := strings.Cut(line, ",")
		g := Guest{Name: cut(strings.TrimSpace(name), 200)}
		if reach = strings.TrimSpace(reach); strings.Contains(reach, "@") {
			a, err := mail.ParseAddress(reach)
			if err != nil {
				return nil, desk.Refuse("“%s” is not an email address.", reach)
			}
			g.Email = strings.ToLower(a.Address)
		} else if n, ok := Phone(reach, homecountry.Current().DialCode); ok {
			g.Phone = n
		}
		if g.Name == "" || g.Email == "" && g.Phone == "" {
			return nil, desk.Refuse("“%s” needs a name, a comma, and an email address or a phone number.", line)
		}
		out = append(out, g)
	}
	return out, nil
}

// AddGuests invites people Edify has no record of.
func (s *Service) AddGuests(c *desk.Call, id, inCountry, kind string, guests []Guest, late bool) error {
	for _, g := range guests {
		if _, err := c.Exec(`INSERT INTO org_structure.meeting_person (session_id, country_id, kind, guest_key, name, email, phone, added_by, added_at, added_late) VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10)
 ON CONFLICT (session_id, guest_key) WHERE guest_key IS NOT NULL DO UPDATE SET removed_at = NULL`, id, inCountry, kind, firstOf(g.Email, g.Phone), g.Name, g.Email, g.Phone, c.Person.UserID, c.Now, late); err != nil {
			return err
		}
	}
	return nil
}

// AddTeachers invites teachers by their records.
func (s *Service) AddTeachers(c *desk.Call, id string, countries, teachers []string, late bool) (int64, error) {
	return c.Exec(`INSERT INTO org_structure.meeting_person (session_id, country_id, kind, teacher_id, name, email, phone, school_id, school_name, district_id, added_by, added_at, added_late)
 SELECT $1::uuid, t.country_id, 'teacher', t.id, t.name, t.email, t.phone, s.id, COALESCE(s.name, p.name, ''), COALESCE(s.district_id, NULLIF(p.district_id, ''), t.district_id), $4, $5, $6
 FROM teacher_learning.teacher t LEFT JOIN teacher_learning.teacher_school w ON w.teacher_id = t.id AND w.ends_on IS NULL LEFT JOIN school s ON s.id = w.school_id LEFT JOIN teacher_learning.prospect p ON p.id = w.prospect_id
 WHERE t.id::text = ANY($3) AND t.country_id::text = ANY($2) AND t.merged_into IS NULL ON CONFLICT (session_id, teacher_id) WHERE teacher_id IS NOT NULL DO UPDATE SET removed_at = NULL, added_late = meeting_person.added_late OR EXCLUDED.added_late`, id, countries, teachers, c.Person.UserID, c.Now, late)
}

// Refill invites whoever the meeting's rule names now, for people who joined
// a cohort after it was planned.
func (s *Service) Refill(c *desk.Call, id string) error {
	var raw []byte
	var countries []string
	if found, err := c.One(`SELECT s.audience, ARRAY(SELECT k.country_id::text FROM org_structure.online_session_country k WHERE k.session_id = s.id AND k.delivery = 'here') FROM org_structure.online_session s WHERE s.id = $1::uuid AND s.status = 'planned' AND s.starts_at > $2`, []any{id, c.Now}, &raw, &countries); err != nil || !found {
		return err
	}
	var r Rule
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("meetings: reading whom a meeting is for: %w", err)
	}
	return s.fill(c, id, r, countries, false)
}

// Welcome invites whoever has just been approved on some cohorts to those
// cohorts' coming meetings; one already sent goes to them at once.
func (s *Service) Welcome(c *desk.Call, cohorts []string) error {
	list, err := read(c, c.Q, `s.cohort_code = ANY($1) AND s.status = 'planned' AND s.starts_at > $2 ORDER BY s.starts_at, s.id FOR UPDATE OF s`, cohorts, c.Now)
	if err != nil {
		return err
	}
	for _, m := range list {
		if err := s.Refill(c, m.ID); err != nil {
			return err
		}
		if m.Sent != nil {
			if _, err := s.invite(c, m, "invite"); err != nil {
				return err
			}
		}
	}
	return nil
}

// ends is when a meeting's last day is over.
func ends(starts time.Time, minutes int, last *time.Time, zone string) time.Time {
	end := starts.Add(time.Duration(minutes) * time.Minute)
	if last != nil {
		if days := int(last.Sub(dayOf(starts, zone)).Hours() / 24); days > 0 {
			end = end.AddDate(0, 0, days)
		}
	}
	return end
}
