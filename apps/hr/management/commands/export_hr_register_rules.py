"""Write the HR registers' rules for the Go gateway.

Go builds the HR programme registers (apps.frontend.views.hr_views pages drawn
by `_render_workspace`: pages/hr/module_workspace.html and
partials/hr/module_register.html) from the vocabularies this command writes
to platform/backend/internal/hrregister/rules.json: for each register Go
answers, who may open it, the workspace strip each role is shown above it and
which of its drawer buttons each role is shown; the labels of a People
record's lifecycle, a recognition's category and a safety incident's
category, severity and status, an onboarding plan's status and an exit's
reason, and which reasons are voluntary, an employee-relations case's type
and status and who sees the cases, an application's stage, a vacancy's status and type, an employee's compliance status, a document's type and status, and a recovery plan's type, cause and
status, a performance review's stage, type and rating, a compensation
record's status and medical cover, and a pulse survey's status; a pulse
survey's statements and its anonymity floor; whom each role reviews; which
of its link buttons each role may open; the label each context figure
is drawn with; how long the line under a figure may stay; and the register's
page size. A change to any of them must be exported again;
apps/hr/test_hr_register_rules_export.py fails until it is, so the two can
never drift.

The doors, the strip and the buttons are not restated: each role's answer is
computed here by the gates the page itself asks (`require_page_permission`,
the feed's `can_open_url` and the template's `can_open` for every button),
and the strip is the workspace template rendered for that role and read by
the feed's own reader.

    python manage.py export_hr_register_rules
"""

from __future__ import annotations

import json
from pathlib import Path

from django.core.management.base import BaseCommand

from apps.audit.management.commands.export_decision_log_rules import strip
from apps.schools.management.commands.export_school_directory_rules import (
    _role_user,
)

EXPORT_PATH = Path("platform/backend/internal/hrregister/rules.json")

#: The metric source every register's figures are registered under.
METRIC_SOURCE = "apps.frontend.views.hr_views:_metric"

