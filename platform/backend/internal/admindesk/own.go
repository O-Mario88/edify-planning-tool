package admindesk

import (
	"context"
	"unicode/utf8"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/adminops"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/profilepage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/support"
)

// What every signed-in person saves on their own pages: their name and phone
// (staff_views._update_own_profile) and a problem they report
// (admin_ops.views.report_problem_view).

// Tickets raises a support ticket and tells the Admins.
type Tickets interface {
	Create(ctx context.Context, p auth.Principal, in support.CreateInput) (support.Ticket, error)
}

const (
	profileName  = 255
	profilePhone = 64
	ticketTitle  = 255
)

func (s *Service) ownRoutes() []desk.Route {
	return []desk.Route{
		{Path: profilepage.Path, Form: profilepage.Path, Save: saveProfile},
		{Path: adminops.ReportPath, Form: adminops.ReportPath, Own: true, Save: s.report},
	}
}

// saveProfile changes only the reader's own account: no person is read from
// what was sent.
func saveProfile(c *desk.Call) (desk.Answer, error) {
	name, phone := c.Values.Text("name"), c.Values.Text("phone")
	switch {
	case name == "":
		return desk.Answer{}, desk.Refuse("Your name cannot be empty.")
	case utf8.RuneCountInString(name) > profileName:
		return desk.Answer{}, desk.Refuse("Your name cannot be longer than %d characters.", profileName)
	case utf8.RuneCountInString(phone) > profilePhone:
		return desk.Answer{}, desk.Refuse("Your phone number cannot be longer than %d characters.", profilePhone)
	}
	var wasName, wasPhone string
	var noPhone bool
	found, err := c.One(`SELECT name, COALESCE(phone, ''), phone IS NULL FROM "user" WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`,
		[]any{c.Person.UserID}, &wasName, &wasPhone, &noPhone)
	if err != nil {
		return desk.Answer{}, err
	}
	if !found {
		return desk.Answer{}, desk.Refuse("Your account was not found.")
	}
	fields := []any{}
	if name != wasName {
		fields = append(fields, "name")
	}
	if phone != wasPhone || (phone == "" && !noPhone) {
		fields = append(fields, "phone")
	}
	if len(fields) == 0 {
		return desk.Answer{Message: "No changes to save."}, nil
	}
	if _, err := c.Tx().Exec(c, `UPDATE "user" SET name = $2, phone = NULLIF($3, ''), updated_at = $4 WHERE id = $1`,
		c.Person.UserID, name, phone, c.Now); err != nil {
		return desk.Answer{}, err
	}
	// Which details moved, not what they moved to: the audit trail cannot be
	// corrected, so it keeps no copy of a phone number.
	return desk.Answer{Message: "Your profile has been updated."},
		c.Audit("user.profile_self_updated", "user", c.Person.UserID, map[string]any{"fields": fields})
}

func (s *Service) report(c *desk.Call) (desk.Answer, error) {
	title := c.Values.Text("title")
	switch {
	case title == "":
		return desk.Answer{}, desk.Refuse("A short summary of the problem is required.")
	case utf8.RuneCountInString(title) > ticketTitle:
		return desk.Answer{}, desk.Refuse("Keep the summary to %d characters or fewer.", ticketTitle)
	}
	about := map[string]string{}
	if route := c.Query.Get("route"); route != "" && utf8.RuneCountInString(route) <= 255 {
		about["route"] = route
	}
	ticket, err := s.Tickets.Create(c, c.Person, support.CreateInput{Title: title, Category: c.Values.Text("category"),
		Description: c.Values.Text("description"), Urgency: c.Values.Text("urgency"), Context: about})
	if err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Thank you — " + ticket.Reference + " is with the platform team. You can follow its status here."}, nil
}
