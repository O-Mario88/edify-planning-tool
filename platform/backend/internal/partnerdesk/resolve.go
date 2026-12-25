package partnerdesk

import (
	"context"
	"errors"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
)

// What staff decide about work a Partner handed back (partner_return_
// resolve_drawer_view, project_monitoring_resolve_view and their submits),
// and the Project Coordinator's withdrawal of their project's partner work.

const (
	resolveGrant  = "partnerAssignment.resolveReturn"
	reassignGrant = "partnerAssignment.reassign"
	coordinator   = "ProjectCoordinator"

	notWaiting     = "This assignment is not in your scope, or is not waiting on a decision."
	notCoordinated = "That partner work is not in a project you coordinate."
	reassigned     = "reassigned"
)

// resolutions are PartnerAssignment.RESOLUTION_CHOICES.
var resolutions = desk.Choices{{reassigned, "Reassigned to another Partner"}, {"staff_delivery", "Staff will deliver the support"},
	{"support_closed", "Support no longer required"}}

// reach finds the hand-over the call names, when it is the reader's to see.
type reach func(c *desk.Call) (*partneroversight.Returned, error)

// inScope is Partner Oversight's own lens.
func (s *Service) inScope(c *desk.Call) (*partneroversight.Returned, error) {
	return s.Work.ReturnedInScope(c, c.Person, strings.TrimSpace(c.Query.Get("assignment_id")))
}

// coordinated is _coordinated_handover: project work, read by the Project
// Coordinator who runs the project.
func (s *Service) coordinated(c *desk.Call) (*partneroversight.Returned, error) {
	if !c.Is(coordinator) {
		return nil, nil
	}
	r, err := s.Work.ProjectHandover(c, strings.TrimSpace(c.Query.Get("handover")))
	if err != nil || r == nil {
		return nil, err
	}
	runs, err := s.Projects.Directs(c, c.Person, r.ProjectID)
	if err != nil || !runs {
		return nil, err
	}
	return r, nil
}

// directs is whether the reader decides about the hand-over: project work
// is its Project Coordinator's.
func (s *Service) directs(c *desk.Call, r *partneroversight.Returned) (bool, error) {
	if r.ProjectID == "" {
		return true, nil
	}
	return s.Projects.Directs(c, c.Person, r.ProjectID)
}

func (s *Service) resolveDrawer(find reach) func(*desk.Call) (*screensv1.PageDrawer, error) {
	return func(c *desk.Call) (*screensv1.PageDrawer, error) {
		r, err := find(c)
		if err != nil {
			return nil, err
		}
		var waiting bool
		if r != nil {
			if _, err := c.One(`SELECT status = $2 AND resolved_at IS NULL FROM partner_assignment WHERE id = $1`, []any{r.ID, returned}, &waiting); err != nil {
				return nil, err
			}
		}
		if !waiting || !c.May(resolveGrant) {
			return nil, desk.Refuse(notWaiting)
		}
		if ok, err := s.directs(c, r); err != nil {
			return nil, err
		} else if !ok {
			return desk.Form("Resolve return for "+r.School, "Returned by "+r.Partner, "",
				desk.Line("This school's work belongs to "+name(r.Project)+"."),
				desk.Line("Only its Project Coordinator decides what happens to work "+r.Partner+" returned. Follow it on Project Monitoring.")), nil
		}
		why := reasons.Label(r.Reason)
		if why == "" {
			why = "Returned"
		}
		owner := r.Owner
		if owner == "" {
			owner = "Unassigned"
		}
		items := []*desk.Item{desk.Facts("Reason", why, "Staff owner", owner+" — unchanged by this decision")}
		if r.Why != "" {
			items = append(items, desk.Line(r.Why))
		}
		offered := resolutions
		if !c.May(reassignGrant) {
			offered = resolutions[1:]
		}
		items = append(items, desk.Select("resolution", "What happens next", "", true, offered.Options("Choose what happens…")))
		if c.May(reassignGrant) {
			partners, err := s.Work.ReplacementPartners(c, r.PartnerID)
			if err != nil {
				return nil, err
			}
			pick := desk.Select("partner_id", "Partner", "", false, partners)
			pick.GetField().Help = "The same support, slot and school. No cost exists until the new Partner schedules."
			pick.ShowWhen = []*screensv1.DrawerCondition{{Field: "resolution", Values: []string{reassigned}}}
			items = append(items, pick)
		}
		items = append(items, desk.Field(&desk.F{Name: "note", Label: "Note (optional)", Kind: "textarea"}))
		return desk.Form("Resolve return for "+r.School, "Returned by "+r.Partner, "Record decision", items...), nil
	}
}