#: The registers Go answers: their path, page permission, the drawers their
#: header buttons open, the page their lead link opens (primary_action) and
#: the labels of their context figures, as the views write them.
PAGES = {
    "/org-structure": {
        "permission": "org_structure",
        "primary": ["/staff"],
        "drawers": [],
        "metrics": ["People in scope", "Active", "Departments", "No reporting line"],
    },
    "/recognition": {
        "permission": "recognition",
        "primary": ["/pulse-surveys"],
        "drawers": ["/recognition/new"],
        "metrics": ["Recognitions", "People recognised"],
    },
    "/onboarding": {
        "permission": "onboarding",
        "primary": ["/candidate-pipeline"],
        "drawers": [],
        "metrics": ["Plans", "Overdue", "Awaiting supervisor", "Ready for activation"],
    },
    "/offboarding": {
        "permission": "offboarding",
        "primary": ["/recruitment"],
        "drawers": ["/offboarding/new"],
        "metrics": [
            "In progress",
            "Handover gaps",
            "Voluntary exits",
            "Past exit date, still active",
        ],
    },
    "/recruitment": {
        "permission": "recruitment",
        "primary": ["/candidate-pipeline"],
        "drawers": ["/recruitment/new"],
        # recruitment_view passes its header button to these roles only.
        "drawer_roles": ["HumanResources", "Admin"],
        "metrics": ["Open", "Pending approval", "Replacements", "Applications"],
    },
    "/candidate-pipeline": {
        "permission": "candidate_pipeline",
        "primary": ["/recruitment"],
        "drawers": ["/candidate-pipeline/new"],
        "metrics": ["Applications", "Screening", "Interviews", "Offers", "Hired"],
    },
    "/compliance-register": {
        "permission": "compliance_register",
        "primary": ["/policies"],
        "drawers": ["/compliance-register/new", "/compliance-register/requirement"],
        "metrics": ["Requirements", "Compliant", "Due soon", "Missing or expired"],
    },
    "/hr-audit-log": {
        "permission": "hr_audit_log",
        "primary": ["/hr-today"],
        "drawers": [],
        "metrics": ["Events", "Refused actions", "Acting roles", "Showing"],
    },
    "/workforce-planning": {
        "permission": "workforce_planning",
        "primary": ["/recruitment"],
        "drawers": ["/recruitment/new"],
        "metrics": [
            "Headcount",
            "Open roles",
            "Leaving in 90 days",
            "Turnover this FY",
        ],
    },
    "/policies": {
        "permission": "policies",
        "primary": ["/policy-compliance"],
        "drawers": [],
        "links": ["/uploads/new"],
        "metrics": [
            "Published policies",
            "Policies in review",
            "Acknowledgement rate",
            "Policy reviews due",
            "Disagreements",
        ],
    },
    "/recovery-plans": {
        "permission": "recovery_plans",
        "primary": ["/hr/performance-cycle"],
        "drawers": ["/recovery-plans/new"],
        "metrics": [
            "Awaiting authorisation",
            "Active",
            "Ending in 30 days",
            "Escalated",
        ],
    },
    "/performance-reviews": {
        "permission": "performance_reviews",
        "primary": ["/hr/performance-cycle"],
        "drawers": [],
        "metrics": ["Reviews", "Completed", "Overdue", "Awaiting calibration"],
    },
    "/compensation-benefits": {
        "permission": "compensation_benefits",
        "primary": ["/staff"],
        "drawers": ["/compensation-benefits/new"],
        "metrics": [
            "Compensation profiles",
            "Approved",
            "In review",
            "Pay reviews due",
            "Missing profiles",
        ],
    },
    "/pulse-surveys": {
        "permission": "pulse_surveys",
        "primary": ["/recognition"],
        "drawers": ["/pulse-surveys/new"],
        "metrics": ["Open surveys", "Latest morale score"],
    },
    "/hr-analytics": {
        "permission": "hr_analytics",
        "primary": ["/dashboard"],
        "drawers": [],
        "metrics": ["Headcount", "Countries", "Reviews due", "Compliance gaps"],
    },
    "/health-safety": {
        "permission": "health_safety",
        "primary": ["/hr-today"],
        "drawers": ["/health-safety/new"],
        "metrics": ["Open incidents", "Serious incidents", "Near misses", "Days lost"],
    },
    "/employee-relations": {
        "permission": "employee_relations",
        "primary": ["/hr-today"],
        "drawers": ["/employee-relations/new"],
        "metrics": [
            "Open cases",
            "Awaiting triage",
            "Under investigation",
            "Disciplinary matters",
            "Critical",
            "Resolved",
        ],
    },
    "/culture-engagement": {
        "permission": "culture_engagement",
        "primary": ["/staff"],
        "drawers": [],
        "metrics": ["People", "Active", "Open relations cases", "Critical cases"],
    },
    "/payroll-readiness": {
        "permission": "payroll_readiness",
        "primary": ["/staff"],
        "drawers": [],
        "metrics": ["Current period", "Staff checked", "Ready", "Exceptions"],
    },
    "/succession-planning": {
        "permission": "succession_planning",
        "primary": ["/cpd-learning"],
        "drawers": [],
        "metrics": [
            "Nominations",
            "Ready now",
            "6–12 months",
            "Development required",
        ],
    },
    "/wellness": {
        "permission": "wellness",
        "primary": ["/personal-time-off/"],
        "drawers": [],
        "metrics": ["Leave records", "Pending", "Approved", "Coverage gaps"],
    },
}


def pages() -> dict:
    from apps.core.permissions import RolePermissionService, can_open_url
    from apps.core.rbac import EdifyRole

    out = {}
    for path, page in PAGES.items():
        roles = {}
        for role in EdifyRole:
            user = _role_user(role.value)
            roles[role.value] = {
                "page": RolePermissionService.can_view_page(user, page["permission"])
                and bool(can_open_url(user, path)),
                "strip": strip(user, path, "partials/_section_nav.html"),
                "drawers": [
                    d
                    for d in page["drawers"]
                    if can_open_url(user, d)
                    and role.value in page.get("drawer_roles", [role.value])
                ],
                # The header link buttons' pages and the lead link's
                # (primary_action) the role may open; HR Today is offered
                # only to a role that may view it (_hr_today_action).
                "links": [
                    h
                    for h in page.get("links", []) + page.get("primary", [])
                    if can_open_url(user, h)
                    and (
                        h != "/hr-today"
                        or RolePermissionService.can_view_page(user, "hr_today")
                    )
                ],
            }
        out[path] = {"roles": roles}
    return out


def metric_labels() -> dict:
    """The label each figure is drawn with (the registry's source label)."""
    from apps.core.metrics.reconciled_registry import (
        key_for_source_label,
        source_label_for_key,
    )

    return {
        label: source_label_for_key(key_for_source_label(METRIC_SOURCE, label))
        for page in PAGES.values()
        for label in page["metrics"]
    }


def reviews() -> dict:
    from apps.hr.review_authority import REVIEWER_ROLE_FOR

    out: dict[str, list[str]] = {}
    for reviewee, reviewers in REVIEWER_ROLE_FOR.items():
        for reviewer in reviewers:
            out.setdefault(str(reviewer), []).append(str(reviewee))
    return {role: sorted(roles) for role, roles in sorted(out.items())}


