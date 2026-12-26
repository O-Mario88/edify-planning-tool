package adminusers

// One user's page (extended_views.admin_user_detail_view and
// pages/admin/user_detail.html): the account's details, roles and districts,
// the people it manages, and its lifecycle. Its saves are internal/admindesk's
// (account.go); its Reset password drawer is password.go's.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teams"
)

// The page's forms.
const (
	ProfileForm = "edit"
	TeamForm    = "configure_managed_people"
)

// ProfilePath matches one user's page.
const ProfilePath = Path + "/([A-Za-z0-9]{1,30})"

var profilePath = regexp.MustCompile("^" + ProfilePath + "/?$")

// PartnerRoles are the roles a partner's login may hold.
var PartnerRoles = []string{"PartnerAdmin", "PartnerFieldOfficer"}

// PartnerLogin says whether a role signs in for a partner organisation.
func PartnerLogin(role string) bool { return partnerLoginRoles[role] }

// RoleChoices are the roles an account working in this role may be given: a
// partner's login stays a partner's.
func RoleChoices(role string) []string {
	if PartnerLogin(role) {
		return PartnerRoles
	}
	return rules.FilterRoles
}

// Placeholder says whether an address is the one a school upload gives a
// person it did not know.
func Placeholder(email string) bool {
	return strings.Contains(email, "pending.") && strings.Contains(email, "@edify.org")
}

// Teams reads who a manager manages (internal/teams).
type Teams interface {
	Team(ctx context.Context, principal auth.Principal, userID string) (teams.ManagedTeam, error)
}

// WithTeams makes one user's page this service's, with the people they manage.
func (s *Service) WithTeams(t Teams, now func() time.Time) *Service {
	s.teams, s.now = t, now
	return s
}

type member struct {
	id, name, email, phone, role, status string
	roles                                []string
	active, mustChange, locked           bool
	failed                               int
	primary                              string
	districts                            []string
}

func (s *Service) account(ctx context.Context, id string) (member, error) {
	a := member{id: id}
	err := s.db.QueryRow(ctx, `
SELECT COALESCE(u.name, ''), COALESCE(u.email, ''), COALESCE(u.phone, ''), COALESCE(u.active_role, ''), COALESCE(u.status, ''),
  COALESCE(u.roles, '{}'), u.is_active, u.must_change_password, u.lockout_escalated OR COALESCE(u.locked_until > $2, false),
  COALESCE(u.failed_login_count, 0), COALESCE(sp.primary_district_id, ''),
  COALESCE((SELECT array_agg(g.district_id) FROM staff_geography_assignment g WHERE g.staff_id = sp.id AND g.district_id IS NOT NULL), '{}')
FROM "user" u LEFT JOIN staff_profile sp ON sp.user_id = u.id
WHERE u.id = $1 AND u.deleted_at IS NULL`, id, s.now()).Scan(&a.name, &a.email, &a.phone, &a.role, &a.status, &a.roles, &a.active,
		&a.mustChange, &a.locked, &a.failed, &a.primary, &a.districts)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, pagegate.ErrNotAvailable
	}
	if err != nil {
		return a, fmt.Errorf("adminusers: the account: %w", err)
	}
	return a, nil
}

