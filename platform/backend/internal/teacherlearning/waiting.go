package teacherlearning

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// Wait is something teacher online learning asks of a person. Shape is its
// address with {id} where the record's own stands.
type Wait struct {
	ID, Title, About, Label, URL, Shape string
	Due                                 *time.Time
}

// Waiting is what a person's To-Do list says of teacher online learning.
func (s *Service) Waiting(ctx context.Context, p auth.Principal) ([]Wait, error) {
	if p.UserID == "" || p.InActingAppointment {
		return nil, nil
	}
	r, err := open(ctx, s.DB, p, s.today())
	if err != nil {
		return nil, err
	}
	out := []Wait{}
	for _, part := range []func(context.Context, *reader) ([]Wait, error){s.toRun, s.toVerify, s.toSee, s.toFollow} {
		list, err := part(ctx, r)
		if notReady(err) {
			// A copy whose database has not the tables yet: System Health says
			// so, and everybody's To-Do list stays.
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		out = append(out, list...)
	}
	return out, nil
}

// toRun is what waits for the person who runs teacher online learning: each
// kind of work is one line, however many teachers it holds.
func (s *Service) toRun(ctx context.Context, r *reader) ([]Wait, error) {
	m := r.managed()
	if len(m) == 0 {
		return nil, nil
	}
	list, err := rowsOf[struct {
		Kind   string
		N      int
		Oldest time.Time
	}](ctx, s.DB, "reading what waits", `SELECT 'decide', count(*)::int, min(created_at) FROM teacher_learning.application WHERE country_id::text = ANY($1) AND status IN ('received', 'review') HAVING count(*) > 0
 UNION ALL SELECT 'onboard', count(*)::int, min(decided_at) FROM teacher_learning.application WHERE country_id::text = ANY($1) AND status = 'approved' AND onboarding IN ('awaiting', 'exported', 'created', 'existing') HAVING count(*) > 0
 UNION ALL SELECT 'mend', count(*)::int, min(updated_at) FROM teacher_learning.application WHERE country_id::text = ANY($1) AND status = 'approved' AND onboarding IN ('correction', 'failed') HAVING count(*) > 0
 UNION ALL SELECT 'orientation', count(*)::int, min((SELECT max(m.starts_at) FROM org_structure.meeting_person p JOIN org_structure.online_session m ON m.id = p.session_id WHERE p.teacher_id = t.id AND m.kind = 'orientation' AND p.outcome = 'again')) FROM `+teacherFrom+` WHERE t.merged_into IS NULL AND t.country_id::text = ANY($1) AND `+ruleOf("orientation").where+` HAVING count(*) > 0
 UNION ALL SELECT 'help', count(DISTINCT p.teacher_id)::int, min(p.recorded_at) FROM org_structure.meeting_person p WHERE p.teacher_id IS NOT NULL AND p.needs_support AND p.removed_at IS NULL AND p.country_id::text = ANY($1)
   AND NOT EXISTS (SELECT 1 FROM org_structure.meeting_action x WHERE x.person_id = p.id) HAVING count(*) > 0
 UNION ALL SELECT 'upload', count(*)::int, min(at) FROM teacher_learning.upload WHERE by_user_id = $2 AND state IN ('mapping', 'checking') HAVING count(*) > 0`, ids(m), r.p.UserID)
	if err != nil {
		return nil, err
	}
	out := []Wait{}
	for _, x := range list {
		w, days := Wait{ID: "tl-" + x.Kind}, 0
		switch x.Kind {
		case "decide":
			w.Title, w.About, w.Label, w.URL, days = "Decide on teacher registrations", regional.Plural(x.N, "teacher waits", "teachers wait"), "Decide", Root+"/registrations", 3
		case "onboard":
			w.Title, w.About, w.Label, w.URL, days = "Onboard teachers in TalentLMS", regional.Plural(x.N, "approved teacher waits", "approved teachers wait"), "Onboard", Root+"/registrations?tab=onboarding", 7
		case "mend":
			w.Title, w.About, w.Label, w.URL, days = "Put right failed TalentLMS onboarding", regional.Plural(x.N, "teacher", "teachers"), "Open", Root+"/registrations?tab=onboarding&step=correction", 3
		case "orientation":
			w.Title, w.About, w.Label, w.URL, days = "Invite teachers who missed the orientation", regional.Plural(x.N, "teacher needs another", "teachers need another"), "Open", Root+"/monitoring?tab=recommendations&kind=orientation", 14
		case "help":
			w.Title, w.About, w.Label, w.URL, days = "Arrange support for teachers", regional.Plural(x.N, "teacher was marked as needing help", "teachers were marked as needing help"), "Open", Root+"/teachers?state=support", 7
		case "upload":
			w.Title, w.About, w.Label, w.URL, days = "Finish checking an upload", regional.Plural(x.N, "file is", "files are")+" not applied yet", "Open", Root+"/uploads", 2
		}
		due := x.Oldest.AddDate(0, 0, days)
		w.Shape, w.Due = strings.SplitN(w.URL, "?", 2)[0], &due
		out = append(out, w)
	}
	return s.reportsDue(ctx, r, m, out)
}

// toVerify are the schools teachers named that Edify does not have, for who
// assesses the country's schools: one line for them all.
func (s *Service) toVerify(ctx context.Context, r *reader) ([]Wait, error) {
	if r.role != "ImpactAssessment" || len(r.home) == 0 {
		return nil, nil
	}
	var n int
	var oldest *time.Time
	if err := s.DB.QueryRow(ctx, `SELECT count(*)::int, min(p.created_at) FROM teacher_learning.prospect p WHERE p.country_id::text = ANY($1) AND p.status IN ('identified', 'review', 'verification')`, ids(r.home)).Scan(&n, &oldest); err != nil {
		return nil, fail("reading the schools to check", err)
	}
	if n == 0 {
		return nil, nil
	}
	due := oldest.AddDate(0, 0, 14)
	return []Wait{{ID: "tl-verify", Title: "Check the schools teachers named", About: regional.Plural(n, "school is", "schools are") + " not in Edify", Label: "Check", URL: Root + "/schools?tab=prospects", Shape: Root + "/schools", Due: &due}}, nil
}

// reportsDue adds each kind of report whose last whole period, since the
// person took the position, was not sent. It is due three days after.
func (s *Service) reportsDue(ctx context.Context, r *reader, m []place, out []Wait) ([]Wait, error) {
	today := s.today()
	held, ok := r.access.Position(m[0].Region)
	if !ok {
		return out, nil
	}
	for _, t := range periodTabs {
		end := begins(t[0], today)
		start := begins(t[0], end.AddDate(0, 0, -1))
		if start.Before(held.StartsOn) {
			continue
		}
		var sent bool
		if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM teacher_learning.report WHERE region_id::text = $1 AND period = $2 AND starts_on = $3)`, m[0].Region, t[0], start).Scan(&sent); err != nil {
			return nil, fail("reading the reports sent", err)
		}
		if !sent {
			due := end.AddDate(0, 0, 3)
			out = append(out, Wait{ID: "tl-report-" + t[0], Title: "Send the " + strings.ToLower(t[1]) + " teacher learning report", About: periodWords(t[0], start), Label: "Open", URL: Root + "/reports?tab=" + t[0] + "&start=" + start.Format(time.DateOnly), Shape: Root + "/reports", Due: &due})
		}
	}
	return out, nil
}

// toSee are the classrooms an officer was asked to look at.
func (s *Service) toSee(ctx context.Context, r *reader) ([]Wait, error) {
	if !slices.Contains(overSchools, r.role) || len(r.home) == 0 {
		return nil, nil
	}
	list, err := rowsOf[struct {
		ID, Teacher, School, Course string
		Due                         time.Time
	}](ctx, s.DB, "reading the looks that wait", `SELECT o.id::text, t.name, s.name, k.name, o.due_on::timestamptz FROM `+lookFrom+` WHERE f.user_id = $1 AND o.state = 'wanted' AND o.country_id::text = ANY($2) ORDER BY o.due_on, o.id LIMIT 50`, r.p.UserID, ids(r.home))
	if err != nil {
		return nil, err
	}
	out := []Wait{}
	for _, x := range list {
		out = append(out, Wait{ID: "tl-look-" + orgstructure.ShortID(x.ID), Title: "See " + x.Teacher + " teach on your next visit", About: x.School + ", after " + x.Course, Label: "Record what you saw", URL: Root + "/looks/" + x.ID, Shape: Root + "/looks/{id}", Due: &x.Due})
	}
	return out, nil
}

// toFollow are the prospective schools given to a person.
func (s *Service) toFollow(ctx context.Context, r *reader) ([]Wait, error) {
	list, err := rowsOf[struct {
		ID, Name, District string
		Due                *time.Time
	}](ctx, s.DB, "reading the prospective schools that wait", `SELECT p.id::text, p.name, COALESCE(d.name, ''), COALESCE(p.next_on, p.updated_at::date + 14)::timestamptz FROM teacher_learning.prospect p LEFT JOIN district d ON d.id = p.district_id WHERE p.assigned_to = $1 AND p.status IN ('assigned', 'contacted', 'interested') ORDER BY 4, 1 LIMIT 50`, r.p.UserID)
	if err != nil {
		return nil, err
	}
	out := []Wait{}
	for _, x := range list {
		out = append(out, Wait{ID: "tl-school-" + orgstructure.ShortID(x.ID), Title: "Follow up a prospective school", About: first(join(x.Name, x.District), x.Name), Label: "Open", URL: Root + "/prospects/" + x.ID, Shape: Root + "/prospects/{id}", Due: x.Due})
	}
	return out, nil
}

// join puts a place after a name.
func join(name, district string) string {
	if district == "" {
		return name
	}
	return name + ", " + district
}

// Delivered keeps a provider's own delivery report, the only thing that
// makes a message delivered.
func Delivered(ctx context.Context, pool *pgxpool.Pool, ref string, delivered bool, problem string) error {
	state := "failed"
	if delivered {
		state = "delivered"
	}
	return pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{AccessMode: pgx.ReadWrite}, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE teacher_learning.message SET state = $2, problem = $3 WHERE provider_ref = $1 AND $1 <> '' AND state = 'accepted'`, ref, state, cut(problem, 300))
		return err
	})
}
