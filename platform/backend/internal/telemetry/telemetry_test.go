package telemetry

import (
	"errors"
	"testing"

	"connectrpc.com/connect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

func TestAPatternNamesNoRecord(t *testing.T) {
	for address, want := range map[string]string{
		"/schools/cmy3ns21c000w0kdjdlx4/visits?q=Hope": "schools/:id/visits",
		"/schools/UG-10023":                            "schools/:id",
		"/team-targets/":                               "team-targets",
		"/loan-cases/9b1deb4d-3b7d-4bad/ok":            "loan-cases/:id/ok",
		"/people/abcdefghijklmnopqrstuvwx":             "people/:id",
		"/help/John%20Okello":                          "help/:id",
		"/":                                            "",
	} {
		if got := Pattern(address); got != want {
			t.Errorf("Pattern(%q) = %q, want %q", address, got, want)
		}
	}
}

func TestACallIsNotedByItsPageOrItsName(t *testing.T) {
	for _, c := range []struct {
		procedure     string
		message       any
		method, route string
	}{
		{"/edify.screens.v1.PageService/GetPage", &screensv1.GetPageRequest{Path: "/clusters/C-9/profile"}, "GET", "clusters/:id/profile"},
		{"/edify.screens.v1.DrawerService/SaveDrawer", &screensv1.SaveDrawerRequest{Path: "/budget/edit"}, "POST", "budget/edit"},
		{"/edify.screens.v1.HomeService/GetHome", &screensv1.GetHomeRequest{}, "GET", "dashboard"},
		{"/edify.clusters.v1.ClusterActionService/SaveAction", nil, "POST", "cluster-action/save-action"},
		{"/edify.screens.v1.NotificationCenterService/GetUnreadNotificationCount", nil, "", ""},
	} {
		if method, route := Route(c.procedure, c.message); method != c.method || route != c.route {
			t.Errorf("Route(%s) = %s %s, want %s %s", c.procedure, method, route, c.method, c.route)
		}
	}
}

func TestAnErrorIsNotedAsItsAnswer(t *testing.T) {
	for want, err := range map[int]error{
		200: nil,
		403: connect.NewError(connect.CodePermissionDenied, errors.New("no")),
		503: connect.NewError(connect.CodeUnavailable, errors.New("busy")),
		500: errors.New("broken"),
	} {
		if got := status(err); got != want {
			t.Errorf("status(%v) = %d, want %d", err, got, want)
		}
	}
}
