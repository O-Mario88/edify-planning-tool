package lending

import (
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
)

// taught is one EdTech training at a school: in person or online, held or
// only planned.
type taught struct {
	Name, Where, By string
	On              *time.Time
	Teachers        *int
	Held, Checked   bool
}

// technologyTraining is every EdTech training of a loan's school from the day
// the money was paid out. It is read from the plan and the online sessions:
// nothing is typed again for the loan.
func (s *Service) technologyTraining(c *desk.Call, l Loan) ([]taught, error) {
	if !l.EdTech || l.PaidOutOn == nil {
		return nil, nil
	}
	return desk.Rows[taught](c, `SELECT * FROM (
 SELECT COALESCE(NULLIF(a.activity_name_snapshot, ''), i.display_name) AS name, CASE WHEN a.school_id = $1 THEN 'At the school' ELSE 'With other schools' END, COALESCE(u.name, ''), COALESCE(a.actual_delivery_date, a.planned_date)::timestamptz AS day,
   CASE WHEN a.school_id = $1 THEN a.teachers_attended ELSE (SELECT sum(t.teachers)::int FROM cluster_activity_attendance t WHERE t.activity_id = a.id AND t.school_id = $1) END, a.status = ANY($3), a.ia_verification_status IS NOT DISTINCT FROM 'confirmed'
  FROM activity a JOIN activity_catalogue_item i ON i.id = a.catalogue_item_id AND i.training_category = 'EdTech' LEFT JOIN staff_profile sp ON sp.id = a.responsible_staff_id LEFT JOIN "user" u ON u.id = COALESCE(sp.user_id, a.responsible_staff_id)
  WHERE a.deleted_at IS NULL AND a.status NOT IN ('cancelled', 'canceled', 'rejected') AND (a.school_id = $1 OR $1 = ANY(a.attended_school_ids)) AND COALESCE(a.actual_delivery_date, a.planned_date) >= $2::date
 UNION ALL
 SELECT o.title, 'Online', COALESCE(u.name, ''), o.starts_at, x.teachers_attended, o.status = 'completed', FALSE
  FROM org_structure.online_session o JOIN org_structure.online_session_school x ON x.session_id = o.id AND x.school_id = $1 JOIN activity_catalogue_item i ON i.id = o.catalogue_item_id AND i.training_category = 'EdTech' LEFT JOIN "user" u ON u.id = o.created_by
  WHERE o.status <> 'cancelled' AND o.starts_at >= $2::date) t ORDER BY day DESC NULLS LAST, name`, l.SchoolPK, *l.PaidOutOn, delivered)
}

// training is the training behind an EdTech loan, and what is missing.
func (s *Service) training(c *desk.Call, l Loan, role string) ([]*screensv1.PageBlock, error) {
	if !l.EdTech || !l.PaidOut() || l.PaidOutOn == nil {
		return nil, nil
	}
	list, err := s.technologyTraining(c, l)
	if err != nil {
		return nil, err
	}
	t := table("EdTech training since the loan was paid out", "None is planned or held yet.", []string{"Teachers"}, "Training", "Where", "On", "Teachers", "State")
	held, planned, teachers := 0, (*time.Time)(nil), 0
	for _, x := range list {
		n, state := "—", &screensv1.PageBadge{Text: "Planned", Tone: "info"}
		switch {
		case x.Held:
			held++
			state = &screensv1.PageBadge{Text: "Held", Tone: "success"}
			if x.Checked {
				state.Text = "Held, confirmed"
			}
			if x.Teachers != nil {
				n = desk.Thousands(int64(*x.Teachers))
				teachers += *x.Teachers
			}
		case x.On != nil && x.On.Before(today(c.Now)):
			state = &screensv1.PageBadge{Text: "Not held yet", Tone: "warning"}
		default:
			planned = x.On
		}
		t.Rows = append(t.Rows, row(text(x.Name), text(x.Where), text(day(x.On)), number(n), pills(state)))
	}
	var asked string
	var due *time.Time
	if _, err := c.One(`SELECT COALESCE(u.name, ''), x.due_date::timestamptz FROM org_structure.school_ask k JOIN hr_extra_assignment x ON x.id = k.task_id LEFT JOIN "user" u ON u.id = x.assignee_id WHERE k.school_id = $1 AND k.about = 'edtech' AND k.requirement_id IN ('', 'untrained', 'unused') AND `+openTask+` ORDER BY k.created_at DESC LIMIT 1`,
		[]any{l.SchoolPK}, &asked, &due); err != nil {
		return nil, err
	}
	out := []*screensv1.PageBlock{}
	if held == 0 {
		words := "No EdTech training has been held at this school since the loan was paid out on " + day(l.PaidOutOn) + "."
		link := []string{}
		switch {
		case planned != nil:
			words += " One is planned for " + day(planned) + "."
		case asked != "":
			words += " " + asked + " was asked to plan one by " + day(due) + "."
		case plans(role):
			link = []string{"Plan a training", "/planning?q=" + l.Code}
		}
		items := []*screensv1.PagePanelItem{pagedraw.Text(words, map[bool]string{true: "", false: "warning"}[planned != nil || asked != ""])}
		if len(link) > 0 {
			items = append(items, pagedraw.Links(link...))
		}
		out = append(out, pagedraw.Card("Training is missing", "", items...))
	} else {
		t.Footnote = plural(held, "training", "trainings") + " held, " + plural(teachers, "teacher place", "teacher places") + ". A teacher at two trainings is counted twice."
	}
	return append(out, pagedraw.Block(t)), nil
}

// trainingMissing is whether the officer can ask for training on a loan.
func (s *Service) trainingMissing(c *desk.Call, l Loan) (bool, error) {
	if !l.EdTech || !l.PaidOut() || l.PaidOutOn == nil {
		return false, nil
	}
	list, err := s.technologyTraining(c, l)
	if err != nil {
		return false, err
	}
	for _, x := range list {
		if x.Held || x.On != nil && !x.On.Before(today(c.Now)) {
			return false, nil
		}
	}
	var open bool
	_, err = c.One(`SELECT EXISTS (SELECT 1 FROM org_structure.school_ask k JOIN hr_extra_assignment x ON x.id = k.task_id WHERE k.school_id = $1 AND k.about = 'edtech' AND k.requirement_id IN ('', 'untrained', 'unused') AND `+openTask+`)`, []any{l.SchoolPK}, &open)
	return !open, err
}
