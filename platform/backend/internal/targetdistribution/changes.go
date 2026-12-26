package targetdistribution

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// waitingChanges are the changes asked of approved figures and not yet
// decided (internal/targetdesk/amend.go): the leads' own teams', or the
// whole master's when leads is nil. The reader decides one unless they asked
// for it, and Impact Assessment alone decides a team's.
func (s *Service) waitingChanges(ctx context.Context, p auth.Principal, fy string, leads []string, base string, decides bool) ([]*screensv1.PageBlock, error) {
	rows, err := s.db.Query(ctx, `
SELECT x.id, x.kind, x.reason, x.requested_by, COALESCE(asker.name, ''), x.created_at, trim_scale(x.previous_target)::text, trim_scale(x.new_target)::text,
       m.title, COALESCE(m.target_unit, ''), a.allocated_to_type = 'team', COALESCE(holder.name, team.name, '')
FROM hr_milestone_allocation_amendment x
JOIN hr_milestone_allocation a ON a.id = x.allocation_id
JOIN hr_priority_milestone m ON m.id = a.milestone_id
JOIN hr_strategic_priority sp ON sp.id = m.priority_id
LEFT JOIN hr_milestone_allocation parent ON parent.id = a.parent_id
LEFT JOIN "user" asker ON asker.id = x.requested_by
LEFT JOIN staff_profile hp ON hp.id = a.employee_id LEFT JOIN "user" holder ON holder.id = hp.user_id
LEFT JOIN staff_profile tp ON tp.id = a.team_id LEFT JOIN "user" team ON team.id = tp.user_id
WHERE x.status = 'requested' AND sp.fy = $1 AND ($2::text[] IS NULL AND sp.country_id = $3 OR COALESCE(parent.team_id, a.team_id) = ANY($2))
ORDER BY x.created_at, x.id LIMIT 100`, fy, leads, country)
	if err != nil {
		return nil, fmt.Errorf("targetdistribution: reading the changes asked for: %w", err)
	}
	defer rows.Close()
	t := &screensv1.PageTable{Title: "Target changes waiting for a decision"}
	for _, label := range []string{"Milestone", "Holder", "Change", "Reason", "Asked by"} {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: label})
	}
	for rows.Next() {
		var id, kind, reason, askerID, asker, title, unit, holder string
		var was, now *string
		var asked = s.now()
		var team bool
		if err := rows.Scan(&id, &kind, &reason, &askerID, &asker, &asked, &was, &now, &title, &unit, &team, &holder); err != nil {
			return nil, fmt.Errorf("targetdistribution: reading a change: %w", err)
		}
		words := "Quarterly spread"
		if kind == "amendment" && was != nil && now != nil {
			words = strings.TrimSpace(*was + " → " + *now + " " + unit)
		}
		if team {
			holder += " (team)"
		}
		row := &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: title, Strong: true}, {Text: holder}, {Text: words}, {Text: reason},
			{Text: asker + " · " + asked.In(homecountry.Zone()).Format("2 Jan 2006")}}}
		if decides && askerID != p.UserID && (!team || leads == nil) {
			desk.Act(row, desk.Button("Decide", base+"/changes/"+url.PathEscape(id), true))
		}
		t.Rows = append(t.Rows, row)
	}
	if err := rows.Err(); err != nil || len(t.Rows) == 0 {
		return nil, err
	}
	return []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Table{Table: t}}}, nil
}
