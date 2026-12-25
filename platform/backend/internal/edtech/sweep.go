package edtech

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// notices are the days before its end that an agreement is spoken of.
var notices = []int{90, 60, 30}

// Sweep is what the clock says rather than a person: an approval left for
// five working days is asked for once more, an agreement near its end is
// said at 90, 60 and 30 days, and a task past its day is said once.
func Sweep(ctx context.Context, d *desk.Desk) error {
	c := d.System(ctx)
	return c.InTx(func() error {
		today := c.Today()
		structure, err := orgstructure.Load(c, c.Q, today)
		if err != nil {
			return err
		}
		x := &call{Call: c, who: &reader{Access: &orgstructure.Access{Structure: structure}, q: c.Q, today: today, approves: map[string]bool{}}, sent: map[string]string{}}

		waiting, err := readDocuments(c, c.Q, `d.status IN ('lead', 'rvp', 'coo') AND d.waiting_since < $1::date - 5 AND (d.reminded_at IS NULL OR d.reminded_at < d.waiting_since) ORDER BY d.waiting_since, d.id LIMIT 500 FOR UPDATE OF d SKIP LOCKED`, today)
		if err != nil {
			return err
		}
		for _, doc := range waiting {
			if !workday(doc.Waiting.AddDate(0, 0, 1), answerDays).Before(today) {
				continue
			}
			who, err := x.who.holders(c, office{doc.Status, doc.Country}, doc.Region)
			if err != nil {
				return err
			}
			if len(who) == 0 {
				continue
			}
			if _, err := c.Exec(`UPDATE edtech.document SET reminded_at = $2 WHERE id = $1::uuid`, doc.ID, c.Now); err != nil {
				return err
			}
			x.says("document", doc.ID, "Still waiting for your answer", doc.name()+" has waited since "+dayWords(*doc.Waiting)+".", "high", who...)
		}

		type ending struct {
			ID, Vendor, VendorName, Title, Region string
			Ends                                  time.Time
			Told                                  int
			Countries                             []string
		}
		list, err := desk.Rows[ending](c, `SELECT a.id::text, v.id::text, v.name, a.title, v.region_id::text, a.ends_on, a.reminded, a.countries::text[] FROM edtech.agreement a JOIN edtech.vendor v ON v.id = a.vendor_id
 WHERE a.status = 'active' AND a.ends_on BETWEEN $1::date AND $1::date + 90 AND (a.reminded = 0 OR a.reminded > 30) ORDER BY a.ends_on, a.id FOR UPDATE OF a SKIP LOCKED`, today)
		if err != nil {
			return err
		}
		for _, a := range list {
			left, step := int(a.Ends.Sub(today).Hours()/24), 0
			for _, n := range notices {
				if left <= n {
					step = n
				}
			}
			if step == 0 || a.Told != 0 && a.Told <= step {
				continue
			}
			if _, err := c.Exec(`UPDATE edtech.agreement SET reminded = $2 WHERE id = $1::uuid`, a.ID, step); err != nil {
				return err
			}
			to := []string{}
			offices := []office{{officeLead, ""}}
			for _, country := range a.Countries {
				offices = append(offices, office{officeCoordinator, country}, office{roleCD, country})
			}
			for _, o := range offices {
				more, err := x.who.holders(c, o, a.Region)
				if err != nil {
					return err
				}
				to = append(to, more...)
			}
			slices.Sort(to)
			x.says("vendors", a.Vendor, "Agreement ending", fmt.Sprintf("%s: %s ends on %s. Renew it or end it.", a.VendorName, a.Title, dayWords(a.Ends)), "normal", slices.Compact(to)...)
		}

		type late struct {
			ID, Title, Assigner, Assignee string
			Due                           time.Time
		}
		tasks, err := desk.Rows[late](c, `SELECT x.id, x.title, x.assigner_id, x.assignee_id, x.due_date FROM edtech.task t JOIN hr_extra_assignment x ON x.id = t.assignment_id
 WHERE t.reminded_at IS NULL AND x.status NOT IN ('submitted', 'verified', 'cancelled') AND x.due_date < $1::date ORDER BY x.due_date, x.id LIMIT 500 FOR UPDATE OF t SKIP LOCKED`, today)
		if err != nil {
			return err
		}
		for _, t := range tasks {
			if _, err := c.Exec(`UPDATE edtech.task SET reminded_at = $2 WHERE assignment_id = $1`, t.ID, c.Now); err != nil {
				return err
			}
			c.Tells(desk.Notice{Event: "edtech.tasks", Category: "extra_work", Priority: "high", Title: "Task overdue", Body: fmt.Sprintf("%s was due %s.", strings.TrimSuffix(t.Title, "."), dayWords(t.Due)), Kind: "extra_assignment", ID: t.ID}, t.Assignee, t.Assigner)
		}
		return nil
	})
}
