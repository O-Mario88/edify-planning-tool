"""
System health — org-wide health counts + mock-data leakage detection.

The CORE RULE: the database is the only runtime source of truth. Production must
never contain mock/demo operational data. The mock-leakage checks below surface
any signal that local-test data has leaked into a production deployment.
"""

from __future__ import annotations

from django.conf import settings
from django.db.models import Count, Exists, F, OuterRef, Prefetch, Q, Sum

from apps.core.enums import PlanningReadiness
from apps.core.models import DataSource
from apps.schools.models import School
from apps.schools.lifecycle_service import active_schools


def report() -> dict:
    schools = active_schools()
    # Single conditional-aggregation query (8 COUNTs → 1 pass) for the org-wide
    # health strip. bySchoolType is built from the same aggregate.
    agg = schools.aggregate(
        total=Count("id"),
        client=Count("id", filter=Q(school_type="client")),
        core=Count("id", filter=Q(school_type="core")),
        champion=Count("id", filter=Q(school_type="champion")),
        ssa_done=Count("id", filter=Q(current_fy_ssa_status="done")),
        clustered=Count("id", filter=Q(cluster_status="clustered")),
        unclustered=Count("id", filter=Q(cluster_status="unclustered")),
        planning_ready=Count(
            "id",
            filter=Q(planning_readiness__in=PlanningReadiness.planning_ready_values()),
        ),
    )
    total = agg["total"] or 0
    ssa_done = agg["ssa_done"] or 0
    data = {
        "fy": _fy(),
        "schoolsTotal": total,
        "bySchoolType": {
            "client": agg["client"],
            "core": agg["core"],
            "champion": agg["champion"],
        },
        "ssaDone": ssa_done,
        "ssaMissing": total - ssa_done,
        "clustered": agg["clustered"],
        "unclustered": agg["unclustered"],
        "planningReady": agg["planning_ready"],
    }
    data["platform"] = _platform()
    data["mockDataLeakage"] = _mock_leakage()
    data["workflowIssues"] = _workflow_issues()
    data["permissionAudit"] = _permission_guards_audit()
    data["routeIntelligence"] = _route_intelligence()
    data["uiQuality"] = _ui_quality()
    data["professionalDevelopment"] = _professional_development()
    data["auditChainIntegrity"] = _audit_chain_integrity()
    data["backgroundAutomation"] = _background_automation()
    data["authLockout"] = _auth_lockout()
    data["adminOps"] = _admin_ops()
    data["documents"] = _documents()
    data["unmatchedSsa"] = _unmatched_ssa()
    data["schoolActions"] = _school_actions()
    data["financeIntegrity"] = _finance_integrity()
    data["evidenceStorage"] = _evidence_storage()
    data["documentationCoverage"] = _documentation_coverage()
    data["referentialIntegrity"] = _referential_integrity()
    data["activityCatalogue"] = _activity_catalogue()
    data["schedulingRules"] = _scheduling_rules()
    data["workPlan"] = _work_plan()
    data["strategicPriorities"] = _strategic_priorities()
    data["projectPriorities"] = _project_priorities()
    data["planningOversight"] = _planning_oversight()
    data["portfolioAccess"] = _portfolio_access()
    data["interactionTelemetry"] = _interaction_telemetry()
    data["routePerformance"] = _route_performance()
    data["dataQuality"] = _data_quality()
    data["outbox"] = _outbox()
    data["integrations"] = _integrations()
    return data


def _portfolio_access() -> dict:
    """The direct-portfolio / team-oversight boundary, checked live.

    Wrapped like its neighbours: a failing probe must not take the report down.
    """
    try:
        from apps.system_health.portfolio_access_health import report as portfolio

        return portfolio()
    except Exception as exc:  # noqa: BLE001
        return {
            "clean": False,
            "issueCount": 1,
            "checks": [],
            "error": str(exc),
        }


def _planning_oversight() -> dict:
    """Invariants behind the PL and CD planning-oversight pages.

    Wrapped like its neighbours: one failing check must not take the whole
    health report down, because the report is what people use to find out
    something is failing.
    """
    try:
        from apps.system_health.planning_oversight_health import report as oversight

        return oversight()
    except Exception as exc:  # noqa: BLE001
        return {"clean": False, "issueCount": 0, "checks": [], "error": str(exc)}


def _work_plan() -> dict:
    """Non-school programme activity integrity (§35 — dated, owned,
    rationalized, cross-month cost allocated)."""
    try:
        from apps.activities.work_plan_health import work_plan_health

        return work_plan_health()
    except Exception:  # noqa: BLE001 — health must remain inspectable
        return {"healthy": False, "checks": []}


def _activity_catalogue() -> dict:
    try:
        from apps.activity_catalogue.health import catalogue_health

        return catalogue_health()
    except Exception:  # noqa: BLE001 — health must remain inspectable
        return {"healthy": False, "checks": []}


def _scheduling_rules() -> dict:
    """Whether ordinary support is still schedulable, and whether certified
    agency bookings reached the people who must act on them."""
    try:
        from apps.activity_catalogue.scheduling_health import scheduling_health

        return scheduling_health()
    except Exception:  # noqa: BLE001 — health must remain inspectable
        return {"healthy": False, "checks": []}


def _strategic_priorities() -> dict:
    try:
        from apps.hr.priority_health import priority_health

        return priority_health()
    except Exception:  # noqa: BLE001 — health must remain inspectable
        return {"healthy": False, "checks": []}


def _project_priorities() -> dict:
    try:
        from apps.projects.health import project_priority_health

        return project_priority_health()
    except Exception:  # noqa: BLE001 — health must remain inspectable
        return {"healthy": False, "checks": []}


def _platform() -> dict:
    """Infrastructure conditions that fail without erroring: migration drift,
    a delivery channel that silently fell back to the console, a cache that
    degraded to per-process."""
    try:
        from apps.core.health import platform_health

        return platform_health()
    except Exception:  # noqa: BLE001 — the health page must render regardless
        return {"checks": []}


def _referential_integrity() -> dict:
    """School references held in plain CharFields that resolve to no school.

    The database cannot enforce these, so until this check existed a row
    pointing at a school that was never imported was indistinguishable from a
    valid one.
    """
    from apps.system_health.referential_integrity import referential_integrity

    return referential_integrity()


def _evidence_storage() -> dict:
    """Persistent evidence storage writability + free-space checks (§41:
    "Storage failure") — runtime, not just at-boot (apps.core.boot_gates
    only covers static assets at process start)."""
    try:
        from apps.evidence.health import evidence_storage_health

        return evidence_storage_health()
    except Exception:  # noqa: BLE001 — the health page must render regardless
        return {"checks": []}


def _documentation_coverage() -> dict:
    """Knowledge Center route/status drift summary for authorised operations."""
    try:
        from apps.help_center.services import documentation_drift_report

        report = documentation_drift_report()
        return {
            "coveragePercent": report["coverage_percent"],
            "missingRoutes": len(report["missing_routes"]),
            "unknownStatuses": len(report["unknown_statuses"]),
            "overdueArticles": len(report["overdue_articles"]),
        }
    except Exception as exc:  # health must remain available during a docs failure
        return {"coveragePercent": None, "error": str(exc)}


def _background_automation() -> dict:
    """Scheduler + periodic-job health (audit Issue 2 / §9)."""
    try:
        from apps.realtime.health import background_automation_health

        return background_automation_health()
    except Exception:  # noqa: BLE001 — the health page must render regardless
        return {"checks": []}


def _auth_lockout() -> dict:
    """Authentication lockout unification checks (Issue 3 of the audit) —
    backend drift, legacy lock record consistency, escalated-account
    visibility."""
    try:
        from apps.accounts.health import auth_lockout_health

        return auth_lockout_health()
    except Exception:  # noqa: BLE001 — the health page must render regardless
        return {"checks": []}


def _documents() -> dict:
    """Document Library health: audience, ownership, agreement wording,
    effective dates, previews, Help mapping, version pointers, acknowledgement
    overdue and disagreement review."""
    try:
        from apps.documents.health import document_health

        return document_health()
    except Exception:  # noqa: BLE001 — the health page must render regardless
        return {"checks": []}


def _admin_ops() -> dict:
    """Platform-operations health: incident acknowledgement, support triage,
    incident ownership, maintenance generation, notification lifecycle, and the
    Admin business-mutation boundary itself."""
    try:
        from apps.admin_ops.health import admin_ops_health

        return admin_ops_health()
    except Exception:  # noqa: BLE001 — the health page must render regardless
        return {"checks": []}


