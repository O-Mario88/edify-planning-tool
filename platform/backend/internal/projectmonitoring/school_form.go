package projectmonitoring

import (
	"context"
	"errors"
	"fmt"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolplanning"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const noCoordinator = "Not assigned"

// WorkLine is one piece of project work in the drawer, with the Project
// Coordinator's doors on it.
type WorkLine struct {
	Title, Detail, Status string
	ResolveURL            string
	WithdrawURL           string
}

// SchoolForm is the row's View drawer (monitoring_school_drawer.html).
type SchoolForm struct {
	School, Subtitle, Status, AddedBy, Coordinator string
	AddedFor, Impact                               string
	Focus                                          []string
	Controls                                       bool
	// Date is the row's activity day, or what it waits for; Work every piece
	// at the school, and Cancelled whether what was planned was called off.
	Date      string
	Work      []WorkLine
	Cancelled bool
}

func workLines(list []*workLine, controls bool) []WorkLine {
	out := []WorkLine{}
	for _, l := range list {
		line := WorkLine{Title: first(l.purpose, "Project work"), Status: rules.RowStatusLabels[l.status]}
		if l.training != "" {
			line.Title += " · " + l.training
		}
		line.Detail = "Staff"
		if l.byPartner {
			line.Detail = "Partner"
		}
		if l.deliveredBy != "" {
			line.Detail += ": " + l.deliveredBy
		}
		if l.intervention != "" {
			line.Detail += " · " + l.intervention
		}
		switch {
		case l.day != nil:
			line.Detail += " · " + dayLabel(*l.day)
		case l.status == "awaiting_partner":
			line.Detail += " · " + rules.Work.AwaitingScheduling
		default:
			line.Detail += " · No date"
		}
		if controls && l.resolve != "" {
			line.ResolveURL = ResolvePath + "?handover=" + url.QueryEscape(l.resolve)
		}
		if controls && l.withdraw != "" {
			line.WithdrawURL = WithdrawPath + "?handover=" + url.QueryEscape(l.withdraw)
		}
		out = append(out, line)
	}
	return out
}

// focusLine is one Focus SSA line of the drawer.
func focusLine(f focus) string {
	line := f.Label + ": –"
	if f.Baseline != nil {
		line = f.Label + ": " + floatStr(*f.Baseline)
	}
	if f.Latest == nil {
		return line + " · no confirmed follow-up yet"
	}
	line += " → " + floatStr(*f.Latest)
	if change := f.change(); change != nil {
		sign := ""
		if *change > 0 {
			sign = "+"
		}
		line += " (" + sign + floatStr(*change) + ")"
	}
	return line
}

func schoolFormOf(r schoolRow, projectName, coordinator string, controls bool) SchoolForm {
	subtitle := projectName + " · " + r.e.SchoolCode
	if r.e.District != "" {
		subtitle += " · " + r.e.District
	}
	form := SchoolForm{
		School:      r.e.SchoolName,
		Subtitle:    subtitle,
		Status:      r.site.rowStatus(),
		AddedBy:     r.AddedBy + " · " + dayLabel(r.e.enrolledOn()),
		Coordinator: coordinator,
		Impact:      r.ImpactLabel,
		Controls:    controls,
		Date:        "—",
		Work:        workLines(r.site.lines, controls),
		Cancelled:   r.site.state == "cancelled",
	}
	switch {
	case r.site.day != nil:
		form.Date = dayLabel(*r.site.day)
	case r.site.awaitingDate:
		form.Date = rules.Work.AwaitingScheduling
	}
	parts := []string{}
	for _, part := range []string{r.Purpose, r.Intervention} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	if len(parts) > 0 {
		form.AddedFor = "Added for " + strings.Join(parts, " · ") + "."
	}
	for _, f := range r.Focus {
		form.Focus = append(form.Focus, focusLine(f))
	}
	return form
}

// SchoolDrawer is monitoring.find_school_row through the page's own lens: nil
// when this reader's page would not show the school.
func (s *Service) SchoolDrawer(ctx context.Context, p auth.Principal, enrolmentID, fy string) (*SchoolForm, error) {
	var projectID string
	err := s.db.QueryRow(ctx, `SELECT project_id FROM project_school_assignment WHERE id = $1`, enrolmentID).Scan(&projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("projectmonitoring: reading the enrolment: %w", err)
	}
	now := s.now()
	scope, err := schooldirectory.ResolveScope(ctx, s.db, p, now)
	if err != nil {
		return nil, err
	}
	l := lensFor(p)
	readable, err := projectsFor(ctx, s.db, l, scope)
	if err != nil {
		return nil, err
	}
	var chosen []project
	for _, pr := range readable {
		if pr.ID == projectID {
			chosen = []project{pr}
		}
	}
	if len(chosen) == 0 {
		return nil, nil
	}
	// _monitoring_fy: the year asked for, if the selector offers it.
	options := schooldirectory.FYOptions(now)
	if !in(options, fy) {
		fy = schooldirectory.OperationalFY(now)
	}
	op, _ := strconv.Atoi(schooldirectory.OperationalFY(now))
	years, err := schoolplanning.Horizon(ctx, s.db, p.Country, fy, op, options, now)
	if err != nil {
		return nil, err
	}
	rows, err := s.projectRows(ctx, view{l: l, fy: fy, years: years, picks: map[string]string{}}, chosen, []string{projectID})
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		for _, school := range row.everyone {
			if school.e.ID != enrolmentID {
				continue
			}
			coordinator, err := s.coordinatorName(ctx, projectID)
			if err != nil {
				return nil, err
			}
			form := schoolFormOf(school, row.p.Name, coordinator, l.controls)
			return &form, nil
		}
	}
	return nil, nil
}

// coordinatorName is _coordinator_names for one project.
func (s *Service) coordinatorName(ctx context.Context, projectID string) (string, error) {
	var name *string
	err := s.db.QueryRow(ctx, `
SELECT u.name FROM project pr JOIN staff_profile sp ON sp.id = pr.manager_staff_id AND sp.deleted_at IS NULL
  LEFT JOIN "user" u ON u.id = sp.user_id
 WHERE pr.id = $1`, projectID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return noCoordinator, nil
	}
	if err != nil {
		return "", fmt.Errorf("projectmonitoring: reading the coordinator: %w", err)
	}
	if name == nil {
		return "", nil
	}
	return *name, nil
}
