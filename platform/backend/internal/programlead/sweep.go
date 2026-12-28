package programlead

import (
	"context"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// Sweep is what the clock says rather than a person: a follow-up past its
// day is said once, to whoever holds it and to whoever asked.
func Sweep(ctx context.Context, d *desk.Desk) error {
	c := d.System(ctx)
	return c.InTx(func() error {
		structure, err := orgstructure.Load(c, c.Q, c.Today())
		if err != nil {
			return err
		}
		x := &call{Call: c, who: &reader{Access: &orgstructure.Access{Structure: structure}, q: c.Q, today: c.Today()}, sent: map[string]string{}}
		late, err := x.who.follows(c, `x.status NOT IN ('submitted', 'verified', 'cancelled') AND x.due_date < $1::date
 AND NOT EXISTS (SELECT 1 FROM org_structure.task_event e WHERE e.task_id = x.id AND e.kind = 'reminder' AND e.at::date > x.due_date) ORDER BY x.due_date, x.id LIMIT 500 FOR UPDATE OF x SKIP LOCKED`, c.Today())
		if err != nil {
			return err
		}
		for _, f := range late {
			if _, err := c.Exec(`INSERT INTO org_structure.task_event (task_id, kind, body, by_user_id, at) VALUES ($1, 'reminder', 'Overdue: sent by the platform', $2, $3)`, f.ID, f.Assigner, c.Now); err != nil {
				return err
			}
			x.says("follow_up", f.ID, "Follow-up overdue", f.Title+" was due "+dayWords(f.Due)+".", "high", f.Assignee, f.Assigner)
		}
		return nil
	})
}