def _finance_integrity() -> dict:
    """Is the money in the week the work is, and asked for once?

    Each of these looks for a relationship defect: every record involved is
    individually valid, and only the link between them is wrong — which is why
    they survive until someone reconciles by hand.
    """
    try:
        from apps.budget.health import finance_integrity_health

        return finance_integrity_health()
    except Exception:  # noqa: BLE001 — the health page must render regardless
        return {"checks": []}


def _unmatched_ssa() -> dict:
    """/ssa/unmatched queue size/staleness/suggestion-coverage checks
    (Issue 5 of the audit)."""
    try:
        from apps.ssa.health import unmatched_ssa_health

        return unmatched_ssa_health()
    except Exception:  # noqa: BLE001 — the health page must render regardless
        return {"checks": []}


def _school_actions() -> dict:
    """The unassigned-action queue: is the sweep running, is the backlog being
    chased, and is the queue draining because work got done or because rows
    were closed by hand?"""
    try:
        from apps.planning.action_health import school_action_health

        return school_action_health()
    except Exception:  # noqa: BLE001 — the health page must render regardless
        return {"checks": []}


def _interaction_telemetry() -> dict:
    """The Staff Time Standard's instrument (docs/STAFF_TIME_STANDARD.md):
    role-population percentiles of active administration time, plus checks
    that the measurement itself is alive. Aggregate only — by the standard's
    §5 this payload never names an individual."""
    try:
        from apps.telemetry.health import interaction_telemetry_health

        return interaction_telemetry_health()
    except Exception:  # noqa: BLE001 — the health page must render regardless
        return {"checks": [], "report": None, "enabled": False}


def _route_performance() -> dict:
    """Which pages are slow, and whether they are slow or queued: per-route
    percentiles from the interaction telemetry (apps.telemetry.performance).
    Aggregate only — routes and roles, never people."""
    try:
        from apps.telemetry.performance import route_performance_health

        return route_performance_health()
    except Exception:  # noqa: BLE001 — the health page must render regardless
        return {"checks": [], "report": None}


def _data_quality() -> dict:
    """Directory hygiene queues (roadmap Phase 1b): open issues, proposed
    duplicates, coordinate coverage and portfolio capacity — each check
    pointing at its owned, self-closing queue."""
    try:
        from apps.system_health.data_quality_health import data_quality_health

        return data_quality_health()
    except Exception:  # noqa: BLE001 — the health page must render regardless
        return {"checks": [], "summary": None}


def _outbox() -> dict:
    """The durable event backbone (roadmap Phase 2): queue depth, oldest
    pending age and dead letters — with the replay path on every failure."""
    try:
        from apps.outbox.health import outbox_health

        return outbox_health()
    except Exception:  # noqa: BLE001 — the health page must render regardless
        return {"checks": [], "summary": None}


def _integrations() -> dict:
    """The external-sync ledger's reader (audit finding: it was write-only):
    per-system reconciled counts beside the enable flags."""
    try:
        from apps.integrations.health import integrations_health

        return integrations_health()
    except Exception:  # noqa: BLE001 — the health page must render regardless
        return {"checks": [], "systems": []}


def _audit_chain_integrity() -> dict:
    """Re-verify the audit log's hash chain (apps.audit.services.verify_chain)
    so the tamper-evidence claim is actually exercised on every System Health
    scan rather than sitting unused."""
    try:
        from apps.audit.services import verify_chain

        from datetime import timedelta

        from django.utils import timezone

        from apps.audit.models import AuditLog

        result = verify_chain()
        # Rows are chained when their transaction commits; one still unsealed
        # minutes later means that seal never ran (the scheduled seal retries).
        unsealed = AuditLog.objects.filter(
            seq__isnull=True, created_at__lt=timezone.now() - timedelta(minutes=10)
        ).count()
        return {
            "clean": result["ok"] and not unsealed,
            "brokenAt": result["brokenAt"],
            "unsealedRows": unsealed,
        }
    except Exception as exc:  # noqa: BLE001 — the health page must render regardless
        return {"clean": None, "brokenAt": None, "error": str(exc)}


def _professional_development() -> dict:
    """Professional Development checks (mandate §36) — certificate/NetSuite
    closure gates, self-approval/signoff leaks, stale-queue backlogs."""
    try:
        from apps.professional_development.health import pd_health_checks

        return pd_health_checks()
    except Exception:  # noqa: BLE001 — the health page must render regardless
        return {"checks": []}


def _ui_quality() -> dict:
    """Gold Standard UI lints (mock data, emojis, dead links, static chart
    series, uncompiled responsive variants, light-only chart grids)."""
    try:
        from apps.system_health.ui_quality import ui_quality_checks

        return ui_quality_checks()
    except Exception:  # noqa: BLE001 — the health page must render regardless
        return {"checks": []}


def _route_intelligence() -> dict:
    """Route Intelligence checks (route batches vs cost batches, location data
    quality, district-rule violations, working-day overloads) — mandate §14."""
    try:
        from apps.routes.health import route_intelligence_checks

        return route_intelligence_checks()
    except Exception:  # noqa: BLE001 — the health page must render regardless
        return {}


def _fy() -> str:
    from apps.core.fy import get_operational_fy

    return get_operational_fy()


#: Work that carries no cost lines by design: not planned, called off, or a
#: visit request awaiting its school owner (Go's internal/adminpanel reads
#: the same list from rules.json).
MISSING_LINE_EXEMPT_STATUSES = (
    "not_planned",
    "cancelled",
    "deferred",
    "rejected",
    "awaiting_owner_approval",
)


def activities_missing_cost_lines():
    """Cost-bearing scheduled activities carrying no budget/cost line.

    Zero-cost work is a valid ledger state (notably imported historic work and
    partner-delivered SSA collection). Treating every such row as a broken
    budget made System Health permanently red even though no money needed
    reconciling. This predicate intentionally matches the deterministic repair
    command: a missing line is a defect only when the persisted estimate says
    the activity carries cost.

    Broken out as its own function so other pages (e.g. the admin dashboard)
    can surface this exact real count without running the full ``report()``.
    """
    from apps.activities.models import Activity
    from apps.activities.online_training import ONLINE_TRAINING
    from apps.activities.pair_costing import (
        DELIVERED_PAIR_TRAINING,
        UNCOSTED_PAIR_TRAINING,
    )

    active = Activity.objects.filter(deleted_at__isnull=True)
    # A visit request awaiting its school owner is priced when the owner
    # approves it (apps.planning.visit_requests._price), so it has no lines yet.
    scheduled = active.exclude(status__in=MISSING_LINE_EXEMPT_STATUSES).exclude(
        UNCOSTED_PAIR_TRAINING | DELIVERED_PAIR_TRAINING | ONLINE_TRAINING
    )
    return (
        scheduled.annotate(cost_line_count=Count("schedule_cost_lines"))
        .filter(cost_line_count=0)
        # A missing line is a defect when the estimate says the activity
        # carries cost, OR when catalogue-governed DATED work has no lines at
        # all — the costing service writes lines (zero-amount ones included)
        # for every dated schedule, so "no lines" there means the writer never
        # ran, even if the estimate reads 0 (2026-08-12 audit L-9). Ungoverned
        # legacy imports (no catalogue item) keep the estimate-only predicate
        # so historic zero-cost work stays green.
        .filter(
            Q(est_cost_cents__gt=0)
            | Q(catalogue_item_id__isnull=False, scheduled_date__isnull=False)
        )
    )


def missing_cost_lines_count() -> int:
    return activities_missing_cost_lines().count()


def _mock_leakage() -> dict:
    """Detect mock/demo data in the runtime database. In production EVERY one of
    these should be zero/empty; a non-zero count is a critical finding."""
    # 1) Local-test records present?
    local_test_schools = School.objects.filter(
        source=DataSource.LOCAL_TEST_UPLOAD.value
    ).count()
    # 2) Mock/seed flags on in production?
    flags = {
        "isProduction": settings.IS_PRODUCTION,
        "enableMockData": getattr(settings, "ENABLE_MOCK_DATA", False),
        "enableDevSeed": getattr(settings, "ENABLE_DEV_SEED", False),
        "enableDevImports": getattr(settings, "ENABLE_DEV_IMPORTS", False),
        "partnerRoleBridge": getattr(settings, "PARTNER_ROLE_BRIDGE", False),
    }
    violations = []
    if settings.IS_PRODUCTION:
        if local_test_schools:
            violations.append(
                f"{local_test_schools} schools tagged source=local_test_upload found in production."
            )
        for flag in (
            "enableMockData",
            "enableDevSeed",
            "enableDevImports",
            "partnerRoleBridge",
        ):
            if flags[flag]:
                violations.append(f"{flag} is ON in production — must be false.")
    return {
        "localTestSchools": local_test_schools,
        "flags": flags,
        "violations": violations,
        "clean": len(violations) == 0,
    }


