package admindesk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/accounts"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/adminusers"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teams"
)

// One user's page (internal/adminusers profile.go): its details and
// districts, the people they manage, the invitation, the lockout and the
// deletion (admin_user_detail_view).

// Teams replaces who a manager manages (internal/teams).
type Teams interface {
	ConfigureTeamInTx(ctx context.Context, tx pgx.Tx, principal auth.Principal, userID string, staffIDs []string, now time.Time) (teams.Configured, error)
}

func (s *Service) accountRoutes(of routeOf) []desk.Route {
	const user = adminusers.ProfilePath
	own := func(r desk.Route) desk.Route {
		r.Own = true
		return r
	}
	form := func(key string, save func(*desk.Call) (desk.Answer, error)) desk.Route {
		r := of(user, adminusers.Path, nil, save)
		r.Form = key
		return r
	}
	return []desk.Route{
		form(adminusers.ProfileForm, s.saveProfile),
		form(adminusers.TeamForm, s.saveTeam),
		own(of(user+"/invite", adminusers.Path, s.inviteDrawer, s.invite)),
		own(of(user+"/unlock", adminusers.Path, s.unlockDrawer, s.unlock)),
		own(of(user+"/delete", adminusers.Path, s.deleteDrawer, s.delete)),
	}
}

// refusal is an account or team rule's refusal, as the page says it.
func refusal(err error) error {
	var account *accounts.Refused
	if errors.As(err, &account) {
		return desk.Refuse("%s", account.Message)
	}
	var team *teams.Refused
	if errors.As(err, &team) {
		return desk.Refuse("%s", team.Message)
	}
	return err
}

func (s *Service) saveProfile(c *desk.Call) (desk.Answer, error) {
	id := c.Args[0]
	var was string
	if found, err := c.One(`SELECT COALESCE(active_role, '') FROM "user" WHERE id = $1 AND deleted_at IS NULL`, []any{id}, &was); err != nil {
		return desk.Answer{}, err
	} else if !found {
		return desk.Answer{}, desk.Refuse(noAccount)
	}
	name, role, phone := c.Values.Text("name"), c.Values.Text("role"), c.Values.Text("phone")
	if name == "" || c.Values.Text("email") == "" || role == "" {
		return desk.Answer{}, desk.Refuse("Name, email, and primary role are required.")
	}
	others := c.Values.List("additional_roles")
	for _, r := range append([]string{role}, others...) {
		if !slices.Contains(adminusers.RoleChoices(was), r) {
			return desk.Answer{}, desk.Refuse("%q is not a role this account can hold.", r)
		}
	}
	settle, err := s.Accounts.UpdateInTx(c, c.Tx(), c.Person, id, accounts.Changes{Name: name, Email: c.Values.Text("email"), Phone: &phone,
		Role: role, AdditionalRoles: others})
	if err != nil {
		return desk.Answer{}, refusal(err)
	}
	// A partner's login is not a member of staff: saving it gives it no
	// staff profile and no district.
	if !adminusers.PartnerLogin(role) {
		if err := saveDistricts(c, id, role); err != nil {
			return desk.Answer{}, err
		}
	}
	c.AfterCommit(func(context.Context) {
		settle()
		s.Accounts.StaffChanged()
	})
	return desk.Answer{Message: "User '" + name + "' updated successfully."}, nil
}

// saveDistricts keeps the person's home district and replaces the districts
// they work in. A region they hold is kept: the form does not show it.
func saveDistricts(c *desk.Call, user, role string) error {
	primary := c.Values.Text("primary_district")
	wanted := []string{}
	for _, d := range append([]string{primary}, c.Values.List("additional_districts")...) {
		if d != "" && !slices.Contains(wanted, d) {
			wanted = append(wanted, d)
		}
	}
	known, err := desk.Column[string](c, `SELECT id FROM district WHERE id = ANY($1)`, wanted)
	if err != nil {
		return err
	}
	if len(known) != len(wanted) {
		return desk.Refuse("One of the districts is no longer available. Open the page again and choose from the list.")
	}
	var home any
	if primary != "" {
		home = primary
	}
	var staff string
	found, err := c.One(`SELECT id FROM staff_profile WHERE user_id = $1 FOR UPDATE`, []any{user}, &staff)
	if err != nil {
		return err
	}
	if found {
		_, err = c.Exec(`UPDATE staff_profile SET primary_district_id = $2, title = $3, updated_at = $4 WHERE id = $1`, staff, home, role, c.Now)
	} else {
		staff = cuid.New()
		_, err = c.Exec(`INSERT INTO staff_profile (id, user_id, title, country, primary_district_id, onboarding_state, environment, source, created_at, updated_at)
VALUES ($1, $2, $3, '`+homecountry.SQLName+`', $4, 'pending', 'production', 'manual_upload', $5, $5)`, staff, user, role, home, c.Now)
	}
	if err != nil {
		return fmt.Errorf("admindesk: the staff profile: %w", err)
	}
	if _, err := c.Exec(`DELETE FROM staff_geography_assignment WHERE staff_id = $1 AND district_id IS NOT NULL AND NOT (district_id = ANY($2))`, staff, wanted); err != nil {
		return fmt.Errorf("admindesk: the districts left: %w", err)
	}
	held, err := desk.Column[string](c, `SELECT district_id FROM staff_geography_assignment WHERE staff_id = $1 AND district_id IS NOT NULL`, staff)
	if err != nil {
		return err
	}
	for _, d := range wanted {
		if slices.Contains(held, d) {
			continue
		}
		if _, err := c.Exec(`INSERT INTO staff_geography_assignment (id, staff_id, district_id, created_at, updated_at) VALUES ($1, $2, $3, $4, $4)`,
			cuid.New(), staff, d, c.Now); err != nil {
			return fmt.Errorf("admindesk: a district: %w", err)
		}
	}
	return nil
}

