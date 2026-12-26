package admindesk

import (
	"context"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/accounts"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/adminusers"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
)

// The User Management page's row actions: an account opened or closed, and
// a partner organisation added by mistake deleted (admin_user_detail_view,
// partners.services.purge_partner). A partner is activated and deactivated
// by its own page's save (internal/partnerprofile).

// Accounts opens, changes and closes accounts (internal/accounts).
type Accounts interface {
	SetStatusInTx(ctx context.Context, tx pgx.Tx, principal auth.Principal, id, status string) error
	UpdateInTx(ctx context.Context, tx pgx.Tx, principal auth.Principal, id string, in accounts.Changes) (settle func(), err error)
	ResendInvitation(ctx context.Context, principal auth.Principal, id string) (link string, err error)
	Unlock(ctx context.Context, principal auth.Principal, id string) error
	Delete(ctx context.Context, principal auth.Principal, id string) error
	StaffChanged()
}

const noAccount = "User not found."

func (s *Service) peopleRoutes(of routeOf) []desk.Route {
	const user = adminusers.Path + "/([^/]+)"
	return append(s.accountRoutes(of), []desk.Route{
		of(user+"/activate", adminusers.Path, s.activateDrawer, s.activate),
		of(user+"/deactivate", adminusers.Path, s.deactivateDrawer, s.deactivate),
		of(adminusers.PartnersPath+"/([^/]+)/delete", adminusers.Path, s.purgeDrawer, s.purge),
	}...)
}

type login struct {
	Name, Email string
	Active      bool
}

func loginOf(c *desk.Call) (login, error) {
	rows, err := desk.Rows[login](c, `SELECT COALESCE(name, ''), COALESCE(email, ''), is_active FROM "user" WHERE id = $1 AND deleted_at IS NULL`, c.Args[0])
	if err != nil {
		return login{}, err
	}
	if len(rows) == 0 {
		return login{}, desk.Refuse(noAccount)
	}
	return rows[0], nil
}

func (s *Service) activateDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	u, err := loginOf(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Activate "+u.Name, u.Email, "Activate", desk.Line("They can sign in again, with the roles and work they had.")), nil
}

func (s *Service) activate(c *desk.Call) (desk.Answer, error) {
	return s.stand(c, "active", "activated")
}

func (s *Service) deactivateDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	u, err := loginOf(c)
	if err != nil {
		return nil, err
	}
	if c.Args[0] == c.Person.UserID {
		return nil, desk.Refuse(ownAccount)
	}
	return desk.Form("Deactivate "+u.Name, u.Email, "Deactivate",
		desk.Line("They are signed out everywhere and cannot sign in until the account is activated again. Their work and history stay.")), nil
}

const ownAccount = "You cannot deactivate the account you are signed in with."

func (s *Service) deactivate(c *desk.Call) (desk.Answer, error) {
	if c.Args[0] == c.Person.UserID {
		return desk.Answer{}, desk.Refuse(ownAccount)
	}
	return s.stand(c, "disabled", "deactivated")
}

func (s *Service) stand(c *desk.Call, status, did string) (desk.Answer, error) {
	u, err := loginOf(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := s.Accounts.SetStatusInTx(c, c.Tx(), c.Person, c.Args[0], status); err != nil {
		return desk.Answer{}, refusal(err)
	}
	return desk.Answer{Message: "User '" + u.Name + "' " + did + "."}, nil
}

// organisation is a partner and what a permanent delete would take with it.
type organisation struct {
	Name, Email, Login             string
	Assignments, Activities, Holds int64
}

func organisationOf(c *desk.Call) (organisation, error) {
	// An assignment to a project, money allowed to the partner and a line it
	// was costed on are history too.
	rows, err := desk.Rows[organisation](c, `SELECT p.name, COALESCE(p.email, ''), COALESCE(p.user_id, ''),
  (SELECT count(*) FROM partner_assignment x WHERE x.partner_id = p.id) + (SELECT count(*) FROM project_partner_assignment x WHERE x.partner_id = p.id),
  (SELECT count(*) FROM activity a WHERE a.assigned_partner_id = p.id),
  (SELECT count(*) FROM partner_hold x WHERE x.partner_id = p.id)
 FROM partner p WHERE p.id = $1`, c.Args[0])
	if err != nil {
		return organisation{}, err
	}
	if len(rows) == 0 {
		return organisation{}, desk.Refuse("Partner organisation not found.")
	}
	return rows[0], nil
}

func (o organisation) worked() bool { return o.Assignments+o.Activities+o.Holds > 0 }

func (s *Service) purgeDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	o, err := organisationOf(c)
	if err != nil {
		return nil, err
	}
	title := "Delete " + o.Name + "?"
	if o.worked() {
		return desk.Informs(title, "", desk.Line("This organisation has assignments or activities on record, so it cannot be deleted. That history is the audit trail. Deactivate it instead; the record stays.")), nil
	}
	return desk.Form(title, "", "Delete Permanently",
		desk.Note("The organisation and its roster are removed for good. This cannot be undone.", "danger")), nil
}

func (s *Service) purge(c *desk.Call) (desk.Answer, error) {
	o, err := organisationOf(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if o.worked() {
		return desk.Answer{}, desk.Refuse("'%s' has history: %d assignment(s), %d activity(ies), %d hold(s). Deactivate it instead; the record stays for the audit trail.",
			o.Name, o.Assignments, o.Activities, o.Holds)
	}
	if err := audit(c, "partner.purged", "partner", c.Args[0], "", map[string]any{"id": c.Args[0], "name": o.Name, "email": orNil(o.Email), "linkedUserId": orNil(o.Login)}); err != nil {
		return desk.Answer{}, err
	}
	var gone bool
	if _, err := c.One(`SELECT gateway_partner_profile.purge($1)`, []any{c.Args[0]}, &gone); err != nil {
		return desk.Answer{}, err
	}
	if !gone {
		return desk.Answer{}, desk.Refuse("'%s' has history. Deactivate it instead; the record stays for the audit trail.", o.Name)
	}
	return desk.Answer{Message: "Partner organisation '" + o.Name + "' deleted permanently.", Redirect: adminusers.Path}, nil
}

func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}
