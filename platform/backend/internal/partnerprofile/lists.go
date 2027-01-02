package partnerprofile

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// The schools handed to the organisation for a visit and the trainings it
// delivers or facilitates (apps.partners.profile_lists).

// given is one piece of work: a visit to a school, or a training.
type given struct {
	schoolID, code, school, district string // the school it is at, if any
	member, visit                    string
	training, kind, place, placeHref string
	placeDistrict                    string
	assigned                         time.Time
	date                             *time.Time
	by, officer, stage, tone         string
	isTraining                       bool
}

// nameOf is a person's name from a People record's id or a user's.
func nameOf(id string) string {
	return fmt.Sprintf(`COALESCE((SELECT nu.name FROM staff_profile ns JOIN "user" nu ON nu.id = ns.user_id WHERE ns.id = %[1]s),
  (SELECT nu.name FROM "user" nu WHERE nu.id = %[1]s), '')`, id)
}

var dayOfActivity = `COALESCE((a.scheduled_date AT TIME ZONE '` + homecountry.ZoneName + `')::date, a.planned_date)`

func stageOf(status string) (label, tone string) {
	if status == "" {
		return rules.StageWaiting[0], rules.StageWaiting[1]
	}
	s, ok := rules.Stages[status]
	if !ok {
		s = rules.StageScheduled
	}
	return s[0], s[1]
}

