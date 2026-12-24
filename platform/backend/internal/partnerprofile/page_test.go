package partnerprofile

import (
	"context"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

func TestTheAddressesThisPageAnswers(t *testing.T) {
	for path, want := range map[string]target{
		"/partners/p1/edit-drawer":             {partner: "p1", step: pathEdit},
		"/partners/p1/status/":                 {partner: "p1", step: pathStatus},
		"/partners/p1/members/drawer":          {partner: "p1", step: pathAddMember},
		"/partners/p1/members/m1/schools":      {partner: "p1", member: "m1", step: memberSchools},
		"/partner-engagements/new":             {step: stepNew},
		"/partner-engagements/e1":              {engagement: "e1"},
		"/partner-engagements/e1/share":        {engagement: "e1", step: stepShare},
		"/partners/create":                     {},
		"/partners/p1":                         {},
		"/partners/p1/user-setup":              {},
		"/partners/p1/members/m1/promote":      {},
		"/partner-engagements/new/share":       {step: stepNew},
		"/partners/create/members/m1/schools/": {},
	} {
		got, ok := targetOf(path, true)
		if got != want || ok != (want != target{} && path != "/partner-engagements/new/share") {
			t.Errorf("%s: %+v, %v", path, got, ok)
		}
	}
	// The roster's own form is drawn by the screens package.
	if _, ok := targetOf("/partners/p1/members/drawer", false); ok {
		t.Error("the add-person drawer is not this package's to draw")
	}
}

// The service has no database here: a page that reached for one before
// checking its reader would panic.
func TestARoleWithoutThePageIsNotShownIt(t *testing.T) {
	s := NewService(nil, nil, time.Now)
	_, served, err := s.Build(context.Background(), auth.Principal{UserID: "u1", ActiveRole: "Cluster Leader"}, "/partners/p1", url.Values{})
	if !served || !errors.Is(err, pagegate.ErrNotAvailable) {
		t.Fatalf("served=%v err=%v", served, err)
	}
	for _, path := range []string{"/partners", "/partners/create", "/partners/p1/edit-drawer"} {
		if _, served, err := s.Build(context.Background(), auth.Principal{ActiveRole: "Admin"}, path, url.Values{}); served || err != nil {
			t.Errorf("%s: served=%v err=%v, want it left to its own page", path, served, err)
		}
	}
}
