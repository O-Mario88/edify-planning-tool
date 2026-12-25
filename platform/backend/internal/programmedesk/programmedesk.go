// Package programmedesk is the HR programmes' records opened from their
// registers (apps.frontend.views.hr_programme_views with the apps.hr services
// behind them): a vacancy decided, a candidate moved on and hired, an
// onboarding and a probation recorded, an offboarding closed, a safety
// incident, an employee-relations case and a recovery plan taken to their
// next step, a pulse survey closed, and a pay or compliance record updated.
// The forms that start each of these are internal/hrforms.
package programmedesk

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/accounts"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrforms"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrregister"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teams"
)

const (
	humanResources  = "HumanResources"
	countryDirector = "CountryDirector"
	hrOnly          = "Only HR may record this."

	onboardingPage = "/onboarding"
	statusClosed   = "closed"
	noteLength     = 5000
	shortNote      = 2000
)

// Accounts opens and closes accounts (internal/accounts).
type Accounts interface {
	CreateInTx(ctx context.Context, tx pgx.Tx, principal auth.Principal, in accounts.NewAccount) (userID, invitation string, err error)
	NotifyCreated(principal auth.Principal, name, email, invitation string) string
	StaffChanged()
	SetStatusInTx(ctx context.Context, tx pgx.Tx, principal auth.Principal, id, status string) error
}

// Teams gives a new account its supervisor (internal/teams).
type Teams interface {
	AssignSupervisorInTx(ctx context.Context, tx pgx.Tx, principal auth.Principal, userID, supervisorStaffID string, now time.Time) (teams.Reassigned, error)
}

// Service makes the saves.
type Service struct {
	Accounts Accounts
	Teams    Teams
	// Forms are the programmes' own forms, whose saves an update shares.
	Forms hrforms.Forms
}

// Routes are the package's drawers and saves.
func (s *Service) Routes() []desk.Route {
	of := func(page string, drawer func(*desk.Call) (*screensv1.PageDrawer, error), save func(*desk.Call) (desk.Answer, error)) desk.Route {
		// The forms that start a record have addresses of the same shape.
		return desk.Route{Path: page + "/([^/]+)", Gate: page,
			Drawer: func(c *desk.Call) (*screensv1.PageDrawer, error) {
				if starts(c) {
					return nil, desk.ErrPass
				}
				return drawer(c)
			},
			Save: func(c *desk.Call) (desk.Answer, error) {
				if starts(c) {
					return desk.Answer{}, desk.ErrPass
				}
				return save(c)
			}}
	}
	pay := of(hrforms.CompensationPath, s.payDrawer, s.savePay)
	evidence := of(hrforms.CompliancePath, s.evidenceDrawer, s.saveEvidence)
	for _, r := range []*desk.Route{&pay, &evidence} {
		r.Roles, r.Denied, r.Own = []string{humanResources, rbac.Admin}, hrOnly, true
	}
	return []desk.Route{
		of(hrforms.RecruitmentPath, s.vacancyDrawer, s.decideVacancy),
		of(hrforms.PipelinePath, s.applicationDrawer, s.moveApplication),
		of(onboardingPage, s.onboardingDrawer, s.recordOnboarding),
		of(hrforms.OffboardingPath, s.offboardingDrawer, s.closeOffboarding),
		of(hrforms.SafetyPath, s.incidentDrawer, s.moveIncident),
		of(hrforms.CasesPath, s.caseDrawer, s.moveCase),
		of(hrforms.PulsePath, s.surveyDrawer, s.closeSurvey),
		of(hrforms.RecoveryPath, s.planDrawer, s.recordPlan),
		pay, evidence,
	}
}

// starts is whether the address is a form of internal/hrforms.
func starts(c *desk.Call) bool { return desk.Among(c.Args[0], "new", "requirement") }

// manages is the services' _HR_ROLES.
func manages(c *desk.Call) bool { return c.Is(humanResources, rbac.Admin) }

// lock makes a save's reading of the record it changes hold it.
func lock(c *desk.Call, table string) string {
	if c.Tx() == nil {
		return ""
	}
	return " FOR UPDATE OF " + table
}

// inCountry is scope_by_country over col, the record's id first in args.
func inCountry(c *desk.Call, col string) (string, []any, error) {
	return hrregister.PeopleReachCountryRows(c, c.Q, c.Person, col, []any{c.Args[0]})
}

// ofPerson is scope_by_staff: a live People record `sp` with a live account
// `u` in reach, the record's id first in args.
func ofPerson(c *desk.Call) (string, []any, error) {
	where, args, _, err := hrregister.PeopleReachProfiles(c, c.Q, c.Person, []any{c.Args[0]})
	return "sp.deleted_at IS NULL AND u.deleted_at IS NULL AND " + where, args, err
}

func choices(list []hrforms.Choice) desk.Choices {
	out := make(desk.Choices, 0, len(list))
	for _, o := range list {
		out = append(out, [2]string{o.Value, o.Label})
	}
	return out
}

// onward keeps the choices a record may move to, in their own order.
func onward(all desk.Choices, next []string) desk.Choices {
	out := desk.Choices{}
	for _, o := range all {
		if slices.Contains(next, o[0]) {
			out = append(out, o)
		}
	}
	return out
}

func iso(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

// date is _date: no day for a blank, a refusal for anything else.
func date(raw string) (*time.Time, error) {
	if raw == "" {
		return nil, nil
	}
	t, ok := desk.ISODay(raw)
	if !ok {
		return nil, desk.Refuse("Dates use the format YYYY-MM-DD.")
	}
	return &t, nil
}

// said turns another package's refusal into the desk's.
func said(err error) error {
	var form *hrforms.Refusal
	var account *accounts.Refused
	var team *teams.Refused
	switch {
	case errors.As(err, &form):
		return &desk.Refused{Message: form.Message}
	case errors.As(err, &account):
		return &desk.Refused{Message: account.Message}
	case errors.As(err, &team):
		return &desk.Refused{Message: team.Message}
	}
	return err
}

func orNull(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
