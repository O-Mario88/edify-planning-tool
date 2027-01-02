package regional

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/learnerstate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// Learners is what teacher online learning amounted to in a year, over some
// countries together: each figure is what happened in the year, so that no
// record counts in two, and a meeting several countries share is one.
// Registering, coming, finishing and teaching differently are four figures,
// never one.
type Learners struct {
	Registered, Onboarded, Completed, Certified, Schools, NewSchools   int
	Orientations, Meetings, Workshops, Attended, Invited               int
	Enrolled, Finished, Seen, Good, Feedback, Supported, Digital, Told int
}

const learnersSQL = `WITH a AS (SELECT * FROM teacher_learning.application WHERE country_id::text = ANY($1::text[])),
 held AS (SELECT s.id, s.kind FROM org_structure.online_session s WHERE ` + orgstructure.LearningMeetings + ` AND s.status = 'completed' AND s.starts_at >= $4 AND s.starts_at < $5
   AND EXISTS (SELECT 1 FROM org_structure.online_session_country k WHERE k.session_id = s.id AND k.country_id::text = ANY($1::text[]))),
 came AS (SELECT count(*) FILTER (WHERE p.attendance IN ('present', 'partial')) AS came, count(*) AS invited
   FROM org_structure.meeting_person p JOIN held h ON h.id = p.session_id WHERE p.teacher_id IS NOT NULL AND p.removed_at IS NULL AND p.country_id::text = ANY($1::text[])),
 seen AS (SELECT count(*) AS seen, count(*) FILTER (WHERE o.rating >= 3) AS good FROM teacher_learning.observation o
   WHERE o.state = 'done' AND o.observed_on >= $2 AND o.observed_on < $3 AND o.country_id::text = ANY($1::text[]))
 SELECT %s,
 (SELECT count(DISTINCT w.school_id) FROM a JOIN teacher_learning.teacher_school w ON w.teacher_id = a.teacher_id AND w.ends_on IS NULL WHERE a.created_at >= $4 AND a.created_at < $5 AND %s)::int,
 (SELECT count(*) FROM teacher_learning.prospect p WHERE p.created_at >= $4 AND p.created_at < $5 AND p.status NOT IN ('declined', 'existing') AND p.country_id::text = ANY($1::text[]))::int,
 (SELECT count(*) FROM held WHERE kind = 'orientation')::int, (SELECT count(*) FROM held WHERE kind NOT IN ('orientation', 'workshop'))::int, (SELECT count(*) FROM held WHERE kind = 'workshop')::int,
 (SELECT came FROM came)::int, (SELECT invited FROM came)::int,
 (SELECT count(*) FROM a WHERE a.created_at >= $4 AND a.created_at < $5 AND %s)::int, (SELECT count(*) FROM a WHERE a.created_at >= $4 AND a.created_at < $5 AND %s)::int,
 (SELECT seen FROM seen)::int, (SELECT good FROM seen)::int,
 (SELECT count(*) FROM teacher_learning.feedback g JOIN a ON a.id = g.application_id WHERE g.at >= $4 AND g.at < $5)::int,
 (SELECT count(*) FROM org_structure.meeting_action x JOIN org_structure.meeting_person p ON p.id = x.person_id WHERE p.teacher_id IS NOT NULL AND x.done_at >= $4 AND x.done_at < $5 AND p.country_id::text = ANY($1::text[]))::int,
 (SELECT count(*) FROM teacher_learning.resource r WHERE r.active AND r.kind = 'digital' AND r.created_at >= $4 AND r.created_at < $5)::int,
 (SELECT count(*) FROM teacher_learning.report r WHERE r.starts_on >= $2 AND r.starts_on < $3 AND r.region_id IN (SELECT rc.region_id FROM org_structure.region_country rc WHERE rc.ends_on IS NULL AND rc.country_id::text = ANY($1::text[])))::int`

