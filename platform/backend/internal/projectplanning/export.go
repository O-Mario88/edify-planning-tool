package projectplanning

import (
	"context"
	"net/url"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// Export is special_projects_planning_view's CSV: every school the page's
// filters and tab leave, not only the page shown.
func (s *Service) Export(ctx context.Context, p auth.Principal, query url.Values) (string, []byte, bool, error) {
	if query.Get("export") != "csv" {
		return "", nil, true, workbook.BadRequest("Only a CSV export is offered here.")
	}
	if !pageaccess.CanOpen(p.ActiveRole, false, PagePath+"?export=csv") {
		return "", nil, true, pagegate.ErrNotAvailable
	}
	now := s.now()
	sc, err := schooldirectory.ResolveScope(ctx, s.db, p, now)
	if err != nil {
		return "", nil, true, err
	}
	list, err := projects(ctx, s.db, p, sc)
	if err != nil {
		return "", nil, true, err
	}
	rows := [][]workbook.Cell{workbook.Texts("School ID", "School", "Region", "District", "Project", "Project Type", "SSA Score",
		"Planning Readiness", "Weakest Intervention", "SSA Average", "Recommended Action", "Partner")}
	if len(list) > 0 {
		pg, ok, err := s.read(ctx, p, rules.Roles[p.ActiveRole], list, query, now, dayOf(now.In(zone)))
		if err != nil || !ok {
			return "", nil, err != nil, err
		}
		place := func(name string) string {
			if name == "" {
				return "—"
			}
			return name
		}
		for _, r := range pg.rows {
			average := workbook.Text("")
			if r.average != nil {
				average = workbook.Number(*r.average)
			}
			rows = append(rows, append(workbook.Texts(r.a.schoolCode, r.a.schoolName, place(r.a.region), place(r.a.district), r.a.projectName,
				projectTypeOf(r.a), r.baseline, r.readiness, weakestLabel(r.a)), average, workbook.Text(r.action), workbook.Text(r.partner)))
		}
	}
	body, err := workbook.CSV(rows...)
	return "special-project-planning.csv", body, true, err
}
