package partneroversight

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
)

// The Project Coordinator's decisions on the partner work of the projects
// they run (project_monitoring_withdraw_view and _resolve_view), and what a
// reader of Partner Oversight may decide of work handed back. The caller has
// checked who runs the project.

// planningAgain is what returning project work to planning reads: it goes
// back to the coordinator's own planning, not an officer's.
const planningAgain = "Return to Project Planning"

// Returned is a hand-over as the decision drawer draws it.
type Returned struct {
	ID, School, Partner, PartnerID, Reason, Why, Owner string
	ProjectID, Project                                 string
	it                                                 *item
}

func returnedOf(it *item) *Returned {
	return &Returned{ID: it.assignmentID, School: it.schoolName, Partner: it.partnerName, PartnerID: it.partnerID,
		Reason: it.returnReasonCategory, Why: it.returnReason, Owner: it.fieldOfficer, ProjectID: it.projectID, Project: it.projectName, it: it}
}

// ReturnedInScope is _partner_item_in_scope: the hand-over when the reader's
// own list on Partner Oversight holds it.
func (s *Service) ReturnedInScope(ctx context.Context, p auth.Principal, id string) (*Returned, error) {
	role, ok := rules.Roles[p.ActiveRole]
	if !ok || !pageaccess.CanOpen(p.ActiveRole, false, WithdrawPath) {
		return nil, nil
	}
	it, err := s.itemInScope(ctx, p, role.Lens, id, s.now())
	if err != nil || it == nil {
		return nil, err
	}
	r := returnedOf(it)
	if r.ProjectID != "" && r.Project == "" {
		if r.Project, err = s.projectNamed(ctx, it); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// ProjectHandover is a hand-over of project work, whoever reads it; nil when
// there is none or it carries no project.
func (s *Service) ProjectHandover(ctx context.Context, id string) (*Returned, error) {
	it, _, err := singleItem(ctx, s.db, id)
	if err != nil || it == nil || it.projectID == "" {
		return nil, err
	}
	return returnedOf(it), nil
}

// CoordinatedWithdraw draws the withdrawal of one hand-over for the Project
// Coordinator who runs its project.
func (s *Service) CoordinatedWithdraw(ctx context.Context, p auth.Principal, r *Returned) (*screensv1.PageDrawer, error) {
	d, err := s.withdrawDrawer(ctx, p, r.it, true)
	if err != nil {
		return nil, err
	}
	for _, i := range d.GetItems() {
		for _, o := range i.GetField().GetOptions() {
			if i.GetField().GetName() == "disposition" && o.GetValue() == returnToPlanning {
				o.Label = planningAgain
			}
		}
	}
	return d, nil
}

// CoordinatedWithdrawSave saves it.
func (s *Service) CoordinatedWithdrawSave(ctx context.Context, pool *pgxpool.Pool, notices *notificationcenter.Writer, logger *slog.Logger,
	recaller Recaller, p auth.Principal, r *Returned, f WithdrawForm) (string, error) {
	return s.withdrawWork(ctx, pool, notices, logger, recaller, p, r.it, f, s.now())
}

// ReplacementPartners are the active partners who may take the work on.
func (s *Service) ReplacementPartners(ctx context.Context, from string) ([]*screensv1.DrawerOption, error) {
	return s.replacements(ctx, from)
}
