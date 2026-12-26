//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	identityv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/identity/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/identity/v1/identityv1connect"
	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/scheduler"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/screens"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/server"
)

// TestBatch19To21SettingsExportsSchedulerAndOpsWithoutDjango proves:
//   - Batch 19: Native /api/v1/settings/two-step (with policy guard + audit),
//     AccountService.SetNewPassword, POST /api/v1/exports + GET download +
//     ExportService.GetExport Connect RPC (with cross-user 403).
//   - Batch 20: Newly ported scheduler writers (hand_in_entered_work,
//     admin_maintenance_generation, weekly_fund_request, monthly_work_plan,
//     daily_plan_notifications, day_off_alerts, scheduler_watchdog).
//   - The Profile page saves, and the operational shortcuts that wrote past the
//     pages' own rules (/api/v1/ops/*, generic decision drawers) are gone.
//
// Zero Django calls (FallbackTracker.Total() == 0).
func TestBatch19To21SettingsExportsSchedulerAndOpsWithoutDjango(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	screens.GlobalFallbackTracker().Reset()
	cfg := config.Config{
		Env:         config.Test,
		JWTSecret:   signingSecret,
		StrictReads: true,
		GoSaves: config.GoSaves{
			ScheduleVisit:   true,
			RescheduleVisit: true,
			CancelVisit:     true,
			EditVisit:       true,
			GroupReschedule: true,
			GroupCancel:     true,
			CompleteVisit:   true,
			PLReview:        true,
			SchoolActions:   true,
		},
		Loans: config.Loans{
			PublicBaseURL:     publicBaseURL,
			DevMailboxDir:     mailbox,
			MailFrom:          "loans@edify.test",
			SMSProvider:       "dev_file",
			SMSDevDir:         smsbox,
			TrustProxyHeaders: true,
		},
		SignIn: config.SignIn{AppBaseURL: publicBaseURL},
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := httptest.NewServer(server.New(cfg, gateway, nil, nil, logger))
	t.Cleanup(srv.Close)

	cceoToken := sessionOf(t, "cceo@edify.org", seededPassword).GetAccessToken()
	pl1Token := sessionOf(t, "pl1@edify.org", seededPassword).GetAccessToken()
	iaToken := sessionOf(t, "ia@edify.org", seededPassword).GetAccessToken()

	var cceoUserID, cceoStaffID, origName, origPhone, origChannel, origPassword string
	var origMFA, origMustChange bool
	if err := admin.QueryRow(ctx, `
SELECT u.id, COALESCE(sp.id, ''), u.name, COALESCE(u.phone, ''), u.mfa_enabled, u.mfa_channel, COALESCE(u.password, ''), u.must_change_password
  FROM "user" u
  LEFT JOIN staff_profile sp ON sp.user_id = u.id AND sp.deleted_at IS NULL
 WHERE lower(u.email) = 'cceo@edify.org' LIMIT 1`).Scan(
		&cceoUserID, &cceoStaffID, &origName, &origPhone, &origMFA, &origChannel, &origPassword, &origMustChange); err != nil {
		t.Fatalf("load cceo account: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), `
UPDATE "user"
   SET name = $2, phone = NULLIF($3, ''), mfa_enabled = $4, mfa_channel = $5, password = $6, must_change_password = $7
 WHERE id = $1`, cceoUserID, origName, origPhone, origMFA, origChannel, origPassword, origMustChange)
	})

	// ── 1. Batch 19: Settings Two-Step & Password Change ────────────────────
	t.Run("settings_two_step_and_password", func(t *testing.T) {
		res := doAuthJSON(t, srv.URL+"/api/v1/settings/two-step", cceoToken, map[string]any{
			"enabled": true,
			"channel": "email",
		})
		if res.StatusCode != http.StatusOK {
			t.Fatalf("two-step update expected 200, got %d: %s", res.StatusCode, res.Body)
		}
		var enabled bool
		var channel string
		if err := admin.QueryRow(ctx, `SELECT mfa_enabled, mfa_channel FROM "user" WHERE id = $1`, cceoUserID).Scan(&enabled, &channel); err != nil {
			t.Fatalf("read updated mfa: %v", err)
		}
		if !enabled || channel != "email" {
			t.Fatalf("expected mfa_enabled=true channel=email, got enabled=%v channel=%q", enabled, channel)
		}
		// Audit row recorded.
		var audCount int
		if err := admin.QueryRow(ctx, `
SELECT COUNT(*) FROM audit_log
 WHERE action = 'auth.mfa_settings_updated' AND subject_id = $1`, cceoUserID).Scan(&audCount); err != nil || audCount == 0 {
			t.Fatalf("expected auth.mfa_settings_updated audit row, got count=%d err=%v", audCount, err)
		}

		// Native password change via AccountService.SetNewPassword (requires must_change_password=true).
		if _, err := admin.Exec(ctx, `UPDATE "user" SET must_change_password = true WHERE id = $1`, cceoUserID); err != nil {
			t.Fatalf("set must_change_password: %v", err)
		}
		acctClient := identityv1connect.NewAccountServiceClient(http.DefaultClient, srv.URL)
		pwReq := connect.NewRequest(&identityv1.SetNewPasswordRequest{
			Password: "NewStrong!Password2026",
			Confirm:  "NewStrong!Password2026",
		})
		pwReq.Header().Set("Authorization", "Bearer "+cceoToken)
		if _, err := acctClient.SetNewPassword(ctx, pwReq); err != nil {
			t.Fatalf("AccountService.SetNewPassword failed: %v", err)
		}
		var stillMustChange bool
		if err := admin.QueryRow(ctx, `SELECT must_change_password FROM "user" WHERE id = $1`, cceoUserID).Scan(&stillMustChange); err != nil || stillMustChange {
			t.Fatalf("expected must_change_password cleared after SetNewPassword, got %v err=%v", stillMustChange, err)
		}
	})

	// ── 2. Batch 19: Native Exports HTTP + Connect GetExport ────────────────
	t.Run("native_exports_http_and_connect", func(t *testing.T) {
		createRes := doAuthJSON(t, srv.URL+"/api/v1/exports", cceoToken, map[string]any{
			"kind": "school_directory",
		})
		if createRes.StatusCode != http.StatusCreated {
			t.Fatalf("POST /api/v1/exports expected 201, got %d: %s", createRes.StatusCode, createRes.Body)
		}
		var created struct {
			ID          string `json:"id"`
			Status      string `json:"status"`
			DownloadURL string `json:"download_url"`
			RowCount    int    `json:"row_count"`
		}
		if err := json.Unmarshal([]byte(createRes.Body), &created); err != nil || created.ID == "" || created.RowCount == 0 {
			t.Fatalf("unexpected export response: %s", createRes.Body)
		}

		// Connect RPC ExportService.GetExport returns ready status natively.
		expClient := screensv1connect.NewExportServiceClient(http.DefaultClient, srv.URL)
		getReq := connect.NewRequest(&screensv1.GetExportRequest{JobId: created.ID})
		getReq.Header().Set("Authorization", "Bearer "+cceoToken)
		getResp, err := expClient.GetExport(ctx, getReq)
		if err != nil {
			t.Fatalf("ExportService.GetExport failed: %v", err)
		}
		if getResp.Msg.GetStatus() != "ready" || !strings.Contains(getResp.Msg.GetDownloadUrl(), created.ID) {
			t.Fatalf("unexpected GetExport response: %+v", getResp.Msg)
		}

		// Owner download succeeds with CSV content.
		dlReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+created.DownloadURL, nil)
		dlReq.Header.Set("Authorization", "Bearer "+cceoToken)
		dlRes, err := http.DefaultClient.Do(dlReq)
		if err != nil {
			t.Fatalf("GET export download failed: %v", err)
		}
		csvBytes, _ := io.ReadAll(dlRes.Body)
		dlRes.Body.Close()
		if dlRes.StatusCode != http.StatusOK || !strings.HasPrefix(string(csvBytes), "edify_school_id,record_id,school_name,district,sub_region,cluster,school_type,operational_status,enrollment") {
			t.Fatalf("unexpected download status=%d body=%q", dlRes.StatusCode, string(csvBytes[:min(len(csvBytes), 80)]))
		}

		// Another non-Admin user is refused (403).
		otherReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+created.DownloadURL, nil)
		otherReq.Header.Set("Authorization", "Bearer "+pl1Token)
		otherRes, err := http.DefaultClient.Do(otherReq)
		if err != nil {
			t.Fatalf("other user download check failed: %v", err)
		}
		otherRes.Body.Close()
		if otherRes.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for unrelated user export download, got %d", otherRes.StatusCode)
		}
	})

	// ── 3. The Profile page's save ──────────────────────────────────────────
	drawerClient := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, srv.URL)
	send := func(token, path, form string, values map[string]string) (*screensv1.SaveDrawerResponse, error) {
		request := connect.NewRequest(&screensv1.SaveDrawerRequest{Path: path, Form: form, Values: values})
		request.Header().Set("Authorization", "Bearer "+token)
		answer, err := drawerClient.SaveDrawer(ctx, request)
		if err != nil {
			return nil, err
		}
		return answer.Msg, nil
	}
	t.Run("the_profile_saves", func(t *testing.T) {
		phone := "+256700112233"
		if said, err := send(cceoToken, "/profile", "/profile", map[string]string{"name": origName, "phone": phone}); err != nil || !said.GetSaved() {
			t.Fatalf("the profile was not saved: %+v %v", said, err)
		}
		var kept string
		if err := admin.QueryRow(ctx, `SELECT COALESCE(phone, '') FROM "user" WHERE id = $1`, cceoUserID).Scan(&kept); err != nil || kept != phone {
			t.Fatalf("phone kept %q, %v", kept, err)
		}
		if said, err := send(cceoToken, "/profile", "/profile", map[string]string{"name": " "}); err != nil || said.GetSaved() || said.GetError() != "Your name cannot be empty." {
			t.Fatalf("an empty name: %+v %v", said, err)
		}
	})

	// ── 4. Batch 20: Newly Ported Scheduler Jobs Under Controlled Clock ─────
	t.Run("batch20_scheduler_jobs", func(t *testing.T) {
		simNow := time.Date(2027, 8, 3, 4, 0, 0, 0, time.UTC) // 07:00 EAT Tuesday
		tplID := "tpl_b20_test"
		mwiDate := "2027-08-03"
		_, err := admin.Exec(ctx, `
INSERT INTO admin_maintenance_template (
  created_at, updated_at, id, name, category, description,
  frequency_days, next_due_date, owner_id, estimated_minutes, steps, active
) VALUES (
  $1, $1, $2, 'Batch 20 Weekly DB Health Check', 'database', 'Verify vacuum and indexes',
  7, $3::date, $4, 15, '[]'::jsonb, true
) ON CONFLICT (id) DO UPDATE SET next_due_date = EXCLUDED.next_due_date, active = true`,
			simNow, tplID, mwiDate, cceoUserID)
		if err != nil {
			t.Fatalf("seed maintenance template: %v", err)
		}
		t.Cleanup(func() {
			_, _ = admin.Exec(context.Background(), `DELETE FROM admin_ops_work_item WHERE title = 'Batch 20 Weekly DB Health Check'`)
			_, _ = admin.Exec(context.Background(), `DELETE FROM admin_maintenance_template WHERE id = $1`, tplID)
			_, _ = admin.Exec(context.Background(), `DELETE FROM monthly_work_plan_budget WHERE month_key = '2027-09' AND country_id = 'Uganda'`)
			_, _ = admin.Exec(context.Background(), `DELETE FROM scheduled_job_execution WHERE runner = 'batch20-test'`)
		})

		jobs := scheduler.BuildUgandaJobsWithClock(gateway, func() time.Time { return simNow }, "batch20-test")
		byName := map[string]scheduler.Job{}
		for _, j := range jobs {
			byName[j.Name] = j
		}
		for _, name := range []string{
			"admin_maintenance_generation",
			"hand_in_entered_work",
			"weekly_fund_request",
			"monthly_work_plan",
			"document_lifecycle",
			"daily_plan_notifications",
			"daily_digest",
			"day_off_alerts",
			"pd_reminders",
			"daily_debrief_reminders",
			"ia_verification_digest",
			"scheduler_watchdog",
		} {
			if err := byName[name].Run(ctx); err != nil {
				t.Fatalf("scheduler job %s failed: %v", name, err)
			}
		}

		// Verify maintenance item created and template advanced +7 days.
		var itemCount int
		var nextDue string
		if err := admin.QueryRow(ctx, `SELECT COUNT(*) FROM admin_ops_work_item WHERE title = 'Batch 20 Weekly DB Health Check'`).Scan(&itemCount); err != nil || itemCount != 1 {
			t.Fatalf("expected 1 maintenance work item, got %d err=%v", itemCount, err)
		}
		if err := admin.QueryRow(ctx, `SELECT next_due_date::text FROM admin_maintenance_template WHERE id = $1`, tplID).Scan(&nextDue); err != nil || nextDue != "2027-08-10" {
			t.Fatalf("expected next_due_date=2027-08-10, got %q err=%v", nextDue, err)
		}
		// Re-running is idempotent (no second item created).
		if err := byName["admin_maintenance_generation"].Run(ctx); err != nil {
			t.Fatalf("re-run maintenance failed: %v", err)
		}
		if err := admin.QueryRow(ctx, `SELECT COUNT(*) FROM admin_ops_work_item WHERE title = 'Batch 20 Weekly DB Health Check'`).Scan(&itemCount); err != nil || itemCount != 1 {
			t.Fatalf("re-run should stay idempotent at 1 item, got %d", itemCount)
		}

		// Verify monthly_work_plan made next month's budget as the existing
		// job makes it: Uganda's, a generated draft of FY2027 with no author.
		var mbStatus, mbFY string
		var mbBy *string
		if err := admin.QueryRow(ctx, `SELECT status, fy, generated_by FROM monthly_work_plan_budget
WHERE country_id = 'Uganda' AND month_key = '2027-09'`).Scan(&mbStatus, &mbFY, &mbBy); err != nil ||
			mbStatus != "draft_generated" || mbFY != "2027" || mbBy != nil {
			t.Fatalf("expected the generated draft budget for 2027-09, got %q %q %v err=%v", mbStatus, mbFY, mbBy, err)
		}
	})

	if total := screens.GlobalFallbackTracker().Total(); total != 0 {
		t.Fatalf("expected 0 Django fallback attempts, got %d", total)
	}

	// Money, leave and verification move only through their own pages'
	// saves, which hold the rules on whose work it is, its amounts and
	// its order. No address changes them past those.
	for _, path := range []string{"/finance/weekly-requests/x/approve_pl", "/finance/weekly-requests/x/disburse", "/finance/advances/x/disburse",
		"/finance/monthly-budgets/x/decide", "/leave/x/decide", "/ia/verification/x/decide", "/ssa/records/x/decide"} {
		if said, err := send(pl1Token, path, "", map[string]string{"decision": "approved", "status": "approved", "reference": "r", "amount": "1"}); err == nil && said.GetSaved() {
			t.Errorf("%s saved: %+v", path, said)
		}
	}
	for _, path := range []string{"weekly-requests", "weekly-requests/x/transition", "advances/x/transition", "monthly-budgets/x/decide", "leave/x/decide", "ia/x/decide", "ssa", "evidence"} {
		if got := doAuthJSON(t, srv.URL+"/api/v1/ops/"+path, iaToken, map[string]any{}); got.StatusCode != http.StatusNotFound {
			t.Errorf("/api/v1/ops/%s answered %d", path, got.StatusCode)
		}
	}
}

type authHTTPResp struct {
	StatusCode int
	Body       string
}

func doAuthJSON(t *testing.T, url, token string, body any) authHTTPResp {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s failed: %v", url, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return authHTTPResp{StatusCode: res.StatusCode, Body: string(b)}
}