// learners reads them.
func (f facts) learners() (Learners, error) {
	countries := orgstructure.IDs(f.countries)
	return cached(f.ctx, f.s, "learners/"+f.fy+"/"+strings.Join(countries, ","), func(ctx context.Context) (Learners, error) {
		first, last := yearDays(f.fy)
		last = last.AddDate(0, 0, 1)
		at := func(d time.Time) time.Time {
			return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, homecountry.Zone())
		}
		during := func(state, happened string) string {
			return "(SELECT count(DISTINCT a.teacher_id) FROM a WHERE " + happened + " AND " + learnerstate.Of(state) + ")::int"
		}
		registered, onboarded := learnerstate.Of("registered"), learnerstate.Of("onboarded")
		sql := fmt.Sprintf(learnersSQL, strings.Join([]string{
			during("registered", "a.created_at >= $4 AND a.created_at < $5"), during("onboarded", "a.onboarded_on >= $2 AND a.onboarded_on < $3"),
			during("completed", "a.completed_on >= $2 AND a.completed_on < $3"), during("certified", "a.certified_on >= $2 AND a.certified_on < $3"),
		}, ", "), registered, onboarded, onboarded+" AND "+learnerstate.Of("completed"))
		rows, err := f.s.db.Query(ctx, sql, countries, first, last, at(first), at(last))
		if err != nil {
			return Learners{}, fmt.Errorf("regional: reading the teachers who learn online: %w", err)
		}
		out, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Learners])
		if err != nil {
			return Learners{}, fmt.Errorf("regional: reading the teachers who learn online: %w", err)
		}
		return out, nil
	})
}

func learnerCount(of func(Learners) int) func(facts) (*float64, error) {
	return func(f facts) (*float64, error) {
		l, err := f.learners()
		return whole(of(l), err)
	}
}

func learnerShare(of, among func(Learners) int) func(facts) (*float64, error) {
	return func(f facts) (*float64, error) {
		l, err := f.learners()
		return share(of(l), among(l)), err
	}
}

// learnerMeasures are what a goal can count of teacher online learning.
var learnerMeasures = []measure{
	{"learners_registered", "Teachers registered for online learning", "teachers", false, learnerCount(func(l Learners) int { return l.Registered })},
	{"learners_onboarded", "Teachers onboarded", "teachers", false, learnerCount(func(l Learners) int { return l.Onboarded })},
	{"learners_completed", "Teachers who completed an online course", "teachers", false, learnerCount(func(l Learners) int { return l.Completed })},
	{"learners_certified", "Teachers certified", "teachers", false, learnerCount(func(l Learners) int { return l.Certified })},
	{"learners_schools", "Schools with teachers learning online", "schools", false, learnerCount(func(l Learners) int { return l.Schools })},
	{"learners_new_schools", "New prospective schools found", "schools", false, learnerCount(func(l Learners) int { return l.NewSchools })},
	{"learners_orientations", "Online orientations held", "orientations", false, learnerCount(func(l Learners) int { return l.Orientations })},
	{"learners_meetings", "Teacher meetings held", "meetings", false, learnerCount(func(l Learners) int { return l.Meetings })},
	{"learners_workshops", "Virtual workshops held", "workshops", false, learnerCount(func(l Learners) int { return l.Workshops })},
	{"learners_attendance", "Teacher attendance at meetings", "%", true, learnerShare(func(l Learners) int { return l.Attended }, func(l Learners) int { return l.Invited })},
	{"learners_completion", "Online course completion rate", "%", true, learnerShare(func(l Learners) int { return l.Finished }, func(l Learners) int { return l.Enrolled })},
	{"learners_classroom", "Teachers who use what they learned in class", "%", true, learnerShare(func(l Learners) int { return l.Good }, func(l Learners) int { return l.Seen })},
	{"learners_feedback", "Teachers who gave feedback on a course", "teachers", false, learnerCount(func(l Learners) int { return l.Feedback })},
	{"learners_supported", "Teacher support follow-ups finished", "follow-ups", false, learnerCount(func(l Learners) int { return l.Supported })},
	{"learners_resources", "Digital learning resources published", "resources", false, learnerCount(func(l Learners) int { return l.Digital })},
	{"learners_reports", "Teacher online learning reports sent", "reports", false, learnerCount(func(l Learners) int { return l.Told })},
}
