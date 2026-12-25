"""Write the Special Project Analytics page's rules for the Go gateway.

Go builds the page (/projects/analytics:
apps.frontend.views.extended_views.special_projects_analytics_view,
apps.projects.impact_service.get_analytics and
partials/projects/analytics_workspace.html) from what this command writes to
platform/backend/internal/projectanalytics/rules.json: for each role, whether
it may open the page and export from it, and the workspace strip it is shown;
the figures' labels; the interventions' names; and the statuses, thresholds
and words a project's or a partner's verdict is given by. A change to any of
them must be exported again;
apps/projects/test_project_analytics_rules_export.py fails until it is.

    python manage.py export_project_analytics_rules
"""

from __future__ import annotations

import json
from pathlib import Path

from django.core.management.base import BaseCommand

from apps.audit.management.commands.export_decision_log_rules import strip
from apps.schools.management.commands.export_school_directory_rules import (
    _role_user,
)

EXPORT_PATH = Path("platform/backend/internal/projectanalytics/rules.json")

PAGE_PERMISSION = "projects"
PATH = "/projects/analytics"

#: The strip's figures, in the order get_analytics builds them.
METRIC_KEYS = (
    "projects_impact_service_total_projects",
    "projects_impact_service_schools_in_projects",
    "projects_impact_service_great_impact",
    "projects_impact_service_negative_impact",
    "projects_impact_service_teachers_impacted",
    "projects_impact_service_school_leaders_impacted",
    "projects_impact_service_students_reached",
    "projects_impact_service_avg_annual_ssa_delta",
    "projects_impact_service_delivery_adoption",
    "projects_impact_service_evidence_completion",
)


def roles() -> dict:
    from apps.core.permissions import RolePermissionService, can_open_url
    from apps.core.rbac import EdifyRole

    out = {}
    for role in EdifyRole:
        user = _role_user(role.value)
        page = RolePermissionService.can_view_page(user, PAGE_PERMISSION) and bool(
            can_open_url(user, PATH)
        )
        out[role.value] = {
            "page": page,
            "can_export": page
            and bool(RolePermissionService.can_export(user, "special_projects")),
            "strip": strip(user, PATH, "partials/_section_nav.html") if page else None,
        }
    return out


def rules() -> dict:
    from apps.activity_catalogue.models import MappingStatus
    from apps.core.metrics.reconciled_registry import source_label_for_key
    from apps.projects import impact_service as service
    from apps.projects.dashboard_service import DELIVERED_STATUSES
    from apps.ssa import change_rules

    return {
        "roles": roles(),
        "metric_labels": [source_label_for_key(key) for key in METRIC_KEYS],
        "interventions": [
            [str(k), str(v), str(service.INTERVENTION_ABBR.get(k, k))]
            for k, v in service.INTERVENTION_LABELS.items()
        ],
        "delivered_statuses": [str(s) for s in DELIVERED_STATUSES],
        "min_measurable_schools": service.MIN_MEASURABLE_SCHOOLS,
        "min_partner_activities": service.MIN_PARTNER_ACTIVITIES,
        "great_impact_delta": service.GREAT_IMPACT_DELTA,
        "class_tones": service.CLASS_TONE,
        "recommendations": service.PROJECT_RECOMMENDATION,
        "status_filters": {k: sorted(v) for k, v in service.STATUS_FILTERS.items()},
        "published_mapping_status": str(MappingStatus.PUBLISHED.value),
        "fallback_label": change_rules.FALLBACK_LABEL,
        "rule_sentence": change_rules.RULE_SENTENCE,
    }


def rendered() -> str:
    return json.dumps(rules(), indent=2, sort_keys=True, ensure_ascii=False) + "\n"


class Command(BaseCommand):
    help = "Write the Special Project Analytics page's rules for the Go gateway."

    def handle(self, *args, **options):
        EXPORT_PATH.parent.mkdir(parents=True, exist_ok=True)
        EXPORT_PATH.write_text(rendered(), encoding="utf-8")
        self.stdout.write(f"Wrote {EXPORT_PATH}")