def cluster_meeting_lines_off_recipe():
    """Saved cost lines on a cluster meeting that no meeting recipe wrote.

    What belongs on a meeting is read from the costing recipe
    (``cluster_meeting_rate_keys``): the participants' snacks, the room, the
    handouts and the staff member's day. This check used to keep its own
    list, which still said a meeting is snacks alone, so the room the recipe
    charges every meeting was reported as a wrong cost. Beside the recipe's
    own rates a meeting may carry:

    * its share of the shared field day, which the Daily Visit Batch writes
      under the same day keys;
    * a rate an earlier recipe charged it, on a line saved at the time;
    * a cost the Country Director linked to the meeting's catalogue item.

    * the facilitation fee, on a meeting a partner facilitates (owner,
      2026-10-02).

    Everything else is reported: a legacy venue, mobilisation or lump-sum
    key, a facilitation fee on a meeting staff run themselves, a training's
    meals rate.
    """
    from apps.activities.models import ActivityScheduleCostLine
    from apps.budget.costing import CLUSTER_MEETING_TYPES, cluster_meeting_rate_keys
    from apps.budget.models import CostSetting
    from apps.budget.reference import CLUSTER_MEETING_FORMER_RATE_KEYS
    from apps.daily_visit_batches.pricing import KEY_LABELS as day_pool_keys

    linked_to_its_catalogue_item = CostSetting.objects.filter(
        key=OuterRef("cost_setting_key"),
        catalogue_item_id=OuterRef("activity_catalogue_item_id"),
    )
    return (
        ActivityScheduleCostLine.objects.filter(
            activity__activity_type__in=CLUSTER_MEETING_TYPES
        )
        .exclude(
            cost_setting_key__in=cluster_meeting_rate_keys()
            | CLUSTER_MEETING_FORMER_RATE_KEYS
            | set(day_pool_keys)
        )
        .exclude(Exists(linked_to_its_catalogue_item))
        .exclude(
            Q(cost_setting_key="group_training_facilitation_fee")
            & Q(activity__facilitating_partner_id__isnull=False)
            & ~Q(activity__facilitating_partner_id="")
        )
    )


