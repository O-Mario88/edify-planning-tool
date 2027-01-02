package dbguard

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
)

func TestCheckDSN(t *testing.T) {
	tests := []struct {
		name    string
		policy  Policy
		dsn     string
		refused string // substring of the refusal; empty means allowed
	}{
		{
			name:   "development on localhost",
			policy: Policy{Env: config.Development},
			dsn:    "postgresql://edify_gateway@localhost:5432/edify_gorn_dev",
		},
		{
			name:   "development on loopback address",
			policy: Policy{Env: config.Development},
			dsn:    "postgresql://edify_gateway@127.0.0.1:5432/edify_gorn_dev",
		},
		{
			name:   "test over a unix socket",
			policy: Policy{Env: config.Test},
			dsn:    "host=/tmp dbname=edify_gorn_test user=edify_gateway",
		},
		{
			name:    "production environment is never allowed",
			policy:  Policy{Env: config.Production},
			dsn:     "postgresql://localhost/edify",
			refused: "may not run against production",
		},
		{
			name:    "the production cluster name is refused",
			policy:  Policy{Env: config.Development},
			dsn:     "postgresql://u:p@edify-production-db-do-user-1.b.db.ondigitalocean.com:25060/defaultdb?sslmode=require",
			refused: "production marker",
		},
		{
			name:    "any cluster named for production is refused",
			policy:  Policy{Env: config.Development},
			dsn:     "postgresql://u:p@edify-production-fra-do-user-1.b.db.ondigitalocean.com:25060/edify?sslmode=require",
			refused: "production marker",
		},
		{
			name:    "the production marker is refused even when allow-listed",
			policy:  Policy{Env: config.Staging, AllowedHosts: []string{"edify-production-db.example.com"}},
			dsn:     "postgresql://u:p@edify-production-db.example.com/db?sslmode=require",
			refused: "production marker",
		},
		{
			name:    "a configured production hostname is refused",
			policy:  Policy{Env: config.Development, ProductionMarkers: []string{"db-live-01"}},
			dsn:     "postgresql://u:p@DB-LIVE-01.internal/db",
			refused: "production marker",
		},
		{
			name:    "a production marker in the database name is refused",
			policy:  Policy{Env: config.Development, ProductionMarkers: []string{"edify_live"}},
			dsn:     "postgresql://localhost/edify_live",
			refused: "production marker",
		},
		{
			name:    "development may not reach a remote host",
			policy:  Policy{Env: config.Development},
			dsn:     "postgresql://u:p@10.20.0.5:5432/edify",
			refused: "not in EDIFY_DB_ALLOWED_HOSTS",
		},
		{
			name:    "a remote fallback host is refused",
			policy:  Policy{Env: config.Development},
			dsn:     "postgresql://u:p@localhost:5432,remote.example.com:5432/edify",
			refused: "not in EDIFY_DB_ALLOWED_HOSTS",
		},
		{
			name:    "staging never falls back to localhost",
			policy:  Policy{Env: config.Staging, AllowedHosts: []string{"staging-db.internal"}},
			dsn:     "postgresql://u:p@localhost/edify?sslmode=require",
			refused: "not in EDIFY_DB_ALLOWED_HOSTS",
		},
		{
			name:    "staging requires TLS",
			policy:  Policy{Env: config.Staging, AllowedHosts: []string{"staging-db.internal"}},
			dsn:     "postgresql://u:p@staging-db.internal/edify?sslmode=disable",
			refused: "must use TLS",
		},
		{
			name:    "staging refuses a URL that may fall back to plain text (no sslmode means prefer)",
			policy:  Policy{Env: config.Staging, AllowedHosts: []string{"staging-db.internal"}},
			dsn:     "postgresql://u:p@staging-db.internal/edify",
			refused: "must use TLS",
		},
		{
			name:    "staging refuses sslmode=prefer",
			policy:  Policy{Env: config.Staging, AllowedHosts: []string{"staging-db.internal"}},
			dsn:     "postgresql://u:p@staging-db.internal/edify?sslmode=prefer",
			refused: "must use TLS",
		},
		{
			name:    "staging refuses sslmode=allow",
			policy:  Policy{Env: config.Staging, AllowedHosts: []string{"staging-db.internal"}},
			dsn:     "postgresql://u:p@staging-db.internal/edify?sslmode=allow",
			refused: "must use TLS",
		},
		{
			name:   "staging accepts sslmode=verify-full",
			policy: Policy{Env: config.Staging, AllowedHosts: []string{"staging-db.internal"}},
			dsn:    "postgresql://u:p@staging-db.internal/edify?sslmode=verify-full",
		},
		{
			name:   "staging on its named host with TLS",
			policy: Policy{Env: config.Staging, AllowedHosts: []string{"staging-db.internal"}},
			dsn:    "postgresql://u:p@staging-db.internal/edify?sslmode=require",
		},
		{
			name:    "an unparseable URL is refused without echoing it",
			policy:  Policy{Env: config.Development},
			dsn:     "postgresql://user:s3cret@localhost:notaport/db",
			refused: "could not be parsed",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := CheckDSN(test.policy, test.dsn)
			if test.refused == "" {
				if err != nil {
					t.Fatalf("unexpected refusal: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("want ErrRefused, got %v", err)
			}
			if !strings.Contains(err.Error(), test.refused) {
				t.Fatalf("want refusal containing %q, got %v", test.refused, err)
			}
			if strings.Contains(err.Error(), "s3cret") {
				t.Fatalf("the refusal leaks the password: %v", err)
			}
		})
	}
}

// The gateway never writes to or changes the existing application's schema.
// This test fails the build if a write, a DDL statement or an ORM
// auto-migration call appears in its sources, with sanctioned exceptions for
// the Go-owned schemas only:
//
//   - inside internal/clusterlead a write may target only cluster_leadership
//     tables, and inside internal/loans only school_loans tables;
//   - DDL appears only in internal/ownedschema, the shared migration
//     mechanics, and only on a schema's own migration ledger
//     (%s.schema_migration, %s being the schema's checked name);
//   - nothing anywhere may remove a table, its rows or its data.
func TestGatewaySourcesContainNoSchemaChanges(t *testing.T) {
	forbidden := regexp.MustCompile(
		`(?i)\b(CREATE|ALTER|DROP|TRUNCATE)\s+(TABLE|INDEX|SCHEMA|DATABASE|SEQUENCE|TRIGGER)\b|AutoMigrate|\bINSERT\s+INTO\b|\bUPDATE\s+\S+\s+SET\b|\bDELETE\s+FROM\b`,
	)
	root := filepath.Join("..", "..")
	sep := string(filepath.Separator)
	// Where a write may appear, and the schema it must name.
	writers := map[string]string{
		// The front door's own database (cmd/frontdoor), which holds nothing of
		// a country's.
		filepath.Join(root, "internal", "frontdoor") + sep:   "door.",
		filepath.Join(root, "internal", "clusterlead") + sep: "cluster_leadership.",
		filepath.Join(root, "internal", "loans") + sep:       "school_loans.",
		// Location reports and captures: field_routes only, never the
		// existing school coordinates (owner, 2026-11-14).
		filepath.Join(root, "internal", "routeplan") + sep: "field_routes.",
		// Edify Global's registry (docs/migration/80 §8): the legacy seed and
		// the country settings API, under the registry's row-level security.
		filepath.Join(root, "internal", "country") + sep:       "country_registry.",
		filepath.Join(root, "internal", "countryconfig") + sep: "country_registry.",
		// What a person chose about their notifications.
		filepath.Join(root, "internal", "noticesettings") + sep: "notice_settings.",
	}
	// Signing in and account administration, which Go owns (owner brief,
	// 2026-11-11), write the existing account tables, and the audit chain
	// appends to the existing log: those packages and tables only, never a
	// removal or DDL. The
	// database role enforces the same columns (deploy/db/identity_roles.sql).
	existingWriters := map[string][]string{
		filepath.Join(root, "internal", "signin") + sep: {
			`"user"`, "refresh_token", "mfa_challenge", "user_invitation", "staff_profile", "login_event",
		},
		filepath.Join(root, "internal", "audit") + sep: {"audit_log", "domain_event_log"},
		filepath.Join(root, "internal", "accounts") + sep: {
			`"user"`, "refresh_token", "user_invitation", "staff_profile", "staff_geography_assignment",
		},
		filepath.Join(root, "internal", "teams") + sep: {
			"staff_supervisor_assignment", "partner_member", "partner_school_member", "activity",
		},
		// Impact Assessment's impact reports (apps.impact.reports).
		filepath.Join(root, "internal", "iareports") + sep: {"impact_report", "impact_report_recommendation", "impact_report_release", "team_action"},
		// A partner organisation's login setup (configure_partner_user).
		filepath.Join(root, "internal", "adminusers") + sep: {"partner"},
		// Acting appointments, and the account's acting hint and role in use.
		filepath.Join(root, "internal", "acting") + sep: {"acting_assignment", `"user"`},
		// Scheduling a school visit, the first Go save (docs/migration/27;
		// deploy/db/activities_roles.sql): the activity, its day, the costs
		// to follow, the ledger's mark and the recommendation it answers;
		// and moving one (docs/migration/29): its timeline row; and a
		// cluster's Group Training (docs/migration/38): its invitations.
		filepath.Join(root, "internal", "activities") + sep: {
			"activity", "daily_visit_batch", "daily_visit_costs_to_follow", "target_ledger_dirty", "ssa_recommendation",
			"activity_schedule_change", "cluster_activity_attendance", "activity_cost_snapshot",
			// An item's version 1, written the first time it is scheduled.
			"activity_catalogue_version",
			// A Core school's visit takes one of its package's slots.
			"core_activity_slot", "core_plan",
			// The Core Schools form's hand-over to a partner.
			"partner_assignment",
			// The partner's period invoice and its lines
			// (fund_requests.partner_invoices.submit_invoice).
			"partner_invoice", "partner_invoice_item",
			// A school's multiple-Partner review, kept in step after every
			// hand-over whose status moves (support_responsibility.
			// sync_multiple_partner_exception).
			"data_quality_issue",
		},
		// Snoozing a To-Do from Today (docs/migration/50;
		// deploy/db/todo_roles.sql): the person's snooze row.
		filepath.Join(root, "internal", "todosnooze") + sep: {"command_center_todo_snooze"},
		// Today's decisions and the week accepted there (today_views).
		filepath.Join(root, "internal", "todaydesk") + sep: {"command_center_today_action", "autopilot_proposed_plan", "autopilot_proposed_activity"},
		// The Daily Debrief (apps.debriefs.field_debrief_service
		// DailyDebriefFlowService): the day's row, its work and who it is
		// routed to.
		// Extra Assigned Work (apps.hr.extra_work): the assignment's row.
		filepath.Join(root, "internal", "extrawork") + sep: {"hr_extra_assignment", "org_structure.task_event"},
		// The regional organization (internal/orgstructure): its own schema, the
		// assignments its tasks are, and the reporting line an appointment sets.
		filepath.Join(root, "internal", "regionaldesk") + sep: {"org_structure.", "hr_extra_assignment", "staff_supervisor_assignment"},
		// The Regional EdTech Lead's pages: their own schema, the equipment and
		// checks a Project Coordinator records at a school, the assignments its
		// tasks are with the schools each one names, and the skill marks HR's own
		// tables show.
		filepath.Join(root, "internal", "edtech") + sep: {"edtech.", "org_structure.", "hr_extra_assignment", "impact_edtech_deployment", "impact_edtech_check", "hr_skill", "hr_employee_skill"},
		// The Regional Program Lead's pages: their own schema, and the
		// assignments their follow-ups are.
		filepath.Join(root, "internal", "programlead") + sep: {"program_lead.", "org_structure.", "hr_extra_assignment"},
		// Business Transformation's pages: who was asked about a school, the
		// words on a quarter, and how a requirement stands at a school.
		filepath.Join(root, "internal", "lending") + sep: {"org_structure.", "bt_loan_status_history", "bt_mfi_membership", "hr_extra_assignment", "bt_case", "bt_school_compliance_assessment", "bt_compliance_requirement"},
		// Regional meetings and teacher online learning: their own schemas.
		filepath.Join(root, "internal", "meetings") + sep:        {"org_structure."},
		filepath.Join(root, "internal", "teacherlearning") + sep: {"teacher_learning.", "org_structure."},
		// A hand-over that replaces another for an EdTech program keeps what
		// the first one asked of the partner.
		filepath.Join(root, "internal", "activities", "program_assign.go"): {"edtech.assignment"},
		// A Most Significant Change Story submitted from My Targets
		// (staff_views.mscs_submit_view; deploy/db/mscs_roles.sql).
		filepath.Join(root, "internal", "mscs") + sep: {"mscs_story"},
		// The PD reminders job moves the course clock and logs each reminder
		// (apps.professional_development.reminders).
		// and the document lifecycle (apps.documents.jobs).
		filepath.Join(root, "internal", "notificationjobs") + sep: {"pd_request", "pd_reminder_log", "document_asset d",
			"document_acknowledgement", "document_engagement_session"},
		// The HR programmes' forms (apps.frontend.views.hr_programme_views):
		// recognitions, compliance requirements and evidence, pulse surveys,
		// safety incidents, offboardings, employee-relations cases, formal
		// plans, vacancies, candidates and applications.
		filepath.Join(root, "internal", "hrforms") + sep: {"hr_staff_recognition", "hr_compliance_requirement",
			"hr_employee_compliance_record", "hr_pulse_survey", "hr_safety_incident", "hr_offboarding", "hr_relations_case",
			"hr_pip_plan", "hr_vacancy", "hr_candidate", "hr_application", "hr_compensation", "pd_request"},
		// Team Coaching's saves (apps.cce_leadership.coaching).
		filepath.Join(root, "internal", "ccelead") + sep: {"cce_cceo_coaching", "cce_regional_engagement", "cce_regional_report"},
		// The partner engagement log (apps.partners.engagement_services;
		// deploy/db/partner_profile_roles.sql).
		filepath.Join(root, "internal", "partnerprofile") + sep: {"partner_engagement"},
		// The Measurement Framework's saves (apps.impact.framework).
		filepath.Join(root, "internal", "iaframework") + sep: {"impact_outcome_area", "impact_outcome_area_domain",
			"impact_indicator_definition", "bt_loan_purpose"},
		// School Evidence's saves (apps.impact.evidence_services).
		filepath.Join(root, "internal", "schoolevidence") + sep: {"impact_learning_result", "impact_discipleship_record",
			"impact_edtech_deployment", "impact_edtech_check"},
		// The Staff Activity follow-ups (apps.staff_activity.follow_ups).
		filepath.Join(root, "internal", "staffactivity") + sep: {"staff_usage_follow_up"},
		// Follow Up with PL for execution (apps.planning.country_execution.followups),
		// and a revision recorded beside a locked period (snapshots.revise): insert only.
		filepath.Join(root, "internal", "leaddesk") + sep:    {"planning_oversight_follow_up", "ssa_recommendation"},
		filepath.Join(root, "internal", "debriefdesk") + sep: {"daily_debrief", "daily_debrief_commitment", "daily_debrief_support_request", "daily_debrief_action", "daily_debrief_peer_solution", "daily_debrief_insight"},
		// What the country's leadership decides: the two decision engines'
		// recommendations, a Business Transformation case's triage and the
		// calendar's organization events (deploy/db/activities_roles.sql).
		filepath.Join(root, "internal", "countrydesk") + sep:     {"leadership_decision_insight", "budget_intelligence_insight", "bt_case", "calendar_block"},
		filepath.Join(root, "internal", "planningmonitor") + sep: {"planning_oversight_follow_up", "execution_period_snapshot"},
		// Partner Oversight's hand-over send (apps.planning.partner_oversight_
		// actions; deploy/db/activities_roles.sql): send_action's TeamAction,
		// the system message a workflow writes (messaging.services.
		// workflow_message: thread, participants, message, the thread's last
		// reply) and raise_escalation's escalation, insert only but for the
		// thread's last reply.
		filepath.Join(root, "internal", "actionsweep") + sep: {"team_action"},
		filepath.Join(root, "internal", "workflowmsg") + sep: {"messaging_messagethread", "messaging_messageparticipant", "message"},
		filepath.Join(root, "internal", "escalations") + sep: {"leadership_escalation"},
		// Partner Oversight's withdrawal of an unscheduled hand-over
		// (apps.partners.withdrawal_service.withdraw; deploy/db/
		// activities_roles.sql): the withdrawal and the hand-over returned.
		filepath.Join(root, "internal", "partneroversight") + sep: {"partner_assignment", "partner_assignment_withdrawal"},
		// Professional Development requests, the learning they lead to and the
		// CPD Learning desk (apps.professional_development.services).
		// School and district transfers and the cluster score setting
		// (apps.schools, apps.clusters), a school's scores entered and corrected
		// (apps.ssa), and the rates cards (apps.budget).
		filepath.Join(root, "internal", "plandesk") + sep:   {"activity"},
		filepath.Join(root, "internal", "schooldesk") + sep: {"school_ownership_transfer", "district_portfolio_transfer", "cluster_score_setting"},
		filepath.Join(root, "internal", "ssadesk") + sep:    {"ssa_record", "ssa_score", "unmatched_ssa_record"},
		filepath.Join(root, "internal", "iadesk") + sep: {"ia_verification", "ia_verification_checklist", "ia_verification_decision",
			"ia_verification_comment", "ia_returned_reason", "ia_verification_history", "ia_verification_sample", "ia_duplicate_activity", "ssa_record",
			// Change stories judged, and the lending evidence and conclusions
			// checked (deploy/db/mscs_roles.sql, lending_evidence_roles.sql).
			"mscs_story", "target_ledger_dirty", "bt_loan_purpose_allocation", "bt_enrolment_snapshot", "bt_purpose_asset_output",
			"bt_teacher_degree_beneficiary", "bt_loan_impact_assessment", "bt_mfi_loan"},
		filepath.Join(root, "internal", "moneydesk") + sep: {"cost_catalogue", "cost_setting"},
		filepath.Join(root, "internal", "hrdesk") + sep: {"leave", "leave_balance", "leave_type_policy", "temporary_coverage_assignment", "public_holiday", "calendar_block", "document_comment", "hr_performance_cycle", "hr_performance_review", "hr_performance_priority", "hr_value_commitment",
			"hr_performance_snapshot", "hr_pip_plan", "monthly_personal_target",
			// The financial-year roll-over (yearstart.go).
			"hr_fiscal_year_rollover", "hr_strategic_priority_cycle", "hr_strategic_priority"},
		filepath.Join(root, "internal", "findingdesk") + sep: {"impact_finding"},
		filepath.Join(root, "internal", "programmedesk") + sep: {"hr_vacancy", "hr_application", "hr_onboarding_plan", "hr_onboarding_task", "hr_performance_review", "hr_offboarding", "staff_profile",
			"hr_safety_incident", "hr_relations_case", "hr_pulse_survey", "hr_pip_plan", "hr_recovery_milestone", "hr_recovery_check_in"},
		filepath.Join(root, "internal", "partnerdesk") + sep: {"partner_assignment"},
		// The help manager (apps.help_center): a draft, who reads it, the
		// pages it explains and the version each step of its review keeps.
		filepath.Join(root, "internal", "helpdesk") + sep: {"help_center_helparticle", "help_center_helparticleversion",
			"help_center_helparticleroleaccess", "help_center_helparticleroutecontext"},
		filepath.Join(root, "internal", "admindesk") + sep: {`"user"`, "admin_ops_work_item", "admin_system_incident", "notification", "activity_catalogue_item", "activity_catalogue_version",
			// A new country's own database only (admindesk/places.go).
			"region", "sub_county", "parish",
			"activity_catalogue_alias", "activity_catalogue_review_queue", "activity_intervention_mapping", "activity_eligibility_rule", "partner_assignment",
			"district", "secondary_district_group", "secondary_district_group_member",
			"staff_profile", "staff_geography_assignment"},
		// The upload pages (apps.schools.upload_service, apps.ssa.upload_service, apps.staff_setup,
		// apps.bulk_completion): a file and its rows as staged, what each came
		// to, and what a confirmed row saves. A file's unknown staff names
		// become accounts still to be set up, or wait in staff set-up.
		filepath.Join(root, "internal", "importbatch") + sep: {"school_import_batch", "school_import_row", "ssa_import_batch", "ssa_import_row",
			"upload_batch", "upload_batch_row_result", "school_change_log", "ssa_record", "ssa_score", "unmatched_ssa_record",
			`"user"`, "staff_profile", "staff_setup_candidate"},
		filepath.Join(root, "internal", "bulkcompletion") + sep: {"bulk_completion_batch", "bulk_completion_row"},
		// A pulse survey's answer, added once and with no name (apps.hr).
		filepath.Join(root, "internal", "pulseanswer") + sep: {"hr_pulse_response"},
		filepath.Join(root, "internal", "qualitydesk") + sep: {"cd_flag", "data_quality_issue"},
		filepath.Join(root, "internal", "pddesk") + sep: {"pd_request", "pd_evidence", "pd_certificate", "pd_fund_request",
			"pd_disbursement", "pd_allocation", "pd_role_allocation", "calendar_block", "hr_cpd_assignment", "hr_skill",
			"hr_employee_skill"},
		// Training ceilings, fiscal years, measurement rules, the year's
		// priorities and how their targets are distributed (apps.hr).
		filepath.Join(root, "internal", "targetdesk") + sep: {"training_ceiling", "training_country_ceiling", "country_report_target",
			"fiscal_year_planning_policy", "activity_intervention_mapping", "hr_strategic_priority_cycle",
			"hr_strategic_priority", "hr_priority_milestone", "hr_milestone_metric_definition", "hr_milestone_allocation",
			"hr_milestone_allocation_amendment", "hr_milestone_period_target", "hr_milestone_target_component",
			"hr_milestone_activity_rule", "hr_priority_import_batch", "hr_priority_import_row", "target_catchup_plan",
			"hr_strategic_priority_role_rule", "hr_extra_assignment", "cce_team_guidance", "cce_team_guidance_receipt",
			"messaging_messagethread", "message"},
		// The Country Director's rate edit (budget_services.upsert_cost_setting;
		// deploy/db/activities_roles.sql): the card superseded by its next
		// version, the rates carried onto it, the rate's history.
		filepath.Join(root, "internal", "costsettings") + sep: {"cost_catalogue", "cost_setting", "cost_setting_history"},
		// The Partner naming who delivers its work (apps.partners.delivery_team).
		filepath.Join(root, "internal", "partnerassigned") + sep: {"activity"},
		// The Loans page's saves (apps.business_transformation.services and
		// loan_tracking): a loan record, its history, Salesforce confirmation
		// and repayment snapshot, and an application's follow-up.
		filepath.Join(root, "internal", "loanrecords") + sep: {"bt_mfi_loan", "bt_loan_status_history", "bt_salesforce_confirmation",
			"bt_repayment_snapshot", "bt_loan_application", "bt_loan_application_follow_up"},
		// The Document Library's saves (apps.documents.services): responses,
		// reading time, comments, versions and publication
		// (deploy/db/documents_roles.sql).
		filepath.Join(root, "internal", "uploadcenter") + sep: {"document_asset", "document_audience_rule", "document_acknowledgement", "document_engagement_session",
			"document_comment", "document_asset", "document_version"},
		// The weekly sample checks (apps.activities.verification_sampling).
		filepath.Join(root, "internal", "iasampling") + sep: {"ia_verification_sample"},
		filepath.Join(root, "internal", "debriefs") + sep: {
			"daily_debrief", "daily_debrief_activity_link", "daily_debrief_recipient",
			// The scheduler's recurring-issue scan (insight_service): its insights.
			"daily_debrief_insight",
			// The scheduler's weekly team reports (weekly_report_service).
			"weekly_debrief_report",
			// The Weekly Debrief Report page's emails.
			"weekly_debrief_report_distribution",
		},
		// My Professional Development's read writes what the existing read
		// writes (owner, 2026-11-16: "Same writes"; docs/migration/68 §68.7;
		// deploy/db/mypd_roles.sql): a course moved on by its dates and the
		// year's allocation; its reminders close through a narrow function.
		filepath.Join(root, "internal", "mypd") + sep: {"pd_request", "pd_allocation"},
		// The outbox's Business Transformation handlers (apps.business_
		// transformation.handlers; deploy/db/activities_roles.sql): a verified
		// SSA's case, trigger, recommendations and the year's policy, insert
		// only; a loan-use verification's requirement and result following
		// the visit's IA state.
		filepath.Join(root, "internal", "btcases") + sep: {
			"bt_policy", "bt_case", "bt_case_trigger", "bt_case_recommendation",
			"bt_loan_verification_requirement", "bt_loan_use_result",
			// The scheduler's loan tracking: its permanent delivery log.
			"bt_loan_tracking_delivery_log",
		},
		// The outbox's Special Project handlers (apps.projects.baselines and
		// handlers; deploy/db/activities_roles.sql): an enrolment's baseline,
		// verdict, follow-up and stamped rule, never a new or removed one.
		filepath.Join(root, "internal", "projectimpact") + sep: {"project_school_assignment"},
		// The outbox's Salesforce and NetSuite handlers (apps.integrations;
		// deploy/db/activities_roles.sql): a reconciled reference's ledger row.
		filepath.Join(root, "internal", "integrationsync") + sep: {"integration_sync"},
		// The outbox's email copies (apps.notifications.email_delivery): a
		// copy's status as it is sent or why it was not.
		filepath.Join(root, "internal", "notifymail") + sep: {"notification_delivery"},
		// The outbox's notification.push (apps.notifications.push): the copy's
		// status and the device's health; nothing inserted or removed.
		filepath.Join(root, "internal", "pushdelivery") + sep: {"notification_delivery", "notification_push_subscription"},
		// The scheduler's target_ledger_sync (apps.targets): the stored
		// achievement ledger, rebuilt; no row removed.
		filepath.Join(root, "internal", "targets") + sep: {"target_achievement_ledger"},
		// The scheduler's data_quality_scan (apps.schools.data_quality): the
		// duplicate pairs it proposes and the quality issues it reconciles.
		filepath.Join(root, "internal", "dataqualityscan") + sep: {"school_duplicate_candidate", "data_quality_issue"},
		// The scheduler's interaction_rollup (apps.telemetry): one row a
		// person a day.
		filepath.Join(root, "internal", "telemetryrollup") + sep: {"interaction_day"},
		// The scheduler's admin_maintenance_generation (apps.admin_ops): a due
		// template's work item, and the template's next due day.
		filepath.Join(root, "internal", "adminops") + sep: {"admin_ops_work_item", "admin_maintenance_template"},
		// The scheduler's closure_checklist_refresh (closure_services): each
		// open activity's stored checklist and blockers.
		filepath.Join(root, "internal", "closurepages") + sep: {"closure_checklist", "closure_blocker"},
		// The scheduler's autopilot_weekly_proposals (apps.autopilot): next
		// week's drafts and their proposed visits.
		filepath.Join(root, "internal", "autopilotjobs") + sep: {"autopilot_proposed_plan", "autopilot_proposed_activity"},
	}
	mechanics := filepath.Join(root, "internal", "ownedschema") + sep
	// The lint describes the DDL it allows as patterns; it runs none.
	lint := filepath.Join(root, "internal", "ownedschema", "lint.go")
	removes := func(statement string) bool {
		upper := strings.ToUpper(statement)
		return strings.Contains(upper, "DROP") || strings.Contains(upper, "TRUNCATE") ||
			strings.Contains(upper, "DELETE") || strings.Contains(upper, "AUTOMIGRATE")
	}
	targetOf := func(source []byte, match []int) string {
		statement := string(source[match[0]:match[1]])
		if strings.HasPrefix(strings.ToUpper(statement), "UPDATE") {
			return strings.TrimSpace(statement[len("UPDATE"):])
		}
		after := strings.TrimSpace(string(source[match[1]:]))
		for _, filler := range []string{"IF NOT EXISTS", "IF EXISTS", "ONLY"} {
			if strings.HasPrefix(strings.ToUpper(after), filler) {
				after = strings.TrimSpace(after[len(filler):])
			}
		}
		return after
	}
	// The removals allowed are the ones the existing code itself makes, each
	// table granted DELETE for it alone (deploy/db): team link rows when a
	// reporting line or a school split changes and a roster entry removed
	// (apps/accounts/supervisor_service.py, apps/partners); a record's scores
	// rewritten by its correction (apps.ssa); a ceiling taken off
	// (apps.targets.training_ceilings); a country target
	// left blank (apps.team_performance.country_targets); a draft priority, milestone or
	// distribution replaced or removed (apps.hr); and an officer taken off
	// guidance not issued yet (apps.cce_leadership.guidance); a user's own
	// district assignments, replaced by a profile save (apps.accounts); and a monthly
	// target an agreement no longer carries (apps.hr.performance_engine); and
	// the unreviewed recommendations a rescan replaces (apps.leadership,
	// apps.budget_intelligence); and a help draft's readers and pages, which
	// its form replaces whole (apps.help_center).
	removable := map[string][]string{
		// People who left a country or stopped being platform administrators,
		// in the front door's own database.
		filepath.Join(root, "internal", "frontdoor") + sep:   {"door.person", "door.platform_admin"},
		filepath.Join(root, "internal", "countrydesk") + sep: {"leadership_decision_insight", "budget_intelligence_insight"},
		filepath.Join(root, "internal", "helpdesk") + sep:    {"help_center_helparticleroleaccess", "help_center_helparticleroutecontext"},
		filepath.Join(root, "internal", "teams") + sep:       {"staff_supervisor_assignment", "partner_member", "partner_school_member"},
		filepath.Join(root, "internal", "admindesk") + sep:   {"secondary_district_group_member", "staff_geography_assignment"},
		// An appointment replaces the person's supervisor, as Teams does.
		filepath.Join(root, "internal", "regionaldesk") + sep: {"staff_supervisor_assignment"},
		filepath.Join(root, "internal", "ssadesk") + sep:      {"ssa_score"},
		filepath.Join(root, "internal", "iadesk") + sep:       {"ia_returned_reason"},
		filepath.Join(root, "internal", "hrdesk") + sep:       {"public_holiday", "calendar_block", "monthly_personal_target"},
		filepath.Join(root, "internal", "targetdesk") + sep: {"training_ceiling", "training_country_ceiling", "country_report_target", "hr_strategic_priority",
			"hr_strategic_priority_role_rule", "hr_priority_milestone", "hr_milestone_target_component", "hr_milestone_activity_rule",
			"hr_milestone_allocation", "hr_milestone_period_target", "cce_team_guidance_receipt"},
	}
	// Making a new country's database is schema work by nature. Only
	// cmd/countryhost can start it, on a server that holds no other system:
	// TestOnlyACountryHostMakesDatabases.
	builder := filepath.Join(root, "internal", "countrybuild") + sep
	allowed := func(path string, source []byte, match []int) bool {
		if strings.HasPrefix(path, builder) {
			return true
		}
		statement := string(source[match[0]:match[1]])
		if removes(statement) {
			if !strings.HasPrefix(strings.ToUpper(statement), "DELETE FROM") {
				return false
			}
			target := targetOf(source, match)
			for dir, tables := range removable {
				for _, table := range tables {
					if strings.HasPrefix(path, dir) && strings.HasPrefix(target, table+" ") {
						return true
					}
				}
			}
			return false
		}
		target := targetOf(source, match)
		if strings.HasPrefix(path, mechanics) {
			return strings.HasPrefix(target, "%s.schema_migration")
		}
		isDDL := regexp.MustCompile(`(?i)^(CREATE|ALTER)`).MatchString(statement)
		for dir, schema := range writers {
			if strings.HasPrefix(path, dir) && !isDDL {
				return strings.HasPrefix(strings.ToLower(target), schema)
			}
		}
		for dir, tables := range existingWriters {
			if !strings.HasPrefix(path, dir) || isDDL {
				continue
			}
			for _, table := range tables {
				if strings.HasPrefix(target, table+" ") || strings.HasPrefix(target, table+"(") || strings.HasSuffix(table, ".") && strings.HasPrefix(target, table) {
					return true
				}
			}
		}
		return false
	}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if entry.Name() == "gen" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		source, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if path == lint {
			return nil
		}
		for _, match := range forbidden.FindAllIndex(source, -1) {
			if !allowed(path, source, match) {
				t.Errorf("%s contains a write or schema statement: %q", path, string(source[match[0]:match[1]]))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The gateway checks the form that asks for a country, with the same code
// that later makes it. It and the scheduler must have no way to start that
// making, nor to open the front door's database.
func TestOnlyACountryHostMakesDatabases(t *testing.T) {
	root := filepath.Join("..", "..")
	makers := map[*regexp.Regexp][]string{
		regexp.MustCompile(`countrybuild\.(New\b|Builder\b)`): {"internal/countryhost/", "cmd/countryhost/"},
		regexp.MustCompile(`frontdoor\.(NewStore\b|Store\b)`): {"cmd/frontdoor/"},
		regexp.MustCompile(`internal/countryhost"`):           {"cmd/countryhost/"},
	}
	if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		name, _ := filepath.Rel(root, path)
		for maker, from := range makers {
			if maker.Match(source) && !slices.ContainsFunc(from, func(dir string) bool { return strings.HasPrefix(filepath.ToSlash(name), dir) }) {
				t.Errorf("%s uses %s", name, maker)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