def rules() -> dict:
    from apps.accounts.models import StaffOnboardingState
    from apps.core.metrics.payload import HELPER_FIGURE_CHARS
    from apps.documents.models import DocumentStatus, DocumentType
    from apps.hr.models import (
        PULSE_MIN_RESPONSES,
        PULSE_QUESTIONS,
        VOLUNTARY_EXIT_REASONS,
        ApplicationStage,
        VacancyStatus,
        CompensationStatus,
        ComplianceStatus,
        ERCaseStatus,
        ERCaseType,
        ERSeverity,
        ExitReason,
        MedicalCover,
        OnboardingStatus,
        PulseSurveyStatus,
        RecognitionCategory,
        RecoveryCause,
        RecoveryPlanType,
        RecoveryStatus,
        ReviewStage,
        ReviewType,
        PerformanceRating,
        SafetyIncidentCategory,
        SafetyIncidentStatus,
    )
    from apps.hr.performance_engine import WINDOW_LABELS
    from apps.hr.review_authority import LIVE_STATES
    from apps.core.pagination import TABLE_PAGE_SIZE
    from apps.hr.employee_relations_service import _HR_ROLES
    from apps.hr.models import Vacancy

    return {
        "pages": pages(),
        "onboarding_states": dict(StaffOnboardingState.choices),
        "recognition_categories": dict(RecognitionCategory.choices),
        "safety_categories": dict(SafetyIncidentCategory.choices),
        "severities": dict(ERSeverity.choices),
        "safety_statuses": dict(SafetyIncidentStatus.choices),
        "onboarding_statuses": dict(OnboardingStatus.choices),
        "exit_reasons": dict(ExitReason.choices),
        "voluntary_exit_reasons": sorted(str(r) for r in VOLUNTARY_EXIT_REASONS),
        "application_stages": dict(ApplicationStage.choices),
        "vacancy_statuses": dict(VacancyStatus.choices),
        "vacancy_types": dict(
            Vacancy._meta.get_field("replacement_or_new_role").choices
        ),
        "compliance_statuses": dict(ComplianceStatus.choices),
        "document_types": dict(DocumentType.choices),
        "recovery_plan_types": dict(RecoveryPlanType.choices),
        "recovery_causes": dict(RecoveryCause.choices),
        "recovery_statuses": dict(RecoveryStatus.choices),
        "review_stages": dict(ReviewStage.choices),
        # The conversation windows' names, and the onboarding states of
        # someone who can review.
        "review_windows": dict(WINDOW_LABELS),
        "live_states": list(LIVE_STATES),
        "compensation_statuses": dict(CompensationStatus.choices),
        "pulse_statuses": dict(PulseSurveyStatus.choices),
        # The statements a pulse survey asks, in order, and the fewest
        # answers before any result is shown (the anonymity floor).
        "pulse_questions": [key for key, _ in PULSE_QUESTIONS],
        "pulse_min_responses": PULSE_MIN_RESPONSES,
        "medical_covers": dict(MedicalCover.choices),
        "review_types": dict(ReviewType.choices),
        "performance_ratings": dict(PerformanceRating.choices),
        # Whom each role reviews (review_authority.REVIEWER_ROLE_FOR,
        # inverted): a Programme Lead's recovery register lists the plans of
        # the people they supervise in these roles.
        "reviews": reviews(),
        "document_statuses": dict(DocumentStatus.choices),
        # An employee-relations case's type and status labels, and the roles
        # that see the cases themselves (visible_cases): Admin every case,
        # the others their reach's, a confidential one only when they own or
        # investigate it.
        "er_case_types": dict(ERCaseType.choices),
        "er_case_statuses": dict(ERCaseStatus.choices),
        "er_case_roles": sorted(_HR_ROLES),
        "metric_labels": metric_labels(),
        "helper_figure_chars": HELPER_FIGURE_CHARS,
        "page_size": TABLE_PAGE_SIZE,
    }


def rendered() -> str:
    return json.dumps(rules(), indent=2, sort_keys=True, ensure_ascii=False) + "\n"


class Command(BaseCommand):
    help = "Write the HR registers' rules for the Go gateway."

    def handle(self, *args, **options):
        EXPORT_PATH.parent.mkdir(parents=True, exist_ok=True)
        EXPORT_PATH.write_text(rendered(), encoding="utf-8")
        self.stdout.write(f"Wrote {EXPORT_PATH}")
