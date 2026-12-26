package coreschools

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
)

// planPath is one Core School's plan (core_school_detail_view). The pages
// beside it that are not a plan's are named in notPlans.
var (
	planPath = regexp.MustCompile(`^/core-schools/([A-Za-z0-9][A-Za-z0-9_-]*)/?$`)
	notPlans = map[string]bool{"oversight": true, "schedule-activity": true, "schedule-visit": true, "schedule-training": true,
		"assign-partner": true, "assessment": true, "strategy-playbook": true, "champions": true, "champion-candidates": true}
	slotOrder = map[string]int{"assessment": 0, "visit": 1, "training": 2}
	slotWords = map[string]string{"done": "Completed", "planned": "Planned", "open": "Not planned"}
	slotTones = map[string]string{"done": "good", "planned": "info", "open": "plain"}
)

func planOf(path string) string {
	m := planPath.FindStringSubmatch(path)
	if m == nil || notPlans[m[1]] {
		return ""
	}
	return m[1]
}

// planPage is the plan with each of its slots, for a reader whose schools
// include the plan's (the existing page asks only for the role).
func (s *Service) planPage(ctx context.Context, p auth.Principal, id string) (*screensv1.GetPageResponse, error) {
	path := Path + "/" + id
	if !pageaccess.CanOpen(p.ActiveRole, false, path) {
		return nil, pagegate.ErrNotAvailable
	}
	var status, code, school, name string
	err := s.db.QueryRow(ctx, `SELECT p.status, p.school_id, COALESCE(s.id, ''), COALESCE(s.name, '')
FROM core_plan p LEFT JOIN school s ON s.school_id = p.school_id AND s.deleted_at IS NULL WHERE p.id = $1`, id).Scan(&status, &code, &school, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, pagegate.ErrNotAvailable
	}
	if err != nil {
		return nil, fmt.Errorf("coreschools: reading the plan: %w", err)
	}
	if school == "" && p.ActiveRole != "Admin" {
		return nil, pagegate.ErrNotAvailable
	}
	if school != "" {
		scope, err := schooldirectory.ResolveScope(ctx, s.db, p, s.now())
		if err != nil {
			return nil, err
		}
		visible, err := schooldirectory.RecordVisible(ctx, s.db, p, scope, school, false)
		if err != nil {
			return nil, err
		}
		if !visible {
			return nil, pagegate.ErrNotAvailable
		}
	}
	rows, err := s.db.Query(ctx, `SELECT activity_type, sequence_number, status, COALESCE(scheduled_for, '') FROM core_activity_slot WHERE core_plan_id = $1`, id)
	if err != nil {
		return nil, fmt.Errorf("coreschools: reading the plan's slots: %w", err)
	}
	type dated struct {
		slot
		when string
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (d dated, err error) {
		return d, r.Scan(&d.kind, &d.seq, &d.status, &d.when)
	})
	if err != nil {
		return nil, fmt.Errorf("coreschools: reading the plan's slots: %w", err)
	}
	rank := func(d dated) int {
		if n, ok := slotOrder[d.kind]; ok {
			return n
		}
		return len(slotOrder)
	}
	sort.SliceStable(list, func(i, j int) bool {
		if a, b := rank(list[i]), rank(list[j]); a != b {
			return a < b
		}
		return list[i].seq < list[j].seq
	})
	slots := &screensv1.PageList{Title: "Activity Slots", Empty: "This plan has no activity slots yet."}
	for _, d := range list {
		m := marks([]slot{d.slot}, schoolprofile.GateRules().Core)[0]
		item := &screensv1.PageListItem{Title: m.label + " · " + desk.Upper1(d.kind),
			Badges: []*screensv1.PageBadge{{Text: slotWords[m.state], Tone: slotTones[m.state], Title: "Slot status: " + d.status}}}
		if d.when != "" {
			item.Lines = []string{d.when}
		}
		slots.Items = append(slots.Items, item)
	}
	plan := []*screensv1.PagePanelItem{pagedraw.Facts("Status", status, "School ID", code, "School", name)}
	return pagedraw.Page(path, &screensv1.PageHeader{BackLabel: "Core Schools", BackHref: Path, Title: "Core School Plan",
		Description: "Edify Operations · Core School Plan"},
		pagedraw.Card("Plan: "+id, "", plan...), &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: slots}}), nil
}
