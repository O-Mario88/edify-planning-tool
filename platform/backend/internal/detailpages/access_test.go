package detailpages

import (
	"context"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

// The service has no database in these tests: a page that reached for one
// before checking its reader would panic, so a pass proves the refusal came first.

var activityPages = []string{
	"/activities/activity-1",
	"/my-plan/activity-1",
}

// An activity's own page is read by whoever opens My Plan and may read the
// activity: who may not open My Plan is refused before anything is read.
func TestAnActivityIsRefusedToWhoeverMayNotOpenMyPlan(t *testing.T) {
	s := NewService(nil, time.Now)
	for _, role := range []string{"MfiLoanOfficer", "MfiAdmin", "ClusterLeader"} {
		for _, path := range activityPages {
			t.Run(role+" "+path, func(t *testing.T) {
				_, served, err := s.Build(context.Background(), auth.Principal{UserID: "u1", ActiveRole: role}, path, url.Values{})
				if !served || !errors.Is(err, pagegate.ErrNotAvailable) {
					t.Fatalf("served=%v err=%v, want it refused", served, err)
				}
			})
		}
	}
}

// Country Planning Oversight's Project Schools table is not this package's:
// planningoversight answers every consolidated table.
func TestCountryOversightProjectSchoolsIsNotThisPackages(t *testing.T) {
	s := NewService(nil, time.Now)
	for _, role := range []string{"Admin", "CountryDirector", "CCEO"} {
		_, served, err := s.Build(context.Background(), auth.Principal{UserID: "u1", ActiveRole: role},
			"/country-planning-oversight/table/projects", url.Values{})
		if served || err != nil {
			t.Fatalf("%s: served=%v err=%v, want another package's", role, served, err)
		}
	}
}

func TestTheDjangoAbsentDashboardIsEachRolesOwn(t *testing.T) {
	s := NewService(nil, time.Now)
	ctx := pagegate.WithDjangoAbsent(context.Background(), true)
	for role, to := range homes {
		page, served, err := s.Build(ctx, auth.Principal{UserID: "u1", ActiveRole: role}, "/dashboard", url.Values{})
		if !served || err != nil || page.GetRedirect() != to {
			t.Fatalf("%s: served=%v err=%v to %q, want %q", role, served, err, page.GetRedirect(), to)
		}
	}
	_, served, err := s.Build(ctx, auth.Principal{UserID: "u1", ActiveRole: "ClusterLeader"}, "/dashboard", url.Values{})
	if !served || !errors.Is(err, pagegate.ErrNotAvailable) {
		t.Fatalf("served=%v err=%v, want it handed on", served, err)
	}
}

func TestFixedRoutesAreNotReadAsRecordIDs(t *testing.T) {
	s := NewService(nil, time.Now)
	admin := auth.Principal{UserID: "a1", ActiveRole: "Admin"}
	for _, path := range []string{
		"/activities/closure/", "/my-plan/day-package", "/my-plan/export-drawer", "/my-plan/readiness/",
	} {
		t.Run(path, func(t *testing.T) {
			if _, served, err := s.Build(context.Background(), admin, path, url.Values{}); served || err != nil {
				t.Fatalf("served=%v err=%v, want it left to its own page", served, err)
			}
		})
	}
}

type fixedAuth struct{ role string }

func (a fixedAuth) Authenticate(context.Context, string) (auth.Principal, error) {
	return auth.Principal{UserID: "u1", ActiveRole: a.role}, nil
}

// The monthly request is read on Budget: whoever its gate lets in is sent
// there with their query, and everyone else is refused.
func TestTheMonthlyRequestIsReadOnBudget(t *testing.T) {
	s := NewService(nil, time.Now)
	for _, c := range []struct {
		role, query, to string
	}{
		{"Admin", "", "/budget?period=month"},
		{"ImpactAssessment", "fy=2027&month=11", "/budget?fy=2027&month=11&period=month"},
		{"CountryDirector", "period=quarter", "/budget?period=quarter"},
	} {
		query, _ := url.ParseQuery(c.query)
		page, served, err := s.Build(context.Background(), auth.Principal{UserID: "u1", ActiveRole: c.role}, "/accounts/monthly-request/", query)
		if err != nil || !served || page.GetRedirect() != c.to {
			t.Errorf("%s ?%s: %q served=%v err=%v, want %q", c.role, c.query, page.GetRedirect(), served, err, c.to)
		}
	}
	for _, role := range []string{"CCEO", "PartnerFieldOfficer", "MfiLoanOfficer"} {
		_, served, err := s.Build(context.Background(), auth.Principal{UserID: "u1", ActiveRole: role}, "/accounts/monthly-request", url.Values{})
		if !served || !errors.Is(err, pagegate.ErrForbidden) {
			t.Errorf("%s: served=%v err=%v, want refused", role, served, err)
		}
	}
}
