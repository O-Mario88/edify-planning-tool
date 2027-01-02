"""Export which activities are planned, done, approved and called off, for the
Go gateway.

Every page that counts work reads this one list
(platform/backend/internal/workcount), so "planned" on one page is the same
question as "planned" on another.
"""

from __future__ import annotations

import json
from pathlib import Path

from django.conf import settings
from django.core.management.base import BaseCommand

from apps.activities.completion_columns import (
    APPROVED_STATUSES,
    OFFICER_COMPLETED_STATUSES,
)
from apps.core.activity_types import (
    CLUSTER_MEETING_TYPES,
    COMPLETED_WORK_STATUSES,
    NOT_IN_PLAN_ACTIVITY_STATUSES,
    TRAINING_TYPES,
    VISIT_TYPES,
)
from apps.planning.country_oversight import policy

EXPORT_PATH = "platform/backend/internal/workcount/rules.json"


def _values(items) -> list[str]:
    return sorted(str(item) for item in items)


def rendered() -> str:
    rules = {
        "approved_statuses": _values(APPROVED_STATUSES),
        "called_off_statuses": _values(NOT_IN_PLAN_ACTIVITY_STATUSES),
        "completed_statuses": _values(COMPLETED_WORK_STATUSES),
        "handed_in_statuses": _values(OFFICER_COMPLETED_STATUSES),
        "meeting_types": _values(CLUSTER_MEETING_TYPES),
        "planned_statuses": _values(policy.PLANNED_STATES),
        "training_types": _values(TRAINING_TYPES),
        "visit_types": _values(VISIT_TYPES),
    }
    return json.dumps(rules, indent=2, sort_keys=True, ensure_ascii=False) + "\n"


class Command(BaseCommand):
    help = "Write which activities count as planned, done and approved for Go."

    def handle(self, *args, **options):
        path = Path(settings.BASE_DIR) / EXPORT_PATH
        path.write_text(rendered(), encoding="utf-8")
        self.stdout.write(f"wrote {EXPORT_PATH}")
