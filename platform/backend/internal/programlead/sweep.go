package programlead

import (
	"context"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// Sweep is what the clock says rather than a person: a follow-up past its
// day is said once, to whoever holds it and to whoever asked.
func Sweep(ctx context.Context, d *desk.Desk, joined *Joined) error {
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
		if err := x.dueReviews(); err != nil {
			return err
		}
		if err := x.duePeople(); err != nil {
			return err
		}
		return x.dueReports(joined)
	})
}

// dueReviews says once that a review is tomorrow, and once that its day has
// passed without it being held.
func (c *call) dueReviews() error {
	list, err := readReviews(c, c.Q, `w.status IN ('planned', 'scheduled') AND (w.held_on <= $1::date + 1 AND w.reminded_on IS NULL OR w.held_on < $1::date AND w.reminded_on <= w.held_on) ORDER BY w.held_on, w.id LIMIT 200 FOR UPDATE OF w SKIP LOCKED`, c.Today())
	if err != nil {
		return err
	}
	for _, w := range list {
		at, ok := c.who.placeOf(w.Country)
		if !ok {
			continue
		}
		tell := usersOf(c.who.holdersOf(w.Region, "", orgstructure.RPL))
		title := "Country review due: " + dayWords(w.Held)
		if w.Held.Before(c.Today()) {
			title = "Country review not held yet"
		} else if w.Status == "scheduled" {
			tell = append(tell, usersOf(c.who.holdersOf(w.Region, w.Country, orgstructure.CD))...)
		}
		c.says("review", w.ID, title, w.name(at.Name)+", planned for "+dayWords(w.Held)+".", "high", tell...)
		if _, err := c.Exec(`UPDATE program_lead.review SET reminded_on = $2 WHERE id::text = $1`, w.ID, c.Today()); err != nil {
			return err
		}
	}
	return nil
}

// dueReports starts the reports of the periods just ended, and says once a
// day that they wait for the Regional Program Lead's words.
func (c *call) dueReports(joined *Joined) error {
	today := c.Today()
	for _, r := range c.who.Structure.Regions {
		author := usersOf(c.who.holdersOf(r.ID, "", orgstructure.RPL))
		if len(author) == 0 {
			continue
		}
		ready, first := []string{}, ""
		start := func(kind string, k orgstructure.Country) error {
			if !joined.starts(k.Code) {
				return nil
			}
			country := k.ID
			from, to := spanOf(kind, today)
			if to.After(today) {
				from, to = spanOf(kind, from.AddDate(0, 0, -1))
			}
			if kind == "mid_year" && !to.Before(today) || today.Sub(to) > 7*24*time.Hour {
				return nil // Only what has just ended; nobody asked for older ones.
			}
			id, fresh, err := c.startReport(r.ID, country, kind, from, to, author[0])
			if err != nil || !fresh {
				return err
			}
			ready, first = append(ready, c.who.reportName(report{Kind: kind, Country: country})), id
			return nil
		}
		for _, kind := range []string{"weekly", "monthly", "quarterly", "mid_year", "annual"} {
			if err := start(kind, orgstructure.Country{}); err != nil {
				return err
			}
		}
		for _, k := range r.Countries {
			if err := start("country", k); err != nil {
				return err
			}
		}
		if len(ready) > 0 {
			c.says("report", first, regional.Plural(len(ready), "report is", "reports are")+" ready for your words", strings.Join(ready, "; ")+".", "normal", author[0])
		}
	}
	return nil
}

// duePeople says once that a coaching session's day has passed, and that a
// recommendation has waited a week for the supervisor.
func (c *call) duePeople() error {
	late, err := readCoaching(c, c.Q, `g.status = 'active' AND g.next_on < $1::date AND g.reminded_on IS NULL ORDER BY g.next_on, g.id LIMIT 200 FOR UPDATE OF g SKIP LOCKED`, c.Today())
	if err != nil {
		return err
	}
	for _, g := range late {
		c.says("coaching", g.ID, "Coaching session not recorded", "It was planned for "+dayWords(*g.Next)+", with "+g.names()+".", "normal", g.Coach)
		if _, err := c.Exec(`UPDATE program_lead.coaching SET reminded_on = $2 WHERE id::text = $1`, g.ID, c.Today()); err != nil {
			return err
		}
	}
	waiting, err := readNeeds(c, c.Q, `n.status = 'recommended' AND n.created_at < $1::timestamptz - interval '7 days' AND n.reminded_on IS NULL ORDER BY n.created_at, n.id LIMIT 200 FOR UPDATE OF n SKIP LOCKED`, c.Now)
	if err != nil {
		return err
	}
	for _, n := range waiting {
		c.says("need", n.ID, "Development waiting for your answer", n.Proposed, "normal", n.Supervisor)
		if _, err := c.Exec(`UPDATE program_lead.need SET reminded_on = $2 WHERE id::text = $1`, n.ID, c.Today()); err != nil {
			return err
		}
	}
	return nil
}

// Joined is a copy of Edify beside others: which country it holds, and
// whether the region's own reports are written in it. One copy starts them,
// or the Regional Program Lead would find the same report in every country.
type Joined struct {
	Country string
	Region  bool
}

// starts is whether a report is begun here: a country's own where its
// records are, the region's (no country) in the copy that keeps them.
func (j *Joined) starts(country string) bool {
	return j == nil || country == "" && j.Region || country != "" && strings.EqualFold(country, j.Country)
}
