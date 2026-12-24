"""Write the project page's rules for the Go gateway.

Go builds a Special Project's own page (/projects/<id>:
apps.frontend.views.extended_views.project_detail_view and
pages/projects/detail.html), its forms and their saves from what this command
writes to platform/backend/internal/projectprofile/rules.json: for each role,
whether it may open the page and export from it; the names of the statuses,
categories, school focuses, interventions and responsibilities; which
statuses count as work and as delivered; and the figures' labels. A change to
any of them must be exported again;
apps/projects/test_project_profile_rules_export.py fails until it is.

    python manage.py export_project_profile_rules
"""

from __future__ import annotations

import json
from pathlib import Path

from django.core.management.base import BaseCommand

from apps.schools.management.commands.export_school_directory_rules import (
    _role_user,
)

EXPORT_PATH = Path("platform/backend/internal/projectprofile/rules.json")

PAGE_PERMISSION = "projects"
PATH = "/projects/0"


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
            "can_export": page and bool(RolePermissionService.can_export(user, PATH)),
        }
    return out


def rules() -> dict:
    from apps.core.enums import SsaIntervention
    from apps.core.metrics.reconciled_registry import source_label_for_key
    from apps.projects import models

    return {
        "roles": roles(),
        "statuses": [list(c) for c in models.ProjectStatus.choices],
        "categories": [list(c) for c in models.ProjectCategory.choices],
        "school_focuses": [list(c) for c in models.ProjectSchoolFocus.choices],
        "ssa_interventions": [list(c) for c in SsaIntervention.choices],
        "interventions": [list(c) for c in models.PROJECT_INTERVENTION_CHOICES],
        "responsibilities": [
            list(c)
            for c in models.ProjectStaffAssignment._meta.get_field(
                "responsibility"
            ).choices
        ],
        "metric_labels": [
            source_label_for_key("frontend_views_extended_views_assigned_schools"),
            source_label_for_key("frontend_views_extended_views_assigned_staff"),
        ],
    }


def rendered() -> str:
    return json.dumps(rules(), indent=2, sort_keys=True, ensure_ascii=False) + "\n"


class Command(BaseCommand):
    help = "Write the project page's rules for the Go gateway."

    def handle(self, *args, **options):
        EXPORT_PATH.parent.mkdir(parents=True, exist_ok=True)
        EXPORT_PATH.write_text(rendered(), encoding="utf-8")
        self.stdout.write(f"Wrote {EXPORT_PATH}")