def _workflow_issues() -> dict:
    """Detect data/workflow + finance-integrity conditions that make a demo or
    approval chain unsafe. Every check is a DB aggregation, not a Python loop."""
    from apps.activities.models import Activity, ActivityScheduleCostLine
    from apps.evidence.models import EvidenceRecord

    active = Activity.objects.filter(deleted_at__isnull=True)
    scheduled = active.exclude(
        status__in=["not_planned", "cancelled", "deferred", "rejected"]
    )
    missing_cost_lines = missing_cost_lines_count()
    missing_rates = scheduled.filter(cost_missing=True).count()

    # Resolved through the private store's own guard rather than joined here:
    # an invalid key is itself a missing file, and counting it as one is more
    # honest than allowing a database value to address an arbitrary object.
    from apps.core.exceptions import BadRequest
    from apps.core.private_storage import file_exists
    from apps.evidence.services import EVIDENCE_NAMESPACE

    # Each probe is a round trip to the object store (a HEAD request on
    # Spaces), so the report checks the most recent uploads, not every file
    # ever stored: probing the whole archive grew with every upload and could
    # hold a web worker for minutes on a cold cache.
    evidence_probe_limit = int(
        getattr(settings, "SYSTEM_HEALTH_EVIDENCE_PROBE_LIMIT", 300) or 300
    )
    missing_evidence_files = 0
    evidence_checked = 0
    for evidence in (
        EvidenceRecord.objects.filter(quarantined=False)
        .order_by("-created_at")
        .only("uri")[:evidence_probe_limit]
    ):
        evidence_checked += 1
        try:
            present = file_exists(EVIDENCE_NAMESPACE, evidence.uri)
        except BadRequest:
            present = False
        if not present:
            missing_evidence_files += 1
    evidence_total = (
        EvidenceRecord.objects.filter(quarantined=False).count()
        if evidence_checked >= evidence_probe_limit
        else evidence_checked
    )

    # ── Finance-integrity checks ─────────────────────────────────────────────
    # Activity total ≠ sum of its budget lines (a reconciliation break). One
    # grouped read; this loaded every priced activity's lines one at a time.
    line_sum_mismatch = sum(
        1
        for line_total, estimate in scheduled.exclude(est_cost_cents=0)
        .annotate(line_total=Sum("schedule_cost_lines__amount"))
        .values_list("line_total", "est_cost_cents")
        if line_total and line_total != estimate
    )

    cluster_meeting_with_wrong_cost = cluster_meeting_lines_off_recipe().count()

    # Trainings (group training) without a participant count.
    training_no_participants = (
        scheduled.filter(
            activity_type__in=[
                "training",
                "cluster_training",
                "core_training",
                "school_improvement_training",
            ]
        )
        .filter(
            teachers_attended__isnull=True,
            leaders_attended__isnull=True,
            other_participants__isnull=True,
            expected_participants__isnull=True,
        )
        .count()
    )

    # Use the same operational-FY catalogue resolver as previews and schedule
    # writes. A catalogue for another FY must not make this health check green.
    from apps.budget.costing_service import active_catalogue as _active_catalogue

    _active_cat = _active_catalogue()
    missing_active_catalogue = 0 if _active_cat else 1

    # Advance disbursed before responsible confirmation (finance-safety breach).
    from apps.fund_requests.models import AdvanceRequest, AdvanceRequestStatus

    early_disbursement = AdvanceRequest.objects.filter(
        status=AdvanceRequestStatus.DISBURSED,
        confirmed_at__isnull=True,
    ).count()

    # ── Staff-ownership integrity checks ─────────────────────────────────────
    from apps.schools.models import School as _School
    from apps.accounts.models import (
        StaffProfile,
        StaffSetupCandidate,
        StaffSupervisorAssignment,
    )

    unmatched_staff_schools = _School.objects.filter(
        account_owner_status="unmatched"
    ).count()
    ambiguous_staff_schools = _School.objects.filter(
        account_owner_status="ambiguous"
    ).count()
    pending_candidates = StaffSetupCandidate.objects.filter(
        status="pending_profile"
    ).count()
    # CCEOs without a PL supervisor (the chain gap that blocks PL team scope).
    cceo_ids = StaffProfile.objects.filter(
        user__active_role="CCEO", deleted_at__isnull=True
    ).values_list("id", flat=True)
    cceos_without_supervisor = (
        StaffProfile.objects.filter(id__in=cceo_ids)
        .annotate(
            supervised=Exists(
                StaffSupervisorAssignment.objects.filter(supervisee_id=OuterRef("id"))
            )
        )
        .filter(supervised=False)
        .count()
    )

    # ── Performance-integrity checks ─────────────────────────────────────────
    from apps.targets.performance import ACHIEVED_STATUSES as _DONE

    # Completed activities missing evidence or Activity Code (counted as achieved
    # by status but not by the strict evidence rule — a counting risk).
    done_no_evidence = (
        Activity.objects.filter(status__in=_DONE, deleted_at__isnull=True)
        .exclude(evidence_status="accepted")
        .count()
    )
    done_no_code = Activity.objects.filter(
        status__in=_DONE, deleted_at__isnull=True, salesforce_activity_id=""
    ).count()

    # ── Activity Closure & Analytics Workflow Breaks ──────────────────────────
    from apps.core.enums import ActivityStatus

    unclustered_schools = active_schools().filter(cluster_status="unclustered").count()
    stuck_in_planning = active.filter(status=ActivityStatus.PLANNED).count()
    partner_scheduled_missing = active.filter(
        status=ActivityStatus.ASSIGNED_TO_PARTNER
    ).count()

    # IA skipped: Closed activity where checklist shows IA not verified
    ia_skipped = (
        active.filter(status=ActivityStatus.CLOSED)
        .exclude(closure_checklist__ia_verified=True)
        .count()
    )

    # Accounts cleared before IA verified. Only where money was involved: the
    # checklist marks work that needs no finance as cleared by definition,
    # which counted unpriced visit requests as cleared ahead of IA. Accountant
    # confirmation follows IA verification in the chain, so it is not early.
    accounts_clearance_before_ia = (
        active.filter(
            closure_checklist__accounts_cleared=True,
            closure_checklist__finance_required=True,
        )
        .exclude(
            status__in=[
                ActivityStatus.IA_VERIFIED,
                ActivityStatus.ACCOUNTANT_CONFIRMED,
                ActivityStatus.CLOSED,
            ]
        )
        .count()
    )

    # Closed activity missing NetSuite ID
    netsuite_id_missing = (
        active.filter(status=ActivityStatus.CLOSED)
        .exclude(completed_snapshot__netsuite_expense_id__isnull=False)
        .count()
    )

    # Closed activity missing analytics publish confirmation
    closed_missing_analytics = (
        active.filter(status=ActivityStatus.CLOSED)
        .exclude(analytics_publish_record__status="published")
        .count()
    )

    # ── Workflow-consistency checks (clustering → planning → partner → project) ─
    from apps.clusters.models import (
        Cluster,
        SchoolClusterAssignment,
    )
    from apps.partners.models import Partner, PartnerAssignment, PartnerMember
    from apps.projects.models import ProjectSchoolAssignment

    fy = _fy()
    live_schools = active_schools()

    # Clustered schools whose readiness state keeps them out of Planning.
    planning_visible_readiness = [
        "ready_for_support_planning",
        "ready_for_baseline_ssa",
    ]
    clustered_not_in_planning = (
        live_schools.filter(cluster_status="clustered")
        .exclude(planning_readiness__in=planning_visible_readiness)
        .count()
    )
    legacy_or_unknown_readiness = live_schools.exclude(
        planning_readiness__in=PlanningReadiness.values
    ).count()

    # School.cluster_id is the canonical membership source. The assignment table
    # is a compatibility projection and must be an exact mirror, never a second
    # reader-facing source of truth.
    active_cluster_ids = Cluster.objects.filter(
        deleted_at__isnull=True, status="active"
    ).values("id")
    clustered_invalid_pointer = (
        live_schools.filter(cluster_status="clustered")
        .filter(
            Q(cluster_id__isnull=True)
            | Q(cluster_id="")
            | ~Q(cluster_id__in=active_cluster_ids)
        )
        .count()
    )
    matching_assignment_school_ids = SchoolClusterAssignment.objects.filter(
        cluster_id=F("school__cluster_id"), school__deleted_at__isnull=True
    ).values("school_id")
    missing_assignment_projection = (
        live_schools.exclude(cluster_id__isnull=True)
        .exclude(cluster_id="")
        .exclude(id__in=matching_assignment_school_ids)
        .count()
    )
    incorrect_assignment_projection = (
        SchoolClusterAssignment.objects.filter(school__deleted_at__isnull=True)
        .filter(
            Q(school__cluster_id__isnull=True)
            | Q(school__cluster_id="")
            | ~Q(cluster_id=F("school__cluster_id"))
        )
        .count()
    )
    cluster_membership_projection_drift = (
        missing_assignment_projection + incorrect_assignment_projection
    )

    # §14 membership invariants: a school belongs in a cluster owned by the
    # person who owns the school, in the school's own district, covering the
    # school's own sub-county. Every write path refuses a violation now; these
    # count the rows that predate the rule, so the number is visible here and
    # not only to whoever remembers to run audit_portfolio_ownership.
    #
    # Counted by grouping rather than by walking schools: the audit command
    # caps its row list so a report stays readable, and a *count* that inherits
    # that cap silently reads "700 problems" when there are 17,000. One grouped
    # query over the membership, compared in Python because the owner columns
    # hold either a StaffProfile id or a User id and only Python knows both
    # spellings of the same person.
    from apps.accounts.models import StaffProfile as _StaffProfile

    _identity = {}
    for _pid, _uid in _StaffProfile.objects.values_list("id", "user_id"):
        pair = {i for i in (_pid, _uid) if i}
        for i in pair:
            _identity[i] = pair

    def _variants(raw):
        raw = (raw or "").strip()
        return _identity.get(raw, {raw} if raw else set())

    owned_clusters = {
        c["id"]: c
        for c in Cluster.objects.filter(deleted_at__isnull=True).values(
            "id", "responsible_staff_id", "district_id", "sub_county_id"
        )
    }
    # Geography is no longer part of this check (owner, 2026-09-21). A school
    # joins any active cluster belonging to its own owner, in any district, so
    # a membership whose cluster sits elsewhere is a deliberate arrangement
    # rather than drift. Counting it would have put a permanent red row on
    # System Health for work the platform now invites — the same failure as a
    # ratchet alarming for ever on correctly-completed work. The PORTFOLIO
    # half survives, because that rule did not change.
    membership_owner_mismatch = 0
    for group in (
        live_schools.exclude(cluster_id__isnull=True)
        .exclude(cluster_id="")
        .values("cluster_id", "account_owner_id")
        .annotate(n=Count("id"))
    ):
        cluster = owned_clusters.get(group["cluster_id"])
        if cluster is None:
            # A pointer at a deleted cluster is already counted by
            # clustered_invalid_pointer; do not double-report it here.
            continue
        cluster_owner = (cluster["responsible_staff_id"] or "").strip()
        if cluster_owner and cluster_owner not in _variants(group["account_owner_id"]):
            membership_owner_mismatch += group["n"]

    # Partner-assignment statuses. Pending = handed to partner but not yet
    # scheduled; active additionally includes partner_scheduled (mirrors
    # apps/planning/planning_service.py).
    pending_partner_statuses = [
        "assigned",
        "pending_scheduling",
        "partner_pending_schedule",
        "assigned_to_partner_pending_scheduling",
    ]
    active_partner_statuses = pending_partner_statuses + ["partner_scheduled"]

    # Partner-assigned schools still rendered actionable in Staff Planning.
    # A school a Partner supports stays there on purpose (owner, 2026-09-23),
    # so it is an exception only while that rule is switched off.
    from apps.partners.support_responsibility import visibility_enabled

    partner_assigned_still_staff_planning = (
        0
        if visibility_enabled()
        else PartnerAssignment.objects.filter(
            status__in=pending_partner_statuses,
            school__deleted_at__isnull=True,
            school__planning_readiness__in=PlanningReadiness.planning_ready_values(),
        ).count()
    )

    # Partner work the partner can never see: active assignments whose partner
    # has no account to sign in with, its own or a team member's (owner,
    # 2026-10-09), plus partner-delivery activities with no partner set.
    partner_assignments_no_user = (
        PartnerAssignment.objects.filter(
            status__in=active_partner_statuses, partner__user__isnull=True
        )
        .exclude(
            partner_id__in=PartnerMember.objects.filter(
                active=True, user__isnull=False
            ).values("partner_id")
        )
        .count()
    )
    partner_activities_unassigned = (
        active.filter(delivery_type="partner")
        .filter(Q(assigned_partner_id__isnull=True) | Q(assigned_partner_id=""))
        .count()
    )
    partner_assignments_invisible = (
        partner_assignments_no_user + partner_activities_unassigned
    )

    # partner_scheduled activities whose assigned partner has no user link —
    # scheduled work that appears in no Partner Plan.
    partner_ids_with_user = Partner.all_objects.filter(user__isnull=False).values_list(
        "id", flat=True
    )
    partner_scheduled_no_partner_plan = (
        active.filter(
            delivery_type="partner",
            status=ActivityStatus.PARTNER_SCHEDULED,
            assigned_partner_id__isnull=False,
        )
        .exclude(assigned_partner_id="")
        .exclude(assigned_partner_id__in=partner_ids_with_user)
        .count()
    )

    # Partner-delivery activities with no staff monitor — invisible to staff
    # My Plan monitoring.
    partner_missing_monitoring = (
        active.filter(delivery_type="partner")
        .filter(Q(monitored_by_staff_id__isnull=True) | Q(monitored_by_staff_id=""))
        .count()
    )

    # Staff-delivery scheduled activities with no responsible staff — they
    # appear in nobody's My Plan.
    staff_scheduled_no_owner = (
        active.filter(delivery_type="staff", status=ActivityStatus.SCHEDULED)
        .filter(Q(responsible_staff_id__isnull=True) | Q(responsible_staff_id=""))
        .count()
    )

    # Cluster-scoped activities without a cluster.
    cluster_activity_missing_cluster = active.filter(
        activity_type__startswith="cluster", cluster__isnull=True
    ).count()

    # Project schools with no project activity this FY (missing from PC planning).
    project_school_ids = (
        ProjectSchoolAssignment.objects.filter(school__deleted_at__isnull=True)
        .values_list("school_id", flat=True)
        .distinct()
    )
    school_ids_with_project_activity = (
        active.filter(fy=fy, project_id__isnull=False, school_id__isnull=False)
        .exclude(project_id="")
        .values_list("school_id", flat=True)
    )
    project_schools_no_activity = (
        live_schools.filter(id__in=project_school_ids)
        .exclude(id__in=school_ids_with_project_activity)
        .count()
    )

    # Project activities with no responsible staff.
    project_activities_unowned = (
        active.filter(project_id__isnull=False)
        .exclude(project_id="")
        .filter(Q(responsible_staff_id__isnull=True) | Q(responsible_staff_id=""))
        .count()
    )

    # Budget lines missing their catalogue reference (unauditable pricing).
    budget_lines_missing_catalogue = (
        ActivityScheduleCostLine.objects.filter(activity__deleted_at__isnull=True)
        .filter(
            Q(catalogue_id__isnull=True)
            | Q(catalogue_id="")
            | Q(catalogue_version__isnull=True)
        )
        .count()
    )

    # Active-plan activities with no planned date.
    active_plan_missing_date = active.filter(
        status__in=[
            ActivityStatus.SCHEDULED,
            ActivityStatus.PARTNER_SCHEDULED,
            ActivityStatus.IN_PROGRESS,
        ],
        planned_date__isnull=True,
    ).count()

    # Confirmed/approved/disbursed weekly fund requests whose LIVE scheduled
    # cost lines (what a re-sync would compute right now) no longer match the
    # frozen total. generate_weekly_fund_request() deliberately stops syncing
    # a request's total/lines once it leaves the draft state
    # (pending_responsible_confirmation) — a later reschedule/cancellation in
    # that week can't silently rewrite an approved figure — so this check
    # can't just compare a request against its OWN (equally frozen) lines; it
    # has to recompute the live sum the same way the generator would.
    from apps.fund_requests.fundable import fundable_lines
    from apps.fund_requests.models import WeeklyFundRequest

    confirmed_wfrs_drifted = 0
    # Only the frozen PRE-disbursement stages can meaningfully drift: owner-
    # held statuses (draft and returned) rebuild live so they never drift, and
    # once money moves (disbursed / self-funded settlement) the request is a
    # historical record whose own lines the fundable predicate rightly
    # excludes. The live sum is computed with the SAME shared predicate the
    # generator uses (fundable_lines); the old cancelled-only approximation
    # flagged false drift whenever a partner or deferred activity shared the
    # week.
    for _wfr in WeeklyFundRequest.objects.filter(
        status__in=("submitted_to_pl", "submitted_to_cd", "confirmed_for_advance")
    ).only(
        "id", "responsible_user", "week_start_date", "week_end_date", "total_amount"
    ):
        _live_sum = (
            fundable_lines(
                ActivityScheduleCostLine.objects.filter(
                    responsible_user=_wfr.responsible_user,
                    planned_date__gte=_wfr.week_start_date,
                    planned_date__lte=_wfr.week_end_date,
                )
            ).aggregate(s=Sum("amount"))["s"]
            or 0
        )
        if _live_sum != _wfr.total_amount:
            confirmed_wfrs_drifted += 1

    # The health gate and both My Plan feeds share the same exclusion contract.
    # Counting every terminal Activity in PostgreSQL here used to report all
    # correctly-archived history as "still returned by My Plan", even though
    # both feed queries already excluded it.
    from apps.my_plan.services import ACTIVE_MY_PLAN_EXCLUDED_STATUSES

    terminal_statuses = {
        ActivityStatus.CLOSED,
        ActivityStatus.CANCELLED,
        ActivityStatus.REJECTED,
    }
    unexcluded_terminal_statuses = terminal_statuses.difference(
        ACTIVE_MY_PLAN_EXCLUDED_STATUSES
    )
    closed_still_in_my_plan = (
        active.filter(status__in=unexcluded_terminal_statuses, fy=fy).count()
        if unexcluded_terminal_statuses
        else 0
    )

    # ── Daily Visit Batch integrity checks ───────────────────────────────────
    from apps.daily_visit_batches.models import DailyVisitBatch
    from apps.daily_visit_batches.pricing import (
        ACCOMMODATION_KEYS,
        DAILY_BATCH_ELIGIBLE_TYPES,
        REQUIRED_KEYS,
    )
    from apps.geography.models import District

    # Districts with no primary/secondary classification. A visit is priced by
    # where its traveller is based (apps.daily_visit_batches.districts); the
    # district's own mark answers only for field staff with no primary district
    # on their profile, so it is missed only while there are any. Actionable at
    # /admin-panel/region-district-setup.
    from apps.accounts.models import StaffProfile
    from apps.daily_visit_batches.districts import holds_field_role

    _field_staff_without_home = any(
        holds_field_role(profile.user)
        for profile in StaffProfile.objects.filter(
            Q(primary_district_id__isnull=True) | Q(primary_district_id=""),
            deleted_at__isnull=True,
            user__deleted_at__isnull=True,
            user__is_active=True,
        ).select_related("user")
    )
    districts_missing_classification = (
        District.objects.filter(district_type__isnull=True).count()
        if _field_staff_without_home
        else 0
    )

    # Batch-eligible staff visits scheduled but never assigned a batch. Only
    # a dated plan that is still ahead of delivery can join one: an undated
    # plan has no day to pool, a visit request is priced and pooled when its
    # owner approves it (apps.planning.visit_requests._price), and delivered
    # work has already drawn its money, so counting those reported a defect
    # nobody could correct.
    scheduled_visits_missing_batch = active.filter(
        status__in=("planned", "scheduled", "rescheduled", "in_progress"),
        planned_date__isnull=False,
        activity_type__in=DAILY_BATCH_ELIGIBLE_TYPES,
        delivery_type="staff",
        school__isnull=False,
        daily_visit_batch__isnull=True,
    ).count()

    _home_districts = {}
    for _profile_id, _user_id, _home_id in StaffProfile.objects.values_list(
        "id", "user_id", "primary_district_id"
    ):
        _home_districts[str(_profile_id)] = _home_id
        _home_districts[str(_user_id)] = _home_id
    mixed_district_batches = 0
    batch_count_mismatch = 0
    budget_changed_after_approval = 0
    from apps.fund_requests.models import WeeklyFundRequest as _WFR

    # Members and their districts come with the batches in one prefetch; per
    # batch this was a member query plus a district query per school.
    _live_members = Prefetch(
        "activities",
        queryset=Activity.objects.filter(deleted_at__isnull=True)
        .exclude(status="cancelled")
        .select_related("school__district"),
        to_attr="_live_members",
    )
    for _batch in (
        DailyVisitBatch.objects.all()
        .only("id", "district_type", "school_count", "responsible_user", "visit_date")
        .prefetch_related(_live_members)
    ):
        _member_activities = _batch._live_members
        _live_types = set()
        for _a in _member_activities:
            if _a.school_id and _a.school.district_id:
                _home = _home_districts.get(str(_batch.responsible_user))
                _type = (
                    (
                        "primary"
                        if str(_home) == str(_a.school.district_id)
                        else "secondary"
                    )
                    if _home
                    else _a.school.district.district_type
                )
                if _type:
                    _live_types.add(_type)
        _live_count = len(_member_activities)
        if "secondary" in _live_types and _batch.district_type != "secondary":
            mixed_district_batches += 1
        if _live_count and _live_count != _batch.school_count:
            batch_count_mismatch += 1
            is_locked = (
                _WFR.objects.filter(
                    responsible_user=_batch.responsible_user,
                    week_start_date__lte=_batch.visit_date,
                    week_end_date__gte=_batch.visit_date,
                )
                .exclude(status="pending_responsible_confirmation")
                .exists()
            )
            if is_locked:
                budget_changed_after_approval += 1

    # Batch-linked active activities with zero cost lines.
    batch_activities_missing_lines = (
        active.filter(daily_visit_batch__isnull=False, deleted_at__isnull=True)
        .exclude(status="cancelled")
        .annotate(n=Count("schedule_cost_lines"))
        .filter(n=0)
        .count()
    )

    # Under-target batch with no reason recorded.
    under_target_missing_reason = (
        DailyVisitBatch.objects.filter(school_count__lt=F("required_target_snapshot"))
        .filter(Q(reason__isnull=True) | Q(reason=""))
        # The target is a number of schools to visit: a day of trainings or
        # meetings alone has none to fall short of.
        .filter(
            Exists(
                Activity.objects.filter(
                    daily_visit_batch=OuterRef("pk"),
                    deleted_at__isnull=True,
                    activity_type__in=DAILY_BATCH_ELIGIBLE_TYPES,
                ).exclude(status="cancelled")
            )
        )
        .count()
    )

    # Active Cost Catalogue missing one of the Daily Visit Batch required keys.
    _all_required_batch_keys = (
        set(REQUIRED_KEYS["primary"])
        | set(REQUIRED_KEYS["secondary"])
        # Either accommodation rate can be the night's, by who travels.
        | ACCOMMODATION_KEYS
    )
    if _active_cat:
        from apps.budget.models import CostSetting as _CostSetting

        _present_keys = set(
            _CostSetting.objects.filter(catalogue=_active_cat).values_list(
                "key", flat=True
            )
        )
        catalogue_missing_batch_keys = len(_all_required_batch_keys - _present_keys)
    else:
        catalogue_missing_batch_keys = len(_all_required_batch_keys)

    # ── Mandate finance-law checks ───────────────────────────────────────────
    from apps.accounts.models import User as _User
    from apps.fund_requests.models import AdvanceRequest as _Adv

    # A PL's own weekly request must route to the CD — one sitting in the PL
    # queue means the approval router mis-fired (or predates the router).
    _pl_user_ids = list(
        _User.objects.filter(active_role="Program Lead").values_list("id", flat=True)
    )
    pl_requests_routed_to_pl = _WFR.objects.filter(
        status="submitted_to_pl", responsible_user__in=_pl_user_ids
    ).count()

    # Accountability submitted/cleared without its NetSuite Code — the code is
    # the accountability proof and must exist on every such row.
    accountability_missing_netsuite = (
        _Adv.objects.filter(status__in=["accountability_pending", "accounted"])
        .filter(
            Q(accountability_netsuite_id__isnull=True)
            | Q(accountability_netsuite_id="")
        )
        .count()
    )

    # Closed activities where money moved but no NetSuite Code was captured.
    closed_money_missing_netsuite = (
        active.filter(
            status=ActivityStatus.CLOSED,
            advance_requests__status__in=[
                "disbursed",
                "accountability_pending",
                "accounted",
                "reimbursed",
            ],
        )
        .filter(
            Q(advance_requests__accountability_netsuite_id__isnull=True)
            | Q(advance_requests__accountability_netsuite_id="")
        )
        .distinct()
        .count()
    )

    # Client support is a fixed annual entitlement: one visit and one training
    # per school/FY.  The scheduling service now prevents a new duplicate, but
    # historic/imported rows can bypass that service.  Keep a health detector
    # so data repair is explicit rather than quietly distorting cost, budget
    # and support-coverage analytics.  What "counts" is the same canonical
    # filter the guard uses — catalogue-governed flags with the legacy
    # activity_type fallback — so a duplicate the guard would refuse is
    # exactly what this detector surfaces.
    from apps.activities.services import client_entitlement_consumers_q

    def _duplicate_entitlement_slots(pool: str) -> int:
        return (
            active.filter(
                client_entitlement_consumers_q(pool),
                school__school_type="client",
            )
            .exclude(status__in=["cancelled", "rejected", "deferred", "not_planned"])
            .values("school_id", "fy")
            .annotate(_n=Count("id"))
            .filter(_n__gt=1)
            .count()
        )

    client_duplicate_active_entitlements = _duplicate_entitlement_slots(
        "visit"
    ) + _duplicate_entitlement_slots("training")

    blockers = []
    if unclustered_schools:
        blockers.append(f"{unclustered_schools} school(s) without cluster.")
    if missing_cost_lines:
        blockers.append(
            f"{missing_cost_lines} scheduled activity(ies) without budget line."
        )
    if stuck_in_planning:
        blockers.append(f"{stuck_in_planning} activity(ies) stuck in Planning.")
    if partner_scheduled_missing:
        blockers.append(
            f"{partner_scheduled_missing} partner scheduled work missing from My Plan."
        )
    if done_no_evidence:
        blockers.append(
            f"{done_no_evidence} completed activity(ies) with evidence missing."
        )
    if done_no_code:
        blockers.append(
            f"{done_no_code} completed activity(ies) with Salesforce Activity ID missing."
        )
    if ia_skipped:
        blockers.append(
            f"{ia_skipped} closed activity(ies) where IA verification was skipped."
        )
    if accounts_clearance_before_ia:
        blockers.append(
            f"{accounts_clearance_before_ia} activity(ies) with accounts clearance processed before IA verification."
        )
    if netsuite_id_missing:
        blockers.append(
            f"{netsuite_id_missing} closed activity(ies) with NetSuite ID missing."
        )
    if closed_missing_analytics:
        blockers.append(
            f"{closed_missing_analytics} closed activity(ies) missing from analytics database."
        )

    if missing_rates:
        blockers.append(f"{missing_rates} scheduled activities are missing cost rates.")
    if missing_evidence_files:
        blockers.append(
            f"{missing_evidence_files} evidence records point to missing files"
            + (
                f" (the {evidence_checked} most recent of {evidence_total} checked)."
                if evidence_total > evidence_checked
                else "."
            )
        )
    if line_sum_mismatch:
        blockers.append(
            f"{line_sum_mismatch} activities have a total that doesn't match its budget-line sum."
        )
    if cluster_meeting_with_wrong_cost:
        blockers.append(
            f"{cluster_meeting_with_wrong_cost} cluster meeting cost line(s) carry a rate the meeting recipe does not charge."
        )
    if training_no_participants:
        blockers.append(
            f"{training_no_participants} training(s) have no participant count."
        )
    if missing_active_catalogue:
        blockers.append(
            "No active CD Cost Catalogue — publish one before scheduling activities."
        )
    if early_disbursement:
        blockers.append(
            f"{early_disbursement} advance(s) disbursed before responsible confirmation."
        )
    if unmatched_staff_schools:
        blockers.append(
            f"{unmatched_staff_schools} school(s) have unmatched staff — Admin setup required."
        )
    if ambiguous_staff_schools:
        blockers.append(
            f"{ambiguous_staff_schools} school(s) have ambiguous staff matches — Admin must disambiguate."
        )
    if pending_candidates:
        blockers.append(
            f"{pending_candidates} staff candidate(s) pending Admin profile setup."
        )
    if cceos_without_supervisor:
        blockers.append(
            f"{cceos_without_supervisor} CCEO(s) have no PL supervisor — PL team scope is incomplete."
        )
    if clustered_not_in_planning:
        blockers.append(
            f"{clustered_not_in_planning} clustered school(s) whose readiness state keeps them out of Planning."
        )
    if legacy_or_unknown_readiness:
        blockers.append(
            f"{legacy_or_unknown_readiness} school(s) use a legacy or unknown planning-readiness value."
        )
    if clustered_invalid_pointer:
        blockers.append(
            f"{clustered_invalid_pointer} clustered school(s) have an invalid canonical cluster pointer."
        )
    if cluster_membership_projection_drift:
        blockers.append(
            f"{cluster_membership_projection_drift} cluster-membership projection row(s) drift from canonical School.cluster_id."
        )
    if membership_owner_mismatch:
        blockers.append(
            f"{membership_owner_mismatch} school(s) sit in a cluster owned by someone other than the school's owner."
        )
    if partner_assigned_still_staff_planning:
        blockers.append(
            f"{partner_assigned_still_staff_planning} partner assignment(s) whose school still renders actionable in Staff Planning."
        )
    if partner_assignments_invisible:
        blockers.append(
            f"{partner_assignments_invisible} partner work item(s) invisible to any partner (nobody at the partner has an account, or no partner assigned)."
        )
    if partner_scheduled_no_partner_plan:
        blockers.append(
            f"{partner_scheduled_no_partner_plan} partner-scheduled activity(ies) missing from any Partner Plan (partner has no user link)."
        )
    if partner_missing_monitoring:
        blockers.append(
            f"{partner_missing_monitoring} partner activity(ies) with no staff monitor — invisible to My Plan monitoring."
        )
    if staff_scheduled_no_owner:
        blockers.append(
            f"{staff_scheduled_no_owner} staff scheduled activity(ies) with no responsible staff — in nobody's My Plan."
        )
    if cluster_activity_missing_cluster:
        blockers.append(
            f"{cluster_activity_missing_cluster} cluster activity(ies) not linked to a cluster."
        )
    if project_schools_no_activity:
        blockers.append(
            f"{project_schools_no_activity} project school(s) with no project activity this FY — missing from PC planning."
        )
    if project_activities_unowned:
        blockers.append(
            f"{project_activities_unowned} project activity(ies) with no responsible staff."
        )
    if budget_lines_missing_catalogue:
        blockers.append(
            f"{budget_lines_missing_catalogue} budget line(s) missing a Cost Catalogue reference."
        )
    if active_plan_missing_date:
        blockers.append(
            f"{active_plan_missing_date} active-plan activity(ies) with no planned date."
        )
    if closed_still_in_my_plan:
        blockers.append(
            f"{closed_still_in_my_plan} terminal-status activities are not excluded by the My Plan feed contract."
        )
    if confirmed_wfrs_drifted:
        blockers.append(
            f"{confirmed_wfrs_drifted} confirmed/approved weekly fund request(s) whose activities changed after approval — needs reconciliation."
        )
    if scheduled_visits_missing_batch:
        blockers.append(
            f"{scheduled_visits_missing_batch} staff school visit(s) scheduled without a Daily Visit Batch."
        )
    if mixed_district_batches:
        blockers.append(
            f"{mixed_district_batches} Daily Visit Batch(es) include secondary-district schools but use primary daily rates."
        )
    if batch_activities_missing_lines:
        blockers.append(
            f"{batch_activities_missing_lines} batch-linked activity(ies) have no cost-line breakdown."
        )
    if batch_count_mismatch:
        blockers.append(
            f"{batch_count_mismatch} Daily Visit Batch(es) have a stale school count (out of sync with live members)."
        )
    if under_target_missing_reason:
        blockers.append(
            f"{under_target_missing_reason} Daily Visit Batch(es) are below the CD daily target with no reason recorded."
        )
    if budget_changed_after_approval:
        blockers.append(
            f"{budget_changed_after_approval} Daily Visit Batch(es) changed after their weekly fund request left draft status."
        )
    if catalogue_missing_batch_keys:
        blockers.append(
            f"The active Cost Catalogue is missing {catalogue_missing_batch_keys} Daily Visit Batch rate(s)."
        )
    if districts_missing_classification:
        blockers.append(
            f"{districts_missing_classification} district(s) have no primary/secondary classification, and there are field staff with no primary district to price their visits by."
        )
    if pl_requests_routed_to_pl:
        blockers.append(
            f"{pl_requests_routed_to_pl} PL-owned weekly fund request(s) routed to PL approval instead of CD."
        )
    if accountability_missing_netsuite:
        blockers.append(
            f"{accountability_missing_netsuite} accountability record(s) submitted/cleared without a NetSuite Code."
        )
    if closed_money_missing_netsuite:
        blockers.append(
            f"{closed_money_missing_netsuite} closed activity(ies) with disbursed money but no NetSuite Code."
        )
    if client_duplicate_active_entitlements:
        blockers.append(
            f"{client_duplicate_active_entitlements} client school/FY/support-type entitlement slot(s) have duplicate active activities."
        )

    # ── Core Schools package integrity (Core mandate §44) ────────────────────
    from apps.core_schools.models import CoreActivitySlot, CorePlan

    _core_active_plans = CorePlan.objects.exclude(
        status__in=["Cancelled", "cancelled", "Exited", "exited"]
    )
    core_schools_missing_plan = (
        active_schools()
        .filter(school_type="core")
        .exclude(school_id__in=_core_active_plans.values_list("school_id", flat=True))
        .count()
    )
    core_schools_missing_cluster = (
        active_schools()
        .filter(school_type="core")
        .filter(Q(cluster_id__isnull=True) | Q(cluster_id=""))
        .count()
    )
    _sched_slots = CoreActivitySlot.objects.filter(
        status__in=["Scheduled", "scheduled"]
    )
    core_slots_scheduled_missing_activity = _sched_slots.filter(
        Q(activity_id__isnull=True) | Q(activity_id="")
    ).count()
    _linked = _sched_slots.exclude(activity_id__isnull=True).exclude(activity_id="")
    core_slot_activities_missing_budget = (
        # A Core training is costed on the visit it is paired with, so only
        # work that should carry its own lines is missing them.
        activities_missing_cost_lines()
        .filter(id__in=_linked.values_list("activity_id", flat=True))
        .count()
    )
    core_duplicate_slot_activities = (
        _linked.values("activity_id").annotate(_n=Count("id")).filter(_n__gt=1).count()
    )
    from apps.core_schools.services import CORE_SLOT_DONE_WITH_LEGACY

    _core_done = CORE_SLOT_DONE_WITH_LEGACY
    _verified_slots = CoreActivitySlot.objects.filter(status__in=_core_done)
    core_verified_slots_missing_evidence = _verified_slots.filter(
        Q(evidence_uri__isnull=True) | Q(evidence_uri="")
    ).count()
    core_verified_slots_missing_sf_id = _verified_slots.filter(
        Q(salesforce_id__isnull=True) | Q(salesforce_id="")
    ).count()
    core_impact_without_baseline = _core_active_plans.filter(
        follow_up_average__isnull=False, baseline_average__isnull=True
    ).count()
    from apps.core_schools.models import CoreSchoolProfile as _CSP

    core_champion_without_verified_ssa = (
        _CSP.objects.exclude(champion_status__in=["Not Eligible", "not_eligible"])
        .filter(core_plan__baseline_average__isnull=True)
        .count()
    )

    if core_schools_missing_plan:
        blockers.append(
            f"{core_schools_missing_plan} core school(s) have no annual core package plan."
        )
    if core_slots_scheduled_missing_activity:
        blockers.append(
            f"{core_slots_scheduled_missing_activity} core package slot(s) marked Scheduled without a My Plan activity."
        )
    if core_slot_activities_missing_budget:
        blockers.append(
            f"{core_slot_activities_missing_budget} scheduled core activity(ies) missing budget lines."
        )
    if core_duplicate_slot_activities:
        blockers.append(
            f"{core_duplicate_slot_activities} activity(ies) linked to more than one core package slot."
        )
    # Staff Core work is verified on its Salesforce ID with no file (UPLOAD-OFF,
    # owner 2026-10-13), so only a partner's verified slot with no form is a
    # fault. The whole count is still reported below.
    core_partner_slots_missing_evidence = (
        _verified_slots.filter(owner="partner")
        .filter(Q(evidence_uri__isnull=True) | Q(evidence_uri=""))
        .count()
    )
    if core_partner_slots_missing_evidence:
        blockers.append(
            f"{core_partner_slots_missing_evidence} verified partner core slot(s) missing evidence."
        )
    if core_verified_slots_missing_sf_id:
        blockers.append(
            f"{core_verified_slots_missing_sf_id} verified core slot(s) missing an Activity SF ID."
        )
    if core_impact_without_baseline:
        blockers.append(
            f"{core_impact_without_baseline} core impact result(s) calculated without an initial annual SSA score."
        )
    if core_champion_without_verified_ssa:
        blockers.append(
            f"{core_champion_without_verified_ssa} champion candidate(s) proposed without a verified SSA score."
        )

    # ── Annual-vs-monthly budget reconciliation (§16) ────────────────────────
    # The Country Annual Budget's program_total must equal the sum of its 12
    # monthly work-plan program totals for the same FY + country. A CD-entered
    # annual figure that drifts from the plan-backed monthly snapshots is a
    # reconciliation break the mandate requires the platform to catch.
    from apps.monthly_work_plan.models import (
        CountryAnnualBudget,
        MonthlyWorkPlanBudget,
    )

    annual_reconciliation_breaks = 0
    for annual in CountryAnnualBudget.objects.all().only(
        "fy", "country_id", "program_total"
    ):
        monthly_sum = (
            MonthlyWorkPlanBudget.objects.filter(
                fy=annual.fy, country_id=annual.country_id
            ).aggregate(s=Sum("program_total"))["s"]
            or 0
        )
        # Only flag when monthly snapshots exist and disagree — an annual with
        # no monthly plans yet is "not started", not a break.
        if monthly_sum and monthly_sum != (annual.program_total or 0):
            annual_reconciliation_breaks += 1
    if annual_reconciliation_breaks:
        blockers.append(
            f"{annual_reconciliation_breaks} country annual budget(s) whose "
            "program total does not reconcile to the sum of their monthly "
            "work-plan budgets."
        )

    # ── Ecosystem handoff checks (2026-07 ecosystem audit §25) ───────────────
    # Each detects a record stranded BETWEEN two features — the upstream step
    # completed but the downstream queue never received it.
    from apps.debriefs.models import DailyDebriefAction
    from apps.fund_requests.models import AdvanceRequest as _Adv

    # Salesforce ID reserved but the activity never reached the IA queue.
    sf_complete_not_in_ia_queue = (
        active.exclude(salesforce_activity_id="")
        .exclude(salesforce_activity_id__isnull=True)
        .filter(
            status__in=[
                "in_progress",
                "completion_started",
                "evidence_uploaded",
                "evidence_accepted",
                "salesforce_id_required",
            ]
        )
        .count()
    )

    # IA-cleared staff work with budget lines but no advance rows at all —
    # sync_for_activity should have drafted them; finance never saw the work.
    ia_cleared_missing_finance = (
        active.filter(
            status=ActivityStatus.IA_VERIFIED,
            delivery_type="staff",
            schedule_cost_lines__isnull=False,
        )
        .exclude(advance_requests__isnull=False)
        .distinct()
        .count()
    )

    # Over-spend accepted as terminal ACCOUNTED without the reimbursement leg
    # (approve_accountability must auto-route variance>0 to reimbursement).
    overspend_missing_reimbursement = (
        _Adv.objects.filter(status="accounted")
        .filter(accounted_amount__gt=F("disbursed_amount"))
        .filter(reimbursed_amount__isnull=True)
        .count()
    )

    # Finance fully cleared but the activity never closed — a stuck closure.
    finance_cleared_not_closed = (
        active.filter(advance_requests__status__in=["accounted", "reimbursed"])
        .exclude(status__in=["closed", "completed"])
        .exclude(status="returned_by_ia")  # reopened for correction, expected
        .distinct()
        .count()
    )

    # Special Project activity with no intervention context at all.
    project_activities_missing_intervention = (
        scheduled.exclude(project_id__isnull=True)
        .exclude(project_id="")
        .filter(Q(focus_intervention__isnull=True) | Q(focus_intervention=""))
        .filter(Q(purpose_intervention__isnull=True) | Q(purpose_intervention=""))
        .exclude(ssa_collection_expected=True)
        .count()
    )

    # Leadership action without an accountable owner.
    leadership_actions_missing_owner = (
        DailyDebriefAction.objects.filter(
            status__in=["open", "assigned", "accepted", "in_progress"]
        )
        .filter(Q(owner_user_id__isnull=True) | Q(owner_user_id=""))
        .count()
    )

    # Duplicate partner payments (should be impossible post-constraint;
    # detects pre-constraint historical rows needing manual review).
    from apps.fund_requests.finance_models import PartnerPayment as _PP

    duplicate_partner_payments = (
        _PP.objects.values("activity_id").annotate(_n=Count("id")).filter(_n__gt=1)
    ).count()

    # Partner activity marked paid with no PartnerPayment ledger row (the
    # retired clear-payment bypass left these).
    partner_paid_without_payment = (
        active.filter(delivery_type="partner", payment_status="paid")
        .exclude(partner_payments__isnull=False)
        .distinct()
        .count()
    )

    # current_fy_ssa_status satisfied by a prior-FY record only.
    from apps.core.fy import get_operational_fy as _get_fy
    from apps.ssa.models import SsaRecord as _SsaRecord

    _fy_now = _get_fy()
    _current_ok = _SsaRecord.objects.filter(
        fy=_fy_now,
        deleted_at__isnull=True,
        verification_status__in=["confirmed", "pending"],
    ).values_list("school_id", flat=True)
    stale_fy_readiness = (
        live_schools.filter(current_fy_ssa_status__in=["done", "partner_assigned"])
        .exclude(id__in=_current_ok)
        .count()
    )

    # Demo/seed data present in a production-stamped database — the "local
    # data reached the live server" detector. Counts: 1 if the database
    # carries the demo-seed marker, plus any accounts on the test-only
    # @edify.test domain (never legitimate in production).
    from apps.system_health.models import EnvironmentStamp as _EnvStamp

    _stamp = _EnvStamp.objects.filter(id=_EnvStamp.SINGLETON_ID).first()
    demo_data_on_production = 0
    environment_stamp_missing = 1 if _stamp is None else 0
    if _stamp and _stamp.environment == "production":
        from apps.accounts.models import User as _User

        demo_data_on_production = (
            1 if _stamp.seeded_demo_at else 0
        ) + _User.objects.filter(email__endswith="@edify.test").count()

    return {
        "demoDataOnProduction": demo_data_on_production,
        "environmentStampMissing": environment_stamp_missing,
        "duplicatePartnerPayments": duplicate_partner_payments,
        "partnerPaidWithoutPayment": partner_paid_without_payment,
        "staleFyReadiness": stale_fy_readiness,
        "salesforceCompleteNotInIaQueue": sf_complete_not_in_ia_queue,
        "iaClearedMissingFinance": ia_cleared_missing_finance,
        "overspendMissingReimbursement": overspend_missing_reimbursement,
        "financeClearedNotClosed": finance_cleared_not_closed,
        "projectActivitiesMissingIntervention": project_activities_missing_intervention,
        "leadershipActionsMissingOwner": leadership_actions_missing_owner,
        "annualBudgetReconciliationBreaks": annual_reconciliation_breaks,
        "coreSchoolsMissingPlan": core_schools_missing_plan,
        "coreSchoolsMissingCluster": core_schools_missing_cluster,
        "coreSlotsScheduledMissingActivity": core_slots_scheduled_missing_activity,
        "coreSlotActivitiesMissingBudget": core_slot_activities_missing_budget,
        "coreDuplicateSlotActivities": core_duplicate_slot_activities,
        "coreVerifiedSlotsMissingEvidence": core_verified_slots_missing_evidence,
        "coreVerifiedSlotsMissingSfId": core_verified_slots_missing_sf_id,
        "coreImpactWithoutBaseline": core_impact_without_baseline,
        "coreChampionWithoutVerifiedSsa": core_champion_without_verified_ssa,
        "plRequestsRoutedToPl": pl_requests_routed_to_pl,
        "accountabilityMissingNetsuite": accountability_missing_netsuite,
        "closedMoneyMissingNetsuite": closed_money_missing_netsuite,
        "clientDuplicateActiveEntitlements": client_duplicate_active_entitlements,
        "unclusteredSchools": unclustered_schools,
        "scheduledActivitiesMissingCostLines": missing_cost_lines,
        "stuckInPlanning": stuck_in_planning,
        "partnerScheduledMissing": partner_scheduled_missing,
        "completedActivitiesWithoutEvidence": done_no_evidence,
        "completedActivitiesWithoutActivityCode": done_no_code,
        "iaSkipped": ia_skipped,
        "accountsClearanceBeforeIa": accounts_clearance_before_ia,
        "netsuiteIdMissing": netsuite_id_missing,
        "closedMissingAnalytics": closed_missing_analytics,
        "clusteredSchoolsNotInPlanning": clustered_not_in_planning,
        "legacyOrUnknownPlanningReadiness": legacy_or_unknown_readiness,
        "clusteredSchoolsMissingAssignment": clustered_invalid_pointer,
        "clusterMembershipProjectionDrift": cluster_membership_projection_drift,
        "membershipOwnerMismatch": membership_owner_mismatch,
        "partnerAssignedStillInStaffPlanning": partner_assigned_still_staff_planning,
        "partnerAssignmentsInvisibleToPartner": partner_assignments_invisible,
        "partnerScheduledMissingFromPartnerPlan": partner_scheduled_no_partner_plan,
        "partnerScheduledMissingMonitoring": partner_missing_monitoring,
        "staffScheduledMissingOwner": staff_scheduled_no_owner,
        "clusterActivityMissingCluster": cluster_activity_missing_cluster,
        "projectSchoolsWithoutProjectActivity": project_schools_no_activity,
        "projectActivitiesUnowned": project_activities_unowned,
        "budgetLinesMissingCatalogue": budget_lines_missing_catalogue,
        "activePlanMissingDate": active_plan_missing_date,
        "closedStillInMyPlanFeed": closed_still_in_my_plan,
        "confirmedWeeklyRequestsDrifted": confirmed_wfrs_drifted,
        "scheduledVisitsMissingBatch": scheduled_visits_missing_batch,
        "mixedDistrictBatches": mixed_district_batches,
        "batchActivitiesMissingCostLines": batch_activities_missing_lines,
        "batchSchoolCountMismatch": batch_count_mismatch,
        "underTargetBatchesMissingReason": under_target_missing_reason,
        "budgetChangedAfterApprovalBypass": budget_changed_after_approval,
        "catalogueMissingDailyBatchKeys": catalogue_missing_batch_keys,
        "districtsMissingClassification": districts_missing_classification,
        "clean": len(blockers) == 0,
        "blockers": blockers,
    }


def _permission_guards_audit() -> dict:
    """Expose the canonical page-route scanner through System Health.

    This used to reimplement route traversal with a smaller exemption list.
    It therefore reported health/readiness probes, PWA assets, MFA setup and
    object-authorized document endpoints as unguarded while the release-gate
    scanner correctly reported zero. One security question must have one
    implementation; otherwise operators learn to ignore the health signal.
    """
    from apps.system_health.production_readiness import scan_unguarded_page_routes

    findings = scan_unguarded_page_routes()
    unguarded_routes = [
        {
            "route": finding.evidence,
            "view_name": finding.detail,
            "source": f"{finding.path}:{finding.line}",
        }
        for finding in findings
    ]

    return {
        "unguardedCount": len(unguarded_routes),
        "clean": len(unguarded_routes) == 0,
        "unguardedRoutes": unguarded_routes,
    }


__all__ = ["report", "missing_cost_lines_count"]
