package edtech

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// notices are the days before its end that an agreement is spoken of.
var notices = []int{90, 60, 30}

// Sweep is what the clock says rather than a person: an approval left for
// five working days is asked for once more, an agreement near its end is
// said at 90, 60 and 30 days, a task past its day is said once, a school its
// partner has given no day is asked for, then said to the coordinator, an
// EdTech loan paid out is told once, a supported school's enrollment is kept
// for the year, and each coordinator gets the week's follow-ups once.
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
		if err := x.remindPartners(today); err != nil {
			return err
		}
		if err := x.tellLoans(today); err != nil {
			return err
		}
		if err := x.keepReach(today); err != nil {
			return err
		}
		if err := x.remindExhibitions(today); err != nil {
			return err
		}
		return x.weeklyLooks(today)
	})
}

// undatedDays is how long a partner has to set a day before it is asked, and
// askedDays how long after that the Project Coordinator is told.
const undatedDays, askedDays = 14, 7

// remindPartners speaks of the schools partners were given and set no day
// for: one message for all of a partner's, one for all of a coordinator's.
func (c *call) remindPartners(today time.Time) error {
	type waiting struct {
		ID, Project, Country, School, Partner, User string
		Since                                       time.Time
		Told                                        bool
	}
	list, err := desk.Rows[waiting](c.Call, `SELECT h.id, h.project_id, g.country_id::text, s.name, p.name, COALESCE(p.user_id, ''), h.created_at, x.partner_told_at IS NOT NULL
 FROM partner_assignment h JOIN edtech.program g ON g.project_id = h.project_id AND g.ended_at IS NULL JOIN school s ON s.id = h.school_id JOIN partner p ON p.id = h.partner_id LEFT JOIN edtech.assignment x ON x.assignment_id = h.id
 WHERE h.status IN ('assigned', 'pending_scheduling') AND h.scheduled_activity_id IS NULL AND h.created_at < $1::date - $2::int
  AND (x.partner_told_at IS NULL OR x.coordinator_told_at IS NULL AND x.partner_told_at < $1::date - $3::int)
 ORDER BY h.created_at, h.id LIMIT 500 FOR UPDATE OF h SKIP LOCKED`, today, undatedDays, askedDays)
	if err != nil {
		return err
	}
	partners, countries := map[string][]string{}, map[string][]string{}
	for _, w := range list {
		column := "partner_told_at"
		if w.Told {
			column = "coordinator_told_at"
			countries[w.Country] = append(countries[w.Country], w.School+" ("+w.Partner+")")
		} else if w.User != "" {
			partners[w.User] = append(partners[w.User], w.School)
		}
		// A hand-over made on another page has no line here until now.
		if _, err := c.Exec(`INSERT INTO edtech.assignment (assignment_id, project_id, fy, quarter, made_by, made_at, `+column+`) SELECT h.id, h.project_id, $2, $3, COALESCE(h.assigning_staff_id, ''), h.created_at, $4 FROM partner_assignment h WHERE h.id = $1
 ON CONFLICT (assignment_id) DO UPDATE SET `+column+` = excluded.`+column, w.ID, fiscal(w.Since), quarterOf(w.Since), c.Now); err != nil {
			return err
		}
	}
	for _, user := range slices.Sorted(maps.Keys(partners)) {
		of := partners[user]
		c.says("assigned", "", "Set a day, or return the school", fmt.Sprintf("%s waited more than %d days for a day from you: %s.", regional.Plural(len(of), "school has", "schools have"), undatedDays, someOf(of)), "high", user)
	}
	for _, country := range slices.Sorted(maps.Keys(countries)) {
		to, err := c.who.holders(c, office{officeCoordinator, country}, "")
		if err != nil {
			return err
		}
		of := countries[country]
		c.says("programs", "", "Partners have set no day", fmt.Sprintf("Asked a week ago, and still no day for %s: %s. Take them back, or speak to the partner.", regional.Plural(len(of), "school", "schools"), someOf(of)), "high", to...)
	}
	return nil
}

// someOf names the first few of a list.
func someOf(list []string) string {
	if len(list) <= 4 {
		return strings.Join(list, ", ")
	}
	return strings.Join(list[:4], ", ") + fmt.Sprintf(" and %d more", len(list)-4)
}
