package meetings

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// visitNotes are what a visit records: what was seen, what was agreed, and
// what others can use. The other notes are a meeting's.
var visitNotes = [][2]string{{"topics", "What you saw"}, {"actions", "What was agreed"}, {"gaps", "Gaps found"}, {"practices", "Good practices"}}

// noted are the notes a meeting of this kind asks for, by the names they are
// kept under.
func noted(kind string) [][2]string {
	if kind == "visit" {
		return visitNotes
	}
	return Notes
}

// named are the schools the organizer named for a meeting, by id.
func (m Meeting) named() []string {
	r := Rule{}
	if json.Unmarshal(m.Audience, &r) != nil {
		return nil
	}
	return r.Schools
}

// schoolPage is where an overseer reads one school.
const schoolPage = regional.Root + "/program/records/school-"

// visitedSchool is one school of a visit, with its SSA this year and the year
// before and the support it has had this year.
type visitedSchool struct {
	ID, Code, Name, Type, Owner string
	Now, Before                 *float64
	Visits, Trainings           int
	Last                        *time.Time
}

// schoolsOf are the schools a visit is to, those of the countries given.
func schoolsOf(ctx context.Context, q querier, m Meeting, in []orgstructure.Country) ([]visitedSchool, error) {
	ids := m.named()
	if m.Kind != "visit" || len(ids) == 0 {
		return nil, nil
	}
	before := ""
	if y, err := strconv.Atoi(m.FY); err == nil {
		before = strconv.Itoa(y - 1)
	}
	rows, err := q.Query(ctx, `SELECT s.id, s.school_id, s.name, COALESCE(s.school_type::text, ''), COALESCE(u.name, ''),
 (SELECT r.average_score::float8 FROM ssa_record r WHERE r.school_id = s.id AND r.fy = $3 AND r.deleted_at IS NULL AND r.verification_status = 'confirmed' ORDER BY r.date_of_ssa DESC, r.id LIMIT 1),
 (SELECT r.average_score::float8 FROM ssa_record r WHERE r.school_id = s.id AND r.fy = $4 AND r.deleted_at IS NULL AND r.verification_status = 'confirmed' ORDER BY r.date_of_ssa DESC, r.id LIMIT 1),
 COALESCE(w.visits, 0)::int, COALESCE(w.trainings, 0)::int, w.last
 FROM school s LEFT JOIN staff_profile o ON o.id = s.account_owner_id LEFT JOIN "user" u ON u.id = o.user_id
 LEFT JOIN LATERAL (SELECT count(*) FILTER (WHERE a.activity_type = ANY($6)) AS visits, count(*) FILTER (WHERE a.activity_type = ANY($7)) AS trainings, max(COALESCE(a.actual_delivery_date, a.planned_date)) AS last
  FROM activity a WHERE a.school_id = s.id AND a.fy = $3 AND a.deleted_at IS NULL AND a.status = ANY($5)) w ON true
 WHERE s.id = ANY($1) AND s.deleted_at IS NULL AND `+country.SchoolIn("s", "$2::text[]")+` ORDER BY s.name, s.id`, ids, orgstructure.IDs(in), m.FY, before, regional.DeliveredStatuses(), regional.VisitTypes(), regional.TrainingTypes())
	if err != nil {
		return nil, fmt.Errorf("meetings: reading the schools of a visit: %w", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[visitedSchool])
	if err != nil {
		return nil, fmt.Errorf("meetings: reading the schools of a visit: %w", err)
	}
	return list, nil
}

// visited draws them, so that whoever goes knows the school before arriving.
func (v *view) visited(m Meeting, in []orgstructure.Country, link bool) (*screensv1.PageBlock, error) {
	if m.Kind != "visit" || len(m.named()) == 0 {
		return nil, nil
	}
	list, err := schoolsOf(v.ctx, v.s.DB, m, in)
	if err != nil {
		return nil, err
	}
	out := []*screensv1.PageRow{}
	for _, x := range list {
		name := regional.Cell(x.Name)
		if link {
			name = regional.Link(x.Name, schoolPage+x.ID)
		}
		last := regional.None
		if x.Last != nil {
			last = x.Last.Format("2 Jan 2006")
		}
		out = append(out, regional.RowOf(name, regional.Cell(x.Code), regional.Cell(regional.OrNone(x.Owner)), regional.Cell(regional.Decimal(x.Before)), regional.Cell(regional.Decimal(x.Now)), regional.Cell(regional.Count(x.Visits)), regional.Cell(regional.Count(x.Trainings)), regional.Cell(last)))
	}
	return regional.Table(regional.Plural(len(out), "school to visit", "schools to visit"), "The schools of this visit are no longer on the list.", []*screensv1.PageColumn{regional.Col("School"), regional.Col("Code"), regional.Col("Responsible"), regional.Num("SSA last year"), regional.Num("SSA this year"),
		regional.Num("Visits done"), regional.Num("Trainings done"), regional.Col("Last support")}, out), nil
}
