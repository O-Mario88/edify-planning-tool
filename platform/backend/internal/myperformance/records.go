package myperformance

// What the page draws only with the existing application absent, whose own
// page answers these readers otherwise: the guidance an officer was sent,
// the conversation records and amendments, and a contract over one page.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

const (
	inboxTitle = "Guidance from your Programme Lead"
	// inboxLimit is INBOX_LIMIT: what still waits is all shown, then the
	// newest answered up to this many.
	inboxLimit = 25
	pageParam  = "my_performance_distributed_rows_page"
	noRecords  = "No conversation snapshots yet."
)

type guidanceRow struct {
	id, title, author, priority, milestone string
	issued                                 time.Time
	review, acknowledged                   *time.Time
}

// inbox is guidance_inbox_panel for an officer with guidance.
func (s *Service) inbox(ctx context.Context, p auth.Principal) ([]*screensv1.PageBlock, error) {
	rows, err := s.db.Query(ctx, `
SELECT g.id, g.title, COALESCE(NULLIF(u.name, ''), 'Your Programme Lead'), COALESCE(sp.title, ''), COALESCE(m.title, ''),
       g.issued_at, g.review_on, r.acknowledged_at
  FROM cce_team_guidance_receipt r JOIN cce_team_guidance g ON g.id = r.guidance_id
  LEFT JOIN "user" u ON u.id = g.author_id LEFT JOIN hr_strategic_priority sp ON sp.id = g.priority_id
  LEFT JOIN hr_priority_milestone m ON m.id = g.milestone_id
 WHERE (r.recipient_user_id = $1 OR r.recipient_staff_id = $2) AND g.issued_at IS NOT NULL AND g.withdrawn_at IS NULL
 ORDER BY r.acknowledged_at IS NOT NULL, g.issued_at DESC LIMIT 200`, p.UserID, p.StaffProfileID)
	if err != nil {
		return nil, fmt.Errorf("myperformance: reading the guidance: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (guidanceRow, error) {
		var g guidanceRow
		err := row.Scan(&g.id, &g.title, &g.author, &g.priority, &g.milestone, &g.issued, &g.review, &g.acknowledged)
		return g, err
	})
	if err != nil {
		return nil, fmt.Errorf("myperformance: reading the guidance: %w", err)
	}
	if len(list) == 0 {
		return guidance(), nil
	}
	return inboxBlocks(list, s.now().In(zone)), nil
}

func inboxBlocks(list []guidanceRow, now time.Time) []*screensv1.PageBlock {
	waiting := 0
	for _, g := range list {
		if g.acknowledged == nil {
			waiting++
		}
	}
	summary := fmt.Sprintf("%d received · nothing waiting", len(list))
	if waiting > 0 {
		summary = fmt.Sprintf("%d waiting for your acknowledgement", waiting)
	}
	t := &screensv1.PageTable{}
	for _, label := range []string{"Guidance", "From", "Priority served", "Issued", "Review on", "State", "Actions"} {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: label})
	}
	shown := list[:min(len(list), max(inboxLimit, waiting))]
	for _, g := range shown {
		state, tone, action := "Awaiting your acknowledgement", "warning", "Acknowledge"
		review := ""
		if g.review != nil {
			review = day(*g.review)
			if g.review.Format(time.DateOnly) <= now.Format(time.DateOnly) {
				tone = "danger"
			}
		}
		if g.acknowledged != nil {
			state, tone, action = "Acknowledged "+day(g.acknowledged.In(zone)), "success", "Open"
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			{Text: g.title, Strong: true}, {Text: g.author}, {Text: strings.Join(nonEmpty(g.priority, g.milestone), " · ")},
			{Text: day(g.issued.In(zone))}, {Text: review}, {Text: state, Tone: tone},
			{Actions: []*screensv1.PageAction{{Key: "button", Label: action, Enabled: true, Drawer: true,
				Href: "/priorities/guidance/" + g.id + "/acknowledge"}}},
		}})
	}
	if hidden := len(list) - len(shown); hidden > 0 {
		t.Footnote = fmt.Sprintf("%d older acknowledged not shown.", hidden)
	}
	return []*screensv1.PageBlock{panel(inboxTitle, summary), {Kind: &screensv1.PageBlock_Table{Table: t}}}
}

func day(t time.Time) string { return t.Format("2 Jan 2006") }

// viewRecord opens a window's conversation record.
const viewRecord = "View record"

func line(words string) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: words}}
}

// records is the Conversation records and amendments list.
func (s *Service) records(ctx context.Context, reviewID string) ([]*screensv1.PagePanelItem, error) {
	rows, err := s.db.Query(ctx, `SELECT "window", taken_at FROM hr_performance_snapshot WHERE review_id = $1 ORDER BY taken_at`, reviewID)
	if err != nil {
		return nil, fmt.Errorf("myperformance: reading the conversation records: %w", err)
	}
	lines, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*screensv1.PagePanelItem, error) {
		var window string
		var taken time.Time
		err := row.Scan(&window, &taken)
		item := line(labelOf(rules.WindowLabels, window) + " · " + day(taken.In(zone)) + " · " + viewRecord)
		item.TextLinks = []*screensv1.PageLink{{Text: viewRecord, Href: "/performance-conversation/" + reviewID + "/document/" + window}}
		return item, err
	})
	if err != nil {
		return nil, fmt.Errorf("myperformance: reading the conversation records: %w", err)
	}
	if len(lines) == 0 {
		lines = append(lines, line(noRecords))
	}
	rows, err = s.db.Query(ctx, `SELECT COALESCE(pr.outcome_statement, ''), COALESCE(a.reason, ''), COALESCE(a.status, ''), a.created_at
  FROM hr_priority_amendment a JOIN hr_performance_priority pr ON pr.id = a.priority_id
 WHERE pr.review_id = $1 ORDER BY a.created_at DESC LIMIT 20`, reviewID)
	if err != nil {
		return nil, fmt.Errorf("myperformance: reading the amendments: %w", err)
	}
	amended, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*screensv1.PagePanelItem, error) {
		var outcome, reason, status string
		var asked time.Time
		err := row.Scan(&outcome, &reason, &status, &asked)
		if status != "" {
			status = strings.ToUpper(status[:1]) + status[1:]
		}
		return line(strings.Join(nonEmpty(outcome, reason, status, day(asked.In(zone))), " · ")), err
	})
	if err != nil {
		return nil, fmt.Errorf("myperformance: reading the amendments: %w", err)
	}
	return append(lines, amended...), nil
}