func (s *Service) profile(ctx context.Context, p auth.Principal, id string) (*screensv1.GetPageResponse, error) {
	if !pageaccess.CanOpen(p.ActiveRole, false, Path) || p.ActiveRole != "Admin" {
		return nil, pagegate.ErrNotAvailable
	}
	a, err := s.account(ctx, id)
	if err != nil {
		return nil, err
	}
	partner := PartnerLogin(a.role)
	at := Path + "/" + a.id
	header := &screensv1.PageHeader{BackLabel: "User Management", BackHref: Path, Eyebrow: "Administration", Title: a.name,
		Description: "Configure roles, reporting teams, credentials, and account lifecycle status.",
		Badges:      []*screensv1.PageBadge{{Text: "Active", Tone: "success"}}, Actions: lifecycle(a, p.UserID, at)}
	if partner {
		header.Description = "Configure this partner login: its details, password, and account status."
	}
	if !a.active {
		header.Badges[0] = &screensv1.PageBadge{Text: "Inactive (" + statusText(a.status) + ")", Tone: "danger"}
	}
	var blocks []*screensv1.PageBlock
	if Placeholder(a.email) {
		blocks = append(blocks, pagedraw.Card("Action Required: Placeholder Email Profile", "",
			pagedraw.Text("This user profile was automatically created during a school upload. The email address is currently a placeholder. "+
				"You must edit it to their valid operational email address before sending the invitation.", "caution")))
	}
	if partner {
		card, err := s.organisation(ctx, a.id)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, card)
	}
	form, err := s.details(ctx, a, partner)
	if err != nil {
		return nil, err
	}
	blocks = append(blocks, form)
	team, err := s.managed(ctx, p, a)
	if err != nil {
		return nil, err
	}
	must := "No"
	if a.mustChange {
		must = "Yes"
	}
	password := []*screensv1.PagePanelItem{pagedraw.Facts("Failed Attempts", strconv.Itoa(a.failed), "Must Change Password", must)}
	if a.locked {
		password = append([]*screensv1.PagePanelItem{pagedraw.Text("This account is locked.", "danger")}, password...)
	}
	blocks = append(append(blocks, team...),
		pagedraw.Card("Account Lifecycle", "", pagedraw.Facts("Current Status", statusText(a.status), "Primary Role", a.role, "Member ID", a.id)),
		pagedraw.Card("Password Management", "User will be required to change a new password on their next login.", password...))
	return pagedraw.Page(at, header, blocks...), nil
}

func statusText(status string) string {
	return desk.Upper1(strings.ReplaceAll(status, "_", " "))
}

// lifecycle is what can be done to the account now.
func lifecycle(a member, reader, at string) []*screensv1.PageAction {
	var out []*screensv1.PageAction
	if a.status == "pending_invited" {
		out = append(out, desk.Button("Send Invitation Link", at+"/invite", true))
	}
	if a.locked {
		out = append(out, desk.Button("Unlock Account", at+"/unlock", true))
	}
	out = append(out, desk.Button("Reset Password", at+"?drawer=password", false))
	if a.id == reader {
		return out
	}
	if a.active {
		out = append(out, desk.Button("Deactivate User Account", at+"/deactivate", false))
	} else {
		out = append(out, desk.Button("Activate User Account", at+"/activate", false))
	}
	return append(out, desk.Button("Delete User", at+"/delete", false))
}

func (s *Service) organisation(ctx context.Context, id string) (*screensv1.PageBlock, error) {
	var partner, name string
	var active bool
	err := s.db.QueryRow(ctx, `SELECT id, name, active_status FROM (
  (SELECT id, name, active_status, 1 AS k FROM partner WHERE user_id = $1 ORDER BY id LIMIT 1)
  UNION ALL
  (SELECT p.id, p.name, p.active_status, 2 FROM partner p JOIN partner_member m ON m.partner_id = p.id WHERE m.user_id = $1 ORDER BY p.id LIMIT 1)
) x ORDER BY k LIMIT 1`, id).Scan(&partner, &name, &active)
	if errors.Is(err, pgx.ErrNoRows) {
		return pagedraw.Card("Partner login", "", pagedraw.Text("This partner account is not the login of any organisation yet. Link it from "+
			"Partner Organisations on User Management: Actions, then Set up login.", "caution"), pagedraw.Links("User Management", Path)), nil
	}
	if err != nil {
		return nil, fmt.Errorf("adminusers: the login's organisation: %w", err)
	}
	words := "Partner login for " + name
	if !active {
		words += " (the organisation is inactive)"
	}
	return pagedraw.Card("Partner login", "", pagedraw.Text(words+". Its people sign in with this account.", ""),
		pagedraw.Links(name, "/partners/"+partner)), nil
}

