"""Export what the regional pages count, for the Go gateway.

The regional pages (platform/backend/internal/regional) read the same
activities as every country page, so which activity is a visit, a training,
delivered or verified stays with the modules that already say so.
"""

from __future__ import annotations

import json
from pathlib import Path

from django.conf import settings
from django.core.management.base import BaseCommand

from apps.activities.closure_services import IA_VERIFIED_STATUSES
from apps.core.activity_types import (
    CLUSTER_MEETING_TYPES,
    COMPLETED_WORK_STATUSES,
    NOT_IN_PLAN_ACTIVITY_STATUSES,
    NOT_STARTED_ACTIVITY_STATUSES,
    TRAINING_TYPES,
    VISIT_TYPES,
)
from apps.monthly_work_plan.country_budget_service import APPROVED_LIMIT_STATUSES
from apps.planning.country_oversight import policy

EXPORT_PATH = "platform/backend/internal/regional/rules.json"


def rendered() -> str:
    rules = {
        "approved_budget_statuses": sorted(str(s) for s in APPROVED_LIMIT_STATUSES),
        "delivered_statuses": sorted(str(s) for s in COMPLETED_WORK_STATUSES),
        "called_off_statuses": sorted(str(s) for s in NOT_IN_PLAN_ACTIVITY_STATUSES),
        # Planned is the programme's own policy: work handed to a partner who
        # has not dated it, waiting for approval or sent back is not planned.
        "not_in_plan_statuses": sorted(str(s) for s in policy.NOT_PLANNED_STATES),
        "meeting_types": sorted(str(t) for t in CLUSTER_MEETING_TYPES),
        "not_started_statuses": sorted(str(s) for s in NOT_STARTED_ACTIVITY_STATUSES),
        "training_types": sorted(str(t) for t in TRAINING_TYPES),
        "verified_statuses": sorted(str(s) for s in IA_VERIFIED_STATUSES),
        "visit_types": sorted(str(t) for t in VISIT_TYPES),
    }
    return json.dumps(rules, indent=2, sort_keys=True, ensure_ascii=False) + "\n"


class Command(BaseCommand):
    help = "Write the regional pages' rules for the Go gateway."

    def handle(self, *args, **options):
        path = Path(settings.BASE_DIR) / EXPORT_PATH
        path.write_text(rendered(), encoding="utf-8")
        self.stdout.write(f"wrote {EXPORT_PATH}")
