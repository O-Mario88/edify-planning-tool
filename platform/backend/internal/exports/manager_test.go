package exports

import (
	"context"
	"errors"
	"testing"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
)

// withoutRows is a manager whose lists are empty: these tests are about who
// may make and fetch a file, not what is in it.
func withoutRows() *Manager {
	mgr := NewManager(nil, nil)
	mgr.lists = map[string]kind{}
	for name, k := range kinds {
		k.rows = func(context.Context, reading) (table, error) { return table{headers: []string{"School ID"}}, nil }
		mgr.lists[name] = k
	}
	return mgr
}

func TestExportAuthorizationAtCreationAndDownload(t *testing.T) {
	mgr := withoutRows()
	reader := auth.Principal{Account: auth.Account{
		UserID: "u-ia", ActiveRole: "ImpactAssessment", Country: &country.Work{ID: "ug", Code: "UG"},
	}}
	other := auth.Principal{Account: auth.Account{
		UserID: "u-other", ActiveRole: "ImpactAssessment", Country: &country.Work{ID: "ug", Code: "UG"},
	}}
	keReader := auth.Principal{Account: auth.Account{
		UserID: "u-ia", ActiveRole: "ImpactAssessment", Country: &country.Work{ID: "ke", Code: "KE"},
	}}
	admin := auth.Principal{Account: auth.Account{UserID: "u-admin", ActiveRole: "Admin"}}

	// A role with no money desk is refused the finance export at creation.
	if _, err := mgr.CreateAndRun(context.Background(), reader, "finance_weekly"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for the finance export, got %v", err)
	}
	// An officer's rights do not include data export, whatever the list.
	officer := auth.Principal{Account: auth.Account{UserID: "u-cceo", ActiveRole: "CCEO", Country: &country.Work{ID: "ug", Code: "UG"}}}
	for _, kind := range []string{"school_directory", "completed_visits", "debriefs"} {
		if _, err := mgr.CreateAndRun(context.Background(), officer, kind); !errors.Is(err, ErrForbidden) {
			t.Fatalf("expected ErrForbidden for an officer's %s export, got %v", kind, err)
		}
	}
	if _, err := mgr.CreateAndRun(context.Background(), officer, "leave_requests"); err != nil {
		t.Fatalf("an officer's own leave: %v", err)
	}
	// The same role is permitted the completed_visits export.
	job, err := mgr.CreateAndRun(context.Background(), reader, "completed_visits")
	if err != nil || job.Status != StatusCompleted || job.SHA256 == "" {
		t.Fatalf("CreateAndRun failed: job=%+v err=%v", job, err)
	}
	// Owner can download.
	if _, err := mgr.AuthorizeDownload(reader, job.ID); err != nil {
		t.Fatalf("owner download refused: %v", err)
	}
	// Unrelated user refused at download.
	if _, err := mgr.AuthorizeDownload(other, job.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unrelated user download should be ErrForbidden, got %v", err)
	}
	// Cross-country reader refused at download.
	if _, err := mgr.AuthorizeDownload(keReader, job.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("cross-country download should be ErrForbidden, got %v", err)
	}
	// Admin positive control allowed.
	if _, err := mgr.AuthorizeDownload(admin, job.ID); err != nil {
		t.Fatalf("admin download refused: %v", err)
	}
}

func TestExportExpandedKindsAndBoundedRetention(t *testing.T) {
	mgr := withoutRows()
	admin := auth.Principal{Account: auth.Account{UserID: "u-admin", ActiveRole: "Admin"}}
	partner := auth.Principal{Account: auth.Account{UserID: "u-p", ActiveRole: "PartnerFieldOfficer"}}

	names := []string{
		"school_directory", "country_map_schools", "core_schools", "clusters", "cluster_schools",
		"completed_visits", "ssa_records", "finance_weekly",
		"escalations", "leave_requests", "debriefs", "decision_log",
	}
	for _, k := range names {
		if _, err := mgr.CreateAndRunFiltered(context.Background(), admin, k, map[string]string{"fy": "2027", "district": "Mukono"}); err != nil {
			t.Errorf("admin export %q failed: %v", k, err)
		}
		if _, err := mgr.CreateAndRun(context.Background(), partner, k); !errors.Is(err, ErrForbidden) {
			t.Errorf("partner export %q should be ErrForbidden, got %v", k, err)
		}
	}

	// Verify bounded retention never grows beyond maxRetainedJobs under export storms.
	for i := 0; i < maxRetainedJobs+30; i++ {
		_, _ = mgr.CreateAndRun(context.Background(), admin, "school_directory")
	}
	mgr.mu.RLock()
	kept := len(mgr.jobs)
	mgr.mu.RUnlock()
	if kept > maxRetainedJobs {
		t.Fatalf("expected <= %d retained jobs, got %d", maxRetainedJobs, kept)
	}
}
