package ccelead

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// homeRhythmShown is how many of the rhythm's rows the dashboard shows.
const homeRhythmShown = 6

// Slipped is the meeting that has slipped furthest.
type Slipped struct{ Label, Subject, Note string }

// LeadHome is what the Regional Lead's own records put on their dashboard.
type LeadHome struct {
	// Attention counts the meetings overdue or missed; Worst is the first.
	Attention int
	Worst     Slipped
	// Coached is the day each Programme Lead was last coached.
	Coached map[string]time.Time
	// LateReport is last month, when its report is overdue, and ReportDue
	// the day it was due.
	LateReport *time.Time
	ReportDue  time.Time
	// Rhythm and Report are the two cards.
	Rhythm, Report *screensv1.PageBlock
}

// HomeOf reads the lead's rhythm and monthly reports for their dashboard.
func HomeOf(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time) (LeadHome, error) {
	home := LeadHome{Coached: map[string]time.Time{}}
	local := now.In(zone)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	r, err := leadReach(ctx, db, p)
	if err != nil {
		return home, err
	}
	rhythm, err := leadRhythm(ctx, db, p, today, r)
	if err != nil {
		return home, err
	}
	home.Attention = countState(rhythm, "overdue") + countState(rhythm, "missed")
	for _, row := range rhythm {
		if row.state == "overdue" || row.state == "missed" {
			home.Worst = Slipped{Label: row.label, Subject: row.subject, Note: row.note}
			break
		}
	}
	home.Rhythm = homeRhythm(rhythm, home.Attention)
	rows, err := db.Query(ctx, `SELECT lead, max(e.held_on) FROM cce_regional_engagement e, unnest(e.program_lead_ids) lead
WHERE e.author_id = $1 AND e.kind = $2 GROUP BY lead`, p.UserID, kindPLCoaching)
	if err != nil {
		return home, fmt.Errorf("ccelead: reading when each Programme Lead was coached: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var lead string
		var on time.Time
		if err := rows.Scan(&lead, &on); err != nil {
			return home, fmt.Errorf("ccelead: reading when each Programme Lead was coached: %w", err)
		}
		home.Coached[lead] = on
	}
	if err := rows.Err(); err != nil {
		return home, fmt.Errorf("ccelead: reading when each Programme Lead was coached: %w", err)
	}
	return home, home.readReports(ctx, db, p, today)
}

func homeRhythm(rows []rhythmRow, attention int) *screensv1.PageBlock {
	c := rules.Cadence
	card := pagedraw.Card("Engagement rhythm", "The meetings your role sets, against what you have recorded",
		pagedraw.Facts("Overdue or missed", fmt.Sprint(attention), "Due soon", fmt.Sprint(countState(rows, "due_soon")),
			"On rhythm", fmt.Sprint(countState(rows, "done"))))
	list := &screensv1.PageDataRows{}
	for i, r := range rows {
		if i == homeRhythmShown {
			break
		}
		list.Rows = append(list.Rows, &screensv1.PageDataRow{Label: r.label + " · " + r.subject, Meta: rhythmWords(r),
			Value: c.StateLabels[r.state], Tone: c.StateTones[r.state]})
	}
	panel := card.GetPanel()
	switch {
	case len(rows) == 0:
		panel.Items = append(panel.Items, pagedraw.Text("No rhythm to keep yet. Programme Leads and countries appear here once your region is assigned.", ""))
	default:
		panel.Items = append(panel.Items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Rows{Rows: list}})
	}
	if len(rows) > homeRhythmShown {
		panel.Items = append(panel.Items, pagedraw.Text(fmt.Sprintf("Showing the %d most urgent of %d. The engagement log lists every one.",
			homeRhythmShown, len(rows)), ""))
	}
	panel.Items = append(panel.Items, pagedraw.Links("Engagement log", EngagementsPath))
	return card
}

// rhythmWords is what a meeting's row says of it.
func rhythmWords(r rhythmRow) string {
	what := r.expectation
	if r.lastHeld != nil {
		what += " · last held " + r.lastHeld.Format("2 Jan 2006")
	} else {
		what += " · not held yet"
	}
	if r.dueBy != nil && r.state != "done" {
		what += " · due by " + r.dueBy.Format("2 Jan")
	}
	if r.note != "" && r.lastHeld != nil {
		what += " · " + r.note
	}
	return what
}