func (s *Service) details(ctx context.Context, a member, partner bool) (*screensv1.PageBlock, error) {
	roles := []*screensv1.DrawerOption{}
	for _, r := range RoleChoices(a.role) {
		roles = append(roles, &screensv1.DrawerOption{Value: r, Label: r})
	}
	others := slices.DeleteFunc(slices.Clone(a.roles), func(r string) bool { return r == a.role })
	items := []*screensv1.PageFormItem{
		pagedraw.Field(&screensv1.DrawerField{Name: "name", Label: "Full Name", Kind: "text", Required: true, Value: a.name}),
		pagedraw.Field(&screensv1.DrawerField{Name: "email", Label: "Email Address", Kind: "email", Required: true, Value: a.email}),
		pagedraw.Field(&screensv1.DrawerField{Name: "phone", Label: "Phone Number", Kind: "text", Value: a.phone, Placeholder: homecountry.DialCode + "..."}),
		pagedraw.Field(&screensv1.DrawerField{Name: "role", Label: "Primary Active Role", Kind: "select", Required: true, Value: a.role, Options: roles}),
		pagedraw.Field(&screensv1.DrawerField{Name: "additional_roles", Label: "Additional/Secondary Roles", Kind: "checklist",
			Value: strings.Join(others, ","), Options: withDetail(roles)}),
	}
	if !partner {
		districts, err := options(ctx, s.db, `SELECT id, COALESCE(name, ''), '' FROM district ORDER BY name`)
		if err != nil {
			return nil, err
		}
		secondary := slices.DeleteFunc(slices.Clone(a.districts), func(d string) bool { return d == a.primary })
		items = append(items,
			pagedraw.Field(&screensv1.DrawerField{Name: "primary_district", Label: "Primary District Assignment", Kind: "select", Value: a.primary,
				Help: "Staff visits here share daily transport and lunch.", Options: append([]*screensv1.DrawerOption{{Label: "None (HQ / Regional)"}}, districts...)}),
			pagedraw.Field(&screensv1.DrawerField{Name: "additional_districts", Label: "Secondary District Assignments", Kind: "checklist",
				Value: strings.Join(secondary, ","), Help: "Staff visits here share transport, breakfast, lunch, dinner and accommodation.",
				Options: withDetail(districts)}))
	}
	return pagedraw.Form(&screensv1.PageForm{Title: "Profile Details", Key: ProfileForm, SubmitLabel: "Save Profile Updates", Items: items}), nil
}

// managed is People Managed: a list for a Country Director, whose team is
// automatic, and a form for the other managers.
func (s *Service) managed(ctx context.Context, p auth.Principal, a member) ([]*screensv1.PageBlock, error) {
	team, err := s.teams.Team(ctx, p, a.id)
	var refused *teams.Refused
	if errors.As(err, &refused) {
		// No staff profile yet: there is no one it could manage.
		return nil, nil
	}
	if err != nil || team.Role == "" {
		return nil, err
	}
	const title = "People Managed"
	if team.Automatic {
		table := pagedraw.Table(title, "No PL, IA, Accountant, or CCEO profiles are available in "+team.Country+" yet.", "Name", "Role", "Email", "How")
		table.Subtitle = "Country Directors automatically manage every PL, IA, Accountant, and CCEO in " + team.Country + "."
		for _, m := range team.People {
			table.Rows = append(table.Rows, pagedraw.Row(m.Name, m.ActiveRole, m.Email, "Automatic"))
		}
		return []*screensv1.PageBlock{pagedraw.Block(table)}, nil
	}
	if len(team.People) == 0 {
		return []*screensv1.PageBlock{pagedraw.Card(title, "", pagedraw.Text("No eligible staff are available in "+team.Country+
			". Create or update same-country staff profiles first.", ""))}, nil
	}
	text := "Choose the same-country staff members managed by " + a.name + " in their " + team.Role +
		" role. Selections add management oversight without changing each person's direct reporting line."
	if team.Role == "Program Lead" {
		text = "Choose the CCEOs who report to " + a.name + ". These assignments control team dashboards, targets, approvals, and planning scope. " +
			"Selecting a CCEO who reports to another Program Lead will move that reporting line to " + a.name + "."
	}
	var ticked []string
	choices := []*screensv1.DrawerOption{}
	for _, m := range team.People {
		detail := m.ActiveRole + " · " + m.Email
		if m.OtherManager != "" {
			detail += " · Currently reports to " + m.OtherManager + "; selecting will reassign"
		}
		choices = append(choices, &screensv1.DrawerOption{Value: m.StaffID, Label: m.Name, Detail: detail})
		if m.Assigned {
			ticked = append(ticked, m.StaffID)
		}
	}
	return []*screensv1.PageBlock{pagedraw.Form(&screensv1.PageForm{Title: title + " (" + strconv.Itoa(len(ticked)) + ")", Text: text, Key: TeamForm,
		SubmitLabel: "Save managed people", Items: []*screensv1.PageFormItem{pagedraw.Field(&screensv1.DrawerField{Name: "managed_staff_ids",
			Label: team.Country + " staff", Kind: "checklist", Value: strings.Join(ticked, ","), Options: choices})}})}, nil
}
