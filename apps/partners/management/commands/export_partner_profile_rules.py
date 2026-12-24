"""Write the partner profile's rules for the Go gateway.

Go builds a partner organisation's profile (/partners/<id>:
apps.frontend.views.partner_views.partner_detail_view and
pages/partners/detail.html), its drawers and their saves, and the partner
engagement log's drawers, from what this command writes to
platform/backend/internal/partnerprofile/rules.json: the roles that may open
the page; the names of the roles, statuses, interventions, visit purposes and
kinds of engagement; and which activity types and statuses mean what. A
change to any of them must be exported again;
apps/partners/test_partner_profile_rules_export.py fails until it is.

    python manage.py export_partner_profile_rules
"""

from __future__ import annotations

import json
from pathlib import Path

from django.core.management.base import BaseCommand

from apps.schools.management.commands.export_school_directory_rules import (
    _role_user,
)

EXPORT_PATH = Path("platform/backend/internal/partnerprofile/rules.json")

PAGE_PERMISSION = "partner_detail"


def rules() -> dict:
    from apps.core import activity_types as types
    from apps.core.enums import ActivityType, SsaIntervention, SsaStatus
    from apps.core.permissions import RolePermissionService
    from apps.core.rbac import EdifyRole
    from apps.frontend.views.partner_views import STOPPED_ACTIVITY_STATUSES
    from apps.partners import capabilities, engagement_services, models, profile_lists
    from apps.partners.purposes import _LABELS
    from apps.schools.lifecycle_service import OPERATING_STATUSES

    def text(values) -> list[str]:
        return [str(getattr(v, "value", v)) for v in values]

    def choices(values) -> list[list[str]]:
        return [[str(value), str(label)] for value, label in values]

    return {
        "page_roles": sorted(
            role.value
            for role in EdifyRole
            if RolePermissionService.can_view_page(
                _role_user(role.value), PAGE_PERMISSION
            )
        ),
        "partner_roles": choices(models.PartnerRole.choices),
        "setup_statuses": choices(models.PartnerUserSetupStatus.choices),
        "member_roles": choices(models.PartnerMemberRole.choices),
        "interventions": choices(SsaIntervention.choices),
        "capability_groups": [
            [capabilities.ANY_INTERVENTION_KEY, "Any SSA intervention"],
            [capabilities.UNMAPPED_KEY, "Not mapped to an intervention"],
            [capabilities.LOAN_KEY, capabilities.LOAN_LABEL],
        ],
        "ssa_statuses": choices(SsaStatus.choices),
        "purposes": choices(sorted(_LABELS.items())),
        "activity_types": choices(ActivityType.choices),
        "visit_types": text(types.VISIT_TYPES),
        "training_types": text(types.TRAINING_TYPES),
        "meeting_types": text(types.CLUSTER_MEETING_TYPES),
        "ssa_types": text(types.SSA_TYPES),
        "completed_statuses": text(types.COMPLETED_WORK_STATUSES),
        "incomplete_statuses": sorted(
            {
                *text(STOPPED_ACTIVITY_STATUSES),
                "returned",
                "returned_by_ia",
                "returned_by_pl",
            }
        ),
        "not_in_plan_statuses": text(types.NOT_IN_PLAN_ACTIVITY_STATUSES),
        "operating_statuses": text(OPERATING_STATUSES),
        "released_statuses": text(models.PartnerAssignment.RELEASED_STATUSES),
        "stages": {
            str(status): list(stage)
            for status, stage in sorted(profile_lists._STAGES.items())
        },
        "stage_waiting": list(profile_lists.WAITING),
        "stage_scheduled": list(profile_lists.SCHEDULED),
        "engagement_kinds": choices(models.PartnerEngagementKind.choices),
        "engagement_recorders": list(engagement_services.RECORDER_ROLES),
        "observation_options_limit": engagement_services.OBSERVATION_OPTIONS_LIMIT,
        "engagement_shared_event": engagement_services.EVENT_SHARED,
    }


def rendered() -> str:
    return json.dumps(rules(), indent=2, sort_keys=True, ensure_ascii=False) + "\n"


class Command(BaseCommand):
    help = "Write the partner profile's rules for the Go gateway."

    def handle(self, *args, **options):
        EXPORT_PATH.parent.mkdir(parents=True, exist_ok=True)
        EXPORT_PATH.write_text(rendered(), encoding="utf-8")
        self.stdout.write(f"Wrote {EXPORT_PATH}")