func name(project string) string {
	if project == "" {
		return "a Special Project"
	}
	return project
}

func (s *Service) resolve(find reach) func(*desk.Call) (desk.Answer, error) {
	return func(c *desk.Call) (desk.Answer, error) {
		decision, note := c.Values.Text("resolution"), c.Values.Text("note")
		switch {
		case !resolutions.Has(decision):
			return desk.Answer{}, desk.Refuse("Choose what happens to this returned work.")
		case !c.May(resolveGrant):
			return desk.Answer{}, desk.Refuse("You do not have permission to resolve returned work.")
		case decision == reassigned && !c.May(reassignGrant):
			return desk.Answer{}, desk.Refuse("You do not have permission to reassign Partner work.")
		}
		r, err := find(c)
		if err != nil {
			return desk.Answer{}, err
		}
		if r == nil {
			if c.Is(coordinator) {
				return desk.Answer{}, desk.Refuse(notCoordinated)
			}
			return desk.Answer{}, desk.Refuse("Assignment not found.")
		}
		if ok, err := s.directs(c, r); err != nil {
			return desk.Answer{}, err
		} else if !ok {
			return desk.Answer{}, desk.Refuse("This school's work belongs to %s. Only its Project Coordinator can decide what happens to work its Partner returned.", name(r.Project))
		}
		var status, school, partner string
		var decided *time.Time
		if _, err := c.One(`SELECT status, COALESCE(school_id, ''), COALESCE(partner_id, ''), resolved_at FROM partner_assignment WHERE id = $1 FOR UPDATE`,
			[]any{r.ID}, &status, &school, &partner, &decided); err != nil {
			return desk.Answer{}, err
		}
		done := desk.Answer{Message: "Decision recorded."}
		switch {
		case c.Is(coordinator) && (status != returned || decided != nil):
			return desk.Answer{}, desk.Refuse("This work is not waiting on a decision: what happens next has already been recorded.")
		case status != returned:
			return desk.Answer{}, desk.Refuse("Only work a Partner has returned can be resolved here.")
		case decided != nil:
			return done, nil // already decided: a second tap changes nothing
		}
		var next *activities.Reassigned
		if decision == reassigned {
			next, err = s.Plans.ReassignReturned(c, c.Tx(), c.Person, r.ID, c.Values.Text("partner_id"), note)
			var no *activities.Refusal
			if errors.As(err, &no) {
				return desk.Answer{}, desk.Refuse("%s", no.Message)
			}
			if err != nil {
				return desk.Answer{}, err
			}
			done.Message = "Decision recorded — reassigned."
		}
		if _, err := c.Exec(`UPDATE partner_assignment SET resolution = $2, resolution_note = $3, resolved_at = $4, resolved_by = $5, updated_at = $4
WHERE id = $1`, r.ID, decision, note, c.Now, c.Person.UserID); err != nil {
			return desk.Answer{}, err
		}
		var made any
		if next != nil {
			made = next.ID
			c.AfterCommit(func(ctx context.Context) { s.Plans.AnnounceReassigned(ctx, c.Person, next, c.Origin) })
		}
		if err := c.Audit("partner.assignment_return_resolved", "PartnerAssignment", r.ID, map[string]any{"school_id": orNil(school),
			"partner_id": orNil(partner), "resolution": decision, "replacement_assignment_id": made}); err != nil {
			return desk.Answer{}, err
		}
		return done, c.Settle("partner_assignment_returned", "partner_assignment", r.ID)
	}
}

func orNil(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func (s *Service) withdrawDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	r, err := s.coordinated(c)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, desk.Refuse(notCoordinated)
	}
	return s.Work.CoordinatedWithdraw(c, c.Person, r)
}

func (s *Service) withdraw(c *desk.Call) (desk.Answer, error) {
	r, err := s.coordinated(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if r == nil {
		return desk.Answer{}, desk.Refuse(notCoordinated)
	}
	v := c.Values
	said, err := s.Work.CoordinatedWithdrawSave(c, c.Pool, s.Notices, c.Logger(), s.Plans, c.Person, r, partneroversight.WithdrawForm{
		AssignmentID: r.ID, ReasonCategory: v.Text("reason_category"), Explanation: v.Text("partner_facing_reason"),
		InternalNote: v.Text("internal_note"), Disposition: v.Text("disposition"), ReplacementPartnerID: v.Text("replacement_partner_id")})
	var no *partneroversight.SendError
	if errors.As(err, &no) {
		return desk.Answer{}, desk.Refuse("%s", no.Message)
	}
	return desk.Answer{Message: said}, err
}
