//go:build integration

package integration

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"connectrpc.com/connect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// sweepReaders are the people the sweep opens each page as.
var sweepReaders = [][2]string{
	{"pl1@edify.org", "Program Lead"}, {"cd@edify.org", "CountryDirector"}, {"rvp@edify.org", "RegionalVicePresident"},
	{"regional-lead@edify.org", "RegionalProgramLead"}, {"ia@edify.org", "ImpactAssessment"}, {"accountant@edify.org", "Accountant"},
	{"hr@edify.org", "HumanResources"}, {"admin@edify.org", "Admin"}, {"cceo1@edify.org", "CCEO"}, {"coordinator@edify.org", "ProjectCoordinator"},
	{"mfi-admin@edify.org", "MFIAdmin"}, {"mfi-officer@edify.org", "MFIOfficer"}, {"business-transformation@edify.org", "BusinessTransformationOfficer"},
	{"partner-admin@edify.org", "PartnerAdmin"}, {"partner@edify.org", "PartnerFieldOfficer"},
}

// sweepViews are the views of each page that was only partly in Go, asked
// for the way the existing application's own links ask for them.
var sweepViews = map[string][]string{
	"/planning-monitor/": {"", "view=execution", "fy=2027&gap=no_visit", "gap=no_visit&program_lead={lead}", "gap=no_training&cceo={officer}",
		"view=execution&list=overdue", "view=execution&list=completed&program_lead={lead}"},
	"/dashboard": {"", "pm=gap%3Dno_visit", "pm=view%3Dexecution%26list%3Doverdue"},
	"/team-planning-oversight/": {"", "fy=2026&period=fy", "owner=mine&fy=2026&period=fy", "owner={officer}&fy=2026&period=fy", "view=monitor",
		"view=execution", "view=trainings", "view=portfolio", "view=coverage", "view=targets", "view=projects", "view=clusters",
		"view=execution&list=overdue", "view=monitor&gap=no_visit", "district_id={district}", "activity_type=school_visit&fy=2026&period=fy",
		"executor_type=staff", "status=planned", "risk=high", "period_type=custom&start_date=2026-01-01&end_date=2026-06-30",
		"period_type=range&from_month=1&to_month=3", "view=coverage&fy=2026&period=fy", "flagged_page=2&fy=2026&period=month&month=10",
		"activity=visits&fy=2026&period=fy", "period=quarter&quarter=Q1&fy=2027"},
	"/country-planning-oversight/": {"", "view=coverage", "view=monitor", "view=monitor&gap=no_visit", "view=execution", "view=execution&fy=2026",
		"view=plan", "view=planning", "view=plan&fy=2026&period=fy", "lead={lead}", "risk=high", "activity_type=school_visit", "status=planned",
		"district_id={district}", "view=clusters", "view=portfolio", "g1_page=2", "view=execution&executor_type=partner",
		"view=execution&status=overdue", "view=execution&program_lead={lead}"},
	"/country-planning-oversight/table/not-planned":   {""},
	"/country-planning-oversight/table/projects":      {""},
	"/country-planning-oversight/table/partners":      {""},
	"/country-planning-oversight/execution/table":     {"", "records=overdue"},
	"/country-planning-oversight/execution/snapshots": {""},
	"/ia/dashboard/":                {"", "view=collection", "view=collection&owner={officer}", "view=operations", "view=outcomes", "view=reports"},
	"/loans":                        {"", "status=active", "q=a"},
	"/projects/{project}":           {"", "view=schools", "view=activities"},
	"/projects/{project}/analytics": {"", "fy=2026"},
	"/projects/analytics":           {"", "fy=2026"},
	"/partners/{partner}":           {"", "view=schools", "view=activities"},
	"/documents/{document}":         {""},
	"/documents/{document}/manage":  {""},
	"/monthly-fund-request":         {""},
	"/debriefs/weekly-report":       {""},
	"/help":                         {""},
}

// TestEveryViewOfThePartlyMovedPagesIsAnswered opens each view as each
// reader. With no existing application behind the gateway, a view Go hands
// on is Unavailable, which is the gap this sweep is for; a refusal or a page
// that does not exist is an answer.
func TestEveryViewOfThePartlyMovedPagesIsAnswered(t *testing.T) {
	ctx := context.Background()
	ids := map[string]string{}
	for name, sql := range map[string]string{
		"{lead}":     `SELECT s.id FROM staff_profile s JOIN "user" u ON u.id = s.user_id WHERE u.email = 'pl1@edify.org'`,
		"{officer}":  `SELECT s.id FROM staff_profile s JOIN "user" u ON u.id = s.user_id WHERE u.email = 'cceo1@edify.org'`,
		"{district}": `SELECT district_id FROM school WHERE district_id IS NOT NULL AND deleted_at IS NULL ORDER BY id LIMIT 1`,
		"{project}":  `SELECT id FROM project ORDER BY id LIMIT 1`,
		"{partner}":  `SELECT id FROM partner ORDER BY id LIMIT 1`,
		"{document}": `SELECT id FROM document ORDER BY id LIMIT 1`,
	} {
		var id string
		if err := admin.QueryRow(ctx, sql).Scan(&id); err != nil {
			t.Logf("%s: %v", name, err)
			continue
		}
		ids[name] = id
	}
	fill := func(s string) (string, bool) { return fillIDs(s, ids) }
	pages := screensv1connect.NewPageScreenServiceClient(http.DefaultClient, baseURL)
	for _, reader := range sweepReaders {
		bearer := token(t, userIDOf(t, reader[0]), reader[1], time.Hour)
		for path, views := range sweepViews {
			at, ok := fill(path)
			if !ok {
				continue
			}
			for _, view := range views {
				raw, ok := fill(view)
				if !ok {
					continue
				}
				asked, err := url.ParseQuery(raw)
				if err != nil {
					t.Fatal(err)
				}
				query := map[string]string{}
				for key := range asked {
					query[key] = asked.Get(key)
				}
				_, err = pages.GetPage(ctx, authed(&screensv1.GetPageRequest{Path: at, Query: query}, bearer))
				switch code := connect.CodeOf(err); {
				case err == nil, code == connect.CodeNotFound, code == connect.CodePermissionDenied:
				default:
					t.Errorf("%s · %s ? %s: %v", reader[1], path, view, err)
				}
			}
		}
	}
}

// fillIDs puts the seeded records' ids in s; false when one is not seeded.
func fillIDs(s string, ids map[string]string) (string, bool) {
	for {
		start := -1
		for i := range s {
			if s[i] == '{' {
				start = i
				break
			}
		}
		if start < 0 {
			return s, true
		}
		end := start
		for end < len(s) && s[end] != '}' {
			end++
		}
		if end == len(s) {
			return s, false
		}
		id, ok := ids[s[start:end+1]]
		if !ok {
			return s, false
		}
		s = s[:start] + id + s[end+1:]
	}
}