// readGiven is visit_schools and trainings, each in the order a supervisor
// reads it: what needs a date, then what is coming soonest, then what is
// done, most recent first.
func readGiven(ctx context.Context, db schooldirectory.Querier, partnerID string) (visits, trainings []given, err error) {
	rows, err := db.Query(ctx, `
SELECT COALESCE(h.school_id, ''), COALESCE(s.school_id, ''), COALESCE(s.name, ''), COALESCE(sd.name, ''),
  COALESCE(h.cluster_id, ''), COALESCE(cl.name, ''), COALESCE(cd.name, ''),
  COALESCE((SELECT m.name FROM partner_school_member psm JOIN partner_member m ON m.id = psm.member_id AND m.active
            WHERE psm.partner_id = h.partner_id AND psm.school_id = h.school_id LIMIT 1), ''),
  COALESCE(h.purpose_of_visit, ''), COALESCE(ci.display_name, ''), COALESCE(tc.display_name, ''),
  h.training_course_id IS NOT NULL OR COALESCE(h.training_number, '') <> '',
  CASE WHEN a.id IS NOT NULL THEN a.activity_type ELSE COALESCE(NULLIF(h.expected_activity_type, ''), ci.workflow_kind, '') END,
  h.created_at, COALESCE(`+dayOfActivity+`, h.scheduled_date), COALESCE(a.delivery_contact_name, ''), COALESCE(a.status, ''),
  `+nameOf("COALESCE(NULLIF(h.monitoring_staff_id, ''), h.assigning_staff_id)")+`
FROM partner_assignment h
LEFT JOIN school s ON s.id = h.school_id LEFT JOIN district sd ON sd.id = s.district_id
LEFT JOIN cluster cl ON cl.id = h.cluster_id LEFT JOIN district cd ON cd.id = cl.district_id
LEFT JOIN activity_catalogue_item ci ON ci.id = h.catalogue_item_id
LEFT JOIN activity_catalogue_item tc ON tc.id = h.training_course_id
LEFT JOIN activity a ON a.id = h.scheduled_activity_id
WHERE h.partner_id = $1 AND h.status <> ALL($2) AND (a.id IS NULL OR a.status <> ALL($3))
ORDER BY h.created_at DESC`, partnerID, rules.Released, rules.NotInPlan)
	if err != nil {
		return nil, nil, fmt.Errorf("partnerprofile: reading the hand-overs: %w", err)
	}
	handed, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (given, error) {
		var g given
		var clusterID, cluster, clusterDistrict, purpose, item, course, kind, status string
		if err := row.Scan(&g.schoolID, &g.code, &g.school, &g.district, &clusterID, &cluster, &clusterDistrict, &g.member, &purpose, &item, &course,
			&g.isTraining, &kind, &g.assigned, &g.date, &g.by, &status, &g.officer); err != nil {
			return g, err
		}
		g.isTraining = g.isTraining || slices.Contains(rules.TrainingTypes, kind)
		g.stage, g.tone = stageOf(status)
		g.visit = or(rules.Purposes.label(purpose, ""), or(item, "School visit"))
		g.training = or(course, or(item, "In-school training"))
		g.kind, g.place, g.placeDistrict = "Training", cluster, clusterDistrict
		if clusterID != "" {
			g.placeHref = "/clusters/" + clusterID
		}
		if g.schoolID != "" {
			g.kind, g.place, g.placeDistrict, g.placeHref = "In-school training", g.school, g.district, "/schools/"+or(g.code, g.schoolID)
		}
		return g, nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("partnerprofile: reading a hand-over: %w", err)
	}
	for _, g := range handed {
		switch {
		case g.isTraining:
			trainings = append(trainings, g)
		case g.schoolID != "":
			visits = append(visits, g)
		}
	}
	rows, err = db.Query(ctx, `
SELECT COALESCE(a.school_id, ''), COALESCE(s.school_id, ''), COALESCE(s.name, ''), COALESCE(sd.name, ''),
  COALESCE(a.cluster_id, ''), COALESCE(cl.name, ''), COALESCE(cd.name, ''),
  COALESCE(tc.display_name, ''), COALESCE(a.activity_name_snapshot, ''), a.activity_type, `+dayOfActivity+`,
  COALESCE(a.delivery_contact_name, ''), a.status, `+nameOf("a.responsible_staff_id")+`
FROM activity a
LEFT JOIN school s ON s.id = a.school_id LEFT JOIN district sd ON sd.id = s.district_id
LEFT JOIN cluster cl ON cl.id = a.cluster_id LEFT JOIN district cd ON cd.id = cl.district_id
LEFT JOIN activity_catalogue_item tc ON tc.id = a.training_course_id
WHERE a.facilitating_partner_id = $1 AND a.delivery_type = 'staff' AND a.deleted_at IS NULL AND a.status <> ALL($2)
ORDER BY a.created_at DESC`, partnerID, rules.NotInPlan)
	if err != nil {
		return nil, nil, fmt.Errorf("partnerprofile: reading the trainings facilitated: %w", err)
	}
	led, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (given, error) {
		var g given
		var clusterID, cluster, clusterDistrict, course, snapshot, kind, status string
		if err := row.Scan(&g.schoolID, &g.code, &g.school, &g.district, &clusterID, &cluster, &clusterDistrict, &course, &snapshot, &kind, &g.date,
			&g.by, &status, &g.officer); err != nil {
			return g, err
		}
		g.stage, g.tone = stageOf(status)
		g.training = or(course, or(snapshot, rules.ActivityTypes.label(kind, kind)))
		g.kind = "Group training"
		if slices.Contains(rules.MeetingTypes, kind) {
			g.kind = "Cluster meeting"
		}
		switch {
		case clusterID != "":
			g.place, g.placeDistrict, g.placeHref = cluster, clusterDistrict, "/clusters/"+clusterID
		case g.schoolID != "":
			g.place, g.placeDistrict, g.placeHref = g.school, g.district, "/schools/"+or(g.code, g.schoolID)
		}
		return g, nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("partnerprofile: reading a training facilitated: %w", err)
	}
	return inOrder(visits), inOrder(append(trainings, led...)), nil
}

func inOrder(list []given) []given {
	rank := func(g given) (int, int64) {
		switch {
		case g.date == nil:
			return 0, 0
		case g.tone != "success":
			return 1, g.date.Unix()
		}
		return 2, -g.date.Unix()
	}
	slices.SortStableFunc(list, func(a, b given) int {
		ra, ka := rank(a)
		rb, kb := rank(b)
		if ra != rb {
			return ra - rb
		}
		switch {
		case ka < kb:
			return -1
		case ka > kb:
			return 1
		}
		return 0
	})
	return list
}
