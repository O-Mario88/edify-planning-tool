package teacherlearning

import (
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/learnerstate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// morning is the hour from which the day's summaries go out.
const morning = 8

// A country takes part too little when, a fortnight after a cohort opened
// there, fewer than one in fewSchools of its open schools has a teacher
// registered this year.
const fewSchools = 10

// again is how many days pass before something still late is told again.
const again = 7

// round tells people, once a day and each in one summary, what the records
// show and nobody has done: never one notice a teacher.
func (s *Sender) round(c *desk.Call) error {
	now := c.Now.In(homecountry.Zone())
	if now.Hour() < morning {
		return nil
	}
	first, err := c.Exec(`INSERT INTO teacher_learning.told (about, subject, at) VALUES ('round', $1, $2) ON CONFLICT DO NOTHING`, now.Format(time.DateOnly), c.Now)
	if err != nil || first == 0 {
		return err
	}
	for _, tell := range []func(*desk.Call) error{lateLooks, newSchools, fewTaking} {
		if err := tell(c); err != nil {
			return err
		}
	}
	return nil
}

// lateLooks tells each officer of the classrooms they were asked to look at
// and have not, and the person they report to.
func lateLooks(c *desk.Call) error {
	list, err := desk.Rows[struct {
		Officer, Name, Lead string
		N                   int
	}](c, `WITH late AS (UPDATE teacher_learning.observation o SET told_on = $1::date WHERE o.state = 'wanted' AND o.officer_id IS NOT NULL AND o.due_on < $1::date AND (o.told_on IS NULL OR o.told_on <= $1::date - $2::int) RETURNING o.officer_id)
 SELECT u.id, u.name, COALESCE((SELECT l.user_id FROM staff_profile f JOIN staff_supervisor_assignment v ON v.supervisee_id = f.id JOIN staff_profile l ON l.id = v.supervisor_id WHERE f.user_id = u.id ORDER BY v.id LIMIT 1), ''), count(*)::int
 FROM late JOIN "user" u ON u.id = late.officer_id GROUP BY u.id, u.name ORDER BY u.id`, c.Today(), again)
	if err != nil {
		return err
	}
	team := map[string][]string{}
	for _, x := range list {
		n := regional.Plural(x.N, "classroom", "classrooms")
		c.Tells(desk.Notice{Event: "teacher_learning.look_late", Category: "schedule", Priority: "normal", Title: "Classrooms still to look at", Body: n + " you were asked to look at after an online course.", Kind: "teacher_look", ID: x.Officer}, x.Officer)
		if x.Lead != "" {
			team[x.Lead] = append(team[x.Lead], x.Name+": "+n)
		}
	}
	for lead, late := range team {
		c.Tells(desk.Notice{Event: "teacher_learning.look_late", Category: "schedule", Priority: "normal", Title: "Classroom looks are late in your team", Body: cut(shortList(late)+".", 500), Kind: "teacher_look", ID: lead}, lead)
	}
	return nil
}

// newSchools tells who assesses a country's schools that teachers named some
// Edify does not know, once for all that came since the last time.
func newSchools(c *desk.Call) error {
	list, err := desk.Rows[struct {
		Country, Name string
		N             int
	}](c, `WITH fresh AS (SELECT p.country_id, count(*)::int AS n FROM teacher_learning.prospect p LEFT JOIN teacher_learning.told z ON z.about = 'schools' AND z.subject = p.country_id::text
   WHERE p.status IN ('identified', 'review') AND p.created_at > COALESCE(z.at, '-infinity') AND p.created_at <= $1 GROUP BY 1),
 kept AS (INSERT INTO teacher_learning.told (about, subject, at) SELECT 'schools', country_id::text, $1 FROM fresh ON CONFLICT (about, subject) DO UPDATE SET at = EXCLUDED.at)
 SELECT k.id::text, k.name, fresh.n FROM fresh JOIN country_registry.country k ON k.id = fresh.country_id ORDER BY k.name`, c.Now)
	if err != nil {
		return err
	}
	for _, x := range list {
		who, err := staffIn(c, []string{x.Country}, "ImpactAssessment")
		if err != nil {
			return err
		}
		c.Tells(desk.Notice{Event: "teacher_learning.schools_unmatched", Category: "schedule", Priority: "normal", Title: "Schools to check in " + x.Name, Body: "Teachers who registered named " + regional.Plural(x.N, "school", "schools") + " that Edify does not have.", Kind: "teacher_prospects", ID: orgstructure.ShortID(x.Country)}, who...)
	}
	return nil
}

// fewTaking tells a country's director and whoever runs teacher online
// learning there, once a month, that few of its schools take part.
func fewTaking(c *desk.Call) error {
	start, _ := (&view{now: c.Now, fy: schooldirectory.OperationalFY(c.Now)}).span()
	list, err := desk.Rows[struct {
		Country, Name string
		Taking, Of    int
	}](c, `SELECT k.id::text, k.name, x.taking, x.schools FROM country_registry.country k CROSS JOIN LATERAL (SELECT count(*)::int AS schools,
   (count(*) FILTER (WHERE EXISTS (SELECT 1 FROM teacher_learning.teacher_school w JOIN teacher_learning.application a ON a.teacher_id = w.teacher_id WHERE w.school_id = s.id AND w.ends_on IS NULL AND a.created_at >= $2 AND `+learnerstate.Of("registered")+`)))::int AS taking
   FROM school s WHERE s.deleted_at IS NULL AND s.closed_at IS NULL AND `+country.SchoolIn("s", "ARRAY[k.id::text]")+`) x
 WHERE x.schools > 0 AND x.taking * $3::int < x.schools
   AND EXISTS (SELECT 1 FROM teacher_learning.cohort h JOIN teacher_learning.cohort_country i ON i.cohort_id = h.id AND NOT i.dropped WHERE i.country_id = k.id AND h.status = 'open' AND h.opens_on <= $1::date - 14 AND h.closes_on >= $1::date)
   AND NOT EXISTS (SELECT 1 FROM teacher_learning.told z WHERE z.about = 'few' AND z.subject = k.id::text AND z.at > $4::timestamptz - interval '1 month') ORDER BY k.name`, c.Today(), start, fewSchools, c.Now)
	if err != nil {
		return err
	}
	for _, x := range list {
		if _, err := c.Exec(`INSERT INTO teacher_learning.told (about, subject, at) VALUES ('few', $1, $2) ON CONFLICT (about, subject) DO UPDATE SET at = EXCLUDED.at`, x.Country, c.Now); err != nil {
			return err
		}
		who, err := staffIn(c, []string{x.Country}, "CountryDirector")
		if err != nil {
			return err
		}
		managers, err := managersOf(c, x.Country)
		if err != nil {
			return err
		}
		c.Tells(desk.Notice{Event: "teacher_learning.few_schools", Category: "schedule", Priority: "normal", Title: "Few schools in " + x.Name + " learn online", Body: regional.Of(x.Taking, x.Of) + " schools have a teacher registered this year, and registration is open.", Kind: "teacher_schools", ID: orgstructure.ShortID(x.Country)}, append(who, managers...)...)
	}
	return nil
}

// managersOf are who runs teacher online learning in a country today.
func managersOf(c *desk.Call, id string) ([]string, error) {
	return desk.Column[string](c, `SELECT DISTINCT a.user_id FROM org_structure.appointment a JOIN org_structure.region_country r ON r.region_id = a.region_id AND r.ends_on IS NULL
 WHERE r.country_id::text = $1 AND a.position_key = $3 AND a.starts_on <= $2 AND (a.ends_on IS NULL OR a.ends_on >= $2) ORDER BY 1`, id, c.Today(), orgstructure.OTC)
}
