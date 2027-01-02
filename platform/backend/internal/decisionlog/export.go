package decisionlog

import (
	"context"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

// ExportHeaders are the file's columns.
var ExportHeaders = []string{"When", "Decision", "Kind", "About", "Decided by (role)", "Reason", "Outcome"}

// ExportRows are the decisions the Decision Log page lists for p with no
// filter chosen but the longest window it offers: the people in p's reach
// only, and never the audit chain's own rows.
func (s *Service) ExportRows(ctx context.Context, p auth.Principal) ([][]string, error) {
	role, ok := rules.Roles[p.ActiveRole]
	if !ok || !role.Page {
		return nil, pagegate.ErrNotAvailable
	}
	if member, err := PartnerTeamMember(ctx, s.db, p, rules.PartnerTeamMembers); err != nil {
		return nil, err
	} else if member == TeamMember {
		return nil, pagegate.ErrNotAvailable
	}
	decisions, err := s.decisions(ctx, p, role.Reach, rules.MaxDays, "", "")
	if err != nil {
		return nil, err
	}
	out := make([][]string, 0, len(decisions))
	for _, d := range decisions {
		outcome := "Made"
		if !d.Success {
			outcome = "Refused"
		}
		out = append(out, []string{d.At.In(zone).Format("2006-01-02 15:04"), label(d.Action), groupFor(d.Action), detail(d), d.ActorRole, d.Reason, outcome})
	}
	return out, nil
}