// readReports is report_state with its card: last month's report, due by the
// tenth, and this month's.
func (h *LeadHome) readReports(ctx context.Context, db schooldirectory.Querier, p auth.Principal, today time.Time) error {
	current := monthStart(today)
	previous := current.AddDate(0, -1, 0)
	h.ReportDue = current.AddDate(0, 0, 9)
	rows, err := db.Query(ctx, `SELECT period, status FROM cce_regional_report WHERE author_id = $1 AND period = ANY($2::date[])`,
		p.UserID, []time.Time{previous, current})
	if err != nil {
		return fmt.Errorf("ccelead: reading this month's and last month's reports: %w", err)
	}
	status := map[time.Time]string{}
	var period time.Time
	var state string
	if _, err := pgx.ForEachRow(rows, []any{&period, &state}, func() error {
		status[period.UTC()] = state
		return nil
	}); err != nil {
		return fmt.Errorf("ccelead: reading this month's and last month's reports: %w", err)
	}
	owed := !previous.Before(reportingStarts)
	last, started := status[previous]
	if owed && today.After(h.ReportDue) && (!started || last == "draft" || last == "returned") {
		h.LateReport = &previous
	}
	words, tone, due := "Not required", "neutral", "Monthly reports start with "+reportingStarts.Format("January 2006")
	switch {
	case started:
		words, tone = ReportStatusLabel(last), map[string]string{"acknowledged": "success", "submitted": "warning"}[last]
	case owed:
		words, tone = "Not started", "warning"
	}
	if owed || started {
		due = "Due by " + h.ReportDue.Format("2 January")
	}
	if h.LateReport != nil {
		tone, due = "danger", due+" · overdue"
	}
	now := "Not started"
	if s, ok := status[current]; ok {
		now = ReportStatusLabel(s)
	}
	h.Report = pagedraw.Card("Monthly report", "To the RVP and the VP of CCE",
		&screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Rows{Rows: &screensv1.PageDataRows{Rows: []*screensv1.PageDataRow{
			{Label: previous.Format("January 2006"), Meta: due, Value: words, Tone: tone},
			{Label: current.Format("January 2006"), Meta: "Draft it as the month goes; the figures are frozen when you submit.", Value: now},
		}}}}, pagedraw.Links("Monthly reports", ReportsPath))
	return nil
}

// Observed is what a year's training observations say.
type Observed struct {
	Count, Unshared, Awaiting int
	// Average is the mean rating of 4, "" when none is rated.
	Average string
	Latest  []*screensv1.PageDataRow
}

// ObservedIn is observation_summary: the year's observations the reader may
// read, with the latest five.
func (c Coaching) ObservedIn(ctx context.Context, p auth.Principal, fy string) (Observed, error) {
	var out Observed
	where, args, err := observations(ctx, c.DB, p)
	if err != nil {
		return out, err
	}
	list, err := c.engagementsWhere(ctx, fmt.Sprintf("e.kind = '%s' AND %s AND e.fy = $%d ORDER BY e.held_on DESC, e.created_at DESC",
		kindObservation, where, len(args)+1), append(args, fy))
	if err != nil {
		return out, err
	}
	var sum float64
	rated := 0
	for i := range list {
		e := &list[i]
		average := e.AverageRating()
		if average != "" {
			var f float64
			_, _ = fmt.Sscan(average, &f)
			sum, rated = sum+f, rated+1
		}
		state, tone := "Not shared yet", "neutral"
		switch {
		case e.Acknowledged != nil:
			state, tone = "Acknowledged", "success"
		case e.Shared != nil:
			state, tone = "Shared", "warning"
			out.Awaiting++
		}
		if e.Shared == nil {
			out.Unshared++
		}
		if len(out.Latest) == homeObservations {
			continue
		}
		label := e.Subject
		if e.ActivityID != "" {
			if label, err = c.ActivityLabel(ctx, e.ActivityID); err != nil {
				return out, err
			}
		}
		meta := e.Held.Format("2 Jan")
		if e.Country != "" {
			meta += " · " + e.Country
		}
		if average != "" {
			meta += " · rated " + average + " of 4"
		}
		if words := RecommendationLabel(e.Recommendation); words != "" {
			meta += " · " + words
		}
		out.Latest = append(out.Latest, &screensv1.PageDataRow{Label: label, Meta: meta, Value: state, Tone: tone})
	}
	out.Count = len(list)
	if rated > 0 {
		out.Average = pyStr1(pyRound1(sum / float64(rated)))
	}
	return out, nil
}

const homeObservations = 5
