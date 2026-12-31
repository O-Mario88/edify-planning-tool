"""Write System Health's rules for Go.

Go draws System Health itself once this application no longer runs
(platform/backend/internal/systemhealth). The status lists, cost keys and job
descriptions its checks count with are this application's own, written here
to its rules.json. A change to any of them must be exported again;
apps/system_health/test_platform_health_rules_export.py fails until it is.

    python manage.py export_system_health_rules
"""

from __future__ import annotations

import json
from pathlib import Path

from django.core.management.base import BaseCommand

EXPORT_PATH = Path("platform/backend/internal/systemhealth/rules.json")


def rules() -> dict:
    from apps.activity_catalogue.scheduling_health import (
        LIVE_STATUSES,
        REQUIRED_STANDARD_KINDS,
    )
    from apps.activity_catalogue.services import COSTED_AS
    from apps.core.enums import ActivityStatus, PlanningReadiness
    from apps.daily_visit_batches.districts import FIELD_ROLES as HOME_ROLES
    from apps.daily_visit_batches.pricing import (
        ACCOMMODATION_KEYS,
        DAILY_BATCH_ELIGIBLE_TYPES,
        REQUIRED_KEYS,
    )
    from apps.fund_requests.fundable import (
        NON_FUNDABLE_ACTIVITY_STATUSES,
        NON_REQUESTABLE_ADVANCE_STATUSES,
    )
    from apps.my_plan.services import ACTIVE_MY_PLAN_EXCLUDED_STATUSES
    from apps.professional_development.models import FUNDED_TYPES
    from apps.realtime.registry import JOB_REGISTRY
    from apps.schools.lifecycle_service import OPERATING_STATUSES
    from apps.system_health.management.commands.export_platform_health_rules import (
        rules as platform_rules,
    )
    from apps.targets.performance import ACHIEVED_STATUSES
    from apps.telemetry.services import FIELD_ROLES, STANDARD_CEILING_SECONDS

    return {
        "page_roles": platform_rules()["page_roles"],
        "lists": {
            "achieved": sorted(ACHIEVED_STATUSES),
            "day_rates": sorted(
                set(REQUIRED_KEYS["primary"])
                | set(REQUIRED_KEYS["secondary"])
                | ACCOMMODATION_KEYS
            ),
            "day_types": sorted(DAILY_BATCH_ELIGIBLE_TYPES),
            "funded": sorted(FUNDED_TYPES),
            # Field staff, priced from the primary district on their profile.
            "home_roles": sorted(HOME_ROLES),
            "idle": ["not_planned", "cancelled", "deferred", "rejected"],
            "in_feed": sorted(
                {"closed", "cancelled", "rejected"}
                - set(ACTIVE_MY_PLAN_EXCLUDED_STATUSES)
            ),
            "known_states": sorted(ActivityStatus.values),
            "live": sorted(LIVE_STATUSES),
            "moved": sorted(NON_REQUESTABLE_ADVANCE_STATUSES),
            "operating": sorted(OPERATING_STATUSES),
            "partner_pending": [
                "assigned",
                "pending_scheduling",
                "partner_pending_schedule",
                "assigned_to_partner_pending_scheduling",
            ],
            "plannable": sorted(PlanningReadiness.planning_ready_values()),
            "standard_kinds": sorted(REQUIRED_STANDARD_KINDS),
            "unfundable": sorted(NON_FUNDABLE_ACTIVITY_STATUSES),
        },
        "assessment_costed_as": COSTED_AS["core_assessment_visit"],
        "field_roles": sorted(FIELD_ROLES),
        "ceiling_seconds": STANDARD_CEILING_SECONDS,
        "jobs": {
            spec.name: {"does": spec.description, "runs": spec.cron}
            for spec in JOB_REGISTRY
        },
    }


def rendered() -> str:
    return json.dumps(rules(), indent=2, sort_keys=True, ensure_ascii=False) + "\n"


class Command(BaseCommand):
    help = "Write System Health's rules for Go."

    def handle(self, *args, **options):
        EXPORT_PATH.parent.mkdir(parents=True, exist_ok=True)
        EXPORT_PATH.write_text(rendered(), encoding="utf-8")
        self.stdout.write(f"Wrote {EXPORT_PATH}")