func (s *Service) saveTeam(c *desk.Call) (desk.Answer, error) {
	u, err := loginOf(c)
	if err != nil {
		return desk.Answer{}, err
	}
	profile, err := c.One(`SELECT id FROM staff_profile WHERE user_id = $1 AND deleted_at IS NULL`, []any{c.Args[0]}, new(string))
	if err != nil {
		return desk.Answer{}, err
	}
	if !profile {
		return desk.Answer{}, desk.Refuse("Save this user's profile before assigning managed people.")
	}
	done, err := s.Teams.ConfigureTeamInTx(c, c.Tx(), c.Person, c.Args[0], c.Values.List("managed_staff_ids"), c.Now)
	if err != nil {
		return desk.Answer{}, refusal(err)
	}
	c.AfterCommit(func(context.Context) { s.Accounts.StaffChanged() })
	people := "staff members"
	if done.Assigned == 1 {
		people = "staff member"
	}
	return desk.Answer{Message: fmt.Sprintf("%s's managed people were updated: %d %s assigned.", u.Name, done.Assigned, people)}, nil
}

const placeholderFirst = "Please update the placeholder email to a valid email address before sending the invitation."

func (s *Service) inviteDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	u, err := loginOf(c)
	if err != nil {
		return nil, err
	}
	if adminusers.Placeholder(strings.ToLower(u.Email)) {
		return desk.Informs("Send Invitation Link", u.Email, desk.Note(placeholderFirst, "warning")), nil
	}
	return desk.Form("Send Invitation Link", u.Name, "Send invitation",
		desk.Line("A one-time link to choose a password goes to "+u.Email+". Any earlier link stops working.")), nil
}

func (s *Service) invite(c *desk.Call) (desk.Answer, error) {
	u, err := loginOf(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if adminusers.Placeholder(strings.ToLower(u.Email)) {
		return desk.Answer{}, desk.Refuse(placeholderFirst)
	}
	link, err := s.Accounts.ResendInvitation(c, c.Person, c.Args[0])
	if err != nil {
		return desk.Answer{}, refusal(err)
	}
	if link != "" {
		// Nothing here can send mail: the Admin hands the link over.
		return desk.Answer{Message: "Email is not set up, so nothing was sent. Give " + u.Name + " this link: " + link}, nil
	}
	return desk.Answer{Message: "Invitation successfully sent to " + u.Email + "."}, nil
}

func (s *Service) unlockDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	u, err := loginOf(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Unlock "+u.Name, u.Email, "Unlock account", desk.Line("They can try to sign in again now, with the password they have.")), nil
}

func (s *Service) unlock(c *desk.Call) (desk.Answer, error) {
	u, err := loginOf(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := s.Accounts.Unlock(c, c.Person, c.Args[0]); err != nil {
		return desk.Answer{}, refusal(err)
	}
	return desk.Answer{Message: "Account for '" + u.Name + "' has been unlocked."}, nil
}

func (s *Service) deleteDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	u, err := loginOf(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Delete "+u.Name+"?", u.Email, "Delete user",
		desk.Note("Deleting this user immediately revokes their access (account disabled, active sessions ended) and marks the profile as deleted. "+
			"History and audit logs are retained. You cannot delete yourself or the last active Admin.", "danger")), nil
}

func (s *Service) delete(c *desk.Call) (desk.Answer, error) {
	u, err := loginOf(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := s.Accounts.Delete(c, c.Person, c.Args[0]); err != nil {
		return desk.Answer{}, refusal(err)
	}
	return desk.Answer{Message: "User '" + u.Name + "' deleted. Their access has been revoked; history and audit logs are retained.",
		Redirect: adminusers.Path}, nil
}
